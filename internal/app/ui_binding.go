package app

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// bindUI starts a mounted control with the model value and writes edits back.
func bindUI[T comparable](p *T) *ui.Signal[T] {
	v := ui.NewSignal(*p)
	ui.Watch(v.Get, func(next, _ T) { *p = next })
	// Pick up model changes made outside the control before the frame lays out.
	ui.OnFrame(func(ui.Frame) bool {
		if next := *p; next != v.Peek() {
			v.Set(next)
		}
		return true
	})
	return v
}

// bindStringUI tracks a derived string on every frame so mounted controls such
// as Placeholder update reactively without remounting or dropping focus.
func bindStringUI(read func() string) *ui.Signal[string] {
	v := ui.NewSignal(read())
	ui.OnFrame(func(ui.Frame) bool {
		if next := read(); next != v.Peek() {
			v.Set(next)
		}
		return true
	})
	return v
}

// bindBoolUI tracks a derived boolean on every frame so mounted controls such
// as Disabled update reactively without remounting.
func bindBoolUI(read func() bool) *ui.Signal[bool] {
	v := ui.NewSignal(read())
	ui.OnFrame(func(ui.Frame) bool {
		if next := read(); next != v.Peek() {
			v.Set(next)
		}
		return true
	})
	return v
}

func modalUI(open *bool, body func()) {
	shown := bindUI(open)
	panelDialog(shown, func(panel ui.Element) {
		// Allow wide workbench layouts to use the space inside the standard backdrop.
		panel.Style(style.MaxWidth(style.Percent(100)))
		body()
	})
}

type listHandle interface {
	Visible() (int, int)
	AtEnd() bool
	ScrollToEnd()
	ScrollTo(int, style.Alignment, ...ui.Animation)
}

type listStateUI struct {
	Selected        *int
	OnSelect        func(int)
	OnActivate      func(int)
	Key             func(int) any
	FollowEnd       bool
	FollowAnimation *ui.Animation
	view            listHandle
}

func (s *listStateUI) Visible() (int, int) {
	if s.view == nil {
		return -1, -1
	}
	first, last := s.view.Visible()
	return first, last - 1
}
func (s *listStateUI) AtEnd() bool { return s.view == nil || s.view.AtEnd() }
func (s *listStateUI) ScrollToEnd() {
	if s.view != nil {
		s.view.ScrollToEnd()
	}
}
func (s *listStateUI) ScrollTo(i int, align style.Alignment) {
	if s.view != nil {
		s.view.ScrollTo(i, align)
	}
}

func listUI(state *listStateUI, count int, row func(int)) ui.Element {
	if state == nil {
		state = &listStateUI{}
	}
	items := make([]int, count)
	for i := range items {
		items[i] = i
	}
	key := state.Key
	if key == nil {
		key = func(i int) any { return i }
	}
	l := ui.List(items, key, func(i int, _ ui.ListRow) { row(i) })
	state.view = l
	ui.OnCleanup(func() {
		if state.view == l {
			state.view = nil
		}
	})
	if state.FollowEnd {
		l.FollowEnd()
	}
	if state.FollowAnimation != nil {
		l.FollowAnimation(*state.FollowAnimation)
	}
	if p := state.Selected; p != nil {
		indices := make(map[any]int, count)
		for i := range items {
			indices[key(i)] = i
		}
		var initial any
		if *p >= 0 && *p < count {
			initial = key(*p)
		}
		selection := ui.NewSignal(initial)
		l.Select(selection)
		ui.Watch(selection.Get, func(k, _ any) {
			if i, ok := indices[k]; ok {
				*p = i
				if state.OnSelect != nil {
					state.OnSelect(i)
				}
			}
		})
	}
	if state.OnActivate != nil {
		l.OnActivate(state.OnActivate)
	}
	return l.Element
}

// watchUI bridges comparable model fields that still change outside signal handlers.
// Only the affected subtree is replaced, and idle windows request no extra frames.
func watchUI[T comparable](read func() T, show func(T)) {
	value := ui.NewSignal(read())
	// ponytail: one polling loop per binding; replace with signals in handlers when the migration settles.
	ui.OnFrame(func(ui.Frame) bool {
		value.Set(read())
		return true
	})
	ui.DynamicOn(value.Get, show)
}

// notifyChannelsUI wakes channel regions mounted outside the main workspace.
func (a *App) notifyChannelsUI() {
	if a.channelUIRev != nil {
		a.channelUIRev.Set(a.channelUIRev.Peek() + 1)
	}
}

// refreshModel publishes a completed model update on the window thread.
func (a *App) refreshModel() {
	if v := a.modelRevision; v != nil {
		v.Set(v.Peek() + 1)
	}
}

// watchModel rebuilds the subtree when its published key changes. refreshModel
// wakes the key function without forcing a remount when the key stays the same.
func watchModel[T comparable](a *App, read func() T, show func(T)) {
	if a.modelRevision == nil {
		a.modelRevision = ui.NewSignal(0)
	}
	revision := a.modelRevision
	value := ui.NewSignal(read())
	ui.OnFrame(func(ui.Frame) bool { value.Set(read()); return true })
	ui.DynamicOn(func() T {
		revision.Get()
		return value.Get()
	}, func(snapshot T) {
		show(snapshot)
	})
}
