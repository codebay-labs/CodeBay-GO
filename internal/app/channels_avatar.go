package app

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

//go:embed assets/avatars/people.jpg
var portraitSheet []byte

// Preset IDs stay stable. Cache both gaze directions once, normalizing
// portraits 3, 4, 5 and 11 which face left in the original artwork.
type portraitDirections struct {
	right, left [16]*ui.Bitmap
}

var directionalPortraits = sync.OnceValue(func() portraitDirections {
	var portraits portraitDirections
	sheet, err := jpeg.Decode(bytes.NewReader(portraitSheet))
	if err != nil {
		return portraits
	}
	for i := range portraits.right {
		right, left := portraitTiles(sheet, i)
		portraits.right[i] = ui.NewBitmap(right)
		portraits.left[i] = ui.NewBitmap(left)
	}
	return portraits
})

func memberPortraits() [16]*ui.Bitmap { return directionalPortraits().right }

func portraitTiles(sheet image.Image, i int) (right, left *image.RGBA) {
	side := sheet.Bounds().Dx() / 4
	x, y := i%4*side, i/4*side
	tile := image.NewRGBA(image.Rect(0, 0, side-4, side-4))
	draw.Draw(tile, tile.Bounds(), sheet, image.Pt(x+2, y+2), draw.Src)
	flipped := image.NewRGBA(tile.Bounds())
	for y := 0; y < tile.Bounds().Dy(); y++ {
		for x := 0; x < tile.Bounds().Dx(); x++ {
			flipped.SetRGBA(tile.Bounds().Dx()-1-x, y, tile.RGBAAt(x, y))
		}
	}
	switch i + 1 {
	case 3, 4, 5, 11:
		return flipped, tile
	default:
		return tile, flipped
	}
}

func directionalPortraitSource(key string, faceLeft bool) ui.ImageSource {
	id, ok := strings.CutPrefix(key, "portrait:")
	n, err := strconv.Atoi(id)
	if !ok || err != nil || n < 1 || n > 16 {
		return nil
	}
	directions := directionalPortraits()
	img := directions.right[n-1]
	if faceLeft {
		img = directions.left[n-1]
	}
	if img == nil {
		return nil
	}
	return img
}

func (st *channelsState) avatarSource(key string) ui.ImageSource {
	if strings.HasPrefix(key, "portrait:") {
		return directionalPortraitSource(key, false)
	}
	data, ok := strings.CutPrefix(key, "photo:")
	if !ok || st == nil || len(data) > 128<<10 {
		return nil
	}
	if src, ok := st.avatarCache[key]; ok {
		return src
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != avatarSide || cfg.Height != avatarSide {
		return nil
	}
	src, err := ui.DecodeImage(raw)
	if err != nil {
		return nil
	}
	if st.avatarCache == nil || len(st.avatarCache) >= 64 {
		st.avatarCache = make(map[string]ui.ImageSource)
	}
	st.avatarCache[key] = src
	return src
}

// Uploaded desktop avatars are mapped to the same friendly palette as presets.
// Keep the mapping deterministic across machines without rewriting synchronized
// historical records. Explicitly choosing a preset persists its normal ID.
func desktopPortraitKey(key string) string {
	if strings.HasPrefix(key, "photo:") {
		return fmt.Sprintf("portrait:%d", 1+feishuStableHash(key)%16)
	}
	return key
}

func desktopMemberPortraitKey(m channels.Member) string {
	if key := desktopPortraitKey(m.Avatar); key != "" {
		return key
	}
	seed := m.ID + "|" + m.Label() + "|" + m.AgentKind
	return fmt.Sprintf("portrait:%d", 1+feishuStableHash(seed)%16)
}

func (a *App) drawMemberPortrait(key string, size float32) bool {
	if key == "" {
		return false
	}
	src := a.channels.avatarSource(desktopPortraitKey(key))
	if src == nil {
		return false
	}
	ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(size), s.Height(size), s.Radius(size/2), s.NoShrink(true))
	return true
}

func (a *App) memberMark(m channels.Member, size float32, ink s.Color) {
	if !a.drawMemberPortrait(desktopMemberPortraitKey(m), size) {
		AgentMark(m.AgentKind, size, ink)
	}
}

func (a *App) drawMemberPortraitCircle(key string, size float32) bool {
	return a.drawDirectionalPortrait(key, size, false)
}

func (a *App) drawDirectionalPortrait(key string, size float32, faceLeft bool) bool {
	src := directionalPortraitSource(desktopPortraitKey(key), faceLeft)
	if src == nil {
		return false
	}
	ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(size), s.Height(size), s.Radius(size/2), s.NoShrink(true))
	return true
}

func (a *App) memberCircleMark(m channels.Member, size float32, ink s.Color) {
	if a.drawMemberPortraitCircle(desktopMemberPortraitKey(m), size) {
		return
	}
	p := a.palette
	tint := feishuGroupColor(m.Label() + "|" + m.AgentKind)
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Background(hexaAlpha(tint, 0.14)), s.BorderWidth(1.5), s.BorderColor(hexaAlpha(tint, 0.42)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		if AgentIcon(m.AgentKind) != nil {
			AgentMark(m.AgentKind, size*0.56, ink)
			return
		}
		initial := "?"
		if r := []rune(strings.TrimSpace(m.Label())); len(r) > 0 {
			initial = strings.ToUpper(string(r[0]))
		}
		ui.Text(initial).Style(s.FontSize(size*0.38), s.FontWeight(s.Bold), s.TextColor(p.Ink))
	})
}

const avatarSide = 160

// Persist only a small square thumbnail, without source metadata or paths.
func (a *App) readMemberPhoto(path string) (string, error) {
	data, err := a.readBytes(context.Background(), "", path, 64<<20)
	if err != nil {
		return "", err
	}
	f := bytes.NewReader(data)
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return "", err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 24000000/cfg.Height {
		return "", fmt.Errorf("image exceeds 24 MP")
	}
	if _, err = f.Seek(0, 0); err != nil {
		return "", err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return "", err
	}
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	start := b.Min.Add(image.Pt((b.Dx()-side)/2, (b.Dy()-side)/2))
	out := image.NewRGBA(image.Rect(0, 0, avatarSide, avatarSide))
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(out, out.Bounds(), src, image.Rectangle{Min: start, Max: start.Add(image.Pt(side, side))}, draw.Over, nil)
	var buf bytes.Buffer
	if err = jpeg.Encode(&buf, out, &jpeg.Options{Quality: 90}); err != nil {
		return "", err
	}
	return "photo:" + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func (a *App) pickMemberPhoto(st *channelsState) {
	st.avatarRequest++
	req := st.avatarRequest
	st.avatarLoading = true
	a.pickAvatarPhoto(a.win, t("选择成员头像", "Choose member photo"), func(key string, err error) {
		if a.channels != st || !st.memModalOpen || st.avatarRequest != req {
			return
		}
		st.avatarLoading = false
		if err != nil {
			st.memModalErr = avatarReadError()
			return
		}
		if key != "" {
			st.memModalAvatar = desktopPortraitKey(key)
			st.memModalErr = ""
		}
	})
}

func avatarReadError() string {
	return t("无法读取头像，请选择 2400 万像素以内的 JPG、PNG 或 WebP 图片。", "Choose a valid JPG, PNG or WebP image up to 24 MP.")
}

func (a *App) pickAvatarPhoto(parent *mygo.Window, title string, done func(string, error)) {
	opts := mygo.OpenDialogOptions{Parent: parent, Title: title, Filters: []mygo.FileFilter{{Name: t("图片", "Images"), Extensions: []string{"jpg", "jpeg", "png", "webp"}}}}
	go func() {
		paths, err := mygo.Dialog.Open(opts)
		var key string
		if err == nil && len(paths) > 0 {
			key, err = a.readMemberPhoto(paths[0])
		}
		a.post(func() {
			done(key, err)
		})
	}()
}

func (a *App) memberAvatarPicker(st *channelsState) {
	p := a.palette
	label := t("更换头像", "Change avatar")
	btn := ui.ButtonBase().Label(label).Tooltip(label).Style(s.Width(44), s.Height(44), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(12), s.Hover(s.Background(p.SelectedRow)))
	btn.Children(func() {
		a.memberAgentAvatar(st.memModalAvatar, st.memModalAgent, 42, st.memModalEnabled)
		ui.Box().Style(s.Position(s.Absolute), s.Right(-3), s.Bottom(-2), s.Width(17), s.Height(17), s.Radius(9), s.Background(p.Brand), s.BorderWidth(1), s.BorderColor(p.Surface), s.Align(s.Center), s.Justify(s.Center)).Children(func() { ui.Icon(Chrome("edit-topic")).Style(s.Width(10), s.Height(10), s.TextColor(hex(0xffffff))) })
	})
	a.avatarMenu(btn, p, t("成员头像", "Member avatar"), st.memModalAvatar, false, func(key string) {
		st.avatarRequest++
		st.avatarLoading = false
		st.memModalAvatar = key
		st.memModalErr = ""
	}, func() { a.pickMemberPhoto(st) })
}

func (a *App) avatarMenu(btn ui.Element, _ Palette, title, current string, faceLeft bool, save func(string), pick func()) {
	open := ui.NewSignal(false)
	btn.OnClick(func() { open.Set(!open.Peek()) })
	ui.Popover(btn, open, func(ui.Element) {
		pp := a.popoverPalette()
		choose := func(key string) { open.Set(false); save(key) }
		ui.Column().Style(s.Padding(10), s.Gap(6)).Children(func() {
			ui.Text(title).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(pp.Ink))
			for r := range 4 {
				ui.Row().Style(s.Gap(6)).Children(func() {
					for c := range 4 {
						n := r*4 + c + 1
						id := "portrait:" + strconv.Itoa(n)
						tile := ui.ButtonBase().Label(fmt.Sprintf(t("头像 %d", "Portrait %d"), n)).Style(s.Width(52), s.Height(52), s.Radius(26), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(pp.SelectedRow)))
						if desktopPortraitKey(current) == id {
							tile.Style(s.BorderWidth(1.5), s.BorderColor(pp.Brand))
						}
						tile.Children(func() { a.drawDirectionalPortrait(id, 44, faceLeft) })
						tile.OnClick(func() { choose(id) })
					}
				})
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Button(t("使用默认", "Default")).Style(s.FontSize(11.5)).OnClick(func() { choose("") })
				ui.Spacer()
				ui.Button(t("从图片选用预设…", "Pick preset from image…")).Style(s.FontSize(11.5)).OnClick(func() { open.Set(false); pick() })
			})
		})
	})
}

const defaultChannelAvatar = "portrait:12"

func (a *App) myChannelAvatar() string {
	if key := settingsString(a.settingsValues, "ui", "channelAvatar"); key != "" {
		return desktopPortraitKey(key)
	}
	return defaultChannelAvatar
}

func (a *App) saveChannelAvatar(key string) {
	a.channelAvatarRequest++
	var value any
	if key != "" && key != defaultChannelAvatar {
		value = key
	}
	if err := a.saveSetting([]string{"ui", "channelAvatar"}, value); err != nil {
		a.err = t("保存头像失败：", "Could not save avatar: ") + err.Error()
		return
	}
	a.invalidateMainWindow()
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
}

// Only the portrait watches the preference, so changing it keeps the timeline mounted.
func (a *App) personalAvatar(settingsPage bool) {
	p, parent := a.palette, a.win
	if settingsPage {
		p, parent = a.settingsPalette(), a.settingsDialogWindow()
	}
	watchUI(a.myChannelAvatar, func(key string) {
		label := t("更换我的头像", "Change my avatar")
		btn := ui.ButtonBase().Label(label).Tooltip(label).Style(s.Height(32), s.NoShrink(true), s.Radius(16), s.Align(s.Center), s.Justify(s.Center))
		if !settingsPage {
			btn.Style(s.Width(32))
		}
		btn.Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				if !a.drawDirectionalPortrait(key, 32, true) {
					a.drawDirectionalPortrait(defaultChannelAvatar, 32, true)
				}
				if settingsPage {
					ui.Text(t("更换…", "Change…")).Style(s.FontSize(12), s.TextColor(p.Brand))
				}
			})
		})
		a.avatarMenu(btn, p, t("我的头像", "My avatar"), key, true, a.saveChannelAvatar, func() {
			a.channelAvatarRequest++
			req := a.channelAvatarRequest
			a.pickAvatarPhoto(parent, t("选择我的头像", "Choose my avatar"), func(photo string, err error) {
				if req != a.channelAvatarRequest {
					return
				}
				if err != nil {
					a.err = avatarReadError()
					return
				}
				if photo != "" {
					a.saveChannelAvatar(desktopPortraitKey(photo))
				}
			})
		})
	})
}
