package protocol

// Deliverable wire types are shared across local IPC and mobile projections.
type DeliveryRuntimeMember struct {
	MemberID  string `json:"member_id"`
	Name      string `json:"name"`
	State     string `json:"state"`
	MessageID int64  `json:"message_id"`
	QueueID   string `json:"queue_id"`
	Host      string `json:"host"`
	AgentKind string `json:"agent_kind"`
}
type DeliveryPendingNote struct {
	Kind   string `json:"kind"`
	Text   string `json:"text"`
	Source int64  `json:"source"`
}
type Deliverable struct {
	RequestExcerpt       string                  `json:"request_excerpt"`
	RequestText          string                  `json:"request_text"`
	RequestTextTruncated bool                    `json:"request_text_truncated"`
	Initiator            string                  `json:"initiator"`
	Assignees            []string                `json:"assignees"`
	Verifiers            []string                `json:"verifiers"`
	Verdict              string                  `json:"verdict"`
	TaskStatus           string                  `json:"task_status"`
	LatestMessageID      int64                   `json:"latest_message_id"`
	TaskResult           string                  `json:"task_result"`
	ReplyCount           int                     `json:"reply_count"`
	AuditCount           int                     `json:"audit_count"`
	RuntimeMembers       []DeliveryRuntimeMember `json:"runtime_members"`
	PendingNotes         []DeliveryPendingNote   `json:"pending_notes"`

	RequestMessageID int64    `json:"request_message_id"`
	StageID          string   `json:"stage_id"`
	RequestTitle     string   `json:"request_title"`
	RequestCreatedAt int64    `json:"request_created_at"`
	TurnCount        int      `json:"turn_count"`
	FileCount        int      `json:"file_count"`
	ArtifactCount    int      `json:"artifact_count"`
	TestCount        int      `json:"test_count"`
	Contributors     []string `json:"contributors"`
	Hosts            []string `json:"hosts"`

	SourceNode   int                   `json:"source_node"`
	ID           string                `json:"id"`
	ChannelID    string                `json:"channel_id"`
	TopicID      string                `json:"topic_id"`
	MessageID    int64                 `json:"message_id"`
	MemberID     string                `json:"member_id"`
	Author       string                `json:"author"`
	Host         string                `json:"host"`
	AgentKind    string                `json:"agent_kind"`
	Node         string                `json:"node"`
	Workdir      string                `json:"workdir"`
	Kind         string                `json:"kind"`
	Title        string                `json:"title"`
	Summary      string                `json:"summary"`
	Status       string                `json:"status"`
	CreatedAt    int64                 `json:"created_at"`
	Version      int                   `json:"version"`
	Changes      []DeliverableChange   `json:"changes"`
	Artifacts    []DeliverableArtifact `json:"artifacts"`
	Tests        []DeliverableTest     `json:"tests"`
	SyncState    string                `json:"sync_state"`
	Coverage     string                `json:"coverage"`
	ReplicaCount int                   `json:"replica_count"`
	ResultIDs    []string              `json:"result_ids"`
}
type DeliverableChange struct {
	BeforeSourceOnly bool   `json:"before_source_only"`
	AfterSourceOnly  bool   `json:"after_source_only"`
	PatchSourceOnly  bool   `json:"patch_source_only"`
	BeforeSize       int    `json:"before_size"`
	AfterSize        int    `json:"after_size"`
	PatchSize        int    `json:"patch_size"`
	BeforeDigest     string `json:"before_digest"`
	AfterDigest      string `json:"after_digest"`
	OmissionReason   string `json:"omission_reason"`
	Path             string `json:"path"`
	Operation        string `json:"operation"`
	Added            int    `json:"added"`
	Removed          int    `json:"removed"`
	BeforeBlob       string `json:"before_blob"`
	AfterBlob        string `json:"after_blob"`
	PatchBlob        string `json:"patch_blob"`
	Attribution      string `json:"attribution"`
}
type DeliverableArtifact struct {
	SourceOnly bool   `json:"source_only"`
	SourceNode int    `json:"source_node"`
	MessageID  int64  `json:"message_id,omitempty"`
	ID         int64  `json:"id"`
	Version    int    `json:"version"`
	Name       string `json:"name"`
	Mime       string `json:"mime"`
	Size       int    `json:"size"`
	Digest     string `json:"digest"`
}
type DeliverableTest struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Output string `json:"output"`
}
type DeliverableList struct {
	Items      []Deliverable `json:"items"`
	NextBefore int64         `json:"next_before"`
	NextID     string        `json:"next_id"`
}
type DeliverableBlob struct {
	Hash       string `json:"hash"`
	Size       int    `json:"size"`
	Offset     int    `json:"offset"`
	Data       []byte `json:"data"`
	NextOffset int    `json:"next_offset"`
	Done       bool   `json:"done"`
}
