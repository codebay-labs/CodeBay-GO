package app

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/files"
)

// channelAddImageBytes takes a clipboard picture into the topic's draft.
func (a *App) channelAddImageBytes(topicID string, data []byte) {
	if len(data) == 0 || len(data) > files.MaxAttachmentBytes {
		return
	}
	go func() {
		data, mime := compressImage(data, "image/png")
		a.post(func() {
			a.channelAttachImage(topicID, agentAttachment{
				Name: t("粘贴的图片", "Pasted image"), IsImage: true,
				MimeType: mime, Data: base64.StdEncoding.EncodeToString(data),
			})
		})
	}()
}

// channelAddImageFiles takes dropped or picked pictures; non-pictures are
// ignored, the channel composer carries pictures only. Reading and shrinking
// happens off the main thread, as in the agent composer.
func (a *App) channelAddImageFiles(topicID string, paths []string) {
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		mime, ok := imageMime(path)
		if !ok {
			continue
		}
		go func(path, mime string) {
			att := agentAttachment{Path: path, Name: filepath.Base(path)}
			if data, err := os.ReadFile(path); err == nil {
				data, mime = compressImage(data, mime)
				if len(data) <= files.MaxAttachmentBytes {
					att.IsImage, att.MimeType = true, mime
					att.Data = base64.StdEncoding.EncodeToString(data)
				}
			}
			a.post(func() { a.channelAttachImage(topicID, att) })
		}(path, mime)
	}
}

// channelAttachImage appends unless the draft already carries that path;
// pasted pictures have no path and always append.
func (a *App) channelAttachImage(topicID string, att agentAttachment) {
	if a.channels == nil {
		return
	}
	if att.Path != "" {
		for _, existing := range a.channels.draftImages[topicID] {
			if existing.Path == att.Path {
				return
			}
		}
	}
	a.channels.draftImages[topicID] = append(a.channels.draftImages[topicID], att)
}

// channelPaste handles a paste into the channel composer: a picture or image
// files become draft attachments; plain text falls through to the field.
func (a *App) channelPaste(topicID string) bool {
	if png, err := ui.Current().Clipboard().Data(transfer.PNG).Read(transfer.PNG); err == nil && len(png) > 0 {
		a.channelAddImageBytes(topicID, png)
		return true
	}
	if paths, _ := ui.Current().Clipboard().Data(transfer.FileList, transfer.URIList).Files(); len(paths) > 0 {
		a.channelAddImageFiles(topicID, paths)
		return true
	}
	return false
}

// channelPickImages opens the local file dialog. Inline base64 crosses SSH to
// remote members too, so no remote pick palette is needed here.
func (a *App) channelPickImages(topicID string) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:      a.win,
			Title:       t("添加图片", "Add images"),
			ButtonLabel: t("添加", "Add"),
			Multiple:    true,
		})
		if err != nil {
			a.post(func() { a.err = err.Error() })
			return
		}
		if len(paths) == 0 {
			return
		}
		a.post(func() { a.channelAddImageFiles(topicID, paths) })
	}()
}

// channelImageChip is the composer's picture tile: the picture itself is the
// chip, hovering floats a remove badge, clicking opens the lightbox. Its decode
// cache lives on channelsState, released with closeChannels.
// shortcut: no eviction until closeChannels; add an LRU if drafts ever bite.
func (a *App) channelImageChip(key, name, data, mime string, remove func()) {
	p := a.palette
	tile := ui.Column().Key(key).Label(name).Style(s.Width(64), s.Height(64), s.Radius(10), s.NoShrink(true), s.Padding(4), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline)).Tooltip(name)
	tile.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(14), s.Align(s.Center)).Children(func() {
			ui.Spacer()
			close := ui.Row().Style(s.Width(14), s.Height(14), s.Radius(7), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Label(t("移除图片", "Remove image"))
			close.Style(s.Hover(s.Background(p.Hover)))
			close.Children(func() {
				if svg := Chrome("x"); svg != nil {
					ui.Icon(svg).Style(s.Width(8), s.Height(8), s.TextColor(p.Faint))
				}
			})
			close.OnClick(func() {
				remove()
			})
		})
		thumb := ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			if src := a.composerThumb(&a.channels.channelThumbs, key, data); src != nil {
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(52), s.Height(40), s.Radius(4))
			}
		})
		thumb.OnClick(func() {
			a.previewAttachmentData(name, data, mime)
		})
	})
}

// channelMessageImages renders a sent message's pictures above its text in
// uniform framed tiles. Multiple pictures share a compact fixed tile size so
// mixed aspect ratios align neatly; clicking opens the uncropped lightbox.
func (a *App) channelMessageImages(msg channels.Message, alignEnd bool) {
	if len(msg.Images) == 0 {
		return
	}
	p := a.palette
	tileW, tileH := float32(168), float32(105)
	if len(msg.Images) > 1 {
		tileW, tileH = 112, 80
	}
	row := ui.Row().Style(s.Wrap(true), s.Gap(6))
	if alignEnd {
		row.Style(s.AlignSelf(s.End), s.MaxWidth(s.Percent(100)), s.Justify(s.End))
	}
	row.Children(func() {
		for i, img := range msg.Images {
			key := fmt.Sprintf("chmsg:%d:%d", msg.ID, i)
			src := a.composerThumb(&a.channels.channelThumbs, key, img.Data)
			if src == nil {
				continue
			}
			label := fmt.Sprintf("%s %d", t("图片", "Image"), i+1)
			tile := ui.Row().Key(key).Label(label).Style(
				s.Width(tileW), s.Height(tileH), s.Radius(8), s.NoShrink(true),
				s.Padding(3), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline),
				s.Overflow(s.Clip),
			).Children(func() {
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
			})
			tile.OnClick(func() {
				a.previewAttachmentData(fmt.Sprintf("image-%d", i+1), img.Data, img.MimeType)
			})
		}
	})
}
