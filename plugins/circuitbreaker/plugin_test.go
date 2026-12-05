package circuitbreaker

import (
	"context"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCircuitBreaker_BasicTripAndFilter(t *testing.T) {
	config := Config{
		DefaultCooldown: schemas.Duration(5 * time.Hour),
	}
	plugin, err := New(config, nil)
	require.NoError(t, err)

	key1 := schemas.Key{ID: "key-1", Name: "Key 1"}
	key2 := schemas.Key{ID: "key-2", Name: "Key 2"}
	keys := []schemas.Key{key1, key2}

	filter := plugin.KeyPoolFilter()

	// Initial check: both keys eligible
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	filtered, err := filter(ctx, schemas.OpenAI, "gpt-4o", keys)
	require.NoError(t, err)
	assert.Len(t, filtered, 2)

	// Simulate Rate Limit Error on key-1
	ctx.SetValue(schemas.BifrostContextKeySelectedKeyID, "key-1")
	status429 := 429
	bifrostErr := &schemas.BifrostError{
		StatusCode: &status429,
		Error: &schemas.ErrorField{
			Message: "Rate limit reached for gpt-4o: quota exceeded",
		},
	}
	bifrostErr.PopulateExtraFields(schemas.ChatCompletionRequest, schemas.OpenAI, "gpt-4o", "gpt-4o")

	_, outErr, err := plugin.PostLLMHook(ctx, nil, bifrostErr)
	require.NoError(t, err)
	assert.Equal(t, bifrostErr, outErr)

	// Check filter again for gpt-4o: key-1 should be excluded, key-2 remains
	filtered, err = filter(ctx, schemas.OpenAI, "gpt-4o", keys)
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	assert.Equal(t, "key-2", filtered[0].ID)

	// Check filter for a different model e.g. "o1-preview": key-1 should STILL be eligible! (Granularity per Key+Model)
	filteredDiffModel, err := filter(ctx, schemas.OpenAI, "o1-preview", keys)
	require.NoError(t, err)
	assert.Len(t, filteredDiffModel, 2)

	// Check that disabled keys are filtered out even if not tripped
	disabledKey := schemas.Key{ID: "key-3", Name: "Key 3", Enabled: schemas.Ptr(false)}
	keysWithDisabled := append(keys, disabledKey)
	filteredWithDisabled, err := filter(ctx, schemas.OpenAI, "o1-preview", keysWithDisabled)
	require.NoError(t, err)
	assert.Len(t, filteredWithDisabled, 2)
}

func TestCircuitBreaker_DynamicCooldownParsing(t *testing.T) {
	config := Config{
		DefaultCooldown: schemas.Duration(5 * time.Hour),
	}
	plugin, err := New(config, nil)
	require.NoError(t, err)

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	ctx.SetValue(schemas.BifrostContextKeySelectedKeyID, "key-sub")

	status429 := 429
	bifrostErr := &schemas.BifrostError{
		StatusCode: &status429,
		Error: &schemas.ErrorField{
			Message: "Usage limit reached. Try again in 200ms",
		},
	}
	bifrostErr.PopulateExtraFields(schemas.ChatCompletionRequest, schemas.Anthropic, "claude-3-5-sonnet-20241022", "claude-3-5-sonnet-20241022")

	_, _, err = plugin.PostLLMHook(ctx, nil, bifrostErr)
	require.NoError(t, err)

	keys := []schemas.Key{{ID: "key-sub"}}
	filter := plugin.KeyPoolFilter()

	// Immediately: filtered
	filtered, err := filter(ctx, schemas.Anthropic, "claude-3-5-sonnet-20241022", keys)
	require.NoError(t, err)
	assert.Empty(t, filtered)

	// Wait for cooldown to expire
	time.Sleep(250 * time.Millisecond)

	filtered, err = filter(ctx, schemas.Anthropic, "claude-3-5-sonnet-20241022", keys)
	require.NoError(t, err)
	assert.Len(t, filtered, 1)
}

func TestCircuitBreaker_StaticKeyModelConfig(t *testing.T) {
	config := Config{
		DefaultCooldown: schemas.Duration(5 * time.Hour),
		KeyConfigs: []KeyModelConfig{
			{
				KeyID:    "key-weekly",
				Cooldown: schemas.Duration(7 * 24 * time.Hour),
			},
			{
				KeyID:    "key-fast-reset",
				Cooldown: schemas.Duration(100 * time.Millisecond),
			},
		},
	}
	plugin, err := New(config, nil)
	require.NoError(t, err)

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	ctx.SetValue(schemas.BifrostContextKeySelectedKeyID, "key-fast-reset")

	status429 := 429
	bifrostErr := &schemas.BifrostError{
		StatusCode: &status429,
		Error: &schemas.ErrorField{
			Message: "Rate limit exceeded",
		},
	}
	bifrostErr.PopulateExtraFields(schemas.ChatCompletionRequest, schemas.OpenAI, "gpt-4o", "gpt-4o")

	_, _, err = plugin.PostLLMHook(ctx, nil, bifrostErr)
	require.NoError(t, err)

	keys := []schemas.Key{{ID: "key-fast-reset"}}
	filter := plugin.KeyPoolFilter()

	filtered, err := filter(ctx, schemas.OpenAI, "gpt-4o", keys)
	require.NoError(t, err)
	assert.Empty(t, filtered)

	// After 120ms it should reset
	time.Sleep(120 * time.Millisecond)
	filtered, err = filter(ctx, schemas.OpenAI, "gpt-4o", keys)
	require.NoError(t, err)
	assert.Len(t, filtered, 1)
}

func TestCircuitBreaker_ISOAndRawSecondsParsing(t *testing.T) {
	now := time.Now()

	// 1. Test ISO timestamp format
	future := now.Add(2 * time.Hour).UTC().Format(time.RFC3339)
	errISO := &schemas.BifrostError{
		Error: &schemas.ErrorField{
			Message: "Usage quota exceeded. Resets at " + future,
		},
	}
	dISO, okISO := ParseCooldownDuration(errISO, now)
	assert.True(t, okISO)
	assert.InDelta(t, (2 * time.Hour).Seconds(), dISO.Seconds(), 2)

	// 2. Test raw seconds
	errSec := &schemas.BifrostError{
		Error: &schemas.ErrorField{
			Message: "Too many requests. Please retry after 3600 seconds",
		},
	}
	dSec, okSec := ParseCooldownDuration(errSec, now)
	assert.True(t, okSec)
	assert.Equal(t, 3600*time.Second, dSec)
}

func TestCircuitBreaker_CustomPatternAndManualReset(t *testing.T) {
	config := Config{
		DefaultCooldown: schemas.Duration(5 * time.Hour),
		ErrorPatterns:   []string{`custom_subscription_exhausted`},
	}
	plugin, err := New(config, nil)
	require.NoError(t, err)

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	ctx.SetValue(schemas.BifrostContextKeySelectedKeyID, "key-custom")

	// Simulate custom error message with 200 OK or 400
	status400 := 400
	bifrostErr := &schemas.BifrostError{
		StatusCode: &status400,
		Error: &schemas.ErrorField{
			Message: "Request failed with error: custom_subscription_exhausted",
		},
	}
	bifrostErr.PopulateExtraFields(schemas.ChatCompletionRequest, schemas.OpenAI, "gpt-4o", "gpt-4o")

	_, _, err = plugin.PostLLMHook(ctx, nil, bifrostErr)
	require.NoError(t, err)

	keys := []schemas.Key{{ID: "key-custom"}}
	filter := plugin.KeyPoolFilter()

	filtered, err := filter(ctx, schemas.OpenAI, "gpt-4o", keys)
	require.NoError(t, err)
	assert.Empty(t, filtered)

	// Manual Reset
	plugin.GetStore().Reset("key-custom", schemas.OpenAI, "gpt-4o")
	filtered, err = filter(ctx, schemas.OpenAI, "gpt-4o", keys)
	require.NoError(t, err)
	assert.Len(t, filtered, 1)
}

type mockQuotaProvider struct {
	schemas.Provider
	keySummary  *schemas.KeyQuotaSummary
	summaryErr  *schemas.BifrostError
	modelsQuota map[string]schemas.ModelQuotaInfo
}

func (m *mockQuotaProvider) GetProviderKey() schemas.ModelProvider {
	return schemas.Antigravity
}

func (m *mockQuotaProvider) GetKeyQuotaSummary(_ *schemas.BifrostContext, key schemas.Key) (*schemas.KeyQuotaSummary, *schemas.BifrostError) {
	return m.keySummary, m.summaryErr
}

func (m *mockQuotaProvider) GetModelsQuota(_ *schemas.BifrostContext, key schemas.Key) (map[string]schemas.ModelQuotaInfo, *schemas.BifrostError) {
	return m.modelsQuota, nil
}

func TestCircuitBreaker_SyncQuota(t *testing.T) {
	config := Config{
		DefaultCooldown: schemas.Duration(5 * time.Hour),
	}
	plugin, err := New(config, nil)
	require.NoError(t, err)

	key := schemas.Key{ID: "key-antigravity"}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)

	mockProv := &mockQuotaProvider{
		keySummary: &schemas.KeyQuotaSummary{
			KeyID:    "key-antigravity",
			Provider: schemas.Antigravity,
			Groups: []schemas.QuotaGroup{
				{
					DisplayName: "Gemini Models",
					Buckets: []schemas.QuotaBucket{
						{
							BucketID:          "gemini-5h",
							DisplayName:       "Five Hour Limit Remaining",
							RemainingFraction: 0.0,
							ResetTime:         time.Now().Add(3 * time.Hour),
						},
					},
				},
			},
		},
		modelsQuota: map[string]schemas.ModelQuotaInfo{
			"gemini-3.5-flash-low": {
				Model:             "gemini-3.5-flash-low",
				RemainingFraction: 0.0, // Limited!
				ResetTime:         time.Now().Add(3 * time.Hour),
				IsLimited:         true,
			},
			"claude-opus-4-6-thinking": {
				Model:             "claude-opus-4-6-thinking",
				RemainingFraction: 1.0, // Available
				IsLimited:         false,
			},
		},
	}

	// 1. Sync per-key summary
	summary, err := plugin.SyncKeyQuota(ctx, mockProv, key)
	require.NoError(t, err)
	assert.Equal(t, "key-antigravity", summary.KeyID)
	assert.Len(t, summary.Groups, 1)

	// 2. Sync per-model quota (should trip gemini-3.5-flash-low and keep claude-opus-4-6-thinking eligible)
	modelsQuota, err := plugin.SyncModelQuota(ctx, mockProv, key)
	require.NoError(t, err)
	assert.Len(t, modelsQuota, 2)

	filter := plugin.KeyPoolFilter()
	keys := []schemas.Key{key}

	// gemini-3.5-flash-low should be excluded
	filteredGemini, err := filter(ctx, schemas.Antigravity, "gemini-3.5-flash-low", keys)
	require.NoError(t, err)
	assert.Empty(t, filteredGemini)

	// claude-opus-4-6-thinking should be available
	filteredClaude, err := filter(ctx, schemas.Antigravity, "claude-opus-4-6-thinking", keys)
	require.NoError(t, err)
	assert.Len(t, filteredClaude, 1)
}

func TestCircuitBreaker_AttemptTrailDualCauseAndAuthError(t *testing.T) {
	config := Config{
		DefaultCooldown: schemas.Duration(30 * time.Minute),
	}
	plugin, err := New(config, nil)
	require.NoError(t, err)

	// 1. Intermediate AttemptTrail 429 trips key-a even when final response succeeds on key-b.
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	code429 := 429
	code401 := 401
	reason429 := "rate_limit"
	reason401 := "authentication_error"
	ctx.SetValue(schemas.BifrostContextKeyAttemptTrail, []schemas.KeyAttemptRecord{
		{KeyID: "key-a", FailureClass: schemas.FailureClassRateLimit, StatusCode: &code429, RetryAfter: 5000, FailReason: &reason429},
		{KeyID: "key-c", FailureClass: schemas.FailureClassCredential, StatusCode: &code401, FailReason: &reason401},
		{KeyID: "key-b"},
	})
	resp := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			ExtraFields: schemas.BifrostResponseExtraFields{
				RequestType:            schemas.ChatCompletionRequest,
				Provider:               schemas.Antigravity,
				OriginalModelRequested: "gemini-3-flash",
				ResolvedModelUsed:      "gemini-3-flash",
			},
		},
	}
	_, _, err = plugin.PostLLMHook(ctx, resp, nil)
	require.NoError(t, err)

	filter := plugin.KeyPoolFilter()
	filtered, err := filter(ctx, schemas.Antigravity, "gemini-3-flash", []schemas.Key{
		{ID: "key-a"}, {ID: "key-b"}, {ID: "key-c"},
	})
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	assert.Equal(t, "key-b", filtered[0].ID)

	// key-c auth_error is wildcard "*", so other models on key-c are also blocked.
	filteredOtherModel, err := filter(ctx, schemas.Antigravity, "claude-opus-4", []schemas.Key{{ID: "key-c"}})
	require.NoError(t, err)
	assert.Empty(t, filteredOtherModel)

	// ResetKey clears key-c credential trip.
	plugin.GetStore().ResetKey("key-c", schemas.Antigravity)
	filteredOtherModel, err = filter(ctx, schemas.Antigravity, "claude-opus-4", []schemas.Key{{ID: "key-c"}})
	require.NoError(t, err)
	assert.Len(t, filteredOtherModel, 1)

	// 2. Policy/region/model 403s must NOT trip auth_error.
	code403 := 403
	regionErr403 := &schemas.BifrostError{
		StatusCode: &code403,
		Error: &schemas.ErrorField{
			Type:    schemas.Ptr("PERMISSION_DENIED"),
			Message: "Your location is not supported for this model",
		},
	}
	regionErr403.PopulateExtraFields(schemas.ChatCompletionRequest, schemas.Antigravity, "gemini-3-flash", "gemini-3-flash")
	regionErr403.ExtraFields.RoutingInfo.KeyID = "key-b"
	_, _, err = plugin.PostLLMHook(schemas.NewBifrostContext(context.Background(), schemas.NoDeadline), nil, regionErr403)
	require.NoError(t, err)
	assert.False(t, plugin.GetStore().IsTripped("key-b", schemas.Antigravity, "*", time.Now()))

	modelErr403 := &schemas.BifrostError{
		StatusCode: &code403,
		Error: &schemas.ErrorField{
			Type:    schemas.Ptr("PERMISSION_DENIED"),
			Message: "Caller lacks access to models/gemini-3-flash",
		},
	}
	modelErr403.PopulateExtraFields(schemas.ChatCompletionRequest, schemas.Antigravity, "gemini-3-flash", "gemini-3-flash")
	modelErr403.ExtraFields.RoutingInfo.KeyID = "key-b"
	_, _, err = plugin.PostLLMHook(schemas.NewBifrostContext(context.Background(), schemas.NoDeadline), nil, modelErr403)
	require.NoError(t, err)
	assert.False(t, plugin.GetStore().IsTripped("key-b", schemas.Antigravity, "*", time.Now()))

	// 3. Dual-cause isolation: passive_429 remains active even when SyncQuota sees quota recovered,
	//    and active merge uses max(ResetTime) and precedence passive_429 > quota_exhausted.
	now := time.Now()
	passiveReset := now.Add(20 * time.Minute)
	quotaReset := now.Add(2 * time.Hour)
	plugin.GetStore().TripWithReason("key-dual", schemas.Antigravity, "gemini-3-flash", TripReasonPassive429, passiveReset, "429 burst", 429)
	plugin.GetStore().TripWithReason("key-dual", schemas.Antigravity, "gemini-3-flash", TripReasonQuotaExhausted, quotaReset, "quota empty", 429)

	merged, ok := plugin.GetStore().GetStatus("key-dual", schemas.Antigravity, "gemini-3-flash", now)
	require.True(t, ok)
	assert.Equal(t, TripReasonPassive429, merged.TripReason)
	assert.Equal(t, []TripReason{TripReasonPassive429, TripReasonQuotaExhausted}, merged.Reasons)
	assert.WithinDuration(t, quotaReset, merged.ResetTime, time.Second)

	provRecover := &mockQuotaProvider{
		keySummary: &schemas.KeyQuotaSummary{
			KeyID:    "key-dual",
			Provider: schemas.Antigravity,
			Models: map[string]schemas.ModelQuotaInfo{
				"gemini-3-flash": {Model: "gemini-3-flash", RemainingFraction: 0.8, IsLimited: false},
			},
		},
	}
	summary, err := plugin.SyncQuota(schemas.NewBifrostContext(context.Background(), schemas.NoDeadline), provRecover, schemas.Key{ID: "key-dual"})
	require.NoError(t, err)
	require.NotNil(t, summary)
	assert.Len(t, plugin.GetStore().GetQuotaSummaries(), 1)

	stillTripped, ok := plugin.GetStore().GetStatus("key-dual", schemas.Antigravity, "gemini-3-flash", time.Now())
	require.True(t, ok, "passive_429 timer must remain intact after quota recovery")
	assert.Equal(t, TripReasonPassive429, stillTripped.TripReason)
	assert.Equal(t, []TripReason{TripReasonPassive429}, stillTripped.Reasons)

	// 4. Cleanup preserves store across plugin reloads.
	require.NoError(t, plugin.Cleanup())
	assert.True(t, plugin.GetStore().IsTripped("key-dual", schemas.Antigravity, "gemini-3-flash", time.Now()))
}

func TestCircuitBreaker_SyncQuota_TripsOn403ValidationRequired(t *testing.T) {
	plugin, err := New(Config{DefaultCooldown: schemas.Duration(5 * time.Hour)}, nil)
	require.NoError(t, err)

	status403 := 403
	errType := "PERMISSION_DENIED"
	prov := &mockQuotaProvider{
		summaryErr: &schemas.BifrostError{
			StatusCode: &status403,
			Error: &schemas.ErrorField{
				Type:    &errType,
				Message: "Verify your account to continue. (VALIDATION_REQUIRED: https://accounts.google.com/v3/signin/continue?plt=test)",
			},
		},
	}

	_, syncErr := plugin.SyncQuota(schemas.NewBifrostContext(context.Background(), schemas.NoDeadline), prov, schemas.Key{ID: "key-validation"})
	require.Error(t, syncErr)
	assert.Contains(t, syncErr.Error(), "VALIDATION_REQUIRED")

	tripped, ok := plugin.GetStore().GetStatus("key-validation", schemas.Antigravity, "gemini-3-flash", time.Now())
	require.True(t, ok, "403 VALIDATION_REQUIRED during quota sync should trip key-wide auth_error")
	assert.Equal(t, TripReasonAuthError, tripped.TripReason)
	assert.Equal(t, 403, tripped.StatusCode)
	assert.Contains(t, tripped.Reason, "VALIDATION_REQUIRED")
}

func TestCircuitBreaker_SyncQuota_TripsOnSummaryDescriptionValidationRequired(t *testing.T) {
	plugin, err := New(Config{DefaultCooldown: schemas.Duration(5 * time.Hour)}, nil)
	require.NoError(t, err)

	prov := &mockQuotaProvider{
		keySummary: &schemas.KeyQuotaSummary{
			KeyID:       "key-fallback-validation",
			Provider:    schemas.Antigravity,
			Description: "Verify your account to continue. (VALIDATION_REQUIRED: https://accounts.google.com/v3/signin/continue?plt=fallback)",
			Models: map[string]schemas.ModelQuotaInfo{
				"gemini-3-flash": {
					Model:             "gemini-3-flash",
					RemainingFraction: 1.0,
				},
			},
		},
	}

	summary, syncErr := plugin.SyncQuota(schemas.NewBifrostContext(context.Background(), schemas.NoDeadline), prov, schemas.Key{ID: "key-fallback-validation"})
	require.NoError(t, syncErr)
	require.NotNil(t, summary)

	tripped, ok := plugin.GetStore().GetStatus("key-fallback-validation", schemas.Antigravity, "gemini-3-flash", time.Now())
	require.True(t, ok, "VALIDATION_REQUIRED in summary.Description should trip key-wide auth_error")
	assert.Equal(t, TripReasonAuthError, tripped.TripReason)
	assert.Equal(t, 403, tripped.StatusCode)
	assert.Contains(t, tripped.Reason, "VALIDATION_REQUIRED")
}
