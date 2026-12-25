// Package pki is the server's built-in certificate authority and the token
// format that lets a new machine recognize the server before it trusts it.
package pki

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ServerName is the name in the server's own certificate. Agents and the CLI
// ask for it whatever address they dialled, so the address can change freely.
const ServerName = "cfab-server.internal"

const (
	NodeLifetime   = 90 * 24 * time.Hour
	NodeRenewBelow = 30 * 24 * time.Hour
	serverLifetime = 90 * 24 * time.Hour
)

type CA struct {
	Cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

// CreateCA makes a new authority and saves it in dir.
func CreateCA(dir string) (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: "CompuFab CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	bundle, err := encodePair([][]byte{der}, key)
	if err != nil {
		return nil, err
	}
	if err := WriteFile(filepath.Join(dir, "ca.pem"), bundle); err != nil {
		return nil, err
	}
	return LoadCA(dir)
}

func LoadCA(dir string) (*CA, error) {
	pair, err := LoadPair(filepath.Join(dir, "ca.pem"))
	if err != nil {
		return nil, err
	}
	return &CA{Cert: pair.Leaf, key: pair.PrivateKey.(*ecdsa.PrivateKey)}, nil
}

func (ca *CA) PEM() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Cert.Raw})
}

func (ca *CA) Pool() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(ca.Cert)
	return p
}

func (ca *CA) Fingerprint() string { return Fingerprint(ca.Cert) }

func Fingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return hex.EncodeToString(sum[:])
}

// ServerCert issues a certificate for the server's listener. The authority's
// certificate is included so that a client holding only its fingerprint can
// verify the chain.
func (ca *CA) ServerCert(hosts []string) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tpl := leaf("CompuFab server", serverLifetime, x509.ExtKeyUsageServerAuth)
	tpl.DNSNames = []string{ServerName, "localhost"}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tpl.IPAddresses = append(tpl.IPAddresses, ip)
		} else if h != "" {
			tpl.DNSNames = append(tpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.Cert, &key.PublicKey, ca.key)
	if err != nil {
		return nil, err
	}
	c, err := x509.ParseCertificate(der)
	return &tls.Certificate{Certificate: [][]byte{der, ca.Cert.Raw}, PrivateKey: key, Leaf: c}, err
}

// SignNode turns an agent's signing request into a certificate for nodeID.
// Everything the request says about identity is ignored.
func (ca *CA) SignNode(csrPEM, nodeID string) (string, error) {
	block, _ := pem.Decode([]byte(csrPEM))
	if block == nil || block.Type != "CERTIFICATE REQUEST" {
		return "", errors.New("not a certificate signing request")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil {
		return "", err
	}
	if err := csr.CheckSignature(); err != nil {
		return "", err
	}
	tpl := leaf(nodeID, NodeLifetime, x509.ExtKeyUsageClientAuth)
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.Cert, csr.PublicKey, ca.key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}

func leaf(cn string, life time.Duration, use x509.ExtKeyUsage) *x509.Certificate {
	now := time.Now()
	return &x509.Certificate{
		SerialNumber: serial(), Subject: pkix.Name{CommonName: cn},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(life),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{use},
	}
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	return n.Add(n, big.NewInt(1))
}

// NewRequest makes a private key and a signing request for it.
func NewRequest() (*ecdsa.PrivateKey, string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		return nil, "", err
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})), nil
}

// SavePair checks that cert belongs to key and writes both to one file, so
// they can never be out of step with each other.
func SavePair(path, certPEM string, key *ecdsa.PrivateKey) error {
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		return errors.New("not a certificate")
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return err
	}
	if !key.PublicKey.Equal(c.PublicKey) {
		return errors.New("certificate does not match the key")
	}
	bundle, err := encodePair([][]byte{block.Bytes}, key)
	if err != nil {
		return err
	}
	return WriteFile(path, bundle)
}

func LoadPair(path string) (tls.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(data, data)
}

func encodePair(certs [][]byte, key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	var out []byte
	for _, c := range certs {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c})...)
	}
	return append(out, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})...), nil
}

// WriteFile replaces path in one step and flushes it to disk, so a crash
// leaves either the old contents or the new. Only the owner can read it.
func WriteFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// PinnedConfig trusts only a server whose authority has this fingerprint.
func PinnedConfig(fingerprint string) (*tls.Config, error) {
	want := strings.ToLower(strings.TrimPrefix(fingerprint, "sha256:"))
	if b, err := hex.DecodeString(want); err != nil || len(b) != sha256.Size {
		return nil, errors.New("fingerprint must be 64 hexadecimal characters")
	}
	return &tls.Config{
		ServerName: ServerName, MinVersion: tls.VersionTLS13,
		// The usual checks are replaced by VerifyConnection, not dropped.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			for _, c := range cs.PeerCertificates {
				if Fingerprint(c) != want {
					continue
				}
				roots := x509.NewCertPool()
				roots.AddCert(c)
				_, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{
					Roots: roots, DNSName: ServerName, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
				return err
			}
			return errors.New("this is not the expected CompuFab server: its fingerprint does not match")
		},
	}, nil
}

const joinPrefix = "cfj_"

// JoinToken packs a secret and the authority's fingerprint into one string.
func (ca *CA) JoinToken(secret []byte) string {
	sum := sha256.Sum256(ca.Cert.Raw)
	return joinPrefix + base64.RawURLEncoding.EncodeToString(append(sum[:], secret...))
}

// ParseJoinToken returns the secret and the fingerprint of the server.
func ParseJoinToken(token string) (secret []byte, fingerprint string, err error) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(token), joinPrefix)
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if !ok || err != nil || len(b) < sha256.Size+16 {
		return nil, "", fmt.Errorf("not a join token: it should start with %q", joinPrefix)
	}
	return b[sha256.Size:], hex.EncodeToString(b[:sha256.Size]), nil
}
