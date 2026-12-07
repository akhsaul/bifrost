package handlers

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/maximhq/bifrost/plugins/logging"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

func newSourceCtx(query string) *fasthttp.RequestCtx {
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.SetRequestURI("/api/logs/stats?" + query)
	return ctx
}

func TestParseDashboardSource(t *testing.T) {
	cases := map[string]dashboardSource{
		"":               dashboardSourceGeneral,
		"source=":        dashboardSourceGeneral,
		"source=all":     dashboardSourceAll,
		"source=proxy":   dashboardSourceProxy,
		"source=general": dashboardSourceGeneral,
	}
	for query, want := range cases {
		got, ok := parseDashboardSource(newSourceCtx(query))
		if !ok || got != want {
			t.Errorf("query %q: got (%q, %v), want (%q, true)", query, got, ok, want)
		}
	}

	ctx := newSourceCtx("source=bogus")
	if _, ok := parseDashboardSource(ctx); ok {
		t.Fatal("expected invalid source to be rejected")
	}
	if code := ctx.Response.StatusCode(); code != fasthttp.StatusBadRequest {
		t.Fatalf("invalid source status = %d, want 400", code)
	}
}

func TestParseFlexibleTimestamp(t *testing.T) {
	ts, err := parseFlexibleTimestamp("2026-06-01T12:34:56.789Z")
	require.NoError(t, err)
	require.NotNil(t, ts)
	assert.Equal(t, int64(1780317296), ts.Unix())

	secTS, err := parseFlexibleTimestamp("1700000000")
	require.NoError(t, err)
	assert.Equal(t, time.Unix(1700000000, 0).UTC(), *secTS)

	msTS, err := parseFlexibleTimestamp("1700000000123")
	require.NoError(t, err)
	assert.Equal(t, time.UnixMilli(1700000000123).UTC(), *msTS)

	nilTS, err := parseFlexibleTimestamp("   ")
	require.NoError(t, err)
	assert.Nil(t, nilTS)

	_, err = parseFlexibleTimestamp("not-a-timestamp")
	require.Error(t, err)
}

// storeBackedSourceManager bridges LoggingHandler's LogManager surface directly
// to a real logstore.LogStore for end-to-end unified source HTTP handler tests.
type storeBackedSourceManager struct {
	logging.LogManager
	store logstore.LogStore
}

func safeSourceCtx(ctx context.Context) context.Context {
	source := logstore.DashboardSourceFromContext(ctx)
	if rc, ok := ctx.(*fasthttp.RequestCtx); ok && rc.Conn() == nil {
		return context.Background()
	}
	if source != "" {
		return logstore.WithDashboardSource(context.Background(), source)
	}
	return ctx
}

func (m storeBackedSourceManager) Search(ctx context.Context, filters *logstore.SearchFilters, pagination *logstore.PaginationOptions) (*logstore.SearchResult, error) {
	return m.store.SearchLogs(safeSourceCtx(ctx), *filters, *pagination)
}

func (m storeBackedSourceManager) GetStats(ctx context.Context, filters *logstore.SearchFilters) (*logstore.SearchStats, error) {
	return m.store.GetStats(safeSourceCtx(ctx), *filters)
}

func (m storeBackedSourceManager) GetHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64) (*logstore.HistogramResult, error) {
	return m.store.GetHistogram(safeSourceCtx(ctx), *filters, bucket)
}

func (m storeBackedSourceManager) GetTokenHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64) (*logstore.TokenHistogramResult, error) {
	return m.store.GetTokenHistogram(safeSourceCtx(ctx), *filters, bucket)
}

func (m storeBackedSourceManager) GetCostHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64) (*logstore.CostHistogramResult, error) {
	return m.store.GetCostHistogram(safeSourceCtx(ctx), *filters, bucket)
}

func (m storeBackedSourceManager) GetModelHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64) (*logstore.ModelHistogramResult, error) {
	return m.store.GetModelHistogram(safeSourceCtx(ctx), *filters, bucket)
}

func (m storeBackedSourceManager) GetLatencyHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64) (*logstore.LatencyHistogramResult, error) {
	return m.store.GetLatencyHistogram(safeSourceCtx(ctx), *filters, bucket)
}

func (m storeBackedSourceManager) GetThroughputHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64) (*logstore.ThroughputHistogramResult, error) {
	return m.store.GetThroughputHistogram(safeSourceCtx(ctx), *filters, bucket)
}

func (m storeBackedSourceManager) GetProviderCostHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64) (*logstore.ProviderCostHistogramResult, error) {
	return m.store.GetProviderCostHistogram(safeSourceCtx(ctx), *filters, bucket)
}

func (m storeBackedSourceManager) GetProviderTokenHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64) (*logstore.ProviderTokenHistogramResult, error) {
	return m.store.GetProviderTokenHistogram(safeSourceCtx(ctx), *filters, bucket)
}

func (m storeBackedSourceManager) GetProviderLatencyHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64) (*logstore.ProviderLatencyHistogramResult, error) {
	return m.store.GetProviderLatencyHistogram(safeSourceCtx(ctx), *filters, bucket)
}

func (m storeBackedSourceManager) GetProviderThroughputHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64) (*logstore.ProviderThroughputHistogramResult, error) {
	return m.store.GetProviderThroughputHistogram(safeSourceCtx(ctx), *filters, bucket)
}

func (m storeBackedSourceManager) GetDimensionCostHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64, dim logstore.HistogramDimension) (*logstore.DimensionCostHistogramResult, error) {
	return m.store.GetDimensionCostHistogram(safeSourceCtx(ctx), *filters, bucket, dim)
}

func (m storeBackedSourceManager) GetDimensionTokenHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64, dim logstore.HistogramDimension) (*logstore.DimensionTokenHistogramResult, error) {
	return m.store.GetDimensionTokenHistogram(safeSourceCtx(ctx), *filters, bucket, dim)
}

func (m storeBackedSourceManager) GetDimensionLatencyHistogram(ctx context.Context, filters *logstore.SearchFilters, bucket int64, dim logstore.HistogramDimension) (*logstore.DimensionLatencyHistogramResult, error) {
	return m.store.GetDimensionLatencyHistogram(safeSourceCtx(ctx), *filters, bucket, dim)
}

func (m storeBackedSourceManager) GetModelRankings(ctx context.Context, filters *logstore.SearchFilters) (*logstore.ModelRankingResult, error) {
	return m.store.GetModelRankings(safeSourceCtx(ctx), *filters)
}

func (m storeBackedSourceManager) GetDimensionRankings(ctx context.Context, filters *logstore.SearchFilters, dim logstore.RankingDimension) (*logstore.DimensionRankingResult, error) {
	return m.store.GetDimensionRankings(safeSourceCtx(ctx), *filters, dim)
}

func (m storeBackedSourceManager) GetAvailableProviders(ctx context.Context, limit int, query string) ([]string, error) {
	return m.store.GetDistinctProviders(safeSourceCtx(ctx), limit, query)
}

func (m storeBackedSourceManager) GetAvailableModels(ctx context.Context, limit int, query string) ([]string, error) {
	return m.store.GetDistinctModels(safeSourceCtx(ctx), limit, query)
}

func newSourceHandler(t *testing.T) (*LoggingHandler, time.Time) {
	t.Helper()
	ctx := context.Background()
	store, err := logstore.NewLogStore(ctx, &logstore.Config{
		Enabled: true,
		Type:    logstore.LogStoreTypeSQLite,
		Config:  &logstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "logs.db")},
	}, bifrost.NewDefaultLogger(schemas.LogLevelError))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close(ctx) })

	now := time.Now().UTC().Truncate(time.Second)
	genLat := 20.0
	genCost := 1.5
	require.NoError(t, store.BatchCreateIfNotExists(ctx, []*logstore.Log{
		{
			ID:               "gen-1",
			Timestamp:        now.Add(-10 * time.Minute),
			Object:           string(schemas.ChatCompletionRequest),
			Provider:         "openai",
			Model:            "gpt-4o",
			Status:           "success",
			Latency:          &genLat,
			PromptTokens:     40,
			CompletionTokens: 60,
			TotalTokens:      100,
			Cost:             &genCost,
		},
	}))

	proxyLat := 10.0
	proxyCost := 0.25
	ignoredCost := 99.0
	vkID := "vk-proxy"
	vkName := "Proxy VK"
	_, err = store.BatchCreateProxyLogsIfNotExists(ctx, []*logstore.ProxyLog{
		{
			ID: "p-stream-1", Timestamp: now.Add(-5 * time.Minute), ProxyScope: "antigravity", EntryChannel: "inference",
			EndpointPath: "/v1internal:streamGenerateContent", ObjectType: string(schemas.ChatCompletionStreamRequest),
			HTTPMethod: "POST", TargetDomain: "daily-cloudcode-pa.googleapis.com", Disposition: "routed",
			Status: "success", StatusCode: 200, Latency: &proxyLat, Provider: "zed", Model: "gpt-5-nano",
			PromptTokens: 10, CompletionTokens: 20, TotalTokens: 30, Cost: &proxyCost,
			VirtualKeyID: &vkID, VirtualKeyName: &vkName,
		},
		{
			ID: "p-stream-2", Timestamp: now.Add(-4 * time.Minute), ProxyScope: "antigravity", EntryChannel: "inference",
			EndpointPath: "/v1internal:streamGenerateContent", ObjectType: string(schemas.ChatCompletionStreamRequest),
			HTTPMethod: "POST", TargetDomain: "daily-cloudcode-pa.googleapis.com", Disposition: "routed",
			Status: "error", StatusCode: 500, Latency: &proxyLat, Provider: "zed", Model: "gpt-5-nano",
			VirtualKeyID: &vkID, VirtualKeyName: &vkName,
		},
		{
			// Must be excluded from proxy dashboard stats: forward_proxy / non-streamGenerateContent.
			ID: "p-forward-ignored", Timestamp: now.Add(-3 * time.Minute), ProxyScope: "antigravity", EntryChannel: "forward_proxy",
			EndpointPath: "/v1/telemetry", HTTPMethod: "CONNECT", TargetDomain: "play.googleapis.com:443", Disposition: "tunneled",
			Status: "success", StatusCode: 200, Provider: "ignored-provider", Model: "ignored-model", Cost: &ignoredCost,
		},
		{
			// Must be excluded from proxy dashboard stats: IsPassthrough=true.
			ID: "p-passthrough-ignored", Timestamp: now.Add(-2 * time.Minute), ProxyScope: "antigravity", EntryChannel: "inference",
			EndpointPath: "/v1internal:streamGenerateContent", IsPassthrough: true, HTTPMethod: "POST",
			TargetDomain: "daily-cloudcode-pa.googleapis.com", Disposition: "passthrough",
			Status: "success", StatusCode: 200, Provider: "ignored-passthrough", Model: "ignored-pt-model", Cost: &ignoredCost,
		},
	})
	require.NoError(t, err)

	return &LoggingHandler{
		config:     &lib.Config{LogsStore: store},
		logManager: storeBackedSourceManager{store: store},
	}, now
}

func getSource(t *testing.T, handle func(*fasthttp.RequestCtx), uri string, into any) {
	t.Helper()
	var rc fasthttp.RequestCtx
	rc.Request.Header.SetMethod(fasthttp.MethodGet)
	rc.Request.SetRequestURI(uri)
	handle(&rc)
	require.Equal(t, fasthttp.StatusOK, rc.Response.StatusCode(), string(rc.Response.Body()))
	require.NoError(t, sonic.Unmarshal(rc.Response.Body(), into))
}

func TestLogsStatsBySourceUnified(t *testing.T) {
	h, _ := newSourceHandler(t)
	const window = "period=1h"

	t.Run("default and general read general rows only", func(t *testing.T) {
		for _, uri := range []string{"/api/logs/stats?" + window, "/api/logs/stats?source=general&" + window} {
			var got LogStatsResponse
			getSource(t, h.getLogsStats, uri, &got)
			assert.Equal(t, int64(1), got.TotalRequests, uri)
			assert.Equal(t, int64(100), got.TotalTokens, uri)
			assert.InDelta(t, 1.5, got.TotalCost, 1e-9, uri)
		}
	})

	t.Run("proxy reads antigravity streamGenerate inference rows only", func(t *testing.T) {
		var got LogStatsResponse
		getSource(t, h.getLogsStats, "/api/logs/stats?source=proxy&"+window, &got)
		assert.Equal(t, int64(2), got.TotalRequests)
		assert.InDelta(t, 50, got.SuccessRate, 1e-9)
		assert.Equal(t, int64(30), got.TotalTokens)
		assert.InDelta(t, 0.25, got.TotalCost, 1e-9)
	})

	t.Run("all returns unified single payload combining general and proxy inference", func(t *testing.T) {
		var raw map[string]any
		getSource(t, h.getLogsStats, "/api/logs/stats?source=all&compare_to_previous=true&"+window, &raw)
		assert.NotContains(t, raw, "general", "source=all must return flat unified payload, never {general, proxy}")
		assert.NotContains(t, raw, "proxy", "source=all must return flat unified payload, never {general, proxy}")

		var got LogStatsResponse
		getSource(t, h.getLogsStats, "/api/logs/stats?source=all&compare_to_previous=true&"+window, &got)
		assert.Equal(t, int64(3), got.TotalRequests)
		assert.Equal(t, int64(130), got.TotalTokens)
		assert.InDelta(t, 1.75, got.TotalCost, 1e-9)
		assert.True(t, got.HasPreviousPeriod)
		require.NotNil(t, got.Previous)
	})
}

func TestHistogramAndRankingsUnifiedBySource(t *testing.T) {
	h, _ := newSourceHandler(t)

	var hist logstore.HistogramResult
	getSource(t, h.getLogsHistogram, "/api/logs/histogram?source=all&period=1h", &hist)
	var total int64
	for _, b := range hist.Buckets {
		total += b.Count
	}
	assert.Equal(t, int64(3), total)

	var rankings logstore.ModelRankingResult
	getSource(t, h.getModelRankings, "/api/logs/rankings?source=proxy&period=1h", &rankings)
	require.Len(t, rankings.Rankings, 1)
	assert.Equal(t, "gpt-5-nano", rankings.Rankings[0].Model)
	assert.Equal(t, int64(2), rankings.Rankings[0].TotalRequests)

	var vkRankings logstore.DimensionRankingResult
	getSource(t, h.getDimensionRankings, "/api/logs/rankings/by-dimension?source=proxy&dimension=virtual_key&period=1h", &vkRankings)
	require.Len(t, vkRankings.Rankings, 1)
	assert.Equal(t, "vk-proxy", vkRankings.Rankings[0].ID)
	assert.Equal(t, int64(2), vkRankings.Rankings[0].TotalRequests)
}

func TestFilterDataProvidersBySource(t *testing.T) {
	h, _ := newSourceHandler(t)

	var proxyFD struct {
		Providers []string `json:"providers"`
	}
	getSource(t, h.getAvailableFilterData, "/api/logs/filterdata?source=proxy&dimensions=providers", &proxyFD)
	assert.Equal(t, []string{"zed"}, proxyFD.Providers)

	var allFD struct {
		Providers []string `json:"providers"`
	}
	getSource(t, h.getAvailableFilterData, "/api/logs/filterdata?source=all&dimensions=providers", &allFD)
	assert.Equal(t, []string{"openai", "zed"}, allFD.Providers)
}

func TestTimestampParsingUnifiedAndStrict(t *testing.T) {
	h, now := newSourceHandler(t)
	startUnix := strconv.FormatInt(now.Add(-20*time.Minute).Unix(), 10)
	endMillis := strconv.FormatInt(now.Add(1*time.Minute).UnixMilli(), 10)

	var stats LogStatsResponse
	getSource(t, h.getLogsStats, fmt.Sprintf("/api/logs/stats?source=all&start_time=%s&end_time=%s", startUnix, endMillis), &stats)
	assert.Equal(t, int64(3), stats.TotalRequests)

	for _, endpoint := range []struct {
		uri     string
		handler func(*fasthttp.RequestCtx)
	}{
		{"/api/logs/stats?start_time=not-a-date", h.getLogsStats},
		{"/api/logs/histogram?end_time=not-a-date", h.getLogsHistogram},
		{"/api/logs?start_time=not-a-date", h.getLogs},
	} {
		var rc fasthttp.RequestCtx
		rc.Request.Header.SetMethod(fasthttp.MethodGet)
		rc.Request.SetRequestURI(endpoint.uri)
		endpoint.handler(&rc)
		assert.Equal(t, fasthttp.StatusBadRequest, rc.Response.StatusCode(), endpoint.uri)
	}
}
