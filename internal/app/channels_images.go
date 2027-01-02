package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"hash/crc32"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/protocol"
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
	if msg.SenderType == channels.SenderMember {
		tileW, tileH = 300, 135
	} else if len(msg.Images) > 1 {
		tileW, tileH = 112, 80
	}
	row := ui.Row().Style(s.Wrap(true), s.Gap(10))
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
				s.Width(tileW), s.Height(tileH), s.MaxWidth(s.Percent(100)), s.Radius(12), s.NoShrink(true),
				s.Background(p.Surface), s.BorderWidth(0),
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

// The pointer identifies one request, even when the same link is reopened.
type channelLinkedPreview struct {
	files.Preview
	loading   bool
	highlight bool
	cancel    context.CancelFunc
}

func (a *App) openChannelFileLink(channel, topic string, message int64, target string) {
	if message <= 0 || a.channels == nil {
		return
	}
	target = strings.TrimPrefix(strings.TrimPrefix(target, "codebay-file://"), "file://")
	path, anchor, hasAnchor := strings.Cut(target, "#")
	if !hasAnchor {
		path, anchor = splitPathLine(path)
	}
	if path == "" || strings.Contains(path, "://") || strings.HasPrefix(path, "//") {
		return
	}
	if decoded, err := url.PathUnescape(path); err == nil {
		path = decoded
	}
	start, end, _ := strings.Cut(anchor, "-")
	line, _ := strconv.Atoi(strings.TrimPrefix(start, "L"))
	endLine, _ := strconv.Atoi(strings.TrimPrefix(end, "L"))
	st := a.channels
	d := &st.dock
	d.resetFilePreview()
	d.previewOpen = true
	d.previewTopic = topic
	d.previewArtifact = channels.Artifact{Name: filepath.Base(path), Message: message}
	ref := &channelLinkedPreview{loading: true, highlight: line > 0}
	d.previewLink = ref
	a.notifyChannelsUI()
	if err := a.channelGW().daemon(); err != nil {
		ref.loading = false
		d.previewErr = err.Error()
		return
	}
	rpc := a.agentRPC
	ctx, cancel := context.WithCancel(context.Background())
	ref.cancel = cancel
	go func() {
		defer cancel()
		file, err := rpc.channelFilePreview(ctx, channel, topic, message, path, line, endLine)
		var data []byte
		if err == nil && file.Kind == "image" {
			data, err = base64.StdEncoding.DecodeString(file.Data)
		}
		a.post(func() {
			if a.channels != st || d.previewLink != ref || !d.previewOpen {
				return
			}
			defer a.notifyChannelsUI()
			ref.loading = false
			if err != nil {
				var pe *protocol.Error
				switch {
				case isNotFoundRPCError(err):
					d.previewErr = fmt.Sprintf(t("找不到文件 %s，请确认路径和版本是否仍然有效。", "File %s was not found. Check the path and version."), path)
				case errors.Is(err, errChannelPreviewChanged):
					d.previewErr = t("文件已更新，请重新打开预览。", "The file changed. Reopen the preview.")
				case errors.As(err, &pe) && pe.Code == protocol.CodeConflict:
					d.previewErr = t("路径缩写匹配多个目录，请使用包含完整版本号的路径。", "Several directories match this abbreviation. Use the full version path.")
				default:
					d.previewErr = deliverableReadError(err)
				}
				return
			}
			file.Data = ""
			ref.Preview = file
			d.previewArtifact.Name = file.Name
			d.previewArtifact.Size = int(file.Bytes)
			d.previewArtifact.Mime = file.MimeType
			switch file.Kind {
			case "text":
				d.previewText = file.Text
				d.previewTruncated = file.Truncated || file.StartLine > 1
			case "image":
				src, decodeErr := ui.DecodeImage(data)
				if decodeErr != nil {
					d.previewErr = decodeErr.Error()
					return
				}
				d.previewImageSrc = src
				d.previewImageRaw = data
				d.previewImageW, d.previewImageH = file.Width, file.Height
			default:
				d.previewBinary = true
			}
		})
	}()
}

var errChannelPreviewChanged = errors.New("file changed during preview")

// The desktop editor needs a buffer starting at line one. Keep the clicked
// range separate from the range requested over the bounded preview RPC.
func (rpc *agentClient) channelFilePreview(ctx context.Context, channel, topic string, message int64, path string, line, endLine int) (files.Preview, error) {
	params := map[string]any{"channel_id": channel, "topic_id": topic, "message_id": message, "path": path, "line": 1, "end_line": 5000}
	var file files.Preview
	if err := rpc.callRPC(protocol.MethodChannelsFilePreview, params, &file); err != nil {
		return file, err
	}
	file.TargetLine = line
	file.TargetEndLine = max(line, endLine)
	if file.Kind != "text" || !file.HasMore {
		return file, nil
	}
	// Re-read the boundary line in case the byte budget cut it mid-line.
	const maxBytes = 2 << 20
	var text strings.Builder
	for page := 1; file.HasMore && page < 64 && file.EndLine > 1; page++ {
		if text.Len()+len(file.Text) >= maxBytes {
			break
		}
		if err := ctx.Err(); err != nil {
			return file, err
		}
		params["offset"] = file.EndLine
		var next files.Preview
		if err := rpc.callRPC(protocol.MethodChannelsFilePreview, params, &next); err != nil {
			return file, err
		}
		if next.Kind != "text" || next.Path != file.Path || next.Remote != file.Remote || next.Bytes != file.Bytes || next.ModTime != file.ModTime || next.Source != file.Source || next.Digest != file.Digest {
			return file, errChannelPreviewChanged
		}
		if next.StartLine != file.EndLine || next.EndLine <= file.EndLine {
			break
		}
		cut := strings.LastIndexByte(file.Text, '\n') + 1
		if text.Len()+cut+len(next.Text) > maxBytes {
			break
		}
		text.WriteString(file.Text[:cut])
		file.Text = next.Text
		file.EndLine, file.TotalLines = next.EndLine, next.TotalLines
		file.Truncated, file.HasMore, file.NextOffset = next.Truncated, next.HasMore, next.NextOffset
	}
	text.WriteString(file.Text)
	file.Text = text.String()
	return file, nil
}
