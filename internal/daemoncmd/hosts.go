package daemoncmd

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/hostrouter"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/rpc"
	"github.com/codebay-labs/codebay-go/internal/settings"
)

// hostService adapts the daemon host router to the RPC layer. It implements
// rpc.HostCaller so HostRouteMiddleware can forward host-routed methods to the
// remote daemon selected by params.host, and it forwards host.* events to the
// daemon broadcast bus.
type hostService struct {
	router    *hostrouter.Router
	broadcast func(kind string, payload any)
}

// CallHost implements rpc.HostCaller.
func (s *hostService) CallHost(ctx context.Context, host, method string, params json.RawMessage) (json.RawMessage, error) {
	if s == nil || s.router == nil {
		return nil, &protocol.Error{
			Code:    protocol.CodeHostUnavailable,
			Message: "host router is unavailable",
			Data:    map[string]any{"reason": "not_configured"},
		}
	}
	return s.router.CallHost(ctx, host, method, params)
}

// newHostRouter builds the router used by the daemon. Tests replace it to
// inject a fake remote transport without touching SSH or the network.
var newHostRouter = hostrouter.New

// newHostService builds the daemon host router. The channel callbacks read
// h.channels lazily because the channels service is created after the router.
func newHostService(h *handler, settingsStore *settings.Store, projectStore *projects.Store) *hostService {
	svc := &hostService{broadcast: h.broadcast}
	opts := hostrouter.Options{
		Settings: settingsStore,
		OnEvent: func(kind string, payload any) {
			if ch := h.channels; ch != nil {
				ch.OnAgentEvent(kind, payload)
			}
		},
		OnTool: func(remote string, ticket channelmcp.Ticket, call channelmcp.Call) channelmcp.Result {
			ch := h.channels
			if ch == nil || ch.Hub() == nil {
				return channelmcp.Result{Error: "channels service is unavailable"}
			}
			return ch.Hub().ChannelTool(remote, ticket, call)
		},
		OnInputChanged: func(topicID string) {
			if ch := h.channels; ch != nil {
				ch.NotifyTopic(topicID)
			}
		},
		OnHostEvent: func(kind string, payload any) {
			if svc.broadcast != nil {
				svc.broadcast(kind, payload)
			}
		},
		KnownHosts: func() []string {
			return h.knownHostInventory(settingsStore, projectStore)
		},
	}
	svc.router = newHostRouter(opts)
	return svc
}

// knownHostInventory gathers SSH hosts from settings, project records and
// channel members. Only validated hosts come back from KnownHostSet.
func (h *handler) knownHostInventory(settingsStore *settings.Store, projectStore *projects.Store) []string {
	src := hostrouter.HostSources{}
	if settingsStore != nil {
		if doc, err := settingsStore.Load(); err == nil {
			src.Settings = doc.Values
		}
	}
	if projectStore != nil {
		if list, err := projectStore.Load(); err == nil {
			for _, p := range list {
				if strings.TrimSpace(p.Remote) != "" {
					src.ProjectRemotes = append(src.ProjectRemotes, p.Remote)
				}
			}
		}
	}
	if ch := h.channels; ch != nil && ch.Store() != nil {
		if list, err := ch.Store().ListChannels(); err == nil {
			for _, channel := range list {
				members, err := ch.Store().ListMembers(channel.ID)
				if err != nil {
					continue
				}
				for _, m := range members {
					if strings.TrimSpace(m.Remote) != "" {
						src.ChannelRemotes = append(src.ChannelRemotes, m.Remote)
					}
				}
			}
		}
	}
	known, _ := hostrouter.KnownHostSet(src)
	return known
}

func decodeHostParams(raw json.RawMessage, out any) error {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return protocol.Errorf(protocol.CodeInvalidParams, "params are required")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return protocol.Errorf(protocol.CodeInvalidParams, "malformed params: %v", err)
	}
	return nil
}

func (h *handler) hostRouter() (*hostService, error) {
	if h.hosts == nil || h.hosts.router == nil {
		return nil, &protocol.Error{
			Code:    protocol.CodeHostUnavailable,
			Message: "host router is unavailable",
			Data:    map[string]any{"reason": "not_configured"},
		}
	}
	return h.hosts, nil
}

// registerHostRPCs registers the local-only hosts.* management surface.
func (h *handler) registerHostRPCs() {
	h.rpc.RegisterWithMeta(protocol.MethodHostsConnect, rpc.LocalOnlyMeta(true, false), h.hostsConnect)
	h.rpc.RegisterWithMeta(protocol.MethodHostsRetry, rpc.LocalOnlyMeta(true, false), h.hostsRetry)
	h.rpc.RegisterWithMeta(protocol.MethodHostsDisconnect, rpc.LocalOnlyMeta(true, true), h.hostsDisconnect)
	h.rpc.RegisterWithMeta(protocol.MethodHostsProbe, rpc.LocalOnlyMeta(false, true), h.hostsProbe)
	h.rpc.RegisterWithMeta(protocol.MethodHostsSetPassword, rpc.LocalOnlyMeta(true, false), h.hostsSetPassword)
	h.rpc.RegisterWithMeta(protocol.MethodHostsCancelPassword, rpc.LocalOnlyMeta(true, true), h.hostsCancelPassword)
	h.rpc.RegisterWithMeta(protocol.MethodHostsList, rpc.LocalOnlyMeta(false, true), h.hostsList)
	h.rpc.RegisterWithMeta(protocol.MethodHostsStatus, rpc.LocalOnlyMeta(false, true), h.hostsStatus)
	h.rpc.RegisterWithMeta(protocol.MethodHostsLog, rpc.LocalOnlyMeta(false, true), h.hostsLog)
}

func (h *handler) hostsConnect(ctx context.Context, raw json.RawMessage) (any, error) {
	svc, err := h.hostRouter()
	if err != nil {
		return nil, err
	}
	var p protocol.HostsConnectParams
	if err := decodeHostParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Host) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "host is required")
	}
	return svc.router.Connect(ctx, p.Host)
}

func (h *handler) hostsRetry(ctx context.Context, raw json.RawMessage) (any, error) {
	svc, err := h.hostRouter()
	if err != nil {
		return nil, err
	}
	var p protocol.HostsConnectParams
	if err := decodeHostParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Host) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "host is required")
	}
	return svc.router.Retry(ctx, p.Host)
}

func (h *handler) hostsDisconnect(_ context.Context, raw json.RawMessage) (any, error) {
	svc, err := h.hostRouter()
	if err != nil {
		return nil, err
	}
	var p protocol.HostsHostParams
	if err := decodeHostParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Host) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "host is required")
	}
	return svc.router.Disconnect(p.Host)
}

func (h *handler) hostsProbe(ctx context.Context, raw json.RawMessage) (any, error) {
	svc, err := h.hostRouter()
	if err != nil {
		return nil, err
	}
	var p protocol.HostsHostParams
	if err := decodeHostParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Host) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "host is required")
	}
	return svc.router.Probe(ctx, p.Host)
}

func (h *handler) hostsSetPassword(ctx context.Context, raw json.RawMessage) (any, error) {
	svc, err := h.hostRouter()
	if err != nil {
		return nil, err
	}
	var p protocol.HostsSetPasswordParams
	if err := decodeHostParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Host) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "host is required")
	}
	if strings.TrimSpace(p.ChallengeID) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "challenge_id is required")
	}
	if p.Password == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "password is required")
	}
	return svc.router.SetPassword(ctx, p.Host, p.ChallengeID, p.Password, p.Remember)
}

func (h *handler) hostsCancelPassword(_ context.Context, raw json.RawMessage) (any, error) {
	svc, err := h.hostRouter()
	if err != nil {
		return nil, err
	}
	var p protocol.HostsCancelPasswordParams
	if err := decodeHostParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Host) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "host is required")
	}
	if strings.TrimSpace(p.ChallengeID) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "challenge_id is required")
	}
	return svc.router.CancelPassword(p.Host, p.ChallengeID)
}

func (h *handler) hostsList(_ context.Context, raw json.RawMessage) (any, error) {
	svc, err := h.hostRouter()
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 && strings.TrimSpace(string(raw)) != "null" && strings.TrimSpace(string(raw)) != "{}" {
		var ignored protocol.HostsHostParams
		if err := decodeHostParams(raw, &ignored); err != nil {
			return nil, err
		}
	}
	hosts := svc.router.List()
	if hosts == nil {
		hosts = []protocol.HostStatus{}
	}
	return protocol.HostsListResult{Hosts: hosts}, nil
}

func (h *handler) hostsStatus(_ context.Context, raw json.RawMessage) (any, error) {
	svc, err := h.hostRouter()
	if err != nil {
		return nil, err
	}
	var p protocol.HostsHostParams
	if err := decodeHostParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Host) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "host is required")
	}
	return svc.router.StatusOf(p.Host)
}

func (h *handler) hostsLog(_ context.Context, raw json.RawMessage) (any, error) {
	svc, err := h.hostRouter()
	if err != nil {
		return nil, err
	}
	var p protocol.HostsHostParams
	if err := decodeHostParams(raw, &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Host) == "" {
		return nil, protocol.Errorf(protocol.CodeInvalidParams, "host is required")
	}
	return svc.router.Log(p.Host, p.Tail)
}
