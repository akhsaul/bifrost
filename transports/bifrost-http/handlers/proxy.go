// Package handlers provides HTTP request handlers for the Bifrost HTTP transport.
package handlers

import (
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
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/proxy"
	"github.com/valyala/fasthttp"
)

// ProxyHandler handles HTTP requests for proxy rules management.
type ProxyHandler struct {
	configStore configstore.ConfigStore
	logger      schemas.Logger
}

// NewProxyHandler creates a new ProxyHandler.
func NewProxyHandler(configStore configstore.ConfigStore, logger schemas.Logger) (*ProxyHandler, error) {
	if configStore == nil {
		return nil, fmt.Errorf("config store is required")
	}
	return &ProxyHandler{
		configStore: configStore,
		logger:      logger,
	}, nil
}

// RegisterRoutes registers the proxy rules CRUD endpoints.
func (h *ProxyHandler) RegisterRoutes(r *router.Router, middlewares ...schemas.BifrostHTTPMiddleware) {
	register := func(method, path string, handler fasthttp.RequestHandler) {
		r.Handle(method, path, lib.ChainMiddlewares(handler, middlewares...))
	}

	register(fasthttp.MethodGet, "/api/proxy/rules", h.getProxyRules)
	register(fasthttp.MethodPost, "/api/proxy/rules", h.createProxyRule)
	register(fasthttp.MethodGet, "/api/proxy/rules/{rule_id}", h.getProxyRule)
	register(fasthttp.MethodPut, "/api/proxy/rules/{rule_id}", h.updateProxyRule)
	register(fasthttp.MethodDelete, "/api/proxy/rules/{rule_id}", h.deleteProxyRule)
}

// CreateProxyRuleRequest defines the payload for creating a proxy rule.
type CreateProxyRuleRequest struct {
	Name                  string         `json:"name"`
	Description           *string        `json:"description,omitempty"`
	Enabled               *bool          `json:"enabled,omitempty"`
	Priority              *int           `json:"priority,omitempty"`
	CelExpression         string         `json:"cel_expression"`
	Query                 map[string]any `json:"query,omitempty"`
	TargetProvider        string         `json:"target_provider"`
	TargetModel           *string        `json:"target_model,omitempty"`
	TargetReasoningEffort *string        `json:"target_reasoning_effort,omitempty"`
	TargetKeyID           *string        `json:"target_key_id,omitempty"`
}

// UpdateProxyRuleRequest defines the payload for updating a proxy rule.
type UpdateProxyRuleRequest struct {
	Name                  *string        `json:"name,omitempty"`
	Description           *string        `json:"description,omitempty"`
	Enabled               *bool          `json:"enabled,omitempty"`
	Priority              *int           `json:"priority,omitempty"`
	CelExpression         *string        `json:"cel_expression,omitempty"`
	Query                 map[string]any `json:"query,omitempty"`
	TargetProvider        *string        `json:"target_provider,omitempty"`
	TargetModel           *string        `json:"target_model,omitempty"`
	TargetReasoningEffort *string        `json:"target_reasoning_effort,omitempty"`
	TargetKeyID           *string        `json:"target_key_id,omitempty"`
}

// getProxyRules lists all proxy rules.
func (h *ProxyHandler) getProxyRules(ctx *fasthttp.RequestCtx) {
	rules, err := h.configStore.GetProxyRules(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get proxy rules")
		return
	}
	if rules == nil {
		rules = []configstoreTables.TableProxyRule{}
	}
	SendJSON(ctx, map[string]any{
		"rules": rules,
		"count": len(rules),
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

	targetProvider := strings.TrimSpace(req.TargetProvider)
	if targetProvider == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "target_provider field is required")
		return
	}

	celExpr := strings.TrimSpace(req.CelExpression)
	if celExpr == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "cel_expression field is required")
		return
	}

	if err := proxy.ValidateCELExpression(celExpr); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("invalid CEL expression: %s", err.Error()))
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

	rule := &configstoreTables.TableProxyRule{
		ID:                    uuid.NewString(),
		Name:                  name,
		Description:           desc,
		Enabled:               enabled,
		Priority:              priority,
		CelExpression:         celExpr,
		ParsedQuery:           req.Query,
		TargetProvider:        targetProvider,
		TargetModel:           req.TargetModel,
		TargetReasoningEffort: req.TargetReasoningEffort,
		TargetKeyID:           req.TargetKeyID,
	}

	if err := h.configStore.CreateProxyRule(ctx, rule); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to create proxy rule: %v", err))
		return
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

	before := *existing

	if req.CelExpression != nil {
		celExpr := strings.TrimSpace(*req.CelExpression)
		if celExpr == "" {
			SendError(ctx, fasthttp.StatusBadRequest, "cel_expression cannot be empty")
			return
		}
		if err := proxy.ValidateCELExpression(celExpr); err != nil {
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
	if req.TargetProvider != nil && strings.TrimSpace(*req.TargetProvider) != "" {
		existing.TargetProvider = strings.TrimSpace(*req.TargetProvider)
	}
	if req.TargetModel != nil {
		existing.TargetModel = req.TargetModel
	}
	if req.TargetReasoningEffort != nil {
		existing.TargetReasoningEffort = req.TargetReasoningEffort
	}
	if req.TargetKeyID != nil {
		existing.TargetKeyID = req.TargetKeyID
	}

	if err := h.configStore.UpdateProxyRule(ctx, existing); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to update proxy rule: %v", err))
		return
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

	lib.RecordAuditChange(ctx, "proxy_rule.deleted", "proxy_rule", ruleID, existing.Name, existing, nil)
	SendJSON(ctx, map[string]any{
		"message": "Proxy rule deleted successfully",
	})
}
