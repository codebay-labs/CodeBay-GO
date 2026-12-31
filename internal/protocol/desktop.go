package protocol

// Desktop helpers operate only on the authenticated user's selected files.
const (
	MethodFilesInspect     = "files.inspect"
	MethodFilesCopyLocal   = "files.copyLocal"
	MethodFilesChunk       = "files.chunk"
	MethodFilesPutChunk    = "files.putChunk"
	MethodHostsAliases     = "hosts.aliases"
	MethodLSPFormatCommand = "lsp.formatCommand"
)

type FileFacts struct {
	Dir      bool  `json:"dir"`
	Empty    bool  `json:"empty"`
	Size     int64 `json:"size"`
	Modified int64 `json:"modified"`
}
type FileChunk struct {
	Data     []byte `json:"data"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
}
type FileTransfer struct {
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
	Data   []byte `json:"data,omitempty"`
	Token  string `json:"token,omitempty"`
	Final  bool   `json:"final,omitempty"`
	Abort  bool   `json:"abort,omitempty"`
}

const FileChunkSize = 1 << 20

const (
	MethodSessionLocked = "sessions.locked"
	MethodBiliTurns     = "bili.turns"
	MethodAgentVersion  = "agent.version"
)
