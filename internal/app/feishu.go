package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

type feishuOptions struct {
	Enabled       bool `json:"Enabled"`
	Auto          bool `json:"Auto"`
	Approve       bool `json:"Approve"`
	Ask           bool `json:"Ask"`
	Reply         bool `json:"Reply"`
	Files         bool `json:"Files"`
	All           bool `json:"All"`
	Notify        bool `json:"Notify"`
	Control       bool `json:"Control"`
	Free          bool `json:"Free"`
	SideQuestions bool `json:"SideQuestions"`
}

type feishuBinding struct {
	Private bool `json:"Private"`
	feishuOptions
	Chat    string `json:"Chat"`
	Tenant  string `json:"Tenant"`
	Owner   string `json:"Owner"`
	Admins  string `json:"Admins"`
	Editors string `json:"Editors"`
	Since   int64  `json:"Since"`
}

type feishuLink struct {
	Root     string         `json:"root"`
	Paused   bool           `json:"paused"`
	Detached bool           `json:"detached"`
	Override *feishuOptions `json:"override"`
}

type feishuTopicInfo struct {
	ID    string      `json:"id"`
	Title string      `json:"title"`
	Link  *feishuLink `json:"link"`
}

type feishuChannelInfo struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Project string            `json:"project"`
	Topics  []feishuTopicInfo `json:"topics"`
}

type feishuPairing struct {
	Private bool      `json:"Private"`
	Issue   string    `json:"Issue"`
	Channel string    `json:"Channel"`
	Code    string    `json:"Code"`
	Chat    string    `json:"Chat"`
	Tenant  string    `json:"Tenant"`
	Owner   string    `json:"Owner"`
	Until   time.Time `json:"Until"`
}

type feishuViewState struct {
	PersonalOwner string
	AccessRequest feishuPairing
	App           string                   `json:"app"`
	Enabled       bool                     `json:"enabled"`
	Connection    string                   `json:"connection"`
	ErrorText     string                   `json:"errorText"`
	Bindings      map[string]feishuBinding `json:"bindings"`
	Channels      []feishuChannelInfo      `json:"channels"`
	Pair          feishuPairing            `json:"pair"`
}

type feishuChannelDraft struct {
	sig     string
	options feishuOptions
	admins  string
	editors string
}

type feishuTopicDraft struct {
	sig      string
	override bool
	options  feishuOptions
}

type feishuUIState struct {
	rpcFn func(op string, payload map[string]any, out any) error

	sig         *ui.Signal[uint64]
	rev         uint64
	loaded      bool
	loading     bool
	viewVersion uint64
	busy        bool
	view        feishuViewState
	lastError   string
	notice      string

	botDraftInit bool
	draftApp     string
	draftSecret  string
	draftEnabled bool
	guideOpen    bool

	qrActive bool
	qrImage  ui.ImageSource
	qrHint   string

	channelDrafts map[string]*feishuChannelDraft
	confirmUnbind string

	topicModalOpen    bool
	topicModalChannel string
	topicModalTopic   string
	topicDrafts       map[string]*feishuTopicDraft
	confirmDetach     string
	confirmRebind     string

	timerMu   sync.Mutex
	qrTimer   *time.Timer
	pairTimer *time.Timer
}

func (a *App) feishuState() *feishuUIState {
	if a.feishu == nil {
		a.feishu = &feishuUIState{
			channelDrafts: map[string]*feishuChannelDraft{},
			topicDrafts:   map[string]*feishuTopicDraft{},
		}
	}
	if a.feishu.channelDrafts == nil {
		a.feishu.channelDrafts = map[string]*feishuChannelDraft{}
	}
	if a.feishu.topicDrafts == nil {
		a.feishu.topicDrafts = map[string]*feishuTopicDraft{}
	}
	return a.feishu
}

func (a *App) notifyFeishuUI() {
	f := a.feishuState()
	f.rev++
	if f.sig != nil {
		f.sig.Set(f.rev)
	}
	a.refreshSettings()
	a.notifyChannelsUI()
}

func (a *App) stopFeishuTimers() {
	if a.feishu == nil {
		return
	}
	f := a.feishu
	f.timerMu.Lock()
	if f.qrTimer != nil {
		f.qrTimer.Stop()
		f.qrTimer = nil
	}
	if f.pairTimer != nil {
		f.pairTimer.Stop()
		f.pairTimer = nil
	}
	f.timerMu.Unlock()
}

func (a *App) stopFeishuQRTimer() {
	f := a.feishuState()
	f.timerMu.Lock()
	if f.qrTimer != nil {
		f.qrTimer.Stop()
		f.qrTimer = nil
	}
	f.timerMu.Unlock()
}

func (a *App) stopFeishuPairTimer() {
	f := a.feishuState()
	f.timerMu.Lock()
	if f.pairTimer != nil {
		f.pairTimer.Stop()
		f.pairTimer = nil
	}
	f.timerMu.Unlock()
}

func (a *App) scheduleFeishuQRPoll() {
	f := a.feishuState()
	f.timerMu.Lock()
	if f.qrTimer != nil {
		f.qrTimer.Stop()
	}
	f.qrTimer = time.AfterFunc(3500*time.Millisecond, func() {
		a.post(func() {
			if a.feishu == nil || !a.feishu.qrActive {
				return
			}
			a.feishuPollQR()
		})
	})
	f.timerMu.Unlock()
}

func (a *App) scheduleFeishuPairPoll() {
	f := a.feishuState()
	f.timerMu.Lock()
	if f.pairTimer != nil {
		f.pairTimer.Stop()
	}
	f.pairTimer = time.AfterFunc(1500*time.Millisecond, func() {
		a.post(func() {
			if a.feishu == nil || a.feishu.view.Pair.Code == "" {
				return
			}
			a.feishuRefresh()
		})
	})
	f.timerMu.Unlock()
}

func (a *App) feishuInvoke(op string, payload map[string]any, out any) error {
	f := a.feishuState()
	req := make(map[string]any, len(payload)+1)
	for k, v := range payload {
		req[k] = v
	}
	req["op"] = op
	if f.rpcFn != nil {
		return f.rpcFn(op, req, out)
	}
	if a.agentRPC == nil {
		return fmt.Errorf("%s", t("本地后台服务未连接", "Local daemon unavailable"))
	}
	err := a.agentRPC.callRPC(protocol.MethodFeishuRPCV4, req, out)
	if rpcErr, ok := err.(*protocol.Error); ok && rpcErr.Code == protocol.CodeMethodNotFound {
		return fmt.Errorf("%s", t("后台仍为旧版，飞书话题群修复尚未生效。请保存工作，关闭本地终端和 Agent 会话后，完全退出并重新打开新版 CodeBay。", "The Feishu topic group fix requires the updated daemon. Save your work, close local terminal and agent sessions, quit and reopen the updated CodeBay."))
	}
	return err
}

func (a *App) feishuEnsureLoaded() {
	f := a.feishuState()
	if f.loaded || f.loading {
		return
	}
	a.feishuRefresh()
}

func (a *App) feishuRefresh() {
	f := a.feishuState()
	if f.loading {
		return
	}
	f.loading = true
	version := f.viewVersion
	go func() {
		var view feishuViewState
		err := a.feishuInvoke("view", nil, &view)
		a.post(func() {
			if version != f.viewVersion {
				return
			}
			f.loading = false
			if err != nil {
				f.lastError = err.Error()
			} else {
				a.applyFeishuView(view)
			}
			a.notifyFeishuUI()
		})
	}()
}
func (a *App) applyFeishuView(view feishuViewState) {
	f := a.feishuState()
	prevCode := f.view.Pair.Code
	f.loaded = true
	f.view = view
	if !f.botDraftInit {
		f.draftApp = view.App
		f.draftEnabled = view.Enabled || view.App == ""
		f.botDraftInit = true
	}
	if view.Pair.Code != "" {
		a.scheduleFeishuPairPoll()
	} else {
		a.stopFeishuPairTimer()
		if prevCode != "" && view.Pair.Channel == "" {
			f.notice = t("绑定码已过期，请重新生成", "Pairing code expired. Generate a new one.")
		}
	}
}

func (a *App) feishuCall(op string, payload map[string]any, okNotice string, onOK func(json.RawMessage)) {
	f := a.feishuState()
	if f.busy {
		return
	}
	f.busy = true
	f.lastError = ""
	f.notice = ""
	a.notifyFeishuUI()
	go func() {
		var raw json.RawMessage
		err := a.feishuInvoke(op, payload, &raw)
		var view feishuViewState
		var viewErr error
		if err == nil {
			viewErr = a.feishuInvoke("view", nil, &view)
		}
		a.post(func() {
			f.busy = false
			if err != nil {
				f.lastError = err.Error()
				a.notifyFeishuUI()
				return
			}
			// Publish the refreshed settings and completion notice in one frame.
			f.viewVersion++
			f.loading = false
			if viewErr == nil {
				a.applyFeishuView(view)
			} else {
				f.lastError = viewErr.Error()
			}
			if okNotice != "" {
				f.notice = okNotice
			}
			if onOK != nil {
				onOK(raw)
			}
			a.notifyFeishuUI()
		})
	}()
}

func (a *App) feishuBeginQR() {
	f := a.feishuState()
	if f.busy {
		return
	}
	a.stopFeishuQRTimer()
	f.busy = true
	f.lastError = ""
	f.notice = ""
	a.notifyFeishuUI()
	go func() {
		var out struct {
			PNG string `json:"png"`
		}
		err := a.feishuInvoke("begin", nil, &out)
		a.post(func() {
			f.busy = false
			if err != nil {
				f.lastError = err.Error()
				a.notifyFeishuUI()
				return
			}
			raw, decErr := base64.StdEncoding.DecodeString(out.PNG)
			if decErr != nil {
				f.lastError = decErr.Error()
				a.notifyFeishuUI()
				return
			}
			src, imgErr := ui.DecodeImage(raw)
			if imgErr != nil {
				f.lastError = imgErr.Error()
				a.notifyFeishuUI()
				return
			}
			f.qrActive = true
			f.qrImage = src
			f.qrHint = t("使用飞书扫描上方二维码创建机器人，完成后自动填入凭据。", "Scan with Feishu to create a bot; credentials fill in automatically.")
			a.scheduleFeishuQRPoll()
			a.notifyFeishuUI()
		})
	}()
}

func (a *App) feishuCancelQR() {
	f := a.feishuState()
	a.stopFeishuQRTimer()
	f.qrActive = false
	f.qrImage = nil
	f.qrHint = ""
	a.notifyFeishuUI()
}

func (a *App) feishuPollQR() {
	f := a.feishuState()
	go func() {
		var out struct {
			Pending bool   `json:"pending"`
			App     string `json:"app"`
		}
		err := a.feishuInvoke("poll", nil, &out)
		a.post(func() {
			if !f.qrActive {
				return
			}
			if err != nil {
				a.stopFeishuQRTimer()
				f.qrActive = false
				f.qrImage = nil
				f.lastError = err.Error()
				a.notifyFeishuUI()
				return
			}
			if out.App != "" {
				a.stopFeishuQRTimer()
				f.qrActive = false
				f.qrImage = nil
				f.draftApp = out.App
				f.draftSecret = ""
				f.draftEnabled = true
				f.botDraftInit = true
				f.notice = t("扫码成功，请点击「保存连接」启用机器人。", "QR registration complete. Click Save to connect.")
				a.notifyFeishuUI()
				return
			}
			a.scheduleFeishuQRPoll()
		})
	}()
}

func (a *App) openFeishuSettings() {
	a.openSettings()
	a.navigateSettingsPage(settingsPageIndex("im"))
	a.feishuRefresh()
}

func (a *App) openFeishuTopicModal(channelID, topicID string) {
	f := a.feishuState()
	f.topicModalOpen = true
	f.topicModalChannel = channelID
	f.topicModalTopic = topicID
	f.confirmDetach = ""
	f.confirmRebind = ""
	f.lastError = ""
	f.notice = ""
	delete(f.topicDrafts, topicID)
	a.notifyFeishuUI()
	a.feishuRefresh()
}

func (a *App) closeFeishuTopicModal() {
	f := a.feishuState()
	f.topicModalOpen = false
	f.confirmDetach = ""
	f.confirmRebind = ""
	a.notifyFeishuUI()
}

func (a *App) feishuBinding(channelID string) (feishuBinding, bool) {
	f := a.feishuState()
	b, ok := f.view.Bindings[channelID]
	return b, ok
}

func (a *App) feishuTopicInfo(channelID, topicID string) (feishuChannelInfo, feishuTopicInfo, bool) {
	f := a.feishuState()
	for _, ch := range f.view.Channels {
		if ch.ID != channelID {
			continue
		}
		for _, top := range ch.Topics {
			if top.ID == topicID {
				return ch, top, true
			}
		}
	}
	return feishuChannelInfo{}, feishuTopicInfo{}, false
}

func (a *App) feishuChannelDraftFor(cid string, b feishuBinding) *feishuChannelDraft {
	f := a.feishuState()
	sig := fmt.Sprintf("%s|%s|%s|%s|%v", b.Chat, b.Owner, b.Admins, b.Editors, b.feishuOptions)
	d := f.channelDrafts[cid]
	if d == nil || d.sig != sig {
		d = &feishuChannelDraft{
			sig:     sig,
			options: b.feishuOptions,
			admins:  b.Admins,
			editors: b.Editors,
		}
		f.channelDrafts[cid] = d
	}
	return d
}

func (a *App) feishuTopicDraftFor(tid string, b feishuBinding, l *feishuLink) *feishuTopicDraft {
	f := a.feishuState()
	override := l != nil && l.Override != nil
	opts := b.feishuOptions
	if override {
		opts = *l.Override
	}
	sig := fmt.Sprintf("%t|%v|%v", override, b.feishuOptions, opts)
	d := f.topicDrafts[tid]
	if d == nil || d.sig != sig {
		d = &feishuTopicDraft{
			sig:      sig,
			override: override,
			options:  opts,
		}
		f.topicDrafts[tid] = d
	}
	return d
}

func (a *App) feishuChannelSummary(channelID string) string {
	f := a.feishuState()
	if !f.loaded {
		return ""
	}
	b, ok := f.view.Bindings[channelID]
	if !ok {
		return t("未绑定", "Unlinked")
	}
	if !b.Enabled {
		return t("已暂停", "Paused")
	}
	if b.Private {
		return t("私聊已绑定", "Direct")
	}
	return t("群聊已绑定", "Group")
}

func (a *App) feishuConnStatus() (label, tone string) {
	f := a.feishuState()
	raw := strings.TrimSpace(f.view.Connection)
	switch {
	case raw == "online":
		return t("已连接", "Online"), "green"
	case raw == "connecting":
		return t("连接中", "Connecting"), "accent"
	case strings.HasPrefix(raw, "offline:"):
		return raw, "red"
	case raw == "offline" || raw == "":
		return t("未连接", "Offline"), ""
	default:
		return raw, "amber"
	}
}

func (a *App) feishuBoundChatURL(chatID string) string {
	return "https://applink.feishu.cn/client/chat/open?openChatId=" + url.QueryEscape(strings.TrimSpace(chatID))
}
