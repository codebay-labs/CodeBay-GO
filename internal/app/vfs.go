package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// vfsStatus is the shared-directory lifecycle state surfaced in the UI. The
// daemon owns the local SFTP server, reverse SSH tunnel and remote FUSE agent;
// the desktop only mirrors status through daemon RPCs and vfs.status.changed
// events.
type vfsStatus = protocol.VFSState

const (
	vfsStatusMounting     = protocol.VFSStateMounting
	vfsStatusMounted      = protocol.VFSStateMounted
	vfsStatusDisconnected = protocol.VFSStateDisconnected
	vfsStatusError        = protocol.VFSStateError
	vfsStatusUnmounted    = protocol.VFSStateUnmounted
)

const (
	// vfsMountTimeout covers install + tunnel + mount on a slow host; the daemon
	// enforces its own 3m mount deadline inside this client bound.
	vfsMountTimeout   = 4 * time.Minute
	vfsUnmountTimeout = 15 * time.Second
)

// vfsProjectState is the shared-directory state of one project. Kept apart
// from the live mount so the UI can show failures after the mount is gone.
type vfsProjectState struct {
	Status vfsStatus
	Err    string
	Host   string
	Path   string
	Mirror string
}

// setProjectVFSState records the visible state and repaints. Invalidating does
// not need post(), so callers already holding stateMu cannot deadlock.
func (a *App) setProjectVFSState(id string, next *vfsProjectState) {
	a.vfsMu.Lock()
	var old vfsProjectState
	hadOld := false
	if a.vfsStates != nil {
		old, hadOld = a.vfsStates[id]
	}
	changed := false
	if next == nil {
		if hadOld {
			delete(a.vfsStates, id)
			changed = true
		}
	} else if !hadOld || old != *next {
		if a.vfsStates == nil {
			a.vfsStates = map[string]vfsProjectState{}
		}
		a.vfsStates[id] = *next
		changed = true
	}
	a.vfsMu.Unlock()
	if changed {
		a.invalidateMainWindow()
	}
}

// projectVFSStatus returns the current shared-directory state of project id.
func (a *App) projectVFSStatus(id string) (vfsStatus, string) {
	a.vfsMu.Lock()
	defer a.vfsMu.Unlock()
	st, ok := a.vfsStates[id]
	if !ok {
		return "", ""
	}
	return st.Status, st.Err
}

// vfsProjectIDs lists every project with a known mount state so callers never
// iterate a map that unmount may mutate.
func (a *App) vfsProjectIDs() []string {
	a.vfsMu.Lock()
	defer a.vfsMu.Unlock()
	ids := make([]string, 0, len(a.vfsStates))
	for id := range a.vfsStates {
		ids = append(ids, id)
	}
	return ids
}

// beginVFSOp invalidates any in-flight mount RPC result for id; a stale result
// from a superseded attempt must not overwrite the newer state.
func (a *App) beginVFSOp(id string) uint64 {
	a.vfsMu.Lock()
	defer a.vfsMu.Unlock()
	if a.vfsOps == nil {
		a.vfsOps = map[string]uint64{}
	}
	a.vfsOps[id]++
	return a.vfsOps[id]
}

func (a *App) vfsOpCurrent(id string, token uint64) bool {
	a.vfsMu.Lock()
	defer a.vfsMu.Unlock()
	return a.vfsOps[id] == token
}

// prepareSharedMirror validates the Mac folder chosen for sharing. An empty
// value means the default ~/CodeBayMirrors/<name>, which is created on demand;
// a custom path must already exist so a typo never mounts an empty directory.
func (a *App) prepareSharedMirror(raw, name, excludeID string) (string, error) {
	defaultPath := filepath.Clean(a.uniqueDefaultMirror(name, excludeID))
	m := strings.TrimSpace(raw)
	if m == "" {
		m = defaultPath
	}
	if m == "~" || strings.HasPrefix(m, "~/") {
		m = filepath.Join(homeDir(), strings.TrimPrefix(m, "~"))
	}
	if !filepath.IsAbs(m) {
		return "", fmt.Errorf("%s", t("共享目录需要 Mac 上的绝对路径", "A shared directory needs an absolute Mac folder"))
	}
	m = filepath.Clean(m)
	if owner := a.projectUsingMirror(m, excludeID); owner != "" {
		return "", fmt.Errorf("%s%s", t("该共享目录已被项目占用：", "That shared folder is already used by project: "), owner)
	}
	info, err := a.localInfo(m)
	if errors.Is(err, os.ErrNotExist) {
		if m != defaultPath {
			return "", fmt.Errorf("%s%s", t("共享目录不存在：", "Shared folder does not exist: "), m)
		}
		if err := a.daemonCallNow(protocol.MethodFilesMkdir, map[string]string{"directory": homeDir(), "path": strings.TrimPrefix(m, homeDir()+string(filepath.Separator))}, nil); err != nil {
			return "", fmt.Errorf("%s%v", t("无法创建共享目录：", "Cannot create the shared folder: "), err)
		}
		return m, nil
	}
	if err != nil {
		return "", fmt.Errorf("%s%v", t("无法读取共享目录：", "Cannot read the shared folder: "), err)
	}
	if !info.Dir {
		return "", fmt.Errorf("%s%s", t("共享目录不是文件夹：", "Shared path is not a folder: "), m)
	}
	return m, nil
}

// uniqueDefaultMirror returns ~/CodeBayMirrors/<name>, adding -2, -3… when
// another project already owns that Mac folder (for example two remote
// projects with the same name on different hosts).
func (a *App) uniqueDefaultMirror(name, excludeID string) string {
	used := map[string]bool{}
	for _, p := range a.projectList {
		if p.ID == excludeID || p.LocalMirror == "" {
			continue
		}
		used[filepath.Clean(p.LocalMirror)] = true
	}
	root := a.mirrorRoot()
	candidate := defaultLocalMirror(root, name)
	for i := 2; used[filepath.Clean(candidate)]; i++ {
		candidate = defaultLocalMirror(root, fmt.Sprintf("%s-%d", name, i))
	}
	return candidate
}

// projectUsingMirror names the project already pointing at mirror, excluding
// excludeID (the project being edited). Empty means the folder is free.
func (a *App) projectUsingMirror(mirror, excludeID string) string {
	target := filepath.Clean(mirror)
	for _, p := range a.projectList {
		if p.ID == excludeID || p.LocalMirror == "" {
			continue
		}
		if filepath.Clean(p.LocalMirror) == target {
			return p.Name
		}
	}
	return ""
}

// mountProjectVFS asks the daemon to bring up the shared-directory mount for a
// remote project. Call off the main thread; UI errors go through a.post. The
// daemon is idempotent for the same host/path/mirror so re-selecting a project
// never drops a live mount.
func (a *App) mountProjectVFS(p projects.Project) {
	if p.Remote == "" || !p.Shared || p.LocalMirror == "" {
		a.unmountProjectVFS(p.ID)
		return
	}
	token := a.beginVFSOp(p.ID)
	base := vfsProjectState{Host: p.Remote, Path: p.Path, Mirror: p.LocalMirror}
	a.setProjectVFSState(p.ID, &vfsProjectState{Status: vfsStatusMounting, Host: base.Host, Path: base.Path, Mirror: base.Mirror})
	a.runProjectVFSMount(protocol.MethodVFSMount, p, base, token)
}

// callProjectVFSMount runs one mount/remount RPC and applies the terminal
// status when it still belongs to the latest attempt for the project.
func (a *App) runProjectVFSMount(method string, p projects.Project, base vfsProjectState, token uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), vfsMountTimeout)
	defer cancel()
	var st protocol.VFSStatus
	params := protocol.VFSMountParams{ProjectID: p.ID, Host: p.Remote, Path: p.Path, Mirror: p.LocalMirror}
	if err := a.daemonCall(ctx, method, params, &st); err != nil {
		if !a.vfsOpCurrent(p.ID, token) {
			return
		}
		fail := st
		fail.ProjectID, fail.Host, fail.Path, fail.Mirror = p.ID, p.Remote, p.Path, p.LocalMirror
		fail.State = protocol.VFSStateError
		if errors.Is(err, errLocalDaemonUnavailable) {
			fail.Reason = protocol.VFSReasonDaemonUnavailable
			fail.Error = err.Error()
		} else {
			var pe *protocol.Error
			if errors.As(err, &pe) {
				fail.Error = pe.Message
			} else {
				fail.Error = err.Error()
			}
		}
		a.applyVFSStatus(fail, base, false)
		return
	}
	if !a.vfsOpCurrent(p.ID, token) {
		return
	}
	if st.ProjectID == "" {
		st.ProjectID = p.ID
	}
	a.applyVFSStatus(st, base, false)
}

// applyVFSStatus installs one daemon status snapshot for the UI. onUI must be
// true when the caller already runs on the UI goroutine (events, snapshot
// apply) so error reporting never posts into the same UI lock twice.
func (a *App) applyVFSStatus(st protocol.VFSStatus, base vfsProjectState, onUI bool) {
	id := st.ProjectID
	if id == "" {
		return
	}
	if st.Host != "" {
		base.Host = st.Host
	}
	if st.Path != "" {
		base.Path = st.Path
	}
	if st.Mirror != "" {
		base.Mirror = st.Mirror
	}
	switch st.State {
	case protocol.VFSStateUnmounted:
		a.setProjectVFSState(id, nil)
		return
	case protocol.VFSStateError, protocol.VFSStateDisconnected:
		msg := vfsReasonMessage(st, base)
		a.setProjectVFSState(id, &vfsProjectState{Status: st.State, Err: msg, Host: base.Host, Path: base.Path, Mirror: base.Mirror})
		if onUI {
			a.err = msg
		} else {
			a.post(func() { a.err = msg })
		}
		return
	}
	prev, _ := a.projectVFSStatus(id)
	a.setProjectVFSState(id, &vfsProjectState{Status: st.State, Host: base.Host, Path: base.Path, Mirror: base.Mirror})
	if st.State == protocol.VFSStateMounted && prev != vfsStatusMounted {
		if a.win != nil || a.currentModelContext() != nil {
			a.reloadAsync(nil)
		}
	}
}

// applyVFSStatusEvent handles a vfs.status.changed event payload.
func (a *App) applyVFSStatusEvent(ev protocol.Event) {
	var st protocol.VFSStatus
	if err := json.Unmarshal(ev.Payload, &st); err != nil || st.ProjectID == "" || st.State == "" {
		return
	}
	a.applyVFSStatus(st, vfsProjectState{}, true)
}

// vfsReasonMessage localizes a daemon-side VFS failure. Reason is the stable
// machine code; Error carries details such as the remote mount log tail.
func vfsReasonMessage(st protocol.VFSStatus, base vfsProjectState) string {
	detail := strings.TrimSpace(st.Error)
	mirror := base.Mirror
	if mirror == "" {
		mirror = st.Mirror
	}
	path := base.Path
	if path == "" {
		path = st.Path
	}
	switch st.Reason {
	case protocol.VFSReasonMirrorMissing:
		return fmt.Sprintf("%s%s", t("共享目录不存在：", "Shared folder does not exist: "), mirror)
	case protocol.VFSReasonMirrorNotDir:
		return fmt.Sprintf("%s%s", t("共享目录不是文件夹：", "Shared path is not a folder: "), mirror)
	case protocol.VFSReasonRemoteNonEmpty:
		return fmt.Sprintf(t("服务器挂载点不是空目录，已取消共享挂载：%s（请先清空该目录或换一个空目录）", "The server mount point is not empty; sharing was not mounted: %s (empty it or pick an empty folder first)"), path)
	case protocol.VFSReasonConnectionDropped:
		msg := t("共享目录连接已断开，请在项目菜单里重新挂载", "Shared directory connection dropped; remount it from the project menu")
		if detail != "" {
			msg = fmt.Sprintf("%s (%s)", msg, detail)
		}
		return msg
	case protocol.VFSReasonCanceled:
		return t("共享目录挂载已取消", "Shared directory mount was canceled")
	case protocol.VFSReasonDaemonUnavailable:
		msg := t("本地 Daemon 不可用，无法挂载共享目录", "The local daemon is unavailable; cannot mount the shared directory")
		if detail != "" {
			msg = fmt.Sprintf("%s (%s)", msg, detail)
		}
		return msg
	}
	if detail != "" {
		return fmt.Sprintf("%s%s", t("共享目录挂载失败：", "Shared directory mount failed: "), detail)
	}
	return t("共享目录挂载失败", "Shared directory mount failed")
}

// remountProjectVFS forces a fresh mount for a project, canceling any in-flight
// attempt first. It never blocks the render thread.
func (a *App) remountProjectVFS(p projects.Project) {
	if p.Remote == "" || !p.Shared || p.LocalMirror == "" {
		a.unmountProjectVFS(p.ID)
		return
	}
	go func() {
		token := a.beginVFSOp(p.ID)
		base := vfsProjectState{Host: p.Remote, Path: p.Path, Mirror: p.LocalMirror}
		a.setProjectVFSState(p.ID, &vfsProjectState{Status: vfsStatusMounting, Host: base.Host, Path: base.Path, Mirror: base.Mirror})
		a.runProjectVFSMount(protocol.MethodVFSRemount, p, base, token)
	}()
}

// unmountProjectVFS asks the daemon to tear the mount down: cancel a pending
// mount, wait for the per-project lock, remote unmount, tunnel kill and Mac
// server close. Best-effort: a dead daemon must not block quit.
func (a *App) unmountProjectVFS(id string) {
	if id == "" {
		return
	}
	token := a.beginVFSOp(id)
	ctx, cancel := context.WithTimeout(context.Background(), vfsUnmountTimeout)
	var out struct{}
	err := a.daemonCall(ctx, protocol.MethodVFSUnmount, protocol.VFSUnmountParams{ProjectID: id}, &out)
	cancel()
	if err != nil && !errors.Is(err, errLocalDaemonUnavailable) {
		// The daemon stays the owner of any live mount; a failed teardown must
		// not leave a stale "mounting" state in the UI.
		a.post(func() { a.err = err.Error() })
	}
	if a.vfsOpCurrent(id, token) {
		a.setProjectVFSState(id, nil)
	}
}

// defaultLocalMirror places a project's suggested Mac folder under the root.
func defaultLocalMirror(root, name string) string { return filepath.Join(root, name) }

// mirrorRoot is the suggested Mac folder root in the shared-directory dialog.
func (a *App) mirrorRoot() string { return filepath.Join(homeDir(), "CodeBayMirrors") }

// applyVFSList reconciles the mirrored shared-directory states with the
// daemon's snapshot, dropping local entries the daemon no longer tracks.
func (a *App) applyVFSList(mounts map[string]protocol.VFSStatus) {
	for _, st := range mounts {
		if st.State == protocol.VFSStateUnmounted {
			continue
		}
		a.applyVFSStatus(st, vfsProjectState{}, true)
	}
	a.vfsMu.Lock()
	var stale []string
	for id := range a.vfsStates {
		if _, ok := mounts[id]; !ok {
			stale = append(stale, id)
		}
	}
	a.vfsMu.Unlock()
	for _, id := range stale {
		a.setProjectVFSState(id, nil)
	}
}
