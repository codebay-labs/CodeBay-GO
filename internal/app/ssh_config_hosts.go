package app

import (
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	sshChipScrollLimit = 16
	sshChipScrollMaxH  = 96
)

func (a *App) readSSHConfigHosts() []string {
	var hosts []string
	_ = a.daemonCallNow(protocol.MethodHostsAliases, struct{}{}, &hosts)
	return hosts
}

// sshConfigHostChips renders the shared clickable SSH alias strip used by
// both the machine dialog and the remote project form.
func (a *App) sshConfigHostChips(hosts []string, selected func() string, onPick func(string), scroll *ui.ScrollState) {
	if len(hosts) == 0 {
		return
	}
	p := a.palette
	render := func(current string) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
			for _, host := range hosts {
				h := host
				active := strings.TrimSpace(current) == h
				btn := ui.ButtonBase().Label(h).Style(
					s.Height(panelCompactHeight),
					s.Padding(0, 9),
					s.Radius(panelControlRadius),
				)
				ink := p.Muted
				if active {
					ink = p.Brand
					btn.Style(s.Background(p.SelectedRow), s.BorderWidth(1), s.BorderColor(hexaAlpha(p.Brand, 0.35)))
				} else {
					btn.Style(panelPlainStyle(p))
				}
				btn.Children(func() {
					text := ui.Text(h).Style(s.FontSize(metaFont), s.TextColor(ink), s.SingleLine(true))
					if active {
						text.Style(s.FontWeight(600))
					}
				})
				btn.OnClick(func() { onPick(h) })
			}
		})
	}
	body := func() {
		watchUI(selected, func(current string) { render(current) })
	}
	if len(hosts) > sshChipScrollLimit {
		ui.ScrollView().TrackScroll(scroll).Style(s.Width(s.Fill), s.MaxHeight(sshChipScrollMaxH)).Children(body)
		return
	}
	body()
}
