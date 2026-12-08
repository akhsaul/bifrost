package logstore

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestModelRoutingColumnsFilter pins that a log records the model router that
// took it, and that the router filters the log list from the raw table rather
// than the hourly view, which does not carry it.
func TestModelRoutingColumnsFilter(t *testing.T) {
	store, _ := newFanoutTestStore(t)
	ctx := context.Background()
	base := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	row := func(id, router, routerName, tier string) {
		opt := func(v string) *string {
			if v == "" {
				return nil
			}
			return &v
		}
		cost := 1.0
		require.NoError(t, store.Create(ctx, &Log{
			ID: id, Timestamp: base, CreatedAt: base, Object: "chat_completion", Provider: "openai", Model: "m",
			Status: "success", Cost: &cost, TotalTokens: 10,
			ModelRouterID: opt(router), ModelRouterName: opt(routerName), ComplexityTier: opt(tier),
		}))
	}
	row("a", "support", "Support", "SIMPLE")
	row("b", "support", "Support", "COMPLEX")
	row("c", "general", "General", "SIMPLE")
	row("d", "", "", "")

	start, end := base.Add(-time.Hour), base.Add(time.Hour)
	filters := SearchFilters{StartTime: &start, EndTime: &end}
	search := func(f SearchFilters) []string {
		res, err := store.SearchLogs(ctx, f, PaginationOptions{Limit: 10})
		require.NoError(t, err)
		ids := make([]string, 0, len(res.Logs))
		for _, l := range res.Logs {
			ids = append(ids, l.ID)
		}
		return ids
	}

	byRouter := filters
	byRouter.ModelRouterIDs = []string{"support"}
	assert.ElementsMatch(t, []string{"a", "b"}, search(byRouter))

	res, err := store.SearchLogs(ctx, byRouter, PaginationOptions{Limit: 1})
	require.NoError(t, err)
	require.Len(t, res.Logs, 1)
	got := res.Logs[0]
	require.NotNil(t, got.ModelRouterName)
	assert.Equal(t, "Support", *got.ModelRouterName)

	assert.False(t, canUseMatViewFilters(byRouter), "a router filter must not be served from the hourly view")

	// The Model Routers page ranks requests by router.
	assert.True(t, ValidRankingDimensions[RankingDimensionModelRouter], "the rankings endpoint accepts model_router")
	rankings, err := store.GetDimensionRankings(ctx, filters, RankingDimensionModelRouter)
	require.NoError(t, err)
	counts := make(map[string]int64, len(rankings.Rankings))
	names := make(map[string]string, len(rankings.Rankings))
	for _, entry := range rankings.Rankings {
		counts[entry.ID], names[entry.ID] = entry.TotalRequests, entry.Name
	}
	assert.Equal(t, map[string]int64{"support": 2, "general": 1}, counts, "a request no router took is not ranked")
	assert.Equal(t, "Support", names["support"])

	// A router's page splits its requests by tier: only that router's rows count.
	assert.True(t, ValidRankingDimensions[RankingDimensionComplexityTier], "the rankings endpoint accepts complexity_tier")
	tiers, err := store.GetDimensionRankings(ctx, byRouter, RankingDimensionComplexityTier)
	require.NoError(t, err)
	tierCounts := make(map[string]int64, len(tiers.Rankings))
	for _, entry := range tiers.Rankings {
		tierCounts[entry.ID] = entry.TotalRequests
	}
	assert.Equal(t, map[string]int64{"SIMPLE": 1, "COMPLEX": 1}, tierCounts, "another router's tiers are not counted")
}

// TestSQLiteLogStoreImmediateTxLock pins that newSqliteLogStore configures
// _txlock=immediate so a read-then-write transaction waits out busy_timeout
// when another writer commits shortly after, rather than failing immediately
// on deferred lock upgrade with "database is locked".
func TestSQLiteLogStoreImmediateTxLock(t *testing.T) {
	ctx := context.Background()
	store, err := newSqliteLogStore(ctx, &SQLiteConfig{
		Path: filepath.Join(t.TempDir(), "txlock.db"),
	}, asyncTestLogger{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close(ctx) })

	now := time.Now().UTC()
	require.NoError(t, store.Create(ctx, &Log{
		ID: "seed-1", Timestamp: now, CreatedAt: now, Object: "chat_completion",
		Provider: "openai", Model: "m", Status: "processing",
	}))

	holderStarted := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			close(holderStarted)
			if err := tx.Create(&Log{
				ID: "holder-1", Timestamp: now, CreatedAt: now, Object: "chat_completion",
				Provider: "openai", Model: "m", Status: "success",
			}).Error; err != nil {
				return err
			}
			time.Sleep(100 * time.Millisecond)
			return nil
		})
	}()

	<-holderStarted
	// A deferred transaction that reads first and writes second would fail
	// immediately here without _txlock=immediate.
	err = store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&Log{}).Where("id = ?", "seed-1").Count(&count).Error; err != nil {
			return err
		}
		return tx.Model(&Log{}).Where("id = ?", "seed-1").Update("status", "success").Error
	})
	require.NoError(t, err, "read-then-write transaction must wait for writer instead of failing on lock upgrade")
	require.NoError(t, <-holderDone)
}

// TestSQLiteConcurrentCleanupAndWrites verifies that concurrent retention
// deletes, async job/webhook reaping, stale processing flushes, and live
// inserts on a file-backed SQLite logstore complete without database is locked.
func TestSQLiteConcurrentCleanupAndWrites(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	store, err := newSqliteLogStore(ctx, &SQLiteConfig{
		Path: filepath.Join(t.TempDir(), "concurrent.db"),
	}, asyncTestLogger{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close(context.Background()) })

	now := time.Now().UTC()
	old := now.AddDate(0, 0, -40)
	stale := now.Add(-2 * time.Hour)

	// Seed 600 expired logs (> sqliteRetentionBatchSize) so batch capping is also verified.
	logs := make([]Log, 0, 620)
	for i := range 600 {
		logs = append(logs, Log{
			ID: fmt.Sprintf("old-log-%d", i), Timestamp: old, CreatedAt: old,
			Object: "chat_completion", Provider: "openai", Model: "m", Status: "success",
		})
	}
	for i := range 20 {
		logs = append(logs, Log{
			ID: fmt.Sprintf("stale-proc-%d", i), Timestamp: stale, CreatedAt: stale,
			Object: "chat_completion", Provider: "openai", Model: "m", Status: "processing",
		})
	}
	require.NoError(t, store.db.WithContext(ctx).CreateInBatches(&logs, 200).Error)

	proxyLogs := make([]ProxyLog, 0, 120)
	for i := range 120 {
		proxyLogs = append(proxyLogs, ProxyLog{
			ID: fmt.Sprintf("old-proxy-%d", i), Timestamp: old, CreatedAt: old,
			EndpointPath: "/v1/models", Status: "success",
		})
	}
	require.NoError(t, store.db.WithContext(ctx).CreateInBatches(&proxyLogs, 120).Error)

	unmatched := make([]WarpTopicUnmatched, 0, 120)
	for i := range 120 {
		unmatched = append(unmatched, WarpTopicUnmatched{
			LogID: fmt.Sprintf("old-log-%d", i), LogCreatedAt: old, Timestamp: old,
			EmbeddingSignature: "sig-1",
		})
	}
	require.NoError(t, store.db.WithContext(ctx).CreateInBatches(&unmatched, 120).Error)

	jobs := make([]AsyncJob, 0, 150)
	for i := range 150 {
		exp := old
		jobs = append(jobs, AsyncJob{
			ID: fmt.Sprintf("exp-job-%d", i), Status: "completed",
			RequestType: "chat_completion", ExpiresAt: &exp, CreatedAt: old,
		})
	}
	require.NoError(t, store.db.WithContext(ctx).CreateInBatches(&jobs, 150).Error)

	deliveries := make([]WebhookDelivery, 0, 150)
	for i := range 150 {
		exp := old
		deliveries = append(deliveries, WebhookDelivery{
			ID: fmt.Sprintf("exp-wh-%d", i), WebhookID: "wh-1", EndpointID: "ep-1",
			AsyncJobID: "exp-job-0", Outcome: WebhookDeliveryOutcomeDelivered,
			StatusCode: 200, ExpiresAt: &exp, CreatedAt: old,
		})
	}
	require.NoError(t, store.db.WithContext(ctx).CreateInBatches(&deliveries, 150).Error)

	// Verify SQLite batch capping keeps individual batches <= sqliteRetentionBatchSize.
	cutoff := now.AddDate(0, 0, -30)
	firstDeleted, err := store.DeleteLogsBatch(ctx, cutoff, batchSize)
	require.NoError(t, err)
	assert.Equal(t, int64(sqliteRetentionBatchSize), firstDeleted, "SQLite batch must cap at sqliteRetentionBatchSize")

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	run := func(name string, fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(); err != nil {
				errs <- fmt.Errorf("%s: %w", name, err)
			}
		}()
	}

	run("DeleteLogsBatch", func() error {
		for {
			n, err := store.DeleteLogsBatch(ctx, cutoff, batchSize)
			if err != nil || n == 0 {
				return err
			}
		}
	})
	run("DeleteProxyLogsNonStreamGenerateBatch", func() error {
		for {
			n, err := store.DeleteProxyLogsNonStreamGenerateBatch(ctx, cutoff, batchSize)
			if err != nil || n == 0 {
				return err
			}
		}
	})
	run("DeleteWarpTopicUnmatchedBatch", func() error {
		for {
			n, err := store.DeleteWarpTopicUnmatchedBatch(ctx, cutoff, batchSize)
			if err != nil || n == 0 {
				return err
			}
		}
	})
	run("Flush", func() error {
		return store.Flush(ctx, now.Add(-30*time.Minute))
	})
	run("DeleteExpiredAsyncJobs", func() error {
		_, err := store.DeleteExpiredAsyncJobs(ctx)
		return err
	})
	run("DeleteExpiredWebhookDeliveries", func() error {
		_, err := store.DeleteExpiredWebhookDeliveries(ctx)
		return err
	})
	run("ConcurrentInserts", func() error {
		for i := range 25 {
			if err := store.Create(ctx, &Log{
				ID: fmt.Sprintf("live-%d", i), Timestamp: now, CreatedAt: now,
				Object: "chat_completion", Provider: "openai", Model: "m", Status: "success",
			}); err != nil {
				return err
			}
		}
		return nil
	})

	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	var remainingExpiredLogs int64
	require.NoError(t, store.db.Model(&Log{}).Where("created_at < ?", cutoff).Count(&remainingExpiredLogs).Error)
	assert.Zero(t, remainingExpiredLogs)

	var remainingJobs int64
	require.NoError(t, store.db.Model(&AsyncJob{}).Count(&remainingJobs).Error)
	assert.Zero(t, remainingJobs)

	var remainingDeliveries int64
	require.NoError(t, store.db.Model(&WebhookDelivery{}).Count(&remainingDeliveries).Error)
	assert.Zero(t, remainingDeliveries)
}
