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
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/counttoken"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/valyala/fasthttp"
)

// CountTokenRulesHandler handles HTTP CRUD requests for dedicated POST /v1/count_tokens routing rules.
type CountTokenRulesHandler struct {
	configStore configstore.ConfigStore
	engine      *counttoken.Engine
	logger      schemas.Logger
}

// NewCountTokenRulesHandler creates a new CountTokenRulesHandler.
func NewCountTokenRulesHandler(configStore configstore.ConfigStore, engine *counttoken.Engine, logger schemas.Logger) (*CountTokenRulesHandler, error) {
	if configStore == nil {
		return nil, fmt.Errorf("config store is required")
	}
	return &CountTokenRulesHandler{
		configStore: configStore,
		engine:      engine,
		logger:      logger,
	}, nil
}

// RegisterRoutes registers the count token routing rule CRUD endpoints.
func (h *CountTokenRulesHandler) RegisterRoutes(r *router.Router, middlewares ...schemas.BifrostHTTPMiddleware) {
	register := func(method, path string, handler fasthttp.RequestHandler) {
		r.Handle(method, path, lib.ChainMiddlewares(handler, middlewares...))
	}

	register(fasthttp.MethodGet, "/api/count-token/rules", h.getCountTokenRules)
	register(fasthttp.MethodPost, "/api/count-token/rules", h.createCountTokenRule)
	register(fasthttp.MethodGet, "/api/count-token/rules/{rule_id}", h.getCountTokenRule)
	register(fasthttp.MethodPut, "/api/count-token/rules/{rule_id}", h.updateCountTokenRule)
	register(fasthttp.MethodDelete, "/api/count-token/rules/{rule_id}", h.deleteCountTokenRule)
}

// CreateCountTokenRuleRequest defines the payload for creating a count token rule.
type CreateCountTokenRuleRequest struct {
	Name           string         `json:"name"`
	Description    *string        `json:"description,omitempty"`
	Enabled        *bool          `json:"enabled,omitempty"`
	Priority       *int           `json:"priority,omitempty"`
	CelExpression  string         `json:"cel_expression"`
	Query          map[string]any `json:"query,omitempty"`
	TargetProvider string         `json:"target_provider"`
	TargetModel    *string        `json:"target_model,omitempty"`
	TargetKeyID    *string        `json:"target_key_id,omitempty"`
}

// UpdateCountTokenRuleRequest defines the payload for updating a count token rule.
type UpdateCountTokenRuleRequest struct {
	Name           *string        `json:"name,omitempty"`
	Description    *string        `json:"description,omitempty"`
	Enabled        *bool          `json:"enabled,omitempty"`
	Priority       *int           `json:"priority,omitempty"`
	CelExpression  *string        `json:"cel_expression,omitempty"`
	Query          map[string]any `json:"query,omitempty"`
	ClearQuery     bool           `json:"clear_query,omitempty"`
	TargetProvider *string        `json:"target_provider,omitempty"`
	TargetModel    *string        `json:"target_model,omitempty"`
	TargetKeyID    *string        `json:"target_key_id,omitempty"`
}

func normalizeOptionalStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*p)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func (h *CountTokenRulesHandler) reloadEngine(ctx context.Context) {
	if h.engine == nil {
		return
	}
	if err := h.engine.Reload(ctx); err != nil && h.logger != nil {
		h.logger.Warn("[CountTokenRulesHandler] Failed to reload count token engine: %v", err)
	}
}

func sendCountTokenRuleStoreError(ctx *fasthttp.RequestCtx, fallbackMsg string, err error) {
	if errors.Is(err, configstore.ErrAlreadyExists) ||
		strings.Contains(err.Error(), "UNIQUE constraint") ||
		strings.Contains(err.Error(), "duplicate key") {
		SendError(ctx, fasthttp.StatusConflict, "A count token rule with this name already exists")
		return
	}
	SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("%s: %v", fallbackMsg, err))
}

func (h *CountTokenRulesHandler) validateTargetProvider(ctx context.Context, targetProvider string) (int, error) {
	providerKey := schemas.ModelProvider(targetProvider)
	prov, err := h.configStore.GetProvider(ctx, providerKey)
	if err != nil {
		if !errors.Is(err, configstore.ErrNotFound) {
			return fasthttp.StatusInternalServerError, fmt.Errorf("failed to validate target_provider: %w", err)
		}
		if bifrost.IsStandardProvider(providerKey) {
			if !bifrost.IsCountTokensSupportedProvider(providerKey) {
				return fasthttp.StatusBadRequest, fmt.Errorf("target_provider %q does not support count_tokens", targetProvider)
			}
			return 0, nil
		}
		return fasthttp.StatusBadRequest, fmt.Errorf("target_provider %q is not a configured provider or does not support count_tokens", targetProvider)
	}
	if prov != nil && prov.CustomProviderConfig != nil {
		if !bifrost.SupportsCountTokens(providerKey, prov.CustomProviderConfig) {
			return fasthttp.StatusBadRequest, fmt.Errorf("target_provider %q does not support count_tokens", targetProvider)
		}
		return 0, nil
	}
	if !bifrost.IsStandardProvider(providerKey) {
		return fasthttp.StatusBadRequest, fmt.Errorf("target_provider %q is not a configured provider or does not support count_tokens", targetProvider)
	}
	if !bifrost.IsCountTokensSupportedProvider(providerKey) {
		return fasthttp.StatusBadRequest, fmt.Errorf("target_provider %q does not support count_tokens", targetProvider)
	}
	return 0, nil
}

func (h *CountTokenRulesHandler) getCountTokenRules(ctx *fasthttp.RequestCtx) {
	rules, err := h.configStore.GetCountTokenRules(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get count token rules")
		return
	}
	if rules == nil {
		rules = []configstoreTables.TableCountTokenRule{}
	}
	SendJSON(ctx, map[string]any{
		"rules": rules,
		"count": len(rules),
	})
}

func (h *CountTokenRulesHandler) getCountTokenRule(ctx *fasthttp.RequestCtx) {
	ruleID, ok := ctx.UserValue("rule_id").(string)
	if !ok || strings.TrimSpace(ruleID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "rule_id is required")
		return
	}

	rule, err := h.configStore.GetCountTokenRule(ctx, ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "Count token rule not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get count token rule")
		return
	}

	SendJSON(ctx, rule)
}

func (h *CountTokenRulesHandler) createCountTokenRule(ctx *fasthttp.RequestCtx) {
	var req CreateCountTokenRuleRequest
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

	if err := counttoken.ValidateCELExpression(celExpr); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("invalid CEL expression: %s", err.Error()))
		return
	}

	if status, err := h.validateTargetProvider(ctx, targetProvider); err != nil {
		SendError(ctx, status, err.Error())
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

	rule := &configstoreTables.TableCountTokenRule{
		ID:             uuid.NewString(),
		Name:           name,
		Description:    desc,
		Enabled:        enabled,
		Priority:       priority,
		CelExpression:  celExpr,
		ParsedQuery:    req.Query,
		TargetProvider: targetProvider,
		TargetModel:    normalizeOptionalStringPtr(req.TargetModel),
		TargetKeyID:    normalizeOptionalStringPtr(req.TargetKeyID),
	}

	if err := h.configStore.CreateCountTokenRule(ctx, rule); err != nil {
		sendCountTokenRuleStoreError(ctx, "Failed to create count token rule", err)
		return
	}

	h.reloadEngine(ctx)
	lib.RecordAuditChange(ctx, "count_token_rule.created", "count_token_rule", rule.ID, rule.Name, nil, rule)
	SendJSONWithStatus(ctx, rule, fasthttp.StatusCreated)
}

func (h *CountTokenRulesHandler) updateCountTokenRule(ctx *fasthttp.RequestCtx) {
	ruleID, ok := ctx.UserValue("rule_id").(string)
	if !ok || strings.TrimSpace(ruleID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "rule_id is required")
		return
	}

	existing, err := h.configStore.GetCountTokenRule(ctx, ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "Count token rule not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get count token rule")
		return
	}

	var req UpdateCountTokenRuleRequest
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
		if err := counttoken.ValidateCELExpression(celExpr); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("invalid CEL expression: %s", err.Error()))
			return
		}
		existing.CelExpression = celExpr
	}

	if req.ClearQuery {
		existing.ParsedQuery = nil
		existing.Query = nil
	} else if req.Query != nil {
		existing.ParsedQuery = req.Query
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			SendError(ctx, fasthttp.StatusBadRequest, "name cannot be empty")
			return
		}
		existing.Name = name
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
	if req.TargetProvider != nil {
		targetProvider := strings.TrimSpace(*req.TargetProvider)
		if targetProvider == "" {
			SendError(ctx, fasthttp.StatusBadRequest, "target_provider cannot be empty")
			return
		}
		if status, err := h.validateTargetProvider(ctx, targetProvider); err != nil {
			SendError(ctx, status, err.Error())
			return
		}
		existing.TargetProvider = targetProvider
	}
	if req.TargetModel != nil {
		existing.TargetModel = normalizeOptionalStringPtr(req.TargetModel)
	}
	if req.TargetKeyID != nil {
		existing.TargetKeyID = normalizeOptionalStringPtr(req.TargetKeyID)
	}

	if err := h.configStore.UpdateCountTokenRule(ctx, existing); err != nil {
		sendCountTokenRuleStoreError(ctx, "Failed to update count token rule", err)
		return
	}

	h.reloadEngine(ctx)
	lib.RecordAuditChange(ctx, "count_token_rule.updated", "count_token_rule", existing.ID, existing.Name, before, existing)
	SendJSON(ctx, existing)
}

func (h *CountTokenRulesHandler) deleteCountTokenRule(ctx *fasthttp.RequestCtx) {
	ruleID, ok := ctx.UserValue("rule_id").(string)
	if !ok || strings.TrimSpace(ruleID) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "rule_id is required")
		return
	}

	existing, err := h.configStore.GetCountTokenRule(ctx, ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusNotFound, "Count token rule not found")
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, "Failed to get count token rule")
		return
	}

	if err := h.configStore.DeleteCountTokenRule(ctx, ruleID); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("Failed to delete count token rule: %v", err))
		return
	}

	h.reloadEngine(ctx)
	lib.RecordAuditChange(ctx, "count_token_rule.deleted", "count_token_rule", ruleID, existing.Name, existing, nil)
	SendJSON(ctx, map[string]any{
		"message": "Count token rule deleted successfully",
	})
}
