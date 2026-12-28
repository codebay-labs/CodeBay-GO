package lanmdns

import (
	"encoding/binary"
	"io"
	"net/netip"
	"strings"
	"testing"
)

func TestAdvertiserResponseAndQuestionMatching(t *testing.T) {
	adv, err := New(Config{
		Instance: "CodeBay Go",
		Port:     8788,
		ID:       "AbC123-xyz",
		TXT:      map[string]string{"name": "CodeBay Go"},
		IPv4s:    []netip.Addr{netip.MustParseAddr("192.168.1.5")},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if adv.InstanceFQDN() != "CodeBay Go."+ServiceType {
		t.Fatalf("instance = %q", adv.InstanceFQDN())
	}
	if adv.HostFQDN() != "codebay-abc123-xyz.local." {
		t.Fatalf("host = %q", adv.HostFQDN())
	}
	resp := adv.Response(120)
	if len(resp) < 12 {
		t.Fatalf("response too short: %d", len(resp))
	}
	if flags := binary.BigEndian.Uint16(resp[2:4]); flags&0x8400 != 0x8400 {
		t.Fatalf("flags = %#x", flags)
	}
	if count := binary.BigEndian.Uint16(resp[6:8]); count != 4 {
		t.Fatalf("answer count = %d, want 4", count)
	}
	if !strings.Contains(string(resp), "codebay-abc123-xyz") {
		t.Fatal("response missing host label")
	}
	if strings.Contains(string(resp), "abc123-xyzabc1") {
		t.Fatal("id suffix was not truncated")
	}
	if !adv.queryNameMatches("_codebay-chat._tcp.local.", 12) {
		t.Fatal("PTR query not matched")
	}
	if !adv.queryNameMatches("CodeBay Go._codebay-chat._tcp.local.", 16) {
		t.Fatal("TXT query not matched")
	}
	if !adv.queryNameMatches(adv.HostFQDN(), 1) {
		t.Fatal("A query not matched")
	}
	if adv.queryNameMatches("_other._tcp.local.", 12) {
		t.Fatal("unrelated query matched")
	}
}

func TestParseQuestion(t *testing.T) {
	pkt := []byte{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	pkt = appendName(pkt, ServiceType)
	pkt = binary.BigEndian.AppendUint16(pkt, 12)
	pkt = binary.BigEndian.AppendUint16(pkt, 1)
	name, qtype, ok := parseQuestion(pkt)
	if !ok || name != ServiceType || qtype != 12 {
		t.Fatalf("parseQuestion = %q %d %v", name, qtype, ok)
	}
	if _, _, ok := parseQuestion(pkt[:11]); ok {
		t.Fatal("short packet accepted")
	}
}

func TestAdvertiserTXTAndSRVAdvertiseTLS(t *testing.T) {
	const id = "abcdef1234567890abcdef123456"
	fp := strings.Repeat("ab", 32)
	adv, err := New(Config{
		Instance: "CodeBay Go",
		Port:     19443,
		ID:       id,
		TXT:      map[string]string{"name": "CodeBay Go", "fp": fp},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if adv.HostFQDN() != "codebay-abcdef123456.local." {
		t.Fatalf("host = %q", adv.HostFQDN())
	}
	resp := adv.Response(120)
	answers, err := parseAnswerRecords(resp)
	if err != nil {
		t.Fatalf("parse answers: %v", err)
	}
	if len(answers) != 3 {
		t.Fatalf("answer count = %d, want 3", len(answers))
	}
	txt := map[string]string{}
	var srvPort uint16
	for _, rec := range answers {
		switch rec.typ {
		case 16:
			for pos := 0; pos < len(rec.data); {
				n := int(rec.data[pos])
				pos++
				if pos+n > len(rec.data) {
					t.Fatal("truncated TXT entry")
				}
				k, v, ok := strings.Cut(string(rec.data[pos:pos+n]), "=")
				if ok {
					txt[k] = v
				}
				pos += n
			}
		case 33:
			if len(rec.data) < 8 {
				t.Fatalf("short SRV data: %d", len(rec.data))
			}
			srvPort = binary.BigEndian.Uint16(rec.data[len(rec.data)-2:])
		}
	}
	if srvPort != 19443 {
		t.Fatalf("SRV port = %d, want 19443", srvPort)
	}
	if txt["v"] != "1" || txt["id"] != id || txt["fp"] != fp || txt["name"] != "CodeBay Go" {
		t.Fatalf("TXT = %v", txt)
	}
}

type dnsAnswerRecord struct {
	typ  uint16
	data []byte
}

func parseAnswerRecords(pkt []byte) ([]dnsAnswerRecord, error) {
	if len(pkt) < 12 {
		return nil, io.ErrUnexpectedEOF
	}
	count := int(binary.BigEndian.Uint16(pkt[6:8]))
	pos := 12
	out := make([]dnsAnswerRecord, 0, count)
	skipName := func(pos int) (int, error) {
		for {
			if pos >= len(pkt) {
				return 0, io.ErrUnexpectedEOF
			}
			n := int(pkt[pos])
			pos++
			if n == 0 {
				return pos, nil
			}
			if pos+n > len(pkt) {
				return 0, io.ErrUnexpectedEOF
			}
			pos += n
		}
	}
	for i := 0; i < count; i++ {
		var err error
		pos, err = skipName(pos)
		if err != nil {
			return nil, err
		}
		if pos+10 > len(pkt) {
			return nil, io.ErrUnexpectedEOF
		}
		typ := binary.BigEndian.Uint16(pkt[pos : pos+2])
		rdlen := int(binary.BigEndian.Uint16(pkt[pos+8 : pos+10]))
		pos += 10
		if pos+rdlen > len(pkt) {
			return nil, io.ErrUnexpectedEOF
		}
		data := append([]byte(nil), pkt[pos:pos+rdlen]...)
		pos += rdlen
		out = append(out, dnsAnswerRecord{typ: typ, data: data})
	}
	return out, nil
}
