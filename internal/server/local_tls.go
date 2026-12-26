package server

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const localTLSLifetime = 397 * 24 * time.Hour

var localTLSMu sync.Mutex

// readLocalTLSFile refuses links and special files in the certificate directory.
func readLocalTLSFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 65536 {
		return nil, fmt.Errorf("invalid local TLS file: %s", filepath.Base(path))
	}
	return os.ReadFile(path)
}

func localTLSLeaf(certPEM, keyPEM []byte) (*x509.Certificate, error) {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil || len(pair.Certificate) == 0 {
		return nil, errors.New("local TLS certificate and key are missing or do not match")
	}
	return x509.ParseCertificate(pair.Certificate[0])
}

// Only certificates created by Aide may be replaced automatically.
func aideOwnedLocalTLS(leaf *x509.Certificate) bool {
	return leaf != nil && leaf.Subject.CommonName == "aide-local" &&
		bytes.Equal(leaf.RawSubject, leaf.RawIssuer) &&
		leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) == nil
}

func validateLocalTLS(leaf *x509.Certificate, now time.Time) error {
	if now.Before(leaf.NotBefore) || !now.Add(24*time.Hour).Before(leaf.NotAfter) {
		return errors.New("local TLS certificate is not yet valid or expires within 24 hours")
	}
	if leaf.NotAfter.Sub(leaf.NotBefore) > 398*24*time.Hour {
		return errors.New("local TLS certificate validity exceeds 398 days")
	}
	if leaf.IsCA || leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return errors.New("local TLS certificate must be a server signing leaf")
	}
	serverAuth := false
	for _, usage := range leaf.ExtKeyUsage {
		if usage == x509.ExtKeyUsageServerAuth || usage == x509.ExtKeyUsageAny {
			serverAuth = true
		}
	}
	if !serverAuth {
		return errors.New("local TLS certificate lacks server authentication usage")
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	for _, host := range []string{"localhost", "127.0.0.1"} {
		if _, err := leaf.Verify(x509.VerifyOptions{
			Roots: roots, DNSName: host, CurrentTime: now,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err != nil {
			return fmt.Errorf("local TLS certificate is invalid for %s: %w", host, err)
		}
	}
	return nil
}

func newLocalTLS(now time.Time) ([]byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}
	if serial.Sign() == 0 {
		serial.SetInt64(1)
	}
	template := x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "aide-local"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(localTLSLifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), nil
}

func stageLocalTLSFile(dir string, data []byte, mode os.FileMode) (string, error) {
	f, err := os.CreateTemp(dir, ".local-tls-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// installLocalTLS retains a private backup before replacing either file.
// If the second rename fails, restore the original key when possible.
func installLocalTLS(dir, certPath, keyPath string, oldCert, oldKey, cert, key []byte) error {
	certTemp, err := stageLocalTLSFile(dir, cert, 0644)
	if err != nil {
		return err
	}
	defer os.Remove(certTemp)
	keyTemp, err := stageLocalTLSFile(dir, key, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(keyTemp)
	if len(oldCert) != 0 || len(oldKey) != 0 {
		backup, err := os.MkdirTemp(dir, "local-tls-backup-")
		if err != nil {
			return err
		}
		for name, data := range map[string][]byte{"cert.pem": oldCert, "key.pem": oldKey} {
			if data != nil {
				if err := os.WriteFile(filepath.Join(backup, name), data, 0600); err != nil {
					return fmt.Errorf("back up local TLS: %w", err)
				}
			}
		}
	}
	if err := os.Rename(keyTemp, keyPath); err != nil {
		return err
	}
	if err := os.Rename(certTemp, certPath); err != nil {
		if oldKey == nil {
			_ = os.Remove(keyPath)
		} else if restore, e := stageLocalTLSFile(dir, oldKey, 0600); e == nil {
			_ = os.Rename(restore, keyPath)
			_ = os.Remove(restore)
		}
		return err
	}
	return nil
}

// ensureTLSCert reuses a compatible local pair and rotates obsolete Aide pairs.
// Custom certificates are never silently replaced.
func ensureTLSCert(dir string) (certPath, keyPath string, err error) {
	localTLSMu.Lock()
	defer localTLSMu.Unlock()
	certPath, keyPath = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	cert, err := readLocalTLSFile(certPath)
	if err != nil {
		return "", "", err
	}
	key, err := readLocalTLSFile(keyPath)
	if err != nil {
		return "", "", err
	}
	var leaf *x509.Certificate
	if block, _ := pem.Decode(cert); block != nil && block.Type == "CERTIFICATE" {
		leaf, _ = x509.ParseCertificate(block.Bytes)
	}
	pairLeaf, pairErr := localTLSLeaf(cert, key)
	if pairErr == nil {
		if err = validateLocalTLS(pairLeaf, time.Now()); err == nil {
			if err = os.Chmod(keyPath, 0600); err != nil {
				return "", "", err
			}
			return certPath, keyPath, nil
		}
	}
	if leaf != nil && !aideOwnedLocalTLS(leaf) {
		return "", "", fmt.Errorf("custom local TLS certificate needs repair; files preserved: %w", errors.Join(pairErr, err))
	}
	newCert, newKey, err := newLocalTLS(time.Now())
	if err != nil {
		return "", "", err
	}
	newLeaf, err := localTLSLeaf(newCert, newKey)
	if err != nil {
		return "", "", err
	}
	if err = validateLocalTLS(newLeaf, time.Now()); err != nil {
		return "", "", err
	}
	if err = installLocalTLS(dir, certPath, keyPath, cert, key, newCert, newKey); err != nil {
		return "", "", fmt.Errorf("install local TLS: %w", err)
	}
	if cert != nil || key != nil {
		log.Print("replaced incompatible local TLS certificate; previous files retained in a private backup")
	}
	return certPath, keyPath, nil
}
