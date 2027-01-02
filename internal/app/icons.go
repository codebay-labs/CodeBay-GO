package app

import (
	"embed"
	"path/filepath"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

//go:embed assets/fileicons/*.svg assets/agents/*.svg assets/uiicons/*.svg assets/menubaricon@2x.png
var iconFS embed.FS

var iconCache sync.Map // resource name -> *ui.SVG

// iconNameOverrides covers build files whose type is their own name and which
// upstream only knows as an extension (".makefile"), as the old app resolved
// them through symbols.
var iconNameOverrides = map[string]string{
	"makefile":         "gnu",
	"gnumakefile":      "gnu",
	"cmakelists.txt":   "cmake",
	"build.gradle":     "gradle",
	"build.gradle.kts": "gradle",
	"pom.xml":          "maven",
	"build.sbt":        "sbt",
}

// Chrome is one of the app's own line icons, by name.
func Chrome(name string) *ui.SVG {
	if cached, ok := iconCache.Load("ui:" + name); ok {
		return cached.(*ui.SVG)
	}
	data, err := iconFS.ReadFile("assets/uiicons/" + name + ".svg")
	if err != nil {
		return nil
	}
	svg, err := ui.ParseSVG(data)
	if err != nil {
		return nil
	}
	iconCache.Store("ui:"+name, svg)
	return svg
}

func loadIcon(resource string) *ui.SVG {
	if cached, ok := iconCache.Load(resource); ok {
		return cached.(*ui.SVG)
	}
	data, err := iconFS.ReadFile("assets/fileicons/" + resource + ".svg")
	if err != nil {
		return nil
	}
	svg, err := ui.ParseSVG(data)
	if err != nil {
		return nil
	}
	iconCache.Store(resource, svg)
	return svg
}

func loadAgentIcon(kind string) *ui.SVG {
	if cached, ok := iconCache.Load("agent:" + kind); ok {
		return cached.(*ui.SVG)
	}
	data, err := iconFS.ReadFile("assets/agents/" + kind + ".svg")
	if err != nil {
		return nil
	}
	svg, err := ui.ParseSVG(data)
	if err != nil {
		return nil
	}
	iconCache.Store("agent:"+kind, svg)
	return svg
}

// FileIcon is the drawing for a file or folder; falls back to the default file
// or folder icon when the pruned catalog has no specific match.
func FileIcon(path string, isDir, isOpen, isDark bool) *ui.SVG {
	if isDir {
		if svg := loadIcon(folderIconResource(filepath.Base(path), isOpen)); svg != nil {
			return svg
		}
		if isOpen {
			return loadIcon("default_folder_opened")
		}
		return loadIcon("default_folder")
	}
	base := filepath.Base(path)
	if icon, ok := iconNameOverrides[strings.ToLower(base)]; ok {
		if svg := loadIcon("file_type_" + icon); svg != nil {
			return svg
		}
	}
	if resource := fileIconResource(base, isDark); resource != "" {
		if svg := loadIcon(resource); svg != nil {
			return svg
		}
	}
	return loadIcon("file_type_text")
}

// AgentIcon is the mark of one of the built-in agents; nil when unknown.
func AgentIcon(kind string) *ui.SVG {
	switch strings.ToLower(strings.TrimPrefix(kind, "custom:")) {
	case "claudecode", "claude":
		return loadAgentIcon("claudecode")
	case "codex":
		return loadAgentIcon("codex")
	case "deepseek":
		return loadAgentIcon("deepseek")
	case "antigravity", "agy":
		return loadAgentIcon("antigravity")
	case "omp":
		return loadAgentIcon("omp")
	case "opencode":
		return loadAgentIcon("opencode")
	}
	return nil
}

// AgentMark is an agent's icon in the chrome, or a colored tile when the set
// has no drawing for it.
func AgentMark(kind string, size float32, color s.Color) ui.Element {
	if svg := AgentIcon(kind); svg != nil {
		// The vendored marks carry their own colours; Image paints them as drawn,
		// and the one that ships currentColor (opencode) takes the accent.
		return ui.Image(svg).Style(s.Width(size), s.Height(size), s.TextColor(color))
	}
	// A session with no agent — a plain shell — wears the terminal glyph: a box
	// of one colour says nothing in a tab.
	if svg := Chrome("terminal"); svg != nil {
		return ui.Icon(svg).Style(s.Width(size), s.Height(size), s.TextColor(color))
	}
	return ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/4), s.Background(color))
}

// chromeButton is a pressable row wearing one of the app's line icons. It has
// no chrome of its own: only hover and the on state paint a chip.
func (a *App) chromeButton(name string, size float32, label string, on bool, run func()) ui.Element {
	p := a.palette
	radius := float32(8)
	if size >= 36 {
		radius = 12
	}
	row := ui.Row().Style(s.Width(size), s.Height(size), s.Radius(radius), s.NoShrink(true)).Label(label)
	switch {
	case on:
		row.Style(s.Background(p.Chip))
	default:
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	color := p.Muted
	if on {
		color = p.Ink
	}
	row.Children(func() {
		ui.Box().Style(s.Width(size), s.Height(size), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			if svg := Chrome(name); svg != nil {
				ui.Icon(svg).Style(s.Width(size*0.52), s.Height(size*0.52), s.TextColor(color))
			}
		})
	})
	row.OnClick(func() {
		if run != nil {
			run()
		}
	})
	return row
}

// iconButton is a tool-sized icon button.
func (a *App) iconButton(name, label string, run func()) ui.Element {
	return a.chromeButton(name, toolButtonSize, label, false, run)
}

// toggleButton stays lit while its panel is hidden.
func (a *App) toggleButton(name, label string, on bool, run func()) ui.Element {
	return a.chromeButton(name, toolButtonSize, label, on, run)
}

// tintButton is a soft-tinted action button: one line icon plus its label, both
// in the operation's colour, so fetch / pull / push read apart at a glance.
func (a *App) tintButton(icon, label string, color s.Color, disabled bool, run func()) ui.Element {
	p := a.palette
	row := ui.Row().Style(s.Height(toolButtonSize), s.Padding(0, 9), s.Gap(5), s.Radius(agentChipRadius), s.NoShrink(true), s.Align(s.Center), s.BorderWidth(1), s.BorderColor(p.Separator)).Label(label).Tooltip(label).Disabled(disabled)
	if disabled {
		color = p.Faint
	} else {
		row.Style(s.Hover(s.Background(p.Hover)))
	}
	row.Children(func() {
		if svg := Chrome(icon); svg != nil {
			ui.Icon(svg).Style(s.Width(13), s.Height(13), s.TextColor(color), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(actionFont), s.FontWeight(500), s.TextColor(p.Ink), s.SingleLine(true), s.NoShrink(true))
	})
	if !disabled && run != nil {
		row.OnClick(run)
	}
	return row
}

// menuBarIconPNG is the template image the status item shows.
//
//go:embed assets/menubaricon@2x.png
var menuBarIconPNG []byte

// studioFileGlyph keeps the sidebar and Git list in the same line icon family.
func (a *App) studioFileGlyph(path string, isDir, opened bool, size float32) {
	icon := "file-outline"
	ink := a.palette.Muted
	if isDir {
		icon = "folder"
		if opened {
			icon = "folder-open"
		}
	} else {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".java", ".rs", ".c", ".cpp", ".h", ".html", ".css", ".vue", ".json", ".sh", ".sql", ".dart", ".kt", ".swift":
			icon = "file-code"
		case ".md", ".txt", ".csv", ".yaml", ".yml", ".toml", ".mod", ".sum":
			icon = "file-text"
		}
	}
	ui.Icon(Chrome(icon)).Style(s.Width(size), s.Height(size), s.TextColor(ink), s.NoShrink(true))
}
