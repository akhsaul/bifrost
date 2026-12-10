// Package handlers provides HTTP request handlers for the Bifrost HTTP transport.
// This file contains the routing rule CRUD endpoints and the complexity analyzer
// configuration endpoints that back the complexity_tier routing variable.
package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/fasthttp/router"
	"github.com/google/uuid"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/plugins/routing/complexity"
	"github.com/maximhq/bifrost/plugins/routing/complexity/suggest"
	"github.com/maximhq/bifrost/plugins/routing/rules"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/valyala/fasthttp"
)

// ErrRoutingPluginUnavailable marks a RoutingManager call that failed because the routing
// plugin could not be reached at all, rather than because the caller's payload was bad.
// Implementations must wrap it so handlers can tell the two apart: the payload-rejection
// case is the client's to fix and answers 400, while an unreachable plugin is a server
// misconfiguration that would otherwise be reported as an invalid configuration.
var ErrRoutingPluginUnavailable = errors.New("routing plugin unavailable")

// RoutingManager applies routing-rule and complexity-analyzer edits to the running plugin.
// Writes land in the config store first; these calls refresh the in-memory state that
// request evaluation reads, so an edit takes effect without a restart.
type RoutingManager interface {
	ReloadRoutingRule(ctx context.Context, id string) error
	RemoveRoutingRule(ctx context.Context, id string) error
	ReloadComplexityAnalyzerConfig(ctx context.Context, config *complexity.AnalyzerConfig) error
	// ValidateComplexityAnalyzerConfig checks runtime dependencies that static
	// JSON validation cannot prove, such as an external VectorStore being
	// configured for semantic.vector_store "vector_store" mode.
	ValidateComplexityAnalyzerConfig(ctx context.Context, config *complexity.AnalyzerConfig) error
	// GetComplexitySemanticStatus returns the non-persisted readiness of
	// semantic complexity routing so configuration clients can distinguish
	// saved from ready.
	GetComplexitySemanticStatus(ctx context.Context) (complexity.SemanticStatusInfo, error)
	// RetryComplexitySemanticWarmup restarts a failed semantic warmup using the
	// saved analyzer configuration. It returns false when no retry was started.
	RetryComplexitySemanticWarmup(ctx context.Context) (complexity.SemanticStatusInfo, bool, error)
	// GetComplexityLLMStatus returns the llm fallback classifier's readiness.
	GetComplexityLLMStatus(ctx context.Context) (complexity.LLMStatusInfo, error)
	// ListComplexityGenerations reports the exemplar generations the vector
	// store holds. Retired ones are not reclaimed on a shared external store, so
	// this is the only way to see what has accumulated.
	ListComplexityGenerations(ctx context.Context) ([]complexity.GenerationInfo, error)
	// DeleteComplexityGeneration removes one retired generation.
	DeleteComplexityGeneration(ctx context.Context, namespace string) error
	// ReloadModelRouter serves a saved model router.
	ReloadModelRouter(ctx context.Context, id string) error
	// ReloadModelRouterTargets serves a saved router's targets, leaving its
	// classifiers as they are.
	ReloadModelRouterTargets(ctx context.Context, id string) error
	// ReloadModelRouterRouting serves a saved router's routing, leaving its
	// classifiers and targets as they are.
	ReloadModelRouterRouting(ctx context.Context, id string) error
	// RemoveModelRouter stops serving a deleted router.
	RemoveModelRouter(ctx context.Context, id string) error
	// GetModelRouterStatus reports one router's classifier readiness;
	// configstore.ErrNotFound for a router not served.
	GetModelRouterStatus(ctx context.Context, id string) (complexity.SemanticStatusInfo, complexity.LLMStatusInfo, error)
	// RetryModelRouterWarmup restarts one router's failed semantic warmup;
	// configstore.ErrNotFound for a router not served.
	RetryModelRouterWarmup(ctx context.Context, id string) (complexity.SemanticStatusInfo, bool, error)
}

// complexityStatusResponse is the analyzer status payload. SemanticStatusInfo is
// embedded rather than nested so every field clients already read stays at the
// top level; session_store and llm are additive and omitted when absent.
type complexityStatusResponse struct {
	complexity.SemanticStatusInfo
	LLM *complexity.LLMStatusInfo `json:"llm,omitempty"`
	// LLMDefaultPrompt is the shipped classification guidance, served so the
	// UI can seed its prompt editor and offer a reset without holding a copy
	// that drifts from the gateway's. It is the editable half only; the fixed
	// tier-name reinforcement is appended server-side and never exposed.
	LLMDefaultPrompt string `json:"llm_default_prompt,omitempty"`
	// DecisionDefaults is the shipped decision-model per-tier criteria, served for the same
	// reason as LLMDefaultPrompt. The fixed question, decision rule, and
	// context rule are never exposed because they are not editable.
	DecisionDefaults configstore.ComplexityDecisionGuidanceDefaults `json:"decision_defaults"`
	// SuggestionDefaultInstructions is the shipped phrase-suggestion
	// instructions, served for the same reason: the editable half only.
	SuggestionDefaultInstructions     string                                                `json:"suggestion_default_instructions"`
	SuggestionDefaultTierInstructions string                                                `json:"suggestion_default_tier_instructions"`       // shipped tier-step question
	SuggestionDefaultTierPrompt       string                                                `json:"suggestion_default_tier_prompt,omitempty"`   // see getModelRouterStatus
	SuggestionDefaultTierCriteria     map[string]configstore.ComplexityDecisionTierDefaults `json:"suggestion_default_tier_criteria,omitempty"` // see getModelRouterStatus
}

// RoutingHandler manages HTTP requests for routing rules and complexity analyzer config.
type RoutingHandler struct {
	configStore    configstore.ConfigStore
	routingManager RoutingManager
}

// NewRoutingHandler creates a routing handler. Both the manager and the config store are
// required: rules are persisted in the store and applied through the manager.
func NewRoutingHandler(manager RoutingManager, configStore configstore.ConfigStore) (*RoutingHandler, error) {
	if manager == nil {
		return nil, fmt.Errorf("routing manager is required")
	}
	if configStore == nil {
		return nil, fmt.Errorf("config store is required")
	}
	return &RoutingHandler{
		routingManager: manager,
		configStore:    configStore,
	}, nil
}

// RegisterRoutes registers the routing rule and complexity analyzer routes.
//
// Every endpoint is served on two paths: the canonical /api/routing/* path, and the
// /api/governance/* path it shipped under while routing rules lived inside the governance
// plugin. The second registration exists purely for backwards compatibility with clients
// and scripts written against the original paths, so those keep working unchanged; new
// callers should use /api/routing.
func (h *RoutingHandler) RegisterRoutes(r *router.Router, middlewares ...schemas.BifrostHTTPMiddleware) {
	// Both paths are registered with the same wrapped handler value, so the backwards
	// compatible path can never drift from the canonical one in behavior or middleware.
	register := func(method string, canonical string, legacy string, handler fasthttp.RequestHandler) {
		wrapped := lib.ChainMiddlewares(handler, middlewares...)
		r.Handle(method, canonical, wrapped)
		r.Handle(method, legacy, wrapped)
	}

	register(fasthttp.MethodGet, "/api/routing/rules", "/api/governance/routing-rules", h.getRoutingRules)
	register(fasthttp.MethodPost, "/api/routing/rules", "/api/governance/routing-rules", h.createRoutingRule)
	register(fasthttp.MethodGet, "/api/routing/rules/{rule_id}", "/api/governance/routing-rules/{rule_id}", h.getRoutingRule)
	register(fasthttp.MethodPut, "/api/routing/rules/{rule_id}", "/api/governance/routing-rules/{rule_id}", h.updateRoutingRule)
	register(fasthttp.MethodDelete, "/api/routing/rules/{rule_id}", "/api/governance/routing-rules/{rule_id}", h.deleteRoutingRule)

	register(fasthttp.MethodGet, "/api/routing/complexity-analyzer-config", "/api/governance/complexity-analyzer-config", h.getComplexityAnalyzerConfig)
	register(fasthttp.MethodPut, "/api/routing/complexity-analyzer-config", "/api/governance/complexity-analyzer-config", h.updateComplexityAnalyzerConfig)
	register(fasthttp.MethodPost, "/api/routing/complexity-analyzer-config/reset", "/api/governance/complexity-analyzer-config/reset", h.resetComplexityAnalyzerConfig)
	// Status never shipped under /api/governance, so it has no legacy alias.
	r.Handle(fasthttp.MethodGet, "/api/routing/complexity-analyzer-status", lib.ChainMiddlewares(h.getComplexitySemanticStatus, middlewares...))
	r.Handle(fasthttp.MethodPost, "/api/routing/complexity-analyzer-status/retry", lib.ChainMiddlewares(h.retryComplexitySemanticWarmup, middlewares...))
	r.Handle(fasthttp.MethodGet, "/api/routing/complexity-analyzer-generations", lib.ChainMiddlewares(h.listComplexityGenerations, middlewares...))
	r.Handle(fasthttp.MethodDelete, "/api/routing/complexity-analyzer-generations/{namespace}", lib.ChainMiddlewares(h.deleteComplexityGeneration, middlewares...))
	h.registerComplexitySuggestionRoutes(r, middlewares...)
	h.registerModelRouterRoutes(r, middlewares...)
}

// RoutingTarget represents a single routing target within a rule.
// All fields except Weight are optional; nil means "use the incoming request's value".
// For "weighted"/"adaptive" rules, Weight is a probability weight and all weights
// in a rule must sum to 1 (e.g. 0.7 + 0.3 = 1.0).
// For "priority" rules, Priority carries an integer rank (>= 1, lower = higher
// precedence) and weights are ignored by selection.
// For "group_adaptive" rules, Models can specify multiple models with individual priorities
// that rotate sequentially (1 → 2 → 1), while Weight is the provider's base weight.
type TargetModelItem struct {
	Model    string `json:"model"`
	Priority int    `json:"priority"`
}

func (t *TargetModelItem) UnmarshalJSON(data []byte) error {
	var s string
	if err := sonic.Unmarshal(data, &s); err == nil {
		t.Model = s
		t.Priority = 1
		return nil
	}
	type rawItem TargetModelItem
	var item rawItem
	if err := sonic.Unmarshal(data, &item); err != nil {
		return err
	}
	*t = TargetModelItem(item)
	return nil
}

type RoutingTarget struct {
	Provider      *string           `json:"provider,omitempty"`        // nil = use incoming provider
	Model         *string           `json:"model,omitempty"`           // nil = use incoming model
	Models        []TargetModelItem `json:"models,omitempty"`          // optional multi-model with explicit priorities (group_adaptive)
	KeyID         *string           `json:"key_id,omitempty"`          // nil = no key pin
	Weight        float64           `json:"weight"`                    // probability weight (weighted/adaptive/group_adaptive); must be > 0
	Priority      *int              `json:"priority,omitempty"`        // integer rank >= 1 (lower = higher precedence) for the "priority" strategy
	TTFTTimeoutMs *int              `json:"ttft_timeout_ms,omitempty"` // nil or 0 = no TTFT deadline
}

// CreateRoutingRuleRequest represents the request body for creating a routing rule
type CreateRoutingRuleRequest struct {
	Name          string                              `json:"name" validate:"required"`
	Description   string                              `json:"description,omitempty"`
	Enabled       *bool                               `json:"enabled,omitempty"`    // nil = use DB default (true)
	ChainRule     *bool                               `json:"chain_rule,omitempty"` // nil = use DB default (false)
	CelExpression string                              `json:"cel_expression"`
	Strategy      string                              `json:"strategy,omitempty"` // "weighted" (default) | "adaptive" | "priority"
	Targets       []RoutingTarget                     `json:"targets"`            // Required; semantics depend on strategy (see RoutingTarget)
	Fallbacks     []configstoreTables.RoutingFallback `json:"fallbacks,omitempty"`
	Scope         string                              `json:"scope,omitempty"` // Defaults to "global" if not provided
	ScopeID       *string                             `json:"scope_id,omitempty"`
	Query         map[string]any                      `json:"query,omitempty"`
	Priority      int                                 `json:"priority,omitempty"` // Defaults to 0 if not provided
}

// UpdateRoutingRuleRequest represents the request body for updating a routing rule
type UpdateRoutingRuleRequest struct {
	Name          *string                             `json:"name,omitempty"`
	Description   *string                             `json:"description,omitempty"`
	Enabled       *bool                               `json:"enabled,omitempty"`
	ChainRule     *bool                               `json:"chain_rule,omitempty"`
	CelExpression *string                             `json:"cel_expression,omitempty"`
	Strategy      *string                             `json:"strategy,omitempty"` // "weighted" | "adaptive" | "priority"
	Targets       []RoutingTarget                     `json:"targets,omitempty"`  // If provided, replaces all existing targets; semantics depend on strategy
	Fallbacks     []configstoreTables.RoutingFallback `json:"fallbacks,omitempty"`
	Query         map[string]any                      `json:"query,omitempty"`
	Priority      *int                                `json:"priority,omitempty"`
	Scope         *string                             `json:"scope,omitempty"`
	ScopeID       *string                             `json:"scope_id,omitempty"`
}

// maxRoutingTTFTTimeoutMs caps a target's TTFT deadline; it mirrors
// ttft_timeout_ms's maximum in config.schema.json.
const maxRoutingTTFTTimeoutMs = 300000

// validateRoutingTTFTTimeout checks a target's ttft_timeout_ms; nil and 0 mean "no deadline".
func validateRoutingTTFTTimeout(ms *int) error {
	if ms != nil && (*ms < 0 || *ms > maxRoutingTTFTTimeoutMs) {
		return fmt.Errorf("ttft_timeout_ms must be between 1 and %d (0 disables it)", maxRoutingTTFTTimeoutMs)
	}
	return nil
}

// nilIfZero normalizes a 0 ("no deadline") ttft_timeout_ms to nil so it is stored as NULL.
func nilIfZero(ms *int) *int {
	if ms == nil || *ms == 0 {
		return nil
	}
	return ms
}

// validRoutingScopes contains the allowed scope values for routing rules
var validRoutingScopes = map[string]bool{
	"global":      true,
	"team":        true,
	"customer":    true,
	"virtual_key": true,
	"user":        true,
}

// errRoutingScopeIDNotFound marks a validateRoutingScopeID failure as a genuine
// "entity doesn't exist" rejection, as opposed to a store error (DB down, timeout,
// context cancellation). Callers use errors.Is to tell the two apart: the former
// is a 400 (bad request data), the latter a 500 (server couldn't verify).
var errRoutingScopeIDNotFound = errors.New("routing rule scope_id not found")

// validateScopeEntityExists checks that scopeID resolves to an existing entity of the
// given scope type. A rule whose scope_id doesn't resolve silently matches zero
// requests (the routing engine caches rules keyed by the real entity ID), so this
// must be rejected at write time rather than left to fail invisibly at eval time.
func validateScopeEntityExists(ctx context.Context, configStore configstore.ConfigStore, scope string, scopeID string) error {
	if configStore == nil {
		return nil
	}
	switch scope {
	case "virtual_key":
		if _, err := configStore.GetVirtualKey(ctx, scopeID); err != nil {
			if errors.Is(err, configstore.ErrNotFound) {
				return fmt.Errorf("virtual key '%s' not found: %w", scopeID, errRoutingScopeIDNotFound)
			}
			return fmt.Errorf("failed to verify virtual key: %w", err)
		}
	case "team":
		if _, err := configStore.GetTeam(ctx, scopeID); err != nil {
			if errors.Is(err, configstore.ErrNotFound) {
				return fmt.Errorf("team '%s' not found: %w", scopeID, errRoutingScopeIDNotFound)
			}
			return fmt.Errorf("failed to verify team: %w", err)
		}
	case "customer":
		if _, err := configStore.GetCustomer(ctx, scopeID); err != nil {
			if errors.Is(err, configstore.ErrNotFound) {
				return fmt.Errorf("customer '%s' not found: %w", scopeID, errRoutingScopeIDNotFound)
			}
			return fmt.Errorf("failed to verify customer: %w", err)
		}
	case "user":
		// User ids live outside the config store (they arrive on requests via
		// the resolved identity context), so existence cannot be verified
		// here; the id is matched at eval time against the calling user.
	}
	return nil
}

func (h *RoutingHandler) validateRoutingScopeID(ctx context.Context, scope string, scopeID string) error {
	return validateScopeEntityExists(ctx, h.configStore, scope, scopeID)
}

// sendRoutingScopeIDValidationError maps a validateRoutingScopeID error to the
// right HTTP status: 400 when scope_id genuinely doesn't resolve, 500 when the
// store itself failed and existence couldn't be determined.
func sendRoutingScopeIDValidationError(ctx *fasthttp.RequestCtx, err error) {
	if errors.Is(err, errRoutingScopeIDNotFound) {
		SendError(ctx, 400, err.Error())
		return
	}
	logger.Error("failed to validate routing rule scope_id: %v", err)
	SendError(ctx, 500, "Failed to verify scope_id")
}

// validateRoutingScope validates that the scope value is one of the allowed values
func validateRoutingScope(scope string) error {
	if scope == "" {
		return nil // Empty scope will default to "global" later
	}
	if !validRoutingScopes[scope] {
		return fmt.Errorf("invalid scope %q: must be one of: global, team, customer, virtual_key, user", scope)
	}
	return nil
}

// validRoutingStrategies contains the allowed target-selection strategy values
var validRoutingStrategies = map[string]bool{
	"weighted":       true,
	"adaptive":       true,
	"priority":       true,
	"group_adaptive": true,
}

// validateRoutingStrategy checks that the strategy value is allowed. Empty is valid
// (defaults to "weighted" at persistence time).
func validateRoutingStrategy(strategy string) error {
	if strategy == "" {
		return nil
	}
	if !validRoutingStrategies[strategy] {
		return fmt.Errorf("invalid strategy %q: must be one of: weighted, adaptive, priority, group_adaptive", strategy)
	}
	return nil
}

// normalizeRoutingTargets expands multi-model targets (group_adaptive) into individual
// RoutingTarget entries with sequential Priority ranks and preserves the provider's weight.
func normalizeRoutingTargets(targets []RoutingTarget, strategy string) []RoutingTarget {
	result := make([]RoutingTarget, 0, len(targets))
	for _, t := range targets {
		if len(t.Models) > 1 {
			for i, m := range t.Models {
				mCopy := m.Model
				prio := m.Priority
				if prio <= 0 {
					prio = i + 1
				}
				result = append(result, RoutingTarget{
					Provider:      t.Provider,
					Model:         &mCopy,
					KeyID:         t.KeyID,
					Weight:        t.Weight,
					Priority:      &prio,
					TTFTTimeoutMs: t.TTFTTimeoutMs,
				})
			}
		} else if len(t.Models) == 1 {
			mCopy := t.Models[0].Model
			prio := t.Models[0].Priority
			if prio <= 0 {
				prio = 1
				if t.Priority != nil {
					prio = *t.Priority
				}
			}
			result = append(result, RoutingTarget{
				Provider:      t.Provider,
				Model:         &mCopy,
				KeyID:         t.KeyID,
				Weight:        t.Weight,
				Priority:      &prio,
				TTFTTimeoutMs: t.TTFTTimeoutMs,
			})
		} else {
			result = append(result, t)
		}
	}
	return result
}

// validateRoutingTargets checks target validity according to the rule strategy:
//   - common: no two targets share the same (provider, model, key_id) identity,
//     and key_id requires provider to be set.
//   - "weighted"/"adaptive" (and empty, which defaults to weighted): every weight
//     must be positive and all weights must sum to 1 (within 0.001 tolerance).
//   - "group_adaptive": distinct provider card weights must sum to 1 (within 0.001 tolerance),
//     and all weights must be positive.
//   - "priority": every target carries an integer rank >= 1 — either the dedicated
//     priority field, or (legacy) an integer weight >= 1 when priority is unset.
//     The sum-to-1 invariant does NOT apply, because weight no longer encodes
//     priority order.
func validateRoutingTargets(targets []RoutingTarget, strategy string) error {
	seen := make(map[string]struct{}, len(targets))
	seenPriorities := make(map[int]struct{}, len(targets))
	seenGroupPriorities := make(map[string]map[int]struct{})
	providerWeightCounted := make(map[string]struct{})
	total := 0.0
	for _, t := range targets {
		if strategy == "priority" {
			var prio int
			if t.Priority != nil {
				if *t.Priority < 1 {
					return fmt.Errorf("target priority must be an integer >= 1, got %d", *t.Priority)
				}
				prio = *t.Priority
			} else if t.Weight < 1 || t.Weight != math.Trunc(t.Weight) {
				// Legacy shape: priority rank encoded in weight. A value that is
				// not a positive integer can never be a rank.
				return fmt.Errorf("target priority must be an integer >= 1 (set the priority field), got weight %v", t.Weight)
			} else {
				prio = int(t.Weight)
			}
			if _, exists := seenPriorities[prio]; exists {
				return fmt.Errorf("duplicate target priority: %d (each target in a priority rule must have a unique priority)", prio)
			}
			seenPriorities[prio] = struct{}{}
		} else if !(t.Weight > 0) {
			return fmt.Errorf("each target weight must be greater than 0, got %v", t.Weight)
		}
		if t.KeyID != nil && *t.KeyID != "" && (t.Provider == nil || *t.Provider == "") {
			return fmt.Errorf("key_id requires provider to be set")
		}
		if err := validateRoutingTTFTTimeout(t.TTFTTimeoutMs); err != nil {
			return err
		}

		// Canonicalise identity: lowercase provider/model, treat nil == "".
		provider := ""
		if t.Provider != nil {
			provider = strings.ToLower(*t.Provider)
		}
		model := ""
		if t.Model != nil {
			model = strings.ToLower(*t.Model)
		}
		keyID := ""
		if t.KeyID != nil {
			keyID = *t.KeyID
		}
		key := provider + "|" + model + "|" + keyID
		if _, exists := seen[key]; exists {
			return fmt.Errorf("duplicate target entry: provider=%q model=%q key_id=%q", provider, model, keyID)
		}
		seen[key] = struct{}{}

		if strategy == "group_adaptive" {
			// In group_adaptive, weight is per provider card. Count each distinct provider+key card once.
			provKey := provider + "|" + keyID
			if t.Priority != nil {
				if *t.Priority < 1 {
					return fmt.Errorf("target model priority must be an integer >= 1, got %d", *t.Priority)
				}
				if seenGroupPriorities[provKey] == nil {
					seenGroupPriorities[provKey] = make(map[int]struct{})
				}
				if _, exists := seenGroupPriorities[provKey][*t.Priority]; exists {
					return fmt.Errorf("duplicate model priority %d for provider=%q key_id=%q", *t.Priority, provider, keyID)
				}
				seenGroupPriorities[provKey][*t.Priority] = struct{}{}
			}
			if _, counted := providerWeightCounted[provKey]; !counted {
				providerWeightCounted[provKey] = struct{}{}
				total += t.Weight
			}
		} else if strategy != "priority" {
			total += t.Weight
		}
	}
	if strategy != "priority" && math.Abs(total-1.0) > 0.001 {
		return fmt.Errorf("target weights must sum to 1, got %.4f", total)
	}
	return nil
}

// validateRoutingFallbacks ensures each fallback names a known provider. The legacy string form only
// splits on a known prefix, so an unknown one surfaces as an empty provider; the object form carries
// the provider verbatim, so it is checked against the registry explicitly to match.
func validateRoutingFallbacks(fallbacks []configstoreTables.RoutingFallback) error {
	for i, fb := range fallbacks {
		provider := strings.TrimSpace(string(fb.Provider))
		if provider == "" || !schemas.IsKnownProvider(provider) {
			return fmt.Errorf("fallbacks[%d] %q is invalid: must use a known provider prefix (e.g. \"openai/gpt-4o\" or \"azure/\" for the incoming model)", i, fb.String())
		}
		if fb.ProviderKeyName != nil && strings.TrimSpace(*fb.ProviderKeyName) != "" {
			return fmt.Errorf("fallbacks[%d] provider_key_name is a config.json-only field; send key_id over the API", i)
		}
	}
	return nil
}

func (h *RoutingHandler) getComplexityAnalyzerConfig(ctx *fasthttp.RequestCtx) {
	if h.configStore == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "config store not available")
		return
	}

	cfg, err := h.configStore.GetComplexityAnalyzerConfig(ctx)
	if err != nil {
		if !errors.Is(err, configstore.ErrConfigUnreadable) {
			// The store itself is unreachable. Serving defaults here would
			// report a broken installation as a working one.
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to get complexity analyzer config: %v", err))
			return
		}
		// A stored config this version cannot read is already being ignored by
		// the analyzer, which fell back to defaults at boot for the same reason
		// and only logged a warning. Failing the page instead of showing that
		// hides it: routing has already changed behaviour, and the operator
		// cannot see or fix the config through a screen that will not load.
		logger.Warn("serving default complexity analyzer config: %v", err)
		cfg = nil
	}
	if cfg == nil {
		defaults := complexity.DefaultAnalyzerConfig()
		SendJSON(ctx, defaults)
		return
	}
	// A suggestions block saved before they moved to model routers is not
	// served: it does nothing, and a client that saves back what it read
	// would be refused for it.
	served := *cfg
	served.Suggestions = nil
	SendJSON(ctx, served)
}

// complexityConfigSuggestionsError refuses a suggestions block on the
// complexity analyzer config: phrase suggestions are made for model routers.
const complexityConfigSuggestionsError = "phrase suggestions are set per model router (suggestions on /api/routing/model-routers/{id}), not on the complexity analyzer config"

func (h *RoutingHandler) updateComplexityAnalyzerConfig(ctx *fasthttp.RequestCtx) {
	if h.configStore == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "config store not available")
		return
	}

	var payload complexity.AnalyzerConfig
	decoder := json.NewDecoder(bytes.NewReader(ctx.PostBody()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "Invalid request payload")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		SendError(ctx, fasthttp.StatusBadRequest, "invalid request format: multiple JSON values")
		return
	}
	if payload.Suggestions != nil {
		SendError(ctx, fasthttp.StatusBadRequest, complexityConfigSuggestionsError)
		return
	}

	normalized, err := complexity.ValidateAndNormalize(&payload)
	if err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	if err := h.routingManager.ValidateComplexityAnalyzerConfig(ctx, normalized); err != nil {
		// An unreachable routing plugin says nothing about the submitted config, so it
		// must not be reported as a rejected payload the operator could fix by editing.
		if errors.Is(err, ErrRoutingPluginUnavailable) {
			SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
			return
		}
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	before, _ := h.configStore.GetComplexityAnalyzerConfig(ctx)
	if err := h.configStore.UpdateComplexityAnalyzerConfig(ctx, normalized); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to update complexity analyzer config: %v", err))
		return
	}
	if err := h.reloadComplexityAnalyzerConfig(ctx, normalized); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to reload complexity analyzer config in memory: %v, please restart bifrost to sync with the database", err))
		return
	}

	lib.RecordAuditChange(ctx, "complexity_analyzer_config.updated", "complexity_analyzer_config", "complexity_analyzer_config", "Complexity analyzer config", auditComplexityConfig(before), normalized)
	SendJSON(ctx, normalized)
}

func (h *RoutingHandler) resetComplexityAnalyzerConfig(ctx *fasthttp.RequestCtx) {
	if h.configStore == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "config store not available")
		return
	}

	// Reset owns the two sections it is named for — the tier boundaries and the
	// phrase lists — and nothing else. The rest of the record is deployment
	// state configured elsewhere: the embedding provider, model, and storage
	// selection, without which classification stops entirely. Replacing the
	// whole record would turn "restore the default phrases" into "turn the
	// classifier off", which is neither what the endpoint says nor what the
	// operator confirmed.
	//
	// The section hashes ride along for the same reason they are carried over on
	// an ordinary update: they record which config.json sections have already
	// been applied. Clearing them would let config.json reapply its phrases on
	// the next boot and silently undo this reset.
	//
	// The store performs the swap: reading the record here and writing it back
	// would leave a window in which a concurrent save of the preserved sections
	// is read before the save and overwritten after it.
	before, _ := h.configStore.GetComplexityAnalyzerConfig(ctx)
	defaults := complexity.DefaultAnalyzerConfig()
	restored, err := h.configStore.ResetComplexityAnalyzerConfig(ctx, &defaults)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to reset complexity analyzer config: %v", err))
		return
	}
	if err := h.reloadComplexityAnalyzerConfig(ctx, restored); err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to reload complexity analyzer config in memory: %v, please restart bifrost to sync with the database", err))
		return
	}

	lib.RecordAuditChange(ctx, "complexity_analyzer_config.reset", "complexity_analyzer_config", "complexity_analyzer_config", "Complexity analyzer config", auditComplexityConfig(before), restored)
	SendJSON(ctx, restored)
}

// auditComplexityConfig returns cfg for the audit diff, or nil when nothing was stored.
func auditComplexityConfig(cfg *complexity.AnalyzerConfig) any {
	if cfg == nil {
		return nil
	}
	return cfg
}

func (h *RoutingHandler) reloadComplexityAnalyzerConfig(ctx context.Context, config *complexity.AnalyzerConfig) error {
	return h.routingManager.ReloadComplexityAnalyzerConfig(ctx, config)
}

// getComplexitySemanticStatus returns the non-persisted readiness of semantic
// complexity routing so configuration clients can distinguish saved from ready.
func (h *RoutingHandler) getComplexitySemanticStatus(ctx *fasthttp.RequestCtx) {
	status, err := h.routingManager.GetComplexitySemanticStatus(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, fmt.Sprintf("failed to get semantic complexity status: %v", err))
		return
	}
	response := complexityStatusResponse{
		SemanticStatusInfo:                status,
		DecisionDefaults:                  configstore.DefaultComplexityDecisionGuidance(),
		SuggestionDefaultInstructions:     suggest.DefaultInstructions(),
		SuggestionDefaultTierInstructions: suggest.DefaultTierInstructions(),
	}
	// The llm classifier state rides the same endpoint and must not be able to
	// fail the whole response.
	if llmStatus, llmErr := h.routingManager.GetComplexityLLMStatus(ctx); llmErr != nil {
		logger.Warn("failed to get llm complexity status: %v", llmErr)
	} else {
		response.LLM = &llmStatus
		response.LLMDefaultPrompt = complexity.DefaultLLMClassifierGuidance()
	}
	SendJSON(ctx, response)
}

// retryComplexitySemanticWarmup restarts a failed semantic warmup without
// changing the saved analyzer configuration.
func (h *RoutingHandler) retryComplexitySemanticWarmup(ctx *fasthttp.RequestCtx) {
	status, retried, err := h.routingManager.RetryComplexitySemanticWarmup(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, fmt.Sprintf("failed to retry semantic complexity warmup: %v", err))
		return
	}
	if !retried {
		SendError(ctx, fasthttp.StatusConflict, "semantic complexity warmup can only be retried after a failure")
		return
	}
	lib.RecordAuditChange(ctx, "complexity_analyzer.warmup_retried", "complexity_analyzer", "complexity_analyzer", "Complexity analyzer", nil, map[string]any{"retried": true})
	SendJSONWithStatus(ctx, complexityStatusResponse{SemanticStatusInfo: status}, fasthttp.StatusAccepted)
}

// getRoutingRules retrieves all routing rules with optional filtering from database
func (h *RoutingHandler) getRoutingRules(ctx *fasthttp.RequestCtx) {
	// Get query parameters for filtering
	scope := string(ctx.QueryArgs().Peek("scope"))
	scopeID := string(ctx.QueryArgs().Peek("scope_id"))

	// If scope/scopeID filters are specified, use the existing non-paginated path
	if scope != "" || scopeID != "" {
		rules, err := h.configStore.GetRoutingRulesByScope(ctx, scope, scopeID)
		if err != nil {
			SendError(ctx, 500, "Failed to get routing rules")
			return
		}
		response := make([]configstoreTables.TableRoutingRule, 0, len(rules))
		for _, rule := range rules {
			response = append(response, rule)
		}
		SendJSON(ctx, map[string]interface{}{
			"rules":       response,
			"count":       len(response),
			"total_count": len(response),
			"limit":       len(response),
			"offset":      0,
		})
		return
	}

	// Check for pagination parameters
	limitStr := string(ctx.QueryArgs().Peek("limit"))
	offsetStr := string(ctx.QueryArgs().Peek("offset"))
	search := string(ctx.QueryArgs().Peek("search"))

	if limitStr != "" || offsetStr != "" || search != "" {
		// Paginated path
		params := configstore.RoutingRulesQueryParams{
			Search: search,
		}
		if limitStr != "" {
			n, err := strconv.Atoi(limitStr)
			if err != nil {
				SendError(ctx, 400, "Invalid limit parameter: must be a number")
				return
			}
			if n < 0 {
				SendError(ctx, 400, "Invalid limit parameter: must be non-negative")
				return
			}
			params.Limit = n
		}
		if offsetStr != "" {
			n, err := strconv.Atoi(offsetStr)
			if err != nil {
				SendError(ctx, 400, "Invalid offset parameter: must be a number")
				return
			}
			if n < 0 {
				SendError(ctx, 400, "Invalid offset parameter: must be non-negative")
				return
			}
			params.Offset = n
		}

		params.Limit, params.Offset = ClampPaginationParams(params.Limit, params.Offset)
		rules, totalCount, err := h.configStore.GetRoutingRulesPaginated(ctx, params)
		if err != nil {
			logger.Error("failed to retrieve routing rules: %v", err)
			SendError(ctx, 500, "Failed to retrieve routing rules")
			return
		}
		SendJSON(ctx, map[string]interface{}{
			"rules":       rules,
			"count":       len(rules),
			"total_count": totalCount,
			"limit":       params.Limit,
			"offset":      params.Offset,
		})
		return
	}

	// Non-paginated path: return all routing rules
	rules, err := h.configStore.GetRoutingRules(ctx)
	if err != nil {
		logger.Error("failed to retrieve routing rules: %v", err)
		SendError(ctx, 500, "Failed to retrieve routing rules")
		return
	}
	SendJSON(ctx, map[string]interface{}{
		"rules":       rules,
		"count":       len(rules),
		"total_count": len(rules),
		"limit":       len(rules),
		"offset":      0,
	})
}

// getRoutingRule retrieves a single routing rule by ID from database
func (h *RoutingHandler) getRoutingRule(ctx *fasthttp.RequestCtx) {
	ruleID := ctx.UserValue("rule_id").(string)

	rule, err := h.configStore.GetRoutingRule(ctx, ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, 404, "Routing rule not found")
			return
		}
		logger.Error("failed to get routing rule: %v", err)
		SendError(ctx, 500, "Failed to retrieve routing rule")
		return
	}

	SendJSON(ctx, map[string]interface{}{
		"rule": rule,
	})
}

// createRoutingRule creates a new routing rule
func (h *RoutingHandler) createRoutingRule(ctx *fasthttp.RequestCtx) {
	// Parse request body
	var req CreateRoutingRuleRequest
	if err := sonic.Unmarshal(ctx.PostBody(), &req); err != nil {
		SendError(ctx, 400, "Invalid JSON")
		return
	}

	// Validate required fields
	if req.Name == "" {
		SendError(ctx, 400, "name field is required")
		return
	}

	// Validate strategy; empty defaults to "weighted" at persistence time
	if err := validateRoutingStrategy(req.Strategy); err != nil {
		SendError(ctx, 400, err.Error())
		return
	}
	strategy := req.Strategy
	if strategy == "" {
		strategy = "weighted"
	}

	req.Targets = normalizeRoutingTargets(req.Targets, strategy)

	// Validate targets with strategy context
	if len(req.Targets) == 0 {
		SendError(ctx, 400, "at least one target is required")
		return
	}
	if err := validateRoutingTargets(req.Targets, strategy); err != nil {
		SendError(ctx, 400, err.Error())
		return
	}

	if err := validateRoutingFallbacks(req.Fallbacks); err != nil {
		SendError(ctx, 400, err.Error())
		return
	}
	// Reject malformed CEL at write time instead of it silently failing at first evaluation.
	if err := rules.ValidateCELExpression(req.CelExpression); err != nil {
		SendError(ctx, 400, fmt.Sprintf("invalid CEL expression: %s", err.Error()))
		return
	}

	// Set defaults and normalize scope/scope_id
	scope := req.Scope
	if scope == "" {
		scope = "global"
	}

	// Validate scope value before normalization
	if err := validateRoutingScope(scope); err != nil {
		SendError(ctx, 400, err.Error())
		return
	}

	// Validate: scope_id required for non-global scopes; must be nil/empty for global
	if scope == "global" {
		req.ScopeID = nil // normalize: global rules must not have scope_id
	} else if req.ScopeID == nil || *req.ScopeID == "" {
		SendError(ctx, 400, "scope_id field is required when scope is not global")
		return
	} else if err := h.validateRoutingScopeID(ctx, scope, *req.ScopeID); err != nil {
		sendRoutingScopeIDValidationError(ctx, err)
		return
	}

	// Build targets
	ruleID := uuid.NewString()
	targets := make([]configstoreTables.TableRoutingTarget, 0, len(req.Targets))
	for _, t := range req.Targets {
		// Priority rules keep rank in the dedicated Priority field; weight is a
		// probability that plays no role in selection, so a missing/zero weight
		// is stored as the DB default (1) rather than failing the not-null column.
		weight := t.Weight
		if strategy == "priority" && weight <= 0 {
			weight = 1.0
		}
		targets = append(targets, configstoreTables.TableRoutingTarget{
			Provider:      t.Provider,
			Model:         t.Model,
			KeyID:         t.KeyID,
			Weight:        weight,
			Priority:      t.Priority,
			TTFTTimeoutMs: nilIfZero(t.TTFTTimeoutMs),
		})
	}

	// Create routing rule
	// Handle Enabled/ChainRule: nil means use DB default (true/false), otherwise use provided value
	enabled := req.Enabled
	if enabled == nil {
		enabled = bifrost.Ptr(true)
	}
	chainRule := false // DB default
	if req.ChainRule != nil {
		chainRule = *req.ChainRule
	}
	rule := &configstoreTables.TableRoutingRule{
		ID:              ruleID,
		Name:            req.Name,
		Description:     req.Description,
		Enabled:         enabled,
		ChainRule:       chainRule,
		CelExpression:   req.CelExpression,
		Strategy:        strategy,
		Targets:         targets,
		Scope:           scope,
		ScopeID:         req.ScopeID,
		Priority:        req.Priority,
		ParsedFallbacks: req.Fallbacks,
		ParsedQuery:     req.Query,
	}

	// Create in database
	if err := h.configStore.CreateRoutingRule(ctx, rule); err != nil {
		if errors.Is(err, configstore.ErrRoutingRulePriorityTaken) {
			SendError(ctx, fasthttp.StatusConflict, fmt.Sprintf("%v; use a different priority", err))
			return
		}
		if errors.Is(err, configstore.ErrAlreadyExists) {
			SendError(ctx, fasthttp.StatusConflict, err.Error())
			return
		}
		SendError(ctx, 500, fmt.Sprintf("Failed to create routing rule: %v", err))
		return
	}

	// Update in-memory store via manager callback
	if err := h.routingManager.ReloadRoutingRule(ctx, rule.ID); err != nil {
		SendError(ctx, 500, fmt.Sprintf("Failed to reload routing rule in memory: %v, please restart bifrost to sync with the database", err))
		return
	}

	lib.RecordAuditChange(ctx, "routing_rule.created", "routing_rule", rule.ID, rule.Name, nil, rule)
	SendJSON(ctx, map[string]interface{}{
		"message": "Routing rule created successfully",
		"rule":    rule,
	})
}

// updateRoutingRule updates an existing routing rule
func (h *RoutingHandler) updateRoutingRule(ctx *fasthttp.RequestCtx) {
	ruleID := ctx.UserValue("rule_id").(string)

	// Parse request body
	var req UpdateRoutingRuleRequest
	if err := sonic.Unmarshal(ctx.PostBody(), &req); err != nil {
		SendError(ctx, 400, "Invalid JSON")
		return
	}

	rule, err := h.configStore.GetRoutingRule(ctx, ruleID)
	if err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, 404, "Routing rule not found")
			return
		}
		logger.Error("failed to get routing rule: %v", err)
		SendError(ctx, 500, "Failed to retrieve routing rule")
		return
	}
	before := lib.AuditSnapshot(rule)

	// Update fields if provided
	if req.Name != nil && *req.Name != "" {
		rule.Name = *req.Name
	}
	if req.Description != nil {
		rule.Description = *req.Description
	}
	if req.Enabled != nil {
		rule.Enabled = req.Enabled
	}
	if req.ChainRule != nil {
		rule.ChainRule = *req.ChainRule
	}
	if req.CelExpression != nil {
		// Validate only when the field is supplied, so unrelated updates (e.g. toggling
		// enabled) never start failing on a pre-existing malformed expression.
		if err := rules.ValidateCELExpression(*req.CelExpression); err != nil {
			SendError(ctx, 400, fmt.Sprintf("invalid CEL expression: %s", err.Error()))
			return
		}
		rule.CelExpression = *req.CelExpression
	}
	// Resolve the effective strategy first: an explicitly provided strategy wins,
	// otherwise target validation must run against the rule's existing strategy
	// (e.g. a priority-rule target swap via PUT that does not resend "strategy").
	strategy := rule.Strategy
	if req.Strategy != nil {
		if err := validateRoutingStrategy(*req.Strategy); err != nil {
			SendError(ctx, 400, err.Error())
			return
		}
		if *req.Strategy == "" {
			*req.Strategy = "weighted"
		}
		strategy = *req.Strategy
	}
	if req.Targets != nil {
		req.Targets = normalizeRoutingTargets(req.Targets, strategy)
		if len(req.Targets) == 0 {
			SendError(ctx, 400, "at least one routing target is required")
			return
		}
		if err := validateRoutingTargets(req.Targets, strategy); err != nil {
			SendError(ctx, 400, err.Error())
			return
		}
		newTargets := make([]configstoreTables.TableRoutingTarget, 0, len(req.Targets))
		for _, t := range req.Targets {
			// Priority rules keep rank in the dedicated Priority field; weight is
			// a probability that plays no role in selection, so a missing/zero
			// weight is stored as the DB default (1) rather than failing the
			// not-null column.
			weight := t.Weight
			if strategy == "priority" && weight <= 0 {
				weight = 1.0
			}
			newTargets = append(newTargets, configstoreTables.TableRoutingTarget{
				Provider:      t.Provider,
				Model:         t.Model,
				KeyID:         t.KeyID,
				Weight:        weight,
				Priority:      t.Priority,
				TTFTTimeoutMs: nilIfZero(t.TTFTTimeoutMs),
			})
		}
		rule.Targets = newTargets
	}
	if req.Strategy != nil {
		rule.Strategy = *req.Strategy
	}
	if req.Priority != nil {
		rule.Priority = *req.Priority
	}
	if req.Query != nil {
		rule.ParsedQuery = req.Query
	}
	if req.Fallbacks != nil {
		if err := validateRoutingFallbacks(req.Fallbacks); err != nil {
			SendError(ctx, 400, err.Error())
			return
		}
		rule.ParsedFallbacks = req.Fallbacks
	}
	if req.Scope != nil && *req.Scope != "" {
		// Validate scope value before updating
		if err := validateRoutingScope(*req.Scope); err != nil {
			SendError(ctx, 400, err.Error())
			return
		}
		rule.Scope = *req.Scope
	}
	if req.ScopeID != nil {
		rule.ScopeID = req.ScopeID
	}

	// If scope is global, ensure scope_id is nil
	if rule.Scope == "global" {
		rule.ScopeID = nil
	} else if rule.ScopeID == nil || *rule.ScopeID == "" {
		SendError(ctx, 400, "scope_id field is required when scope is not global")
		return
	} else if req.Scope != nil || req.ScopeID != nil {
		// Only re-validate when scope or scope_id actually changed in this request;
		// avoids re-checking on every unrelated update (e.g. toggling enabled).
		if err := h.validateRoutingScopeID(ctx, rule.Scope, *rule.ScopeID); err != nil {
			sendRoutingScopeIDValidationError(ctx, err)
			return
		}
	}

	// Update in database
	if err := h.configStore.UpdateRoutingRule(ctx, rule); err != nil {
		if errors.Is(err, configstore.ErrRoutingRulePriorityTaken) {
			SendError(ctx, fasthttp.StatusConflict, fmt.Sprintf("%v; use a different priority", err))
			return
		}
		if errors.Is(err, configstore.ErrAlreadyExists) {
			SendError(ctx, fasthttp.StatusConflict, err.Error())
			return
		}
		SendError(ctx, 500, fmt.Sprintf("Failed to update routing rule in database: %v", err))
		return
	}

	// Update in-memory store via manager callback
	if err := h.routingManager.ReloadRoutingRule(ctx, rule.ID); err != nil {
		SendError(ctx, 500, fmt.Sprintf("Failed to reload routing rule in memory: %v, please restart bifrost to sync with the database", err))
		return
	}

	lib.RecordAuditChange(ctx, "routing_rule.updated", "routing_rule", rule.ID, rule.Name, before, rule)
	SendJSON(ctx, map[string]interface{}{
		"message": "Routing rule updated successfully",
		"rule":    rule,
	})
}

// deleteRoutingRule deletes a routing rule
func (h *RoutingHandler) deleteRoutingRule(ctx *fasthttp.RequestCtx) {
	ruleID := ctx.UserValue("rule_id").(string)

	existing, _ := h.configStore.GetRoutingRule(ctx, ruleID)
	// Delete from database
	if err := h.configStore.DeleteRoutingRule(ctx, ruleID); err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, 404, "Routing rule not found")
			return
		}
		SendError(ctx, 500, fmt.Sprintf("Failed to delete routing rule from database: %v", err))
		return
	}

	// Remove from in-memory store via manager callback (non-fatal: DB already updated)
	if err := h.routingManager.RemoveRoutingRule(ctx, ruleID); err != nil {
		logger.Error("failed to remove routing rule from memory: %v", err)
	}

	targetName := ruleID
	var before any
	if existing != nil {
		targetName = existing.Name
		before = existing
	}
	lib.RecordAuditChange(ctx, "routing_rule.deleted", "routing_rule", ruleID, targetName, before, nil)
	SendJSON(ctx, map[string]interface{}{
		"message": "Routing rule deleted successfully",
	})
}

// complexityGenerationsResponse lists what the vector store is holding for
// semantic complexity routing.
type complexityGenerationsResponse struct {
	Generations []complexity.GenerationInfo `json:"generations"`
}

// listComplexityGenerations reports every exemplar generation in the configured
// vector store, flagging the serving one.
//
// Each configuration change mints a new fingerprinted generation, and retired
// ones are only reclaimed automatically on a node-local store: on a shared
// backend another replica may still be serving one, so they accumulate. The
// backend holds no phrase text, so without this listing a retired generation is
// an opaque hash an operator has no safe way to identify.
func (h *RoutingHandler) listComplexityGenerations(ctx *fasthttp.RequestCtx) {
	generations, err := h.routingManager.ListComplexityGenerations(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, fmt.Sprintf("failed to list complexity generations: %v", err))
		return
	}
	if generations == nil {
		generations = []complexity.GenerationInfo{}
	}
	SendJSON(ctx, complexityGenerationsResponse{Generations: generations})
}

// deleteComplexityGeneration removes one retired generation and its vectors.
//
// The serving generation is refused rather than deleted: routing would keep
// querying a namespace that no longer exists until the next warmup replaced it.
func (h *RoutingHandler) deleteComplexityGeneration(ctx *fasthttp.RequestCtx) {
	namespace, ok := ctx.UserValue("namespace").(string)
	if !ok || strings.TrimSpace(namespace) == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "namespace is required")
		return
	}

	if err := h.routingManager.DeleteComplexityGeneration(ctx, namespace); err != nil {
		switch {
		case errors.Is(err, complexity.ErrGenerationActive):
			SendError(ctx, fasthttp.StatusConflict, err.Error())
		case errors.Is(err, complexity.ErrNotAGeneration):
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		case errors.Is(err, complexity.ErrClassifierUnavailable):
			SendError(ctx, fasthttp.StatusServiceUnavailable, err.Error())
		default:
			SendError(ctx, fasthttp.StatusServiceUnavailable, fmt.Sprintf("failed to delete complexity generation: %v", err))
		}
		return
	}
	lib.RecordAuditChange(ctx, "complexity_generation.deleted", "complexity_generation", namespace, namespace, map[string]any{"namespace": namespace}, nil)
	SendJSON(ctx, map[string]string{"status": "deleted", "namespace": namespace})
}
