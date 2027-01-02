package app

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"testing"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func publicationFixtureReply(id, trigger int64, member string) channels.Message {
	return channels.Message{ID: id, TriggerID: trigger, SenderType: channels.SenderMember, SenderID: member, ChannelID: "ch", TopicID: "topic", Source: "codebay_ui", Status: channels.MessageDone, Text: "completed"}
}
func publicationFixtureFile(id, trigger int64, member string, name string) channels.Message {
	m := publicationFixtureReply(id, trigger, member)
	m.Source, m.WorkAction, m.Text = "channel_mcp", "artifact_publish", name
	return m
}
func publicationFixtureUser(id int64) channels.Message {
	return channels.Message{ID: id, SenderType: channels.SenderUser, Status: channels.MessageDone, ChannelID: "ch", TopicID: "topic", Text: "request"}
}

func TestPublicationGroupingUsesExplicitHistoricalEvidence(tst *testing.T) {
	msgs := []channels.Message{
		publicationFixtureUser(1897), publicationFixtureReply(1898, 1897, "dev"),
		publicationFixtureUser(1899), publicationFixtureFile(1900, 1897, "dev", "v1.html"), publicationFixtureFile(1901, 1897, "dev", "v1.zip"),
		publicationFixtureReply(1902, 1899, "dev"), publicationFixtureFile(1903, 1899, "dev", "v2.html"), publicationFixtureFile(1904, 1899, "dev", "v2.zip"),
	}
	turns := []channels.WorkTurn{
		{ID: 1898, Member: "dev", Trigger: 1897, Group: "old"},
		{ID: 1900, Member: "dev", Trigger: 1897, Group: "old"}, {ID: 1901, Member: "dev", Trigger: 1897, Group: "old"},
		{ID: 1902, Member: "dev", Trigger: 1899, Group: "new"}, {ID: 1903, Member: "dev", Trigger: 1899, Group: "new"}, {ID: 1904, Member: "dev", Trigger: 1899, Group: "new"},
	}
	for _, evidence := range [][]channels.WorkTurn{turns, nil} {
		rows := buildChannelDisplayRows(msgs, evidence)
		if len(rows) != 4 || rows[1].msg.ID != 1898 || rows[3].msg.ID != 1902 {
			tst.Fatalf("unexpected rows: %+v", rows)
		}
		for _, id := range []int64{1900, 1901} {
			if channelRowIndexForMessage(rows, id) != 1 {
				tst.Fatalf("old publication %d wrong stage", id)
			}
		}
		for _, id := range []int64{1903, 1904} {
			if channelRowIndexForMessage(rows, id) != 3 {
				tst.Fatalf("new publication %d wrong stage", id)
			}
		}
		if matched, _ := channelRowMatches(channels.Channel{}, rows[1], "v1.zip"); !matched {
			tst.Fatal("folded publication not searchable")
		}
	}
	// Two possible replies with the same trigger: exact PublicationTurn wins.
	retry := publicationFixtureReply(1905, 1897, "dev")
	ambiguous := publicationFixtureFile(1906, 1897, "dev", "ambiguous.svg")
	msgs = append(msgs, retry, ambiguous)
	exact := append(append([]channels.WorkTurn{}, turns...), channels.WorkTurn{ID: 1905, Group: "retry", Member: "dev", Trigger: 1897}, channels.WorkTurn{ID: 1906, PublicationTurn: 1898, Member: "dev", Trigger: 1897})
	rows := buildChannelDisplayRows(msgs, exact)
	if i := channelRowIndexForMessage(rows, 1906); i < 0 || rows[i].msg.ID != 1898 {
		tst.Fatal("explicit publication turn lost")
	}
	rows = buildChannelDisplayRows(msgs, turns)
	if i := channelRowIndexForMessage(rows, 1906); i < 0 || rows[i].msg.ID != 1906 {
		tst.Fatal("ambiguous retry attributed to a reply")
	}
	// Missing owner on a history page is independent even when its trigger
	// matches another visible reply; the exact published turn is not present.
	partial := []channels.Message{retry, ambiguous}
	rows = buildChannelDisplayRows(partial, exact)
	if len(rows) != 2 || rows[1].msg.ID != 1906 {
		tst.Fatal("missing exact publication owner was guessed")
	}
	// Conflicting workspace evidence must not be discarded and then
	// accidentally reattached by the weaker message trigger.
	conflicting := []channels.WorkTurn{{ID: 1906, Member: "dev", Trigger: 777, PublicationTurn: 1898}}
	rows = buildChannelDisplayRows([]channels.Message{msgs[1], ambiguous}, conflicting)
	if len(rows) != 2 || rows[1].msg.ID != 1906 {
		tst.Fatal("conflicting evidence fell back to trigger")
	}
}

func TestPublicationGroupingIndependentBatches(tst *testing.T) {
	a := publicationFixtureFile(1, 0, "dev", "a.html")
	b := publicationFixtureFile(2, 0, "dev", "a.zip")
	c := publicationFixtureFile(3, 0, "other", "other.png")
	d := publicationFixtureFile(4, 0, "other", "other.svg")
	e := publicationFixtureFile(5, 0, "other", "new-topic.svg")
	e.TopicID = "other-topic"
	f := publicationFixtureFile(6, 1, "other", "trigger.svg")
	f.TopicID = "other-topic"
	msgs := []channels.Message{a, b, c, d, e, f, publicationFixtureUser(7), publicationFixtureFile(8, 0, "other", "after.zip")}
	rows := buildChannelDisplayRows(msgs)
	if len(rows) != 6 || len(rows[0].extraFiles) != 1 || len(rows[1].extraFiles) != 1 {
		tst.Fatalf("grouped across boundaries: %+v", rows)
	}
	for _, tc := range []struct {
		id  int64
		row int
	}{{1, 0}, {2, 0}, {3, 1}, {4, 1}, {5, 2}, {6, 3}, {7, 4}, {8, 5}} {
		if i := channelRowIndexForMessage(rows, tc.id); i != tc.row {
			tst.Fatalf("publication %d index %d want %d", tc.id, i, tc.row)
		}
	}
	// Independent records cannot attach purely because a same member replied.
	msgs = []channels.Message{publicationFixtureReply(9, 0, "dev"), a, b}
	rows = buildChannelDisplayRows(msgs)
	if len(rows) != 2 || len(rows[0].extraFiles) != 0 || rows[1].msg.ID != a.ID {
		tst.Fatal("zero trigger attached to reply")
	}
	// A prior or different turn group must not be overwritten by fallback.
	p := publicationFixtureFile(10, 99, "dev", "old.html")
	p.TurnGroup = "old"
	r := publicationFixtureReply(11, 99, "dev")
	r.TurnGroup = "new"
	rows = buildChannelDisplayRows([]channels.Message{r, p})
	if len(rows) != 2 {
		tst.Fatal("different turn group attached via trigger")
	}
}

func TestIndependentPublicationCardExactVersionsAndPreview(tst *testing.T) {
	a, ch, member, _ := policyTestApp(tst, nil)
	h := daemonFor(tst, a)
	top := ch.Topics[0]
	var pngBytes, zipBytes bytes.Buffer
	im := image.NewRGBA(image.Rect(0, 0, 140, 70))
	draw.Draw(im, im.Bounds(), image.NewUniform(color.RGBA{R: 92, G: 147, B: 124, A: 255}), image.Point{}, draw.Src)
	if err := png.Encode(&pngBytes, im); err != nil {
		tst.Fatal(err)
	}
	zw := zip.NewWriter(&zipBytes)
	f, err := zw.Create("notes.txt")
	if err != nil {
		tst.Fatal(err)
	}
	_, _ = f.Write([]byte("archive fixture"))
	if err = zw.Close(); err != nil {
		tst.Fatal(err)
	}
	for _, item := range []struct {
		name string
		body []byte
	}{
		{"design.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60"><rect width="120" height="60" fill="#b3cbd0"/></svg>`)},
		{"snapshot.png", pngBytes.Bytes()},
		{"demo.html", []byte("<h1>Design fixture</h1>")},
		{"archive.zip", zipBytes.Bytes()},
		{"design.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="120" height="60"><rect width="120" height="60" fill="#ddb596"/></svg>`)},
	} {
		if err := h.hub.PublishFile(top.ID, item.name, item.body); err != nil {
			tst.Fatal(err)
		}
	}
	h.settle()
	arts, err := h.store.Artifacts(top.ID, false)
	if err != nil || len(arts) != 5 {
		tst.Fatalf("artifacts=%v err=%v", len(arts), err)
	}
	h.selectTopic(ch.ID, top.ID)
	h.refreshChannelsCache(ch.ID, top.ID)
	a.switchMode(workspace.Channels)
	a.dockCollapsed = true
	artByMsg := map[int64]channels.Artifact{}
	var old, new channels.Artifact
	for _, art := range arts {
		artByMsg[art.Message] = art
		if art.Name == "design.svg" && art.Version == 1 {
			old = art
		}
		if art.Name == "design.svg" && art.Version == 2 {
			new = art
		}
	}
	if old.ID <= 0 || old.ID != new.ID || old.Digest == new.Digest {
		tst.Fatal("version fixture did not publish distinct saved versions")
	}
	for i := range a.channels.messages[top.ID] {
		m := &a.channels.messages[top.ID][i]
		if _, ok := artByMsg[m.ID]; ok {
			m.SenderType = channels.SenderMember
			m.SenderID = member.ID
			m.SenderName = member.Label()
			m.Source, m.WorkAction = "channel_mcp", "artifact_publish"
			m.TriggerID = 0
			m.TurnGroup = ""
		}
	}
	a.syncChannelTimeline()
	rows := a.channelRowsForTopic(top.ID, a.channels.messages[top.ID])
	if len(rows) != 1 || len(rows[0].extraFiles) != 4 {
		tst.Fatalf("expected one independent publication card; rows=%+v", rows)
	}
	for _, art := range arts {
		if !channelRowContainsMessage(rows[0], art.Message) {
			tst.Fatalf("missing version publication %d", art.Message)
		}
	}
	tt := ui.NewTester(a.View, 1400, 1000)
	tt.Frame()
	waitForCondition(tst, tt, func() bool {
		return tt.HasText(t("共享了 5 个文件", "Shared 5 files")) && tt.HasText("archive.zip")
	}, "independent publication card and ZIP entry")
	waitForCondition(tst, tt, func() bool {
		ready := 0
		for _, entry := range a.channels.artifactThumbs.items {
			if entry.phase == "ready" {
				ready++
			}
		}
		return ready >= 2
	}, "real PNG and SVG thumbnails")
	if file := os.Getenv("CODEBAY_GROUPED_FILES_CAPTURE"); file != "" {
		out, e := os.Create(file)
		if e != nil {
			tst.Fatal(e)
		}
		if e = png.Encode(out, tt.Image()); e != nil {
			tst.Fatal(e)
		}
		out.Close()
	}
	if err := tt.Click(t("共享文件 5", "Shared files 5")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(t("共享文件详情", "Shared file details")) {
		tst.Fatal("standalone details mislabeled", tt.Texts())
	}
	for _, art := range []channels.Artifact{old, new} {
		label := fmt.Sprintf("%s · E%d v%d · %s", art.Name, art.ID, art.Version, formatArtifactSize(art.Size))
		if !tt.HasText(label) {
			tst.Fatal("missing precise publication version", label)
		}
	}
	if !tt.HasText(t("定位", "Locate")) {
		tst.Fatal("missing source locate action")
	}
	if err := tt.Click(t("定位", "Locate")); err != nil {
		tst.Fatal(err)
	}
	tt.Frame()
	if a.channels.filePopMsgID != 0 || !channelRowContainsMessage(rows[0], a.channels.highlightMsgID) {
		tst.Fatal("locating individual publication did not return to the containing card")
	}
	// Exactly the callback used by the original publication chips / details.
	a.previewChannelRecord(top.ID, old.Message)
	tt.Frame()
	if d := a.channels.dock; !d.previewOpen || d.previewArtifact.ID != old.ID || d.previewArtifact.Version != old.Version || d.previewArtifact.Digest != old.Digest || d.previewImageSrc == nil {
		tst.Fatal("old publication did not open its exact visual SVG version")
	}
}
