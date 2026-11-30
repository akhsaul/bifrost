// Package handlers provides HTTP request handlers for the Bifrost HTTP transport.
package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/fasthttp/router"
	"github.com/google/uuid"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/plugins/routing/rules"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/valyala/fasthttp"
)

// ProxyReloader notifies the live proxy engine after proxy rule writes.
type ProxyReloader interface {
	ReloadProxyRules(ctx context.Context) error
}

// ProxyBlockRuleReloader notifies the live block engine after proxy block rule writes.
type ProxyBlockRuleReloader interface {
	ReloadProxyBlockRules(ctx context.Context) error
}

// ProxyHandler handles HTTP requests for proxy rules and blocklist management.
type ProxyHandler struct {
	configStore       configstore.ConfigStore
	reloader          ProxyReloader
	blockRuleReloader ProxyBlockRuleReloader
	logger            schemas.Logger
}

// NewProxyHandler creates a new ProxyHandler.
func NewProxyHandler(configStore configstore.ConfigStore, reloader ProxyReloader, logger schemas.Logger) (*ProxyHandler, error) {
	if configStore == nil {
		return nil, fmt.Errorf("config store is required")
	}
	var blockReloader ProxyBlockRuleReloader
	if br, ok := reloader.(ProxyBlockRuleReloader); ok {
		blockReloader = br
	}
	return &ProxyHandler{
		configStore:       configStore,
		reloader:          reloader,
		blockRuleReloader: blockReloader,
		logger:            logger,
	}, nil
}

// SetBlockRuleReloader overrides the reload callback for proxy block rule updates.
func (h *ProxyHandler) SetBlockRuleReloader(reloader ProxyBlockRuleReloader) {
	h.blockRuleReloader = reloader
}

// RegisterRoutes registers the proxy rules and proxy blocklist CRUD endpoints.
func (h *ProxyHandler) RegisterRoutes(r *router.Router, middlewares ...schemas.BifrostHTTPMiddleware) {
	register := func(method, path string, handler fasthttp.RequestHandler) {
		r.Handle(method, path, lib.ChainMiddlewares(handler, middlewares...))
	}

	register(fasthttp.MethodGet, "/api/proxy/rules", h.getProxyRules)
	register(fasthttp.MethodPost, "/api/proxy/rules", h.createProxyRule)
	register(fasthttp.MethodGet, "/api/proxy/rules/{rule_id}", h.getProxyRule)
	register(fasthttp.MethodPut, "/api/proxy/rules/{rule_id}", h.updateProxyRule)
	register(fasthttp.MethodDelete, "/api/proxy/rules/{rule_id}", h.deleteProxyRule)

	register(fasthttp.MethodGet, "/api/proxy/block-rules", h.getProxyBlockRules)
	register(fasthttp.MethodPost, "/api/proxy/block-rules", h.createProxyBlockRule)
	register(fasthttp.MethodGet, "/api/proxy/block-rules/{rule_id}", h.getProxyBlockRule)
	register(fasthttp.MethodPut, "/api/proxy/block-rules/{rule_id}", h.updateProxyBlockRule)
	register(fasthttp.MethodDelete, "/api/proxy/block-rules/{rule_id}", h.deleteProxyBlockRule)
}

// ProxyTarget represents a single target entry in a proxy rule request payload.
type ProxyTarget struct {
	RoutingTarget
	ReasoningEffort *string `json:"reasoning_effort,omitempty"`
}

// CreateProxyRuleRequest defines the payload for creating a proxy rule.
type CreateProxyRuleRequest struct {
	Name          string                              `json:"name"`
	Description   *string                             `json:"description,omitempty"`
	Enabled       *bool                               `json:"enabled,omitempty"`
	Strategy      string                              `json:"strategy,omitempty"`
	Priority      *int                                `json:"priority,omitempty"`
	CelExpression string                              `json:"cel_expression"`
	Query         map[string]any                      `json:"query,omitempty"`
	Targets       []ProxyTarget                       `json:"targets,omitempty"`
	Fallbacks     []configstoreTables.RoutingFallback `json:"fallbacks,omitempty"`
	Scope         string                              `json:"scope,omitempty"`
	ScopeID       *string                             `json:"scope_id,omitempty"`
	ChainRule     *bool                               `json:"chain_rule,omitempty"`

	// Legacy scalar fields accepted for backwards compatibility.
	TargetProvider        string  `json:"target_provider,omitempty"`
	TargetModel           *string `json:"target_model,omitempty"`
	TargetReasoningEffort *string `json:"target_reasoning_effort,omitempty"`
	TargetKeyID           *string `json:"target_key_id,omitempty"`
}

// UpdateProxyRuleRequest defines the payload for updating a proxy rule.
type UpdateProxyRuleRequest struct {
	Name          *string                             `json:"name,omitempty"`
	Description   *string                             `json:"description,omitempty"`
	Enabled       *bool                               `json:"enabled,omitempty"`
	Strategy      *string                             `json:"strategy,omitempty"`
	Priority      *int                                `json:"priority,omitempty"`
	CelExpression *string                             `json:"cel_expression,omitempty"`
	Query         map[string]any                      `json:"query,omitempty"`
	Targets       []ProxyTarget                       `json:"targets,omitempty"`
	Fallbacks     []configstoreTables.RoutingFallback `json:"fallbacks,omitempty"`
	Scope         *string                             `json:"scope,omitempty"`
	ScopeID       *string                             `json:"scope_id,omitempty"`
	ChainRule     *bool                               `json:"chain_rule,omitempty"`

	// Legacy scalar fields accepted for backwards compatibility.
	TargetProvider        *string `json:"target_provider,omitempty"`
	TargetModel           *string `json:"target_model,omitempty"`
	TargetReasoningEffort *string `json:"target_reasoning_effort,omitempty"`
	TargetKeyID           *string `json:"target_key_id,omitempty"`
}

func rejectDisallowedTargetReasoningEffort(effort *string) error {
	if effort != nil {
		return fmt.Errorf("reasoning_effort is not allowed on proxy rule targets")
	}
	return nil
}

func buildAndValidateProxyTargets(targets []ProxyTarget, strategy string) ([]configstoreTables.TableProxyTarget, error) {
	if len(targets) == 0 {
		return nil, fmt.Errorf("at least one target is required")
	}

	rawTables := make([]configstoreTables.TableProxyTarget, 0, len(targets))
	for _, t := range targets {
		if err := rejectDisallowedTargetReasoningEffort(t.ReasoningEffort); err != nil {
			return nil, err
		}
		var models []configstoreTables.TableRoutingTargetModel
		if len(t.Models) > 0 {
			models = make([]configstoreTables.TableRoutingTargetModel, len(t.Models))
			for i, m := range t.Models {
				models[i] = configstoreTables.TableRoutingTargetModel{
					Model:    m.Model,
					Priority: m.Priority,
				}
			}
		}
		rawTables = append(rawTables, configstoreTables.TableProxyTarget{
			Provider:      t.Provider,
			Model:         t.Model,
			Models:        models,
			KeyID:         t.KeyID,
			Weight:        t.Weight,
			Priority:      t.Priority,
			TTFTTimeoutMs: t.TTFTTimeoutMs,
		})
	}

	normalized := configstoreTables.NormalizeProxyTargetModels(rawTables)
	if len(normalized) == 0 {
		return nil, fmt.Errorf("at least one target is required")
	}

	routingTargets := make([]RoutingTarget, 0, len(normalized))
	for i := range normalized {
		if err := validateRoutingTTFTTimeout(normalized[i].TTFTTimeoutMs); err != nil {
			return nil, err
		}
		routingTargets = append(routingTargets, RoutingTarget{
			Provider:      normalized[i].Provider,
			Model:         normalized[i].Model,
			KeyID:         normalized[i].KeyID,
			Weight:        normalized[i].Weight,
			Priority:      normalized[i].Priority,
			TTFTTimeoutMs: normalized[i].TTFTTimeoutMs,
		})
	}

	if err := validateRoutingTargets(routingTargets, strategy); err != nil {
		return nil, err
	}

	for i := range normalized {
		if strategy == "priority" && normalized[i].Weight <= 0 {
			normalized[i].Weight = 1.0
		}
		normalized[i].TTFTTimeoutMs = nilIfZero(normalized[i].TTFTTimeoutMs)
	}
	return normalized, nil
}

// getProxyRules lists all proxy rules.
func (h *ProxyHandler) getProxyRules(ctx *fasthttp.RequestCtx) {
	proxyRules, err := h.configStore.GetProxyRules(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get proxy rules")
		return
	}
	if proxyRules == nil {
		proxyRules = []configstoreTables.TableProxyRule{}
	}
	SendJSON(ctx, map[string]any{
		"rules": proxyRules,
		"count": len(proxyRules),
	})
}

// getProxyRule retrieves a single proxy rule by ID.
func (h *ProxyHandler) getProxyRule(ctx *fasthttp.RequestCtx) {
	ruleID, ok := ctx.UserValue("rule_id").(string)
	if !ok || strings.TrimSpace(ruleID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "rule_id is required")
		return
	}

	rule, err := h.configStore.GetProxyRule(ctx, ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "Proxy rule not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get proxy rule")
		return
	}

	SendJSON(ctx, rule)
}

// sendProxyRuleConflict writes a 409 when err reports an existing proxy rule and returns true.
// A taken priority gets a hint to pick another one, which a duplicate name does not.
func sendProxyRuleConflict(ctx *fasthttp.RequestCtx, err error) bool {
	switch {
	case errors.Is(err, configstore.ErrProxyRulePriorityTaken):
		SendError(ctx, fasthttp.StatusConflict, fmt.Sprintf("%v; use a different priority", err))
	case errors.Is(err, configstore.ErrAlreadyExists):
		SendError(ctx, fasthttp.StatusConflict, err.Error())
	default:
		return false
	}
	return true
}

// createProxyRule creates a new proxy rule.
func (h *ProxyHandler) createProxyRule(ctx *fasthttp.RequestCtx) {
	var req CreateProxyRuleRequest
	if err := sonic.Unmarshal(ctx.PostBody(), &req); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "Invalid JSON")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "name field is required")
		return
	}

	celExpr := strings.TrimSpace(req.CelExpression)
	if celExpr == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "cel_expression field is required")
		return
	}
	if err := rules.ValidateProxyCELExpression(celExpr); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("invalid CEL expression: %s", err.Error()))
		return
	}

	if req.TargetReasoningEffort != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "target_reasoning_effort is not allowed on proxy rule targets")
		return
	}
	hasLegacyScalar := strings.TrimSpace(req.TargetProvider) != "" || req.TargetModel != nil || req.TargetKeyID != nil
	if len(req.Targets) > 0 && hasLegacyScalar {
		SendError(ctx, fasthttp.StatusBadRequest, "cannot mix targets with legacy target_provider fields")
		return
	}

	strategy := strings.TrimSpace(req.Strategy)
	if err := validateRoutingStrategy(strategy); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}
	if strategy == "" {
		strategy = "weighted"
	}

	if err := validateRoutingFallbacks(req.Fallbacks); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = "global"
	}
	if err := validateRoutingScope(scope); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}
	if scope == "global" {
		req.ScopeID = nil
	} else if req.ScopeID == nil || strings.TrimSpace(*req.ScopeID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "scope_id field is required when scope is not global")
		return
	} else if err := validateScopeEntityExists(ctx, h.configStore, scope, *req.ScopeID); err != nil {
		sendRoutingScopeIDValidationError(ctx, err)
		return
	}

	inputTargets := req.Targets
	if len(inputTargets) == 0 {
		tp := strings.TrimSpace(req.TargetProvider)
		if tp == "" {
			SendError(ctx, fasthttp.StatusBadRequest, "targets or target_provider field is required")
			return
		}
		inputTargets = []ProxyTarget{
			{
				RoutingTarget: RoutingTarget{
					Provider: &tp,
					Model:    req.TargetModel,
					KeyID:    req.TargetKeyID,
					Weight:   1.0,
				},
			},
		}
	}

	tableTargets, err := buildAndValidateProxyTargets(inputTargets, strategy)
	if err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	enabled := req.Enabled
	if enabled == nil {
		enabled = bifrost.Ptr(true)
	}
	priority := 0
	if req.Priority != nil {
		priority = *req.Priority
	}
	desc := ""
	if req.Description != nil {
		desc = *req.Description
	}
	chainRule := false
	if req.ChainRule != nil {
		chainRule = *req.ChainRule
	}

	rule := &configstoreTables.TableProxyRule{
		ID:              uuid.NewString(),
		Name:            name,
		Description:     desc,
		Enabled:         enabled,
		Strategy:        strategy,
		Priority:        priority,
		CelExpression:   celExpr,
		Targets:         tableTargets,
		ParsedFallbacks: req.Fallbacks,
		ParsedQuery:     req.Query,
		Scope:           scope,
		ScopeID:         req.ScopeID,
		ChainRule:       chainRule,
	}

	if len(req.Targets) == 0 {
		// Legacy callers may still inspect legacy scalar fields on the returned object.
		tp := strings.TrimSpace(req.TargetProvider)
		rule.TargetProvider = &tp
		rule.TargetModel = req.TargetModel
		rule.TargetKeyID = req.TargetKeyID
	}

	if err := h.configStore.CreateProxyRule(ctx, rule); err != nil {
		if sendProxyRuleConflict(ctx, err) {
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to create proxy rule: %v", err))
		return
	}

	if h.reloader != nil {
		if err := h.reloader.ReloadProxyRules(ctx); err != nil {
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to reload proxy rules: %v", err))
			return
		}
	}

	lib.RecordAuditChange(ctx, "proxy_rule.created", "proxy_rule", rule.ID, rule.Name, nil, rule)
	SendJSONWithStatus(ctx, rule, fasthttp.StatusCreated)
}

// updateProxyRule updates an existing proxy rule.
func (h *ProxyHandler) updateProxyRule(ctx *fasthttp.RequestCtx) {
	ruleID, ok := ctx.UserValue("rule_id").(string)
	if !ok || strings.TrimSpace(ruleID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "rule_id is required")
		return
	}

	existing, err := h.configStore.GetProxyRule(ctx, ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "Proxy rule not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get proxy rule")
		return
	}

	var req UpdateProxyRuleRequest
	if err := sonic.Unmarshal(ctx.PostBody(), &req); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "Invalid JSON")
		return
	}

	if req.TargetReasoningEffort != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "target_reasoning_effort is not allowed on proxy rule targets")
		return
	}
	hasLegacyScalar := req.TargetProvider != nil || req.TargetModel != nil || req.TargetKeyID != nil
	if req.Targets != nil && hasLegacyScalar {
		SendError(ctx, fasthttp.StatusBadRequest, "cannot mix targets with legacy target_provider fields")
		return
	}

	before := *existing

	if req.CelExpression != nil {
		celExpr := strings.TrimSpace(*req.CelExpression)
		if celExpr == "" {
			SendError(ctx, fasthttp.StatusBadRequest, "cel_expression cannot be empty")
			return
		}
		if err := rules.ValidateProxyCELExpression(celExpr); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("invalid CEL expression: %s", err.Error()))
			return
		}
		existing.CelExpression = celExpr
	}

	if req.Query != nil {
		existing.ParsedQuery = req.Query
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		existing.Name = strings.TrimSpace(*req.Name)
	}
	if req.Description != nil {
		existing.Description = *req.Description
	}
	if req.Enabled != nil {
		existing.Enabled = req.Enabled
	}
	if req.Priority != nil {
		existing.Priority = *req.Priority
	}
	if req.ChainRule != nil {
		existing.ChainRule = *req.ChainRule
	}

	strategy := existing.Strategy
	if strategy == "" {
		strategy = "weighted"
	}
	if req.Strategy != nil {
		s := strings.TrimSpace(*req.Strategy)
		if err := validateRoutingStrategy(s); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
		if s == "" {
			s = "weighted"
		}
		strategy = s
	}
	existing.Strategy = strategy

	if req.Fallbacks != nil {
		if err := validateRoutingFallbacks(req.Fallbacks); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
		existing.ParsedFallbacks = req.Fallbacks
	}

	if req.Scope != nil && strings.TrimSpace(*req.Scope) != "" {
		sc := strings.TrimSpace(*req.Scope)
		if err := validateRoutingScope(sc); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
		existing.Scope = sc
	}
	if req.ScopeID != nil {
		existing.ScopeID = req.ScopeID
	}
	if existing.Scope == "" {
		existing.Scope = "global"
	}
	if existing.Scope == "global" {
		existing.ScopeID = nil
	} else if existing.ScopeID == nil || strings.TrimSpace(*existing.ScopeID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "scope_id field is required when scope is not global")
		return
	} else if req.Scope != nil || req.ScopeID != nil {
		if err := validateScopeEntityExists(ctx, h.configStore, existing.Scope, *existing.ScopeID); err != nil {
			sendRoutingScopeIDValidationError(ctx, err)
			return
		}
	}

	if req.Targets != nil {
		tableTargets, err := buildAndValidateProxyTargets(req.Targets, strategy)
		if err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
		existing.Targets = tableTargets
		// Clear legacy scalar columns once targets[] is explicitly supplied.
		existing.TargetProvider = nil
		existing.TargetModel = nil
		existing.TargetKeyID = nil
	} else if hasLegacyScalar {
		if req.TargetProvider != nil && strings.TrimSpace(*req.TargetProvider) != "" {
			tp := strings.TrimSpace(*req.TargetProvider)
			existing.TargetProvider = &tp
		}
		if req.TargetModel != nil {
			existing.TargetModel = req.TargetModel
		}
		if req.TargetKeyID != nil {
			existing.TargetKeyID = req.TargetKeyID
		}
		// Keep legacy Targets[0] in sync with updated legacy scalar fields.
		existing.Targets = []configstoreTables.TableProxyTarget{
			{
				Provider: existing.TargetProvider,
				Model:    existing.TargetModel,
				KeyID:    existing.TargetKeyID,
				Weight:   1.0,
			},
		}
	} else if req.Strategy != nil && len(existing.Targets) > 0 {
		// Re-validate existing targets against the updated strategy.
		rt := make([]RoutingTarget, 0, len(existing.Targets))
		for _, t := range existing.Targets {
			rt = append(rt, RoutingTarget{
				Provider:      t.Provider,
				Model:         t.Model,
				KeyID:         t.KeyID,
				Weight:        t.Weight,
				Priority:      t.Priority,
				TTFTTimeoutMs: t.TTFTTimeoutMs,
			})
		}
		if err := validateRoutingTargets(rt, strategy); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
	}

	if err := h.configStore.UpdateProxyRule(ctx, existing); err != nil {
		if sendProxyRuleConflict(ctx, err) {
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to update proxy rule: %v", err))
		return
	}

	if h.reloader != nil {
		if err := h.reloader.ReloadProxyRules(ctx); err != nil {
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to reload proxy rules: %v", err))
			return
		}
	}

	lib.RecordAuditChange(ctx, "proxy_rule.updated", "proxy_rule", existing.ID, existing.Name, before, existing)
	SendJSON(ctx, existing)
}

// deleteProxyRule deletes a proxy rule.
func (h *ProxyHandler) deleteProxyRule(ctx *fasthttp.RequestCtx) {
	ruleID, ok := ctx.UserValue("rule_id").(string)
	if !ok || strings.TrimSpace(ruleID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "rule_id is required")
		return
	}

	existing, err := h.configStore.GetProxyRule(ctx, ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "Proxy rule not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get proxy rule")
		return
	}

	if err := h.configStore.DeleteProxyRule(ctx, ruleID); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to delete proxy rule: %v", err))
		return
	}

	if h.reloader != nil {
		if err := h.reloader.ReloadProxyRules(ctx); err != nil {
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to reload proxy rules: %v", err))
			return
		}
	}

	lib.RecordAuditChange(ctx, "proxy_rule.deleted", "proxy_rule", ruleID, existing.Name, existing, nil)
	SendJSON(ctx, map[string]any{
		"message": "Proxy rule deleted successfully",
	})
}

// ProxyBlockRuleRequest represents the create/update payload for a proxy block rule.
type ProxyBlockRuleRequest struct {
	Name         string  `json:"name"`
	Description  string  `json:"description,omitempty"`
	Enabled      *bool   `json:"enabled,omitempty"`
	Priority     *int    `json:"priority,omitempty"`
	TargetDomain string  `json:"target_domain,omitempty"`
	EndpointPath string  `json:"endpoint_path,omitempty"`
	HTTPMethod   string  `json:"http_method,omitempty"`
	Action       string  `json:"action,omitempty"`
	ResponseBody *string `json:"response_body,omitempty"`
}

func (h *ProxyHandler) reloadProxyBlockRules(ctx context.Context) error {
	if h.blockRuleReloader != nil {
		return h.blockRuleReloader.ReloadProxyBlockRules(ctx)
	}
	if br, ok := h.reloader.(ProxyBlockRuleReloader); ok && br != nil {
		return br.ReloadProxyBlockRules(ctx)
	}
	return nil
}

// getProxyBlockRules lists all configured proxy block rules.
func (h *ProxyHandler) getProxyBlockRules(ctx *fasthttp.RequestCtx) {
	rulesList, err := h.configStore.GetProxyBlockRules(safeProxyContext(ctx))
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get proxy block rules")
		return
	}
	if rulesList == nil {
		rulesList = []configstoreTables.TableProxyBlockRule{}
	}
	SendJSON(ctx, map[string]any{
		"rules":       rulesList,
		"total_count": len(rulesList),
	})
}

// getProxyBlockRule retrieves a single proxy block rule by ID.
func (h *ProxyHandler) getProxyBlockRule(ctx *fasthttp.RequestCtx) {
	ruleID, ok := ctx.UserValue("rule_id").(string)
	if !ok || strings.TrimSpace(ruleID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "rule_id is required")
		return
	}

	rule, err := h.configStore.GetProxyBlockRule(safeProxyContext(ctx), ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "Proxy block rule not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get proxy block rule")
		return
	}
	SendJSON(ctx, rule)
}

// createProxyBlockRule creates a new proxy block rule and hot-reloads the live BlockEngine.
func (h *ProxyHandler) createProxyBlockRule(ctx *fasthttp.RequestCtx) {
	var req ProxyBlockRuleRequest
	if err := sonic.Unmarshal(ctx.PostBody(), &req); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("Invalid JSON body: %v", err))
		return
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	priority := 0
	if req.Priority != nil {
		priority = *req.Priority
	}

	rule := &configstoreTables.TableProxyBlockRule{
		ID:           uuid.NewString(),
		Name:         req.Name,
		Description:  req.Description,
		Enabled:      &enabled,
		Priority:     priority,
		TargetDomain: req.TargetDomain,
		EndpointPath: req.EndpointPath,
		HTTPMethod:   req.HTTPMethod,
		Action:       req.Action,
		ResponseBody: req.ResponseBody,
	}
	if err := configstoreTables.NormalizeAndValidateProxyBlockRule(rule); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	reqCtx := safeProxyContext(ctx)
	if err := h.configStore.CreateProxyBlockRule(reqCtx, rule); err != nil {
		if errors.Is(err, configstore.ErrAlreadyExists) {
			SendError(ctx, fasthttp.StatusConflict, err.Error())
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to create proxy block rule: %v", err))
		return
	}

	if err := h.reloadProxyBlockRules(reqCtx); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to reload proxy block rules: %v", err))
		return
	}

	lib.RecordAuditChange(ctx, "proxy_block_rule.created", "proxy_block_rule", rule.ID, rule.Name, nil, rule)
	ctx.SetStatusCode(fasthttp.StatusCreated)
	SendJSON(ctx, rule)
}

// updateProxyBlockRule updates an existing proxy block rule and hot-reloads the live BlockEngine.
func (h *ProxyHandler) updateProxyBlockRule(ctx *fasthttp.RequestCtx) {
	ruleID, ok := ctx.UserValue("rule_id").(string)
	if !ok || strings.TrimSpace(ruleID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "rule_id is required")
		return
	}

	var req ProxyBlockRuleRequest
	if err := sonic.Unmarshal(ctx.PostBody(), &req); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("Invalid JSON body: %v", err))
		return
	}

	reqCtx := safeProxyContext(ctx)
	existing, err := h.configStore.GetProxyBlockRule(reqCtx, ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "Proxy block rule not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get proxy block rule")
		return
	}

	prev := *existing
	updated := *existing
	if req.Name != "" {
		updated.Name = req.Name
	}
	if req.Description != "" || len(req.Description) == 0 {
		// Allow explicit clearing if sent; check raw fields via partial semantics?
		updated.Description = req.Description
	}
	if req.Enabled != nil {
		enabled := *req.Enabled
		updated.Enabled = &enabled
	}
	if req.Priority != nil {
		updated.Priority = *req.Priority
	}
	updated.TargetDomain = req.TargetDomain
	updated.EndpointPath = req.EndpointPath
	updated.HTTPMethod = req.HTTPMethod
	if req.Action != "" {
		updated.Action = req.Action
	}
	updated.ResponseBody = req.ResponseBody

	if err := configstoreTables.NormalizeAndValidateProxyBlockRule(&updated); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	if err := h.configStore.UpdateProxyBlockRule(reqCtx, &updated); err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "Proxy block rule not found")
			return
		}
		if errors.Is(err, configstore.ErrAlreadyExists) {
			SendError(ctx, fasthttp.StatusConflict, err.Error())
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to update proxy block rule: %v", err))
		return
	}

	if err := h.reloadProxyBlockRules(reqCtx); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to reload proxy block rules: %v", err))
		return
	}

	lib.RecordAuditChange(ctx, "proxy_block_rule.updated", "proxy_block_rule", ruleID, updated.Name, &prev, &updated)
	SendJSON(ctx, &updated)
}

// deleteProxyBlockRule deletes a proxy block rule and hot-reloads the live BlockEngine.
func (h *ProxyHandler) deleteProxyBlockRule(ctx *fasthttp.RequestCtx) {
	ruleID, ok := ctx.UserValue("rule_id").(string)
	if !ok || strings.TrimSpace(ruleID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "rule_id is required")
		return
	}

	reqCtx := safeProxyContext(ctx)
	existing, err := h.configStore.GetProxyBlockRule(reqCtx, ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "Proxy block rule not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get proxy block rule")
		return
	}

	if err := h.configStore.DeleteProxyBlockRule(reqCtx, ruleID); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to delete proxy block rule: %v", err))
		return
	}

	if err := h.reloadProxyBlockRules(reqCtx); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to reload proxy block rules: %v", err))
		return
	}

	lib.RecordAuditChange(ctx, "proxy_block_rule.deleted", "proxy_block_rule", ruleID, existing.Name, existing, nil)
	SendJSON(ctx, map[string]any{
		"message": "Proxy block rule deleted successfully",
	})
}
