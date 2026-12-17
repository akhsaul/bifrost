package logstore

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"gorm.io/gorm"
)

var statTerminalStatuses = []string{"success", "error", "cancelled", "blocked"}
var statFailedStatuses = []string{"error", "cancelled", "blocked"}

// hasLLMStatRecordsTable reports whether llm_stat_records exists in the active DB.
// In production this is set once at store initialization after migrations; in
// lightweight unit tests that only AutoMigrate(&Log{}), it returns false so
// legacy log-table fixtures continue working without altering unrelated tests.
func (s *RDBLogStore) hasLLMStatRecordsTable() bool {
	if s == nil || s.db == nil {
		return false
	}
	switch s.statRecordsTableState.Load() {
	case 1:
		return false
	case 2:
		return true
	}
	has := s.db.Migrator().HasTable(&LLMStatRecord{})
	if has {
		s.statRecordsTableState.Store(2)
	} else {
		s.statRecordsTableState.Store(1)
	}
	return has
}

func (s *RDBLogStore) useStatRecords(filters SearchFilters) bool {
	if filters.Source == DashboardSourceProxy || filters.Source == DashboardSourceAll {
		return true
	}
	// llm_stat_records does not store per-match guardrail fields (actions/rule_ids/profile_ids/phases)
	// or safeguard classifier metadata; fall back to the logs table so /api/logs/stats and histograms
	// stay consistent with /api/logs when any of these filters are active.
	if len(filters.GuardrailActions) > 0 ||
		len(filters.GuardrailRuleIDs) > 0 ||
		len(filters.GuardrailProfileIDs) > 0 ||
		len(filters.GuardrailPhases) > 0 ||
		filters.SafeguardClassifierOnly {
		return false
	}
	return s.hasLLMStatRecordsTable()
}

func (s *RDBLogStore) useStatRecordsForDistinct(ctx context.Context) bool {
	source := DashboardSourceFromContext(ctx)
	if source == DashboardSourceProxy || source == DashboardSourceAll {
		return true
	}
	if source == DashboardSourceGeneral {
		return s.hasLLMStatRecordsTable()
	}
	return false
}

// scopedStatsDB starts a DAC- and hidden-request-type-scoped query against llm_stat_records.
func (s *RDBLogStore) scopedStatsDB(ctx context.Context) *gorm.DB {
	db := s.ScopedDB(ctx).Model(&LLMStatRecord{})
	if types := HiddenRequestTypesFromContext(ctx); len(types) > 0 {
		db = db.Where("object_type NOT IN ?", types)
	}
	return db
}

func applyStatSourceFilter(q *gorm.DB, source string) *gorm.DB {
	switch strings.TrimSpace(source) {
	case DashboardSourceAll:
		return q
	case DashboardSourceProxy:
		return q.Where("source = ?", DashboardSourceProxy)
	default:
		return q.Where("source = ?", DashboardSourceGeneral)
	}
}

// applyStatRecordFilters applies all SearchFilters predicates onto a query targeting
// llm_stat_records (including source scoping, DAC joins, fallback chains, and metadata).
func (s *RDBLogStore) applyStatRecordFilters(baseQuery *gorm.DB, filters SearchFilters) *gorm.DB {
	baseQuery = applyStatSourceFilter(baseQuery, filters.Source)
	dialect := s.db.Dialector.Name()

	if filters.RealtimeInputItemID != "" {
		switch dialect {
		case "postgres":
			fragment, _ := sonic.Marshal(map[string]any{"realtime_input_items": []map[string]string{{"id": filters.RealtimeInputItemID}}})
			baseQuery = baseQuery.Where("metadata IS JSON OBJECT AND metadata::jsonb @> ?::jsonb", string(fragment))
		case "clickhouse":
			baseQuery = baseQuery.Where("isValidJSON(metadata) AND arrayExists(item -> JSONExtractString(item, 'id') = ?, JSONExtractArrayRaw(ifNull(metadata, '{}'), 'realtime_input_items'))", filters.RealtimeInputItemID)
		default:
			baseQuery = baseQuery.Where("json_valid(metadata) AND EXISTS (SELECT 1 FROM json_each(metadata, '$.realtime_input_items') AS realtime_item WHERE json_extract(realtime_item.value, '$.id') = ?)", filters.RealtimeInputItemID)
		}
	}
	if len(filters.Providers) > 0 {
		baseQuery = baseQuery.Where("provider IN ?", filters.Providers)
	}
	if len(filters.Models) > 0 {
		baseQuery = baseQuery.Where("(model IN ? OR canonical_model_name IN ?)", filters.Models, filters.Models)
	}
	if len(filters.Aliases) > 0 {
		baseQuery = baseQuery.Where("alias IN ?", filters.Aliases)
	}
	if len(filters.Status) > 0 {
		baseQuery = baseQuery.Where("status IN ?", filters.Status)
	}
	if len(filters.StopReasons) > 0 {
		baseQuery = baseQuery.Where("stop_reason IN ?", filters.StopReasons)
	}
	if len(filters.ComplexityTiers) > 0 {
		baseQuery = baseQuery.Where("complexity_tier IN ?", filters.ComplexityTiers)
	}
	if len(filters.ComplexityMechanisms) > 0 {
		baseQuery = baseQuery.Where("complexity_mechanism IN ?", filters.ComplexityMechanisms)
	}
	if len(filters.ModelRouterIDs) > 0 {
		baseQuery = baseQuery.Where("model_router_id IN ?", filters.ModelRouterIDs)
	}
	if len(filters.AgentNames) > 0 {
		baseQuery = s.applyAgentContextFilter(baseQuery, filters.AgentNames, filters.StartTime, filters.EndTime)
	}
	if filters.SessionID != "" {
		baseQuery = baseQuery.Where("session_id = ?", filters.SessionID)
	}
	if filters.AgentCorrelationID != "" {
		baseQuery = baseQuery.Where("agent_correlation_id = ?", filters.AgentCorrelationID)
	}
	if len(filters.Objects) > 0 {
		baseQuery = applyObjectsFilter(baseQuery, filters.Objects)
	}
	if filters.ParentRequestID != "" {
		baseQuery = baseQuery.Where("parent_request_id = ? AND id <> parent_request_id", filters.ParentRequestID)
		if filters.FallbackHopsOnly {
			baseQuery = baseQuery.Where("fallback_index > 0")
		}
	} else if filters.RootsOnly && filters.RequestID == "" {
		baseQuery = s.applyStatRootsOnlyFilter(baseQuery, filters)
	}
	if filters.SessionGroupingActive() {
		baseQuery = s.applyStatSessionRootFilter(baseQuery, filters)
	}
	if len(filters.SelectedKeyIDs) > 0 {
		baseQuery = baseQuery.Where("selected_key_id IN ?", filters.SelectedKeyIDs)
	}
	if len(filters.VirtualKeyIDs) > 0 {
		baseQuery = baseQuery.Where("virtual_key_id IN ?", filters.VirtualKeyIDs)
	}
	if len(filters.RoutingRuleIDs) > 0 {
		baseQuery = baseQuery.Where("routing_rule_id IN ?", filters.RoutingRuleIDs)
	}
	if len(filters.TeamIDs) > 0 {
		sqlStr, args := dimensionMembershipFilterSQL(dialect, "team_id", "team_ids", filters.TeamIDs)
		baseQuery = baseQuery.Where(sqlStr, args...)
	}
	if len(filters.CustomerIDs) > 0 {
		sqlStr, args := dimensionMembershipFilterSQL(dialect, "customer_id", "customer_ids", filters.CustomerIDs)
		baseQuery = baseQuery.Where(sqlStr, args...)
	}
	if len(filters.UserIDs) > 0 {
		baseQuery = baseQuery.Where("user_id IN ?", filters.UserIDs)
	}
	if len(filters.ProjectIDs) > 0 {
		baseQuery = baseQuery.Where("project_id IN ?", filters.ProjectIDs)
	}
	if len(filters.TopicIDs) > 0 {
		baseQuery = applyTopicFilter(baseQuery, filters.TopicIDs)
	}
	if len(filters.BusinessUnitIDs) > 0 {
		sqlStr, args := dimensionMembershipFilterSQL(dialect, "business_unit_id", "business_unit_ids", filters.BusinessUnitIDs)
		baseQuery = baseQuery.Where(sqlStr, args...)
	}
	if len(filters.UserAgents) > 0 {
		baseQuery = baseQuery.Where("user_agent IN ?", filters.UserAgents)
	}
	if len(filters.Apps) > 0 {
		baseQuery = baseQuery.Where("app IN ?", filters.Apps)
	}
	if len(filters.RoutingEngineUsed) > 0 {
		baseQuery = applyCommaListOverlapFilter(baseQuery, dialect, "routing_engines_used", filters.RoutingEngineUsed)
	}
	if len(filters.ToolCallNames) > 0 {
		baseQuery = applyCommaListOverlapFilter(baseQuery, dialect, "tool_call_names", filters.ToolCallNames)
	}
	if filters.RequestID != "" {
		baseQuery = baseQuery.Where("id = ?", filters.RequestID)
	} else {
		if filters.StartTime != nil {
			placeholder, arg := timestampBound(dialect, *filters.StartTime, lowerTimeBound)
			baseQuery = baseQuery.Where("timestamp >= "+placeholder, arg)
		}
		if filters.EndTime != nil {
			placeholder, arg := timestampBound(dialect, *filters.EndTime, upperTimeBound)
			baseQuery = baseQuery.Where("timestamp <= "+placeholder, arg)
		}
	}
	if filters.MinLatency != nil {
		baseQuery = baseQuery.Where("latency >= ?", *filters.MinLatency)
	}
	if filters.MaxLatency != nil {
		baseQuery = baseQuery.Where("latency <= ?", *filters.MaxLatency)
	}
	if filters.MinTokens != nil {
		baseQuery = baseQuery.Where("total_tokens >= ?", *filters.MinTokens)
	}
	if filters.MaxTokens != nil {
		baseQuery = baseQuery.Where("total_tokens <= ?", *filters.MaxTokens)
	}
	if filters.MinCost != nil {
		baseQuery = baseQuery.Where("cost >= ?", *filters.MinCost)
	}
	if filters.MaxCost != nil {
		baseQuery = baseQuery.Where("cost <= ?", *filters.MaxCost)
	}
	if filters.MissingCostOnly {
		baseQuery = baseQuery.Where("(cost IS NULL OR cost <= 0) AND status NOT IN ('error') AND is_batch_echo = ?", false)
	}
	if len(filters.CacheHitTypes) > 0 {
		valid := make([]string, 0, len(filters.CacheHitTypes))
		for _, t := range filters.CacheHitTypes {
			if t == "direct" || t == "semantic" {
				valid = append(valid, t)
			}
		}
		if len(valid) > 0 {
			baseQuery = baseQuery.Where("cache_hit_type IN ?", valid)
		}
	}
	if len(filters.ErrorTypes) > 0 {
		baseQuery = baseQuery.Where("error_type IN ?", filters.ErrorTypes)
	}
	if len(filters.ErrorCodes) > 0 {
		baseQuery = baseQuery.Where("error_code IN ?", filters.ErrorCodes)
	}
	if len(filters.StatusCodes) > 0 {
		baseQuery = baseQuery.Where("http_status_code IN ?", filters.StatusCodes)
	}
	if len(filters.GuardrailOutcomes) > 0 {
		var outcomeVals []string
		hasBlocked := slices.Contains(filters.GuardrailOutcomes, GuardrailOutcomeBlocked)
		hasDetected := slices.Contains(filters.GuardrailOutcomes, GuardrailOutcomeDetected)
		if hasBlocked {
			outcomeVals = append(outcomeVals, GuardrailOutcomeBlocked)
		}
		if hasDetected {
			outcomeVals = append(outcomeVals, GuardrailOutcomeDetected)
		}
		if hasBlocked || hasDetected {
			outcomeVals = append(outcomeVals, GuardrailOutcomeBlocked+","+GuardrailOutcomeDetected)
			baseQuery = baseQuery.Where("guardrail_outcome IN ?", outcomeVals)
		} else {
			baseQuery = baseQuery.Where("1 = 0")
		}
	}
	if filters.ContentSearch != "" {
		like := "%" + strings.ToLower(filters.ContentSearch) + "%"
		var generalExpr string
		var generalArgs []any
		if dialect == "postgres" {
			generalExpr = fmt.Sprintf("id IN (SELECT id FROM logs WHERE to_tsvector('simple', left(content_summary, %d)) @@ plainto_tsquery('simple', ?))", ftsInputCharLimit)
			generalArgs = []any{filters.ContentSearch}
		} else {
			generalExpr = "id IN (SELECT id FROM logs WHERE content_summary LIKE ?)"
			generalArgs = []any{"%" + filters.ContentSearch + "%"}
		}
		proxyExpr := "id IN (SELECT id FROM proxy_logs WHERE LOWER(COALESCE(content_summary, '')) LIKE ? OR LOWER(COALESCE(request_body, '')) LIKE ? OR LOWER(COALESCE(response_body, '')) LIKE ?)"
		switch strings.TrimSpace(filters.Source) {
		case DashboardSourceProxy:
			baseQuery = baseQuery.Where(proxyExpr, like, like, like)
		case DashboardSourceAll:
			args := append([]any{}, generalArgs...)
			args = append(args, like, like, like)
			baseQuery = baseQuery.Where("((source = 'general' AND "+generalExpr+") OR (source = 'proxy' AND "+proxyExpr+"))", args...)
		default:
			baseQuery = baseQuery.Where(generalExpr, generalArgs...)
		}
	}
	if len(filters.MetadataFilters) > 0 {
		var metadataConds []string
		var metadataArgs [][]interface{}
		for key, values := range filters.MetadataFilters {
			if !isValidMetadataKey(key) || len(values) == 0 {
				continue
			}
			if len(values) > MaxMetadataFilterValuesPerKey {
				values = values[:MaxMetadataFilterValuesPerKey]
			}
			conds := make([]string, 0, len(values))
			args := make([]interface{}, 0, len(values)*4)
			for _, value := range values {
				cond, condArgs := metadataValueCondition(dialect, key, value)
				conds = append(conds, cond)
				args = append(args, condArgs...)
			}
			metadataConds = append(metadataConds, "("+strings.Join(conds, " OR ")+")")
			metadataArgs = append(metadataArgs, args)
		}
		if len(metadataConds) > 0 {
			switch dialect {
			case "postgres":
				baseQuery = baseQuery.Where("metadata IS NOT NULL AND metadata IS JSON OBJECT")
			case "clickhouse":
				baseQuery = baseQuery.Where("metadata IS NOT NULL AND isValidJSON(metadata)")
			default:
				baseQuery = baseQuery.Where("metadata IS NOT NULL AND json_valid(metadata) AND json_type(metadata) = 'object'")
			}
			for i, cond := range metadataConds {
				baseQuery = baseQuery.Where(cond, metadataArgs[i]...)
			}
		}
	}
	return baseQuery
}

func (s *RDBLogStore) applyStatRootsOnlyFilter(baseQuery *gorm.DB, filters SearchFilters) *gorm.DB {
	ctx := baseQuery.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}
	cond, sub := s.statChainRootCondition(ctx, filters, "llm_stat_records")
	return baseQuery.Where(cond, sub)
}

func (s *RDBLogStore) applyStatSessionRootFilter(baseQuery *gorm.DB, filters SearchFilters) *gorm.DB {
	ctx := baseQuery.Statement.Context
	if ctx == nil {
		ctx = context.Background()
	}
	peerFilters := filters
	peerFilters.RootsOnly = false
	peerFilters.GroupSessions = false
	peerFilters.ParentRequestID = ""

	if s.db.Dialector.Name() == "clickhouse" {
		chainRoot, parents := s.statChainRootCondition(ctx, peerFilters, "llm_stat_records")
		roots := s.applyStatRecordFilters(s.scopedStatsDB(ctx), peerFilters).
			Where("session_id IS NOT NULL AND session_id <> ''").
			Where(chainRoot, parents).
			Select("argMin(id, (timestamp, id)) AS id").
			Group("session_id")
		return baseQuery.Where("(session_id IS NULL OR session_id = '' OR id IN (?))", roots)
	}

	chainRoot, parents := s.statChainRootCondition(ctx, peerFilters, "sess")
	peers := s.applyStatRecordFilters(s.scopedStatsDB(ctx).Table("llm_stat_records AS sess").Select("1"), peerFilters).
		Where("sess.session_id = llm_stat_records.session_id").
		Where("(sess.timestamp < llm_stat_records.timestamp OR (sess.timestamp = llm_stat_records.timestamp AND sess.id < llm_stat_records.id))").
		Where(chainRoot, parents)
	return baseQuery.Where("(llm_stat_records.session_id IS NULL OR llm_stat_records.session_id = '' OR NOT EXISTS (?))", peers)
}

func (s *RDBLogStore) statChainRootCondition(ctx context.Context, filters SearchFilters, alias string) (string, *gorm.DB) {
	parentFilters := filters
	parentFilters.RootsOnly = false
	parentFilters.GroupSessions = false
	parentFilters.ParentRequestID = ""

	if s.db.Dialector.Name() == "clickhouse" {
		parents := s.applyStatRecordFilters(s.scopedStatsDB(ctx).Select("id"), parentFilters)
		return fmt.Sprintf("(%[1]s.parent_request_id IS NULL OR %[1]s.parent_request_id = %[1]s.id OR %[1]s.parent_request_id NOT IN (?))", alias), parents
	}

	parentAlias := "parent_" + alias
	parents := s.applyStatRecordFilters(s.scopedStatsDB(ctx).Table("llm_stat_records AS "+parentAlias).Select("1"), parentFilters).
		Where(parentAlias + ".id = " + alias + ".parent_request_id")
	return fmt.Sprintf("(%[1]s.parent_request_id IS NULL OR %[1]s.parent_request_id = %[1]s.id OR NOT EXISTS (?))", alias), parents
}

func statTableFanoutFrom(fromSQL string) string {
	if fromSQL == "" {
		return ""
	}
	s := strings.ReplaceAll(fromSQL, "FROM logs", "FROM llm_stat_records")
	s = strings.ReplaceAll(s, ") AS logs", ") AS llm_stat_records")
	return s
}

func (src dimensionReadSource) baseForStats(db *gorm.DB) *gorm.DB {
	if src.FromSQL == "" {
		return db.Model(&LLMStatRecord{})
	}
	from := statTableFanoutFrom(src.FromSQL)
	tx := db.Table("?", gorm.Expr(from))
	tx.Statement.Table = "llm_stat_records"
	return tx
}

func (s *RDBLogStore) aggregateStatCacheHits(ctx context.Context, filters SearchFilters) (*int64, *int64, error) {
	var result struct {
		DirectHits   sql.NullInt64 `gorm:"column:direct_hits"`
		SemanticHits sql.NullInt64 `gorm:"column:semantic_hits"`
	}
	q := s.scopedStatsDB(ctx).Where("status IN ?", statTerminalStatuses)
	q = s.applyStatRecordFilters(q, filters)
	q = q.Where("cache_hit_type IS NOT NULL AND cache_hit_type != ''")
	if err := q.Select(
		`SUM(CASE WHEN cache_hit_type = 'direct' THEN 1 ELSE 0 END) AS direct_hits, ` +
			`SUM(CASE WHEN cache_hit_type = 'semantic' THEN 1 ELSE 0 END) AS semantic_hits`,
	).Scan(&result).Error; err != nil {
		return nil, nil, fmt.Errorf("failed to aggregate stat cache-hit stats: %w", err)
	}
	if !result.DirectHits.Valid && !result.SemanticHits.Valid {
		return nil, nil, nil
	}
	direct := result.DirectHits.Int64
	semantic := result.SemanticHits.Int64
	return &direct, &semantic, nil
}

func (s *RDBLogStore) getStatStats(ctx context.Context, filters SearchFilters) (*SearchStats, error) {
	baseQuery := s.applyStatRecordFilters(s.scopedStatsDB(ctx), filters)

	var totalCount int64
	if err := baseQuery.Count(&totalCount).Error; err != nil {
		return nil, err
	}

	stats := &SearchStats{
		TotalRequests: totalCount,
	}

	if totalCount > 0 {
		var result struct {
			CompletedCount   sql.NullInt64   `gorm:"column:completed_count"`
			SuccessCount     sql.NullInt64   `gorm:"column:success_count"`
			AvgLatency       sql.NullFloat64 `gorm:"column:avg_latency"`
			TotalTokens      sql.NullInt64   `gorm:"column:total_tokens"`
			PromptTokens     sql.NullInt64   `gorm:"column:prompt_tokens"`
			CompletionTokens sql.NullInt64   `gorm:"column:completion_tokens"`
			TotalCost        sql.NullFloat64 `gorm:"column:total_cost"`
		}

		statsQuery := s.applyStatRecordFilters(s.scopedStatsDB(ctx), filters).
			Where("status IN ?", statTerminalStatuses)
		if err := statsQuery.Select(`
			COUNT(*) as completed_count,
			SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END) as success_count,
			AVG(latency) as avg_latency,
			SUM(total_tokens) as total_tokens,
			SUM(prompt_tokens) as prompt_tokens,
			SUM(completion_tokens) as completion_tokens,
			SUM(cost) as total_cost
		`).Scan(&result).Error; err != nil {
			return nil, err
		}

		completedCount := result.CompletedCount.Int64
		stats.CacheHitRateTotalRequests = &completedCount
		if completedCount > 0 {
			stats.SuccessRate = float64(result.SuccessCount.Int64) / float64(completedCount) * 100
			if result.AvgLatency.Valid {
				stats.AverageLatency = result.AvgLatency.Float64
			}
			if result.TotalTokens.Valid {
				stats.TotalTokens = result.TotalTokens.Int64
			}
			if result.PromptTokens.Valid {
				stats.PromptTokens = result.PromptTokens.Int64
			}
			if result.CompletionTokens.Valid {
				stats.CompletionTokens = result.CompletionTokens.Int64
			}
			if result.TotalCost.Valid {
				stats.TotalCost = result.TotalCost.Float64
			}
		}

		if filters.ParentRequestID != "" {
			stats.UserFacingSuccessRate = stats.SuccessRate
		} else {
			var userFacingResult struct {
				TotalUserRequests      sql.NullInt64 `gorm:"column:total_user_requests"`
				SuccessfulUserRequests sql.NullInt64 `gorm:"column:successful_user_requests"`
			}
			userFacingQuery := s.applyStatRecordFilters(s.scopedStatsDB(ctx), filters).
				Where("fallback_index = ?", 0).
				Where("status IN ?", statTerminalStatuses)

			innerJoin := `LEFT JOIN (
				SELECT DISTINCT parent_request_id
				FROM llm_stat_records
				WHERE status = 'success' AND parent_request_id IS NOT NULL`
			var innerArgs []interface{}
			switch strings.TrimSpace(filters.Source) {
			case DashboardSourceAll:
			case DashboardSourceProxy:
				innerJoin += " AND source = ?"
				innerArgs = append(innerArgs, DashboardSourceProxy)
			default:
				innerJoin += " AND source = ?"
				innerArgs = append(innerArgs, DashboardSourceGeneral)
			}
			if hidden := HiddenRequestTypesFromContext(ctx); len(hidden) > 0 {
				innerJoin += " AND object_type NOT IN ?"
				innerArgs = append(innerArgs, hidden)
			}
			if filters.StartTime != nil {
				ph, arg := timestampBound(s.db.Dialector.Name(), *filters.StartTime, lowerTimeBound)
				innerJoin += " AND timestamp >= " + ph
				innerArgs = append(innerArgs, arg)
			}
			if filters.EndTime != nil {
				ph, arg := timestampBound(s.db.Dialector.Name(), *filters.EndTime, upperTimeBound)
				innerJoin += " AND timestamp <= " + ph
				innerArgs = append(innerArgs, arg)
			}
			innerJoin += `) fallback_success ON fallback_success.parent_request_id = llm_stat_records.id`
			userFacingQuery = userFacingQuery.Joins(innerJoin, innerArgs...)
			if err := userFacingQuery.Select(`
				COUNT(DISTINCT llm_stat_records.id) as total_user_requests,
				COUNT(DISTINCT CASE
					WHEN llm_stat_records.status = 'success' OR fallback_success.parent_request_id IS NOT NULL THEN llm_stat_records.id
					ELSE NULL
				END) as successful_user_requests
			`).Scan(&userFacingResult).Error; err != nil {
				return nil, err
			}
			stats.UserFacingTotalRequests = userFacingResult.TotalUserRequests.Int64
			if userFacingResult.TotalUserRequests.Int64 > 0 {
				stats.UserFacingSuccessRate = float64(userFacingResult.SuccessfulUserRequests.Int64) / float64(userFacingResult.TotalUserRequests.Int64) * 100
			}
		}
	}

	direct, semantic, err := s.aggregateStatCacheHits(ctx, filters)
	if err != nil {
		s.logger.Warn(fmt.Sprintf("logstore: failed to aggregate stat cache-hit stats, skipping: %s", err))
	} else if direct != nil || semantic != nil {
		stats.DirectCacheHits = direct
		stats.SemanticCacheHits = semantic
	}

	return stats, nil
}

// GetDistinctProviders returns unique non-empty provider values observed in recent logs/stats.
func (s *RDBLogStore) GetDistinctProviders(ctx context.Context, limit int, query string) ([]string, error) {
	if limit <= 0 {
		limit = defaultMaxSearchLimit
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -defaultFilterDataCutoffDays)
	var providers []string
	var q *gorm.DB
	if s.useStatRecordsForDistinct(ctx) {
		q = applyStatSourceFilter(s.scopedStatsDB(ctx), DashboardSourceFromContext(ctx)).
			Where("provider IS NOT NULL AND provider != '' AND timestamp >= ?", cutoff).
			Distinct("provider")
	} else {
		q = s.scopedLogsDB(ctx).Model(&Log{}).
			Where("provider IS NOT NULL AND provider != '' AND timestamp >= ?", cutoff).
			Distinct("provider")
	}
	if query != "" {
		q = s.applyLikeFilter(q, "provider", query)
	}
	if err := q.Order("provider ASC").Limit(limit).Pluck("provider", &providers).Error; err != nil {
		return nil, fmt.Errorf("failed to get distinct providers: %w", err)
	}
	return providers, nil
}

func (s *RDBLogStore) distinctStatStrings(ctx context.Context, col string, limit int, query string, ordered bool) ([]string, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -defaultFilterDataCutoffDays)
	var values []string
	q := applyStatSourceFilter(s.scopedStatsDB(ctx), DashboardSourceFromContext(ctx)).
		Where(col+" IS NOT NULL AND "+col+" != '' AND timestamp >= ?", cutoff).
		Distinct(col)
	if query != "" {
		q = s.applyLikeFilter(q, col, query)
	}
	if ordered {
		q = q.Order(col + " ASC")
	}
	if err := q.Limit(limit).Pluck(col, &values).Error; err != nil {
		return nil, err
	}
	return values, nil
}

func (s *RDBLogStore) distinctStatKeyPairs(ctx context.Context, idCol, nameCol string, limit int, query string) ([]KeyPairResult, error) {
	if _, ok := allowedKeyPairColumns[idCol]; !ok {
		return nil, fmt.Errorf("invalid id column: %s", idCol)
	}
	if _, ok := allowedKeyPairColumns[nameCol]; !ok {
		return nil, fmt.Errorf("invalid name column: %s", nameCol)
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -defaultFilterDataCutoffDays)
	var results []KeyPairResult
	q := applyStatSourceFilter(s.scopedStatsDB(ctx), DashboardSourceFromContext(ctx)).
		Select(fmt.Sprintf("DISTINCT %s as id, COALESCE(NULLIF(%s, ''), %s) as name", idCol, nameCol, idCol)).
		Where(fmt.Sprintf("%s IS NOT NULL AND %s != '' AND timestamp >= ?", idCol, idCol), cutoff)
	if query != "" {
		q = s.applyLikeFilter(q, fmt.Sprintf("COALESCE(NULLIF(%s, ''), %s)", nameCol, idCol), query)
	}
	q = applyDimensionCeiling(ctx, q, dimensionReadSource{}, idCol)
	if err := q.Order("name ASC").Limit(limit).Find(&results).Error; err != nil {
		return nil, fmt.Errorf("failed to get distinct key pairs (%s, %s): %w", idCol, nameCol, err)
	}
	return results, nil
}

func (s *RDBLogStore) distinctStatCommaList(ctx context.Context, col string, limit int, query string) ([]string, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -defaultFilterDataCutoffDays)
	var rawValues []string
	q := applyStatSourceFilter(s.scopedStatsDB(ctx), DashboardSourceFromContext(ctx)).
		Where(col+" IS NOT NULL AND "+col+" != '' AND timestamp >= ?", cutoff).
		Distinct(col)
	if query != "" {
		q = s.applyLikeFilter(q, col, query)
	}
	if err := q.Pluck(col, &rawValues).Error; err != nil {
		return nil, err
	}
	return splitCommaListValues(rawValues, query, limit), nil
}

func (s *RDBLogStore) distinctStatMetadataKeys(ctx context.Context, query string) (map[string][]string, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -defaultFilterDataCutoffDays)
	var metadataStrings []string
	var metadataGuard string
	switch s.db.Dialector.Name() {
	case "postgres":
		metadataGuard = "metadata IS NOT NULL AND metadata IS JSON OBJECT AND metadata != '{}' AND timestamp >= ?"
	case "clickhouse":
		metadataGuard = "metadata IS NOT NULL AND isValidJSON(metadata) AND metadata != '{}' AND timestamp >= ?"
	default:
		metadataGuard = "metadata IS NOT NULL AND json_valid(metadata) AND json_type(metadata) = 'object' AND metadata != '{}' AND timestamp >= ?"
	}
	err := applyStatSourceFilter(s.scopedStatsDB(ctx), DashboardSourceFromContext(ctx)).
		Where(metadataGuard, cutoff).
		Order("timestamp DESC").
		Limit(maxMetadataRows).
		Pluck("metadata", &metadataStrings).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get metadata: %w", err)
	}
	return extractMetadataKeysFromJSONRows(metadataStrings, query, maxMetadataValuesPerKey), nil
}

// statJSONFieldDimensionSource resolves JSON-extracted / scalar stat dimensions
// (error_type, error_code, status_code, guardrail_rule, guardrail_action) against
// llm_stat_records.
func statJSONFieldDimensionSource(dialect string, dimension RankingDimension) (dimensionReadSource, bool, bool) {
	switch dimension {
	case RankingDimensionErrorType:
		return dimensionReadSource{IDExpr: "error_type", NameCol: "error_type"}, true, true
	case RankingDimensionErrorCode:
		return dimensionReadSource{IDExpr: "error_code", NameCol: "error_code"}, true, true
	case RankingDimensionStatusCode:
		var expr string
		switch dialect {
		case "postgres":
			expr = "CAST(http_status_code AS TEXT)"
		case "clickhouse":
			expr = "toString(http_status_code)"
		case "mysql":
			expr = "CAST(http_status_code AS CHAR)"
		default:
			expr = "CAST(http_status_code AS TEXT)"
		}
		return dimensionReadSource{IDExpr: expr, NameCol: expr}, true, true
	case RankingDimensionGuardrailRule, RankingDimensionGuardrailAction:
		col := "guardrail_rules"
		if dimension == RankingDimensionGuardrailAction {
			col = "guardrail_actions"
		}
		from, ok := statStringArrayFanoutFrom(dialect, col)
		if !ok {
			return dimensionReadSource{}, false, false
		}
		return dimensionReadSource{FromSQL: from, IDExpr: "dim_id", NameCol: "dim_id", FannedOut: true}, false, true
	default:
		return dimensionReadSource{}, false, false
	}
}

func statStringArrayFanoutFrom(dialect, column string) (string, bool) {
	switch dialect {
	case "postgres":
		return fmt.Sprintf(`(
	SELECT l.*, fan.dim_id AS dim_id
	FROM llm_stat_records l
	CROSS JOIN LATERAL (
		SELECT elem AS dim_id
		FROM jsonb_array_elements_text(
			CASE WHEN l.%[1]s IS NOT NULL AND l.%[1]s IS JSON ARRAY THEN l.%[1]s::jsonb ELSE '[]'::jsonb END
		) AS elem
	) AS fan
) AS llm_stat_records`, column), true
	case "sqlite":
		return fmt.Sprintf(`(
	SELECT l.*, t.value AS dim_id
	FROM llm_stat_records l
	JOIN json_each(
		CASE WHEN l.%[1]s IS NOT NULL AND json_valid(l.%[1]s) AND json_type(l.%[1]s) = 'array' THEN l.%[1]s ELSE '[]' END
	) t
) AS llm_stat_records`, column), true
	case "clickhouse":
		return fmt.Sprintf(`(
	SELECT l.*, fan AS dim_id
	FROM llm_stat_records AS l
	ARRAY JOIN if(
		isValidJSON(ifNull(l.%[1]s, '')) AND JSONType(ifNull(l.%[1]s, '')) = 'Array',
		JSONExtract(ifNull(l.%[1]s, ''), 'Array(String)'),
		[]
	) AS fan
) AS llm_stat_records`, column), true
	}
	return "", false
}

// isStatThroughputObjectType reports whether object_type counts toward throughput.
func isStatThroughputObjectType(objectType string) bool {
	return slices.Contains(throughputObjectTypes, objectType)
}

func (s *RDBLogStore) analyticsQuery(ctx context.Context, filters SearchFilters) (*gorm.DB, []string) {
	if s.useStatRecords(filters) {
		return s.applyStatRecordFilters(s.scopedStatsDB(ctx), filters), statTerminalStatuses
	}
	return s.applyFilters(s.scopedLogsDB(ctx).Model(&Log{}), filters), terminalLogStatuses
}

func (s *RDBLogStore) analyticsDimensionQuery(ctx context.Context, src dimensionReadSource, filters SearchFilters) (*gorm.DB, []string) {
	if s.useStatRecords(filters) {
		return s.applyStatRecordFilters(src.baseForStats(s.scopedStatsDB(ctx)), filters), statTerminalStatuses
	}
	return s.applyFilters(src.base(s.scopedLogsDB(ctx)), filters), terminalLogStatuses
}

var _ = schemas.ChatCompletionRequest
