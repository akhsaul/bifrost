package handlers

import (
	"context"
	"errors"
	"path/filepath"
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

func TestProxyStatsToSearchStats(t *testing.T) {
	got := proxyStatsToSearchStats(&logstore.ProxyLogStats{
		TotalRequests: 4, SuccessCount: 3, AverageLatency: 12.5,
		TotalTokens: 30, PromptTokens: 20, CompletionTokens: 10, TotalCost: 0.5,
	})
	if got.TotalRequests != 4 || got.SuccessRate != 75 || got.UserFacingSuccessRate != 75 || got.UserFacingTotalRequests != 4 {
		t.Errorf("unexpected request figures: %+v", got)
	}
	if got.TotalTokens != 30 || got.PromptTokens != 20 || got.CompletionTokens != 10 || got.TotalCost != 0.5 || got.AverageLatency != 12.5 {
		t.Errorf("unexpected usage figures: %+v", got)
	}
	if empty := proxyStatsToSearchStats(&logstore.ProxyLogStats{}); empty.SuccessRate != 0 {
		t.Errorf("empty stats success rate = %v, want 0", empty.SuccessRate)
	}
	if nilStats := proxyStatsToSearchStats(nil); nilStats == nil || nilStats.TotalRequests != 0 {
		t.Errorf("nil stats must map to a zero value, got %+v", nilStats)
	}
}

func TestServeBySourceGeneralSkipsProxyStore(t *testing.T) {
	h := &LoggingHandler{} // no config: the proxy branch would answer 503 if it ran
	ctx := newSourceCtx("")
	serveBySource(h, ctx, dashboardSourceGeneral, "Histogram",
		func() (*int, error) { v := 7; return &v, nil },
		func(logstore.LogStore, logstore.ProxyLogFilters) (*int, error) {
			t.Fatal("proxy query must not run for source=general")
			return nil, nil
		})
	if code := ctx.Response.StatusCode(); code != fasthttp.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	var got int
	if err := sonic.Unmarshal(ctx.Response.Body(), &got); err != nil || got != 7 {
		t.Fatalf("body = %q (err %v), want 7", ctx.Response.Body(), err)
	}
}

func TestServeBySourceProxyWithoutStoreIs503(t *testing.T) {
	for _, source := range []dashboardSource{dashboardSourceProxy, dashboardSourceAll} {
		ctx := newSourceCtx("")
		serveBySource(&LoggingHandler{}, ctx, source, "Histogram",
			func() (*int, error) { v := 1; return &v, nil },
			func(logstore.LogStore, logstore.ProxyLogFilters) (*int, error) { return nil, nil })
		if code := ctx.Response.StatusCode(); code != fasthttp.StatusServiceUnavailable {
			t.Errorf("source %q: status = %d, want 503", source, code)
		}
	}
}

func TestServeBySourceGeneralErrorIs500(t *testing.T) {
	ctx := newSourceCtx("")
	serveBySource(&LoggingHandler{}, ctx, dashboardSourceGeneral, "Histogram",
		func() (*int, error) { return nil, errors.New("boom") },
		func(logstore.LogStore, logstore.ProxyLogFilters) (*int, error) { return nil, nil })
	if code := ctx.Response.StatusCode(); code != fasthttp.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", code)
	}
}

// generalOnlyManager answers only the general-table calls the source handlers make.
// Embedding the interface keeps every other method nil, so an unexpected call panics.
type generalOnlyManager struct {
	logging.LogManager
	stats     *logstore.SearchStats
	histogram *logstore.HistogramResult
}

func (m generalOnlyManager) GetStats(context.Context, *logstore.SearchFilters) (*logstore.SearchStats, error) {
	return m.stats, nil
}

func (m generalOnlyManager) GetHistogram(context.Context, *logstore.SearchFilters, int64) (*logstore.HistogramResult, error) {
	return m.histogram, nil
}

func newSourceHandler(t *testing.T) *LoggingHandler {
	t.Helper()
	ctx := context.Background()
	store, err := logstore.NewLogStore(ctx, &logstore.Config{
		Enabled: true,
		Type:    logstore.LogStoreTypeSQLite,
		Config:  &logstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "logs.db")},
	}, bifrost.NewDefaultLogger(schemas.LogLevelError))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close(ctx) })

	now := time.Now().UTC()
	latency := 10.0
	cost := 0.25
	_, err = store.BatchCreateProxyLogsIfNotExists(ctx, []*logstore.ProxyLog{
		{
			ID: "p1", Timestamp: now.Add(-5 * time.Minute), ProxyScope: "antigravity", EntryChannel: "inference",
			HTTPMethod: "POST", TargetDomain: "daily-cloudcode-pa.googleapis.com", Disposition: "routed",
			Status: "success", StatusCode: 200, Latency: &latency, Provider: "zed", Model: "gpt-5-nano",
			PromptTokens: 10, CompletionTokens: 20, TotalTokens: 30, Cost: &cost,
		},
		{
			ID: "p2", Timestamp: now.Add(-4 * time.Minute), ProxyScope: "antigravity", EntryChannel: "inference",
			HTTPMethod: "POST", TargetDomain: "daily-cloudcode-pa.googleapis.com", Disposition: "routed",
			Status: "error", StatusCode: 500, Latency: &latency, Provider: "zed", Model: "gpt-5-nano",
		},
	})
	require.NoError(t, err)

	return &LoggingHandler{
		config: &lib.Config{LogsStore: store},
		logManager: generalOnlyManager{
			stats:     &logstore.SearchStats{TotalRequests: 100, TotalCost: 9},
			histogram: &logstore.HistogramResult{BucketSizeSeconds: 300},
		},
	}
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

func TestLogsStatsBySource(t *testing.T) {
	h := newSourceHandler(t)
	const window = "period=1h"

	t.Run("default and general read the logs table only", func(t *testing.T) {
		for _, uri := range []string{"/api/logs/stats?" + window, "/api/logs/stats?source=general&" + window} {
			var got LogStatsResponse
			getSource(t, h.getLogsStats, uri, &got)
			assert.Equal(t, int64(100), got.TotalRequests, uri)
			assert.InDelta(t, 9, got.TotalCost, 1e-9, uri)
		}
	})

	t.Run("proxy reads proxy_logs and maps it to the stats shape", func(t *testing.T) {
		var got LogStatsResponse
		getSource(t, h.getLogsStats, "/api/logs/stats?source=proxy&"+window, &got)
		assert.Equal(t, int64(2), got.TotalRequests)
		assert.InDelta(t, 50, got.SuccessRate, 1e-9)
		assert.Equal(t, int64(30), got.TotalTokens)
		assert.InDelta(t, 0.25, got.TotalCost, 1e-9)
	})

	t.Run("all returns both results under their own keys, never merged", func(t *testing.T) {
		var got struct {
			General LogStatsResponse `json:"general"`
			Proxy   LogStatsResponse `json:"proxy"`
		}
		getSource(t, h.getLogsStats, "/api/logs/stats?source=all&"+window, &got)
		assert.Equal(t, int64(100), got.General.TotalRequests)
		assert.Equal(t, int64(2), got.Proxy.TotalRequests)
	})
}

func TestHistogramBySourceAll(t *testing.T) {
	h := newSourceHandler(t)
	var got struct {
		General *logstore.HistogramResult `json:"general"`
		Proxy   *logstore.HistogramResult `json:"proxy"`
	}
	getSource(t, h.getLogsHistogram, "/api/logs/histogram?source=all&period=1h", &got)
	require.NotNil(t, got.General)
	require.NotNil(t, got.Proxy)
	assert.Equal(t, int64(300), got.General.BucketSizeSeconds)
	var proxyTotal int64
	for _, b := range got.Proxy.Buckets {
		proxyTotal += b.Count
	}
	assert.Equal(t, int64(2), proxyTotal)
}

func TestModelRankingsBySourceProxy(t *testing.T) {
	h := newSourceHandler(t)
	var got logstore.ModelRankingResult
	getSource(t, h.getModelRankings, "/api/logs/rankings?source=proxy&period=1h", &got)
	require.Len(t, got.Rankings, 1)
	assert.Equal(t, "gpt-5-nano", got.Rankings[0].Model)
	assert.Equal(t, int64(2), got.Rankings[0].TotalRequests)
}

func TestDimensionRankingsBySourceProxyUnsupportedDimensionIsEmpty(t *testing.T) {
	h := newSourceHandler(t)
	var got logstore.DimensionRankingResult
	getSource(t, h.getDimensionRankings, "/api/logs/rankings/by-dimension?source=proxy&dimension=team&period=1h", &got)
	assert.Empty(t, got.Rankings)
	assert.Equal(t, logstore.RankingDimensionTeam, got.Dimension)
}
