package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/ipc"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func cmdChannel(args []string) {
	if len(args) < 1 {
		channelUsage()
		os.Exit(2)
	}
	switch args[0] {
	case "list":
		cmdChannelList(args[1:])
	case "topics":
		cmdChannelTopics(args[1:])
	case "send":
		cmdChannelSend(args[1:])
	case "messages":
		cmdChannelMessages(args[1:])
	case "status":
		cmdChannelStatus(args[1:])
	case "cancel":
		cmdChannelCancel(args[1:])
	case "snapshots":
		cmdChannelSnapshots(args[1:])
	default:
		channelUsage()
		os.Exit(2)
	}
}

func channelUsage() {
	fmt.Fprint(os.Stderr, `usage: codebayctl channel <subcommand> [flags]

  list [--json] [--socket PATH]
      list channels and member counts
  topics --channel ID [--json] [--socket PATH]
      list topics in a channel
  send --channel ID [--topic ID] [--to m1,m2] [--immediate] [--wait] [--timeout 5m] [--json] <text>
      send a message to a channel (auto-queues when target member is busy)
  messages --topic ID [--limit N] [--json] [--socket PATH]
      list recent messages in a topic
  status --channel ID [--topic ID] [--json] [--socket PATH]
      show live runtime status for channel members
  cancel --channel ID --topic ID [--member ID] [--socket PATH]
      cancel running turns in a topic or for a single member
  snapshots --topic ID [--json] [--socket PATH]
      list recorded turn workspace snapshots for a topic
`)
}

// callRPC sends a single JSON-RPC call over IPC and unmarshals the result field.
func callRPC(sock, method string, params any, out any) error {
	if params == nil {
		params = map[string]any{}
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req := fmt.Sprintf(`{"id":"cli","method":%q,"params":%s}`, method, string(rawParams))
	c := dial(endpoint(sock))
	defer c.Close()
	frames, err := c.Call(ipc.Frame{Type: ipc.TypeRPC, Payload: []byte(req)}, doneOn(ipc.TypeRPC, ipc.TypeError))
	if err != nil {
		return err
	}
	last := frames[len(frames)-1]
	if last.Type == ipc.TypeError {
		return fmt.Errorf("%s", strings.TrimSpace(string(last.Payload)))
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(last.Payload, &resp); err != nil {
		return err
	}
	if resp.Error != nil {
		return fmt.Errorf("%s (code %d)", resp.Error.Message, resp.Error.Code)
	}
	if out != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func parseCommaList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func cmdChannelList(args []string) {
	fs := flag.NewFlagSet("channel list", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)

	var res struct {
		Channels []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Members []any  `json:"members"`
			Topics  []any  `json:"topics"`
		} `json:"channels"`
	}
	if err := callRPC(*sock, protocol.MethodChannelsList, nil, &res); err != nil {
		fail("channel list: %v", err)
	}
	if *asJSON {
		printJSON(res)
		return
	}
	if len(res.Channels) == 0 {
		fmt.Println("no channels")
		return
	}
	fmt.Printf("%-20s %-8s %-8s %s\n", "ID", "MEMBERS", "TOPICS", "NAME")
	for _, ch := range res.Channels {
		fmt.Printf("%-20s %-8d %-8d %s\n", ch.ID, len(ch.Members), len(ch.Topics), ch.Name)
	}
}

func cmdChannelTopics(args []string) {
	fs := flag.NewFlagSet("channel topics", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	chID := fs.String("channel", "", "channel id")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)
	if *chID == "" {
		fail("channel topics: --channel is required")
	}
	var res struct {
		Channel struct {
			Topics []struct {
				ID     string `json:"id"`
				Title  string `json:"title"`
				Status string `json:"status"`
			} `json:"topics"`
		} `json:"channel"`
	}
	if err := callRPC(*sock, protocol.MethodChannelsGet, map[string]any{"id": *chID}, &res); err != nil {
		fail("channel topics: %v", err)
	}
	if *asJSON {
		printJSON(res.Channel.Topics)
		return
	}
	if len(res.Channel.Topics) == 0 {
		fmt.Println("no topics")
		return
	}
	fmt.Printf("%-22s %-10s %s\n", "TOPIC ID", "STATUS", "TITLE")
	for _, top := range res.Channel.Topics {
		st := top.Status
		if st == "" {
			st = "open"
		}
		fmt.Printf("%-22s %-10s %s\n", top.ID, st, top.Title)
	}
}

func cmdChannelSend(args []string) {
	fs := flag.NewFlagSet("channel send", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	chID := fs.String("channel", "", "channel id")
	topicID := fs.String("topic", "", "topic id (default: channel default topic)")
	to := fs.String("to", "", "comma-separated member IDs to @mention")
	immediate := fs.Bool("immediate", false, "interrupt busy member instead of queueing")
	wait := fs.Bool("wait", false, "wait until triggered members finish their turns")
	timeout := fs.Duration("timeout", 5*time.Minute, "maximum wait duration when --wait is set")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)

	text := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *chID == "" || text == "" {
		fail("channel send: --channel and message text are required")
	}
	payload := buildChannelSendPayload(*chID, *topicID, text, parseCommaList(*to), *immediate)
	var res struct {
		Message struct {
			ID      int64  `json:"id"`
			TopicID string `json:"topic_id"`
		} `json:"message"`
	}
	if err := callRPC(*sock, protocol.MethodChannelsSend, payload, &res); err != nil {
		fail("channel send: %v", err)
	}
	resolvedTopic := res.Message.TopicID
	if resolvedTopic == "" {
		resolvedTopic = *topicID
	}

	if *wait && resolvedTopic != "" {
		if err := waitTopicIdle(*sock, *chID, resolvedTopic, res.Message.ID, *timeout); err != nil {
			fail("channel send --wait: %v", err)
		}
		var msgs struct {
			Messages []struct {
				ID         int64  `json:"id"`
				SenderName string `json:"sender_name"`
				SenderType string `json:"sender_type"`
				Status     string `json:"status"`
				Text       string `json:"text"`
				Error      string `json:"error,omitempty"`
			} `json:"messages"`
		}
		if err := callRPC(*sock, protocol.MethodChannelsMessagesList, map[string]any{"topic_id": resolvedTopic, "limit": 20}, &msgs); err == nil {
			if *asJSON {
				printJSON(map[string]any{"sent": res.Message, "messages": msgs.Messages})
				return
			}
			for _, m := range msgs.Messages {
				if m.ID > res.Message.ID {
					fmt.Printf("[%s #%d %s]\n%s\n", m.SenderName, m.ID, m.Status, m.Text)
					if m.Error != "" {
						fmt.Printf("error: %s\n", m.Error)
					}
				}
			}
			return
		}
	}

	if *asJSON {
		printJSON(res)
		return
	}
	fmt.Printf("sent message #%d to topic %s\n", res.Message.ID, resolvedTopic)
}

func buildChannelSendPayload(channelID, topicID, text string, members []string, immediate bool) map[string]any {
	p := map[string]any{
		"channel_id": channelID,
		"text":       text,
	}
	if topicID != "" {
		p["topic_id"] = topicID
	}
	if len(members) > 0 {
		p["members"] = members
	}
	if immediate {
		p["immediate"] = true
	}
	return p
}

type waitMsgSummary struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
}

func hasCompletedReply(msgs []waitMsgSummary, sentMsgID int64) (completed bool, active bool) {
	for _, m := range msgs {
		if m.ID <= sentMsgID {
			continue
		}
		if m.Status == "pending" || m.Status == "streaming" {
			active = true
			continue
		}
		completed = true
	}
	return completed, active
}

func waitTopicIdle(sock, channelID, topicID string, sentMsgID int64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	graceDeadline := time.Now().Add(3 * time.Second)
	sawRunning := false
	for time.Now().Before(deadline) {
		var snap struct {
			Channels map[string]struct {
				Topics map[string]struct {
					Running int `json:"running"`
				} `json:"topics"`
			} `json:"channels"`
		}
		if err := callRPC(sock, protocol.MethodChannelsRuntimeSnapshot, nil, &snap); err != nil {
			return err
		}
		running := 0
		if ch, ok := snap.Channels[channelID]; ok {
			if top, ok := ch.Topics[topicID]; ok {
				running = top.Running
			}
		}
		if running > 0 {
			sawRunning = true
			time.Sleep(300 * time.Millisecond)
			continue
		}
		if sawRunning {
			return nil
		}
		var msgs struct {
			Messages []waitMsgSummary `json:"messages"`
		}
		if err := callRPC(sock, protocol.MethodChannelsMessagesList, map[string]any{"topic_id": topicID, "limit": 10}, &msgs); err == nil {
			completed, active := hasCompletedReply(msgs.Messages, sentMsgID)
			if completed && !active {
				return nil
			}
			if !active && time.Now().After(graceDeadline) {
				return nil
			}
		} else if time.Now().After(graceDeadline) {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("timed out after %s waiting for topic %s", timeout, topicID)
}

func cmdChannelMessages(args []string) {
	fs := flag.NewFlagSet("channel messages", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	topicID := fs.String("topic", "", "topic id")
	limit := fs.Int("limit", 20, "number of recent messages")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)
	if *topicID == "" {
		fail("channel messages: --topic is required")
	}
	var res struct {
		Messages []struct {
			ID         int64  `json:"id"`
			SenderName string `json:"sender_name"`
			Status     string `json:"status"`
			Text       string `json:"text"`
		} `json:"messages"`
	}
	if err := callRPC(*sock, protocol.MethodChannelsMessagesList, map[string]any{"topic_id": *topicID, "limit": *limit}, &res); err != nil {
		fail("channel messages: %v", err)
	}
	if *asJSON {
		printJSON(res)
		return
	}
	for _, m := range res.Messages {
		fmt.Printf("#%d [%s] (%s): %s\n", m.ID, m.SenderName, m.Status, m.Text)
	}
}

func selectChannelStatusTarget(res map[string]any, channelID, topicID string) (any, bool) {
	if channelID == "" {
		return res, true
	}
	chs, ok := res["channels"].(map[string]any)
	if !ok {
		return nil, false
	}
	chObj, ok := chs[channelID].(map[string]any)
	if !ok {
		return nil, false
	}
	if topicID == "" {
		return chObj, true
	}
	topics, ok := chObj["topics"].(map[string]any)
	if !ok {
		return nil, false
	}
	topObj, ok := topics[topicID]
	return topObj, ok
}

func cmdChannelStatus(args []string) {
	fs := flag.NewFlagSet("channel status", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	chID := fs.String("channel", "", "channel id")
	topicID := fs.String("topic", "", "optional topic id")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)

	var res map[string]any
	if err := callRPC(*sock, protocol.MethodChannelsRuntimeSnapshot, nil, &res); err != nil {
		fail("channel status: %v", err)
	}
	target, found := selectChannelStatusTarget(res, *chID, *topicID)
	if *asJSON {
		if !found {
			printJSON(map[string]any{})
			return
		}
		printJSON(target)
		return
	}
	if !found {
		fmt.Println("no active channel turns")
		return
	}
	if *chID != "" && *topicID != "" {
		if m, ok := target.(map[string]any); ok {
			fmt.Printf("channel=%s topic=%s running=%v waiting=%v\n", *chID, *topicID, m["running"], m["waiting"])
			return
		}
	}
	chs, _ := res["channels"].(map[string]any)
	printed := 0
	for cid, rawCh := range chs {
		if *chID != "" && cid != *chID {
			continue
		}
		chMap, ok := rawCh.(map[string]any)
		if !ok {
			continue
		}
		topics, _ := chMap["topics"].(map[string]any)
		for tid, rawTop := range topics {
			topMap, ok := rawTop.(map[string]any)
			if !ok {
				continue
			}
			fmt.Printf("channel=%s topic=%s running=%v waiting=%v\n", cid, tid, topMap["running"], topMap["waiting"])
			printed++
		}
	}
	if printed == 0 {
		fmt.Println("no active channel turns")
	}
}

func cmdChannelCancel(args []string) {
	fs := flag.NewFlagSet("channel cancel", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	chID := fs.String("channel", "", "channel id")
	topicID := fs.String("topic", "", "topic id")
	memberID := fs.String("member", "", "optional member id")
	_ = fs.Parse(args)
	if *chID == "" || *topicID == "" {
		fail("channel cancel: --channel and --topic are required")
	}
	if *memberID != "" {
		if err := callRPC(*sock, protocol.MethodChannelsCancelMember, map[string]any{
			"channel_id": *chID, "topic_id": *topicID, "member_id": *memberID,
		}, nil); err != nil {
			fail("channel cancel: %v", err)
		}
		fmt.Printf("cancelled member %s in topic %s\n", *memberID, *topicID)
		return
	}
	if err := callRPC(*sock, protocol.MethodChannelsCancelTopic, map[string]any{
		"channel_id": *chID, "topic_id": *topicID,
	}, nil); err != nil {
		fail("channel cancel: %v", err)
	}
	fmt.Printf("cancelled topic %s\n", *topicID)
}

func cmdChannelSnapshots(args []string) {
	fs := flag.NewFlagSet("channel snapshots", flag.ExitOnError)
	sock := fs.String("socket", "", "socket path")
	topicID := fs.String("topic", "", "topic id")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)
	if *topicID == "" {
		fail("channel snapshots: --topic is required")
	}
	var res struct {
		Snapshots []struct {
			MessageID  int64  `json:"message_id"`
			MemberID   string `json:"member_id"`
			WorkDir    string `json:"work_dir"`
			BeforeTree string `json:"before_tree"`
			AfterTree  string `json:"after_tree"`
		} `json:"snapshots"`
	}
	if err := callRPC(*sock, protocol.MethodChannelsSnapshotList, map[string]any{"topic_id": *topicID}, &res); err != nil {
		fail("channel snapshots: %v", err)
	}
	if *asJSON {
		printJSON(res)
		return
	}
	if len(res.Snapshots) == 0 {
		fmt.Println("no snapshots")
		return
	}
	fmt.Printf("%-8s %-14s %-12s %-12s %s\n", "MSG ID", "MEMBER", "BEFORE", "AFTER", "WORKDIR")
	for _, s := range res.Snapshots {
		b := s.BeforeTree
		if len(b) > 10 {
			b = b[:10]
		}
		a := s.AfterTree
		if len(a) > 10 {
			a = a[:10]
		}
		fmt.Printf("%-8d %-14s %-12s %-12s %s\n", s.MessageID, s.MemberID, b, a, s.WorkDir)
	}
}
