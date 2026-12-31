package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"hash/crc32"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/files"
)

// An edit owns its attachments, even while a picker or decoder is running.
type channelImageTarget struct {
	app   *App
	topic string
	edit  *channelEdit
}

func (a *App) draftImageTarget(topic string) channelImageTarget {
	return channelImageTarget{app: a, topic: topic}
}

func (a *App) channelAddImageBytes(topicID string, data []byte) {
	a.draftImageTarget(topicID).addBytes(data)
}

func (dst channelImageTarget) load(read func() agentAttachment) {
	if dst.edit != nil {
		dst.edit.pending++
	}
	go func() {
		att := read()
		dst.app.post(func() {
			st := dst.app.channels
			if st == nil {
				return
			}
			if e := dst.edit; e != nil {
				e.pending--
				if st.edit != e || e.confirm || e.saving {
					return
				}
				if !att.IsImage {
					e.problem = t("图片读取失败或超过大小限制", "Could not read image or image too large")
					return
				}
				for _, item := range e.images {
					if att.Path != "" && item.Path == att.Path {
						return
					}
				}
				e.images = append(e.images, att)
				e.problem = ""
				e.imageRev++
				return
			}
			if att.IsImage {
				dst.app.channelAttachImage(dst.topic, att)
			}
		})
	}()
}

func (dst channelImageTarget) addBytes(data []byte) {
	if len(data) == 0 || len(data) > files.MaxAttachmentBytes {
		if len(data) > files.MaxAttachmentBytes && dst.edit != nil {
			dst.edit.problem = t("图片读取失败或超过大小限制", "Could not read image or image too large")
		}
		return
	}
	dst.load(func() agentAttachment {
		data, mime := compressImage(data, "image/png")
		return agentAttachment{Name: t("粘贴的图片", "Pasted image"), IsImage: true, MimeType: mime, Data: base64.StdEncoding.EncodeToString(data)}
	})
}

func (dst channelImageTarget) addFiles(paths []string) {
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
		dst.load(func() agentAttachment {
			att := agentAttachment{Path: path, Name: filepath.Base(path)}
			if data, err := dst.app.readBytes(context.Background(), "", path, 64<<20); err == nil {
				data, mime := compressImage(data, mime)
				if len(data) <= files.MaxAttachmentBytes {
					att.IsImage, att.MimeType = true, mime
					att.Data = base64.StdEncoding.EncodeToString(data)
				}
			}
			return att
		})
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

// paste handles a paste into the channel composer: a picture or image
// files become draft attachments; plain text falls through to the field.
func (dst channelImageTarget) paste() bool {
	if png, err := ui.Current().Clipboard().Data(transfer.PNG).Read(transfer.PNG); err == nil && len(png) > 0 {
		dst.addBytes(png)
		return true
	}
	if paths, _ := ui.Current().Clipboard().Data(transfer.FileList, transfer.URIList).Files(); len(paths) > 0 {
		dst.addFiles(paths)
		return true
	}
	return false
}

// pick opens the local file dialog. Inline base64 crosses SSH to
// remote members too, so no remote pick palette is needed here.
func (dst channelImageTarget) pick() {
	a := dst.app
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
		a.post(func() {
			if dst.edit == nil || a.channels != nil && a.channels.edit == dst.edit && !dst.edit.confirm && !dst.edit.saving {
				dst.addFiles(paths)
			}
		})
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
			if src := a.composerThumb(&a.channels.channelThumbs, channelThumbKey(key, data), data); src != nil {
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
			src := a.composerThumb(&a.channels.channelThumbs, channelThumbKey(key, img.Data), img.Data)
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

// Replacing an image in place can preserve both its index and encoded length.
func channelThumbKey(key, data string) string {
	return fmt.Sprintf("%s:%x", key, crc32.ChecksumIEEE([]byte(data)))
}

func channelImagesSig(images []acp.Image) string {
	if len(images) == 0 {
		return ""
	}
	var b strings.Builder
	for i, img := range images {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s:%x", img.MimeType, crc32.ChecksumIEEE([]byte(img.Data)))
	}
	return b.String()
}
