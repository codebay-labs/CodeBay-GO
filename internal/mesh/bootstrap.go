package mesh

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/codebay-labs/codebay-go/internal/channels"
)

const receiptHeader = "Mesh-Receipt-Version"
const snapshotHeader = "Mesh-Snapshot-Version"
const cutoffHeader = "Mesh-History-Cutoff"
const knownHeader = "Mesh-Known-Progress"

var errBootstrapPending = errors.New("mesh initial history bootstrap pending")

func (n *Network) observePage(peer int, p channels.MeshPage) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.observations[peer] = observation{seen: time.Now(), progress: p.Progress, version: p.ReceiptVersion, cutoff: p.HistoryCutoff, ready: p.ReceiptVersion == 0 || p.Ready, complete: p.ReceiptVersion == 0 || p.HistoryComplete}
	n.Store.ObserveDeliverableReplica(peer, p.Progress, p.Ready && p.ReceiptVersion == channels.MeshReceiptVersion, p.HistoryComplete)
}

// Every already enrolled active peer must acknowledge receipt-capable protocol
// and the sequences which may be omitted. Offline/unconfirmed peers prevent
// omission; no speculative frontier is used. Retired slots do not participate.
func (n *Network) confirmedFor(target int) (map[int]int64, bool) {
	progress, err := n.Store.Progress()
	if err != nil {
		return nil, false
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for peer := range n.peers {
		if peer == target || peer == n.Store.Node {
			continue
		}
		obs, ok := n.observations[peer]
		if !ok || !obs.ready {
			return nil, true
		}
		if obs.version != channels.MeshReceiptVersion {
			return nil, false
		}
		for origin, seq := range progress {
			progress[origin] = min(seq, obs.progress[origin])
		}
	}
	return progress, false
}
func defaultCutoff() int64 {
	return time.Now().AddDate(0, 0, -channels.MeshDefaultHistoryDays).UnixMilli()
}
func historyRequest(r *http.Request, m *channels.MeshStore, bootstrap bool) error {
	cutoff, err := m.HistoryCutoff()
	if err != nil {
		return err
	}
	if bootstrap {
		cutoff = defaultCutoff()
		q := r.URL.Query()
		q.Set("bootstrap", "1")
		r.URL.RawQuery = q.Encode()
	}
	r.Header.Set(receiptHeader, strconv.Itoa(channels.MeshReceiptVersion))
	if cutoff > 0 {
		progress, err := m.Progress()
		if err != nil {
			return err
		}
		raw, err := json.Marshal(progress)
		if err != nil {
			return err
		}
		r.Header.Set(cutoffHeader, strconv.FormatInt(cutoff, 10))
		r.Header.Set(knownHeader, base64.RawURLEncoding.EncodeToString(raw))
	}
	return nil
}
func parseHistoryRequest(r *http.Request, version int) (int64, map[int]int64, error) {
	if version != channels.MeshReceiptVersion {
		return 0, nil, nil
	}
	if r.Header.Get(cutoffHeader) == "" {
		return 0, nil, nil
	}
	cutoff, err := strconv.ParseInt(r.Header.Get(cutoffHeader), 10, 64)
	if err != nil || cutoff <= 0 || cutoff > time.Now().UnixMilli() {
		return 0, nil, errors.New("bad cutoff")
	}
	raw, err := base64.RawURLEncoding.DecodeString(r.Header.Get(knownHeader))
	if err != nil || len(raw) > 4096 {
		return 0, nil, errors.New("bad known frontier")
	}
	known := map[int]int64{}
	if err = json.Unmarshal(raw, &known); err != nil {
		return 0, nil, err
	}
	for k, v := range known {
		if k < 1 || k > 255 || v < 0 {
			return 0, nil, errors.New("bad known frontier")
		}
	}
	return cutoff, known, nil
}

func (n *Network) canAttemptSnapshot(peer int) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return !n.snapshotAttempt[peer] && time.Now().Before(n.bootstrapUntil)
}
func (n *Network) recordSnapshotAttempt(peer int) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.snapshotAttempt[peer] {
		return false
	}
	n.snapshotAttempt[peer] = true
	return true
}

// HistoryCoverage distinguishes active recent-state replication from a full
// historical body copy; no peer is assumed complete before observation.
func (n *Network) HistoryCoverage(peer int) (cutoff int64, complete, ready, known bool) {
	if peer == n.Store.Node {
		cutoff, err := n.Store.HistoryCutoff()
		if err != nil {
			return 0, false, false, false
		}
		has, err := n.Store.HasReceipts()
		if err != nil {
			return 0, false, false, false
		}
		ready, err := n.Store.Ready()
		return cutoff, !has, ready, err == nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	obs, ok := n.observations[peer]
	if !ok {
		return 0, false, false, false
	}
	return obs.cutoff, obs.complete, obs.ready, true
}
