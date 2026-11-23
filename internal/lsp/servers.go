package lsp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
}

// SpecForPath returns the server that handles path, if any.
func SpecForPath(path string) *ServerSpec {
	ext := strings.ToLower(filepath.Ext(path))
	for _, spec := range serverSpecs {
		for _, candidate := range spec.Extensions {
			if candidate == ext {
				return spec
			}
		}
	}
	return nil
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
// primary command is missing.
func Find(spec *ServerSpec) (Executable, bool) {
	for current := spec; current != nil; current = current.Fallback {
		if path, ok := findExecutable(current.Command); ok {
			return Executable{Spec: current, Command: path, Args: current.Args}, true
		}
	}
	return Executable{}, false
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
