package server

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// tlsCertificate is one certificate the transport can serve, already decoded for display.
type tlsCertificate struct {
	Host      string   `json:"host"`
	Subject   string   `json:"subject"`
	Issuer    string   `json:"issuer"`
	DNSNames  []string `json:"dnsNames"`
	NotBefore int64    `json:"notBefore"`
	NotAfter  int64    `json:"notAfter"`
	DaysLeft  int      `json:"daysLeft"`
	Source    string   `json:"source"`
}

type tlsStatus struct {
	Enabled      bool             `json:"enabled"`
	Mode         string           `json:"mode"`
	Challenge    string           `json:"challenge"`
	Hosts        []string         `json:"hosts"`
	Directory    string           `json:"directory"`
	Email        string           `json:"email"`
	Cache        string           `json:"cache"`
	Certificates []tlsCertificate `json:"certificates"`
	Issues       []string         `json:"issues"`
}

func parseCertificatePEM(raw []byte) (tlsCertificate, error) {
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return tlsCertificate{}, errors.New("证书不是 PEM 格式")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return tlsCertificate{}, fmt.Errorf("解析证书: %w", err)
	}
	name := ""
	if len(cert.DNSNames) > 0 {
		name = cert.DNSNames[0]
	} else if cert.Subject.CommonName != "" {
		name = cert.Subject.CommonName
	}
	return tlsCertificate{
		Host:      name,
		Subject:   cert.Subject.String(),
		Issuer:    cert.Issuer.String(),
		DNSNames:  cert.DNSNames,
		NotBefore: cert.NotBefore.Unix(),
		NotAfter:  cert.NotAfter.Unix(),
		DaysLeft:  int(time.Until(cert.NotAfter).Hours() / 24),
	}, nil
}

// tlsStatus reports the configured transport TLS mode and the certificates it can serve.
// It only reads the configuration and the on-disk caches; it never triggers a renewal.
func (a *app) tlsStatus(ctx context.Context) tlsStatus {
	status := tlsStatus{Challenge: env("HARBOR_ACME_CHALLENGE", "http")}
	status.Directory = os.Getenv("HARBOR_ACME_DIRECTORY")
	status.Email = os.Getenv("HARBOR_ACME_EMAIL")
	status.Cache = os.Getenv("HARBOR_ACME_CACHE")
	transport := a.transportTLS
	switch {
	case transport.pem != nil:
		status.Enabled, status.Mode = true, "pem"
		status.Hosts = []string{transport.pem.certFile}
		raw, err := os.ReadFile(transport.pem.certFile)
		if err != nil {
			status.Issues = append(status.Issues, err.Error())
			break
		}
		cert, err := parseCertificatePEM(raw)
		if err != nil {
			status.Issues = append(status.Issues, err.Error())
			break
		}
		cert.Host = firstHost(cert.Host, transport.pem.certFile)
		cert.Source = "file"
		status.Hosts = cert.DNSNames
		status.Certificates = append(status.Certificates, cert)
	case transport.acme != nil:
		status.Enabled, status.Mode = true, "acme-http"
		status.Hosts = transport.acme.hosts
		for _, host := range status.Hosts {
			raw, err := transport.acme.manager.Cache.Get(ctx, host)
			if err != nil {
				status.Issues = append(status.Issues, fmt.Sprintf("%s: 尚未签发或无法读取缓存证书", host))
				continue
			}
			cert, err := parseCertificatePEM(raw)
			if err != nil {
				status.Issues = append(status.Issues, fmt.Sprintf("%s: %v", host, err))
				continue
			}
			cert.Host, cert.Source = host, "cache"
			status.Certificates = append(status.Certificates, cert)
		}
	case transport.dns != nil:
		status.Enabled, status.Mode = true, "acme-dns"
		status.Hosts = transport.dns.hosts
		for _, host := range status.Hosts {
			path := filepath.Join(status.Cache, "cloudflare", "certificates", host, host+".crt")
			raw, err := os.ReadFile(path)
			if err != nil {
				status.Issues = append(status.Issues, fmt.Sprintf("%s: 尚未签发或无法读取 %s", host, path))
				continue
			}
			cert, err := parseCertificatePEM(raw)
			if err != nil {
				status.Issues = append(status.Issues, fmt.Sprintf("%s: %v", host, err))
				continue
			}
			cert.Host, cert.Source = host, "file"
			status.Certificates = append(status.Certificates, cert)
		}
	default:
		status.Mode = "off"
	}
	for _, cert := range status.Certificates {
		if cert.DaysLeft < 14 {
			status.Issues = append(status.Issues, fmt.Sprintf("%s 的证书将在 %d 天后到期", cert.Host, cert.DaysLeft))
		}
	}
	return status
}

func firstHost(name, fallback string) string {
	if name != "" {
		return name
	}
	return filepath.Base(fallback)
}

func (a *app) adminTLS(w http.ResponseWriter, r *http.Request, _ string) {
	reply(w, http.StatusOK, a.tlsStatus(r.Context()))
}

