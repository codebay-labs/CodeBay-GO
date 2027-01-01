package hostrouter

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func TestSSHData58FailuresShareOneChannelAttempt(t *testing.T) {
	var attempts atomic.Int32
	r := New(Options{PulseInterval: -1, KnownHosts: func() []string { return []string{"fixture"} }, OpenDataSFTP: func(ctx context.Context, h string) (*sftp.Client, func(), error) {
		attempts.Add(1)
		return nil, nil, errors.New("fixture subsystem missing")
	}})
	defer r.Close()
	var wg sync.WaitGroup
	for range 58 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := r.CallHost(context.Background(), "fixture", protocol.MethodFilesListDir, json.RawMessage(`{"directory":"/repo"}`))
			var pe *protocol.Error
			if !errors.As(e, &pe) || pe.Code != protocol.CodeHostUnavailable {
				t.Errorf("unexpected failure: %v", e)
			}
		}()
	}
	wg.Wait()
	if attempts.Load() != 1 {
		t.Fatalf("58 queued reads opened %d channels", attempts.Load())
	}
	// An unsupported subsystem does not block the independent Git capability.
	ctx, _, release, e := r.dataLease(context.Background(), "fixture", protocol.MethodGitLog)
	if e != nil || ctx.Err() != nil {
		t.Fatalf("Git lease: %v", e)
	}
	release()
}

func TestSSHDataRevocationCancelsOnlyOwnLease(t *testing.T) {
	r := New(Options{PulseInterval: -1, KnownHosts: func() []string { return []string{"a", "b"} }})
	defer r.Close()
	a, _, ra, e := r.dataLease(context.Background(), "a", protocol.MethodFilesRead)
	if e != nil {
		t.Fatal(e)
	}
	defer ra()
	b, _, rb, e := r.dataLease(context.Background(), "b", protocol.MethodFilesRead)
	if e != nil {
		t.Fatal(e)
	}
	defer rb()
	// Previously queued work must not survive a disable/re-enable cycle.
	done := make(chan error, 1)
	go func() {
		_, _, release, err := r.dataLease(context.Background(), "a", protocol.MethodFilesRead)
		if release != nil {
			release()
		}
		done <- err
	}()
	r.SyncDisabledHosts([]string{"a"})
	select {
	case <-a.Done():
	case <-time.After(time.Second):
		t.Fatal("revoked lease still active")
	}
	if b.Err() != nil {
		t.Fatalf("unrelated host canceled: %v", b.Err())
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("queued read survived disable")
		}
	case <-time.After(time.Second):
		t.Fatal("queued lease not canceled")
	}
	r.SyncDisabledHosts(nil)
	newCtx, _, newRelease, err := r.dataLease(context.Background(), "a", protocol.MethodFilesRead)
	if err != nil || newCtx.Err() != nil {
		t.Fatalf("re-enabled host: %v", err)
	}
	newRelease()
}

// Test-only process-group supervisor for macOS, which lacks GNU timeout.
func installFixtureTimeout(t *testing.T, root string) {
	t.Helper()
	if _, e := exec.LookPath("timeout"); e == nil {
		return
	}
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("GNU timeout and Python fixture supervisor unavailable")
	}
	script := "#!" + python + `
import os,signal,subprocess,sys,time
if sys.argv[1:]==['--version']:
    print('timeout (GNU coreutils) fixture');sys.exit(0)
cancelled=False
def request_stop(signum,frame):
    # A signal may interrupt Popen.wait while it holds its internal lock.
    # Never call wait (or any subprocess method) from the signal handler.
    global cancelled
    cancelled=True
signal.signal(signal.SIGTERM,request_stop)
p=subprocess.Popen(sys.argv[4:],start_new_session=True)
deadline=time.monotonic()+float(sys.argv[3].rstrip('s'))
while not cancelled and time.monotonic()<deadline:
    status=p.poll()
    if status is not None: sys.exit(status)
    time.sleep(0.01)
try: os.killpg(p.pid,signal.SIGTERM)
except ProcessLookupError: pass
try: p.wait(timeout=2)
except subprocess.TimeoutExpired:
    try: os.killpg(p.pid,signal.SIGKILL)
    except ProcessLookupError: pass
    p.wait()
sys.exit(143 if cancelled else 124)
`
	if e = os.WriteFile(filepath.Join(root, "timeout"), []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	t.Log("using isolated timeout process-group fixture (GNU timeout not installed)")
}

// Real OpenSSH ControlMaster and SSH subsystem, backed by a throwaway in-process
// SSH server. No actual configured hosts, credentials, remote daemon or repo.
func TestSSHDataRealMasterSFTPWithoutDaemon(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	sshBin, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("OpenSSH not installed")
	}
	root := t.TempDir()
	if err = os.WriteFile(filepath.Join(root, "note.txt"), []byte("fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err = os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git unavailable")
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "fixture"}} {
		cmd := exec.Command(git, args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("fixture git: %v %s", e, b)
		}
	}
	installFixtureTimeout(t, root)
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback SSH fixture: %v", err)
	}
	defer listener.Close()
	var handshakes, subsystems, execs atomic.Int32
	var denySFTP atomic.Bool
	var connections sync.Map
	defer connections.Range(func(k, v any) bool { _ = k.(net.Conn).Close(); return true })
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			raw, e := listener.Accept()
			if e != nil {
				return
			}
			connections.Store(raw, true)
			go func() {
				defer raw.Close()
				defer connections.Delete(raw)
				server, channels, requests, e := ssh.NewServerConn(raw, cfg)
				if e != nil {
					return
				}
				defer server.Close()
				handshakes.Add(1)
				go ssh.DiscardRequests(requests)
				for nc := range channels {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
					ch, reqs, e := nc.Accept()
					if e != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range reqs {
							switch req.Type {
							case "subsystem":
								var p struct{ Name string }
								if ssh.Unmarshal(req.Payload, &p) != nil || p.Name != "sftp" || denySFTP.Load() {
									_ = req.Reply(false, nil)
									continue
								}
								subsystems.Add(1)
								_ = req.Reply(true, nil)
								srv, e := sftp.NewServer(ch, sftp.ReadOnly())
								if e == nil {
									_ = srv.Serve()
									_ = srv.Close()
								}
								return
							case "exec":
								var p struct{ Command string }
								if ssh.Unmarshal(req.Payload, &p) != nil || !strings.Contains(p.Command, "GIT_TERMINAL_PROMPT=0") || strings.Contains(p.Command, ".codebay") {
									_ = req.Reply(false, nil)
									continue
								}
								execs.Add(1)
								_ = req.Reply(true, nil)
								cmd := exec.Command("sh", "-c", p.Command)
								cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
								stdin, e := cmd.StdinPipe()
								if e != nil {
									return
								}
								cmd.Stdout = ch
								cmd.Stderr = ch.Stderr()
								if e = cmd.Start(); e != nil {
									return
								}
								go func() { _, _ = io.Copy(stdin, ch); _ = stdin.Close() }()
								e = cmd.Wait()
								code := uint32(0)
								if e != nil {
									var ex *exec.ExitError
									if errors.As(e, &ex) {
										code = uint32(ex.ExitCode())
									} else {
										code = 1
									}
								}
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
								return
							default:
								_ = req.Reply(false, nil)
							}
						}
					}()
				}
			}()
		}
	}()
	defer func() { _ = listener.Close(); <-done }()
	// The config and SSH executable wrapper exist only in the test directory.
	// The random loopback destination is the sole allowed host.
	host := listener.Addr().String()
	config := filepath.Join(root, "ssh_config")
	known := filepath.Join(root, "known_hosts")
	if err = os.WriteFile(known, []byte(fmt.Sprintf("[%s]:%s %s", "127.0.0.1", strings.Split(host, ":")[1], ssh.MarshalAuthorizedKey(signer.PublicKey()))), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(config, []byte("Host *\n  User fixture\n  UserKnownHostsFile "+known+"\n  GlobalKnownHostsFile /dev/null\n  IdentitiesOnly yes\n  BatchMode yes\n  StrictHostKeyChecking yes\n"), 0600); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(root, "ssh")
	if err = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec "+shellQuote(sshBin)+" -F "+shellQuote(config)+" \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := New(Options{PulseInterval: -1, ConnectTimeout: 5 * time.Second, KnownHosts: func() []string { return []string{host} }})
	defer r.Close()
	// Control sockets are random-host-specific. Remove only our own fixture
	// socket by a normal master exit, then close the fixture server.
	defer func() {
		h, port, _ := strings.Cut(host, ":")
		_ = exec.Command(sshBin, "-F", config, "-o", "ControlPath="+sshControlPath(host), "-p", port, "-O", "exit", h).Run()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for range 2 {
		raw, e := r.CallHost(ctx, host, protocol.MethodFilesRead, mustRawJSON(map[string]any{"directory": root, "path": "note.txt"}))
		if e != nil {
			t.Fatal(e)
		}
		var v files.Text
		if e = json.Unmarshal(raw, &v); e != nil || v.Text != "fixture\n" {
			t.Fatalf("response=%s err=%v", raw, e)
		}
	}
	if handshakes.Load() != 1 || subsystems.Load() != 2 || execs.Load() != 0 {
		t.Fatalf("handshakes=%d subsystems=%d daemon exec=%d", handshakes.Load(), subsystems.Load(), execs.Load())
	}
	raw, e := r.CallHost(ctx, host, protocol.MethodGitStatus, mustRawJSON(map[string]any{"directory": repo}))
	if e != nil {
		t.Fatal(e)
	}
	var status protocol.GitStatus
	if e = json.Unmarshal(raw, &status); e != nil || status.Branch != "main" {
		t.Fatalf("git status=%s err=%v", raw, e)
	}
	if handshakes.Load() != 1 || execs.Load() == 0 {
		t.Fatalf("Git didn't share master: authentications=%d commands=%d", handshakes.Load(), execs.Load())
	}
	t.Logf("same SSH master; SFTP channels=%d typed Git exec channels=%d", subsystems.Load(), execs.Load())
	// Interrupt a genuine SSH exec channel while its fixture Git process is
	// blocked. Remote PID must exit and the master must still carry a read.
	marker := filepath.Join(root, "slow-git-pid")
	if e = os.WriteFile(filepath.Join(root, "git"), []byte("#!/bin/sh\necho $$ > "+shellQuote(marker)+"\nexec sleep 20\n"), 0700); e != nil {
		t.Fatal(e)
	}
	slowCtx, stopSlow := context.WithCancel(ctx)
	slowDone := make(chan error, 1)
	go func() {
		_, e := r.CallHost(slowCtx, host, protocol.MethodGitStatus, mustRawJSON(map[string]any{"directory": repo}))
		slowDone <- e
	}()
	until := time.Now().Add(3 * time.Second)
	var pid []byte
	for {
		pid, _ = os.ReadFile(marker)
		if len(pid) > 0 {
			break
		}
		if time.Now().After(until) {
			stopSlow()
			t.Fatal("SSH remote Git fixture did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stopSlow()
	select {
	case err := <-slowDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled read: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("SSH cancellation did not return")
	}
	until = time.Now().Add(3 * time.Second)
	for exec.Command("kill", "-0", strings.TrimSpace(string(pid))).Run() == nil {
		if time.Now().After(until) {
			t.Fatal("cancelled SSH Git process leaked")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, e = r.CallHost(ctx, host, protocol.MethodFilesRead, mustRawJSON(map[string]any{"directory": root, "path": "note.txt"})); e != nil {
		t.Fatalf("master broken after cancellation: %v", e)
	}
	if handshakes.Load() != 1 {
		t.Fatalf("cancellation replaced shared SSH master: %d", handshakes.Load())
	}
	if err = os.Remove(filepath.Join(root, "git")); err != nil {
		t.Fatal(err)
	}
	denySFTP.Store(true)
	_, e = r.CallHost(ctx, host, protocol.MethodFilesRead, mustRawJSON(map[string]any{"directory": root, "path": "note.txt"}))
	var pe *protocol.Error
	if !errors.As(e, &pe) || pe.Code != protocol.CodeHostUnavailable {
		t.Fatalf("missing SFTP result: %v", e)
	}
	if raw, e = r.CallHost(ctx, host, protocol.MethodGitCurrentBranch, mustRawJSON(map[string]any{"directory": repo})); e != nil || !strings.Contains(string(raw), "main") {
		t.Fatalf("missing SFTP blocked Git: %s %v", raw, e)
	}
	if _, e := r.CallHost(ctx, host, protocol.MethodFilesWrite, mustRawJSON(map[string]any{"directory": root, "path": "note.txt", "text": "unexpected"})); e == nil {
		t.Fatal("write unexpectedly bypassed daemon")
	}
	b, _ := os.ReadFile(filepath.Join(root, "note.txt"))
	if string(b) != "fixture\n" {
		t.Fatal("read plane changed file")
	}
	// Actual fixture transport disappears: one shared failure is cached, and
	// neither data path launches daemon bootstrap or repeatedly reconnects.
	_ = listener.Close()
	connections.Range(func(k, v any) bool { _ = k.(net.Conn).Close(); return true })
	for range 3 {
		_, e = r.CallHost(ctx, host, protocol.MethodGitCurrentBranch, mustRawJSON(map[string]any{"directory": repo}))
		if !errors.As(e, &pe) || pe.Code != protocol.CodeHostUnavailable {
			t.Fatalf("disconnected read: %v", e)
		}
	}
	if handshakes.Load() != 1 {
		t.Fatalf("data disconnect triggered repeated handshake: %d", handshakes.Load())
	}
}

func TestOwnedGitScriptRemoteDeadlineAndEOF(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script")
	}
	root := t.TempDir()
	installFixtureTimeout(t, root)
	marker := filepath.Join(root, "pid")
	git := filepath.Join(root, "git")
	// Fake Git records its exact PID and waits. Only this test-owned process is signalled.
	if e := os.WriteFile(git, []byte("#!/bin/sh\necho $$ > "+shellQuote(marker)+"\nexec sleep 20\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd := exec.Command("sh", "-c", ownedGitScript([]string{"rev-parse", "--show-toplevel"}, 15*time.Second))
	stdin, e := cmd.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer cmd.Process.Kill()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if b, _ := os.ReadFile(marker); len(b) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fixture git never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	started := time.Now()
	_ = stdin.Close()
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	select {
	case <-wait:
		if time.Since(started) > 3*time.Second {
			t.Fatal("slow cancellation")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("remote watchdog did not exit")
	}
	pid, _ := os.ReadFile(marker)
	if e = exec.Command("kill", "-0", strings.TrimSpace(string(pid))).Run(); e == nil {
		t.Fatal("remote-owned Git PID still running")
	}
}
