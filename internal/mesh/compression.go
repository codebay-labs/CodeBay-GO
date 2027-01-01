package mesh

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const (
	gzipEncoding        = "gzip"
	minCompressionBytes = 4 << 10
)

// Try compression only when its size savings justify its extra CPU and a
// second buffer. The capped writer aborts an unprofitable compression early.
var errNoCompressionBenefit = errors.New("compression would not save enough bytes")

type cappedBuffer struct {
	bytes.Buffer
	limit int
}

func (w *cappedBuffer) Write(p []byte) (int, error) {
	if len(p) > w.limit-w.Len() {
		return 0, errNoCompressionBenefit
	}
	return w.Buffer.Write(p)
}

func compressPayload(raw []byte, allowed bool) ([]byte, string) {
	if !allowed || len(raw) < minCompressionBytes {
		return raw, ""
	}
	// Require at least 5% savings and use BestSpeed on the background path.
	w := &cappedBuffer{limit: len(raw) - max(64, len(raw)/20)}
	z, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return raw, ""
	}
	_, writeErr := z.Write(raw)
	closeErr := z.Close()
	if writeErr != nil || closeErr != nil {
		return raw, ""
	}
	return w.Bytes(), gzipEncoding
}

func validEncoding(value string) bool { return value == "" || value == gzipEncoding }

func boundedRead(r io.Reader, limit int) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(b) > limit {
		return nil, errors.New("mesh payload exceeds size limit")
	}
	return b, nil
}

func decodePayload(raw []byte, encoding string, limit int) ([]byte, error) {
	if len(raw) > limit {
		return nil, errors.New("mesh wire payload exceeds size limit")
	}
	switch encoding {
	case "":
		return raw, nil
	case gzipEncoding:
		z, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		defer z.Close()
		// Read through EOF so the gzip CRC and length are checked, even
		// when a complete JSON prefix was already received.
		return boundedRead(z, limit)
	default:
		return nil, errors.New("unsupported mesh payload encoding")
	}
}

func acceptsGzip(header string) bool {
	for _, item := range strings.Split(header, ",") {
		fields := strings.Split(item, ";")
		if !strings.EqualFold(strings.TrimSpace(fields[0]), gzipEncoding) {
			continue
		}
		quality := 1.0
		for _, field := range fields[1:] {
			k, v, ok := strings.Cut(strings.TrimSpace(field), "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if err != nil || q < 0 || q > 1 {
					quality = 0
				} else {
					quality = q
				}
			}
		}
		if quality > 0 {
			return true
		}
	}
	return false
}

// HTTP's standard gzip negotiation lets old Go clients transparently
// decompress and clients without gzip support continue to receive raw JSON.
func writeMeshJSON(w http.ResponseWriter, r *http.Request, value any, limit int) {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > limit {
		http.Error(w, "mesh payload unavailable", http.StatusServiceUnavailable)
		return
	}
	body, encoding := compressPayload(raw, acceptsGzip(strings.Join(r.Header.Values("Accept-Encoding"), ",")))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Add("Vary", "Accept-Encoding")
	if encoding != "" {
		w.Header().Set("Content-Encoding", encoding)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

func readMeshHTTPJSON(resp *http.Response, limit int, out any) error {
	// Standard Go Transport may already have transparently decompressed the
	// body and removed Content-Encoding. For explicitly negotiated/manual
	// clients, bound both encoded and decoded sizes.
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	raw, err := boundedRead(resp.Body, limit)
	if err != nil {
		return err
	}
	raw, err = decodePayload(raw, encoding, limit)
	if err != nil {
		return err
	}
	// Unmarshal rejects trailing JSON; a partial gzip transfer cannot be
	// accepted simply because one valid JSON value appeared before EOF.
	return json.Unmarshal(raw, out)
}
