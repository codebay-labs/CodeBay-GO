package app

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
)

// uiLang is the language the window draws in: "en" or "zh-Hans". The views
// read it through t, so one switch repaints every string.
var uiLang atomic.Pointer[string]

// setLanguageFromSetting resolves settings.json's language: an explicit code
// wins, and "" follows the user's preferred languages.
func setLanguageFromSetting(setting string) {
	switch setting {
	case "en":
		setUILanguage("en")
	case "zh-Hans", "zh":
		setUILanguage("zh-Hans")
	default:
		setUILanguage(systemLanguage())
	}
}

var (
	systemLanguageOnce sync.Once
	systemLanguageCode string
)

// systemLanguage reads the user's first language without touching the app loop:
// mygo's own locale call blocks when no event loop is running, which is every
// unit test and the headless render.
func systemLanguage() string {
	systemLanguageOnce.Do(func() {
		systemLanguageCode = "zh-Hans"
		// CODEBAY_LANG pins the language where the machine's own cannot be
		// chosen, as on a CI runner, whose tests are written against zh-Hans.
		switch strings.ToLower(os.Getenv("CODEBAY_LANG")) {
		case "en":
			systemLanguageCode = "en"
			return
		case "zh", "zh-hans":
			return
		}
		if runtime.GOOS == "darwin" {
			out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output()
			if err != nil {
				return
			}
			for _, line := range strings.Split(string(out), "\n") {
				language := strings.ToLower(strings.Trim(strings.TrimSpace(line), "\","))
				if language == "" || !strings.Contains(language, "-") {
					continue
				}
				if strings.HasPrefix(language, "zh") {
					systemLanguageCode = "zh-Hans"
				} else {
					systemLanguageCode = "en"
				}
				return
			}
			return
		}
		for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
			value := strings.ToLower(os.Getenv(key))
			if strings.HasPrefix(value, "zh") {
				systemLanguageCode = "zh-Hans"
				return
			}
			if value != "" {
				systemLanguageCode = "en"
				return
			}
		}
	})
	return systemLanguageCode
}

func setUILanguage(language string) {
	if language != "en" {
		language = "zh-Hans"
	}
	uiLang.Store(&language)
}

// uiLanguage is what t answers in.
func uiLanguage() string {
	if language := uiLang.Load(); language != nil {
		return *language
	}
	return "zh-Hans"
}

// platformLocale is the language last handed to MyGo, so a reload that keeps
// the language does not write the locale file again.
var platformLocale string

// syncPlatformLocale makes MyGo's own windows — the update window above all —
// show the language the app shows, instead of the OS locale the updater would
// otherwise follow. Only the live app has a locale to set: tests and the
// headless render run no event loop, so they keep the language to themselves.
func syncPlatformLocale() {
	if !mygo.App.IsReady() {
		return
	}
	lang := uiLanguage()
	if lang == platformLocale {
		return
	}
	platformLocale = lang
	mygo.App.SetLocale(lang)
}

// t is one interface string in both languages it is written in. The two texts
// are neighbours on purpose: a translation cannot drift from its source, and a
// missing one is a compile error rather than a runtime fallback.
func t(zh, en string) string {
	if uiLanguage() == "en" {
		return en
	}
	return zh
}
