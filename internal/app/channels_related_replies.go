package app

import (
	"strings"
)

// A direct trigger is a relationship in the original topic, not an isolated
// topic thread. Only retain bounded display snippets and real message IDs.
type channelRelatedReply struct {
	id, parent      int64
	author, preview string
}

func channelRelatedReplyAction(action string) bool {
	return action == "" || action == "channel_reply"
}

func channelRelatedPreview(raw string) string {
	if len(raw) > 4096 {
		raw = strings.ToValidUTF8(raw[:4096], "")
	}
	preview := strings.Join(strings.Fields(stripChannelTopicTags(raw)), " ")
	if runes := []rune(preview); len(runes) > 110 {
		preview = string(runes[:110]) + "…"
	}
	if preview == "" {
		return t("消息内容", "Message content")
	}
	return preview
}
