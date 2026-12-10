package adaptiverouting

import (
	"context"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/modelcatalog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdaptiveRouting_ScoreCalculation(t *testing.T) {
	config := DefaultConfig()

	// Fast target
	fastStats := TargetStats{
		EWMALatencyMs: 50.0,
		TotalRequests: 100,
		SuccessCount:  100,
	}
	fastEff, fastScore := CalculateCompositeScore(fastStats, config)
	assert.Equal(t, 50.0, fastEff)
	assert.Equal(t, 20.0, fastScore)

	// Slow target with 429 rate limit errors
	slowStats := TargetStats{
		EWMALatencyMs:     500.0,
		TotalRequests:     100,
		SuccessCount:      70,
		RateLimit429Count: 30, // 30% 429 errors -> 1.0 + (5.0 * 0.3) = 2.5 multiplier
	}
	slowEff, slowScore := CalculateCompositeScore(slowStats, config)
	assert.Equal(t, 1250.0, slowEff)
	assert.Equal(t, 0.8, slowScore)
}

func TestAdaptiveRouting_DynamicWeightComputation(t *testing.T) {
	config := DefaultConfig()
	config.ExplorationFloor = 0.05 // 5% minimum floor

	targetA := TargetID{Provider: schemas.OpenAI, Model: "gpt-4o"}
	targetB := TargetID{Provider: schemas.Azure, Model: "gpt-4o"}
	candidates := []TargetID{targetA, targetB}

	statsMap := map[TargetID]TargetStats{
		targetA: {
			EWMALatencyMs: 50.0,
			TotalRequests: 100,
			SuccessCount:  100,
		},
		targetB: {
			EWMALatencyMs: 500.0,
			TotalRequests: 100,
			SuccessCount:  100,
		},
	}

	weights := ComputeDynamicWeights(candidates, statsMap, config)
	require.Len(t, weights, 2)

	// Target A (fast) should receive substantially higher weight than Target B (slow)
	assert.Greater(t, weights[0].Weight, 0.80)
	assert.GreaterOrEqual(t, weights[1].Weight, config.ExplorationFloor) // B still gets exploration floor
	assert.InDelta(t, 1.0, weights[0].Weight+weights[1].Weight, 0.001)
	assert.Equal(t, 1.0, weights[1].CumWeight)
}

func TestAdaptiveRouting_PluginLifecycleAndKeyFilter(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() {
		_ = plugin.Cleanup()
	}()

	key1 := schemas.Key{ID: "key-fast", Name: "Fast Key"}
	key2 := schemas.Key{ID: "key-slow", Name: "Slow Key"}
	keys := []schemas.Key{key1, key2}

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)

	// Record fast metrics for key1
	for i := 0; i < 5; i++ {
		ctxKey1 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		ctxKey1.SetValue(adaptiveStartTimeKey, time.Now().Add(-40*time.Millisecond))
		ctxKey1.SetValue(schemas.BifrostContextKeySelectedKeyID, "key-fast")

		resp := &schemas.BifrostResponse{
			ChatResponse: &schemas.BifrostChatResponse{
				ExtraFields: schemas.BifrostResponseExtraFields{
					Provider:          schemas.OpenAI,
					ResolvedModelUsed: "gpt-4o",
				},
			},
		}
		_, _, err = plugin.PostLLMHook(ctxKey1, resp, nil)
		require.NoError(t, err)
	}

	// Record slow metrics + 429 for key2
	for i := 0; i < 5; i++ {
		ctxKey2 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		ctxKey2.SetValue(adaptiveStartTimeKey, time.Now().Add(-800*time.Millisecond))
		ctxKey2.SetValue(schemas.BifrostContextKeySelectedKeyID, "key-slow")

		status429 := 429
		bifrostErr := &schemas.BifrostError{
			StatusCode: &status429,
			Error: &schemas.ErrorField{
				Message: "Rate limit reached",
			},
		}
		bifrostErr.PopulateExtraFields(schemas.ChatCompletionRequest, schemas.OpenAI, "gpt-4o", "gpt-4o")
		_, _, err = plugin.PostLLMHook(ctxKey2, nil, bifrostErr)
		require.NoError(t, err)
	}

	filter := plugin.KeyPoolFilter()
	filteredKeys, err := filter(ctx, schemas.OpenAI, "gpt-4o", keys)
	require.NoError(t, err)
	require.Len(t, filteredKeys, 2)

	// key-fast weight should be much greater than key-slow weight
	var weightFast, weightSlow float64
	for _, k := range filteredKeys {
		if k.ID == "key-fast" {
			weightFast = k.Weight
		}
		if k.ID == "key-slow" {
			weightSlow = k.Weight
		}
	}

	assert.Greater(t, weightFast, weightSlow)
	assert.Greater(t, weightFast, 0.70)
}

func TestAdaptiveRouting_SelectOptimalTarget(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() {
		_ = plugin.Cleanup()
	}()

	targetA := TargetID{Provider: schemas.OpenAI, Model: "gpt-4o"}
	targetB := TargetID{Provider: schemas.Azure, Model: "gpt-4o"}

	// Record 100 fast calls for targetA (10ms)
	for i := 0; i < 10; i++ {
		plugin.GetStore().RecordMetric(context.Background(), targetA, 10*time.Millisecond, 5*time.Millisecond, 200, false)
	}

	// Record 100 slow calls for targetB (2000ms)
	for i := 0; i < 10; i++ {
		plugin.GetStore().RecordMetric(context.Background(), targetB, 2000*time.Millisecond, 1500*time.Millisecond, 200, false)
	}

	// Over 100 picks, targetA should be selected significantly more often
	pickCountA := 0
	for i := 0; i < 100; i++ {
		picked, ok := plugin.SelectOptimalTarget([]TargetID{targetA, targetB})
		require.True(t, ok)
		if picked.Provider == schemas.OpenAI {
			pickCountA++
		}
	}

	assert.Greater(t, pickCountA, 80)
}

func TestAdaptiveRouting_AdaptiveTargetSelector(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() {
		_ = plugin.Cleanup()
	}()

	provOpenAI := "openai"
	provAzure := "azure"
	model := "gpt-4o"

	targets := []configstoreTables.TableRoutingTarget{
		{Provider: &provOpenAI, Model: &model, Weight: 0.5},
		{Provider: &provAzure, Model: &model, Weight: 0.5},
	}

	targetOpenAI := TargetID{Provider: schemas.OpenAI, Model: "gpt-4o"}
	targetAzure := TargetID{Provider: schemas.Azure, Model: "gpt-4o"}

	// Seed openai as fast (20ms) and azure as slow (1500ms)
	for i := 0; i < 10; i++ {
		plugin.GetStore().RecordMetric(context.Background(), targetOpenAI, 20*time.Millisecond, 10*time.Millisecond, 200, false)
		plugin.GetStore().RecordMetric(context.Background(), targetAzure, 1500*time.Millisecond, 1000*time.Millisecond, 200, false)
	}

	selector := plugin.AdaptiveTargetSelector()
	openaiSelected := 0
	for i := 0; i < 50; i++ {
		selected, ok := selector(targets)
		require.True(t, ok)
		if selected.Provider != nil && *selected.Provider == "openai" {
			openaiSelected++
		}
	}

	// openai should win the majority of adaptive distributions
	assert.Greater(t, openaiSelected, 40)
}

func TestAdaptiveRouting_Level1ModelCatalogResolution(t *testing.T) {
	catalog := modelcatalog.NewTestCatalog(map[string]string{
		"gpt-4o": "gpt-4o",
	})
	catalog.UpsertLive(schemas.OpenAI, "key-openai", false, []string{"gpt-4o"})
	catalog.UpsertLive(schemas.Azure, "key-azure", false, []string{"gpt-4o"})
	catalog.SetKeyConfigForProvider(schemas.OpenAI, []schemas.Key{{ID: "key-openai", Enabled: schemas.Ptr(true), Models: schemas.WhiteList{"*"}}})
	catalog.SetKeyConfigForProvider(schemas.Azure, []schemas.Key{{ID: "key-azure", Enabled: schemas.Ptr(true), Models: schemas.WhiteList{"*"}}})

	config := DefaultConfig()
	plugin, err := New(config, nil, catalog)
	require.NoError(t, err)
	defer func() {
		_ = plugin.Cleanup()
	}()

	targetOpenAI := TargetID{Provider: schemas.OpenAI, Model: "gpt-4o"}
	targetAzure := TargetID{Provider: schemas.Azure, Model: "gpt-4o"}

	// Seed OpenAI as super fast (30ms) and Azure as slow (1500ms) with errors
	for i := 0; i < 10; i++ {
		plugin.GetStore().RecordMetric(context.Background(), targetOpenAI, 30*time.Millisecond, 15*time.Millisecond, 200, false)
		plugin.GetStore().RecordMetric(context.Background(), targetAzure, 1500*time.Millisecond, 1000*time.Millisecond, 500, true)
	}

	// Request with model="gpt-4o" and provider=""
	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "gpt-4o",
		},
	}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)

	err = plugin.PreRequestHook(ctx, req)
	require.NoError(t, err)

	prov, model, fallbacks := req.GetRequestFields()
	assert.Equal(t, schemas.OpenAI, prov)
	assert.Equal(t, "gpt-4o", model)
	require.Len(t, fallbacks, 1)
	assert.Equal(t, schemas.Azure, fallbacks[0].Provider)

	// Check routing engine logs and engines used
	enginesUsed, ok := ctx.Value(schemas.BifrostContextKeyRoutingEnginesUsed).([]string)
	require.True(t, ok)
	assert.Contains(t, enginesUsed, schemas.RoutingEngineAdaptive)
}

func TestAdaptiveRouting_Level1GovernanceAllowlist(t *testing.T) {
	catalog := modelcatalog.NewTestCatalog(map[string]string{
		"gpt-4o": "gpt-4o",
	})
	catalog.UpsertLive(schemas.OpenAI, "key-openai", false, []string{"gpt-4o"})
	catalog.UpsertLive(schemas.Azure, "key-azure", false, []string{"gpt-4o"})
	catalog.SetKeyConfigForProvider(schemas.OpenAI, []schemas.Key{{ID: "key-openai", Enabled: schemas.Ptr(true), Models: schemas.WhiteList{"*"}}})
	catalog.SetKeyConfigForProvider(schemas.Azure, []schemas.Key{{ID: "key-azure", Enabled: schemas.Ptr(true), Models: schemas.WhiteList{"*"}}})

	config := DefaultConfig()
	plugin, err := New(config, nil, catalog)
	require.NoError(t, err)
	defer func() {
		_ = plugin.Cleanup()
	}()

	targetOpenAI := TargetID{Provider: schemas.OpenAI, Model: "gpt-4o"}
	targetAzure := TargetID{Provider: schemas.Azure, Model: "gpt-4o"}

	// Even though OpenAI is faster, restrict allowlist to Azure only
	plugin.GetStore().RecordMetric(context.Background(), targetOpenAI, 20*time.Millisecond, 10*time.Millisecond, 200, false)
	plugin.GetStore().RecordMetric(context.Background(), targetAzure, 800*time.Millisecond, 400*time.Millisecond, 200, false)

	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "gpt-4o",
		},
	}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	ctx.SetValue(schemas.BifrostContextKeyRoutingAllowedProviders, []schemas.ModelProvider{schemas.Azure})

	err = plugin.PreRequestHook(ctx, req)
	require.NoError(t, err)

	prov, model, fallbacks := req.GetRequestFields()
	assert.Equal(t, schemas.Azure, prov)
	assert.Equal(t, "gpt-4o", model)
	assert.Empty(t, fallbacks) // OpenAI was excluded by allowlist, so no fallback
}

func TestAdaptiveRouting_Level1ThreeProvidersFallbackRanking(t *testing.T) {
	catalog := modelcatalog.NewTestCatalog(map[string]string{
		"llama-3.3-70b": "llama-3.3-70b",
	})
	catalog.UpsertLive(schemas.Groq, "key-groq", false, []string{"llama-3.3-70b"})
	catalog.UpsertLive(schemas.Cerebras, "key-cerebras", false, []string{"llama-3.3-70b"})
	catalog.UpsertLive(schemas.Fireworks, "key-fireworks", false, []string{"llama-3.3-70b"})

	catalog.SetKeyConfigForProvider(schemas.Groq, []schemas.Key{{ID: "key-groq", Enabled: schemas.Ptr(true), Models: schemas.WhiteList{"*"}}})
	catalog.SetKeyConfigForProvider(schemas.Cerebras, []schemas.Key{{ID: "key-cerebras", Enabled: schemas.Ptr(true), Models: schemas.WhiteList{"*"}}})
	catalog.SetKeyConfigForProvider(schemas.Fireworks, []schemas.Key{{ID: "key-fireworks", Enabled: schemas.Ptr(true), Models: schemas.WhiteList{"*"}}})

	config := DefaultConfig()
	plugin, err := New(config, nil, catalog)
	require.NoError(t, err)
	defer func() {
		_ = plugin.Cleanup()
	}()

	targetCerebras := TargetID{Provider: schemas.Cerebras, Model: "llama-3.3-70b"}
	targetGroq := TargetID{Provider: schemas.Groq, Model: "llama-3.3-70b"}
	targetFireworks := TargetID{Provider: schemas.Fireworks, Model: "llama-3.3-70b"}

	// Cerebras is fastest (20ms), Groq is medium (80ms), Fireworks is slowest (500ms)
	for i := 0; i < 10; i++ {
		plugin.GetStore().RecordMetric(context.Background(), targetCerebras, 20*time.Millisecond, 10*time.Millisecond, 200, false)
		plugin.GetStore().RecordMetric(context.Background(), targetGroq, 80*time.Millisecond, 40*time.Millisecond, 200, false)
		plugin.GetStore().RecordMetric(context.Background(), targetFireworks, 500*time.Millisecond, 250*time.Millisecond, 200, false)
	}

	cerebrasPrimaryCount := 0
	for iter := 0; iter < 100; iter++ {
		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "llama-3.3-70b",
			},
		}
		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)

		err = plugin.PreRequestHook(ctx, req)
		require.NoError(t, err)

		prov, model, fallbacks := req.GetRequestFields()
		assert.Equal(t, "llama-3.3-70b", model)
		require.Len(t, fallbacks, 2)

		if prov == schemas.Cerebras {
			cerebrasPrimaryCount++
			// When Cerebras is primary, fallbacks should be [Groq, Fireworks]
			assert.Equal(t, schemas.Groq, fallbacks[0].Provider)
			assert.Equal(t, schemas.Fireworks, fallbacks[1].Provider)
		}

		// Fireworks (slowest) should never be the first fallback if Cerebras or Groq is available
		if prov != schemas.Fireworks {
			assert.NotEqual(t, schemas.Fireworks, fallbacks[0].Provider)
		}
	}

	// Cerebras is 4x faster than Groq and 25x faster than Fireworks, should be primary > 70% of the time
	assert.Greater(t, cerebrasPrimaryCount, 70)
}

func TestAdaptiveRouting_ExistingFallbacksPreserved(t *testing.T) {
	catalog := modelcatalog.NewTestCatalog(map[string]string{
		"gpt-4o": "gpt-4o",
	})
	catalog.UpsertLive(schemas.OpenAI, "key-openai", false, []string{"gpt-4o"})
	catalog.UpsertLive(schemas.Azure, "key-azure", false, []string{"gpt-4o"})
	catalog.SetKeyConfigForProvider(schemas.OpenAI, []schemas.Key{{ID: "key-openai", Enabled: schemas.Ptr(true), Models: schemas.WhiteList{"*"}}})
	catalog.SetKeyConfigForProvider(schemas.Azure, []schemas.Key{{ID: "key-azure", Enabled: schemas.Ptr(true), Models: schemas.WhiteList{"*"}}})

	config := DefaultConfig()
	plugin, err := New(config, nil, catalog)
	require.NoError(t, err)
	defer func() {
		_ = plugin.Cleanup()
	}()

	existingFallback := schemas.Fallback{Provider: schemas.Bedrock, Model: "anthropic.claude-v2"}
	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model:     "gpt-4o",
			Fallbacks: []schemas.Fallback{existingFallback},
		},
	}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)

	err = plugin.PreRequestHook(ctx, req)
	require.NoError(t, err)

	prov, _, fallbacks := req.GetRequestFields()
	assert.NotEmpty(t, prov)
	require.Len(t, fallbacks, 1)
	assert.Equal(t, schemas.Bedrock, fallbacks[0].Provider)
}

// TestAdaptiveRouting_SelectorInjectedInPreRequestHook verifies that the AdaptiveTargetSelector
// is available on the BifrostContext immediately after PreRequestHook — not deferred to
// PreLLMHook. This is required so the routing plugin (which evaluates rules in its own
// PreRequestHook, running after this plugin) can consult the selector for strategy="adaptive" rules.
func TestAdaptiveRouting_SelectorInjectedInPreRequestHook(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{Model: "gpt-4o"},
	}

	// Before PreRequestHook the selector must be absent
	assert.Nil(t, ctx.Value(schemas.BifrostContextKeyAdaptiveTargetSelector))

	err = plugin.PreRequestHook(ctx, req)
	require.NoError(t, err)

	// After PreRequestHook the selector must be present and callable
	selectorVal := ctx.Value(schemas.BifrostContextKeyAdaptiveTargetSelector)
	require.NotNil(t, selectorVal, "AdaptiveTargetSelector must be set on context after PreRequestHook")

	selector, ok := selectorVal.(func(targets []configstoreTables.TableRoutingTarget) (configstoreTables.TableRoutingTarget, bool))
	require.True(t, ok, "selector must have the correct function signature")

	// Calling it with a single target should return that target
	prov := "openai"
	model := "gpt-4o"
	targets := []configstoreTables.TableRoutingTarget{{Provider: &prov, Model: &model, Weight: 1.0}}
	picked, ok := selector(targets)
	require.True(t, ok)
	assert.Equal(t, "openai", *picked.Provider)
}

func TestAdaptiveRouting_StreamingRecordsOnlyOnFinalChunk(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	ctx.SetValue(adaptiveStartTimeKey, time.Now().Add(-100*time.Millisecond))

	targetID := TargetID{Provider: schemas.OpenAI, Model: "gpt-4o"}

	// Simulate intermediate chunks (indices 0 to 3) with isFinalChunk = false
	for i := 0; i < 4; i++ {
		resp := &schemas.BifrostResponse{
			ChatResponse: &schemas.BifrostChatResponse{
				ExtraFields: schemas.BifrostResponseExtraFields{
					RequestType:       schemas.ChatCompletionStreamRequest,
					Provider:          schemas.OpenAI,
					ResolvedModelUsed: "gpt-4o",
					ChunkIndex:        i,
					Latency:           25, // TTFT on chunk 0
				},
			},
		}
		_, _, err := plugin.PostLLMHook(ctx, resp, nil)
		require.NoError(t, err)

		// After intermediate chunks, stats must still be 0 (no record yet)
		stats := plugin.store.GetStats(context.Background(), targetID, 5*time.Minute)
		assert.Equal(t, int64(0), stats.TotalRequests)
	}

	// Final chunk: stream end indicator is true
	ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
	finalResp := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			ExtraFields: schemas.BifrostResponseExtraFields{
				RequestType:       schemas.ChatCompletionStreamRequest,
				Provider:          schemas.OpenAI,
				ResolvedModelUsed: "gpt-4o",
				ChunkIndex:        4,
			},
		},
	}
	_, _, err = plugin.PostLLMHook(ctx, finalResp, nil)
	require.NoError(t, err)

	// Now exactly 1 request sample should be recorded
	stats := plugin.store.GetStats(context.Background(), targetID, 5*time.Minute)
	assert.Equal(t, int64(1), stats.TotalRequests)
	assert.Equal(t, int64(1), stats.SuccessCount)
	assert.InDelta(t, 25.0, stats.TTFTMs, 0.1, "TTFT from chunk 0 must be preserved")
}

func TestAdaptiveRouting_BaseWeightRespectedWhenLatencyEqual(t *testing.T) {
	config := DefaultConfig()
	config.ExplorationFloor = 0.0

	targetA := TargetID{Provider: schemas.OpenAI, Model: "model-a"}
	targetB := TargetID{Provider: schemas.Anthropic, Model: "model-b"}

	candidates := []CandidateTarget{
		{TargetID: targetA, BaseWeight: 0.8},
		{TargetID: targetB, BaseWeight: 0.2},
	}

	// Equal latencies
	statsMap := map[TargetID]TargetStats{
		targetA: {EWMALatencyMs: 100.0, TotalRequests: 10, SuccessCount: 10},
		targetB: {EWMALatencyMs: 100.0, TotalRequests: 10, SuccessCount: 10},
	}

	weights := ComputeDynamicWeightsWithBaseWeights(candidates, statsMap, config)
	require.Len(t, weights, 2)

	// With equal latencies, weights should reflect the 0.8 / 0.2 ratio (80% vs 20%)
	assert.InDelta(t, 0.8, weights[0].Weight, 0.01)
	assert.InDelta(t, 0.2, weights[1].Weight, 0.01)
}

func TestAdaptiveRouting_GetMetricsSummary(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	ctx.SetValue(adaptiveStartTimeKey, time.Now().Add(-50*time.Millisecond))

	resp := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			ExtraFields: schemas.BifrostResponseExtraFields{
				RequestType:       schemas.ChatCompletionRequest,
				Provider:          schemas.OpenAI,
				ResolvedModelUsed: "gpt-4o",
			},
		},
	}
	_, _, err = plugin.PostLLMHook(ctx, resp, nil)
	require.NoError(t, err)

	summary := plugin.GetMetricsSummary()
	assert.GreaterOrEqual(t, summary.Summary.TotalTargets, 1)
	assert.Equal(t, int64(0), summary.Summary.Total429s)

	found := false
	for _, m := range summary.Metrics {
		if m.Provider == "openai" && m.Model == "gpt-4o" {
			found = true
			assert.Equal(t, int64(1), m.TotalRequests)
			assert.Equal(t, 100.0, m.SuccessRate)
			assert.Equal(t, "optimal", m.Status)
		}
	}
	assert.True(t, found, "openai/gpt-4o target metric must be present in summary")
}

func TestAdaptiveRouting_FallbackDoesNotFabricatePhantomTarget(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	ctx.SetValue(adaptiveStartTimeKey, time.Now().Add(-50*time.Millisecond))

	primaryProv := schemas.ModelProvider("opencode-zen")
	primaryModel := "muse-spark-1.3-contributor-free"

	// Simulate fallback response: Primary was opencode-zen/muse-spark,
	// but the attempt that ran was antigravity/gemini-3.8-flash-high.
	resp := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			ExtraFields: schemas.BifrostResponseExtraFields{
				RequestType:            schemas.ChatCompletionRequest,
				Provider:               schemas.ModelProvider("antigravity"),
				OriginalModelRequested: primaryModel,
				ResolvedModelUsed:      "gemini-3.8-flash-high",
				RoutingInfo: schemas.RoutingInfo{
					Provider:        schemas.ModelProvider("antigravity"),
					Model:           "gemini-3.8-flash-high",
					IsFallback:      true,
					PrimaryProvider: &primaryProv,
					PrimaryModel:    &primaryModel,
				},
			},
		},
	}

	_, _, err = plugin.PostLLMHook(ctx, resp, nil)
	require.NoError(t, err)

	summary := plugin.GetMetricsSummary()
	for _, m := range summary.Metrics {
		// Phantom target check: antigravity must NEVER be paired with muse-spark-1.3-contributor-free
		if m.Provider == "antigravity" && m.Model == primaryModel {
			t.Fatalf("phantom target found: %s/%s must not be recorded", m.Provider, m.Model)
		}
		// Empty model check: model must never be empty for non-provider levels
		if m.Level != MetricLevelProvider && m.Model == "" {
			t.Fatalf("model-less target found: %s/%s must not be recorded", m.Provider, m.Model)
		}
	}

	// Verify the real fallback target was recorded
	fallbackTarget := TargetID{Provider: "antigravity", Model: "gemini-3.8-flash-high"}
	stats := plugin.store.GetStats(context.Background(), fallbackTarget, 5*time.Minute)
	assert.Equal(t, int64(1), stats.TotalRequests, "actual fallback attempt must be recorded")
}

func TestAdaptiveRouting_DynamicWeightProportionsInRulePool(t *testing.T) {
	config := DefaultConfig()
	config.ExplorationFloor = 0.05
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	provOpencode := "opencode-zen"
	provTokenrouter := "tokenrouter"
	provBai := "bai"

	modelMuse := "muse-spark-1.3-contributor-free"
	modelGlmTR := "z-ai/glm-5.3-free"
	modelGlmBai := "glm-5.3-flash"
	modelDeepseek := "deepseek-v4-flash-free"

	ruleID := "rule-bifrost-smart-1m"
	targets := []configstoreTables.TableRoutingTarget{
		{RuleID: ruleID, Provider: &provOpencode, Model: &modelMuse, Weight: 0.35},
		{RuleID: ruleID, Provider: &provTokenrouter, Model: &modelGlmTR, Weight: 0.35},
		{RuleID: ruleID, Provider: &provBai, Model: &modelGlmBai, Weight: 0.20},
		{RuleID: ruleID, Provider: &provOpencode, Model: &modelDeepseek, Weight: 0.10},
	}

	targetMuse := TargetID{Provider: "opencode-zen", Model: modelMuse}
	targetGlmTR := TargetID{Provider: "tokenrouter", Model: modelGlmTR}
	targetGlmBai := TargetID{Provider: "bai", Model: modelGlmBai}
	targetDeepseek := TargetID{Provider: "opencode-zen", Model: modelDeepseek}

	// Seed muse and deepseek as degraded (5xx errors)
	for i := 0; i < 5; i++ {
		plugin.GetStore().RecordMetric(context.Background(), targetMuse, 1200*time.Millisecond, 0, 500, true)
		plugin.GetStore().RecordMetric(context.Background(), targetDeepseek, 1800*time.Millisecond, 0, 500, true)
	}

	// Seed tokenrouter and bai as healthy
	for i := 0; i < 10; i++ {
		plugin.GetStore().RecordMetric(context.Background(), targetGlmTR, 200*time.Millisecond, 150*time.Millisecond, 200, false)
		plugin.GetStore().RecordMetric(context.Background(), targetGlmBai, 250*time.Millisecond, 180*time.Millisecond, 200, false)
	}

	// Trigger selector which registers pool and computes dynamic weights
	selector := plugin.AdaptiveTargetSelector()
	_, ok := selector(targets)
	require.True(t, ok)

	// Recompute active snapshot
	plugin.recomputeActiveWeights()

	summary := plugin.GetMetricsSummary()
	weightsMap := make(map[string]float64)
	for _, m := range summary.Metrics {
		weightsMap[m.Target] = m.DynamicWeight
	}

	// The degraded targets must NOT be 100% — they should be suppressed to exploration floor (~5%)
	assert.InDelta(t, 0.05, weightsMap["opencode-zen/muse-spark-1.3-contributor-free"], 0.02)
	assert.InDelta(t, 0.05, weightsMap["opencode-zen/deepseek-v4-flash-free"], 0.02)

	// Healthy targets should receive the majority of traffic
	assert.Greater(t, weightsMap["tokenrouter/z-ai/glm-5.3-free"], 0.50)
	assert.Greater(t, weightsMap["bai/glm-5.3-flash"], 0.25)
}

func TestAdaptiveRouting_ThreeLevelMetrics(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	ctx.SetValue(adaptiveStartTimeKey, time.Now().Add(-50*time.Millisecond))
	ctx.SetValue(schemas.BifrostContextKeySelectedKeyID, "key-alpha")

	resp := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			ExtraFields: schemas.BifrostResponseExtraFields{
				RequestType:       schemas.ChatCompletionRequest,
				Provider:          schemas.ModelProvider("openrouter"),
				ResolvedModelUsed: "qwen3.8-flash",
				RoutingInfo: schemas.RoutingInfo{
					Provider: schemas.ModelProvider("openrouter"),
					Model:    "qwen3.8-flash",
				},
			},
		},
	}

	_, _, err = plugin.PostLLMHook(ctx, resp, nil)
	require.NoError(t, err)

	summary := plugin.GetMetricsSummary()
	require.Len(t, summary.Metrics, 3, "must record exactly 3 metric levels")

	levels := make(map[string]TargetMetricView)
	for _, m := range summary.Metrics {
		levels[m.Level] = m
	}

	keyMetric, hasKey := levels[MetricLevelKey]
	assert.True(t, hasKey, "key-level metric must exist")
	assert.Equal(t, "openrouter/qwen3.8-flash#key-alpha", keyMetric.Target)
	assert.Equal(t, "key-alpha", keyMetric.KeyID)
	assert.Equal(t, "qwen3.8-flash", keyMetric.Model)
	assert.Equal(t, "openrouter", keyMetric.Provider)

	modelMetric, hasModel := levels[MetricLevelModel]
	assert.True(t, hasModel, "model-level metric must exist")
	assert.Equal(t, "openrouter/qwen3.8-flash", modelMetric.Target)
	assert.Equal(t, "", modelMetric.KeyID)
	assert.Equal(t, "qwen3.8-flash", modelMetric.Model)

	providerMetric, hasProvider := levels[MetricLevelProvider]
	assert.True(t, hasProvider, "provider-level metric must exist")
	assert.Equal(t, "openrouter", providerMetric.Target)
	assert.Equal(t, "", providerMetric.Model)
	assert.Equal(t, "", providerMetric.KeyID)
}

func TestAdaptiveRouting_GroupAdaptivePriorityRotation(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	prio1 := 1
	prio2 := 2
	targets := []configstoreTables.TableRoutingTarget{
		{
			RuleID:   "rule-group-1",
			Provider: schemas.Ptr("openrouter"),
			Model:    schemas.Ptr("qwen3.8-flash"),
			Priority: &prio1,
			Weight:   1.0,
		},
		{
			RuleID:   "rule-group-1",
			Provider: schemas.Ptr("openrouter"),
			Model:    schemas.Ptr("hy3"),
			Priority: &prio2,
			Weight:   1.0,
		},
	}

	selector := plugin.GroupAdaptiveTargetSelector()

	// 6 successive selections must strictly rotate 1 → 2 → 1
	expectedModels := []string{
		"qwen3.8-flash",
		"hy3",
		"qwen3.8-flash",
		"hy3",
		"qwen3.8-flash",
		"hy3",
	}

	for i, expectedModel := range expectedModels {
		picked, fallbacks, ok := selector("rule-group-1", targets)
		require.True(t, ok)
		assert.Equal(t, expectedModel, *picked.Model, "step %d should select %s", i, expectedModel)

		// In-provider fallbacks must contain the sibling model
		if expectedModel == "qwen3.8-flash" {
			require.Equal(t, []string{"openrouter/hy3"}, fallbacks)
		} else {
			require.Equal(t, []string{"openrouter/qwen3.8-flash"}, fallbacks)
		}
	}
}

func TestAdaptiveRouting_GroupAdaptiveProviderEWMA(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	// Record fast latency for openrouter (20ms) and slow for deepinfra (800ms)
	provOpenRouter := TargetID{Provider: schemas.ModelProvider("openrouter")}
	provDeepInfra := TargetID{Provider: schemas.ModelProvider("deepinfra")}

	for i := 0; i < 15; i++ {
		plugin.GetStore().RecordMetric(context.Background(), provOpenRouter, 20*time.Millisecond, 15*time.Millisecond, 200, false)
		plugin.GetStore().RecordMetric(context.Background(), provDeepInfra, 800*time.Millisecond, 600*time.Millisecond, 200, false)
	}

	prio1 := 1
	prio2 := 2
	targets := []configstoreTables.TableRoutingTarget{
		{
			RuleID:   "rule-group-2",
			Provider: schemas.Ptr("openrouter"),
			Model:    schemas.Ptr("qwen3.8-flash"),
			Priority: &prio1,
			Weight:   0.5,
		},
		{
			RuleID:   "rule-group-2",
			Provider: schemas.Ptr("openrouter"),
			Model:    schemas.Ptr("hy3"),
			Priority: &prio2,
			Weight:   0.5,
		},
		{
			RuleID:   "rule-group-2",
			Provider: schemas.Ptr("deepinfra"),
			Model:    schemas.Ptr("qwen3.8-flash"),
			Priority: &prio1,
			Weight:   0.5,
		},
		{
			RuleID:   "rule-group-2",
			Provider: schemas.Ptr("deepinfra"),
			Model:    schemas.Ptr("hy3"),
			Priority: &prio2,
			Weight:   0.5,
		},
	}

	selector := plugin.GroupAdaptiveTargetSelector()

	openRouterCount := 0
	deepInfraCount := 0
	for i := 0; i < 100; i++ {
		picked, _, ok := selector("rule-group-2", targets)
		require.True(t, ok)
		if *picked.Provider == "openrouter" {
			openRouterCount++
		} else if *picked.Provider == "deepinfra" {
			deepInfraCount++
		}
	}

	// openrouter with 20ms EWMA must win the vast majority of selections over 800ms deepinfra
	assert.Greater(t, openRouterCount, 70, "openrouter must win >70%% of selections")
	assert.Less(t, deepInfraCount, 30, "deepinfra must be suppressed")
}

type mockAdaptiveConfigStore struct {
	configstore.ConfigStore
	routingRules []configstoreTables.TableRoutingRule
	proxyRules   []configstoreTables.TableProxyRule
}

func (m *mockAdaptiveConfigStore) GetRoutingRules(_ context.Context) ([]configstoreTables.TableRoutingRule, error) {
	return m.routingRules, nil
}

func (m *mockAdaptiveConfigStore) GetProxyRules(_ context.Context) ([]configstoreTables.TableProxyRule, error) {
	return m.proxyRules, nil
}

func TestAdaptiveRouting_RefreshPoolsIncludesAndPrunesProxyRules(t *testing.T) {
	p1 := "antigravity"
	p2 := "openai"
	m1 := "gemini-3-flash"
	m2 := "gpt-4o"
	enabled := true
	disabled := false

	cs := &mockAdaptiveConfigStore{
		proxyRules: []configstoreTables.TableProxyRule{
			{
				ID:       "proxy-adaptive-1",
				Name:     "Proxy Adaptive",
				Enabled:  &enabled,
				Strategy: "adaptive",
				Targets: []configstoreTables.TableProxyTarget{
					{Provider: &p1, Model: &m1, Weight: 0.5},
					{Provider: &p2, Model: &m2, Weight: 0.5},
				},
			},
			{
				ID:       "proxy-group-adaptive-1",
				Name:     "Proxy Group Adaptive",
				Enabled:  &enabled,
				Strategy: "group_adaptive",
				Targets: []configstoreTables.TableProxyTarget{
					{
						Provider: &p1,
						Weight:   1.0,
						Models: []configstoreTables.TableRoutingTargetModel{
							{Model: m1, Priority: 1},
							{Model: "gemini-3-pro", Priority: 2},
						},
					},
				},
			},
		},
	}

	plugin, err := New(Config{TuningInterval: schemas.Duration(time.Hour)}, nil, nil, cs)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	plugin.poolsMu.RLock()
	assert.Len(t, plugin.pools["proxy-adaptive-1"], 2)
	assert.Len(t, plugin.pools["proxy-group-adaptive-1"], 2)
	plugin.poolsMu.RUnlock()

	// Disable one rule and remove the other, then refresh: both stale pools must be pruned.
	cs.proxyRules = []configstoreTables.TableProxyRule{
		{
			ID:       "proxy-adaptive-1",
			Name:     "Proxy Adaptive",
			Enabled:  &disabled,
			Strategy: "adaptive",
			Targets:  cs.proxyRules[0].Targets,
		},
	}
	plugin.refreshPoolsFromConfigStore()

	plugin.poolsMu.RLock()
	_, hasDisabled := plugin.pools["proxy-adaptive-1"]
	_, hasRemoved := plugin.pools["proxy-group-adaptive-1"]
	plugin.poolsMu.RUnlock()
	assert.False(t, hasDisabled)
	assert.False(t, hasRemoved)
}

func TestAdaptiveRouting_AlwaysEnabled(t *testing.T) {
	plugin, err := New(Config{Enabled: false, TuningInterval: schemas.Duration(time.Hour)}, nil, nil)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	assert.True(t, plugin.GetConfig().Enabled, "New must force Enabled=true")

	cfg := DefaultConfig()
	cfg.Enabled = false
	plugin.UpdateConfig(cfg)
	assert.True(t, plugin.GetConfig().Enabled, "UpdateConfig must keep Enabled=true")
}

func TestAdaptiveRouting_GroupAdaptiveKeyedCardsAndEmptyModelStatsFallback(t *testing.T) {
	config := DefaultConfig()
	plugin, err := New(config, nil, nil)
	require.NoError(t, err)
	defer func() { _ = plugin.Cleanup() }()

	// 1. Provider-only EWMA recorded by PostLLMHook (model!="" recorded at provider level):
	// AdaptiveTargetSelector targets that omit Model and pin KeyID should fall back to provider stats.
	for i := 0; i < 15; i++ {
		plugin.GetStore().RecordMetric(context.Background(), TargetID{Provider: schemas.ModelProvider("antigravity")}, 20*time.Millisecond, 10*time.Millisecond, 200, false)
		plugin.GetStore().RecordMetric(context.Background(), TargetID{Provider: schemas.ModelProvider("zed")}, 900*time.Millisecond, 700*time.Millisecond, 200, false)
	}

	adaptiveSelector := plugin.AdaptiveTargetSelector()
	adaptiveTargets := []configstoreTables.TableRoutingTarget{
		{RuleID: "adapt-nomodel", Provider: schemas.Ptr("antigravity"), KeyID: schemas.Ptr("ag-key-1"), Weight: 0.5},
		{RuleID: "adapt-nomodel", Provider: schemas.Ptr("zed"), KeyID: schemas.Ptr("zed-key-1"), Weight: 0.5},
	}
	agWins := 0
	for i := 0; i < 100; i++ {
		picked, ok := adaptiveSelector(adaptiveTargets)
		require.True(t, ok)
		if *picked.Provider == "antigravity" {
			agWins++
		}
	}
	assert.Greater(t, agWins, 70, "antigravity with 20ms provider stats must beat 900ms zed even when target omits Model")

	// 2. GroupAdaptiveTargetSelector groups by (provider, key_id) card and rotates each card independently.
	for i := 0; i < 15; i++ {
		plugin.GetStore().RecordMetric(context.Background(), TargetID{Provider: schemas.ModelProvider("openrouter"), KeyID: "key-fast"}, 15*time.Millisecond, 10*time.Millisecond, 200, false)
		plugin.GetStore().RecordMetric(context.Background(), TargetID{Provider: schemas.ModelProvider("openrouter"), KeyID: "key-slow"}, 900*time.Millisecond, 700*time.Millisecond, 200, false)
	}

	prio1, prio2 := 1, 2
	groupTargets := []configstoreTables.TableRoutingTarget{
		{RuleID: "group-keyed", Provider: schemas.Ptr("openrouter"), Model: schemas.Ptr("fast-m1"), KeyID: schemas.Ptr("key-fast"), Priority: &prio1, Weight: 0.5},
		{RuleID: "group-keyed", Provider: schemas.Ptr("openrouter"), Model: schemas.Ptr("fast-m2"), KeyID: schemas.Ptr("key-fast"), Priority: &prio2, Weight: 0.5},
		{RuleID: "group-keyed", Provider: schemas.Ptr("openrouter"), Model: schemas.Ptr("slow-m1"), KeyID: schemas.Ptr("key-slow"), Priority: &prio1, Weight: 0.5},
		{RuleID: "group-keyed", Provider: schemas.Ptr("openrouter"), Model: schemas.Ptr("slow-m2"), KeyID: schemas.Ptr("key-slow"), Priority: &prio2, Weight: 0.5},
	}
	groupSelector := plugin.GroupAdaptiveTargetSelector()
	fastCardWins := 0
	for i := 0; i < 100; i++ {
		picked, _, ok := groupSelector("group-keyed", groupTargets)
		require.True(t, ok)
		if picked.KeyID != nil && *picked.KeyID == "key-fast" {
			fastCardWins++
		}
	}
	assert.Greater(t, fastCardWins, 70, "key-fast card must be selected independently over key-slow card on same provider")
}
