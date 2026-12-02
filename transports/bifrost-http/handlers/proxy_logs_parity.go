package handlers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	"github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/maximhq/bifrost/framework/sidekiq"
	"github.com/maximhq/bifrost/plugins/logging"
	"github.com/valyala/fasthttp"
)

const defaultProxyRetentionDays = 30

// ProxyRetentionSettings is the API contract for /api/proxy/settings.
type ProxyRetentionSettings struct {
	ProxyLogRetentionDays            int `json:"proxy_log_retention_days"`
	ProxyStreamGenerateRetentionDays int `json:"proxy_stream_generate_retention_days"`
}

type proxyRetentionSettingsPayload struct {
	ProxyLogRetentionDays            *int `json:"proxy_log_retention_days"`
	ProxyStreamGenerateRetentionDays *int `json:"proxy_stream_generate_retention_days"`
}

// SetSidekiqBackend wires the Sidekiq runner, durable job store, and LoggerPlugin
// so /api/proxy/logs/recalculate-cost can run background cost recalculation jobs.
func (h *ProxyLogsHandler) SetSidekiqBackend(runner *sidekiq.Runner, store SidekiqJobStore, plugin *logging.LoggerPlugin) {
	h.sidekiqRunner = runner
	h.sidekiqStore = store
	h.loggerPlugin = plugin
	if runner != nil && plugin != nil {
		runner.Register(logging.ProxyCostRecalcJobKind, func(ctx context.Context, job tables.TableSidekiqJob, progress sidekiq.ProgressFunc) (string, error) {
			return plugin.RunProxyCostRecalcJob(ctx, job.Metadata, func(meta string) error {
				return progress(meta)
			})
		})
		runner.RegisterSummarizer(logging.ProxyCostRecalcJobKind, func(metadata string) sidekiq.JobSummary {
			done, total, message := logging.CostRecalcProgress(metadata)
			return sidekiq.JobSummary{Done: done, Total: total, Message: message}
		})
	}
}

// SetRetentionUpdater sets the callback invoked after PUT /api/proxy/settings
// persists new proxy retention windows so LogsCleaner updates immediately.
func (h *ProxyLogsHandler) SetRetentionUpdater(fn func(ctx context.Context, nonStreamDays, streamGenerateDays int) error) {
	h.retentionUpdater = fn
}

func redactHiddenProxyLog(entry *logstore.ProxyLog) {
	if entry == nil || !entry.ContentHidden {
		return
	}
	entry.RequestBody = nil
	entry.ResponseBody = nil
	entry.RawQuery = ""
	entry.RawRequest = ""
	entry.RawResponse = ""
	entry.InputHistoryParsed = nil
	entry.ResponsesInputHistoryParsed = nil
	entry.OutputMessageParsed = nil
	entry.ResponsesOutputParsed = nil
	entry.ContentSummary = ""
}

func parseProxyLogParityFilters(ctx *fasthttp.RequestCtx, f *logstore.ProxyLogFilters) error {
	qa := ctx.QueryArgs()
	if f.ProxyScope == "" {
		f.ProxyScope = "antigravity"
	}
	f.ContentSearch = strings.TrimSpace(string(qa.Peek("content_search")))
	f.RequestID = strings.TrimSpace(string(qa.Peek("request_id")))
	f.ParentRequestID = strings.TrimSpace(string(qa.Peek("parent_request_id")))
	if strings.EqualFold(strings.TrimSpace(string(qa.Peek("roots_only"))), "true") {
		f.RootsOnly = true
	}
	if v := strings.TrimSpace(string(qa.Peek("providers"))); v != "" {
		f.Providers = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("models"))); v != "" {
		f.Models = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("aliases"))); v != "" {
		f.Aliases = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("objects"))); v != "" {
		f.Objects = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("selected_key_ids"))); v != "" {
		f.SelectedKeyIDs = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("virtual_key_ids"))); v != "" {
		f.VirtualKeyIDs = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("routing_rule_ids"))); v != "" {
		f.RoutingRuleIDs = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("model_router_ids"))); v != "" {
		f.ModelRouterIDs = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("routing_engine_used"))); v != "" {
		f.RoutingEngineUsed = parseCommaSeparated(v)
	}
	if v := string(qa.Peek("apps")); v != "" {
		f.Apps = parseStringArrayParam(v)
	}
	if v := string(qa.Peek("user_agents")); v != "" {
		f.UserAgents = parseStringArrayParam(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("stop_reasons"))); v != "" {
		f.StopReasons = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("tool_call_names"))); v != "" {
		f.ToolCallNames = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("complexity_tiers"))); v != "" {
		f.ComplexityTiers = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("complexity_mechanisms"))); v != "" {
		f.ComplexityMechanisms = parseCommaSeparated(v)
	}
	if v := strings.TrimSpace(string(qa.Peek("cache_hit_types"))); v != "" {
		f.CacheHitTypes = parseCommaSeparated(v)
	}
	if raw := strings.TrimSpace(string(qa.Peek("stream"))); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("invalid stream: must be boolean")
		}
		f.Stream = &b
	}
	if strings.EqualFold(strings.TrimSpace(string(qa.Peek("missing_cost_only"))), "true") {
		f.MissingCostOnly = true
	}
	if raw := strings.TrimSpace(string(qa.Peek("min_latency"))); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return fmt.Errorf("invalid min_latency")
		}
		f.MinLatency = &v
	}
	if raw := strings.TrimSpace(string(qa.Peek("max_latency"))); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return fmt.Errorf("invalid max_latency")
		}
		f.MaxLatency = &v
	}
	if raw := strings.TrimSpace(string(qa.Peek("min_tokens"))); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil {
			return fmt.Errorf("invalid min_tokens")
		}
		f.MinTokens = &v
	}
	if raw := strings.TrimSpace(string(qa.Peek("max_tokens"))); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil {
			return fmt.Errorf("invalid max_tokens")
		}
		f.MaxTokens = &v
	}
	if raw := strings.TrimSpace(string(qa.Peek("min_cost"))); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return fmt.Errorf("invalid min_cost")
		}
		f.MinCost = &v
	}
	if raw := strings.TrimSpace(string(qa.Peek("max_cost"))); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return fmt.Errorf("invalid max_cost")
		}
		f.MaxCost = &v
	}
	for kBytes, vBytes := range qa.All() {
		k := string(kBytes)
		if !strings.HasPrefix(k, "metadata_") {
			continue
		}
		metaKey := strings.TrimPrefix(k, "metadata_")
		if metaKey == "" {
			continue
		}
		vals := parseCommaSeparated(string(vBytes))
		if len(vals) == 0 {
			continue
		}
		if f.MetadataFilters == nil {
			f.MetadataFilters = make(map[string][]string)
		}
		f.MetadataFilters[metaKey] = vals
	}
	if f.RequestID != "" {
		f.StartTime = nil
		f.EndTime = nil
	} else if period := strings.TrimSpace(string(qa.Peek("period"))); period != "" {
		tz := strings.TrimSpace(string(qa.Peek("timezone")))
		if start, end := ResolvePeriod(period, tz); start != nil {
			f.StartTime = start
			f.EndTime = end
		}
	}
	return nil
}

func (h *ProxyLogsHandler) resolveProxyHistogramParams(ctx *fasthttp.RequestCtx) (logstore.ProxyLogFilters, int64, bool) {
	filters, err := parseProxyLogFilters(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return filters, 0, false
	}
	var bucketSize int64
	if raw := strings.TrimSpace(string(ctx.QueryArgs().Peek("bucket_size"))); raw != "" {
		bucketSize, err = parseBucketSizeOverride(raw, filters.StartTime, filters.EndTime)
		if err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return filters, 0, false
		}
	}
	return filters, bucketSize, true
}

func (h *ProxyLogsHandler) getHistogram(ctx *fasthttp.RequestCtx) {
	store := h.store(ctx)
	if store == nil {
		return
	}
	filters, bucketSize, ok := h.resolveProxyHistogramParams(ctx)
	if !ok {
		return
	}
	res, err := store.GetProxyLogsHistogram(safeProxyContext(ctx), filters, bucketSize)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "failed to get proxy log histogram")
		return
	}
	SendJSON(ctx, res)
}

func (h *ProxyLogsHandler) getTokenHistogram(ctx *fasthttp.RequestCtx) {
	store := h.store(ctx)
	if store == nil {
		return
	}
	filters, bucketSize, ok := h.resolveProxyHistogramParams(ctx)
	if !ok {
		return
	}
	res, err := store.GetProxyLogsTokenHistogram(safeProxyContext(ctx), filters, bucketSize)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "failed to get proxy token histogram")
		return
	}
	SendJSON(ctx, res)
}

func (h *ProxyLogsHandler) getCostHistogram(ctx *fasthttp.RequestCtx) {
	store := h.store(ctx)
	if store == nil {
		return
	}
	filters, bucketSize, ok := h.resolveProxyHistogramParams(ctx)
	if !ok {
		return
	}
	res, err := store.GetProxyLogsCostHistogram(safeProxyContext(ctx), filters, bucketSize)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "failed to get proxy cost histogram")
		return
	}
	SendJSON(ctx, res)
}

func (h *ProxyLogsHandler) getLatencyHistogram(ctx *fasthttp.RequestCtx) {
	store := h.store(ctx)
	if store == nil {
		return
	}
	filters, bucketSize, ok := h.resolveProxyHistogramParams(ctx)
	if !ok {
		return
	}
	res, err := store.GetProxyLogsLatencyHistogram(safeProxyContext(ctx), filters, bucketSize)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "failed to get proxy latency histogram")
		return
	}
	SendJSON(ctx, res)
}

func (h *ProxyLogsHandler) getLogTrace(ctx *fasthttp.RequestCtx) {
	store := h.store(ctx)
	if store == nil {
		return
	}
	logID, _ := ctx.UserValue("log_id").(string)
	if strings.TrimSpace(logID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "log_id is required")
		return
	}
	traceRes, err := store.GetProxyLogTrace(safeProxyContext(ctx), logID)
	if err != nil {
		if errors.Is(err, logstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "proxy log not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "failed to get proxy log trace")
		return
	}
	redactHiddenProxyLog(traceRes.Root)
	for _, attempt := range traceRes.Attempts {
		redactHiddenProxyLog(attempt)
	}
	SendJSON(ctx, traceRes)
}

type proxyRecalcFiltersPayload struct {
	Filters struct {
		logstore.ProxyLogFilters
		Period   string `json:"period"`
		Timezone string `json:"timezone"`
	} `json:"filters"`
}

func (h *ProxyLogsHandler) recalculateCosts(ctx *fasthttp.RequestCtx) {
	if h.loggerPlugin == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "logging plugin is not active for cost recalculation")
		return
	}
	var payload proxyRecalcFiltersPayload
	if len(ctx.PostBody()) > 0 {
		if err := sonic.Unmarshal(ctx.PostBody(), &payload); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("invalid request body: %v", err))
			return
		}
	}
	filters := payload.Filters.ProxyLogFilters
	if filters.ProxyScope == "" {
		filters.ProxyScope = "antigravity"
	}
	if payload.Filters.Period != "" {
		if start, end := ResolvePeriod(payload.Filters.Period, payload.Filters.Timezone); start != nil {
			filters.StartTime = start
			filters.EndTime = end
		}
	}

	reqCtx := safeProxyContext(ctx)
	metaJSON, err := h.loggerPlugin.BuildProxyCostRecalcJobMeta(reqCtx, filters, filters.MissingCostOnly)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
		return
	}

	if h.sidekiqRunner == nil || h.sidekiqStore == nil {
		// Synchronous fallback (e.g., standalone tests without Sidekiq).
		finalMetaJSON, runErr := h.loggerPlugin.RunProxyCostRecalcJob(reqCtx, metaJSON, func(string) error { return nil })
		if runErr != nil {
			SendError(ctx, fasthttp.StatusInternalServerError, runErr.Error())
			return
		}
		var meta logging.ProxyCostRecalcJobMeta
		_ = sonic.Unmarshal([]byte(finalMetaJSON), &meta)
		SendJSON(ctx, recalcJobStatus{
			Status:    tables.SidekiqStatusCompleted,
			Total:     meta.Total,
			Processed: meta.Processed,
			Updated:   meta.Updated,
			Skipped:   meta.Skipped,
			Message:   meta.Message,
		})
		return
	}

	if existing, err := h.sidekiqStore.GetInFlightSidekiqJobByKind(reqCtx, logging.ProxyCostRecalcJobKind); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to check in-flight cost recalculation job: %v", err))
		return
	} else if existing != nil {
		ctx.SetStatusCode(fasthttp.StatusConflict)
		SendJSON(ctx, recalcJobStatusFromRow(existing))
		return
	}

	jobID := uuid.NewString()
	createdBy, _ := ctx.UserValue(schemas.BifrostContextKeyUserID).(string)
	if err := h.sidekiqRunner.Enqueue(reqCtx, jobID, logging.ProxyCostRecalcJobKind, metaJSON, createdBy); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to enqueue cost recalculation job: %v", err))
		return
	}
	ctx.SetStatusCode(fasthttp.StatusAccepted)
	var meta logging.ProxyCostRecalcJobMeta
	_ = sonic.Unmarshal([]byte(metaJSON), &meta)
	SendJSON(ctx, recalcJobStatus{
		ID:     jobID,
		Status: tables.SidekiqStatusPending,
		Total:  meta.Total,
	})
}

func (h *ProxyLogsHandler) getRecalculateCostStatus(ctx *fasthttp.RequestCtx) {
	if h.sidekiqStore == nil {
		SendJSON(ctx, recalcJobStatus{Status: "idle"})
		return
	}
	reqCtx := safeProxyContext(ctx)
	if id := strings.TrimSpace(string(ctx.QueryArgs().Peek("id"))); id != "" {
		job, err := h.sidekiqStore.GetSidekiqJob(reqCtx, id)
		if err != nil {
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to fetch cost recalculation job: %v", err))
			return
		}
		if job == nil || job.Kind != logging.ProxyCostRecalcJobKind {
			SendError(ctx, fasthttp.StatusNotFound, "cost recalculation job not found")
			return
		}
		SendJSON(ctx, recalcJobStatusFromRow(job))
		return
	}
	job, err := h.sidekiqStore.GetInFlightSidekiqJobByKind(reqCtx, logging.ProxyCostRecalcJobKind)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to check cost recalculation status: %v", err))
		return
	}
	if job == nil {
		SendJSON(ctx, recalcJobStatus{Status: "idle"})
		return
	}
	SendJSON(ctx, recalcJobStatusFromRow(job))
}

func (h *ProxyLogsHandler) cancelRecalculateCostJob(ctx *fasthttp.RequestCtx) {
	if h.sidekiqRunner == nil || h.sidekiqStore == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "background job runner is not configured")
		return
	}
	reqCtx := safeProxyContext(ctx)
	id := strings.TrimSpace(string(ctx.QueryArgs().Peek("id")))
	if id == "" && len(ctx.PostBody()) > 0 {
		var body struct {
			ID string `json:"id"`
		}
		if err := sonic.Unmarshal(ctx.PostBody(), &body); err == nil {
			id = strings.TrimSpace(body.ID)
		}
	}
	var job *tables.TableSidekiqJob
	var err error
	if id != "" {
		job, err = h.sidekiqStore.GetSidekiqJob(reqCtx, id)
	} else {
		job, err = h.sidekiqStore.GetInFlightSidekiqJobByKind(reqCtx, logging.ProxyCostRecalcJobKind)
	}
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to find cost recalculation job: %v", err))
		return
	}
	if job == nil || job.Kind != logging.ProxyCostRecalcJobKind {
		SendError(ctx, fasthttp.StatusNotFound, "cost recalculation job not found")
		return
	}
	if _, err := h.sidekiqRunner.Cancel(reqCtx, job.ID); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to cancel job: %v", err))
		return
	}
	if fresh, ferr := h.sidekiqStore.GetSidekiqJob(reqCtx, job.ID); ferr == nil && fresh != nil {
		SendJSON(ctx, recalcJobStatusFromRow(fresh))
		return
	}
	SendJSON(ctx, recalcJobStatus{ID: job.ID, Status: tables.SidekiqStatusCancelled})
}

func (h *ProxyLogsHandler) resolvedProxySettings(ctx context.Context) ProxyRetentionSettings {
	out := ProxyRetentionSettings{
		ProxyLogRetentionDays:            defaultProxyRetentionDays,
		ProxyStreamGenerateRetentionDays: defaultProxyRetentionDays,
	}
	if h.config == nil {
		return out
	}
	if h.config.ConfigStore != nil {
		if cfg, err := h.config.ConfigStore.GetClientConfig(ctx); err == nil && cfg != nil {
			if cfg.ProxyLogRetentionDays >= 1 {
				out.ProxyLogRetentionDays = cfg.ProxyLogRetentionDays
			}
			if cfg.ProxyStreamGenerateRetentionDays >= 1 {
				out.ProxyStreamGenerateRetentionDays = cfg.ProxyStreamGenerateRetentionDays
			}
			return out
		}
	}
	h.config.Mu.RLock()
	cc := h.config.ClientConfig
	if cc != nil {
		if cc.ProxyLogRetentionDays >= 1 {
			out.ProxyLogRetentionDays = cc.ProxyLogRetentionDays
		}
		if cc.ProxyStreamGenerateRetentionDays >= 1 {
			out.ProxyStreamGenerateRetentionDays = cc.ProxyStreamGenerateRetentionDays
		}
	}
	h.config.Mu.RUnlock()
	return out
}

func (h *ProxyLogsHandler) getSettings(ctx *fasthttp.RequestCtx) {
	SendJSON(ctx, h.resolvedProxySettings(safeProxyContext(ctx)))
}

func (h *ProxyLogsHandler) updateSettings(ctx *fasthttp.RequestCtx) {
	var payload proxyRetentionSettingsPayload
	if err := sonic.Unmarshal(ctx.PostBody(), &payload); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("invalid proxy settings payload: %v", err))
		return
	}
	if payload.ProxyLogRetentionDays == nil || *payload.ProxyLogRetentionDays < 1 {
		SendError(ctx, fasthttp.StatusBadRequest, "proxy_log_retention_days is required and must be an integer >= 1")
		return
	}
	if payload.ProxyStreamGenerateRetentionDays == nil || *payload.ProxyStreamGenerateRetentionDays < 1 {
		SendError(ctx, fasthttp.StatusBadRequest, "proxy_stream_generate_retention_days is required and must be an integer >= 1")
		return
	}

	reqCtx := safeProxyContext(ctx)
	nonStreamDays := *payload.ProxyLogRetentionDays
	streamGenDays := *payload.ProxyStreamGenerateRetentionDays

	if h.config != nil {
		var updated *configstore.ClientConfig
		if h.config.ConfigStore != nil {
			existing, err := h.config.ConfigStore.GetClientConfig(reqCtx)
			if err != nil {
				SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to load client configuration: %v", err))
				return
			}
			if existing != nil {
				copyCfg := *existing
				updated = &copyCfg
			}
		}
		if updated == nil {
			h.config.Mu.RLock()
			if h.config.ClientConfig != nil {
				copyCfg := *h.config.ClientConfig
				updated = &copyCfg
			} else {
				updated = &configstore.ClientConfig{
					InitialPoolSize: schemas.DefaultInitialPoolSize,
					LogRetentionDays: 365,
				}
			}
			h.config.Mu.RUnlock()
		}
		if updated.LogRetentionDays < 1 {
			updated.LogRetentionDays = 365
		}
		updated.ProxyLogRetentionDays = nonStreamDays
		updated.ProxyStreamGenerateRetentionDays = streamGenDays

		if h.config.ConfigStore != nil {
			if err := h.config.ConfigStore.UpdateClientConfig(reqCtx, updated); err != nil {
				SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to save proxy settings: %v", err))
				return
			}
		}

		h.config.Mu.Lock()
		if h.config.ClientConfig == nil {
			h.config.ClientConfig = updated
		} else {
			*h.config.ClientConfig = *updated
		}
		h.config.Mu.Unlock()
	}

	if h.retentionUpdater != nil {
		if err := h.retentionUpdater(reqCtx, nonStreamDays, streamGenDays); err != nil {
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to apply proxy retention schedule: %v", err))
			return
		}
	}

	SendJSON(ctx, ProxyRetentionSettings{
		ProxyLogRetentionDays:            nonStreamDays,
		ProxyStreamGenerateRetentionDays: streamGenDays,
	})
}
