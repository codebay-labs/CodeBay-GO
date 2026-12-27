package chatbridge

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// PageLimit is the fixed /v1/messages page size.
	PageLimit = 50
	// DefaultUpstreamTimeout bounds every desktop IPC call.
	DefaultUpstreamTimeout = 10 * time.Second
	// DefaultMaxBodyBytes bounds JSON request bodies.
	DefaultMaxBodyBytes = 64 << 10
	// DefaultMaxTextBytes bounds message text.
	DefaultMaxTextBytes = 16 << 10
	// DefaultMaxTitleBytes bounds topic titles.
	DefaultMaxTitleBytes = 512
	defaultMaxIDBytes    = 200
)

// Config holds the bridge handler dependencies and safety limits.
type Config struct {
	Backend          Backend
	Tailscale        TailscaleClient
	Token            string
	Pairing          *Pairing
	UpstreamTimeout  time.Duration
	TailscaleTimeout time.Duration
	MaxBodyBytes     int64
	MaxTextBytes     int
	MaxTitleBytes    int
}

// Server is the channel-only HTTP bridge handler.
type Server struct {
	backend          Backend
	tailscale        TailscaleClient
	token            string
	pairing          *Pairing
	upstreamTimeout  time.Duration
	tailscaleTimeout time.Duration
	maxBodyBytes     int64
	maxTextBytes     int
	maxTitleBytes    int
}

// NewServer validates configuration and applies safe defaults.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Backend == nil {
		return nil, errors.New("chatbridge: backend is required")
	}
	switch {
	case cfg.Token != "":
		if err := ValidateToken(cfg.Token); err != nil {
			return nil, err
		}
	case cfg.Pairing == nil:
		return nil, ErrWeakToken
	}
	if cfg.Tailscale == nil {
		return nil, errors.New("chatbridge: tailscale client is required")
	}
	s := &Server{
		backend:          cfg.Backend,
		tailscale:        cfg.Tailscale,
		token:            cfg.Token,
		pairing:          cfg.Pairing,
		upstreamTimeout:  cfg.UpstreamTimeout,
		tailscaleTimeout: cfg.TailscaleTimeout,
		maxBodyBytes:     cfg.MaxBodyBytes,
		maxTextBytes:     cfg.MaxTextBytes,
		maxTitleBytes:    cfg.MaxTitleBytes,
	}
	if s.upstreamTimeout <= 0 {
		s.upstreamTimeout = DefaultUpstreamTimeout
	}
	if s.tailscaleTimeout <= 0 {
		s.tailscaleTimeout = DefaultTailscaleTimeout
	}
	if s.maxBodyBytes <= 0 {
		s.maxBodyBytes = DefaultMaxBodyBytes
	}
	if s.maxTextBytes <= 0 {
		s.maxTextBytes = DefaultMaxTextBytes
	}
	if s.maxTitleBytes <= 0 {
		s.maxTitleBytes = DefaultMaxTitleBytes
	}
	if int64(s.maxTextBytes) > s.maxBodyBytes {
		s.maxTextBytes = int(s.maxBodyBytes)
	}
	return s, nil
}

// IsTailscaleIPv4 reports whether ip belongs to 100.64.0.0/10.
func IsTailscaleIPv4(ip netip.Addr) bool {
	if !ip.Is4() {
		return false
	}
	b := ip.As4()
	return b[0] == 100 && b[1] >= 64 && b[1] <= 127
}

// ValidateListenAddr accepts only a concrete Tailscale IPv4 host and a port.
func ValidateListenAddr(addr string) (netip.AddrPort, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return netip.AddrPort{}, errors.New("listen address must be 100.64.0.0/10 IPv4:port")
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !IsTailscaleIPv4(ip) {
		return netip.AddrPort{}, errors.New("listen address must be in Tailscale IPv4 range 100.64.0.0/10")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return netip.AddrPort{}, errors.New("listen port must be between 1 and 65535")
	}
	return netip.AddrPortFrom(ip, uint16(port)), nil
}

func tailscaleRemoteIP(remoteAddr string) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !IsTailscaleIPv4(ip) {
		return netip.Addr{}, false
	}
	return ip, true
}

// IsTailscaleRemote reports whether a host:port remote address is on the tailnet.
func IsTailscaleRemote(remoteAddr string) bool {
	_, ok := tailscaleRemoteIP(remoteAddr)
	return ok
}

func bearerToken(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	value := values[0]
	const prefix = "Bearer "
	if len(value) <= len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
		return "", false
	}
	return value[len(prefix):], true
}

func equalSecret(a, b string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Server) authorizedRequest(r *http.Request) bool {
	provided, ok := bearerToken(r)
	if !ok {
		return false
	}
	if s.token != "" && equalSecret(provided, s.token) {
		return true
	}
	return s.pairing != nil && s.pairing.ValidSession(provided)
}

func (s *Server) unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeError(w, http.StatusUnauthorized, "unauthorized")
}

// ServeHTTP enforces peer, bearer auth, whitelist routing, and limits.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	peerIP, ok := tailscaleRemoteIP(r.RemoteAddr)
	if !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	// The numeric range is only a precondition. Every request must also match
	// this device's live Tailscale state before any authentication or IPC.
	statusCtx, cancelStatus := context.WithTimeout(r.Context(), s.tailscaleTimeout)
	status, statusErr := s.tailscale.Status(statusCtx)
	cancelStatus()
	if statusErr != nil {
		writeError(w, http.StatusServiceUnavailable, "tailscale unavailable")
		return
	}
	if !tailscaleAllowsPeer(status, peerIP) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if r.URL == nil || r.URL.IsAbs() || r.URL.Scheme != "" || r.URL.Host != "" {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if r.URL.Path == "/v1/pair" {
		s.handlePair(w, r)
		return
	}
	if !s.authorizedRequest(r) {
		s.unauthorized(w)
		return
	}

	switch r.URL.Path {
	case "/v1/groups":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		s.handleGroups(w, r)
	case "/v1/topics":
		switch r.Method {
		case http.MethodGet:
			s.handleTopics(w, r)
		case http.MethodPost:
			s.handleCreateTopic(w, r)
		default:
			methodNotAllowed(w, "GET, POST")
		}
	case "/v1/messages":
		switch r.Method {
		case http.MethodGet:
			s.handleMessages(w, r)
		case http.MethodPost:
			s.handleSendMessage(w, r)
		default:
			methodNotAllowed(w, "GET, POST")
		}
	case "/v1/dms":
		switch r.Method {
		case http.MethodGet:
			s.handleListDMs(w, r)
		case http.MethodPost:
			s.handleOpenDM(w, r)
		default:
			methodNotAllowed(w, "GET, POST")
		}
	case "/v1/contacts":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		s.handleContacts(w, r)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	code, ok := bearerToken(r)
	if !ok || s.pairing == nil || !s.pairing.CheckPairCode(code) {
		s.unauthorized(w)
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req struct{}
	if !s.decodePairJSON(w, r, &req) {
		return
	}
	token, consumed, err := s.pairing.ConsumePairCode(code)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !consumed {
		s.unauthorized(w)
		return
	}
	writeJSON(w, http.StatusOK, pairResponse{Token: token})
}

func (s *Server) upstreamContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), s.upstreamTimeout)
}

// Each upstream call gets its own timeout so a slow lookup cannot consume the
// budget of the follow-up call in the same request.
func (s *Server) callGetChannel(r *http.Request, id string) (ChannelInfo, error) {
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	return s.backend.GetChannel(ctx, id)
}

func (s *Server) callCreateTopic(r *http.Request, channelID, title string) (TopicInfo, error) {
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	return s.backend.CreateTopic(ctx, channelID, title)
}

func (s *Server) callPageMessages(r *http.Request, topicID string, before int64) (MessagePage, error) {
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	return s.backend.PageMessages(ctx, topicID, before, PageLimit)
}

func (s *Server) callSendMessage(r *http.Request, channelID, topicID, text string) error {
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	return s.backend.SendMessage(ctx, channelID, topicID, text)
}

func (s *Server) handleGroups(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	channels, err := s.backend.ListChannels(ctx)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	out := make([]Group, 0, len(channels))
	for _, ch := range channels {
		if strings.EqualFold(ch.Kind, "dm") {
			continue
		}
		members := make([]Member, 0, len(ch.Members))
		for _, m := range ch.Members {
			members = append(members, Member{Handle: m.Handle, Name: m.Name})
		}
		out = append(out, Group{ID: ch.ID, Name: ch.Name, Members: members})
	}
	writeJSON(w, http.StatusOK, groupsResponse{Groups: out})
}

// publicTopic projects the sanitized topic metadata into the public JSON
// shape. Verify is copied so callers cannot alias backend memory.
func publicTopic(t TopicInfo) Topic {
	out := Topic{
		ID:          t.ID,
		Title:       t.Title,
		Status:      t.Status,
		IsMain:      t.IsMain,
		ParentMsgID: t.ParentMsgID,
		DoneMeans:   t.DoneMeans,
	}
	if t.Verify != nil {
		v := *t.Verify
		out.Verify = &v
	}
	return out
}

func publicMessage(m MessageInfo) Message {
	out := Message{
		ID:           m.ID,
		Sender:       m.Sender,
		SenderHandle: m.SenderHandle,
		Kind:         m.Kind,
		Text:         m.Text,
		Status:       m.Status,
		CreatedAt:    m.CreatedAt,
		DurationMs:   m.DurationMs,
	}
	if len(m.Tools) > 0 {
		out.Tools = append([]Tool(nil), m.Tools...)
	}
	return out
}

func (s *Server) handleTopics(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.RawQuery, map[string]bool{"group_id": true})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID, ok := q["group_id"]
	if !ok || !validID(groupID) {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	ch, err := s.callGetChannel(r, groupID)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if strings.EqualFold(ch.Kind, "dm") || ch.ID != groupID {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	topics := make([]Topic, 0, len(ch.Topics))
	for _, t := range ch.Topics {
		topics = append(topics, publicTopic(t))
	}
	writeJSON(w, http.StatusOK, topicsResponse{Topics: topics})
}

func (s *Server) handleCreateTopic(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req createTopicRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || !utf8.ValidString(title) || len(title) > s.maxTitleBytes {
		writeError(w, http.StatusBadRequest, "invalid title")
		return
	}
	ch, err := s.callGetChannel(r, req.GroupID)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if strings.EqualFold(ch.Kind, "dm") || ch.ID != req.GroupID {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	topic, err := s.callCreateTopic(r, req.GroupID, title)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if topic.ID == "" {
		writeError(w, http.StatusBadGateway, "upstream error")
		return
	}
	if topic.Title == "" {
		topic.Title = title
	}
	writeJSON(w, http.StatusOK, publicTopic(topic))
}

func dmFromChannel(ch ChannelInfo) (DM, bool) {
	if !strings.EqualFold(ch.Kind, "dm") || ch.ID == "" {
		return DM{}, false
	}
	peer := Member{Handle: "bot", Name: ch.Name}
	if len(ch.Members) > 0 {
		peer = Member{Handle: ch.Members[0].Handle, Name: ch.Members[0].Name}
		if peer.Name == "" {
			peer.Name = peer.Handle
		}
	}
	if peer.Name == "" {
		peer.Name = ch.Name
	}
	title := ch.Name
	if title == "" {
		title = peer.Name
	}
	topicID := ""
	for _, t := range ch.Topics {
		if t.ID != "" {
			topicID = t.ID
			break
		}
	}
	if topicID == "" {
		return DM{}, false
	}
	return DM{ID: ch.ID, Peer: peer, TopicID: topicID, Title: title}, true
}

func (s *Server) handleListDMs(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	channels, err := s.backend.ListChannels(ctx)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	out := make([]DM, 0, len(channels))
	for _, ch := range channels {
		if dm, ok := dmFromChannel(ch); ok {
			out = append(out, dm)
		}
	}
	writeJSON(w, http.StatusOK, dmsResponse{DMs: out})
}

func (s *Server) handleContacts(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	profiles, err := s.backend.ListProfiles(ctx)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	out := make([]Contact, 0, len(profiles))
	for _, p := range profiles {
		handle := normalizeContactHandle(p.Handle)
		name := strings.TrimSpace(p.Name)
		if handle == "" {
			continue
		}
		if name == "" {
			name = handle
		}
		out = append(out, Contact{Handle: handle, Name: name})
	}
	writeJSON(w, http.StatusOK, contactsResponse{Contacts: out})
}

func (s *Server) handleOpenDM(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req openDMRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	handle := normalizeContactHandle(req.Handle)
	if handle == "" || !validID(handle) {
		writeError(w, http.StatusBadRequest, "invalid handle")
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	ch, err := s.backend.CreateDM(ctx, handle)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	dm, ok := dmFromChannel(ch)
	if !ok {
		writeError(w, http.StatusBadGateway, "upstream error")
		return
	}
	writeJSON(w, http.StatusOK, dm)
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.RawQuery, map[string]bool{
		"group_id": true,
		"topic_id": true,
		"before":   true,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	groupID, okGroup := q["group_id"]
	topicID, okTopic := q["topic_id"]
	if !okGroup || !validID(groupID) || !okTopic || !validID(topicID) {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var before int64
	if raw, ok := q["before"]; ok {
		before, err = parsePositiveInt64(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid before")
			return
		}
	}
	ch, err := s.callGetChannel(r, groupID)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if ch.ID != groupID {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if !channelHasTopic(ch, topicID) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	page, err := s.callPageMessages(r, topicID, before)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	messages := make([]Message, 0, len(page.Messages))
	for _, m := range page.Messages {
		messages = append(messages, publicMessage(m))
	}
	writeJSON(w, http.StatusOK, messagesResponse{Messages: messages, HasMore: page.HasMore})
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req sendMessageRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if len(req.Text) > s.maxTextBytes || !utf8.ValidString(req.Text) || strings.TrimSpace(req.Text) == "" {
		writeError(w, http.StatusBadRequest, "invalid text")
		return
	}
	ch, err := s.callGetChannel(r, req.GroupID)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if ch.ID != req.GroupID {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if !channelHasTopic(ch, req.TopicID) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err := s.callSendMessage(r, req.GroupID, req.TopicID, req.Text); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return s.decodeJSONBody(w, r, dst, false)
}

// decodePairJSON tightens the pairing body contract without changing group
// routes: Content-Type is mandatory and the JSON value must be an object.
func (s *Server) decodePairJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	values := r.Header.Values("Content-Type")
	if len(values) != 1 {
		writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
		return false
	}
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(values[0]))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
		return false
	}
	return s.decodeJSONBody(w, r, dst, true)
}

func (s *Server) decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, requireObject bool) bool {
	if !requireObject {
		if ct := r.Header.Get("Content-Type"); ct != "" {
			mediaType, _, err := mime.ParseMediaType(ct)
			if err != nil || mediaType != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
				return false
			}
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.maxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "request too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid body")
		return false
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || !utf8.Valid(body) || (requireObject && trimmed[0] != '{') {
		writeError(w, http.StatusBadRequest, "invalid body")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid body")
		return false
	}
	return true
}

func parseQuery(raw string, allowed map[string]bool) (map[string]string, error) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(values))
	for key, vals := range values {
		if !allowed[key] || len(vals) != 1 {
			return nil, errors.New("unsupported query")
		}
		out[key] = vals[0]
	}
	return out, nil
}

func validID(id string) bool {
	if id == "" || len(id) > defaultMaxIDBytes || !utf8.ValidString(id) || strings.TrimSpace(id) != id {
		return false
	}
	return strings.IndexFunc(id, func(r rune) bool { return unicode.IsControl(r) }) < 0
}

func parsePositiveInt64(raw string) (int64, error) {
	if raw == "" || len(raw) > 19 {
		return 0, errors.New("invalid integer")
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, errors.New("invalid integer")
		}
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("invalid integer")
	}
	return n, nil
}

func channelHasTopic(ch ChannelInfo, topicID string) bool {
	for _, t := range ch.Topics {
		if t.ID == topicID {
			return true
		}
	}
	return false
}

func writeBackendError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid request")
	case errors.Is(err, ErrTimeout):
		writeError(w, http.StatusGatewayTimeout, "upstream timeout")
	case errors.Is(err, ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "upstream unavailable")
	default:
		writeError(w, http.StatusBadGateway, "upstream error")
	}
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorResponse{Error: message})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		status = http.StatusInternalServerError
		buf.Reset()
		buf.WriteString(`{"error":"internal error"}` + "\n")
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}
