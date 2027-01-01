package contextengine

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func encodeFixtureBody(t *testing.T, encoding string, body []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	switch encoding {
	case "gzip":
		w := gzip.NewWriter(&out)
		_, _ = w.Write(body)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	case "zstd":
		w, err := zstd.NewWriter(&out, zstd.WithEncoderConcurrency(1))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(body)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("unsupported fixture encoding")
	}
	return out.Bytes()
}

func TestCompressedModelRequestPreparesAndPreservesUnchanged(t *testing.T) {
	for _, coding := range []string{"gzip", "zstd"} {
		t.Run(coding, func(t *testing.T) {
			e := newTestEngine(t, "", 0)
			rt := historyRoute(t, e, "compressed-"+coding, 32000)
			plain := []byte(`{"model":"test-model","input":[{"type":"message","role":"user","content":"fixture"}]}`)
			body := encodeFixtureBody(t, coding, plain)
			req, _ := http.NewRequest(http.MethodPost, "http://fixture/v1/responses", bytes.NewReader(body))
			req.Header.Set("Content-Encoding", coding)
			meta := rt.requestMeta(req, "/v1/responses", "openai", body)
			if meta.Reason == "unparsable request" || meta.Conversation == "" || meta.Changed || !bytes.Equal(meta.Body, body) {
				t.Fatalf("compressed request not prepared/unchanged: %s changed=%t", meta.Reason, meta.Changed)
			}
		})
	}
}

func TestCompressedModelRequestFoldAndForwardEncoding(t *testing.T) {
	for _, coding := range []string{"gzip", "zstd"} {
		t.Run(coding, func(t *testing.T) {
			e := newTestEngine(t, "", 0)
			rt := historyRoute(t, e, "fold-encoding-"+coding, 4000)
			literal := strings.Repeat("fixture historical detail ", 2500)
			plain := marshalJSON(map[string]any{"model": testModel, "input": []any{map[string]any{"type": "message", "role": "user", "content": "original question"}, map[string]any{"type": "message", "role": "assistant", "content": literal}, map[string]any{"type": "message", "role": "user", "content": "latest"}}})
			compressed := encodeFixtureBody(t, coding, plain)
			up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"usage":{"input_tokens":100,"output_tokens":10}}}`+"\n\n")
			})
			base, err := rt.BindURL(up.srv.URL, "openai")
			if err != nil {
				t.Fatal(err)
			}
			req, _ := http.NewRequest(http.MethodPost, base+"/v1/responses", bytes.NewReader(compressed))
			req.Header.Set("Content-Encoding", coding)
			req.Header.Set("Authorization", "Bearer fixture")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			got := up.reqs[0]
			if got.Header.Get("Content-Encoding") != "" || len(got.Body) >= len(plain)/2 || !bytes.Contains(got.Body, []byte("ref=ctx-")) || !bytes.Contains(got.Body, []byte("latest")) || got.Header.Get("Authorization") != "Bearer fixture" {
				t.Fatalf("fold/forward content encoding inconsistent: encoding=%q bytes=%d", got.Header.Get("Content-Encoding"), len(got.Body))
			}
			reading := e.Usage(context.Background(), UsageQuery{SessionID: rt.sessionID, ProviderID: "p", Start: time.Now().Add(-time.Minute).UnixMilli(), End: time.Now().Add(time.Second).UnixMilli()})
			if reading.ProxyUsage != "measured" || reading.Input != 100 {
				t.Fatalf("usage not measured: %+v", reading)
			}
		})
	}
}

func TestCompressedRequestUnknownInvalidOrTooLargeRemainsOpaque(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "opaque", 4000)
	plain := []byte(`{"model":"test-model","input":[{"type":"message","role":"user","content":"fixture"}]}`)
	for _, tc := range []struct {
		encoding  string
		body      []byte
		integrity bool
	}{{"br", plain, false}, {"gzip", plain, false}, {"zstd", plain, false}, {"gzip, zstd", plain, false}, {"gzip", encodeFixtureBody(t, "gzip", plain), true}, {"zstd", encodeFixtureBody(t, "zstd", plain), true}, {"identity", plain, true}} {
		req, _ := http.NewRequest(http.MethodPost, "http://fixture/v1/responses", bytes.NewReader(tc.body))
		req.Header.Set("Content-Encoding", tc.encoding)
		if tc.integrity {
			req.Header.Set("Content-Digest", "fixture")
		}
		meta := rt.requestMeta(req, "/v1/responses", "openai", tc.body)
		want := "unsupported request encoding"
		if tc.integrity {
			want = "request body integrity protected"
		}
		if meta.Main || meta.Changed || meta.DecodedRequest || meta.Conversation != "" || meta.Reason != want || meta.EstTokens != 0 || !bytes.Equal(meta.Body, tc.body) {
			t.Fatalf("opaque request modified/estimated: encoding=%s reason=%s changed=%t", tc.encoding, meta.Reason, meta.Changed)
		}
	}
	for _, encoding := range []string{"gzip", "zstd"} {
		raw := encodeFixtureBody(t, encoding, bytes.Repeat([]byte("a"), 1<<20))
		if _, ok := decodeContextBody(raw, encoding, 1024); ok {
			t.Fatalf("%s expansion limit not enforced", encoding)
		}
	}
}

func TestCompressedAndIdentityRequestShareScope(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "encoding-scope", 32000)
	plain := []byte(`{"model":"test-model","instructions":"exact scope","input":[{"type":"message","role":"user","content":"same"}]}`)
	scope := ""
	for _, enc := range []string{"identity", "zstd", "gzip"} {
		body := plain
		if enc != "identity" {
			body = encodeFixtureBody(t, enc, plain)
		}
		req, _ := http.NewRequest(http.MethodPost, "http://fixture/v1/responses", bytes.NewReader(body))
		req.Header.Set("Content-Encoding", enc)
		meta := rt.requestMeta(req, "/v1/responses", "openai", body)
		if meta.Conversation == "" || meta.Changed || !bytes.Equal(meta.Body, body) {
			t.Fatal("unchanged encoded request not preserved")
		}
		if scope != "" && meta.Conversation != scope {
			t.Fatal("compression changed logical conversation")
		}
		scope = meta.Conversation
	}
}

func TestCompressedResponseAndFramedSSEMeteringPreserveWire(t *testing.T) {
	const raw = "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":83,\"output_tokens\":7}}}\n\n"
	for _, tc := range []struct{ encoding, ctype string }{{"identity", "application/octet-stream"}, {"gzip", "text/event-stream"}, {"zstd", "text/event-stream"}} {
		t.Run(tc.encoding, func(t *testing.T) {
			wire := []byte(raw)
			if tc.encoding != "identity" {
				wire = encodeFixtureBody(t, tc.encoding, wire)
			}
			e := newTestEngine(t, "", 0)
			rt := historyRoute(t, e, "response-"+tc.encoding, 32000)
			up := newUpstream(t, func(w http.ResponseWriter, r *http.Request, _ []byte) {
				w.Header().Set("Content-Type", tc.ctype)
				if tc.encoding != "identity" {
					w.Header().Set("Content-Encoding", tc.encoding)
				}
				_, _ = w.Write(wire)
			})
			base, err := rt.BindURL(up.srv.URL, "openai")
			if err != nil {
				t.Fatal(err)
			}
			req, _ := http.NewRequest(http.MethodPost, base+"/v1/responses", strings.NewReader(`{"model":"test-model","input":[{"type":"message","role":"user","content":"fixture"}]}`))
			req.Header.Set("Accept-Encoding", tc.encoding)
			response, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(response.Body)
			_ = response.Body.Close()
			if err != nil || !bytes.Equal(got, wire) {
				t.Fatal("metering changed response wire bytes")
			}
			if tc.encoding != "identity" && response.Header.Get("Content-Encoding") != tc.encoding {
				t.Fatal("metering changed response encoding")
			}
			r := e.Usage(context.Background(), UsageQuery{SessionID: rt.sessionID, ProviderID: "p", Start: time.Now().Add(-time.Minute).UnixMilli(), End: time.Now().Add(time.Second).UnixMilli()})
			if r.ProxyUsage != "measured" || r.Input != 83 || r.Output != 7 {
				t.Fatalf("response usage not recovered: %+v", r)
			}
		})
	}
}

func TestOpaqueSignedRequestCannotReplaceConfirmedMainMeter(t *testing.T) {
	e := newTestEngine(t, "", 0)
	rt := historyRoute(t, e, "opaque-meter", 32000)
	plain := []byte(`{"model":"test-model","input":[{"type":"message","role":"user","content":"fixture"}]}`)
	primary := rt.prepare(plain, "openai", "/v1/responses", testModel, "primary")
	meter := rt.beginMainMeter(primary)
	rt.finishMainMeter(meter, usageSample{found: true, input: 840, output: 12})
	for _, hdr := range []string{"Content-Digest", "Content-MD5", "Digest", "Signature", "Signature-Input"} {
		req, _ := http.NewRequest(http.MethodPost, "http://fixture/v1/responses", bytes.NewReader(plain))
		req.Header.Set(hdr, "fixture")
		meta := rt.requestMeta(req, "/v1/responses", "openai", plain)
		if meta.Main || meta.Changed || !bytes.Equal(meta.Body, plain) || rt.beginMainMeter(meta) != nil {
			t.Fatalf("signed opaque request replaced main meter: %s", hdr)
		}
		rt.recordUsage(meta, usageSample{found: true, input: 200, output: 1}, 0, time.Now())
	}
	reading := e.Usage(context.Background(), UsageQuery{SessionID: rt.sessionID, ProviderID: "p", Start: time.Now().Add(-time.Minute).UnixMilli(), End: time.Now().Add(time.Second).UnixMilli()})
	if reading.Input != 840 || reading.Output != 12 || reading.ProxyUsage != "measured" {
		t.Fatalf("opaque auxiliary replaced confirmed main: %+v", reading)
	}
}
