package handlers

import (
	"strings"

	"github.com/valyala/fasthttp"
)

// dashboardSource selects which traffic source a dashboard analytics or filter-data request reads.
type dashboardSource string

const (
	dashboardSourceGeneral dashboardSource = "general"
	dashboardSourceProxy   dashboardSource = "proxy"
	dashboardSourceAll     dashboardSource = "all"
)

// parseDashboardSource reads the optional "source" query parameter.
// Empty defaults to "general" for backward API compatibility.
// On an invalid value it sends 400 Bad Request and returns false.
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
