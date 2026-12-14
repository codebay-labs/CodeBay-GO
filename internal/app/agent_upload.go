package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/projects"
)

// uploadAttachment makes a local file readable by a remote project's agent: a
// file already inside the shared mirror maps straight to its remote path (zero
// copy); anything else is scp'd into the server's attachment store under a
// content-stamped name, so re-attaching the same bytes reuses the upload.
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
	info, err := os.Stat(localPath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", localPath, info.Size(), info.ModTime().UnixNano())))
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
	if err := scpRemoteFile(ctx, project.Remote, localPath, remote); err != nil {
		return "", err
	}
	return remote, nil
}

// remoteHome caches the server's $HOME: the attachment store lives under it.
func (a *App) remoteHome(ctx context.Context, host string) (string, error) {
	if raw, ok := a.remoteCache.Get("home", host); ok && raw != "" {
		return raw, nil
	}
	out, err := sshOutput(ctx, host, `printf %s "$HOME"`)
	if err != nil {
		return "", err
	}
	home := strings.TrimSpace(out)
	if home == "" {
		return "", fmt.Errorf("the server reported an empty $HOME")
	}
	a.remoteCache.Put("home", host, home)
	return home, nil
}
