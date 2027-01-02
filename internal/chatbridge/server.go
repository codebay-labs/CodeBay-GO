package chatbridge

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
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

	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/relay"
)

const (
	// PageLimit is the fixed /v1/messages page size.
	PageLimit = 20
	// DefaultUpstreamTimeout bounds every desktop IPC call.
	DefaultUpstreamTimeout = 10 * time.Second
	// DefaultMaxBodyBytes bounds JSON request bodies.
	DefaultMaxBodyBytes = 64 << 10
	// DefaultMaxSendBodyBytes bounds message sends that may carry images.
	DefaultMaxSendBodyBytes = 4 << 20
	// DefaultMaxMemberBodyBytes bounds member and profile mutation payloads.
	DefaultMaxMemberBodyBytes = 1 << 20
	// DefaultMaxTextBytes bounds message text.
	DefaultMaxTextBytes = 16 << 10
	// DefaultMaxTitleBytes bounds topic titles.
	DefaultMaxTitleBytes = 512
	maxSendImages        = 4
	maxSendDecodedImages = 2 << 20
	defaultMaxIDBytes    = 200
	maxFilePreviewBytes  = 1 << 20
	maxFilePreviewLine   = 10_000_000
	maxFilePreviewPath   = 2048
)

// Config holds the bridge handler dependencies and safety limits.
type Config struct {
	Backend            Backend
	Tailscale          TailscaleClient
	Token              string
	Pairing            *Pairing
	UpstreamTimeout    time.Duration
	TailscaleTimeout   time.Duration
	MaxBodyBytes       int64
	MaxSendBodyBytes   int64
	MaxMemberBodyBytes int64
	MaxTextBytes       int
	MaxTitleBytes      int
	// AllowLAN permits QR pairing and bearer sessions on private networks
	// instead of the Tailscale peer check. Tailscale requests keep the peer
	// check when both transports share a handler.
	AllowLAN bool
	// AllowNoTailscale permits a pairing server without a Tailscale client
	// for LAN-only and relay-only operation.
	AllowNoTailscale bool
	LANAuth          *LANAuth
	// Direct holds the LAN TLS direct connection info for GET /v1/direct.
	// Nil keeps the route disabled (404).
	Direct *DirectDirectory
}

// Server is the channel-only HTTP bridge handler.
type Server struct {
	backend            Backend
	tailscale          TailscaleClient
	token              string
	pairing            *Pairing
	upstreamTimeout    time.Duration
	tailscaleTimeout   time.Duration
	maxBodyBytes       int64
	maxSendBodyBytes   int64
	maxMemberBodyBytes int64
	maxTextBytes       int
	maxTitleBytes      int
	allowLAN           bool
	lanAuth            *LANAuth
	direct             *DirectDirectory
	lanLimiter         lanPairLimiter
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
	if cfg.Tailscale == nil && !(cfg.Pairing != nil && cfg.AllowNoTailscale) {
		return nil, errors.New("chatbridge: tailscale client is required")
	}
	s := &Server{
		backend:            cfg.Backend,
		tailscale:          cfg.Tailscale,
		token:              cfg.Token,
		pairing:            cfg.Pairing,
		upstreamTimeout:    cfg.UpstreamTimeout,
		tailscaleTimeout:   cfg.TailscaleTimeout,
		maxBodyBytes:       cfg.MaxBodyBytes,
		maxSendBodyBytes:   cfg.MaxSendBodyBytes,
		maxMemberBodyBytes: cfg.MaxMemberBodyBytes,
		maxTextBytes:       cfg.MaxTextBytes,
		maxTitleBytes:      cfg.MaxTitleBytes,
		allowLAN:           cfg.AllowLAN,
		lanAuth:            cfg.LANAuth,
		direct:             cfg.Direct,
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
	if s.maxSendBodyBytes <= 0 {
		s.maxSendBodyBytes = DefaultMaxSendBodyBytes
	}
	if s.maxSendBodyBytes < s.maxBodyBytes {
		s.maxSendBodyBytes = s.maxBodyBytes
	}
	if s.maxMemberBodyBytes <= 0 {
		s.maxMemberBodyBytes = DefaultMaxMemberBodyBytes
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

// authorizeRequest validates bearer credentials and attaches the resolved
// CallerContext to the request context. transport is relay, lan, or tailscale.
func (s *Server) authorizeRequest(r *http.Request, transport string) (*http.Request, bool, error) {
	provided, ok := bearerToken(r)
	if !ok {
		return r, false, nil
	}
	if s.token != "" && equalSecret(provided, s.token) {
		caller := &protocol.CallerContext{Kind: protocol.CallerOptionalToken, Transport: transport}
		return r.WithContext(protocol.WithCaller(r.Context(), caller)), true, nil
	}
	if s.pairing == nil {
		return r, false, nil
	}
	device, ok, err := s.pairing.AuthenticateDevice(provided)
	if err != nil || !ok {
		return r, false, err
	}
	caller := &protocol.CallerContext{
		Kind:      protocol.CallerPairedDevice,
		DeviceID:  device.ID,
		Scopes:    append([]string(nil), device.Scopes...),
		ScopeRev:  device.ScopeRev,
		Transport: transport,
	}
	return r.WithContext(protocol.WithCaller(r.Context(), caller)), true, nil
}

func (s *Server) unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeError(w, http.StatusUnauthorized, "unauthorized")
}

// requestIdempotencyKey extracts and validates the optional Idempotency-Key
// header. An empty value means no key was supplied.
func requestIdempotencyKey(r *http.Request) (string, bool) {
	values := r.Header.Values("Idempotency-Key")
	if len(values) == 0 {
		return "", true
	}
	if len(values) > 1 {
		return "", false
	}
	key := strings.TrimSpace(values[0])
	if key == "" {
		return "", true
	}
	if len(key) > 256 || !utf8.ValidString(key) {
		return "", false
	}
	for _, ch := range key {
		if ch < 0x20 || ch == 0x7f || unicode.IsControl(ch) {
			return "", false
		}
	}
	return key, true
}

// ServeHTTP enforces peer, bearer auth, whitelist routing, and limits.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	lanPeer := false
	transport := "tailscale"
	if _, relayed := relay.TrustedPeer(r.Context()); !relayed {
		transport = "tailscale"
		peerIP, ok := tailscaleRemoteIP(r.RemoteAddr)
		if ok {
			if s.tailscale == nil {
				writeError(w, http.StatusForbidden, "forbidden")
				return
			}
			// The numeric range is only a precondition. Every request must also
			// match this device's live Tailscale state before auth or IPC.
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
		} else {
			lanIP, lanOK := remoteIP(r.RemoteAddr)
			if !s.allowLAN || (s.lanAuth == nil && s.pairing == nil) || !lanOK || !isLANPeerIP(lanIP) {
				writeError(w, http.StatusForbidden, "forbidden")
				return
			}
			lanPeer = true
			transport = "lan"
		}
	} else {
		transport = "relay"
	}
	if r.URL == nil || r.URL.IsAbs() || r.URL.Scheme != "" || r.URL.Host != "" {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if r.URL.Path == "/v1/pair" {
		s.handlePair(w, r)
		return
	}
	if lanPeer && r.URL.Path == "/v1/lan/pair" {
		s.handleLANPair(w, r)
		return
	}
	r, authorized, err := s.authorizeRequest(r, transport)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !authorized {
		s.unauthorized(w)
		return
	}
	idemKey, ok := requestIdempotencyKey(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid idempotency key")
		return
	}
	if idemKey != "" {
		r = r.WithContext(withIdempotencyKey(r.Context(), idemKey))
	}

	switch r.URL.Path {
	case "/v2/blob":
		s.serveBlob(w, r, idemKey)
		return
	case "/v2/rpc":
		s.serveRPC(w, r)
		return
	case "/v1/unpair":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, "POST")
			return
		}
		if r.URL.RawQuery != "" {
			writeError(w, http.StatusBadRequest, "unexpected query")
			return
		}
		var req struct{}
		if !s.decodePairJSON(w, r, &req) {
			return
		}
		token, _ := bearerToken(r)
		if s.pairing == nil {
			s.unauthorized(w)
			return
		}
		removed, err := s.pairing.unpairToken(token)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if !removed {
			s.unauthorized(w)
			return
		}
		writeJSON(w, http.StatusOK, okResponse{OK: true})
	case "/v1/dm":
		s.handleOpenDM(w, r)
	case "/v1/groups", "/v1/inbox":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		s.handleGroups(w, r)
	case "/v1/direct":
		if s.direct == nil {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		if r.URL.RawQuery != "" {
			writeError(w, http.StatusBadRequest, "unexpected query")
			return
		}
		writeJSON(w, http.StatusOK, s.direct.Get())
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
	case "/v1/messages/resend":
		s.handleRuntimeResend(w, r)
	case "/v1/messages/edit":
		s.handleRuntimeEdit(w, r)
	case "/v1/messages/delete":
		s.handleRuntimeDelete(w, r)
	case "/v1/runtime":
		s.handleRuntimeSnapshot(w, r)
	case "/v1/runtime/approve":
		s.handleRuntimeApprove(w, r)
	case "/v1/runtime/elicit":
		s.handleRuntimeElicit(w, r)
	case "/v1/runtime/cancel":
		s.handleRuntimeCancel(w, r)
	case "/v1/runtime/pause":
		s.handleRuntimePause(w, r)
	case "/v1/runtime/reset":
		s.handleRuntimeReset(w, r)
	case "/v1/runtime/queue":
		s.handleRuntimeQueue(w, r)
	case "/v1/channel/hide":
		s.handleHideChannel(w, r)
	case "/v1/topics/status":
		s.handleTopicStatus(w, r)
	case "/v1/tools":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		s.handleMessageTools(w, r)
	case "/v1/file/preview":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		s.handleFilePreview(w, r)
	case "/v1/members":
		s.handleListMembers(w, r)
	case "/v1/members/add":
		s.handleAddMember(w, r)
	case "/v1/members/update":
		s.handleUpdateMember(w, r)
	case "/v1/members/delete":
		s.handleDeleteMember(w, r)
	case "/v1/members/enabled":
		s.handleSetMemberEnabled(w, r)
	case "/v1/members/reset":
		s.handleResetMember(w, r)
	case "/v1/members/copy":
		s.handleCopyMember(w, r)
	case "/v1/profiles":
		s.handleListProfiles(w, r)
	case "/v1/profiles/save":
		s.handleSaveProfile(w, r)
	case "/v1/profiles/delete":
		s.handleDeleteProfile(w, r)
	case "/v1/profiles/duplicate":
		s.handleDuplicateProfile(w, r)
	case "/v1/profiles/promote":
		s.handlePromoteMember(w, r)
	case "/v1/profiles/sync":
		s.handleSyncProfile(w, r)
	case "/v1/profiles/unlink":
		s.handleUnlinkProfile(w, r)
	case "/v1/member-options":
		s.handleMemberOptions(w, r)
	case "/v1/groups/detail":
		s.handleGroupDetail(w, r)
	case "/v1/groups/create":
		s.handleCreateGroup(w, r)
	case "/v1/groups/update":
		s.handleUpdateGroup(w, r)
	case "/v1/groups/delete":
		s.handleDeleteGroup(w, r)
	case "/v1/topics/detail":
		s.handleTopicDetail(w, r)
	case "/v1/topics/update":
		s.handleUpdateTopic(w, r)
	case "/v1/topics/clear":
		s.handleClearTopic(w, r)
	case "/v1/topics/delete":
		s.handleDeleteTopic(w, r)
	case "/v1/topics/verify":
		s.handleVerifyTopic(w, r)
	case "/v1/workspace/search":
		s.handleWorkspaceSearch(w, r)
	case "/v1/workspace/knowledge":
		s.handleWorkspaceKnowledge(w, r)
	case "/v1/messages/context":
		s.handleMessageContext(w, r)
	case "/v1/workspace/deliverables":
		s.handleDeliverables(w, r)
	case "/v1/workspace/deliverable/artifact/blob":
		s.handleDeliverableArtifactBlob(w, r)
	case "/v1/workspace/deliverable/blob":
		s.handleDeliverableBlob(w, r)
	case "/v1/workspace/deliverables/milestone":
		s.handleDeliverableMilestone(w, r)
	case "/v1/workspace/artifacts":
		s.handleWorkspaceArtifacts(w, r)
	case "/v1/workspace/artifact/read":
		s.handleWorkspaceArtifactRead(w, r)
	case "/v1/workspace/artifact/upload":
		s.handleWorkspaceArtifactUpload(w, r)
	case "/v1/workspace/snapshots":
		s.handleWorkspaceSnapshots(w, r)
	case "/v1/workspace/snapshot/diff":
		s.handleWorkspaceSnapshotDiff(w, r)
	case "/v1/quota":
		s.handleQuota(w, r)
	case "/v1/quota/sources/save":
		s.handleQuotaSourceSave(w, r)
	case "/v1/quota/sources/delete":
		s.handleQuotaSourceDelete(w, r)
	case "/v1/quota/sources/test":
		s.handleQuotaSourceTest(w, r)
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
	var req struct {
		PreviousToken string `json:"previous_token"`
	}
	if !s.decodePairJSON(w, r, &req) {
		return
	}
	if req.PreviousToken != "" && ValidateSessionToken(req.PreviousToken) != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	token, consumed, err := s.pairing.consumeFrom(code, s.peerID(r), req.PreviousToken)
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

func (s *Server) handleLANPair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	peer := s.peerID(r)
	if s.pairing == nil || s.lanAuth == nil {
		s.unauthorized(w)
		return
	}
	if !s.lanLimiter.allow(peer) {
		writeError(w, http.StatusTooManyRequests, "too many attempts")
		return
	}
	var req struct {
		Password      string `json:"password"`
		PreviousToken string `json:"previous_token"`
	}
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if req.PreviousToken != "" && ValidateSessionToken(req.PreviousToken) != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if !s.lanAuth.Verify(req.Password) {
		s.lanLimiter.fail(peer)
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	s.lanLimiter.reset(peer)
	token, err := s.pairing.IssueSessionWithPrevious(peer, req.PreviousToken)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, pairResponse{Token: token})
}

func (s *Server) peerID(r *http.Request) string {
	if peer, ok := relay.TrustedPeer(r.Context()); ok && peer != "" {
		return peer
	}
	if ip, ok := remoteIP(r.RemoteAddr); ok {
		return ip.String()
	}
	return "unknown"
}

func remoteIP(addr string) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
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

func (s *Server) callSendMessage(r *http.Request, channelID, topicID, text string, images []Image, replyTo int64) error {
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	return s.backend.SendMessage(ctx, channelID, topicID, text, images, replyTo)
}

func (s *Server) handleGroups(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.groups")); err != nil {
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
		members := make([]Member, 0, len(ch.Members))
		for _, m := range ch.Members {
			members = append(members, Member{
				ProfileID: m.ProfileID,
				Avatar:    m.Avatar,
				ID:        m.ID,
				Handle:    m.Handle,
				Name:      m.Name,
				Remote:    m.Remote,
				AgentKind: m.AgentKind,
				Model:     m.Model,
				Enabled:   m.Enabled,
			})
		}
		out = append(out, Group{
			Avatar:      ch.Avatar,
			ID:          ch.ID,
			Kind:        normalizeChannelKind(ch.Kind),
			Pinned:      ch.Pinned,
			HiddenInAll: ch.HiddenInAll,
			Name:        ch.Name,
			CreatedAt:   ch.CreatedAt,
			UpdatedAt:   ch.UpdatedAt,
			Members:     members,
		})
	}
	if r.URL.Path == "/v1/inbox" || r.URL.Path == "/inbox" {
		s.writeInbox(w, r, channels, out)
		return
	}
	writeJSON(w, http.StatusOK, groupsResponse{Groups: out})
}

func (s *Server) handleTopics(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.topics"))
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
	if ch.ID != groupID {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, topicsResponse{Topics: publicTopics(ch)})
}

func publicTopics(ch ChannelInfo) []Topic {
	topics := make([]Topic, 0, len(ch.Topics))
	for _, t := range ch.Topics {
		topics = append(topics, Topic{
			ID:          t.ID,
			Title:       t.Title,
			Kind:        t.Kind,
			Status:      t.Status,
			IsMain:      t.IsMain,
			ParentMsgID: t.ParentMsgID,
			DoneMeans:   t.DoneMeans,
			VerifyState: t.VerifyState,
			CreatedAt:   t.CreatedAt,
			UpdatedAt:   t.UpdatedAt,
		})
	}
	return topics
}

func (s *Server) handleCreateTopic(w http.ResponseWriter, r *http.Request) {
	s.handleCreateTopicWithOptions(w, r)
}

func (s *Server) handleHideChannel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req hideChannelRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) {
		writeError(w, http.StatusBadRequest, "invalid group_id")
		return
	}
	if req.Hidden == nil {
		writeError(w, http.StatusBadRequest, "invalid hidden")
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
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := s.backend.SetChannelHiddenInAll(ctx, req.GroupID, *req.Hidden); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleTopicStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req topicStatusRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if req.Status != "open" && req.Status != "resolved" {
		writeError(w, http.StatusBadRequest, "invalid status")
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
	var target TopicInfo
	found := false
	for _, t := range ch.Topics {
		if t.ID == req.TopicID {
			target, found = t, true
			break
		}
	}
	if !found {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if target.IsMain {
		writeError(w, http.StatusBadRequest, "main topic cannot change status")
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	if err := s.backend.SetTopicStatus(ctx, req.TopicID, req.Status); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.messages"))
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
	if part, ok := q["part"]; ok {
		if before != 0 || !validID(part) {
			writeError(w, http.StatusBadRequest, "invalid continuation")
			return
		}
		backend, ok := s.backend.(interface {
			messagePart(context.Context, string, string) (textPart, error)
		})
		if !ok {
			writeBackendError(w, ErrUnavailable)
			return
		}
		ctx, cancel := s.upstreamContext(r)
		defer cancel()
		data, err := backend.messagePart(ctx, topicID, part)
		if err != nil {
			writeBackendError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, data)
		return
	}
	page, err := s.callPageMessages(r, topicID, before)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	messages := make([]Message, 0, len(page.Messages))
	for _, m := range page.Messages {
		messages = append(messages, Message{
			SenderID:          m.SenderID,
			ID:                m.ID,
			Sender:            m.Sender,
			SenderRemote:      m.SenderRemote,
			Kind:              m.Kind,
			Text:              m.Text,
			ProgressText:      m.ProgressText,
			Status:            m.Status,
			Editable:          m.Editable,
			Retryable:         m.Retryable,
			Deletable:         m.Deletable,
			CreatedAt:         m.CreatedAt,
			ToolNames:         m.ToolNames,
			Tools:             m.Tools,
			ToolCount:         m.ToolCount,
			InputReceipts:     m.InputReceipts,
			InputReceiptCount: m.InputReceiptCount,
			ToolIssueCount:    m.ToolIssueCount,
			Images:            m.Images,
			Mentions:          m.Mentions,
			TriggerID:         m.TriggerID,
			DurationMs:        m.DurationMs,
			WorkAction:        m.WorkAction,
			DispatchMode:      m.DispatchMode,
			Hop:               m.Hop,
			Context:           m.Context,
		})
	}
	writeJSON(w, http.StatusOK, messagesResponse{Messages: messages, HasMore: page.HasMore, Split: page.Split, NextPart: page.NextPart})
}

func (s *Server) handleMessageTools(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.tools"))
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
	messageID, err := parsePositiveInt64(q["message_id"])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid message_id")
		return
	}
	var before int64
	if raw, ok := q["before"]; ok {
		before, err = parsePositiveInt64(raw)
		if err != nil || before > int64(^uint32(0)) {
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
	backend, ok := s.backend.(interface {
		PageMessageTools(context.Context, string, int64, int) (MessageToolPage, error)
	})
	if !ok {
		writeBackendError(w, ErrUnavailable)
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	page, err := backend.PageMessageTools(ctx, topicID, messageID, int(before))
	if err != nil {
		writeBackendError(w, err)
		return
	}
	tools := page.Tools
	if tools == nil {
		tools = []Tool{}
	}
	writeJSON(w, http.StatusOK, toolPageResponse{
		Tools:   tools,
		Total:   page.Total,
		Start:   page.Start,
		HasMore: page.HasMore,
	})
}

func (s *Server) handleFilePreview(w http.ResponseWriter, r *http.Request) {
	q, err := parseQuery(r.URL.RawQuery, mobileQueryFields("mobile.file.preview"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	channelID := q["channel_id"]
	if !validID(channelID) {
		writeError(w, http.StatusBadRequest, "invalid channel_id")
		return
	}
	messageID, err := parsePositiveInt64(q["message_id"])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid message_id")
		return
	}
	rawPath := q["path"]
	if rawPath == "" || len(rawPath) > maxFilePreviewPath || !utf8.ValidString(rawPath) ||
		strings.IndexFunc(rawPath, unicode.IsControl) >= 0 {
		writeError(w, http.StatusBadRequest, "invalid path")
		return
	}
	req := FilePreviewRequest{
		ChannelID: channelID,
		MessageID: messageID,
		Path:      rawPath,
	}
	if rawTopic, ok := q["topic_id"]; ok {
		if !validID(rawTopic) {
			writeError(w, http.StatusBadRequest, "invalid topic_id")
			return
		}
		req.TopicID = rawTopic
	}
	parseLine := func(raw string) (int, bool) {
		n, err := parsePositiveInt64(raw)
		if err != nil || n > maxFilePreviewLine {
			return 0, false
		}
		return int(n), true
	}
	if raw, ok := q["line"]; ok {
		line, ok := parseLine(raw)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid line")
			return
		}
		req.Line = line
	}
	if raw, ok := q["end_line"]; ok {
		endLine, ok := parseLine(raw)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid end_line")
			return
		}
		req.EndLine = endLine
	}
	if req.EndLine > 0 && req.Line > 0 && req.EndLine < req.Line {
		writeError(w, http.StatusBadRequest, "invalid line range")
		return
	}
	if raw, ok := q["offset"]; ok {
		offset, ok := parseLine(raw)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid offset")
			return
		}
		req.Offset = offset
	}
	ch, err := s.callGetChannel(r, channelID)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if ch.ID != channelID {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if req.TopicID != "" && !channelHasTopic(ch, req.TopicID) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	ctx, cancel := s.upstreamContext(r)
	defer cancel()
	preview, err := s.backend.FilePreview(ctx, req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	s.writeFilePreview(w, preview)
}

func (s *Server) writeFilePreview(w http.ResponseWriter, preview FilePreview) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(preview); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if buf.Len() > maxFilePreviewBytes {
		writeError(w, http.StatusBadGateway, "preview exceeds limit")
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	if _, err := parseQuery(r.URL.RawQuery, map[string]bool{}); err != nil {
		writeError(w, http.StatusBadRequest, "invalid query")
		return
	}
	var req sendMessageRequest
	if !s.decodeSendJSON(w, r, &req) {
		return
	}
	if !validID(req.GroupID) || !validID(req.TopicID) {
		writeError(w, http.StatusBadRequest, "invalid group_id or topic_id")
		return
	}
	if len(req.Text) > s.maxTextBytes || !utf8.ValidString(req.Text) ||
		(strings.TrimSpace(req.Text) == "" && len(req.Images) == 0) {
		writeError(w, http.StatusBadRequest, "invalid text")
		return
	}
	if req.ReplyTo < 0 {
		writeError(w, http.StatusBadRequest, "invalid reply_to")
		return
	}
	images, ok := validateSendImages(req.Images)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid images")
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
	if err := s.callSendMessage(r, req.GroupID, req.TopicID, req.Text, images, req.ReplyTo); err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

func validateSendImages(raw []Image) ([]Image, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if len(raw) > maxSendImages {
		return nil, false
	}
	out := make([]Image, 0, len(raw))
	totalDecoded := 0
	for _, img := range raw {
		mime := strings.ToLower(strings.TrimSpace(img.MimeType))
		switch mime {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
		default:
			return nil, false
		}
		data := img.Data
		if data == "" {
			return nil, false
		}
		decoded, err := base64.StdEncoding.DecodeString(data)
		if err != nil || len(decoded) == 0 || base64.StdEncoding.EncodeToString(decoded) != data {
			return nil, false
		}
		totalDecoded += len(decoded)
		if totalDecoded > maxSendDecodedImages {
			return nil, false
		}
		out = append(out, Image{MimeType: mime, Data: data})
	}
	return out, true
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return s.decodeJSONBodyLimit(w, r, dst, false, s.maxBodyBytes)
}

func (s *Server) decodeSendJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return s.decodeJSONBodyLimit(w, r, dst, false, s.maxSendBodyBytes)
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
	return s.decodeJSONBodyLimit(w, r, dst, true, s.maxBodyBytes)
}

func (s *Server) decodeJSONBodyLimit(w http.ResponseWriter, r *http.Request, dst any, requireObject bool, limit int64) bool {
	if !requireObject {
		if ct := r.Header.Get("Content-Type"); ct != "" {
			mediaType, _, err := mime.ParseMediaType(ct)
			if err != nil || mediaType != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
				return false
			}
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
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
	case errors.Is(err, ErrUnauthorized):
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "unauthorized")
	case errors.Is(err, ErrForbiddenScope):
		writeError(w, http.StatusForbidden, "forbidden_scope")
	case errors.Is(err, ErrLocalOnly):
		writeError(w, http.StatusForbidden, "local_only")
	case errors.Is(err, ErrConflict):
		writeError(w, http.StatusConflict, "conflict")
	case errors.Is(err, ErrInProgress):
		writeError(w, http.StatusConflict, "in_progress")
	case errors.Is(err, ErrPayloadTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large")
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, ErrHandleImmutable):
		writeError(w, http.StatusBadRequest, "handle is immutable")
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
