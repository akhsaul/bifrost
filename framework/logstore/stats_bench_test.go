package logstore

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/require"
)

func seedBenchStatsStore(tb testing.TB, count int) (*RDBLogStore, time.Time) {
	tb.Helper()
	ctx := context.Background()
	store, err := newSqliteLogStore(ctx, &SQLiteConfig{Path: filepath.Join(tb.TempDir(), "bench.db")}, testLogger{})
	require.NoError(tb, err)
	tb.Cleanup(func() { _ = store.Close(ctx) })

	now := time.Now().UTC().Truncate(time.Second)
	records := make([]*LLMStatRecord, 0, count)
	proxyLogs := make([]*ProxyLog, 0, count/4+1)
	providers := []string{"openai", "anthropic", "google", "zed"}
	models := []string{"gpt-4o", "claude-sonnet-4", "gemini-2.5-pro", "gpt-5-nano"}

	for i := 0; i < count; i++ {
		ts := now.Add(-time.Duration(i%100) * 24 * time.Hour)
		source := DashboardSourceGeneral
		if i%3 == 0 {
			source = DashboardSourceProxy
		}
		prov := providers[i%len(providers)]
		model := models[i%len(models)]
		lat := float64(50 + (i % 500))
		cost := 0.002
		vk := "vk-bench-1"
		records = append(records, &LLMStatRecord{
			Source:           source,
			ID:               fmt.Sprintf("bench-%d", i),
			Timestamp:        ts,
			ObjectType:       string(schemas.ChatCompletionRequest),
			Provider:         prov,
			Model:            model,
			Status:           "success",
			Latency:          &lat,
			PromptTokens:     120,
			CompletionTokens: 80,
			TotalTokens:      200,
			Cost:             &cost,
			VirtualKeyID:     &vk,
		})
		if i%4 == 0 {
			proxyLogs = append(proxyLogs, &ProxyLog{
				ID:           fmt.Sprintf("proxy-bench-%d", i),
				Timestamp:    now.Add(-time.Duration(i%20) * 24 * time.Hour),
				ProxyScope:   "antigravity",
				EntryChannel: "inference",
				EndpointPath: "/v1internal:streamGenerateContent",
				HTTPMethod:   "POST",
				TargetDomain: "daily-cloudcode-pa.googleapis.com",
				Disposition:  "routed",
				Provider:     prov,
				Model:        model,
				Status:       "success",
				StatusCode:   200,
				Metadata:     fmt.Sprintf(`{"env":"prod","team":"team-%d"}`, i%5),
			})
		}
	}

	require.NoError(tb, store.db.WithContext(ctx).CreateInBatches(records, 250).Error)
	if len(proxyLogs) > 0 {
		for _, p := range proxyLogs {
			p.SerializeFields()
		}
		require.NoError(tb, store.db.WithContext(ctx).CreateInBatches(proxyLogs, 250).Error)
	}
	return store, now
}

func BenchmarkNewLLMStatRecordFromLog(b *testing.B) {
	lat := 42.5
	cost := 0.012
	vkID := "vk-1"
	vkName := "VK One"
	metaStr := `{"env":"prod","region":"us-east"}`
	entry := &Log{
		ID:               "log-bench-1",
		Timestamp:        time.Now().UTC(),
		Object:           string(schemas.ChatCompletionRequest),
		Provider:         "openai",
		Model:            "gpt-4o",
		Status:           "success",
		Latency:          &lat,
		PromptTokens:     100,
		CompletionTokens: 50,
		TotalTokens:      150,
		Cost:             &cost,
		VirtualKeyID:     &vkID,
		VirtualKeyName:   &vkName,
		Metadata:         &metaStr,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rec := NewLLMStatRecordFromLog(entry)
		if rec == nil {
			b.Fatal("nil record")
		}
	}
}

func BenchmarkNewLLMStatRecordFromProxyLog(b *testing.B) {
	lat := 18.2
	cost := 0.004
	vkID := "vk-p1"
	entry := &ProxyLog{
		ID:               "proxy-bench-1",
		Timestamp:        time.Now().UTC(),
		ProxyScope:       "antigravity",
		EntryChannel:     "inference",
		EndpointPath:     "/v1internal:streamGenerateContent",
		ObjectType:       string(schemas.ChatCompletionStreamRequest),
		Provider:         "google",
		Model:            "gemini-2.5-pro",
		Status:           "success",
		Latency:          &lat,
		PromptTokens:     80,
		CompletionTokens: 40,
		TotalTokens:      120,
		Cost:             &cost,
		VirtualKeyID:     &vkID,
		Metadata:         `{"env":"prod"}`,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		rec := NewLLMStatRecordFromProxyLog(entry)
		if rec == nil {
			b.Fatal("nil record")
		}
	}
}

func BenchmarkPrepareProxyDBEntryWithPolicy(b *testing.B) {
	reqBody := `{"model":"gemini-2.5-pro","messages":[{"role":"user","content":"hello world from benchmark"}]}`
	respBody := `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`
	reqHeaders := `{"authorization":"Bearer secret"}`
	entry := &ProxyLog{
		ID:               "proxy-offload-bench",
		Timestamp:        time.Now().UTC(),
		ProxyScope:       "antigravity",
		EntryChannel:     "inference",
		EndpointPath:     "/v1internal:streamGenerateContent",
		ObjectType:       string(schemas.ChatCompletionStreamRequest),
		Provider:         "google",
		Model:            "gemini-2.5-pro",
		Status:           "success",
		RequestBody:      &reqBody,
		ResponseBody:     &respBody,
		RequestHeaders:   &reqHeaders,
		RoutingMetadata:  `{"rule":"r1"}`,
		TokenUsage:       `{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}`,
		PromptTokens:     10,
		CompletionTokens: 5,
		TotalTokens:      15,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		cloned := *entry
		PrepareProxyDBEntryWithPolicy(&cloned, nil)
		if cloned.RequestHeaders != nil {
			b.Fatal("expected request headers stripped")
		}
	}
}

func BenchmarkGetStats_UnifiedSources(b *testing.B) {
	store, now := seedBenchStatsStore(b, 600)
	ctx := context.Background()
	start := now.Add(-100 * 24 * time.Hour)
	end := now.Add(time.Minute)

	for _, source := range []string{DashboardSourceGeneral, DashboardSourceProxy, DashboardSourceAll} {
		b.Run(source, func(b *testing.B) {
			filters := SearchFilters{Source: source, StartTime: &start, EndTime: &end}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				stats, err := store.GetStats(ctx, filters)
				if err != nil || stats == nil {
					b.Fatalf("GetStats(%s) failed: %v", source, err)
				}
			}
		})
	}
}

func BenchmarkGetModelRankings_UnifiedAll(b *testing.B) {
	store, now := seedBenchStatsStore(b, 600)
	ctx := context.Background()
	start := now.Add(-100 * 24 * time.Hour)
	end := now.Add(time.Minute)
	filters := SearchFilters{Source: DashboardSourceAll, StartTime: &start, EndTime: &end}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res, err := store.GetModelRankings(ctx, filters)
		if err != nil || res == nil {
			b.Fatalf("GetModelRankings failed: %v", err)
		}
	}
}

func BenchmarkGetProxyLogFilterData_Query(b *testing.B) {
	store, _ := seedBenchStatsStore(b, 400)
	ctx := context.Background()
	dims := []string{"providers", "models", "target_domains", "metadata_keys"}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res, err := store.GetProxyLogFilterData(ctx, dims, 1000, "gpt")
		if err != nil || res == nil {
			b.Fatalf("GetProxyLogFilterData failed: %v", err)
		}
	}
}

func TestStatsQueryLatency_90PlusDayDataset(t *testing.T) {
	store, now := seedBenchStatsStore(t, 1500)
	ctx := context.Background()
	start := now.Add(-100 * 24 * time.Hour)
	end := now.Add(time.Minute)
	filters := SearchFilters{Source: DashboardSourceAll, StartTime: &start, EndTime: &end}

	t0 := time.Now()
	stats, err := store.GetStats(ctx, filters)
	require.NoError(t, err)
	require.Equal(t, int64(1500), stats.TotalRequests)
	require.Less(t, time.Since(t0), 3*time.Second)

	t1 := time.Now()
	hist, err := store.GetHistogram(ctx, filters, 86400)
	require.NoError(t, err)
	require.NotEmpty(t, hist.Buckets)
	require.Less(t, time.Since(t1), 3*time.Second)

	t2 := time.Now()
	rankings, err := store.GetModelRankings(ctx, filters)
	require.NoError(t, err)
	require.NotEmpty(t, rankings.Rankings)
	require.Less(t, time.Since(t2), 3*time.Second)

	t3 := time.Now()
	fd, err := store.GetProxyLogFilterData(ctx, []string{"providers", "models", "metadata_keys"}, 1000, "gpt")
	require.NoError(t, err)
	require.Contains(t, fd.Models, "gpt-4o")
	require.Less(t, time.Since(t3), 3*time.Second)
}
