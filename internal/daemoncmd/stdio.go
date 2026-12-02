package daemoncmd

import (
	"bytes"
	"encoding/base64"
	"io"
	"net"
	"os"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/paths"
)

// RunExec serves one frame exchange with the request in argv and the answer on
// stdout, for SSH bridges that forward exec channels but corrupt stdin.
// mode "call" answers one frame, "input" sends one frame without an answer,
// "stream" pumps the daemon's frames until the connection ends.
func RunExec(socket, mode, payload string) {
	if socket == "" {
		socket = paths.DaemonSocket()
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		_, _ = os.Stderr.WriteString("daemon-exec: " + err.Error() + "\n")
		os.Exit(1)
	}
	defer conn.Close()
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		_, _ = os.Stderr.WriteString("daemon-exec: base64: " + err.Error() + "\n")
		os.Exit(1)
	}
	f, err := ipc.ReadFrame(bytes.NewReader(raw))
	if err != nil {
		_, _ = os.Stderr.WriteString("daemon-exec: frame: " + err.Error() + "\n")
		os.Exit(1)
	}
	if err := ipc.WriteFrame(conn, f); err != nil {
		_, _ = os.Stderr.WriteString("daemon-exec: write: " + err.Error() + "\n")
		os.Exit(1)
	}
	if mode == "input" {
		return
	}
	if mode == "call" {
		reply, err := ipc.ReadFrame(conn)
		if err != nil {
			os.Exit(1)
		}
		_ = ipc.WriteFrame(os.Stdout, reply)
		return
	}
	for {
		reply, err := ipc.ReadFrame(conn)
		if err != nil {
			return
		}
		if err := ipc.WriteFrame(os.Stdout, reply); err != nil {
			return
		}
	}
}

// RunStdio proxies the daemon socket over a byte stream (stdin/stdout when the
// SSH exec channel invokes it): the same frames, no listener. One process per
// connection; the daemon itself stays singular.
func RunStdio(socket string, in io.Reader, out io.Writer) {
	if socket == "" {
		socket = paths.DaemonSocket()
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		_, _ = os.Stderr.WriteString("daemon-stdio: " + err.Error() + "\n")
		os.Exit(1)
	}
	defer conn.Close()
	go func() {
		for {
			f, err := ipc.ReadFrame(in)
			if err != nil {
				_ = conn.Close()
				return
			}
			if err := ipc.WriteFrame(conn, f); err != nil {
				return
			}
		}
	}()
	for {
		f, err := ipc.ReadFrame(conn)
		if err != nil {
			break
		}
		if err := ipc.WriteFrame(out, f); err != nil {
			break
		}
	}
}
