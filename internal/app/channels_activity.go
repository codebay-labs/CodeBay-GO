package app

func (a *App) openTopicActivity(id string) {
	ch, top, ok := a.activeTopic()
	if !ok || top.ID != id || isDraftTopicID(id) {
		return
	}
	st := a.channels
	if st.threadTopicID != "" {
		a.closeThreadDrawer()
	}
	d := &st.dock
	if d.topicID != id {
		d.resetTopic(id, ch.ID)
	}
	d.workOpen = true
	a.dockCollapsed = false
	a.loadTopicWork(id)
	a.notifyChannelsUI()
}
