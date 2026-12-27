package chatbridge

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"regexp"
	"strings"
)

var presetAvatar = regexp.MustCompile(`^((portrait|group):([1-9]|1[0-6])|text:(solid|ring):[0-6])$`)

// Only built-in keys and the desktop's square JPEGs may leave the daemon.
func safeAvatar(key string) string {
	if presetAvatar.MatchString(key) {
		return key
	}
	data, ok := strings.CutPrefix(key, "photo:")
	if !ok || len(data) > 128<<10 {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return ""
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != 160 || cfg.Height != 160 {
		return ""
	}
	return key
}
