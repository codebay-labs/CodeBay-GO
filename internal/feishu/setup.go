package feishu

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/skip2/go-qrcode"
)

type registration struct {
	Device      string `json:"device_code"`
	Code        string `json:"user_code"`
	URL         string `json:"verification_uri_complete"`
	Interval    int
	TTL         int `json:"expire_in"`
	Error       string
	App         string `json:"client_id"`
	Secret      string `json:"client_secret"`
	Next, Until time.Time
}

func (s *Service) register(ctx context.Context, begin bool) (obj, error) {
	data := url.Values{}
	if begin {
		data.Set("action", "begin")
		data.Set("archetype", "PersonalAgent")
		data.Set("auth_method", "client_secret")
		data.Set("request_user_info", "open_id tenant_brand")
	} else {
		if s.qr.Device == "" || time.Now().After(s.qr.Until) {
			return nil, errors.New("QR expired")
		}
		if time.Now().Before(s.qr.Next) {
			return obj{"pending": true}, nil
		}
		data.Set("action", "poll")
		data.Set("device_code", s.qr.Device)
	}
	req, e := http.NewRequestWithContext(ctx, "POST", "https://accounts.feishu.cn/oauth/v1/app/registration", strings.NewReader(data.Encode()))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	s.mu.Unlock()
	res, e := newAPI("", "").http.Do(req)
	if e != nil {
		s.mu.Lock()
		return nil, e
	}
	defer res.Body.Close()
	var r registration
	e = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&r)
	s.mu.Lock()
	if e != nil {
		return nil, e
	}

	if begin && r.Device != "" {
		if r.URL == "" && r.Code != "" {
			r.URL = "https://open.feishu.cn/page/cli?user_code=" + url.QueryEscape(r.Code)
		}
		u, e := url.Parse(r.URL)
		if e != nil || u.Scheme != "https" || !strings.HasSuffix(u.Hostname(), ".feishu.cn") {
			return nil, errors.New("invalid QR destination")
		}
		png, e := qrcode.Encode(r.URL, qrcode.Medium, 240)
		if e != nil {
			return nil, e
		}
		if r.TTL <= 0 {
			r.TTL = 600
		}
		r.Interval = max(3, r.Interval)
		r.Until = time.Now().Add(time.Duration(r.TTL) * time.Second)
		s.qr = r
		return obj{"png": base64.StdEncoding.EncodeToString(png)}, nil
	}
	if !begin && (r.Error == "authorization_pending" || r.Error == "slow_down") {
		if r.Error == "slow_down" {
			s.qr.Interval += 5
		}
		s.qr.Next = time.Now().Add(time.Duration(s.qr.Interval) * time.Second)
		return obj{"pending": true}, nil
	}
	if !begin && r.App != "" && r.Secret != "" {
		s.mu.Unlock()
		e = putSecret(r.App, r.Secret)
		s.mu.Lock()
		if e != nil {
			return nil, e
		}
		s.qr = registration{}
		return obj{"app": r.App}, nil
	}
	return nil, fmt.Errorf("Feishu registration HTTP %d: %s", res.StatusCode, r.Error)
}
