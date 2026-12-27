package main

import (
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/codebay-labs/codebay-go/internal/chatbridge"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
)

const pairQRSize = 300

var (
	pairPage  = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Gap(12), s.Align(s.Center), s.Justify(s.Center))
	pairTitle = s.Of(s.FontSize(24), s.FontWeight(s.Bold))
	pairSub   = s.Of(s.FontSize(15), s.FontWeight(s.Medium))
	pairMuted = s.Of(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
	pairHint  = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
)

func renderPairQR(payload string) (*ui.Bitmap, error) {
	code, err := qrcode.New(payload, qrcode.Medium)
	if err != nil {
		return nil, errors.New("render pairing QR")
	}
	return ui.NewBitmap(code.Image(pairQRSize)), nil
}

func pairStateTitle(state chatbridge.PairState) string {
	switch state {
	case chatbridge.PairStateActive:
		return t("请用手机扫码配对", "Scan with your phone to pair")
	case chatbridge.PairStateExpired:
		return t("二维码已过期", "QR code expired")
	case chatbridge.PairStatePaired:
		return t("已配对", "Paired")
	case chatbridge.PairStateRevoked:
		return t("二维码已撤销", "Code revoked")
	default:
		return t("准备中", "Preparing")
	}
}

func pairStateDetail(state chatbridge.PairState, remainingSeconds int) string {
	switch state {
	case chatbridge.PairStateActive:
		if remainingSeconds < 0 {
			remainingSeconds = 0
		}
		seconds := strconv.Itoa(remainingSeconds)
		return t("有效期剩余 "+seconds+" 秒", "Expires in "+seconds+"s")
	case chatbridge.PairStateExpired:
		return t("请点击刷新，然后在手机上重新扫码。", "Refresh, then scan again on the phone.")
	case chatbridge.PairStatePaired:
		return t("手机将自动进入群列表；需要配对另一台设备时请刷新二维码。", "The phone enters the group list; refresh to pair another device.")
	case chatbridge.PairStateRevoked:
		return t("请点击刷新后重新扫码。", "Refresh and scan again.")
	default:
		return t("正在准备一次性二维码…", "Preparing a one-time QR code…")
	}
}

func pairAppName() string {
	return t("CodeBay Chat 桥接", "CodeBay Chat Bridge")
}

func pairWindowTitle() string {
	return t("CodeBay Chat · 扫码配对", "CodeBay Chat · Pairing")
}

func pairRefreshLabel() string {
	return t("刷新二维码", "Refresh QR")
}

func pairCloseHint() string {
	return t("关闭窗口将停止桥接服务并撤销未使用的二维码。", "Closing this window stops the bridge service and revokes any unused code.")
}

func runMyGoPairWindow(window *pairWindow) error {
	mygo.App.SetName(pairAppName())

	stopTicker := make(chan struct{})
	var stopOnce sync.Once
	stop := func() { stopOnce.Do(func() { close(stopTicker) }) }

	mygo.App.WhenReady(func() {
		qr := ui.NewSignal[*ui.Bitmap](nil)
		remaining := ui.NewSignal(0)
		state := ui.NewSignal(chatbridge.PairStateEmpty)
		endpoint := ui.NewSignal("")
		var lastPayload string

		update := func() {
			snap := window.pairing.Snapshot()
			endpoint.Set(snap.Endpoint)
			state.Set(snap.State)
			seconds := 0
			if snap.Remaining > 0 {
				seconds = int((snap.Remaining + time.Second - 1) / time.Second)
			}
			remaining.Set(seconds)
			if snap.State == chatbridge.PairStateActive && snap.Payload != "" {
				if snap.Payload != lastPayload {
					if bmp, err := renderPairQR(snap.Payload); err == nil {
						qr.Set(bmp)
						lastPayload = snap.Payload
					} else {
						qr.Set(nil)
						lastPayload = ""
					}
				}
			} else {
				qr.Set(nil)
				lastPayload = ""
			}
		}
		refresh := func() {
			if err := window.Refresh(); err != nil {
				qr.Set(nil)
				lastPayload = ""
			}
			update()
		}
		update()

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:  pairWindowTitle(),
			Width:  440,
			Height: 660,
			Content: ui.View(func() {
				ui.Column().Style(pairPage).Children(func() {
					ui.Text("CodeBay Chat").Style(pairTitle)
					ui.Text(func() string { return endpoint.Get() }).Style(pairMuted)
					ui.Show(func() bool { return qr.Get() != nil }, func() {
						ui.Image(func() ui.ImageSource {
							if bmp := qr.Get(); bmp != nil {
								return bmp
							}
							return nil
						}).Style(s.Width(pairQRSize), s.Height(pairQRSize))
					})
					ui.Text(func() string { return pairStateTitle(state.Get()) }).Style(pairSub)
					ui.Text(func() string {
						return pairStateDetail(state.Get(), remaining.Get())
					}).Style(pairMuted)
					ui.PrimaryButton(pairRefreshLabel()).OnClick(refresh)
					ui.Text(pairCloseHint()).Style(pairHint)
				})
			}),
		})
		win.OnClose(func(e *mygo.CloseEvent) {
			window.pairing.Revoke()
			stop()
		})
		win.OnClosed(stop)

		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-stopTicker:
					return
				case <-ticker.C:
					win.Update(update)
				}
			}
		}()
	})

	err := mygo.App.Run()
	stop()
	window.pairing.Revoke()
	return err
}
