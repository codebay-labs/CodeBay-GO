package contextengine

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const maxDecodedContextBody int64 = 64 << 20

// contextBodyEncoding accepts only a single explicit HTTP content encoding.
// Stacked, ambiguous or unknown encodings remain opaque and are relayed.
func contextBodyEncoding(headers http.Header) string {
	values := headers.Values("Content-Encoding")
	if len(values) == 0 {
		return "identity"
	}
	if len(values) != 1 {
		return "unsupported"
	}
	switch strings.ToLower(strings.TrimSpace(values[0])) {
	case "", "identity":
		return "identity"
	case "gzip":
		return "gzip"
	case "zstd":
		return "zstd"
	default:
		return "unsupported"
	}
}

// decodeContextBody bounds both inflated size and zstd window/memory. An
// invalid or oversized encoded body is only ineligible for rewriting; it
// remains byte-identical on the upstream transport.
func decodeContextBody(raw []byte, encoding string, limit int64) ([]byte, bool) {
	if int64(len(raw)) > limit {
		return nil, false
	}
	if encoding == "identity" {
		return raw, true
	}
	var reader io.Reader
	switch encoding {
	case "gzip":
		r, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, false
		}
		defer r.Close()
		reader = r
	case "zstd":
		r, err := zstd.NewReader(bytes.NewReader(raw), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(uint64(maxDecodedContextBody)), zstd.WithDecoderMaxWindow(uint64(maxDecodedContextBody)))
		if err != nil {
			return nil, false
		}
		defer r.Close()
		reader = r
	default:
		return nil, false
	}
	decoded, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || int64(len(decoded)) > limit {
		return nil, false
	}
	return decoded, true
}

func hasBodyIntegrityHeaders(h http.Header) bool {
	for _, key := range []string{"Content-MD5", "Digest", "Content-Digest", "Signature", "Signature-Input"} {
		if len(h.Values(key)) != 0 {
			return true
		}
	}
	return false
}

// Some gateways send HTTP event streams with a generic content type. Only an
// explicit SSE frame prefix may use the fallback scanner; arbitrary JSON is
// still parsed by the original bounded JSON path.
func framedSSEBody(raw []byte) bool {
	b := bytes.TrimSpace(raw)
	return bytes.HasPrefix(b, []byte("data:")) || bytes.HasPrefix(b, []byte("event:")) || bytes.HasPrefix(b, []byte(":"))
}
