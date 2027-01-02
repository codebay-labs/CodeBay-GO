package app

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/codebay-labs/codebay-go/internal/htmlbundle"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (d *deliverableDemo) releaseContent() {
	if d.web != nil {
		d.web.Destroy()
		d.web = nil
	}
	if d.preview != nil {
		d.preview.Close()
		d.preview = nil
	}
	d.image = nil
	d.text = ""
	d.binary = false
}
func (d *deliverableDemo) close() {
	d.generation++
	d.releaseContent()
}
func (a *App) activeDeliverablePreview() *deliverableDemo {
	if a.channels == nil || a.mode() != protocol.WorkspaceChannels {
		return nil
	}
	return a.channels.dock.demo
}

func (a *App) closeDeliverablePreview() {
	if a.channels == nil || a.channels.dock.demo == nil {
		return
	}
	d := a.channels.dock.demo
	a.channels.dock.demo = nil
	d.close()
	a.notifyChannelsUI()
	a.refreshModel()
}

func (a *App) beginDeliverableDemo(title string, load func() ([]byte, string, error)) {
	if a.channels == nil {
		return
	}
	anchor := a.captureChannelTimeline()
	a.closeDeliverablePreview()
	d := &deliverableDemo{returnAnchor: anchor, title: title, load: load}
	a.channels.dock.demo = d
	a.loadDemoContent(d)
}

func (a *App) loadDemoContent(d *deliverableDemo) {
	if d == nil || d.load == nil {
		return
	}
	d.close()
	gen := d.generation
	d.loading, d.err = true, ""
	d.rev++
	a.notifyChannelsUI()
	a.refreshModel()
	load, f := d.load, d.file
	go func() {
		data, mime, err := load()
		var preview *htmlbundle.Preview
		var raster ui.ImageSource
		var text string
		binary := false
		if err == nil {
			switch {
			case mime == htmlbundle.MIME || strings.HasPrefix(strings.ToLower(mime), "text/html"):
				preview, err = htmlbundle.StartPreview(data, mime)
			case strings.EqualFold(strings.TrimSpace(strings.Split(mime, ";")[0]), "image/svg+xml") || strings.HasSuffix(strings.ToLower(f.Name), ".svg"):
				// SVG is rendered only as an image, not a document with script
				// privileges. The existing sandbox isolates all its resources.
				if len(data) > 2<<20 {
					binary = true
					break
				}
				wrapped := []byte("<!doctype html><meta charset=utf-8><style>html,body{height:100%;margin:0;display:grid;place-items:center;background:white}img{max-width:96%;max-height:96vh}</style><img src=\"data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(data) + "\">")
				preview, err = htmlbundle.StartPreview(wrapped, "text/html")
			case isArtifactImage(f):
				if cfg, _, e := image.DecodeConfig(bytes.NewReader(data)); e == nil && cfg.Width > 0 && cfg.Height > 0 && int64(cfg.Width)*int64(cfg.Height) <= 24_000_000 {
					raster, err = ui.DecodeImage(data)
				} else {
					binary = true
				}
			case isArtifactText(f, data):
				n := min(len(data), maxArtifactPreviewBytes)
				for n < len(data) && n > 0 && !utf8.RuneStart(data[n]) {
					n--
				}
				text = string(data[:n])
				if n < len(data) {
					text += "\n\n" + t("仅显示文件前 4 MiB，下载可查看完整文件。", "Preview is limited; download the full file.")
				}
			default:
				binary = true
			}
		}
		a.post(func() {
			if a.channels == nil || a.channels.dock.demo != d || d.generation != gen {
				if preview != nil {
					preview.Close()
				}
				return
			}
			d.loading = false
			d.preview, d.image, d.text, d.binary = preview, raster, text, binary
			if err != nil {
				d.err = deliverableReadError(err)
			}
			if err == nil && preview != nil && a.win != nil {
				web, webErr := a.win.NewWebView(mygo.WebViewOptions{Page: mygo.PageOptions{Untrusted: true, DevTools: mygo.DevToolsDisabled, Session: mygo.NewEphemeralSession()}})
				if webErr == nil {
					web.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
						if e.URL != preview.URL && !strings.HasPrefix(e.URL, preview.URL+"#") {
							e.PreventDefault()
						}
					})
					webErr = web.Page().LoadURL(preview.URL)
				}
				if webErr != nil {
					if web != nil {
						web.Destroy()
					}
					d.err = webErr.Error()
				} else {
					d.web = web
				}
			}
			d.rev++
			a.notifyChannelsUI()
		})
	}()
}

func (a *App) desktopArtifactPreviewSidebar(d *deliverableDemo) {
	p := a.palette
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(10, 12), s.Gap(8)).Children(func() {
		back := ui.ButtonBase().Label(t("返回原消息", "Back to conversation")).Style(s.Width(s.Fill), s.Height(32), s.Radius(6), s.Padding(0, 6), s.Gap(7), s.Align(s.Center), s.Justify(s.Start), s.Hover(s.Background(p.DrawerHover)))
		back.Children(func() {
			ui.Icon(Chrome("chevron-left")).Style(s.Width(16), s.Height(16), s.TextColor(p.Muted))
			ui.Text(t("返回原消息", "Back to conversation")).Style(s.FontSize(13), s.FontWeight(400), s.TextColor(p.Ink))
		})
		back.OnClick(func() { a.backFromDeliverablePreview(d) })
		ui.Text(t("话题成果", "Topic deliverables")).Style(s.FontSize(15), s.FontWeight(550), s.TextColor(p.Ink), s.Padding(9, 4, 3, 4))
		watchUI(func() uint64 { return d.rev }, func(uint64) {
			files := d.files()
			title := d.title
			for _, ch := range a.channels.list {
				if top, ok := ch.TopicByID(d.topicID); ok {
					title = top.Title
					break
				}
			}
			ui.Text(fmt.Sprintf("%s · %d", title, len(files))).Style(s.FontSize(11), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…")).Tooltip(title)
			ui.ScrollView().TrackScroll(a.scrollState("artifact-preview-files:"+d.topicID)).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(2)).Children(func() {
				for _, f := range files {
					f := f
					active := f.ID == d.file.ID
					btn := ui.ButtonBase().Label(f.Name).Style(s.Width(s.Fill), s.Height(36), s.Gap(7), s.Padding(0, 7), s.Radius(6), s.Align(s.Center), panelRowState(p, active))
					btn.Children(func() {
						ui.Icon(Chrome(artifactWorkspaceIcon(f))).Style(s.Width(16), s.Height(16), s.TextColor(p.Muted), s.NoShrink(true))
						ui.Text(f.Name).Style(s.FontSize(12.5), s.FontWeight(400), s.TextColor(p.Ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(f.Name)
						if f.Version > 0 {
							ui.Text(fmt.Sprintf("v%d", f.Version)).Style(s.FontSize(10.5), s.TextColor(p.Muted))
						}
					})
					btn.OnClick(func() {
						if !active {
							a.loadDemoArtifact(d, f)
						}
					})
				}
			})
		})
	})
}

// Back restores the conversation and exact reading anchor that opened the
// workspace. Locate/quote explicitly navigates to the selected publication.
func (a *App) backFromDeliverablePreview(d *deliverableDemo) {
	if a.channels == nil || a.channels.dock.demo != d {
		return
	}
	anchor := d.returnAnchor
	a.closeDeliverablePreview()
	if anchor == nil || anchor.topicID != a.channels.activeTopicID {
		return
	}
	st := a.channels
	st.previewReturn = anchor
	st.scrollTarget = 0
	// A busy conversation may evict the former live page while the preview
	// was open. Keep its bounded snapshot available as a history page rather
	// than jumping down to newly arrived messages.
	visible := st.timelineMessages(anchor.topicID)
	rows := a.channelRowsForTopic(anchor.topicID, visible)
	if channelRowIndexForMessage(rows, anchor.rowID) < 0 {
		if len(visible) > 0 && visible[0].ID > anchor.rowID && len(anchor.page.page) > 0 {
			st.history = anchor.page
			st.history.newer = true
		} else if len(rows) > 0 {
			// A deletion or edit may remove the old row. Do not resurrect
			// it from the captured page; choose the closest surviving row.
			i := slices.IndexFunc(rows, func(row channelDisplayRow) bool { return row.msg.ID >= anchor.rowID })
			if i < 0 {
				i = len(rows) - 1
			}
			anchor.rowID = rows[i].msg.ID
		}
	}
	a.notifyChannelsUI()
	a.refreshModel()
}

func (a *App) returnToArtifactOrigin(d *deliverableDemo, feedback bool) {
	channelID, topicID, id := d.channelID, d.topicID, d.file.Message
	a.closeDeliverablePreview()
	if channelID == "" || topicID == "" || id <= 0 {
		return
	}
	if a.channels.activeTopicID != topicID {
		a.selectTopic(channelID, topicID)
	}
	if !a.jumpToChannelMessage(topicID, id) {
		return
	}
	if feedback {
		msg, err := a.channelGW().TopicMessage(topicID, id)
		if err != nil {
			a.err = err.Error()
			return
		}
		a.quoteChannelMessage(msg)
		a.notifyChannelsUI()
	}
}
