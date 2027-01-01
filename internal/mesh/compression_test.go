package mesh

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func TestMeshCompressionBoundsAndThreshold(t *testing.T) {
	small := []byte(`{"ready":true}`)
	if body, encoding := compressPayload(small, true); encoding != "" || !bytes.Equal(body, small) {
		t.Fatal("small payload should remain raw")
	}
	text := []byte(strings.Repeat("multilingual message JSON 组网同步\n", 4096))
	compressed, encoding := compressPayload(text, true)
	if encoding != gzipEncoding || len(compressed) > len(text)/10 {
		t.Fatalf("unexpected text compression ratio: %d/%d", len(compressed), len(text))
	}
	t.Logf("text payload: %d -> %d bytes (%.1f%% saved)", len(text), len(compressed), 100*(1-float64(len(compressed))/float64(len(text))))
	decoded, err := decodePayload(compressed, encoding, len(text))
	if err != nil || !bytes.Equal(decoded, text) {
		t.Fatal("roundtrip", err)
	}
	if _, err = decodePayload(compressed, encoding, len(text)-1); err == nil {
		t.Fatal("oversized decoded payload accepted")
	}
	if _, err = decodePayload(compressed[:len(compressed)-4], encoding, len(text)); err == nil {
		t.Fatal("truncated gzip accepted")
	}
	corrupt := bytes.Clone(compressed)
	corrupt[len(corrupt)-8] ^= 1
	if _, err = decodePayload(corrupt, encoding, len(text)); err == nil {
		t.Fatal("bad checksum accepted")
	}
	noise := make([]byte, 64<<10)
	_, _ = rand.New(rand.NewSource(1)).Read(noise)
	if body, enc := compressPayload(noise, true); enc != "" || !bytes.Equal(body, noise) {
		t.Fatal("unprofitable compression used")
	}
	for _, value := range []string{"identity", "gzip;q=0", "gzip;q=broken", "br"} {
		if acceptsGzip(value) {
			t.Fatalf("unsupported gzip preference: %q", value)
		}
	}
	for _, value := range []string{"gzip", "br, GZIP;q=0.8"} {
		if !acceptsGzip(value) {
			t.Fatalf("gzip preference lost: %q", value)
		}
	}
}

func TestMeshHTTPRejectsTruncatedGzipAfterValidJSON(t *testing.T) {
	value := map[string]string{"text": strings.Repeat("a", 64<<10)}
	raw, _ := json.Marshal(value)
	wire, encoding := compressPayload(raw, true)
	if encoding != gzipEncoding {
		t.Fatal("fixture not compressed")
	}
	for _, auto := range []bool{true, false} {
		t.Run(fmt.Sprint(auto), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Encoding", gzipEncoding)
				_, _ = w.Write(wire[:len(wire)-4])
			}))
			defer srv.Close()
			client := &http.Client{Transport: &http.Transport{DisableCompression: !auto}}
			defer client.CloseIdleConnections()
			resp, err := client.Get(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var got map[string]string
			if err = readMeshHTTPJSON(resp, pageLimit, &got); err == nil {
				t.Fatal("valid JSON with incomplete gzip footer accepted")
			}
		})
	}
}

func meshCompressionHTTPClient(t *testing.T, source, caller Config, r Relay, manual bool) *http.Client {
	t.Helper()
	peer := source.Peers[source.Node]
	cert, err := tls.X509KeyPair([]byte(caller.Peers[caller.Node].Certificate), []byte(caller.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(peer.Certificate)) {
		t.Fatal("invalid fixture certificate")
	}
	tr := &http.Transport{DisableCompression: manual, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, RootCAs: roots, ServerName: name(source.Node)}, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		if r.URL != "" {
			return r.dial(ctx, source.Workspace, source.Node)
		}
		d := net.Dialer{Timeout: 2 * time.Second}
		return d.DialContext(ctx, "tcp4", peer.Address)
	}}
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

// Request actual server pages and snapshots over both mTLS TCP and the
// existing encrypted Relay stream; inspect encoded wire bodies and old-client
// raw responses separately from Go's transparent decompression.
func TestMeshHTTPCompressionDirectAndRelay(t *testing.T) {
	for _, route := range []string{"direct", "relay"} {
		t.Run(route, func(t *testing.T) {
			cfg, err := Provision(meshTestAddresses(t, 2))
			if err != nil {
				t.Fatal(err)
			}
			var r Relay
			if route == "relay" {
				r = meshTestRelay(t)
				for i := range cfg {
					cfg[i].Managed = true
				}
				for slot, p := range cfg[0].Peers {
					p.Address = ""
					cfg[0].Peers[slot] = p
				}
			}
			store := meshTestStore(t)
			ch, err := store.CreateChannel(channels.Channel{Name: "compression group", ProjectKey: "backend/api"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = store.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: strings.Repeat("协作 JSON payload\n", 32<<10)}); err != nil {
				t.Fatal(err)
			}
			if _, err = store.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: "old body to omit", CreatedAt: time.Now().AddDate(0, 0, -30)}); err != nil {
				t.Fatal(err)
			}
			if _, err = store.EnableMeshWithHistory(cfg[0].Workspace, 1, 365); err != nil {
				t.Fatal(err)
			}
			n, err := StartWithRelay(cfg[0], store, nil, r)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(n.Close)
			manual := meshCompressionHTTPClient(t, cfg[0], cfg[1], r, true)
			auto := meshCompressionHTTPClient(t, cfg[0], cfg[1], r, false)
			cutoff := defaultCutoff()
			request := func(client *http.Client, encoding string, snapshot bool) (*http.Response, error) {
				url := "https://" + name(1) + "/v1/changes?after=0"
				if snapshot {
					url += "&bootstrap=1"
				}
				req, err := http.NewRequest(http.MethodGet, url, nil)
				if err != nil {
					return nil, err
				}
				req.Header.Set("Mesh-Workspace", cfg[0].Workspace)
				req.Header.Set(receiptHeader, strconv.Itoa(channels.MeshReceiptVersion))
				if encoding != "" {
					req.Header.Set("Accept-Encoding", encoding)
				}
				if snapshot {
					req.Header.Set(cutoffHeader, strconv.FormatInt(cutoff, 10))
					req.Header.Set(knownHeader, base64.RawURLEncoding.EncodeToString([]byte("{}")))
				}
				return client.Do(req)
			}
			meshTestWait(t, func() bool {
				resp, e := request(manual, "identity", false)
				if e != nil {
					return false
				}
				defer resp.Body.Close()
				_, _ = io.Copy(io.Discard, resp.Body)
				return resp.StatusCode == 200
			})
			for _, snapshot := range []bool{false, true} {
				fetch := func(encoding string) (*http.Response, []byte) {
					resp, e := request(manual, encoding, snapshot)
					if e != nil {
						t.Fatal(e)
					}
					defer resp.Body.Close()
					if resp.StatusCode != 200 {
						t.Fatalf("HTTP %d snapshot=%t", resp.StatusCode, snapshot)
					}
					if (resp.Header.Get(snapshotHeader) == "1") != snapshot {
						t.Fatal("unexpected response type")
					}
					body, e := io.ReadAll(resp.Body)
					if e != nil {
						t.Fatal(e)
					}
					return resp, body
				}
				rawResp, raw := fetch("identity")
				zipResp, zipped := fetch("gzip")
				if rawResp.Header.Get("Content-Encoding") != "" || zipResp.Header.Get("Content-Encoding") != gzipEncoding {
					t.Fatal("HTTP negotiation mismatch")
				}
				decoded, e := decodePayload(zipped, gzipEncoding, pageLimit)
				if e != nil || !bytes.Equal(decoded, raw) {
					t.Fatalf("HTTP content mismatch snapshot=%t: %v", snapshot, e)
				}
				if len(zipped) > len(raw)/5 {
					t.Fatalf("expected bandwidth reduction: %d/%d", len(zipped), len(raw))
				}
				t.Logf("%s snapshot=%t: %d -> %d bytes (%.1f%% saved)", route, snapshot, len(raw), len(zipped), 100*(1-float64(len(zipped))/float64(len(raw))))
				// Default Go behavior transparently handles Content-Encoding.
				resp, e := request(auto, "", snapshot)
				if e != nil {
					t.Fatal(e)
				}
				if !resp.Uncompressed {
					resp.Body.Close()
					t.Fatal("Go auto gzip decode was not exercised")
				}
				var actual, want any
				if e = json.Unmarshal(raw, &want); e != nil {
					t.Fatal(e)
				}
				e = readMeshHTTPJSON(resp, pageLimit, &actual)
				resp.Body.Close()
				if e != nil || !reflect.DeepEqual(actual, want) {
					t.Fatalf("auto decoded page/snapshot mismatch: %v", e)
				}
			}
		})
	}
}

func meshSSHCompressionPair(t *testing.T, bounded bool) (*Network, *Network, *channels.Store, *channels.Store) {
	t.Helper()
	a, b := meshTestStore(t), meshTestStore(t)
	ca, e := Identity("", 1, "")
	if e != nil {
		t.Fatal(e)
	}
	cb, e := Identity(ca.Workspace, 2, "")
	if e != nil {
		t.Fatal(e)
	}
	ca.Peers[2] = cb.Peers[2]
	cb.Peers = ca.Peers
	cb.BoundedJoin = bounded
	na, e := Start(ca, a, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(na.Close)
	nb, e := Start(cb, b, nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(nb.Close)
	return na, nb, a, b
}

func TestMeshSSHCompressionNegotiation(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%t", legacy), func(t *testing.T) {
			na, nb, a, b := meshSSHCompressionPair(t, false)
			seed := func(store *channels.Store, name string) channels.Message {
				ch, e := store.CreateChannel(channels.Channel{Name: name, ProjectKey: "backend/api"})
				if e != nil {
					t.Fatal(e)
				}
				msg, e := store.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: strings.Repeat(name+" gzip json\n", 48<<10)})
				if e != nil {
					t.Fatal(e)
				}
				return msg
			}
			fromA, fromB := seed(a, "alpha"), seed(b, "beta")
			var exchange Exchange
			// Malformed compressed payload must not advance the durable cursor.
			bad := protocol.MeshExchange{Workspace: na.Store.Workspace, From: 1, AcceptGzip: true, Encoding: gzipEncoding, Data: []byte("bad gzip")}
			if _, err := exchange.Serve(nb, bad, nil); err == nil {
				t.Fatal("bad gzip accepted")
			}
			if cursor, err := nb.Store.Cursor(1); err != nil || cursor != 0 {
				t.Fatal("invalid payload changed cursor")
			}
			var up, down int
			var zippedUp, zippedDown bool
			call := func(_ context.Context, q protocol.MeshExchange) (protocol.MeshReply, error) {
				if len(q.Data) > 0 {
					up += len(q.Data)
					zippedUp = zippedUp || q.Encoding == gzipEncoding
				}
				if legacy {
					// Legacy binaries ignore unknown capability fields and omit
					// both response fields. Their upload stays uncompressed.
					if q.Encoding != "" {
						t.Fatal("new client compressed for unsupported peer")
					}
					q.AcceptGzip = false
				}
				resp, e := exchange.Serve(nb, q, nil)
				down += len(resp.Data)
				zippedDown = zippedDown || resp.Encoding == gzipEncoding
				if legacy {
					resp.AcceptGzip = false
					if resp.Encoding != "" {
						t.Fatal("legacy request got compressed response")
					}
				}
				return resp, e
			}
			for range 6 {
				if _, err := na.SyncSSH(context.Background(), 2, call, nil); err != nil {
					t.Fatal(err)
				}
				ma, ea := a.GetMessage(fromB.ID)
				mb, eb := b.GetMessage(fromA.ID)
				if ea == nil && eb == nil && ma.Text == fromB.Text && mb.Text == fromA.Text {
					break
				}
			}
			ma, ea := a.GetMessage(fromB.ID)
			mb, eb := b.GetMessage(fromA.ID)
			if ea != nil || eb != nil || ma.Text != fromB.Text || mb.Text != fromA.Text {
				t.Fatal("SSH roundtrip lost message", ea, eb)
			}
			if zippedUp == legacy || zippedDown == legacy {
				t.Fatalf("wrong compression negotiation up=%t down=%t", zippedUp, zippedDown)
			}
			if !legacy && (up > len(fromA.Text)/5 || down > len(fromB.Text)/5) {
				t.Fatalf("expected meaningful bandwidth reduction up=%d down=%d", up, down)
			}
			if legacy && (up < len(fromA.Text) || down < len(fromB.Text)) {
				t.Fatalf("old peer did not receive original body sizes")
			}
			t.Logf("legacy=%t: up=%d down=%d", legacy, up, down)
		})
	}
}

func TestMeshSSHCompressedSnapshot(t *testing.T) {
	na, nb, a, b := meshSSHCompressionPair(t, true)
	ch, e := a.CreateChannel(channels.Channel{Name: "snapshot", ProjectKey: "backend/api"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: "old body to omit", CreatedAt: time.Now().AddDate(0, 0, -30)}); e != nil {
		t.Fatal(e)
	}
	msg, e := a.AppendMessage(channels.Message{ChannelID: ch.ID, SenderType: channels.SenderUser, Text: strings.Repeat("snapshot payload\n", 40<<10)})
	if e != nil {
		t.Fatal(e)
	}
	var exchange Exchange
	compressed := false
	errs := 0
	call := func(_ context.Context, q protocol.MeshExchange) (protocol.MeshReply, error) {
		if q.Snapshot {
			compressed = compressed || q.Encoding == gzipEncoding
			if q.Encoding != gzipEncoding {
				errs++
			}
		}
		return exchange.Serve(nb, q, nil)
	}
	if _, e = na.SyncSSH(context.Background(), 2, call, nil); e != nil {
		t.Fatal(e)
	}
	if !compressed || errs != 0 {
		t.Fatal("snapshot gzip not negotiated")
	}
	got, e := b.GetMessage(msg.ID)
	if e != nil || got.Text != msg.Text {
		t.Fatal("compressed snapshot content mismatch", e)
	}
	if ready, e := nb.Store.Ready(); e != nil || !ready {
		t.Fatal("compressed snapshot never made peer ready", e)
	}
	if cutoff, e := nb.Store.HistoryCutoff(); e != nil || cutoff <= 0 {
		t.Fatal("snapshot cutoff missing", e)
	}
}
