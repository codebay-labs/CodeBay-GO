package mesh

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func rosterDigest(r protocol.MeshRoster) ([]byte, error) {
	r.Signature = nil
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	return sum[:], nil
}

// SignRoster must only run on the enrollment authority. Its public key is
// pinned at SSH enrollment and stays unchanged for the workspace lifetime.
func (c Config) SignRoster(r *protocol.MeshRoster) error {
	if c.Node != 1 || r.Workspace != c.Workspace || r.Version == 0 || r.Peers[1].Certificate != c.Peers[1].Certificate {
		return errors.New("invalid mesh roster authority")
	}
	block, _ := pem.Decode([]byte(c.PrivateKey))
	if block == nil {
		return errors.New("invalid enrollment key")
	}
	key, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		return err
	}
	digest, err := rosterDigest(*r)
	if err == nil {
		r.Signature, err = ecdsa.SignASN1(rand.Reader, key, digest)
	}
	return err
}

func VerifyRoster(r *protocol.MeshRoster, workspace, authority string) error {
	if r == nil || r.Workspace != workspace || r.Version == 0 || authority == "" || r.Peers[1].Certificate != authority {
		return errors.New("invalid mesh roster")
	}
	if err := (Config{Managed: true, Workspace: workspace, Node: 1, Peers: r.Peers}).validate(); err != nil {
		return err
	}
	for slot, cert := range r.Revoked {
		if slot < 2 || slot > 255 || r.Peers[slot].Certificate != "" {
			return errors.New("invalid retired mesh slot")
		}
		if _, err := peerCertificate(slot, cert); err != nil {
			return err
		}
	}
	for slot := range r.GrantFingerprints {
		if slot == 1 || r.Peers[slot].Certificate == "" {
			return errors.New("unknown phone grant node")
		}
	}
	for slot := range r.Directory {
		if _, ok := r.Peers[slot]; !ok {
			return errors.New("unknown mesh directory member")
		}
	}
	block, _ := pem.Decode([]byte(authority))
	if block == nil {
		return errors.New("invalid enrollment certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return err
	}
	key, ok := cert.PublicKey.(*ecdsa.PublicKey)
	digest, err := rosterDigest(*r)
	if err != nil || !ok || !ecdsa.VerifyASN1(key, digest, r.Signature) {
		return errors.New("invalid mesh roster signature")
	}
	return nil
}
