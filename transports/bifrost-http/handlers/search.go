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
	"github.com/maximhq/bifrost/framework/modelcatalog"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/valyala/fasthttp"
)

// SearchLLMTargetStore is the subset of lib.Config needed to list web-search-capable LLM targets.
type SearchLLMTargetStore interface {
	GetAllProviders() ([]schemas.ModelProvider, error)
	GetProviderKeysRedacted(provider schemas.ModelProvider) ([]schemas.Key, error)
	GetModelCatalog() *modelcatalog.ModelCatalog
}

// SearchLLMTargetKey describes one redacted API key on an LLM Model Provider.
type SearchLLMTargetKey struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SearchLLMTargetProvider describes one configured Model Provider and its web-search-capable models.
type SearchLLMTargetProvider struct {
	Provider string               `json:"provider"`
	Models   []string             `json:"models"`
	Keys     []SearchLLMTargetKey `json:"keys"`
}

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
	r.POST("/api/search/routing-rules/validate-cel", lib.ChainMiddlewares(h.validateRoutingRuleCEL, middlewares...))
	r.GET("/api/search/routing-rules/{rule_id}", lib.ChainMiddlewares(h.getRoutingRule, middlewares...))
	r.PUT("/api/search/routing-rules/{rule_id}", lib.ChainMiddlewares(h.updateRoutingRule, middlewares...))
	r.DELETE("/api/search/routing-rules/{rule_id}", lib.ChainMiddlewares(h.deleteRoutingRule, middlewares...))

	r.GET("/api/search/llm-targets", lib.ChainMiddlewares(h.listLLMTargets, middlewares...))
}

type searchRequestEnvelope struct {
	schemas.BifrostSearchRequest
	// Brave / Exa input aliases normalized into canonical BifrostSearchRequest fields.
	Q              string   `json:"q,omitempty"`
	NumResults     int      `json:"numResults,omitempty"`
	Count          int      `json:"count,omitempty"`
	IncludeDomains []string `json:"includeDomains,omitempty"`
	ExcludeDomains []string `json:"excludeDomains,omitempty"`
	Category       string   `json:"category,omitempty"`
}

func (h *SearchHandler) handleSearch(ctx *fasthttp.RequestCtx) {
	var env searchRequestEnvelope
	if err := sonic.Unmarshal(ctx.PostBody(), &env); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "invalid JSON request body")
		return
	}
	req := env.BifrostSearchRequest
	if strings.TrimSpace(req.Query) == "" && strings.TrimSpace(env.Q) != "" {
		req.Query = strings.TrimSpace(env.Q)
	}
	if req.MaxResults <= 0 {
		if env.NumResults > 0 {
			req.MaxResults = env.NumResults
		} else if env.Count > 0 {
			req.MaxResults = env.Count
		}
	}
	if len(req.IncludeDomains) == 0 && len(env.IncludeDomains) > 0 {
		req.IncludeDomains = env.IncludeDomains
	}
	if len(req.ExcludeDomains) == 0 && len(env.ExcludeDomains) > 0 {
		req.ExcludeDomains = env.ExcludeDomains
	}
	if strings.TrimSpace(req.Topic) == "" && strings.TrimSpace(env.Category) != "" {
		req.Topic = strings.TrimSpace(env.Category)
	}
	req.Provider, req.Model = search.NormalizeProviderModel(req.Provider, req.Model)

	bifrostCtx, cancel := lib.ConvertToBifrostContext(ctx, h.handlerStore)
	defer cancel()
	if existing, _ := bifrostCtx.Value(schemas.BifrostContextKeyURLPath).(string); existing == "" {
		bifrostCtx.SetValue(schemas.BifrostContextKeyURLPath, string(ctx.Path()))
	}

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
	if cfg.Type == schemas.SearchProviderTypeLLM {
		SendError(ctx, fasthttp.StatusBadRequest, "type 'llm' is managed via /workspace/providers; only dedicated search providers (type 'service') can be created here and targeted directly in Search Routing Rules")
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

func (h *SearchHandler) validateRoutingRuleCEL(ctx *fasthttp.RequestCtx) {
	var payload struct {
		CelExpression string `json:"cel_expression"`
	}
	if err := sonic.Unmarshal(ctx.PostBody(), &payload); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := search.ValidateCEL(payload.CelExpression); err != nil {
		SendJSON(ctx, map[string]any{
			"valid": false,
			"error": err.Error(),
		})
		return
	}
	SendJSON(ctx, map[string]any{
		"valid": true,
	})
}

func (h *SearchHandler) listLLMTargets(ctx *fasthttp.RequestCtx) {
	store, ok := h.handlerStore.(SearchLLMTargetStore)
	if !ok || store == nil {
		SendJSON(ctx, map[string]any{
			"providers": []SearchLLMTargetProvider{},
		})
		return
	}
	providers, err := store.GetAllProviders()
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
		return
	}
	catalog := store.GetModelCatalog()
	out := make([]SearchLLMTargetProvider, 0, len(providers))
	for _, prov := range providers {
		baseProvider := schemas.ResolveBaseProvider(nil, prov)
		if customBase, _, isCustom := h.handlerStore.GetCustomProviderPassthrough(prov); isCustom && customBase != "" {
			baseProvider = customBase
		}

		var models []string
		if catalog != nil {
			models = catalog.GetModelsForProvider(prov)
		}
		var capableModels []string
		for _, m := range models {
			if modelSupportsWebSearch(catalog, prov, baseProvider, m) {
				capableModels = append(capableModels, m)
			}
		}
		if len(capableModels) == 0 {
			continue
		}

		keys, _ := store.GetProviderKeysRedacted(prov)
		targetKeys := make([]SearchLLMTargetKey, 0, len(keys))
		for _, k := range keys {
			if k.Enabled != nil && !*k.Enabled {
				continue
			}
			targetKeys = append(targetKeys, SearchLLMTargetKey{
				ID:   k.ID,
				Name: k.Name,
			})
		}

		out = append(out, SearchLLMTargetProvider{
			Provider: string(prov),
			Models:   capableModels,
			Keys:     targetKeys,
		})
	}
	SendJSON(ctx, map[string]any{
		"providers": out,
	})
}

func modelSupportsWebSearch(catalog *modelcatalog.ModelCatalog, provider, baseProvider schemas.ModelProvider, model string) bool {
	if catalog != nil {
		canonical := schemas.ResolveCanonicalModel(nil, model)
		caps := catalog.GetModelCapabilities(provider, model)
		if caps == nil && canonical != model {
			caps = catalog.GetModelCapabilities(provider, canonical)
		}
		if caps == nil && baseProvider != "" && baseProvider != provider {
			caps = catalog.GetModelCapabilities(baseProvider, canonical)
		}
		if caps != nil && (caps.SupportsWebSearch != nil || caps.SupportsWebSearchDynamic != nil) {
			if caps.SupportsWebSearch != nil && *caps.SupportsWebSearch {
				return true
			}
			if caps.SupportsWebSearchDynamic != nil && *caps.SupportsWebSearchDynamic {
				return true
			}
			return false
		}
	}
	// Fallback for known inherently search-capable providers/variants when datasheet omits explicit flags.
	if baseProvider == schemas.Perplexity || provider == schemas.Perplexity {
		return true
	}
	if (baseProvider == schemas.OpenRouter || baseProvider == schemas.OpenRouterFree) && strings.HasSuffix(strings.ToLower(model), ":online") {
		return true
	}
	return false
}
