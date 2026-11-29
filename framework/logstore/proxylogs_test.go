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
	fd, err := store.GetProxyLogFilterData(ctx)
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
