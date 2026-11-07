package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

func itemWithLabel(items []*mygo.MenuItem, label string) *mygo.MenuItem {
	for _, item := range items {
		if item.Label == label {
			return item
		}
	}
	return nil
}

func TestAppMenuTemplate(t *testing.T) {
	var calls []string
	act := menuActions{
		newSession:  func() { calls = append(calls, "new") },
		closeTab:    func() { calls = append(calls, "close") },
		closeWindow: func() { calls = append(calls, "closeWindow") },
		palette:     func() { calls = append(calls, "palette") },
		toggleRail:  func() { calls = append(calls, "rail") },
		toggleLook:  func() { calls = append(calls, "look") },
		showWindow:  func() { calls = append(calls, "show") },
		showDataDir: func() { calls = append(calls, "data") },
		quit:        func() { calls = append(calls, "quit") },
	}
	menu := appMenuTemplate(act)

	var labels []string
	for _, item := range menu {
		labels = append(labels, item.Label)
	}
	want := []string{Name, "文件", "编辑", "视图", "终端", "窗口", "帮助"}
	if !slices.Equal(labels, want) {
		t.Fatalf("top level = %q, want %q", labels, want)
	}
	if menu[0].Role != mygo.RoleAppMenu {
		t.Fatalf("app menu role = %q", menu[0].Role)
	}

	quit := itemWithLabel(menu[0].Submenu, "退出 CodeBay")
	if quit == nil || quit.Accelerator != "Cmd+Q" {
		t.Fatalf("app quit item = %#v, want Cmd+Q", quit)
	}
	quit.Click(quit, nil)

	newSession := itemWithLabel(menu[1].Submenu, "新建会话")
	if newSession == nil || newSession.Accelerator != "Shift+Cmd+N" {
		t.Fatalf("new session item = %#v", newSession)
	}
	newSession.Click(newSession, nil)
	closeTab := itemWithLabel(menu[1].Submenu, "关闭标签")
	if closeTab == nil || closeTab.Accelerator != "Cmd+W" {
		t.Fatalf("close tab item = %#v", closeTab)
	}
	closeTab.Click(closeTab, nil)
	// The chords the Swift menus carry and this one must not lose.
	closeWindow := itemWithLabel(menu[1].Submenu, "关闭窗口")
	if closeWindow == nil || closeWindow.Accelerator != "Shift+Cmd+W" {
		t.Fatalf("close window item = %#v, want Shift+Cmd+W", closeWindow)
	}
	closeWindow.Click(closeWindow, nil)

	rail := itemWithLabel(menu[3].Submenu, "显示/隐藏左栏")
	if rail == nil || rail.Accelerator != "Cmd+\\" {
		t.Fatalf("rail item = %#v, want Cmd+\\", rail)
	}
	rail.Click(rail, nil)
	palette := itemWithLabel(menu[3].Submenu, "会话与文件")
	if palette == nil || palette.Accelerator != "Cmd+K" {
		t.Fatalf("palette item = %#v, want Cmd+K", palette)
	}
	palette.Click(palette, nil)

	edit := menu[2].Submenu
	if itemWithLabel(edit, "复制") == nil || itemWithLabel(edit, "撤销") == nil ||
		itemWithLabel(edit, "全选") == nil {
		t.Fatalf("edit roles missing: %#v", edit)
	}

	look := itemWithLabel(menu[3].Submenu, "切换外观")
	if look == nil || look.Accelerator != "Shift+Cmd+D" {
		t.Fatalf("appearance item = %#v, want Shift+Cmd+D", look)
	}
	look.Click(look, nil)
	full := itemWithLabel(menu[3].Submenu, "进入全屏")
	if full == nil || full.Role != mygo.RoleToggleFullScreen {
		t.Fatalf("full screen item = %#v", full)
	}

	data := itemWithLabel(menu[6].Submenu, "显示数据目录")
	if data == nil {
		t.Fatalf("help menu = %#v", menu[6].Submenu)
	}
	data.Click(data, nil)

	settings := itemWithLabel(menu[0].Submenu, "设置…")
	if settings == nil || settings.Accelerator != "Cmd+," {
		t.Fatalf("settings item = %#v, want Cmd+,", settings)
	}

	wantCalls := []string{"quit", "new", "close", "closeWindow", "rail", "palette", "look", "data"}
	if !slices.Equal(calls, wantCalls) {
		t.Fatalf("actions = %q, want %q", calls, wantCalls)
	}
}

func TestTrayMenuTemplate(t *testing.T) {
	tabs := []*Tab{
		{ID: "tab-1", Title: "修复登录"},
		{ID: "tab-2", AgentName: "Codex"},
	}
	rows := trayTabs(tabs, "tab-2")
	if len(rows) != 2 || rows[0].label != "修复登录" || rows[1].label != "Codex" {
		t.Fatalf("rows = %#v", rows)
	}
	if rows[0].active || !rows[1].active {
		t.Fatalf("active flags = %v %v", rows[0].active, rows[1].active)
	}

	var switched, stopped string
	quit := false
	menu := trayMenuTemplate(rows, trayActions{
		selectTab: func(id string) { switched = id },
		stopTab:   func(id string) { stopped = id },
		quit:      func() { quit = true },
	})
	// The Swift tray leads with the sessions, so the header is the first item.
	if header := menu[0]; header.Label != "会话 · 2" || !header.Disabled {
		t.Fatalf("header = %#v", header)
	}
	var radios []*mygo.MenuItem
	for _, item := range menu {
		if item.Type == mygo.MenuItemRadio {
			radios = append(radios, item)
		}
	}
	if len(radios) != 2 || radios[0].Checked || !radios[1].Checked {
		t.Fatalf("radios = %#v", radios)
	}
	radios[1].Click(radios[1], nil)
	if switched != "tab-2" {
		t.Fatalf("switched = %q, want tab-2", switched)
	}
	// Each row carries its own open and stop pair.
	if sub := radios[1].Submenu; len(sub) != 3 || sub[2].Label != "停止" {
		t.Fatalf("row submenu = %#v", sub)
	} else {
		sub[2].Click(sub[2], nil)
		if stopped != "tab-2" {
			t.Fatalf("stopped = %q, want tab-2", stopped)
		}
	}

	if stopAll := menu[3]; stopAll.Label != "结束全部会话…" {
		t.Fatalf("stop all = %#v", stopAll)
	}
	if quitItem := menu[len(menu)-1]; quitItem.Label != "退出" || quitItem.Accelerator == "" {
		t.Fatalf("quit = %#v", quitItem)
	}
	menu[len(menu)-1].Click(menu[len(menu)-1], nil)
	if !quit {
		t.Fatal("quit was not called")
	}

	empty := trayMenuTemplate(nil, trayActions{})
	if empty[0].Label != "没有活动的会话" || !empty[0].Disabled {
		t.Fatalf("empty placeholder = %#v", empty[0])
	}
	if !empty[1].Disabled {
		t.Fatalf("stop all should be disabled with no sessions: %#v", empty[1])
	}
}

func TestTrayLabel(t *testing.T) {
	long := strings.Repeat("会", 40)
	tests := []struct {
		tab  *Tab
		want string
	}{
		{&Tab{Title: "  修复登录  "}, "修复登录"},
		{&Tab{AgentName: "Codex"}, "Codex"},
		{&Tab{}, "新会话"},
		{&Tab{Title: long}, truncateRunes(long, 32)},
		{&Tab{Title: "构建", exited: true, exitCode: 2}, "构建（已退出）"},
	}
	for _, test := range tests {
		if got := trayLabel(test.tab); got != test.want {
			t.Errorf("trayLabel(%#v) = %q, want %q", test.tab, got, test.want)
		}
	}
}

func TestParseSessionLink(t *testing.T) {
	tests := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"codebay-go://session?id=abc", "abc", true},
		{"codebay-go://session/?id=abc%2F1", "abc/1", true},
		{"codebay-go://session/xyz", "xyz", true},
		{"codebay-go://session", "", false},
		{"codebay-go://project?id=abc", "", false},
		{"codebay://session?id=abc", "", false},
		{"https://example.com/?id=abc", "", false},
		{"", "", false},
	}
	for _, test := range tests {
		got, ok := parseSessionLink(test.raw)
		if got != test.want || ok != test.ok {
			t.Errorf("parseSessionLink(%q) = %q, %v; want %q, %v", test.raw, got, ok, test.want, test.ok)
		}
	}
}
