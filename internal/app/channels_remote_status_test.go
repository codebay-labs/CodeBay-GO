package app

import "testing"

func TestChannelRemoteStatus(t *testing.T) {
	a := &App{}
	const host = "channel-status-test"
	check := func(want, info string, actionable bool) {
		t.Helper()
		label, detail, _, action := a.channelRemoteStatus(host)
		if label != want || detail != info || (action != "") != actionable {
			t.Fatalf("got %q %q %q", label, detail, action)
		}
	}
	check(tr("离线", "Offline"), "", true)
	st := &remoteConnState{connecting: true, step: "SSH", frac: 0.3}
	a.remoteStates = map[string]*remoteConnState{host: st}
	check(tr("连接中", "Connecting")+" 30%", tr("正在建立 SSH 连接", "Opening SSH connection"), false)
	st.connecting = false
	st.queued = true
	check(tr("等待连接", "Waiting to connect"), "", true)
	st.queued = false
	st.err = "timeout\nlog"
	check(tr("连接失败", "Connection failed"), tr("连接主机超时。", "Timed out connecting to the host."), true)
	st.askPassword = true
	check(tr("待输入密码", "Password required"), "", true)
	a.remotes = map[string]*remoteBackend{host: {agent: newAgentClientForTest(nil)}}
	check(tr("已连接", "Connected"), "", false)
}
