package app

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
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
func (a *App) channelPaste(c *ui.Context, topicID string) bool {
	if png, err := c.Services().ReadClipboardData(transfer.PNG).Read(transfer.PNG); err == nil && len(png) > 0 {
		a.channelAddImageBytes(topicID, png)
		return true
	}
	if paths, _ := c.Services().ReadClipboardData(transfer.FileList, transfer.URIList).Files(); len(paths) > 0 {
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
func (a *App) channelImageChip(c *ui.Context, key, name, data, mime string, remove func()) {
	p := a.palette
	tile := ui.Column(c).Key(key).Label(name).Width(64).Height(64).Radius(10).Shrink(0).
		Padding(4).Background(p.Raised).Border(1, p.Hairline).Tooltip(name)
	tile.Children(func() {
		ui.Row(c).FillWidth().Height(14).AlignItems(ui.Center).Children(func() {
			ui.Spacer(c)
			close := ui.Row(c).Width(14).Height(14).Radius(7).Shrink(0).
				Label(t("移除图片", "Remove image")).AlignItems(ui.Center).Justify(ui.Center)
			if close.Hovered() {
				close.Background(p.Hover)
			}
			close.Children(func() {
				if svg := Chrome("x"); svg != nil {
					ui.Icon(c, svg).Size(8, 8).TextColor(p.Faint)
				}
			})
			if close.Clicked() {
				remove()
			}
		})
		thumb := ui.Row(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if src := a.composerThumb(&a.channels.channelThumbs, key, data); src != nil {
				ui.Image(c, src).Width(52).Height(40).Fit(ui.Contain).Radius(4)
			}
		})
		if thumb.Clicked() {
			a.previewAttachmentData(name, data, mime)
		}
	})
}

// channelMessageImages renders a sent message's pictures under its text.
func (a *App) channelMessageImages(c *ui.Context, msg channels.Message) {
	if len(msg.Images) == 0 {
		return
	}
	ui.Row(c).Wrap().Gap(6).Children(func() {
		for i, img := range msg.Images {
			key := fmt.Sprintf("chmsg:%d:%d", msg.ID, i)
			src := a.composerThumb(&a.channels.channelThumbs, key, img.Data)
			if src == nil {
				continue
			}
			tile := ui.Row(c).Key(key).Children(func() {
				ui.Image(c, src).Width(160).Height(120).Fit(ui.Contain).Radius(6)
			})
			if tile.Clicked() {
				a.previewAttachmentData(fmt.Sprintf("image-%d", i+1), img.Data, img.MimeType)
			}
		}
	})
}
