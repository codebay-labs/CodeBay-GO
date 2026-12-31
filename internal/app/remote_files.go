package app

import (
	"context"
)

func (a *App) sshHostKeyPolicy() string {
	switch settingsString(a.settingsValues, "hostKeyPolicy") {
	case "yes":
		return "yes"
	case "ask":
		return "ask"
	}
	return "accept-new"
}
func (a *App) scpRemoteFile(ctx context.Context, target, local, remote string) error {
	return a.transferFile(ctx, "", local, target, remote)
}
func (a *App) scpFetchFile(ctx context.Context, target, remote, local string) error {
	return a.transferFile(ctx, target, remote, "", local)
}
