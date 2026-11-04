package app

import "testing"

func TestLanguageSwitchChangesStrings(tt *testing.T) {
	defer setUILanguage(uiLanguage())
	setUILanguage("zh-Hans")
	if got := t("新建会话", "New Session"); got != "新建会话" {
		tt.Fatalf("zh = %q", got)
	}
	setUILanguage("en")
	if got := t("新建会话", "New Session"); got != "New Session" {
		tt.Fatalf("en = %q", got)
	}
}

func TestLanguageSettingResolution(tt *testing.T) {
	defer setUILanguage(uiLanguage())
	setLanguageFromSetting("en")
	if uiLanguage() != "en" {
		tt.Fatalf("explicit en resolved to %q", uiLanguage())
	}
	setLanguageFromSetting("zh-Hans")
	if uiLanguage() != "zh-Hans" {
		tt.Fatalf("explicit zh resolved to %q", uiLanguage())
	}
}
