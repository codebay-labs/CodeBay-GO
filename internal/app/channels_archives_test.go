package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

func TestChannelArchiveBackupAndReplayUI(tst *testing.T) {
	root, project := dockTestRepo(tst)
	a := dockTestApp(tst, project, root)
	a.initChannelsAt(filepath.Join(tst.TempDir(), "channels.sqlite"))
	tst.Cleanup(func() { a.closeChannels() })
	a.channels.hub = channels.NewHub(a.channels.store, &stubChannelDriver{}, nil)

	ch, err := a.channels.store.CreateChannel(channels.Channel{ProjectKey: project.Name, Name: "team-dev"})
	if err != nil {
		tst.Fatal(err)
	}
	main, ok := ch.MainTopic()
	if !ok {
		tst.Fatal("main topic missing")
	}
	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: main.ID, SenderType: channels.SenderUser, SenderName: "Alice", SenderHandle: "alice",
		Text: "alpha payload one", Status: channels.MessageDone, CreatedAt: base,
	}); err != nil {
		tst.Fatal(err)
	}
	if _, err := a.channels.store.AppendMessage(channels.Message{
		ChannelID: ch.ID, TopicID: main.ID, SenderType: channels.SenderMember, SenderName: "Bob", SenderHandle: "bob",
		Text: "beta payload two", Status: channels.MessageDone, CreatedAt: base.Add(time.Minute),
		Tools: []channels.ToolSummary{{Name: "read_file"}},
	}); err != nil {
		tst.Fatal(err)
	}

	tt := ui.NewTester(a.channelsModals, 1100, 760)
	tt.Frame()
	a.openConfirmArchiveClear(ch, main)
	waitUntil(tst, tt, func() bool { return tt.HasText(t("备份并清空消息", "Backup & Clear Messages")) }, "backup confirm modal")

	titlePlaceholder := t("备份名称（留空按时间自动命名）", "Backup title (auto-named if empty)")
	clickTesterTextField(tst, tt, titlePlaceholder)
	tt.Type("Release notes backup")
	tt.Frame()
	if a.channels.confirmClearBackupTitle != "Release notes backup" {
		tst.Fatalf("backup title not captured: %q", a.channels.confirmClearBackupTitle)
	}
	if err := tt.Click(t("备份并清空", "Backup & Clear")); err != nil {
		tst.Fatalf("confirm backup clear: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		msgs, err := a.channels.store.ListTopicMessages(main.ID, 0)
		return err == nil && len(msgs) == 0
	}, "active messages cleared")
	archives, err := a.channels.store.ListTopicArchives(ch.ID)
	if err != nil || len(archives) != 1 || archives[0].Title != "Release notes backup" || archives[0].MessageCount != 2 {
		tst.Fatalf("archives after clear = %+v err=%v", archives, err)
	}

	a.openChannelArchivesModal(ch)
	waitUntil(tst, tt, func() bool {
		return tt.HasText("历史备份") && tt.HasText("Alice") && tt.HasText("Bob") && tt.HasText("alpha payload one") && tt.HasText("beta payload two")
	}, "archive viewer transcript")

	queryPlaceholder := t("搜索备份内容…", "Search archived messages…")
	clickTesterTextField(tst, tt, queryPlaceholder)
	tt.Type("Bob")
	waitUntil(tst, tt, func() bool {
		return tt.HasText("beta payload two") && !tt.HasText("Alice")
	}, "archive search filter")

	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("no-such-message")
	waitUntil(tst, tt, func() bool {
		return tt.HasText(t("没有匹配的消息", "No matching messages")) && !tt.HasText("Bob")
	}, "archive search empty state")

	if err := tt.Click(t("删除", "Delete")); err != nil {
		tst.Fatalf("open archive delete confirm: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool { return tt.HasText(t("确认删除", "Confirm delete")) }, "archive delete confirmation")
	if err := tt.Click(t("确认删除", "Confirm delete")); err != nil {
		tst.Fatalf("confirm archive delete: %v; texts=%v", err, tt.Texts())
	}
	waitUntil(tst, tt, func() bool {
		list, err := a.channels.store.ListTopicArchives(ch.ID)
		return err == nil && len(list) == 0
	}, "archive deleted from store")
	waitUntil(tst, tt, func() bool {
		return tt.HasText(t("暂无历史备份，清空消息时会自动保存一份备份。", "No backups yet. Clearing messages automatically saves a backup."))
	}, "archive empty state after delete")
	updated, err := a.channels.store.GetChannel(ch.ID)
	if err != nil || updated.ArchiveCount != 0 {
		tst.Fatalf("ArchiveCount after delete = %d err=%v", updated.ArchiveCount, err)
	}
}
