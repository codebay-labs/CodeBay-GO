package app

import (
	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

func latestMeasuredContext(messages []channels.Message, member string) *acp.TurnContext {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m.SenderID != member || m.Status != channels.MessageDone {
			continue
		}
		if m.Context != nil && m.Context.ProxyInput > 0 {
			return m.Context
		}
		break
	}
	return nil
}
