package protocol

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestStandardErrorCodesContract(t *testing.T) {
	codes := StandardErrorCodes()
	if len(codes) != 12 {
		t.Fatalf("standard error codes = %d, want 12: %v", len(codes), codes)
	}
	required := []string{
		CodeInvalidParams, CodeUnauthorized, CodeForbiddenScope, CodeLocalOnly,
		CodeNotFound, CodeConflict, CodeIdempotencyConflict, CodeInProgress,
		CodeResyncRequired, CodePayloadTooLarge, CodeHostUnavailable, CodeInternal,
	}
	for _, code := range required {
		if !IsStandardErrorCode(code) {
			t.Fatalf("standard enum is missing %q", code)
		}
		found := false
		for _, listed := range codes {
			if listed == code {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("StandardErrorCodes() missing %q", code)
		}
	}
	// Legacy v1 codes stay exported for compatibility but are not part of the
	// canonical 12-code enum.
	for _, legacy := range []string{CodeInvalidRequest, CodeMethodNotFound, CodeBusy, CodeTimeout} {
		if legacy == "" {
			t.Fatal("legacy code must stay exported")
		}
		if IsStandardErrorCode(legacy) {
			t.Fatalf("legacy code %q must not be in the canonical enum", legacy)
		}
	}
	if IsStandardErrorCode("nope") {
		t.Fatal("unknown code reported as standard")
	}
}

func TestEventEnvelopeV2(t *testing.T) {
	raw, err := json.Marshal(map[string]any{"kind": "message", "reason": "message.created"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := EncodeEventRaw("0123456789abcdef0123456789abcdef", 9, EventChannelEvent, raw)
	if err != nil {
		t.Fatal(err)
	}
	var ev Event
	if err := json.Unmarshal(body, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Seq != 9 || ev.InstanceID != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("envelope identity = seq %d instance %q", ev.Seq, ev.InstanceID)
	}
	if ev.Type != EventChannelEvent || ev.Event != ev.Type {
		t.Fatalf("type=%q event=%q must both be %q", ev.Type, ev.Event, EventChannelEvent)
	}
	if ev.TS <= 0 {
		t.Fatalf("ts = %d, want unix millis", ev.TS)
	}
	if ev.Reason != EventReason("message.created") {
		t.Fatalf("reason = %q, want extracted payload reason", ev.Reason)
	}

	// Typed payloads also contribute their reason field.
	typed, err := EncodeEventWithInstance("inst", 3, "channel.event", map[string]any{"reason": "topic.updated"})
	if err != nil {
		t.Fatal(err)
	}
	var ev2 Event
	if err := json.Unmarshal(typed, &ev2); err != nil {
		t.Fatal(err)
	}
	if ev2.Reason != EventReason("topic.updated") {
		t.Fatalf("typed reason = %q", ev2.Reason)
	}

	// Legacy producers stay decodable via Type/Seq/Payload.
	legacy, err := EncodeEvent(4, EventCronChanged, map[string]any{"x": 1})
	if err != nil {
		t.Fatal(err)
	}
	var ev3 Event
	if err := json.Unmarshal(legacy, &ev3); err != nil {
		t.Fatal(err)
	}
	if ev3.Seq != 4 || ev3.Type != EventCronChanged || ev3.Event != EventCronChanged {
		t.Fatalf("legacy envelope = %+v", ev3)
	}
}

func TestNewInstanceIDIs128BitHexAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 64; i++ {
		id := NewInstanceID()
		if len(id) != 32 {
			t.Fatalf("instance id %q length = %d, want 32", id, len(id))
		}
		for _, r := range id {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
				t.Fatalf("instance id %q is not lowercase hex", id)
			}
		}
		if seen[id] {
			t.Fatalf("duplicate instance id %q", id)
		}
		seen[id] = true
	}
}

func TestDescribeResultNegotiationFields(t *testing.T) {
	body, err := json.Marshal(DescribeResult{
		Protocol:           2,
		ProtocolVersion:    ControlProtocolVersion,
		SchemaVersion:      ContractSchemaVersion,
		InstanceID:         "instance",
		GrantedScopes:      []string{ScopeLocalAdmin},
		MaxFrameBytes:      MaxFrameBytes,
		MinSupportedClient: MinSupportedClient,
	})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"protocol", "protocol_version", "schema_version", "instance_id",
		"granted_scopes", "max_frame_bytes", "min_supported_client",
		"capabilities", "methods", "events",
	} {
		if _, ok := got[key]; !ok {
			t.Fatalf("describe JSON missing %q: %s", key, body)
		}
	}
	if int(got["max_frame_bytes"].(float64)) != 4<<20 {
		t.Fatalf("max_frame_bytes = %v", got["max_frame_bytes"])
	}
	if got["schema_version"] != "2.0.0" || got["min_supported_client"] != "2.0.0" {
		t.Fatalf("schema negotiation = %v / %v", got["schema_version"], got["min_supported_client"])
	}
	if int(got["protocol_version"].(float64)) != 2 {
		t.Fatalf("protocol_version = %v", got["protocol_version"])
	}
}

func TestContractDTOsExcludeUIPrivateStateAndSecrets(t *testing.T) {
	deny := []string{
		"layout", "collapse", "collapsed", "scroll", "draft", "theme",
		"selected_tab", "selectedtab", "window", "panel", "sidebar",
		"api_key", "apikey", "secret", "password", "credential", "token",
		"cookie", "private_key", "raw_column", "raw_columns", "db_column",
	}
	for _, sample := range ContractDTOs() {
		typ := reflect.TypeOf(sample)
		if typ.Name() == "" || typ.Kind() != reflect.Struct {
			t.Fatalf("contract DTO %v must be a named struct", typ)
		}
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			if field.PkgPath != "" {
				continue
			}
			tag := field.Tag.Get("json")
			name := strings.Split(tag, ",")[0]
			lowerField := strings.ToLower(field.Name)
			lowerTag := strings.ToLower(name)
			for _, banned := range deny {
				if strings.Contains(lowerField, banned) || strings.Contains(lowerTag, banned) {
					t.Fatalf("%s.%s (%q) leaks UI-private state or secret term %q", typ.Name(), field.Name, name, banned)
				}
			}
			// Host-absolute paths and raw filesystem locations must never be
			// part of the cross-platform DTO whitelist.
			if lowerTag == "path" || strings.HasSuffix(lowerTag, "_path") || lowerTag == "dir" || lowerTag == "directory" {
				t.Fatalf("%s.%s (%q) exposes a host path", typ.Name(), field.Name, name)
			}
		}
	}
}

func TestExportContractSchema(t *testing.T) {
	schema := ExportContractSchema()
	if schema.SchemaVersion != ContractSchemaVersion || schema.ProtocolVersion != ControlProtocolVersion {
		t.Fatalf("schema header = %+v", schema)
	}
	if schema.MaxFrameBytes != 4<<20 {
		t.Fatalf("max frame bytes = %d", schema.MaxFrameBytes)
	}
	if len(schema.ErrorCodes) != 12 {
		t.Fatalf("schema error codes = %d, want 12", len(schema.ErrorCodes))
	}
	if len(schema.DTOs) != len(ContractDTOs()) {
		t.Fatalf("schema DTO count = %d, want %d", len(schema.DTOs), len(ContractDTOs()))
	}
	wantNames := []string{
		"ChannelDTO", "TopicDTO", "MessageDTO", "MemberDTO", "ProfileDTO",
		"RuntimeSummaryDTO", "WorkspaceSummaryDTO", "DevicePermissionsDTO", "MethodContractDTO",
	}
	for i, name := range wantNames {
		if schema.DTOs[i].Name != name || len(schema.DTOs[i].Fields) == 0 {
			t.Fatalf("schema DTO[%d] = %s (%d fields), want %s", i, schema.DTOs[i].Name, len(schema.DTOs[i].Fields), name)
		}
	}
	fieldNames := map[string]bool{}
	for _, f := range schema.EventEnvelope.Fields {
		fieldNames[f.JSONName] = true
	}
	for _, want := range []string{"seq", "instance_id", "type", "event", "ts", "reason", "payload"} {
		if !fieldNames[want] {
			t.Fatalf("event envelope schema missing %q: %v", want, fieldNames)
		}
	}
	for _, scope := range schema.AssignableScopes {
		if scope == ScopeLocalAdmin {
			t.Fatal("schema exposes local-admin as assignable")
		}
	}
	if len(schema.DefaultScopes) != 7 {
		t.Fatalf("default scopes = %v, want 7", schema.DefaultScopes)
	}
	// The schema itself must marshal to valid, deterministic JSON.
	body, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "local-admin") && strings.Contains(string(body), `"assignable_scopes":["local-admin"`) {
		t.Fatalf("schema leaks local-admin as assignable: %s", body)
	}
}

func TestEventVisibilityMatrix(t *testing.T) {
	local := &CallerContext{Kind: CallerLocalIPC}
	optional := &CallerContext{Kind: CallerOptionalToken}
	chatOnly := &CallerContext{Kind: CallerPairedDevice, DeviceID: "dev-1", ScopeRev: 1, Scopes: []string{ScopeChatRead}}
	reader := &CallerContext{
		Kind: CallerPairedDevice, DeviceID: "dev-1", ScopeRev: 1,
		Scopes: []string{ScopeChatRead, ScopeRuntimeRead},
	}
	other := &CallerContext{
		Kind: CallerPairedDevice, DeviceID: "dev-2", ScopeRev: 1,
		Scopes: []string{ScopeChatRead, ScopeRuntimeRead},
	}
	revoked := json.RawMessage(`{"device_id":"dev-1","scope_rev":2}`)
	cases := []struct {
		name    string
		caller  *CallerContext
		typ     string
		payload json.RawMessage
		want    bool
	}{
		{"local sees all", local, EventChannelMCP, json.RawMessage(`{}`), true},
		{"local sees unknown", local, "custom.event", json.RawMessage(`{}`), true},
		{"optional sees domain event", optional, EventChannelEvent, json.RawMessage(`{}`), true},
		{"optional blocked from channelmcp", optional, EventChannelMCP, json.RawMessage(`{}`), false},
		{"optional blocked from scope revoked", optional, EventAuthScopeRevoked, revoked, false},
		{"paired chat sees channel", chatOnly, EventChannelEvent, json.RawMessage(`{"kind":"message"}`), true},
		{"paired chat blocked from agent", chatOnly, EventAgentAppend, json.RawMessage(`{}`), false},
		{"paired reader sees agent", reader, EventAgentAppend, json.RawMessage(`{}`), true},
		{"paired reader sees cron", reader, EventCronChanged, json.RawMessage(`{}`), true},
		{"paired reader sees session", reader, EventSessionExit, json.RawMessage(`{}`), true},
		{"paired always blocked from channelmcp", reader, EventChannelMCP, json.RawMessage(`{}`), false},
		{"paired blocked from unknown event", reader, "custom.event", json.RawMessage(`{}`), false},
		{"paired sees own scope revocation", reader, EventAuthScopeRevoked, revoked, true},
		{"paired blocked from other device revocation", other, EventAuthScopeRevoked, revoked, false},
		{"paired blocked from malformed scope revocation", reader, EventAuthScopeRevoked, json.RawMessage(`nope`), false},
		{"nil caller sees nothing", nil, EventChannelEvent, json.RawMessage(`{}`), false},
	}
	for _, tc := range cases {
		if got := EventVisibleTo(tc.caller, tc.typ, tc.payload); got != tc.want {
			t.Errorf("%s: EventVisibleTo = %v, want %v", tc.name, got, tc.want)
		}
	}
	// Unknown event policy is denied to paired devices by default.
	if EventPolicy("custom.event").Known {
		t.Fatal("unknown event policy must not be Known")
	}
}

func TestGrantedScopesForCaller(t *testing.T) {
	local := GrantedScopesForCaller(&CallerContext{Kind: CallerLocalIPC})
	if !reflect.DeepEqual(local, []string{ScopeLocalAdmin}) {
		t.Fatalf("local granted = %v", local)
	}
	scopes := []string{ScopeChatRead, ScopeRuntimeControl}
	paired := GrantedScopesForCaller(&CallerContext{Kind: CallerPairedDevice, DeviceID: "dev-1", Scopes: scopes})
	if !reflect.DeepEqual(paired, scopes) {
		t.Fatalf("paired granted = %v", paired)
	}
	paired[0] = ScopeLocalAdmin
	if scopes[0] != ScopeChatRead {
		t.Fatal("GrantedScopesForCaller leaked caller slice mutation")
	}
	optional := GrantedScopesForCaller(&CallerContext{Kind: CallerOptionalToken})
	if len(optional) != 0 {
		t.Fatalf("optional granted = %v, want empty", optional)
	}
	if got := GrantedScopesForCaller(nil); len(got) != 0 {
		t.Fatalf("nil granted = %v, want empty", got)
	}
}
