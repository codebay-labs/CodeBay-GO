package app

import (
	"fmt"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

func latestMeasuredContext(messages []channels.Message, member string) *acp.TurnContext {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.SenderID != member || m.Status != channels.MessageDone {
			continue
		}
		if m.Context != nil && (m.Context.ProxyUsage == "measured" || (m.Context.ProxyUsage == "" && m.Context.ProxyInput > 0)) {
			return m.Context
		}
		break
	}
	return nil
}

// channelContextSource deliberately keeps the engine mode separate from
// whether the numbers came from the proxy or the native client.
func channelContextSource(usage acp.TurnContext) string {
	if usage.ProxyUsage == "measured" || (usage.ProxyUsage == "" && usage.ProxyInput > 0) {
		return t("实测 ", "Measured ")
	}
	return t("客户端 ", "Client ")
}

func channelContextHealthDetail(usage acp.TurnContext) (detail string, warning bool) {
	if usage.BuiltinHealth == "" {
		return "", false
	}
	detail = fmt.Sprintf(t("内置引擎：末次请求折叠 %d 项，本轮累计预计节省 %d tokens。引擎存储占用 %.1f MiB。", "Built-in engine: last request folded %d items. Estimated turn savings: %d tokens. Engine storage: %.1f MiB."), usage.FoldedItems, usage.SavedTokens, float64(usage.StorageBytes)/(1<<20))
	reason := ""
	switch usage.BuiltinReason {
	case "unknown_window":
		reason = t("尚未确认模型有效窗口。", "Effective model window has not been confirmed.")
	case "unsupported_request":
		reason = t("本次请求格式不支持改写。", "This request format does not support rewriting.")
	case "unparsable_request":
		reason = t("无法解析本次请求格式。", "The request format could not be parsed.")
	case "recovery_tools_unavailable":
		reason = t("恢复工具不可用，已暂停新增折叠。", "Recovery tools unavailable. New folds paused.")
	case "reserve_exceeds_window":
		reason = t("预留输出预算超过模型窗口。", "Reserved output budget exceeds the model window.")
	case "storage_unavailable":
		reason = t("存储不足或写入失败，下次请求会重试。", "Storage is full or unavailable. Retrying on the next request.")
	case "over_budget":
		reason = t("折叠后仍超过预估输入预算。", "Still above estimated input budget after folding.")
	case "plan_conflict":
		reason = t("折叠计划冲突，本次保留原始请求。", "Folding plan conflicted. Original request retained.")
	case "no_main_request":
		reason = t("本轮未观察到可识别的主模型请求。", "No identifiable main model request this turn.")
	}
	switch usage.BuiltinHealth {
	case "observe":
		if reason == "" {
			reason = t("原因未上报。", "Reason not reported.")
		}
		detail += "\n" + t("仅观察，未执行改写。", "Observing only. No request rewrite.") + reason
	case "budget", "storage", "tools":
		warning = true
		if reason == "" {
			switch usage.BuiltinHealth {
			case "budget":
				reason = t("折叠后仍超出预估输入预算。", "Still above estimated input budget.")
			case "storage":
				reason = t("存储不足或写入失败，下次请求会重试。", "Storage is full or unavailable. Retrying on the next request.")
			case "tools":
				reason = t("恢复工具不可用，已暂停新增折叠。", "Recovery tools unavailable. New folds paused.")
			}
		}
		detail += "\n" + reason
	case "missing":
		detail += "\n" + t("未收到本轮内置引擎状态。", "No built-in status for this turn.")
	default:
		if reason != "" {
			detail += "\n" + reason
		}
	}
	return detail, warning
}

func channelContextProxyDetail(usage acp.TurnContext) string {
	if usage.ProxyUsage == "measured" || (usage.ProxyUsage == "" && usage.ProxyInput > 0) {
		return fmt.Sprintf(t("代理实际输入 %d，输出 %d。客户端记录 %d tokens。", "Proxy input %d, output %d. Client history %d tokens."), usage.ProxyInput, usage.ProxyOutput, usage.Used)
	}
	if !usage.Managed && usage.ProxyUsage == "" {
		return t("客户端记录。", "Client record.")
	}
	detail := t("本轮缺少代理用量，仅显示客户端记录。", "No proxy sample for this turn. Showing client history.")
	switch usage.ProxyUsage {
	case "no_main_request":
		return detail + t("未观察到主模型请求。", " No main model request observed.")
	case "missing_sample":
		return detail + t("请求未返回可识别的用量。", " Request returned no recognizable usage.")
	case "store_unavailable":
		return detail + t("代理用量存储不可用。", " Proxy usage store unavailable.")
	default:
		return detail
	}
}
