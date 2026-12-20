// Package codebay exposes metadata shared by the desktop window and the daemon.
package codebay

import (
	_ "embed"
	"encoding/json"
	"strings"
)

//go:embed mygo.json
var mygoManifest []byte

// Version is the semantic version declared in mygo.json (for example "2.6.11").
var Version = parseManifestVersion(mygoManifest)

func parseManifestVersion(raw []byte) string {
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return ""
	}
	return strings.TrimSpace(manifest.Version)
}
