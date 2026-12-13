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

func newTestProxyLogStore(t *testing.T) LogStore {
	t.Helper()
	store, err := NewLogStore(context.Background(), &Config{
		Enabled: true,
		Type:    LogStoreTypeSQLite,
		Config:  &SQLiteConfig{Path: filepath.Join(t.TempDir(), "proxy-logs.db")},
	}, testLogger{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close(context.Background()) })
	return store
}

func TestProxyLogs_MigrationInsertSearchStatsAndRetention(t *testing.T) {
	ctx := context.Background()
	store := newTestProxyLogStore(t)

	has, err := store.HasProxyLogs(ctx)
	require.NoError(t, err)
	assert.False(t, has)

	now := time.Now().UTC().Truncate(time.Millisecond)
	old := now.Add(-10 * 24 * time.Hour)

	entries := []*ProxyLog{
		{
			ID:                    "proxy-1",
			Timestamp:             now.Add(-2 * time.Minute),
			ProxyScope:            "antigravity",
			EntryChannel:          "inference",
			HTTPMethod:            "POST",
			TargetDomain:          "daily-cloudcode-pa.googleapis.com",
			EndpointPath:          "/v1internal:generateContent",
			Disposition:           "routed",
			Status:                "success",
			StatusCode:            200,
			Latency:               schemas.Ptr(42.5),
			BytesIn:               128,
			BytesOut:              512,
			Provider:              "zed",
			Model:                 "gpt-5-nano",
			MatchedRuleID:         schemas.Ptr("rule-1"),
			MatchedRuleName:       schemas.Ptr("Route to Zed"),
			LinkedLogID:           schemas.Ptr("llm-req-1"),
			RequestHeadersParsed:  map[string]string{"user-agent": "antigravity/2.1.1"},
			OutgoingHeadersParsed: map[string]string{"content-type": "application/json"},
			RequestBody:           schemas.Ptr(`{"model":"gemini-2.5-flash"}`),
			ResponseBody:          schemas.Ptr(`{"candidates":[]}`),
		},
		{
			ID:             "proxy-2",
			Timestamp:      now.Add(-1 * time.Minute),
			ProxyScope:     "antigravity",
			EntryChannel:   "forward_proxy",
			HTTPMethod:     "CONNECT",
			TargetDomain:   "play.googleapis.com:443",
			EndpointPath:   "",
			Disposition:    "blocked",
			Status:         "blocked",
			StatusCode:     403,
			Latency:        schemas.Ptr(0.5),
			BlockRuleID:    schemas.Ptr("block-1"),
			BlockRuleName:  schemas.Ptr("Block Play Telemetry"),
			BlockAction:    schemas.Ptr("refuse_tunnel"),
			ErrorMessage:   schemas.Ptr("blocked by proxy block rule"),
		},
		{
			ID:           "proxy-old",
			Timestamp:    old,
			ProxyScope:   "antigravity",
			EntryChannel: "passthrough",
			HTTPMethod:   "POST",
			TargetDomain: "daily-cloudcode-pa.googleapis.com",
			EndpointPath: "/v1internal:fetchUserInfo",
			Disposition:  "passthrough",
			Status:       "success",
			StatusCode:   200,
			Latency:      schemas.Ptr(15.0),
			BytesIn:      10,
			BytesOut:     20,
		},
	}

	inserted, err := store.BatchCreateProxyLogsIfNotExists(ctx, entries)
	require.NoError(t, err)
	assert.Len(t, inserted, 3)

	// Duplicate ID insertion is a no-op
	insertedDup, err := store.BatchCreateProxyLogsIfNotExists(ctx, entries[:1])
	require.NoError(t, err)
	assert.Empty(t, insertedDup)

	has, err = store.HasProxyLogs(ctx)
	require.NoError(t, err)
	assert.True(t, has)

	// FindProxyLog deserializes headers
	found, err := store.FindProxyLog(ctx, "proxy-1")
	require.NoError(t, err)
	assert.Equal(t, "antigravity/2.1.1", found.RequestHeadersParsed["user-agent"])
	assert.Equal(t, "application/json", found.OutgoingHeadersParsed["content-type"])
	assert.Equal(t, "llm-req-1", *found.LinkedLogID)

	_, err = store.FindProxyLog(ctx, "nonexistent")
	require.ErrorIs(t, err, ErrNotFound)

	// Search with filters
	res, err := store.SearchProxyLogs(ctx, ProxyLogFilters{
		Status: []string{"blocked"},
	}, PaginationOptions{Limit: 25, Offset: 0})
	require.NoError(t, err)
	require.Len(t, res.Logs, 1)
	assert.Equal(t, "proxy-2", res.Logs[0].ID)

	resSearch, err := store.SearchProxyLogs(ctx, ProxyLogFilters{
		Search: "fetchUserInfo",
	}, PaginationOptions{Limit: 25, Offset: 0})
	require.NoError(t, err)
	require.Len(t, resSearch.Logs, 1)
	assert.Equal(t, "proxy-old", resSearch.Logs[0].ID)

	// Stats
	stats, err := store.GetProxyLogStats(ctx, ProxyLogFilters{ProxyScope: "antigravity"})
	require.NoError(t, err)
	assert.Equal(t, int64(3), stats.TotalRequests)
	assert.Equal(t, int64(2), stats.SuccessCount)
	assert.Equal(t, int64(1), stats.BlockedCount)
	assert.Equal(t, int64(1), stats.RoutedCount)
	assert.Equal(t, int64(1), stats.PassthroughCount)
	assert.Equal(t, int64(670), stats.TotalBytes)

	// Filter data
	fd, err := store.GetProxyLogFilterData(ctx, nil, 0, "")
	require.NoError(t, err)
	assert.Contains(t, fd.TargetDomains, "play.googleapis.com:443")
	assert.Contains(t, fd.HTTPMethods, "CONNECT")
	assert.Contains(t, fd.EntryChannels, "forward_proxy")
	assert.Contains(t, fd.Dispositions, "blocked")
	assert.Len(t, fd.BlockRules, 1)
	assert.Len(t, fd.MatchedRules, 1)

	// Retention batch deletion
	deleted, err := store.DeleteProxyLogsBatch(ctx, now.Add(-24*time.Hour), 100)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)

	_, err = store.FindProxyLog(ctx, "proxy-old")
	require.ErrorIs(t, err, ErrNotFound)

	// Manual DeleteProxyLogs
	require.NoError(t, store.DeleteProxyLogs(ctx, []string{"proxy-2"}))
	_, err = store.FindProxyLog(ctx, "proxy-2")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestProxyLogsParityAndDualRetention(t *testing.T) {
	ctx := context.Background()
	store := newTestProxyLogStore(t)

	now := time.Now().UTC().Truncate(time.Second)
	parentID := "ag-root-1"
	childID := "ag-child-1"
	streamOldID := "ag-stream-old"
	nonStreamOldID := "ag-nonstream-old"
	billingID := "ag-billing-1"

	rootCost := 0.25
	childCost := 0.15
	rootLatency := 250.0
	childLatency := 120.0
	oldLatency := 80.0

	entries := []*ProxyLog{
		{
			ID:                     parentID,
			Timestamp:              now.Add(-2 * time.Minute),
			CreatedAt:              now.Add(-2 * time.Minute),
			ProxyScope:             "antigravity",
			EntryChannel:           "inference",
			HTTPMethod:             "POST",
			TargetDomain:           "daily-cloudcode-pa.googleapis.com",
			EndpointPath:           "/v1internal:generateContent",
			Disposition:            "routed",
			Status:                 "error",
			StatusCode:             502,
			Latency:                &rootLatency,
			Provider:               "anthropic",
			Model:                  "claude-sonnet-4-5",
			ObjectType:             "responses",
			ContentSummary:         "alpha fallback chain root",
			PromptTokens:           60,
			CompletionTokens:       40,
			TotalTokens:            100,
			Cost:                   &rootCost,
			Metadata:               `{"env":"prod"}`,
			IsLargePayloadRequest:  false,
			IsLargePayloadResponse: false,
		},
		{
			ID:               childID,
			ParentRequestID:  &parentID,
			FallbackIndex:    1,
			Timestamp:        now.Add(-90 * time.Second),
			CreatedAt:        now.Add(-90 * time.Second),
			ProxyScope:       "antigravity",
			EntryChannel:     "inference",
			HTTPMethod:       "POST",
			TargetDomain:     "daily-cloudcode-pa.googleapis.com",
			EndpointPath:     "/v1internal:generateContent",
			Disposition:      "routed",
			Status:           "success",
			StatusCode:       200,
			Latency:          &childLatency,
			Provider:         "openai",
			Model:            "gpt-4o",
			ObjectType:       "responses",
			ContentSummary:   "fallback child succeeded",
			PromptTokens:     120,
			CompletionTokens: 80,
			TotalTokens:      200,
			Cost:             &childCost,
		},
		{
			ID:           streamOldID,
			Timestamp:    now.AddDate(0, 0, -5),
			CreatedAt:    now.AddDate(0, 0, -5),
			ProxyScope:   "antigravity",
			EntryChannel: "inference",
			HTTPMethod:   "POST",
			TargetDomain: "daily-cloudcode-pa.googleapis.com",
			EndpointPath: "/v1internal:streamGenerateContent",
			Disposition:  "routed",
			Status:       "success",
			StatusCode:   200,
			Latency:      &oldLatency,
			Provider:     "antigravity",
			Model:        "gemini-2.5-flash",
			ObjectType:   "responses_stream",
		},
		{
			ID:           nonStreamOldID,
			Timestamp:    now.AddDate(0, 0, -5),
			CreatedAt:    now.AddDate(0, 0, -5),
			ProxyScope:   "antigravity",
			EntryChannel: "inference",
			HTTPMethod:   "POST",
			TargetDomain: "daily-cloudcode-pa.googleapis.com",
			EndpointPath: "/v1internal:generateContent",
			Disposition:  "routed",
			Status:       "success",
			StatusCode:   200,
			Latency:      &oldLatency,
			Provider:     "antigravity",
			Model:        "gemini-2.5-flash",
			ObjectType:   "responses",
		},
		{
			ID:               billingID,
			Timestamp:        now.Add(-1 * time.Minute),
			CreatedAt:        now.Add(-1 * time.Minute),
			ProxyScope:       "antigravity",
			EntryChannel:     "inference",
			HTTPMethod:       "POST",
			TargetDomain:     "daily-cloudcode-pa.googleapis.com",
			EndpointPath:     "/v1internal:streamGenerateContent",
			Disposition:      "routed",
			Status:           "success",
			StatusCode:       200,
			Provider:         "antigravity",
			Model:            "gemini-2.5-flash",
			ObjectType:       "responses_stream",
			PromptTokens:     10,
			CompletionTokens: 5,
			TotalTokens:      15,
		},
	}

	inserted, err := store.BatchCreateProxyLogsIfNotExists(ctx, entries)
	require.NoError(t, err)
	require.Len(t, inserted, len(entries))

	// 1. RootsOnly + child aggregation & metadata/content filtering.
	grouped, err := store.SearchProxyLogs(ctx, ProxyLogFilters{
		ProxyScope:      "antigravity",
		RootsOnly:       true,
		MetadataFilters: map[string][]string{"env": {"prod"}},
	}, PaginationOptions{Limit: 10, SortBy: "tokens", Order: "desc"})
	require.NoError(t, err)
	require.Len(t, grouped.Logs, 1)
	assert.Equal(t, parentID, grouped.Logs[0].ID)
	assert.Equal(t, 1, grouped.Logs[0].ChildCount)
	assert.Equal(t, 200, grouped.Logs[0].ChildrenTokens)
	assert.InDelta(t, 0.15, grouped.Logs[0].ChildrenCost, 0.0001)

	// 2. ContentSearch & exact RequestID ignoring narrow future window.
	futureStart := now.Add(24 * time.Hour)
	futureEnd := now.Add(48 * time.Hour)
	byID, err := store.SearchProxyLogs(ctx, ProxyLogFilters{
		RequestID: streamOldID,
		StartTime: &futureStart,
		EndTime:   &futureEnd,
	}, PaginationOptions{Limit: 10})
	require.NoError(t, err)
	require.Len(t, byID.Logs, 1)
	assert.Equal(t, streamOldID, byID.Logs[0].ID)

	byContent, err := store.SearchProxyLogs(ctx, ProxyLogFilters{ContentSearch: "fallback chain root"}, PaginationOptions{Limit: 10})
	require.NoError(t, err)
	require.Len(t, byContent.Logs, 1)
	assert.Equal(t, parentID, byContent.Logs[0].ID)

	// 3. Stats & FilterData parity facets.
	stats, err := store.GetProxyLogStats(ctx, ProxyLogFilters{ProxyScope: "antigravity"})
	require.NoError(t, err)
	assert.Greater(t, stats.TotalCost, 0.0)
	assert.Greater(t, stats.TotalTokens, int64(0))

	fd, err := store.GetProxyLogFilterData(ctx, nil, 0, "")
	require.NoError(t, err)
	assert.Contains(t, fd.Providers, "anthropic")
	assert.Contains(t, fd.Models, "claude-sonnet-4-5")

	// 4. All four histograms & waterfall trace.
	filterRange := ProxyLogFilters{ProxyScope: "antigravity"}
	volHist, err := store.GetProxyLogsHistogram(ctx, filterRange, 300)
	require.NoError(t, err)
	assert.NotEmpty(t, volHist.Buckets)

	tokHist, err := store.GetProxyLogsTokenHistogram(ctx, filterRange, 300)
	require.NoError(t, err)
	assert.NotEmpty(t, tokHist.Buckets)

	costHist, err := store.GetProxyLogsCostHistogram(ctx, filterRange, 300)
	require.NoError(t, err)
	assert.NotEmpty(t, costHist.Buckets)

	latHist, err := store.GetProxyLogsLatencyHistogram(ctx, filterRange, 300)
	require.NoError(t, err)
	assert.NotEmpty(t, latHist.Buckets)

	traceRes, err := store.GetProxyLogTrace(ctx, childID)
	require.NoError(t, err)
	require.NotNil(t, traceRes)
	require.NotNil(t, traceRes.Root)
	assert.Equal(t, parentID, traceRes.Root.ID)
	assert.NotEmpty(t, traceRes.Attempts)

	// 5. UpdateProxyLog & SearchProxyLogsForBilling.
	billingRes, err := store.SearchProxyLogsForBilling(ctx, ProxyLogFilters{MissingCostOnly: true}, PaginationOptions{Limit: 10})
	require.NoError(t, err)
	var billingIDs []string
	for _, b := range billingRes.Logs {
		billingIDs = append(billingIDs, b.ID)
	}
	assert.Contains(t, billingIDs, billingID)
	require.NoError(t, store.UpdateProxyLog(ctx, billingID, map[string]any{"cost": 0.05}))
	updatedBilling, err := store.FindProxyLog(ctx, billingID)
	require.NoError(t, err)
	require.NotNil(t, updatedBilling.Cost)
	assert.InDelta(t, 0.05, *updatedBilling.Cost, 0.0001)

	// 6. Dual independent batch deletion: shorter streamGenerate cutoff only deletes streamGenerate rows;
	// shorter non-streamGenerate cutoff only deletes non-streamGenerate rows.
	deletedStream, err := store.DeleteProxyLogsStreamGenerateBatch(ctx, now.AddDate(0, 0, -3), 100)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deletedStream)
	_, err = store.FindProxyLog(ctx, streamOldID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = store.FindProxyLog(ctx, nonStreamOldID)
	require.NoError(t, err, "streamGenerate retention sweep must not delete non-streamGenerate logs")

	deletedNonStream, err := store.DeleteProxyLogsNonStreamGenerateBatch(ctx, now.AddDate(0, 0, -3), 100)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deletedNonStream)
	_, err = store.FindProxyLog(ctx, nonStreamOldID)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestProxyLogFilterData_QueryCutoffAndOmitempty(t *testing.T) {
	ctx := context.Background()
	store := newTestProxyLogStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	recent := now.Add(-2 * time.Hour)
	stale := now.AddDate(0, 0, -(defaultFilterDataCutoffDays + 5))

	metaRecent := `{"env":"staging","bifrost_alb_attempt":"1","isAsyncRequest":"true","region":"eu-west"}`
	metaStale := `{"env":"ancient-only"}`

	_, err := store.BatchCreateProxyLogsIfNotExists(ctx, []*ProxyLog{
		{
			ID: "fd-recent-1", Timestamp: recent, ProxyScope: "antigravity", EntryChannel: "inference",
			HTTPMethod: "POST", TargetDomain: "api.recent-alpha.com", Disposition: "routed", Status: "success", StatusCode: 200,
			Provider: "anthropic", Model: "claude-sonnet-4-5", ToolCallNames: []string{"lookup_weather", "search_docs"}, Metadata: metaRecent,
		},
		{
			ID: "fd-stale-1", Timestamp: stale, ProxyScope: "antigravity", EntryChannel: "inference",
			HTTPMethod: "POST", TargetDomain: "api.stale-omega.com", Disposition: "routed", Status: "success", StatusCode: 200,
			Provider: "stale-prov", Model: "stale-model", Metadata: metaStale,
		},
	})
	require.NoError(t, err)

	fd, err := store.GetProxyLogFilterData(ctx, []string{"target_domains", "tool_call_names", "metadata_keys"}, 1000, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"api.recent-alpha.com"}, fd.TargetDomains, "30-day cutoff must exclude stale domains")
	assert.Equal(t, []string{"lookup_weather", "search_docs"}, fd.ToolCallNames)
	assert.Contains(t, fd.MetadataKeys, "env")
	assert.NotContains(t, fd.MetadataKeys, "bifrost_alb_attempt", "system metadata keys must be excluded")
	assert.NotContains(t, fd.MetadataKeys, "isAsyncRequest", "system metadata keys must be excluded")
	assert.Nil(t, fd.HTTPMethods, "unrequested dimensions must remain nil so omitempty drops them")

	qTool, err := store.GetProxyLogFilterData(ctx, []string{"tool_call_names"}, 1000, "weather")
	require.NoError(t, err)
	assert.Equal(t, []string{"lookup_weather"}, qTool.ToolCallNames)

	qMeta, err := store.GetProxyLogFilterData(ctx, []string{"metadata_keys"}, 1000, "eu-w")
	require.NoError(t, err)
	assert.Equal(t, []string{"eu-west"}, qMeta.MetadataKeys["region"])
	assert.NotContains(t, qMeta.MetadataKeys, "env")
}

func TestSearchProxyLogs_OmitsPayloadsUntilFindProxyLog(t *testing.T) {
	ctx := context.Background()
	store := newTestProxyLogStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	reqBody := `{"contents":[{"role":"user","parts":[{"text":"heavy request body"}]}]}`
	respBody := `{"candidates":[{"content":{"parts":[{"text":"heavy response body"}]}}]}`
	_, err := store.BatchCreateProxyLogsIfNotExists(ctx, []*ProxyLog{
		{
			ID:                    "list-vs-detail-1",
			Timestamp:             now,
			ProxyScope:            "antigravity",
			EntryChannel:          "inference",
			HTTPMethod:            "POST",
			TargetDomain:          "daily-cloudcode-pa.googleapis.com",
			EndpointPath:          "/v1internal:streamGenerateContent",
			Disposition:           "routed",
			Status:                "success",
			StatusCode:            200,
			Provider:              "antigravity",
			Model:                 "gemini-3-pro",
			RequestHeadersParsed:  map[string]string{"User-Agent": "antigravity/cli/1.5.30"},
			OutgoingHeadersParsed: map[string]string{"Content-Type": "application/json"},
			RequestBody:           &reqBody,
			ResponseBody:          &respBody,
			RawRequest:            reqBody,
			RawResponse:           respBody,
			ParamsParsed:          map[string]any{"temperature": 0.5},
			ToolsParsed:           []schemas.ChatTool{{Type: schemas.ChatToolTypeFunction, Function: &schemas.ChatToolFunction{Name: "read_file"}}},
			TokenUsageParsed:      &schemas.BifrostLLMUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
		},
	})
	require.NoError(t, err)

	listRes, err := store.SearchProxyLogs(ctx, ProxyLogFilters{ProxyScope: "antigravity"}, PaginationOptions{Limit: 10})
	require.NoError(t, err)
	require.Len(t, listRes.Logs, 1)

	item := listRes.Logs[0]
	assert.Equal(t, "list-vs-detail-1", item.ID)
	assert.Equal(t, "gemini-3-pro", item.Model)
	require.NotNil(t, item.TokenUsageParsed)
	assert.Equal(t, 15, item.TokenUsageParsed.TotalTokens)
	assert.Nil(t, item.RequestBody, "list projection must omit request_body")
	assert.Nil(t, item.ResponseBody, "list projection must omit response_body")
	assert.Empty(t, item.RawRequest, "list projection must omit raw_request")
	assert.Empty(t, item.RawResponse, "list projection must omit raw_response")
	assert.Nil(t, item.RequestHeadersParsed, "list projection must omit and skip unmarshaling request_headers")
	assert.Nil(t, item.OutgoingHeadersParsed, "list projection must omit and skip unmarshaling outgoing_headers")
	assert.Nil(t, item.ParamsParsed, "list projection must omit and skip unmarshaling params")
	assert.Nil(t, item.ToolsParsed, "list projection must omit and skip unmarshaling tools")

	detail, err := store.FindProxyLog(ctx, "list-vs-detail-1")
	require.NoError(t, err)
	require.NotNil(t, detail.RequestBody)
	assert.Equal(t, reqBody, *detail.RequestBody)
	require.NotNil(t, detail.ResponseBody)
	assert.Equal(t, respBody, *detail.ResponseBody)
	assert.Equal(t, reqBody, detail.RawRequest)
	assert.Equal(t, "antigravity/cli/1.5.30", detail.RequestHeadersParsed["User-Agent"])
	assert.Equal(t, "application/json", detail.OutgoingHeadersParsed["Content-Type"])
	require.Len(t, detail.ToolsParsed, 1)
	assert.Equal(t, "read_file", detail.ToolsParsed[0].Function.Name)
}
