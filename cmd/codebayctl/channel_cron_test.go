package main

import (
	"reflect"
	"testing"
)

func TestParseCommaList(t *testing.T) {
	if got := parseCommaList(""); got != nil {
		t.Fatalf("expected nil, got %v", got)
	}
	want := []string{"m1", "m2", "m3"}
	if got := parseCommaList(" m1, m2 , ,m3 "); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestBuildChannelSendPayload(t *testing.T) {
	p := buildChannelSendPayload("ch1", "top1", "hello", []string{"m1"}, true)
	if p["channel_id"] != "ch1" || p["topic_id"] != "top1" || p["text"] != "hello" || p["immediate"] != true {
		t.Fatalf("unexpected payload: %#v", p)
	}
	if !reflect.DeepEqual(p["members"], []string{"m1"}) {
		t.Fatalf("unexpected members: %#v", p["members"])
	}
}

func TestBuildCronAddPayload(t *testing.T) {
	p := buildCronAddPayload("晨报", "0 9 * * *", "ch1", "", "isolated", "Asia/Shanghai", "总结昨日变更", []string{"m1"}, true)
	job, ok := p["job"].(map[string]any)
	if !ok {
		t.Fatalf("expected nested job map, got %#v", p)
	}
	if job["name"] != "晨报" || job["schedule"] != "0 9 * * *" || job["mode"] != "isolated" || job["timezone"] != "Asia/Shanghai" {
		t.Fatalf("unexpected job payload: %#v", job)
	}
}

func TestSelectChannelStatusTarget(t *testing.T) {
	snap := map[string]any{
		"channels": map[string]any{
			"ch1": map[string]any{
				"topics": map[string]any{
					"top1": map[string]any{"running": 2, "waiting": 1},
				},
			},
		},
	}
	if _, ok := selectChannelStatusTarget(snap, "ch1", "top1"); !ok {
		t.Fatal("expected ch1/top1 to be found")
	}
	if _, ok := selectChannelStatusTarget(snap, "ch1", "missing"); ok {
		t.Fatal("expected missing topic to return false")
	}
	if _, ok := selectChannelStatusTarget(snap, "missing", ""); ok {
		t.Fatal("expected missing channel to return false")
	}
}

func TestHasCompletedReply(t *testing.T) {
	if completed, active := hasCompletedReply([]waitMsgSummary{{ID: 10, Status: "done"}}, 10); completed || active {
		t.Fatalf("expected sent message itself to be ignored, got completed=%v active=%v", completed, active)
	}
	if completed, active := hasCompletedReply([]waitMsgSummary{{ID: 11, Status: "streaming"}}, 10); completed || !active {
		t.Fatalf("expected streaming reply to be active, got completed=%v active=%v", completed, active)
	}
	if completed, active := hasCompletedReply([]waitMsgSummary{{ID: 11, Status: "done"}}, 10); !completed || active {
		t.Fatalf("expected done reply to be completed, got completed=%v active=%v", completed, active)
	}
	if completed, active := hasCompletedReply([]waitMsgSummary{{ID: 11, Status: "done"}, {ID: 12, Status: "pending"}}, 10); !completed || !active {
		t.Fatalf("expected mixed done+pending replies, got completed=%v active=%v", completed, active)
	}
}
