package app

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/workspace"
)

const (
	bgTaskHistoryLimit  = 20
	bgTaskLogLimit      = 200
	bgEventHistoryLimit = 200
)

type bgPanelTab uint8

const (
	bgTabTasks bgPanelTab = iota
	bgTabLogs
)

type bgEventLevel uint8

const (
	bgEventInfo bgEventLevel = iota
	bgEventWarn
	bgEventError
)

type bgEvent struct {
	ID        uint64
	Level     bgEventLevel
	Source    string
	Title     string
	Detail    string
	Timestamp time.Time
}

type bgTaskStatus uint8

const (
	bgTaskRunning bgTaskStatus = iota
	bgTaskDone
	bgTaskFailed
	bgTaskCanceled
)

type bgTaskOption func(*bgTask)

// withBgTaskOpen attaches a re-open action for a dialog that was moved to
// the background task manager.
func withBgTaskOpen(fn func()) bgTaskOption {
	return func(task *bgTask) {
		task.OnOpen = fn
	}
}

// withBgTaskQuietDone removes the task from the list once it succeeds, while
// failures and cancellations stay visible for inspection.
func withBgTaskQuietDone() bgTaskOption {
	return func(task *bgTask) {
		task.QuietDone = true
	}
}

// withBgTaskLog appends an initial timestamped log line to the task.
func withBgTaskLog(line string) bgTaskOption {
	return func(task *bgTask) {
		task.Logs = appendBgLog(task.Logs, line)
	}
}

type bgTask struct {
	ID            string
	Title         string
	Detail        string
	DetailTooltip string
	Progress      float32
	Done          int
	Total         int
	Status        bgTaskStatus
	Logs          []string
	StartedAt     time.Time
	FinishedAt    time.Time
	Cancel        context.CancelFunc
	Canceling     bool
	OnOpen        func()
	Err           string
	ErrReason     string
	QuietDone     bool
	expanded      bool
}

type bgTaskManager struct {
	// tasks keeps running tasks first, then finished tasks newest first.
	tasks                []*bgTask
	open                 bool
	sidebarNotifications bool
	inbox                desktopInbox
	activeTab            bgPanelTab
	rev                  uint64
	seq                  uint64
	dismissedFailed      bool
	events               []bgEvent
	eventSeq             uint64
	unreadErrors         int
	errorsOnly           bool
	// footerPressed tracks a pointer press on the workspace footer bar so the
	// open panel's OnPressOutside ignores clicks on footer controls.
	footerPressed bool
	// listScroll is always initialized by bgTaskState so a zero value never
	// panics when the panel mounts.
	listScroll *ui.ScrollState
}

func (a *App) bgTaskState() *bgTaskManager {
	if a.bgTasks == nil {
		a.bgTasks = &bgTaskManager{}
	}
	if a.bgTasks.listScroll == nil {
		a.bgTasks.listScroll = ui.NewScrollState()
	}
	return a.bgTasks
}

func bgLogTimestamp() string {
	return time.Now().Format("15:04:05")
}

func appendBgLog(logs []string, line string) []string {
	line = strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(line) == "" {
		return logs
	}
	logs = append(logs, fmt.Sprintf("[%s] %s", bgLogTimestamp(), line))
	if len(logs) > bgTaskLogLimit {
		logs = append([]string(nil), logs[len(logs)-bgTaskLogLimit:]...)
	}
	return logs
}

func bgClamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (m *bgTaskManager) find(id string) *bgTask {
	for _, task := range m.tasks {
		if task.ID == id {
			return task
		}
	}
	return nil
}

func (m *bgTaskManager) order() {
	sort.SliceStable(m.tasks, func(i, j int) bool {
		a, b := m.tasks[i], m.tasks[j]
		ar, br := a.Status == bgTaskRunning, b.Status == bgTaskRunning
		if ar != br {
			return ar
		}
		if ar {
			return false
		}
		if a.FinishedAt.Equal(b.FinishedAt) {
			return false
		}
		return a.FinishedAt.After(b.FinishedAt)
	})
}

func (m *bgTaskManager) trimFinished() {
	finished := 0
	for _, task := range m.tasks {
		if task.Status != bgTaskRunning {
			finished++
		}
	}
	for finished > bgTaskHistoryLimit {
		for i := len(m.tasks) - 1; i >= 0; i-- {
			if m.tasks[i].Status == bgTaskRunning {
				continue
			}
			m.tasks = append(m.tasks[:i], m.tasks[i+1:]...)
			finished--
			break
		}
	}
}

func (a *App) bumpBgTasks() {
	m := a.bgTaskState()
	m.rev++
	a.refreshModel()
}

// bgTaskSource maps a task title to the coarse source shown in event logs.
func (a *App) bgTaskSource(title string) string {
	lower := strings.ToLower(title)
	for _, key := range []string{
		"拉取", "更新", "推送", "抓取", "清理", "提交", "分支", "检出",
		"update", "push", "fetch", "discard", "commit", "branch", "checkout",
	} {
		if strings.Contains(lower, strings.ToLower(key)) {
			return "Git"
		}
	}
	for _, key := range []string{"语言服务", "lsp", "language server"} {
		if strings.Contains(lower, strings.ToLower(key)) {
			return "LSP"
		}
	}
	for _, key := range []string{"文件", "file"} {
		if strings.Contains(lower, key) {
			return t("文件", "Files")
		}
	}
	return t("任务", "Task")
}

// recordBgEvent appends an event on the UI thread without waking the model, so
// it is safe inside render callbacks and existing a.post callbacks.
func (a *App) recordBgEvent(level bgEventLevel, source, title, detail string) {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(detail) == "" {
		return
	}
	m := a.bgTaskState()
	m.eventSeq++
	ev := bgEvent{
		ID:        m.eventSeq,
		Level:     level,
		Source:    source,
		Title:     title,
		Detail:    strings.TrimSpace(detail),
		Timestamp: time.Now(),
	}
	m.events = append([]bgEvent{ev}, m.events...)
	kind := noticeDone
	if level != bgEventInfo {
		kind = noticeFailure
	}
	m.pushNotice(noticeTarget{kind: kind}, title, detail, level != bgEventInfo)
	if len(m.events) > bgEventHistoryLimit {
		m.events = m.events[:bgEventHistoryLimit]
	}
	if level == bgEventError && !(m.open && m.activeTab == bgTabLogs) {
		m.unreadErrors++
	}
	m.rev++
}

func (a *App) logBgEventNow(level bgEventLevel, source, title, detail string) {
	a.recordBgEvent(level, source, title, detail)
	a.refreshModel()
}

func (a *App) logBgEvent(level bgEventLevel, source, title, detail string) {
	a.post(func() {
		a.logBgEventNow(level, source, title, detail)
	})
}

func (a *App) clearBgEvents() {
	m := a.bgTaskState()
	m.events = nil
	m.unreadErrors = 0
	m.rev++
	a.refreshModel()
}

func (a *App) openBgPanel(tab bgPanelTab) {
	m := a.bgTaskState()
	m.footerPressed = false
	wasSidebar := m.sidebarNotifications
	m.sidebarNotifications = false
	if m.open && m.activeTab == tab && !wasSidebar {
		m.open = false
	} else {
		m.open = true
		m.activeTab = tab
		if tab == bgTabLogs {
			m.unreadErrors = 0
		}
	}
	m.rev++
	a.refreshModel()
}

func (a *App) bgErrorCount() int {
	count := 0
	for _, ev := range a.bgTaskState().events {
		if ev.Level == bgEventError {
			count++
		}
	}
	return count
}

func bgEventLevelLabel(level bgEventLevel) string {
	switch level {
	case bgEventError:
		return t("错误", "Error")
	case bgEventWarn:
		return t("警告", "Warning")
	default:
		return t("信息", "Info")
	}
}

func formatBgEventCopy(ev bgEvent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] %s", ev.Timestamp.Format("2006-01-02 15:04:05"), bgEventLevelLabel(ev.Level))
	if ev.Source != "" {
		b.WriteString(" · " + ev.Source)
	}
	if ev.Title != "" {
		b.WriteString(" · " + ev.Title)
	}
	if ev.Detail != "" {
		b.WriteString("\n" + ev.Detail)
	}
	return b.String()
}

// startBgTask registers a running task on the UI thread and returns its ID.
func (a *App) startBgTask(title, detail string, total int, cancel context.CancelFunc, opts ...bgTaskOption) string {
	m := a.bgTaskState()
	m.seq++
	task := &bgTask{
		ID:        fmt.Sprintf("bg-%d", m.seq),
		Title:     title,
		Detail:    detail,
		Done:      0,
		Total:     total,
		Status:    bgTaskRunning,
		StartedAt: time.Now(),
		Cancel:    cancel,
	}
	if total > 0 {
		task.Progress = 0
	} else {
		task.Progress = -1
	}
	for _, opt := range opts {
		if opt != nil {
			opt(task)
		}
	}
	m.tasks = append([]*bgTask{task}, m.tasks...)
	m.trimFinished()
	m.dismissedFailed = false
	m.rev++
	a.refreshModel()
	return task.ID
}

// updateBgTask safely publishes task progress from any goroutine through the
// UI thread queue.
func (a *App) updateBgTask(id, detail string, done, total int, logLine string) {
	a.post(func() {
		m := a.bgTaskState()
		task := m.find(id)
		if task == nil || task.Status != bgTaskRunning {
			return
		}
		if total > 0 && done > total {
			done = total
		}
		if task.Total == total && done < task.Done {
			done = task.Done
		}
		if detail != "" {
			task.Detail = detail
		}
		task.Done = done
		task.Total = total
		if total > 0 {
			task.Progress = bgClamp01(float32(done) / float32(total))
		} else {
			task.Progress = -1
		}
		if logLine != "" {
			task.Logs = appendBgLog(task.Logs, logLine)
		}
		m.rev++
		a.refreshModel()
	})
}

// finishBgTask marks a task finished on the UI thread. Quiet successful tasks
// are removed immediately, leaving the panel's open state untouched.
func (a *App) finishBgTask(id string, status bgTaskStatus, summary, errText string, hostReason ...string) {
	a.post(func() {
		m := a.bgTaskState()
		idx := -1
		for i, task := range m.tasks {
			if task.ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return
		}
		task := m.tasks[idx]
		task.Status = status
		task.FinishedAt = time.Now()
		task.Cancel = nil
		task.Canceling = false
		task.Err = errText
		if len(hostReason) > 0 {
			task.ErrReason = hostReason[0]
		}
		before := m.inbox.next
		if status == bgTaskFailed {
			detail := errText
			if detail == "" {
				detail = summary
			}
			a.recordBgEvent(bgEventError, a.bgTaskSource(task.Title), task.Title, detail)
		}
		if status == bgTaskDone && !task.QuietDone && summary != "" {
			a.recordBgEvent(bgEventInfo, a.bgTaskSource(task.Title), task.Title, summary)
		}
		if m.inbox.next != before {
			it := &m.inbox.items[0]
			it.target.task = id
			if !a.isWindowForeground() {
				a.sendReminder(it.target, it.title, "", truncateRunes(it.detail, 100), it.failed)
			}
		}
		if status == bgTaskDone && task.QuietDone {
			m.tasks = append(m.tasks[:idx], m.tasks[idx+1:]...)
			m.rev++
			a.refreshModel()
			return
		}
		if summary != "" {
			task.Detail = summary
			task.Logs = appendBgLog(task.Logs, summary)
		}
		if errText != "" {
			task.Logs = appendBgLog(task.Logs, "✗ "+errText)
		}
		if status == bgTaskDone {
			task.Progress = 1
		}
		if status == bgTaskFailed {
			m.dismissedFailed = false
		}
		m.order()
		m.trimFinished()
		m.rev++
		a.refreshModel()
	})
}

// cancelBgTask requests cancellation of a running task from the UI thread.
func (a *App) cancelBgTask(id string) {
	m := a.bgTaskState()
	task := m.find(id)
	if task == nil || task.Status != bgTaskRunning || task.Cancel == nil || task.Canceling {
		return
	}
	task.Canceling = true
	task.Logs = appendBgLog(task.Logs, t("正在停止…", "Stopping…"))
	cancel := task.Cancel
	cancel()
	m.rev++
	a.refreshModel()
}

func (a *App) removeBgTask(id string) {
	m := a.bgTaskState()
	for i, task := range m.tasks {
		if task.ID != id {
			continue
		}
		m.tasks = append(m.tasks[:i], m.tasks[i+1:]...)
		if len(m.tasks) == 0 {
			m.open = false
		}
		m.rev++
		a.refreshModel()
		return
	}
}

func (a *App) clearFinishedBgTasks() {
	m := a.bgTaskState()
	kept := make([]*bgTask, 0, len(m.tasks))
	removed := false
	for _, task := range m.tasks {
		if task.Status != bgTaskRunning {
			removed = true
			continue
		}
		kept = append(kept, task)
	}
	if !removed {
		return
	}
	m.tasks = kept
	if len(m.tasks) == 0 {
		m.open = false
	}
	m.rev++
	a.refreshModel()
}

// bgTaskSummary returns running and failed counts plus the task the floating
// pill should summarize.
func (a *App) bgTaskSummary() (running, failed int, primary *bgTask) {
	m := a.bgTaskState()
	var firstFailed, firstAny *bgTask
	for _, task := range m.tasks {
		if firstAny == nil {
			firstAny = task
		}
		switch task.Status {
		case bgTaskRunning:
			running++
			if primary == nil {
				primary = task
			}
		case bgTaskFailed:
			failed++
			if firstFailed == nil {
				firstFailed = task
			}
		}
	}
	for _, task := range a.remoteBackgroundTasks() {
		running++
		if primary == nil {
			primary = task
		}
	}
	if primary == nil {
		if firstFailed != nil {
			primary = firstFailed
		} else {
			primary = firstAny
		}
	}
	return running, failed, primary
}

func formatBgDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	seconds := int(d / time.Second)
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	if seconds < 3600 {
		return fmt.Sprintf("%dm %ds", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%dh %dm", seconds/3600, (seconds%3600)/60)
}

type bgOverlayKey struct {
	open         bool
	activeTab    bgPanelTab
	rev          uint64
	dismissed    bool
	count        int
	running      int
	eventCount   int
	unreadErrors int
	errorsOnly   bool
	dark         bool
	remoteKey    string
	language     string
}

func (a *App) bgTasksOverlayKey() bgOverlayKey {
	m := a.bgTaskState()
	running, _, _ := a.bgTaskSummary()
	return bgOverlayKey{
		open:         m.open,
		activeTab:    m.activeTab,
		rev:          m.rev,
		dismissed:    m.dismissedFailed,
		count:        len(m.tasks),
		running:      running,
		eventCount:   len(m.events),
		unreadErrors: m.unreadErrors,
		errorsOnly:   m.errorsOnly,
		dark:         a.palette.Dark,
		remoteKey:    a.remoteBackgroundKey(),
		language:     uiLanguage(),
	}
}

// bgTasksOverlay mounts the expandable background task manager panel, which
// opens above the workspace footer status bar.
func (a *App) bgTasksOverlay() {
	watchModel(a, a.bgTasksOverlayKey, func(bgOverlayKey) {
		a.bgTasksOverlayView()
	})
}

func (a *App) bgTasksOverlayView() {
	m := a.bgTaskState()
	if m.listScroll == nil {
		m.listScroll = ui.NewScrollState()
	}
	if !m.open {
		return
	}
	running, _, _ := a.bgTaskSummary()
	p := a.palette
	now := time.Now()
	if m.sidebarNotifications {
		ui.Overlay(func() { a.desktopNotificationPanel(m) })
		return
	}
	a.bgTaskPanelView(m, running, a.bgErrorCount(), p, now)
}

func bgFormatBadgeCount(count int) string {
	if count > 99 {
		return "99+"
	}
	return fmt.Sprintf("%d", count)
}

func (a *App) trackFooterPress(el ui.Element) {
	el.OnPointer(func(ev ui.PointerEvent) {
		m := a.bgTaskState()
		switch ev.Kind {
		case ui.PointerPress:
			m.footerPressed = true
		case ui.PointerRelease, ui.PointerCancel:
			m.footerPressed = false
		}
	})
}

func (a *App) workspaceFooterReaderActive() bool {
	return a.readerActive != nil && (a.mode() == workspace.Code || a.frontKind() == "reader")
}

func (a *App) workspaceFooterWorkbenchLogActive() bool {
	return a.frontKind() == "workbench" && a.workbench != nil && a.workbench.mainView == wbViewLog && a.workbench.log != nil
}

func (a *App) workspaceFooterTerminalActive() bool {
	return a.frontKind() == "run" || a.mode() == workspace.Agent || (a.mode() == workspace.Code && a.readerActive == nil)
}

// workspaceFooterTab resolves the tab whose terminal footer belongs to the
// active front, matching terminalView: nil for the cover or a terminal-less
// tab, and guarded so standalone footer fixtures with no session store work.
func (a *App) workspaceFooterTab() *Tab {
	if a.runs == nil {
		return nil
	}
	tab := a.runs.Get(a.activeTab)
	if tab == nil || a.coverTab() != nil {
		return nil
	}
	if !tab.IsAgent() && tab.Term() == nil {
		return nil
	}
	return tab
}

func (a *App) workspaceFooterHasContextual() bool {
	switch {
	case a.workspaceFooterReaderActive():
		return a.readerActive != nil
	case a.workspaceFooterWorkbenchLogActive():
		return a.workbench.log != nil && a.workbench.log.loaded
	case a.workspaceFooterTerminalActive():
		project, _ := a.project(a.activeProject)
		return project.Name != "" || project.Path != "" || project.Remote != "" || a.workspaceFooterTab() != nil
	}
	return false
}

func (a *App) workspaceFooterContextKey() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%s|%s|%s|%s|", a.mode(), a.frontKind(), a.activeProject, a.activeTab, a.front)
	if p, ok := a.project(a.activeProject); ok {
		fmt.Fprintf(&b, "p:%s|%s|%s|", p.Name, p.Path, p.Remote)
	}
	if r := a.readerActive; r != nil {
		hint, warn := a.completionHint(r)
		fmt.Fprintf(&b, "r:%p|%s|%s|%t|%t|%t|", r, r.path, hint, warn, r.loaded, a.folderOpen)
	} else {
		fmt.Fprintf(&b, "r:nil|%t|", a.folderOpen)
	}
	if st := a.workbench; st != nil {
		fmt.Fprintf(&b, "w:%p|%d|", st, st.mainView)
		if log := st.log; log != nil {
			fmt.Fprintf(&b, "l:%p|%d|%t|%t|%t|", log, len(log.entries), log.loaded, log.trunc, log.hasMore)
		} else {
			b.WriteString("l:nil|")
		}
	}
	if tab := a.workspaceFooterTab(); tab != nil {
		fmt.Fprintf(&b, "t:%p|%s|%s|%t|%t|%t|", tab, tab.WorkspacePath, tab.agentBranch, tab.cover, tab.IsAgent(), tab.Term() != nil)
	} else {
		b.WriteString("t:nil|")
	}
	fmt.Fprintf(&b, "d:%t|", a.palette.Dark)
	return b.String()
}

type workspaceFooterRightKey struct {
	overlay       bgOverlayKey
	hasContextual bool
}

func (a *App) workspaceFooterRightKey() workspaceFooterRightKey {
	return workspaceFooterRightKey{
		overlay:       a.bgTasksOverlayKey(),
		hasContextual: a.workspaceFooterHasContextual(),
	}
}

func (a *App) workspaceFooterBar() {
	// The footer is always transparent so it inherits workspace-card-surface's
	// ground in every mode and never paints a competing panel fill.
	a.workspaceFooterBarView()
}

func (a *App) workspaceFooterBarView() {
	p := a.palette
	ui.Column().Key("workspace-footer-bar").Style(
		style.Width(style.Fill),
		style.NoShrink(true),
		style.Background(style.Transparent),
	).Children(func() {
		ui.Box().Style(style.Width(style.Fill), style.Height(1), style.NoShrink(true), style.Background(p.FooterRule))
		ui.Row().Style(
			style.Width(style.Fill),
			style.Height(28),
			style.Padding(0, 12),
			style.Gap(8),
			style.Align(style.Center),
		).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(8), style.Align(style.Center)).Children(func() {
				watchUI(a.workspaceFooterContextKey, func(string) {
					a.workspaceFooterContextualSlot()
				})
			})
			watchModel(a, a.workspaceFooterRightKey, func(workspaceFooterRightKey) {
				a.workspaceFooterRightSlot()
			})
		})
	})
}

func (a *App) workspaceFooterContextualSlot() {
	switch {
	case a.workspaceFooterReaderActive():
		a.readerStatusItems(a.readerActive)
	case a.workspaceFooterWorkbenchLogActive():
		a.wbLogFooterItems()
		ui.Box().Style(style.Grow(1), style.MinWidth(0))
	case a.workspaceFooterTerminalActive():
		tab := a.workspaceFooterTab()
		a.terminalFooterLeftItems(tab)
		ui.Box().Style(style.Grow(1), style.MinWidth(0))
		a.terminalFooterRightItems(tab)
	default:
		ui.Box().Style(style.Grow(1), style.MinWidth(0))
	}
}

func (a *App) workspaceFooterRightSlot() {
	m := a.bgTaskState()
	if m.listScroll == nil {
		m.listScroll = ui.NewScrollState()
	}
	running, failed, primary := a.bgTaskSummary()
	p := a.palette
	stopGuard := false
	ui.Row().Style(style.Shrink(1), style.MinWidth(0), style.Gap(6), style.Align(style.Center)).Children(func() {
		if running > 0 && primary != nil {
			a.workspaceFooterProgress(m, primary, running, p, &stopGuard)
		} else if failed > 0 && primary != nil && !m.dismissedFailed {
			a.workspaceFooterFailed(m, primary, p)
		}
		if a.workspaceFooterHasContextual() {
			ui.Box().Style(style.Width(1), style.Height(12), style.NoShrink(true), style.Background(p.Hairline))
		}
		ui.Row().Style(style.NoShrink(true), style.Gap(4), style.Align(style.Center)).Children(func() {
			if running == 0 {
				a.workspaceFooterTasksButton(m, running, p)
			}
			a.workspaceFooterLogsButton(m, p)
		})
	})
}

func (a *App) workspaceFooterProgress(m *bgTaskManager, primary *bgTask, running int, p Palette, _ *bool) {
	label := primary.Title
	if primary.Total > 0 {
		label = fmt.Sprintf("%s (%d/%d)", label, primary.Done, primary.Total)
	}

	item := ui.Row().Key("bg-footer-progress").Label(primary.Title).Tooltip(t("后台任务与进度", "Background tasks & progress")).Style(style.Height(22), style.Padding(0, 6), style.Gap(6), style.Radius(5), style.Align(style.Center), style.Hover(style.Background(p.Hover)), style.MaxWidth(style.Percent(100)), style.MinWidth(0), style.Shrink(1))
	item.OnHover(func(bool) {})
	a.trackFooterPress(item)
	item.OnClick(func() { m.footerPressed = false; a.openBackgroundSettings(bgTabTasks) })
	item.Children(func() {
		if primary.Progress < 0 {
			ui.Spinner().Style(style.FontSize(11), style.TextColor(p.Brand), style.NoShrink(true))
		}
		ui.Text(label).Style(style.FontSize(actionFont), style.FontWeight(500), style.TextColor(p.Ink), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0), style.Shrink(1))
		if strings.HasPrefix(primary.ID, "ssh:") && primary.Detail != "" {
			ui.Text(primary.Detail).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1))
		}
		if primary.Progress >= 0 {
			ui.ProgressBar(primary.Progress).Style(style.Width(64), style.Height(4), style.NoShrink(true), style.TextColor(p.Brand), style.Background(p.DrawerWell))
		}
		if running > 1 {
			ui.Text(fmt.Sprintf(t("%d 个后台任务", "%d background tasks"), running)).Style(style.FontSize(metaFont), style.TextColor(p.Muted), style.SingleLine(true), style.NoShrink(true))
		}
	})
}

func (a *App) workspaceFooterFailed(m *bgTaskManager, primary *bgTask, p Palette) {
	item := ui.Row().Key("bg-footer-failed").Label(primary.Title).Style(
		style.Height(22),
		style.Padding(0, 6),
		style.Gap(6),
		style.Radius(5),
		style.Align(style.Center),
		style.Background(style.Transparent),
		style.Hover(style.Background(p.Hover)),
		style.MaxWidth(style.Percent(100)),
		style.MinWidth(0),
		style.Shrink(1),
	)
	item.OnHover(func(bool) {})
	a.trackFooterPress(item)
	item.OnClick(func() {
		m.footerPressed = false
		m.open = true
		m.activeTab = bgTabTasks
		m.rev++
		a.refreshModel()
	})
	item.Children(func() {
		ui.Box().Style(style.Width(7), style.Height(7), style.Radius(4), style.Background(p.Red), style.NoShrink(true))
		ui.Text(primary.Title).Style(
			style.FontSize(metaFont),
			style.FontWeight(500),
			style.TextColor(p.Ink),
			style.SingleLine(true),
			style.Ellipsis("…"),
			style.MinWidth(0),
			style.Shrink(1),
		)
	})
	dismiss := panelIconButton(p, "x", t("忽略", "Dismiss"), 20)
	a.trackFooterPress(dismiss)
	dismiss.OnClick(func() {
		m.footerPressed = false
		m.dismissedFailed = true
		m.rev++
		a.refreshModel()
	})
}

func (a *App) workspaceFooterTasksButton(m *bgTaskManager, running int, p Palette) {
	active := m.open && m.activeTab == bgTabTasks
	btn := ui.ButtonBase().Key("bg-footer-tasks").Label(t("任务进度", "Task progress")).Tooltip(t("后台任务与进度", "Background tasks & progress")).Style(
		style.Height(22),
		style.Padding(0, 7),
		style.Gap(5),
		style.Radius(5),
		style.Align(style.Center),
		style.NoShrink(true),
	)
	if active {
		btn.Style(
			style.Background(hexaAlpha(p.Brand, 0.14)),
			style.Hover(style.Background(hexaAlpha(p.Brand, 0.20))),
			style.Pressed(style.Background(hexaAlpha(p.Brand, 0.24))),
		)
	} else {
		btn.Style(
			style.Background(style.Transparent),
			style.Hover(style.Background(p.Hover)),
			style.Pressed(style.Background(p.Selection)),
		)
	}
	a.trackFooterPress(btn)
	btn.OnClick(func() { a.openBackgroundSettings(bgTabTasks) })
	btn.Children(func() {
		if running > 0 {
			ui.Spinner().Style(style.FontSize(11), style.TextColor(p.Brand), style.NoShrink(true))
			ui.Text(bgFormatBadgeCount(running)).Style(style.FontSize(11), style.FontWeight(style.Bold), style.TextColor(p.Brand), style.SingleLine(true))
			return
		}
		ink := p.Muted
		if active {
			ink = p.Brand
		}
		if svg := Chrome("list-checks"); svg != nil {
			ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(ink), style.NoShrink(true))
		}
		if len(m.tasks) > 0 {
			ui.Text(fmt.Sprintf("%d", len(m.tasks))).Style(style.FontSize(11), style.TextColor(p.Muted), style.SingleLine(true))
		}
	})
}

func (a *App) workspaceFooterLogsButton(m *bgTaskManager, p Palette) {
	active := m.open && m.activeTab == bgTabLogs
	unread := m.unreadErrors
	btn := ui.ButtonBase().Key("bg-footer-logs").Label(t("日志中心", "Log center")).Tooltip(t("统一日志与错误", "Unified logs & errors")).Style(
		style.Height(22),
		style.Padding(0, 7),
		style.Gap(5),
		style.Radius(5),
		style.Align(style.Center),
		style.NoShrink(true),
	)
	switch {
	case active:
		btn.Style(
			style.Background(hexaAlpha(p.Brand, 0.14)),
			style.Hover(style.Background(hexaAlpha(p.Brand, 0.20))),
			style.Pressed(style.Background(hexaAlpha(p.Brand, 0.24))),
		)
	case unread > 0:
		btn.Style(
			style.Background(hexaAlpha(p.Red, 0.12)),
			style.Hover(style.Background(hexaAlpha(p.Red, 0.18))),
			style.Pressed(style.Background(hexaAlpha(p.Red, 0.24))),
		)
	default:
		btn.Style(
			style.Background(style.Transparent),
			style.Hover(style.Background(p.Hover)),
			style.Pressed(style.Background(p.Selection)),
		)
	}
	a.trackFooterPress(btn)
	btn.OnClick(func() { a.openBackgroundSettings(bgTabLogs) })
	btn.Children(func() {
		if unread > 0 {
			if svg := Chrome("alert"); svg != nil {
				ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(p.Red), style.NoShrink(true))
			}
			ui.Text(bgFormatBadgeCount(unread)).Style(style.FontSize(11), style.FontWeight(style.Bold), style.TextColor(p.Red), style.SingleLine(true))
			return
		}
		ink := p.Muted
		if active {
			ink = p.Brand
		}
		if svg := Chrome("bell"); svg != nil {
			ui.Icon(svg).Style(style.Width(13), style.Height(13), style.TextColor(ink), style.NoShrink(true))
		}
		if len(m.events) > 0 {
			ui.Text(bgFormatBadgeCount(len(m.events))).Style(style.FontSize(11), style.TextColor(p.Muted), style.SingleLine(true))
		}
	})
}

func (a *App) bgPanelTabButton(m *bgTaskManager, tab bgPanelTab, label string, badgeCount int, badgeTint style.Color, p Palette) ui.Element {
	active := m.activeTab == tab
	btn, ink := panelSegment(p, active, label)
	btn.Style(
		style.Height(26),
		style.Padding(0, 10),
		style.Gap(6),
		style.NoShrink(true),
	)
	btn.Children(func() {
		text := ui.Text(label).Style(style.FontSize(metaFont), style.TextColor(ink), style.SingleLine(true))
		if active {
			text.Style(style.FontWeight(600))
		}
		if badgeCount > 0 {
			panelPill(p, fmt.Sprintf("%d", badgeCount), badgeTint)
		}
	})
	btn.OnClick(func() {
		m.activeTab = tab
		if tab == bgTabLogs {
			m.unreadErrors = 0
		}
		m.rev++
		a.refreshModel()
	})
	return btn
}

func bgPanelTextButton(p Palette, label string) ui.Element {
	return ui.Button(label).Style(
		style.Height(24),
		style.Padding(0, 8),
		style.FontSize(metaFont),
		style.Radius(panelControlRadius),
		style.Background(style.Transparent),
		style.BorderWidth(0),
		style.TextColor(p.Muted),
		style.Hover(style.Background(p.Hover)),
		style.Pressed(style.Background(p.Selection)),
	)
}

func (a *App) bgTaskPanelView(m *bgTaskManager, running, errCount int, p Palette, now time.Time) {
	closePanel := func() {
		m.footerPressed = false
		m.open = false
		m.rev++
		a.refreshModel()
	}
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(v, _ bool) {
		if !v && m.open {
			closePanel()
		}
	})
	ui.DialogBase(open, func(back, panel ui.Element) {
		desktopModalBackdrop(back)
		panel.Key("bg-tasks-panel").Style(style.Width(dialogWidth(550, 48)), style.MaxHeight(dialogHeight(520, 48)), desktopDialogSurface(p), style.Overflow(style.Clip))

		a.desktopDialogHeader(t("任务与日志", "Tasks & logs"), t("关闭", "Close"), closePanel)
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.Wrap(true)).Children(func() {
			panelSegmentGroup(p).Style(style.NoShrink(true)).Children(func() {
				a.bgPanelTabButton(m, bgTabTasks, t("后台任务", "Background Tasks"), running, p.Brand, p)
				a.bgPanelTabButton(m, bgTabLogs, t("日志与错误", "Logs & Errors"), errCount, p.Red, p)
			})
			ui.Spacer().Style(style.Grow(1))
			if m.activeTab == bgTabTasks {
				finished := 0
				for _, task := range m.tasks {
					if task.Status != bgTaskRunning {
						finished++
					}
				}
				if finished > 0 {
					btn := bgPanelTextButton(p, t("清空已完成", "Clear finished"))
					btn.OnClick(func() {
						a.clearFinishedBgTasks()
					})
				}
			} else {
				onlyErrors := panelChoice(p, t("仅错误", "Errors only"), m.errorsOnly, compactChoice)
				onlyErrors.OnClick(func() {
					m.errorsOnly = !m.errorsOnly
					m.rev++
					a.refreshModel()
				})
				if len(m.events) > 0 {
					clear := bgPanelTextButton(p, t("清空", "Clear"))
					clear.OnClick(func() {
						a.clearBgEvents()
					})
				}
			}
			// The conversation action links here for tasks and global model usage.
			a.headerButton("gauge", t("模型额度（全局）", "Model usage (global)"), false, func() { closePanel(); a.openQuotaSettings() })
		})
		if m.activeTab == bgTabTasks {
			a.bgTaskPanelTasksBody(m, p, now)
		} else {
			a.bgTaskPanelLogsBody(m, p)
		}
	})
}

func (a *App) bgTaskPanelTasksBody(m *bgTaskManager, p Palette, now time.Time) {
	scroll := ui.ScrollView().TrackScroll(a.scrollState("bg-tasks-list")).Style(
		style.Width(style.Fill),
		style.MinHeight(0),
		style.Gap(8),
	)
	scroll.Children(func() {
		remote := a.remoteBackgroundTasks()
		if len(m.tasks) == 0 && len(remote) == 0 {
			ui.Text(t("暂无后台任务", "No background tasks")).Style(
				style.FontSize(actionFont),
				style.TextColor(p.Muted),
				style.Padding(8),
			)
			return
		}
		for _, task := range append(append([]*bgTask(nil), m.tasks...), remote...) {
			a.bgTaskCardView(m, task, p, now)
		}
	})
}

func (a *App) bgTaskPanelLogsBody(m *bgTaskManager, p Palette) {
	var events []bgEvent
	for _, ev := range m.events {
		if m.errorsOnly && ev.Level != bgEventError {
			continue
		}
		events = append(events, ev)
	}
	scroll := ui.ScrollView().TrackScroll(a.scrollState("bg-events-list")).Style(
		style.Width(style.Fill),
		style.MinHeight(0),
		style.Gap(8),
	)
	scroll.Children(func() {
		if len(events) == 0 {
			msg := t("暂无错误或事件日志", "No errors or event logs")
			if m.errorsOnly {
				msg = t("暂无错误记录", "No errors recorded")
			}
			ui.Text(msg).Style(
				style.FontSize(actionFont),
				style.TextColor(p.Muted),
				style.Padding(8),
			)
			return
		}
		for _, ev := range events {
			a.bgEventCardView(ev, p)
		}
	})
}

func (a *App) bgEventCardView(ev bgEvent, p Palette) {
	card := ui.Column().Key(fmt.Sprintf("bg-event:%d", ev.ID)).Style(
		panelCardStyle(p),
		style.Padding(10, 12),
		style.Gap(6),
	)
	if ev.Level == bgEventError {
		card.Style(style.BorderColor(p.dangerBorder()))
	}
	card.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			label := t("信息", "Info")
			tint := p.Brand
			switch ev.Level {
			case bgEventError:
				label, tint = t("错误", "Error"), p.Red
			case bgEventWarn:
				label, tint = t("警告", "Warning"), p.Amber
			}
			panelPill(p, label, tint)
			if ev.Source != "" {
				panelPill(p, ev.Source, p.Muted)
			}
			ui.Text(ev.Timestamp.Format("15:04:05")).Style(
				style.Font(homeMonoFont),
				style.FontSize(metaFont),
				style.TextColor(p.Faint),
				style.NoShrink(true),
			)
			ui.Text(ev.Title).Style(
				style.FontSize(12),
				style.FontWeight(600),
				style.TextColor(p.Ink),
				style.Grow(1),
				style.MinWidth(0),
			)
			copyBtn := panelIconButton(p, "copy", t("复制", "Copy"), 22)
			copyBtn.OnClick(func() {
				ui.Current().WriteClipboard(formatBgEventCopy(ev))
			})
		})
		if ev.Detail != "" {
			detailColor := p.Muted
			if ev.Level == bgEventError {
				detailColor = p.Red
			}
			ui.Text(ev.Detail).Style(
				style.Font(homeMonoFont),
				style.FontSize(metaFont),
				style.TextColor(detailColor),
			).Selectable()
		}
	})
}

func (a *App) bgTaskCardView(m *bgTaskManager, task *bgTask, p Palette, now time.Time) {
	a.bgTaskCardViewWithOpen(m, task, p, now, nil)
}
func (a *App) bgTaskCardViewWithOpen(m *bgTaskManager, task *bgTask, p Palette, now time.Time, visit func(func())) {
	if task == nil {
		return
	}
	card := ui.Column().Key("bg-task:"+task.ID).Style(
		panelCardStyle(p),
		style.Padding(10, 12),
		style.Gap(6),
	)
	card.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			switch task.Status {
			case bgTaskRunning:
				ui.Spinner().Style(style.FontSize(11), style.TextColor(p.Brand), style.NoShrink(true))
			case bgTaskDone:
				ui.Text("✓").Style(style.FontSize(metaFont), style.FontWeight(600), style.TextColor(p.Green), style.NoShrink(true))
			case bgTaskFailed:
				ui.Text("✗").Style(style.FontSize(metaFont), style.FontWeight(600), style.TextColor(p.Red), style.NoShrink(true))
			default:
				ui.Text("■").Style(style.FontSize(9), style.TextColor(p.Muted), style.NoShrink(true))
			}
			ui.Text(task.Title).Style(
				style.FontSize(12),
				style.FontWeight(600),
				style.TextColor(p.Ink),
				style.SingleLine(true),
				style.Ellipsis("…"),
				style.Grow(1),
				style.MinWidth(0),
			)
			elapsed := task.FinishedAt.Sub(task.StartedAt)
			if task.FinishedAt.IsZero() {
				elapsed = now.Sub(task.StartedAt)
			}
			ui.Text(formatBgDuration(elapsed)).Style(
				style.FontSize(metaFont),
				style.TextColor(p.Faint),
				style.NoShrink(true),
			)
			if task.OnOpen != nil {
				view := ui.Button(t("查看", "View")).Style(
					style.Height(22),
					style.Padding(0, 7),
					style.FontSize(metaFont),
					panelPlainStyle(p),
				)
				view.OnClick(func() {
					m.open = false
					if task.OnOpen != nil {
						if visit != nil {
							visit(task.OnOpen)
						} else {
							task.OnOpen()
						}
					}
					m.rev++
					a.refreshModel()
				})
			}
			if len(task.Logs) > 0 {
				logs := ui.Button(t("日志", "Log")).Style(
					style.Height(22),
					style.Padding(0, 7),
					style.FontSize(metaFont),
					panelPlainStyle(p),
				)
				logs.OnClick(func() {
					task.expanded = !task.expanded
					m.rev++
					a.refreshModel()
				})
			}
			if task.Status == bgTaskRunning && task.Cancel != nil {
				stop := ui.Button(t("停止", "Stop")).Style(
					style.Height(22),
					style.Padding(0, 7),
					style.FontSize(metaFont),
					panelDangerStyle(p),
				).Disabled(task.Canceling)
				stop.OnClick(func() {
					a.cancelBgTask(task.ID)
				})
			} else if task.Status != bgTaskRunning {
				remove := panelIconButton(p, "x", t("移除任务", "Remove task"), 22)
				remove.OnClick(func() {
					a.removeBgTask(task.ID)
				})
			}
		})
		if task.Err != "" {
			errSummary := task.Err
			detail := task.Err
			if task.ErrReason != "" {
				errSummary = hostErrorReasonText(task.ErrReason, task.Err)
				detail = hostErrorDetail(task.ErrReason, task.Err)
			}
			ui.Text(errSummary).Style(
				style.Font(homeMonoFont),
				style.FontSize(metaFont),
				style.TextColor(p.Red),
			).Tooltip(detail).Selectable()
		} else if task.Detail != "" {
			ui.Text(task.Detail).Style(
				style.FontSize(metaFont),
				style.TextColor(p.Muted),
				style.MaxLines(2),
				style.Ellipsis("…"),
			).Tooltip(task.DetailTooltip)
		}
		if task.Total > 0 || task.Status == bgTaskRunning {
			fill := p.Brand
			switch task.Status {
			case bgTaskDone:
				fill = p.Green
			case bgTaskFailed:
				fill = p.Red
			case bgTaskCanceled:
				fill = p.Muted
			}
			ui.ProgressBar(task.Progress).Style(
				style.Width(style.Fill),
				style.Height(4),
				style.TextColor(fill),
				style.Background(p.DrawerWell),
			)
		}
		if task.expanded && len(task.Logs) > 0 {
			logs := ui.ScrollView().TrackScroll(a.scrollState("bg-task-log:"+task.ID)).Style(
				style.Width(style.Fill),
				style.MaxHeight(140),
				style.Padding(8, 10),
				style.Gap(3),
				style.Radius(panelRowRadius),
				style.Background(p.DrawerWell),
				style.BorderWidth(1),
				style.BorderColor(p.Hairline),
			)
			logs.Children(func() {
				for _, line := range task.Logs {
					ink := p.Muted
					switch {
					case strings.Contains(line, "✓"):
						ink = p.Green
					case strings.Contains(line, "✗"):
						ink = p.Red
					}
					ui.Text(line).Style(
						style.Font(homeMonoFont),
						style.FontSize(metaFont),
						style.TextColor(ink),
					).Selectable()
				}
			})
		}
	})
}

// Present ongoing SSH handshakes in the same Task Manager rather than a
// second competing footer progress bar. These shared host flights aren't
// canceled from the generic task panel; explicit machine disconnect owns that.
func (a *App) remoteBackgroundTasks() []*bgTask {
	a.remotesMu.Lock()
	defer a.remotesMu.Unlock()
	var out []*bgTask
	for host, st := range a.remoteStates {
		if st == nil || !st.connecting || a.remotes[host] != nil {
			continue
		}
		frac := float32(st.frac)
		if frac <= 0 {
			frac = -1
		}
		step := st.hostProgressText()
		if st.startedAt.IsZero() {
			st.startedAt = time.Now()
		}
		out = append(out, &bgTask{ID: "ssh:" + host, Title: "SSH " + host, Detail: step, DetailTooltip: st.hostProgressDetail(), Status: bgTaskRunning, Progress: frac, StartedAt: st.startedAt})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out
}
func (a *App) remoteBackgroundKey() string {
	var b strings.Builder
	for _, task := range a.remoteBackgroundTasks() {
		fmt.Fprintf(&b, "%s|%s|%s|%.2f|%s;", task.ID, task.Detail, task.DetailTooltip, task.Progress, formatBgDuration(time.Since(task.StartedAt)))
	}
	return b.String()
}
