package app

import (
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/cron"
	"github.com/codebay-labs/codebay-go/internal/workspace"
	"github.com/egoist/mygo/ui"
)

func TestCronHumanSchedule(t *testing.T) {
	prev := uiLanguage()
	setUILanguage("zh-Hans")
	t.Cleanup(func() { setUILanguage(prev) })
	cases := []struct {
		expr string
		want string
	}{
		{"@hourly", "每小时整点"},
		{"@daily", "每天 00:00"},
		{"@weekly", "每周日 00:00"},
		{"@monthly", "每月 1 日 00:00"},
		{"@every 30m", "每 30m"},
		{"*/15 * * * *", "每 15 分钟"},
		{"0 */2 * * *", "每 2 小时"},
		{"0 9 * * *", "每天 09:00"},
		{"30 9 * * 1-5", "工作日 09:30"},
		{"0 10 * * 1", "每周一 10:00"},
		{"0 8 15 * *", "每月 15 日 08:00"},
		{"5 4 3 2 1", "5 4 3 2 1"},
	}
	for _, tc := range cases {
		got := cronHumanSchedule(tc.expr)
		if got != tc.want {
			t.Errorf("cronHumanSchedule(%q) = %q, want %q", tc.expr, got, tc.want)
		}
	}
}

func TestCronNextRuns(t *testing.T) {
	base := time.Date(2026, 4, 10, 8, 30, 0, 0, time.Local)
	runs, err := cronNextRuns("0 9 * * *", base, 3)
	if err != nil {
		t.Fatalf("cronNextRuns unexpected error: %v", err)
	}
	if len(runs) != 3 {
		t.Fatalf("cronNextRuns returned %d runs, want 3", len(runs))
	}
	if runs[0].Day() != 10 || runs[0].Hour() != 9 || runs[0].Minute() != 0 {
		t.Errorf("first run = %v, want Apr 10 09:00", runs[0])
	}
	if runs[1].Day() != 11 || runs[2].Day() != 12 {
		t.Errorf("subsequent runs = %v, %v; want Apr 11, Apr 12", runs[1], runs[2])
	}

	if _, err := cronNextRuns("not-a-cron", base, 3); err == nil {
		t.Error("expected error for invalid cron expression, got nil")
	}
}

func TestCronFormatNextRunAndDuration(t *testing.T) {
	now := time.Date(2026, 4, 10, 8, 0, 0, 0, time.Local)
	if got := cronFormatNextRun(time.Time{}, now); got == "" {
		t.Error("expected non-empty label for zero next run")
	}
	today := time.Date(2026, 4, 10, 9, 30, 0, 0, time.Local)
	if got := cronFormatNextRun(today, now); !strings.Contains(got, "09:30") {
		t.Errorf("cronFormatNextRun(today) = %q, want to contain 09:30", got)
	}
	tomorrow := time.Date(2026, 4, 11, 9, 0, 0, 0, time.Local)
	if got := cronFormatNextRun(tomorrow, now); !strings.Contains(got, "09:00") {
		t.Errorf("cronFormatNextRun(tomorrow) = %q, want to contain 09:00", got)
	}

	rec := cron.RunRecord{
		StartedAt:  now,
		FinishedAt: now.Add(2500 * time.Millisecond),
	}
	if got := cronRunDuration(rec); got != "2.5s" {
		t.Errorf("cronRunDuration(2.5s) = %q, want 2.5s", got)
	}
	recLong := cron.RunRecord{
		StartedAt:  now,
		FinishedAt: now.Add(2*time.Minute + 5*time.Second),
	}
	if got := cronRunDuration(recLong); got != "2m05s" {
		t.Errorf("cronRunDuration(2m05s) = %q, want 2m05s", got)
	}
}

func TestValidateCronForm(t *testing.T) {
	if msg := validateCronForm("", "0 9 * * *", "ch1", "hi"); msg == "" {
		t.Error("expected error for empty name")
	}
	if msg := validateCronForm("Digest", "bad expr", "ch1", "hi"); msg == "" {
		t.Error("expected error for invalid schedule")
	}
	if msg := validateCronForm("Digest", "0 9 * * *", "", "hi"); msg == "" {
		t.Error("expected error for empty channel")
	}
	if msg := validateCronForm("Digest", "0 9 * * *", "ch1", "   "); msg == "" {
		t.Error("expected error for empty prompt")
	}
	if msg := validateCronForm("Digest", "0 9 * * *", "ch1", "Summarize commits"); msg != "" {
		t.Errorf("expected valid form, got error: %s", msg)
	}
}

func TestCronModalKeepsFocusOnBackgroundNotify(tst *testing.T) {
	a, ch, _, _ := policyTestApp(tst, nil)
	a.switchMode(workspace.Channels)
	tt := ui.NewTester(a.View, 1400, 900)
	tt.Frame()

	a.openCreateCronModal(ch.ID)
	tt.Frame()
	tt.Type("日报")
	tt.Frame()

	// Unrelated channel / cron.run wake signals must not remount the dialog.
	a.notifyChannelsUI()
	tt.Frame()
	a.notifyChannelsUI()
	tt.Frame()

	tt.Type("巡检")
	tt.Frame()
	if got := a.channels.cron.modalName; got != "日报巡检" {
		tst.Fatalf("cron modal lost focus on notify: got modalName=%q, want %q", got, "日报巡检")
	}

	// Submitting without prompt must show validation error and keep modal open.
	if err := tt.Click(t("创建任务", "Create Task")); err != nil {
		tst.Fatal(err)
	}
	tt.Advance(100 * time.Millisecond)
	if !a.channels.cron.modalOpen || a.channels.cron.modalErr == "" {
		tst.Fatalf("expected modal to stay open with error, open=%v err=%q", a.channels.cron.modalOpen, a.channels.cron.modalErr)
	}
}
