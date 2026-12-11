package integrations

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	"github.com/fasthttp/router"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/providers/antigravity"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/maximhq/bifrost/framework/tracing"
	"github.com/maximhq/bifrost/plugins/circuitbreaker"
	"github.com/maximhq/bifrost/plugins/logging"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/proxy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

func TestAntigravityPassthroughRouter_Config(t *testing.T) {
	passthroughRouter := NewAntigravityPassthroughRouter(nil, &mockHandlerStore{}, nil, &testLogger{})
	require.NotNil(t, passthroughRouter)
	cfg := passthroughRouter.passthroughCfg
	require.NotNil(t, cfg)

	assert.Equal(t, schemas.Antigravity, cfg.Provider)
	assert.True(t, cfg.PreserveProxyHeaders)
	assert.NotNil(t, cfg.TransformBody)
	assert.Contains(t, cfg.StripPrefix, "/antigravity")
	assert.Contains(t, cfg.StripPrefix, "/antigravity_passthrough")
	assert.Contains(t, cfg.DirectRoutes, "/v1internal:streamGenerateContent")
	assert.Contains(t, cfg.DirectRoutes, "/v1internal:loadCodeAssist")

	// Test StreamingPath
	assert.True(t, cfg.StreamingPath(fasthttp.MethodPost, "/v1internal:streamGenerateContent"))
	assert.True(t, cfg.StreamingPath(fasthttp.MethodPost, "/antigravity/v1internal:streamGenerateContent?alt=sse"))
	assert.False(t, cfg.StreamingPath(fasthttp.MethodPost, "/v1internal:loadCodeAssist"))
	assert.False(t, cfg.StreamingPath(fasthttp.MethodPost, "/v1internal:generateContent"))

	// Test ModelFreePath
	assert.True(t, cfg.ModelFreePath(fasthttp.MethodPost, "/v1internal:loadCodeAssist"))
	assert.True(t, cfg.ModelFreePath(fasthttp.MethodPost, "/v1internal:fetchAvailableModels"))
	assert.True(t, cfg.ModelFreePath(fasthttp.MethodPost, "/v1internal:retrieveUserQuotaSummary"))
	assert.False(t, cfg.ModelFreePath(fasthttp.MethodPost, "/v1internal:streamGenerateContent"))
	assert.False(t, cfg.ModelFreePath(fasthttp.MethodPost, "/v1internal:generateContent"))
}

func TestAntigravityPassthroughRouter_StripPrefix(t *testing.T) {
	prefixes := []string{"/antigravity_passthrough", "/antigravity"}

	// 1. With /antigravity prefix
	path, _, ok := stripPassthroughPrefix("/antigravity/v1internal:streamGenerateContent", prefixes)
	assert.True(t, ok)
	assert.Equal(t, "/v1internal:streamGenerateContent", path)

	// 2. With /antigravity_passthrough prefix
	path, _, ok = stripPassthroughPrefix("/antigravity_passthrough/v1internal:loadCodeAssist", prefixes)
	assert.True(t, ok)
	assert.Equal(t, "/v1internal:loadCodeAssist", path)

	// 3. Direct /v1internal: route
	path, _, ok = stripPassthroughPrefix("/v1internal:retrieveUserQuotaSummary", prefixes)
	assert.True(t, ok)
	assert.Equal(t, "/v1internal:retrieveUserQuotaSummary", path)
}

func TestAntigravityPassthroughRouter_RegisterRoutes(t *testing.T) {
	r := router.New()
	passthroughRouter := NewAntigravityPassthroughRouter(nil, &mockHandlerStore{}, nil, &testLogger{})
	identity := func(next fasthttp.RequestHandler) fasthttp.RequestHandler { return next }

	// Should register routes without error/panic
	assert.NotPanics(t, func() {
		passthroughRouter.RegisterRoutes(r, identity)
	})
}

func TestAntigravityPassthroughRouter_PreserveProxyHeaders(t *testing.T) {
	t.Run("preserve proxy headers forwards gzip and keeps caller x-request-id while dropping gateway x-request-id", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.Header.Set("Authorization", "Bearer caller-secret")
		ctx.Request.Header.Set("Accept-Encoding", "gzip")
		ctx.Request.Header.Set("User-Agent", "antigravity/2.1.1")
		ctx.Request.Header.Set("Content-Type", "application/json")
		ctx.Request.Header.Set("X-Custom-Header", "keep-me")
		ctx.Request.Header.Set("X-Bf-Vk", "vk-123")
		ctx.Request.Header.Set("Host", "127.0.0.1:2972")
		ctx.Request.Header.Set("Connection", "keep-alive")
		ctx.Request.Header.Set("Transfer-Encoding", "chunked")
		ctx.Request.Header.Set("X-Request-Id", "gateway-uuid")
		ctx.SetUserValue(string(schemas.BifrostContextKeyGeneratedRequestID), true)

		safeHeaders, callerAuth := extractPassthroughSafeHeaders(ctx, true)
		assert.Equal(t, "Bearer caller-secret", callerAuth)
		assert.Equal(t, "gzip", safeHeaders["accept-encoding"])
		assert.Equal(t, "antigravity/2.1.1", safeHeaders["user-agent"])
		assert.Equal(t, "application/json", safeHeaders["content-type"])
		assert.Equal(t, "keep-me", safeHeaders["x-custom-header"])
		assert.NotContains(t, safeHeaders, "authorization")
		assert.NotContains(t, safeHeaders, "x-bf-vk")
		assert.NotContains(t, safeHeaders, "host")
		assert.NotContains(t, safeHeaders, "connection")
		assert.NotContains(t, safeHeaders, "transfer-encoding")
		assert.NotContains(t, safeHeaders, "x-request-id")

		// Caller-supplied x-request-id (not generated by TracingMiddleware) must be preserved
		ctxCaller := &fasthttp.RequestCtx{}
		ctxCaller.Request.Header.Set("X-Request-Id", "caller-req-123")
		safeCaller, _ := extractPassthroughSafeHeaders(ctxCaller, true)
		assert.Equal(t, "caller-req-123", safeCaller["x-request-id"])
	})

	t.Run("default passthrough mode preserves legacy strip behavior", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.Header.Set("Accept-Encoding", "gzip")
		ctx.Request.Header.Set("Cookie", "session=abc")
		ctx.Request.Header.Set("User-Agent", "other-client")

		safeHeaders, _ := extractPassthroughSafeHeaders(ctx, false)
		assert.NotContains(t, safeHeaders, "accept-encoding")
		assert.NotContains(t, safeHeaders, "cookie")
		assert.Equal(t, "other-client", safeHeaders["user-agent"])
	})
}

type mockProxyRuleProvider struct {
	rules []configstoreTables.TableProxyRule
}

func (m *mockProxyRuleProvider) GetProxyRules(ctx context.Context) ([]configstoreTables.TableProxyRule, error) {
	return m.rules, nil
}

func TestAntigravityPassthroughRouter_ProxyInterception(t *testing.T) {
	rules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-zed",
			Name:           "Route research agent to Zed",
			Enabled:        bifrost.Ptr(true),
			Priority:       1,
			CelExpression:  `system_prompt.contains("research agent")`,
			TargetProvider: bifrost.Ptr("zed"),
			TargetModel:    bifrost.Ptr("gpt-5-nano"),
		},
	}

	engine, err := proxy.NewEngine(&mockProxyRuleProvider{rules: rules}, nil)
	require.NoError(t, err)

	passthroughRouter := NewAntigravityPassthroughRouter(nil, &mockHandlerStore{}, nil, &testLogger{})
	passthroughRouter.SetProxyEngine(engine)

	t.Run("non-chat endpoint bypasses proxy rules", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		handled := passthroughRouter.handleAntigravityProxy(ctx, "/v1internal:loadCodeAssist", []byte(`{}`))
		assert.False(t, handled)
	})

	t.Run("streamGenerateContent without matching rule denies with 403", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		body := []byte(`{
			"model": "gemini-3.8-flash-low",
			"request": {
				"contents": [{"parts": [{"text": "hello"}]}],
				"systemInstruction": {"parts": [{"text": "You are a general assistant"}]}
			}
		}`)
		handled := passthroughRouter.handleAntigravityProxy(ctx, "/v1internal:streamGenerateContent", body)
		assert.True(t, handled)
		assert.Equal(t, fasthttp.StatusForbidden, ctx.Response.StatusCode())
		assert.Contains(t, string(ctx.Response.Body()), "no proxy rule matched")
	})

	t.Run("generateContent with zero enabled rules denies with 403", func(t *testing.T) {
		emptyEngine, err := proxy.NewEngine(&mockProxyRuleProvider{}, nil)
		require.NoError(t, err)
		emptyRouter := NewAntigravityPassthroughRouter(nil, &mockHandlerStore{}, nil, &testLogger{})
		emptyRouter.SetProxyEngine(emptyEngine)

		ctx := &fasthttp.RequestCtx{}
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		body := []byte(`{"model": "gemini-2.5-flash", "request": {"contents": [{"parts": [{"text": "hi"}]}]}}`)
		handled := emptyRouter.handleAntigravityProxy(ctx, "/v1internal:generateContent", body)
		assert.True(t, handled)
		assert.Equal(t, fasthttp.StatusForbidden, ctx.Response.StatusCode())
	})

	t.Run("conflicting envelope model and request.model returns 400", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		body := []byte(`{"model": "gemini-2.5-flash", "request": {"model": "gemini-2.5-pro", "contents": []}}`)
		handled := passthroughRouter.handleAntigravityProxy(ctx, "/v1internal:generateContent", body)
		assert.True(t, handled)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode())
		assert.Contains(t, string(ctx.Response.Body()), "conflicting model fields")
	})

	t.Run("request.model fallback extracted when top-level model omitted", func(t *testing.T) {
		model, err := extractAntigravityModel([]byte(`{"request": {"model": "gemini-2.5-flash"}}`))
		require.NoError(t, err)
		assert.Equal(t, "gemini-2.5-flash", model)
	})
}

func TestSSEReaderStreamWriter_NoBufferAliasingUnderBufio(t *testing.T) {
	reader := lib.NewSSEStreamReader()
	streamChan := make(chan *schemas.BifrostStreamChunk, 128)
	for i := 0; i < 120; i++ {
		delta := "chunk-payload-text-for-antigravity-stream-"
		streamChan <- &schemas.BifrostStreamChunk{
			BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
				Type:  schemas.ResponsesStreamResponseTypeOutputTextDelta,
				Delta: &delta,
			},
		}
	}
	close(streamChan)

	go func() {
		defer reader.Done()
		writer := bufio.NewWriter(&sseReaderStreamWriter{reader: reader})
		err := proxy.StreamBifrostResponsesToAntigravitySSE(writer, streamChan, "claude-haiku-5-5", nil)
		assert.NoError(t, err)
		_ = writer.Flush()
	}()

	var raw strings.Builder
	buf := make([]byte, 256)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			raw.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}

	frames := strings.Split(strings.TrimSpace(raw.String()), "\n\n")
	require.Len(t, frames, 120)
	for _, frame := range frames {
		require.True(t, strings.HasPrefix(frame, "data: "), "frame = %q", frame)
		payload := strings.TrimPrefix(frame, "data: ")
		var parsed map[string]any
		require.NoError(t, sonic.Unmarshal([]byte(payload), &parsed), "corrupted JSON frame: %s", payload)
		assert.Contains(t, parsed, "response")
	}
}

type antigravityProxyTestAccount struct {
	antigravityBaseURL      string
	antigravityInsecure     bool
	openaiBaseURL           string
	sendBackRawRequest      bool
	sendBackRawResponse     bool
	storeRawRequestResponse bool
}

func (a antigravityProxyTestAccount) GetConfiguredProviders() ([]schemas.ModelProvider, error) {
	providers := []schemas.ModelProvider{schemas.Antigravity}
	if a.openaiBaseURL != "" {
		providers = append(providers, schemas.OpenAI)
	}
	return providers, nil
}

func (a antigravityProxyTestAccount) GetKeysForProvider(_ context.Context, provider schemas.ModelProvider) ([]schemas.Key, error) {
	switch provider {
	case schemas.Antigravity:
		return []schemas.Key{{
			ID:     "ag-key-1",
			Name:   "ag-key-1",
			Models: schemas.WhiteList{"*"},
			Weight: 1,
			AntigravityKeyConfig: &schemas.AntigravityKeyConfig{
				ProjectID:   schemas.NewSecretVar("test-project"),
				AccessToken: schemas.NewSecretVar("test-access-token"),
			},
		}}, nil
	case schemas.OpenAI:
		return []schemas.Key{{
			ID:     "openai-key-1",
			Name:   "openai-key-1",
			Value:  *schemas.NewSecretVar("sk-test-openai"),
			Models: schemas.WhiteList{"*"},
			Weight: 1,
		}}, nil
	default:
		return nil, nil
	}
}

func (a antigravityProxyTestAccount) GetConfigForProvider(provider schemas.ModelProvider) (*schemas.ProviderConfig, error) {
	switch provider {
	case schemas.Antigravity:
		return &schemas.ProviderConfig{
			NetworkConfig:           schemas.NetworkConfig{BaseURL: a.antigravityBaseURL, InsecureSkipVerify: a.antigravityInsecure},
			SendBackRawRequest:      a.sendBackRawRequest,
			SendBackRawResponse:     a.sendBackRawResponse,
			StoreRawRequestResponse: a.storeRawRequestResponse,
		}, nil
	case schemas.OpenAI:
		return &schemas.ProviderConfig{
			NetworkConfig:       schemas.NetworkConfig{BaseURL: a.openaiBaseURL},
			SendBackRawRequest:  a.sendBackRawRequest,
			SendBackRawResponse: a.sendBackRawResponse,
		}, nil
	default:
		return &schemas.ProviderConfig{}, nil
	}
}

type proxySpyObservation struct {
	requestType      schemas.RequestType
	provider         schemas.ModelProvider
	model            string
	systemPrompt     string
	isProxyRequest   bool
	proxyRuleMatched bool
}

type proxySpyPlugin struct {
	mu          sync.Mutex
	preCalls    []proxySpyObservation
	postCalls   int
	postStream  int
	lastPostErr *schemas.BifrostError
}

func (*proxySpyPlugin) GetName() string { return "antigravity-proxy-spy" }
func (*proxySpyPlugin) Cleanup() error  { return nil }
func (*proxySpyPlugin) PreRequestHook(*schemas.BifrostContext, *schemas.BifrostRequest) error {
	return nil
}

func (p *proxySpyPlugin) PreLLMHook(ctx *schemas.BifrostContext, req *schemas.BifrostRequest) (*schemas.BifrostRequest, *schemas.LLMPluginShortCircuit, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	provider, model, _ := req.GetRequestFields()
	isProxy, _ := ctx.Value(schemas.BifrostContextKeyIsProxyRequest).(bool)
	ruleMatched, _ := ctx.Value(schemas.BifrostContextKeyProxyRuleMatched).(bool)
	var sysPrompt string
	if req.ResponsesRequest != nil {
		if req.ResponsesRequest.Params != nil && req.ResponsesRequest.Params.Instructions != nil {
			sysPrompt = *req.ResponsesRequest.Params.Instructions
		}
		for _, msg := range req.ResponsesRequest.Input {
			if msg.Role != nil && *msg.Role == schemas.ResponsesInputMessageRoleSystem && msg.Content != nil {
				if msg.Content.ContentStr != nil {
					sysPrompt += *msg.Content.ContentStr
				}
				for _, blk := range msg.Content.ContentBlocks {
					if blk.Text != nil {
						sysPrompt += *blk.Text
					}
				}
			}
		}
	}
	p.preCalls = append(p.preCalls, proxySpyObservation{
		requestType:      req.RequestType,
		provider:         provider,
		model:            model,
		systemPrompt:     sysPrompt,
		isProxyRequest:   isProxy,
		proxyRuleMatched: ruleMatched,
	})
	return req, nil, nil
}

func (p *proxySpyPlugin) PostLLMHook(ctx *schemas.BifrostContext, resp *schemas.BifrostResponse, err *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.postCalls++
	if resp != nil && resp.ResponsesStreamResponse != nil {
		p.postStream++
	}
	if err != nil {
		p.lastPostErr = err
	}
	return resp, err, nil
}

func (p *proxySpyPlugin) snapshot() ([]proxySpyObservation, int, int, *schemas.BifrostError) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]proxySpyObservation, len(p.preCalls))
	copy(out, p.preCalls)
	return out, p.postCalls, p.postStream, p.lastPostErr
}

func newTestTracingMiddleware(t *testing.T, obsPlugins ...schemas.ObservabilityPlugin) schemas.BifrostHTTPMiddleware {
	t.Helper()
	traceStore := tracing.NewTraceStore(5*time.Minute, nil)
	t.Cleanup(traceStore.Stop)
	tracer := tracing.NewTracer(traceStore, nil, nil)
	t.Cleanup(tracer.Stop)
	if len(obsPlugins) > 0 {
		tracer.SetObservabilityPlugins(obsPlugins, nil)
	}
	return func(next fasthttp.RequestHandler) fasthttp.RequestHandler {
		return func(ctx *fasthttp.RequestCtx) {
			reqID := fmt.Sprintf("req-%d", time.Now().UnixNano())
			traceID := tracer.CreateTrace("", reqID)
			ctx.SetUserValue(schemas.BifrostContextKeyTraceID, traceID)
			ctx.SetUserValue(schemas.BifrostContextKeyExportTraceID, traceID)
			ctx.Request.Header.Set("x-request-id", reqID)
			ctx.SetUserValue(schemas.BifrostContextKeyTraceCompleter, func(transportLogs []schemas.PluginLogEntry) {
				if len(transportLogs) > 0 {
					tracer.AttachPluginLogs(traceID, transportLogs)
				}
				if rootHandle := tracer.GetSpanHandleByID(traceID, nil); rootHandle != nil {
					tracer.EndSpan(rootHandle, schemas.SpanStatusOk, "")
				}
				tracer.CompleteAndFlushTrace(traceID)
			})
			next(ctx)
			if deferComplete, _ := ctx.UserValue(schemas.BifrostContextKeyDeferTraceCompletion).(bool); !deferComplete {
				if rootHandle := tracer.GetSpanHandleByID(traceID, nil); rootHandle != nil {
					tracer.EndSpan(rootHandle, schemas.SpanStatusOk, "")
				}
				tracer.CompleteAndFlushTrace(traceID)
			}
		}
	}
}

func newTestLoggingPlugin(t *testing.T) (*logging.LoggerPlugin, logstore.LogStore, <-chan *logstore.Log, <-chan *logstore.ProxyLog) {
	t.Helper()
	ctx := context.Background()
	ls, err := logstore.NewLogStore(ctx, &logstore.Config{
		Enabled: true,
		Type:    logstore.LogStoreTypeSQLite,
		Config:  &logstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "logs.db")},
	}, &testLogger{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ls.Close(ctx) })

	loggerPlugin, err := logging.Init(ctx, &logging.Config{
		Writer: &logstore.WriterConfig{
			MaxBatchSize:             1,
			BatchInterval:            "10ms",
			MaxBatchBytes:            1 << 20,
			WriteQueueCapacity:       64,
			DeferredUsageConcurrency: 1,
		},
	}, &testLogger{}, ls, nil, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = loggerPlugin.Cleanup() })

	loggedCh := make(chan *logstore.Log, 16)
	loggerPlugin.SetLogCallback(func(_ context.Context, entry *logstore.Log) {
		if entry != nil {
			loggedCh <- entry
		}
	})
	proxyLoggedCh := make(chan *logstore.ProxyLog, 16)
	loggerPlugin.SetProxyLogCallback(func(_ string, entry *logstore.ProxyLog) {
		if entry != nil {
			proxyLoggedCh <- entry
		}
	})
	return loggerPlugin, ls, loggedCh, proxyLoggedCh
}

func waitForProxyLoggedEntry(t *testing.T, ch <-chan *logstore.ProxyLog) *logstore.ProxyLog {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case entry := <-ch:
			if entry.Status == "processing" {
				continue
			}
			return entry
		case <-deadline:
			t.Fatal("timed out waiting for completed logger plugin proxy log entry")
			return nil
		}
	}
}

func TestAntigravityProxy_UnifiedStandardPipeline_NoPassthroughBypass(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "loadCodeAssist"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"cloudaicompanionProject":"projects/p-123"}`))
		case strings.Contains(r.URL.Path, "fetchAvailableModels"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"models":{"gemini-2.5-flash":{"displayName":"Gemini 2.5 Flash"}}}`))
		case strings.Contains(r.URL.Path, "retrieveUserQuotaSummary"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"groups":[]}`))
		case strings.Contains(r.URL.Path, "streamGenerateContent"):
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n",
				`{"response":{"candidates":[{"content":{"parts":[{"text":"Stream "}],"role":"model"}}]}}`,
				`{"response":{"candidates":[{"content":{"parts":[{"text":"OK"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2,"totalTokenCount":6}}}`,
			)
		case strings.Contains(r.URL.Path, "generateContent"):
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n",
				`{"response":{"candidates":[{"content":{"parts":[{"text":"Unary OK"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":5}}}`,
			)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	// Rule stays on antigravity with NO target model override and NO fallbacks.
	rules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-antigravity-same",
			Name:           "Stay on Antigravity",
			Enabled:        bifrost.Ptr(true),
			Priority:       1,
			CelExpression:  `model == "gemini-2.5-flash"`,
			TargetProvider: bifrost.Ptr("antigravity"),
		},
	}
	engine, err := proxy.NewEngine(&mockProxyRuleProvider{rules: rules}, nil)
	require.NoError(t, err)

	loggerPlugin, ls1, loggedCh, proxyLoggedCh := newTestLoggingPlugin(t)
	spyPlugin := &proxySpyPlugin{}

	traceStore := tracing.NewTraceStore(5*time.Minute, nil)
	defer traceStore.Stop()
	tracer := tracing.NewTracer(traceStore, nil, &testLogger{})
	defer tracer.Stop()
	tracer.SetObservabilityPlugins([]schemas.ObservabilityPlugin{loggerPlugin}, nil)

	client, err := bifrost.Init(context.Background(), schemas.BifrostConfig{
		Account:    antigravityProxyTestAccount{antigravityBaseURL: upstream.URL},
		LLMPlugins: []schemas.LLMPlugin{spyPlugin, loggerPlugin},
		Tracer:     tracer,
		Logger:     bifrost.NewDefaultLogger(schemas.LogLevelError),
	})
	require.NoError(t, err)
	defer client.Shutdown()

	r := router.New()
	agRouter := NewAntigravityPassthroughRouter(client, &mockHandlerStore{
		availableProviders: []schemas.ModelProvider{schemas.Antigravity},
	}, nil, &testLogger{})
	agRouter.SetProxyEngine(engine)

	traceMiddleware := func(next fasthttp.RequestHandler) fasthttp.RequestHandler {
		return func(ctx *fasthttp.RequestCtx) {
			reqID := fmt.Sprintf("req-%d", time.Now().UnixNano())
			traceID := tracer.CreateTrace("", reqID)
			ctx.SetUserValue(schemas.BifrostContextKeyTraceID, traceID)
			ctx.SetUserValue(schemas.BifrostContextKeyExportTraceID, traceID)
			ctx.Request.Header.Set("x-request-id", reqID)
			ctx.SetUserValue(schemas.BifrostContextKeyTraceCompleter, func(transportLogs []schemas.PluginLogEntry) {
				if len(transportLogs) > 0 {
					tracer.AttachPluginLogs(traceID, transportLogs)
				}
				if rootHandle := tracer.GetSpanHandleByID(traceID, nil); rootHandle != nil {
					tracer.EndSpan(rootHandle, schemas.SpanStatusOk, "")
				}
				tracer.CompleteAndFlushTrace(traceID)
			})
			next(ctx)
			if deferComplete, _ := ctx.UserValue(schemas.BifrostContextKeyDeferTraceCompletion).(bool); !deferComplete {
				if rootHandle := tracer.GetSpanHandleByID(traceID, nil); rootHandle != nil {
					tracer.EndSpan(rootHandle, schemas.SpanStatusOk, "")
				}
				tracer.CompleteAndFlushTrace(traceID)
			}
		}
	}
	agRouter.RegisterRoutes(r, traceMiddleware)

	inferencePayload := `{"model":"gemini-2.5-flash","request":{"contents":[{"role":"user","parts":[{"text":"hello"}]}],"systemInstruction":{"parts":[{"text":"You are helpful."}]}}}`

	t.Run("non-streaming inference uses ResponsesRequest and standard logging", func(t *testing.T) {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/antigravity/v1internal:generateContent")
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBodyString(inferencePayload)
		r.Handler(&ctx)

		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))
		assert.Contains(t, string(ctx.Response.Body()), "Unary OK")
		assert.Contains(t, string(ctx.Response.Body()), `"response"`)

		preCalls, postCalls, _, _ := spyPlugin.snapshot()
		require.Len(t, preCalls, 1)
		assert.Equal(t, schemas.ResponsesRequest, preCalls[0].requestType)
		assert.Equal(t, schemas.Antigravity, preCalls[0].provider)
		assert.True(t, preCalls[0].isProxyRequest)
		assert.True(t, preCalls[0].proxyRuleMatched)
		assert.Equal(t, 1, postCalls)

		entry := waitForProxyLoggedEntry(t, proxyLoggedCh)
		assert.False(t, entry.IsPassthrough, "matched /antigravity inference must not log as passthrough")
		assert.Equal(t, string(schemas.ResponsesRequest), entry.ObjectType)
		assert.Equal(t, string(schemas.Antigravity), entry.Provider)
		assert.Empty(t, loggedCh, "/antigravity traffic must not fire LLM SetLogCallback")
		llmRes, err := ls1.SearchLogs(context.Background(), logstore.SearchFilters{}, logstore.PaginationOptions{Limit: 10})
		require.NoError(t, err)
		assert.Empty(t, llmRes.Logs, "/antigravity traffic must write zero rows to logs table")
	})

	t.Run("streaming inference uses ResponsesStreamRequest and standard logging", func(t *testing.T) {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/antigravity/v1internal:streamGenerateContent?alt=sse")
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBodyString(inferencePayload)
		r.Handler(&ctx)

		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())
		bs := ctx.Response.BodyStream()
		require.NotNil(t, bs)
		rawBytes, err := io.ReadAll(bs)
		require.NoError(t, err)
		bodyStr := string(rawBytes)
		assert.Contains(t, bodyStr, "Stream ")
		assert.Contains(t, bodyStr, "OK")
		assert.Contains(t, bodyStr, `"response"`)

		preCalls, postCalls, _, _ := spyPlugin.snapshot()
		require.Len(t, preCalls, 2)
		assert.Equal(t, schemas.ResponsesStreamRequest, preCalls[1].requestType)
		assert.Equal(t, schemas.Antigravity, preCalls[1].provider)
		assert.True(t, preCalls[1].isProxyRequest)
		assert.True(t, preCalls[1].proxyRuleMatched)
		assert.Greater(t, postCalls, 1)

		entry := waitForProxyLoggedEntry(t, proxyLoggedCh)
		assert.False(t, entry.IsPassthrough, "matched /antigravity streaming inference must not log as passthrough")
		assert.Equal(t, string(schemas.ResponsesStreamRequest), entry.ObjectType)
		assert.Equal(t, string(schemas.Antigravity), entry.Provider)
		assert.Empty(t, loggedCh, "/antigravity streaming traffic must not fire LLM SetLogCallback")
	})

	t.Run("non-inference endpoints remain passthrough", func(t *testing.T) {
		preCountBefore, _, _, _ := spyPlugin.snapshot()
		for _, endpoint := range []string{
			"/antigravity/v1internal:loadCodeAssist",
			"/antigravity/v1internal:fetchAvailableModels",
			"/antigravity/v1internal:retrieveUserQuotaSummary",
		} {
			var ctx fasthttp.RequestCtx
			ctx.Request.Header.SetMethod(fasthttp.MethodPost)
			ctx.Request.SetRequestURI(endpoint)
			ctx.Request.Header.SetContentType("application/json")
			ctx.Request.Header.Set("Authorization", "Bearer caller-token")
			ctx.Request.SetBodyString(`{"metadata":{"ideType":"ANTIGRAVITY"}}`)
			r.Handler(&ctx)

			// Non-inference paths stay on passthrough (applyPassthroughCallerAuth requires HTTPS when forwarding caller auth)
			assert.Equal(t, fasthttp.StatusUnauthorized, ctx.Response.StatusCode(), endpoint)
		}
		preCountAfter, _, _, _ := spyPlugin.snapshot()
		require.Len(t, preCountAfter, len(preCountBefore)+3)
		for _, obs := range preCountAfter[len(preCountBefore):] {
			assert.Equal(t, schemas.PassthroughRequest, obs.requestType, "non-inference endpoint must stay on passthrough")
		}
	})

	t.Run("non-inference passthrough skips TransformBody", func(t *testing.T) {
		transformCalled := false
		rNoInferenceMut := router.New()
		customRouter := NewAntigravityPassthroughRouter(client, &mockHandlerStore{
			availableProviders: []schemas.ModelProvider{schemas.Antigravity},
		}, nil, &testLogger{})
		customRouter.passthroughCfg.TransformBody = func(b []byte) []byte {
			transformCalled = true
			return b
		}
		customRouter.RegisterRoutes(rNoInferenceMut)

		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/antigravity/v1internal:loadCodeAssist")
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.Header.Set("Authorization", "Bearer caller-token")
		ctx.Request.SetBodyString(`{"metadata":{"ideType":"ANTIGRAVITY"}}`)
		rNoInferenceMut.Handler(&ctx)

		assert.False(t, transformCalled, "TransformBody must be skipped on non-inference Antigravity endpoints")
	})
}

func TestAntigravityProxy_MidStreamErrorFormattedAsGeminiSSE(t *testing.T) {
	streamChan := make(chan *schemas.BifrostStreamChunk, 2)
	delta := "partial text"
	streamChan <- &schemas.BifrostStreamChunk{
		BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:  schemas.ResponsesStreamResponseTypeOutputTextDelta,
			Delta: &delta,
		},
	}
	streamChan <- &schemas.BifrostStreamChunk{
		BifrostError: &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusInternalServerError),
			Error: &schemas.ErrorField{
				Type:    schemas.Ptr("INTERNAL"),
				Message: "mid-stream upstream failure",
			},
		},
	}
	close(streamChan)

	reader := lib.NewSSEStreamReader()
	go func() {
		defer reader.Done()
		writer := bufio.NewWriter(&sseReaderStreamWriter{reader: reader})
		err := proxy.StreamBifrostResponsesWithFirstChunkToAntigravitySSE(writer, nil, streamChan, "gemini-2.5-flash", nil)
		assert.NoError(t, err)
		_ = writer.Flush()
	}()

	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	output := string(raw)
	assert.Contains(t, output, "partial text")
	assert.Contains(t, output, `"error"`)
	assert.Contains(t, output, "mid-stream upstream failure")
}

func TestAntigravityProxy_TwoStageCustomSystemInstructions(t *testing.T) {
	origProxyFull := proxy.HardcodedProxyFullSystemPrompt
	origProxyBlocks := make([]antigravity.CustomInstructionBlock, len(proxy.HardcodedProxyInstructionBlocks))
	copy(origProxyBlocks, proxy.HardcodedProxyInstructionBlocks)
	origProviderFull := antigravity.HardcodedFullSystemPrompt
	origProviderBlocks := make([]antigravity.CustomInstructionBlock, len(antigravity.HardcodedInstructionBlocks))
	copy(origProviderBlocks, antigravity.HardcodedInstructionBlocks)
	defer func() {
		proxy.HardcodedProxyFullSystemPrompt = origProxyFull
		proxy.HardcodedProxyInstructionBlocks = origProxyBlocks
		antigravity.HardcodedFullSystemPrompt = origProviderFull
		antigravity.HardcodedInstructionBlocks = origProviderBlocks
	}()

	var agMu sync.Mutex
	var lastAgBody string
	agUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
			if gz, gzErr := gzip.NewReader(bytes.NewReader(rawBody)); gzErr == nil {
				if unzipped, readErr := io.ReadAll(gz); readErr == nil {
					rawBody = unzipped
				}
				_ = gz.Close()
			}
		}
		agMu.Lock()
		lastAgBody = string(rawBody)
		agMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n",
			`{"response":{"candidates":[{"content":{"parts":[{"text":"Antigravity OK"}],"role":"model"},"finishReason":"STOP"}]}}`,
		)
	}))
	defer agUpstream.Close()

	var openaiMu sync.Mutex
	var lastOpenAIBody string
	openaiUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, _ := io.ReadAll(r.Body)
		openaiMu.Lock()
		lastOpenAIBody = string(rawBody)
		openaiMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"resp_1","object":"response","model":"gpt-4o-mini","status":"completed","output":[{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"OpenAI OK"}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}`))
	}))
	defer openaiUpstream.Close()

	rules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-redirect-openai",
			Name:           "Redirect OpenAI",
			Enabled:        bifrost.Ptr(true),
			Priority:       1,
			CelExpression:  `system_prompt.contains("ROUTE_TO_OPENAI")`,
			TargetProvider: bifrost.Ptr("openai"),
			TargetModel:    bifrost.Ptr("gpt-4o-mini"),
		},
		{
			ID:             "rule-cel-original",
			Name:           "Match original before Stage 1",
			Enabled:        bifrost.Ptr(true),
			Priority:       2,
			CelExpression:  `system_prompt.contains("ORIGINAL_CEL_MARKER")`,
			TargetProvider: bifrost.Ptr("openai"),
			TargetModel:    bifrost.Ptr("gpt-4o-mini"),
		},
		{
			ID:             "rule-stay-ag",
			Name:           "Stay on Antigravity",
			Enabled:        bifrost.Ptr(true),
			Priority:       3,
			CelExpression:  `model == "gemini-2.5-flash"`,
			TargetProvider: bifrost.Ptr("antigravity"),
		},
	}
	engine, err := proxy.NewEngine(&mockProxyRuleProvider{rules: rules}, nil)
	require.NoError(t, err)

	loggerPlugin, ls1, loggedCh, proxyLoggedCh := newTestLoggingPlugin(t)
	spyPlugin := &proxySpyPlugin{}

	traceStore := tracing.NewTraceStore(5*time.Minute, nil)
	defer traceStore.Stop()
	tracer := tracing.NewTracer(traceStore, nil, &testLogger{})
	defer tracer.Stop()
	tracer.SetObservabilityPlugins([]schemas.ObservabilityPlugin{loggerPlugin}, nil)

	client, err := bifrost.Init(context.Background(), schemas.BifrostConfig{
		Account: antigravityProxyTestAccount{
			antigravityBaseURL: agUpstream.URL,
			openaiBaseURL:      openaiUpstream.URL,
		},
		LLMPlugins: []schemas.LLMPlugin{spyPlugin, loggerPlugin},
		Tracer:     tracer,
		Logger:     bifrost.NewDefaultLogger(schemas.LogLevelError),
	})
	require.NoError(t, err)
	defer client.Shutdown()

	r := router.New()
	agRouter := NewAntigravityPassthroughRouter(client, &mockHandlerStore{
		availableProviders: []schemas.ModelProvider{schemas.Antigravity, schemas.OpenAI},
	}, nil, &testLogger{})
	agRouter.SetProxyEngine(engine)

	traceMiddleware := func(next fasthttp.RequestHandler) fasthttp.RequestHandler {
		return func(ctx *fasthttp.RequestCtx) {
			reqID := fmt.Sprintf("req-%d", time.Now().UnixNano())
			traceID := tracer.CreateTrace("", reqID)
			ctx.SetUserValue(schemas.BifrostContextKeyTraceID, traceID)
			ctx.SetUserValue(schemas.BifrostContextKeyExportTraceID, traceID)
			ctx.Request.Header.Set("x-request-id", reqID)
			next(ctx)
			if rootHandle := tracer.GetSpanHandleByID(traceID, nil); rootHandle != nil {
				tracer.EndSpan(rootHandle, schemas.SpanStatusOk, "")
			}
			tracer.CompleteAndFlushTrace(traceID)
		}
	}
	agRouter.RegisterRoutes(r, traceMiddleware)

	t.Run("Stage 1 proxy override observed by PreLLMHook, logged input, and non-Antigravity target", func(t *testing.T) {
		proxy.HardcodedProxyFullSystemPrompt = antigravity.FullSystemPromptOverride{Enabled: false}
		proxy.HardcodedProxyInstructionBlocks = []antigravity.CustomInstructionBlock{
			{Tag: "user_rules", Replacement: "STAGE1_PROXY_RULES", WrapWithTag: true, Enabled: true},
		}

		payload := `{"model":"gemini-2.5-flash","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"systemInstruction":{"parts":[{"text":"ROUTE_TO_OPENAI <user_rules>CLIENT_RULES</user_rules>"}]}}}`
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/antigravity/v1internal:generateContent")
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBodyString(payload)
		r.Handler(&ctx)

		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))
		preCalls, _, _, _ := spyPlugin.snapshot()
		lastPre := preCalls[len(preCalls)-1]
		assert.Contains(t, lastPre.systemPrompt, "STAGE1_PROXY_RULES")
		assert.NotContains(t, lastPre.systemPrompt, "CLIENT_RULES")

		entry := waitForProxyLoggedEntry(t, proxyLoggedCh)
		loggedInput, err := sonic.MarshalString(entry.ResponsesInputHistoryParsed)
		require.NoError(t, err)
		assert.Contains(t, loggedInput, "STAGE1_PROXY_RULES")
		assert.NotContains(t, loggedInput, "CLIENT_RULES")
		assert.Empty(t, loggedCh)
		llmRes, err := ls1.SearchLogs(context.Background(), logstore.SearchFilters{}, logstore.PaginationOptions{Limit: 10})
		require.NoError(t, err)
		assert.Empty(t, llmRes.Logs)

		openaiMu.Lock()
		sentToOpenAI := lastOpenAIBody
		openaiMu.Unlock()
		assert.Contains(t, sentToOpenAI, "STAGE1_PROXY_RULES")
	})

	t.Run("Stage 2 Antigravity provider override wins on overlapping tag while preserving distinct Stage 1 tag", func(t *testing.T) {
		proxy.HardcodedProxyFullSystemPrompt = antigravity.FullSystemPromptOverride{Enabled: false}
		proxy.HardcodedProxyInstructionBlocks = []antigravity.CustomInstructionBlock{
			{Tag: "user_rules", Replacement: "STAGE1_DISTINCT_USER_RULES", WrapWithTag: true, Enabled: true},
			{Tag: "guidelines", Replacement: "STAGE1_OVERLAPPING_GUIDELINES", WrapWithTag: true, Enabled: true},
		}
		antigravity.HardcodedFullSystemPrompt = antigravity.FullSystemPromptOverride{Enabled: false}
		antigravity.HardcodedInstructionBlocks = []antigravity.CustomInstructionBlock{
			{Tag: "guidelines", Replacement: "STAGE2_PROVIDER_GUIDELINES", WrapWithTag: true, Enabled: true},
		}

		payload := `{"model":"gemini-2.5-flash","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"systemInstruction":{"parts":[{"text":"<user_rules>OLD_U</user_rules><guidelines>OLD_G</guidelines>"}]}}}`
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/antigravity/v1internal:generateContent")
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBodyString(payload)
		r.Handler(&ctx)

		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))

		// PreLLMHook and log input observe Stage 1
		preCalls, _, _, _ := spyPlugin.snapshot()
		lastPre := preCalls[len(preCalls)-1]
		assert.Contains(t, lastPre.systemPrompt, "STAGE1_DISTINCT_USER_RULES")
		assert.Contains(t, lastPre.systemPrompt, "STAGE1_OVERLAPPING_GUIDELINES")

		entry := waitForProxyLoggedEntry(t, proxyLoggedCh)
		loggedInput, err := sonic.MarshalString(entry.ResponsesInputHistoryParsed)
		require.NoError(t, err)
		assert.Contains(t, loggedInput, "STAGE1_DISTINCT_USER_RULES")
		assert.Contains(t, loggedInput, "STAGE1_OVERLAPPING_GUIDELINES")
		assert.Empty(t, loggedCh)

		// Antigravity upstream receives Stage 2 guidelines + Stage 1 user_rules
		agMu.Lock()
		sentToAg := lastAgBody
		agMu.Unlock()
		assert.Contains(t, sentToAg, "STAGE2_PROVIDER_GUIDELINES")
		assert.NotContains(t, sentToAg, "STAGE1_OVERLAPPING_GUIDELINES")
		assert.Contains(t, sentToAg, "STAGE1_DISTINCT_USER_RULES")
	})

	t.Run("CEL evaluates unmodified payload before Stage 1 rewriting", func(t *testing.T) {
		proxy.HardcodedProxyFullSystemPrompt = antigravity.FullSystemPromptOverride{
			Enabled: true,
			Prompt:  "STAGE1_FULL_REPLACED",
		}

		payload := `{"model":"gemini-2.5-flash","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"systemInstruction":{"parts":[{"text":"ORIGINAL_CEL_MARKER"}]}}}`
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/antigravity/v1internal:generateContent")
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBodyString(payload)
		r.Handler(&ctx)

		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))
		preCalls, _, _, _ := spyPlugin.snapshot()
		lastPre := preCalls[len(preCalls)-1]
		assert.Equal(t, schemas.OpenAI, lastPre.provider)
		assert.Contains(t, lastPre.systemPrompt, "STAGE1_FULL_REPLACED")
		assert.NotContains(t, lastPre.systemPrompt, "ORIGINAL_CEL_MARKER")

		entry := waitForProxyLoggedEntry(t, proxyLoggedCh)
		loggedInput, err := sonic.MarshalString(entry.ResponsesInputHistoryParsed)
		require.NoError(t, err)
		assert.Contains(t, loggedInput, "STAGE1_FULL_REPLACED")
		assert.Empty(t, loggedCh)
	})

	t.Run("special operations checkpoint and web_search remain unaltered", func(t *testing.T) {
		proxy.HardcodedProxyFullSystemPrompt = antigravity.FullSystemPromptOverride{
			Enabled: true,
			Prompt:  "STAGE1_SHOULD_NOT_REPLACE",
		}
		antigravity.HardcodedFullSystemPrompt = antigravity.FullSystemPromptOverride{
			Enabled: true,
			Prompt:  "STAGE2_SHOULD_NOT_REPLACE",
		}

		for _, tc := range []struct {
			name    string
			reqType string
			sysText string
		}{
			{
				name:    "checkpoint",
				reqType: "checkpoint",
				sysText: "You are a conversation title generator. <guidelines>KEEP_TITLE</guidelines>",
			},
			{
				name:    "web_search",
				reqType: "web_search",
				sysText: "You are a search engine bot. <guidelines>KEEP_SEARCH</guidelines>",
			},
		} {
			payload := fmt.Sprintf(`{"model":"gemini-2.5-flash","requestType":%q,"request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"systemInstruction":{"parts":[{"text":%q}]}}}`, tc.reqType, tc.sysText)
			var ctx fasthttp.RequestCtx
			ctx.Request.Header.SetMethod(fasthttp.MethodPost)
			ctx.Request.SetRequestURI("/antigravity/v1internal:generateContent")
			ctx.Request.Header.SetContentType("application/json")
			ctx.Request.SetBodyString(payload)
			r.Handler(&ctx)

			require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), tc.name+": "+string(ctx.Response.Body()))
			entry := waitForProxyLoggedEntry(t, proxyLoggedCh)
			assert.Empty(t, loggedCh)
			var sysTexts []string
			for _, msg := range entry.ResponsesInputHistoryParsed {
				if msg.Role != nil && *msg.Role == schemas.ResponsesInputMessageRoleSystem && msg.Content != nil {
					if msg.Content.ContentStr != nil {
						sysTexts = append(sysTexts, *msg.Content.ContentStr)
					}
					for _, blk := range msg.Content.ContentBlocks {
						if blk.Text != nil {
							sysTexts = append(sysTexts, *blk.Text)
						}
					}
				}
			}
			loggedSys := strings.Join(sysTexts, "\n")
			assert.Contains(t, loggedSys, tc.sysText)
			assert.NotContains(t, loggedSys, "STAGE1_SHOULD_NOT_REPLACE")

			agMu.Lock()
			sentToAg := lastAgBody
			agMu.Unlock()
			assert.Contains(t, sentToAg, tc.sysText)
			assert.NotContains(t, sentToAg, "STAGE2_SHOULD_NOT_REPLACE")
		}
	})
}

func TestAntigravityProxy_StreamingRawCaptureEndToEnd(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n",
				`{"response":{"candidates":[{"content":{"parts":[{"text":"Raw "}],"role":"model"}}]}}`,
				`{"response":{"candidates":[{"content":{"parts":[{"text":"Capture"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":3,"totalTokenCount":8}}}`,
			)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer upstream.Close()

	rules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-raw-stream",
			Name:           "Antigravity raw stream",
			Enabled:        bifrost.Ptr(true),
			Priority:       1,
			CelExpression:  `model == "gemini-2.5-flash"`,
			TargetProvider: bifrost.Ptr("antigravity"),
		},
	}
	engine, err := proxy.NewEngine(&mockProxyRuleProvider{rules: rules}, nil)
	require.NoError(t, err)

	loggerPlugin, ls1, loggedCh, proxyLoggedCh := newTestLoggingPlugin(t)
	traceStore := tracing.NewTraceStore(5*time.Minute, nil)
	defer traceStore.Stop()
	tracer := tracing.NewTracer(traceStore, nil, &testLogger{})
	defer tracer.Stop()
	tracer.SetObservabilityPlugins([]schemas.ObservabilityPlugin{loggerPlugin}, nil)

	client, err := bifrost.Init(context.Background(), schemas.BifrostConfig{
		Account: antigravityProxyTestAccount{
			antigravityBaseURL:      upstream.URL,
			storeRawRequestResponse: true,
		},
		LLMPlugins: []schemas.LLMPlugin{loggerPlugin},
		Tracer:     tracer,
		Logger:     bifrost.NewDefaultLogger(schemas.LogLevelError),
	})
	require.NoError(t, err)
	defer client.Shutdown()

	r := router.New()
	agRouter := NewAntigravityPassthroughRouter(client, &mockHandlerStore{
		availableProviders: []schemas.ModelProvider{schemas.Antigravity},
	}, nil, &testLogger{})
	agRouter.SetProxyEngine(engine)
	traceMiddleware := func(next fasthttp.RequestHandler) fasthttp.RequestHandler {
		return func(ctx *fasthttp.RequestCtx) {
			reqID := fmt.Sprintf("req-%d", time.Now().UnixNano())
			traceID := tracer.CreateTrace("", reqID)
			ctx.SetUserValue(schemas.BifrostContextKeyTraceID, traceID)
			ctx.SetUserValue(schemas.BifrostContextKeyExportTraceID, traceID)
			ctx.Request.Header.Set("x-request-id", reqID)
			ctx.SetUserValue(schemas.BifrostContextKeyTraceCompleter, func(transportLogs []schemas.PluginLogEntry) {
				if len(transportLogs) > 0 {
					tracer.AttachPluginLogs(traceID, transportLogs)
				}
				if rootHandle := tracer.GetSpanHandleByID(traceID, nil); rootHandle != nil {
					tracer.EndSpan(rootHandle, schemas.SpanStatusOk, "")
				}
				tracer.CompleteAndFlushTrace(traceID)
			})
			next(ctx)
			if deferComplete, _ := ctx.UserValue(schemas.BifrostContextKeyDeferTraceCompletion).(bool); !deferComplete {
				if rootHandle := tracer.GetSpanHandleByID(traceID, nil); rootHandle != nil {
					tracer.EndSpan(rootHandle, schemas.SpanStatusOk, "")
				}
				tracer.CompleteAndFlushTrace(traceID)
			}
		}
	}
	agRouter.RegisterRoutes(r, traceMiddleware)

	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx.Request.SetRequestURI("/antigravity/v1internal:streamGenerateContent?alt=sse")
	ctx.Request.Header.SetContentType("application/json")
	ctx.Request.SetBodyString(`{"model":"gemini-2.5-flash","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`)
	r.Handler(&ctx)

	require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())
	bs := ctx.Response.BodyStream()
	require.NotNil(t, bs)
	rawSSE, err := io.ReadAll(bs)
	require.NoError(t, err)
	assert.Contains(t, string(rawSSE), "Raw ")
	assert.Contains(t, string(rawSSE), "Capture")
	assert.Contains(t, string(rawSSE), `"response"`)

	entry := waitForProxyLoggedEntry(t, proxyLoggedCh)
	assert.False(t, entry.IsPassthrough)
	assert.Equal(t, string(schemas.ResponsesStreamRequest), entry.ObjectType)
	assert.NotEmpty(t, entry.RawRequest, "completed stream log entry must capture non-empty RawRequest")
	assert.NotEmpty(t, entry.RawResponse, "completed stream log entry must capture non-empty RawResponse")
	assert.Contains(t, entry.RawResponse, "Raw ")
	assert.Contains(t, entry.RawResponse, "Capture")
	assert.Empty(t, loggedCh)
	llmRes, err := ls1.SearchLogs(context.Background(), logstore.SearchFilters{}, logstore.PaginationOptions{Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, llmRes.Logs, "/antigravity streaming raw capture must write zero rows to logs table")
}

type mockAntigravityLogStore struct {
	logstore.LogStore
	mu   sync.Mutex
	logs []*logstore.ProxyLog
}

func (m *mockAntigravityLogStore) BatchCreateProxyLogsIfNotExists(_ context.Context, entries []*logstore.ProxyLog) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
		m.logs = append(m.logs, entry)
	}
	return ids, nil
}

func (m *mockAntigravityLogStore) snapshot() []*logstore.ProxyLog {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*logstore.ProxyLog, len(m.logs))
	copy(out, m.logs)
	return out
}

type mockAntigravityBlockProvider struct {
	rules []configstoreTables.TableProxyBlockRule
}

func (m *mockAntigravityBlockProvider) GetProxyBlockRules(context.Context) ([]configstoreTables.TableProxyBlockRule, error) {
	return append([]configstoreTables.TableProxyBlockRule(nil), m.rules...), nil
}

func TestAntigravityCatchAllAndFullLogging(t *testing.T) {
	var upstreamHits atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		switch r.URL.Path {
		case "/v1internal:fetchAdminControls":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"controls":"enabled"}`))
		case "/v1internal:writeTrajectoryAcls":
			raw, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(raw)
		case "/v1internal:listExperiments":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"experiments":[]}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}
	}))
	defer upstream.Close()

	client, err := bifrost.Init(context.Background(), schemas.BifrostConfig{
		Account: antigravityProxyTestAccount{
			antigravityBaseURL:  upstream.URL,
			antigravityInsecure: true,
		},
		Logger: bifrost.NewDefaultLogger(schemas.LogLevelError),
	})
	require.NoError(t, err)
	defer client.Shutdown()

	logStore := &mockAntigravityLogStore{}
	writer := proxy.NewProxyLogWriter(logStore, nil, nil, nil)
	defer writer.Close(context.Background())

	store := &mockHandlerStore{availableProviders: []schemas.ModelProvider{schemas.Antigravity}}
	agRouter := NewAntigravityPassthroughRouter(client, store, nil, &testLogger{})
	agRouter.SetProxyLogWriter(writer)

	r := router.New()
	agRouter.RegisterRoutes(r)

	t.Run("Unknown /antigravity catch-all JSON endpoint is model-free and logged", func(t *testing.T) {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/antigravity/v1internal:fetchAdminControls")
		ctx.Request.Header.Set("Authorization", "Bearer caller-token")
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBodyString(`{"project":"demo"}`)
		r.Handler(&ctx)
		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))
		assert.Contains(t, string(ctx.Response.Body()), `"controls":"enabled"`)
	})

	t.Run("Non-JSON binary payload passes through verbatim and is logged safely", func(t *testing.T) {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/antigravity/v1internal:writeTrajectoryAcls")
		ctx.Request.Header.Set("Authorization", "Bearer caller-token")
		ctx.Request.Header.SetContentType("application/octet-stream")
		ctx.Request.SetBody([]byte{0x00, 0x01, 0xfe, 0xff})
		r.Handler(&ctx)
		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))
		assert.Equal(t, []byte{0x00, 0x01, 0xfe, 0xff}, ctx.Response.Body())
	})

	t.Run("Empty GET catch-all endpoint succeeds and is logged", func(t *testing.T) {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodGet)
		ctx.Request.SetRequestURI("/antigravity/v1internal:listExperiments")
		ctx.Request.Header.Set("Authorization", "Bearer caller-token")
		r.Handler(&ctx)
		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))
	})

	t.Run("/antigravity/chat rejects non-inference subpaths with 400 and logs rejection", func(t *testing.T) {
		beforeHits := upstreamHits.Load()
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/antigravity/chat/v1internal:loadCodeAssist")
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBodyString(`{"metadata":{}}`)
		r.Handler(&ctx)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode())
		assert.Equal(t, beforeHits, upstreamHits.Load())
	})

	t.Run("Unmatched /antigravity inference returns 403 and logs error entry", func(t *testing.T) {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/antigravity/v1internal:generateContent")
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBodyString(`{"model":"gemini-2.5-flash","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`)
		r.Handler(&ctx)
		assert.Equal(t, fasthttp.StatusForbidden, ctx.Response.StatusCode())
	})

	writer.Flush(context.Background())
	logs := logStore.snapshot()
	require.Len(t, logs, 5)
	assert.Equal(t, "/v1internal:fetchAdminControls", logs[0].EndpointPath)
	assert.Equal(t, proxy.DispositionPassthrough, logs[0].Disposition)
	assert.Equal(t, "/v1internal:writeTrajectoryAcls", logs[1].EndpointPath)
	assert.Contains(t, *logs[1].RequestBody, "<binary content omitted")
	assert.Equal(t, "/v1internal:listExperiments", logs[2].EndpointPath)
	assert.Equal(t, proxy.EntryChannelChat, logs[3].EntryChannel)
	assert.Equal(t, proxy.DispositionError, logs[3].Disposition)
	assert.Equal(t, 400, logs[3].StatusCode)
	assert.Equal(t, proxy.EntryChannelInference, logs[4].EntryChannel)
	assert.Equal(t, 403, logs[4].StatusCode)

	t.Run("Non-Antigravity passthrough router writes zero proxy_logs", func(t *testing.T) {
		openAIRouter := NewOpenAIPassthroughRouter(client, &mockHandlerStore{
			availableProviders: []schemas.ModelProvider{schemas.OpenAI},
		}, nil, &testLogger{})
		openAIRouter.SetProxyLogWriter(writer)
		or := router.New()
		openAIRouter.RegisterRoutes(or)

		var oCtx fasthttp.RequestCtx
		oCtx.Request.Header.SetMethod(fasthttp.MethodGet)
		oCtx.Request.SetRequestURI("/openai_passthrough/v1/models")
		or.Handler(&oCtx)

		writer.Flush(context.Background())
		assert.Len(t, logStore.snapshot(), 5)
	})

	t.Run("Bare POST /antigravity/chat infers generateContent and logs chat routed entry", func(t *testing.T) {
		var ruleProvider mockProxyRuleProvider
		enabled := true
		ruleProvider.rules = []configstoreTables.TableProxyRule{
			{
				ID:             "chat-rule-1",
				Name:           "Allow Chat Route",
				Enabled:        &enabled,
				Priority:       1,
				CelExpression:  "true",
				TargetProvider: schemas.Ptr("antigravity"),
				TargetModel:    schemas.Ptr("gemini-2.5-flash"),
			},
		}
		chatEngine, err := proxy.NewEngine(&ruleProvider, nil)
		require.NoError(t, err)
		agRouter.SetProxyEngine(chatEngine)
		defer agRouter.SetProxyEngine(nil)

		chatUpstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"Chat Bare OK"}]},"finishReason":"STOP"}]}}`))
		}))
		defer chatUpstream.Close()

		chatClient, err := bifrost.Init(context.Background(), schemas.BifrostConfig{
			Account: antigravityProxyTestAccount{antigravityBaseURL: chatUpstream.URL, antigravityInsecure: true},
			Logger:  bifrost.NewDefaultLogger(schemas.LogLevelError),
		})
		require.NoError(t, err)
		defer chatClient.Shutdown()

		chatRouter := NewAntigravityPassthroughRouter(chatClient, store, nil, &testLogger{})
		chatRouter.SetProxyEngine(chatEngine)
		chatRouter.SetProxyLogWriter(writer)
		cr := router.New()
		chatRouter.RegisterRoutes(cr)

		var cCtx fasthttp.RequestCtx
		cCtx.Request.Header.SetMethod(fasthttp.MethodPost)
		cCtx.Request.SetRequestURI("/antigravity/chat")
		cCtx.Request.Header.SetContentType("application/json")
		cCtx.Request.SetBodyString(`{"model":"gemini-2.5-flash","request":{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}}`)
		cr.Handler(&cCtx)

		require.Equal(t, fasthttp.StatusOK, cCtx.Response.StatusCode(), string(cCtx.Response.Body()))
		assert.Contains(t, string(cCtx.Response.Body()), "Chat Bare OK")
		writer.Flush(context.Background())
		all := logStore.snapshot()
		require.Len(t, all, 6)
		assert.Equal(t, proxy.EntryChannelChat, all[5].EntryChannel)
		assert.Equal(t, proxy.DispositionRouted, all[5].Disposition)
		assert.Equal(t, "/v1internal:generateContent", all[5].EndpointPath)
	})
}

func TestAntigravityBlockRuleEnforcement(t *testing.T) {
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	client, err := bifrost.Init(context.Background(), schemas.BifrostConfig{
		Account: antigravityProxyTestAccount{antigravityBaseURL: upstream.URL},
		Logger:  bifrost.NewDefaultLogger(schemas.LogLevelError),
	})
	require.NoError(t, err)
	defer client.Shutdown()

	enabled := true
	blockProvider := &mockAntigravityBlockProvider{
		rules: []configstoreTables.TableProxyBlockRule{
			{
				ID:           "br-telemetry",
				Name:         "Drop UserInfo",
				Enabled:      &enabled,
				Priority:     1,
				EndpointPath: "/v1internal:fetchUserInfo",
				Action:       configstoreTables.ProxyBlockActionSilent204,
			},
			{
				ID:           "br-gen",
				Name:         "Block Generate",
				Enabled:      &enabled,
				Priority:     2,
				EndpointPath: "/v1internal:generateContent",
				HTTPMethod:   "POST",
				Action:       configstoreTables.ProxyBlockAction403,
			},
		},
	}
	blockEngine, err := proxy.NewBlockEngine(blockProvider, nil)
	require.NoError(t, err)

	logStore := &mockAntigravityLogStore{}
	writer := proxy.NewProxyLogWriter(logStore, nil, nil, nil)
	defer writer.Close(context.Background())

	agRouter := NewAntigravityPassthroughRouter(client, &mockHandlerStore{
		availableProviders: []schemas.ModelProvider{schemas.Antigravity},
	}, nil, &testLogger{})
	agRouter.SetBlockEngine(blockEngine)
	agRouter.SetProxyLogWriter(writer)

	r := router.New()
	agRouter.RegisterRoutes(r)

	var ctx1 fasthttp.RequestCtx
	ctx1.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx1.Request.SetRequestURI("/antigravity/v1internal:fetchUserInfo")
	ctx1.Request.SetBodyString(`{}`)
	r.Handler(&ctx1)
	assert.Equal(t, fasthttp.StatusNoContent, ctx1.Response.StatusCode())

	var ctx2 fasthttp.RequestCtx
	ctx2.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx2.Request.SetRequestURI("/antigravity/v1internal:generateContent")
	ctx2.Request.SetBodyString(`{"model":"gemini-2.5-flash","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`)
	r.Handler(&ctx2)
	assert.Equal(t, fasthttp.StatusForbidden, ctx2.Response.StatusCode())

	assert.Zero(t, upstreamHits.Load(), "blocked requests must never contact upstream")

	writer.Flush(context.Background())
	logs := logStore.snapshot()
	require.Len(t, logs, 2)
	assert.Equal(t, proxy.DispositionBlocked, logs[0].Disposition)
	assert.Equal(t, proxy.LogStatusBlocked, logs[0].Status)
	assert.Equal(t, 204, logs[0].StatusCode)
	assert.Equal(t, proxy.DispositionBlocked, logs[1].Disposition)
	assert.Equal(t, 403, logs[1].StatusCode)
	require.NotNil(t, logs[1].BlockRuleName)
	assert.Equal(t, "Block Generate", *logs[1].BlockRuleName)
}

func BenchmarkHandlePassthrough_AntigravityNonProxyFastPath(b *testing.B) {
	openAIRouter := NewOpenAIPassthroughRouter(nil, &mockHandlerStore{
		availableProviders: []schemas.ModelProvider{schemas.OpenAI},
	}, nil, nil)
	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod(fasthttp.MethodGet)
	ctx.Request.SetRequestURI("/wrong_prefix/v1/models")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx.Response.Reset()
		openAIRouter.handlePassthrough(&ctx)
	}
}

type antigravityMultiKeyAccount struct {
	baseURL string
	keys    []schemas.Key
}

func (a antigravityMultiKeyAccount) GetConfiguredProviders() ([]schemas.ModelProvider, error) {
	return []schemas.ModelProvider{schemas.Antigravity}, nil
}

func (a antigravityMultiKeyAccount) GetKeysForProvider(_ context.Context, provider schemas.ModelProvider) ([]schemas.Key, error) {
	if provider == schemas.Antigravity {
		return a.keys, nil
	}
	return nil, nil
}

func (a antigravityMultiKeyAccount) GetConfigForProvider(provider schemas.ModelProvider) (*schemas.ProviderConfig, error) {
	if provider == schemas.Antigravity {
		return &schemas.ProviderConfig{
			NetworkConfig: schemas.NetworkConfig{
				BaseURL:            a.baseURL,
				InsecureSkipVerify: true,
				MaxRetries:         0,
			},
		}, nil
	}
	return &schemas.ProviderConfig{}, nil
}

func TestAntigravityProxy_PriorityOrderAndFallbackExecution(t *testing.T) {
	var mu sync.Mutex
	var seenTokens []string
	exhaustedTokens := map[string]bool{"Bearer token-1": true}
	streamMode := false

	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		mu.Lock()
		seenTokens = append(seenTokens, auth)
		exhausted := exhaustedTokens[auth]
		isStream := streamMode
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if exhausted {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"message":"You have exhausted your capacity on this model. Your quota will reset after 4h59m.","status":"RESOURCE_EXHAUSTED"}}`))
			return
		}
		if isStream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"stream-ok\"}]},\"finishReason\":\"STOP\"}]}}\n\n"))
			return
		}
		_, _ = w.Write([]byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}}`))
	}))
	defer upstream.Close()

	cbPlugin, err := circuitbreaker.New(circuitbreaker.Config{
		DefaultCooldown: schemas.Duration(5 * time.Hour),
	}, nil)
	require.NoError(t, err)

	keys := []schemas.Key{
		{
			ID: "ag-key-1", Name: "ag-key-1", Models: schemas.WhiteList{"*"}, Weight: 1,
			AntigravityKeyConfig: &schemas.AntigravityKeyConfig{
				ProjectID:   schemas.NewSecretVar("proj-1"),
				AccessToken: schemas.NewSecretVar("token-1"),
			},
		},
		{
			ID: "ag-key-2", Name: "ag-key-2", Models: schemas.WhiteList{"*"}, Weight: 1,
			AntigravityKeyConfig: &schemas.AntigravityKeyConfig{
				ProjectID:   schemas.NewSecretVar("proj-2"),
				AccessToken: schemas.NewSecretVar("token-2"),
			},
		},
		{
			ID: "ag-key-3", Name: "ag-key-3", Models: schemas.WhiteList{"*"}, Weight: 1,
			AntigravityKeyConfig: &schemas.AntigravityKeyConfig{
				ProjectID:   schemas.NewSecretVar("proj-3"),
				AccessToken: schemas.NewSecretVar("token-3"),
			},
		},
	}

	client, err := bifrost.Init(context.Background(), schemas.BifrostConfig{
		Account:       antigravityMultiKeyAccount{baseURL: upstream.URL, keys: keys},
		LLMPlugins:    []schemas.LLMPlugin{cbPlugin},
		KeyPoolFilter: cbPlugin.KeyPoolFilter(),
		Logger:        bifrost.NewDefaultLogger(schemas.LogLevelError),
	})
	require.NoError(t, err)
	defer client.Shutdown()

	p1, p2 := 1, 2
	rules := []configstoreTables.TableProxyRule{
		{
			ID:            "rule-ag-priority",
			Name:          "Antigravity Priority Order",
			Enabled:       bifrost.Ptr(true),
			Priority:      1,
			Strategy:      "priority",
			CelExpression: `true`,
			Targets: []configstoreTables.TableProxyTarget{
				{ID: "t1", Provider: bifrost.Ptr("antigravity"), KeyID: bifrost.Ptr("ag-key-1"), Priority: &p1, Weight: 1},
				{ID: "t2", Provider: bifrost.Ptr("antigravity"), KeyID: bifrost.Ptr("ag-key-2"), Priority: &p2, Weight: 1},
			},
			ParsedFallbacks: []configstoreTables.RoutingFallback{
				{Fallback: schemas.Fallback{Provider: schemas.Antigravity}}, // Auto key
			},
		},
	}
	engine, err := proxy.NewEngine(&mockProxyRuleProvider{rules: rules}, nil)
	require.NoError(t, err)

	agRouter := NewAntigravityPassthroughRouter(client, &mockHandlerStore{
		availableProviders: []schemas.ModelProvider{schemas.Antigravity},
	}, nil, &testLogger{})
	agRouter.SetProxyEngine(engine)

	r := router.New()
	agRouter.RegisterRoutes(r)

	sendProxyReq := func(uri string) *fasthttp.RequestCtx {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI(uri)
		ctx.Request.Header.SetContentType("application/json")
		ctx.Request.SetBodyString(`{"model":"gemini-2.5-flash","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`)
		r.Handler(ctx)
		return ctx
	}

	t.Run("priority 1 429 fails over to priority 2 and trips circuit breaker", func(t *testing.T) {
		mu.Lock()
		seenTokens = nil
		mu.Unlock()

		ctx := sendProxyReq("/antigravity/v1internal:generateContent")
		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))
		mu.Lock()
		assert.Equal(t, []string{"Bearer token-1", "Bearer token-2"}, seenTokens)
		mu.Unlock()
		assert.True(t, cbPlugin.GetStore().IsTripped("ag-key-1", schemas.Antigravity, "gemini-2.5-flash", time.Now()))
	})

	t.Run("subsequent request skips tripped priority 1 upstream and uses priority 2 directly", func(t *testing.T) {
		mu.Lock()
		seenTokens = nil
		mu.Unlock()

		ctx := sendProxyReq("/antigravity/v1internal:generateContent")
		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))
		mu.Lock()
		assert.Equal(t, []string{"Bearer token-2"}, seenTokens)
		mu.Unlock()
	})

	t.Run("when priority 1 and priority 2 are both exhausted, explicit antigravity auto fallback uses healthy key 3", func(t *testing.T) {
		mu.Lock()
		seenTokens = nil
		exhaustedTokens["Bearer token-2"] = true
		mu.Unlock()

		ctx := sendProxyReq("/antigravity/v1internal:generateContent")
		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode(), string(ctx.Response.Body()))
		mu.Lock()
		// token-1 was skipped via circuit breaker; token-2 returned 429 and tripped; auto fallback used token-3.
		assert.Contains(t, seenTokens, "Bearer token-2")
		assert.Contains(t, seenTokens, "Bearer token-3")
		assert.NotContains(t, seenTokens, "Bearer token-1")
		mu.Unlock()
	})

	t.Run("streaming request with tripped priority 1 and 2 falls back to healthy key 3 via auto fallback", func(t *testing.T) {
		mu.Lock()
		seenTokens = nil
		streamMode = true
		mu.Unlock()

		ctx := sendProxyReq("/antigravity/v1internal:streamGenerateContent?alt=sse")
		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())
		bs := ctx.Response.BodyStream()
		require.NotNil(t, bs)
		rawSSE, err := io.ReadAll(bs)
		require.NoError(t, err)
		assert.Contains(t, string(rawSSE), "stream-ok")
		mu.Lock()
		assert.Equal(t, []string{"Bearer token-3"}, seenTokens)
		mu.Unlock()
	})
}
