package lsp

import (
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
		Fallback: &ServerSpec{
			ID:          "pylsp",
			Name:        "pylsp",
			Command:     "pylsp",
			Extensions:  []string{".py", ".pyi"},
			LanguageID:  "python",
			RootMarkers: []string{"pyproject.toml", "setup.py", "setup.cfg", "requirements.txt", ".git"},
			Install:     "pip install python-lsp-server",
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
	}
	for _, root := range filepath.SplitList(os.Getenv("GOPATH")) {
		if root != "" {
			dirs = append(dirs, filepath.Join(root, "bin"))
		}
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		dirs = append(dirs, filepath.Join(appData, "npm"))
	}
	return dirs
}
