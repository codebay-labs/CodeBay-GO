package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// SSH IPC frames are bounded. A complete database page is applied only after
// its final fragment arrives. Restarting a transfer at offset zero is safe.
const partSize = 512 << 10
const pageLimit = 64 << 20

type Exchange struct {
	mu     sync.Mutex
	buf    []byte
	after  int64
	upload bool
}

func (x *Exchange) Reset() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.buf = nil
	x.after = 0
	x.upload = false
}

type ExchangeCall func(context.Context, protocol.MeshExchange) (protocol.MeshReply, error)

func pageBytes(m *channels.MeshStore, after int64) ([]byte, error) {
	page, err := m.Page(after)
	if err != nil {
		return nil, err
	}
	page.Progress, err = m.Progress()
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(page)
	if len(raw) > pageLimit {
		return nil, errors.New("mesh page too large")
	}
	return raw, err
}
func (n *Network) apply(peer int, after int64, data []byte, changed func()) error {
	var page channels.MeshPage
	if err := json.Unmarshal(data, &page); err != nil {
		return err
	}
	advanced, err := n.Store.Apply(peer, after, page)
	if err != nil {
		return err
	}
	n.Observe(peer, page.Progress)
	if advanced && changed != nil {
		changed()
	}
	return nil
}

func (x *Exchange) Serve(n *Network, q protocol.MeshExchange, changed func()) (protocol.MeshReply, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	var reply protocol.MeshReply
	if q.Workspace != n.Store.Workspace || q.From != 1 || n.Store.Node == q.From || q.After < 0 || q.Offset < 0 || q.Offset > pageLimit || len(q.Data) > partSize {
		return reply, errors.New("invalid mesh exchange")
	}
	upload := len(q.Data) != 0
	if q.Offset == 0 {
		x.buf = nil
		x.after = q.After
		x.upload = upload
		if !upload {
			raw, err := pageBytes(n.Store, q.After)
			if err != nil {
				return reply, err
			}
			x.buf = raw
		}
	}
	if x.after != q.After || x.upload != upload || q.Offset > len(x.buf) {
		return reply, errors.New("stale mesh transfer")
	}
	if upload {
		if len(x.buf) != q.Offset || q.Offset+len(q.Data) > pageLimit {
			return reply, errors.New("invalid mesh fragment")
		}
		x.buf = append(x.buf, q.Data...)
		if !q.More {
			data := x.buf
			x.buf = nil
			if err := n.apply(q.From, q.After, data, changed); err != nil {
				return reply, err
			}
		}
	} else {
		end := min(q.Offset+partSize, len(x.buf))
		reply.Data = x.buf[q.Offset:end]
		reply.More = end < len(x.buf)
		if !reply.More {
			x.buf = nil
		}
	}
	var err error
	reply.Received, err = n.Store.Cursor(q.From)
	return reply, err
}

// SyncSSH exchanges both directions on an already authenticated host link.
func (n *Network) SyncSSH(ctx context.Context, peer int, call ExchangeCall, changed func()) (bool, error) {
	pos, err := n.Store.Cursor(peer)
	if err != nil {
		return false, err
	}
	req := protocol.MeshExchange{Workspace: n.Store.Workspace, From: n.Store.Node, After: pos}
	var received int64
	var data []byte
	for {
		req.Offset = len(data)
		res, err := call(ctx, req)
		if err != nil {
			return false, err
		}
		if len(res.Data) == 0 || len(res.Data) > partSize || len(data)+len(res.Data) > pageLimit {
			return false, errors.New("invalid mesh reply")
		}
		data = append(data, res.Data...)
		if !res.More {
			received = res.Received
			break
		}
	}
	if err := n.apply(peer, pos, data, changed); err != nil {
		return false, err
	}
	next, err := n.Store.Cursor(peer)
	if err != nil {
		return false, err
	}
	raw, err := pageBytes(n.Store, received)
	if err != nil {
		return false, err
	}
	req.After = received
	for start := 0; start < len(raw); start += partSize {
		end := min(start+partSize, len(raw))
		req.Offset = start
		req.Data = raw[start:end]
		req.More = end < len(raw)
		reply, err := call(ctx, req)
		if err != nil {
			return false, err
		}
		if !req.More {
			return next > pos || reply.Received > received, nil
		}
	}
	return false, nil
}
