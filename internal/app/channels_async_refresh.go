package app

import (
	"slices"
	"sort"
)

type channelRefreshPlan struct {
	meta, preview        bool
	topics, groups, work map[string]bool
}

func (p *channelRefreshPlan) merge(q channelRefreshPlan) {
	p.meta = p.meta || q.meta
	p.preview = p.preview || q.preview
	for id := range q.topics {
		if p.topics == nil {
			p.topics = map[string]bool{}
		}
		p.topics[id] = true
	}
	for id := range q.work {
		if p.work == nil {
			p.work = map[string]bool{}
		}
		p.work[id] = true
	}
	for id := range q.groups {
		if p.groups == nil {
			p.groups = map[string]bool{}
		}
		p.groups[id] = true
	}
}
func (p channelRefreshPlan) empty() bool {
	return !p.meta && !p.preview && len(p.topics) == 0 && len(p.groups) == 0
}

func (a *App) startChannelRefresh() {
	st := a.channels
	if st == nil || st.refreshIO.running || st.refreshIO.pending.empty() || !a.channelStoreReady() {
		return
	}
	io := &st.refreshIO
	plan := io.pending
	io.pending = channelRefreshPlan{}
	io.running = true
	epoch := io.epoch
	view := channelRefreshView{active: st.activeID, topic: st.activeTopicID, thread: st.threadTopicID, draft: st.draftTopicChannelID, remembered: st.activeTopicByChannel[st.activeID], workTopic: st.dock.topicID, oldActive: slices.Clone(st.messages[st.activeTopicID]), oldThread: slices.Clone(st.messages[st.threadTopicID])}
	// Bound each batch. Active topic and thread are prioritized; remaining
	// topics join the next single-flight batch instead of spawning workers.
	if len(plan.topics) > 8 {
		ids := make([]string, 0, len(plan.topics))
		for id := range plan.topics {
			if id != view.topic && id != view.thread {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		for len(plan.topics) > 8 {
			id := ids[len(ids)-1]
			ids = ids[:len(ids)-1]
			delete(plan.topics, id)
			io.pending.merge(channelRefreshPlan{topics: map[string]bool{id: true}, work: map[string]bool{id: plan.work[id]}})
			delete(plan.work, id)
		}
	}
	gw := a.channelGW()
	go func() {
		result := fetchChannelRefresh(gw, plan, view)
		a.post(func() {
			if a.channels != st {
				return
			}
			io.running = false
			if a.agentRPC != gw.transport || io.epoch != epoch {
				io.pending.merge(plan)
			} else {
				a.applyChannelRefresh(st, plan, result)
			}
			a.startChannelRefresh()
		})
	}()
}

func (r channelRefreshResult) viewActiveMatches(st *channelsState) bool {
	return st.activeID == r.view.active && st.activeTopicID == r.view.topic && st.threadTopicID == r.view.thread && st.draftTopicChannelID == r.view.draft
}
