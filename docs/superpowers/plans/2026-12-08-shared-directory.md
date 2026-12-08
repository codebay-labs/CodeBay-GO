# 共享目录（Mutagen 双向同步）实现计划

> **面向 AI 代理的工作者：** 本计划由 lead 内联执行（executing-plans）。逐任务 TDD：先写失败测试→跑验证失败→最少实现→跑验证通过→`make build`→commit。每个任务后必须 `make build`（AGENTS.md 硬规则）。

**目标：** 远程项目（Remote=host，Path=服务器目录）获得一个 Mac 本地共享目录（LocalMirror），用 Mutagen `two-way-resolved`（Mac alpha 权威）双向实时同步；app 内可设置「共享目录位置」（Mac 镜像目录）与「远程叫什么」（服务器路径）。

**架构：** 复用现有 SSH master 与远端 daemon。Mutagen 经系统 OpenSSH 传输，远端 agent 自动装到 ~/.mutagen。alpha=Mac LocalMirror，beta=ssh://Remote/Path。决策已锁定（研究文档 §4）：two-way-resolved / .git 双向（ignore git 锁）/ 大目录 ignore / brew 引导。

**技术栈：** Go 标准库 + github.com/egoist/mygo/ui（即时模式，无前端）；外部依赖 mutagen CLI（brew install mutagen-io/mutagen/mutagen）。测试用 Go 标准 testing。

**关键模型事实：** 远程项目 Path=服务器绝对路径、Remote=host；本地项目 Path=Mac 目录、Remote=""。共享目录只对远程项目生效。projects/store.go saveLocked 手工构建 row map，新字段必须手动写出。

---

## 任务 1：Project 模型（internal/projects/store.go）

- [ ] 写失败测试 TestSetSync：Open 临时 store→Add 远程项目→SetSync(id, mirror, session)→Load 回读 LocalMirror/SyncSession 一致；SetSync(id,"","") 清空。
- [ ] 跑 `go test ./internal/projects/ -run TestSetSync` 确认失败。
- [ ] Project struct 加 LocalMirror/SyncSession（json localMirror/syncSession,omitempty）；saveLocked row map 手动写出两字段；加方法 `func (s *Store) SetSync(id, localMirror, session string) error`（走 s.update）。
- [ ] 跑测试通过 + `make build` + commit。

## 任务 2：settings remoteFields（internal/settings/schema.go）

- [ ] 写失败测试 TestRemoteSharedDirDefaults：remote 对象缺新键→fill/validate→sharedDirEnabled=false、mirrorRoot=""、syncIgnore=""。
- [ ] remoteFields 加 `"sharedDirEnabled": {kind: kindBool, def: false}`、`"mirrorRoot": {kind: kindString, def: ""}`、`"syncIgnore": {kind: kindString, def: ""}`（额外逗号分隔忽略，叠加内置默认）。
- [ ] 跑测试通过 + `make build` + commit。

## 任务 3：mutagen.go 纯函数（internal/app/mutagen.go 新建）

- [ ] 写失败测试 TestBuildSyncArgs / TestDefaultLocalMirror / TestEnsureMutagenMissing。
- [ ] 实现 defaultSyncIgnore（node_modules/.venv/.cache/dist/build/.DS_Store/._*/.git/**/*.lock/.git/index.lock）、syncSessionName(id)="cb-"+id、buildSyncArgs(p projects.Project, ignore []string) []string（sync create --name --sync-mode=two-way-resolved --ignore-vcs=false --symlink-mode=portable --default-file-mode=0644 --default-directory-mode=0755 --watch-mode=portable + 每个 --ignore + alpha=p.LocalMirror + beta="ssh://"+p.Remote+p.Path）、defaultLocalMirror(root,name)=filepath.Join、ensureMutagen(ctx)(string,error)（exec.LookPath，缺则 brew 引导错误）。
- [ ] 跑测试通过 + `make build` + commit。

## 任务 4：生命周期 + 钩子（mutagen.go、remote.go、remote_launch.go）

- [ ] createProjectSync(p)：sharedDirEnabled 且 Remote!="" 才动；mirror=LocalMirror 或 defaultLocalMirror(a.mirrorRoot(),Name)；ensureMutagen；MkdirAll；幂等（session 已存在跳过 create）；exec create；SetSync；flush。
- [ ] flushProjectSync(ctx,session)（空→nil；sync flush）；terminateProjectSync（先 flush 再 sync terminate）；syncStatus（sync list 原始文本）；a.mirrorRoot()（空→~/CodeBayMirrors，展开 ~）。
- [ ] 钩子：远程项目打开后 createProjectSync；resolveRemoteLaunch 返回前 flush；closeRemotes/removeProject terminate。
- [ ] `make build` + 手动验收（Mac 改远端<2s 见、远端改 Mac 见、git init/commit/status 通过、断线不挂死、退出清理）+ commit。

## 任务 5：设置 UI（settings_pages.go）

- [ ] settingsProjectsPage 远程组加 settingsToggle sharedDirEnabled、settingsTextField mirrorRoot（placeholder ~/CodeBayMirrors）、settingsTextField syncIgnore（逗号分隔）。
- [ ] `make build` + commit。

## 任务 6：每项目共享目录对话框（palette.go、rail.go、projects_ui.go）

- [ ] uiState 加 sharedDirID/sharedDirMirror/sharedDirRemotePath。
- [ ] rail.go row.ContextMenu 为 Remote!="" 加「共享目录…」→beginSharedDir(pr)。
- [ ] projects_ui.go beginSharedDir/commitSharedDir + projectDialogs Modal（Mac 共享目录位置 + 服务器路径两输入；保存→SetSync + Path 变则 Relocate + 重建 sync）。
- [ ] `make build` + commit。

## 收尾

- [ ] `make test` 全绿 + `make build`；更新研究文档 §8 反映真实模型；最终 commit。

## 自检

- 规格覆盖：共享目录位置（任务6）✓；远程叫什么（任务6+添加远程对话框）✓；双向实时（任务3/4）✓；.git 双向+锁 ignore ✓；brew 引导 ✓；大目录 ignore ✓。
- 并发提交丢失天花板（two-way-resolved+.git 双向）见研究文档 §4.1，代码留 ponytail 注释。
