package logstore

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newStatsTestRDBStore(t *testing.T) *RDBLogStore {
	t.Helper()
	store, err := newSqliteLogStore(context.Background(), &SQLiteConfig{Path: filepath.Join(t.TempDir(), "stats.db")}, testLogger{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close(context.Background()) })
	return store
}

func TestIsProxyDashboardInference(t *testing.T) {
	base := &ProxyLog{
		ID:           "p1",
		ProxyScope:   "antigravity",
		EntryChannel: "inference",
		EndpointPath: "/v1internal:streamGenerateContent",
	}
	assert.True(t, IsProxyDashboardInference(base))

	passthru := *base
	passthru.IsPassthrough = true
	assert.False(t, IsProxyDashboardInference(&passthru))

	fwd := *base
	fwd.EntryChannel = "forward_proxy"
	assert.False(t, IsProxyDashboardInference(&fwd))

	nonStream := *base
	nonStream.EndpointPath = "/v1internal:loadCodeAssist"
	assert.False(t, IsProxyDashboardInference(&nonStream))

	otherScope := *base
	otherScope.ProxyScope = "other"
	assert.False(t, IsProxyDashboardInference(&otherScope))
}

func TestLLMStatRecords_UnifiedSourcesAndMetadataExtraction(t *testing.T) {
	ctx := context.Background()
	store := newStatsTestRDBStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	genLat := 120.0
	genCost := 1.25
	direct := "direct"
	vkID := "vk-shared"
	vkName := "Shared VK"

	require.NoError(t, store.BatchCreateIfNotExists(ctx, []*Log{
		{
			ID:                   "g1",
			Timestamp:            now.Add(-15 * time.Minute),
			Object:               string(schemas.ChatCompletionRequest),
			Provider:             "openai",
			Model:                "gpt-4o",
			Status:               "success",
			Latency:              &genLat,
			PromptTokens:         60,
			CompletionTokens:     40,
			TotalTokens:          100,
			CachedReadTokens:     10,
			Cost:                 &genCost,
			VirtualKeyID:         &vkID,
			VirtualKeyName:       &vkName,
			CacheDebugParsed: &schemas.BifrostCacheMetadata{CacheHit: true, HitType: &direct},
			GuardrailDebugParsed: &schemas.BifrostGuardrailMetadata{Detections: []schemas.BifrostGuardrailDetection{
				{Phase: "output", RuleName: "pii", GuardrailName: "bedrock", Reason: "PII found"},
			}},
			MetadataParsed:       map[string]any{"env": "prod", schemas.LoadBalancerMetadataPrefix + "route": "ignored"},
			TokenUsageParsed: &schemas.BifrostLLMUsage{
				PromptTokens:     60,
				CompletionTokens: 40,
				TotalTokens:      100,
				PromptTokensDetails: &schemas.ChatPromptTokensDetails{
					CachedReadTokens:  10,
					CachedWriteTokens: 5,
				},
			},
		},
	}))

	proxyLat := 80.0
	proxyCost := 0.75
	errType := "rate_limit"
	errCode := "429"
	_, err := store.BatchCreateProxyLogsIfNotExists(ctx, []*ProxyLog{
		{
			ID: "p-inf-1", Timestamp: now.Add(-10 * time.Minute), ProxyScope: "antigravity", EntryChannel: "inference",
			EndpointPath: "/v1internal:streamGenerateContent", ObjectType: string(schemas.ChatCompletionStreamRequest),
			HTTPMethod: "POST", TargetDomain: "daily-cloudcode-pa.googleapis.com", Disposition: "routed",
			Status: "success", StatusCode: 200, Latency: &proxyLat, Provider: "google", Model: "gemini-2.5-pro",
			PromptTokens: 20, CompletionTokens: 30, TotalTokens: 50, Cost: &proxyCost,
			VirtualKeyID: &vkID, VirtualKeyName: &vkName,
		},
		{
			ID: "p-inf-err", Timestamp: now.Add(-8 * time.Minute), ProxyScope: "antigravity", EntryChannel: "inference",
			EndpointPath: "/v1internal:streamGenerateContent", ObjectType: string(schemas.ChatCompletionStreamRequest),
			HTTPMethod: "POST", TargetDomain: "daily-cloudcode-pa.googleapis.com", Disposition: "error",
			Status: "error", StatusCode: 429, Latency: &proxyLat, Provider: "google", Model: "gemini-2.5-pro",
			ErrorDetailsParsed: &schemas.BifrostError{StatusCode: schemas.Ptr(429), Error: &schemas.ErrorField{Type: &errType, Code: &errCode}},
		},
		{
			ID: "p-fwd-skip", Timestamp: now.Add(-6 * time.Minute), ProxyScope: "antigravity", EntryChannel: "forward_proxy",
			EndpointPath: "/v1/metrics", HTTPMethod: "CONNECT", TargetDomain: "example.com:443", Disposition: "tunneled",
			Status: "success", StatusCode: 200, Provider: "skip-p", Model: "skip-m",
		},
	})
	require.NoError(t, err)

	start := now.Add(-30 * time.Minute)
	end := now.Add(time.Minute)

	genStats, err := store.GetStats(ctx, SearchFilters{Source: DashboardSourceGeneral, StartTime: &start, EndTime: &end})
	require.NoError(t, err)
	assert.Equal(t, int64(1), genStats.TotalRequests)
	assert.InDelta(t, 1.25, genStats.TotalCost, 1e-9)
	require.NotNil(t, genStats.DirectCacheHits)
	assert.Equal(t, int64(1), *genStats.DirectCacheHits)

	proxyStats, err := store.GetStats(ctx, SearchFilters{Source: DashboardSourceProxy, StartTime: &start, EndTime: &end})
	require.NoError(t, err)
	assert.Equal(t, int64(2), proxyStats.TotalRequests)
	assert.Equal(t, int64(50), proxyStats.TotalTokens)
	assert.InDelta(t, 0.75, proxyStats.TotalCost, 1e-9)

	allStats, err := store.GetStats(ctx, SearchFilters{Source: DashboardSourceAll, StartTime: &start, EndTime: &end})
	require.NoError(t, err)
	assert.Equal(t, int64(3), allStats.TotalRequests)
	assert.Equal(t, int64(150), allStats.TotalTokens)
	assert.InDelta(t, 2.00, allStats.TotalCost, 1e-9)

	dimErrTypes, err := store.GetDimensionRankings(ctx, SearchFilters{Source: DashboardSourceProxy, StartTime: &start, EndTime: &end}, RankingDimensionErrorType)
	require.NoError(t, err)
	require.Len(t, dimErrTypes.Rankings, 1)
	assert.Equal(t, "rate_limit", dimErrTypes.Rankings[0].ID)

	providersProxy, err := store.GetDistinctProviders(WithDashboardSource(ctx, DashboardSourceProxy), 100, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"google"}, providersProxy)

	providersAll, err := store.GetDistinctProviders(WithDashboardSource(ctx, DashboardSourceAll), 100, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"google", "openai"}, providersAll)

	metaKeys, err := store.GetDistinctMetadataKeys(WithDashboardSource(ctx, DashboardSourceGeneral), 100, "")
	require.NoError(t, err)
	assert.Contains(t, metaKeys, "env")
	assert.NotContains(t, metaKeys, schemas.LoadBalancerMetadataPrefix+"route")
}

func TestLLMStatRecords_SurviveDeletionsAndBackfillIdempotently(t *testing.T) {
	ctx := context.Background()
	store := newStatsTestRDBStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	old := now.AddDate(0, 0, -10)
	cost := 2.5

	// Insert raw rows BEFORE verifying deletion survival and backfill.
	require.NoError(t, store.BatchCreateIfNotExists(ctx, []*Log{
		{
			ID: "del-gen-1", Timestamp: old, Object: string(schemas.ChatCompletionRequest),
			Provider: "openai", Model: "gpt-4o", Status: "success", TotalTokens: 120, Cost: &cost,
		},
	}))
	_, err := store.BatchCreateProxyLogsIfNotExists(ctx, []*ProxyLog{
		{
			ID: "del-proxy-1", Timestamp: old, ProxyScope: "antigravity", EntryChannel: "inference",
			EndpointPath: "/v1internal:streamGenerateContent", ObjectType: string(schemas.ChatCompletionStreamRequest),
			HTTPMethod: "POST", TargetDomain: "daily-cloudcode-pa.googleapis.com", Disposition: "routed",
			Status: "success", StatusCode: 200, Provider: "anthropic", Model: "claude-sonnet-4-5",
			TotalTokens: 80, Cost: &cost,
		},
	})
	require.NoError(t, err)

	// Retention / manual deletes remove underlying logs + proxy_logs but preserve llm_stat_records.
	require.NoError(t, store.DeleteLog(ctx, "del-gen-1"))
	require.NoError(t, store.DeleteProxyLogs(ctx, []string{"del-proxy-1"}))

	statsAfterDelete, err := store.GetStats(ctx, SearchFilters{Source: DashboardSourceAll})
	require.NoError(t, err)
	assert.Equal(t, int64(2), statsAfterDelete.TotalRequests)
	assert.Equal(t, int64(200), statsAfterDelete.TotalTokens)
	assert.InDelta(t, 5.0, statsAfterDelete.TotalCost, 1e-9)

	// Simulate pre-existing rows missing from llm_stat_records + unfinished backfill checkpoint.
	require.NoError(t, store.db.WithContext(ctx).Create(&Log{
		ID: "legacy-gen-1", Timestamp: old.Add(time.Minute), Object: string(schemas.ChatCompletionRequest),
		Provider: "openai", Model: "gpt-4o", Status: "success", TotalTokens: 50, Cost: &cost,
	}).Error)
	require.NoError(t, store.db.WithContext(ctx).Create(&ProxyLog{
		ID: "legacy-proxy-1", Timestamp: old.Add(2 * time.Minute), ProxyScope: "antigravity", EntryChannel: "inference",
		EndpointPath: "/v1internal:streamGenerateContent", ObjectType: string(schemas.ChatCompletionStreamRequest),
		HTTPMethod: "POST", TargetDomain: "daily-cloudcode-pa.googleapis.com", Disposition: "routed",
		Status: "success", StatusCode: 200, Provider: "anthropic", Model: "claude-sonnet-4-5",
		TotalTokens: 60, Cost: &cost,
	}).Error)

	require.NoError(t, store.RunLLMStatsBackfill(ctx))
	// Re-running must be an idempotent no-op without duplicates.
	require.NoError(t, store.RunLLMStatsBackfill(ctx))

	statsAfterBackfill, err := store.GetStats(ctx, SearchFilters{Source: DashboardSourceAll})
	require.NoError(t, err)
	assert.Equal(t, int64(4), statsAfterBackfill.TotalRequests)
	assert.Equal(t, int64(310), statsAfterBackfill.TotalTokens)
	assert.InDelta(t, 10.0, statsAfterBackfill.TotalCost, 1e-9)

	var states []LLMStatsBackfillState
	require.NoError(t, store.db.WithContext(ctx).Find(&states).Error)
	require.Len(t, states, 2)
	for _, st := range states {
		assert.True(t, st.Completed)
	}
}

func TestGetStats_FallsBackFromStatRecordsForGuardrailAndSafeguardFilters(t *testing.T) {
	ctx := context.Background()
	store := newStatsTestRDBStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	ruleID := uint(42)
	profileID := uint(7)
	enforced := true

	require.NoError(t, store.BatchCreateIfNotExists(ctx, []*Log{
		{
			ID:        "g-redact",
			Timestamp: now.Add(-5 * time.Minute),
			Object:    string(schemas.ChatCompletionRequest),
			Provider:  "openai",
			Model:     "gpt-4o",
			Status:    "success",
			GuardrailDebugParsed: &schemas.BifrostGuardrailMetadata{
				Detections: []schemas.BifrostGuardrailDetection{
					{
						Phase:     "output",
						RuleID:    &ruleID,
						ProfileID: &profileID,
						Action:    schemas.GuardrailDetectionActionRedact,
						Enforced:  &enforced,
					},
				},
			},
		},
		{
			ID:               "g-safeguard",
			Timestamp:        now.Add(-4 * time.Minute),
			Object:           string(schemas.ChatCompletionRequest),
			Provider:         "openai",
			Model:            "gpt-4o-mini",
			Status:           "success",
			SafeguardsParsed: &LogSafeguards{Stage: 1},
		},
		{
			ID:        "g-plain",
			Timestamp: now.Add(-3 * time.Minute),
			Object:    string(schemas.ChatCompletionRequest),
			Provider:  "openai",
			Model:     "gpt-4o",
			Status:    "success",
		},
	}))

	require.True(t, store.hasLLMStatRecordsTable())
	assert.True(t, store.useStatRecords(SearchFilters{}))
	assert.True(t, store.useStatRecords(SearchFilters{
		Source:           DashboardSourceProxy,
		GuardrailActions: []string{GuardrailMatchActionRedacted},
	}))

	allStats, err := store.GetStats(ctx, SearchFilters{})
	require.NoError(t, err)
	assert.Equal(t, int64(3), allStats.TotalRequests)

	for _, tc := range []struct {
		name    string
		filters SearchFilters
	}{
		{"guardrail_actions", SearchFilters{GuardrailActions: []string{GuardrailMatchActionRedacted}}},
		{"guardrail_rule_ids", SearchFilters{GuardrailRuleIDs: []string{"42"}}},
		{"guardrail_profile_ids", SearchFilters{GuardrailProfileIDs: []string{"7"}}},
		{"guardrail_phases", SearchFilters{GuardrailPhases: []string{"output"}}},
		{"safeguard_classifier_only", SearchFilters{SafeguardClassifierOnly: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.False(t, store.useStatRecords(tc.filters))
			stats, err := store.GetStats(ctx, tc.filters)
			require.NoError(t, err)
			assert.Equal(t, int64(1), stats.TotalRequests)
		})
	}
}
