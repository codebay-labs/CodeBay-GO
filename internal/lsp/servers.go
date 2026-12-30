package lsp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// ServerSpec describes a language server this editor knows how to start.
type ServerSpec struct {
	ID         string
	Name       string
	Command    string
	Args       []string
	Extensions []string
	LanguageID string
	// LanguageIDs overrides LanguageID for particular extensions.
	LanguageIDs map[string]string
	RootMarkers []string
	Install     string
	// InstallCommand is the argv that installs the server unattended, nil when
	// there is no safe one (clangd comes with the system toolchain).
	InstallCommand []string
	// Fallback is a second server to try when Command is not installed.
	Fallback *ServerSpec
}

// Executable is a resolved language server ready to start.
type Executable struct {
	Spec    *ServerSpec
	Command string
	Args    []string
	// Env is the environment the user configured for the language on top of
	// the process's own.
	Env []string
}

var serverSpecs = []*ServerSpec{
	{
		ID:          "gopls",
		Name:        "gopls",
		Command:     "gopls",
		Extensions:  []string{".go"},
		LanguageID:  "go",
		RootMarkers: []string{"go.mod", "go.work", ".git"},
		Install:     "go install golang.org/x/tools/gopls@latest",
		InstallCommand: []string{
			"go", "install", "golang.org/x/tools/gopls@latest",
		},
	},
	{
		ID:         "typescript",
		Name:       "typescript-language-server",
		Command:    "typescript-language-server",
		Args:       []string{"--stdio"},
		Extensions: []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"},
		LanguageID: "typescript",
		LanguageIDs: map[string]string{
			".ts": "typescript", ".tsx": "typescriptreact", ".mts": "typescript", ".cts": "typescript",
			".js": "javascript", ".jsx": "javascriptreact", ".mjs": "javascript", ".cjs": "javascript",
		},
		RootMarkers: []string{"tsconfig.json", "jsconfig.json", "package.json", ".git"},
		Install:     "npm install -g typescript-language-server typescript",
		InstallCommand: []string{
			"npm", "install", "-g", "typescript-language-server", "typescript",
		},
	},
	{
		ID:          "pyright",
		Name:        "pyright-langserver",
		Command:     "pyright-langserver",
		Args:        []string{"--stdio"},
		Extensions:  []string{".py", ".pyi"},
		LanguageID:  "python",
		RootMarkers: []string{"pyproject.toml", "setup.py", "setup.cfg", "requirements.txt", ".git"},
		Install:     "npm install -g pyright",
		InstallCommand: []string{
			"npm", "install", "-g", "pyright",
		},
		Fallback: &ServerSpec{
			ID:          "pylsp",
			Name:        "pylsp",
			Command:     "pylsp",
			Extensions:  []string{".py", ".pyi"},
			LanguageID:  "python",
			RootMarkers: []string{"pyproject.toml", "setup.py", "setup.cfg", "requirements.txt", ".git"},
			Install:     "pip install python-lsp-server",
			InstallCommand: []string{
				"python3", "-m", "pip", "install", "--user", "python-lsp-server",
			},
		},
	},
	{
		ID:          "rust-analyzer",
		Name:        "rust-analyzer",
		Command:     "rust-analyzer",
		Extensions:  []string{".rs"},
		LanguageID:  "rust",
		RootMarkers: []string{"Cargo.toml", ".git"},
		Install:     "rustup component add rust-analyzer",
		InstallCommand: []string{
			"rustup", "component", "add", "rust-analyzer",
		},
	},
	{
		ID:         "clangd",
		Name:       "clangd",
		Command:    "clangd",
		Extensions: []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx", ".m", ".mm"},
		LanguageID: "c",
		LanguageIDs: map[string]string{
			".c": "c", ".h": "c",
			".cc": "cpp", ".cpp": "cpp", ".cxx": "cpp", ".hpp": "cpp", ".hh": "cpp", ".hxx": "cpp",
			".m": "objective-c", ".mm": "objective-cpp",
		},
		RootMarkers: []string{"compile_commands.json", "compile_flags.txt", "CMakeLists.txt", "Makefile", "meson.build", ".git"},
		Install:     "install clangd (Xcode Command Line Tools on macOS) and put it on PATH",
	},
	{
		ID:          "sourcekit-lsp",
		Name:        "sourcekit-lsp",
		Command:     "sourcekit-lsp",
		Extensions:  []string{".swift"},
		LanguageID:  "swift",
		RootMarkers: []string{"Package.swift", ".git"},
		Install:     "sourcekit-lsp ships with Xcode: xcode-select --install",
	},
	{
		ID:          "jdtls",
		Name:        "jdtls",
		Command:     "jdtls",
		Extensions:  []string{".java"},
		LanguageID:  "java",
		RootMarkers: []string{"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts", ".git"},
		Install:     "brew install jdtls",
		InstallCommand: []string{
			"brew", "install", "jdtls",
		},
	},
	{
		ID:          "csharp-ls",
		Name:        "csharp-ls",
		Command:     "csharp-ls",
		Extensions:  []string{".cs", ".csx"},
		LanguageID:  "csharp",
		RootMarkers: []string{".sln", ".csproj", ".git"},
		Install:     "dotnet tool install --global csharp-ls",
		InstallCommand: []string{
			"dotnet", "tool", "install", "--global", "csharp-ls",
		},
	},
	{
		ID:          "ruby-lsp",
		Name:        "ruby-lsp",
		Command:     "ruby-lsp",
		Extensions:  []string{".rb", ".rake", ".gemspec"},
		LanguageID:  "ruby",
		RootMarkers: []string{"Gemfile", ".ruby-version", ".git"},
		Install:     "gem install --user-install ruby-lsp",
		InstallCommand: []string{
			"gem", "install", "--user-install", "ruby-lsp",
		},
	},
	{
		ID:          "intelephense",
		Name:        "intelephense",
		Command:     "intelephense",
		Args:        []string{"--stdio"},
		Extensions:  []string{".php", ".phtml"},
		LanguageID:  "php",
		RootMarkers: []string{"composer.json", ".git"},
		Install:     "npm install -g intelephense",
		InstallCommand: []string{
			"npm", "install", "-g", "intelephense",
		},
	},
	{
		ID:          "kotlin-language-server",
		Name:        "kotlin-language-server",
		Command:     "kotlin-language-server",
		Extensions:  []string{".kt", ".kts"},
		LanguageID:  "kotlin",
		RootMarkers: []string{"settings.gradle.kts", "settings.gradle", "pom.xml", ".git"},
		Install:     "brew install kotlin-language-server",
		InstallCommand: []string{
			"brew", "install", "kotlin-language-server",
		},
	},
	{
		ID:          "lua-language-server",
		Name:        "lua-language-server",
		Command:     "lua-language-server",
		Extensions:  []string{".lua"},
		LanguageID:  "lua",
		RootMarkers: []string{".luarc.json", ".git"},
		Install:     "brew install lua-language-server",
		InstallCommand: []string{
			"brew", "install", "lua-language-server",
		},
	},
	{
		ID:          "zls",
		Name:        "zls",
		Command:     "zls",
		Extensions:  []string{".zig"},
		LanguageID:  "zig",
		RootMarkers: []string{"build.zig", "build.zig.zon", ".git"},
		Install:     "brew install zls",
		InstallCommand: []string{
			"brew", "install", "zls",
		},
	},
	{
		ID:          "haskell-language-server",
		Name:        "haskell-language-server",
		Command:     "haskell-language-server-wrapper",
		Extensions:  []string{".hs", ".lhs"},
		LanguageID:  "haskell",
		RootMarkers: []string{"stack.yaml", "cabal.project", "dist-newstyle", ".git"},
		Install:     "brew install haskell-language-server",
		InstallCommand: []string{
			"brew", "install", "haskell-language-server",
		},
	},
	{
		ID:          "dart",
		Name:        "dart",
		Command:     "dart",
		Args:        []string{"language-server"},
		Extensions:  []string{".dart"},
		LanguageID:  "dart",
		RootMarkers: []string{"pubspec.yaml", ".git"},
		Install:     "install the Dart SDK (brew tap dart-lang/dart && brew install dart), or use the one shipped with Flutter",
	},
	{
		ID:          "bash-language-server",
		Name:        "bash-language-server",
		Command:     "bash-language-server",
		Args:        []string{"start"},
		Extensions:  []string{".sh", ".bash", ".zsh", ".ksh"},
		LanguageID:  "shellscript",
		RootMarkers: []string{".git"},
		Install:     "npm install -g bash-language-server",
		InstallCommand: []string{
			"npm", "install", "-g", "bash-language-server",
		},
	},
	{
		ID:          "yaml-language-server",
		Name:        "yaml-language-server",
		Command:     "yaml-language-server",
		Args:        []string{"--stdio"},
		Extensions:  []string{".yaml", ".yml"},
		LanguageID:  "yaml",
		RootMarkers: []string{".git"},
		Install:     "npm install -g yaml-language-server",
		InstallCommand: []string{
			"npm", "install", "-g", "yaml-language-server",
		},
	},
	{
		ID:          "json-language-server",
		Name:        "vscode-json-language-server",
		Command:     "vscode-json-language-server",
		Args:        []string{"--stdio"},
		Extensions:  []string{".json", ".jsonc"},
		LanguageID:  "json",
		LanguageIDs: map[string]string{".json": "json", ".jsonc": "jsonc"},
		RootMarkers: []string{".git"},
		Install:     "npm install -g vscode-langservers-extracted",
		InstallCommand: []string{
			"npm", "install", "-g", "vscode-langservers-extracted",
		},
	},
	{
		ID:          "html-language-server",
		Name:        "vscode-html-language-server",
		Command:     "vscode-html-language-server",
		Args:        []string{"--stdio"},
		Extensions:  []string{".html", ".htm"},
		LanguageID:  "html",
		RootMarkers: []string{".git"},
		Install:     "npm install -g vscode-langservers-extracted",
		InstallCommand: []string{
			"npm", "install", "-g", "vscode-langservers-extracted",
		},
	},
	{
		ID:          "css-language-server",
		Name:        "vscode-css-language-server",
		Command:     "vscode-css-language-server",
		Args:        []string{"--stdio"},
		Extensions:  []string{".css", ".scss", ".less"},
		LanguageID:  "css",
		LanguageIDs: map[string]string{".css": "css", ".scss": "scss", ".less": "less"},
		RootMarkers: []string{".git"},
		Install:     "npm install -g vscode-langservers-extracted",
		InstallCommand: []string{
			"npm", "install", "-g", "vscode-langservers-extracted",
		},
	},
	{
		ID:          "marksman",
		Name:        "marksman",
		Command:     "marksman",
		Args:        []string{"server"},
		Extensions:  []string{".md", ".markdown"},
		LanguageID:  "markdown",
		RootMarkers: []string{".git"},
		Install:     "brew install marksman",
		InstallCommand: []string{
			"brew", "install", "marksman",
		},
	},
	{
		ID:          "vue-language-server",
		Name:        "vue-language-server",
		Command:     "vue-language-server",
		Args:        []string{"--stdio"},
		Extensions:  []string{".vue"},
		LanguageID:  "vue",
		RootMarkers: []string{"package.json", ".git"},
		Install:     "npm install -g @vue/language-server",
		InstallCommand: []string{
			"npm", "install", "-g", "@vue/language-server",
		},
	},
	{
		ID:          "svelte-language-server",
		Name:        "svelte-language-server",
		Command:     "svelteserver",
		Args:        []string{"--stdio"},
		Extensions:  []string{".svelte"},
		LanguageID:  "svelte",
		RootMarkers: []string{"package.json", ".git"},
		Install:     "npm install -g svelte-language-server",
		InstallCommand: []string{
			"npm", "install", "-g", "svelte-language-server",
		},
	},
	{
		ID:          "terraform-ls",
		Name:        "terraform-ls",
		Command:     "terraform-ls",
		Args:        []string{"serve"},
		Extensions:  []string{".tf", ".tfvars"},
		LanguageID:  "terraform",
		RootMarkers: []string{".terraform", ".git"},
		Install:     "brew install terraform-ls",
		InstallCommand: []string{
			"brew", "install", "terraform-ls",
		},
	},
	{
		ID:          "taplo",
		Name:        "taplo",
		Command:     "taplo",
		Args:        []string{"lsp", "stdio"},
		Extensions:  []string{".toml"},
		LanguageID:  "toml",
		RootMarkers: []string{".git"},
		Install:     "brew install taplo",
		InstallCommand: []string{
			"brew", "install", "taplo",
		},
	},
}

// Specs lists the built-in servers, in the order the settings page shows them.
func Specs() []*ServerSpec { return serverSpecs }

var (
	customMu    sync.RWMutex
	customSpecs []*ServerSpec
)

// SetCustom replaces the servers the user added by hand. They are matched
// before the built-ins, so a custom entry can take over an extension.
func SetCustom(specs []*ServerSpec) {
	customMu.Lock()
	defer customMu.Unlock()
	customSpecs = specs
}

// CustomSpecs lists the servers the user added by hand, in configured order.
func CustomSpecs() []*ServerSpec {
	customMu.RLock()
	defer customMu.RUnlock()
	return append([]*ServerSpec{}, customSpecs...)
}

// SpecByID returns the server spec with that id, including fallbacks and
// custom entries, or nil when no spec carries it.
func SpecByID(id string) *ServerSpec {
	if id == "" {
		return nil
	}
	customMu.RLock()
	custom := append([]*ServerSpec{}, customSpecs...)
	customMu.RUnlock()
	for _, spec := range custom {
		for current := spec; current != nil; current = current.Fallback {
			if current.ID == id {
				return current
			}
		}
	}
	for _, spec := range serverSpecs {
		for current := spec; current != nil; current = current.Fallback {
			if current.ID == id {
				return current
			}
		}
	}
	return nil
}

// customSpecFor is the user's server for ext, if one matches.
func customSpecFor(ext string) *ServerSpec {
	customMu.RLock()
	defer customMu.RUnlock()
	for _, spec := range customSpecs {
		for _, candidate := range spec.Extensions {
			if strings.EqualFold(candidate, ext) {
				return spec
			}
		}
	}
	return nil
}

// SpecForPath returns the server that handles path, if any. A language the
// user configured answers with the server they chose, or with nothing when
// they chose none.
func SpecForPath(path string) *ServerSpec {
	ext := strings.ToLower(filepath.Ext(path))
	if spec := customSpecFor(ext); spec != nil {
		return spec
	}
	spec := builtinSpecFor(ext)
	if spec == nil {
		return nil
	}
	switch settings := SettingsForLanguage(spec.LanguageID); settings.Server {
	case "none":
		return nil
	case "", "auto":
		return spec
	default:
		if group, ok := GroupByKey(spec.LanguageID); ok {
			if chosen := group.Server(settings.Server); chosen != nil {
				return chosen
			}
		}
	}
	return spec
}

// LanguageIDForPath is the LSP languageId for path, or "" when no server
// handles it.
func LanguageIDForPath(path string) string {
	spec := SpecForPath(path)
	if spec == nil {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(path))
	if id, ok := spec.LanguageIDs[ext]; ok {
		return id
	}
	return spec.LanguageID
}

// RootFor is the workspace folder a server should index for path: the nearest
// ancestor of the file that contains one of the spec's markers, searching no
// higher than projectRoot.
func RootFor(spec *ServerSpec, abs, projectRoot string) string {
	if spec == nil {
		return projectRoot
	}
	dir := filepath.Dir(abs)
	if projectRoot == "" {
		projectRoot = dir
	}
	projectRoot = filepath.Clean(projectRoot)
	for current := dir; ; {
		if hasMarker(current, spec.RootMarkers) {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		if current == projectRoot || !withinRoot(projectRoot, parent) {
			break
		}
		current = parent
	}
	return projectRoot
}

// Find resolves a runnable server for spec, trying its fallback when the
// primary command is missing. The language settings come first: they name the
// server, replace its command, and add arguments and environment.
func Find(spec *ServerSpec) (Executable, bool) {
	if spec == nil {
		return Executable{}, false
	}
	settings := SettingsForLanguage(spec.LanguageID)
	switch named := settings.Server; named {
	case "none":
		return Executable{}, false
	case "", "auto":
		for current := spec; current != nil; current = current.Fallback {
			if executable, ok := executableFor(current, settings); ok {
				return executable, true
			}
		}
		return Executable{}, false
	default:
		// An explicit choice does not fall back: the other server is a second
		// language server, not an installer for this one.
		chosen := specInChain(spec, named)
		if chosen == nil {
			return Executable{}, false
		}
		return executableFor(chosen, settings)
	}
}

// Installed reports whether spec's own command can be found on this machine,
// regardless of which server the language settings choose. The settings page
// uses it to show each candidate's state before one is picked.
func Installed(spec *ServerSpec) (Executable, bool) {
	if spec == nil {
		return Executable{}, false
	}
	path, ok := findExecutable(spec.Command)
	if !ok {
		return Executable{}, false
	}
	return Executable{Spec: spec, Command: path, Args: spec.Args}, true
}

// ResolveSpec builds a server's command line without checking this machine.
// Remote servers live on the SSH host, so their executable is found there;
// language settings still name the command, arguments and environment.
func ResolveSpec(spec *ServerSpec) (Executable, bool) {
	if spec == nil {
		return Executable{}, false
	}
	settings := SettingsForLanguage(spec.LanguageID)
	if settings.Server == "none" {
		return Executable{}, false
	}
	command := strings.TrimSpace(settings.Command)
	if command == "" {
		command = spec.Command
	}
	args := append(append([]string(nil), spec.Args...), settings.Args...)
	return Executable{Spec: spec, Command: command, Args: args, Env: settings.Env}, true
}

// specInChain is the server called id on spec's fallback chain.
func specInChain(spec *ServerSpec, id string) *ServerSpec {
	for current := spec; current != nil; current = current.Fallback {
		if current.ID == id {
			return current
		}
	}
	return nil
}

// executableFor builds the command line from a spec and the language settings.
// A configured command is taken as given: it is the user naming a file only
// they know about, and a typo there should say so when it starts.
func executableFor(spec *ServerSpec, settings LanguageSettings) (Executable, bool) {
	command := strings.TrimSpace(settings.Command)
	if command == "" {
		path, ok := findExecutable(spec.Command)
		if !ok {
			return Executable{}, false
		}
		command = path
	}
	args := append(append([]string(nil), spec.Args...), settings.Args...)
	return Executable{Spec: spec, Command: command, Args: args, Env: settings.Env}, true
}

// InstallHint is the command or action that installs spec.
func InstallHint(spec *ServerSpec) string {
	if spec == nil {
		return ""
	}
	if spec.Fallback != nil {
		return spec.Install + " (or " + spec.Fallback.Install + ")"
	}
	return spec.Install
}

// InstallPlan resolves the command that can install spec without a human
// typing it. It follows the fallback chain, so a Python file offers pylsp when
// npm is not on this machine. A command whose installer is missing is skipped:
// there is no point opening a terminal that would fail on its first word.
func InstallPlan(spec *ServerSpec) ([]string, bool) {
	for current := spec; current != nil; current = current.Fallback {
		if len(current.InstallCommand) == 0 {
			continue
		}
		path, ok := findExecutable(current.InstallCommand[0])
		if !ok {
			continue
		}
		argv := append([]string(nil), current.InstallCommand...)
		argv[0] = path
		return argv, true
	}
	return nil, false
}

// Install runs one resolved install command and keeps the tail of its output
// in an error: the last lines are where npm and pip name the real problem.
func Install(ctx context.Context, argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("lsp: empty install command")
	}
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	if err == nil {
		return nil
	}
	if tail := tailLines(string(out), 6); tail != "" {
		return fmt.Errorf("%w: %s", err, tail)
	}
	return err
}

// tailLines is the last lines of a command's output on one line, short enough
// for a dialog.
func tailLines(text string, count int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	joined := strings.Join(lines, " · ")
	if runes := []rune(joined); len(runes) > 800 {
		joined = string(runes[len(runes)-800:])
	}
	return joined
}

func hasMarker(dir string, markers []string) bool {
	for _, marker := range markers {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func findExecutable(command string) (string, bool) {
	if strings.ContainsAny(command, "/\\") {
		if isExecutable(command) {
			return command, true
		}
		return "", false
	}
	if path, err := exec.LookPath(command); err == nil {
		return path, true
	}
	names := []string{command}
	if runtime.GOOS == "windows" {
		names = []string{command + ".exe", command + ".cmd", command + ".bat"}
	}
	for _, dir := range executableDirs() {
		for _, name := range names {
			candidate := filepath.Join(dir, name)
			if isExecutable(candidate) {
				return candidate, true
			}
		}
	}
	return "", false
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func executableDirs() []string {
	home, _ := os.UserHomeDir()
	dirs := []string{
		"/opt/homebrew/bin",
		"/usr/local/bin",
		"/usr/bin",
	}
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "Library", "pnpm"),
			filepath.Join(home, ".npm-global", "bin"),
			filepath.Join(home, ".local", "share", "pnpm"),
		)
		// npm installed by fnm or nvm lives under a version directory that is
		// only on a login shell's PATH, which a Finder-launched app never gets.
		for _, pattern := range []string{
			filepath.Join(home, ".local", "share", "fnm", "node-versions", "*", "installation", "bin"),
			filepath.Join(home, ".nvm", "versions", "node", "*", "bin"),
			// pip --user on macOS puts pylsp here, not in ~/.local/bin.
			filepath.Join(home, "Library", "Python", "*", "bin"),
			// gem --user-install puts ruby-lsp here.
			filepath.Join(home, ".gem", "ruby", "*", "bin"),
		} {
			if matches, err := filepath.Glob(pattern); err == nil {
				dirs = append(dirs, matches...)
			}
		}
	}
	for _, root := range filepath.SplitList(os.Getenv("GOPATH")) {
		if root != "" {
			dirs = append(dirs, filepath.Join(root, "bin"))
		}
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		dirs = append(dirs, filepath.Join(appData, "npm"))
		if matches, err := filepath.Glob(filepath.Join(appData, "Python", "Python*", "Scripts")); err == nil {
			dirs = append(dirs, matches...)
		}
	}
	return dirs
}
