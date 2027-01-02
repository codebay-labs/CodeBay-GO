package app

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep only the mounted virtual rows. Their element bounds include the row's
// actual measured position, including partially visible long messages.
type channelTimelineViewport struct {
	topicID string
	list    *ui.ListElement[channelListEntry, int64]
	rows    map[int64]ui.Element
}

type channelTimelineAnchor struct {
	topicID string
	rowID   int64
	rowTop  float32 // row top relative to viewport top, in DIPs
	page    channelHistory
}

func (a *App) restoreChannelTimeline(v *channelTimelineViewport, rows []channelDisplayRow, anchor *channelTimelineAnchor) {
	idx := channelRowIndexForMessage(rows, anchor.rowID)
	if idx < 0 {
		return
	}
	l := v.list
	l.ScrollTo(idx, s.Start)
	// The first layout uses estimated heights. Wait until the anchor is
	// mounted and compensate for the previous within-row reading position.
	tries := 0
	ui.OnFrame(func(ui.Frame) bool {
		tries++
		if a.channels == nil || a.channels.timelineViewport != v || tries > 12 {
			return false
		}
		el, ok := v.rows[anchor.rowID]
		if !ok || el.Bounds().H <= 0 || l.Bounds().H <= 0 {
			return true
		}
		delta := el.Bounds().Y - l.Bounds().Y - anchor.rowTop
		if math.Abs(float64(delta)) < 1 {
			return false
		}
		return l.ScrollBy(delta)
	})
}
