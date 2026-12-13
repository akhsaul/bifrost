package handlers

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/fasthttp/router"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/maximhq/bifrost/framework/sidekiq"
	"github.com/maximhq/bifrost/plugins/logging"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/proxy"
	"github.com/valyala/fasthttp"
	"golang.org/x/sync/errgroup"
)

const proxyLogsMaxLimit = 1000

// ProxyLogsHandler serves read/stats/filterdata/delete, parity analytics, retention settings, and CA endpoints for Antigravity proxy logs.
type ProxyLogsHandler struct {
	config           *lib.Config
	forwardProxy     *proxy.ForwardProxy
	sidekiqRunner    *sidekiq.Runner
	sidekiqStore     SidekiqJobStore
	loggerPlugin     *logging.LoggerPlugin
	retentionUpdater func(ctx context.Context, nonStreamDays, streamGenerateDays int) error
}

// NewProxyLogsHandler creates a new ProxyLogsHandler.
func NewProxyLogsHandler(config *lib.Config) *ProxyLogsHandler {
	return &ProxyLogsHandler{config: config}
}

// SetForwardProxy attaches the forward proxy instance so CA endpoints can expose its MITM root cert.
func (h *ProxyLogsHandler) SetForwardProxy(fp *proxy.ForwardProxy) {
	h.forwardProxy = fp
}

// RegisterRoutes registers /api/proxy/logs*, /api/proxy/settings, and /api/proxy/ca* endpoints.
func (h *ProxyLogsHandler) RegisterRoutes(r *router.Router, middlewares ...schemas.BifrostHTTPMiddleware) {
	register := func(method, path string, handler fasthttp.RequestHandler) {
		r.Handle(method, path, lib.ChainMiddlewares(handler, middlewares...))
	}

	register(fasthttp.MethodGet, "/api/proxy/logs", h.listLogs)
	register(fasthttp.MethodGet, "/api/proxy/logs/stats", h.getStats)
	register(fasthttp.MethodGet, "/api/proxy/logs/filterdata", h.getFilterData)
	register(fasthttp.MethodGet, "/api/proxy/logs/histogram", h.getHistogram)
	register(fasthttp.MethodGet, "/api/proxy/logs/histogram/tokens", h.getTokenHistogram)
	register(fasthttp.MethodGet, "/api/proxy/logs/histogram/cost", h.getCostHistogram)
	register(fasthttp.MethodGet, "/api/proxy/logs/histogram/latency", h.getLatencyHistogram)
	register(fasthttp.MethodPost, "/api/proxy/logs/recalculate-cost", h.recalculateCosts)
	register(fasthttp.MethodGet, "/api/proxy/logs/recalculate-cost/status", h.getRecalculateCostStatus)
	register(fasthttp.MethodPost, "/api/proxy/logs/recalculate-cost/cancel", h.cancelRecalculateCostJob)
	register(fasthttp.MethodGet, "/api/proxy/logs/{log_id}/trace", h.getLogTrace)
	register(fasthttp.MethodGet, "/api/proxy/logs/{log_id}", h.getLog)
	register(fasthttp.MethodDelete, "/api/proxy/logs", h.deleteLogs)
	register(fasthttp.MethodGet, "/api/proxy/settings", h.getSettings)
	register(fasthttp.MethodPut, "/api/proxy/settings", h.updateSettings)
	register(fasthttp.MethodGet, "/api/proxy/ca-info", h.getCAInfo)
	register(fasthttp.MethodGet, "/api/proxy/ca.crt", h.getCACert)
}

func safeProxyContext(ctx *fasthttp.RequestCtx) context.Context {
	if ctx == nil || ctx.Conn() == nil {
		return context.Background()
	}
	return ctx
}

func (h *ProxyLogsHandler) store(ctx *fasthttp.RequestCtx) logstore.LogStore {
	if h.config == nil || h.config.LogsStore == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "logs store is not available")
		return nil
	}
	return h.config.LogsStore
}

func parseProxyLogTimeParam(raw string) (*time.Time, error) {
	return parseFlexibleTimestamp(raw)
}

func parseProxyLogFilters(ctx *fasthttp.RequestCtx) (logstore.ProxyLogFilters, error) {
	args := ctx.QueryArgs()
	value := func(name string) string { return strings.TrimSpace(string(args.Peek(name))) }
	multi := func(name string) []string {
		var out []string
		seen := make(map[string]struct{})
		for _, raw := range args.PeekMulti(name) {
			for _, part := range strings.Split(string(raw), ",") {
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					if _, ok := seen[trimmed]; !ok {
						seen[trimmed] = struct{}{}
						out = append(out, trimmed)
					}
				}
			}
		}
		return out
	}

	scope := value("proxy_scope")
	if scope == "" {
		scope = "antigravity"
	}

	f := logstore.ProxyLogFilters{
		ProxyScope:     scope,
		Status:         multi("status"),
		Dispositions:   multi("dispositions"),
		EntryChannels:  multi("entry_channels"),
		TargetDomains:  multi("target_domains"),
		HTTPMethods:    multi("http_methods"),
		BlockRuleIDs:   multi("block_rule_ids"),
		MatchedRuleIDs: multi("matched_rule_ids"),
		EndpointPath:   value("endpoint_path"),
		Search:         value("search"),
	}

	if raw := value("start_time"); raw != "" {
		t, err := parseProxyLogTimeParam(raw)
		if err != nil {
			return f, err
		}
		f.StartTime = t
	}
	if raw := value("end_time"); raw != "" {
		t, err := parseProxyLogTimeParam(raw)
		if err != nil {
			return f, err
		}
		f.EndTime = t
	}
	if period := value("period"); period != "" {
		start, end := ResolvePeriod(period, value("timezone"))
		if start == nil {
			return f, fmt.Errorf("invalid period: must be one of 1h, 6h, 24h, 7d, 30d, today, this_week, this_month")
		}
		f.StartTime, f.EndTime = start, end
	}
	if err := parseProxyLogParityFilters(ctx, &f); err != nil {
		return f, err
	}
	return f, nil
}

func (h *ProxyLogsHandler) listLogs(ctx *fasthttp.RequestCtx) {
	store := h.store(ctx)
	if store == nil {
		return
	}
	filters, err := parseProxyLogFilters(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	pagination := logstore.PaginationOptions{
		Limit:  25,
		SortBy: strings.TrimSpace(string(ctx.QueryArgs().Peek("sort_by"))),
		Order:  strings.TrimSpace(string(ctx.QueryArgs().Peek("order"))),
	}
	if raw := strings.TrimSpace(string(ctx.QueryArgs().Peek("limit"))); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit <= 0 || limit > proxyLogsMaxLimit {
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("invalid limit: must be between 1 and %d", proxyLogsMaxLimit))
			return
		}
		pagination.Limit = limit
	}
	if raw := strings.TrimSpace(string(ctx.QueryArgs().Peek("offset"))); raw != "" {
		offset, err := strconv.Atoi(raw)
		if err != nil || offset < 0 {
			SendError(ctx, fasthttp.StatusBadRequest, "invalid offset: must be zero or more")
			return
		}
		pagination.Offset = offset
	}
	if pagination.SortBy == "" {
		pagination.SortBy = "timestamp"
	}
	switch pagination.SortBy {
	case "timestamp", "latency", "tokens", "cost":
	default:
		SendError(ctx, fasthttp.StatusBadRequest, "invalid sort_by: must be one of timestamp, latency, tokens, cost")
		return
	}
	if pagination.Order == "" {
		pagination.Order = "desc"
	}
	if pagination.Order != "asc" && pagination.Order != "desc" {
		SendError(ctx, fasthttp.StatusBadRequest, "invalid order: must be asc or desc")
		return
	}

	reqCtx := safeProxyContext(ctx)
	skipStats := strings.EqualFold(strings.TrimSpace(string(ctx.QueryArgs().Peek("skip_stats"))), "true")

	var (
		result *logstore.ProxyLogSearchResult
		stats  *logstore.ProxyLogStats
	)
	if skipStats {
		// Mirror /api/logs: return the lightweight list + covering-index COUNT(*) without
		// scanning table rows for SUM/AVG stats when the caller fetches /api/proxy/logs/stats separately.
		result, err = store.SearchProxyLogs(reqCtx, filters, pagination)
		if err != nil {
			SendError(ctx, fasthttp.StatusInternalServerError, "failed to search proxy logs")
			return
		}
		stats = &logstore.ProxyLogStats{TotalRequests: result.Pagination.TotalCount}
	} else {
		// Run list fetch (without redundant COUNT(*)) and stats aggregation concurrently.
		pagination.SkipCount = true
		g, gCtx := errgroup.WithContext(reqCtx)
		g.Go(func() error {
			var searchErr error
			result, searchErr = store.SearchProxyLogs(gCtx, filters, pagination)
			if searchErr != nil {
				return fmt.Errorf("failed to search proxy logs: %w", searchErr)
			}
			return nil
		})
		g.Go(func() error {
			var statsErr error
			stats, statsErr = store.GetProxyLogStats(gCtx, filters)
			if statsErr != nil {
				return fmt.Errorf("failed to get proxy log stats: %w", statsErr)
			}
			return nil
		})
		if err := g.Wait(); err != nil {
			SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
			return
		}
		result.Pagination.TotalCount = stats.TotalRequests
	}
	if result.Logs == nil {
		result.Logs = []*logstore.ProxyLog{}
	}
	for _, entry := range result.Logs {
		redactHiddenProxyLog(entry)
	}
	result.Stats = stats
	SendJSON(ctx, result)
}

func (h *ProxyLogsHandler) getStats(ctx *fasthttp.RequestCtx) {
	store := h.store(ctx)
	if store == nil {
		return
	}
	filters, err := parseProxyLogFilters(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}
	stats, err := store.GetProxyLogStats(safeProxyContext(ctx), filters)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "failed to get proxy log stats")
		return
	}
	SendJSON(ctx, stats)
}

var allProxyFilterDimensions = []string{
	"target_domains",
	"http_methods",
	"entry_channels",
	"dispositions",
	"block_rules",
	"matched_rules",
	"providers",
	"models",
	"aliases",
	"selected_keys",
	"virtual_keys",
	"routing_rules",
	"routing_engines",
	"stop_reasons",
	"tool_call_names",
	"apps",
	"user_agents",
	"metadata_keys",
}

var allProxyFilterDimensionSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(allProxyFilterDimensions))
	for _, d := range allProxyFilterDimensions {
		m[d] = struct{}{}
	}
	return m
}()

// parseProxyFilterDimensions splits, allowlists, deduplicates, and canonically sorts
// a comma-separated "dimensions" query value. Empty or all-unknown input returns nil
// so GetProxyLogFilterData loads all dimensions.
func parseProxyFilterDimensions(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	seen := make(map[string]struct{})
	var dims []string
	for _, part := range strings.Split(raw, ",") {
		d := strings.TrimSpace(part)
		if d == "" {
			continue
		}
		if _, ok := allProxyFilterDimensionSet[d]; !ok {
			continue
		}
		if _, dup := seen[d]; dup {
			continue
		}
		seen[d] = struct{}{}
		dims = append(dims, d)
	}
	if len(dims) == 0 {
		return nil
	}
	sort.Strings(dims)
	return dims
}

func (h *ProxyLogsHandler) getFilterData(ctx *fasthttp.RequestCtx) {
	store := h.store(ctx)
	if store == nil {
		return
	}
	dims := parseProxyFilterDimensions(string(ctx.QueryArgs().Peek("dimensions")))
	query := strings.TrimSpace(string(ctx.QueryArgs().Peek("q")))
	data, err := store.GetProxyLogFilterData(safeProxyContext(ctx), dims, defaultFilterDataLimit, query)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "failed to get proxy log filter data")
		return
	}
	SendJSON(ctx, data)
}

func (h *ProxyLogsHandler) getLog(ctx *fasthttp.RequestCtx) {
	store := h.store(ctx)
	if store == nil {
		return
	}
	logID, _ := ctx.UserValue("log_id").(string)
	if strings.TrimSpace(logID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "log_id is required")
		return
	}
	entry, err := store.FindProxyLog(safeProxyContext(ctx), logID)
	if err != nil {
		if errors.Is(err, logstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "proxy log not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "failed to fetch proxy log")
		return
	}
	// Ensure headers are deserialized and content_hidden is enforced on read as well.
	_ = entry.DeserializeFields()
	redactHiddenProxyLog(entry)
	SendJSON(ctx, entry)
}

func (h *ProxyLogsHandler) deleteLogs(ctx *fasthttp.RequestCtx) {
	store := h.store(ctx)
	if store == nil {
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := sonic.Unmarshal(ctx.PostBody(), &req); err != nil || len(req.IDs) == 0 {
		SendError(ctx, fasthttp.StatusBadRequest, "ids are required")
		return
	}
	if err := store.DeleteProxyLogs(safeProxyContext(ctx), req.IDs); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "failed to delete proxy logs")
		return
	}
	lib.RecordAuditChange(ctx, "proxy_logs.deleted", "proxy_logs", "proxy_logs", "Proxy logs", auditDeletedIDs(req.IDs), nil)
	SendJSON(ctx, map[string]any{"message": "Proxy logs deleted successfully"})
}

func (h *ProxyLogsHandler) getCAInfo(ctx *fasthttp.RequestCtx) {
	var ca *proxy.ProxyCA
	if h.forwardProxy != nil {
		ca = h.forwardProxy.CA()
	}
	SendJSON(ctx, map[string]any{
		"enabled":      ca != nil && len(ca.CertPEM()) > 0,
		"ca_cert_path": ca.CertPath(),
	})
}

func (h *ProxyLogsHandler) getCACert(ctx *fasthttp.RequestCtx) {
	var ca *proxy.ProxyCA
	if h.forwardProxy != nil {
		ca = h.forwardProxy.CA()
	}
	if ca == nil || len(ca.CertPEM()) == 0 {
		SendError(ctx, fasthttp.StatusNotFound, "proxy MITM CA is not initialized")
		return
	}
	ctx.SetStatusCode(fasthttp.StatusOK)
	ctx.Response.Header.Set("Content-Type", "application/x-pem-file")
	ctx.Response.Header.Set("Content-Disposition", `attachment; filename="bifrost-proxy-ca.crt"`)
	ctx.SetBody(ca.CertPEM())
}
