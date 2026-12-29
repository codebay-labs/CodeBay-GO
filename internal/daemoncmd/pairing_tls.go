package daemoncmd

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"path/filepath"
	"time"
)

const tlsConfigName = "phone-pairing-tls.json"

type pairingTLSFile struct {
	CertPEM string `json:"cert_pem"`
	KeyPEM  string `json:"key_pem"`
}

type pairingTLSMaterial struct {
	certificate tls.Certificate
	fingerprint string
}

func (c *pairingController) tlsConfigPath() string {
	if c.sessionFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(c.sessionFile), tlsConfigName)
}

func pairingCertFingerprint(cert *x509.Certificate) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:]), nil
}

func parsePairingTLSKey(pemBytes []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("invalid private key PEM")
	}
	if key, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("invalid private key")
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("unsupported private key type")
	}
	return key, nil
}

func loadPairingTLSMaterial(stored pairingTLSFile, now time.Time) (*pairingTLSMaterial, error) {
	certBlock, _ := pem.Decode([]byte(stored.CertPEM))
	if certBlock == nil || certBlock.Type != "CERTIFICATE" {
		return nil, errors.New("invalid certificate PEM")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, errors.New("invalid certificate")
	}
	if !now.Before(cert.NotAfter) {
		return nil, errors.New("expired certificate")
	}
	certKey, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || certKey.Curve != elliptic.P256() {
		return nil, errors.New("unsupported certificate key")
	}
	key, err := parsePairingTLSKey([]byte(stored.KeyPEM))
	if err != nil {
		return nil, err
	}
	if key.Curve != elliptic.P256() {
		return nil, errors.New("unsupported private key curve")
	}
	certPub, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
	if err != nil {
		return nil, errors.New("invalid certificate key")
	}
	keyPub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, errors.New("invalid private key")
	}
	if string(certPub) != string(keyPub) {
		return nil, errors.New("certificate key mismatch")
	}
	fp, err := pairingCertFingerprint(cert)
	if err != nil {
		return nil, err
	}
	return &pairingTLSMaterial{
		certificate: tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key, Leaf: cert},
		fingerprint: fp,
	}, nil
}

func generatePairingTLS(now time.Time) (*pairingTLSMaterial, pairingTLSFile, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, pairingTLSFile{}, err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, pairingTLSFile{}, err
	}
	if serial.Sign() <= 0 {
		serial = big.NewInt(1)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "CodeBay Go"},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, pairingTLSFile{}, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, pairingTLSFile{}, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, pairingTLSFile{}, err
	}
	stored := pairingTLSFile{
		CertPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		KeyPEM:  string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})),
	}
	fp, err := pairingCertFingerprint(cert)
	if err != nil {
		return nil, pairingTLSFile{}, err
	}
	return &pairingTLSMaterial{
		certificate: tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key, Leaf: cert},
		fingerprint: fp,
	}, stored, nil
}

// ensurePairingTLS loads the persisted device certificate, regenerating and
// overwriting it when missing, corrupt, expired, or mismatched.
func (c *pairingController) ensurePairingTLS() (*pairingTLSMaterial, error) {
	c.tlsMu.Lock()
	defer c.tlsMu.Unlock()
	now := time.Now()
	if c.now != nil {
		now = c.now()
	}
	path := c.tlsConfigPath()
	if path != "" {
		var stored pairingTLSFile
		if loadJSONFile(path, &stored) {
			if material, err := loadPairingTLSMaterial(stored, now); err == nil {
				return material, nil
			}
		}
	}
	material, stored, err := generatePairingTLS(now)
	if err != nil {
		return nil, err
	}
	if path != "" {
		if err := writePrivateJSON(path, stored); err != nil {
			return nil, err
		}
	}
	return material, nil
}
