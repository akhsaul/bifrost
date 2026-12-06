package handlers

import (
	"fmt"
	"strings"

	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/valyala/fasthttp"
)

// dashboardSource selects which log table(s) a dashboard stats or histogram request reads.
type dashboardSource string

const (
	// dashboardSourceGeneral reads the logs table only. It is the default so existing callers keep their response.
	dashboardSourceGeneral dashboardSource = "general"
	// dashboardSourceProxy reads proxy_logs only and returns the same shape as general.
	dashboardSourceProxy dashboardSource = "proxy"
	// dashboardSourceAll reads both tables and returns each result under its own key (see sourceSplit).
	dashboardSourceAll dashboardSource = "all"
)

// sourceSplit is the source=all payload. The tables are queried separately and never merged,
// so a request is counted once, in the series of the table that stores it.
type sourceSplit[T any] struct {
	General *T `json:"general"`
	Proxy   *T `json:"proxy"`
}

// parseDashboardSource reads the optional "source" query parameter. On an invalid value it sends a 400 and returns false.
func parseDashboardSource(ctx *fasthttp.RequestCtx) (dashboardSource, bool) {
	raw := strings.TrimSpace(string(ctx.QueryArgs().Peek("source")))
	switch source := dashboardSource(raw); source {
	case "":
		return dashboardSourceGeneral, true
	case dashboardSourceGeneral, dashboardSourceProxy, dashboardSourceAll:
		return source, true
	default:
		SendError(ctx, fasthttp.StatusBadRequest, "invalid source: must be one of all, general, proxy")
		return "", false
	}
}

// serveBySource runs the general and/or proxy query for source and writes the JSON response.
// label names the metric in error messages (for example "Token histogram").
func serveBySource[T any](
	h *LoggingHandler,
	ctx *fasthttp.RequestCtx,
	source dashboardSource,
	label string,
	general func() (*T, error),
	proxy func(store logstore.LogStore, filters logstore.ProxyLogFilters) (*T, error),
) {
	var generalResult, proxyResult *T
	if source != dashboardSourceProxy {
		result, err := general()
		if err != nil {
			logger.Error("failed to get %s: %v", strings.ToLower(label), err)
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("%s calculation failed: %v", label, err))
			return
		}
		generalResult = result
	}
	if source != dashboardSourceGeneral {
		store, filters, ok := h.proxyQuery(ctx)
		if !ok {
			return
		}
		result, err := proxy(store, filters)
		if err != nil {
			logger.Error("failed to get proxy %s: %v", strings.ToLower(label), err)
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Proxy %s calculation failed: %v", strings.ToLower(label), err))
			return
		}
		proxyResult = result
	}
	switch source {
	case dashboardSourceAll:
		SendJSON(ctx, sourceSplit[T]{General: generalResult, Proxy: proxyResult})
	case dashboardSourceProxy:
		SendJSON(ctx, proxyResult)
	default:
		SendJSON(ctx, generalResult)
	}
}

// proxyQuery returns the log store and the proxy filters parsed from the request's query string.
// On failure it has already written the error response.
func (h *LoggingHandler) proxyQuery(ctx *fasthttp.RequestCtx) (logstore.LogStore, logstore.ProxyLogFilters, bool) {
	if h.config == nil || h.config.LogsStore == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "logs store is not available")
		return nil, logstore.ProxyLogFilters{}, false
	}
	filters, err := parseProxyLogFilters(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return nil, logstore.ProxyLogFilters{}, false
	}
	return h.config.LogsStore, filters, true
}

// proxyStatsToSearchStats maps proxy_logs stats onto the dashboard's stats shape.
// Proxy rows have no fallback-chain accounting, so the user-facing figures equal the per-attempt ones.
func proxyStatsToSearchStats(stats *logstore.ProxyLogStats) *logstore.SearchStats {
	if stats == nil {
		return &logstore.SearchStats{}
	}
	successRate := 0.0
	if stats.TotalRequests > 0 {
		successRate = float64(stats.SuccessCount) / float64(stats.TotalRequests) * 100
	}
	return &logstore.SearchStats{
		TotalRequests:           stats.TotalRequests,
		SuccessRate:             successRate,
		UserFacingSuccessRate:   successRate,
		UserFacingTotalRequests: stats.TotalRequests,
		AverageLatency:          stats.AverageLatency,
		TotalTokens:             stats.TotalTokens,
		PromptTokens:            stats.PromptTokens,
		CompletionTokens:        stats.CompletionTokens,
		TotalCost:               stats.TotalCost,
	}
}
