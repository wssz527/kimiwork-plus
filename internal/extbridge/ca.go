package extbridge

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// TargetHost is the sole domain this local CA is cryptographically permitted
	// to issue certificates for. X.509 NameConstraints enforce this at the browser
	// and OS verifier level so the CA can never sign valid certs for other sites.
	TargetHost = "agent-gw.kimi.com"

	caDirName      = "extbridge-ca"
	caCertFileName = "ca.crt"
	caKeyFileName  = "ca.key"
	caCommonName   = "KimiWork+ Local Extension CA"

	caValidityYears   = 10
	leafValidityDays  = 365
	leafRenewMargin   = 30 * 24 * time.Hour
)

// CertInfo describes the local CA state without ever exposing key material.
type CertInfo struct {
	Exists            bool   `json:"exists"`
	Trusted           bool   `json:"trusted"`
	CertPath          string `json:"certPath,omitempty"`
	FingerprintSHA256 string `json:"fingerprintSha256,omitempty"`
	FingerprintSHA1   string `json:"fingerprintSha1,omitempty"`
	ExpiresAt         string `json:"expiresAt,omitempty"`
	TrustCheckError   string `json:"trustCheckError,omitempty"`
}

type caStore struct {
	mu       sync.Mutex
	stateDir string
	caCert   *x509.Certificate
	caKey    *ecdsa.PrivateKey
	caPEM    []byte
	leafTLS  *tls.Certificate
	leafPEM  []byte
	leafExp  time.Time
}

func newCAStore(stateDir string) *caStore {
	return &caStore{stateDir: stateDir}
}

func (c *caStore) dirPath() string {
	return filepath.Join(c.stateDir, caDirName)
}

func (c *caStore) certPath() string {
	return filepath.Join(c.dirPath(), caCertFileName)
}

func (c *caStore) keyPath() string {
	return filepath.Join(c.dirPath(), caKeyFileName)
}

// loadExisting loads an already-created CA from disk without creating a new one.
func (c *caStore) loadExisting() (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.caCert != nil && c.caKey != nil && len(c.caPEM) > 0 {
		return c.caCert, c.caKey, append([]byte(nil), c.caPEM...), nil
	}
	return c.loadExistingLocked()
}

func (c *caStore) loadExistingLocked() (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	if c.stateDir == "" {
		return nil, nil, nil, errors.New("ext_bridge_state_dir_missing")
	}
	certFile := c.certPath()
	keyFile := c.keyPath()
	if err := ensureNotSymlink(c.dirPath()); err != nil {
		return nil, nil, nil, err
	}
	if err := ensureRegularFile(certFile); err != nil {
		return nil, nil, nil, err
	}
	if err := ensureRegularFile(keyFile); err != nil {
		return nil, nil, nil, err
	}
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return nil, nil, nil, err
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, nil, nil, err
	}
	certBlock, _ := pem.Decode(certPEM)
	if certBlock == nil || certBlock.Type != "CERTIFICATE" {
		return nil, nil, nil, errors.New("ext_bridge_ca_corrupt")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, nil, errors.New("ext_bridge_ca_corrupt")
	}
	if !cert.IsCA || time.Now().After(cert.NotAfter.Add(-leafRenewMargin)) {
		return nil, nil, nil, errors.New("ext_bridge_ca_expired")
	}
	if !caPermitsOnlyTargetHost(cert) {
		return nil, nil, nil, errors.New("ext_bridge_ca_scope_invalid")
	}
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil {
		return nil, nil, nil, errors.New("ext_bridge_ca_corrupt")
	}
	key, err := x509.ParseECPrivateKey(keyBlock.Bytes)
	if err != nil {
		parsed, pkcs8Err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
		if pkcs8Err != nil {
			return nil, nil, nil, errors.New("ext_bridge_ca_corrupt")
		}
		ecKey, ok := parsed.(*ecdsa.PrivateKey)
		if !ok {
			return nil, nil, nil, errors.New("ext_bridge_ca_corrupt")
		}
		key = ecKey
	}
	c.caCert = cert
	c.caKey = key
	c.caPEM = append([]byte(nil), certPEM...)
	return cert, key, append([]byte(nil), certPEM...), nil
}

func caPermitsOnlyTargetHost(cert *x509.Certificate) bool {
	return len(cert.PermittedDNSDomains) == 1 &&
		strings.EqualFold(cert.PermittedDNSDomains[0], TargetHost)
}

// ensureCA loads an existing valid CA or generates and persists a new
// NameConstraints-scoped ECDSA P-256 CA restricted strictly to TargetHost.
func (c *caStore) ensureCA() (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.caCert != nil && c.caKey != nil && len(c.caPEM) > 0 && time.Now().Before(c.caCert.NotAfter.Add(-leafRenewMargin)) {
		return c.caCert, c.caKey, append([]byte(nil), c.caPEM...), nil
	}
	if cert, key, certPEM, err := c.loadExistingLocked(); err == nil {
		return cert, key, certPEM, nil
	}
	if c.stateDir == "" {
		return nil, nil, nil, errors.New("ext_bridge_state_dir_missing")
	}
	dir := c.dirPath()
	if err := ensureNotSymlink(dir); err != nil {
		return nil, nil, nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, nil, err
	}
	if err := ensureNotSymlink(dir); err != nil {
		return nil, nil, nil, err
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, nil, err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   caCommonName,
			Organization: []string{"KimiWork+ Local"},
		},
		NotBefore:                   now.Add(-1 * time.Hour),
		NotAfter:                    now.AddDate(caValidityYears, 0, 0),
		KeyUsage:                    x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid:       true,
		IsCA:                        true,
		MaxPathLenZero:              true,
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         []string{TargetHost},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := writeFileAtomic(c.keyPath(), keyPEM, 0o600); err != nil {
		return nil, nil, nil, err
	}
	if err := writeFileAtomic(c.certPath(), certPEM, 0o644); err != nil {
		return nil, nil, nil, err
	}
	c.caCert = cert
	c.caKey = key
	c.caPEM = append([]byte(nil), certPEM...)
	c.leafTLS = nil
	c.leafPEM = nil
	c.leafExp = time.Time{}
	return cert, key, append([]byte(nil), certPEM...), nil
}

// targetLeaf returns a TLS certificate signed by our local CA strictly for
// TargetHost (agent-gw.kimi.com), along with its PEM bytes.
func (c *caStore) targetLeaf() (*tls.Certificate, []byte, error) {
	caCert, caKey, _, err := c.ensureCA()
	if err != nil {
		return nil, nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.leafTLS != nil && len(c.leafPEM) > 0 && time.Now().Before(c.leafExp.Add(-leafRenewMargin)) {
		return c.leafTLS, append([]byte(nil), c.leafPEM...), nil
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	exp := now.AddDate(0, 0, leafValidityDays)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   TargetHost,
			Organization: []string{"KimiWork+ Local"},
		},
		NotBefore:   now.Add(-1 * time.Hour),
		NotAfter:    exp,
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{TargetHost},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	leafCert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	tlsCert := &tls.Certificate{
		Certificate: [][]byte{der, caCert.Raw},
		PrivateKey:  leafKey,
		Leaf:        leafCert,
	}
	c.leafTLS = tlsCert
	c.leafPEM = leafPEM
	c.leafExp = exp
	return tlsCert, append([]byte(nil), leafPEM...), nil
}

func (c *caStore) resetCache() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.caCert = nil
	c.caKey = nil
	c.caPEM = nil
	c.leafTLS = nil
	c.leafPEM = nil
	c.leafExp = time.Time{}
}

func (c *caStore) certPool() (*x509.CertPool, error) {
	_, _, caPEM, err := c.ensureCA()
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("ext_bridge_ca_corrupt")
	}
	return pool, nil
}

func certFingerprints(cert *x509.Certificate) (sha256Hex, sha1Hex string) {
	if cert == nil {
		return "", ""
	}
	s256 := sha256.Sum256(cert.Raw)
	s1 := sha1.Sum(cert.Raw)
	return strings.ToUpper(hex.EncodeToString(s256[:])), strings.ToUpper(hex.EncodeToString(s1[:]))
}

func randomSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, err
	}
	if n.Sign() <= 0 {
		return big.NewInt(1), nil
	}
	return n, nil
}

func ensureNotSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("ext_bridge_unsafe_path")
	}
	return nil
}

func ensureRegularFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("ext_bridge_unsafe_path")
	}
	return nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := ensureNotSymlink(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".kwp-ca-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	keep = true
	return nil
}
