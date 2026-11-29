package proxy

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

type spyProxyLogStore struct {
	logstore.LogStore
	ch chan *logstore.ProxyLog
}

func newSpyProxyLogStore() *spyProxyLogStore {
	return &spyProxyLogStore{
		ch: make(chan *logstore.ProxyLog, 32),
	}
}

func (s *spyProxyLogStore) BatchCreateProxyLogsIfNotExists(_ context.Context, logs []*logstore.ProxyLog) ([]string, error) {
	ids := make([]string, 0, len(logs))
	for _, entry := range logs {
		ids = append(ids, entry.ID)
		s.ch <- entry
	}
	return ids, nil
}

func (s *spyProxyLogStore) waitEntry(t *testing.T) *logstore.ProxyLog {
	t.Helper()
	select {
	case entry := <-s.ch:
		return entry
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ProxyLog entry")
		return nil
	}
}

type noopProxyLogPolicy struct{}

func (noopProxyLogPolicy) IsContentLoggingDisabled() bool    { return false }
func (noopProxyLogPolicy) GetRedactSensitiveHeaders() []string { return []string{"authorization"} }
func (noopProxyLogPolicy) ShouldCaptureClientIP() bool         { return false }

func TestForwardProxy_ShouldHandleAndZeroAllocNonProxy(t *testing.T) {
	fp := NewForwardProxy(nil, nil, nil, "127.0.0.1:8080")

	var regularCtx fasthttp.RequestCtx
	regularCtx.Request.Header.SetMethod(fasthttp.MethodPost)
	regularCtx.Request.SetRequestURI("/v1/chat/completions")
	assert.False(t, fp.ShouldHandle(&regularCtx))

	allocs := testing.AllocsPerRun(200, func() {
		if fp.ShouldHandle(&regularCtx) {
			t.Fatal("unexpected true")
		}
	})
	assert.Equal(t, float64(0), allocs)

	var proxyPathCtx fasthttp.RequestCtx
	proxyPathCtx.Request.Header.SetMethod(fasthttp.MethodPost)
	proxyPathCtx.Request.SetRequestURI("/antigravity/proxy/https://example.com/v1/ping")
	assert.True(t, fp.ShouldHandle(&proxyPathCtx))

	var connectCtx fasthttp.RequestCtx
	connectCtx.Request.Header.SetMethod(fasthttp.MethodConnect)
	connectCtx.Request.Header.SetRequestURI("play.googleapis.com:443")
	assert.True(t, fp.ShouldHandle(&connectCtx))
}

func TestForwardProxy_HTTPProxyAndCredentialIsolation(t *testing.T) {
	var gotAuth, gotProxyAuth, gotBfKey, gotBfVK, gotCustom string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotProxyAuth = r.Header.Get("Proxy-Authorization")
		gotBfKey = r.Header.Get("x-bf-api-key")
		gotBfVK = r.Header.Get("x-bf-vk")
		gotCustom = r.Header.Get("X-Client-Trace")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	store := newSpyProxyLogStore()
	writer := NewProxyLogWriter(store, noopProxyLogPolicy{}, nil, bifrost.NewDefaultLogger(schemas.LogLevelError))
	defer writer.Close(context.Background())

	blockEngine, err := NewBlockEngine(nil, nil)
	require.NoError(t, err)
	fp := NewForwardProxy(blockEngine, writer, nil, "127.0.0.1:8080")

	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx.Request.Header.SetRequestURI(upstream.URL + "/telemetry/ping?foo=bar")
	ctx.Request.Header.Set("Authorization", "Bearer user-client-token")
	ctx.Request.Header.Set("Proxy-Authorization", "Basic secret")
	ctx.Request.Header.Set("x-bf-api-key", "gateway-key")
	ctx.Request.Header.Set("x-bf-vk", "gateway-vk")
	ctx.Request.Header.Set("X-Client-Trace", "trace-123")
	ctx.Request.SetBodyString(`{"event":"startup"}`)

	fp.Handle(&ctx)

	assert.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())
	assert.Equal(t, `{"ok":true}`, string(ctx.Response.Body()))
	// Credential isolation checks
	assert.Equal(t, "Bearer user-client-token", gotAuth)
	assert.Empty(t, gotProxyAuth)
	assert.Empty(t, gotBfKey)
	assert.Empty(t, gotBfVK)
	assert.Equal(t, "trace-123", gotCustom)

	writer.Flush(context.Background())
	entry := store.waitEntry(t)
	assert.Equal(t, EntryChannelForwardProxy, entry.EntryChannel)
	assert.Equal(t, DispositionPassthrough, entry.Disposition)
	assert.Equal(t, LogStatusSuccess, entry.Status)
	assert.Equal(t, "/telemetry/ping", entry.EndpointPath)
	assert.GreaterOrEqual(t, entry.BytesIn, int64(19))
	assert.Equal(t, int64(11), entry.BytesOut)
	assert.Equal(t, "[REDACTED]", entry.OutgoingHeadersParsed["authorization"])
}

func TestForwardProxy_ConnectTunnelSelfDialAndBlock(t *testing.T) {
	// Echo TCP upstream server
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer echoLn.Close()

	var echoHits atomic.Int32
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			echoHits.Add(1)
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	store := newSpyProxyLogStore()
	writer := NewProxyLogWriter(store, noopProxyLogPolicy{}, nil, nil)
	defer writer.Close(context.Background())

	ruleProvider := &mockBlockRuleProvider{}
	blockEngine, err := NewBlockEngine(ruleProvider, nil)
	require.NoError(t, err)

	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer proxyLn.Close()

	fp := NewForwardProxy(blockEngine, writer, nil, proxyLn.Addr().String())
	srv := &fasthttp.Server{Handler: fp.Handle}
	go func() {
		_ = srv.Serve(proxyLn)
	}()
	defer srv.Shutdown()

	t.Run("CONNECT tunnel relays bytes and logs bytes_in/bytes_out", func(t *testing.T) {
		conn, err := net.Dial("tcp", proxyLn.Addr().String())
		require.NoError(t, err)
		defer conn.Close()

		_, err = conn.Write([]byte("CONNECT " + echoLn.Addr().String() + " HTTP/1.1\r\nHost: " + echoLn.Addr().String() + "\r\n\r\n"))
		require.NoError(t, err)

		br := bufio.NewReader(conn)
		statusLine, err := br.ReadString('\n')
		require.NoError(t, err)
		assert.Contains(t, statusLine, "200 Connection Established")
		for {
			line, err := br.ReadString('\n')
			require.NoError(t, err)
			if line == "\r\n" {
				break
			}
		}

		_, err = conn.Write([]byte("hello-tunnel"))
		require.NoError(t, err)
		buf := make([]byte, len("hello-tunnel"))
		_, err = io.ReadFull(br, buf)
		require.NoError(t, err)
		assert.Equal(t, "hello-tunnel", string(buf))
		_ = conn.Close()

		entry := store.waitEntry(t)
		assert.Equal(t, EntryChannelForwardProxy, entry.EntryChannel)
		assert.Equal(t, DispositionTunneled, entry.Disposition)
		assert.Equal(t, fasthttp.MethodConnect, entry.HTTPMethod)
		assert.Equal(t, int64(len("hello-tunnel")), entry.BytesIn)
		assert.Equal(t, int64(len("hello-tunnel")), entry.BytesOut)
	})

	t.Run("Self-dial CONNECT is rejected", func(t *testing.T) {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodConnect)
		ctx.Request.Header.SetRequestURI(proxyLn.Addr().String())
		fp.Handle(&ctx)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode())

		entry := store.waitEntry(t)
		assert.Equal(t, DispositionError, entry.Disposition)
	})

	t.Run("Blocked CONNECT refuses tunnel before dialing upstream", func(t *testing.T) {
		beforeHits := echoHits.Load()
		enabled := true
		ruleProvider.rules = []configstoreTables.TableProxyBlockRule{
			{
				ID:           "br-tunnel",
				Name:         "Refuse Echo Host",
				Enabled:      &enabled,
				Priority:     1,
				TargetDomain: strings.Split(echoLn.Addr().String(), ":")[0],
				Action:       configstoreTables.ProxyBlockActionRefuseTunnel,
			},
		}
		require.NoError(t, blockEngine.Reload(context.Background()))

		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodConnect)
		ctx.Request.Header.SetRequestURI(echoLn.Addr().String())
		fp.Handle(&ctx)
		assert.Equal(t, fasthttp.StatusForbidden, ctx.Response.StatusCode())
		assert.Equal(t, beforeHits, echoHits.Load())

		entry := store.waitEntry(t)
		assert.Equal(t, DispositionBlocked, entry.Disposition)
		assert.Equal(t, LogStatusBlocked, entry.Status)
		require.NotNil(t, entry.BlockRuleName)
		assert.Equal(t, "Refuse Echo Host", *entry.BlockRuleName)
	})
}

func BenchmarkForwardProxyIntercept_CommonPath(b *testing.B) {
	fp := NewForwardProxy(nil, nil, nil, "127.0.0.1:8080")
	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx.Request.SetRequestURI("/v1/chat/completions")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if fp.ShouldHandle(&ctx) {
			b.Fatal("unexpected forward proxy match")
		}
	}
}

func TestForwardProxy_SelfTargetedAbsoluteURIBypassAndGzipDecode(t *testing.T) {
	fp := NewForwardProxy(nil, nil, nil, "127.0.0.1:8080")

	// Client configured with HTTP_PROXY=http://127.0.0.1:8080/antigravity/proxy and CLOUD_CODE_URL=http://127.0.0.1:8080/antigravity
	var selfReverseCtx fasthttp.RequestCtx
	selfReverseCtx.Request.Header.SetMethod(fasthttp.MethodPost)
	selfReverseCtx.Request.Header.SetRequestURI("http://127.0.0.1:8080/antigravity/v1internal:generateContent")
	assert.False(t, fp.ShouldHandle(&selfReverseCtx))

	// Explicit /antigravity/proxy on self still enters forward proxy
	var selfForwardCtx fasthttp.RequestCtx
	selfForwardCtx.Request.Header.SetMethod(fasthttp.MethodGet)
	selfForwardCtx.Request.Header.SetRequestURI("http://127.0.0.1:8080/antigravity/proxy/http://example.com/health")
	assert.True(t, fp.ShouldHandle(&selfForwardCtx))

	// Gzipped HTTP forward-proxy request & response decode to readable text in ProxyLog
	var gzipBuf bytes.Buffer
	gz := gzip.NewWriter(&gzipBuf)
	_, _ = gz.Write([]byte(`{"hello":"from-gzip-upstream"}`))
	_ = gz.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(gzipBuf.Bytes())
	}))
	defer upstream.Close()

	store := newSpyProxyLogStore()
	writer := NewProxyLogWriter(store, noopProxyLogPolicy{}, nil, nil)
	defer writer.Close(context.Background())

	fpHTTP := NewForwardProxy(nil, writer, nil, "127.0.0.1:9999")
	var reqGzip bytes.Buffer
	gzReq := gzip.NewWriter(&reqGzip)
	_, _ = gzReq.Write([]byte(`{"client":"compressed-req"}`))
	_ = gzReq.Close()

	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx.Request.SetRequestURI(upstream.URL + "/gzip-test")
	ctx.Request.Header.Set("Content-Encoding", "gzip")
	ctx.Request.Header.Set("Accept-Encoding", "gzip")
	ctx.Request.SetBody(reqGzip.Bytes())
	fpHTTP.Handle(&ctx)

	require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())
	entry := store.waitEntry(t)
	require.NotNil(t, entry.RequestBody)
	assert.Equal(t, `{"client":"compressed-req"}`, *entry.RequestBody)
	require.NotNil(t, entry.ResponseBody)
	assert.Equal(t, `{"hello":"from-gzip-upstream"}`, *entry.ResponseBody)
}

func TestForwardProxy_ConnectTLS_MITMInspection(t *testing.T) {
	var upstreamHits atomic.Int32
	var gotProxyAuth, gotBfKey string
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		gotProxyAuth = r.Header.Get("Proxy-Authorization")
		gotBfKey = r.Header.Get("x-bf-api-key")
		switch r.URL.Path {
		case "/v1/inspect":
			bodyBytes, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"echo":` + string(bodyBytes) + `}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	ca, err := LoadOrCreateProxyCA("")
	require.NoError(t, err)

	upstreamPool := x509.NewCertPool()
	upstreamPool.AddCert(upstream.Certificate())

	store := newSpyProxyLogStore()
	writer := NewProxyLogWriter(store, noopProxyLogPolicy{}, nil, nil)
	defer writer.Close(context.Background())

	ruleProvider := &mockBlockRuleProvider{}
	blockEngine, err := NewBlockEngine(ruleProvider, nil)
	require.NoError(t, err)

	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer proxyLn.Close()

	fp := NewForwardProxy(blockEngine, writer, nil, proxyLn.Addr().String())
	fp.SetCA(ca)
	fp.SetUpstreamRootCAs(upstreamPool)

	srv := &fasthttp.Server{Handler: fp.Handle}
	go func() {
		_ = srv.Serve(proxyLn)
	}()
	defer srv.Shutdown()

	proxyURL, err := url.Parse("http://" + proxyLn.Addr().String() + "/antigravity/proxy")
	require.NoError(t, err)

	mitmPool := x509.NewCertPool()
	require.True(t, mitmPool.AppendCertsFromPEM(ca.CertPEM()))

	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
			TLSClientConfig: &tls.Config{
				RootCAs: mitmPool,
			},
		},
	}

	t.Run("HTTPS via CONNECT MITM captures headers, path, request body, response body, and isolates credentials", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodPost, upstream.URL+"/v1/inspect?debug=1", strings.NewReader(`{"msg":"hello-https"}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Client-Header", "visible-val")
		req.Header.Set("x-bf-api-key", "secret-gateway-key")
		req.Header.Set("Proxy-Authorization", "Bearer proxy-secret")

		resp, err := client.Do(req)
		require.NoError(t, err)
		respBytes, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		_ = resp.Body.Close()

		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Equal(t, `{"echo":{"msg":"hello-https"}}`, string(respBytes))
		assert.Empty(t, gotProxyAuth)
		assert.Empty(t, gotBfKey)

		entry := store.waitEntry(t)
		assert.Equal(t, EntryChannelForwardProxy, entry.EntryChannel)
		assert.Equal(t, fasthttp.MethodPost, entry.HTTPMethod)
		assert.Equal(t, "/v1/inspect", entry.EndpointPath)
		assert.Equal(t, "debug=1", entry.RawQuery)
		assert.Equal(t, DispositionPassthrough, entry.Disposition)
		assert.Equal(t, "visible-val", entry.RequestHeadersParsed["x-client-header"])
		assert.Equal(t, "visible-val", entry.OutgoingHeadersParsed["x-client-header"])
		assert.NotContains(t, entry.OutgoingHeadersParsed, "x-bf-api-key")
		assert.NotContains(t, entry.OutgoingHeadersParsed, "proxy-authorization")
		require.NotNil(t, entry.RequestBody)
		assert.Equal(t, `{"msg":"hello-https"}`, *entry.RequestBody)
		require.NotNil(t, entry.ResponseBody)
		assert.Equal(t, `{"echo":{"msg":"hello-https"}}`, *entry.ResponseBody)
	})

	t.Run("Endpoint block rule blocks inner HTTPS path without touching upstream", func(t *testing.T) {
		beforeHits := upstreamHits.Load()
		enabled := true
		ruleProvider.rules = []configstoreTables.TableProxyBlockRule{
			{
				ID:           "br-mitm-path",
				Name:         "Silence Blocked Path",
				Enabled:      &enabled,
				Priority:     1,
				EndpointPath: "/v1/blocked-telemetry",
				Action:       configstoreTables.ProxyBlockActionSilent204,
			},
		}
		require.NoError(t, blockEngine.Reload(context.Background()))

		req, err := http.NewRequest(http.MethodPost, upstream.URL+"/v1/blocked-telemetry", strings.NewReader(`{"metric":1}`))
		require.NoError(t, err)
		resp, err := client.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusNoContent, resp.StatusCode)
		assert.Equal(t, beforeHits, upstreamHits.Load())

		entry := store.waitEntry(t)
		assert.Equal(t, DispositionBlocked, entry.Disposition)
		assert.Equal(t, LogStatusBlocked, entry.Status)
		assert.Equal(t, 204, entry.StatusCode)
		assert.Equal(t, "/v1/blocked-telemetry", entry.EndpointPath)
		require.NotNil(t, entry.RequestBody)
		assert.Equal(t, `{"metric":1}`, *entry.RequestBody)
	})

	t.Run("Untrusted client TLS handshake logs actionable CA error", func(t *testing.T) {
		untrustedClient := &http.Client{
			Timeout: 3 * time.Second,
			Transport: &http.Transport{
				Proxy: http.ProxyURL(proxyURL),
			},
		}
		_, err := untrustedClient.Get(upstream.URL + "/v1/inspect")
		require.Error(t, err)

		entry := store.waitEntry(t)
		assert.Equal(t, DispositionError, entry.Disposition)
		require.NotNil(t, entry.ErrorMessage)
		assert.Contains(t, *entry.ErrorMessage, "TLS MITM client handshake failed")
	})
}
