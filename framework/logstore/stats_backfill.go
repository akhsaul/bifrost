package logstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const llmStatsBackfillBatchSize = 500

var backfillLogColumns = []string{
	"id", "timestamp", "created_at", "parent_request_id", "fallback_index",
	"session_id", "agent_correlation_id", "object_type", "is_passthrough",
	"status", "stop_reason", "provider", "model", "canonical_model_name", "alias",
	"stream", "latency", "upstream_latency", "overhead_latency",
	"prompt_tokens", "completion_tokens", "total_tokens", "cached_read_tokens", "token_usage",
	"cost", "input_cost", "output_cost", "additional_cost", "batch_debug",
	"selected_key_id", "selected_key_name", "virtual_key_id", "virtual_key_name",
	"routing_rule_id", "routing_rule_name", "model_router_id", "model_router_name",
	"routing_engines_used", "tool_call_names", "complexity_tier", "complexity_mechanism",
	"user_id", "user_name", "team_id", "team_name", "team_ids", "team_names",
	"customer_id", "customer_name", "customer_ids", "customer_names",
	"business_unit_id", "business_unit_name", "business_unit_ids", "business_unit_names",
	"project_id", "project_name", "app", "user_agent",
	"cache_debug", "error_details", "guardrail_debug", "metadata",
}

var backfillProxyLogColumns = []string{
	"id", "timestamp", "created_at", "parent_request_id", "fallback_index",
	"session_id", "agent_correlation_id", "object_type", "is_passthrough",
	"endpoint_path", "entry_channel",
	"status", "status_code", "stop_reason", "provider", "model", "alias",
	"stream", "latency", "upstream_latency", "overhead_latency",
	"prompt_tokens", "completion_tokens", "total_tokens", "cached_read_tokens", "token_usage",
	"cost", "input_cost", "output_cost", "additional_cost",
	"selected_key_id", "selected_key_name", "virtual_key_id", "virtual_key_name",
	"routing_rule_id", "routing_rule_name", "model_router_id", "model_router_name",
	"routing_engines_used", "tool_call_names", "complexity_tier", "complexity_mechanism",
	"app", "user_agent", "cache_debug", "error_details", "guardrail_debug", "metadata",
}

// RunLLMStatsBackfill idempotently backfills historical logs ("general") and
// inference proxy_logs ("proxy") into llm_stat_records using keyset cursors and
// persisted checkpoints in llm_stats_backfill_state.
func (s *RDBLogStore) RunLLMStatsBackfill(ctx context.Context) error {
	if s == nil || s.db == nil || !s.hasLLMStatRecordsTable() {
		return nil
	}
	if err := s.backfillGeneralLogs(ctx); err != nil {
		return err
	}
	return s.backfillProxyLogs(ctx)
}

// RunLLMStatsBackfill delegates historical backfill to the inner store.
func (h *HybridLogStore) RunLLMStatsBackfill(ctx context.Context) error {
	if runner, ok := h.inner.(interface{ RunLLMStatsBackfill(context.Context) error }); ok {
		return runner.RunLLMStatsBackfill(ctx)
	}
	return nil
}

// RunLLMStatsBackfill executes backfill for ClickHouse stores using
// existence filtering so live rows are never overwritten.
func (s *ClickHouseLogStore) RunLLMStatsBackfill(ctx context.Context) error {
	if s == nil || s.RDBLogStore == nil || !s.hasLLMStatRecordsTable() {
		return nil
	}
	if err := s.RDBLogStore.backfillSource(ctx, DashboardSourceGeneral, s.insertMissingStatRecords); err != nil {
		return err
	}
	return s.RDBLogStore.backfillSource(ctx, DashboardSourceProxy, s.insertMissingStatRecords)
}

func (s *RDBLogStore) backfillGeneralLogs(ctx context.Context) error {
	return s.backfillSource(ctx, DashboardSourceGeneral, func(ctx context.Context, records []*LLMStatRecord) error {
		return upsertLLMStatRecordsTx(s.db.WithContext(ctx), records)
	})
}

func (s *RDBLogStore) backfillProxyLogs(ctx context.Context) error {
	return s.backfillSource(ctx, DashboardSourceProxy, func(ctx context.Context, records []*LLMStatRecord) error {
		return upsertLLMStatRecordsTx(s.db.WithContext(ctx), records)
	})
}

func (s *RDBLogStore) loadBackfillState(ctx context.Context, source string) (LLMStatsBackfillState, error) {
	var state LLMStatsBackfillState
	err := s.db.WithContext(ctx).Where("source = ?", source).First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return LLMStatsBackfillState{Source: source}, nil
	}
	return state, err
}

func (s *RDBLogStore) saveBackfillState(ctx context.Context, state *LLMStatsBackfillState) error {
	state.UpdatedAt = time.Now().UTC()
	if s.db.Dialector.Name() == "clickhouse" {
		return s.db.WithContext(ctx).Create(state).Error
	}
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "source"}},
		DoUpdates: clause.AssignmentColumns([]string{"last_timestamp", "last_id", "completed", "rows_migrated", "updated_at"}),
	}).Create(state).Error
}

func (s *RDBLogStore) backfillSource(ctx context.Context, source string, insertFn func(context.Context, []*LLMStatRecord) error) error {
	state, err := s.loadBackfillState(ctx, source)
	if err != nil {
		return fmt.Errorf("llm stats backfill load state (%s): %w", source, err)
	}
	if state.Completed {
		return nil
	}
	dialect := s.db.Dialector.Name()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		var lastTs *time.Time
		var lastID string
		var records []*LLMStatRecord
		var fetchedCount int

		if source == DashboardSourceGeneral {
			q := s.db.WithContext(ctx).Model(&Log{}).Select(backfillLogColumns)
			if state.LastTimestamp != nil {
				ph, arg := timestampBound(dialect, *state.LastTimestamp, cursorTimeBound)
				q = q.Where(fmt.Sprintf("(timestamp > %s OR (timestamp = %s AND id > ?))", ph, ph), arg, arg, state.LastID)
			}
			var rows []*Log
			if err := q.Order("timestamp ASC, id ASC").Limit(llmStatsBackfillBatchSize).Find(&rows).Error; err != nil {
				return fmt.Errorf("llm stats backfill query logs: %w", err)
			}
			fetchedCount = len(rows)
			if fetchedCount > 0 {
				last := rows[fetchedCount-1]
				ts := last.Timestamp
				lastTs = &ts
				lastID = last.ID
				records = buildStatRecordsFromLogs(rows)
			}
		} else {
			if !s.db.Migrator().HasTable(&ProxyLog{}) {
				state.Completed = true
				return s.saveBackfillState(ctx, &state)
			}
			q := s.db.WithContext(ctx).Model(&ProxyLog{}).
				Select(backfillProxyLogColumns).
				Where("LOWER(COALESCE(endpoint_path, '')) LIKE ? AND entry_channel <> ? AND is_passthrough = ?", "%streamgeneratecontent%", "forward_proxy", false)
			if state.LastTimestamp != nil {
				ph, arg := timestampBound(dialect, *state.LastTimestamp, cursorTimeBound)
				q = q.Where(fmt.Sprintf("(timestamp > %s OR (timestamp = %s AND id > ?))", ph, ph), arg, arg, state.LastID)
			}
			var rows []*ProxyLog
			if err := q.Order("timestamp ASC, id ASC").Limit(llmStatsBackfillBatchSize).Find(&rows).Error; err != nil {
				return fmt.Errorf("llm stats backfill query proxy_logs: %w", err)
			}
			fetchedCount = len(rows)
			if fetchedCount > 0 {
				last := rows[fetchedCount-1]
				ts := last.Timestamp
				lastTs = &ts
				lastID = last.ID
				records = buildStatRecordsFromProxyLogs(rows)
			}
		}

		if fetchedCount == 0 {
			state.Completed = true
			if err := s.saveBackfillState(ctx, &state); err != nil {
				return err
			}
			return nil
		}

		if len(records) > 0 {
			if err := insertFn(ctx, records); err != nil {
				return fmt.Errorf("llm stats backfill insert (%s): %w", source, err)
			}
			state.RowsMigrated += int64(len(records))
		}
		state.LastTimestamp = lastTs
		state.LastID = lastID
		if fetchedCount < llmStatsBackfillBatchSize {
			state.Completed = true
		}
		if err := s.saveBackfillState(ctx, &state); err != nil {
			return fmt.Errorf("llm stats backfill save checkpoint (%s): %w", source, err)
		}
		if state.Completed {
			return nil
		}
		if dialect == "sqlite" {
			sqliteYieldBetweenBatches(ctx)
		}
	}
}

func (s *ClickHouseLogStore) insertMissingStatRecords(ctx context.Context, records []*LLMStatRecord) error {
	if len(records) == 0 {
		return nil
	}
	source := records[0].Source
	ids := make([]string, 0, len(records))
	minTS, maxTS := records[0].Timestamp, records[0].Timestamp
	for _, r := range records {
		ids = append(ids, r.ID)
		if r.Timestamp.Before(minTS) {
			minTS = r.Timestamp
		}
		if r.Timestamp.After(maxTS) {
			maxTS = r.Timestamp
		}
	}
	minPH, minArg := timestampBound("clickhouse", minTS, lowerTimeBound)
	maxPH, maxArg := timestampBound("clickhouse", maxTS, upperTimeBound)
	var existingIDs []string
	if err := s.db.WithContext(ctx).Model(&LLMStatRecord{}).
		Where("source = ? AND timestamp >= "+minPH+" AND timestamp <= "+maxPH+" AND id IN ?", source, minArg, maxArg, ids).
		Pluck("id", &existingIDs).Error; err != nil {
		return err
	}
	existing := make(map[string]struct{}, len(existingIDs))
	for _, id := range existingIDs {
		existing[id] = struct{}{}
	}
	missing := make([]*LLMStatRecord, 0, len(records))
	for _, r := range records {
		if _, ok := existing[r.ID]; !ok {
			missing = append(missing, r)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	batchSize, _ := insertBatchSize(s.db, &LLMStatRecord{})
	return s.db.WithContext(ctx).CreateInBatches(&missing, batchSize).Error
}
