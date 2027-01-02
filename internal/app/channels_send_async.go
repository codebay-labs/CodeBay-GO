package app

// Sending and live refresh never wait for a daemon round trip in a mounted
// window. Non-UI callers may complete synchronously.
func (a *App) channelAsyncIO() bool { return a.win != nil || a.currentModelContext() != nil }

type channelSendOperation struct {
	channelID, topicID, raw, text string
	images                        []agentAttachment
	quote                         channelQuote
	draftGeneration               uint64
	immediate, emptyTopic         bool
}
