package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/acp"
	"github.com/codebay-labs/codebay-go/internal/agentsession"
	"github.com/codebay-labs/codebay-go/internal/completion"
	"github.com/codebay-labs/codebay-go/internal/files"
	"github.com/codebay-labs/codebay-go/internal/launch"
	"github.com/codebay-labs/codebay-go/internal/lsp"
	"github.com/codebay-labs/codebay-go/internal/paths"
	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
	"github.com/codebay-labs/codebay-go/internal/proxyconfig"
	"github.com/codebay-labs/codebay-go/internal/updateproxy"
	"github.com/codebay-labs/codebay-go/internal/workspace"
)

// Name is the product's own name: the old app is a separate application, with
// its own identity, files and daemon.
const Name = "CodeBay Go"

// App is the whole window's state: the stores, what they hold, and what the
// view shows of it.
type App struct {
	win *mygo.Window

	palette    Palette
	appearance string
	systemDark bool

	// Desktop data lives in the local daemon; this window holds no stores and
	// never opens projects.json, settings.json or the session index itself.

	projectList []projects.Project
	sessions    map[string][]agentsession.AgentSession
	expanded    map[string]bool
	loading     map[string]bool

	activeProject string
	activeSession string

	runs      *Sessions
	activeTab string
	// focusedTerm is the terminal the main window gave the keyboard to, so the
	// focus follows a new or restored session or a tab switch -- and not the
	// user's clicks elsewhere. A terminal without the focus draws a steady
	// cursor, so a terminal nobody focused looks broken.
	focusedTerm *terminal.Terminal

	dockFace int
	// gitPane is the Git workspace's front tab: changes, history or branches.
	gitPane           int
	dockCollapsed     bool
	railCollapsed     bool
	window            *mygo.Window
	railWidth         float32
	railWidthRestored bool
	railWidthKnown    bool
	railWidthSaved    float32
	railWidthShown    float32

	// Workspace workstream: the work mode the window shows, the state each
	// project was left in, and the files each project has open in memory. The
	// mode is a filter over the same window, never a second set of features:
	// switching it leaves the terminals, the editor buffers and the language
	// servers exactly as they were.
	activeMode      workspace.Mode
	editorHistory   bool
	editorExpanded  bool
	editorCollapsed bool
	workspaces      map[string]workspace.State
	workspaceWriter workspaceSaveQueue
	gitScanLimits   gitScanLimiter
	repoDiscovery   repoDiscoveryFlights
	readerSets      map[string]*readerSet
	// tabsStrips is the last tab snapshot the daemon returned; persistTabs
	// diffs against it and tabs.changed keeps it fresh.
	tabsStrips map[string][]terminalTab
	// modeFace is the dock face each mode last showed, so a mode switch does
	// not reset the dock under the user.
	modeFace       [5]int
	channels       *channelsState
	feishu         *feishuUIState
	draft          string
	draftSignal    *ui.Signal[string]
	draftAgent     string
	draftWorkspace string
	// processStart is when this app process began; daemon sessions older than
	// it belong to a dead run and get swept when a backend connects.
	processStart time.Time

	// coverStartKey remembers the last cover pre-start attempt, so a refused
	// start is not retried on every frame of the empty page. coverFails caps
	// the retries; an explicit agent or workspace choice clears it.
	coverStartKey  string
	coverFails     int
	coverError     string
	coverStartedAt time.Time
	// coverClosing holds the retry until the daemon acked the close of the
	// reverted cover's session, so the retry cannot race it into a busy.
	coverClosing bool
	// coverPreClosed remembers the key whose stale daemon session was already
	// closed, so the pre-close runs once per choice, not on every frame.
	coverPreClosed string

	// Custom agent install dialog.
	customOpen      bool
	customDraft     string
	customErr       string
	customInfo      string
	rewriteBusy     bool
	rewriteNote     string
	activeWorkspace string
	panels          map[string]*panelData
	scanned         map[string]bool
	replaceScan     map[string]bool

	// Rail workstream: its search field and how much history each project
	// shows. The rail's own view state, never written anywhere.
	railSearch string
	railShown  map[string]int

	// Composer workstream: the agents one launch starts, whether the launch
	// makes a worktree for itself first, and the files attached to the first
	// message (their paths, which is how an agent reads them).
	draftAgents      []string
	draftNewWorktree bool
	draftAttachments []string
	draftImages      []agentAttachment
	// imagePreview is the lightbox over the window: the picture a composer
	// tile or timeline image was clicked on, dismissed outside or by Escape.
	imagePreviewOpen bool
	imagePreviewSrc  ui.ImageSource
	imagePreviewRaw  []byte
	imageCopySeq     uint64
	imagePreviewName string
	artifactSaveBusy atomic.Bool
	// draftPasted carries over-size pastes as send-time blocks, not editor text.
	draftPasted []string

	// Git workbench: the three-pane Git client that takes the middle column,
	// nil while it is closed. workbenchOpen is its tab in the strip: the data
	// outlives the tab, the dock's Git panes read it either way.
	workbench     *workbench
	workbenchOpen bool
	// bgTasks is the unified background task manager shown as a bottom-right
	// progress pill and an expandable task list.
	bgTasks *bgTaskManager

	// Settings workstream.
	// agentRPC is the control-plane link to the daemon's ACP sessions. Nil
	// until a daemon is attached, which is why ACP mode refuses to start
	// without one.
	agentRPC           *agentClient
	agentDisconnected  bool
	homeComposerThumbs map[string]ui.ImageSource
	// remotes are the server daemons this window talks to over SSH tunnels,
	// keyed by the project's Remote destination.
	remotes     map[string]*remoteBackend
	remotesMu   sync.Mutex
	remoteEpoch uint64
	// agentPulseActive mirrors whether any agent tab needs the 250ms spinner
	// ticker, so idle windows never wake the main thread four times a second.
	agentPulseActive atomic.Bool
	agentPulseWake   chan struct{}

	vfsMu sync.Mutex
	// vfsStates mirrors the daemon-owned shared-directory status per project,
	// including errors after a mount attempt failed; vfsOps invalidates stale
	// mount RPC results when the user unmounts or remounts mid-flight.
	vfsStates map[string]vfsProjectState
	vfsOps    map[string]uint64
	// remoteBoots are in-flight bootstraps, so a second caller waits on the
	// first instead of starting a duplicate tunnel.
	remoteBoots map[string]*remoteBoot
	// remoteStates drive the full-page connection view: a host without a
	// backend shows connecting, then the failure, instead of stale content.
	remoteStates map[string]*remoteConnState
	// pwModalHost is the host whose password modal is up, pwModalAsked the
	// hosts already asked this run: a cancelled modal must not reopen every
	// frame. Both are render-thread only.
	pwModalHost  string
	pwModalAsked map[string]bool
	// remoteLogScroll follows the connection log while it grows; remoteLogSeen
	// notices a new tail without rebuilding the scroll on every frame.
	remoteLogScroll ui.ScrollState
	remoteLogHost   string
	remoteLogSeen   int
	// scrollStates keeps persistent scroll state per view so reactive subtree
	// rebuilds restore their position instead of jumping back to the top.
	scrollStates     map[string]*ui.ScrollState
	scrollStateOrder []string
	// remoteCache mirrors the daemon-owned remote cache: panels, history and
	// file text open from it at once, then refresh.
	remoteCache *daemonCache
	// front tracks the active tab kind inside the Git group (workbench, diff,
	// commit, or branch). Agent and Code groups own their own tabs exclusively.
	front      string
	returnTo   returnAnchor
	diffTabs   []*diffTab
	diffActive *diffTab
	diffSeq    int

	commitTabs   []*commitTab
	commitActive *commitTab
	commitSeq    int
	branchTabs   []*branchTab
	branchActive *branchTab
	branchSeq    int
	// remoteRoots is the git queries' snapshot of which directories live on
	// which server; rebuilt on reload, read on worker goroutines.
	remoteRoots remoteRoots
	// daemonSocket is the socket this window talks to, which is the build's
	// own when a previous build's daemon is still holding the default one.
	daemonSocket string
	// localRPCFn is the injected in-process control plane used by tests and
	// headless fixtures; production leaves it nil and talks to the daemon.
	localRPCFn localRPCFunc
	// daemonStarting is true while the window is waiting for a daemon it
	// launched; daemonUnavailable is the terminal failure state that swaps the
	// workspace for the diagnostics card instead of writing local files.
	daemonStarting bool
	// The minimum splash display is UI-only; it never defers daemon readiness.
	brandSplashPending  bool
	brandSplashDeadline time.Time
	daemonUnavailable   bool
	daemonDownReason    string
	// tabsRestored guards restoreTabs so a reconnect never attaches the same
	// daemon sessions twice.
	tabsRestored bool
	// Startup hooks used by tests to simulate probe, dial and launch outcomes.
	daemonProbeHook func(socket string) daemonProbe
	daemonDialHook  func(ctx context.Context, socket string) (*daemonClient, error)
	daemonStartHook func(socket string) error
	agentDialHook   func(socket string, onEvent func(protocol.Event)) (*agentClient, error)
	// webThemeDark and webThemeKnown remember the palette last pushed into the
	// embedded pages, so only a real change reaches the pages.
	webThemeDark  bool
	webThemeKnown bool
	// sessionLeases is the lease sweep's answer for the rail: conversations a
	// DSH write lease held by another process keeps shut. Keyed by stable
	// identity, so two projects never share a row.
	sessionLeases map[string]bool
	// sessionLeaseProbe reads one session's lease; nil reads the kernel.
	sessionLeaseProbe leaseProbe
	leaseSweeping     bool
	leaseSweptAt      time.Time

	settingsValues map[string]any
	// settingsSnapshot publishes the settings tree for lock-free readers on
	// background goroutines. Every write to settingsValues goes through
	// setSettingsValues, which also swaps this snapshot.
	settingsSnapshot atomic.Pointer[map[string]any]
	settingsPage     int
	settingsOpen     bool
	settingsWin      *mygo.Window
	settingsShown    bool
	updateProxySet   bool
	updateProxyLast  updateproxy.Config
	// updateProxyLastNetwork tracks the app-wide proxy choice that built the
	// updater client, so changing it reinstalls even when updates did not move.
	updateProxyLastNetwork proxyconfig.Config
	// settingsPainted is what the settings window last drew, so a theme
	// switched while it was closed cannot leave the old colours on screen.
	settingsPainted string
	// settingsBackgroundSet is the colour already given to the window, so a
	// theme switch sets it once.
	settingsBackgroundSet string
	// windowPainted is the main window's own background colour, so a theme
	// switch updates it once.
	windowPainted     string
	blankSeq          int
	settingsRows      int
	settingsSearch    string
	settingsJSONOpen  bool
	settingsThemeDark bool
	agentInstallGen   int
	agentEditor       agentEditorState

	// pick is the remote file picker dialog; nil until first asked for.
	pick *filePickState

	// Palette workstream.
	paletteOpen     bool
	paletteVisible  *ui.Signal[bool]
	paletteRevision *ui.Signal[int]
	terminalFocus   ui.Element
	paletteQuery    string
	paletteIndex    int
	paletteRefocus  bool
	paletteState    any

	// Reader workstream: the file preview shown instead of the terminal.
	previewPath string
	// previewFind is the search text the preview should land on, set when the
	// file was opened from a content match.
	previewFind string
	// previewMatchLine is the line the last content match landed on, -1 for none.
	previewMatchLine int
	// diffPending keeps the reading layout up while a patch loads, so switching
	// files does not flash the session column and back.
	diffPending    bool
	diffRequest    uint64
	fileQuery      string
	fileSearchOpen bool
	// gitSearch filters the workbench's change list from the unified header.
	gitSearch string
	// projectMenuOpen drives the switcher's custom project list popover.
	projectMenuOpen     bool
	projectMenuQuery    string
	projectPickerIndex  int
	studioLastMode      workspace.Mode
	studioReturnMode    workspace.Mode
	explorerExpanded    bool
	studioFileViews     map[string]studioFileView
	studioWorktreesOpen bool
	desktopActionsOpen  bool
	desktopActionsTitle string
	desktopActionsList  []desktopAction
	explorerRestored    bool
	openDirs            map[string]bool
	// fileClip is the tree's in-app copy: one entry waiting to be pasted into
	// a folder of the same project. The OS clipboard carries files separately.
	fileClip *fileClipEntry
	// mdImages caches project and external pictures a markdown page asked for:
	// the fetch runs off the frame, the next draw shows what landed or reports
	// the cached failure.
	mdImages    map[string]ui.ImageSource
	mdImageBusy map[string]bool
	mdImageErr  map[string]error
	// fileHits is the current query's answer: the files that matched, and which
	// of them matched on their content rather than their name.
	fileHits    []string
	fileHitBody map[string]bool
	fileHitsID  int
	agentQuery  string
	agentFilter string
	// agentDetail is the agent whose sub-page is open, "" for the list.
	agentDetail string
	// agentPickerOpen drives the composer's own agent list, which carries the marks.
	agentPickerOpen bool
	// cascaderOpen expands the identity capsule's agent→model→thought popover.
	cascaderOpen bool
	// cascaderCfg remembers the last options each agent selection reported, so
	// switching agents does not collapse the panel while the new cover starts.
	cascaderCfg  map[string][]acp.ConfigOption
	preview      files.Text
	previewErr   string
	previewImage ui.ImageSource
	reader       *editor.State
	readerPath   string
	previewLine  int
	// readerTabs are the files open in the reading column; the fields above
	// mirror the active one, which keeps the rest of the reader unaware of tabs.
	readerTabs   []*readerTab
	readerActive *readerTab
	// readerTabReveal is the tab the strip must scroll into view, set when a
	// file is chosen and cleared as the strip draws it.
	readerTabReveal *readerTab
	// readerEmpty keeps the reading column up with no file open: the blank
	// page an editor leaves behind when its last tab closes.
	readerEmpty bool
	// lspSpaces are the language servers shared by every open file, keyed by
	// server id and workspace root; lspHint is the reader header's last LSP
	// message (a missing server, a failed start, ...).
	lspInv         map[string]lspInventory
	lspInstallHost string
	lspSpaces      map[string]*lspWorkspace
	lspMu          sync.Mutex
	lspClosed      bool
	lspHint        string
	// completionHistory stores project-wide cross-file recent edits for NES.
	completionHistory map[string][]completion.Edit
	// Quick Fix (⌘.) popover state.
	quickFixOpen  bool
	quickFixItems []lsp.CodeAction
	quickFixIndex int
	quickFixError string
	quickFixTab   *readerTab
	quickFixVer   uint64
	// Signature help floating card state.
	sigHelpOpen    bool
	sigHelp        lsp.Signature
	sigHelpTab     *readerTab
	sigHelpVersion uint64
	// Document (⌘⇧O) / Workspace (⌘T) symbols picker state.
	symbolsOpen      bool
	symbolsWorkspace bool
	symbolsQuery     string
	symbolsItems     []lsp.Symbol
	symbolsIndex     int
	symbolsBusy      bool
	symbolsError     string
	symbolsReq       int
	// Inline Edit (⌘I) state.
	inlineEdit *inlineEditState
	// The install fields keep the one prompt/install this app runs at once.
	lspInstallOpen     bool
	lspInstallSpec     *lsp.ServerSpec
	lspInstallCommand  []string
	lspInstallTab      *readerTab
	lspInstallBusy     bool
	lspInstallStatus   string
	lspInstallFailed   bool
	lspInstallPrompted map[string]bool
	// lspEdit is the custom server the detail pane is changing; lspNew marks a
	// row that is not saved yet. lspLanguage is the language draft the detail
	// pane edits, nil until the page opens one. lspSelected names the row the
	// list picked (lang:<key>, server:<id> or new); lspDraftGen keys the form's
	// local state so Cancel and Save rebuild it from settings.
	lspEdit     *lspServerSetting
	lspNew      bool
	lspLanguage *lspLanguageDraft
	lspSelected string
	lspDraftGen int
	// usagesOpen shows what the active file's server found for a name;
	// renameOpen edits a name through its server.
	usagesOpen  bool
	usages      []readerUsage
	usagesName  string
	usagesIndex int
	usagesError string
	// usagesAnchor is where the usage popup opens from: the caret's line in the
	// code it lists usages of, built with the reader every frame.
	usagesAnchor ui.Element
	// blame is the annotate view of the active file; gutterMenu is the small
	// card a press on a line number opens, at gutterAnchor's line.
	blame          *blameState
	gutterMenuOpen bool
	gutterMenuLine int
	gutterMenuTab  *readerTab
	gutterAnchor   ui.Element
	// folderPanel browses one folder under the footer's breadcrumb.
	folderOpen    bool
	folderDir     string
	folderRoot    string
	folderAnchor  ui.Element
	folderAnchors map[string]ui.Element
	folderEntries []folderEntry
	folderErr     string
	// lspCardOpen is the language servers card, anchored under the footer chip
	// the status bar builds every frame.
	lspCardOpen   bool
	lspCardAnchor ui.Element
	renameOpen    bool
	renameDraft   string
	renameTab     *readerTab
	renameState   *editor.State
	renameOffset  int
	renameBusy    bool
	renameStatus  string
	renameFailed  bool
	// navBack and navForward are the places the reader jumped from and to,
	// newest last, as IntelliJ's back and forward arrows.
	navBack    []readerLocation
	navForward []readerLocation
	readerWrap bool
	// readerWrapSetting is the soft-wrap choice last adopted from settings.json,
	// and readerWrapSeeded says whether the reader has read it yet: the setting
	// seeds the header toggle when the first file opens, and later changes to it
	// are followed unless the header wrote the setting itself.
	readerWrapSetting bool
	readerWrapSeeded  bool
	readerFocus       bool
	// readerSaved is the buffer version last written to disk, and readerDirtyAt
	// the tick that first saw a newer one: the editor saves itself a moment
	// after typing stops, as the Swift reader's autosave does.
	readerSaved   uint64
	readerDirtyAt time.Time
	// previewMarkdownPreview switches a Markdown file between its rendered page
	// and its source text.
	previewMarkdownPreview bool
	// previewSaveErr is the last failed autosave, shown in the reader's header.
	previewSaveErr string
	diffState      *editor.DiffState
	diffLayout     int
	diffWrap       bool
	diffFocus      bool

	// Diff reader.
	diff      *protocol.GitDiffPatch
	diffTitle string
	diffErr   string
	// diffStage is the working-tree change the open patch belongs to, nil for
	// a commit's file or a patch with nothing to stage.
	diffStage *diffStageContext
	// diffProject is the repository root the open patch was read from: an
	// answer that arrives after a project switch must not fill it.
	diffProject  string
	diffNotice   string
	diffBusy     bool
	diffChain    []diffChainItem
	diffChainIdx int

	// Quota popover workstream.
	quota *quotaUIState
	// Daemon management popover workstream.
	daemonUI *daemonUIState
	// Phone pairing popover workstream (local daemon QR pairing).
	pairingUI *pairingUIState

	// Platform workstream.
	platformReady bool
	windowFocused bool
	notifiedKeys  map[string]bool
	lastDockBadge string
	notifyHook    func(title, subtitle, body, tabID string, urgent bool)

	// Dock workstream (worktrees and branches).
	dockState any
	dockWidth float32

	// Tab strip: whether it narrows to the active project, and the tab whose
	// close waits for an answer.
	stripCurrentProject bool
	pendingCloseTab     string

	// daemon is the link to the daemon, nil when sessions run as children of
	// this process.
	daemon *daemonTransport

	windowTitle string

	// Terminal find bar.
	findOpen   bool
	findQuery  string
	findStatus string

	status               string
	err                  string
	pendingToasts        []ui.Toast
	pendingDismissToasts []string
	toastSeq             uint64
	started              bool

	// Quit flow: readyToQuit lets the second pass through, and keepSessions
	// decides whether the sessions are ended or left to a daemon. quit is the
	// confirmation window, and quitApp the request it makes, which a test takes
	// to watch the request without an application loop.
	readyToQuit  bool
	keepSessions bool
	quitAsking   bool
	quit         quitDialog
	quitApp      func()

	// tabsSig is the open tabs as last written, so a second of no change
	// writes nothing.
	tabsSig string
	// closedResumes are tombstones: conversations the user closed, persisted
	// so no later launch restores them unasked.
	closedResumes []string

	// stateMu serialises a headless render with the goroutines that post into
	// it: without a window there is no main-thread queue to do it for us.
	stateMu       sync.Mutex
	modelRevision *ui.Signal[int]
	channelUIRev  *ui.Signal[uint64]

	channelAvatarRequest uint64
	modelCtxMu           sync.Mutex
	modelContext         *ui.Context
}

// New builds the app state and reads what is on disk.
func New() *App {
	a := &App{remoteLogScroll: *ui.NewScrollState(),
		processStart:   time.Now(),
		windowFocused:  true,
		notifiedKeys:   map[string]bool{},
		agentPulseWake: make(chan struct{}, 1),
		palette:        Light(),
		appearance:     "system",
		sessions:       map[string][]agentsession.AgentSession{},
		sessionLeases:  map[string]bool{},
		expanded:       map[string]bool{},
		loading:        map[string]bool{},
		railShown:      map[string]int{},
		panels:         map[string]*panelData{},
		railWidth:      railWidth,
		dockWidth:      dockWidth,
		dockFace:       0,

		activeMode:   workspace.Agent,
		workspaces:   map[string]workspace.State{},
		readerSets:   map[string]*readerSet{},
		modeFace:     [5]int{0, 6, 4, 0},
		channelUIRev: ui.NewSignal(uint64(0)),
	}
	a.remoteCache = newDaemonCache(a)
	a.initChannels()
	a.runs = NewSessions(a.post, a.terminalOptions)
	a.runs.remoteOf = func(pid string) string {
		if p, ok := a.project(pid); ok {
			return p.Remote
		}
		return ""
	}
	return a
}

const scrollStateCap = 512

// scrollState returns a persistent *ui.ScrollState for key, lazily initialized
// via ui.NewScrollState so reactive rebuilds preserve scroll position and
// zero-value ScrollState panics cannot occur.
func (a *App) scrollState(key string) *ui.ScrollState {
	if a == nil || key == "" {
		return ui.NewScrollState()
	}
	if a.scrollStates == nil {
		a.scrollStates = make(map[string]*ui.ScrollState)
	}
	if st, ok := a.scrollStates[key]; ok && st != nil {
		return st
	}
	st := ui.NewScrollState()
	a.scrollStates[key] = st
	a.scrollStateOrder = append(a.scrollStateOrder, key)
	if len(a.scrollStateOrder) > scrollStateCap {
		oldest := a.scrollStateOrder[0]
		a.scrollStateOrder = a.scrollStateOrder[1:]
		delete(a.scrollStates, oldest)
	}
	return st
}

func (a *App) resetScrollState(key string) {
	if a == nil || a.scrollStates == nil {
		return
	}
	delete(a.scrollStates, key)
	for i, k := range a.scrollStateOrder {
		if k == key {
			a.scrollStateOrder = append(a.scrollStateOrder[:i], a.scrollStateOrder[i+1:]...)
			break
		}
	}
}

func (a *App) currentModelContext() *ui.Context {
	a.modelCtxMu.Lock()
	c := a.modelContext
	a.modelCtxMu.Unlock()
	return c
}

// post runs fn on the UI goroutine. A headless Tester owns the same global
// reactive context as a window, so queue through it instead of running signal
// writes from a worker goroutine.
func (a *App) post(fn func()) {
	if a.win != nil {
		a.win.Update(func() { fn(); a.refreshModel() })
		return
	}
	if c := a.currentModelContext(); c != nil {
		c.Post(func() {
			a.stateMu.Lock()
			fn()
			a.stateMu.Unlock()
			a.refreshModel()
		})
		return
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	fn()
}

// Attach binds the window and loads the stored data.
func (a *App) Attach(win *mygo.Window) {
	a.win = win
	a.PrepareBrandStartup()
	// SetupPlatform calls initDaemon right after Attach. When no control-plane
	// link exists yet, keep the first frame in the starting state and let the
	// daemon startup path load the snapshot asynchronously.
	if a.daemonAvailable() {
		a.reload()
		return
	}
	a.daemonStarting = true
}

// Quit asks the app to leave; the before-quit listener asks about sessions.
func (a *App) Quit() {
	mygo.App.Quit()
}

// QuitEnding ends every session and leaves without asking.
func (a *App) QuitEnding() {
	a.readyToQuit = true
	a.stopLSP()
	a.stopFeishuTimers()
	a.closeChannels()
	a.closeRemotes()
	a.requestAppQuit()
}

// daemonKeepsSessions reports whether a daemon is holding this app's sessions.
func (a *App) daemonKeepsSessions() bool { return a.daemon != nil }

// initDaemon connects to the daemon, or starts this binary as one, so sessions
// can outlive the window. When neither works the window shows diagnostics and
// never falls back to editing local data files itself.
func (a *App) initDaemon() {
	a.daemonStarting = true
	socket, running, err := a.chooseLocalDaemon()
	a.daemonSocket = socket
	if err != nil {
		a.daemonLaunchFailed(err)
		return
	}
	if running {
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		client, err := a.dialDaemonFor(ctx, socket)
		cancel()
		if err != nil {
			a.daemonLaunchFailed(err)
			return
		}
		client.Close()
		a.useDaemon()
		return
	}
	go a.launchDaemon()
}

// probeDaemonFor runs the boot probe, with a test hook for startup paths.
func (a *App) probeDaemonFor(socket string) daemonProbe {
	if a.daemonProbeHook != nil {
		return a.daemonProbeHook(socket)
	}
	return probeDaemon(socket)
}

// dialDaemonFor dials the local daemon, with a test hook for startup paths.
func (a *App) dialDaemonFor(ctx context.Context, socket string) (*daemonClient, error) {
	if a.daemonDialHook != nil {
		return a.daemonDialHook(ctx, socket)
	}
	return dialDaemon(ctx, socket)
}

// useDaemon routes every session opened from now on through the daemon and
// loads the desktop snapshot over the authenticated control plane.
func (a *App) useDaemon() {
	socket := a.socket()
	a.clearDaemonUnavailable()
	a.resumePhonePairing(socket)
	transport := newDaemonTransport(func(ctx context.Context) (*daemonClient, error) {
		return a.dialDaemonFor(ctx, socket)
	})
	a.daemon = transport
	a.runs.UseDaemon(transport)
	// Snapshot fetches run on a background goroutine and install on the UI
	// goroutine; restoreTabs starts afterwards and does its own background
	// reads, so no post callback ever waits on another post.
	ready := func() {
		go a.restoreTabs()
		a.restoreAgentTabs()
		a.refreshDaemonStatus(false)
		a.syncHostStates()
		a.syncLSPStates()
	}
	if a.agentRPC == nil {
		client, err := a.dialAgentFor(socket, func(ev protocol.Event) {
			a.post(func() {
				if isLocalDataEvent(ev) {
					a.applyLocalEventAsync(ev)
				} else {
					a.applyAgentEvent(ev)
				}
			})
		})
		if err == nil {
			client.SetOnState(func(connected bool) {
				a.post(func() {
					a.agentDisconnected = !connected
					if connected {
						a.clearDaemonUnavailable()
						a.reloadAsync(func() {
							go a.syncAgentTabsFrom(client, "")
							go a.probeDaemonChannels(client)
							a.refreshDaemonStatus(false)
							a.syncHostStates()
							a.syncLSPStates()
						})
					} else if a.daemon != nil || a.agentRPC != nil {
						a.markDaemonUnavailable(errors.New(t("与本地 Daemon 的连接已断开", "Lost connection to the local daemon")))
					}
				})
			})
			// After an instance change or a buffer overflow the snapshot must be
			// reloaded and the channel view restored from the new daemon.
			client.setOnResync(func(instanceChanged bool) {
				a.post(func() {
					if instanceChanged {
						a.resetRemoteHostMirrors()
					}
					a.reloadAsync(func() { go a.probeDaemonChannels(client); a.syncHostStates() })
				})
			})
			a.resetRemoteHostMirrors()
			a.agentRPC = client
			go a.sweepStaleAgentSessions(client)
			go a.probeDaemonChannels(client)
			a.reloadAsync(ready)
		} else {
			// The session channel came up but the event stream did not. Stay
			// honest and surface the diagnostics instead of showing an app
			// that silently lost live updates.
			a.post(func() {
				a.daemonStarting = false
				a.agentDisconnected = true
				a.markDaemonUnavailable(err)
			})
		}
	} else {
		a.reloadAsync(ready)
	}
}

// dialAgentFor opens the control-plane event stream, with a test hook for
// startup paths.
func (a *App) dialAgentFor(socket string, onEvent func(protocol.Event)) (*agentClient, error) {
	if a.agentDialHook != nil {
		return a.agentDialHook(socket, onEvent)
	}
	return dialAgentClient(socket, onEvent)
}

// socket is the daemon this window talks to.
func (a *App) socket() string {
	if a.daemonSocket != "" {
		return a.daemonSocket
	}
	return paths.DaemonSocket()
}

// launchDaemon starts this binary with --daemon when no daemon is running yet,
// and waits for its socket before adopting it.
func (a *App) launchDaemon() {
	binary, args := daemonCommand(a.socket())
	start := func() error {
		if a.daemonStartHook != nil {
			return a.daemonStartHook(a.socket())
		}
		if binary == "" {
			return errors.New(t("找不到 Daemon 可执行文件", "Daemon executable was not found"))
		}
		command := exec.Command(binary, args...)
		command.Env = os.Environ()
		if logFile := daemonLogFile(); logFile != nil {
			command.Stdout, command.Stderr = logFile, logFile
			defer logFile.Close()
		}
		detachProcess(command)
		return command.Start()
	}
	if err := start(); err != nil {
		a.daemonLaunchFailed(err)
		return
	}
	for range 20 {
		time.Sleep(150 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		client, err := a.dialDaemonFor(ctx, a.socket())
		cancel()
		if err != nil {
			continue
		}
		client.Close()
		// A concurrent older executable may have won the runtime lock.
		// Never attach to an unverified or second daemon after launch.
		if a.daemonProbeHook == nil {
			selected, running, err := a.chooseLocalDaemon()
			if err != nil {
				a.daemonLaunchFailed(err)
				return
			}
			if !running || selected != a.socket() {
				continue
			}
		}
		a.post(func() { a.useDaemon() })
		return
	}
	a.daemonLaunchFailed(errors.New(t("等待本地 Daemon 启动超时", "Timed out waiting for the local daemon to start")))
}

// daemonLaunchFailed parks the window in its offline diagnostic state.
func (a *App) daemonLaunchFailed(err error) {
	a.post(func() {
		a.daemonStarting = false
		a.agentDisconnected = true
		a.markDaemonUnavailable(err)
	})
}

// daemonLogPath returns the path where a daemon this app starts writes its diagnostics.
func daemonLogPath() string {
	dir, err := mygo.App.Path(mygo.PathLogs)
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "daemon.log")
}

// daemonLogFile is where a daemon this app starts writes its diagnostics.
func daemonLogFile() *os.File {
	path := daemonLogPath()
	if path == "" {
		return nil
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil
	}
	return file
}

// daemonCommand is this executable started as the daemon: one binary carries
// both halves, so there is nothing to look for beside it or on PATH.
func daemonCommand(socket string) (string, []string) {
	path, err := os.Executable()
	if err != nil {
		return "", nil
	}
	args := []string{"--daemon"}
	if socket != "" {
		args = append(args, "--socket", socket)
	}
	return path, args
}

func (a *App) terminalOptions() terminal.Options {
	v := a.settingsValues
	family := settingsString(v, "terminal", "fontName")
	if family == "" {
		family = defaultMonoFamily()
	}
	font := terminal.Font{
		// A list, not one family: the prompt glyphs and icons come from the
		// Nerd Fonts when the chosen family has no shape for them.
		Family:     monoFamilyChain(family),
		Size:       float32(settingsFloat(v, 13, "terminal", "fontSize")),
		LineHeight: float32(settingsFloat(v, 1.2, "terminal", "lineHeight")),
	}
	opts := terminal.Options{Font: font}
	opts.OpenLink = a.openTerminalLink
	// With no window there is no find bar to feed, and posting the readout
	// from inside a headless frame would take the render lock twice.
	if a.win != nil {
		opts.OnSearch = func(status terminal.SearchStatus) {
			a.post(func() {
				if status.Text == "" {
					a.findStatus = ""
					return
				}
				a.findStatus = fmt.Sprintf("%d/%d", status.Selected, status.Total)
			})
		}
	}
	// scrollbackLines is a line count in settings.json; the plugin takes bytes.
	// 1 KiB a line keeps the 10,000-line default at the plugin's own 10 MB.
	opts.Scrollback = settingsInt(v, 10000, "terminal", "scrollbackLines") * 1024
	cursor, blink := terminalCursorStyle(settingsString(v, "terminal", "cursorStyle"))
	opts.Cursor, opts.NoBlink = cursor, !blink
	light, dark := a.terminalThemePair()
	if a.palette.Dark {
		opts.Theme, opts.DarkTheme = dark, dark
	} else {
		opts.Theme, opts.DarkTheme = light, dark
	}
	return opts
}

// Reload reads settings, projects and the index.
func (a *App) Reload() {
	a.reload()
}

// applyLanguage re-reads the language preference: a switch in Settings must
// repaint the window without a restart.
func (a *App) applyLanguage() {
	setLanguageFromSetting(settingsString(a.settingsValues, "language"))
	syncPlatformLocale()
}

// reload reads settings, projects, workspace layout, diff notes and tabs from
// the local daemon. A failed read leaves the window in its offline diagnostic
// state; it never falls back to reading data files directly.
func (a *App) reload() {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	if err := a.loadLocalSnapshot(ctx); err != nil {
		a.markDaemonUnavailable(err)
		return
	}
	a.finishReload()
}

// reloadAsync fetches the desktop snapshot on a background goroutine and
// installs it on the UI goroutine in one post. onDone, when set, runs on the
// UI goroutine right after the snapshot is installed. The RPCs never run on
// the UI goroutine, so startup, reconnect and resync never freeze the window.
func (a *App) reloadAsync(onDone func()) {
	call := a.rpcFunc()
	if call == nil {
		a.daemonStarting = false
		a.markDaemonUnavailable(errLocalDaemonUnavailable)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
		snap, err := fetchLocalSnapshot(ctx, call)
		cancel()
		a.post(func() {
			if err != nil {
				a.daemonStarting = false
				a.markDaemonUnavailable(err)
				return
			}
			a.applyLocalSnapshot(snap)
			a.finishReload()
			a.daemonStarting = false
			if onDone != nil {
				onDone()
			}
		})
	}()
}

// finishReload applies the window-level state that follows a snapshot.
func (a *App) finishReload() {
	a.clearDaemonUnavailable()
	a.reconcileActiveProject()
	if !a.started {
		a.started = true
		a.applyStartupSettings()
		// The workspace a project was left in comes back only with a real
		// window: a headless render and every test start from Agent mode.
		a.restoreStartupWorkspace()
		if a.win != nil {
			a.openHome()
			a.refreshQuota("", false)
		}
	}
	a.ensureBlankTab()
}

// localSnapshot carries one consistent read of every desktop data class the
// daemon owns. Fetchers build it without touching App fields, so they may run
// on background goroutines; the caller applies it on the UI goroutine.
type localSnapshot struct {
	settings   map[string]any
	projects   []projects.Project
	workspaces workspace.States
	diffNotes  map[string][]diffNote
	tabs       map[string][]terminalTab
	vfs        map[string]protocol.VFSStatus
}

// fetchLocalSnapshot reads every desktop data class over the given control
// plane link. It never reads or writes App fields.
func fetchLocalSnapshot(ctx context.Context, call localRPCFunc) (localSnapshot, error) {
	var snap localSnapshot
	if call == nil {
		return snap, errLocalDaemonUnavailable
	}
	var settings localSettingsResult
	if err := call(ctx, protocol.MethodSettingsGet, map[string]any{}, &settings); err != nil {
		return snap, err
	}
	if settings.Settings == nil {
		settings.Settings = map[string]any{}
	}
	snap.settings = settings.Settings
	var projectsOut localProjectsResult
	if err := call(ctx, protocol.MethodProjectsList, map[string]any{}, &projectsOut); err != nil {
		return snap, err
	}
	list := projectsOut.Projects
	if list == nil {
		list = []projects.Project{}
	}
	sort.SliceStable(list, func(i, j int) bool {
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
	snap.projects = list
	var workspaceOut localWorkspaceResult
	if err := call(ctx, protocol.MethodWorkspaceGet, map[string]any{}, &workspaceOut); err != nil {
		return snap, err
	}
	if workspaceOut.Workspace == nil {
		workspaceOut.Workspace = workspace.States{}
	}
	snap.workspaces = workspaceOut.Workspace
	var notesOut struct {
		Notes map[string][]diffNote `json:"notes"`
	}
	if err := call(ctx, protocol.MethodDiffnotesList, map[string]any{}, &notesOut); err != nil {
		return snap, err
	}
	if notesOut.Notes == nil {
		notesOut.Notes = map[string][]diffNote{}
	}
	snap.diffNotes = notesOut.Notes
	var tabs localTabsResult
	if err := call(ctx, protocol.MethodTabsList, map[string]any{}, &tabs); err != nil {
		return snap, err
	}
	if tabs.Workspaces == nil {
		tabs.Workspaces = map[string][]terminalTab{}
	}
	snap.tabs = tabs.Workspaces
	// Shared-directory mounts are owned by the daemon; older fixtures may not
	// register vfs.list, so a failed read leaves the snapshot untouched.
	var vfsOut protocol.VFSListResult
	if err := call(ctx, protocol.MethodVFSList, map[string]any{}, &vfsOut); err == nil {
		snap.vfs = make(map[string]protocol.VFSStatus, len(vfsOut.Mounts))
		for _, st := range vfsOut.Mounts {
			if st.ProjectID != "" {
				snap.vfs[st.ProjectID] = st
			}
		}
	}
	return snap, nil
}

// applyLocalSnapshot installs a fetched snapshot on the UI goroutine.
func (a *App) applyLocalSnapshot(snap localSnapshot) {
	a.applySettingsValues(snap.settings)
	a.applyProjectsList(snap.projects)
	a.workspaces = snap.workspaces
	diffNotesMu.Lock()
	diffNotesByPath = snap.diffNotes
	diffNotesLoaded = true
	diffNotesMu.Unlock()
	a.tabsStrips = snap.tabs
	if snap.vfs != nil {
		a.applyVFSList(snap.vfs)
	}
}

// loadLocalSnapshot fetches every desktop data class from the daemon and
// installs it in one pass.
func (a *App) loadLocalSnapshot(ctx context.Context) error {
	snap, err := fetchLocalSnapshot(ctx, a.rpcFunc())
	if err != nil {
		return err
	}
	a.applyLocalSnapshot(snap)
	return nil
}

// applyLocalEventAsync refetches the data class a daemon event invalidates on
// a background goroutine and applies the result on the UI goroutine.
func (a *App) applyLocalEventAsync(ev protocol.Event) {
	if !isLocalDataEvent(ev) {
		return
	}
	if ev.Type == protocol.EventVFSStatusChanged {
		a.applyVFSStatusEvent(ev)
		return
	}
	call := a.rpcFunc()
	if call == nil {
		return
	}
	evType := ev.Type
	quotaHost := quotaEventHost(ev)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
		defer cancel()
		var apply func()
		switch evType {
		case protocol.EventSettingsChanged:
			var out localSettingsResult
			if err := call(ctx, protocol.MethodSettingsGet, map[string]any{}, &out); err != nil {
				a.post(func() { a.err = err.Error() })
				return
			}
			values := out.Settings
			if values == nil {
				values = map[string]any{}
			}
			apply = func() {
				a.applySettingsValues(values)
				a.refreshSettings()
			}
		case protocol.EventProjectsChanged:
			var out localProjectsResult
			if err := call(ctx, protocol.MethodProjectsList, map[string]any{}, &out); err != nil {
				a.post(func() { a.err = err.Error() })
				return
			}
			list := out.Projects
			apply = func() {
				a.applyProjectsList(list)
				a.reconcileActiveProject()
			}
		case protocol.EventWorkspaceChanged:
			revision, busy := a.workspaceWriter.version()
			if busy {
				return
			}
			var out localWorkspaceResult
			if err := call(ctx, protocol.MethodWorkspaceGet, map[string]any{}, &out); err != nil {
				a.post(func() { a.err = err.Error() })
				return
			}
			states := out.Workspace
			if states == nil {
				states = workspace.States{}
			}
			apply = func() {
				if a.workspaceWriter.current(revision) {
					a.workspaces = states
				}
			}
		case protocol.EventTabsChanged:
			var out localTabsResult
			if err := call(ctx, protocol.MethodTabsList, map[string]any{}, &out); err != nil {
				a.post(func() { a.err = err.Error() })
				return
			}
			strips := out.Workspaces
			if strips == nil {
				strips = map[string][]terminalTab{}
			}
			apply = func() { a.tabsStrips = strips }
		case protocol.EventDiffnotesChanged:
			var out struct {
				Notes map[string][]diffNote `json:"notes"`
			}
			if err := call(ctx, protocol.MethodDiffnotesList, map[string]any{}, &out); err != nil {
				a.post(func() { a.err = err.Error() })
				return
			}
			notes := out.Notes
			if notes == nil {
				notes = map[string][]diffNote{}
			}
			apply = func() {
				diffNotesMu.Lock()
				diffNotesByPath = notes
				diffNotesLoaded = true
				diffNotesMu.Unlock()
			}
		case protocol.EventQuotaChanged:
			var out quotaSnapshotResponse
			if err := call(ctx, protocol.MethodQuotaSnapshot, quotaSnapshotParams(quotaHost, false, true), &out); err != nil {
				a.post(func() { a.err = err.Error() })
				return
			}
			host := quotaHost
			apply = func() { a.applyQuotaResponse(host, out) }
		}
		if apply != nil {
			a.post(apply)
		}
	}()
}

// ensureBlankTab keeps one empty tab open, which is the window's blank page: the
// Swift app opens a session tab before anything runs in it.
func (a *App) ensureBlankTab() {
	if a.activeProject == "" {
		return
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		return
	}
	for _, tab := range a.mainTabs() {
		if tab.Term() == nil {
			return
		}
	}
	a.blankSeq++
	title := fmt.Sprintf("%s %d", t("新会话", "New session"), a.blankSeq)
	a.setActiveRun(a.runs.AddBlank(project.ID, project.Path, title).ID)
}

// dropBlankTabs removes the blank page once a session takes its place.
func (a *App) dropBlankTabs() {
	for _, tab := range a.mainTabs() {
		if tab.Term() == nil && (!tab.IsAgent() || tab.cover) {
			a.runs.Close(tab.ID)
		}
	}
}

// applyStartupSettings reads the preferences that decide what the first frame
// shows: the project to restore, the agent a session starts with, and whether
// the index is scanned at launch.
func (a *App) applyStartupSettings() {
	if settingsString(a.settingsValues, "launchBehavior") == "restoreLastProject" {
		if id := settingsString(a.settingsValues, "lastProjectID"); id != "" {
			if project, ok := a.project(id); ok && !a.machineUnavailable(project.Remote) {
				a.activeProject = id
			}
		}
	}
	if a.win != nil {
		a.ensureAgentsConfigured()
	}
	if settingsBool(a.settingsValues, true, "autoScan") && len(a.projectList) > 0 {
		go a.rescan()
	}
}

// ensureAgentsConfigured switches on the agents installed here when none has
// ever been on: a fresh install would otherwise start nothing.
func (a *App) ensureAgentsConfigured() {
	if settingsBool(a.settingsValues, false, "agentSetupOffered") {
		return
	}
	if len(enabledKindsIn(a.settingsValues)) > 0 {
		_ = a.saveSetting([]string{"agentSetupOffered"}, true)
		return
	}
	installed := a.installedAgents()
	if len(installed) == 0 {
		return
	}
	a.enableAgents(installed)
}

// enabledBuiltinKinds is the built-ins the user left on, in menu order.
func (a *App) enabledBuiltinKinds() []string {
	return enabledKindsIn(a.agentSettingsValues())
}

func enabledKindsIn(values map[string]any) []string {
	var kinds []string
	for _, kind := range launch.BuiltinKinds() {
		if agentEnabledIn(values, string(kind)) {
			kinds = append(kinds, string(kind))
		}
	}
	return kinds
}

// installedAgents is the built-ins whose executable resolves on this machine.
func (a *App) installedAgents() []string {
	paths, err := a.settingsAgentInstalls(a.settingsValues)
	if err != nil {
		return nil
	}
	var installed []string
	for _, kind := range launch.BuiltinKinds() {
		if paths[string(kind)] != "" {
			installed = append(installed, string(kind))
		}
	}
	return installed
}

// enableAgents switches these built-ins on and records that setup ran, so a
// later all-off choice is not mistaken for a fresh install.
func (a *App) enableAgents(kinds []string) {
	agents := a.settingsValues["agents"]
	for _, kind := range kinds {
		agents = settingsWithAgentField(map[string]any{"agents": agents}, kind, "isEnabled", true)
	}
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	values, err := a.patchSettingsValues(ctx, map[string]any{"agents": agents, "agentSetupOffered": true})
	if err != nil {
		a.err = err.Error()
		return
	}
	a.setSettingsValues(values)
}

// persistTabsIfChanged writes the open tabs when they differ from what was
// last written, so a switch is remembered without a write every second.
func (a *App) persistTabsIfChanged() {
	list := a.allMainTabs()
	var b strings.Builder
	for _, tab := range list {
		fmt.Fprintf(&b, "%s|%s|%s|%s|%t|%s;", tab.ID, tab.ProjectID, tab.WorkspacePath, tab.SessionID, tab.IsAgent(), tab.agentSession)
	}
	if sig := b.String(); sig != a.tabsSig {
		a.tabsSig = sig
		a.persistTabs()
		a.persistAgentTabs()
	}
}

// persistTabs writes the main window's tabs to terminal-tabs.json, grouped by
// the workspace each runs in as the file's shape requires.
func (a *App) persistTabs() {
	if !a.daemonAvailable() {
		return
	}
	want := map[string][]terminalTab{}
	order := 0
	for _, tab := range a.mainTabs() {
		if tab.IsAgent() || tab.remote != "" || !tab.shell {
			// ACP sessions resume through agent-tabs.json; only local shell
			// terminals persist in terminal-tabs.json.
			continue
		}
		workspace := tab.WorkspacePath
		if workspace == "" {
			if project, ok := a.project(tab.ProjectID); ok {
				workspace = project.Path
			}
		}
		if workspace == "" {
			continue
		}
		entry := terminalTab{
			ID:            tab.ID,
			ProjectID:     tab.ProjectID,
			WorkspacePath: workspace,
			Number:        order + 1,
			Order:         order,
			AgentKind:     tab.AgentKind,
		}
		if tab.SessionID != "" {
			id := tab.SessionID
			entry.SessionID = &id
		}
		if tab.daemonID != "" {
			id := tab.daemonID
			entry.DaemonSessionID = &id
		}
		want[workspace] = append(want[workspace], entry)
		order++
	}
	for workspace := range a.tabsStrips {
		if _, ok := want[workspace]; !ok {
			if err := a.daemonCallNow(protocol.MethodTabsRemoveWorkspace, map[string]any{"workspace": workspace}, nil); err != nil {
				a.err = t("保存标签失败：", "Could not save tabs: ") + err.Error()
				return
			}
		}
	}
	for workspace, list := range want {
		if err := a.daemonCallNow(protocol.MethodTabsSave, map[string]any{"workspace": workspace, "tabs": list}, nil); err != nil {
			a.err = t("保存标签失败：", "Could not save tabs: ") + err.Error()
			return
		}
	}
	a.tabsStrips = want
}

// restoreTabs reopens the conversations the last run had on screen: a tab
// without a session has nothing to resume, so it is not restored. Daemon reads
// run on a background goroutine and the tabs are installed in one UI callback;
// restoreTabs never waits on a nested post, so it is safe to start from the UI
// goroutine with go a.restoreTabs().
func (a *App) restoreTabs() {
	a.post(func() {
		if !a.daemonAvailable() || a.tabsRestored {
			return
		}
		a.tabsRestored = true
		call := a.rpcFunc()
		strips := a.tabsStrips
		daemon := a.daemon
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if strips == nil {
				var out localTabsResult
				if err := call(ctx, protocol.MethodTabsList, map[string]any{}, &out); err != nil {
					cancel()
					a.post(func() { a.tabsRestored = false })
					return
				}
				if out.Workspaces == nil {
					out.Workspaces = map[string][]terminalTab{}
				}
				strips = out.Workspaces
			}
			cancel()
			saved := make([]terminalTab, 0, 8)
			for _, list := range strips {
				saved = append(saved, list...)
			}
			sort.SliceStable(saved, func(i, j int) bool { return saved[i].Order < saved[j].Order })
			live := map[string]daemonSession{}
			if daemon != nil {
				liveCtx, liveCancel := context.WithTimeout(context.Background(), 2*time.Second)
				sessions, err := daemon.live(liveCtx)
				liveCancel()
				if err == nil {
					for _, session := range sessions {
						live[session.ID] = session
					}
				}
			}
			a.post(func() {
				a.tabsStrips = strips
				restored := 0
				for _, entry := range saved {
					if restored == 8 {
						break
					}
					if entry.DaemonSessionID == nil {
						continue
					}
					session, ok := live[*entry.DaemonSessionID]
					if !ok || (session.Agent != "" && session.Agent != "shell") {
						continue
					}
					project, found := a.project(entry.ProjectID)
					if !found {
						continue
					}
					spec := launch.Spec{WorkspacePath: entry.WorkspacePath}
					spec.Agent.Kind = "shell"
					if _, err := a.runs.Attach(*entry.DaemonSessionID, session.Title, spec,
						project.ID, "shell", "", "", "main"); err == nil {
						restored++
					}
				}
				if restored == 0 {
					return
				}
				a.dropBlankTabs()
				if tab := a.runs.Get(a.activeTab); tab == nil || tab.Term() == nil {
					for _, candidate := range a.runs.List() {
						if candidate.Term() != nil {
							a.setActiveRun(candidate.ID)
							break
						}
					}
				}
				a.persistTabs()
			})
		}()
	})
}

// sessionByID finds an indexed conversation, from what the rail loaded or from
// the index itself.
func (a *App) sessionByID(projectID, id string) (agentsession.AgentSession, bool) {
	for _, session := range a.sessions[projectID] {
		if session.ID == id {
			return session, true
		}
	}
	if !a.daemonAvailable() {
		return agentsession.AgentSession{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	list, err := a.listSessionsRPC(ctx, projectID)
	if err != nil {
		return agentsession.AgentSession{}, false
	}
	for _, session := range list {
		if session.ID == id {
			return session, true
		}
	}
	return agentsession.AgentSession{}, false
}

// sessionsOf returns the indexed sessions of a project, newest first, excluding
// channel member conversations and filtered to agents enabled in that project's
// settings scope.
func (a *App) sessionsOf(projectID string) []agentsession.AgentSession {
	raw := a.sessions[projectID]
	if len(raw) == 0 {
		return raw
	}
	var values map[string]any
	if p, ok := a.project(projectID); ok {
		values = a.settingsValuesForHost(p.Remote)
	}
	out := make([]agentsession.AgentSession, 0, len(raw))
	for _, s := range raw {
		if a.isChannelSession(s) {
			continue
		}
		if values != nil && s.Agent != "" && !agentEnabledIn(values, string(s.Agent)) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// toggleProject expands or collapses a project and loads its sessions once.
func (a *App) toggleProject(id string) {
	a.switchProject(id)
	a.expanded[id] = !a.expanded[id]
	if !a.expanded[id] {
		return
	}
	if a.sessions[id] == nil && !a.loading[id] {
		a.loadSessions(id)
	}
	a.scanOnce(id)
}

func (a *App) loadSessions(projectID string) {
	if p, ok := a.project(projectID); ok && a.machineUnavailable(p.Remote) {
		return
	}
	if a.loading == nil {
		a.loading = map[string]bool{}
	}
	if a.sessions == nil {
		a.sessions = map[string][]agentsession.AgentSession{}
	}
	if p, ok := a.project(projectID); ok && p.Remote != "" {
		// The cached history shows at once; the scan below refreshes it.
		if a.remoteCache != nil {
			if raw, ok := a.remoteCache.Peek("sessions", projectID); ok {
				var cached []agentsession.AgentSession
				if json.Unmarshal([]byte(raw), &cached) == nil && a.sessions[projectID] == nil {
					a.sessions[projectID] = cached
				}
			}
		}
		hydrate := a.sessions[projectID] == nil
		a.loading[projectID] = true
		go func() {
			if hydrate {
				if raw, ok := a.remoteCache.Get("sessions", projectID); ok {
					var cached []agentsession.AgentSession
					if json.Unmarshal([]byte(raw), &cached) == nil {
						a.post(func() {
							if a.loading[projectID] && a.sessions[projectID] == nil {
								a.sessions[projectID] = cached
							}
						})
					}
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var list []agentsession.AgentSession
			b, err := a.ensureRemoteBackend(p.Remote)
			if err == nil {
				var out struct {
					Sessions []agentsession.AgentSession `json:"sessions"`
				}
				if e := b.transport.rpc(ctx, protocol.MethodSessionsList, map[string]any{"project_id": projectID, "limit": 400}, &out); e == nil {
					list = out.Sessions
				} else {
					err = e
				}
			}
			if err == nil {
				if raw, merr := json.Marshal(list); merr == nil {
					a.remoteCache.Put("sessions", projectID, string(raw))
				}
			}
			a.post(func() {
				a.loading[projectID] = false
				if err != nil {
					a.err = err.Error()
					return
				}
				a.sessions[projectID] = list
			})
		}()
		return
	}
	if !a.daemonAvailable() {
		return
	}
	a.loading[projectID] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		list, err := a.listSessionsRPC(ctx, projectID)
		a.post(func() {
			a.loading[projectID] = false
			if err != nil {
				a.err = err.Error()
				return
			}
			a.sessions[projectID] = list
		})
	}()
}

func (a *App) project(id string) (projects.Project, bool) {
	for _, p := range a.projectList {
		if p.ID == id {
			return p, true
		}
	}
	return projects.Project{}, false
}

// archiveSession hides a conversation from the rail for good: the index keeps
// the row out of the next scan too.
func (a *App) archiveSession(project projects.Project, session agentsession.AgentSession) {
	if project.Remote == "" && !a.daemonAvailable() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var err error
		if project.Remote != "" {
			// The remote rail reads the daemon's index; archiving in the local
			// one would hide nothing there and reload the rail from an empty
			// local scan.
			var b *remoteBackend
			b, err = a.ensureRemoteBackend(project.Remote)
			if err == nil {
				var out map[string]any
				err = b.transport.rpc(ctx, protocol.MethodSessionsArchive, map[string]any{
					"project_id": project.ID, "id": session.ID,
					"stable_identity": session.StableIdentity(),
				}, &out)
			}
		} else {
			err = a.archiveSessionRPC(ctx, project, session)
		}
		a.post(func() {
			if err != nil {
				a.err = t("归档失败：", "Could not archive: ") + err.Error()
				return
			}
			a.status = t("已归档", "Archived")
			a.loadSessions(project.ID)
		})
	}()
}

// openSession resumes an indexed conversation in a new tab.
// runningTabForSession is the main window's live tab showing conversation id,
// if any: a transcript resumed twice would run two agents over one history.
func (a *App) runningTabForSession(projectID, sessionID string) *Tab {
	if sessionID == "" {
		return nil
	}
	for _, tab := range a.runs.List() {
		if !tab.matchesSession(sessionID) || !tabOnSurface(tab, "main") {
			continue
		}
		if projectID != "" && tab.ProjectID != projectID {
			continue
		}
		if exited, _ := tab.Exited(); exited {
			continue
		}
		return tab
	}
	return nil
}

func (a *App) openSession(p projects.Project, s agentsession.AgentSession) {
	if a.machineUnavailable(p.Remote) {
		return
	}
	a.revealSession(p.ID)
	// One transcript never runs twice: a conversation already live in a tab is
	// that tab, so asking for it again focuses it instead of starting a second
	// agent over the same history. The rail draws the row it belongs to.
	if tab := a.runningTabForSession(p.ID, s.ID); tab != nil {
		a.setActiveRun(tab.ID)
		a.activeProject = tab.ProjectID
		return
	}
	// A DSH conversation another process is writing cannot be resumed here:
	// the first write would fail on its lease. Refuse the click with the reason
	// instead of opening a tab that cannot work.
	if p.Remote == "" && a.sessionLeaseHeldNow(s) {
		a.err = leaseRefusal()
		return
	}
	// Reopen in the directory the session actually ran in (a worktree or a
	// subdirectory): providers refuse a load from any other cwd.
	dir := p.Path
	if cwd := s.RawMeta["cwd"]; cwd != "" {
		dir = cwd
	}
	a.startACPSession(p, launch.Kind(s.Agent), dir, "", s.ID, false)
}

// newSession starts a fresh conversation for a project; an empty prompt opens
// the blank cover page so the user can pick agent, model and permissions.
func (a *App) newSession(p projects.Project, prompt string) {
	a.revealSession(p.ID)
	kind := launch.Kind(a.draftAgentKind())
	if kind == "" {
		kind = launch.Claude
	}
	if strings.TrimSpace(prompt) == "" {
		a.openBlankPage(p)
		return
	}
	a.newSessionWith(p, kind, a.draftWorkspace, prompt)
}

// openBlankPage focuses the window's blank page: the new-session buttons land
// on the cover, which pre-starts the chosen agent behind it instead of
// opening a conversation straight away.
func (a *App) openBlankPage(p projects.Project) {
	a.activeProject = p.ID
	for _, tab := range a.mainTabs() {
		if tab.ProjectID == p.ID && tab.Term() == nil && (!tab.IsAgent() || tab.cover) {
			a.setActiveRun(tab.ID)
			return
		}
	}
	a.addBlankPage(p)
}

func (a *App) addBlankPage(p projects.Project) {
	a.blankSeq++
	title := fmt.Sprintf("%s %d", t("新会话", "New session"), a.blankSeq)
	a.setActiveRun(a.runs.AddBlank(p.ID, p.Path, title).ID)
}

// newSessionWith starts an ACP agent in one project, optionally in a worktree.
func (a *App) newSessionWith(p projects.Project, kind launch.Kind, directory, prompt string) {
	a.startACPSession(p, kind, directory, prompt, "", false)
}

// scannedTitle is the name the rail computed for a session id, empty when the
// scan has no titled record for it (a fresh or not-yet-scanned session).
func scannedTitle(sessions []agentsession.AgentSession, id string) string {
	if id == "" {
		return ""
	}
	for _, s := range sessions {
		if s.ID == id {
			return strings.TrimSpace(s.Title)
		}
	}
	return ""
}

func fallback(sessionID, prompt, agentName string) string {
	if s := strings.TrimSpace(prompt); s != "" {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[:i]
		}
		if len(s) > 48 {
			s = s[:48] + "…"
		}
		return s
	}
	if sessionID != "" {
		if len(sessionID) > 8 {
			return agentName + " · " + sessionID[:8]
		}
		return agentName + " · " + sessionID
	}
	return t("新会话 · ", "New Session · ") + agentName
}

// openShell starts a login shell in dir, with no agent in front of it.
func (a *App) openShell(dir string) {
	tab, err := a.runs.OpenShell(dir)
	if err != nil {
		a.err = err.Error()
		return
	}
	a.setActiveRun(tab.ID)
	// A shell is a session: show it where sessions live.
	a.switchMode(workspace.Agent)
}

// toggleRail folds or opens the drawer beside the activity rail.
func (a *App) toggleRail() { a.railCollapsed = !a.railCollapsed; a.refreshModel() }

// ExpandForRender opens a project by name and waits for its scan, for the
// headless render harness.
func (a *App) ExpandForRender(name string) bool {
	for _, project := range a.projectList {
		if project.Name == name {
			a.activeProject = project.ID
			a.expanded["p:"+project.ID] = true
			a.loadSessions(project.ID)
			a.scanProject(project)
			return true
		}
	}
	return false
}

// SetDockFaceForRender picks a dock face, for the headless harness.
func (a *App) SetDockFaceForRender(face int) { a.dockFace = face }

// SetModeForRender switches the work mode without a window, for the headless
// harness: the code and Git screenshots need their mode.
func (a *App) SetModeForRender(mode int) {
	a.activeMode = workspace.Mode(mode)
	a.dockFace = a.modeFace[mode]
	a.ensureModeState()
}

// SetGitPaneForRender picks the Git rail's sub-page, for the headless harness:
// the history and branches screenshots need their pane.
func (a *App) SetGitPaneForRender(pane int) {
	a.gitPane = pane
	if a.workbench != nil {
		switch pane {
		case 2:
			a.workbench.mainView = wbViewBranches
		default:
			a.workbench.mainView = wbViewLog
		}
	}
}

// ClosePaletteForRender closes the palette, for the headless harness.
func (a *App) ClosePaletteForRender() { a.setPaletteOpen(false) }

// AttachWindow gives the view the window it draws into.
func (a *App) AttachWindow(window *mygo.Window) { a.window = window }

// ForceLanguageForRender switches the interface language, for the headless
// harness: the English screenshots are how the translation is checked.
func (a *App) ForceLanguageForRender(language string) { setUILanguage(language) }

// ForceLightForRender pins the light palette, for the headless harness.
func (a *App) ForceLightForRender() {
	a.appearance = "light"
	a.palette = Light()
}

// ForceDarkForRender pins the dark palette, for the headless harness.
func (a *App) ForceDarkForRender() {
	a.appearance = "dark"
	a.palette = Dark()
}

// SelectProjectForRender focuses a project by name, for the headless harness.
func (a *App) SelectProjectForRender(name string) bool {
	for _, pr := range a.projectList {
		if pr.Name == name {
			a.activeProject = pr.ID
			a.expanded[pr.ID] = true
			a.loadSessions(pr.ID)
			return true
		}
	}
	return false
}

// OpenFileForRender opens one project file in the reader, for the headless harness.
func (a *App) OpenFileForRender(path string) { a.openPreview(a.activeProject, path) }

// OpenFindForRender shows the terminal find bar, for the headless harness.
func (a *App) OpenFindForRender(query string) {
	a.findOpen = true
	a.findQuery = query
	if tab := a.runs.Get(a.activeTab); tab != nil && tab.Term() != nil {
		tab.Term().Search(query)
	}
}

// OpenWorktreeGroupForRender opens the group sheet on the active project, for
// the headless harness.
func (a *App) OpenWorktreeGroupForRender() bool {
	project, ok := a.project(a.activeProject)
	if !ok {
		return false
	}
	a.openWorktreeGroupDialog(project)
	return groupForm.open
}

// CloseWorktreeGroupForRender closes the group sheet, for the headless harness.
func (a *App) CloseWorktreeGroupForRender() { groupForm = worktreeGroupForm{} }

// SeedAttachmentsForRender puts files on the composer, for the headless harness.
func (a *App) SeedAttachmentsForRender(paths ...string) {
	a.draftAttachments = append([]string(nil), paths...)
}

// ClearAttachmentsForRender empties the composer's attachments.
func (a *App) ClearAttachmentsForRender() { a.draftAttachments = nil; a.draftImages = nil }

// OpenSettingsForRender opens the settings sheet, for the headless harness.
func (a *App) OpenSettingsForRender() { a.settingsOpen = true }

// CloseSettingsForRender closes the settings sheet, for the headless harness.
func (a *App) CloseSettingsForRender() { a.settingsOpen = false }

// OpenSettingsPageForRender opens one settings page, for the headless harness.
func (a *App) OpenSettingsPageForRender(page int) {
	a.settingsOpen = true
	a.settingsPage = page
}

// OpenSettingsPageByKeyForRender opens the page with key, for the headless
// harness: the page's index is an implementation detail the script should not
// repeat.
func (a *App) OpenSettingsPageByKeyForRender(key string) {
	a.OpenSettingsPageForRender(settingsPageIndex(key))
}

// ShowReaderSourceForRender shows a Markdown note's source rather than its
// page, for the headless harness: the editor screenshots need the editor.
func (a *App) ShowReaderSourceForRender() { a.previewMarkdownPreview = false }

// SetEditorSettingsForRender overrides keys of the editor group, for the
// headless harness: the reader screenshots then show what the settings page
// changes. Like the page, it writes nothing to disk.
func (a *App) SetEditorSettingsForRender(values map[string]any) {
	group, _ := a.settingsValues["editor"].(map[string]any)
	merged := make(map[string]any, len(group)+len(values))
	for key, value := range group {
		merged[key] = value
	}
	for key, value := range values {
		merged[key] = value
	}
	next := make(map[string]any, len(a.settingsValues)+1)
	for key, value := range a.settingsValues {
		next[key] = value
	}
	next["editor"] = merged
	a.setSettingsValues(next)
}

// OpenPaletteForRender opens the command palette, for the headless harness.
func (a *App) OpenPaletteForRender() {
	a.paletteOpen = true
	a.paletteQuery = "Code"
}

// OpenFirstDiffForRender opens the first changed file's patch, for the
// headless render harness.
func (a *App) OpenFirstDiffForRender() bool {
	data := a.panelsFor(a.activeProject)
	if len(data.changes) == 0 {
		return false
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		return false
	}
	a.openDiff(project, data.changes[0])
	return true
}

// OpenFirstFileForRender opens the first project file in the reader, for the
// headless render harness.
func (a *App) OpenFirstFileForRender() bool {
	data := a.panelsFor(a.activeProject)
	for _, path := range data.files {
		if strings.HasSuffix(path, ".md") || strings.HasSuffix(path, ".go") {
			a.openPreview(a.activeProject, path)
			return true
		}
	}
	if len(data.files) > 0 {
		a.openPreview(a.activeProject, data.files[0])
		return true
	}
	if root := data.lazy[""]; len(root) > 0 {
		for _, entry := range root {
			if !entry.Dir && (strings.HasSuffix(entry.Name, ".md") || strings.HasSuffix(entry.Name, ".go")) {
				a.openPreview(a.activeProject, entry.Name)
				return true
			}
		}
		for _, entry := range root {
			if !entry.Dir {
				a.openPreview(a.activeProject, entry.Name)
				return true
			}
		}
	}
	return false
}

// CloseReaderTabsForRender empties the reader's tabs, for the headless render
// harness: a frame of open files leaves none for the frames after it.
func (a *App) CloseReaderTabsForRender() { a.closeAllReaderTabs() }

// CloseLastReaderTabForRender closes every file the way ⌘W does, so the
// harness can show the blank page that stays after the last tab.
func (a *App) CloseLastReaderTabForRender() {
	for a.readerActive != nil {
		a.closeReaderTab(a.readerActive)
	}
}

// OpenShellForRender opens a shell tab, for the headless render harness.
func (a *App) OpenShellForRender(dir string) { a.openShell(dir) }

// openTerminalLink opens a path printed in the terminal in the reader; URLs and
// paths outside the project go to the system.
func (a *App) openTerminalLink(link string) bool {
	if strings.Contains(link, "://") || strings.HasPrefix(link, "mailto:") {
		return false
	}
	project, ok := a.project(a.activeProject)
	if !ok {
		return false
	}
	path, line := splitLineAndColumn(link)
	if path == "" {
		return false
	}
	if project.Remote != "" {
		clean := pathpkg.Clean(path)
		if !strings.HasPrefix(clean, "/") {
			clean = pathpkg.Join(pathpkg.Clean(project.Path), clean)
		}
		base := pathpkg.Clean(project.Path)
		if !strings.HasPrefix(clean, base+"/") {
			return false
		}
		relative := strings.TrimPrefix(clean, base+"/")
		if relative == "" || relative == "." || strings.HasPrefix(relative, "..") {
			return false
		}
		if !strings.Contains(relative, "/") && pathpkg.Ext(relative) == "" {
			return false
		}
		a.post(func() { a.openPreviewAt(project.ID, relative, line) })
		return true
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(project.Path, path)
	}
	relative, err := filepath.Rel(project.Path, path)
	if err != nil || strings.HasPrefix(relative, "..") {
		return false
	}
	info, err := a.localInfo(path)
	if err != nil || info.Dir {
		return false
	}
	a.post(func() { a.openPreviewAt(project.ID, relative, line) })
	return true
}

// splitLineAndColumn removes the ":12:3" suffix editors and shell tools print,
// and returns the line it named: the outermost number, as in file:line:col.
func splitLineAndColumn(link string) (string, int) {
	if !strings.Contains(link, ":") {
		return link, 0
	}
	parts := strings.Split(link, ":")
	var numbers []int
	for len(parts) > 1 {
		last := parts[len(parts)-1]
		if last == "" || strings.Trim(last, "0123456789") != "" {
			break
		}
		n, err := strconv.Atoi(last)
		if err != nil {
			break
		}
		numbers = append(numbers, n)
		parts = parts[:len(parts)-1]
	}
	line := 0
	if len(numbers) > 0 {
		line = numbers[len(numbers)-1]
	}
	return strings.Join(parts, ":"), line
}

// tabShortcuts selects a tab by ⌘⌥number: plain ⌘1..3 belongs to the modes.
func (a *App) tabShortcuts() {
	keys := []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
	for i, key := range keys {
		ui.Shortcut(ui.Cmd|ui.Alt, key, func() {
			// Background tabs may have closed since the window mounted.
			tabs := a.mainTabs()
			if a.mode() == workspace.Code {
				tabs = a.editorTabs()
			}
			index := i
			if key == ui.Key9 {
				index = len(tabs) - 1
			}
			if index >= 0 && index < len(tabs) {
				a.setActiveRun(tabs[index].ID)
			}
		})
	}
}

// syncWindowTitle shows outstanding attention in the title bar.
func (a *App) syncWindowTitle() {
	if a.win == nil {
		return
	}
	title := Name
	if count := a.runs.AttentionCount(); count > 0 {
		title = fmt.Sprintf("(%d) %s", count, Name)
	}
	if title != a.windowTitle {
		a.windowTitle = title
		a.win.SetTitle(title)
	}
}

// bindUIContext associates the current UI context with this App so background
// callbacks posted via App.post run on the UI goroutine instead of mutating
// signals directly from worker goroutines.
func (a *App) bindUIContext() {
	c := ui.Current()
	if c == nil {
		return
	}
	a.modelCtxMu.Lock()
	changed := a.modelContext != c
	if changed {
		a.modelContext = c
	}
	a.modelCtxMu.Unlock()
	if changed {
		ui.OnCleanup(func() {
			a.modelCtxMu.Lock()
			if a.modelContext == c {
				a.modelContext = nil
			}
			a.modelCtxMu.Unlock()
		})
	}
}

// View builds the window.
func (a *App) View() {
	c := ui.Current()
	a.bindUIContext()
	a.applyWindowTheme(c)
	a.closeConfirm()
	a.quitDialogView(false)
	// Remount the workspace and its scoped shortcuts only on navigation or theme changes.
	type route struct {
		mode         workspace.Mode
		project, tab string
		appearance   string
		dark         bool
		remote       string
		offline      bool
		starting     bool
		brandSplash  bool
	}
	current := func() route {
		dark := a.palette.Dark
		if a.appearance == "system" {
			// Polled before layout; the theme getter itself is reactive for styles.
			dark = ui.Untrack(func() bool { return c.Theme().Dark })
		}
		return route{a.mode(), a.activeProject, a.activeTab, a.appearance, dark, a.remoteUIKey(), a.daemonUnavailable, a.daemonStarting, a.showBrandSplash()}
	}
	watchModel(a, current, func(v route) {
		a.applyWindowTheme(c)
		if a.appearance == "system" {
			v.dark = ui.Untrack(func() bool { return c.Theme().Dark })
		}
		a.workspaceView(v.dark)
	})
}

// applyWindowTheme publishes the current palette to the window's reactive theme.
func (a *App) applyWindowTheme(c *ui.Context) {
	if a.appearance == "system" {
		light, dark := PaletteFor("system", false), PaletteFor("system", true)
		lt, dt := a.terminalThemePair()
		if lt != nil {
			light = light.onGround(lt.Background)
		}
		if dt != nil {
			dark = dark.onGround(dt.Background)
		}
		c.SetThemes(light.Theme(), dark.Theme())
	} else {
		c.SetTheme(a.palette.Theme())
	}
}

func (a *App) workspaceView(dark bool) {
	if a.win == nil {
		a.stateMu.Lock()
		defer a.stateMu.Unlock()
	}
	if a.appearance == "system" && dark != a.systemDark {
		a.systemDark = dark
		a.palette = PaletteFor("system", dark).onGround(a.terminalGround())
	}
	a.tabShortcuts()
	// ⌘1/2/3/4 switch modes; no menu item carries them, so answering here is
	// the only answer. ⌘B folds the drawer -- while the editor has focus its
	// own ⌘B binding (go to definition) consumes the chord first.
	for i, key := range []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4} {
		ui.Shortcut(ui.Cmd, key, func() {
			a.navigate(railModes[i])
		})
	}
	ui.Shortcut(ui.Cmd, ui.KeyB, func() {
		a.toggleRail()
	})
	switch a.mode() {
	case workspace.Git:
		ui.Shortcut(ui.Cmd, ui.KeyR, func() {
			a.refreshWorkbench()
		})
		ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyK, func() {
			a.ensureWorkbench()
			a.openWBPushModal(nil)
		})
		ui.Shortcut(ui.Cmd, ui.KeyT, func() {
			a.ensureWorkbench()
			a.openWBUpdateModal()
		})
		ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEnter, func() {
			a.ensureWorkbench()
			a.wbOpenReview()
		})
		ui.Shortcut(ui.Cmd, ui.KeyEnter, func() {
			a.ensureWorkbench()
			a.wbOpenReview()
		})

	case workspace.Code:
		ui.Shortcut(ui.Cmd, ui.KeyL, func() {
			a.quoteEditor(a.readerActive)
		})
		ui.Shortcut(ui.Cmd, ui.KeyI, func() {
			a.openInlineEdit()
		})
		ui.Shortcut(ui.Cmd, ui.KeyPeriod, func() {
			a.openQuickFixes()
		})
		ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyO, func() {
			a.openDocumentSymbols()
		})
		ui.Shortcut(ui.Cmd, ui.KeyT, func() {
			a.openWorkspaceSymbols()
		})
		ui.Shortcut(ui.Cmd, ui.KeyR, func() {
			if project, ok := a.project(a.activeProject); ok {
				a.refreshPanels(project)
			}
		})
	case workspace.Channels:
		if _, top, ok := a.activeTopic(); ok && strings.TrimSpace(*a.channels.draftPtr(top.ID)) == "" {
			ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEnter, func() {
				a.channelQuickApproveActive("allow_always")
			})
			ui.Shortcut(ui.Cmd, ui.KeyEnter, func() {
				a.channelQuickApproveActive("allow_once")
			})
			ui.Shortcut(ui.Cmd, ui.KeyBackspace, func() {
				a.channelQuickApproveActive("reject")
			})

		}
	}
	// Diff file-chain navigation (⌘⌥← / ⌘⌥→) whenever a diff tab or preview diff is visible.
	watchUI(a.diffChainActive, func(active bool) {
		if !active {
			return
		}
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyLeft, func() {
			a.stepDiffChain(-1)
		})
		ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyRight, func() {
			a.stepDiffChain(1)
		})
	})
	if a.returnTo.active {
		ui.Shortcut(ui.Cmd, ui.KeyBracketLeft, func() {
			a.returnFromAnchor()
		})
	}
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyBracketRight, func() {
		a.jumpToPendingApproval(1)
	})
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyBracketLeft, func() {
		a.jumpToPendingApproval(-1)
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		if st := a.pairingUI; st != nil && st.open && !st.settingsOwner {
			a.closePairingPopover()
			return
		}
		if a.daemonUI != nil && a.daemonUI.open {
			a.daemonUI.open = false
			a.daemonUI.confirmRestart = false
			return
		}
		if a.quota != nil && a.quota.open {
			if a.quota.editing {
				a.quota.editing = false
			} else {
				a.quota.open = false
			}
		}
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		if a.mode() == workspace.Channels && a.channels != nil && !a.channels.findOpen && a.channels.findHighlight {
			a.closeChannelFind()
			return
		}
		if tab := a.activeExpandedInspectorTab(); tab != nil {
			tab.agentInspectorExpanded = false
		}
	})
	if !a.platformReady {
		ui.Shortcut(ui.Cmd, ui.KeyW, func() {
			a.closeFrontTab()
		})
	}
	ui.Shortcut(ui.Cmd, ui.KeyF, func() {
		if a.mode() == workspace.Code {
			if state := a.readerFindState(); state != nil {
				// While a file is open, Cmd+F searches it, as in any editor.
				state.Run(editor.Find)
			}
		} else if a.mode() == workspace.Channels {
			a.openChannelFind()
		} else if tab := a.runs.Get(a.activeTab); tab != nil && tab.IsAgent() && !tab.cover && a.frontKind() == "run" {
			tab.agentFindOpen = !tab.agentFindOpen
			if !tab.agentFindOpen {
				tab.agentFindQuery = ""
				tab.agentFindMatches = nil
				tab.agentFindIdx = 0
			}
		} else if a.mode() == workspace.Agent {
			a.findOpen = !a.findOpen
			if !a.findOpen {
				a.closeFind(a.runs.Get(a.activeTab))
			}
		}
	})
	// With the menu bar installed these chords belong to its items: answering
	// them here too would toggle twice for one press.
	if !a.platformReady {
		ui.Shortcut(ui.Cmd, ui.KeyBackslash, func() {
			a.toggleRail()
		})
	}
	// Code-group editor chords stay scoped to Code mode so they never fire
	// against a background reader tab while working in Agent or Git.
	ui.Shortcut(ui.Cmd, ui.KeyS, func() {
		if a.mode() != workspace.Code || a.previewPath == "" {
			return
		}
		a.savePreview()
	})
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyL, func() {
		if a.mode() != workspace.Code || a.previewPath == "" {
			return
		}
		a.formatPreview()
	})
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyO, func() {
		if a.mode() != workspace.Code || a.previewPath == "" {
			return
		}
		a.organizeImportsPreview()
	})
	ui.Shortcut(ui.Shift, ui.KeyF6, func() {
		if a.mode() != workspace.Code || a.previewPath == "" {
			return
		}
		a.beginSymbolRename()
	})
	ui.Shortcut(ui.Alt, ui.KeyF7, func() {
		if a.mode() != workspace.Code || a.previewPath == "" {
			return
		}
		a.findUsages()
	})
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyLeft, func() {
		if a.mode() != workspace.Code || a.previewPath == "" {
			return
		}
		a.navigateBack()
	})
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyRight, func() {
		if a.mode() != workspace.Code || a.previewPath == "" {
			return
		}
		a.navigateForward()
	})
	ui.Shortcut(ui.Cmd, ui.KeyEscape, func() {
		if !a.findOpen {
			return
		}
		a.closeFind(a.runs.Get(a.activeTab))
	})
	if !a.platformReady {
		ui.Shortcut(ui.Cmd, ui.KeyK, func() {
			a.openNavigationPalette()
		})
	}
	ui.Shortcut(ui.Alt|ui.Cmd, ui.KeyK, func() { a.setPaletteOpen(!a.paletteOpen) })
	ui.Shortcut(ui.Shift|ui.Cmd, ui.KeyG, func() {
		a.switchMode(workspace.Git)
	})
	// The window sits on one unified atmospheric backdrop: the activity rail
	// sits directly on the backdrop, while the sidebar drawer and the
	// workspace+dock card float above it with matching rounded corners.
	ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(a.windowGround()), style.Align(style.Stretch)).Draw(func(p *ui.Painter, r ui.Rect) { a.drawWindowBackdrop(p, r) }).
		Children(func() {
			a.workspaceBody()
		})
	a.projectDialogs()
	a.projectPickerDialog()
	a.studioWorktreeDialog()
	a.desktopActionSheetOverlay()
	a.remotePasswordModal()
	a.settingsOverlay()
	a.paletteOverlay()
	a.daemonPopover()
	a.quotaPopover()
	a.pairingPopover()
	a.bgTasksOverlay()
	a.imagePreviewDialog()
	a.filePickDialog()
	a.lspInstallDialog()
	a.usagesDialog()
	a.renameSymbolDialog()
	a.quickFixDialog()
	a.signatureHelpPopover()
	a.symbolsDialog()
	a.inlineEditDialog()
	a.gutterMenu()
	a.folderPanel()
	a.lspServersPanel()
	a.dockDialogs()
	a.wbAllModals()
	a.channelsModals()
	a.channelPolicyModals()
	a.syncWindowTitle()
	a.refreshAgentPulseFlag()

	a.appNotifications()
}

// errorToasts turns the pending error line into a toast and draws the window's
// toasts (without approval snackbars, for the separate settings window).
func (a *App) errorToasts() { a.windowNotifications(false) }

// appNotifications draws the main window's unified notification layer:
// ordinary alerts float top-right, pending approvals snackbar bottom-right.
func (a *App) appNotifications() { a.windowNotifications(true) }

// windowNotifications turns the pending error line into a toast and draws the
// window's toasts. The viewport lets the pointer through, so the page stays
// clickable while a notification shows, and ordinary toasts leave on their own
// timer instead of waiting for a close click.
// notifyToast queues a top-right notification rendered by windowNotifications.
func (a *App) notifyToast(toast ui.Toast) {
	if toast.Type == "error" {
		a.recordBgEvent(bgEventError, t("系统", "System"), toast.Title, toast.Description)
	}
	a.pendingToasts = append(a.pendingToasts, toast)
	a.toastSeq++
}

// notifyProgressToast shows a persistent spinning toast until replaced with the
// same ID (success/error) or closed via dismissToast.
func (a *App) notifyProgressToast(id, title, desc string) {
	a.notifyToast(ui.Toast{ID: id, Title: title, Description: desc, Type: "loading", Timeout: -1})
}

// dismissToast closes an active toast by ID on the next notification frame.
func (a *App) dismissToast(id string) {
	if id == "" {
		return
	}
	a.pendingDismissToasts = append(a.pendingDismissToasts, id)
	a.toastSeq++
}

func (a *App) windowNotifications(approvals bool) {
	watchUI(func() string {
		var b strings.Builder
		b.WriteString(a.err)
		fmt.Fprintf(&b, "|t:%d", a.toastSeq)
		b.WriteByte(0)
		if approvals {
			fmt.Fprintf(&b, "%v:%s:%v", a.mode(), a.activeTab, a.showsAgent())
			tabs, _ := a.pendingApprovalSummary()
			for _, ot := range tabs {
				fmt.Fprintf(&b, "|%s:%v:%d:%v:%d:%s", ot.ID, ot.agentRequest != nil, ot.agentRequestPending, ot.agentElicit != nil, ot.agentElicitPending, ot.agentStatus)
			}
		}
		return b.String()
	}, func(string) { a.windowNotificationsView(approvals) })
}

func (a *App) windowNotificationsView(approvals bool) {
	c := ui.Current()
	if a.err != "" {
		msg := a.err
		a.err = ""
		title, desc := t("出错了", "Something went wrong"), msg
		if head, rest, ok := strings.Cut(msg, "："); ok && head != "" && len(head) <= 40 {
			title, desc = head, strings.TrimSpace(rest)
		} else if head, rest, ok := strings.Cut(msg, ": "); ok && head != "" && len(head) <= 40 {
			title, desc = head, strings.TrimSpace(rest)
		}
		c.AddToast(ui.Toast{ID: "app-error", Title: title, Description: desc, Type: "error", Timeout: 8 * time.Second})
		a.recordBgEvent(bgEventError, t("系统", "System"), title, desc)
		if a.window != nil || a.currentModelContext() != nil {
			ui.AfterFrame(a.refreshModel)
		}
	}
	if len(a.pendingDismissToasts) > 0 {
		dismiss := a.pendingDismissToasts
		a.pendingDismissToasts = nil
		for _, id := range dismiss {
			c.CloseToast(id)
		}
	}
	if len(a.pendingToasts) > 0 {
		batch := a.pendingToasts
		a.pendingToasts = nil
		for _, ts := range batch {
			c.AddToast(ts)
		}
	}
	p := a.palette
	ui.ToastViewportBase(func(viewport ui.Element) {
		viewport.Style(style.Padding(16), style.Justify(style.Start), style.Align(style.End), style.Gap(8)).PassThrough(true)
	}, func(tb ui.ToastParts) {
		ts := tb.Toast
		ink, icon := p.Brand, "note"
		switch ts.Type {
		case "success":
			ink, icon = p.Green, "check"
		case "error":
			ink, icon = p.Red, "alert"
		}
		bg := p.Surface
		shadow := style.Shadow(
			style.BoxShadow{Y: 8, Blur: 24, Color: hexa(0x181B22, 0.12)},
			style.BoxShadow{Y: 2, Blur: 6, Color: hexa(0x181B22, 0.06)},
		)
		if p.Dark {
			bg = p.PopoverGround
			shadow = style.Shadow(style.BoxShadow{Y: 10, Blur: 28, Color: hexa(0x000000, 0.45)})
		}
		align := style.Center
		if ts.Description != "" {
			align = style.Start
		}
		loading := ts.Type == "loading"
		tb.Root.Style(style.Direction(style.Horizontal), style.Gap(10), style.Padding(10, 12), style.Radius(12), style.MinWidth(240), style.MaxWidth(380), style.Background(bg), shadow, style.Align(align)).Children(func() {
			ui.Row().Style(style.Width(24), style.Height(24), style.Radius(7), style.Justify(style.Center), style.Align(style.Center), style.Background(mixColor(bg, ink, 0.14))).Children(func() {
				if loading {
					ui.Spinner().Style(style.FontSize(12), style.TextColor(p.Brand))
				} else if svg := Chrome(icon); svg != nil {
					ui.Icon(svg).Style(style.Width(12), style.Height(12), style.TextColor(ink))
				}
			})
			ui.Column().Style(style.Grow(1), style.Gap(2)).Children(func() {
				ui.Text(ts.Title).Style(style.FontSize(12), style.FontWeight(600), style.TextColor(p.Ink))
				if ts.Description != "" {
					ui.Text(ts.Description).Style(style.FontSize(11), style.TextColor(p.Muted), style.MaxLines(4))
				}
			})
			if !loading {
				tb.CloseButton().Label(t("关闭", "Close")).Style(style.Width(18), style.Height(18), style.Radius(9), style.Shrink(0)).Children(func() {
					if svg := Chrome("x"); svg != nil {
						ui.Icon(svg).Style(style.Width(9), style.Height(9), style.TextColor(p.Faint))
					}
				})
			}
		})
	})
	if approvals {
		a.approvalSnackbars()
	}
}

// dataDir is where user data lives, for the settings and reveal actions.
func dataDir() string { return paths.DataDir() }

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return string(filepath.Separator)
}

// openAgentSettings brings the Agents page up, which is where the switches live.
func (a *App) openAgentSettings() {
	a.openAgentSettingsFor("")
}

// agentSettings is one agent's launch overrides in the active project scope.
func (a *App) agentSettings(kind string) launch.Settings {
	return agentSettingsFrom(a.agentSettingsValues(), kind)
}

// agentSettingsFor is one agent's launch overrides in a project's scope.
func (a *App) agentSettingsFor(p projects.Project, kind string) launch.Settings {
	return agentSettingsFrom(a.settingsValuesForHost(p.Remote), kind)
}

// agentEnabled reports whether the user follows an agent. A fresh entry is off,
// as the Swift app's is; one the user configured by hand stays on, which is the
// same line its opt-in migration draws.
func (a *App) agentEnabled(kind string) bool {
	return agentEnabledIn(a.agentSettingsValues(), kind)
}

// agentScopeKnown reports whether the active project's settings have loaded. A
// remote host answers nil until its bootstrap fetches settings.json; callers
// must not read that gap as "every agent is disabled".
func (a *App) agentScopeKnown() bool {
	return a.agentSettingsValues() != nil
}

// agentEnabledFor reports whether an agent is enabled in a project's scope.
func (a *App) agentEnabledFor(p projects.Project, kind string) bool {
	return agentEnabledIn(a.settingsValuesForHost(p.Remote), kind)
}

// launchRequest is what one launch needs: the agent, the project, the
// directory, and the agent's own overrides.
func (a *App) launchRequest(agent launch.Agent, p projects.Project, directory string) launch.Request {
	return launch.Request{
		Agent:     agent,
		Project:   launch.Project{Name: p.Name, Path: p.Path},
		Settings:  a.agentSettingsFor(p, string(agent.Kind)),
		Directory: directory,
	}
}

// startSessions starts one ACP tab per agent, the same first message in each.
func (a *App) startSessions(p projects.Project, kinds []string, directory, prompt string, atts ...agentAttachment) {
	if len(kinds) == 0 {
		kinds = []string{a.draftAgentKind()}
	}
	for _, kind := range kinds {
		agent, err := launch.Builtin(launch.Kind(kind))
		if err != nil {
			a.err = err.Error()
			return
		}
		if !a.agentEnabledFor(p, string(agent.Kind)) {
			a.err = agent.Name + t(" 没有启用，去设置里打开它。", " is not enabled; turn it on in Settings.")
			return
		}
		a.startACPSession(p, agent.Kind, directory, prompt, "", false, atts...)
	}
}

// notifications reads the notification block: whether reminders run, how long
// a quiet session waits, and whether a waiting tab is tinted.
func (a *App) notifications() (enabled bool, quiet time.Duration, tint bool) {
	seconds := settingsFloat(a.settingsValues, 8, "notifications", "quietThreshold")
	return settingsBool(a.settingsValues, true, "notifications", "isEnabled"),
		time.Duration(seconds * float64(time.Second)),
		settingsBool(a.settingsValues, true, "notifications", "showsBanner")
}

// notificationChannels reads the three ways a reminder can reach the user.
func (a *App) notificationChannels() (sound bool, systemNotification bool) {
	return settingsBool(a.settingsValues, true, "notifications", "playsSound"),
		settingsBool(a.settingsValues, true, "notifications", "usesNotificationCenter")
}

// saveSetting patches settings.json and keeps the app's copy of it. The
// appearance is applied at once, so a toggle never waits for a restart.
func (a *App) saveSetting(path []string, value any) error {
	ctx, cancel := context.WithTimeout(context.Background(), localRPCTimeout)
	defer cancel()
	values, err := a.patchSettingsValues(ctx, settingsPatch(path, value))
	if err != nil {
		return err
	}
	a.setSettingsValues(values)
	if v, ok := values["appearance"].(string); ok && v != a.appearance {
		a.appearance = v
		a.palette = PaletteFor(v, a.systemDark).onGround(a.terminalGround())
	}
	a.applyLanguage()
	return nil
}

// worktreeForLaunch makes a worktree for one session and calls then with its
// path. A failure starts nothing: an agent in the wrong directory is worse
// than one that did not start.
func (a *App) worktreeForLaunch(p projects.Project, prompt string, then func(dir string)) {
	root := a.panelsFor(p.ID).root
	if root == "" {
		a.err = t("这个项目不是 git 仓库，无法新建工作树。", "This project is not a git repository, so a worktree cannot be made for it.")
		return
	}
	name := launchWorktreeName(prompt)
	go func() {
		path := a.availableWorktreePath(p.Remote, root, name)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, err := a.gitForProject(p).AddWorktree(ctx, protocol.GitAddWorktreeOptions{
			RepositoryRoot: root, Path: path, Branch: name,
		})
		if err != nil {
			a.post(func() { a.err = t("新建工作树失败：", "Could not create the worktree: ") + err.Error() })
			return
		}
		a.post(func() { then(path) })
	}()
}

// launchWorktreeName is a branch name taken from the prompt, so the worktree
// can be found later by what it was for.
func launchWorktreeName(prompt string) string {
	var b strings.Builder
	for _, word := range strings.Fields(prompt) {
		clean := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
				return r
			}
			return -1
		}, word)
		if clean == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('-')
		}
		b.WriteString(clean)
		if b.Len() >= 32 {
			break
		}
	}
	name := strings.Trim(strings.ToLower(b.String()), "-")
	if name == "" {
		name = "session"
	}
	if len(name) > 40 {
		name = name[:40]
	}
	return "agent-" + name
}

// restartActive relaunches the active tab's session (ACP agent or shell).
func (a *App) restartActive() {
	if a.activeTab == "" {
		return
	}
	if tab := a.runs.Get(a.activeTab); tab != nil && tab.IsAgent() {
		kind := launch.Kind(tab.AgentKind)
		directory := tab.WorkspacePath
		project, ok := a.project(tab.ProjectID)
		if !ok {
			a.err = t("找不到这个会话的项目", "The session's project is gone")
			return
		}
		a.closeTab(tab.ID)
		a.startACPSession(project, kind, directory, "", "", false)
		return
	}
	next, err := a.runs.Restart(a.activeTab)
	if err != nil {
		a.err = err.Error()
		return
	}
	a.setActiveRun(next.ID)
}

// stopActive ends the active tab's session without asking.
func (a *App) stopActive() { a.closeTab(a.activeTab) }

// clearActive clears the active terminal's scrollback.
func (a *App) clearActive() {
	if tab := a.runs.Get(a.activeTab); tab != nil && tab.Term() != nil {
		tab.Term().ClearScrollback()
	}
}

type localSessionsResult struct {
	Sessions []agentsession.AgentSession `json:"sessions"`
}

// listSessions fetches the indexed sessions of one project.
func (a *App) listSessionsRPC(ctx context.Context, projectID string) ([]agentsession.AgentSession, error) {
	var out localSessionsResult
	params := map[string]any{"project_id": projectID, "limit": 400}
	if err := a.daemonCall(ctx, protocol.MethodSessionsList, params, &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

// searchSessionsRPC runs a full-text session query against the daemon index.
func (a *App) searchSessionsRPC(ctx context.Context, query string, limit int) ([]agentsession.AgentSession, error) {
	var out localSessionsResult
	params := map[string]any{"query": query, "limit": limit}
	if err := a.daemonCall(ctx, protocol.MethodSessionsSearch, params, &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

// archiveSessionRPC archives one indexed session.
func (a *App) archiveSessionRPC(ctx context.Context, project projects.Project, session agentsession.AgentSession) error {
	params := map[string]any{
		"project_id":      project.ID,
		"id":              session.ID,
		"stable_identity": session.StableIdentity(),
	}
	return a.daemonCall(ctx, protocol.MethodSessionsArchive, params, nil)
}
