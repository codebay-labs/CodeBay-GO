package app

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"github.com/codebay-labs/codebay-go/internal/gitread"
)

// ensureDiffBase reads the file as HEAD has it and hands it to the editor, which
// draws its change bars against it. It runs once per tab, and again after a git
// write moved HEAD; a file git cannot answer for (outside a repository, a
// vanished path) simply keeps no bars.
func (a *App) ensureDiffBase(tab *readerTab) {
	if tab == nil || tab.external || tab.diffBaseAsked || tab.state == nil || tab.text.Binary {
		return
	}
	abs := a.readerTabAbsPath(tab)
	project, ok := a.project(tab.projectID)
	if abs == "" || !ok || project.Path == "" {
		return
	}
	tab.diffBaseAsked = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		reader, err := gitread.New()
		if err != nil {
			return
		}
		text, err := reader.FileAtHEAD(ctx, project.Path, abs)
		if err != nil {
			return
		}
		// An empty baseline is a file new in the working tree: every line of it
		// is an addition, which is what git says and what the marks should say.
		base := editor.NewBuffer(text)
		a.post(func() {
			tab.diffBase = base
			if tab.state != nil {
				tab.state.DiffBase = base
			}
		})
	}()
}

// forgetDiffBases drops every cached baseline: a commit, a checkout or a revert
// moved the other side of the comparison. The open file reads its new one.
func (a *App) forgetDiffBases() {
	for _, tab := range a.readerTabs {
		tab.diffBase, tab.diffBaseAsked = nil, false
		if tab.state != nil {
			tab.state.DiffBase = nil
		}
	}
	a.ensureDiffBase(a.readerActive)
}
