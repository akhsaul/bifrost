package handlers

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/fasthttp/router"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/core/search"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/valyala/fasthttp"
)

// SearchHandler serves both the POST /v1/search inference endpoint and the /api/search/* management endpoints.
type SearchHandler struct {
	manager      *search.Manager
	handlerStore lib.HandlerStore
}

// NewSearchHandler creates a new SearchHandler.
func NewSearchHandler(manager *search.Manager, handlerStore lib.HandlerStore) *SearchHandler {
	if manager == nil {
		return nil
	}
	return &SearchHandler{
		manager:      manager,
		handlerStore: handlerStore,
	}
}

// Manager returns the underlying search.Manager.
func (h *SearchHandler) Manager() *search.Manager {
	if h == nil {
		return nil
	}
	return h.manager
}

// RegisterInferenceRoutes mounts the POST /v1/search endpoint on the inference middleware chain.
func (h *SearchHandler) RegisterInferenceRoutes(r *router.Router, middlewares ...schemas.BifrostHTTPMiddleware) {
	if h == nil || h.manager == nil {
		return
	}
	r.POST("/v1/search", lib.ChainMiddlewares(h.handleSearch, middlewares...))
}

// RegisterRoutes mounts the /api/search/* management routes on the dashboard middleware chain.
func (h *SearchHandler) RegisterRoutes(r *router.Router, middlewares ...schemas.BifrostHTTPMiddleware) {
	if h == nil || h.manager == nil {
		return
	}
	r.GET("/api/search/providers", lib.ChainMiddlewares(h.listProviders, middlewares...))
	r.POST("/api/search/providers", lib.ChainMiddlewares(h.createProvider, middlewares...))
	r.GET("/api/search/providers/{name}", lib.ChainMiddlewares(h.getProvider, middlewares...))
	r.PUT("/api/search/providers/{name}", lib.ChainMiddlewares(h.updateProvider, middlewares...))
	r.DELETE("/api/search/providers/{name}", lib.ChainMiddlewares(h.deleteProvider, middlewares...))
	r.POST("/api/search/providers/{name}/reset-usage", lib.ChainMiddlewares(h.resetProviderUsage, middlewares...))

	r.GET("/api/search/routing-rules", lib.ChainMiddlewares(h.listRoutingRules, middlewares...))
	r.POST("/api/search/routing-rules", lib.ChainMiddlewares(h.createRoutingRule, middlewares...))
	r.GET("/api/search/routing-rules/{rule_id}", lib.ChainMiddlewares(h.getRoutingRule, middlewares...))
	r.PUT("/api/search/routing-rules/{rule_id}", lib.ChainMiddlewares(h.updateRoutingRule, middlewares...))
	r.DELETE("/api/search/routing-rules/{rule_id}", lib.ChainMiddlewares(h.deleteRoutingRule, middlewares...))
}

func (h *SearchHandler) handleSearch(ctx *fasthttp.RequestCtx) {
	var req schemas.BifrostSearchRequest
	if err := sonic.Unmarshal(ctx.PostBody(), &req); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "invalid JSON request body")
		return
	}
	bifrostCtx, cancel := lib.ConvertToBifrostContext(ctx, h.handlerStore)
	defer cancel()

	resp, bifrostErr := h.manager.Search(bifrostCtx, &req)
	if bifrostErr != nil {
		sendRelayError(ctx, bifrostCtx, bifrostErr)
		return
	}
	SendJSON(ctx, resp)
}

func (h *SearchHandler) listProviders(ctx *fasthttp.RequestCtx) {
	list := h.manager.ListProviders()
	searchFilter := strings.ToLower(strings.TrimSpace(string(ctx.QueryArgs().Peek("search"))))
	out := make([]*schemas.SearchProviderConfig, 0, len(list))
	for _, p := range list {
		if searchFilter != "" &&
			!strings.Contains(strings.ToLower(p.Name), searchFilter) &&
			!strings.Contains(strings.ToLower(p.Description), searchFilter) &&
			!strings.Contains(strings.ToLower(string(p.LLMProvider)), searchFilter) &&
			!strings.Contains(strings.ToLower(string(p.ServiceType)), searchFilter) {
			continue
		}
		out = append(out, p.Redacted())
	}
	SendJSON(ctx, map[string]any{
		"providers":   out,
		"count":       len(out),
		"total_count": len(out),
	})
}

func (h *SearchHandler) getProvider(ctx *fasthttp.RequestCtx) {
	rawName, _ := ctx.UserValue("name").(string)
	name, err := url.PathUnescape(rawName)
	if err != nil || name == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "provider name is required")
		return
	}
	cfg, ok := h.manager.GetProvider(name)
	if !ok {
		SendError(ctx, fasthttp.StatusNotFound, "search provider not found")
		return
	}
	SendJSON(ctx, cfg.Redacted())
}

func (h *SearchHandler) createProvider(ctx *fasthttp.RequestCtx) {
	var cfg schemas.SearchProviderConfig
	if err := sonic.Unmarshal(ctx.PostBody(), &cfg); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "invalid JSON body")
		return
	}
	created, err := h.manager.UpsertProvider(ctx, &cfg, true)
	if err != nil {
		if errors.Is(err, search.ErrInvalidConfig) {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
		return
	}
	ctx.SetStatusCode(fasthttp.StatusCreated)
	SendJSON(ctx, created.Redacted())
}

func (h *SearchHandler) updateProvider(ctx *fasthttp.RequestCtx) {
	rawName, _ := ctx.UserValue("name").(string)
	name, err := url.PathUnescape(rawName)
	if err != nil || name == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "provider name is required")
		return
	}
	var cfg schemas.SearchProviderConfig
	if err := sonic.Unmarshal(ctx.PostBody(), &cfg); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "invalid JSON body")
		return
	}
	cfg.Name = name
	updated, err := h.manager.UpsertProvider(ctx, &cfg, false)
	if err != nil {
		if errors.Is(err, search.ErrProviderMissing) {
			SendError(ctx, fasthttp.StatusNotFound, "search provider not found")
			return
		}
		if errors.Is(err, search.ErrInvalidConfig) {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
		return
	}
	SendJSON(ctx, updated.Redacted())
}

func (h *SearchHandler) resetProviderUsage(ctx *fasthttp.RequestCtx) {
	rawName, _ := ctx.UserValue("name").(string)
	name, err := url.PathUnescape(rawName)
	if err != nil || name == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "provider name is required")
		return
	}
	updated, err := h.manager.ResetProviderUsage(ctx, name)
	if err != nil {
		if errors.Is(err, search.ErrProviderMissing) {
			SendError(ctx, fasthttp.StatusNotFound, "search provider not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
		return
	}
	SendJSON(ctx, updated.Redacted())
}

func (h *SearchHandler) deleteProvider(ctx *fasthttp.RequestCtx) {
	rawName, _ := ctx.UserValue("name").(string)
	name, err := url.PathUnescape(rawName)
	if err != nil || name == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "provider name is required")
		return
	}
	if err := h.manager.DeleteProvider(ctx, name); err != nil {
		if errors.Is(err, search.ErrProviderMissing) {
			SendError(ctx, fasthttp.StatusNotFound, "search provider not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
		return
	}
	SendJSON(ctx, map[string]any{"message": "search provider deleted"})
}

func (h *SearchHandler) listRoutingRules(ctx *fasthttp.RequestCtx) {
	all := h.manager.ListRoutingRules()
	searchFilter := strings.ToLower(strings.TrimSpace(string(ctx.QueryArgs().Peek("search"))))
	filtered := make([]schemas.SearchRoutingRule, 0, len(all))
	for _, r := range all {
		if searchFilter != "" &&
			!strings.Contains(strings.ToLower(r.Name), searchFilter) &&
			!strings.Contains(strings.ToLower(r.Description), searchFilter) &&
			!strings.Contains(strings.ToLower(r.CelExpression), searchFilter) {
			continue
		}
		filtered = append(filtered, r)
	}
	total := len(filtered)
	limit := 25
	if lStr := string(ctx.QueryArgs().Peek("limit")); lStr != "" {
		if l, err := strconv.Atoi(lStr); err == nil && l > 0 {
			limit = l
		}
	}
	offset := 0
	if oStr := string(ctx.QueryArgs().Peek("offset")); oStr != "" {
		if o, err := strconv.Atoi(oStr); err == nil && o >= 0 {
			offset = o
		}
	}
	var page []schemas.SearchRoutingRule
	if offset < total {
		end := offset + limit
		if end > total {
			end = total
		}
		page = filtered[offset:end]
	} else {
		page = []schemas.SearchRoutingRule{}
	}
	SendJSON(ctx, map[string]any{
		"rules":       page,
		"count":       len(page),
		"total_count": total,
		"limit":       limit,
		"offset":      offset,
	})
}

func (h *SearchHandler) getRoutingRule(ctx *fasthttp.RequestCtx) {
	id, _ := ctx.UserValue("rule_id").(string)
	rule, ok := h.manager.GetRoutingRule(id)
	if !ok {
		SendError(ctx, fasthttp.StatusNotFound, "search routing rule not found")
		return
	}
	SendJSON(ctx, map[string]any{"rule": rule})
}

func (h *SearchHandler) createRoutingRule(ctx *fasthttp.RequestCtx) {
	var rule schemas.SearchRoutingRule
	if err := sonic.Unmarshal(ctx.PostBody(), &rule); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "invalid JSON body")
		return
	}
	created, err := h.manager.UpsertRoutingRule(ctx, &rule, true)
	if err != nil {
		if errors.Is(err, search.ErrInvalidConfig) {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
		return
	}
	ctx.SetStatusCode(fasthttp.StatusCreated)
	SendJSON(ctx, map[string]any{"rule": created})
}

func (h *SearchHandler) updateRoutingRule(ctx *fasthttp.RequestCtx) {
	id, _ := ctx.UserValue("rule_id").(string)
	existing, ok := h.manager.GetRoutingRule(id)
	if !ok {
		SendError(ctx, fasthttp.StatusNotFound, "search routing rule not found")
		return
	}
	merged := *existing
	if err := sonic.Unmarshal(ctx.PostBody(), &merged); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "invalid JSON body")
		return
	}
	merged.ID = id
	updated, err := h.manager.UpsertRoutingRule(ctx, &merged, false)
	if err != nil {
		if errors.Is(err, search.ErrRuleMissing) {
			SendError(ctx, fasthttp.StatusNotFound, "search routing rule not found")
			return
		}
		if errors.Is(err, search.ErrInvalidConfig) {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
		return
	}
	SendJSON(ctx, map[string]any{"rule": updated})
}

func (h *SearchHandler) deleteRoutingRule(ctx *fasthttp.RequestCtx) {
	id, _ := ctx.UserValue("rule_id").(string)
	if err := h.manager.DeleteRoutingRule(ctx, id); err != nil {
		if errors.Is(err, search.ErrRuleMissing) {
			SendError(ctx, fasthttp.StatusNotFound, "search routing rule not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
		return
	}
	SendJSON(ctx, map[string]any{"message": "search routing rule deleted"})
}
