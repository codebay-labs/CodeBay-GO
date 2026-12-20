package feishu

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/larksuite/oapi-sdk-go/v3/ws"
)

// SDK v3.4.15 Start blocks forever, so own the socket lifetime and use its wire types.
func listen(ctx context.Context, app, secret string, online func(), receive func([]byte) error) error {
	r, e := newAPI(app, secret).call(ctx, "POST", ws.GenEndpointUri, obj{"AppID": app, "AppSecret": secret}, false)
	if e != nil {
		return e
	}
	u, e := url.Parse(r.Data.URL)
	if e != nil || u.Scheme != "wss" {
		return errors.New("invalid endpoint")
	}
	service, e := strconv.ParseInt(u.Query().Get(ws.ServiceID), 10, 32)
	if e != nil {
		return errors.New("invalid service id")
	}
	c, resp, e := websocket.DefaultDialer.DialContext(ctx, u.String(), nil)
	if resp != nil {
		resp.Body.Close()
	}
	if e != nil {
		return errors.New("WebSocket connection failed")
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.SetReadLimit(4 << 20)
	var mu sync.Mutex
	send := func(f *ws.Frame) error {
		b, e := f.Marshal()
		if e != nil {
			return e
		}
		mu.Lock()
		defer mu.Unlock()
		c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return c.WriteMessage(websocket.BinaryMessage, b)
	}
	interval := time.Duration(r.Data.ClientConfig.PingInterval) * time.Second
	if interval <= 0 {
		interval = 90 * time.Second
	}
	go func() {
		defer c.Close()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if send(ws.NewPingFrame(int32(service))) != nil {
					return
				}
			}
		}
	}()
	online()
	parts := map[string][][]byte{}
	for {
		c.SetReadDeadline(time.Now().Add(interval*2 + 15*time.Second))
		_, b, e := c.ReadMessage()
		if e != nil {
			return errors.New("WebSocket disconnected")
		}
		var f ws.Frame
		if f.Unmarshal(b) != nil || f.Method != int32(ws.FrameTypeData) {
			continue
		}
		h := ws.Headers(f.Headers)
		n, i, key := h.GetInt(ws.HeaderSum), h.GetInt(ws.HeaderSeq), h.GetString(ws.HeaderMessageID)
		if n > 1 {
			if n > 64 || i < 0 || i >= n || len(parts) > 32 {
				return errors.New("invalid fragments")
			}
			if parts[key] == nil {
				parts[key] = make([][]byte, n)
			}
			p := parts[key]
			if len(p) != n {
				return errors.New("fragment count mismatch")
			}
			p[i] = f.Payload
			ready := true
			size := 0
			for _, chunk := range p {
				if chunk == nil {
					ready = false
				}
				size += len(chunk)
			}
			if size > 8<<20 {
				return errors.New("oversized event")
			}
			if !ready {
				continue
			}
			f.Payload = bytes.Join(p, nil)
			delete(parts, key)
		}
		start := time.Now()
		ack := ws.NewResponseByCode(200)
		if receive(f.Payload) != nil {
			ack.StatusCode = 500
		} else if bytes.Contains(f.Payload, []byte("card.action.trigger")) {
			ack.Data = encode(obj{"toast": obj{"type": "info", "content": "CodeBay 已收到，请以卡片状态为准"}})
		}
		h.Add(ws.HeaderBizRt, strconv.FormatInt(time.Since(start).Milliseconds(), 10))
		f.Headers = h
		f.Payload = encode(ack)
		if e := send(&f); e != nil {
			return e
		}
	}
}
