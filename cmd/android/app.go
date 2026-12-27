package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/codebay-labs/codebay-go/internal/mobilechat"
)

// chatAPI is the narrow set of bridge calls the UI needs. *mobilechat.Client
// implements it; tests inject an in-memory fake.
type chatAPI interface {
	Groups(ctx context.Context) ([]mobilechat.Group, error)
	Topics(ctx context.Context, groupID string) ([]mobilechat.Topic, error)
	CreateTopic(ctx context.Context, groupID, title string) (mobilechat.Topic, error)
	Messages(ctx context.Context, groupID, topicID string, before int64) (mobilechat.MessagesResponse, error)
	SendMessage(ctx context.Context, groupID, topicID, text string) error
}

// Options configures NewApp. Zero values use the production defaults.
type Options struct {
	// NewAPI builds the bridge client from a validated endpoint and token.
	NewAPI func(ep mobilechat.Endpoint, token string) (chatAPI, error)
	// Poll tunes the foreground refresh loop (tests use short intervals).
	Poll mobilechat.PollOptions
}

// Connection states shown by the chat banner.
const (
	stateIdle         = ""
	stateConnecting   = "connecting"
	stateOnline       = "online"
	stateOffline      = "offline"
	stateUnauthorized = "unauthorized"
	statePaused       = "paused"
)

// chatVM is the per-topic UI view model wrapping the pure state machine.
type chatVM struct {
	chat    *mobilechat.Chat
	scroll  *ui.ScrollState
	draft   *ui.Signal[string]
	msgs    *ui.Signal[[]mobilechat.Message]
	loaded  *ui.Signal[bool]
	hasMore *ui.Signal[bool]
	older   *ui.Signal[bool]
	olderE  *ui.Signal[string]
	sending *ui.Signal[bool]
	sendE   *ui.Signal[string]
}

// pollSession is one foreground polling loop for one conversation.
type pollSession struct {
	vm     *chatVM
	seq    int
	cancel context.CancelFunc
	// boundary is the newest message ID applied to the chat. The poll
	// goroutine reads it to know how far back a gap has to be backfilled.
	boundary atomic.Int64
}

// app is the single UI-thread owner of all client state.
type app struct {
	opts Options

	ctx    context.Context
	cancel context.CancelFunc
	bg     sync.WaitGroup
	ui     *ui.Context

	router *ui.Router

	// Connect form.
	endpoint   *ui.Signal[string]
	token      *ui.Signal[string]
	connecting *ui.Signal[bool]
	connectErr *ui.Signal[string]

	// Session state, mutated on the UI thread only.
	api       chatAPI
	gen       int
	connected *ui.Signal[bool]
	manager   *mobilechat.Manager

	groups        *ui.Signal[[]mobilechat.Group]
	groupsLoading *ui.Signal[bool]
	groupsErr     *ui.Signal[string]

	topicsGroup   string
	topicsSeq     int
	topics        *ui.Signal[[]mobilechat.Topic]
	topicsLoading *ui.Signal[bool]
	topicsErr     *ui.Signal[string]

	newTopicTitle    *ui.Signal[string]
	newTopicCreating *ui.Signal[bool]
	newTopicErr      *ui.Signal[string]

	chats   map[mobilechat.ChatKey]*chatVM
	scrolls map[string]*ui.ScrollState

	poll       *pollSession
	pollSeq    int
	activeChat *chatVM
	foreground bool
	connState  *ui.Signal[string]
	connErr    *ui.Signal[string]

	// zh mirrors the current UI locale for error strings built off the
	// render path; only the UI thread reads and writes it.
	zh bool
}

// NewApp builds an app with in-memory state only. No credentials are
// persisted anywhere.
func NewApp(opts Options) *app {
	if opts.NewAPI == nil {
		opts.NewAPI = func(ep mobilechat.Endpoint, token string) (chatAPI, error) {
			return mobilechat.NewClient(ep, token)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	router := ui.NewRouter("/")
	router.SystemStack = true
	sigGroups := func(v []mobilechat.Group) *ui.Signal[[]mobilechat.Group] {
		return ui.NewSignalFunc(v, groupSliceEqual)
	}
	sigTopics := func(v []mobilechat.Topic) *ui.Signal[[]mobilechat.Topic] {
		return ui.NewSignalFunc(v, topicSliceEqual)
	}
	return &app{
		opts:             opts,
		ctx:              ctx,
		cancel:           cancel,
		router:           router,
		endpoint:         ui.NewSignal(""),
		token:            ui.NewSignal(""),
		connecting:       ui.NewSignal(false),
		connectErr:       ui.NewSignal(""),
		connected:        ui.NewSignal(false),
		manager:          mobilechat.NewManager(),
		groups:           sigGroups(nil),
		groupsLoading:    ui.NewSignal(false),
		groupsErr:        ui.NewSignal(""),
		topics:           sigTopics(nil),
		topicsLoading:    ui.NewSignal(false),
		topicsErr:        ui.NewSignal(""),
		newTopicTitle:    ui.NewSignal(""),
		newTopicCreating: ui.NewSignal(false),
		newTopicErr:      ui.NewSignal(""),
		chats:            map[mobilechat.ChatKey]*chatVM{},
		scrolls:          map[string]*ui.ScrollState{},
		foreground:       true,
		connState:        ui.NewSignal(stateIdle),
		connErr:          ui.NewSignal(""),
	}
}

// Close cancels in-flight work and waits for background goroutines. Tests
// call it so no goroutine outlives the UI.
func (a *app) Close() {
	if a.cancel != nil {
		a.cancel()
	}
	a.bg.Wait()
}

// PostSuspend is the Power.OnSuspend entry: background pauses polling.
func (a *app) PostSuspend() { a.post(func() { a.suspend() }) }

// PostResume is the Power.OnResume entry: foreground restarts polling with
// an immediate catch-up fetch.
func (a *app) PostResume() { a.post(func() { a.resume() }) }

// post runs fn on the UI thread, directly when called from it already.
func (a *app) post(fn func()) {
	if a.ui != nil {
		a.ui.Post(fn)
		return
	}
	fn()
}

func (a *app) pollOptions() mobilechat.PollOptions {
	o := a.opts.Poll
	if o.Interval <= 0 {
		o.Interval = mobilechat.DefaultPollInterval
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = mobilechat.DefaultMaxBackoff
	}
	return o
}

func (a *app) scroll(key string) *ui.ScrollState {
	st, ok := a.scrolls[key]
	if !ok {
		st = ui.NewScrollState()
		a.scrolls[key] = st
	}
	return st
}

func (a *app) chatFor(groupID, topicID string) *chatVM {
	key := mobilechat.ChatKey{GroupID: groupID, TopicID: topicID}
	if vm, ok := a.chats[key]; ok {
		return vm
	}
	chat := a.manager.Chat(groupID, topicID)
	vm := &chatVM{
		chat:    chat,
		scroll:  ui.NewScrollState(),
		draft:   ui.NewSignal(chat.Draft),
		msgs:    ui.NewSignalFunc([]mobilechat.Message(nil), mobilechat.EqualMessages),
		loaded:  ui.NewSignal(false),
		hasMore: ui.NewSignal(false),
		older:   ui.NewSignal(false),
		olderE:  ui.NewSignal(""),
		sending: ui.NewSignal(false),
		sendE:   ui.NewSignal(""),
	}
	a.chats[key] = vm
	return vm
}

// syncVM copies the pure Chat state into the signals the view binds to.
func (a *app) syncVM(vm *chatVM) {
	vm.msgs.Set(vm.chat.MessagesCopy())
	vm.loaded.Set(vm.chat.Loaded)
	vm.hasMore.Set(vm.chat.HasMore)
	vm.older.Set(vm.chat.LoadingOlder)
	vm.olderE.Set(a.describeErr(vm.chat.OlderErr))
	vm.sending.Set(vm.chat.Sending)
	vm.sendE.Set(a.describeErr(vm.chat.SendErr))
	if vm.draft.Peek() != vm.chat.Draft {
		vm.draft.Set(vm.chat.Draft)
	}
}

// --- connect / disconnect -------------------------------------------------

func (a *app) connect() {
	if a.connecting.Peek() {
		return
	}
	ep, err := mobilechat.ParseEndpoint(a.endpoint.Peek())
	if err != nil {
		a.connectErr.Set(t(a.zh,
			"地址必须是 Tailscale IPv4 加端口，例如 100.x.x.x:8787",
			"Address must be a Tailscale IPv4 with a port, e.g. 100.x.x.x:8787"))
		return
	}
	token := a.token.Peek()
	if err := mobilechat.ValidateToken(token); err != nil {
		a.connectErr.Set(t(a.zh,
			"令牌格式无效（需要 32–512 位可打印字符）",
			"Invalid token format (32–512 printable characters required)"))
		return
	}
	a.connectErr.Set("")
	a.connecting.Set(true)
	a.bg.Add(1)
	gen := a.gen
	ctor := a.opts.NewAPI
	go func() {
		defer a.bg.Done()
		api, err := ctor(ep, token)
		var groups []mobilechat.Group
		if err == nil {
			rctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
			groups, err = api.Groups(rctx)
			cancel()
		}
		a.post(func() {
			a.connecting.Set(false)
			if gen != a.gen {
				return
			}
			if err != nil {
				a.connectErr.Set(a.describeErrFor(err, token))
				return
			}
			a.api = api
			a.gen++
			a.manager = mobilechat.NewManager()
			a.chats = map[mobilechat.ChatKey]*chatVM{}
			a.scrolls = map[string]*ui.ScrollState{}
			a.manager.SetGroups(groups)
			a.groups.Set(a.manager.Groups())
			a.groupsErr.Set("")
			a.groupsLoading.Set(false)
			a.topics.Set(nil)
			a.topicsErr.Set("")
			a.topicsLoading.Set(false)
			a.topicsGroup = ""
			a.connected.Set(true)
			a.connErr.Set("")
			a.connState.Set(stateIdle)
			a.router.Reset("/groups")
		})
	}()
}

func (a *app) disconnect() {
	a.stopPoll()
	a.activeChat = nil
	a.gen++
	a.api = nil
	a.connected.Set(false)
	// Drop all session data, including the in-memory token.
	a.manager = mobilechat.NewManager()
	a.chats = map[mobilechat.ChatKey]*chatVM{}
	a.scrolls = map[string]*ui.ScrollState{}
	a.groups.Set(nil)
	a.groupsErr.Set("")
	a.groupsLoading.Set(false)
	a.topics.Set(nil)
	a.topicsErr.Set("")
	a.topicsLoading.Set(false)
	a.topicsGroup = ""
	a.token.Set("")
	a.connectErr.Set("")
	a.connErr.Set("")
	a.connState.Set(stateIdle)
	a.router.Reset("/")
}

// --- groups ---------------------------------------------------------------

func (a *app) loadGroups() {
	api := a.api
	if api == nil || a.groupsLoading.Peek() {
		return
	}
	gen := a.gen
	a.groupsLoading.Set(true)
	a.groupsErr.Set("")
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		rctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		groups, err := api.Groups(rctx)
		cancel()
		a.post(func() {
			if gen != a.gen {
				return
			}
			a.groupsLoading.Set(false)
			if err != nil {
				if isUnauthorized(err) {
					a.handleUnauthorized()
				}
				a.groupsErr.Set(a.describeErr(err))
				return
			}
			a.manager.SetGroups(groups)
			a.groups.Set(a.manager.Groups())
		})
	}()
}

// --- topics ---------------------------------------------------------------

func (a *app) openGroup(groupID string) {
	a.topicsGroup = groupID
	a.topicsSeq++
	a.topics.Set(a.manager.Topics(groupID))
	a.topicsErr.Set("")
	a.loadTopics(groupID)
	a.router.Push("/g/" + url.PathEscape(groupID) + "/topics")
}

func (a *app) loadTopics(groupID string) {
	api := a.api
	if api == nil {
		return
	}
	gen := a.gen
	a.topicsSeq++
	seq := a.topicsSeq
	a.topicsLoading.Set(true)
	a.topicsErr.Set("")
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		rctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		topics, err := api.Topics(rctx, groupID)
		cancel()
		a.post(func() {
			if gen != a.gen || seq != a.topicsSeq || groupID != a.topicsGroup {
				return
			}
			a.topicsLoading.Set(false)
			if err != nil {
				if isUnauthorized(err) {
					a.handleUnauthorized()
				}
				a.topicsErr.Set(a.describeErr(err))
				return
			}
			a.manager.SetTopics(groupID, topics)
			a.topics.Set(a.manager.Topics(groupID))
		})
	}()
}

func (a *app) openNewTopic(groupID string) {
	a.newTopicTitle.Set("")
	a.newTopicErr.Set("")
	a.newTopicCreating.Set(false)
	a.router.Push("/g/" + url.PathEscape(groupID) + "/new-topic")
}

func (a *app) createTopic(groupID string) {
	if a.newTopicCreating.Peek() {
		return
	}
	title, err := mobilechat.ValidateTopicTitle(a.newTopicTitle.Peek())
	if err != nil {
		a.newTopicErr.Set(a.describeErr(err))
		return
	}
	api := a.api
	if api == nil {
		return
	}
	gen := a.gen
	a.newTopicCreating.Set(true)
	a.newTopicErr.Set("")
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		rctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		topic, err := api.CreateTopic(rctx, groupID, title)
		cancel()
		a.post(func() {
			if gen != a.gen {
				return
			}
			a.newTopicCreating.Set(false)
			if err != nil {
				if isUnauthorized(err) {
					a.handleUnauthorized()
				}
				a.newTopicErr.Set(a.describeErr(err))
				return
			}
			a.manager.AddTopic(groupID, topic)
			if a.topicsGroup == groupID {
				a.topics.Set(a.manager.Topics(groupID))
			}
			a.newTopicTitle.Set("")
			// Replace the form so Back returns to the topic list.
			a.router.Replace("/g/" + url.PathEscape(groupID) + "/t/" + url.PathEscape(topic.ID))
		})
	}()
}

func (a *app) openTopic(groupID, topicID string) {
	a.router.Push("/g/" + url.PathEscape(groupID) + "/t/" + url.PathEscape(topicID))
}

// --- polling lifecycle ----------------------------------------------------

func (a *app) enterChat(vm *chatVM) {
	a.activeChat = vm
	if !a.connected.Peek() || !a.foreground {
		return
	}
	if a.poll != nil && a.poll.vm == vm {
		return
	}
	a.startPoll(vm)
}

func (a *app) leaveChat(vm *chatVM) {
	if a.activeChat == vm {
		a.activeChat = nil
	}
	if a.poll != nil && a.poll.vm == vm {
		a.stopPoll()
	}
}

func (a *app) suspend() {
	if !a.foreground {
		return
	}
	a.foreground = false
	if a.poll != nil {
		a.stopPoll()
		if a.connState.Peek() != stateUnauthorized {
			a.connState.Set(statePaused)
		}
	}
}

func (a *app) resume() {
	if a.foreground {
		return
	}
	a.foreground = true
	if a.connected.Peek() && a.activeChat != nil && a.poll == nil {
		// RunPoll fetches immediately, catching up on what came in while
		// the app was in the background.
		a.startPoll(a.activeChat)
	}
}

func (a *app) restartPoll(vm *chatVM) {
	if !a.connected.Peek() || !a.foreground || a.api == nil {
		return
	}
	if a.activeChat != vm {
		return
	}
	a.startPoll(vm)
}

func (a *app) stopPoll() {
	if a.poll != nil {
		a.poll.cancel()
		a.poll = nil
	}
	a.pollSeq++
}

func (a *app) startPoll(vm *chatVM) {
	a.stopPoll()
	api := a.api
	if api == nil {
		return
	}
	gen := a.gen
	pctx, cancel := context.WithCancel(a.ctx)
	seq := a.pollSeq
	ps := &pollSession{vm: vm, seq: seq, cancel: cancel}
	ps.boundary.Store(vm.chat.MaxID())
	a.poll = ps
	a.connErr.Set("")
	a.connState.Set(stateConnecting)
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		var latest mobilechat.MessagesResponse
		var olderPages []mobilechat.MessagesResponse
		opts := a.pollOptions()
		mobilechat.RunPoll(pctx, opts,
			func(fctx context.Context) error {
				boundary := ps.boundary.Load()
				resp, older, err := fetchLatestWithCatchUp(fctx, api, vm.chat.GroupID, vm.chat.TopicID, boundary)
				if err == nil {
					latest, olderPages = resp, older
				}
				return err
			},
			func(err error) {
				resp, older := latest, olderPages
				a.post(func() {
					a.onPollResult(seq, gen, vm, resp, older, err)
				})
			},
		)
	}()
}

// fetchLatestWithCatchUp fetches the latest window and, when it starts above
// the newest message already known (boundary), walks backwards with before
// until a page reaches the boundary or the start of the thread. Without this
// a burst larger than one page (for example messages arriving while the app
// was in the background) would leave a permanent hole between the old and
// new windows. olderPages is returned newest first. Any failure discards the
// whole result so the next poll retries without applying a partial catch-up.
func fetchLatestWithCatchUp(ctx context.Context, api chatAPI, groupID, topicID string, boundary int64) (mobilechat.MessagesResponse, []mobilechat.MessagesResponse, error) {
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	resp, err := api.Messages(rctx, groupID, topicID, 0)
	cancel()
	if err != nil {
		return mobilechat.MessagesResponse{}, nil, err
	}
	if boundary <= 0 || !resp.HasMore || len(resp.Messages) == 0 {
		return resp, nil, nil
	}
	cursor := minMessageID(resp.Messages)
	if cursor <= 0 || cursor <= boundary {
		return resp, nil, nil
	}
	var older []mobilechat.MessagesResponse
	for cursor > boundary {
		if err := ctx.Err(); err != nil {
			return mobilechat.MessagesResponse{}, nil, err
		}
		rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		page, err := api.Messages(rctx, groupID, topicID, cursor)
		cancel()
		if err != nil {
			return mobilechat.MessagesResponse{}, nil, err
		}
		if len(page.Messages) == 0 {
			break
		}
		older = append(older, page)
		next := minMessageID(page.Messages)
		if next <= 0 || next >= cursor {
			// No progress: stop instead of looping forever.
			break
		}
		cursor = next
		if cursor <= boundary || !page.HasMore {
			break
		}
	}
	return resp, older, nil
}

func minMessageID(list []mobilechat.Message) int64 {
	var minID int64
	for _, m := range list {
		if m.ID <= 0 {
			continue
		}
		if minID == 0 || m.ID < minID {
			minID = m.ID
		}
	}
	return minID
}

func (a *app) onPollResult(seq, gen int, vm *chatVM, resp mobilechat.MessagesResponse, older []mobilechat.MessagesResponse, err error) {
	if gen != a.gen || a.poll == nil || a.poll.seq != seq || a.poll.vm != vm {
		// A stale response from an earlier session or topic: drop it.
		return
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		if isUnauthorized(err) {
			a.stopPoll()
			a.connState.Set(stateUnauthorized)
			a.connErr.Set(a.describeErr(err))
			return
		}
		a.connState.Set(stateOffline)
		a.connErr.Set(a.describeErr(err))
		return
	}
	a.connState.Set(stateOnline)
	a.connErr.Set("")
	wasLoaded := vm.chat.Loaded
	before := len(vm.chat.Messages)
	atBottom := !wasLoaded || vm.scroll.MaxY() <= 0 || vm.scroll.Y() >= vm.scroll.MaxY()-80
	vm.chat.ApplyLatestWithCatchUp(resp, older)
	a.syncVM(vm)
	if a.poll != nil && a.poll.seq == seq {
		a.poll.boundary.Store(vm.chat.MaxID())
	}
	if !wasLoaded || (len(vm.chat.Messages) > before && atBottom) {
		ui.AfterFrame(func() {
			vm.scroll.ScrollTo(0, math.MaxFloat32)
		})
	}
}

func (a *app) retryConnection() {
	if a.connState.Peek() == stateUnauthorized {
		a.disconnect()
		return
	}
	if a.activeChat != nil {
		a.restartPoll(a.activeChat)
	}
}

func (a *app) handleUnauthorized() {
	a.stopPoll()
	a.connState.Set(stateUnauthorized)
	a.connErr.Set(t(a.zh, "令牌无效或已过期，请重新连接", "Access token rejected; connect again"))
}

// --- older paging ---------------------------------------------------------

func (a *app) loadOlder(vm *chatVM) {
	before, err := vm.chat.BeginOlder()
	if err != nil {
		return
	}
	api := a.api
	if api == nil {
		vm.chat.FailOlder(errors.New("not connected"))
		a.syncVM(vm)
		return
	}
	a.syncVM(vm)
	gen := a.gen
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		rctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		resp, err := api.Messages(rctx, vm.chat.GroupID, vm.chat.TopicID, before)
		cancel()
		a.post(func() {
			if gen != a.gen {
				return
			}
			if err != nil {
				if isUnauthorized(err) {
					a.handleUnauthorized()
				}
				vm.chat.FailOlder(err)
				a.syncVM(vm)
				return
			}
			oldY, oldMax := vm.scroll.Y(), vm.scroll.MaxY()
			vm.chat.ApplyOlder(resp)
			a.syncVM(vm)
			// Keep the viewport on the same message after prepending.
			ui.AfterFrame(func() {
				if delta := vm.scroll.MaxY() - oldMax; delta > 0 {
					vm.scroll.ScrollTo(0, oldY+delta)
				}
			})
		})
	}()
}

// --- sending --------------------------------------------------------------

func (a *app) send(vm *chatVM) {
	if vm.chat.Sending {
		return
	}
	// The input signal is the source of truth for what is on screen.
	vm.chat.SetDraft(vm.draft.Peek())
	sent, err := vm.chat.BeginSend(vm.chat.Draft)
	if err != nil {
		if !errors.Is(err, mobilechat.ErrSendInFlight) {
			vm.chat.SendErr = err
		}
		a.syncVM(vm)
		return
	}
	a.syncVM(vm)
	api := a.api
	if api == nil {
		vm.chat.FinishSend(sent, errors.New("not connected"))
		a.syncVM(vm)
		return
	}
	gen := a.gen
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		rctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		err := api.SendMessage(rctx, vm.chat.GroupID, vm.chat.TopicID, sent)
		cancel()
		a.post(func() {
			if gen != a.gen {
				return
			}
			cleared := vm.chat.FinishSend(sent, err)
			if cleared {
				vm.draft.Set("")
			}
			a.syncVM(vm)
			if err == nil {
				// Pull the thread right away to show the dispatched turn.
				if a.poll != nil && a.poll.vm == vm {
					a.startPoll(vm)
				}
				return
			}
			if isUnauthorized(err) {
				a.handleUnauthorized()
			}
		})
	}()
}

func (a *app) insertMention(vm *chatVM, handle string) {
	d := vm.draft.Peek()
	mention := "@" + handle + " "
	switch {
	case d == "", strings.HasSuffix(d, " "), strings.HasSuffix(d, "\n"), strings.HasSuffix(d, "\t"):
		d += mention
	default:
		d += " " + mention
	}
	vm.chat.SetDraft(d)
	vm.draft.Set(d)
	if vm.chat.SendErr != nil {
		vm.chat.ClearSendError()
		vm.sendE.Set("")
	}
}

// --- error helpers --------------------------------------------------------

func isUnauthorized(err error) bool {
	var apiErr *mobilechat.APIError
	return errors.As(err, &apiErr) && apiErr.Unauthorized()
}

func (a *app) describeErr(err error) string {
	return a.describeErrFor(err, "")
}

func (a *app) describeErrFor(err error, token string) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, mobilechat.ErrEmptyTopicTitle):
		return t(a.zh, "话题标题不能为空", "Topic title cannot be empty")
	case errors.Is(err, mobilechat.ErrTopicTitleTooLong):
		return t(a.zh, "话题标题过长", "Topic title is too long")
	case errors.Is(err, mobilechat.ErrEmptyMessage):
		return t(a.zh, "消息不能为空", "Message cannot be empty")
	case errors.Is(err, mobilechat.ErrMessageTooLong):
		return t(a.zh, fmt.Sprintf("消息过长（最多 %d 字）", mobilechat.MaxMessageRunes), "Message is too long")
	case errors.Is(err, mobilechat.ErrNoOlder):
		return t(a.zh, "没有更早的消息了", "No older messages")
	case errors.Is(err, mobilechat.ErrOlderInFlight), errors.Is(err, mobilechat.ErrSendInFlight):
		return ""
	case isUnauthorized(err):
		return t(a.zh, "令牌无效或已过期，请重新连接", "Access token rejected; connect again")
	case errors.Is(err, context.DeadlineExceeded):
		return t(a.zh, "请求超时，请检查 Tailscale 连接", "Request timed out; check the Tailscale connection")
	}
	msg := err.Error()
	var apiErr *mobilechat.APIError
	if errors.As(err, &apiErr) && apiErr.Message != "" {
		msg = apiErr.Message
	}
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "***")
	}
	// Bridge errors are meant to be short; keep them on one line regardless.
	msg = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 {
			return -1
		}
		return r
	}, strings.TrimSpace(msg))
	if runes := []rune(msg); len(runes) > mobilechat.MaxDisplayErrorRune {
		msg = string(runes[:mobilechat.MaxDisplayErrorRune]) + "…"
	}
	return msg
}

func groupSliceEqual(a, b []mobilechat.Group) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Name != b[i].Name || len(a[i].Members) != len(b[i].Members) {
			return false
		}
		for j := range a[i].Members {
			if a[i].Members[j] != b[i].Members[j] {
				return false
			}
		}
	}
	return true
}

func topicSliceEqual(a, b []mobilechat.Topic) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
