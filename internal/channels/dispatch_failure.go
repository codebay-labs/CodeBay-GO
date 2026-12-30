package channels

import (
	"context"
	"fmt"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// Return only a diagnostic category. Provider errors can contain credentials,
// local paths or untrusted instructions that must not enter another prompt.
func dispatchFailureReason(reason string) string {
	s := strings.ToLower(reason)
	switch {
	case strings.Contains(s, "cwd") && (strings.Contains(s, "does not exist") || strings.Contains(s, "no such file")):
		return "工作目录不存在"
	case quotaFailure(s):
		return "模型额度不足"
	case strings.Contains(s, "unauthorized") || strings.Contains(s, "api key") || strings.Contains(s, "401 "):
		return "模型服务认证失败"
	case strings.Contains(s, "timeout") || strings.Contains(s, "timed out") || strings.Contains(s, "deadline exceeded"):
		return "请求超时"
	case strings.Contains(s, "ssh") || strings.Contains(s, "publickey"):
		return "远程连接失败"
	case strings.Contains(s, "did not open a session"):
		return "会话启动失败"
	case strings.Contains(s, "exited") || strings.Contains(s, "进程退出"):
		return "成员进程退出"
	default:
		return "成员执行异常"
	}
}

// A failed turn is not published as a completed reply. Relay a safe task
// through the normal queue while preserving the error card for manual retry.
func (h *Hub) returnDispatchFailure(channelID, topicID string, failed WorkTurn, reason string, run *cronRun, authCaller *protocol.CallerContext) {
	if failed.Hop < 1 || failed.Trigger == 0 || h.IsTopicPaused(topicID) {
		return
	}
	ch, err := h.store.GetChannel(channelID)
	if err != nil || ch.IsDM() || topicResolved(ch, topicID) {
		return
	}
	w, err := h.store.Workspace(topicID)
	if err != nil {
		return
	}
	assignment := w.Turn(failed.Trigger)
	switch assignment.Action {
	case "member_assign", "member_ask", "verify_request":
	default:
		return
	}
	if assignment.Member == failed.Member || assignment.Root != failed.Root || w.assignmentOwner(assignment) != failed.Member {
		return
	}
	caller, ok := ch.MemberByID(assignment.Member)
	if !ok || !caller.Enabled {
		return
	}
	task := fmt.Sprintf("派单失败：#%d，执行人 %s，错误记录 #%d，原因：%s。请核查并向用户报告未完成项，不要自动重试。", assignment.ID, failed.Author, failed.ID, dispatchFailureReason(reason))
	relay := WorkTurn{Root: failed.Root, Hop: failed.Hop, ReadOnly: failed.ReadOnly}
	relay.addRequest(caller, task)
	if len(w.allowRequests(ch, &relay)) == 0 {
		return
	}
	msg := Message{ID: failed.ID, ChannelID: channelID, TopicID: topicID, SenderType: SenderMember, SenderID: failed.Member, Status: MessageError, Hop: failed.Hop, cronRun: run, failureTask: task}
	h.triggerMemberWith(withCaller(context.Background(), authCaller), channelID, topicID, caller.ID, failed.Hop+1, &msg, false)
}
