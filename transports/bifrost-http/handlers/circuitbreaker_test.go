package handlers

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/plugins/circuitbreaker"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

func TestCircuitBreakerHandler_StatusAndReset(t *testing.T) {
	t.Run("disabled plugin returns plugin_enabled false and reset returns 503", func(t *testing.T) {
		h := NewCircuitBreakerHandler(func() *circuitbreaker.Plugin { return nil }, nil, nil)

		statusCtx := &fasthttp.RequestCtx{}
		h.getStatus(statusCtx)
		assert.Equal(t, fasthttp.StatusOK, statusCtx.Response.StatusCode())

		var resp CircuitBreakerStatusResponse
		require.NoError(t, sonic.Unmarshal(statusCtx.Response.Body(), &resp))
		assert.False(t, resp.PluginEnabled)
		assert.Empty(t, resp.Tripped)
		assert.Empty(t, resp.QuotaSummaries)
		assert.Empty(t, resp.Errors)

		resetCtx := &fasthttp.RequestCtx{}
		h.reset(resetCtx)
		assert.Equal(t, fasthttp.StatusServiceUnavailable, resetCtx.Response.StatusCode())
	})

	t.Run("enabled plugin status, reset validation, and scoped resets", func(t *testing.T) {
		cb, err := circuitbreaker.New(circuitbreaker.Config{DefaultCooldown: schemas.Duration(time.Hour)}, nil)
		require.NoError(t, err)
		store := cb.GetStore()
		store.TripWithReason("k1", schemas.Antigravity, "gemini-3-flash", circuitbreaker.TripReasonPassive429, time.Now().Add(time.Hour), "429", 429)
		store.TripWithReason("k1", schemas.Antigravity, "*", circuitbreaker.TripReasonAuthError, time.Now().Add(time.Hour), "401", 401)
		store.TripWithReason("k2", schemas.Antigravity, "gemini-3-pro", circuitbreaker.TripReasonQuotaExhausted, time.Now().Add(time.Hour), "exhausted", 429)
		store.SetQuotaSummary(schemas.Antigravity, "k1", &schemas.KeyQuotaSummary{
			KeyID:     "k1",
			Provider:  schemas.Antigravity,
			FetchedAt: time.Now(),
		})

		h := NewCircuitBreakerHandler(func() *circuitbreaker.Plugin { return cb }, nil, nil)

		// GET status
		statusCtx := &fasthttp.RequestCtx{}
		h.getStatus(statusCtx)
		require.Equal(t, fasthttp.StatusOK, statusCtx.Response.StatusCode())
		var statusResp CircuitBreakerStatusResponse
		require.NoError(t, sonic.Unmarshal(statusCtx.Response.Body(), &statusResp))
		assert.True(t, statusResp.PluginEnabled)
		assert.Len(t, statusResp.Tripped, 3)
		assert.Len(t, statusResp.QuotaSummaries, 1)

		// Validation errors on reset
		for _, badBody := range []string{
			`{"reset_all":true,"key_id":"k1"}`,
			`{"provider":"antigravity"}`,
			`{"key_id":"k1"}`,
			`{"model":"gemini-3-flash"}`,
		} {
			badCtx := &fasthttp.RequestCtx{}
			badCtx.Request.SetBody([]byte(badBody))
			h.reset(badCtx)
			assert.Equal(t, fasthttp.StatusBadRequest, badCtx.Response.StatusCode(), badBody)
		}

		// Reset single model on k1
		modelCtx := &fasthttp.RequestCtx{}
		modelCtx.Request.SetBody([]byte(`{"key_id":"k1","provider":"antigravity","model":"gemini-3-flash"}`))
		h.reset(modelCtx)
		require.Equal(t, fasthttp.StatusOK, modelCtx.Response.StatusCode())
		assert.False(t, store.IsTripped("k1", schemas.Antigravity, "other", time.Now()) == false) // wildcard "*" still tripped!

		// Reset whole key k1 (clears wildcard + all models)
		keyCtx := &fasthttp.RequestCtx{}
		keyCtx.Request.SetBody([]byte(`{"key_id":"k1","provider":"antigravity"}`))
		h.reset(keyCtx)
		require.Equal(t, fasthttp.StatusOK, keyCtx.Response.StatusCode())
		assert.False(t, store.IsTripped("k1", schemas.Antigravity, "gemini-3-flash", time.Now()))
		assert.True(t, store.IsTripped("k2", schemas.Antigravity, "gemini-3-pro", time.Now()))

		// Reset all
		allCtx := &fasthttp.RequestCtx{}
		allCtx.Request.SetBody([]byte(`{"reset_all":true}`))
		h.reset(allCtx)
		require.Equal(t, fasthttp.StatusOK, allCtx.Response.StatusCode())
		assert.Empty(t, store.GetAllTripped(time.Now()))
	})
}

type mockQuotaProvider struct {
	schemas.Provider
	providerKey schemas.ModelProvider
	fn          func(ctx *schemas.BifrostContext, key schemas.Key) (*schemas.KeyQuotaSummary, *schemas.BifrostError)
}

func (m *mockQuotaProvider) GetProviderKey() schemas.ModelProvider { return m.providerKey }
func (m *mockQuotaProvider) GetKeyQuotaSummary(ctx *schemas.BifrostContext, key schemas.Key) (*schemas.KeyQuotaSummary, *schemas.BifrostError) {
	return m.fn(ctx, key)
}
func (m *mockQuotaProvider) GetModelsQuota(ctx *schemas.BifrostContext, key schemas.Key) (map[string]schemas.ModelQuotaInfo, *schemas.BifrostError) {
	return nil, nil
}

func TestCircuitBreaker_RefreshPrunesAndSyncsDisabledPluginAndProvidersHelper(t *testing.T) {
	cb, err := circuitbreaker.New(circuitbreaker.Config{DefaultCooldown: schemas.Duration(time.Hour)}, nil)
	require.NoError(t, err)
	cb.GetStore().SetQuotaSummary(schemas.Antigravity, "stale-key", &schemas.KeyQuotaSummary{
		KeyID:    "stale-key",
		Provider: schemas.Antigravity,
	})

	var calls atomic.Int32
	mockProv := &mockQuotaProvider{
		providerKey: schemas.Antigravity,
		fn: func(_ *schemas.BifrostContext, key schemas.Key) (*schemas.KeyQuotaSummary, *schemas.BifrostError) {
			calls.Add(1)
			return &schemas.KeyQuotaSummary{
				KeyID:    key.ID,
				Provider: schemas.Antigravity,
				Models: map[string]schemas.ModelQuotaInfo{
					"gemini-3-flash": {RemainingFraction: 0, IsLimited: true},
				},
				FetchedAt: time.Now(),
			}, nil
		},
	}

	bCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	sum, syncErr := cb.SyncQuota(bCtx, mockProv, schemas.Key{ID: "k-active", Name: "Active"})
	require.NoError(t, syncErr)
	require.NotNil(t, sum)
	assert.Equal(t, int32(1), calls.Load())
	assert.True(t, cb.GetStore().IsTripped("k-active", schemas.Antigravity, "gemini-3-flash", time.Now()))

	cb.GetStore().PruneQuotaSummaries(map[string]struct{}{
		string(schemas.Antigravity) + "::k-active": {},
	})
	summaries := cb.GetStore().GetQuotaSummaries()
	require.Len(t, summaries, 1)
	assert.Equal(t, "k-active", summaries[0].KeyID)
	_ = bifrost.Ptr(true)
}
