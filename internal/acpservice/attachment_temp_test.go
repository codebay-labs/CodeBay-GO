package acpservice

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

// TestWriteAttachmentTempLandsBytes: an inline picture an agent cannot take as
// an image block lands on disk with its extension, so the resource_link the
// prompt falls back to points at real bytes.
func TestWriteAttachmentTempLandsBytes(t *testing.T) {
	payload := base64.StdEncoding.EncodeToString([]byte("png-bytes"))
	path, err := writeAttachmentTemp(Attachment{Data: payload, MimeType: "image/png"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	if !strings.HasSuffix(path, ".png") {
		t.Fatalf("temp name = %q, want .png suffix", path)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "png-bytes" {
		t.Fatalf("landed bytes = %q err=%v", data, err)
	}
}
