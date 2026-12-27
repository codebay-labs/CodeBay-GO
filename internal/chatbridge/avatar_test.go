package chatbridge

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"testing"
)

func TestMobileAvatarAllowlist(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 160, 160)), nil); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"photo:" + base64.StdEncoding.EncodeToString(buf.Bytes()), "portrait:16", "group:9", "text:ring:3", "text:solid:0"} {
		if safeAvatar(key) != key {
			t.Fatal("desktop avatar rejected")
		}
	}
	for _, key := range []string{"portrait:0", "group:17", "text:ring:9", "photo:YWJj", "file:///avatar", "https://example.com/avatar"} {
		if safeAvatar(key) != "" {
			t.Fatal("invalid avatar accepted")
		}
	}
}
