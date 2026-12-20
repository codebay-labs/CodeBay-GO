package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type obj = map[string]any

func encode(v any) []byte { b, _ := json.Marshal(v); return b }

var errReconfigured = errors.New("飞书配置已变化，请重新操作")

type api struct {
	owner                         *Service
	tokenMu                       sync.Mutex
	base, app, secret, token, bot string
	expires                       time.Time
	http                          *http.Client
}

func newAPI(app, secret string) *api {
	return &api{base: "https://open.feishu.cn", app: app, secret: secret, http: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type result struct {
	Code   int
	Token  string `json:"tenant_access_token"`
	Expire int
	Bot    struct {
		OpenID string `json:"open_id"`
	}
	Data struct {
		ID           string `json:"message_id"`
		Thread       string `json:"thread_id"`
		File         string `json:"file_key"`
		Image        string `json:"image_key"`
		URL          string
		ClientConfig struct{ PingInterval int }
	}
}

func (a *api) request(ctx context.Context, method, path, typ string, body io.Reader, auth bool) ([]byte, error) {
	// The service owns all state transitions, but never holds its lock over HTTP.
	if s := a.owner; s != nil {
		revision := s.revision
		s.mu.Unlock()
		data, err := a.doRequest(ctx, method, path, typ, body, auth)
		s.mu.Lock()
		if s.api != a || revision != s.revision {
			return nil, errReconfigured
		}
		return data, err
	}
	return a.doRequest(ctx, method, path, typ, body, auth)
}
func (a *api) accessToken(ctx context.Context) (string, error) {
	a.tokenMu.Lock()
	defer a.tokenMu.Unlock()
	if time.Now().After(a.expires) {
		v, e := parse(a.doRequest(ctx, "POST", "/open-apis/auth/v3/tenant_access_token/internal", "application/json", bytes.NewReader(encode(obj{"app_id": a.app, "app_secret": a.secret})), false))
		if e != nil {
			return "", e
		}
		if v.Token == "" {
			return "", fmt.Errorf("missing tenant token")
		}
		a.token = v.Token
		a.expires = time.Now().Add(time.Duration(v.Expire-90) * time.Second)
	}
	return a.token, nil
}
func (a *api) doRequest(ctx context.Context, method, path, typ string, body io.Reader, auth bool) ([]byte, error) {
	req, e := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", typ)
	if auth {
		token, err := a.accessToken(ctx)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, e := a.http.Do(req)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return nil, fmt.Errorf("Feishu HTTP %d", res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 10<<20+1))
	if len(b) > 10<<20 {
		return nil, fmt.Errorf("file exceeds 10 MiB")
	}
	return b, e
}
func parse(b []byte, e error) (r result, err error) {
	if e != nil {
		return r, e
	}
	if err = json.Unmarshal(b, &r); err == nil && r.Code != 0 {
		err = fmt.Errorf("Feishu API %d", r.Code)
	}
	return
}
func (a *api) call(ctx context.Context, method, path string, data any, auth bool) (result, error) {
	var input io.Reader
	if data != nil {
		input = bytes.NewReader(encode(data))
	}
	return parse(a.request(ctx, method, path, "application/json", input, auth))
}
func (a *api) identify(ctx context.Context) error {
	r, e := a.call(ctx, "GET", "/open-apis/bot/v3/info/", nil, true)
	if e != nil {
		return e
	}
	if r.Bot.OpenID == "" {
		return fmt.Errorf("bot not enabled")
	}
	a.bot = r.Bot.OpenID
	return nil
}
func (a *api) send(ctx context.Context, chat, root, kind string, content obj, key string) (result, error) {
	p := "/open-apis/im/v1/messages"
	body := obj{"msg_type": kind, "content": string(encode(content)), "uuid": key}
	if root == "" {
		p += "?receive_id_type=chat_id"
		body["receive_id"] = chat
	} else {
		p += "/" + url.PathEscape(root) + "/reply"
		body["reply_in_thread"] = true
	}
	r, e := a.call(ctx, "POST", p, body, true)
	if e == nil && r.Data.ID == "" {
		e = fmt.Errorf("missing message id")
	}
	return r, e
}
func (a *api) patch(ctx context.Context, id string, card obj) error {
	_, e := a.call(ctx, "PATCH", "/open-apis/im/v1/messages/"+url.PathEscape(id), obj{"content": string(encode(card))}, true)
	return e
}
func (a *api) upload(ctx context.Context, kind, name string, b []byte) (obj, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if kind == "image" {
		w.WriteField("image_type", "message")
	} else {
		w.WriteField("file_type", "stream")
		w.WriteField("file_name", name)
	}
	part, e := w.CreateFormFile(kind, strings.NewReplacer("\r", "", "\n", "").Replace(name))
	if e != nil {
		return nil, e
	}
	part.Write(b)
	w.Close()
	r, e := parse(a.request(ctx, "POST", "/open-apis/im/v1/"+kind+"s", w.FormDataContentType(), &buf, true))
	if e != nil {
		return nil, e
	}
	if kind == "image" {
		return obj{"image_key": r.Data.Image}, nil
	}
	return obj{"file_key": r.Data.File}, nil
}
