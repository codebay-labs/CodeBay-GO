package contextengine

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// certAuthority is a throwaway local CA used only for the engine's MITM
// listener. Its root certificate is handed to individual child processes via
// environment variables; the system trust store is never modified.
type certAuthority struct {
	dir       string
	rootCert  *x509.Certificate
	rootKey   *ecdsa.PrivateKey
	rootFile  string
	comboFile string

	mu    sync.Mutex
	leafs map[string]*tls.Certificate
}

func newCertAuthority(dir string) (*certAuthority, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(dir, 0o700)
	ca := &certAuthority{
		dir:       dir,
		rootFile:  filepath.Join(dir, "root-ca.pem"),
		comboFile: filepath.Join(dir, "combined-ca.pem"),
		leafs:     map[string]*tls.Certificate{},
	}
	if cert, key, err := loadCA(ca.rootFile, filepath.Join(dir, "root-ca.key")); err == nil {
		ca.rootCert, ca.rootKey = cert, key
	} else if err := ca.generate(); err != nil {
		return nil, err
	}
	if err := ca.writeCombined(); err != nil {
		return nil, err
	}
	return ca, nil
}

func loadCA(certFile, keyFile string) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, nil, err
	}
	certBlock, _ := pem.Decode(certPEM)
	if certBlock == nil {
		return nil, nil, errors.New("context-engine: invalid CA certificate")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	if time.Now().After(cert.NotAfter.Add(-24 * time.Hour)) {
		return nil, nil, errors.New("context-engine: CA certificate expired")
	}
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil {
		return nil, nil, errors.New("context-engine: invalid CA key")
	}
	key, err := x509.ParseECPrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	return cert, key, nil
}

func (ca *certAuthority) generate() error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "CodeBay Context Engine Local CA",
			Organization: []string{"CodeBay Local"},
		},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(1, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(ca.rootFile, certPEM, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(ca.dir, "root-ca.key"), keyPEM, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(ca.rootFile, 0o600)
	_ = os.Chmod(filepath.Join(ca.dir, "root-ca.key"), 0o600)
	ca.rootCert, ca.rootKey = cert, key
	return nil
}

func (ca *certAuthority) writeCombined() error {
	rootPEM, err := os.ReadFile(ca.rootFile)
	if err != nil {
		return err
	}
	var buf []byte
	// Node's NODE_EXTRA_CA_CERTS only adds to its built-in roots, so the
	// platform bundle is included as well for tools that replace their trust
	// store with the file.
	for _, p := range []string{
		"/etc/ssl/cert.pem",
		"/etc/ssl/certs/ca-certificates.crt",
		"/etc/pki/tls/certs/ca-bundle.crt",
	} {
		if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
			buf = append(buf, data...)
			if len(buf) > 0 && buf[len(buf)-1] != '\n' {
				buf = append(buf, '\n')
			}
			break
		}
	}
	buf = append(buf, rootPEM...)
	if err := os.WriteFile(ca.comboFile, buf, 0o600); err != nil {
		return err
	}
	return os.Chmod(ca.comboFile, 0o600)
}

func (ca *certAuthority) paths() (rootCA, combinedCA string) {
	return ca.rootFile, ca.comboFile
}

func (ca *certAuthority) leafFor(host string) (*tls.Certificate, error) {
	ca.mu.Lock()
	defer ca.mu.Unlock()
	if cert, ok := ca.leafs[host]; ok {
		return cert, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(0, 0, 7),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.rootCert, &key.PublicKey, ca.rootKey)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("context-engine: leaf certificate: %w", err)
	}
	ca.leafs[host] = &pair
	return &pair, nil
}
