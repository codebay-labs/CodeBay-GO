package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/projects"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

// uploadAttachment makes a local file readable by a remote project's agent: a
// file already inside the shared mirror maps straight to its remote path (zero
// copy); anything else is uploaded through the daemon's files.write RPC into
// the server's attachment store under a content-stamped name, so re-attaching
// the same bytes reuses the upload.
func (a *App) uploadAttachment(ctx context.Context, project projects.Project, localPath string) (string, error) {
	if project.Shared && project.LocalMirror != "" {
		if rel, err := filepath.Rel(project.LocalMirror, localPath); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.Join(project.Path, rel), nil
		}
	}
	home, err := a.remoteHome(ctx, project.Remote)
	if err != nil {
		return "", err
	}
	dir := home + "/.codebay/attachments/" + project.ID
	info, err := a.localInfo(localPath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", localPath, info.Size, info.Modified)))
	ext := filepath.Ext(localPath)
	stem := strings.TrimSuffix(filepath.Base(localPath), ext)
	name := fmt.Sprintf("%s-%x%s", stem, sum[:4], ext)
	svc := a.filesForProject(project)
	if _, err := svc.Stat(ctx, dir, name); err == nil {
		return dir + "/" + name, nil
	}
	// .codebay exists: the daemon install made it. The store folder may not.
	if err := svc.Mkdir(ctx, home+"/.codebay", "attachments/"+project.ID); err != nil {
		return "", err
	}
	remote := dir + "/" + name
	if err := a.scpRemoteFile(ctx, project.Remote, localPath, remote); err != nil {
		return "", err
	}
	return remote, nil
}

// remoteHome caches the server's $HOME: the attachment store lives under it.
// The daemon reports it on hosts.status once connected and on hosts.probe for
// a one-off lookup; both avoid a second SSH exec from the app.
func (a *App) remoteHome(ctx context.Context, host string) (string, error) {
	if a.remoteCache != nil {
		if raw, ok := a.remoteCache.Get("home", host); ok && raw != "" {
			return raw, nil
		}
	}
	var status protocol.HostStatus
	if err := a.daemonCall(ctx, protocol.MethodHostsStatus, protocol.HostsHostParams{Host: host}, &status); err == nil {
		if home := strings.TrimSpace(status.Home); home != "" {
			a.cacheRemoteHome(host, home)
			return home, nil
		}
	}
	var probe protocol.HostsProbeResult
	if err := a.daemonCall(ctx, protocol.MethodHostsProbe, protocol.HostsHostParams{Host: host}, &probe); err != nil {
		reason := protocolErrorReason(err)
		if reason == "auth_required" || probe.Error == "ssh password required" {
			return "", errSSHPasswordPending
		}
		return "", fmt.Errorf("probe host home: %w", err)
	}
	if probe.Error != "" {
		if probe.Error == "ssh password required" {
			return "", errSSHPasswordPending
		}
		return "", fmt.Errorf("probe host home: %s", probe.Error)
	}
	home := strings.TrimSpace(probe.Home)
	if home == "" {
		return "", fmt.Errorf("the server reported an empty $HOME")
	}
	a.cacheRemoteHome(host, home)
	return home, nil
}

func (a *App) cacheRemoteHome(host, home string) {
	if a.remoteCache != nil {
		a.remoteCache.Put("home", host, home)
	}
}
