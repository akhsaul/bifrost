package logstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ProxyLog records one request or tunnel session handled under the Antigravity proxy scope
// (/antigravity, /antigravity/chat, /antigravity/proxy, or HTTP_PROXY/HTTPS_PROXY forward proxy).
type ProxyLog struct {
	ID        string    `gorm:"primaryKey;type:varchar(255)" json:"id"`
	Timestamp time.Time `gorm:"index:idx_proxy_logs_ts;index:idx_proxy_logs_ts_status,priority:1;index:idx_proxy_logs_ts_disposition,priority:1;index:idx_proxy_logs_ts_domain,priority:1;index:idx_proxy_logs_ts_channel,priority:1;not null" json:"timestamp"`
	CreatedAt time.Time `gorm:"index;not null;autoCreateTime:false;default:CURRENT_TIMESTAMP" json:"created_at"`

	ProxyScope   string `gorm:"type:varchar(64);index;not null;default:'antigravity'" json:"proxy_scope"`
	EntryChannel string `gorm:"type:varchar(32);index:idx_proxy_logs_channel;index:idx_proxy_logs_ts_channel,priority:2;not null" json:"entry_channel"`
	HTTPMethod   string `gorm:"type:varchar(16);index;not null" json:"http_method"`
	TargetDomain string `gorm:"type:varchar(255);index:idx_proxy_logs_domain;index:idx_proxy_logs_ts_domain,priority:2;not null" json:"target_domain"`
	EndpointPath string `gorm:"type:text" json:"endpoint_path"`
	RawQuery     string `gorm:"type:text" json:"raw_query,omitempty"`

	Disposition string   `gorm:"type:varchar(32);index:idx_proxy_logs_disposition;index:idx_proxy_logs_ts_disposition,priority:2;not null" json:"disposition"`
	Status      string   `gorm:"type:varchar(32);index:idx_proxy_logs_status;index:idx_proxy_logs_ts_status,priority:2;not null" json:"status"`
	StatusCode  int      `gorm:"not null;default:0;index" json:"status_code"`
	Stream      bool     `gorm:"default:false" json:"stream"`
	Latency     *float64 `gorm:"index" json:"latency,omitempty"`
	BytesIn     int64    `gorm:"default:0" json:"bytes_in"`
	BytesOut    int64    `gorm:"default:0" json:"bytes_out"`

	Provider        string  `gorm:"type:varchar(128);index" json:"provider,omitempty"`
	Model           string  `gorm:"type:varchar(255);index" json:"model,omitempty"`
	MatchedRuleID   *string `gorm:"type:varchar(255)" json:"matched_rule_id,omitempty"`
	MatchedRuleName *string `gorm:"type:varchar(255)" json:"matched_rule_name,omitempty"`
	BlockRuleID     *string `gorm:"type:varchar(255);index" json:"block_rule_id,omitempty"`
	BlockRuleName   *string `gorm:"type:varchar(255)" json:"block_rule_name,omitempty"`
	BlockAction     *string `gorm:"type:varchar(32)" json:"block_action,omitempty"`
	LinkedLogID     *string `gorm:"type:varchar(255)" json:"linked_log_id,omitempty"`

	UserAgent      *string `gorm:"type:varchar(512)" json:"user_agent,omitempty"`
	ClientIP       *string `gorm:"type:varchar(45)" json:"client_ip,omitempty"`
	VirtualKeyID   *string `gorm:"type:varchar(255);index" json:"virtual_key_id,omitempty"`
	VirtualKeyName *string `gorm:"type:varchar(255)" json:"virtual_key_name,omitempty"`

	RequestHeaders  *string `gorm:"type:text" json:"-"`
	OutgoingHeaders *string `gorm:"type:text" json:"-"`
	RequestBody     *string `gorm:"type:text" json:"request_body,omitempty"`
	ResponseBody    *string `gorm:"type:text" json:"response_body,omitempty"`
	ErrorMessage    *string `gorm:"type:text" json:"error_message,omitempty"`
	ContentHidden   bool    `gorm:"default:false" json:"content_hidden"`

	RequestHeadersParsed  map[string]string `gorm:"-" json:"request_headers,omitempty"`
	OutgoingHeadersParsed map[string]string `gorm:"-" json:"outgoing_headers,omitempty"`
}

func (ProxyLog) TableName() string { return "proxy_logs" }

func (l *ProxyLog) BeforeCreate(_ *gorm.DB) error {
	if l.Timestamp.IsZero() {
		l.Timestamp = time.Now().UTC()
	}
	if l.CreatedAt.IsZero() {
		l.CreatedAt = l.Timestamp
	}
	if l.ProxyScope == "" {
		l.ProxyScope = "antigravity"
	}
	return l.SerializeFields()
}

func (l *ProxyLog) AfterFind(_ *gorm.DB) error {
	return l.DeserializeFields()
}

// SerializeFields serializes transient header maps into JSON columns.
func (l *ProxyLog) SerializeFields() error {
	if len(l.RequestHeadersParsed) > 0 {
		data, err := sonic.Marshal(l.RequestHeadersParsed)
		if err != nil {
			return fmt.Errorf("failed to serialize proxy request headers: %w", err)
		}
		v := string(data)
		l.RequestHeaders = &v
	}
	if len(l.OutgoingHeadersParsed) > 0 {
		data, err := sonic.Marshal(l.OutgoingHeadersParsed)
		if err != nil {
			return fmt.Errorf("failed to serialize proxy outgoing headers: %w", err)
		}
		v := string(data)
		l.OutgoingHeaders = &v
	}
	return nil
}

// DeserializeFields deserializes stored header JSON columns into transient fields.
func (l *ProxyLog) DeserializeFields() error {
	if l.RequestHeaders != nil && *l.RequestHeaders != "" {
		var h map[string]string
		if err := sonic.Unmarshal([]byte(*l.RequestHeaders), &h); err == nil {
			l.RequestHeadersParsed = h
		}
	}
	if l.OutgoingHeaders != nil && *l.OutgoingHeaders != "" {
		var h map[string]string
		if err := sonic.Unmarshal([]byte(*l.OutgoingHeaders), &h); err == nil {
			l.OutgoingHeadersParsed = h
		}
	}
	return nil
}

// ProxyLogFilters narrows a proxy_logs query.
type ProxyLogFilters struct {
	ProxyScope     string     `json:"proxy_scope,omitempty"`
	Status         []string   `json:"status,omitempty"`
	Dispositions   []string   `json:"dispositions,omitempty"`
	EntryChannels  []string   `json:"entry_channels,omitempty"`
	TargetDomains  []string   `json:"target_domains,omitempty"`
	HTTPMethods    []string   `json:"http_methods,omitempty"`
	EndpointPath   string     `json:"endpoint_path,omitempty"`
	Search         string     `json:"search,omitempty"`
	BlockRuleIDs   []string   `json:"block_rule_ids,omitempty"`
	MatchedRuleIDs []string   `json:"matched_rule_ids,omitempty"`
	StartTime      *time.Time `json:"start_time,omitempty"`
	EndTime        *time.Time `json:"end_time,omitempty"`
}

// ProxyLogSearchResult is one page of a proxy_logs search.
type ProxyLogSearchResult struct {
	Logs       []*ProxyLog       `json:"logs"`
	Pagination PaginationOptions `json:"pagination"`
	Stats      *ProxyLogStats    `json:"stats,omitempty"`
	HasLogs    bool              `json:"has_logs"`
}

// ProxyLogStats aggregates metrics over matching proxy_logs rows.
type ProxyLogStats struct {
	TotalRequests    int64   `json:"total_requests"`
	SuccessCount     int64   `json:"success_count"`
	BlockedCount     int64   `json:"blocked_count"`
	ErrorCount       int64   `json:"error_count"`
	RoutedCount      int64   `json:"routed_count"`
	PassthroughCount int64   `json:"passthrough_count"`
	TunneledCount    int64   `json:"tunneled_count"`
	AverageLatency   float64 `json:"average_latency"`
	TotalBytes       int64   `json:"total_bytes"`
}

// ProxyLogFilterRuleOption is an id/name pair for filter dropdowns.
type ProxyLogFilterRuleOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ProxyLogFilterData lists distinct values observed in proxy_logs for filter controls.
type ProxyLogFilterData struct {
	TargetDomains []string                   `json:"target_domains"`
	HTTPMethods   []string                   `json:"http_methods"`
	EntryChannels []string                   `json:"entry_channels"`
	Dispositions  []string                   `json:"dispositions"`
	BlockRules    []ProxyLogFilterRuleOption `json:"block_rules"`
	MatchedRules  []ProxyLogFilterRuleOption `json:"matched_rules"`
}

var proxyLogSortColumns = map[string]string{
	"timestamp": "timestamp",
	"latency":   "latency",
}

func (s *RDBLogStore) applyProxyLogFilters(query *gorm.DB, f ProxyLogFilters) *gorm.DB {
	if scope := strings.TrimSpace(f.ProxyScope); scope != "" {
		query = query.Where("proxy_scope = ?", scope)
	}
	for column, values := range map[string][]string{
		"status":          f.Status,
		"disposition":     f.Dispositions,
		"entry_channel":   f.EntryChannels,
		"target_domain":   f.TargetDomains,
		"http_method":     f.HTTPMethods,
		"block_rule_id":   f.BlockRuleIDs,
		"matched_rule_id": f.MatchedRuleIDs,
	} {
		if len(values) > 0 {
			query = query.Where(column+" IN ?", values)
		}
	}
	if f.StartTime != nil {
		placeholder, arg := timestampBound(s.db.Dialector.Name(), *f.StartTime, lowerTimeBound)
		query = query.Where("timestamp >= "+placeholder, arg)
	}
	if f.EndTime != nil {
		placeholder, arg := timestampBound(s.db.Dialector.Name(), *f.EndTime, upperTimeBound)
		query = query.Where("timestamp <= "+placeholder, arg)
	}
	likeExpr := func(column, term string) (string, string) {
		like := "%" + escapeLike(strings.TrimSpace(term)) + "%"
		switch s.db.Dialector.Name() {
		case "postgres":
			return column + " ILIKE ?", like
		case "clickhouse":
			return "lowerUTF8(COALESCE(" + column + ", '')) LIKE ?", strings.ToLower(like)
		default:
			return "LOWER(COALESCE(" + column + ", '')) LIKE ? ESCAPE '\\'", strings.ToLower(like)
		}
	}
	if ep := strings.TrimSpace(f.EndpointPath); ep != "" {
		cond, arg := likeExpr("endpoint_path", ep)
		query = query.Where(cond, arg)
	}
	if search := strings.TrimSpace(f.Search); search != "" {
		cols := []string{"target_domain", "endpoint_path", "error_message", "matched_rule_name", "block_rule_name", "id"}
		parts := make([]string, 0, len(cols))
		args := make([]any, 0, len(cols))
		for _, c := range cols {
			cond, arg := likeExpr(c, search)
			parts = append(parts, cond)
			args = append(args, arg)
		}
		query = query.Where("("+strings.Join(parts, " OR ")+")", args...)
	}
	return query
}

// BatchCreateProxyLogsIfNotExists inserts proxy_logs rows whose id is absent and returns inserted IDs.
func (s *RDBLogStore) BatchCreateProxyLogsIfNotExists(ctx context.Context, entries []*ProxyLog) ([]string, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	inserted := make([]string, 0, len(entries))
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, entry := range entries {
			if entry == nil {
				continue
			}
			result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).Create(entry)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 1 {
				inserted = append(inserted, entry.ID)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return inserted, nil
}

// FindProxyLog loads one ProxyLog row by ID, returning ErrNotFound when absent.
func (s *RDBLogStore) FindProxyLog(ctx context.Context, id string) (*ProxyLog, error) {
	var entry ProxyLog
	if err := s.ScopedDB(ctx).Where("id = ?", id).First(&entry).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &entry, nil
}

// SearchProxyLogs returns a paginated page of proxy_logs matching the filters.
func (s *RDBLogStore) SearchProxyLogs(ctx context.Context, filters ProxyLogFilters, pagination PaginationOptions) (*ProxyLogSearchResult, error) {
	query := s.applyProxyLogFilters(s.ScopedDB(ctx).Model(&ProxyLog{}), filters)
	if !pagination.SkipCount {
		if err := query.Session(&gorm.Session{}).Count(&pagination.TotalCount).Error; err != nil {
			return nil, fmt.Errorf("failed to count proxy logs: %w", err)
		}
	}
	column, ok := proxyLogSortColumns[pagination.SortBy]
	if !ok {
		column = "timestamp"
	}
	direction := "DESC"
	if strings.EqualFold(pagination.Order, "asc") {
		direction = "ASC"
	}
	if pagination.Limit <= 0 || pagination.Limit > 1000 {
		pagination.Limit = 25
	}
	var logs []*ProxyLog
	if err := query.Order(column + " " + direction).Order("id " + direction).Limit(pagination.Limit).Offset(pagination.Offset).Find(&logs).Error; err != nil {
		return nil, fmt.Errorf("failed to search proxy logs: %w", err)
	}
	hasLogs := len(logs) > 0
	if !hasLogs {
		var probe []string
		if err := s.ScopedDB(ctx).Model(&ProxyLog{}).Limit(1).Pluck("id", &probe).Error; err == nil {
			hasLogs = len(probe) > 0
		}
	}
	return &ProxyLogSearchResult{
		Logs:       logs,
		Pagination: pagination,
		HasLogs:    hasLogs,
	}, nil
}

// GetProxyLogStats aggregates summary counts, average latency, and total bytes for matching proxy_logs.
func (s *RDBLogStore) GetProxyLogStats(ctx context.Context, filters ProxyLogFilters) (*ProxyLogStats, error) {
	query := s.applyProxyLogFilters(s.ScopedDB(ctx).Model(&ProxyLog{}), filters)
	var row struct {
		TotalRequests    int64   `gorm:"column:total_requests"`
		SuccessCount     int64   `gorm:"column:success_count"`
		BlockedCount     int64   `gorm:"column:blocked_count"`
		ErrorCount       int64   `gorm:"column:error_count"`
		RoutedCount      int64   `gorm:"column:routed_count"`
		PassthroughCount int64   `gorm:"column:passthrough_count"`
		TunneledCount    int64   `gorm:"column:tunneled_count"`
		AverageLatency   float64 `gorm:"column:average_latency"`
		TotalBytes       int64   `gorm:"column:total_bytes"`
	}
	if err := query.Select(`
			COUNT(*) as total_requests,
			COALESCE(SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END), 0) as success_count,
			COALESCE(SUM(CASE WHEN status = 'blocked' THEN 1 ELSE 0 END), 0) as blocked_count,
			COALESCE(SUM(CASE WHEN status IN ('error', 'cancelled') THEN 1 ELSE 0 END), 0) as error_count,
			COALESCE(SUM(CASE WHEN disposition = 'routed' THEN 1 ELSE 0 END), 0) as routed_count,
			COALESCE(SUM(CASE WHEN disposition = 'passthrough' THEN 1 ELSE 0 END), 0) as passthrough_count,
			COALESCE(SUM(CASE WHEN disposition = 'tunneled' THEN 1 ELSE 0 END), 0) as tunneled_count,
			COALESCE(AVG(latency), 0) as average_latency,
			COALESCE(SUM(bytes_in + bytes_out), 0) as total_bytes
		`).Scan(&row).Error; err != nil {
		return nil, fmt.Errorf("failed to get proxy log stats: %w", err)
	}
	return &ProxyLogStats{
		TotalRequests:    row.TotalRequests,
		SuccessCount:     row.SuccessCount,
		BlockedCount:     row.BlockedCount,
		ErrorCount:       row.ErrorCount,
		RoutedCount:      row.RoutedCount,
		PassthroughCount: row.PassthroughCount,
		TunneledCount:    row.TunneledCount,
		AverageLatency:   row.AverageLatency,
		TotalBytes:       row.TotalBytes,
	}, nil
}

// GetProxyLogFilterData returns distinct filter values from recent proxy_logs.
func (s *RDBLogStore) GetProxyLogFilterData(ctx context.Context) (*ProxyLogFilterData, error) {
	cutoff := time.Now().UTC().AddDate(0, 0, -defaultFilterDataCutoffDays)
	const maxFilterValues = 200

	distinctCol := func(column string) ([]string, error) {
		var rows []string
		if err := s.ScopedDB(ctx).Model(&ProxyLog{}).Distinct().
			Where(column+" IS NOT NULL AND "+column+" <> ''").
			Where("timestamp >= ?", cutoff).
			Order(column).
			Limit(maxFilterValues).
			Pluck(column, &rows).Error; err != nil {
			return nil, err
		}
		if rows == nil {
			rows = []string{}
		}
		return rows, nil
	}

	distinctRuleOptions := func(idCol, nameCol string) ([]ProxyLogFilterRuleOption, error) {
		var rows []struct {
			ID   string `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		if err := s.ScopedDB(ctx).Model(&ProxyLog{}).
			Select(idCol+" AS id, MAX(COALESCE("+nameCol+", '')) AS name").
			Where(idCol+" IS NOT NULL AND "+idCol+" <> ''").
			Where("timestamp >= ?", cutoff).
			Group(idCol).
			Order("name").
			Limit(maxFilterValues).
			Scan(&rows).Error; err != nil {
			return nil, err
		}
		out := make([]ProxyLogFilterRuleOption, 0, len(rows))
		for _, r := range rows {
			out = append(out, ProxyLogFilterRuleOption{ID: r.ID, Name: r.Name})
		}
		return out, nil
	}

	domains, err := distinctCol("target_domain")
	if err != nil {
		return nil, fmt.Errorf("failed to get proxy target domains: %w", err)
	}
	methods, err := distinctCol("http_method")
	if err != nil {
		return nil, fmt.Errorf("failed to get proxy http methods: %w", err)
	}
	channels, err := distinctCol("entry_channel")
	if err != nil {
		return nil, fmt.Errorf("failed to get proxy entry channels: %w", err)
	}
	dispositions, err := distinctCol("disposition")
	if err != nil {
		return nil, fmt.Errorf("failed to get proxy dispositions: %w", err)
	}
	blockRules, err := distinctRuleOptions("block_rule_id", "block_rule_name")
	if err != nil {
		return nil, fmt.Errorf("failed to get proxy block rules filter data: %w", err)
	}
	matchedRules, err := distinctRuleOptions("matched_rule_id", "matched_rule_name")
	if err != nil {
		return nil, fmt.Errorf("failed to get proxy matched rules filter data: %w", err)
	}

	return &ProxyLogFilterData{
		TargetDomains: domains,
		HTTPMethods:   methods,
		EntryChannels: channels,
		Dispositions:  dispositions,
		BlockRules:    blockRules,
		MatchedRules:  matchedRules,
	}, nil
}

// HasProxyLogs reports whether any proxy_logs row exists.
func (s *RDBLogStore) HasProxyLogs(ctx context.Context) (bool, error) {
	var ids []string
	if err := s.ScopedDB(ctx).Model(&ProxyLog{}).Limit(1).Pluck("id", &ids).Error; err != nil {
		return false, err
	}
	return len(ids) > 0, nil
}

// DeleteProxyLogs deletes proxy_logs rows with the given IDs.
func (s *RDBLogStore) DeleteProxyLogs(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.ScopedDB(ctx).Where("id IN ?", ids).Delete(&ProxyLog{}).Error
}

// DeleteProxyLogsBatch deletes up to batchSize proxy_logs rows older than cutoff.
func (s *RDBLogStore) DeleteProxyLogsBatch(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	if s.db.Dialector.Name() == "clickhouse" {
		return 0, nil
	}
	return s.deleteExpiredBatch(ctx, "proxy_logs", "timestamp", cutoff, batchSize)
}

// FlushProxyLogs removes stale in-progress proxy_logs rows older than since.
func (s *RDBLogStore) FlushProxyLogs(ctx context.Context, since time.Time) error {
	if err := s.db.WithContext(ctx).Where("status = ? AND created_at < ?", "processing", since).Delete(&ProxyLog{}).Error; err != nil {
		return fmt.Errorf("failed to cleanup old processing proxy logs: %w", err)
	}
	return nil
}
