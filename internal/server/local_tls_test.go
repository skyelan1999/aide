package server

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func testLocalTLSPair(t *testing.T, name string, before, after time.Time, hosts []string) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: before, NotAfter: after, DNSNames: hosts,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if len(hosts) != 0 && hosts[0] == "localhost" {
		tmpl.IPAddresses = append(tmpl.IPAddresses, []byte{127, 0, 0, 1})
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

func TestLocalTLSRecovery(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name          string
		before, after time.Time
		hosts         []string
		mismatch      bool
	}{
		{"legacy lifetime", now.Add(-time.Hour), now.Add(10 * 365 * 24 * time.Hour), []string{"localhost"}, false},
		{"expired", now.Add(-48 * time.Hour), now.Add(-time.Hour), []string{"localhost"}, false},
		{"future", now.Add(time.Hour), now.Add(24 * time.Hour), []string{"localhost"}, false},
		{"wrong hostname", now.Add(-time.Hour), now.Add(48 * time.Hour), []string{"other.invalid"}, false},
		{"key mismatch", now.Add(-time.Hour), now.Add(48 * time.Hour), []string{"localhost"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cert, key := testLocalTLSPair(t, "aide-local", tc.before, tc.after, tc.hosts)
			if tc.mismatch {
				_, key = testLocalTLSPair(t, "aide-local", tc.before, tc.after, tc.hosts)
			}
			if err := os.WriteFile(filepath.Join(dir, "cert.pem"), cert, 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "key.pem"), key, 0600); err != nil {
				t.Fatal(err)
			}
			cp, kp, err := ensureTLSCert(dir)
			if err != nil {
				t.Fatal(err)
			}
			newCert, _ := os.ReadFile(cp)
			newKey, _ := os.ReadFile(kp)
			leaf, err := localTLSLeaf(newCert, newKey)
			if err != nil || validateLocalTLS(leaf, time.Now()) != nil || bytes.Equal(cert, newCert) {
				t.Fatal("replacement is invalid or unchanged")
			}
			backups, _ := filepath.Glob(filepath.Join(dir, "local-tls-backup-*"))
			if len(backups) != 1 {
				t.Fatalf("backups: %v", backups)
			}
			for name, want := range map[string][]byte{"cert.pem": cert, "key.pem": key} {
				path := filepath.Join(backups[0], name)
				got, e := os.ReadFile(path)
				info, statErr := os.Stat(path)
				if e != nil || statErr != nil || !bytes.Equal(got, want) || info.Mode().Perm() != 0600 {
					t.Fatal("backup contents or permissions")
				}
			}
			if _, _, err = ensureTLSCert(dir); err != nil {
				t.Fatal(err)
			}
			again, _ := os.ReadFile(cp)
			if !bytes.Equal(newCert, again) {
				t.Fatal("compatible certificate rotated")
			}
		})
	}
}

func TestLocalTLSCustomAndUnsafeFilesPreserved(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	cert, key := testLocalTLSPair(t, "custom", now.Add(-time.Hour), now.Add(10*365*24*time.Hour), []string{"localhost"})
	cp, kp := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(cp, cert, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kp, key, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ensureTLSCert(dir); err == nil {
		t.Fatal("expected custom certificate error")
	}
	got, _ := os.ReadFile(cp)
	if !bytes.Equal(got, cert) {
		t.Fatal("custom certificate was changed")
	}
	if err := os.Remove(cp); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(kp, cp); err != nil {
		t.Skip("symlink unavailable")
	}
	if _, _, err := ensureTLSCert(dir); err == nil {
		t.Fatal("expected symlink rejection")
	}
}

func TestLocalTLSConcurrentInitialization(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _, err := ensureTLSCert(dir); errs <- err }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "local-tls-backup-*"))
	if len(backups) != 0 {
		t.Fatal("fresh certificate unexpectedly rotated")
	}
}

func TestLocalTLSUsageValidation(t *testing.T) {
	cert, key, err := newLocalTLS(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := localTLSLeaf(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*x509.Certificate){
		func(c *x509.Certificate) { c.ExtKeyUsage = nil },
		func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth} },
		func(c *x509.Certificate) { c.KeyUsage = x509.KeyUsageCertSign },
		func(c *x509.Certificate) { c.IsCA = true },
	} {
		invalid := *leaf
		change(&invalid)
		if validateLocalTLS(&invalid, time.Now()) == nil {
			t.Fatal("invalid server certificate usage accepted")
		}
	}
}
