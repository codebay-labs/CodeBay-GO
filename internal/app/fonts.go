package app

import (
	"sort"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

// designFamilies is the stack the terminal falls back through when the user has
// not chosen a family, in the Swift app's order.
var designFamilies = []string{"JetBrains Mono", "JetBrainsMono-Regular", "SF Mono", "SFMono-Regular", "Menlo"}

var (
	monoOnce     sync.Once
	monoFamilies []string
)

// monospaceFamilies lists the installed families a terminal can use. mygo caches
// the system's list, and the filter runs once here.
func monospaceFamilies() []string {
	monoOnce.Do(func() {
		for _, family := range ui.FontFamilies() {
			if family.Monospaced {
				monoFamilies = append(monoFamilies, family.Name)
			}
		}
		sort.Slice(monoFamilies, func(i, j int) bool {
			return strings.ToLower(monoFamilies[i]) < strings.ToLower(monoFamilies[j])
		})
	})
	return monoFamilies
}

// defaultMonoFamily is the first family of the stack that is installed.
func defaultMonoFamily() string {
	installed := monospaceFamilies()
	for _, candidate := range designFamilies {
		for _, family := range installed {
			if strings.EqualFold(family, candidate) {
				return family
			}
		}
	}
	if len(installed) > 0 {
		return installed[0]
	}
	return "Menlo"
}

// matchingMonoFamilies are the families whose name contains the query, best
// first: a name that starts with it, then one that merely contains it.
func matchingMonoFamilies(query string) []string {
	trimmed := strings.ToLower(strings.TrimSpace(query))
	var prefixed, contained []string
	for _, family := range monospaceFamilies() {
		lowered := strings.ToLower(family)
		if trimmed == "" {
			if isDesignFamily(family) {
				prefixed = append(prefixed, family)
			}
			continue
		}
		if lowered == trimmed {
			continue
		}
		switch {
		case strings.HasPrefix(lowered, trimmed):
			prefixed = append(prefixed, family)
		case strings.Contains(lowered, trimmed):
			contained = append(contained, family)
		}
	}
	out := append(prefixed, contained...)
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

func isDesignFamily(name string) bool {
	for _, candidate := range designFamilies {
		if strings.EqualFold(candidate, name) {
			return true
		}
	}
	return false
}

var (
	allOnce     sync.Once
	allFamilies []string
)

// allInstalledFamilies lists every family the system has, monospaced or not.
func allInstalledFamilies() []string {
	allOnce.Do(func() {
		for _, family := range ui.FontFamilies() {
			allFamilies = append(allFamilies, family.Name)
		}
	})
	return allFamilies
}

// glyphFallbacks are the families that carry what a plain mono does not: the
// prompt separators and icons a Nerd Font draws, and the system's symbols.
// The monospaced faces come first: a proportional fallback would widen a cell
// and break the grid.
var glyphFallbacks = []string{
	"JetBrainsMonoNL Nerd Font Mono",
	"JetBrainsMono Nerd Font Mono",
	"Sarasa Term SC Nerd",
	"FiraCode Nerd Font Mono",
	"Hack Nerd Font Mono",
	"Symbols Nerd Font Mono",
	"Apple Symbols",
}

// monoFamilyChain is the terminal's font setting: a list, so a glyph the first
// family has no shape for comes from the next one instead of a missing-glyph box.
func monoFamilyChain(chosen string) string {
	base := strings.TrimSpace(chosen)
	if base == "" {
		base = defaultMonoFamily()
	}
	parts := []string{base}
	installed := allInstalledFamilies()
	for _, candidate := range glyphFallbacks {
		if strings.EqualFold(candidate, base) {
			continue
		}
		for _, family := range installed {
			if strings.EqualFold(family, candidate) {
				parts = append(parts, family)
				break
			}
		}
	}
	return strings.Join(parts, ", ")
}
