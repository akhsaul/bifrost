package logstore

import (
	"context"
	"errors"
	"math/rand"
	"sync"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

const (
	cleanupInterval = 24 * time.Hour
	// postgresCleanupInterval is shorter because only the replica holding a table's retention lock does any work.
	postgresCleanupInterval = time.Hour
	defaultRetentionDays    = 365

	// batchSize is how many expired rows one retention statement deletes. At
	// ~5.6M expired rows per day, 100-row batches under a 30-minute cap could
	// never catch up; 5000 keeps each statement short (one index range walk,
	// a bounded WAL burst) while finishing a day of expiry in about a thousand
	// statements.
	batchSize = 5000

	// cleanupRunCeiling bounds one retention pass. The pass normally runs until
	// no expired rows remain; the ceiling only stops a pathological backlog
	// (for example after retention was shortened) from holding a connection
	// indefinitely. The next run continues where this one stopped.
	cleanupRunCeiling = 6 * time.Hour

	// cleanupLogsShareNum/cleanupLogsShareDen is the share of a pass's remaining
	// time the logs table may use when other tables are cleaned too; the rest is
	// reserved so a logs backlog cannot starve retention on mcp_tool_logs or on
	// Warp's topic tables.
	cleanupLogsShareNum = 5
	cleanupLogsShareDen = 6

	// cleanupProgressEvery is how many batches pass between Debug progress lines.
	cleanupProgressEvery = 100

	// cleanupGrowAfter is how many batches in a row must succeed before a shrunk batch size doubles again.
	cleanupGrowAfter = 20
)

// LogRetentionManager defines the interface for managing log retention and deletion
type LogRetentionManager interface {
	DeleteLogsBatch(ctx context.Context, cutoff time.Time, batchSize int) (deletedCount int64, err error)
}

// MCPToolLogRetentionManager is implemented by stores that can also expire
// mcp_tool_logs rows. It is a separate, optional interface so wrappers that
// only implement LogRetentionManager keep compiling; the cleaner applies MCP
// retention when the manager it was given implements this too.
type MCPToolLogRetentionManager interface {
	DeleteMCPToolLogsBatch(ctx context.Context, cutoff time.Time, batchSize int) (deletedCount int64, err error)
}

// RelayLogRetentionManager is implemented by stores that can expire
// relay_logs rows. Optional for the same reason MCPToolLogRetentionManager is.
type RelayLogRetentionManager interface {
	DeleteRelayLogsBatch(ctx context.Context, cutoff time.Time, batchSize int) (deletedCount int64, err error)
}

// defaultProxyRetentionDays is used for both Antigravity proxy log scopes
// whenever a configured value is missing or < 1 (proxy cleanup cannot be disabled).
const defaultProxyRetentionDays = 30

// ProxyLogRetentionManager is implemented by stores that can expire proxy_logs rows.
type ProxyLogRetentionManager interface {
	DeleteProxyLogsBatch(ctx context.Context, cutoff time.Time, batchSize int) (deletedCount int64, err error)
	DeleteProxyLogsNonStreamGenerateBatch(ctx context.Context, cutoff time.Time, batchSize int) (deletedCount int64, err error)
	DeleteProxyLogsStreamGenerateBatch(ctx context.Context, cutoff time.Time, batchSize int) (deletedCount int64, err error)
}

// WarpTopicRetentionManager is implemented by stores that keep Warp's topic
// rows. Optional for the same reason MCPToolLogRetentionManager is. Both tables
// hold rows about individual logs, and expire on the log's own created time so
// neither outlives the log it describes.
type WarpTopicRetentionManager interface {
	DeleteWarpTopicAssignmentsBatch(ctx context.Context, cutoff time.Time, batchSize int) (deletedCount int64, err error)
	DeleteWarpTopicUnmatchedBatch(ctx context.Context, cutoff time.Time, batchSize int) (deletedCount int64, err error)
}

// RetentionScheduler is how the cleaner reads a store's retention interval; every LogStore implements it.
type RetentionScheduler interface {
	RetentionInterval() time.Duration
}

// CleanerConfig holds configuration for the log cleaner
type CleanerConfig struct {
	RetentionDays                    int
	ProxyLogRetentionDays            int
	ProxyStreamGenerateRetentionDays int
	// DisableLogsRetention skips non-proxy log cleanup when RetentionDays <= 0 while keeping proxy retention active.
	DisableLogsRetention bool
}

// LogsCleaner manages the cleanup of old logs
type LogsCleaner struct {
	manager     LogRetentionManager
	config      CleanerConfig
	logger      schemas.Logger
	stopCleanup chan struct{}
	mu          sync.Mutex
	// batchSizes keeps each table's batch size after a statement timeout shrank it, so later passes start there.
	batchSizes map[string]int
}

// NewLogsCleaner creates a new LogsCleaner instance
func NewLogsCleaner(manager LogRetentionManager, config CleanerConfig, logger schemas.Logger) *LogsCleaner {
	if config.ProxyLogRetentionDays < 1 {
		config.ProxyLogRetentionDays = defaultProxyRetentionDays
	}
	if config.ProxyStreamGenerateRetentionDays < 1 {
		config.ProxyStreamGenerateRetentionDays = defaultProxyRetentionDays
	}
	return &LogsCleaner{
		manager: manager,
		config:  config,
		logger:  logger,
	}
}

// RetentionDays is the retention period the next cleanup pass will use.
func (c *LogsCleaner) RetentionDays() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.config.RetentionDays
}

// ProxyRetentionDays returns the non-streamGenerate and streamGenerate proxy retention periods in days.
func (c *LogsCleaner) ProxyRetentionDays() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	nonStream := c.config.ProxyLogRetentionDays
	if nonStream < 1 {
		nonStream = defaultProxyRetentionDays
	}
	streamGen := c.config.ProxyStreamGenerateRetentionDays
	if streamGen < 1 {
		streamGen = defaultProxyRetentionDays
	}
	return nonStream, streamGen
}

// UpdateRetentionDays updates the retention period used by subsequent cleanup
// passes. A pass already in progress keeps its cutoff for both log tables.
func (c *LogsCleaner) UpdateRetentionDays(retentionDays int) {
	c.mu.Lock()
	c.config.RetentionDays = retentionDays
	c.mu.Unlock()
}

// UpdateProxyRetentionDays updates the two Antigravity proxy log retention periods
// (minimum 1 day each). Proxy retention cleanup cannot be disabled.
func (c *LogsCleaner) UpdateProxyRetentionDays(nonStreamDays, streamGenerateDays int) {
	if nonStreamDays < 1 {
		nonStreamDays = defaultProxyRetentionDays
	}
	if streamGenerateDays < 1 {
		streamGenerateDays = defaultProxyRetentionDays
	}
	c.mu.Lock()
	c.config.ProxyLogRetentionDays = nonStreamDays
	c.config.ProxyStreamGenerateRetentionDays = streamGenerateDays
	c.mu.Unlock()
}

// StartCleanupRoutine starts periodic background goroutines to clean up old
// standard logs and, when supported, independent proxy log retention passes.
func (c *LogsCleaner) StartCleanupRoutine() {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Return early if already running
	if c.stopCleanup != nil {
		c.logger.Debug("log cleanup routine already running")
		return
	}

	c.stopCleanup = make(chan struct{})
	stopCh := c.stopCleanup

	go c.runPeriodicCleanup(stopCh, "log cleanup", c.runCleanupPass)
	if _, hasProxyLogs := c.manager.(ProxyLogRetentionManager); hasProxyLogs {
		go c.runPeriodicCleanup(stopCh, "proxy log cleanup", c.runProxyCleanupPass)
	}
	c.logger.Info("log cleanup routine started")
}

// runPeriodicCleanup executes pass immediately on startup and then on each nextRunDuration tick until stopCh closes.
func (c *LogsCleaner) runPeriodicCleanup(stopCh <-chan struct{}, name string, pass func(<-chan struct{})) {
	pass(stopCh)
	timer := time.NewTimer(c.nextRunDuration())
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			pass(stopCh)
			timer.Reset(c.nextRunDuration())
		case <-stopCh:
			c.logger.Info("%s routine stopped", name)
			return
		}
	}
}

// StopCleanupRoutine gracefully stops the cleanup goroutine
func (c *LogsCleaner) StopCleanupRoutine() {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Return early if already stopped
	if c.stopCleanup == nil {
		c.logger.Debug("log cleanup routine already stopped")
		return
	}

	close(c.stopCleanup)
	c.stopCleanup = nil
}

// runCleanupPass runs one standard log retention pass bounded by cleanupRunCeiling.
func (c *LogsCleaner) runCleanupPass(stopCh <-chan struct{}) {
	c.runBoundedPass(stopCh, c.cleanupOldLogs)
}

// runProxyCleanupPass runs one independent proxy log retention pass bounded by its own cleanupRunCeiling.
func (c *LogsCleaner) runProxyCleanupPass(stopCh <-chan struct{}) {
	c.runBoundedPass(stopCh, c.cleanupOldProxyLogs)
}

// runBoundedPass runs fn under a cleanupRunCeiling timeout that cancels early if stopCh closes.
func (c *LogsCleaner) runBoundedPass(stopCh <-chan struct{}, fn func(context.Context)) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupRunCeiling)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stopCh:
			cancel()
		case <-done:
		}
	}()
	fn(ctx)
}

type expiringTable struct {
	label       string
	cutoff      time.Time
	deleteBatch func(context.Context, time.Time, int) (int64, error)
}

// cleanupOldLogs deletes logs, MCP tool logs, relay logs, and Warp topic rows older
// than the retention period. Proxy logs are cleaned independently by cleanupOldProxyLogs
// so they do not share the logs table's pass or 5/6 budget.
func (c *LogsCleaner) cleanupOldLogs(ctx context.Context) {
	c.mu.Lock()
	retentionDays := c.config.RetentionDays
	disableLogs := c.config.DisableLogsRetention
	c.mu.Unlock()
	if retentionDays <= 0 && disableLogs {
		return
	}
	if retentionDays < 1 {
		retentionDays = defaultRetentionDays
	}

	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	c.logger.Info("starting log cleanup: deleting logs older than %s (retention: %d days)", cutoff.Format(time.RFC3339), retentionDays)

	mcp, hasMCP := c.manager.(MCPToolLogRetentionManager)
	relay, hasRelay := c.manager.(RelayLogRetentionManager)
	topics, hasTopics := c.manager.(WarpTopicRetentionManager)

	// A logs backlog can outlast the whole pass, and a logs delete can fail on
	// every run. Neither may starve the tables after it of retention, so logs get
	// their own sub-deadline that leaves a reserved share of the pass for the
	// rest, and the rest run whatever the logs outcome, unless the pass itself
	// has ended (stopped or past its deadline).
	logsCtx, cancelLogs := ctx, context.CancelFunc(func() {})
	if deadline, ok := ctx.Deadline(); ok && (hasMCP || hasRelay || hasTopics) {
		logsBudget := time.Until(deadline) * cleanupLogsShareNum / cleanupLogsShareDen
		logsCtx, cancelLogs = context.WithTimeout(ctx, logsBudget)
	}
	c.drainExpired(logsCtx, "logs", cutoff, c.manager.DeleteLogsBatch)
	cancelLogs()

	var rest []expiringTable
	if hasMCP {
		rest = append(rest, expiringTable{"MCP tool logs", cutoff, mcp.DeleteMCPToolLogsBatch})
	}
	if hasRelay {
		rest = append(rest, expiringTable{"relay logs", cutoff, relay.DeleteRelayLogsBatch})
	}
	if hasTopics {
		rest = append(rest,
			expiringTable{"Warp topic assignments", cutoff, topics.DeleteWarpTopicAssignmentsBatch},
			expiringTable{"Warp unmatched requests", cutoff, topics.DeleteWarpTopicUnmatchedBatch})
	}
	c.drainTables(ctx, rest)
}

// cleanupOldProxyLogs deletes expired non-streamGenerate and streamGenerate proxy
// logs on an independent pass with its own deadline, separate from standard logs.
func (c *LogsCleaner) cleanupOldProxyLogs(ctx context.Context) {
	proxyLogs, hasProxyLogs := c.manager.(ProxyLogRetentionManager)
	if !hasProxyLogs {
		return
	}

	proxyNonStreamDays, proxyStreamDays := c.ProxyRetentionDays()
	now := time.Now().UTC()
	proxyNonStreamCutoff := now.AddDate(0, 0, -proxyNonStreamDays)
	proxyStreamCutoff := now.AddDate(0, 0, -proxyStreamDays)
	c.logger.Info(
		"starting proxy log cleanup: non-streamGenerate cutoff=%s (%d days), streamGenerate cutoff=%s (%d days)",
		proxyNonStreamCutoff.Format(time.RFC3339), proxyNonStreamDays,
		proxyStreamCutoff.Format(time.RFC3339), proxyStreamDays,
	)

	c.drainTables(ctx, []expiringTable{
		{"proxy logs (non-streamGenerate)", proxyNonStreamCutoff, proxyLogs.DeleteProxyLogsNonStreamGenerateBatch},
		{"proxy logs (streamGenerate)", proxyStreamCutoff, proxyLogs.DeleteProxyLogsStreamGenerateBatch},
	})
}

// drainTables gives each table an equal share of the remaining pass budget when
// more than one table remains, so an endless backlog on one does not starve the rest.
func (c *LogsCleaner) drainTables(ctx context.Context, tables []expiringTable) {
	for index, table := range tables {
		if ctx.Err() != nil {
			return
		}
		tableCtx, cancelTable := ctx, context.CancelFunc(func() {})
		if deadline, ok := ctx.Deadline(); ok && index < len(tables)-1 {
			tableCtx, cancelTable = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(tables)-index))
		}
		c.drainExpired(tableCtx, table.label, table.cutoff, table.deleteBatch)
		cancelTable()
	}
}

// drainExpired calls deleteBatch until it deletes nothing, another replica holds the table, or ctx ends.
// It returns false when the table stopped early (cancellation or an error).
func (c *LogsCleaner) drainExpired(ctx context.Context, label string, cutoff time.Time, deleteBatch func(context.Context, time.Time, int) (int64, error)) bool {
	totalDeleted := int64(0)
	batchCount := 0
	size := c.batchSizeFor(label)
	streak := 0

	for {
		// Check if context is cancelled
		select {
		case <-ctx.Done():
			c.logger.Warn("%s cleanup stopped after %d rows in %d batches: %v", label, totalDeleted, batchCount, ctx.Err())
			return false
		default:
		}

		// A DELETE queued ahead of another node's pending ALTER TABLE stalls that
		// node's migration; hold off between batches until the lock is released.
		if !c.waitForMigrationWindow(ctx) {
			c.logger.Warn("%s cleanup stopped after %d rows in %d batches: %v", label, totalDeleted, batchCount, ctx.Err())
			return false
		}

		deleted, err := deleteBatch(ctx, cutoff, size)
		if errors.Is(err, ErrRetentionBusy) {
			c.logger.Debug("%s cleanup yielded to another replica after %d rows in %d batches", label, totalDeleted, batchCount)
			return true
		}
		// A timed-out batch rolls back whole and the next pass picks the same rows, so retry those rows in a smaller batch.
		if err != nil && ctx.Err() == nil && size > 1 && IsPostgresStatementTimeoutError(err) {
			size = max(size/2, 1)
			streak = 0
			c.setBatchSize(label, size)
			c.logger.Warn("%s cleanup batch hit the statement timeout; retrying with %d rows per batch", label, size)
			continue
		}
		if err != nil {
			c.logger.Error("failed to delete old %s: %v", label, err)
			return false
		}

		if deleted == 0 {
			// No more logs to delete
			break
		}

		totalDeleted += deleted
		batchCount++
		if batchCount%cleanupProgressEvery == 0 {
			c.logger.Debug("%s cleanup progress: %d rows deleted in %d batches", label, totalDeleted, batchCount)
		}

		// A short batch can mean another session took some of the picked rows, so only an empty batch ends the drain.
		// ClickHouse deletes the whole expired range in one statement and returns a count above batchSize (#7098).
		if deleted > int64(size) {
			break
		}

		if size < batchSize {
			if streak++; streak >= cleanupGrowAfter {
				size = min(size*2, batchSize)
				streak = 0
				c.setBatchSize(label, size)
			}
		}
	}

	if totalDeleted > 0 {
		c.logger.Info("%s cleanup completed: deleted %d rows in %d batches", label, totalDeleted, batchCount)
	} else {
		c.logger.Debug("%s cleanup completed: nothing older than the cutoff", label)
	}
	return true
}

// batchSizeFor is label's batch size: batchSize unless a statement timeout shrank it.
func (c *LogsCleaner) batchSizeFor(label string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if size, ok := c.batchSizes[label]; ok {
		return size
	}
	return batchSize
}

func (c *LogsCleaner) setBatchSize(label string, size int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.batchSizes == nil {
		c.batchSizes = make(map[string]int)
	}
	c.batchSizes[label] = size
}

// cleanupMigrationPollInterval is how often a paused retention pass re-checks
// the migration lock.
var cleanupMigrationPollInterval = time.Second

// waitForMigrationWindow blocks while the manager reports a migration in
// progress, polling every cleanupMigrationPollInterval. It returns false only
// when ctx ends first, so the pass deadline still bounds the wait. A manager
// without a MaintenanceGate never pauses.
func (c *LogsCleaner) waitForMigrationWindow(ctx context.Context) bool {
	if !MigrationInProgressFor(ctx, c.manager) {
		return true
	}
	c.logger.Info("log cleanup paused: migration lock is held by another node")
	timer := time.NewTimer(cleanupMigrationPollInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
		}
		if !MigrationInProgressFor(ctx, c.manager) {
			c.logger.Info("log cleanup resumed: migration lock released")
			return true
		}
		timer.Reset(cleanupMigrationPollInterval)
	}
}

// nextRunDuration is the store's retention interval plus a jitter of 1/96 to 1/48 of it (15-30 minutes on a day).
func (c *LogsCleaner) nextRunDuration() time.Duration {
	interval := cleanupInterval
	if scheduler, ok := c.manager.(RetentionScheduler); ok && scheduler.RetentionInterval() > 0 {
		interval = scheduler.RetentionInterval()
	}
	return calculateNextRunDuration(interval)
}

// calculateNextRunDuration returns interval plus a random jitter between interval/96 and interval/48.
func calculateNextRunDuration(interval time.Duration) time.Duration {
	minJitter := interval / 96
	return interval + minJitter + time.Duration(rand.Int63n(int64(minJitter)+1))
}
