package app

import (
	"embed"
	"path/filepath"
	"strings"
	"sync"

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

// FileIcon is the drawing for a file or folder; nil when the set has none.
func FileIcon(path string, isDir, isOpen, isDark bool) *ui.SVG {
	if isDir {
		return loadIcon(folderIconResource(filepath.Base(path), isOpen))
	}
	base := filepath.Base(path)
	if icon, ok := iconNameOverrides[strings.ToLower(base)]; ok {
		return loadIcon("file_type_" + icon)
	}
	if resource := fileIconResource(base, isDark); resource != "" {
		return loadIcon(resource)
	}
	return nil

}

// AgentIcon is the mark of one of the six built-in agents; nil when unknown.
func AgentIcon(kind string) *ui.SVG {
	switch strings.ToLower(strings.TrimPrefix(kind, "custom:")) {
	case "claudecode", "claude":
		return loadAgentIcon("claudecode")
	case "codex":
		return loadAgentIcon("codex")
	case "deepseek":
		return loadAgentIcon("deepseek")
	case "omp":
		return loadAgentIcon("omp")
	case "opencode":
		return loadAgentIcon("opencode")
	case "pi":
		return loadAgentIcon("pi")
	}
	return nil
}

// AgentMark is an agent's icon in the chrome, or a colored tile when the set
// has no drawing for it.
func AgentMark(c *ui.Context, kind string, size float32, color ui.Color) ui.Element {
	if svg := AgentIcon(kind); svg != nil {
		// The vendored marks carry their own colours; Image paints them as drawn,
		// and the one that ships currentColor (opencode) takes the accent.
		return ui.Image(c, svg).Size(size, size).TextColor(color)
	}
	// A session with no agent — a plain shell — wears the terminal glyph: a box
	// of one colour says nothing in a tab.
	if svg := Chrome("terminal"); svg != nil {
		return ui.Icon(c, svg).Size(size, size).TextColor(color)
	}
	return ui.Box(c).Width(size).Height(size).Radius(size / 4).Background(color)
}

// chromeButton is a pressable row wearing one of the app's line icons. It has
// no chrome of its own: only hover and the on state paint a chip.
func (a *App) chromeButton(c *ui.Context, name string, size float32, label string, on bool, run func()) ui.Element {
	p := a.palette
	radius := float32(8)
	if size >= 36 {
		radius = 12
	}
	row := ui.Row(c).Width(size).Height(size).Radius(radius).Shrink(0).Label(label)
	switch {
	case on:
		row.Background(p.Chip)
	case row.Hovered():
		row.Background(p.Hover)
	}
	color := p.Muted
	if on {
		color = p.Ink
	}
	row.Children(func() {
		ui.Box(c).Width(size).Height(size).Center().Children(func() {
			if svg := Chrome(name); svg != nil {
				ui.Icon(c, svg).Size(size*0.52, size*0.52).TextColor(color)
			}
		})
	})
	if row.Clicked() && run != nil {
		run()
	}
	return row
}

// iconButton is a tool-sized icon button.
func (a *App) iconButton(c *ui.Context, name, label string, run func()) ui.Element {
	return a.chromeButton(c, name, toolButtonSize, label, false, run)
}

// toggleButton stays lit while its panel is hidden.
func (a *App) toggleButton(c *ui.Context, name, label string, on bool, run func()) ui.Element {
	return a.chromeButton(c, name, toolButtonSize, label, on, run)
}

// addButton is a bordered button with a plus glyph before its label, so the
// plus is drawn rather than typed.
func (a *App) addButton(c *ui.Context, label string, height float32, fill bool, run func()) {
	p := a.palette
	button := ui.Row(c).Height(height).PaddingStart(10).PaddingEnd(12).Radius(6).Gap(5).
		Background(p.Surface).Border(1, p.Separator).AlignItems(ui.Center).Label(label)
	if fill {
		button.FillWidth()
	}
	if button.Hovered() {
		button.Background(p.Hover)
	}
	button.Children(func() {
		if svg := Chrome("plus"); svg != nil {
			ui.Icon(c, svg).Size(10, 10).TextColor(p.Muted)
		}
		ui.Text(c, label).FontSize(11).TextColor(p.Ink)
	})
	if button.Clicked() {
		run()
	}
}

// tintButton is a soft-tinted action button: one line icon plus its label, both
// in the operation's colour, so fetch / pull / push read apart at a glance.
func (a *App) tintButton(c *ui.Context, icon, label string, color ui.Color, disabled bool, run func()) ui.Element {
	p := a.palette
	row := ui.Row(c).Height(22).Padding(0, 8).Gap(5).Radius(6).AlignItems(ui.Center).
		Label(label).Disabled(disabled).Border(1, p.Separator)
	if disabled {
		color = p.Faint
	} else if row.Hovered() {
		row.Background(p.Hover)
	}
	row.Children(func() {
		if svg := Chrome(icon); svg != nil {
			ui.Icon(c, svg).Size(11, 11).TextColor(color)
		}
		ui.Text(c, label).FontSize(10).TextColor(p.Ink).MaxLines(1)
	})
	if !disabled && row.Clicked() && run != nil {
		run()
	}
	return row
}

// menuBarIconPNG is the template image the status item shows.
//
//go:embed assets/menubaricon@2x.png
var menuBarIconPNG []byte
