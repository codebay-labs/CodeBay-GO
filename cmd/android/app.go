package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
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
	DMs(ctx context.Context) ([]mobilechat.DM, error)
	Contacts(ctx context.Context) ([]mobilechat.Contact, error)
	OpenDM(ctx context.Context, handle string) (mobilechat.DM, error)
}

// Options configures NewApp. Zero values use the production defaults.
type Options struct {
	// NewAPI builds the bridge client from a validated endpoint and token.
	NewAPI func(ep mobilechat.Endpoint, token string) (chatAPI, error)
	// Pair redeems a scanned pairing invite for a session token. It is called
	// at most once per scan and never retried automatically.
	Pair func(ctx context.Context, invite mobilechat.PairInvite) (string, error)
	// NewScanner opens the camera preview and delivers raw QR payloads. The
	// callback may be invoked from any goroutine.
	NewScanner func(onCode func(text string)) (*scannerSession, error)
	// Camera permission hooks, injectable for tests.
	CheckCamera        func() (cameraPermission, error)
	RequestCamera      func(ctx context.Context) (cameraPermission, error)
	OpenCameraSettings func() error
	// Poll tunes the foreground refresh loop (tests use short intervals).
	Poll mobilechat.PollOptions
}

// Scan page states. Only one is active at a time.
const (
	scanIdle        = "idle"
	scanRequesting  = "requesting"
	scanActive      = "active"
	scanPairing     = "pairing"
	scanDenied      = "denied"
	scanRestricted  = "restricted"
	scanUnavailable = "unavailable"
	scanFailed      = "failed"
)

// errInvalidPairResponse marks a pairing response that failed the app's own
// session token format check; the raw value is never shown.
var errInvalidPairResponse = errors.New("mobilechat: invalid pairing response")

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

	win    *mygo.Window
	router *ui.Router

	// Pairing flow. The QR payload and one-time code are never stored; only
	// the resulting session token stays in memory.
	scanState *ui.Signal[string]
	pairErr   *ui.Signal[string]
	scanner   *scannerSession
	scanGen   int
	scanAbort context.CancelFunc

	// Session state, mutated on the UI thread only.
	api       chatAPI
	token     string
	gen       int
	connected *ui.Signal[bool]
	manager   *mobilechat.Manager

	groups        *ui.Signal[[]mobilechat.Group]
	groupsLoading *ui.Signal[bool]
	groupsErr     *ui.Signal[string]

	// Directory and private chat state (Feishu-style home, contacts, me).
	dms            *ui.Signal[[]mobilechat.DM]
	dmsErr         *ui.Signal[string]
	contacts       *ui.Signal[[]mobilechat.Contact]
	contactsErr    *ui.Signal[string]
	homeFilter     *ui.Signal[string]
	homeRows       *ui.Signal[[]homeRow]
	topicFilter    *ui.Signal[string]
	topicsFiltered *ui.Signal[[]mobilechat.Topic]
	verifyOpen     *ui.Signal[bool]
	verifyGroup    string
	verifyTopic    string
	toolsOpen      map[int64]bool
	toolRev        *ui.Signal[int]
	dmOpening      *ui.Signal[string]
	dmErr          *ui.Signal[string]
	topicsLoaded   map[string]bool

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
	a := &app{
		opts:             opts,
		ctx:              ctx,
		cancel:           cancel,
		router:           router,
		scanState:        ui.NewSignal(scanIdle),
		pairErr:          ui.NewSignal(""),
		connected:        ui.NewSignal(false),
		manager:          mobilechat.NewManager(),
		groups:           sigGroups(nil),
		groupsLoading:    ui.NewSignal(false),
		groupsErr:        ui.NewSignal(""),
		dms:              ui.NewSignalFunc([]mobilechat.DM(nil), dmSliceEqual),
		dmsErr:           ui.NewSignal(""),
		contacts:         ui.NewSignalFunc([]mobilechat.Contact(nil), contactSliceEqual),
		contactsErr:      ui.NewSignal(""),
		homeFilter:       ui.NewSignal("all"),
		homeRows:         ui.NewSignalFunc([]homeRow(nil), homeRowSliceEqual),
		topicFilter:      ui.NewSignal("all"),
		topicsFiltered:   sigTopics(nil),
		verifyOpen:       ui.NewSignal(false),
		toolsOpen:        map[int64]bool{},
		toolRev:          ui.NewSignal(0),
		dmOpening:        ui.NewSignal(""),
		dmErr:            ui.NewSignal(""),
		topicsLoaded:     map[string]bool{},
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
	if a.opts.Pair == nil {
		a.opts.Pair = func(ctx context.Context, invite mobilechat.PairInvite) (string, error) {
			return invite.Redeem(ctx)
		}
	}
	if a.opts.NewScanner == nil {
		a.opts.NewScanner = a.platformNewScanner
	}
	if a.opts.CheckCamera == nil {
		a.opts.CheckCamera = platformCheckCamera
	}
	if a.opts.RequestCamera == nil {
		a.opts.RequestCamera = platformRequestCamera
	}
	if a.opts.OpenCameraSettings == nil {
		a.opts.OpenCameraSettings = platformOpenCameraSettings
	}
	return a
}

// SetWindow hands the native window to the app so the camera plugin can
// attach its preview once ready.
func (a *app) SetWindow(win *mygo.Window) {
	a.win = win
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

// --- scan pairing / disconnect --------------------------------------------

// openScan opens the single-column scanner page and asks for the camera.
func (a *app) openScan() {
	if a.scanBusy() {
		return
	}
	a.router.Push("/scan")
	a.beginScan()
}

func (a *app) scanBusy() bool {
	switch a.scanState.Peek() {
	case scanRequesting, scanActive, scanPairing:
		return true
	}
	return false
}

// beginScan checks and, when needed, requests camera permission off the UI
// thread and then opens the camera preview. Permission denial never opens the
// camera and shows settings guidance instead.
func (a *app) beginScan() {
	if a.scanBusy() {
		return
	}
	a.cancelScan()
	gen := a.scanGen
	a.pairErr.Set("")
	a.scanState.Set(scanRequesting)
	pctx, cancel := context.WithCancel(a.ctx)
	a.scanAbort = cancel
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		st, err := a.opts.CheckCamera()
		if err == nil && st == camNotDetermined {
			st, err = a.opts.RequestCamera(pctx)
		}
		cancel()
		a.post(func() {
			if gen != a.scanGen {
				return
			}
			a.scanAbort = nil
			if err != nil {
				a.scanState.Set(scanUnavailable)
				a.pairErr.Set(t(a.zh,
					"无法使用相机，请检查系统相机权限后重试。",
					"Camera unavailable. Check the camera permission and try again."))
				return
			}
			switch st {
			case camGranted, camUnknown:
				a.startScanner(gen)
			case camDenied:
				a.scanState.Set(scanDenied)
			case camRestricted:
				a.scanState.Set(scanRestricted)
			default:
				a.scanState.Set(scanDenied)
			}
		})
	}()
}

// startScanner opens the camera preview on the UI thread. onCode is guarded
// by the scan generation and state so late frames from a released camera or
// an old session are ignored.
func (a *app) startScanner(gen int) {
	if gen != a.scanGen {
		return
	}
	s, err := a.opts.NewScanner(func(text string) {
		a.post(func() { a.onScanCode(gen, text) })
	})
	if err != nil {
		if gen == a.scanGen {
			a.scanState.Set(scanUnavailable)
			a.pairErr.Set(t(a.zh,
				"无法启动相机，请检查相机权限后重试。",
				"Could not start the camera. Check the camera permission and try again."))
		}
		return
	}
	a.scanner = s
	a.pairErr.Set("")
	a.scanState.Set(scanActive)
}

// onScanCode handles one QR payload. The first frame immediately releases the
// camera and locks the scan into the pairing state, so repeated frames and
// late callbacks cannot submit the code twice.
func (a *app) onScanCode(gen int, raw string) {
	if gen != a.scanGen || a.scanState.Peek() != scanActive || a.scanner == nil {
		return
	}
	a.releaseScanner()
	a.scanState.Set(scanPairing)
	a.pairErr.Set("")
	invite, err := mobilechat.ParsePairQR(raw)
	if err != nil {
		a.scanState.Set(scanFailed)
		a.pairErr.Set(t(a.zh,
			"二维码无效，请在电脑端刷新二维码后重新扫码。",
			"Invalid QR code. Refresh the code on desktop and scan again."))
		return
	}
	pctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
	a.scanAbort = cancel
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		token, err := a.opts.Pair(pctx, invite)
		paired := err == nil
		if err == nil {
			if mobilechat.ValidateSessionToken(token) != nil {
				err = errInvalidPairResponse
				paired = false
			}
		}
		var api chatAPI
		if err == nil {
			api, err = a.opts.NewAPI(invite.Endpoint, token)
		}
		var groups []mobilechat.Group
		if err == nil {
			rctx, rcancel := context.WithTimeout(pctx, 15*time.Second)
			groups, err = api.Groups(rctx)
			rcancel()
		}
		cancel()
		a.post(func() {
			if gen != a.scanGen {
				return
			}
			a.scanAbort = nil
			if err != nil {
				a.scanState.Set(scanFailed)
				switch {
				case paired && isUnauthorized(err):
					a.pairErr.Set(t(a.zh,
						"配对后的会话已失效，请重新扫码。",
						"The paired session was rejected. Scan again."))
				case paired:
					a.pairErr.Set(a.describeErrFor(err, token))
				default:
					a.pairErr.Set(invite.Redact(a.describePairErr(err, raw)))
				}
				return
			}
			a.establishSession(api, token, groups)
			a.scanState.Set(scanIdle)
			a.pairErr.Set("")
			a.router.Reset("/groups")
		})
	}()
}

// establishSession installs a freshly paired session and moves to the group
// list. All previous chat state from any earlier session is dropped.
func (a *app) establishSession(api chatAPI, token string, groups []mobilechat.Group) {
	a.stopPoll()
	a.activeChat = nil
	a.api = api
	a.token = token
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
	a.dms.Set(nil)
	a.dmsErr.Set("")
	a.contacts.Set(nil)
	a.contactsErr.Set("")
	a.dmOpening.Set("")
	a.dmErr.Set("")
	a.topicsLoaded = map[string]bool{}
	a.homeFilter.Set("all")
	a.resetChatUI()
	a.refreshHome()
	a.connected.Set(true)
	a.connErr.Set("")
	a.connState.Set(stateIdle)
	a.loadDirectory()
}

// cancelScan invalidates any pending permission request, pairing attempt, and
// late camera callbacks, then releases the camera immediately.
func (a *app) cancelScan() {
	a.abortScan()
	a.scanState.Set(scanIdle)
}

// abortScan is the cleanup-safe half of cancelScan: it invalidates work and
// releases the camera without writing UI signals.
func (a *app) abortScan() {
	a.scanGen++
	if a.scanAbort != nil {
		a.scanAbort()
		a.scanAbort = nil
	}
	a.releaseScanner()
}

func (a *app) releaseScanner() {
	if a.scanner != nil {
		a.scanner.Close()
		a.scanner = nil
	}
}

func (a *app) openCameraSettings() {
	if a.opts.OpenCameraSettings == nil {
		return
	}
	gen := a.scanGen
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		if err := a.opts.OpenCameraSettings(); err != nil {
			a.post(func() {
				if gen != a.scanGen {
					return
				}
				a.pairErr.Set(t(a.zh,
					"无法打开系统设置，请手动在系统设置中允许相机权限。",
					"Could not open system settings. Allow the camera permission in system settings."))
			})
		}
	}()
}

func (a *app) disconnect() {
	a.cancelScan()
	a.stopPoll()
	a.activeChat = nil
	a.gen++
	a.api = nil
	a.token = ""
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
	a.dms.Set(nil)
	a.dmsErr.Set("")
	a.contacts.Set(nil)
	a.contactsErr.Set("")
	a.dmOpening.Set("")
	a.dmErr.Set("")
	a.topicsLoaded = map[string]bool{}
	a.homeFilter.Set("all")
	a.resetChatUI()
	a.refreshHome()
	a.pairErr.Set("")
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
			a.refreshHome()
			a.prefetchTopics()
		})
	}()
}

// --- directory, private chats, home feed --------------------------------

// homeRow is one row in the Feishu-style 消息 feed.
type homeRow struct {
	Key         string
	Kind        string // group, dm, topic
	ID          string
	TopicID     string
	Title       string
	Subtitle    string
	Tag         string
	VerifyState string
}

func (a *app) refreshHome() {
	filter := a.homeFilter.Peek()
	rows := make([]homeRow, 0)
	if filter == "" || filter == "all" || filter == "group" {
		for _, g := range a.groups.Peek() {
			rows = append(rows, homeRow{
				Key: "g:" + g.ID, Kind: "group", ID: g.ID,
				Title: g.Name, Subtitle: a.groupSub(g), Tag: t(a.zh, "群聊", "Group"),
			})
		}
	}
	if filter == "" || filter == "all" || filter == "dm" {
		for _, dm := range a.dms.Peek() {
			title := dm.Title
			if title == "" {
				title = dm.Peer.Name
			}
			rows = append(rows, homeRow{
				Key: "d:" + dm.ID, Kind: "dm", ID: dm.ID, TopicID: dm.TopicID,
				Title: title, Subtitle: "@" + dm.Peer.Handle, Tag: t(a.zh, "私聊", "DM"),
			})
		}
	}
	if filter == "" || filter == "all" || filter == "topic" {
		for _, g := range a.groups.Peek() {
			for _, tp := range a.manager.Topics(g.ID) {
				rows = append(rows, homeRow{
					Key: "t:" + g.ID + ":" + tp.ID, Kind: "topic", ID: g.ID, TopicID: tp.ID,
					Title: tp.Title, Subtitle: g.Name, Tag: t(a.zh, "话题", "Topic"),
					VerifyState: topicVerifyState(tp),
				})
			}
		}
	}
	a.homeRows.Set(rows)
}

func (a *app) loadDirectory() {
	a.loadDMs()
	a.loadContacts()
	a.prefetchTopics()
}

func (a *app) loadDMs() {
	api := a.api
	if api == nil {
		return
	}
	gen := a.gen
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		rctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		dms, err := api.DMs(rctx)
		cancel()
		a.post(func() {
			if gen != a.gen {
				return
			}
			if err != nil {
				if isUnauthorized(err) {
					a.handleUnauthorized()
				}
				// Keep the conversations already loaded; still surface the
				// refresh failure.
				a.dmsErr.Set(a.describeErr(err))
				return
			}
			a.dmsErr.Set("")
			a.manager.SetDMs(dms)
			a.dms.Set(dms)
			a.refreshHome()
		})
	}()
}

func (a *app) loadContacts() {
	api := a.api
	if api == nil {
		return
	}
	gen := a.gen
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		rctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		contacts, err := api.Contacts(rctx)
		cancel()
		a.post(func() {
			if gen != a.gen {
				return
			}
			if err != nil {
				if isUnauthorized(err) {
					a.handleUnauthorized()
				}
				a.contactsErr.Set(a.describeErr(err))
				return
			}
			a.contactsErr.Set("")
			a.manager.SetContacts(contacts)
			a.contacts.Set(contacts)
		})
	}()
}

// prefetchTopics loads topics for every group so the home feed can show
// topic rows. Each request is independent and bounded; failures are left for
// the group page to surface when opened.
func (a *app) prefetchTopics() {
	api := a.api
	if api == nil {
		return
	}
	gen := a.gen
	groups := a.manager.Groups()
	for _, g := range groups {
		if a.topicsLoaded[g.ID] {
			continue
		}
		a.topicsLoaded[g.ID] = true
		groupID := g.ID
		a.bg.Add(1)
		go func() {
			defer a.bg.Done()
			rctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
			topics, err := api.Topics(rctx, groupID)
			cancel()
			a.post(func() {
				if gen != a.gen {
					return
				}
				if err != nil {
					// Allow a later refresh to retry this group's topics.
					a.topicsLoaded[groupID] = false
					return
				}
				a.manager.SetTopics(groupID, topics)
				if a.topicsGroup == groupID {
					a.topics.Set(a.manager.Topics(groupID))
				}
				a.refreshHome()
			})
		}()
	}
}

// openDM opens (or reuses) the 1v1 conversation for a contact handle. Writes
// are never retried automatically and duplicate taps are ignored.
func (a *app) openDM(handle string) {
	api := a.api
	if api == nil {
		return
	}
	clean, err := mobilechat.ValidateContactHandle(handle)
	if err != nil {
		a.dmErr.Set(a.describeErr(err))
		return
	}
	if a.dmOpening.Peek() != "" {
		return
	}
	for _, dm := range a.dms.Peek() {
		if strings.EqualFold(mobilechat.NormalizeContactHandle(dm.Peer.Handle), clean) {
			a.openDMConversation(dm)
			return
		}
	}
	gen := a.gen
	a.dmOpening.Set(clean)
	a.dmErr.Set("")
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		rctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		dm, err := api.OpenDM(rctx, clean)
		cancel()
		a.post(func() {
			if gen != a.gen {
				return
			}
			a.dmOpening.Set("")
			if err != nil {
				if isUnauthorized(err) {
					a.handleUnauthorized()
				}
				a.dmErr.Set(a.describeErr(err))
				return
			}
			a.manager.AddDM(dm)
			a.dms.Set(a.manager.DMs())
			a.dmErr.Set("")
			a.refreshHome()
			a.openDMConversation(dm)
		})
	}()
}

func (a *app) openDMConversation(dm mobilechat.DM) {
	if dm.ID == "" || dm.TopicID == "" {
		return
	}
	a.dmErr.Set("")
	a.router.Push("/dm/" + url.PathEscape(dm.ID) + "/t/" + url.PathEscape(dm.TopicID))
}

// resetChatUI clears transient view state that must not survive a session
// change or reconnect: topic filters, open verify sheet and tool expansion.
func (a *app) resetChatUI() {
	a.topicFilter.Set("all")
	a.topicsFiltered.Set(nil)
	a.verifyOpen.Set(false)
	a.verifyGroup, a.verifyTopic = "", ""
	a.toolsOpen = map[int64]bool{}
	a.toolRev.Set(a.toolRev.Peek() + 1)
}

// topicVerifyState normalizes the bridge's verify conclusion into the states
// the UI styles: pass, fail (including error), running, or empty/pending.
func topicVerifyState(tp mobilechat.Topic) string {
	switch strings.ToLower(strings.TrimSpace(tp.Verify.State)) {
	case "pass":
		return "pass"
	case "fail", "error":
		return "fail"
	case "running":
		return "running"
	default:
		return ""
	}
}

func topicHasMeta(tp mobilechat.Topic) bool {
	return strings.TrimSpace(tp.DoneMeans) != "" ||
		strings.TrimSpace(tp.Verify.Command) != "" ||
		topicVerifyState(tp) != ""
}

// doneMeansText strips a leading "完成标准：" label (and its ASCII variant) so
// the UI never shows the prefix twice.
func doneMeansText(raw string) string {
	text := strings.TrimSpace(raw)
	for _, prefix := range []string{"完成标准：", "完成标准:", "完成标准"} {
		if strings.HasPrefix(text, prefix) {
			text = strings.TrimSpace(strings.TrimPrefix(text, prefix))
			break
		}
	}
	return text
}

func topicCounts(topics []mobilechat.Topic) (all, pass, running, fail int) {
	all = len(topics)
	for _, tp := range topics {
		switch topicVerifyState(tp) {
		case "pass":
			pass++
		case "running":
			running++
		case "fail":
			fail++
		}
	}
	return
}

func filterTopics(topics []mobilechat.Topic, filter string) []mobilechat.Topic {
	if filter == "" || filter == "all" {
		return topics
	}
	out := make([]mobilechat.Topic, 0, len(topics))
	for _, tp := range topics {
		state := topicVerifyState(tp)
		switch filter {
		case "pass":
			if state == "pass" {
				out = append(out, tp)
			}
		case "running":
			if state == "running" {
				out = append(out, tp)
			}
		case "fail":
			if state == "fail" {
				out = append(out, tp)
			}
		}
	}
	return out
}

func (a *app) refreshTopicsView() {
	a.topicsFiltered.Set(filterTopics(a.topics.Peek(), a.topicFilter.Peek()))
}

func (a *app) setTopicFilter(filter string) {
	a.topicFilter.Set(filter)
	a.refreshTopicsView()
}

func (a *app) openVerify(groupID, topicID string) {
	a.verifyGroup, a.verifyTopic = groupID, topicID
	a.verifyOpen.Set(true)
}

func (a *app) closeVerify() {
	a.verifyOpen.Set(false)
	a.verifyGroup, a.verifyTopic = "", ""
}

func (a *app) toolsExpanded(id int64) bool {
	_ = a.toolRev.Get()
	return a.toolsOpen[id]
}

func (a *app) toggleTools(id int64) {
	if a.toolsOpen[id] {
		delete(a.toolsOpen, id)
	} else {
		a.toolsOpen[id] = true
	}
	a.toolRev.Set(a.toolRev.Peek() + 1)
}

// anchoredTopic finds a non-main topic whose parent message is msgID.
func (a *app) anchoredTopic(groupID, topicID string, msgID int64) (mobilechat.Topic, bool) {
	if msgID <= 0 {
		return mobilechat.Topic{}, false
	}
	for _, tp := range a.manager.Topics(groupID) {
		if tp.ParentMsgID == msgID && tp.ID != topicID {
			return tp, true
		}
	}
	return mobilechat.Topic{}, false
}

// --- topics ---------------------------------------------------------------

func (a *app) openGroup(groupID string) {
	a.topicsGroup = groupID
	a.topicsSeq++
	a.topicFilter.Set("all")
	a.topics.Set(a.manager.Topics(groupID))
	a.refreshTopicsView()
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
			a.topicsLoaded[groupID] = true
			a.topics.Set(a.manager.Topics(groupID))
			a.refreshTopicsView()
			a.refreshHome()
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
			a.topicsLoaded[groupID] = true
			if a.topicsGroup == groupID {
				a.topics.Set(a.manager.Topics(groupID))
				a.refreshTopicsView()
			}
			a.refreshHome()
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
	if a.verifyGroup == vm.chat.GroupID && a.verifyTopic == vm.chat.TopicID {
		a.closeVerify()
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
	// Release the camera as soon as the app leaves the foreground.
	a.cancelScan()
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
	// A rejected session token must stay stopped until the user reconnects by
	// scanning a new pairing code; rendering after a 401 must not restart it.
	if a.connState.Peek() == stateUnauthorized {
		return
	}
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
	return a.describeErrFor(err, a.token)
}

func (a *app) describeErrFor(err error, secret string) string {
	if err == nil {
		return ""
	}
	var secrets []string
	if secret != "" {
		secrets = append(secrets, secret)
	}
	return a.describeErrSecrets(err, secrets...)
}

// describePairErr maps pairing failures to short safe messages. It never
// echoes the scanned QR payload or any credential.
func (a *app) describePairErr(err error, secret string) string {
	if err == nil {
		return ""
	}
	var apiErr *mobilechat.APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.StatusCode == 401:
		return t(a.zh,
			"配对码无效、已过期或已被使用，请在电脑端刷新二维码后重新扫码。",
			"Pairing code is invalid, expired, or already used. Refresh the QR code on desktop and scan again.")
	case errors.As(err, &apiErr) && apiErr.StatusCode == 403:
		return t(a.zh,
			"当前 Tailscale 连接不可用，请确认两端 Tailscale 在线后重新扫码。",
			"Tailscale connection is unavailable. Check both devices and scan again.")
	case errors.Is(err, errInvalidPairResponse):
		return t(a.zh,
			"配对响应无效，请在电脑端刷新二维码后重新扫码。",
			"Invalid pairing response. Refresh the QR code on desktop and scan again.")
	case errors.Is(err, context.DeadlineExceeded):
		return t(a.zh,
			"请求超时，请检查 Tailscale 连接后重新扫码。",
			"Request timed out; check the Tailscale connection and scan again.")
	}
	if msg := a.describeErrFor(err, secret); msg != "" {
		return msg
	}
	return t(a.zh,
		"配对失败，请在电脑端刷新二维码后重新扫码。",
		"Pairing failed. Refresh the QR code on desktop and scan again.")
}

var tokenLikeRE = regexp.MustCompile(`(?i)(bearer\s+\S+|\b[0-9a-f]{64}\b|[A-Za-z0-9_-]{43})`)

func (a *app) describeErrSecrets(err error, secrets ...string) string {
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
	case errors.Is(err, mobilechat.ErrEmptyHandle), errors.Is(err, mobilechat.ErrHandleTooLong), errors.Is(err, mobilechat.ErrInvalidHandle):
		return t(a.zh, "联系人标识无效，无法发起私聊", "Invalid contact handle")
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
	for _, secret := range secrets {
		if secret != "" {
			msg = strings.ReplaceAll(msg, secret, "***")
		}
	}
	// Never echo bearer credentials or token-shaped strings from upstream.
	msg = tokenLikeRE.ReplaceAllString(msg, "***")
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

func dmSliceEqual(a, b []mobilechat.DM) bool {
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

func contactSliceEqual(a, b []mobilechat.Contact) bool {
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

func homeRowSliceEqual(a, b []homeRow) bool {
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
