package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/codebay-labs/codebay-go/internal/protocol"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) wbRepoScopeLabel(repo *wbRepo) string {
	name := repo.project.Path
	if rel, err := filepath.Rel(a.wbWorkspaceRoot(), name); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		name = filepath.ToSlash(rel)
	} else if repo.project.Path == a.wbWorkspaceRoot() {
		name = repo.displayName()
	}
	if repo.project.Remote != "" {
		name = repo.project.Remote + " · " + name
	}
	return name
}

func (a *App) wbScopeChoices() {
	st := a.workbench
	group := st.folderGroup
	if group == "" {
		group = t("全部目录", "All folders")
	}
	a.desktopSettingChoice(t("目录组", "Folder group"), group, func(m *ui.Menu) {
		m.Item(t("全部目录", "All folders")).Checked(st.folderGroup == "").OnClick(func() { a.wbSetFolderGroup("") })
		for _, group := range a.wbFolderGroups() {
			m.Item(group.name).Checked(st.folderGroup == group.name).OnClick(func() { a.wbSetFolderGroup(group.name) })
		}
	})
	scope := t("全部仓库", "All repos")
	if st.singleRepo != "" {
		scope = t("仓库不可用", "Repo unavailable")
		if len(st.repos) == 1 {
			scope = a.wbRepoScopeLabel(st.repos[0])
		}
	}
	a.desktopSettingChoice(t("单仓库", "Repository"), scope, func(m *ui.Menu) {
		m.Item(t("全部仓库", "All repos")).Checked(st.singleRepo == "").OnClick(func() { a.wbSetScope(st.folderGroup, "") })
		for _, repo := range st.allRepos {
			if st.folderGroup != "" && wbRepoFolderGroup(a.wbWorkspaceRoot(), repo.project.Path) != st.folderGroup {
				continue
			}
			m.Item(a.wbRepoScopeLabel(repo)).Checked(st.singleRepo == repo.key()).OnClick(func() { a.wbSetScope(st.folderGroup, repo.key()) })
		}
	})
	ui.Checkbox(bindUI(&st.changedOnly), t("仅有变更", "Changes only")).Style(s.FontSize(11), s.Padding(3, 6)).OnChange(func() { st.treeRevision++; a.refreshModel() })
}

func wbBatchPaths(repo *wbRepo, stage bool, query string) []string {
	changes := wbFilterChanges(repo.changes, repo.displayName(), query)
	if !stage {
		return wbPathsInArea(changes, protocol.GitAreaStaged)
	}
	return append(wbPathsInArea(changes, protocol.GitAreaUnstaged), wbPathsInArea(changes, protocol.GitAreaUntracked)...)
}

func wbBatchLabel(stage bool, query string, files, repos int) string {
	if query != "" {
		if stage {
			return fmt.Sprintf(t("暂存匹配的 %d 个文件", "Stage %d matching files"), files)
		}
		return fmt.Sprintf(t("取消暂存匹配的 %d 个文件", "Unstage %d matching files"), files)
	}
	if stage {
		return fmt.Sprintf(t("全部暂存 · %d 个仓库", "Stage all · %d repos"), repos)
	}
	return fmt.Sprintf(t("全部取消暂存 · %d 个仓库", "Unstage all · %d repos"), repos)
}

func (a *App) wbBatchActions() []desktopAction {
	st := a.workbench
	queries := []string{a.gitQuery()}
	if queries[0] != "" {
		queries = append(queries, "")
	}
	var actions []desktopAction
	for i, q := range queries {
		if i > 0 {
			actions = append(actions, desktopAction{separator: true})
		}
		for _, stage := range []bool{true, false} {
			icon := "check"
			if !stage {
				icon = "x"
			}
			files, repos := 0, 0
			for _, repo := range st.repos {
				if n := len(wbBatchPaths(repo, stage, q)); n > 0 {
					files += n
					repos++
				}
			}
			group, key, revision := st.folderGroup, st.singleRepo, st.treeRevision
			actions = append(actions, desktopAction{icon: icon, label: wbBatchLabel(stage, q, files, repos), disabled: files == 0 || st.busy, run: func() {
				if st == a.workbench && group == st.folderGroup && key == st.singleRepo && revision == st.treeRevision && (q == "" || q == a.gitQuery()) {
					a.wbStageBatch(stage, q)
				}
			}})
		}
	}
	return actions
}
