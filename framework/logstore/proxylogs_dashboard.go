package logstore

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// This file holds the proxy_logs counterparts of the dashboard endpoints that
// the logs table already serves (provider, model, throughput and ranking views),
// so the dashboard can show Antigravity proxy traffic next to general LLM traffic.
// The result types are the same ones the logs table returns.

// proxyUsageRow is one (bucket, provider, model) aggregate of proxy_logs.
type proxyUsageRow struct {
	BucketTimestamp    int64   `gorm:"column:bucket_timestamp"`
	Provider           string  `gorm:"column:provider"`
	Model              string  `gorm:"column:model"`
	Total              int64   `gorm:"column:total"`
	Success            int64   `gorm:"column:success"`
	Error              int64   `gorm:"column:error_count"`
	Cancelled          int64   `gorm:"column:cancelled_count"`
	Cost               float64 `gorm:"column:cost"`
	PromptTokens       int64   `gorm:"column:prompt_tokens"`
	CompletionTokens   int64   `gorm:"column:completion_tokens"`
	TotalTokens        int64   `gorm:"column:total_tokens"`
	TPRequests         int64   `gorm:"column:tp_requests"`
	TPCompletionTokens int64   `gorm:"column:tp_completion_tokens"`
	TPLatencyMs        float64 `gorm:"column:tp_latency_ms"`
}

// proxyUsageRows aggregates proxy_logs per (bucket, provider, model). Every histogram
// below folds these rows, so each request costs one grouped scan regardless of the view.
func (s *RDBLogStore) proxyUsageRows(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) ([]proxyUsageRow, error) {
	bucketExpr := unixBucketExpr(s.db.Dialector.Name(), bucketSizeSeconds)
	// Throughput counts successful rows with a latency only, the same rule as the logs table.
	const throughputRow = "status = 'success' AND latency > 0"
	selectClause := fmt.Sprintf(`%s AS bucket_timestamp, COALESCE(provider, '') AS provider, COALESCE(model, '') AS model,
		COUNT(*) AS total,
		COALESCE(SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END), 0) AS success,
		COALESCE(SUM(CASE WHEN status IN ('error','blocked') THEN 1 ELSE 0 END), 0) AS error_count,
		COALESCE(SUM(CASE WHEN status = 'cancelled' THEN 1 ELSE 0 END), 0) AS cancelled_count,
		COALESCE(SUM(cost), 0) AS cost,
		COALESCE(SUM(prompt_tokens), 0) AS prompt_tokens,
		COALESCE(SUM(completion_tokens), 0) AS completion_tokens,
		COALESCE(SUM(total_tokens), 0) AS total_tokens,
		COALESCE(SUM(CASE WHEN %[2]s THEN 1 ELSE 0 END), 0) AS tp_requests,
		COALESCE(SUM(CASE WHEN %[2]s THEN completion_tokens ELSE 0 END), 0) AS tp_completion_tokens,
		COALESCE(SUM(CASE WHEN %[2]s THEN latency ELSE 0 END), 0) AS tp_latency_ms`, bucketExpr, throughputRow)

	var rows []proxyUsageRow
	err := s.applyProxyLogFilters(s.ScopedDB(ctx).Model(&ProxyLog{}), filters).
		Select(selectClause).
		Group("bucket_timestamp, COALESCE(provider, ''), COALESCE(model, '')").
		Scan(&rows).Error
	return rows, err
}

// resolveProxyBucketSize applies the default bucket width used by the other proxy histograms.
func resolveProxyBucketSize(filters ProxyLogFilters, bucketSizeSeconds int64) int64 {
	if bucketSizeSeconds > 0 {
		return bucketSizeSeconds
	}
	return DefaultBucketSize(filters.StartTime, filters.EndTime)
}

// fillBuckets returns one bucket per timestamp of the requested window, in order, using
// empty for the gaps. Without a window it returns only the buckets that have data.
func fillBuckets[B any](start, end *time.Time, bucketSizeSeconds int64, have map[int64]B, empty func(ts int64) B) []B {
	timestamps := generateBucketTimestamps(start, end, bucketSizeSeconds)
	if len(timestamps) == 0 {
		for ts := range have {
			timestamps = append(timestamps, ts)
		}
		sort.Slice(timestamps, func(i, j int) bool { return timestamps[i] < timestamps[j] })
	}
	out := make([]B, 0, len(timestamps))
	for _, ts := range timestamps {
		if b, ok := have[ts]; ok {
			out = append(out, b)
		} else {
			out = append(out, empty(ts))
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// GetProxyLogsModelHistogram returns time-bucketed request counts per model for proxy_logs.
func (s *RDBLogStore) GetProxyLogsModelHistogram(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) (*ModelHistogramResult, error) {
	bucketSizeSeconds = resolveProxyBucketSize(filters, bucketSizeSeconds)
	rows, err := s.proxyUsageRows(ctx, filters, bucketSizeSeconds)
	if err != nil {
		return nil, err
	}
	have := make(map[int64]ModelHistogramBucket)
	models := make(map[string]struct{})
	for _, r := range rows {
		if r.Model == "" {
			continue
		}
		b, ok := have[r.BucketTimestamp]
		if !ok {
			b = ModelHistogramBucket{Timestamp: time.Unix(r.BucketTimestamp, 0).UTC(), ByModel: map[string]ModelUsageStats{}}
			have[r.BucketTimestamp] = b
		}
		stats := b.ByModel[r.Model]
		stats.Total += r.Total
		stats.Success += r.Success
		stats.Error += r.Error
		stats.Cancelled += r.Cancelled
		b.ByModel[r.Model] = stats
		models[r.Model] = struct{}{}
	}
	buckets := fillBuckets(filters.StartTime, filters.EndTime, bucketSizeSeconds, have, func(ts int64) ModelHistogramBucket {
		return ModelHistogramBucket{Timestamp: time.Unix(ts, 0).UTC(), ByModel: map[string]ModelUsageStats{}}
	})
	return &ModelHistogramResult{Buckets: buckets, BucketSizeSeconds: bucketSizeSeconds, Models: sortedKeys(models)}, nil
}

// GetProxyLogsThroughputHistogram returns time-bucketed tokens/sec for proxy_logs.
func (s *RDBLogStore) GetProxyLogsThroughputHistogram(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) (*ThroughputHistogramResult, error) {
	bucketSizeSeconds = resolveProxyBucketSize(filters, bucketSizeSeconds)
	rows, err := s.proxyUsageRows(ctx, filters, bucketSizeSeconds)
	if err != nil {
		return nil, err
	}
	type sums struct {
		tokens, requests int64
		latencyMs        float64
	}
	acc := make(map[int64]*sums)
	for _, r := range rows {
		a := acc[r.BucketTimestamp]
		if a == nil {
			a = &sums{}
			acc[r.BucketTimestamp] = a
		}
		a.tokens += r.TPCompletionTokens
		a.requests += r.TPRequests
		a.latencyMs += r.TPLatencyMs
	}
	have := make(map[int64]ThroughputHistogramBucket, len(acc))
	for ts, a := range acc {
		have[ts] = ThroughputHistogramBucket{
			Timestamp:             time.Unix(ts, 0).UTC(),
			TokensPerSecond:       tokensPerSecond(a.tokens, a.latencyMs),
			TotalCompletionTokens: a.tokens,
			TotalRequests:         a.requests,
		}
	}
	buckets := fillBuckets(filters.StartTime, filters.EndTime, bucketSizeSeconds, have, func(ts int64) ThroughputHistogramBucket {
		return ThroughputHistogramBucket{Timestamp: time.Unix(ts, 0).UTC()}
	})
	return &ThroughputHistogramResult{Buckets: buckets, BucketSizeSeconds: bucketSizeSeconds}, nil
}

// GetProxyLogsProviderCostHistogram returns time-bucketed cost per provider for proxy_logs.
func (s *RDBLogStore) GetProxyLogsProviderCostHistogram(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) (*ProviderCostHistogramResult, error) {
	bucketSizeSeconds = resolveProxyBucketSize(filters, bucketSizeSeconds)
	rows, err := s.proxyUsageRows(ctx, filters, bucketSizeSeconds)
	if err != nil {
		return nil, err
	}
	have := make(map[int64]ProviderCostHistogramBucket)
	providers := make(map[string]struct{})
	for _, r := range rows {
		if r.Cost <= 0 {
			continue
		}
		b, ok := have[r.BucketTimestamp]
		if !ok {
			b = ProviderCostHistogramBucket{Timestamp: time.Unix(r.BucketTimestamp, 0).UTC(), ByProvider: map[string]float64{}}
		}
		b.TotalCost += r.Cost
		b.ByProvider[r.Provider] += r.Cost
		have[r.BucketTimestamp] = b
		providers[r.Provider] = struct{}{}
	}
	buckets := fillBuckets(filters.StartTime, filters.EndTime, bucketSizeSeconds, have, func(ts int64) ProviderCostHistogramBucket {
		return ProviderCostHistogramBucket{Timestamp: time.Unix(ts, 0).UTC(), ByProvider: map[string]float64{}}
	})
	return &ProviderCostHistogramResult{Buckets: buckets, BucketSizeSeconds: bucketSizeSeconds, Providers: sortedKeys(providers)}, nil
}

// GetProxyLogsProviderTokenHistogram returns time-bucketed token usage per provider for proxy_logs.
func (s *RDBLogStore) GetProxyLogsProviderTokenHistogram(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) (*ProviderTokenHistogramResult, error) {
	bucketSizeSeconds = resolveProxyBucketSize(filters, bucketSizeSeconds)
	rows, err := s.proxyUsageRows(ctx, filters, bucketSizeSeconds)
	if err != nil {
		return nil, err
	}
	have := make(map[int64]ProviderTokenHistogramBucket)
	providers := make(map[string]struct{})
	for _, r := range rows {
		if r.TotalTokens == 0 && r.PromptTokens == 0 && r.CompletionTokens == 0 {
			continue
		}
		b, ok := have[r.BucketTimestamp]
		if !ok {
			b = ProviderTokenHistogramBucket{Timestamp: time.Unix(r.BucketTimestamp, 0).UTC(), ByProvider: map[string]ProviderTokenStats{}}
			have[r.BucketTimestamp] = b
		}
		stats := b.ByProvider[r.Provider]
		stats.PromptTokens += r.PromptTokens
		stats.CompletionTokens += r.CompletionTokens
		stats.TotalTokens += r.TotalTokens
		b.ByProvider[r.Provider] = stats
		providers[r.Provider] = struct{}{}
	}
	buckets := fillBuckets(filters.StartTime, filters.EndTime, bucketSizeSeconds, have, func(ts int64) ProviderTokenHistogramBucket {
		return ProviderTokenHistogramBucket{Timestamp: time.Unix(ts, 0).UTC(), ByProvider: map[string]ProviderTokenStats{}}
	})
	return &ProviderTokenHistogramResult{Buckets: buckets, BucketSizeSeconds: bucketSizeSeconds, Providers: sortedKeys(providers)}, nil
}

// GetProxyLogsProviderThroughputHistogram returns time-bucketed tokens/sec per provider for proxy_logs.
func (s *RDBLogStore) GetProxyLogsProviderThroughputHistogram(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) (*ProviderThroughputHistogramResult, error) {
	bucketSizeSeconds = resolveProxyBucketSize(filters, bucketSizeSeconds)
	rows, err := s.proxyUsageRows(ctx, filters, bucketSizeSeconds)
	if err != nil {
		return nil, err
	}
	type sums struct {
		tokens, requests int64
		latencyMs        float64
	}
	acc := make(map[int64]map[string]*sums)
	providers := make(map[string]struct{})
	for _, r := range rows {
		if r.TPRequests == 0 {
			continue
		}
		byProvider := acc[r.BucketTimestamp]
		if byProvider == nil {
			byProvider = map[string]*sums{}
			acc[r.BucketTimestamp] = byProvider
		}
		a := byProvider[r.Provider]
		if a == nil {
			a = &sums{}
			byProvider[r.Provider] = a
		}
		a.tokens += r.TPCompletionTokens
		a.requests += r.TPRequests
		a.latencyMs += r.TPLatencyMs
		providers[r.Provider] = struct{}{}
	}
	have := make(map[int64]ProviderThroughputHistogramBucket, len(acc))
	for ts, byProvider := range acc {
		bucket := ProviderThroughputHistogramBucket{Timestamp: time.Unix(ts, 0).UTC(), ByProvider: map[string]ProviderThroughputStats{}}
		for provider, a := range byProvider {
			bucket.ByProvider[provider] = ProviderThroughputStats{
				TokensPerSecond:       tokensPerSecond(a.tokens, a.latencyMs),
				TotalCompletionTokens: a.tokens,
				TotalRequests:         a.requests,
			}
		}
		have[ts] = bucket
	}
	buckets := fillBuckets(filters.StartTime, filters.EndTime, bucketSizeSeconds, have, func(ts int64) ProviderThroughputHistogramBucket {
		return ProviderThroughputHistogramBucket{Timestamp: time.Unix(ts, 0).UTC(), ByProvider: map[string]ProviderThroughputStats{}}
	})
	return &ProviderThroughputHistogramResult{Buckets: buckets, BucketSizeSeconds: bucketSizeSeconds, Providers: sortedKeys(providers)}, nil
}

// GetProxyLogsProviderLatencyHistogram returns time-bucketed latency percentiles per provider for proxy_logs.
// Percentiles need the raw samples, so this reads them the way GetProxyLogsLatencyHistogram does.
func (s *RDBLogStore) GetProxyLogsProviderLatencyHistogram(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) (*ProviderLatencyHistogramResult, error) {
	bucketSizeSeconds = resolveProxyBucketSize(filters, bucketSizeSeconds)
	bucketExpr := unixBucketExpr(s.db.Dialector.Name(), bucketSizeSeconds)

	var raw []struct {
		BucketTimestamp int64   `gorm:"column:bucket_timestamp"`
		Provider        string  `gorm:"column:provider"`
		Latency         float64 `gorm:"column:latency"`
	}
	err := s.applyProxyLogFilters(s.ScopedDB(ctx).Model(&ProxyLog{}), filters).Where("latency IS NOT NULL").
		Select(fmt.Sprintf("%s AS bucket_timestamp, COALESCE(provider, '') AS provider, latency", bucketExpr)).
		Scan(&raw).Error
	if err != nil {
		return nil, err
	}

	samples := make(map[int64]map[string][]float64)
	providers := make(map[string]struct{})
	for _, r := range raw {
		byProvider := samples[r.BucketTimestamp]
		if byProvider == nil {
			byProvider = map[string][]float64{}
			samples[r.BucketTimestamp] = byProvider
		}
		byProvider[r.Provider] = append(byProvider[r.Provider], r.Latency)
		providers[r.Provider] = struct{}{}
	}
	have := make(map[int64]ProviderLatencyHistogramBucket, len(samples))
	for ts, byProvider := range samples {
		bucket := ProviderLatencyHistogramBucket{Timestamp: time.Unix(ts, 0).UTC(), ByProvider: map[string]ProviderLatencyStats{}}
		for provider, values := range byProvider {
			sort.Float64s(values)
			var sum float64
			for _, v := range values {
				sum += v
			}
			bucket.ByProvider[provider] = ProviderLatencyStats{
				AvgLatency:    sum / float64(len(values)),
				P90Latency:    computePercentile(values, 0.90),
				P95Latency:    computePercentile(values, 0.95),
				P99Latency:    computePercentile(values, 0.99),
				TotalRequests: int64(len(values)),
			}
		}
		have[ts] = bucket
	}
	buckets := fillBuckets(filters.StartTime, filters.EndTime, bucketSizeSeconds, have, func(ts int64) ProviderLatencyHistogramBucket {
		return ProviderLatencyHistogramBucket{Timestamp: time.Unix(ts, 0).UTC(), ByProvider: map[string]ProviderLatencyStats{}}
	})
	return &ProviderLatencyHistogramResult{Buckets: buckets, BucketSizeSeconds: bucketSizeSeconds, Providers: sortedKeys(providers)}, nil
}

// proxyRankingRow is one ranked group. Key1 and Key2 carry (model, provider) or (id, name).
type proxyRankingRow struct {
	Key1               string  `gorm:"column:key1"`
	Key2               string  `gorm:"column:key2"`
	TotalRequests      int64   `gorm:"column:total_requests"`
	SuccessCount       int64   `gorm:"column:success_count"`
	TotalTokens        int64   `gorm:"column:total_tokens"`
	TotalCost          float64 `gorm:"column:total_cost"`
	InputCost          float64 `gorm:"column:input_cost"`
	OutputCost         float64 `gorm:"column:output_cost"`
	AdditionalCost     float64 `gorm:"column:additional_cost"`
	AvgLatency         float64 `gorm:"column:avg_latency"`
	TPCompletionTokens int64   `gorm:"column:tp_completion_tokens"`
	TPLatencyMs        float64 `gorm:"column:tp_latency_ms"`
}

// proxyRankingGroup describes how a ranking groups proxy_logs. The strings are built
// from constants and the dimensionColumns table, never from request input.
type proxyRankingGroup struct {
	selectKeys string // must alias the two keys as key1 and key2
	groupBy    string
	where      string
}

// rankingRowLimit resolves the row cap (0 means unlimited) the way the logs-table rankings do.
func rankingRowLimit(limit *int) int {
	return SearchFilters{RankingLimit: limit}.EffectiveRankingLimit(defaultMaxRankingsLimit)
}

// proxyRankingRows ranks proxy_logs groups by request count; limit <= 0 means no cap.
func (s *RDBLogStore) proxyRankingRows(ctx context.Context, filters ProxyLogFilters, group proxyRankingGroup, limit int) ([]proxyRankingRow, error) {
	const throughputRow = "status = 'success' AND latency > 0"
	query := s.applyProxyLogFilters(s.ScopedDB(ctx).Model(&ProxyLog{}), filters).Where(group.where).
		Select(group.selectKeys + fmt.Sprintf(`,
		COUNT(*) AS total_requests,
		COALESCE(SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END), 0) AS success_count,
		COALESCE(SUM(total_tokens), 0) AS total_tokens,
		COALESCE(SUM(cost), 0) AS total_cost,
		COALESCE(SUM(input_cost), 0) AS input_cost,
		COALESCE(SUM(output_cost), 0) AS output_cost,
		COALESCE(SUM(additional_cost), 0) AS additional_cost,
		COALESCE(AVG(latency), 0) AS avg_latency,
		COALESCE(SUM(CASE WHEN %[1]s THEN completion_tokens ELSE 0 END), 0) AS tp_completion_tokens,
		COALESCE(SUM(CASE WHEN %[1]s THEN latency ELSE 0 END), 0) AS tp_latency_ms`, throughputRow)).
		Group(group.groupBy).
		Order("total_requests DESC, key1 ASC")
	if limit > 0 {
		query = query.Limit(limit)
	}
	var rows []proxyRankingRow
	return rows, query.Scan(&rows).Error
}

// previousProxyWindow returns filters for the window of equal length right before the
// current one, or false when the current filters have no bounded window.
func previousProxyWindow(filters ProxyLogFilters) (ProxyLogFilters, bool) {
	if filters.StartTime == nil || filters.EndTime == nil {
		return filters, false
	}
	span := filters.EndTime.Sub(*filters.StartTime)
	start := filters.StartTime.Add(-span)
	end := filters.StartTime.Add(-time.Nanosecond)
	filters.StartTime, filters.EndTime = &start, &end
	return filters, true
}

// proxyPreviousRows loads the previous-period rows keyed by (key1, key2); the map is
// empty when there is no comparable window or nothing in the current ranking.
func (s *RDBLogStore) proxyPreviousRows(ctx context.Context, filters ProxyLogFilters, group proxyRankingGroup, hasCurrent bool) (map[[2]string]proxyRankingRow, error) {
	prev := make(map[[2]string]proxyRankingRow)
	previousFilters, ok := previousProxyWindow(filters)
	if !ok || !hasCurrent {
		return prev, nil
	}
	rows, err := s.proxyRankingRows(ctx, previousFilters, group, 0)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		prev[[2]string{r.Key1, r.Key2}] = r
	}
	return prev, nil
}

// GetProxyLogsModelRankings ranks (model, provider) pairs of proxy_logs with trends against the previous period.
func (s *RDBLogStore) GetProxyLogsModelRankings(ctx context.Context, filters ProxyLogFilters, limit *int) (*ModelRankingResult, error) {
	group := proxyRankingGroup{
		selectKeys: "model AS key1, COALESCE(provider, '') AS key2",
		groupBy:    "model, COALESCE(provider, '')",
		where:      "model IS NOT NULL AND model <> ''",
	}
	current, err := s.proxyRankingRows(ctx, filters, group, rankingRowLimit(limit))
	if err != nil {
		return nil, fmt.Errorf("failed to get proxy model rankings: %w", err)
	}
	prev, err := s.proxyPreviousRows(ctx, filters, group, len(current) > 0)
	if err != nil {
		return nil, fmt.Errorf("failed to get previous period proxy model rankings: %w", err)
	}

	rankings := make([]ModelRankingWithTrend, 0, len(current))
	for _, r := range current {
		entry := ModelRankingEntry{
			Model:          r.Key1,
			Provider:       r.Key2,
			TotalRequests:  r.TotalRequests,
			SuccessCount:   r.SuccessCount,
			TotalTokens:    r.TotalTokens,
			TotalCost:      r.TotalCost,
			InputCost:      r.InputCost,
			OutputCost:     r.OutputCost,
			AdditionalCost: r.AdditionalCost,
			AvgLatency:     r.AvgLatency,
			Throughput:     tokensPerSecond(r.TPCompletionTokens, r.TPLatencyMs),
		}
		if r.TotalRequests > 0 {
			entry.SuccessRate = float64(r.SuccessCount) / float64(r.TotalRequests) * 100
		}
		var trend ModelRankingTrend
		if p, ok := prev[[2]string{r.Key1, r.Key2}]; ok && p.TotalRequests > 0 {
			trend.HasPreviousPeriod = true
			trend.RequestsTrend = pctChange(float64(p.TotalRequests), float64(r.TotalRequests))
			trend.TokensTrend = metricTrend(float64(p.TotalTokens), float64(r.TotalTokens))
			trend.CostTrend = metricTrend(p.TotalCost, r.TotalCost)
			if p.AvgLatency > 0 {
				trend.LatencyTrend = pctChange(p.AvgLatency, r.AvgLatency)
			}
			if prevTP := tokensPerSecond(p.TPCompletionTokens, p.TPLatencyMs); prevTP > 0 {
				trend.ThroughputTrend = pctChange(prevTP, entry.Throughput)
			}
		}
		rankings = append(rankings, ModelRankingWithTrend{ModelRankingEntry: entry, Trend: trend})
	}
	return &ModelRankingResult{Rankings: rankings}, nil
}

// proxyRankingDimensions are the ranking dimensions proxy_logs has a column for. The
// team, customer, business unit, project and user dimensions are not recorded on proxy
// rows, so those rankings come back empty rather than failing.
var proxyRankingDimensions = map[RankingDimension]bool{
	RankingDimensionVirtualKey:          true,
	RankingDimensionApp:                 true,
	RankingDimensionUserAgent:           true,
	RankingDimensionRoutingRule:         true,
	RankingDimensionSelectedKey:         true,
	RankingDimensionAlias:               true,
	RankingDimensionComplexityTier:      true,
	RankingDimensionComplexityMechanism: true,
	RankingDimensionModelRouter:         true,
}

// GetProxyLogsDimensionRankings ranks proxy_logs by an attribution dimension with trends against the previous period.
func (s *RDBLogStore) GetProxyLogsDimensionRankings(ctx context.Context, filters ProxyLogFilters, dimension RankingDimension, limit *int) (*DimensionRankingResult, error) {
	result := &DimensionRankingResult{Dimension: dimension, Rankings: []DimensionRankingWithTrend{}}
	idCol, nameCol, known := DimensionColumnDef(dimension)
	if !known || !proxyRankingDimensions[dimension] {
		return result, nil
	}
	group := proxyRankingGroup{
		selectKeys: fmt.Sprintf("%s AS key1, MAX(COALESCE(NULLIF(%s, ''), %s)) AS key2", idCol, nameCol, idCol),
		groupBy:    idCol,
		where:      fmt.Sprintf("%s IS NOT NULL AND %s <> ''", idCol, idCol),
	}
	current, err := s.proxyRankingRows(ctx, filters, group, rankingRowLimit(limit))
	if err != nil {
		return nil, fmt.Errorf("failed to get proxy %s rankings: %w", dimension, err)
	}
	// The name can differ between periods, so the trend is matched on the id alone.
	previous, err := s.proxyPreviousRows(ctx, filters, group, len(current) > 0)
	if err != nil {
		return nil, fmt.Errorf("failed to get previous period proxy %s rankings: %w", dimension, err)
	}
	previousByID := make(map[string]proxyRankingRow, len(previous))
	for key, row := range previous {
		previousByID[key[0]] = row
	}

	for _, r := range current {
		entry := DimensionRankingWithTrend{DimensionRankingEntry: DimensionRankingEntry{
			ID:            r.Key1,
			Name:          r.Key2,
			TotalRequests: r.TotalRequests,
			TotalTokens:   r.TotalTokens,
			TotalCost:     r.TotalCost,
		}}
		if p, ok := previousByID[r.Key1]; ok && p.TotalRequests > 0 {
			entry.Trend = DimensionRankingTrend{
				HasPreviousPeriod: true,
				RequestsTrend:     pctChange(float64(p.TotalRequests), float64(r.TotalRequests)),
				TokensTrend:       metricTrend(float64(p.TotalTokens), float64(r.TotalTokens)),
				CostTrend:         metricTrend(p.TotalCost, r.TotalCost),
			}
		}
		result.Rankings = append(result.Rankings, entry)
	}
	return result, nil
}
