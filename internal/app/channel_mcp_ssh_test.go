package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/acpservice"
	"github.com/codebay-labs/codebay-go/internal/channelmcp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// An ACP test peer launches exactly the MCP program in session/new. No
// provider credentials, user project, or production daemon are involved.
const mcpPeer = `
import sys,json,subprocess,os,hashlib
def send(**kw):
 print(json.dumps(dict(jsonrpc="2.0",**kw)),flush=True)
def rpc(method,params):
 proc.stdin.write(json.dumps(dict(jsonrpc="2.0",method=method,params=params,id=1))+"\n")
 proc.stdin.flush()
 while True:
  packet=json.loads(proc.stdout.readline())
  if "result" in packet:return packet["result"]
for line in sys.stdin:
 q=json.loads(line)
 method=q["method"]
 if method=="initialize":
  result={"protocolVersion":1,"agentCapabilities":{}}
 elif method=="session/new":
  cfg=q["params"]["mcpServers"][0]
  proc=subprocess.Popen([cfg["command"]]+cfg["args"],stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True)
  rpc("initialize",dict(protocolVersion="2025-06-18",clientInfo=dict(name="cb-test",version="1"),capabilities={}))
  assert any(t["name"]=="channel_messages" for t in rpc("tools/list",{})["tools"])
  rpc("resources/subscribe",{"uri":"codebay://topic/events"})
  result=dict(sessionId="fixture")
 elif method=="session/prompt":
  call=json.loads(q["params"]["prompt"][0]["text"])
  if call["name"]=="artifact_publish" and call["arguments"].get("kind")!="patch":
   with open("fixture.bin","wb") as f:f.write(call["arguments"]["text"].encode()*1048576)
  if call["name"]=="artifact_publish" and call["arguments"].get("kind")=="patch":
   with open("verify.patch","w") as f:f.write("--- a/fixture.txt\n+++ b/fixture.txt\n@@ -1 +1 @@\n-old\n+new\n")
  if call["name"]=="task_report" and call["arguments"].get("status")=="pass":
   with open("fixture.txt","w") as f:f.write("old\n")
   subprocess.run(["git","apply","--check","codebay-inbox/verify.patch"],check=True)
  if call["name"]=="wait_for_notification":
   notification=json.loads(proc.stdout.readline())
   assert notification["method"]=="notifications/resources/updated"
   assert notification["params"]["uri"]=="codebay://topic/events"
   data=rpc("resources/read",{"uri":"codebay://topic/events"})
   answer={"content":data["contents"],"isError":False}
  else:answer=rpc("tools/call",call)
  text=answer["content"][0]["text"]
  if answer["isError"]:text="ERROR "+text
  elif call["name"]=="artifact_read" and call["arguments"].get("action")=="download":
   with open("codebay-inbox/"+call["arguments"]["path"],"rb") as f:text=hashlib.sha256(f.read()).hexdigest()
  send(method="session/update",params=dict(sessionId="fixture",update=dict(sessionUpdate="agent_message_chunk",content=dict(type="text",text=text))))
  result=dict(stopReason="end_turn")
 else:result={}
 if "id" in q:send(id=q["id"],result=result)
`

// Opt-in: both hosts must have isolated daemons listening at dir/test.sock.
// The SSH host runs its stdio bridge from dir/bin.
func TestChannelMCPOverSSH(t *testing.T) {
	dir, host := os.Getenv("CODEBAY_MCP_TEST_DIR"), os.Getenv("CODEBAY_MCP_TEST_HOST")
	if dir == "" || host == "" {
		t.Skip("requires two isolated daemon fixtures")
	}
	if !regexp.MustCompile(`^/tmp/cbmp[.][a-zA-Z0-9]+$`).MatchString(dir) {
		t.Fatal("invalid test directory")
	}
	h := newChannelsDaemon(t)
	store := h.store
	ch, err := store.CreateChannel(channels.Channel{ProjectKey: "fixture", Name: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	top := ch.Topics[0]
	type peer struct {
		member string
		call   func(string, map[string]any) string
		client *agentClient
	}
	start := func(name, remote string) peer {
		m, err := store.AddMember(channels.Member{ChannelID: ch.ID, Handle: name, Enabled: true, AgentKind: "codex", Remote: remote, WorkDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		id := channels.SessionKey(ch.ID, top.ID, m.ID)
		_, err = h.hub.SendUserMessageWithMentions(context.Background(), ch.ID, top.ID, "shared prompt "+name, []string{m.ID}, nil)
		if err != nil {
			t.Fatal(err)
		}
		h.settle()
		turn := h.hub.MemberStatus(ch.ID, top.ID, m.ID).ActiveMsgID
		events := make(chan protocol.Event, 100)
		client, err := dialAgentClientWith(func() (*ipc.Client, error) {
			if remote == "" {
				return ipc.Dial(dir + "/test.sock")
			}
			conn, err := startTestStdioConn(exec.Command("ssh", "-T", "-o", "BatchMode=yes", remote, dir+"/bin", "--daemon-stdio", "--socket", dir+"/test.sock"))
			if err != nil {
				return nil, err
			}
			return ipc.NewClient(conn), nil
		}, func(ev protocol.Event) { events <- ev })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.callRPC(protocol.MethodAgentClose, map[string]any{"id": id}, nil); client.Close() })
		client.MCP.Bind(id, func(ticket channelmcp.Ticket, call channelmcp.Call) channelmcp.Result {
			return h.hub.ChannelTool(remote, ticket, call)
		})
		wait := func() string {
			var answer string
			deadline := time.After(35 * time.Second)
			for {
				select {
				case ev := <-events:
					if ev.Type == protocol.EventAgentStatus {
						var status acpservice.StatusEvent
						json.Unmarshal(ev.Payload, &status)
						if status.Error != "" {
							t.Fatal(status.Error)
						}
						if status.Status == acpservice.StatusReady {
							return answer
						}
					}
					if ev.Type == protocol.EventAgentEntry {
						var e acpservice.EntryEvent
						json.Unmarshal(ev.Payload, &e)
						if e.Entry.Kind == acp.EntryAgent {
							answer = e.Entry.Text
						}
					}
					if ev.Type == protocol.EventAgentStderr {
						t.Log(string(ev.Payload))
					}
				case <-deadline:
					t.Fatal("timed out on " + name)
				}
			}
		}
		err = client.callRPC(protocol.MethodAgentStart, map[string]any{"id": id, "channel_turn": turn, "remote_channel": true, "project_id": "ch:" + ch.ID, "agent": "codex", "argv": []string{"python3", "-u", "-c", mcpPeer}, "cwd": dir}, nil)
		if err != nil {
			t.Fatal(err)
		}
		wait()
		return peer{member: m.ID, client: client, call: func(tool string, args map[string]any) string {
			payload, _ := json.Marshal(map[string]any{"name": tool, "arguments": args})
			if err := client.callRPC(protocol.MethodAgentPrompt, map[string]any{"id": id, "channel_turn": h.hub.MemberStatus(ch.ID, top.ID, m.ID).ActiveMsgID, "text": string(payload)}, nil); err != nil {
				t.Fatal(err)
			}
			answer := wait()
			if answer == "" || strings.HasPrefix(answer, "ERROR ") {
				t.Fatalf("%s/%s: %s", name, tool, answer)
			}
			return answer
		}}
	}
	mac, linux := start("mac", ""), start("linux", host)
	type args = map[string]any
	linux.call("wait_for_notification", args{})
	mac.call("member_dispatch", args{"mode": "notify", "target": "linux", "text": "subscription-probe"})
	if !strings.Contains(linux.call("wait_for_notification", args{}), "subscription-probe") {
		t.Fatal("subscription missed notification")
	}
	t.Log("Linux received resources/updated and read the Mac notification")
	for i, p := range []peer{mac, linux} {
		other := []peer{linux, mac}[i]
		marker := fmt.Sprintf("side%d", i)
		p.call("member_dispatch", args{"mode": "notify", "target": []string{"linux", "mac"}[i], "text": marker})
		if got := other.call("channel_messages", args{}); !strings.Contains(got, marker) || !strings.Contains(got, "shared prompt") {
			t.Fatal(got)
		}
		if got := other.call("workspace_get", args{}); !strings.Contains(got, "tasks") {
			t.Fatal("missing task state")
		}
		var file channels.Artifact
		if err := json.Unmarshal([]byte(p.call("artifact_publish", args{"path": "fixture.bin", "text": marker})), &file); err != nil {
			t.Fatal(err)
		}
		got := other.call("artifact_read", args{"action": "download", "id": file.ID, "path": marker + ".bin"})
		if got != file.Digest || file.Size != len(marker)<<20 {
			t.Fatal("byte mismatch", got, file)
		}
		t.Logf("side %d -> peer: chat + tasks + %d bytes, SHA256 %s", i, file.Size, got)
	}
	h.hub.OnTurnDone(context.Background(), ch.ID, top.ID, linux.member, "ready for patch")
	h.settle()
	var patch channels.Artifact
	if err = json.Unmarshal([]byte(mac.call("artifact_publish", args{"kind": "patch", "path": "verify.patch"})), &patch); err != nil {
		t.Fatal(err)
	}
	var task struct{ ID int64 }
	if err = json.Unmarshal([]byte(mac.call("member_dispatch", args{"mode": "verify", "immediate": true, "target": "linux", "id": patch.ID, "text": "git apply --check"})), &task); err != nil {
		t.Fatal(err)
	}
	if digest := linux.call("artifact_read", args{"action": "download", "id": patch.ID, "version": patch.Version, "path": "verify.patch"}); digest != patch.Digest {
		t.Fatal("patch mismatch")
	}
	linux.call("task_report", args{"id": task.ID, "status": "pass", "text": "git apply --check"})
	if !strings.Contains(mac.call("channel_messages", args{}), "v1 · pass") {
		t.Fatal("verification report missing")
	}
	t.Log("Mac patch verified by Linux git apply --check; report received by Mac")
	var before struct{ Cursor int64 }
	if err = json.Unmarshal([]byte(linux.call("channel_messages", args{})), &before); err != nil || before.Cursor == 0 {
		t.Fatal(err)
	}
	linux.client.DropEventStream()
	deadline := time.Now().Add(5 * time.Second)
	for linux.client.Connected() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if linux.client.Connected() {
		t.Fatal("event connection did not drop")
	}
	mac.call("member_dispatch", args{"mode": "notify", "target": "linux", "text": "after-drop"})
	for !linux.client.Connected() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := linux.call("channel_messages", args{"mode": "sync", "after": before.Cursor}); !strings.Contains(got, "after-drop") || strings.Contains(got, "subscription-probe") {
		t.Fatal(got)
	}
}

// testStdioConn joins an ssh exec channel's stdin/stdout into a net.Conn for
// the opt-in multi-host MCP test. Production remote links are opened by the
// daemon's host router, not by the app.
type testStdioConn struct {
	in   io.WriteCloser
	out  io.ReadCloser
	once sync.Once
	done chan struct{}
}

func startTestStdioConn(cmd *exec.Cmd) (net.Conn, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		_ = out.Close()
		return nil, err
	}
	c := &testStdioConn{in: in, out: out, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(c.done)
	}()
	return c, nil
}

func (c *testStdioConn) Read(p []byte) (int, error)  { return c.out.Read(p) }
func (c *testStdioConn) Write(p []byte) (int, error) { return c.in.Write(p) }
func (c *testStdioConn) Close() error {
	var err error
	c.once.Do(func() {
		_ = c.in.Close()
		err = c.out.Close()
	})
	return err
}
func (c *testStdioConn) LocalAddr() net.Addr              { return testStdioAddr("local") }
func (c *testStdioConn) RemoteAddr() net.Addr             { return testStdioAddr("remote") }
func (c *testStdioConn) SetDeadline(time.Time) error      { return nil }
func (c *testStdioConn) SetReadDeadline(time.Time) error  { return nil }
func (c *testStdioConn) SetWriteDeadline(time.Time) error { return nil }

type testStdioAddr string

func (a testStdioAddr) Network() string { return "stdio" }
func (a testStdioAddr) String() string  { return string(a) }
