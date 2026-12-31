package app

import (
	"context"
	"github.com/codebay-labs/codebay-go/internal/protocol"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/bilicontext"
	"github.com/codebay-labs/codebay-go/internal/channels"
)

type biliHistoryItem struct {
	turn    bilicontext.Turn
	reading bilicontext.Reading
}

func latestBiliContext(messages []channels.Message, member string) *acp.TurnContext {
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

// Enrich older rows without changing stored history or moving the token baseline.
func applyBiliReading(msg *channels.Message, item biliHistoryItem) bool {
	if msg.Context == nil || msg.Context.BuiltinHealth != "" || msg.Context.ProxyInput != 0 || item.reading.Input == 0 ||
		msg.CreatedAt.UnixMilli() != item.turn.Start || msg.DurationMs != item.turn.End-item.turn.Start {
		return false
	}
	usage := *msg.Context
	usage.Managed = true
	usage.ProxyInput, usage.ProxyOutput = item.reading.Input, item.reading.Output
	msg.Context = &usage
	return true
}

func (a *App) resolveBiliHistory(topic string, msgs []channels.Message) {
	st := a.channels
	if a.win == nil || st == nil || !a.channelStoreReady() {
		return
	}
	var ch channels.Channel
	for _, candidate := range st.list {
		if _, ok := candidate.TopicByID(topic); ok {
			ch = candidate
			break
		}
	}
	if ch.ID == "" {
		return
	}
	if st.biliHistory == nil {
		st.biliHistory = make(map[int64]biliHistoryItem)
	}
	sessions := map[string]string{}
	pending := map[int64]bilicontext.Turn{}
	var turns []bilicontext.Turn
	for i := range msgs {
		m := &msgs[i]
		if m.Context == nil || m.Context.BuiltinHealth != "" || m.Context.ProxyInput != 0 || m.DurationMs <= 0 || m.Status != channels.MessageDone {
			continue
		}
		member, ok := ch.MemberByID(m.SenderID)
		if !ok || member.Remote != "" || !member.BillionContext {
			continue
		}
		session, known := sessions[m.SenderID]
		if !known {
			session = st.memberSync[topic][m.SenderID].SessionID
			if session == "" {
				session, _, _ = a.channelGW().GetTopicMemberState(topic, m.SenderID)
			}
			sessions[m.SenderID] = session
		}
		if session == "" {
			continue
		}
		start := m.CreatedAt.UnixMilli()
		turn := bilicontext.Turn{Session: session, Start: start, End: start + m.DurationMs}
		if cached, ok := st.biliHistory[m.ID]; ok && cached.turn == turn {
			applyBiliReading(m, cached)
			continue
		}
		st.biliHistory[m.ID] = biliHistoryItem{turn: turn}
		pending[m.ID] = turn
		turns = append(turns, turn)
	}
	if len(turns) == 0 {
		return
	}

	go func() {
		var rows []bilicontext.Reading
		err := a.daemonCall(context.Background(), protocol.MethodBiliTurns, turns, &rows)
		samples := map[bilicontext.Turn]bilicontext.Reading{}
		if err == nil && len(rows) == len(turns) {
			for i, t := range turns {
				samples[t] = rows[i]
			}
		}
		a.post(func() {
			if a.channels != st {
				return
			}
			for id, turn := range pending {
				if st.biliHistory[id].turn == turn {
					st.biliHistory[id] = biliHistoryItem{turn: turn, reading: samples[turn]}
				}
			}
			changed := false
			apply := func(list []channels.Message) {
				for i := range list {
					item := st.biliHistory[list[i].ID]
					if turn, ok := pending[list[i].ID]; ok && item.turn == turn && applyBiliReading(&list[i], item) {
						changed = true
					}
				}
			}
			apply(st.messages[topic])
			if st.history.topic == topic {
				apply(st.history.page)
			}
			if changed && st.activeTopicID == topic {
				st.revision++
				a.syncChannelTimeline()
				a.notifyChannelsUI()
			}
		})
	}()
}
