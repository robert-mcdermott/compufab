package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Browsers get the operator's certificate, while nodes and pinned clients
// keep using the built-in one.
func TestOwnCertificate(t *testing.T) {
	w := newWorld(t)
	w.stopServer()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "own"}, DNSNames: []string{"fab.example.org"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	w.opts.Cert, w.opts.Key = filepath.Join(w.dir, "own.crt"), filepath.Join(w.dir, "own.key")
	os.WriteFile(w.opts.Cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(w.opts.Key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600)
	w.startServer()

	roots := x509.NewCertPool()
	own, _ := x509.ParseCertificate(der)
	roots.AddCert(own)
	c, err := tls.Dial("tcp", w.addr, &tls.Config{RootCAs: roots, ServerName: "fab.example.org"})
	if err != nil {
		t.Fatal("a browser does not get the own certificate:", err)
	}
	c.Close()
	w.up() // A node still joins and connects, and the pinned test client still works.
	if got := w.log(w.submit(script("say:hi")).ID); got != "hi\n" {
		t.Fatal(got)
	}

	w.stopServer()
	os.WriteFile(w.opts.Key, []byte("not a key"), 0o600)
	if _, err := Open(filepath.Join(w.dir, "server"), w.opts); err == nil {
		t.Fatal("started with a broken key")
	}
}
