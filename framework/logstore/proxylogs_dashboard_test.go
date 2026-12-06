package logstore

import (
	"context"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func proxyDashboardEntry(id string, at time.Time, provider, model, status string, latency float64, tokens int, cost float64) *ProxyLog {
	return &ProxyLog{
		ID:               id,
		Timestamp:        at,
		ProxyScope:       "antigravity",
		EntryChannel:     "inference",
		HTTPMethod:       "POST",
		TargetDomain:     "daily-cloudcode-pa.googleapis.com",
		Disposition:      "routed",
		Status:           status,
		StatusCode:       200,
		Latency:          schemas.Ptr(latency),
		Provider:         provider,
		Model:            model,
		PromptTokens:     tokens / 2,
		CompletionTokens: tokens / 2,
		TotalTokens:      tokens,
		Cost:             schemas.Ptr(cost),
		VirtualKeyID:     schemas.Ptr("vk-1"),
		VirtualKeyName:   schemas.Ptr("Team Key"),
	}
}

func TestProxyLogsDashboardQueries(t *testing.T) {
	ctx := context.Background()
	store := newTestProxyLogStore(t)

	now := time.Now().UTC().Truncate(time.Second)
	start, end := now.Add(-2*time.Hour), now
	prevStart, prevEnd := start.Add(-2*time.Hour), start.Add(-time.Nanosecond)
	_ = prevEnd

	entries := []*ProxyLog{
		proxyDashboardEntry("cur-1", now.Add(-90*time.Minute), "zed", "gpt-5-nano", "success", 1000, 100, 0.10),
		proxyDashboardEntry("cur-2", now.Add(-80*time.Minute), "zed", "gpt-5-nano", "error", 500, 40, 0.04),
		proxyDashboardEntry("cur-3", now.Add(-30*time.Minute), "anthropic", "claude-sonnet", "success", 2000, 200, 0.30),
		proxyDashboardEntry("prev-1", prevStart.Add(10*time.Minute), "zed", "gpt-5-nano", "success", 800, 50, 0.05),
	}
	_, err := store.BatchCreateProxyLogsIfNotExists(ctx, entries)
	require.NoError(t, err)

	filters := ProxyLogFilters{ProxyScope: "antigravity", StartTime: &start, EndTime: &end}

	t.Run("model histogram counts per model and status", func(t *testing.T) {
		res, err := store.GetProxyLogsModelHistogram(ctx, filters, 3600)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"gpt-5-nano", "claude-sonnet"}, res.Models)
		var total, errs int64
		for _, b := range res.Buckets {
			total += b.ByModel["gpt-5-nano"].Total
			errs += b.ByModel["gpt-5-nano"].Error
		}
		assert.Equal(t, int64(2), total)
		assert.Equal(t, int64(1), errs)
	})

	t.Run("provider cost and tokens", func(t *testing.T) {
		cost, err := store.GetProxyLogsProviderCostHistogram(ctx, filters, 3600)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"zed", "anthropic"}, cost.Providers)
		var zed float64
		for _, b := range cost.Buckets {
			zed += b.ByProvider["zed"]
		}
		assert.InDelta(t, 0.14, zed, 1e-9)

		tokens, err := store.GetProxyLogsProviderTokenHistogram(ctx, filters, 3600)
		require.NoError(t, err)
		var anthropicTokens int64
		for _, b := range tokens.Buckets {
			anthropicTokens += b.ByProvider["anthropic"].TotalTokens
		}
		assert.Equal(t, int64(200), anthropicTokens)
	})

	t.Run("throughput uses successful rows with latency only", func(t *testing.T) {
		res, err := store.GetProxyLogsThroughputHistogram(ctx, filters, 3600)
		require.NoError(t, err)
		var tokens, requests int64
		for _, b := range res.Buckets {
			tokens += b.TotalCompletionTokens
			requests += b.TotalRequests
		}
		// cur-1 (50) and cur-3 (100) succeeded; the error row is excluded.
		assert.Equal(t, int64(150), tokens)
		assert.Equal(t, int64(2), requests)

		byProvider, err := store.GetProxyLogsProviderThroughputHistogram(ctx, filters, 3600)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"zed", "anthropic"}, byProvider.Providers)
	})

	t.Run("provider latency percentiles", func(t *testing.T) {
		res, err := store.GetProxyLogsProviderLatencyHistogram(ctx, filters, 3600)
		require.NoError(t, err)
		var seen int64
		for _, b := range res.Buckets {
			if s, ok := b.ByProvider["zed"]; ok {
				seen += s.TotalRequests
				assert.Greater(t, s.AvgLatency, 0.0)
			}
		}
		assert.Equal(t, int64(2), seen)
	})

	t.Run("model rankings include the previous period trend", func(t *testing.T) {
		res, err := store.GetProxyLogsModelRankings(ctx, filters, nil)
		require.NoError(t, err)
		require.Len(t, res.Rankings, 2)
		top := res.Rankings[0]
		assert.Equal(t, "gpt-5-nano", top.Model)
		assert.Equal(t, "zed", top.Provider)
		assert.Equal(t, int64(2), top.TotalRequests)
		assert.Equal(t, int64(1), top.SuccessCount)
		assert.InDelta(t, 50.0, top.SuccessRate, 1e-9)
		assert.True(t, top.Trend.HasPreviousPeriod)
		assert.InDelta(t, 100.0, top.Trend.RequestsTrend, 1e-9) // 1 -> 2 requests
		assert.False(t, res.Rankings[1].Trend.HasPreviousPeriod)

		one := 1
		limited, err := store.GetProxyLogsModelRankings(ctx, filters, &one)
		require.NoError(t, err)
		assert.Len(t, limited.Rankings, 1)
	})

	t.Run("dimension rankings", func(t *testing.T) {
		res, err := store.GetProxyLogsDimensionRankings(ctx, filters, RankingDimensionVirtualKey, nil)
		require.NoError(t, err)
		require.Len(t, res.Rankings, 1)
		assert.Equal(t, "vk-1", res.Rankings[0].ID)
		assert.Equal(t, "Team Key", res.Rankings[0].Name)
		assert.Equal(t, int64(3), res.Rankings[0].TotalRequests)
		assert.True(t, res.Rankings[0].Trend.HasPreviousPeriod)

		// proxy_logs has no team column, so the ranking is empty rather than an error.
		team, err := store.GetProxyLogsDimensionRankings(ctx, filters, RankingDimensionTeam, nil)
		require.NoError(t, err)
		assert.Empty(t, team.Rankings)
		assert.Equal(t, RankingDimensionTeam, team.Dimension)
	})

	t.Run("empty window still returns well-formed results", func(t *testing.T) {
		farStart, farEnd := now.Add(-48*time.Hour), now.Add(-47*time.Hour)
		empty := ProxyLogFilters{ProxyScope: "antigravity", StartTime: &farStart, EndTime: &farEnd}
		res, err := store.GetProxyLogsModelHistogram(ctx, empty, 3600)
		require.NoError(t, err)
		assert.Empty(t, res.Models)
		rank, err := store.GetProxyLogsModelRankings(ctx, empty, nil)
		require.NoError(t, err)
		assert.Empty(t, rank.Rankings)
	})
}
