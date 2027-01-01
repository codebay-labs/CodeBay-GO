package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// SSH IPC frames are bounded. A complete database page is applied only after
// its final fragment arrives. Restarting a transfer at offset zero is safe.
const partSize = 512 << 10
const pageLimit = 64 << 20

type Exchange struct {
	mu         sync.Mutex
	buf        []byte
	after      int64
	upload     bool
	snapshot   bool
	acceptGzip bool
	encoding   string
}

func (x *Exchange) Reset() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.buf = nil
	x.after = 0
	x.upload = false
	x.snapshot = false
	x.acceptGzip = false
	x.encoding = ""
}

type ExchangeCall func(context.Context, protocol.MeshExchange) (protocol.MeshReply, error)

func pageBytes(m *channels.MeshStore, after, cutoff int64, known map[int]int64, version int) ([]byte, error) {
	if version < channels.MeshReceiptVersion {
		if has, err := m.HasReceipts(); err != nil || has {
			return nil, channels.ErrMeshHistoryUnavailable
		}
	}
	page, err := m.PageFor(after, cutoff, known)
	if err != nil {
		return nil, err
	}
	err = m.DecoratePage(&page)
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
	n.observePage(peer, page)
	if page.ReceiptVersion == 0 || page.Ready {
		became, e := n.Store.MarkReady(page.Progress)
		if e != nil {
			return e
		}
		advanced = advanced || became
	}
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
	if !validEncoding(q.Encoding) || q.Encoding != "" && (!upload || !q.AcceptGzip) {
		return reply, errors.New("invalid mesh encoding")
	}
	if q.Snapshot && (!upload || q.After != 0 || q.ReceiptVersion != channels.MeshReceiptVersion) {
		return reply, errors.New("invalid snapshot transfer")
	}
	if q.ReceiptVersion != channels.MeshReceiptVersion {
		q.HistoryCutoff = 0
		q.KnownProgress = nil
	}
	if len(q.KnownProgress) > 255 || q.HistoryCutoff < 0 {
		return reply, errors.New("invalid mesh history request")
	}
	if q.Offset == 0 {
		if x.snapshot && x.upload && len(x.buf) > 0 {
			_ = n.Store.DeclineBootstrap()
		}
		if q.Snapshot {
			if err := n.Store.StartSnapshotTransfer(); err != nil {
				return reply, err
			}
		}
		x.buf = nil
		x.after = q.After
		x.upload = upload
		x.snapshot = q.Snapshot
		x.acceptGzip = q.AcceptGzip
		x.encoding = q.Encoding
		if !upload {
			raw, err := pageBytes(n.Store, q.After, q.HistoryCutoff, q.KnownProgress, q.ReceiptVersion)
			if err != nil {
				return reply, err
			}
			x.buf, x.encoding = compressPayload(raw, q.AcceptGzip)
		}
	}
	if x.after != q.After || x.upload != upload || x.snapshot != q.Snapshot || x.acceptGzip != q.AcceptGzip || upload && x.encoding != q.Encoding || q.Offset > len(x.buf) {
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
			data, err := decodePayload(data, x.encoding, pageLimit)
			if err != nil {
				if q.Snapshot {
					_ = n.Store.DeclineBootstrap()
				}
				return reply, err
			}
			if q.Snapshot {
				var snap channels.MeshSnapshot
				if err := json.Unmarshal(data, &snap); err != nil {
					_ = n.Store.DeclineBootstrap()
					return reply, err
				}
				advanced, err := n.Store.ApplySnapshot(q.From, snap)
				if err != nil {
					_ = n.Store.DeclineBootstrap()
					return reply, err
				}
				if advanced && changed != nil {
					changed()
				}
			} else if err := n.apply(q.From, q.After, data, changed); err != nil {
				return reply, err
			}
		}
	} else {
		end := min(q.Offset+partSize, len(x.buf))
		reply.Data = x.buf[q.Offset:end]
		reply.Encoding = x.encoding
		reply.More = end < len(x.buf)
		if !reply.More {
			x.buf = nil
		}
	}
	var err error
	reply.Received, err = n.Store.Cursor(q.From)
	if err != nil {
		return reply, err
	}
	reply.AcceptGzip = true
	reply.ReceiptVersion = channels.MeshReceiptVersion
	reply.HistoryCutoff, err = n.Store.HistoryCutoff()
	if err != nil {
		return reply, err
	}
	reply.KnownProgress, err = n.Store.Progress()
	if err != nil {
		return reply, err
	}
	ready, err := n.Store.Ready()
	if err != nil {
		return reply, err
	}
	eligible, err := n.Store.CanBootstrap()
	if err != nil {
		return reply, err
	}
	allowed, err := n.Store.AllowBootstrap()
	if err != nil {
		return reply, err
	}
	reply.BootstrapEligible = !ready && eligible && allowed
	if reply.BootstrapEligible {
		reply.HistoryCutoff = defaultCutoff()
	}
	return reply, nil
}

// SyncSSH exchanges both directions on an already authenticated host link.
func (n *Network) SyncSSH(ctx context.Context, peer int, call ExchangeCall, changed func()) (bool, error) {
	pos, err := n.Store.Cursor(peer)
	if err != nil {
		return false, err
	}
	cutoff, err := n.Store.HistoryCutoff()
	if err != nil {
		return false, err
	}
	known, err := n.Store.Progress()
	if err != nil {
		return false, err
	}
	req := protocol.MeshExchange{Workspace: n.Store.Workspace, From: n.Store.Node, After: pos, ReceiptVersion: channels.MeshReceiptVersion, HistoryCutoff: cutoff, KnownProgress: known, AcceptGzip: true}
	var received int64
	var remote protocol.MeshReply
	var data []byte
	var encoding string
	var remoteGzip bool
	for {
		req.Offset = len(data)
		res, err := call(ctx, req)
		if err != nil {
			return false, err
		}
		if len(data) == 0 {
			encoding = res.Encoding
			remoteGzip = res.AcceptGzip
		}
		if !validEncoding(res.Encoding) || res.Encoding != encoding || res.AcceptGzip != remoteGzip || res.Encoding != "" && !remoteGzip {
			return false, errors.New("invalid mesh reply encoding")
		}
		if len(res.Data) == 0 || len(res.Data) > partSize || len(data)+len(res.Data) > pageLimit {
			return false, errors.New("invalid mesh reply")
		}
		data = append(data, res.Data...)
		if !res.More {
			received = res.Received
			remote = res
			break
		}
	}
	data, err = decodePayload(data, encoding, pageLimit)
	if err != nil {
		return false, err
	}
	if err := n.apply(peer, pos, data, changed); err != nil {
		return false, err
	}
	next, err := n.Store.Cursor(peer)
	if err != nil {
		return false, err
	}
	var raw []byte
	if remote.ReceiptVersion == channels.MeshReceiptVersion && remote.BootstrapEligible && received == 0 && n.canAttemptSnapshot(peer) {
		confirmed, pending := n.confirmedFor(peer)
		if pending && time.Now().Before(n.bootstrapUntil) {
			return false, errBootstrapPending
		}
		if snap, e := n.Store.BuildSnapshotContext(ctx, peer, remote.HistoryCutoff, confirmed); e == nil {
			raw, err = json.Marshal(snap)
			if err != nil {
				return false, err
			}
			if n.recordSnapshotAttempt(peer) {
				req.Snapshot = true
			} else {
				raw = nil
			}
		} else if !errors.Is(e, channels.ErrMeshBootstrapUnavailable) {
			return false, e
		}
	}
	if raw == nil {
		raw, err = pageBytes(n.Store, received, remote.HistoryCutoff, remote.KnownProgress, remote.ReceiptVersion)
		if err != nil {
			return false, err
		}
	}
	if len(raw) > pageLimit {
		return false, errors.New("mesh page too large")
	}
	raw, req.Encoding = compressPayload(raw, remoteGzip)
	req.After = received
	req.HistoryCutoff = remote.HistoryCutoff
	req.KnownProgress = remote.KnownProgress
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
