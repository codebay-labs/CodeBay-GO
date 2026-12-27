package app

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/cron"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type cronUIState struct {
	rev             uint64
	loaded          bool
	loading         bool
	runsLoading     bool
	saving          bool
	runningJobID    string
	err             string
	jobs            []cron.Job
	runs            []cron.RunRecord
	runsJobID       string
	selectedID      string
	filterChannelID string

	// Create / Edit modal state (kept isolated from background cron.run refreshes).
	modalOpen      bool
	modalEditID    string
	modalName      string
	modalSchedule  string
	modalChannelID string
	modalMode      string
	modalMembers   []string
	modalPrompt    string
	modalOverlap   string
	modalEnabled   bool
	modalErr       string

	// Delete confirmation modal.
	confirmDeleteID   string
	confirmDeleteName string
}

type cronPreset struct {
	label string
	expr  string
}

func cronSchedulePresets() []cronPreset {
	return []cronPreset{
		{label: t("每小时", "Hourly"), expr: "@hourly"},
		{label: t("每天 09:00", "Daily 09:00"), expr: "0 9 * * *"},
		{label: t("工作日 09:30", "Weekdays 09:30"), expr: "30 9 * * 1-5"},
		{label: t("每周一 10:00", "Mon 10:00"), expr: "0 10 * * 1"},
		{label: t("每 30 分钟", "Every 30m"), expr: "@every 30m"},
	}
}

type cronPromptTemplate struct {
	label  string
	name   string
	prompt string
}

func cronPromptTemplates() []cronPromptTemplate {
	return []cronPromptTemplate{
		{
			label:  t("昨日 Git 日报", "Daily Git digest"),
			name:   t("每日代码变更早报", "Daily Git Digest"),
			prompt: t("请汇总过去 24 小时内的 Git 提交记录、主要代码改动与待关注风险，输出简洁的每日研发早报。", "Summarize Git commits, key code changes, and risks from the past 24 hours into a concise daily engineering digest."),
		},
		{
			label:  t("依赖 / CI 巡检", "CI & build check"),
			name:   t("定时构建与测试巡检", "Scheduled Build & Test Audit"),
			prompt: t("请检查当前仓库的测试状态、未提交改动或近期失败的构建，如有异常请给出定位建议。", "Check the repository test status, uncommitted changes, or recent build issues, and report actionable findings."),
		},
		{
			label:  t("待办跟进提醒", "Pending follow-ups"),
			name:   t("群聊待办事项跟进", "Channel Follow-up Check"),
			prompt: t("请回顾本群近期未完成的待办与阻塞项，整理优先级清单并提醒相关成员推进。", "Review open action items and blockers in this group, list priorities, and remind relevant members to follow up."),
		},
	}
}

// cronHumanSchedule formats common 5-field cron expressions and macros into a
// concise, readable label. Unrecognized expressions fall back to the raw string.
func cronHumanSchedule(expr string) string {
	raw := strings.TrimSpace(expr)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	switch lower {
	case "@hourly":
		return t("每小时整点", "Every hour")
	case "@daily", "@midnight":
		return t("每天 00:00", "Daily 00:00")
	case "@weekly":
		return t("每周日 00:00", "Weekly Sun 00:00")
	case "@monthly":
		return t("每月 1 日 00:00", "Monthly 1st 00:00")
	}
	if strings.HasPrefix(lower, "@every ") {
		dur := strings.TrimSpace(raw[len("@every "):])
		return fmt.Sprintf(t("每 %s", "Every %s"), dur)
	}
	fields := strings.Fields(raw)
	if len(fields) != 5 {
		return raw
	}
	minF, hourF, domF, monF, dowF := fields[0], fields[1], fields[2], fields[3], fields[4]
	if domF == "*" && monF == "*" && dowF == "*" {
		if strings.HasPrefix(minF, "*/") && hourF == "*" {
			if n, err := strconv.Atoi(strings.TrimPrefix(minF, "*/")); err == nil && n > 0 {
				return fmt.Sprintf(t("每 %d 分钟", "Every %d min"), n)
			}
		}
		if minF == "0" && strings.HasPrefix(hourF, "*/") {
			if n, err := strconv.Atoi(strings.TrimPrefix(hourF, "*/")); err == nil && n > 0 {
				return fmt.Sprintf(t("每 %d 小时", "Every %d hr"), n)
			}
		}
	}
	minNum, minErr := strconv.Atoi(minF)
	hourNum, hourErr := strconv.Atoi(hourF)
	if minErr == nil && hourErr == nil && minNum >= 0 && minNum <= 59 && hourNum >= 0 && hourNum <= 23 {
		hm := fmt.Sprintf("%02d:%02d", hourNum, minNum)
		if domF == "*" && monF == "*" {
			switch dowF {
			case "*":
				return fmt.Sprintf(t("每天 %s", "Daily %s"), hm)
			case "1-5", "mon-fri", "MON-FRI":
				return fmt.Sprintf(t("工作日 %s", "Weekdays %s"), hm)
			case "0,6", "6,0", "sat,sun", "SAT,SUN":
				return fmt.Sprintf(t("周末 %s", "Weekends %s"), hm)
			case "1", "mon", "MON":
				return fmt.Sprintf(t("每周一 %s", "Mon %s"), hm)
			case "2", "tue", "TUE":
				return fmt.Sprintf(t("每周二 %s", "Tue %s"), hm)
			case "3", "wed", "WED":
				return fmt.Sprintf(t("每周三 %s", "Wed %s"), hm)
			case "4", "thu", "THU":
				return fmt.Sprintf(t("每周四 %s", "Thu %s"), hm)
			case "5", "fri", "FRI":
				return fmt.Sprintf(t("每周五 %s", "Fri %s"), hm)
			case "6", "sat", "SAT":
				return fmt.Sprintf(t("每周六 %s", "Sat %s"), hm)
			case "0", "7", "sun", "SUN":
				return fmt.Sprintf(t("每周日 %s", "Sun %s"), hm)
			}
		}
		if monF == "*" && dowF == "*" {
			if domNum, err := strconv.Atoi(domF); err == nil && domNum >= 1 && domNum <= 31 {
				return fmt.Sprintf(t("每月 %d 日 %s", "Monthly day %d %s"), domNum, hm)
			}
		}
	}
	return raw
}

// cronNextRuns parses expr and returns the next n trigger instants after from.
func cronNextRuns(expr string, from time.Time, n int) ([]time.Time, error) {
	sched, err := cron.Parse(expr)
	if err != nil {
		return nil, err
	}
	if n <= 0 {
		return nil, nil
	}
	out := make([]time.Time, 0, n)
	cur := from
	for range n {
		next := sched.Next(cur)
		if next.IsZero() {
			break
		}
		out = append(out, next)
		cur = next
	}
	return out, nil
}

func cronFormatNextRun(next time.Time, now time.Time) string {
	if next.IsZero() {
		return t("未计划", "Unscheduled")
	}
	localNext := next.Local()
	localNow := now.Local()
	y1, m1, d1 := localNow.Date()
	y2, m2, d2 := localNext.Date()
	if y1 == y2 && m1 == m2 && d1 == d2 {
		return fmt.Sprintf(t("今天 %s", "Today %s"), localNext.Format("15:04"))
	}
	tom := localNow.AddDate(0, 0, 1)
	yt, mt, dt := tom.Date()
	if yt == y2 && mt == m2 && dt == d2 {
		return fmt.Sprintf(t("明天 %s", "Tomorrow %s"), localNext.Format("15:04"))
	}
	return localNext.Format("01-02 15:04")
}

func cronRunDuration(rec cron.RunRecord) string {
	if rec.StartedAt.IsZero() || rec.FinishedAt.IsZero() || !rec.FinishedAt.After(rec.StartedAt) {
		return ""
	}
	d := rec.FinishedAt.Sub(rec.StartedAt)
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
}

func validateCronForm(name, schedule, channelID, prompt string) string {
	if strings.TrimSpace(name) == "" {
		return t("请填写任务名称。", "Task name is required.")
	}
	if _, err := cron.Parse(schedule); err != nil {
		return fmt.Sprintf(t("执行周期无效：%v", "Invalid schedule: %v"), err)
	}
	if strings.TrimSpace(channelID) == "" {
		return t("请选择投递目标群聊。", "Target channel is required.")
	}
	if strings.TrimSpace(prompt) == "" {
		return t("请填写触发后要发送的执行指令。", "Prompt text is required.")
	}
	return ""
}

func (a *App) cronVisibleJobs() []cron.Job {
	if a.channels == nil {
		return nil
	}
	all := a.channels.cron.jobs
	filter := strings.TrimSpace(a.channels.cron.filterChannelID)
	if filter == "" {
		return all
	}
	out := make([]cron.Job, 0, len(all))
	for _, j := range all {
		if j.ChannelID == filter {
			out = append(out, j)
		}
	}
	return out
}

func (a *App) cronJobCounts() (enabled, total int) {
	if a.channels == nil {
		return 0, 0
	}
	jobs := a.cronVisibleJobs()
	total = len(jobs)
	for _, j := range jobs {
		if j.Enabled {
			enabled++
		}
	}
	return enabled, total
}

func (a *App) cronTotalJobCount() int {
	if a.channels == nil {
		return 0
	}
	return len(a.channels.cron.jobs)
}

func (a *App) cronChannelByID(id string) (channels.Channel, bool) {
	if a.channels == nil || id == "" {
		return channels.Channel{}, false
	}
	for _, ch := range a.channels.list {
		if ch.ID == id {
			return ch, true
		}
	}
	return channels.Channel{}, false
}

func (a *App) cronChannelName(id string) string {
	if ch, ok := a.cronChannelByID(id); ok {
		return ch.Name
	}
	if id == "" {
		return t("未选择", "None")
	}
	return id
}

func (a *App) openCronDashboard(filterChannelID string) {
	a.ensureChannelsLoaded()
	st := a.channels
	st.cronOpen = true
	st.profilesModalOpen = false
	st.cron.filterChannelID = strings.TrimSpace(filterChannelID)
	st.cron.err = ""
	st.cron.rev++
	st.revision++
	a.notifyChannelsUI()
	a.syncChannelTimeline()
	a.refreshCronJobs()
}

func (a *App) refreshCronJobs() {
	st := a.channels
	if st == nil || a.agentRPC == nil {
		return
	}
	st.cron.loading = true
	st.cron.rev++
	a.notifyChannelsUI()
	client := a.agentRPC
	go func() {
		var res struct {
			Jobs []cron.Job `json:"jobs"`
		}
		err := client.callRPC(protocol.MethodCronList, map[string]any{}, &res)
		a.post(func() {
			if a.channels != st {
				return
			}
			st.cron.loading = false
			st.cron.loaded = true
			if err != nil {
				st.cron.err = err.Error()
				st.cron.rev++
				a.notifyChannelsUI()
				return
			}
			st.cron.err = ""
			st.cron.jobs = res.Jobs
			visible := a.cronVisibleJobs()
			found := false
			for _, j := range visible {
				if j.ID == st.cron.selectedID {
					found = true
					break
				}
			}
			if !found {
				if len(visible) > 0 {
					st.cron.selectedID = visible[0].ID
				} else {
					st.cron.selectedID = ""
					st.cron.runs = nil
					st.cron.runsJobID = ""
				}
			}
			st.cron.rev++
			st.revision++
			a.notifyChannelsUI()
			if st.cron.selectedID != "" {
				a.refreshCronRuns(st.cron.selectedID)
			}
		})
	}()
}

func (a *App) refreshCronRuns(jobID string) {
	st := a.channels
	if st == nil || a.agentRPC == nil || jobID == "" {
		return
	}
	st.cron.runsLoading = true
	st.cron.runsJobID = jobID
	st.cron.rev++
	a.notifyChannelsUI()
	client := a.agentRPC
	go func() {
		var res struct {
			Runs []cron.RunRecord `json:"runs"`
		}
		err := client.callRPC(protocol.MethodCronRuns, map[string]any{
			"job_id": jobID,
			"limit":  30,
		}, &res)
		a.post(func() {
			if a.channels != st || st.cron.selectedID != jobID {
				return
			}
			st.cron.runsLoading = false
			if err == nil {
				st.cron.runs = res.Runs
			}
			st.cron.rev++
			a.notifyChannelsUI()
		})
	}()
}

func (a *App) selectCronJob(jobID string) {
	st := a.channels
	if st == nil || jobID == "" {
		return
	}
	if st.cron.selectedID == jobID && st.cron.runsJobID == jobID {
		return
	}
	st.cron.selectedID = jobID
	st.cron.runs = nil
	st.cron.runsJobID = ""
	st.cron.rev++
	a.notifyChannelsUI()
	a.refreshCronRuns(jobID)
}

func (a *App) toggleCronJob(jobID string, enabled bool) {
	st := a.channels
	if st == nil || a.agentRPC == nil || jobID == "" {
		return
	}
	// Optimistic toggle so ui.Switch feels immediate.
	for i := range st.cron.jobs {
		if st.cron.jobs[i].ID == jobID {
			st.cron.jobs[i].Enabled = enabled
			break
		}
	}
	st.cron.rev++
	a.notifyChannelsUI()
	client := a.agentRPC
	go func() {
		var res struct {
			Job cron.Job `json:"job"`
		}
		err := client.callRPC(protocol.MethodCronToggle, map[string]any{
			"id":      jobID,
			"enabled": enabled,
		}, &res)
		a.post(func() {
			if a.channels != st {
				return
			}
			if err != nil {
				st.cron.err = err.Error()
				a.refreshCronJobs()
				return
			}
			for i := range st.cron.jobs {
				if st.cron.jobs[i].ID == res.Job.ID {
					st.cron.jobs[i] = res.Job
					break
				}
			}
			st.cron.err = ""
			st.cron.rev++
			a.notifyChannelsUI()
		})
	}()
}

func (a *App) runCronJobNow(jobID string) {
	st := a.channels
	if st == nil || a.agentRPC == nil || jobID == "" {
		return
	}
	st.cron.runningJobID = jobID
	st.cron.err = ""
	st.cron.rev++
	a.notifyChannelsUI()
	client := a.agentRPC
	go func() {
		var res struct {
			Run cron.RunRecord `json:"run"`
		}
		err := client.callRPC(protocol.MethodCronRunNow, map[string]any{"id": jobID}, &res)
		a.post(func() {
			if a.channels != st {
				return
			}
			st.cron.runningJobID = ""
			if err != nil {
				st.cron.err = err.Error()
				st.cron.rev++
				a.notifyChannelsUI()
				return
			}
			a.refreshCronJobs()
			if st.cron.selectedID == jobID {
				a.refreshCronRuns(jobID)
			}
		})
	}()
}

func (a *App) deleteCronJob(jobID string) {
	st := a.channels
	if st == nil || a.agentRPC == nil || jobID == "" {
		return
	}
	client := a.agentRPC
	go func() {
		err := client.callRPC(protocol.MethodCronDelete, map[string]any{"id": jobID}, nil)
		a.post(func() {
			if a.channels != st {
				return
			}
			if err != nil {
				st.cron.err = err.Error()
				st.cron.rev++
				a.notifyChannelsUI()
				return
			}
			if st.cron.selectedID == jobID {
				st.cron.selectedID = ""
				st.cron.runs = nil
				st.cron.runsJobID = ""
			}
			a.refreshCronJobs()
		})
	}()
}

func (a *App) handleCronRunEvent(raw json.RawMessage) {
	var rec cron.RunRecord
	if json.Unmarshal(raw, &rec) != nil || rec.JobID == "" {
		return
	}
	a.post(func() {
		st := a.channels
		if st == nil {
			return
		}
		for i := range st.cron.jobs {
			if st.cron.jobs[i].ID == rec.JobID {
				st.cron.jobs[i].LastRunAt = rec.StartedAt
				st.cron.jobs[i].LastStatus = rec.Status
				st.cron.jobs[i].LastError = rec.Error
				break
			}
		}
		if st.cron.selectedID == rec.JobID {
			replaced := false
			for i := range st.cron.runs {
				if st.cron.runs[i].ID == rec.ID {
					st.cron.runs[i] = rec
					replaced = true
					break
				}
			}
			if !replaced {
				st.cron.runs = append([]cron.RunRecord{rec}, st.cron.runs...)
				if len(st.cron.runs) > 30 {
					st.cron.runs = st.cron.runs[:30]
				}
			}
		}
		st.cron.rev++
		a.notifyChannelsUI()
		if st.cronOpen {
			a.refreshCronJobs()
		}
	})
}

func (a *App) jumpToCronRunMessage(rec cron.RunRecord) {
	if a.channels == nil || rec.ChannelID == "" {
		return
	}
	a.channels.cronOpen = false
	if rec.TopicID != "" {
		a.selectTopic(rec.ChannelID, rec.TopicID)
		if rec.MessageID > 0 {
			a.jumpToChannelMessage(rec.TopicID, rec.MessageID)
		}
		return
	}
	a.selectChannel(rec.ChannelID)
}

func (a *App) openCreateCronModal(defaultChannelID string) {
	a.ensureChannelsLoaded()
	st := a.channels
	chID := strings.TrimSpace(defaultChannelID)
	if chID == "" {
		chID = strings.TrimSpace(st.cron.filterChannelID)
	}
	if chID == "" && st.activeID != "" {
		chID = st.activeID
	}
	if chID == "" && len(st.list) > 0 {
		chID = st.list[0].ID
	}
	st.cron.modalOpen = true
	st.cron.modalEditID = ""
	st.cron.modalName = ""
	st.cron.modalSchedule = "0 9 * * *"
	st.cron.modalChannelID = chID
	st.cron.modalMode = cron.ModeIsolated
	st.cron.modalMembers = nil
	st.cron.modalPrompt = ""
	st.cron.modalOverlap = cron.OverlapSkip
	st.cron.modalEnabled = true
	st.cron.modalErr = ""
	st.cron.rev++
	a.notifyChannelsUI()
}

func (a *App) openEditCronModal(job cron.Job) {
	a.ensureChannelsLoaded()
	st := a.channels
	mode := job.Mode
	if mode != cron.ModeMain && mode != cron.ModeIsolated {
		mode = cron.ModeMain
	}
	overlap := job.OverlapPolicy
	if overlap != cron.OverlapAllow {
		overlap = cron.OverlapSkip
	}
	st.cron.modalOpen = true
	st.cron.modalEditID = job.ID
	st.cron.modalName = job.Name
	st.cron.modalSchedule = job.Schedule
	st.cron.modalChannelID = job.ChannelID
	st.cron.modalMode = mode
	st.cron.modalMembers = append([]string(nil), job.Members...)
	st.cron.modalPrompt = job.Prompt
	st.cron.modalOverlap = overlap
	st.cron.modalEnabled = job.Enabled
	st.cron.modalErr = ""
	st.cron.rev++
	a.notifyChannelsUI()
}

func (a *App) commitCronModal(onDone func()) {
	st := a.channels
	if st == nil {
		return
	}
	if a.agentRPC == nil {
		st.cron.modalErr = t("后台守护服务未连接，无法保存定时任务。", "Local daemon is not connected.")
		st.cron.rev++
		a.notifyChannelsUI()
		return
	}
	if errMsg := validateCronForm(st.cron.modalName, st.cron.modalSchedule, st.cron.modalChannelID, st.cron.modalPrompt); errMsg != "" {
		st.cron.modalErr = errMsg
		st.cron.rev++
		a.notifyChannelsUI()
		return
	}
	job := cron.Job{
		ID:            st.cron.modalEditID,
		Name:          strings.TrimSpace(st.cron.modalName),
		Enabled:       st.cron.modalEnabled,
		Schedule:      strings.TrimSpace(st.cron.modalSchedule),
		ChannelID:     strings.TrimSpace(st.cron.modalChannelID),
		Mode:          st.cron.modalMode,
		Prompt:        strings.TrimSpace(st.cron.modalPrompt),
		Members:       append([]string(nil), st.cron.modalMembers...),
		OverlapPolicy: st.cron.modalOverlap,
	}
	st.cron.saving = true
	st.cron.modalErr = ""
	st.cron.rev++
	a.notifyChannelsUI()
	client := a.agentRPC
	go func() {
		var res struct {
			Job cron.Job `json:"job"`
		}
		err := client.callRPC(protocol.MethodCronSave, map[string]any{"job": job}, &res)
		a.post(func() {
			if a.channels != st {
				return
			}
			st.cron.saving = false
			if err != nil {
				st.cron.modalErr = err.Error()
				st.cron.rev++
				a.notifyChannelsUI()
				return
			}
			st.cron.modalOpen = false
			st.cron.selectedID = res.Job.ID
			st.cron.rev++
			a.notifyChannelsUI()
			if onDone != nil {
				onDone()
			}
			a.refreshCronJobs()
		})
	}()
}

// cronTabTitle renders the global top bar header when the Cron dashboard is open.
func (a *App) cronTabTitle() {
	st := a.channels
	p := a.palette
	enabled, total := a.cronJobCounts()
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(22), s.Height(22), s.Radius(6), s.Background(hexaAlpha(p.Brand, 0.14)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			if svg := Chrome("clock"); svg != nil {
				ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(p.Brand))
			}
		})
		ui.Text(t("定时任务", "Scheduled Tasks")).Style(s.FontSize(workspaceTitleFont), s.FontWeight(600), s.TextColor(p.Ink), s.SingleLine(true))
		ui.Row().Style(s.Height(badgeHeight), s.Padding(0, 7), s.Radius(9), s.Background(hexaAlpha(p.Green, 0.13)), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Textf(t("启用 %d / 共 %d", "%d enabled / %d total"), enabled, total).Style(s.FontSize(badgeFont), s.FontWeight(600), s.TextColor(p.Green), s.SingleLine(true))
		})
		if st.cron.filterChannelID != "" {
			chName := a.cronChannelName(st.cron.filterChannelID)
			chip := ui.ButtonBase().Key("cron-clear-filter").Style(s.Height(22), s.Padding(0, 7), s.Radius(6), s.Background(hexaAlpha(p.Brand, 0.12)), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).
				Label(t("清除群聊筛选", "Clear channel filter")).Tooltip(t("点击查看全部群聊的定时任务", "Click to show scheduled tasks across all channels"))
			chip.Style(s.Hover(s.Background(hexaAlpha(p.Brand, 0.20))))
			chip.Children(func() {
				ui.Text("# "+chName).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.Brand), s.SingleLine(true))
				if svg := Chrome("x"); svg != nil {
					ui.Icon(svg).Style(s.Width(10), s.Height(10), s.TextColor(p.Brand))
				}
			})
			chip.OnClick(func() {
				st.cron.filterChannelID = ""
				st.cron.rev++
				a.notifyChannelsUI()
				a.refreshCronJobs()
			})
		}
		ui.Spacer()
		a.headerButton("refresh", t("刷新任务列表", "Refresh scheduled tasks"), false, func() {
			a.refreshCronJobs()
		})
		panelPrimaryButton(t("+ 新建定时任务", "+ New Task")).Style(s.Height(26), s.FontSize(11.5), s.NoShrink(true)).OnClick(func() {
			a.openCreateCronModal(st.cron.filterChannelID)
		})
	})
}

// cronDashboardView renders the Master-Detail scheduled tasks console inside
// Channels mode's right main workspace.
func (a *App) cronDashboardView() {
	a.ensureChannelsLoaded()
	st := a.channels
	if !st.cron.loaded && !st.cron.loading {
		a.post(func() {
			if a.channels == st && !st.cron.loaded && !st.cron.loading {
				a.refreshCronJobs()
			}
		})
	}
	watchUI(func() uint64 { return st.cron.rev }, func(uint64) { a.cronDashboardContent() })
}

func (a *App) cronDashboardContent() {
	st := a.channels
	p := a.palette
	jobs := a.cronVisibleJobs()

	var selected *cron.Job
	for i := range jobs {
		if jobs[i].ID == st.cron.selectedID {
			selected = &jobs[i]
			break
		}
	}
	if selected == nil && len(jobs) > 0 {
		id := jobs[0].ID
		selected = &jobs[0]
		if st.cron.runsJobID != id && !st.cron.runsLoading {
			a.post(func() {
				if a.channels == st && st.cron.runsJobID != id && !st.cron.runsLoading {
					st.cron.selectedID = id
					a.refreshCronRuns(id)
				}
			})
		}
	}

	ui.Column().Key("cron-dashboard-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		if st.cron.err != "" {
			ui.Row().Style(s.Width(s.Fill), s.Padding(7, 16), s.Gap(8), s.Align(s.Center), s.Background(mixColor(p.Surface, p.Red, 0.10))).Children(func() {
				if svg := Chrome("alert"); svg != nil {
					ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(p.Red), s.NoShrink(true))
				}
				ui.Text(st.cron.err).Style(s.FontSize(11.5), s.TextColor(p.Red), s.Grow(1), s.MaxLines(2))
				dismiss := ui.ButtonBase().Key("cron-err-dismiss").Style(s.Width(20), s.Height(20), s.Radius(5), s.Align(s.Center), s.Justify(s.Center)).Label(t("关闭", "Dismiss"))
				dismiss.Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(s.Width(11), s.Height(11), s.TextColor(p.Red))
					}
				})
				dismiss.OnClick(func() {
					st.cron.err = ""
					st.cron.rev++
					a.notifyChannelsUI()
				})
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(p.Hairline))
		}

		if len(jobs) == 0 {
			ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center), s.Padding(32), s.Gap(12)).Children(func() {
				ui.Box().Style(s.Width(48), s.Height(48), s.Radius(14), s.Background(hexaAlpha(p.Brand, 0.12)), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					if svg := Chrome("clock"); svg != nil {
						ui.Icon(svg).Style(s.Width(24), s.Height(24), s.TextColor(p.Brand))
					}
				})
				title := t("还没有定时任务", "No scheduled tasks yet")
				if st.cron.filterChannelID != "" {
					title = fmt.Sprintf(t("#%s 还没有定时任务", "No scheduled tasks for #%s"), a.cronChannelName(st.cron.filterChannelID))
				}
				ui.Text(title).Style(panelTitle(p.Ink))
				ui.Text(t(
					"由后台守护进程 codebayd 按计划自动触发，将指令投递到指定群聊并同步至飞书。适合每日代码早报、CI 巡检与定期复盘。",
					"Triggered automatically by the codebayd daemon, delivering prompts into target channels (and synced Feishu groups) for daily digests, CI audits, and recurring checks.",
				)).Style(s.FontSize(12), s.TextColor(p.Muted), s.TextAlign(s.Center), s.MaxWidth(460))
				ui.Row().Style(s.Gap(8)).Children(func() {
					panelPrimaryButton(t("+ 新建定时任务", "+ Create Scheduled Task")).Style(s.FontSize(12)).OnClick(func() {
						a.openCreateCronModal(st.cron.filterChannelID)
					})
					if st.cron.filterChannelID != "" {
						ui.Button(t("查看全部任务", "Show all tasks")).Style(s.FontSize(12)).OnClick(func() {
							st.cron.filterChannelID = ""
							st.cron.rev++
							a.notifyChannelsUI()
							a.refreshCronJobs()
						})
					}
				})
			})
			return
		}

		// Master-Detail split layout.
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() {
			// Left: Task list column.
			size := ui.Current().Size()
			listWidth := func() float32 {
				return min(340, max(200, size.Get().Width*0.30))
			}
			ui.Column().Style(s.Width(listWidth), s.Height(s.Fill), s.NoShrink(true)).Children(func() {
				ui.ScrollView().TrackScroll(a.scrollState("cron-job-list")).Key("cron-job-list-scroll").Style(s.Grow(1), s.MinHeight(0), s.Padding(12, 12), s.Gap(8)).Children(func() {
					now := time.Now()
					for _, job := range jobs {
						a.cronJobCard(job, selected != nil && selected.ID == job.ID, now)
					}
				})
			})

			ui.Box().Style(s.Width(1), s.Height(s.Fill), s.NoShrink(true), s.Background(p.Hairline))

			// Right: Selected job detail & execution history.
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				if selected == nil {
					ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text(t("选择左侧定时任务查看详情与执行记录", "Select a scheduled task to inspect details and run history.")).Style(s.FontSize(12), s.TextColor(p.Muted))
					})
					return
				}
				a.cronJobDetailPane(*selected)
			})
		})
	})
}

func (a *App) cronJobStatusMeta(job cron.Job) (label string, dotColor s.Color) {
	p := a.palette
	if a.channels != nil && a.channels.cron.runningJobID == job.ID {
		return t("执行中", "Running"), p.Brand
	}
	if !job.Enabled {
		return t("已暂停", "Paused"), p.Faint
	}
	if job.LastStatus == "error" {
		return t("上次失败", "Last failed"), p.Red
	}
	return t("已启用", "Enabled"), p.Green
}

func (a *App) cronJobCard(job cron.Job, isSelected bool, now time.Time) {
	st := a.channels
	p := a.palette
	_, dotColor := a.cronJobStatusMeta(job)

	card := panelSelectableCard(ui.Column().Key("cron-card:"+job.ID), p, isSelected).Style(s.Width(s.Fill), s.Padding(11, 12), s.Gap(7))
	hovered := hoverSignal(card)
	skipCardClick := false

	card.Children(func() {
		// Row 1: status dot + title + native Switch toggle.
		ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(dotColor), s.NoShrink(true))
			nameColor := p.Ink
			if !job.Enabled {
				nameColor = p.Muted
			}
			ui.Text(job.Name).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(nameColor), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…")).Tooltip(job.Name)

			enabled := job.Enabled
			sw := a.switchControl(&enabled).Key("cron-sw:" + job.ID).OnChange(func() {
				skipCardClick = true
				a.toggleCronJob(job.ID, enabled)
			})
			sw.Tooltip(t("启用或暂停此定时任务", "Enable or pause this scheduled task"))
		})

		// Row 2: human schedule + target channel + mode badge.
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.Background(hexaAlpha(p.Brand, 0.10)), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
				if svg := Chrome("clock"); svg != nil {
					ui.Icon(svg).Style(s.Width(10.5), s.Height(10.5), s.TextColor(p.Brand))
				}
				ui.Text(cronHumanSchedule(job.Schedule)).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(p.Brand), s.SingleLine(true))
			})
			ui.Row().Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.Background(p.Raised), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text("# "+a.cronChannelName(job.ChannelID)).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxWidth(120), s.SingleLine(true), s.Ellipsis("…"))
			})
			modeLabel := t("主对话", "Main")
			if job.Mode == cron.ModeIsolated {
				modeLabel = t("独立话题", "Isolated")
			}
			ui.Row().Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.Background(p.Raised), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(modeLabel).Style(s.FontSize(11), s.TextColor(p.Faint), s.SingleLine(true))
			})
		})

		// Row 3: next run label + hover quick actions.
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			nextText := t("已暂停", "Paused")
			if job.Enabled {
				nextText = t("下次：", "Next: ") + cronFormatNextRun(job.NextRunAt, now)
			}
			ui.Text(nextText).Style(s.FontSize(11), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))

			ui.DynamicOn(hovered.Get, func(isHovered bool) {
				if !isHovered {
					return
				}
				ui.Row().Style(s.Gap(3), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					a.cronMiniIconBtn("cron-run:"+job.ID, "play", t("立即执行", "Run now"), p.Brand, func() {
						skipCardClick = true
						a.runCronJobNow(job.ID)
					})
					a.cronMiniIconBtn("cron-edit:"+job.ID, "pencil", t("编辑", "Edit"), p.Muted, func() {
						skipCardClick = true
						a.openEditCronModal(job)
					})
					a.cronMiniIconBtn("cron-del:"+job.ID, "trash", t("删除", "Delete"), p.Red, func() {
						skipCardClick = true
						st.cron.confirmDeleteID = job.ID
						st.cron.confirmDeleteName = job.Name
						st.cron.rev++
						a.notifyChannelsUI()
					})
				})
			})
		})
	})

	card.OnClick(func() {
		if skipCardClick {
			skipCardClick = false
			return
		}
		a.selectCronJob(job.ID)
	})
}

func (a *App) cronMiniIconBtn(key, icon, tip string, tint s.Color, onClick func()) {
	p := a.palette
	btn := ui.ButtonBase().Key(key).Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
		Label(tip).Tooltip(tip)
	btn.Style(s.Hover(s.Background(p.Chip)))
	btn.Children(func() {
		if svg := Chrome(icon); svg != nil {
			ui.Icon(svg).Style(s.Width(12.5), s.Height(12.5), s.TextColor(tint))
		}
	})
	btn.OnClick(onClick)
}

func (a *App) cronJobDetailPane(job cron.Job) {
	st := a.channels
	p := a.palette
	statusLabel, statusColor := a.cronJobStatusMeta(job)
	isRunning := st.cron.runningJobID == job.ID

	ui.ScrollView().TrackScroll(a.scrollState("cron-detail:"+job.ID)).Key("cron-detail-scroll:"+job.ID).Style(s.Grow(1), s.MinHeight(0), s.Padding(18, 22), s.Gap(16)).Children(func() {
		// Top title & action buttons.
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(200), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true)).Children(func() {
					ui.Text(job.Name).Style(panelTitle(p.Ink))
					ui.Row().Style(s.Height(22), s.Padding(0, 8), s.Radius(11), s.Background(hexaAlpha(statusColor, 0.14)), s.Align(s.Center), s.Gap(5), s.NoShrink(true)).Children(func() {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(statusColor))
						ui.Text(statusLabel).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(statusColor))
					})
				})
				if job.Enabled && !job.NextRunAt.IsZero() {
					ui.Textf(t("下次计划执行：%s（%s）", "Next scheduled run: %s (%s)"), job.NextRunAt.Local().Format("2006-01-02 15:04"), cronFormatNextRun(job.NextRunAt, time.Now())).
						Style(s.FontSize(11.5), s.TextColor(p.Muted))
				}
			})

			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				runLbl := t("立即执行", "Run now")
				if isRunning {
					runLbl = t("执行中…", "Running…")
				}
				panelPrimaryButton(runLbl).Style(s.Height(28), s.FontSize(11.5)).Disabled(isRunning).OnClick(func() {
					a.runCronJobNow(job.ID)
				})
				ui.Button(t("编辑", "Edit")).Style(s.Height(28), s.FontSize(11.5)).OnClick(func() {
					a.openEditCronModal(job)
				})
				delBtn := dangerButton(t("删除", "Delete")).Key("cron-detail-del:"+job.ID).Style(s.Height(28), s.FontSize(11.5)).
					Tooltip(t("删除此定时任务", "Delete this scheduled task"))
				delBtn.OnClick(func() {
					st.cron.confirmDeleteID = job.ID
					st.cron.confirmDeleteName = job.Name
					st.cron.rev++
					a.notifyChannelsUI()
				})
			})
		})

		// Metadata chips strip.
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
			a.cronMetaChip(t("周期", "Schedule"), fmt.Sprintf("%s  (%s)", cronHumanSchedule(job.Schedule), job.Schedule), true)
			chChip := ui.ButtonBase().Key("cron-meta-ch:"+job.ID).Style(s.Height(26), s.Padding(0, 10), s.Radius(7), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center), s.Gap(5)).
				Label(a.cronChannelName(job.ChannelID)).Tooltip(t("点击跳转到该群聊", "Click to open this channel"))
			chChip.Style(s.Hover(s.Background(p.Hover)))
			chChip.Children(func() {
				ui.Text(t("投递群聊", "Channel")).Style(s.FontSize(11), s.TextColor(p.Faint))
				ui.Text("# "+a.cronChannelName(job.ChannelID)).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.Brand))
			})
			chChip.OnClick(func() {
				st.cronOpen = false
				a.selectChannel(job.ChannelID)
			})

			modeText := t("复用主对话", "Reuse main feed")
			if job.Mode == cron.ModeIsolated {
				modeText = t("每次新建独立话题", "New isolated topic per run")
			}
			a.cronMetaChip(t("执行模式", "Mode"), modeText, false)

			overlapText := t("运行中跳过", "Skip if running")
			if job.OverlapPolicy == cron.OverlapAllow {
				overlapText = t("允许并发", "Allow overlap")
			}
			a.cronMetaChip(t("重入策略", "Overlap"), overlapText, false)

			if ch, ok := a.cronChannelByID(job.ChannelID); ok && len(job.Members) > 0 {
				var names []string
				for _, mid := range job.Members {
					if m, ok := ch.MemberByID(mid); ok {
						names = append(names, "@"+m.Label())
					}
				}
				if len(names) > 0 {
					a.cronMetaChip(t("指定成员", "Members"), strings.Join(names, ", "), false)
				}
			}
		})

		// Prompt preview card.
		ui.Column().Style(s.Width(s.Fill), s.Padding(12, 14), s.Gap(6), panelCardStyle(p)).Children(func() {
			ui.Text(t("触发后发送的指令（Prompt）", "Prompt delivered on trigger")).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.Muted))
			ui.Text(job.Prompt).Style(s.FontSize(12.5), s.LineHeight(1.55), s.TextColor(p.Ink)).Selectable()
		})

		// Recent execution history.
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text(t("最近执行记录", "Recent runs")).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.Ink))
				if len(st.cron.runs) > 0 {
					ui.Row().Style(s.Height(22), s.Padding(0, 7), s.Radius(11), s.Background(p.Raised), s.Align(s.Center)).Children(func() {
						ui.Textf("%d", len(st.cron.runs)).Style(s.FontSize(11), s.TextColor(p.Muted))
					})
				}
				ui.Spacer()
				if st.cron.runsLoading {
					ui.Text(t("加载中…", "Loading…")).Style(s.FontSize(11), s.TextColor(p.Faint))
				} else {
					a.cronMiniIconBtn("cron-runs-refresh:"+job.ID, "refresh", t("刷新执行记录", "Refresh runs"), p.Muted, func() {
						a.refreshCronRuns(job.ID)
					})
				}
			})

			if len(st.cron.runs) == 0 && !st.cron.runsLoading {
				ui.Column().Style(s.Width(s.Fill), s.Padding(20, 14), panelCardStyle(p), s.Align(s.Center), s.Gap(4)).Children(func() {
					ui.Text(t("暂无执行记录", "No runs recorded yet")).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(p.Muted))
					ui.Text(t("可点击右上角「立即执行」进行一次测试验证。", "Click \"Run now\" above to trigger a test run.")).Style(s.FontSize(11), s.TextColor(p.Faint))
				})
				return
			}

			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				for _, rec := range st.cron.runs {
					a.cronRunRecordRow(rec)
				}
			})
		})
	})
}

func (a *App) cronMetaChip(label, value string, mono bool) {
	p := a.palette
	ui.Row().Style(s.Height(26), s.Padding(0, 10), s.Radius(7), s.Background(p.Raised), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center), s.Gap(5)).Children(func() {
		ui.Text(label).Style(s.FontSize(11), s.TextColor(p.Faint), s.NoShrink(true))
		txt := ui.Text(value).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(p.Ink), s.SingleLine(true))
		if mono {
			txt.Style(s.Font(homeMonoFont))
		}
	})
}

func (a *App) cronRunRecordRow(rec cron.RunRecord) {
	p := a.palette
	statusLabel, statusTint := t("成功", "OK"), p.Green
	switch rec.Status {
	case "running":
		statusLabel, statusTint = t("执行中", "Running"), p.Brand
	case "error":
		statusLabel, statusTint = t("失败", "Failed"), p.Red
	case "skipped":
		statusLabel, statusTint = t("跳过", "Skipped"), p.Amber
	}
	trigLabel := t("定时", "Schedule")
	if rec.Trigger == "manual" {
		trigLabel = t("手动", "Manual")
	}

	ui.Column().Key("cron-run-row:"+rec.ID).Style(s.Width(s.Fill), s.Padding(9, 12), s.Gap(5), panelCardStyle(p)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Height(22), s.Padding(0, 7), s.Radius(5), s.Background(hexaAlpha(statusTint, 0.14)), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(statusLabel).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(statusTint))
			})
			ui.Row().Style(s.Height(22), s.Padding(0, 6), s.Radius(5), s.Background(p.Surface), s.BorderWidth(1), s.BorderColor(p.Hairline), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Text(trigLabel).Style(s.FontSize(11), s.TextColor(p.Muted))
			})
			ui.Text(rec.StartedAt.Local().Format("2006-01-02 15:04:05")).Style(s.Font(homeMonoFont), s.FontSize(11), s.TextColor(p.Ink), s.NoShrink(true))
			if dur := cronRunDuration(rec); dur != "" {
				ui.Text("· "+dur).Style(s.Font(homeMonoFont), s.FontSize(11), s.TextColor(p.Muted), s.NoShrink(true))
			}
			ui.Spacer()
			if rec.TopicID != "" && rec.ChannelID != "" {
				jump := ui.ButtonBase().Key("cron-jump:"+rec.ID).Style(s.Height(24), s.Padding(0, 8), panelPrimaryStyle(p), s.Align(s.Center), s.Gap(4), s.NoShrink(true)).
					Label(t("查看消息", "View message")).Tooltip(t("跳转到群聊中对应的触发消息", "Jump to the delivered message in chat"))

				jump.Children(func() {
					ui.Text(t("查看消息 →", "View message →")).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.primaryInk()), s.SingleLine(true))
				})
				jump.OnClick(func() {
					a.jumpToCronRunMessage(rec)
				})
			}
		})
		if strings.TrimSpace(rec.Error) != "" {
			ui.Text(rec.Error).Style(s.FontSize(11), s.TextColor(p.Red), s.MaxLines(3)).Selectable()
		}
	})
}

// cronJobModal renders the Create/Edit Scheduled Task modal and Delete
// confirmation dialog. Mounted under a narrow reactive key (modalOpen,
// modalEditID, confirmDeleteID) so live cron.run events never remount inputs.
func (a *App) cronJobModal() {
	st := a.channels
	if st == nil {
		return
	}
	type cronModalKey struct {
		open      bool
		editID    string
		confirmID string
	}
	// Use watchUI instead of channelRegion so background wake ticks
	// (e.g. cron.run events or unrelated channel updates) never remount
	// the dialog or drop input focus.
	watchUI(func() cronModalKey {
		return cronModalKey{
			open:      st.cron.modalOpen,
			editID:    st.cron.modalEditID,
			confirmID: st.cron.confirmDeleteID,
		}
	}, func(cronModalKey) { a.cronJobModalContent() })
}

func (a *App) cronJobModalContent() {
	st := a.channels
	if st == nil {
		return
	}
	p := a.palette

	// 1. Create / Edit Scheduled Task Modal.
	if st.cron.modalOpen {
		open := ui.NewSignal(true)
		panelDialog(open, func(panel ui.Element) {
			panel.Style(s.Width(dialogWidth(580, dialogFrame)))
			title := t("新建定时任务", "New Scheduled Task")
			saveLbl := t("创建任务", "Create Task")
			if st.cron.modalEditID != "" {
				title = t("编辑定时任务", "Edit Scheduled Task")
				saveLbl = t("保存修改", "Save Changes")
			}
			submit := func() {
				a.commitCronModal(func() {
					open.Set(false)
				})
			}

			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(dialogHeight(680, dialogInsets)), s.Gap(12)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(26), s.Height(26), s.Radius(7), s.Background(hexaAlpha(p.Brand, 0.14)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						if svg := Chrome("clock"); svg != nil {
							ui.Icon(svg).Style(s.Width(14), s.Height(14), s.TextColor(p.Brand))
						}
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
						ui.Text(title).Style(panelTitle(p.Ink))
						ui.Text(t("到达时间后由后台守护进程自动投递至目标群聊", "Automatically delivered to the target channel by the local daemon")).Style(s.FontSize(11), s.TextColor(p.Muted))
					})
				})

				ui.ScrollView().TrackScroll(a.scrollState("cron-modal")).Key("cron-modal-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(12), s.Padding(2, 0)).Children(func() {
						// Name.
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							ui.Text(t("任务名称", "Task name")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Muted))
							nameInput := ui.TextInput(bindUI(&st.cron.modalName)).
								Placeholder(t("例如：每日代码变更早报", "e.g. Daily Git Digest"))
							nameInput.AutoFocus()
							nameInput.OnSubmit(submit)
							nameInput.Style(s.Width(s.Fill))
						})

						// Schedule presets + cron input + live next-3-runs preview.
						ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
							ui.Text(t("执行周期（5 段 Cron 或 @hourly / @daily / @every 30m）", "Schedule (5-field cron or @hourly / @daily / @every 30m)")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Muted))
							watchUI(func() string { return st.cron.modalSchedule }, func(curExpr string) {
								ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5)).Children(func() {
									for _, preset := range cronSchedulePresets() {
										pr := preset
										active := strings.TrimSpace(curExpr) == pr.expr
										chip := panelChoice(p, pr.label, active, compactChoice).Key("cron-preset:" + pr.expr)
										chip.OnClick(func() {
											st.cron.modalSchedule = pr.expr
										})
									}
								})
							})
							ui.TextInput(bindUI(&st.cron.modalSchedule)).
								Placeholder("0 9 * * *").
								OnSubmit(submit).
								Style(s.Width(s.Fill), s.Font(homeMonoFont))
							watchUI(func() string { return st.cron.modalSchedule }, func(curExpr string) {
								nexts, err := cronNextRuns(curExpr, time.Now(), 3)
								if err != nil {
									ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(7), s.Background(mixColor(p.Surface, p.Red, 0.08)), s.Gap(6), s.Align(s.Center)).Children(func() {
										if svg := Chrome("alert"); svg != nil {
											ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Red), s.NoShrink(true))
										}
										ui.Text(err.Error()).Style(s.FontSize(11), s.TextColor(p.Red))
									})
									return
								}
								parts := make([]string, 0, len(nexts))
								for _, ts := range nexts {
									parts = append(parts, ts.Local().Format("01-02 15:04"))
								}
								ui.Row().Style(s.Width(s.Fill), s.Padding(6, 9), s.Radius(7), s.Background(mixColor(p.Surface, p.Green, 0.08)), s.Gap(6), s.Align(s.Center)).Children(func() {
									if svg := Chrome("check"); svg != nil {
										ui.Icon(svg).Style(s.Width(12), s.Height(12), s.TextColor(p.Green), s.NoShrink(true))
									}
									ui.Textf(t("%s · 下 3 次触发：%s", "%s · Next 3 runs: %s"), cronHumanSchedule(curExpr), strings.Join(parts, "  /  ")).
										Style(s.FontSize(11), s.TextColor(p.Green))
								})
							})
						})

						// Target channel picker.
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							ui.Text(t("投递目标群聊", "Target channel")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Muted))
							watchUI(func() string { return st.cron.modalChannelID }, func(activeChID string) {
								if len(st.list) == 0 {
									ui.Text(t("请先创建一个群聊或私聊会话。", "Create a group chat or DM first.")).Style(s.FontSize(11), s.TextColor(p.Amber))
									return
								}
								ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
									for _, ch := range st.list {
										cItem := ch
										active := activeChID == cItem.ID
										lbl := "# " + cItem.Name
										if cItem.IsDM() {
											lbl = t("私聊 · ", "DM · ") + cItem.Name
										}
										btn := panelChoice(p, lbl, active, regularChoice).Key("cron-pick-ch:" + cItem.ID)
										btn.OnClick(func() {
											if st.cron.modalChannelID != cItem.ID {
												st.cron.modalChannelID = cItem.ID
												st.cron.modalMembers = nil
											}
										})
									}
								})
							})
						})

						// Execution mode selector.
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							ui.Text(t("执行模式", "Execution mode")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Muted))
							watchUI(func() string { return st.cron.modalMode }, func(curMode string) {
								opts := []struct {
									id, title, desc string
								}{
									{cron.ModeIsolated, t("独立话题模式（推荐）", "Isolated topic (Recommended)"), t("每次触发新建独立话题 [定时] 任务名，避免污染主对话上下文", "Creates a fresh topic per run to keep context clean")},
									{cron.ModeMain, t("主对话模式", "Main feed"), t("直接投递到群聊默认对话中，连续沉淀在同一条消息流里", "Posts directly into the channel's main feed")},
								}
								ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
									for _, opt := range opts {
										o := opt
										active := curMode == o.id
										card := ui.ButtonBase().Key("cron-mode:"+o.id).Style(s.Grow(1), s.Basis(220), s.MinWidth(180), s.Padding(8, 10), s.Radius(8), s.BorderWidth(1)).Label(o.title)
										if active {
											card.Style(s.Background(hexaAlpha(p.Brand, 0.10)), s.BorderColor(p.Brand))
										} else {
											card.Style(s.Background(p.Raised), s.BorderColor(p.Hairline), s.Hover(s.Background(p.Hover)))
										}
										card.Children(func() {
											ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
												col := p.Ink
												if active {
													col = p.Brand
												}
												ui.Text(o.title).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(col))
												ui.Text(o.desc).Style(s.FontSize(11), s.TextColor(p.Muted), s.MaxLines(2))
											})
										})
										card.OnClick(func() {
											st.cron.modalMode = o.id
										})
									}
								})
							})
						})

						// Optional @members multi-select for the chosen channel.
						watchUI(func() string {
							return st.cron.modalChannelID + "|" + strings.Join(st.cron.modalMembers, ",")
						}, func(string) {
							ch, ok := a.cronChannelByID(st.cron.modalChannelID)
							if !ok || ch.IsDM() || len(ch.Members) == 0 {
								return
							}
							ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
								ui.Text(t("指定 @成员（可选，留空由群主理响应）", "Target @members (optional, defaults to channel lead)")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Muted))
								ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(5)).Children(func() {
									for _, mem := range ch.Members {
										if !mem.Enabled {
											continue
										}
										m := mem
										picked := false
										for _, id := range st.cron.modalMembers {
											if id == m.ID {
												picked = true
												break
											}
										}
										chip := panelChoice(p, "@"+m.Label(), picked, compactChoice).Key("cron-mem:" + m.ID)
										chip.OnClick(func() {
											if picked {
												next := make([]string, 0, len(st.cron.modalMembers))
												for _, id := range st.cron.modalMembers {
													if id != m.ID {
														next = append(next, id)
													}
												}
												st.cron.modalMembers = next
											} else {
												st.cron.modalMembers = append(st.cron.modalMembers, m.ID)
											}
										})
									}
								})
							})
						})

						// Prompt + quick templates.
						ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
								ui.Text(t("执行指令（Prompt）", "Prompt")).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(p.Muted))
								ui.Spacer()
								for _, tpl := range cronPromptTemplates() {
									tp := tpl
									btn := ui.ButtonBase().Key("cron-tpl:"+tp.label).Style(s.Height(22), s.Padding(0, 7), s.Radius(5), s.Background(p.Chip)).Label(tp.label)
									btn.Style(s.Hover(s.Background(p.ChipHover)))
									btn.Children(func() {
										ui.Text(tp.label).Style(s.FontSize(11), s.TextColor(p.Muted))
									})
									btn.OnClick(func() {
										if strings.TrimSpace(st.cron.modalName) == "" {
											st.cron.modalName = tp.name
										}
										st.cron.modalPrompt = tp.prompt
									})
								}
							})
							ui.TextArea(bindUI(&st.cron.modalPrompt)).
								Placeholder(t("输入到达触发时间后自动发送给群聊的指令…", "Enter the prompt to deliver when this schedule fires…")).
								Style(s.Height(92), s.Width(s.Fill), s.FontSize(12))
						})

						// Overlap policy & Enabled toggles.
						ui.Row().Style(s.Width(s.Fill), s.Gap(16), s.Align(s.Center), s.Wrap(true)).Children(func() {
							skipEnabled := st.cron.modalOverlap != cron.OverlapAllow
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								a.switchControl(&skipEnabled).OnChange(func() {
									if skipEnabled {
										st.cron.modalOverlap = cron.OverlapSkip
									} else {
										st.cron.modalOverlap = cron.OverlapAllow
									}
								})
								ui.Text(t("上次仍在运行则跳过", "Skip if previous run is active")).Style(s.FontSize(11.5), s.TextColor(p.Ink))
							})

							modalEnabled := st.cron.modalEnabled
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								a.switchControl(&modalEnabled).OnChange(func() {
									st.cron.modalEnabled = modalEnabled
								})
								ui.Text(t("启用此任务", "Enabled")).Style(s.FontSize(11.5), s.TextColor(p.Ink))
							})
						})
					})
				})

				watchUI(func() string { return st.cron.modalErr }, func(errText string) {
					if errText != "" {
						ui.Text(errText).Style(s.FontSize(11), s.TextColor(p.Red))
					}
				})

				panelActions().Children(func() {
					ui.Button(t("取消", "Cancel")).OnClick(func() {
						st.cron.modalOpen = false
						open.Set(false)
					})
					watchUI(func() bool { return st.cron.saving }, func(saving bool) {
						lbl := saveLbl
						if saving {
							lbl = t("保存中…", "Saving…")
						}
						panelPrimaryButton(lbl).Disabled(saving).OnClick(func() {
							submit()
						})
					})
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if shown {
				return
			}
			st.cron.modalOpen = false
		})
	}

	// 2. Delete Scheduled Task confirmation modal.
	if st.cron.confirmDeleteID != "" {
		open := ui.NewSignal(true)
		panelDialog(open, func(panel ui.Element) {
			panelForm(380).Children(func() {
				ui.Text(t("删除定时任务", "Delete Scheduled Task")).Style(panelTitle(p.Ink))
				ui.Textf(t("确认删除定时任务「%s」？删除后将不再按计划触发，已投递到群聊的历史消息不受影响。", "Delete scheduled task \"%s\"? Future triggers will stop; messages already delivered to channels stay intact."), st.cron.confirmDeleteName).Style(s.FontSize(12), s.TextColor(p.Muted))
				panelActions().Children(func() {
					ui.Button(t("取消", "Cancel")).OnClick(func() {
						st.cron.confirmDeleteID = ""
						open.Set(false)
					})
					dangerButton(t("删除", "Delete")).OnClick(func() {
						id := st.cron.confirmDeleteID
						st.cron.confirmDeleteID = ""
						open.Set(false)
						a.deleteCronJob(id)
					})
				})
			})
		})
		ui.Watch(open.Get, func(shown, _ bool) {
			if shown {
				return
			}
			st.cron.confirmDeleteID = ""
		})
	}
}
