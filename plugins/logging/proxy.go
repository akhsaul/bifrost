package logging

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/logstore"
)

// ProxyLogCallback is invoked asynchronously after an Antigravity proxy log entry
// is created or updated in proxy_logs (e.g., to broadcast real-time "proxy_log" WebSocket updates).
type ProxyLogCallback func(operation string, entry *logstore.ProxyLog)

// SetProxyLogCallback sets a callback invoked for Antigravity proxy log events
// written directly to proxy_logs by the logger plugin.
func (p *LoggerPlugin) SetProxyLogCallback(callback ProxyLogCallback) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.proxyLogCallback = callback
}

func (p *LoggerPlugin) notifyProxyLogCallbacks(operation string, entry *logstore.ProxyLog) {
	if entry == nil {
		return
	}
	p.mu.Lock()
	cb := p.proxyLogCallback
	p.mu.Unlock()
	if cb != nil {
		cb(operation, entry)
	}
}

func isProxyRequest(ctx *schemas.BifrostContext) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(schemas.BifrostContextKeyIsProxyRequest).(bool)
	return v
}

func (p *LoggerPlugin) markProxyRequest(entryID string, meta *schemas.ProxyLogMeta) {
	if entryID == "" {
		return
	}
	p.hasProxyRequests.Store(true)
	p.proxyMetaByLogID.Store(entryID, meta)
}

func (p *LoggerPlugin) takeProxyMeta(entryID string) (*schemas.ProxyLogMeta, bool) {
	if !p.hasProxyRequests.Load() || entryID == "" {
		return nil, false
	}
	val, ok := p.proxyMetaByLogID.LoadAndDelete(entryID)
	if !ok {
		return nil, false
	}
	meta, _ := val.(*schemas.ProxyLogMeta)
	return meta, true
}

func (p *LoggerPlugin) recordProxyContextForEntry(ctx *schemas.BifrostContext, entryID string) {
	var meta *schemas.ProxyLogMeta
	if ctx != nil {
		if m, ok := ctx.Value(schemas.BifrostContextKeyProxyLogMeta).(*schemas.ProxyLogMeta); ok {
			meta = m
		}
		ctx.SetValue(schemas.BifrostContextKeyProxyLogHandled, true)
	}
	meta.MarkHandled()
	p.markProxyRequest(entryID, meta)
}

func strPtrIfNonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func buildProxyLogFromLogEntry(entry *logstore.Log, meta *schemas.ProxyLogMeta) *logstore.ProxyLog {
	if entry == nil {
		return nil
	}
	pl := &logstore.ProxyLog{
		ID:                          entry.ID,
		Timestamp:                   entry.Timestamp,
		CreatedAt:                   entry.CreatedAt,
		ProxyScope:                  "antigravity",
		EntryChannel:                "inference",
		HTTPMethod:                  "POST",
		Disposition:                 "routed",
		Status:                      entry.Status,
		Stream:                      entry.Stream,
		Latency:                     entry.Latency,
		Provider:                    entry.Provider,
		Model:                       entry.Model,
		UserAgent:                   entry.UserAgent,
		ClientIP:                    entry.ClientIP,
		VirtualKeyID:                entry.VirtualKeyID,
		VirtualKeyName:              entry.VirtualKeyName,
		RequestBody:                 strPtrIfNonEmpty(entry.PassthroughRequestBody),
		ResponseBody:                strPtrIfNonEmpty(entry.PassthroughResponseBody),
		ContentHidden:               entry.ContentHidden,
		ObjectType:                  entry.Object,
		IsPassthrough:               entry.IsPassthrough,
		Alias:                       entry.Alias,
		ServedModel:                 entry.ServedModel,
		ParentRequestID:             entry.ParentRequestID,
		FallbackIndex:               entry.FallbackIndex,
		NumberOfRetries:             entry.NumberOfRetries,
		SelectedKeyID:               strPtrIfNonEmpty(entry.SelectedKeyID),
		SelectedKeyName:             strPtrIfNonEmpty(entry.SelectedKeyName),
		RoutingRuleID:               entry.RoutingRuleID,
		RoutingRuleName:             entry.RoutingRuleName,
		ModelRouterID:               entry.ModelRouterID,
		ModelRouterName:             entry.ModelRouterName,
		RoutingEnginesUsed:          entry.RoutingEnginesUsed,
		ComplexityTier:              entry.ComplexityTier,
		ComplexityMechanism:         entry.ComplexityMechanism,
		App:                         entry.App,
		SessionID:                   entry.SessionID,
		AgentCorrelationID:          entry.AgentCorrelationID,
		InputHistoryParsed:          entry.InputHistoryParsed,
		ResponsesInputHistoryParsed: entry.ResponsesInputHistoryParsed,
		OutputMessageParsed:         entry.OutputMessageParsed,
		ResponsesOutputParsed:       entry.ResponsesOutputParsed,
		ParamsParsed:                entry.ParamsParsed,
		ToolsParsed:                 entry.ToolsParsed,
		ToolCallsParsed:             entry.ToolCallsParsed,
		ToolCallNames:               entry.ToolCallNames,
		StopReason:                  entry.StopReason,
		TokenUsageParsed:            entry.TokenUsageParsed,
		PromptTokens:                entry.PromptTokens,
		CompletionTokens:            entry.CompletionTokens,
		TotalTokens:                 entry.TotalTokens,
		CachedReadTokens:            entry.CachedReadTokens,
		Cost:                        entry.Cost,
		UpstreamLatency:             entry.UpstreamLatency,
		OverheadLatency:             entry.OverheadLatency,
		CacheDebugParsed:            entry.CacheDebugParsed,
		GuardrailDebugParsed:        entry.GuardrailDebugParsed,
		RoutingMetadataParsed:       entry.RoutingMetadataParsed,
		MetadataParsed:              entry.MetadataParsed,
		PluginLogs:                  entry.PluginLogs,
		ErrorDetailsParsed:          entry.ErrorDetailsParsed,
		ContentSummary:              entry.ContentSummary,
		RawRequest:                  entry.RawRequest,
		RawResponse:                 entry.RawResponse,
		IsLargePayloadRequest:       entry.IsLargePayloadRequest,
		IsLargePayloadResponse:      entry.IsLargePayloadResponse,
		HasObject:                   entry.HasObject,
	}

	if entry.CostBreakdown != nil {
		pl.InputCost = entry.CostBreakdown.InputCost
		pl.OutputCost = entry.CostBreakdown.OutputCost
		pl.AdditionalCost = entry.CostBreakdown.AdditionalCost
		pl.CostBreakdown = entry.CostBreakdown
	}

	if entry.ErrorDetailsParsed != nil {
		if entry.ErrorDetailsParsed.StatusCode != nil {
			pl.StatusCode = *entry.ErrorDetailsParsed.StatusCode
		}
		if entry.ErrorDetailsParsed.Error != nil && entry.ErrorDetailsParsed.Error.Message != "" {
			msg := entry.ErrorDetailsParsed.Error.Message
			pl.ErrorMessage = &msg
		}
	}

	if meta != nil {
		if meta.ProxyScope != "" {
			pl.ProxyScope = meta.ProxyScope
		}
		if meta.EntryChannel != "" {
			pl.EntryChannel = meta.EntryChannel
		}
		if meta.Disposition != "" {
			pl.Disposition = meta.Disposition
		}
		if meta.HTTPMethod != "" {
			pl.HTTPMethod = meta.HTTPMethod
		}
		if meta.TargetDomain != "" {
			pl.TargetDomain = meta.TargetDomain
		}
		if meta.EndpointPath != "" {
			pl.EndpointPath = meta.EndpointPath
		}
		if meta.RawQuery != "" {
			pl.RawQuery = meta.RawQuery
		}
		if meta.MatchedRuleID != "" {
			id := meta.MatchedRuleID
			pl.MatchedRuleID = &id
		}
		if meta.MatchedRuleName != "" {
			name := meta.MatchedRuleName
			pl.MatchedRuleName = &name
		}
		if len(meta.RequestHeaders) > 0 {
			pl.RequestHeadersParsed = meta.RequestHeaders
		}
		if len(meta.OutgoingHeaders) > 0 {
			pl.OutgoingHeadersParsed = meta.OutgoingHeaders
		}
		if meta.BytesIn > 0 {
			pl.BytesIn = meta.BytesIn
		}
		if meta.BytesOut > 0 {
			pl.BytesOut = meta.BytesOut
		}
		if meta.StatusCode > 0 {
			pl.StatusCode = meta.StatusCode
		}
		if pl.UserAgent == nil && meta.UserAgent != "" {
			ua := meta.UserAgent
			pl.UserAgent = &ua
		}
		if pl.ClientIP == nil && meta.ClientIP != "" {
			ip := meta.ClientIP
			pl.ClientIP = &ip
		}
	}

	if pl.StatusCode == 0 {
		switch pl.Status {
		case logStatusSuccess:
			pl.StatusCode = 200
		case logStatusError:
			pl.StatusCode = 502
		}
	}
	if strings.EqualFold(pl.Status, logStatusError) && pl.Disposition == "routed" {
		pl.Disposition = "error"
	}
	if entry.IsPassthrough {
		if pl.EntryChannel == "" || pl.EntryChannel == "inference" {
			pl.EntryChannel = "passthrough"
		}
		if pl.Disposition == "routed" && pl.Status != logStatusError {
			pl.Disposition = "passthrough"
		}
	}
	return pl
}

func (p *LoggerPlugin) insertProxyLogIndividually(ctx context.Context, entry *logstore.ProxyLog) bool {
	if err := entry.SerializeFields(); err != nil {
		p.logger.Warn("failed to serialize proxy log %s: %v", entry.ID, err)
	}
	_, err := p.store.BatchCreateProxyLogsIfNotExists(ctx, []*logstore.ProxyLog{entry})
	if err == nil {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	p.logger.Warn("individual insert failed for proxy log %s: %v", entry.ID, err)
	p.droppedRequests.Add(1)
	return true
}

func buildProxyLogUpdateMap(u *logstore.ProxyLog) map[string]any {
	if u == nil {
		return nil
	}
	_ = u.SerializeFields()
	updates := map[string]any{
		"status":                    u.Status,
		"status_code":               u.StatusCode,
		"disposition":               u.Disposition,
		"content_hidden":            u.ContentHidden,
		"prompt_tokens":             u.PromptTokens,
		"completion_tokens":         u.CompletionTokens,
		"total_tokens":              u.TotalTokens,
		"cached_read_tokens":        u.CachedReadTokens,
		"input_cost":                u.InputCost,
		"output_cost":               u.OutputCost,
		"additional_cost":           u.AdditionalCost,
		"bytes_out":                 u.BytesOut,
		"is_large_payload_request":  u.IsLargePayloadRequest,
		"is_large_payload_response": u.IsLargePayloadResponse,
	}
	if u.Latency != nil {
		updates["latency"] = *u.Latency
	}
	if u.UpstreamLatency != nil {
		updates["upstream_latency"] = *u.UpstreamLatency
	}
	if u.OverheadLatency != nil {
		updates["overhead_latency"] = *u.OverheadLatency
	}
	if u.Cost != nil {
		updates["cost"] = *u.Cost
	}
	if u.OutputMessage != "" {
		updates["output_message"] = u.OutputMessage
	}
	if u.ResponsesOutput != "" {
		updates["responses_output"] = u.ResponsesOutput
	}
	if u.TokenUsage != "" {
		updates["token_usage"] = u.TokenUsage
	}
	if u.ErrorDetails != "" {
		updates["error_details"] = u.ErrorDetails
	} else if u.Status == logStatusSuccess {
		updates["error_details"] = ""
	}
	if u.ErrorMessage != nil {
		updates["error_message"] = *u.ErrorMessage
	} else if u.Status == logStatusSuccess {
		updates["error_message"] = nil
	}
	if u.ContentSummary != "" {
		updates["content_summary"] = u.ContentSummary
	}
	if u.StopReason != nil {
		updates["stop_reason"] = *u.StopReason
	}
	if u.RawRequest != "" {
		updates["raw_request"] = u.RawRequest
	}
	if u.RawResponse != "" {
		updates["raw_response"] = u.RawResponse
	}
	if u.PluginLogs != "" {
		updates["plugin_logs"] = u.PluginLogs
	}
	return updates
}

// ProxyCostRecalcJobKind is the sidekiq job kind used for proxy_logs cost recalculation.
const ProxyCostRecalcJobKind = "proxy_logs_recalculate_cost"

// ProxyCostRecalcJobMeta holds the durable state of a proxy_logs cost recalculation job.
type ProxyCostRecalcJobMeta struct {
	Filters         logstore.ProxyLogFilters `json:"filters"`
	MissingCostOnly bool                     `json:"missing_cost_only"`
	CursorTime      *time.Time               `json:"cursor_time,omitempty"`
	CursorID        string                   `json:"cursor_id,omitempty"`
	Total           int64                    `json:"total"`
	Processed       int                      `json:"processed"`
	Updated         int                      `json:"updated"`
	Skipped         int                      `json:"skipped"`
	Message         string                   `json:"message,omitempty"`
}

func proxyLogToLogForCostRecalc(p *logstore.ProxyLog) *logstore.Log {
	if p == nil {
		return &logstore.Log{}
	}
	return &logstore.Log{
		ID:                  p.ID,
		Timestamp:           p.Timestamp,
		Provider:            p.Provider,
		Model:               p.Model,
		Alias:               p.Alias,
		ServedModel:         p.ServedModel,
		Object:              p.ObjectType,
		TokenUsageParsed:    p.TokenUsageParsed,
		CacheDebugParsed:    p.CacheDebugParsed,
		Cost:                p.Cost,
		CostBreakdown:       p.CostBreakdown,
		IsPassthrough:       p.IsPassthrough,
		Stream:              p.Stream,
		RoutingMetadataParsed: p.RoutingMetadataParsed,
	}
}

// BuildProxyCostRecalcJobMeta counts matching proxy_logs rows and serializes initial job metadata.
func (p *LoggerPlugin) BuildProxyCostRecalcJobMeta(ctx context.Context, filters logstore.ProxyLogFilters, missingCostOnly bool) (string, error) {
	if p.pricingManager == nil {
		return "", fmt.Errorf("pricing manager is not configured")
	}
	countFilters := filters
	countFilters.MissingCostOnly = missingCostOnly
	stats, err := p.store.GetProxyLogStats(ctx, countFilters)
	if err != nil {
		return "", fmt.Errorf("failed to count proxy logs for cost recalculation: %w", err)
	}
	meta := ProxyCostRecalcJobMeta{
		Filters:         countFilters,
		MissingCostOnly: missingCostOnly,
		Total:           stats.TotalRequests,
	}
	data, err := sonic.Marshal(&meta)
	if err != nil {
		return "", fmt.Errorf("failed to marshal proxy cost recalc job metadata: %w", err)
	}
	return string(data), nil
}

// RunProxyCostRecalcJob executes a proxy_logs cost recalculation job using checkpointed batches.
func (p *LoggerPlugin) RunProxyCostRecalcJob(ctx context.Context, metaJSON string, checkpoint func(string) error) (string, error) {
	if p.pricingManager == nil {
		return metaJSON, fmt.Errorf("pricing manager is not configured")
	}
	var meta ProxyCostRecalcJobMeta
	if err := sonic.Unmarshal([]byte(metaJSON), &meta); err != nil {
		return metaJSON, fmt.Errorf("failed to parse proxy cost recalc job metadata: %w", err)
	}
	lastGood := metaJSON
	snapshot := func() string {
		if b, err := sonic.Marshal(&meta); err == nil {
			lastGood = string(b)
		}
		return lastGood
	}

	filters := meta.Filters
	filters.MissingCostOnly = meta.MissingCostOnly
	for {
		if err := ctx.Err(); err != nil {
			meta.Message = fmt.Sprintf("Stopped early after checking %d proxy log(s): %d updated, %d skipped.", meta.Processed, meta.Updated, meta.Skipped)
			_ = checkpoint(snapshot())
			return snapshot(), err
		}
		res, err := p.store.SearchProxyLogsForBilling(ctx, filters, logstore.PaginationOptions{
			Limit:          costRecalcPageSize,
			SortBy:         "timestamp",
			Order:          "asc",
			SkipCount:      true,
			AfterTimestamp: meta.CursorTime,
			AfterID:        meta.CursorID,
		})
		if err != nil {
			return snapshot(), fmt.Errorf("failed to search proxy logs for cost recalculation: %w", err)
		}
		if len(res.Logs) == 0 {
			break
		}
		for _, row := range res.Logs {
			breakdown, err := p.calculateCostBreakdownForLog(proxyLogToLogForCostRecalc(row))
			if err != nil || breakdown == nil {
				meta.Skipped++
			} else {
				updates := map[string]any{
					"cost":            breakdown.TotalCost,
					"input_cost":      breakdown.InputCost,
					"output_cost":     breakdown.OutputCost,
					"additional_cost": breakdown.AdditionalCost,
				}
				if updErr := p.store.UpdateProxyLog(ctx, row.ID, updates); updErr != nil {
					meta.Skipped++
				} else {
					meta.Updated++
				}
			}
			meta.Processed++
		}
		last := res.Logs[len(res.Logs)-1]
		ts := last.Timestamp
		meta.CursorTime = &ts
		meta.CursorID = last.ID
		if err := checkpoint(snapshot()); err != nil {
			if cerr := ctx.Err(); cerr != nil {
				meta.Message = fmt.Sprintf("Stopped early after checking %d proxy log(s): %d updated, %d skipped.", meta.Processed, meta.Updated, meta.Skipped)
				return snapshot(), cerr
			}
			return snapshot(), err
		}
		if len(res.Logs) < costRecalcPageSize {
			break
		}
	}
	meta.Message = fmt.Sprintf("Recalculated %d proxy cost value(s); %d skipped.", meta.Updated, meta.Skipped)
	return snapshot(), nil
}
