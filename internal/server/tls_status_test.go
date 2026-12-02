package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTestCertificate(t *testing.T, host string, notAfter time.Time) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(42),
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{host},
		NotBefore:    notAfter.Add(-90 * 24 * time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "cert.pem")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := pem.Encode(file, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTLSStatusOffByDefault(t *testing.T) {
	a := alertTestApp(t)
	status := a.tlsStatus(context.Background())
	if status.Enabled || status.Mode != "off" || len(status.Certificates) != 0 {
		t.Fatalf("unexpected status without TLS: %+v", status)
	}
}

func TestTLSStatusReadsPEMCertificate(t *testing.T) {
	a := alertTestApp(t)
	path := writeTestCertificate(t, "mail.example.test", time.Now().Add(30*24*time.Hour))
	a.transportTLS = inboundTLS{pem: &pemTLS{certFile: path, keyFile: path}}

	status := a.tlsStatus(context.Background())
	if !status.Enabled || status.Mode != "pem" {
		t.Fatalf("unexpected mode: %+v", status)
	}
	if len(status.Certificates) != 1 {
		t.Fatalf("expected one certificate, got %+v", status.Certificates)
	}
	cert := status.Certificates[0]
	if cert.Host != "mail.example.test" || cert.DaysLeft < 29 || cert.DaysLeft > 30 {
		t.Fatalf("unexpected certificate: %+v", cert)
	}
	if len(status.Issues) != 0 {
		t.Fatalf("unexpected issues: %v", status.Issues)
	}
}

func TestTLSStatusWarnsAboutExpiringCertificate(t *testing.T) {
	a := alertTestApp(t)
	path := writeTestCertificate(t, "mail.example.test", time.Now().Add(5*24*time.Hour))
	a.transportTLS = inboundTLS{pem: &pemTLS{certFile: path, keyFile: path}}

	status := a.tlsStatus(context.Background())
	if len(status.Issues) != 1 {
		t.Fatalf("expected an expiry warning, got %v", status.Issues)
	}
}

func TestTLSStatusReportsMissingPEMFile(t *testing.T) {
	a := alertTestApp(t)
	a.transportTLS = inboundTLS{pem: &pemTLS{certFile: filepath.Join(t.TempDir(), "absent.pem")}}

	status := a.tlsStatus(context.Background())
	if len(status.Certificates) != 0 || len(status.Issues) != 1 {
		t.Fatalf("unexpected status: %+v", status)
	}
}
