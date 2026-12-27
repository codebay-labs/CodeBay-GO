package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	pairLangChinese = "zh-Hans"
	pairLangEnglish = "en"
)

var (
	pairLangOverride atomic.Pointer[string]
	pairSystemOnce   sync.Once
	pairSystemLang   string
)

// detectPairLanguage resolves the desktop window language from the same
// override and system hints the main app uses.
func detectPairLanguage() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CODEBAY_LANG"))) {
	case "en":
		return pairLangEnglish
	case "zh", "zh-hans":
		return pairLangChinese
	}
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output()
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				language := strings.ToLower(strings.Trim(strings.TrimSpace(line), "\","))
				if language == "" || !strings.Contains(language, "-") {
					continue
				}
				if strings.HasPrefix(language, "zh") {
					return pairLangChinese
				}
				return pairLangEnglish
			}
		}
	}
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		value := strings.ToLower(os.Getenv(key))
		if strings.HasPrefix(value, "zh") {
			return pairLangChinese
		}
		if value != "" {
			return pairLangEnglish
		}
	}
	return pairLangChinese
}

func pairUILanguage() string {
	if language := pairLangOverride.Load(); language != nil {
		return *language
	}
	pairSystemOnce.Do(func() { pairSystemLang = detectPairLanguage() })
	return pairSystemLang
}

// setPairUILanguage pins the UI language for tests; an empty value restores
// system detection.
func setPairUILanguage(language string) {
	switch strings.ToLower(strings.TrimSpace(language)) {
	case pairLangEnglish:
		lang := pairLangEnglish
		pairLangOverride.Store(&lang)
	case "zh", pairLangChinese:
		lang := pairLangChinese
		pairLangOverride.Store(&lang)
	default:
		pairLangOverride.Store(nil)
	}
}

// t renders one interface string in the active language only.
func t(zh, en string) string {
	if pairUILanguage() == pairLangEnglish {
		return en
	}
	return zh
}
