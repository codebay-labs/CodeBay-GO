// Package lanmdns advertises the CodeBay LAN chat endpoint over multicast DNS
// without third-party dependencies. Phones discover it with Android NsdManager.
package lanmdns

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	// ServiceType is the DNS-SD service queried by the mobile client.
	ServiceType = "_codebay-chat._tcp.local."
	// DefaultTTL is the record lifetime advertised to phones.
	DefaultTTL = 120
)

// Config configures one advertised service instance.
type Config struct {
	Instance string // Human-readable service instance label, e.g. "CodeBay Go".
	Port     int
	ID       string
	TXT      map[string]string
	IPv4s    []netip.Addr
}

// Advertiser answers DNS-SD queries and sends periodic announcements.
type Advertiser struct {
	// mu guards cfg, which Run may update with the detected LAN addresses.
	// Response is exported and may be called while Run is starting.
	mu       sync.RWMutex
	cfg      Config
	instance string
	host     string
}

// New validates cfg and prepares an advertiser.
func New(cfg Config) (*Advertiser, error) {
	if cfg.Port < 1 || cfg.Port > 65535 {
		return nil, errors.New("mdns: invalid port")
	}
	label := sanitizeLabel(cfg.Instance)
	if label == "" {
		label = "CodeBay Go"
	}
	hostLabel := "codebay-" + sanitizeIDSuffix(cfg.ID)
	if hostLabel == "codebay-" {
		hostLabel = "codebay-go"
	}
	cfg.Instance = label
	// The DNS host label is shortened for DNS limits, but TXT must carry the
	// complete computer ID so phones can match /v1/direct identity exactly.
	cfg.ID = sanitizeAdvertisedID(cfg.ID)
	cfg.IPv4s = usableIPv4s(cfg.IPv4s)
	return &Advertiser{
		cfg:      cfg,
		instance: label + "." + ServiceType,
		host:     hostLabel + ".local.",
	}, nil
}

func sanitizeLabel(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if r == '.' || r == '\\' || r < 0x20 || r > 0x7e {
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}

func sanitizeIDSuffix(id string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(id) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			b.WriteRune(c)
		}
		if b.Len() >= 12 {
			break
		}
	}
	return b.String()
}

func sanitizeAdvertisedID(id string) string {
	var b strings.Builder
	for _, c := range strings.TrimSpace(id) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteRune(c)
		}
		if b.Len() >= 64 {
			break
		}
	}
	return b.String()
}

func usableIPv4s(in []netip.Addr) []netip.Addr {
	var out []netip.Addr
	seen := map[netip.Addr]bool{}
	for _, ip := range in {
		ip = ip.Unmap()
		if !ip.Is4() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || seen[ip] {
			continue
		}
		seen[ip] = true
		out = append(out, ip)
	}
	return out
}

// LocalIPv4s returns non-loopback IPv4 addresses of active interfaces,
// preferring private LAN addresses.
func LocalIPv4s() []netip.Addr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var private []netip.Addr
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipNet.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if !ip.Is4() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if ip.IsPrivate() {
				private = append(private, ip)
			}
		}
	}
	return usableIPv4s(private)
}

// InstanceFQDN returns the full DNS-SD instance name.
func (a *Advertiser) InstanceFQDN() string { return a.instance }

// HostFQDN returns the advertised A-record host name.
func (a *Advertiser) HostFQDN() string { return a.host }

// Response builds a DNS response containing PTR, SRV, TXT, and A records for
// the advertised service. It is exported for tests and diagnostics.
func (a *Advertiser) Response(ttl uint32) []byte {
	if ttl == 0 {
		ttl = DefaultTTL
	}
	a.mu.RLock()
	cfg := a.cfg
	ips := append([]netip.Addr(nil), a.cfg.IPv4s...)
	a.mu.RUnlock()
	// DNS header: id=0, QR+AA response, qd=0, an=len(records), ns=0, ar=0.
	buf := []byte{0, 0, 0x84, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	ptr := record{name: ServiceType, typ: 12, ttl: ttl, data: encodeName(a.instance), cacheFlush: false}
	srvData := []byte{0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(srvData[0:2], 0)
	binary.BigEndian.PutUint16(srvData[2:4], 0)
	binary.BigEndian.PutUint16(srvData[4:6], uint16(cfg.Port))
	srv := record{name: a.instance, typ: 33, ttl: ttl, data: append(encodeName(a.host), srvData...), cacheFlush: true}
	txt := record{name: a.instance, typ: 16, ttl: ttl, data: encodeTXT(cfg), cacheFlush: true}
	records := []record{ptr, srv, txt}
	for _, ip := range ips {
		addr := ip.As4()
		records = append(records, record{name: a.host, typ: 1, ttl: ttl, data: append([]byte(nil), addr[:]...), cacheFlush: true})
	}
	binary.BigEndian.PutUint16(buf[6:8], uint16(len(records)))
	for _, rec := range records {
		buf = appendRecord(buf, rec)
	}
	return buf
}

type record struct {
	name       string
	typ        uint16
	ttl        uint32
	data       []byte
	cacheFlush bool
}

func appendRecord(buf []byte, rec record) []byte {
	buf = appendName(buf, rec.name)
	buf = binary.BigEndian.AppendUint16(buf, rec.typ)
	class := uint16(1) // IN
	if rec.cacheFlush {
		class |= 0x8000
	}
	buf = binary.BigEndian.AppendUint16(buf, class)
	buf = binary.BigEndian.AppendUint32(buf, rec.ttl)
	buf = binary.BigEndian.AppendUint16(buf, uint16(len(rec.data)))
	return append(buf, rec.data...)
}

func appendName(dst []byte, name string) []byte { return append(dst, encodeName(name)...) }

func encodeName(name string) []byte {
	name = strings.TrimSuffix(name, ".")
	if name == "" {
		return []byte{0}
	}
	var out []byte
	for _, label := range strings.Split(name, ".") {
		if len(label) > 63 {
			label = label[:63]
		}
		out = append(out, byte(len(label)))
		out = append(out, label...)
	}
	return append(out, 0)
}

func encodeTXT(cfg Config) []byte {
	entries := []string{"v=1", "name=" + cfg.Instance}
	if cfg.ID != "" {
		entries = append(entries, "id="+cfg.ID)
	}
	for k, v := range cfg.TXT {
		if len(k) == 0 || len(k) > 32 || len(v) > 120 {
			continue
		}
		entries = append(entries, k+"="+v)
	}
	var out []byte
	for _, e := range entries {
		if len(e) > 255 {
			e = e[:255]
		}
		out = append(out, byte(len(e)))
		out = append(out, e...)
	}
	if len(out) == 0 {
		return []byte{0}
	}
	return out
}

// queryNameMatches reports whether a DNS question name/type should be answered
// by this advertiser.
func (a *Advertiser) queryNameMatches(name string, qtype uint16) bool {
	name = strings.ToLower(strings.TrimSuffix(name, ".")) + "."
	svc := strings.ToLower(ServiceType)
	if name == svc && (qtype == 12 || qtype == 255) {
		return true
	}
	if name == strings.ToLower(a.instance) && (qtype == 16 || qtype == 33 || qtype == 255) {
		return true
	}
	if name == strings.ToLower(a.host) && (qtype == 1 || qtype == 255) {
		return true
	}
	return false
}

// parseQuestion extracts the first question name and type from a DNS packet.
func parseQuestion(pkt []byte) (name string, qtype uint16, ok bool) {
	if len(pkt) < 12 {
		return "", 0, false
	}
	flags := binary.BigEndian.Uint16(pkt[2:4])
	if flags&0x8000 != 0 || binary.BigEndian.Uint16(pkt[4:6]) == 0 {
		return "", 0, false
	}
	pos := 12
	labels := make([]string, 0, 4)
	for {
		if pos >= len(pkt) {
			return "", 0, false
		}
		l := int(pkt[pos])
		pos++
		if l == 0 {
			break
		}
		if l&0xc0 != 0 || pos+l > len(pkt) {
			return "", 0, false
		}
		labels = append(labels, string(pkt[pos:pos+l]))
		pos += l
	}
	if pos+4 > len(pkt) {
		return "", 0, false
	}
	qtype = binary.BigEndian.Uint16(pkt[pos : pos+2])
	return strings.Join(labels, ".") + ".", qtype, true
}

// Run advertises until ctx is canceled. It returns nil on normal cancellation.
func (a *Advertiser) Run(ctx context.Context) error {
	a.mu.Lock()
	if len(a.cfg.IPv4s) == 0 {
		a.cfg.IPv4s = LocalIPv4s()
	}
	noAddr := len(a.cfg.IPv4s) == 0
	a.mu.Unlock()
	if noAddr {
		return errors.New("mdns: no lan ipv4 address")
	}
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	conn, err := net.ListenMulticastUDP("udp4", nil, group)
	if err != nil {
		return fmt.Errorf("mdns: listen: %w", err)
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(64 << 10)
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()
	announce := func() {
		pkt := a.Response(DefaultTTL)
		_, _ = conn.WriteToUDP(pkt, group)
	}
	announce()
	errCh := make(chan error, 1)
	go func() { errCh <- a.serve(ctx, conn, group) }()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errCh:
			return err
		case <-ticker.C:
			announce()
		}
	}
}

func (a *Advertiser) serve(ctx context.Context, conn *net.UDPConn, group *net.UDPAddr) error {
	_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	for {
		buf := make([]byte, 9000)
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				if ctx.Err() != nil {
					return nil
				}
				_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
				continue
			}
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		name, qtype, ok := parseQuestion(buf[:n])
		if !ok || !a.queryNameMatches(name, qtype) {
			continue
		}
		_ = a.flushQuery(ctx, conn, src, group, qtype)
	}
}

func (a *Advertiser) flushQuery(ctx context.Context, conn *net.UDPConn, src *net.UDPAddr, group *net.UDPAddr, qtype uint16) error {
	// Answer with the full record set; Android's NsdManager accepts additional
	// records and can avoid follow-up SRV/TXT/A queries.
	resp := a.Response(DefaultTTL)
	if src == nil {
		return nil
	}
	// Queries from the mDNS port are answered via multicast; unicast queries
	// from an ephemeral port are answered directly to the querier.
	dest := src
	if src.Port == 5353 {
		dest = group
	}
	select {
	case <-ctx.Done():
		return nil
	default:
	}
	_, err := conn.WriteToUDP(resp, dest)
	_ = qtype
	return err
}
