package ipc

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// TokenFileName is the file under the data directory the loopback token lives in.
const TokenFileName = "rpc-token"

// errNotLoopback, errTokenRequired and errOriginRefused are the three ways a
// loopback connection is turned away; each maps to protocol.CodeUnauthorized.
var (
	errNotLoopback   = errors.New("ipc: the address is not loopback")
	errTokenRequired = errors.New("ipc: the loopback token is required")
	errOriginRefused = errors.New("ipc: the origin is not allowed")
)

// tokenBody is the first frame a loopback client sends: the HELLO a UDS client
// sends, plus the token and the browser origin that carried it.
type tokenBody struct {
	Min    uint8  `json:"min"`
	Max    uint8  `json:"max"`
	Token  string `json:"token,omitempty"`
	Origin string `json:"origin,omitempty"`
}

// allowedOrigins are the only browser origins a loopback client may carry. A page
// on another site cannot read the token, but it can still open a socket, so this
// is what stops a drive-by.
var allowedOrigins = []string{
	"http://127.0.0.1", "http://localhost", "https://127.0.0.1", "https://localhost",
}

// LoadToken reads the loopback token, creating one on first use. The file is 0600
// because the token is the credential for anything that can reach the port.
func LoadToken(dataDir string) (string, error) {
	path := filepath.Join(dataDir, TokenFileName)
	if raw, err := os.ReadFile(path); err == nil {
		if token := strings.TrimSpace(string(raw)); token != "" {
			return token, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", err
	}
	// Through a temp file: a reader must never see a half-written token.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(token), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return token, nil
}

// ListenLoopback serves the same frames over 127.0.0.1, for clients that are not
// processes on this machine — a browser, or another platform's shell. It refuses
// every other interface: the token is a second lock, not the only one.
func ListenLoopback(addr, token string, h Handler) (*Server, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return nil, errNotLoopback
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{ln: ln, h: h, token: token, peers: map[*peer]struct{}{}}
	go s.accept()
	return s, nil
}

// authorize decides whether this connection may speak. The first frame has to be
// a HELLO carrying the token, so no method runs before the check.
//
// A WebSocket connection is exempt: it proved the same token during the HTTP
// upgrade, where a browser can actually put it. Requiring it again per frame
// would refuse every message a browser sends.
func (s *Server) authorize(f Frame) error {
	if s.token == "" || s.upgraded {
		return nil
	}
	if f.Type != TypeHello {
		return errTokenRequired
	}
	var body tokenBody
	if err := json.Unmarshal(f.Payload, &body); err != nil {
		return errTokenRequired
	}
	if subtle.ConstantTimeCompare([]byte(body.Token), []byte(s.token)) != 1 {
		return errTokenRequired
	}
	if body.Origin != "" && !originAllowed(body.Origin) {
		return errOriginRefused
	}
	return nil
}

// originAllowed matches an Origin against the loopback list, ignoring the port: a
// dev server on 5173 is still localhost.
func originAllowed(origin string) bool {
	for _, allowed := range allowedOrigins {
		if !strings.HasPrefix(origin, allowed) {
			continue
		}
		rest := strings.TrimPrefix(origin, allowed)
		if rest == "" || strings.HasPrefix(rest, ":") {
			return true
		}
	}
	return false
}
