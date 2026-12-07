package logstore

import (
	"strconv"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// upsertLLMStatRecordsTx inserts stat records idempotently (DO NOTHING on
// conflict for SQL dialects; plain INSERT for ClickHouse ReplacingMergeTree)
// in chunks respecting maxInsertBindParams.
func upsertLLMStatRecordsTx(tx *gorm.DB, records []*LLMStatRecord) error {
	if len(records) == 0 {
		return nil
	}
	batchSize, _ := insertBatchSize(tx, &LLMStatRecord{})
	if tx.Dialector.Name() == "clickhouse" {
		return tx.CreateInBatches(&records, batchSize).Error
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "source"}, {Name: "id"}},
		DoNothing: true,
	}).CreateInBatches(&records, batchSize).Error
}

const proxyStatRecordUpdatesKey = "__bifrost_proxy_stat_updates"

func popProxyStatUpdates(updates map[string]any) (cleanUpdates map[string]any, statUpdates map[string]any) {
	raw, hasPre := updates[proxyStatRecordUpdatesKey]
	if !hasPre {
		return updates, mapLogUpdatesToStatUpdates(updates, true)
	}
	cleanUpdates = make(map[string]any, len(updates)-1)
	for k, v := range updates {
		if k != proxyStatRecordUpdatesKey {
			cleanUpdates[k] = v
		}
	}
	if pre, ok := raw.(map[string]any); ok {
		return cleanUpdates, pre
	}
	return cleanUpdates, mapLogUpdatesToStatUpdates(cleanUpdates, true)
}

func (s *RDBLogStore) upsertStatRecordsForLogs(tx *gorm.DB, entries []*Log) error {
	if !s.hasLLMStatRecordsTable() || len(entries) == 0 {
		return nil
	}
	return upsertLLMStatRecordsTx(tx, buildStatRecordsFromLogs(entries))
}

func (s *RDBLogStore) upsertStatRecordsForProxyLogs(tx *gorm.DB, entries []*ProxyLog) error {
	if !s.hasLLMStatRecordsTable() || len(entries) == 0 {
		return nil
	}
	return upsertLLMStatRecordsTx(tx, buildStatRecordsFromProxyLogs(entries))
}

// buildStatRecordsFromLogs converts a slice of Logs into LLMStatRecords.
func buildStatRecordsFromLogs(entries []*Log) []*LLMStatRecord {
	records := make([]*LLMStatRecord, 0, len(entries))
	for _, entry := range entries {
		if rec := NewLLMStatRecordFromLog(entry); rec != nil {
			records = append(records, rec)
		}
	}
	return records
}

// buildStatRecordsFromProxyLogs converts eligible inference ProxyLogs into LLMStatRecords.
func buildStatRecordsFromProxyLogs(entries []*ProxyLog) []*LLMStatRecord {
	records := make([]*LLMStatRecord, 0, len(entries))
	for _, entry := range entries {
		if rec := NewLLMStatRecordFromProxyLog(entry); rec != nil {
			records = append(records, rec)
		}
	}
	return records
}

// buildStatUpdateMapFromLogEntry extracts stat-record updates from an Update or
// BatchUpdate payload (either *Log or map[string]any).
func buildStatUpdateMapFromLogEntry(entry any, serialized map[string]any) map[string]any {
	if logPtr, ok := entry.(*Log); ok && logPtr != nil {
		if rec := logPtr.preExtractedStatRecord; rec != nil {
			return statUpdateMapFromRecord(rec)
		}
		if rec := NewLLMStatRecordFromLog(logPtr); rec != nil {
			return statUpdateMapFromRecord(rec)
		}
	}
	return mapLogUpdatesToStatUpdates(serialized, false)
}

func statUpdateMapFromRecord(rec *LLMStatRecord) map[string]any {
	updates := map[string]any{
		"status":              rec.Status,
		"prompt_tokens":       rec.PromptTokens,
		"completion_tokens":   rec.CompletionTokens,
		"total_tokens":        rec.TotalTokens,
		"cached_read_tokens":  rec.CachedReadTokens,
		"cached_write_tokens": rec.CachedWriteTokens,
		"input_cost":          rec.InputCost,
		"output_cost":         rec.OutputCost,
		"additional_cost":     rec.AdditionalCost,
		"is_batch_echo":       rec.IsBatchEcho,
	}
	if rec.Latency != nil {
		updates["latency"] = *rec.Latency
	}
	if rec.UpstreamLatency != nil {
		updates["upstream_latency"] = *rec.UpstreamLatency
	}
	if rec.OverheadLatency != nil {
		updates["overhead_latency"] = *rec.OverheadLatency
	}
	if rec.Cost != nil {
		updates["cost"] = *rec.Cost
	}
	if rec.StopReason != nil {
		updates["stop_reason"] = *rec.StopReason
	}
	if rec.Model != "" {
		updates["model"] = rec.Model
	}
	if rec.Provider != "" {
		updates["provider"] = rec.Provider
	}
	if rec.CanonicalModelName != nil {
		updates["canonical_model_name"] = *rec.CanonicalModelName
	}
	if rec.Alias != nil {
		updates["alias"] = *rec.Alias
	}
	if rec.RoutingEnginesUsedStr != nil {
		updates["routing_engines_used"] = *rec.RoutingEnginesUsedStr
	}
	if rec.ToolCallNamesStr != nil {
		updates["tool_call_names"] = *rec.ToolCallNamesStr
	}
	if rec.CacheHitType != nil {
		updates["cache_hit_type"] = *rec.CacheHitType
	}
	if rec.ErrorType != nil {
		updates["error_type"] = *rec.ErrorType
	}
	if rec.ErrorCode != nil {
		updates["error_code"] = *rec.ErrorCode
	}
	if rec.HTTPStatusCode != nil {
		updates["http_status_code"] = *rec.HTTPStatusCode
	}
	if rec.GuardrailOutcome != nil {
		updates["guardrail_outcome"] = *rec.GuardrailOutcome
	}
	if rec.GuardrailRules != nil {
		updates["guardrail_rules"] = *rec.GuardrailRules
	}
	if rec.GuardrailActions != nil {
		updates["guardrail_actions"] = *rec.GuardrailActions
	}
	if rec.Metadata != nil {
		updates["metadata"] = *rec.Metadata
	}
	return updates
}

var directStatScalarColumns = map[string]struct{}{
	"parent_request_id": {}, "fallback_index": {}, "session_id": {}, "agent_correlation_id": {},
	"object_type": {}, "is_passthrough": {}, "status": {}, "stop_reason": {},
	"provider": {}, "model": {}, "canonical_model_name": {}, "alias": {}, "stream": {},
	"latency": {}, "upstream_latency": {}, "overhead_latency": {},
	"prompt_tokens": {}, "completion_tokens": {}, "total_tokens": {}, "cached_read_tokens": {},
	"cost": {}, "input_cost": {}, "output_cost": {}, "additional_cost": {},
	"selected_key_id": {}, "selected_key_name": {}, "virtual_key_id": {}, "virtual_key_name": {},
	"routing_rule_id": {}, "routing_rule_name": {}, "model_router_id": {}, "model_router_name": {},
	"routing_engines_used": {}, "tool_call_names": {}, "complexity_tier": {}, "complexity_mechanism": {},
	"user_id": {}, "user_name": {}, "team_id": {}, "team_name": {}, "team_ids": {}, "team_names": {},
	"customer_id": {}, "customer_name": {}, "customer_ids": {}, "customer_names": {},
	"business_unit_id": {}, "business_unit_name": {}, "business_unit_ids": {}, "business_unit_names": {},
	"project_id": {}, "project_name": {}, "app": {}, "user_agent": {},
}

func mapLogUpdatesToStatUpdates(updates map[string]any, isProxy bool) map[string]any {
	if len(updates) == 0 {
		return nil
	}
	statUpdates := make(map[string]any, len(updates))
	for k, v := range updates {
		if _, ok := directStatScalarColumns[k]; ok {
			statUpdates[k] = v
		}
	}
	if rawTU, ok := updates["token_usage"].(string); ok && rawTU != "" {
		var u schemas.BifrostLLMUsage
		if sonic.UnmarshalString(rawTU, &u) == nil && u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedWriteTokens > 0 {
			statUpdates["cached_write_tokens"] = u.PromptTokensDetails.CachedWriteTokens
		}
	}
	if rawCD, ok := updates["cache_debug"].(string); ok && rawCD != "" {
		if hitType := extractCacheHitType(nil, rawCD); hitType != nil {
			statUpdates["cache_hit_type"] = *hitType
		}
	}
	var fallbackStatus *int
	if isProxy {
		if sc, ok := updates["status_code"].(int); ok && sc > 0 {
			if st, _ := updates["status"].(string); st == "error" || st == "cancelled" || st == "blocked" {
				fallbackStatus = &sc
			}
		}
	}
	var extractedErrType *string
	if rawED, ok := updates["error_details"].(string); ok && rawED != "" {
		errType, errCode, httpStatus := extractErrorMetadata(nil, rawED, fallbackStatus)
		extractedErrType = errType
		if errType != nil {
			statUpdates["error_type"] = *errType
		}
		if errCode != nil {
			statUpdates["error_code"] = *errCode
		}
		if httpStatus != nil {
			statUpdates["http_status_code"] = *httpStatus
		}
	} else if fallbackStatus != nil {
		statUpdates["http_status_code"] = *fallbackStatus
	}
	if rawGD, ok := updates["guardrail_debug"].(string); ok && rawGD != "" {
		outcome, rules, actions := extractGuardrailMetadata(nil, rawGD, extractedErrType)
		if outcome != nil {
			statUpdates["guardrail_outcome"] = *outcome
		}
		if rules != nil {
			statUpdates["guardrail_rules"] = *rules
		}
		if actions != nil {
			statUpdates["guardrail_actions"] = *actions
		}
	} else if extractedErrType != nil && *extractedErrType == guardrailInterventionErrorType {
		statUpdates["guardrail_outcome"] = GuardrailOutcomeBlocked
	}
	if rawBD, ok := updates["batch_debug"].(string); ok && rawBD != "" {
		if extractIsBatchEcho(nil, rawBD) {
			statUpdates["is_batch_echo"] = true
		}
	}
	if rawMeta, ok := updates["metadata"].(string); ok {
		if sanitized := sanitizeStatMetadataJSON(nil, &rawMeta); sanitized != nil {
			statUpdates["metadata"] = *sanitized
		}
	}
	return statUpdates
}

func (s *RDBLogStore) syncStatRecordUpdatesTx(tx *gorm.DB, source, id string, statUpdates map[string]any) error {
	if !s.hasLLMStatRecordsTable() || len(statUpdates) == 0 || id == "" {
		return nil
	}
	return tx.Model(&LLMStatRecord{}).
		Where("source = ? AND id = ?", source, id).
		Updates(statUpdates).Error
}

func (s *RDBLogStore) syncStatRecordFromLogUpdateTx(tx *gorm.DB, id string, entry any, serialized any) error {
	if !s.hasLLMStatRecordsTable() {
		return nil
	}
	var serializedMap map[string]any
	if m, ok := serialized.(map[string]any); ok {
		serializedMap = m
	} else if m2, ok := entry.(map[string]any); ok {
		serializedMap = m2
	}
	statUpdates := buildStatUpdateMapFromLogEntry(entry, serializedMap)
	return s.syncStatRecordUpdatesTx(tx, DashboardSourceGeneral, id, statUpdates)
}

func (s *RDBLogStore) syncStatRecordFromProxyUpdateTx(tx *gorm.DB, id string, preExtracted *LLMStatRecord, updates map[string]any) error {
	if !s.hasLLMStatRecordsTable() {
		return nil
	}
	var statUpdates map[string]any
	if preExtracted != nil {
		statUpdates = statUpdateMapFromRecord(preExtracted)
	} else {
		statUpdates = mapLogUpdatesToStatUpdates(updates, true)
	}
	return s.syncStatRecordUpdatesTx(tx, DashboardSourceProxy, id, statUpdates)
}

// syncStatRecordCostBulkTx updates costs on llm_stat_records for source="general"
// inside the same transaction as logs BulkUpdateCost.
func (s *RDBLogStore) syncStatRecordCostBulkTx(tx *gorm.DB, updates map[string]CostUpdate) error {
	if !s.hasLLMStatRecordsTable() || len(updates) == 0 {
		return nil
	}
	if tx.Dialector.Name() == "postgres" {
		ids := make([]string, 0, len(updates))
		for id := range updates {
			ids = append(ids, id)
		}
		const colsPerRow = 5
		for start := 0; start < len(ids); start += bulkUpdateCostChunkSize {
			end := min(start+bulkUpdateCostChunkSize, len(ids))
			chunkIDs := ids[start:end]
			var b strings.Builder
			args := make([]any, 0, len(chunkIDs)*colsPerRow)
			b.WriteString("UPDATE llm_stat_records SET cost = v.cost, input_cost = v.input_cost, output_cost = v.output_cost, additional_cost = v.additional_cost FROM (VALUES ")
			for i, id := range chunkIDs {
				if i > 0 {
					b.WriteByte(',')
				}
				off := i * colsPerRow
				b.WriteString("($")
				b.WriteString(strconv.Itoa(off + 1))
				b.WriteString("::text,$")
				b.WriteString(strconv.Itoa(off + 2))
				b.WriteString("::float8,$")
				b.WriteString(strconv.Itoa(off + 3))
				b.WriteString("::float8,$")
				b.WriteString(strconv.Itoa(off + 4))
				b.WriteString("::float8,$")
				b.WriteString(strconv.Itoa(off + 5))
				b.WriteString("::float8)")
				u := updates[id]
				args = append(args, id, u.Total, u.Input, u.Output, u.Additional)
			}
			b.WriteString(") AS v(id, cost, input_cost, output_cost, additional_cost) WHERE llm_stat_records.source = 'general' AND llm_stat_records.id = v.id")
			if err := tx.Exec(b.String(), args...).Error; err != nil {
				return err
			}
		}
		return nil
	}
	for id, u := range updates {
		if err := tx.Model(&LLMStatRecord{}).
			Where("source = ? AND id = ?", DashboardSourceGeneral, id).
			Updates(map[string]any{
				"cost":            u.Total,
				"input_cost":      u.Input,
				"output_cost":     u.Output,
				"additional_cost": u.Additional,
			}).Error; err != nil {
			return err
		}
	}
	return nil
}

// flushLLMStatRecordsTx removes stale in-progress ("processing") stat rows
// older than since for the given source when Flush/FlushProxyLogs reaps abandoned rows.
func (s *RDBLogStore) flushLLMStatRecordsTx(tx *gorm.DB, source string, since time.Time) error {
	if !s.hasLLMStatRecordsTable() {
		return nil
	}
	return tx.Where("source = ? AND status = ? AND created_at < ?", source, "processing", since).
		Delete(&LLMStatRecord{}).Error
}

func mergePreExtractedStatFields(dst, src *LLMStatRecord) {
	if dst == nil || src == nil {
		return
	}
	if src.CachedWriteTokens > 0 {
		dst.CachedWriteTokens = src.CachedWriteTokens
	}
	if src.IsBatchEcho {
		dst.IsBatchEcho = true
	}
	if src.CacheHitType != nil {
		dst.CacheHitType = cloneStringPtr(src.CacheHitType)
	}
	if src.ErrorType != nil {
		dst.ErrorType = cloneStringPtr(src.ErrorType)
	}
	if src.ErrorCode != nil {
		dst.ErrorCode = cloneStringPtr(src.ErrorCode)
	}
	if src.HTTPStatusCode != nil {
		dst.HTTPStatusCode = cloneIntPtr(src.HTTPStatusCode)
	}
	if src.GuardrailOutcome != nil {
		dst.GuardrailOutcome = cloneStringPtr(src.GuardrailOutcome)
	}
	if src.GuardrailRules != nil {
		dst.GuardrailRules = cloneStringPtr(src.GuardrailRules)
	}
	if src.GuardrailActions != nil {
		dst.GuardrailActions = cloneStringPtr(src.GuardrailActions)
	}
	if src.Metadata != nil {
		dst.Metadata = cloneStringPtr(src.Metadata)
	}
}

func applyStatMapToRecord(rec *LLMStatRecord, updates map[string]any) {
	if rec == nil || len(updates) == 0 {
		return
	}
	if v, ok := updates["cached_write_tokens"].(int); ok && v > 0 {
		rec.CachedWriteTokens = v
	}
	if v, ok := updates["cache_hit_type"].(string); ok && v != "" {
		rec.CacheHitType = &v
	}
	if v, ok := updates["error_type"].(string); ok && v != "" {
		rec.ErrorType = &v
	}
	if v, ok := updates["error_code"].(string); ok && v != "" {
		rec.ErrorCode = &v
	}
	if v, ok := updates["http_status_code"].(int); ok && v > 0 {
		rec.HTTPStatusCode = &v
	}
	if v, ok := updates["guardrail_outcome"].(string); ok && v != "" {
		rec.GuardrailOutcome = &v
	}
	if v, ok := updates["guardrail_rules"].(string); ok && v != "" {
		rec.GuardrailRules = &v
	}
	if v, ok := updates["guardrail_actions"].(string); ok && v != "" {
		rec.GuardrailActions = &v
	}
	if v, ok := updates["is_batch_echo"].(bool); ok && v {
		rec.IsBatchEcho = true
	}
	if v, ok := updates["metadata"].(string); ok && v != "" {
		rec.Metadata = &v
	}
}
