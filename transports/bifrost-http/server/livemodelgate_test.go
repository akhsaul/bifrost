package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	"github.com/maximhq/bifrost/framework/modelcatalog"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
	"gorm.io/gorm"
)

type recordingKeyUpdateConfigStore struct {
	configstore.ConfigStore
	mu          sync.Mutex
	updatedKeys []schemas.Key
	storedKey   *schemas.Key
}

func (s *recordingKeyUpdateConfigStore) UpdateProviderKey(_ context.Context, _ schemas.ModelProvider, _ string, key schemas.Key, _ ...*gorm.DB) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := key
	s.updatedKeys = append(s.updatedKeys, cp)
	s.storedKey = &cp
	return nil
}

func (s *recordingKeyUpdateConfigStore) GetProviderKey(_ context.Context, _ schemas.ModelProvider, _ string) (*schemas.Key, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.storedKey == nil {
		return nil, configstore.ErrNotFound
	}
	cp := *s.storedKey
	return &cp, nil
}

func (s *recordingKeyUpdateConfigStore) UpdateStatus(_ context.Context, _ schemas.ModelProvider, _ string, _ string, _ string) error {
	return nil
}

func BenchmarkLiveModelGateMiddleware_Settled(b *testing.B) {
	gate := newLiveModelSyncGate(context.Background(), nil, nil, nil, nil)
	server := &BifrostHTTPServer{liveModelGate: gate}
	mw := server.liveModelGateMiddleware()(func(_ *fasthttp.RequestCtx) {})
	var fctx fasthttp.RequestCtx

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		mw(&fctx)
	}
}

func TestLiveModelGate_SettledFastPathZeroAllocs(t *testing.T) {
	gate := newLiveModelSyncGate(context.Background(), nil, nil, nil, nil)
	server := &BifrostHTTPServer{liveModelGate: gate}
	mw := server.liveModelGateMiddleware()(func(_ *fasthttp.RequestCtx) {})
	var fctx fasthttp.RequestCtx

	allocs := testing.AllocsPerRun(100, func() {
		mw(&fctx)
	})
	assert.Zero(t, allocs, "settled gate fast path must allocate nothing")
}

func TestLiveModelGate_HoldsInferenceUntilBootFetchCompletes(t *testing.T) {
	prevLogger := logger
	logger = noopTestLogger{}
	defer func() { logger = prevLogger }()

	bootStarted := make(chan struct{})
	releaseBoot := make(chan struct{})
	var fetchCalls atomic.Int32
	var catalogReady atomic.Bool

	targets := []liveModelTargetKey{{Provider: "p1", KeyID: "k1"}}
	gate := newLiveModelSyncGate(
		context.Background(),
		targets,
		func(_ context.Context, _ schemas.ModelProvider, _ string, _, _ bool) liveKeyFetchResult {
			if fetchCalls.Add(1) == 1 {
				close(bootStarted)
				<-releaseBoot
			}
			catalogReady.Store(true)
			return liveKeyFetchResult{FilteredOK: true, UnfilteredOK: true}
		},
		nil,
		nil,
	)
	gate.StartBoot()
	defer gate.Stop()

	<-bootStarted

	server := &BifrostHTTPServer{liveModelGate: gate}
	var handled atomic.Int32
	var sawReady atomic.Int32
	handler := server.liveModelGateMiddleware()(func(_ *fasthttp.RequestCtx) {
		handled.Add(1)
		if catalogReady.Load() {
			sawReady.Add(1)
		}
	})

	const callers = 4
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			var fctx fasthttp.RequestCtx
			handler(&fctx)
		}()
	}

	// Give callers a moment to block on the in-flight boot pass.
	time.Sleep(30 * time.Millisecond)
	assert.Zero(t, handled.Load(), "inference requests must wait while boot fetch is in flight")

	close(releaseBoot)
	wg.Wait()

	assert.Equal(t, int32(callers), handled.Load())
	assert.Equal(t, int32(callers), sawReady.Load())
	assert.Equal(t, int32(1), fetchCalls.Load(), "concurrent callers must coalesce onto the single boot fetch")
	assert.True(t, gate.isSettled())
}

func TestLiveModelGate_RetriesFailedBootFetchOnInferenceRequest(t *testing.T) {
	prevLogger := logger
	logger = noopTestLogger{}
	defer func() { logger = prevLogger }()

	var attempts atomic.Int32
	var catalogReady atomic.Bool
	bootDone := make(chan struct{})

	targets := []liveModelTargetKey{{Provider: "inferx", KeyID: "k1"}}
	gate := newLiveModelSyncGate(
		context.Background(),
		targets,
		func(_ context.Context, _ schemas.ModelProvider, _ string, _, _ bool) liveKeyFetchResult {
			n := attempts.Add(1)
			if n == 1 {
				close(bootDone)
				return liveKeyFetchResult{Retryable: true, ErrMsg: "dns error"}
			}
			catalogReady.Store(true)
			return liveKeyFetchResult{FilteredOK: true, UnfilteredOK: true}
		},
		nil,
		nil,
	)
	gate.StartBoot()
	defer gate.Stop()

	<-bootDone
	// Wait briefly for runPass defer to clear inFlight before EnsureReady runs catch-up.
	require.Eventually(t, func() bool {
		gate.mu.Lock()
		defer gate.mu.Unlock()
		return !gate.inFlight
	}, time.Second, 5*time.Millisecond)
	assert.False(t, gate.isSettled(), "transient boot failure must keep gate open for catch-up")

	server := &BifrostHTTPServer{liveModelGate: gate}
	var sawReady bool
	handler := server.liveModelGateMiddleware()(func(_ *fasthttp.RequestCtx) {
		sawReady = catalogReady.Load()
	})

	var fctx fasthttp.RequestCtx
	handler(&fctx)

	assert.True(t, sawReady, "chat request must trigger and wait for catch-up fetch of boot-failed target")
	assert.Equal(t, int32(2), attempts.Load())
	assert.True(t, gate.isSettled())
}

func TestLiveModelGate_CapsTransientRetriesAtThree(t *testing.T) {
	prevLogger := logger
	logger = noopTestLogger{}
	defer func() { logger = prevLogger }()

	var attempts atomic.Int32
	targets := []liveModelTargetKey{{Provider: "dead-provider", KeyID: "k1"}}
	gate := newLiveModelSyncGate(
		context.Background(),
		targets,
		func(_ context.Context, _ schemas.ModelProvider, _ string, _, _ bool) liveKeyFetchResult {
			attempts.Add(1)
			return liveKeyFetchResult{Retryable: true, ErrMsg: "connection refused"}
		},
		nil,
		nil,
	)

	// Attempt 1 (request 1) -> attempt 2 (request 2) -> attempt 3 (request 3) -> settled.
	for i := 0; i < 5; i++ {
		gate.EnsureReady(context.Background())
	}

	assert.Equal(t, int32(maxBootDiscoveryAttempts), attempts.Load(), "transient failures must stop retrying after 3 attempts")
	assert.True(t, gate.isSettled())
}

func TestLiveModelGate_DisablesRevokedKeyAfterThreeAttemptsWithoutDeleting(t *testing.T) {
	prevLogger := logger
	logger = noopTestLogger{}
	lib.SetLogger(bifrost.NewNoOpLogger())
	defer func() {
		logger = prevLogger
		lib.SetLogger(nil)
	}()

	var upstreamCalls atomic.Int32
	var unfilteredCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		if r.URL.Query().Get("unfiltered") == "true" {
			unfilteredCalls.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"Refresh family has been revoked","type":"invalid_grant"}}`))
	}))
	defer upstream.Close()

	const provider schemas.ModelProvider = "revoked-provider"
	store := &recordingKeyUpdateConfigStore{}
	cfg := &lib.Config{
		ConfigStore:  store,
		ModelCatalog: modelcatalog.NewTestCatalog(nil),
		Providers: map[schemas.ModelProvider]configstore.ProviderConfig{
			provider: {
				Keys: []schemas.Key{{
					ID:     "key-revoked",
					Name:   "revoked-acc",
					Value:  *schemas.NewSecretVar("sk-revoked"),
					Models: schemas.WhiteList{"*"},
					Weight: 1,
				}},
				NetworkConfig: &schemas.NetworkConfig{
					BaseURL:                        upstream.URL,
					AllowPrivateNetwork:            true,
					DefaultRequestTimeoutInSeconds: 5,
					MaxRetries:                     4, // Must be bypassed by BifrostContextKeySkipRetries
				},
				CustomProviderConfig: &schemas.CustomProviderConfig{
					BaseProviderType: schemas.OpenAI,
				},
			},
		},
	}
	cfg.ModelCatalog.ReplaceKeyConfig(map[schemas.ModelProvider][]schemas.Key{
		provider: cfg.Providers[provider].Keys,
	})

	client, err := bifrost.Init(context.Background(), schemas.BifrostConfig{
		Account: lib.NewBaseAccount(cfg),
		Logger:  bifrost.NewDefaultLogger(schemas.LogLevelError),
	})
	require.NoError(t, err)
	defer client.Shutdown()
	cfg.SetBifrostClient(client)

	server := &BifrostHTTPServer{Config: cfg, Client: client}
	targets := server.collectBootLiveModelTargets()
	require.Len(t, targets, 1)

	gate := newLiveModelSyncGate(
		context.Background(),
		targets,
		server.fetchAndStoreLiveForKey,
		server.disableRevokedKey,
		server.isLiveModelTargetActive,
	)
	gate.revokedDelay = time.Millisecond
	server.liveModelGate = gate

	gate.StartBoot()
	defer gate.Stop()

	require.Eventually(t, gate.isSettled, 5*time.Second, 10*time.Millisecond)

	// 1. Exactly 3 upstream calls total (no 10x core retry spam, and zero unfiltered calls).
	assert.Equal(t, int32(3), upstreamCalls.Load(), "must attempt exactly 3 times before disabling")
	assert.Zero(t, unfilteredCalls.Load(), "unfiltered must never be called when filtered fails due to revoked key")

	// 2. Key is NOT deleted, is disabled in-place, and keeps original error message as tooltip.
	keys, err := cfg.GetProviderKeysRaw(provider)
	require.NoError(t, err)
	require.Len(t, keys, 1, "revoked key must not be deleted")
	require.NotNil(t, keys[0].Enabled)
	assert.False(t, *keys[0].Enabled, "revoked key must be disabled")
	assert.Equal(t, schemas.KeyStatusListModelsFailed, keys[0].Status)
	assert.Contains(t, keys[0].Description, "Refresh family has been revoked")

	// 3. ConfigStore received the disabled key update for Web UI / persistence sync.
	store.mu.Lock()
	require.NotEmpty(t, store.updatedKeys)
	lastStored := store.updatedKeys[len(store.updatedKeys)-1]
	store.mu.Unlock()
	require.NotNil(t, lastStored.Enabled)
	assert.False(t, *lastStored.Enabled)
	assert.Contains(t, lastStored.Description, "Refresh family has been revoked")

	// 4. ModelCatalog excludes the disabled key.
	assert.Empty(t, cfg.ModelCatalog.GetProvidersForModel("any-model"))
}

func TestLiveModelGate_PeriodicRefreshDoesNotDisableRevokedKey(t *testing.T) {
	prevLogger := logger
	logger = noopTestLogger{}
	defer func() { logger = prevLogger }()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"Refresh family has been revoked"}}`))
	}))
	defer upstream.Close()

	const provider schemas.ModelProvider = "periodic-provider"
	cfg := &lib.Config{
		ModelCatalog: modelcatalog.NewTestCatalog(nil),
		Providers: map[schemas.ModelProvider]configstore.ProviderConfig{
			provider: {
				Keys: []schemas.Key{{
					ID:     "key-1",
					Name:   "acc-1",
					Value:  *schemas.NewSecretVar("sk-1"),
					Models: schemas.WhiteList{"*"},
					Weight: 1,
				}},
				NetworkConfig: &schemas.NetworkConfig{
					BaseURL:                        upstream.URL,
					AllowPrivateNetwork:            true,
					DefaultRequestTimeoutInSeconds: 5,
				},
				CustomProviderConfig: &schemas.CustomProviderConfig{
					BaseProviderType: schemas.OpenAI,
				},
			},
		},
	}

	client, err := bifrost.Init(context.Background(), schemas.BifrostConfig{
		Account: lib.NewBaseAccount(cfg),
		Logger:  bifrost.NewDefaultLogger(schemas.LogLevelError),
	})
	require.NoError(t, err)
	defer client.Shutdown()
	cfg.SetBifrostClient(client)

	server := &BifrostHTTPServer{Config: cfg, Client: client}

	// Simulate 4 periodic refresh cycles (outside initial boot gate): key stays enabled.
	for i := 0; i < 4; i++ {
		server.RefreshAllLiveModels(context.Background())
	}

	keys, err := cfg.GetProviderKeysRaw(provider)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.True(t, keyEnabled(keys[0]), "periodic refresh must not auto-disable keys")
}
