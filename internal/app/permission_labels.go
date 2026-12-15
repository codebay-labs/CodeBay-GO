package app

import (
	"fmt"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/acp"
)

// permissionOptionLabel returns the UI label for an ACP permission option.
// Agents send their prompt text in English; known labels are localized while
// unknown agent-specific wording is preserved.
func permissionOptionLabel(opt acp.PermissionOption) string {
	if label := localizePermissionOptionName(opt.Name); label != "" {
		return label
	}
	switch permissionLabelKey(opt.Kind) {
	case "allowonce":
		return t("允许一次", "Allow once")
	case "allowalways":
		return t("始终允许", "Always allow")
	case "rejectonce", "rejectalways", "reject", "deny":
		return t("拒绝", "Reject")
	}
	if isAllowPermissionKind(opt.Kind) {
		return t("允许", "Allow")
	}
	if isRejectPermissionKind(opt.Kind) {
		return t("拒绝", "Reject")
	}
	if id := strings.TrimSpace(opt.OptionID); id != "" {
		return acp.HumanValue(id)
	}
	return t("允许", "Allow")
}

func localizePermissionOptionName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	lower := strings.ToLower(name)
	const dontAskPrefix = "yes, and don't ask again for "
	if strings.HasPrefix(lower, dontAskPrefix) {
		subject := strings.TrimSpace(name[len(dontAskPrefix):])
		subject = strings.TrimSpace(strings.TrimSuffix(subject, " commands"))
		if subject == "" {
			return t("允许，且不再询问", name)
		}
		return t(fmt.Sprintf("允许，且不再询问 %s 命令", subject), name)
	}
	switch permissionLabelKey(name) {
	case "yesanddontaskagain":
		return t("允许，且不再询问", name)
	case "yes", "allow", "approve", "accept", "continue":
		return t("允许", name)
	case "allowonce", "allowthistime", "once":
		return t("允许一次", name)
	case "alwaysallow", "allowalways", "always", "yesalways", "yesalwaysallow", "allowforall":
		return t("始终允许", name)
	case "no", "reject", "deny", "decline", "rejectonce", "rejectalways":
		return t("拒绝", name)
	case "cancel":
		return t("取消", name)
	}
	if strings.HasPrefix(lower, "yes, allow all edits") {
		return t("本次会话内允许所有编辑", name)
	}
	if strings.HasPrefix(lower, "no,") || strings.HasPrefix(lower, "no ") {
		return t("拒绝", name)
	}
	return name
}

// permissionModeLabel localizes permission mode names (session modes or a
// "mode" config option) advertised by agents in English.
func permissionModeLabel(id, name string) string {
	if name = strings.TrimSpace(name); name != "" {
		if label, ok := localizePermissionModeName(name); ok {
			return label
		}
		return name
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if label, ok := localizePermissionModeName(id); ok {
		return label
	}
	return acp.HumanValue(id)
}

func localizePermissionModeName(name string) (string, bool) {
	switch permissionLabelKey(name) {
	case "manual", "manualapproval", "manualconfirm":
		return t("手动确认", name), true
	case "default":
		return t("默认", name), true
	case "ask", "askeachtime":
		return t("逐次确认", name), true
	case "acceptedits", "acceptedit", "accept":
		return t("接受编辑", name), true
	case "plan", "planmode":
		return t("计划模式", name), true
	case "auto", "automode", "autoapprove", "automatic":
		return t("自动模式", name), true
	case "bypasspermissions", "bypass", "bypassall", "bypasspermission":
		return t("绕过权限", name), true
	case "dontask", "neverask":
		return t("不再询问", name), true
	case "readonly", "readonlymode":
		return t("只读模式", name), true
	case "fullaccess", "fullaccessmode":
		return t("完全访问", name), true
	case "workspacewrite":
		return t("工作区可写", name), true
	case "dangerfullaccess":
		return t("完全访问（无沙箱）", name), true
	}
	return "", false
}

func permissionLabelKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.NewReplacer(" ", "", "-", "", "_", "", "/", "").Replace(s)
}

func isAllowPermissionKind(kind string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(kind)), "allow")
}

func isRejectPermissionKind(kind string) bool {
	kind = strings.ToLower(strings.TrimSpace(kind))
	return strings.HasPrefix(kind, "reject") || strings.HasPrefix(kind, "deny")
}
