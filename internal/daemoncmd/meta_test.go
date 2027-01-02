package daemoncmd

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/daemon"
	"github.com/codebay-labs/codebay-go/internal/diffnotes"
	"github.com/codebay-labs/codebay-go/internal/indexdb"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/settings"
	"github.com/codebay-labs/codebay-go/internal/tabs"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

func newMetaTestHandler(t *testing.T) *handler {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)

	index, err := indexdb.Open(filepath.Join(dir, "session-index.sqlite"))
	if err != nil {
		t.Fatalf("open index: %v", err)
	}
	t.Cleanup(func() { _ = index.Close() })

	h := newHandler(
		daemon.NewRegistry(nil),
		nil,
		index,
		projects.Open(filepath.Join(dir, "projects.json")),
		tabs.Open(filepath.Join(dir, "terminal-tabs.json")),
		workspace.Open(filepath.Join(dir, "workspace-state.json")),
		diffnotes.Open(filepath.Join(dir, "diff-notes.json")),
		settings.Open(filepath.Join(dir, "settings.json")),
	)
	t.Cleanup(func() {
		if h.idem != nil {
			_ = h.idem.Close()
		}
		if h.quota != nil {
			_ = h.quota.Close()
		}
		if h.remoteCache != nil {
			_ = h.remoteCache.Close()
		}
	})
	return h
}

// TestNewHandlerFailsClosedWithoutIdempotencyLedger verifies that daemon startup
// refuses to run when the write idempotency database cannot be opened, instead
// of silently accepting paired mutating writes without dedupe.
func TestNewHandlerFailsClosedWithoutIdempotencyLedger(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEBAY_DATA_DIR", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	if err := os.MkdirAll(paths.RPCIdempotencyDB(), 0o755); err != nil {
		t.Fatalf("create blocking directory: %v", err)
	}
	index, err := indexdb.Open(filepath.Join(dir, "session-index.sqlite"))
	if err != nil {
		t.Fatalf("open index: %v", err)
	}
	t.Cleanup(func() { _ = index.Close() })

	h := newHandler(
		daemon.NewRegistry(nil),
		nil,
		index,
		projects.Open(filepath.Join(dir, "projects.json")),
		tabs.Open(filepath.Join(dir, "terminal-tabs.json")),
		workspace.Open(filepath.Join(dir, "workspace-state.json")),
		diffnotes.Open(filepath.Join(dir, "diff-notes.json")),
		settings.Open(filepath.Join(dir, "settings.json")),
	)
	t.Cleanup(func() {
		if h.quota != nil {
			_ = h.quota.Close()
		}
		if h.remoteCache != nil {
			_ = h.remoteCache.Close()
		}
	})
	if h.idem != nil {
		t.Fatal("idempotency store must stay nil when open fails")
	}
	if h.metaErr == nil || !strings.Contains(h.metaErr.Error(), "idempotency") {
		t.Fatalf("metaErr = %v, want idempotency startup failure", h.metaErr)
	}
}

// TestNewHandlerDeclaresAllMethodMeta guards the fail-closed registry against
// a daemon RPC being added without explicit metadata. newHandler sets metaErr
// from ValidateAllMeta; every method must declare scopes or be local/public.
func TestNewHandlerDeclaresAllMethodMeta(t *testing.T) {
	h := newMetaTestHandler(t)
	if h.metaErr != nil {
		t.Fatalf("ValidateAllMeta() = %v, want nil", h.metaErr)
	}
	if err := h.rpc.ValidateAllMeta(); err != nil {
		t.Fatalf("ValidateAllMeta() = %v, want nil", err)
	}
	methods := h.rpc.Methods()
	if len(methods) < 50 {
		t.Fatalf("registered daemon methods = %d, expected the full daemon surface", len(methods))
	}
	var localOnly, public, scoped int
	var publicMethods []string
	for _, method := range methods {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok || !meta.Declared {
			t.Fatalf("method %q is missing declared metadata", method)
		}
		switch {
		case meta.Public:
			public++
			publicMethods = append(publicMethods, method)
		case meta.LocalOnly:
			localOnly++
		default:
			scoped++
		}
	}
	sort.Strings(publicMethods)
	// events.poll (also the WS events.subscribe transport) authenticates the
	// caller but applies EventVisibleTo per event, so devices with a narrow
	// independent scope can still subscribe to their own visible events.
	wantPublic := []string{"describe", protocol.MethodDaemonDescribe, protocol.MethodPing, protocol.MethodVersion, "events.poll"}
	sort.Strings(wantPublic)
	if !reflect.DeepEqual(publicMethods, wantPublic) {
		t.Fatalf("public methods = %v, want exactly %v", publicMethods, wantPublic)
	}
	t.Logf("validated %d daemon RPC methods: local_only=%d public=%d scoped=%d", len(methods), localOnly, public, scoped)
}

func TestHighRiskMethodMetadata(t *testing.T) {
	h := newMetaTestHandler(t)
	if meta, ok := h.rpc.MethodMeta("mobile.mesh"); !ok || meta.Mutating || meta.Public || !reflect.DeepEqual(meta.RequiredScopes, []string{protocol.ScopeChatRead}) {
		t.Fatalf("mobile.mesh metadata: %+v", meta)
	}

	// Subscriptions stay open to every authenticated caller; per-event
	// EventVisibleTo filtering keeps narrow-scope devices limited to their
	// own events.
	pollMeta, ok := h.rpc.MethodMeta("events.poll")
	if !ok || !pollMeta.Public || pollMeta.LocalOnly || pollMeta.Mutating || !pollMeta.Idempotent ||
		len(pollMeta.RequiredScopes) != 0 || len(pollMeta.AnyOfScopes) != 0 {
		t.Fatalf("events.poll metadata = %+v, want Public non-local idempotent read with no scopes", pollMeta)
	}

	localOnly := []string{
		protocol.MethodMeshGrants, protocol.MethodMeshPrepare, protocol.MethodMeshInstall, protocol.MethodMeshExchange, protocol.MethodMeshStatus, protocol.MethodMeshTopology,
		channelmcp.Method,
		protocol.MethodAgentAutoApprove,
		protocol.MethodAgentSetPolicies,
		protocol.MethodAgentStart,
		protocol.MethodAgentPrompt,
		protocol.MethodAgentQueue,
		protocol.MethodAgentSteer,
		protocol.MethodAgentSetConfig,
		protocol.MethodAgentRevert,
		protocol.MethodProjectsAdd,
		protocol.MethodProjectsRemove,
		protocol.MethodProjectsRename,
		protocol.MethodProjectsRelocate,
		protocol.MethodProjectsTouch,
		protocol.MethodProjectsSetGroup,
		protocol.MethodProjectsSetRemote,
		protocol.MethodProjectsSetSharing,
		protocol.MethodProjectsSetGitRepos,
		protocol.MethodTabsSave,
		protocol.MethodTabsReorder,
		protocol.MethodTabsRemoveWorkspace,
		protocol.MethodWorkspaceGet,
		protocol.MethodWorkspaceSave,
		protocol.MethodDiffnotesList,
		protocol.MethodDiffnotesAdd,
		protocol.MethodDiffnotesDelete,
		protocol.MethodDiffnotesClear,
		protocol.MethodChannelsPolicyAdd,
		protocol.MethodChannelsPolicyUpdate,
		protocol.MethodChannelsPolicyRemove,
		protocol.MethodChannelsKnownSessions,
		protocol.MethodChannelsInputReceipts,
		protocol.MethodChannelsTopicMemberState,
		protocol.MethodChannelsTopicSetVerify,
		protocol.MethodChannelsTopicPostSystemNote,
		protocol.MethodAgentCatalogSave,
		// Transitional Phase-2 desktop-only cache RPCs never leave local IPC.
		protocol.MethodCacheGet,
		protocol.MethodCachePut,
		protocol.MethodCacheDelete,
		protocol.MethodCacheDeletePrefix,
		// AI capability entry points stay on the local IPC plane.
		protocol.MethodAIComplete,
		protocol.MethodAIKeyStatus,
		protocol.MethodAIKeySet,
		protocol.MethodAICompletion,
		protocol.MethodAIInlineEdit,
	}
	for _, method := range localOnly {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok {
			t.Fatalf("method %q is not registered", method)
		}
		if !meta.LocalOnly || meta.Public || len(meta.RequiredScopes) != 0 {
			t.Fatalf("method %q metadata = %+v, want LocalOnly with no scopes", method, meta)
		}
	}
	// A paired device must be rejected for every AI method with local_only.
	for _, method := range aiMethodNames() {
		res := callTestRPC(t, h, pairedRPCContext("dev-ai", 1, protocol.DefaultMobileScopes()...), method, map[string]any{})
		wantProtocolError(t, res, protocol.CodeLocalOnly)
	}

	// These limits remain paired-device reachable with runtime:control.
	for _, method := range []string{
		protocol.MethodAgentApprove,
		protocol.MethodAgentCancel,
		protocol.MethodAgentClose,
		protocol.MethodAgentElicit,
	} {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok || meta.LocalOnly || meta.Public || !reflect.DeepEqual(meta.RequiredScopes, []string{protocol.ScopeRuntimeControl}) {
			t.Fatalf("method %q metadata = %+v, want scoped runtime:control", method, meta)
		}
	}
	for _, method := range []string{
		protocol.MethodAgentList,
		protocol.MethodAgentPendingPerm,
		protocol.MethodAgentStderr,
		protocol.MethodAgentTurnDiff,
		protocol.MethodAgentCatalogGet,
	} {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok || meta.LocalOnly || meta.Public || !reflect.DeepEqual(meta.RequiredScopes, []string{protocol.ScopeRuntimeRead}) {
			t.Fatalf("method %q metadata = %+v, want scoped runtime:read", method, meta)
		}
	}
	optionsMeta, ok := h.rpc.MethodMeta(protocol.MethodAgentOptions)
	if !ok || optionsMeta.Public || optionsMeta.LocalOnly ||
		!reflect.DeepEqual(optionsMeta.RequiredScopes, []string{protocol.ScopeWorkspaceRead, protocol.ScopeRuntimeRead}) {
		t.Fatalf("agent.options metadata = %+v, want scoped workspace:read AND runtime:read", optionsMeta)
	}

	for _, method := range []string{"session.poll", "session.threshold"} {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok || meta.LocalOnly || meta.Public || !reflect.DeepEqual(meta.RequiredScopes, []string{protocol.ScopeTerminalUse}) {
			t.Fatalf("method %q metadata = %+v, want scoped terminal:use", method, meta)
		}
	}
	skillsMeta, ok := h.rpc.MethodMeta(protocol.MethodSkillsList)
	if !ok || skillsMeta.Public || skillsMeta.LocalOnly || !reflect.DeepEqual(skillsMeta.RequiredScopes, []string{protocol.ScopeWorkspaceRead}) {
		t.Fatalf("skills.list metadata = %+v, want scoped workspace:read", skillsMeta)
	}
	topicCreate, ok := h.rpc.MethodMeta(protocol.MethodChannelsTopicCreate)
	if !ok || topicCreate.LocalOnly || topicCreate.Public || !reflect.DeepEqual(topicCreate.RequiredScopes, []string{protocol.ScopeChatSend}) {
		t.Fatalf("channels.topic.create metadata = %+v, want scoped chat:send", topicCreate)
	}
	for _, method := range []string{
		protocol.MethodChannelsTopicUpdate,
		protocol.MethodChannelsTopicSetStatus,
		protocol.MethodChannelsTopicDelete,
		protocol.MethodChannelsTopicClear,
	} {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok || meta.LocalOnly || meta.Public || !reflect.DeepEqual(meta.RequiredScopes, []string{protocol.ScopeRuntimeControl}) {
			t.Fatalf("method %q metadata = %+v, want scoped runtime:control", method, meta)
		}
	}
	for _, method := range []string{
		protocol.MethodChannelsSetAvatar,
		protocol.MethodChannelsSetPinned,
		protocol.MethodChannelsKnowledgeSaveMessage,
	} {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok || meta.LocalOnly || meta.Public || !reflect.DeepEqual(meta.RequiredScopes, []string{protocol.ScopeRuntimeControl}) {
			t.Fatalf("method %q metadata = %+v, want scoped runtime:control", method, meta)
		}
	}
	for _, method := range []string{
		protocol.MethodChannelsChannelPreviews,
		protocol.MethodChannelsTopicGet,
		protocol.MethodChannelsTopicState,
		protocol.MethodChannelsThreadSummaries,
		protocol.MethodChannelsMessagesGet,
		protocol.MethodChannelsMessagesSearchIDs,
		protocol.MethodChannelsEditPreview,
		protocol.MethodChannelsKnowledgeSavedIDs,
		protocol.MethodChannelsKnowledgeList,
		protocol.MethodChannelsKnowledgeSearch,
	} {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok || meta.LocalOnly || meta.Public || !reflect.DeepEqual(meta.RequiredScopes, []string{protocol.ScopeChatRead}) {
			t.Fatalf("method %q metadata = %+v, want scoped chat:read", method, meta)
		}
	}
	for _, method := range []string{
		protocol.MethodChannelsTopicDefault,
		protocol.MethodChannelsThreadOpen,
	} {
		meta, ok := h.rpc.MethodMeta(method)
		if !ok || meta.LocalOnly || meta.Public || !reflect.DeepEqual(meta.RequiredScopes, []string{protocol.ScopeChatSend}) {
			t.Fatalf("method %q metadata = %+v, want scoped chat:send", method, meta)
		}
	}
	memberGetMeta, ok := h.rpc.MethodMeta(protocol.MethodChannelsMemberGet)
	if !ok || memberGetMeta.LocalOnly || memberGetMeta.Public || !reflect.DeepEqual(memberGetMeta.RequiredScopes, []string{protocol.ScopeMembersRead}) {
		t.Fatalf("channels.member.get metadata = %+v, want scoped members:read", memberGetMeta)
	}
	profilesGetMeta, ok := h.rpc.MethodMeta(protocol.MethodChannelsProfilesGet)
	if !ok || profilesGetMeta.LocalOnly || profilesGetMeta.Public || !reflect.DeepEqual(profilesGetMeta.RequiredScopes, []string{protocol.ScopeProfilesRead}) {
		t.Fatalf("channels.profiles.get metadata = %+v, want scoped profiles:read", profilesGetMeta)
	}
}

func TestNewHandlerGeneratesFreshInstanceID(t *testing.T) {
	first := newMetaTestHandler(t)
	second := newMetaTestHandler(t)
	for name, id := range map[string]string{"first": first.instanceID, "second": second.instanceID} {
		if len(id) != 32 {
			t.Fatalf("%s instance id %q length = %d, want 32", name, id, len(id))
		}
		for _, r := range id {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
				t.Fatalf("%s instance id %q is not lowercase hex", name, id)
			}
		}
	}
	if first.instanceID == second.instanceID {
		t.Fatalf("two daemon handlers reused instance id %q", first.instanceID)
	}
}
