package app

import (
	"embed"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:embed assets/fileicons/*.svg assets/agents/*.svg assets/uiicons/*.svg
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
		return ui.Icon(c, svg).Size(size, size).TextColor(color)
	}
	return ui.Box(c).Width(size).Height(size).Radius(size / 4).Background(color)
}

// iconButton is a square tool button wearing one of the app's line icons.
func (a *App) iconButton(c *ui.Context, name, label string, run func()) ui.Element {
	p := a.palette
	button := ui.Button(c, "").Width(toolButtonSize).Height(toolButtonSize).Radius(8).
		Border(0, p.Hover).Label(label)
	if button.Hovered() {
		button.Background(p.Hover)
	}
	button.Padding(0)
	button.Children(func() {
		ui.Row(c).Fill().Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			if svg := Chrome(name); svg != nil {
				ui.Icon(c, svg).Size(15, 15).TextColor(p.Muted)
			}
		})
	})
	if button.Clicked() && run != nil {
		run()
	}
	return button
}

// toggleButton is an icon button that stays lit while its panel is hidden, so
// the strip says which columns the window is showing.
func (a *App) toggleButton(c *ui.Context, name, label string, on bool, run func()) ui.Element {
	p := a.palette
	button := ui.Button(c, "").Width(toolButtonSize).Height(toolButtonSize).Radius(8).
		Border(0, p.Hover).Label(label)
	switch {
	case on:
		button.Background(p.Chip)
	case button.Hovered():
		button.Background(p.Hover)
	}
	button.Padding(0)
	button.Children(func() {
		color := p.Muted
		if on {
			color = p.Ink
		}
		ui.Row(c).Fill().Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			if svg := Chrome(name); svg != nil {
				ui.Icon(c, svg).Size(15, 15).TextColor(color)
			}
		})
	})
	if button.Clicked() && run != nil {
		run()
	}
	return button
}
