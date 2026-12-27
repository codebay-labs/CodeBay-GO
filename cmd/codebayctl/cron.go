package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func cmdCron(args []string) {
	if len(args) < 1 {
		cronUsage()
		os.Exit(2)
	}
	switch args[0] {
	case "list":
		cmdCronList(args[1:])
	case "add":
		cmdCronAdd(args[1:])
	case "toggle":
		cmdCronToggle(args[1:])
	case "run":
		cmdCronRun(args[1:])
	case "runs":
		cmdCronRuns(args[1:])
	case "rm", "delete":
		cmdCronDelete(args[1:])
	default:
		cronUsage()
		os.Exit(2)
	}
}

func cronUsage() {
	fmt.Fprint(os.Stderr, `usage: codebayctl cron <subcommand> [flags]

  list [--json] [--socket PATH]
      list scheduled cron jobs
  add --name NAME --schedule EXPR --channel ID [--topic ID] [--mode main|isolated] [--to m1,m2] [--tz IANA] --prompt TEXT
      create a scheduled job delivered into a channel (auto-syncs to Feishu)
  toggle --id JOB_ID --enabled=true|false
      enable or disable a scheduled job
  run --id JOB_ID [--json]
      trigger a scheduled job immediately
  runs [--id JOB_ID] [--limit N] [--json]
      show recent cron execution records
  rm --id JOB_ID
      delete a scheduled job
`)
}

func cmdCronList(args []string) {
	fs := flag.NewFlagSet("cron list", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)

	var res struct {
		Jobs []struct {
			ID         string    `json:"id"`
			Name       string    `json:"name"`
			Enabled    bool      `json:"enabled"`
			Schedule   string    `json:"schedule"`
			Mode       string    `json:"mode"`
			ChannelID  string    `json:"channel_id"`
			LastStatus string    `json:"last_status"`
			NextRunAt  time.Time `json:"next_run_at"`
		} `json:"jobs"`
	}
	if err := callRPC(*sock, protocol.MethodCronList, nil, &res); err != nil {
		fail("cron list: %v", err)
	}
	if *asJSON {
		printJSON(res)
		return
	}
	if len(res.Jobs) == 0 {
		fmt.Println("no cron jobs")
		return
	}
	fmt.Printf("%-18s %-7s %-16s %-9s %-10s %s\n", "ID", "ENABLED", "SCHEDULE", "MODE", "STATUS", "NAME")
	for _, j := range res.Jobs {
		st := j.LastStatus
		if st == "" {
			st = "-"
		}
		fmt.Printf("%-18s %-7v %-16s %-9s %-10s %s\n", j.ID, j.Enabled, j.Schedule, j.Mode, st, j.Name)
	}
}

func cmdCronAdd(args []string) {
	fs := flag.NewFlagSet("cron add", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	name := fs.String("name", "", "job display name")
	schedule := fs.String("schedule", "", "cron expression or @hourly/@daily/@weekly/@every 30m")
	channelID := fs.String("channel", "", "target channel id")
	topicID := fs.String("topic", "", "target topic id (for main mode)")
	mode := fs.String("mode", "main", "execution mode: main or isolated")
	to := fs.String("to", "", "comma-separated member IDs")
	tz := fs.String("tz", "", "optional IANA timezone (default: local)")
	prompt := fs.String("prompt", "", "prompt text to deliver")
	enabled := fs.Bool("enabled", true, "enable job immediately")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)

	if strings.TrimSpace(*name) == "" || strings.TrimSpace(*schedule) == "" || strings.TrimSpace(*channelID) == "" || strings.TrimSpace(*prompt) == "" {
		fail("cron add: --name, --schedule, --channel, and --prompt are required")
	}
	payload := buildCronAddPayload(*name, *schedule, *channelID, *topicID, *mode, *tz, *prompt, parseCommaList(*to), *enabled)
	var res map[string]any
	if err := callRPC(*sock, protocol.MethodCronSave, payload, &res); err != nil {
		fail("cron add: %v", err)
	}
	if *asJSON {
		printJSON(res)
		return
	}
	if job, ok := res["job"].(map[string]any); ok {
		fmt.Printf("saved cron job %v (%v)\n", job["id"], job["name"])
		return
	}
	printJSON(res)
}

func buildCronAddPayload(name, schedule, channelID, topicID, mode, tz, prompt string, members []string, enabled bool) map[string]any {
	job := map[string]any{
		"name":       name,
		"enabled":    enabled,
		"schedule":   schedule,
		"channel_id": channelID,
		"mode":       mode,
		"prompt":     prompt,
	}
	if topicID != "" {
		job["topic_id"] = topicID
	}
	if tz != "" {
		job["timezone"] = tz
	}
	if len(members) > 0 {
		job["members"] = members
	}
	return map[string]any{"job": job}
}

func cmdCronToggle(args []string) {
	fs := flag.NewFlagSet("cron toggle", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	id := fs.String("id", "", "job id")
	enabled := fs.Bool("enabled", true, "enabled state")
	_ = fs.Parse(args)
	if *id == "" {
		fail("cron toggle: --id is required")
	}
	var res map[string]any
	if err := callRPC(*sock, protocol.MethodCronToggle, map[string]any{"id": *id, "enabled": *enabled}, &res); err != nil {
		fail("cron toggle: %v", err)
	}
	fmt.Printf("job %s enabled=%v\n", *id, *enabled)
}

func cmdCronRun(args []string) {
	fs := flag.NewFlagSet("cron run", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	id := fs.String("id", "", "job id")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)
	if *id == "" {
		fail("cron run: --id is required")
	}
	var res map[string]any
	if err := callRPC(*sock, protocol.MethodCronRunNow, map[string]any{"id": *id}, &res); err != nil {
		fail("cron run: %v", err)
	}
	if *asJSON {
		printJSON(res)
		return
	}
	if rec, ok := res["run"].(map[string]any); ok {
		fmt.Printf("run %v status=%v topic=%v msg=%v\n", rec["id"], rec["status"], rec["topic_id"], rec["message_id"])
		return
	}
	printJSON(res)
}

func cmdCronRuns(args []string) {
	fs := flag.NewFlagSet("cron runs", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	id := fs.String("id", "", "optional job id filter")
	limit := fs.Int("limit", 20, "maximum records")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)

	var res struct {
		Runs []struct {
			ID        string    `json:"id"`
			JobID     string    `json:"job_id"`
			JobName   string    `json:"job_name"`
			Trigger   string    `json:"trigger"`
			Status    string    `json:"status"`
			TopicID   string    `json:"topic_id"`
			MessageID int64     `json:"message_id"`
			Error     string    `json:"error"`
			StartedAt time.Time `json:"started_at"`
		} `json:"runs"`
	}
	if err := callRPC(*sock, protocol.MethodCronRuns, map[string]any{"job_id": *id, "limit": *limit}, &res); err != nil {
		fail("cron runs: %v", err)
	}
	if *asJSON {
		printJSON(res)
		return
	}
	if len(res.Runs) == 0 {
		fmt.Println("no cron runs")
		return
	}
	fmt.Printf("%-18s %-10s %-9s %-10s %s\n", "RUN ID", "TRIGGER", "STATUS", "MSG ID", "JOB")
	for _, r := range res.Runs {
		fmt.Printf("%-18s %-10s %-9s %-10d %s\n", r.ID, r.Trigger, r.Status, r.MessageID, r.JobName)
	}
}

func cmdCronDelete(args []string) {
	fs := flag.NewFlagSet("cron rm", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	id := fs.String("id", "", "job id")
	_ = fs.Parse(args)
	if *id == "" {
		fail("cron rm: --id is required")
	}
	if err := callRPC(*sock, protocol.MethodCronDelete, map[string]any{"id": *id}, nil); err != nil {
		fail("cron rm: %v", err)
	}
	fmt.Printf("deleted cron job %s\n", *id)
}
