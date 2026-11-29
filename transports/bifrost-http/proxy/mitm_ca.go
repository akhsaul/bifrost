package proxy

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	proxyCACertFileName = "proxy-ca.crt"
	proxyCAKeyFileName  = "proxy-ca.key"
	maxCachedLeafCerts  = 2048
)

// ProxyCA manages a local root CA used for optional TLS MITM inspection on CONNECT forward-proxy sessions.
type ProxyCA struct {
	certPath string
	certPEM  []byte
	caCert   *x509.Certificate
	caKey    *ecdsa.PrivateKey

	mu    sync.RWMutex
	leafs map[string]*cachedLeafCert
}

type cachedLeafCert struct {
	cert      *tls.Certificate
	expiresAt time.Time
}

// LoadOrCreateProxyCA loads an existing ECDSA root CA from dir (or generates and persists one when absent).
// When dir is empty, an ephemeral in-memory root CA is generated.
func LoadOrCreateProxyCA(dir string) (*ProxyCA, error) {
	if dir != "" {
		certPath := filepath.Join(dir, proxyCACertFileName)
		keyPath := filepath.Join(dir, proxyCAKeyFileName)
		if ca, err := loadProxyCAFromFiles(certPath, keyPath); err == nil {
			return ca, nil
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create proxy CA directory %s: %w", dir, err)
		}
		ca, certPEM, keyPEM, err := generateProxyCA()
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
			return nil, fmt.Errorf("write proxy CA cert %s: %w", certPath, err)
		}
		if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
			return nil, fmt.Errorf("write proxy CA key %s: %w", keyPath, err)
		}
		ca.certPath = certPath
		return ca, nil
	}
	ca, _, _, err := generateProxyCA()
	if err != nil {
		return nil, err
	}
	return ca, nil
}

func loadProxyCAFromFiles(certPath, keyPath string) (*ProxyCA, error) {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return nil, fmt.Errorf("invalid CA cert PEM")
	}
	caCert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	if time.Now().After(caCert.NotAfter.Add(-24 * time.Hour)) {
		return nil, fmt.Errorf("CA cert expired or expiring")
	}
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil {
		return nil, fmt.Errorf("invalid CA key PEM")
	}
	caKey, err := x509.ParseECPrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, err
	}
	return &ProxyCA{
		certPath: certPath,
		certPEM:  certPEM,
		caCert:   caCert,
		caKey:    caKey,
		leafs:    make(map[string]*cachedLeafCert),
	}, nil
}

func generateProxyCA() (*ProxyCA, []byte, []byte, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("generate proxy CA key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("generate proxy CA serial: %w", err)
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "Bifrost Proxy CA",
			Organization: []string{"Bifrost AI Gateway"},
		},
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("sign proxy CA cert: %w", err)
	}
	parsedCert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("parse proxy CA cert: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyBytes, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal proxy CA key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes})
	return &ProxyCA{
		certPEM: certPEM,
		caCert:  parsedCert,
		caKey:   priv,
		leafs:   make(map[string]*cachedLeafCert),
	}, certPEM, keyPEM, nil
}

// CertPath returns the on-disk filesystem path to proxy-ca.crt (or empty for ephemeral CAs).
func (ca *ProxyCA) CertPath() string {
	if ca == nil {
		return ""
	}
	return ca.certPath
}

// CertPEM returns the PEM-encoded public root CA certificate.
func (ca *ProxyCA) CertPEM() []byte {
	if ca == nil {
		return nil
	}
	return ca.certPEM
}

// TLSConfigForHost builds a server TLS config signing leaf certs dynamically for targetHost / SNI.
func (ca *ProxyCA) TLSConfigForHost(targetHost string) *tls.Config {
	fallbackHost := stripHostPortForCert(targetHost)
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			host := stripHostPortForCert(hello.ServerName)
			if host == "" {
				host = fallbackHost
			}
			if host == "" {
				host = "localhost"
			}
			return ca.leafForHost(host)
		},
	}
}

func (ca *ProxyCA) leafForHost(host string) (*tls.Certificate, error) {
	now := time.Now().UTC()

	ca.mu.RLock()
	cached, ok := ca.leafs[host]
	ca.mu.RUnlock()
	if ok && cached != nil && now.Before(cached.expiresAt.Add(-1*time.Hour)) {
		return cached.cert, nil
	}

	ca.mu.Lock()
	defer ca.mu.Unlock()
	if cached, ok := ca.leafs[host]; ok && cached != nil && now.Before(cached.expiresAt.Add(-1*time.Hour)) {
		return cached.cert, nil
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate leaf key for %s: %w", host, err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("generate leaf serial: %w", err)
	}
	expiresAt := now.Add(7 * 24 * time.Hour)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: host,
		},
		NotBefore:             now.Add(-1 * time.Hour),
		NotAfter:              expiresAt,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	if ip := net.ParseIP(host); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{host}
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.caCert, &leafKey.PublicKey, ca.caKey)
	if err != nil {
		return nil, fmt.Errorf("sign leaf cert for %s: %w", host, err)
	}
	leafParsed, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse leaf cert: %w", err)
	}

	tlsCert := &tls.Certificate{
		Certificate: [][]byte{der, ca.caCert.Raw},
		PrivateKey:  leafKey,
		Leaf:        leafParsed,
	}
	if len(ca.leafs) >= maxCachedLeafCerts {
		clear(ca.leafs)
	}
	ca.leafs[host] = &cachedLeafCert{
		cert:      tlsCert,
		expiresAt: expiresAt,
	}
	return tlsCert, nil
}

func stripHostPortForCert(raw string) string {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(raw, "[]")
}
