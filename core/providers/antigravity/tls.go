package antigravity

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"sync"

	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

var (
	// AgyCipherSuites are the exact cipher suites used by agy / BoringCrypto
	// as recorded in TLS handshakes with Google Cloud Code servers.
	AgyCipherSuites = []uint16{
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
		tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA,
		tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA,
		tls.TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA,
	}

	// AgyCurvePreferences mirrors agy / BoringCrypto elliptic curve preferences.
	AgyCurvePreferences = []tls.CurveID{
		tls.X25519,
		tls.CurveP256,
		tls.CurveP384,
		tls.CurveP521,
	}

	// defaultLRUSessionCache provides session ticket / resumption (0-RTT) caching
	// to optimize handshake latency and match agy client behavior.
	defaultLRUSessionCache = tls.NewLRUClientSessionCache(256)

	certPoolOnce sync.Once
	rootCertPool *x509.CertPool
)

// getRootCertPool returns the system root CA pool augmented with any custom CAs
// from standard environment variables (AGY_LLM_GATEWAY_CA_CERT, SSL_CERT_FILE, etc.).
func getRootCertPool(customCAPEM string) *x509.CertPool {
	certPoolOnce.Do(func() {
		var err error
		rootCertPool, err = x509.SystemCertPool()
		if err != nil || rootCertPool == nil {
			rootCertPool = x509.NewCertPool()
		}

		envPaths := []string{
			os.Getenv("AGY_LLM_GATEWAY_CA_CERT"),
			os.Getenv("GRPC_DEFAULT_SSL_ROOTS_FILE_PATH"),
			os.Getenv("SSL_CERT_FILE"),
		}

		for _, path := range envPaths {
			if path != "" {
				if data, err := os.ReadFile(path); err == nil {
					rootCertPool.AppendCertsFromPEM(data)
				}
			}
		}

		certDir := os.Getenv("SSL_CERT_DIR")
		if certDir != "" {
			entries, err := os.ReadDir(certDir)
			if err == nil {
				for _, entry := range entries {
					if !entry.IsDir() && (strings.HasSuffix(entry.Name(), ".crt") || strings.HasSuffix(entry.Name(), ".pem")) {
						if data, err := os.ReadFile(filepath.Join(certDir, entry.Name())); err == nil {
							rootCertPool.AppendCertsFromPEM(data)
						}
					}
				}
			}
		}
	})

	if customCAPEM != "" {
		pool := rootCertPool.Clone()
		pool.AppendCertsFromPEM([]byte(customCAPEM))
		return pool
	}

	return rootCertPool
}

// BuildAntigravityTLSConfig creates a *tls.Config matching agy's TLS fingerprint.
func BuildAntigravityTLSConfig(networkConfig schemas.NetworkConfig, base *tls.Config, logger schemas.Logger) *tls.Config {
	var cfg *tls.Config
	if base != nil {
		cfg = base.Clone()
	} else {
		cfg = &tls.Config{}
	}

	cfg.MinVersion = tls.VersionTLS12
	cfg.MaxVersion = tls.VersionTLS13
	cfg.CipherSuites = AgyCipherSuites
	cfg.CurvePreferences = AgyCurvePreferences
	// ALPN http/1.1 avoids HTTP/2 stream multiplexing drops with Google endpoints on fasthttp
	cfg.NextProtos = []string{"http/1.1"}
	cfg.ClientSessionCache = defaultLRUSessionCache
	cfg.SessionTicketsDisabled = false

	if networkConfig.InsecureSkipVerify {
		if logger != nil {
			logger.Warn("insecure_skip_verify is enabled for Antigravity provider — TLS verification disabled.")
		}
		cfg.InsecureSkipVerify = true
	}

	caCertPEM := ""
	if networkConfig.CACertPEM != nil {
		caCertPEM = networkConfig.CACertPEM.GetValue()
	}
	cfg.RootCAs = getRootCertPool(caCertPEM)

	return cfg
}

// ConfigureAntigravityTLS applies the custom agy-compatible TLS configuration to a fasthttp.Client.
func ConfigureAntigravityTLS(client *fasthttp.Client, networkConfig schemas.NetworkConfig, logger schemas.Logger) *fasthttp.Client {
	client.TLSConfig = BuildAntigravityTLSConfig(networkConfig, client.TLSConfig, logger)
	return client
}
