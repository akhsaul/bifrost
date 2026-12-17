package rules

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/routing"
	"github.com/maximhq/bifrost/plugins/governance"
	"github.com/maximhq/bifrost/plugins/routing/complexity"
)

// DefaultChainMaxDepth is the default maximum depth for routing rule chain evaluation.
const DefaultChainMaxDepth = 10

// ScopeLevel represents a level in the scope precedence hierarchy
type ScopeLevel struct {
	ScopeName string // "virtual_key", "team", "customer", or "global"
	ScopeID   string // empty string for global scope
}

// RuleTarget represents a normalized target within either a routing rule or a proxy rule.
type RuleTarget struct {
	ID string
	configstoreTables.TableRoutingTarget
}

// Rule is the normalized evaluation contract shared by routing rules and proxy rules.
type Rule struct {
	ID            string
	Name          string
	Priority      int
	Enabled       bool
	Strategy      string
	CelExpression string
	Targets       []RuleTarget
	Fallbacks     []configstoreTables.RoutingFallback
	Scope         string
	ScopeID       *string
	ChainRule     bool
}

// ScopedRuleSource supplies scoped rules and compiled CEL programs to Engine.EvaluateRules.
type ScopedRuleSource interface {
	GetScopedRules(ctx context.Context, scope string, scopeID string) []Rule
	GetProgram(ctx context.Context, rule Rule) (cel.Program, error)
}

// RuleFromRoutingRule adapts a TableRoutingRule to the shared Rule evaluation contract.
func RuleFromRoutingRule(r *configstoreTables.TableRoutingRule) Rule {
	if r == nil {
		return Rule{}
	}
	targets := make([]RuleTarget, len(r.Targets))
	for i, t := range r.Targets {
		targets[i] = RuleTarget{TableRoutingTarget: t}
	}
	return Rule{
		ID:            r.ID,
		Name:          r.Name,
		Priority:      r.Priority,
		Enabled:       r.EnabledValue(),
		Strategy:      r.Strategy,
		CelExpression: r.CelExpression,
		Targets:       targets,
		Fallbacks:     r.ParsedFallbacks,
		Scope:         r.Scope,
		ScopeID:       r.ScopeID,
		ChainRule:     r.ChainRule,
	}
}

// RuleFromProxyRule adapts a TableProxyRule (normalizing legacy scalar target_* fields if needed)
// to the shared Rule evaluation contract.
func RuleFromProxyRule(r *configstoreTables.TableProxyRule) Rule {
	if r == nil {
		return Rule{}
	}
	copied := *r
	configstoreTables.NormalizeLegacyProxyRule(&copied)
	expanded := configstoreTables.NormalizeProxyTargetModels(copied.Targets)
	targets := make([]RuleTarget, len(expanded))
	for i, t := range expanded {
		targets[i] = RuleTarget{
			ID: t.ID,
			TableRoutingTarget: configstoreTables.TableRoutingTarget{
				RuleID:        t.RuleID,
				Provider:      t.Provider,
				Model:         t.Model,
				KeyID:         t.KeyID,
				Weight:        t.Weight,
				Priority:      t.Priority,
				TTFTTimeoutMs: t.TTFTTimeoutMs,
			},
		}
	}
	return Rule{
		ID:            copied.ID,
		Name:          copied.Name,
		Priority:      copied.Priority,
		Enabled:       copied.EnabledValue(),
		Strategy:      copied.Strategy,
		CelExpression: copied.CelExpression,
		Targets:       targets,
		Fallbacks:     copied.ParsedFallbacks,
		Scope:         copied.Scope,
		ScopeID:       copied.ScopeID,
		ChainRule:     copied.ChainRule,
	}
}

type routingRuleSource struct {
	store   Store
	rawByID map[string]*configstoreTables.TableRoutingRule
}

func (s *routingRuleSource) GetScopedRules(ctx context.Context, scope string, scopeID string) []Rule {
	if s.store == nil {
		return nil
	}
	rawRules := s.store.GetScopedRules(ctx, scope, scopeID)
	out := make([]Rule, len(rawRules))
	for i, r := range rawRules {
		if r != nil {
			s.rawByID[r.ID] = r
		}
		out[i] = RuleFromRoutingRule(r)
	}
	return out
}

func (s *routingRuleSource) GetProgram(ctx context.Context, rule Rule) (cel.Program, error) {
	if raw, ok := s.rawByID[rule.ID]; ok {
		return s.store.GetProgram(ctx, raw)
	}
	return s.store.GetProgram(ctx, &configstoreTables.TableRoutingRule{
		ID:            rule.ID,
		Name:          rule.Name,
		CelExpression: rule.CelExpression,
		Priority:      rule.Priority,
		Scope:         rule.Scope,
		ScopeID:       rule.ScopeID,
	})
}

// Decision is the output of routing/proxy rule evaluation.
// Represents which provider/model to route to and fallback chain.
type Decision struct {
	Provider        string                              // Primary provider (e.g., "openai", "azure")
	Model           string                              // Model to use (or empty to use original)
	FallbackModel   string                              // Effective model entering the matched rule step (for model-less fallbacks)
	ModelOverridden bool                                // True when any matched target in the rule/chain specified a non-empty Model
	KeyID           string                              // Optional: pin a specific API key by UUID ("" = no pin)
	Fallbacks       []configstoreTables.RoutingFallback // Fallback chain, each optionally pinning a provider key
	TTFTTimeout     time.Duration                       // TTFT deadline for streaming attempts (0 = none); comes from the selected target
	MatchedRuleID   string                              // ID of the rule that matched
	MatchedRuleName string                              // Name of the rule that matched
}

// targetTTFTTimeout converts a target's ttft_timeout_ms into a duration; unset or
// non-positive means no deadline.
func targetTTFTTimeout(target configstoreTables.TableRoutingTarget) time.Duration {
	if target.TTFTTimeoutMs == nil || *target.TTFTTimeoutMs <= 0 {
		return 0
	}
	return time.Duration(*target.TTFTTimeoutMs) * time.Millisecond
}

// GovernanceScope is who a request is governed as: the identifiers the access it carries was resolved
// under, stamped on the context at that moment. Rules match on them as scopes and read them as variables.
//
// Identifiers rather than the credential row they came from. A rule asks which key, team or customer a
// request belongs to, never anything else about them, and a request granted access by something other
// than a key has those answers too, which a credential row could not have supplied.
//
// An empty field means the request has no such scope, which is what a rule scoped to one must not match.
type GovernanceScope struct {
	VirtualKeyID   string
	VirtualKeyName string
	UserID         string
	TeamID         string
	TeamName       string
	TeamIDs        []string // every team the request is attributed to; TeamID is the primary one
	CustomerID     string
	CustomerName   string
	CustomerIDs    []string // every customer the request is attributed to; CustomerID is the primary one
}

// EvaluationContext holds all data needed for routing/proxy rule evaluation
type EvaluationContext struct {
	Scope                       GovernanceScope                                                                                                            // who the request is governed as
	Provider                    schemas.ModelProvider                                                                                                      // Current provider
	Model                       string                                                                                                                     // Current model
	RequestType                 string                                                                                                                     // Request type (e.g., "chat_completion", "embedding"); streaming requests carry a distinct "_stream" suffix (e.g., "chat_completion_stream")
	Path                        string                                                                                                                     // Request HTTP path (proxy rules)
	Method                      string                                                                                                                     // Request HTTP method (proxy rules)
	Fallbacks                   []configstoreTables.RoutingFallback                                                                                        // Fallback chain, each optionally pinning a provider key
	Headers                     map[string]string                                                                                                          // Request headers for dynamic routing
	QueryParams                 map[string]string                                                                                                          // Query parameters for dynamic routing
	BudgetAndRateLimitStatus    *governance.BudgetAndRateLimitStatus                                                                                       // Budget and rate limit status by provider/model
	AdaptiveTargetSelector      func(targets []configstoreTables.TableRoutingTarget) (configstoreTables.TableRoutingTarget, bool)                          // Optional adaptive target selector
	GroupAdaptiveTargetSelector func(ruleID string, targets []configstoreTables.TableRoutingTarget) (configstoreTables.TableRoutingTarget, []string, bool) // Optional group adaptive target selector
	ComputeComplexity           func() *complexity.ComplexityResult                                                                                        // Lazy complexity computation; called at most once when a rule references "complexity_tier"
	ComputeEffort               func() string                                                                                                              // Lazy effort extraction; called at most once when a rule references "effort"
	ComputeLastUserMessage      func() string                                                                                                              // Lazy last user message extraction; called at most once when a rule references "last_user_message"
	ComputeTotalTokens          func(provider schemas.ModelProvider, model string) (int64, bool)                                                           // Lazy token count; called at most once when a rule references "total_tokens"
	ComputeBody                 func() map[string]any                                                                                                      // Lazy JSON body map extraction for proxy rules
	ComputeSystemPrompt         func() string                                                                                                              // Lazy system prompt extraction for proxy rules
	ComputeAgent                func() string                                                                                                              // Lazy agent identifier extraction for proxy rules
}

type RoutingContext = EvaluationContext

// GovernanceStore is the slice of governance state routing rules read: the virtual key
// behind the request (for the scope chain and the vk/team/customer CEL variables) and the
// live budget/rate-limit usage that budget_used, tokens_used and request expose.
type GovernanceStore interface {
	GetBudgetAndRateLimitStatus(ctx *schemas.BifrostContext, provider schemas.ModelProvider, model string, budgetBaselines map[string]float64, tokenBaselines map[string]int64, requestBaselines map[string]int64) *governance.BudgetAndRateLimitStatus
}

type Engine struct {
	rules         Store
	governance    GovernanceStore
	logger        schemas.Logger
	chainMaxDepth *int // pointer to live config value; changes are reflected immediately
}

// NewEngine creates a new Engine. governanceStore may be nil (e.g. proxy rule evaluation when Governance is disabled).
func NewEngine(rules Store, governanceStore GovernanceStore, logger schemas.Logger, chainMaxDepth *int) (*Engine, error) {
	if rules == nil {
		return nil, fmt.Errorf("rule store cannot be nil")
	}
	if logger == nil {
		return nil, fmt.Errorf("logger cannot be nil")
	}
	if chainMaxDepth == nil {
		return nil, fmt.Errorf("chainMaxDepth cannot be nil")
	}
	if *chainMaxDepth <= 0 {
		return nil, fmt.Errorf("chainMaxDepth must be greater than 0")
	}

	return &Engine{
		rules:         rules,
		governance:    governanceStore,
		logger:        logger,
		chainMaxDepth: chainMaxDepth,
	}, nil
}

// EvaluateRoutingRules evaluates routing rules for a given context and returns a routing decision.
func (re *Engine) EvaluateRoutingRules(ctx *schemas.BifrostContext, routingCtx *EvaluationContext) (*Decision, error) {
	return re.EvaluateRules(ctx, routingCtx, &routingRuleSource{
		store:   re.rules,
		rawByID: make(map[string]*configstoreTables.TableRoutingRule),
	}, schemas.RoutingEngineRoutingRule)
}

// EvaluateRules evaluates scoped rules from ruleSource and returns a Decision, logging under logEngineName.
func (re *Engine) EvaluateRules(ctx *schemas.BifrostContext, routingCtx *EvaluationContext, ruleSource ScopedRuleSource, logEngineName string) (*Decision, error) {
	if routingCtx == nil {
		return nil, fmt.Errorf("routing context cannot be nil")
	}
	if ruleSource == nil {
		return nil, fmt.Errorf("rule source cannot be nil")
	}
	if logEngineName == "" {
		logEngineName = schemas.RoutingEngineRoutingRule
	}

	re.logger.Debug("[Engine] Starting %s evaluation for provider=%s, model=%s", logEngineName, routingCtx.Provider, routingCtx.Model)

	currentProvider := routingCtx.Provider
	currentModel := routingCtx.Model
	visitedRuleIDs := map[string]struct{}{}
	scopeChain := buildScopeChain(routingCtx.Scope)

	rulesPerScope := make(map[ScopeLevel][]Rule, len(scopeChain))
	for _, scope := range scopeChain {
		rules := ruleSource.GetScopedRules(ctx, scope.ScopeName, scope.ScopeID)
		if len(rules) == 0 {
			continue
		}
		re.logger.Debug("[Engine] Loaded %d rules for scope=%s, scopeID=%s", len(rules), scope.ScopeName, scope.ScopeID)
		rulesPerScope[scope] = rules
	}

	if len(rulesPerScope) == 0 {
		re.logger.Debug("[Engine] No rules found for any scope (%s), skipping evaluation", logEngineName)
		return nil, nil
	}

	ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelInfo,
		fmt.Sprintf("Evaluating %s for model=%s, provider=%s, requestType=%s", logEngineName, routingCtx.Model, routingCtx.Provider, routingCtx.RequestType))
	ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelInfo, fmt.Sprintf("Scope chain: %v", scopeChainToStrings(scopeChain)))

	var finalDecision *Decision
	var modelOverridden bool
	var complexityResult *complexity.ComplexityResult
	ComputeComplexity := routingCtx.ComputeComplexity
	var effortComputed bool
	var effortValue string
	ComputeEffort := routingCtx.ComputeEffort
	var lastUserMsgComputed bool
	var lastUserMsgValue string
	ComputeLastUserMessage := routingCtx.ComputeLastUserMessage
	var totalTokensComputed bool
	var totalTokensAvailable bool
	var totalTokensValue int64
	ComputeTotalTokens := routingCtx.ComputeTotalTokens
	var bodyComputed bool
	var bodyValue map[string]any
	ComputeBody := routingCtx.ComputeBody
	var sysPromptComputed bool
	var sysPromptValue string
	ComputeSystemPrompt := routingCtx.ComputeSystemPrompt
	var agentComputed bool
	var agentValue string
	ComputeAgent := routingCtx.ComputeAgent

	for chainStep := 0; ; chainStep++ {
		maxDepth := *re.chainMaxDepth
		if chainStep >= maxDepth {
			re.logger.Warn("[Engine] Rule chain (%s) exceeded max depth (%d), stopping", logEngineName, maxDepth)
			ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelWarn, fmt.Sprintf("Chain exceeded max depth (%d) at step %d, stopping. Final resolved: provider=%s, model=%s", maxDepth, chainStep, currentProvider, currentModel))
			break
		}

		if chainStep > 0 {
			ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelInfo, fmt.Sprintf("Chain step %d: re-evaluating with provider=%s, model=%s", chainStep, currentProvider, currentModel))
		}

		iterCtx := *routingCtx
		iterCtx.Provider = currentProvider
		iterCtx.Model = currentModel
		if re.governance != nil {
			iterCtx.BudgetAndRateLimitStatus = re.governance.GetBudgetAndRateLimitStatus(ctx, currentProvider, currentModel, nil, nil, nil)
		} else if iterCtx.BudgetAndRateLimitStatus == nil {
			iterCtx.BudgetAndRateLimitStatus = &governance.BudgetAndRateLimitStatus{}
		}

		variables, err := extractRoutingVariables(&iterCtx)
		if err != nil {
			re.logger.Error("[Engine] Failed to extract routing variables: %v", err)
			ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelError, fmt.Sprintf("Failed to extract routing variables: %v", err))
			return nil, fmt.Errorf("failed to extract routing variables: %w", err)
		}
		if complexityResult != nil {
			variables["complexity_tier"] = complexityResult.Tier
		}
		if effortComputed {
			variables["effort"] = effortValue
		}
		if lastUserMsgComputed {
			variables["last_user_message"] = lastUserMsgValue
		}
		if totalTokensComputed && totalTokensAvailable {
			variables["total_tokens"] = totalTokensValue
		}
		if bodyComputed {
			variables["body"] = bodyValue
		}
		if sysPromptComputed {
			variables["system_prompt"] = sysPromptValue
		}
		if agentComputed {
			variables["agent"] = agentValue
		}

		re.logger.Debug("[Engine] Chain Step: %d", chainStep)

		var stepDecision *Decision
		var matchedRule *Rule
		var matchedTargetWeight float64

	outerLoop:
		for _, scope := range scopeChain {
			rules, ok := rulesPerScope[scope]
			if !ok {
				continue
			}
			re.logger.Debug("[Engine] Evaluating scope=%s, scopeID=%s, ruleCount=%d", scope.ScopeName, scope.ScopeID, len(rules))

			ruleNames := make([]string, 0, len(rules))
			for _, r := range rules {
				ruleNames = append(ruleNames, r.Name)
			}

			ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelInfo, fmt.Sprintf("Evaluating scope %s: %d rules [%s]", scope.ScopeName, len(rules), strings.Join(ruleNames, ", ")))

			for i := range rules {
				rule := rules[i]
				if _, fired := visitedRuleIDs[rule.ID]; fired {
					re.logger.Debug("[Engine] Skipping rule %s (already fired this chain)", rule.Name)
					ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelInfo, fmt.Sprintf("Rule '%s' skipped: already fired in this chain", rule.Name))
					continue
				}
				re.logger.Debug("[Engine] Evaluating rule: name=%s, expression=%s", rule.Name, rule.CelExpression)

				referencesComplexity := celExpressionReferencesIdentifier(rule.CelExpression, "complexity_tier")
				referencesEffort := celExpressionReferencesIdentifier(rule.CelExpression, "effort")
				referencesLastUserMsg := celExpressionReferencesIdentifier(rule.CelExpression, "last_user_message")
				referencesTotalTokens := celExpressionReferencesIdentifier(rule.CelExpression, "total_tokens")
				referencesBody := celExpressionReferencesIdentifier(rule.CelExpression, "body")
				referencesSysPrompt := celExpressionReferencesIdentifier(rule.CelExpression, "system_prompt")
				referencesAgent := celExpressionReferencesIdentifier(rule.CelExpression, "agent")

				program, err := ruleSource.GetProgram(ctx, rule)
				if err != nil {
					re.logger.Warn("[Engine] Failed to compile rule %s: %v", rule.Name, err)
					ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelError, fmt.Sprintf("Rule '%s' skipped: compile error: %v", rule.Name, err))
					continue
				}

				uncomputedLazyUnknowns := func(targetIdent string) []string {
					var idents []string
					if (referencesBody && !bodyComputed) || targetIdent == "body" {
						idents = append(idents, "body")
					}
					if (referencesSysPrompt && !sysPromptComputed) || targetIdent == "system_prompt" {
						idents = append(idents, "system_prompt")
					}
					if (referencesAgent && !agentComputed) || targetIdent == "agent" {
						idents = append(idents, "agent")
					}
					if (referencesEffort && !effortComputed) || targetIdent == "effort" {
						idents = append(idents, "effort")
					}
					if (referencesLastUserMsg && !lastUserMsgComputed) || targetIdent == "last_user_message" {
						idents = append(idents, "last_user_message")
					}
					if (referencesComplexity && complexityResult == nil) || targetIdent == "complexity_tier" {
						idents = append(idents, "complexity_tier")
					}
					if (referencesTotalTokens && (!totalTokensComputed || !totalTokensAvailable)) || targetIdent == "total_tokens" {
						idents = append(idents, "total_tokens")
					}
					return idents
				}

				if !bodyComputed && ComputeBody != nil && referencesBody && celOutcomeDependsOn(program, variables, uncomputedLazyUnknowns("body")...) {
					bodyValue = ComputeBody()
					if bodyValue == nil {
						bodyValue = map[string]any{}
					}
					bodyComputed = true
					ComputeBody = nil
					variables["body"] = bodyValue
				}
				if !sysPromptComputed && ComputeSystemPrompt != nil && referencesSysPrompt && celOutcomeDependsOn(program, variables, uncomputedLazyUnknowns("system_prompt")...) {
					sysPromptValue = ComputeSystemPrompt()
					sysPromptComputed = true
					ComputeSystemPrompt = nil
					variables["system_prompt"] = sysPromptValue
				}
				if !agentComputed && ComputeAgent != nil && referencesAgent && celOutcomeDependsOn(program, variables, uncomputedLazyUnknowns("agent")...) {
					agentValue = ComputeAgent()
					agentComputed = true
					ComputeAgent = nil
					variables["agent"] = agentValue
				}

				// Lazy effort: extract only when the rule's outcome depends on effort and it hasn't been computed yet.
				if !effortComputed && ComputeEffort != nil && referencesEffort && celOutcomeDependsOn(program, variables, uncomputedLazyUnknowns("effort")...) {
					effortValue = ComputeEffort()
					effortComputed = true
					ComputeEffort = nil // compute at most once
					variables["effort"] = effortValue
				}

				// Lazy last_user_message: extract only when the rule's outcome depends on last_user_message and it hasn't been computed yet.
				if !lastUserMsgComputed && ComputeLastUserMessage != nil && referencesLastUserMsg && celOutcomeDependsOn(program, variables, uncomputedLazyUnknowns("last_user_message")...) {
					lastUserMsgValue = ComputeLastUserMessage()
					lastUserMsgComputed = true
					ComputeLastUserMessage = nil // compute at most once
					variables["last_user_message"] = lastUserMsgValue
				}

				// Lazy complexity: compute only when the rule's outcome depends on complexity and it hasn't been computed yet
				if complexityResult == nil && ComputeComplexity != nil && referencesComplexity && celOutcomeDependsOn(program, variables, uncomputedLazyUnknowns("complexity_tier")...) {
					complexityResult = ComputeComplexity()
					ComputeComplexity = nil // compute at most once
					if complexityResult != nil {
						variables["complexity_tier"] = complexityResult.Tier
					}
				}

				// Lazy total_tokens: compute only when the rule's outcome depends on total_tokens and it hasn't been computed yet.
				if !totalTokensComputed && ComputeTotalTokens != nil && referencesTotalTokens && celOutcomeDependsOn(program, variables, uncomputedLazyUnknowns("total_tokens")...) {
					totalTokensValue, totalTokensAvailable = ComputeTotalTokens(currentProvider, currentModel)
					totalTokensComputed = true
					ComputeTotalTokens = nil // compute at most once
					if totalTokensAvailable {
						variables["total_tokens"] = totalTokensValue
					}
				}

				var unknowns []*cel.AttributePatternType
				if referencesComplexity && complexityResult == nil {
					unknowns = append(unknowns, cel.AttributePattern("complexity_tier"))
				}
				if referencesTotalTokens && !totalTokensAvailable {
					unknowns = append(unknowns, cel.AttributePattern("total_tokens"))
				}

				matched, err := evaluateCELExpression(program, variables, unknowns...)
				if err != nil {
					re.logger.Warn("[Engine] Failed to evaluate rule %s: %v", rule.Name, err)
					ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelError, fmt.Sprintf("Rule '%s' skipped: eval error: %v", rule.Name, err))
					continue
				}

				re.logger.Debug("[Engine] Rule %s evaluation result: matched=%v", rule.Name, matched)

				if !matched {
					ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelInfo,
						fmt.Sprintf("Rule '%s' [%s] → no match (%s)", rule.Name, rule.CelExpression, buildNoMatchContext(rule.CelExpression, variables)))
					continue
				}

				selectedTarget, strategyFallbacks, ok := selectRuleTarget(rule, routingCtx)
				if !ok {
					re.logger.Debug("[Engine] Rule %s matched but has no valid targets (empty list or all-negative weights), skipping — note: all-zero weights use uniform selection and would not reach here", rule.Name)
					ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelError, fmt.Sprintf("Rule '%s' [%s] → matched but no valid targets (empty or all-negative weights), skipping", rule.Name, rule.CelExpression))
					continue
				}

				provider := string(currentProvider)
				if selectedTarget.Provider != nil && *selectedTarget.Provider != "" {
					provider = *selectedTarget.Provider
				}

				model := currentModel
				stepModelOverridden := false
				if selectedTarget.Model != nil && *selectedTarget.Model != "" {
					model = *selectedTarget.Model
					stepModelOverridden = true
				}
				modelOverridden = modelOverridden || stepModelOverridden

				keyID := ""
				if selectedTarget.KeyID != nil {
					keyID = strings.TrimSpace(*selectedTarget.KeyID)
				}

				// Inherit currentProvider for any strategy-generated fallback that omitted Provider,
				// and deduplicate exact (Provider, effectiveModel, KeyID) routes against the primary
				// target and earlier fallbacks so an already-failed route/key is not retried redundantly.
				seenRoutes := make(map[string]struct{}, 1+len(strategyFallbacks)+len(rule.Fallbacks))
				routeKey := func(prov, mdl, kid string) string {
					return prov + "\x00" + mdl + "\x00" + kid
				}
				seenRoutes[routeKey(strings.TrimSpace(provider), strings.TrimSpace(model), keyID)] = struct{}{}

				combinedFallbacks := make([]configstoreTables.RoutingFallback, 0, len(strategyFallbacks)+len(rule.Fallbacks))
				appendDedupedFallback := func(fb configstoreTables.RoutingFallback, inheritProvider bool) {
					resolved := fb.Resolved()
					fbProv := strings.TrimSpace(string(resolved.Provider))
					if inheritProvider && fbProv == "" {
						fbProv = strings.TrimSpace(string(currentProvider))
						fb.Provider = schemas.ModelProvider(fbProv)
					}
					fbModel := strings.TrimSpace(resolved.Model)
					if fbModel == "" {
						fbModel = strings.TrimSpace(currentModel)
					}
					fbKeyID := strings.TrimSpace(resolved.KeyID)
					if fbProv != "" {
						rk := routeKey(fbProv, fbModel, fbKeyID)
						if _, dup := seenRoutes[rk]; dup {
							return
						}
						seenRoutes[rk] = struct{}{}
					}
					combinedFallbacks = append(combinedFallbacks, fb)
				}
				for _, fb := range strategyFallbacks {
					appendDedupedFallback(fb, true)
				}
				for _, fb := range rule.Fallbacks {
					appendDedupedFallback(fb, false)
				}

				stepDecision = &Decision{
					Provider:        provider,
					Model:           model,
					FallbackModel:   currentModel,
					ModelOverridden: modelOverridden,
					KeyID:           keyID,
					Fallbacks:       combinedFallbacks,
					TTFTTimeout:     targetTTFTTimeout(selectedTarget.TableRoutingTarget),
					MatchedRuleID:   rule.ID,
					MatchedRuleName: rule.Name,
				}
				matchedRule = &rule
				matchedTargetWeight = selectedTarget.Weight
				break outerLoop
			}
		}

		// TERMINATION 1: No rule matched this iteration.
		if stepDecision == nil {
			break
		}

		// Accumulate: last match wins for all fields.
		finalDecision = stepDecision
		if logEngineName != schemas.RoutingEngineProxyRule {
			ctx.SetValue(schemas.BifrostContextKeyGovernanceRoutingRuleID, stepDecision.MatchedRuleID)
			ctx.SetValue(schemas.BifrostContextKeyGovernanceRoutingRuleName, stepDecision.MatchedRuleName)
		}

		ttftSuffix := ""
		if stepDecision.TTFTTimeout > 0 {
			ttftSuffix = fmt.Sprintf(", ttft_timeout=%s", stepDecision.TTFTTimeout)
		}
		chainSuffix := ""
		if matchedRule.ChainRule {
			chainSuffix = " [chain_rule=true, continuing]"
		}
		re.logger.Debug("[Engine] Rule matched! Selected target (weight=%.2f): provider=%s, model=%s, fallbacks=%v%s", matchedTargetWeight, stepDecision.Provider, stepDecision.Model, configstoreTables.RoutingFallbackStrings(stepDecision.Fallbacks), chainSuffix)
		ctx.AppendRoutingEngineLog(logEngineName, schemas.LogLevelInfo, fmt.Sprintf("Rule '%s' [%s] → matched, selected target (weight=%.2f): provider=%s, model=%s, fallbacks=%v%s%s", matchedRule.Name, matchedRule.CelExpression, matchedTargetWeight, stepDecision.Provider, stepDecision.Model, configstoreTables.RoutingFallbackStrings(stepDecision.Fallbacks), ttftSuffix, chainSuffix))

		// TERMINATION 2: Rule is terminal (chain_rule=false, the default).
		if !matchedRule.ChainRule {
			break
		}

		// Mark this chain-rule as fired; it will be skipped in all subsequent chain steps.
		visitedRuleIDs[matchedRule.ID] = struct{}{}

		// Advance context for next chain iteration.
		currentProvider = schemas.ModelProvider(stepDecision.Provider)
		currentModel = stepDecision.Model
	}

	if finalDecision == nil {
		re.logger.Debug("[Engine] No %s rule matched, using default routing", logEngineName)
	}
	return finalDecision, nil
}

func selectRuleTarget(rule Rule, routingCtx *EvaluationContext) (RuleTarget, []configstoreTables.RoutingFallback, bool) {
	if len(rule.Targets) == 0 {
		return RuleTarget{}, nil, false
	}
	switch {
	case rule.Strategy == "group_adaptive":
		if routingCtx.GroupAdaptiveTargetSelector != nil {
			if picked, fallbacks, ok := routingCtx.GroupAdaptiveTargetSelector(rule.ID, ruleTargetsToRoutingTargets(rule.Targets)); ok {
				pickedKeyID := ""
				if picked.KeyID != nil {
					pickedKeyID = strings.TrimSpace(*picked.KeyID)
				}
				strategyFallbacks := make([]configstoreTables.RoutingFallback, 0, len(fallbacks))
				for _, fbStr := range fallbacks {
					fbProvider, fbModel := schemas.ParseModelString(fbStr, "")
					fb := configstoreTables.RoutingFallback{
						Fallback: schemas.Fallback{Provider: fbProvider, Model: fbModel},
					}
					// Preserve KeyID from matching target rows. When the selected card is keyed
					// (or multiple cards share the same model), prefer matches with the selected card's KeyID.
					var matchedKeyID string
					matches := 0
					for _, t := range rule.Targets {
						tProv := ""
						if t.Provider != nil {
							tProv = *t.Provider
						}
						tModel := ""
						if t.Model != nil {
							tModel = *t.Model
						}
						tKeyID := ""
						if t.KeyID != nil {
							tKeyID = strings.TrimSpace(*t.KeyID)
						}
						if tProv == string(fbProvider) && tModel == fbModel && (pickedKeyID == "" || tKeyID == pickedKeyID) {
							matches++
							matchedKeyID = tKeyID
						}
					}
					if pickedKeyID != "" && matches > 0 {
						fb.KeyID = pickedKeyID
					} else if matches == 1 && matchedKeyID != "" {
						fb.KeyID = matchedKeyID
					}
					strategyFallbacks = append(strategyFallbacks, fb)
				}
				return matchSelectedRuleTarget(rule.Targets, picked), strategyFallbacks, true
			}
		}
		return degradeGroupAdaptiveTarget(rule.Targets)
	case rule.Strategy == "adaptive":
		if routingCtx.AdaptiveTargetSelector != nil {
			if picked, ok := routingCtx.AdaptiveTargetSelector(ruleTargetsToRoutingTargets(rule.Targets)); ok {
				return matchSelectedRuleTarget(rule.Targets, picked), nil, true
			}
		}
		picked, ok := pickWeighted(rule.Targets, func(t RuleTarget) float64 { return t.Weight })
		return picked, nil, ok
	case rule.Strategy == "priority":
		return selectPriorityRuleTarget(rule.Targets)
	default:
		picked, ok := pickWeighted(rule.Targets, func(t RuleTarget) float64 { return t.Weight })
		return picked, nil, ok
	}
}

// degradeGroupAdaptiveTarget falls back to weighted provider-card selection and priority-ordered
// in-card fallbacks when adaptive routing is disabled or returns no selection.
func degradeGroupAdaptiveTarget(targets []RuleTarget) (RuleTarget, []configstoreTables.RoutingFallback, bool) {
	if len(targets) == 0 {
		return RuleTarget{}, nil, false
	}
	type targetGroup struct {
		key     string
		weight  float64
		targets []RuleTarget
	}
	groupIndex := make(map[string]int)
	groups := make([]targetGroup, 0)
	for _, t := range targets {
		prov := ""
		if t.Provider != nil {
			prov = *t.Provider
		}
		keyID := ""
		if t.KeyID != nil {
			keyID = strings.TrimSpace(*t.KeyID)
		}
		gKey := prov + "|" + keyID
		if idx, exists := groupIndex[gKey]; exists {
			groups[idx].targets = append(groups[idx].targets, t)
		} else {
			groupIndex[gKey] = len(groups)
			groups = append(groups, targetGroup{
				key:     gKey,
				weight:  t.Weight,
				targets: []RuleTarget{t},
			})
		}
	}
	chosen, ok := pickWeighted(groups, func(g targetGroup) float64 { return g.weight })
	if !ok {
		return RuleTarget{}, nil, false
	}
	return selectPriorityRuleTarget(chosen.targets)
}

func ruleTargetsToRoutingTargets(targets []RuleTarget) []configstoreTables.TableRoutingTarget {
	out := make([]configstoreTables.TableRoutingTarget, len(targets))
	for i := range targets {
		out[i] = targets[i].TableRoutingTarget
	}
	return out
}

func matchSelectedRuleTarget(candidates []RuleTarget, picked configstoreTables.TableRoutingTarget) RuleTarget {
	derefStr := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	for _, c := range candidates {
		if derefStr(c.Provider) == derefStr(picked.Provider) &&
			derefStr(c.Model) == derefStr(picked.Model) &&
			derefStr(c.KeyID) == derefStr(picked.KeyID) {
			return c
		}
	}
	return RuleTarget{TableRoutingTarget: picked}
}

// selectPriorityRuleTarget stably sorts targets by priority ascending (lower integer = higher
// precedence), returning the highest-priority target as primary and remaining targets in ascending
// priority order as structured fallbacks (preserving KeyID pins).
func selectPriorityRuleTarget(targets []RuleTarget) (RuleTarget, []configstoreTables.RoutingFallback, bool) {
	if len(targets) == 0 {
		return RuleTarget{}, nil, false
	}
	targetPriority := func(t RuleTarget) int {
		if t.Priority != nil {
			return *t.Priority
		}
		if t.Weight >= 1 && t.Weight == math.Trunc(t.Weight) {
			return int(t.Weight)
		}
		return math.MaxInt32
	}
	if len(targets) == 1 {
		return targets[0], nil, true
	}

	sorted := make([]RuleTarget, len(targets))
	copy(sorted, targets)
	sort.SliceStable(sorted, func(i, j int) bool {
		return targetPriority(sorted[i]) < targetPriority(sorted[j])
	})

	fallbacks := make([]configstoreTables.RoutingFallback, 0, len(sorted)-1)
	for _, t := range sorted[1:] {
		var prov string
		if t.Provider != nil {
			prov = strings.TrimSpace(*t.Provider)
		}
		var mdl string
		if t.Model != nil {
			mdl = strings.TrimSpace(*t.Model)
		}
		var keyID string
		if t.KeyID != nil {
			keyID = strings.TrimSpace(*t.KeyID)
		}
		fallbacks = append(fallbacks, configstoreTables.RoutingFallback{
			Fallback: schemas.Fallback{
				Provider: schemas.ModelProvider(prov),
				Model:    mdl,
				KeyID:    keyID,
			},
		})
	}
	return sorted[0], fallbacks, true
}

// selectWeightedTarget picks one routing rule target by weight; see pickWeighted.
func selectWeightedTarget(targets []configstoreTables.TableRoutingTarget) (configstoreTables.TableRoutingTarget, bool) {
	return pickWeighted(targets, func(t configstoreTables.TableRoutingTarget) float64 { return t.Weight })
}

// pickWeighted picks one target from the slice using weighted random selection.
// Each target's weight contributes proportionally to its probability of being chosen.
// Weights do not need to be normalised to 100; the function normalises internally.
// Returns ok=false only when len(targets)==0 or all targets have negative weights (filtered out).
// When all valid targets have weight==0 the function falls back to uniform random selection
// and still returns ok=true, so zero-weight targets are valid and handled.
func pickWeighted[T any](targets []T, weight func(T) float64) (T, bool) {
	var zero T
	if len(targets) == 0 {
		return zero, false
	}

	// Filter out negative weights as a precaution against malformed DB data.
	// Negative weights are blocked at write time by validateRoutingTargets, but
	// we guard here defensively so a bad row cannot corrupt the cumulative range.
	valid := make([]T, 0, len(targets))
	for _, t := range targets {
		if weight(t) >= 0 {
			valid = append(valid, t)
		}
	}
	if len(valid) == 0 {
		return zero, false
	}

	total := 0.0
	for _, t := range valid {
		total += weight(t)
	}

	// All weights are 0 — select uniformly at random among valid targets.
	if total == 0 {
		return valid[rand.IntN(len(valid))], true
	}

	if len(valid) == 1 {
		return valid[0], true
	}

	r := rand.Float64() * total
	cumulative := 0.0
	for _, t := range valid {
		cumulative += weight(t)
		if r < cumulative {
			return t, true
		}
	}
	return valid[len(valid)-1], true
}

// selectPriorityTarget picks the target with the lowest priority number (highest precedence).
// Used by the "priority" strategy: the dedicated Priority field carries an integer priority
// (≥ 1) and selection is fully deterministic — no randomness. For backwards compatibility
// with rows stored before the dedicated field existed (priority encoded in Weight), a
// target with nil Priority falls back to int(Weight) when Weight is a positive integer,
// and sorts last otherwise. Ties are broken by declaration order (the first target with
// the lowest priority wins).
// Returns ok=false only when len(targets)==0.
func selectPriorityTarget(targets []configstoreTables.TableRoutingTarget) (configstoreTables.TableRoutingTarget, bool) {
	if len(targets) == 0 {
		return configstoreTables.TableRoutingTarget{}, false
	}
	targetPriority := func(t configstoreTables.TableRoutingTarget) int {
		if t.Priority != nil {
			return *t.Priority
		}
		// Legacy rows: priority rank was stored in Weight. Weight values below 1
		// (or fractional) can never be a legacy rank — deprioritize them so a
		// mixed old/new rule still resolves to a proper rank-1 target.
		if t.Weight >= 1 && t.Weight == math.Trunc(t.Weight) {
			return int(t.Weight)
		}
		return math.MaxInt32
	}

	best := targets[0]
	bestPriority := targetPriority(best)
	for _, t := range targets[1:] {
		if p := targetPriority(t); p < bestPriority {
			best = t
			bestPriority = p
		}
	}
	return best, true
}

// buildScopeChain orders the scopes a request matches rules at, most specific first:
// VirtualKey > User > Team > Customer > Global. First match within an iteration wins.
//
// A request attributed to several teams matches at each of them: the primary team (TeamID) first, then
// the rest of TeamIDs in order, so a rule for any of the request's teams is eligible and the winner
// is deterministic. Customers are walked the same way: CustomerID first, then the rest of CustomerIDs.
//
// A scope is present when the request has an identifier for it, and every identifier arrives the same
// way: the user level is independent of the others, so a session-authenticated request carrying no
// credential still matches user-scoped rules.
func buildScopeChain(scope GovernanceScope) []ScopeLevel {
	var chain []ScopeLevel
	appendScope := func(name, id string) {
		if id == "" {
			return
		}
		chain = append(chain, ScopeLevel{ScopeName: name, ScopeID: id})
	}

	appendScope("virtual_key", scope.VirtualKeyID)
	appendScope("user", scope.UserID)
	appendScope("team", scope.TeamID)
	for _, id := range scope.TeamIDs {
		if id == scope.TeamID {
			continue
		}
		appendScope("team", id)
	}
	appendScope("customer", scope.CustomerID)
	for _, id := range scope.CustomerIDs {
		if id == scope.CustomerID {
			continue
		}
		appendScope("customer", id)
	}

	// Global level (lowest precedence), and the only one every request matches at.
	return append(chain, ScopeLevel{ScopeName: "global", ScopeID: ""})
}

// celOutcomeDependsOn reports whether the program's result is undecided with identifiers
// marked unknown, so an expensive variable is only computed when the rule needs it
// (e.g. model == "x" && complexity_tier == "SIMPLE" is already false for other models).
// Evaluation errors report true, keeping the compute-then-evaluate path unchanged.
func celOutcomeDependsOn(program cel.Program, variables map[string]any, identifiers ...string) bool {
	if len(identifiers) == 0 {
		return false
	}
	patterns := make([]*cel.AttributePatternType, 0, len(identifiers))
	for _, identifier := range identifiers {
		if identifier != "" {
			patterns = append(patterns, cel.AttributePattern(identifier))
		}
	}
	if len(patterns) == 0 {
		return false
	}
	partial, err := cel.PartialVars(variables, patterns...)
	if err != nil {
		return true
	}
	out, _, err := program.Eval(partial)
	return err != nil || types.IsUnknown(out)
}

// evaluateCELExpression evaluates a compiled CEL program with given variables
func evaluateCELExpression(program cel.Program, variables map[string]any, unknowns ...*cel.AttributePatternType) (bool, error) {
	if program == nil {
		return false, fmt.Errorf("CEL program is nil")
	}

	activation := any(variables)
	if len(unknowns) > 0 {
		partial, err := cel.PartialVars(variables, unknowns...)
		if err != nil {
			return false, fmt.Errorf("CEL partial activation error: %w", err)
		}
		activation = partial
	}

	// Evaluate the program
	out, _, err := program.Eval(activation)
	if err != nil {
		// Gracefully handle "no such key" errors - when a header/param is missing, treat as non-match
		if strings.Contains(err.Error(), "no such key") {
			return false, nil
		}
		return false, fmt.Errorf("CEL evaluation error: %w", err)
	}

	// Unknown means the expression depends on a value that is unavailable for
	// this request. For routing safety, treat it as a no-match rather than
	// allowing sentinels like complexity_tier == "" to leak into product logic.
	if types.IsUnknown(out) {
		return false, nil
	}

	// Convert result to boolean
	matched, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("CEL expression did not return boolean, got: %T", out.Value())
	}

	return matched, nil
}

// extractRoutingVariables builds a map of CEL variables from routing context
// This map is used to evaluate CEL expressions in routing rules
func extractRoutingVariables(ctx *EvaluationContext) (map[string]interface{}, error) {
	if ctx == nil {
		return nil, fmt.Errorf("routing context cannot be nil")
	}

	variables := make(map[string]interface{})

	// Basic request context
	variables["model"] = ctx.Model
	variables["provider"] = string(ctx.Provider)
	variables["request_type"] = ctx.RequestType // Request type as-is; streaming variants keep their "_stream" suffix (e.g., "chat_completion_stream")

	// Headers and params - normalize headers to lowercase keys for case-insensitive CEL matching
	// This allows CEL expressions like headers["content-type"] to work regardless of how the header was sent
	normalizedHeaders := make(map[string]string)
	if ctx.Headers != nil {
		for k, v := range ctx.Headers {
			// Store with lowercase key for case-insensitive matching in CEL
			normalizedHeaders[strings.ToLower(k)] = v
		}
	}
	variables["headers"] = normalizedHeaders

	// Normalize query params to lowercase keys for case-insensitive CEL matching
	normalizedParams := make(map[string]string)
	if ctx.QueryParams != nil {
		for k, v := range ctx.QueryParams {
			normalizedParams[strings.ToLower(k)] = v
		}
	}
	variables["params"] = normalizedParams

	// Who the request is governed as. Absent scopes are the empty string, which is what a rule comparing
	// against one has always seen: the branching this replaced existed only to reach through a
	// credential row for the same six values.
	variables["virtual_key_id"] = ctx.Scope.VirtualKeyID
	variables["virtual_key_name"] = ctx.Scope.VirtualKeyName
	variables["user_id"] = ctx.Scope.UserID
	variables["team_id"] = ctx.Scope.TeamID
	variables["team_name"] = ctx.Scope.TeamName
	variables["customer_id"] = ctx.Scope.CustomerID
	variables["customer_name"] = ctx.Scope.CustomerName

	// Populate budget and rate limit variables for current provider/model combination
	if ctx.BudgetAndRateLimitStatus != nil {
		variables["budget_used"] = ctx.BudgetAndRateLimitStatus.BudgetPercentUsed
		variables["tokens_used"] = ctx.BudgetAndRateLimitStatus.RateLimitTokenPercentUsed
		variables["request"] = ctx.BudgetAndRateLimitStatus.RateLimitRequestPercentUsed
	} else {
		// No budget/rate limit configured, provide 0 values
		variables["budget_used"] = 0.0
		variables["tokens_used"] = 0.0
		variables["request"] = 0.0
	}

	// Placeholder only: EvaluateRoutingRules fills these lazily when a rule
	// actually references them. If complexity_tier or total_tokens is unavailable,
	// it is evaluated as a CEL unknown so negative predicates do not accidentally match.
	variables["complexity_tier"] = ""
	variables["effort"] = ""
	variables["total_tokens"] = int64(0)
	variables["last_user_message"] = ""
	variables["path"] = ctx.Path
	variables["method"] = ctx.Method
	variables["body"] = map[string]any{}
	variables["system_prompt"] = ""
	variables["agent"] = ""

	return variables, nil
}

// scopeChainToStrings converts a scope chain to a string representation for logging
func scopeChainToStrings(chain []ScopeLevel) []string {
	scopes := make([]string, 0, len(chain))
	for _, scope := range chain {
		if scope.ScopeID == "" {
			scopes = append(scopes, scope.ScopeName)
		} else {
			scopes = append(scopes, fmt.Sprintf("%s(%s)", scope.ScopeName, scope.ScopeID))
		}
	}
	return scopes
}

// buildNoMatchContext builds a compact debug string of scalar variables plus
// only the headers/params keys actually referenced in the CEL expression.
func buildNoMatchContext(expr string, variables map[string]any) string {
	parts := []string{
		fmt.Sprintf("model=%q", variables["model"]),
		fmt.Sprintf("provider=%q", variables["provider"]),
		fmt.Sprintf("request_type=%q", variables["request_type"]),
		fmt.Sprintf("budget_used=%.1f%%", variables["budget_used"]),
		fmt.Sprintf("tokens_used=%.1f%%", variables["tokens_used"]),
		fmt.Sprintf("request=%.1f%%", variables["request"]),
	}
	for _, mapName := range []string{"headers", "params"} {
		keys := extractMapKeysFromCEL(expr, mapName)
		if len(keys) == 0 {
			continue
		}
		if m, ok := variables[mapName].(map[string]string); ok {
			kvs := make([]string, 0, len(keys))
			for _, k := range keys {
				if _, exists := m[k]; exists {
					kvs = append(kvs, k+"=<present>")
				} else {
					kvs = append(kvs, k+"=<missing>")
				}
			}
			parts = append(parts, mapName+"("+strings.Join(kvs, ", ")+")")
		}
	}
	return strings.Join(parts, ", ")
}

// celMapKeyRegexCache caches one *regexp.Regexp per mapName to avoid
// recompiling on every call. Lazy and concurrent-safe via sync.Map's
// LoadOrStore atomicity; benign duplicate compiles on first concurrent miss.
var celMapKeyRegexCache sync.Map // map[string]*regexp.Regexp

// extractMapKeysFromCEL extracts unique map access keys for mapName from a CEL expression.
// Handles mapName["key"], mapName['key'], and mapName.key patterns.
func extractMapKeysFromCEL(expr, mapName string) []string {
	v, ok := celMapKeyRegexCache.Load(mapName)
	if !ok {
		quoted := regexp.QuoteMeta(mapName)
		compiled := regexp.MustCompile(quoted + `\["([^"]+)"\]|` + quoted + `\['([^']+)'\]|` + quoted + `\.([a-zA-Z_][a-zA-Z0-9_]*)`)
		v, _ = celMapKeyRegexCache.LoadOrStore(mapName, compiled)
	}
	re := v.(*regexp.Regexp)
	seen := map[string]struct{}{}
	var keys []string
	for _, m := range re.FindAllStringSubmatch(expr, -1) {
		for _, cap := range m[1:] {
			if cap != "" {
				if _, dup := seen[cap]; !dup {
					seen[cap] = struct{}{}
					keys = append(keys, cap)
				}
				break
			}
		}
	}
	return keys
}

var (
	routingValidationEnv     *cel.Env
	routingValidationEnvErr  error
	routingValidationEnvOnce sync.Once
	proxyValidationEnv       *cel.Env
	proxyValidationEnvErr    error
	proxyValidationEnvOnce   sync.Once
)

// CELOptions configures optional variable declarations when building a CEL environment.
type CELOptions struct {
	IncludeProxyFields bool
}

// ValidateCELExpression compiles a routing CEL expression against the routing
// environment and returns an error describing any syntax or type problem. An empty (or
// whitespace-only) expression is treated as match-all ("true") and is considered valid.
func ValidateCELExpression(expr string) error {
	if strings.TrimSpace(expr) == "" {
		return nil
	}

	routingValidationEnvOnce.Do(func() {
		routingValidationEnv, routingValidationEnvErr = createCELEnvironment()
	})
	if routingValidationEnvErr != nil {
		return fmt.Errorf("failed to initialize CEL environment: %w", routingValidationEnvErr)
	}

	// Match the normalization and format check applied at evaluation time.
	normalized := routing.NormalizeMapKeysInCEL(expr)
	if err := routing.ValidateCELExpression(normalized); err != nil {
		return err
	}

	if _, issues := routingValidationEnv.Compile(normalized); issues != nil && issues.Err() != nil {
		return fmt.Errorf("CEL compile error: %s", issues.Err().Error())
	}
	return nil
}

// ValidateProxyCELExpression compiles a proxy-rule CEL expression against the proxy CEL
// environment (including system_prompt, agent, path, method, body) and requires a non-empty
// boolean-returning expression.
func ValidateProxyCELExpression(expr string) error {
	if strings.TrimSpace(expr) == "" {
		return fmt.Errorf("CEL expression cannot be empty")
	}

	proxyValidationEnvOnce.Do(func() {
		proxyValidationEnv, proxyValidationEnvErr = CreateCELEnvironment(CELOptions{IncludeProxyFields: true})
	})
	if proxyValidationEnvErr != nil {
		return fmt.Errorf("failed to initialize proxy CEL environment: %w", proxyValidationEnvErr)
	}

	normalized := routing.NormalizeMapKeysInCEL(expr)
	if err := routing.ValidateCELExpression(normalized); err != nil {
		return err
	}

	ast, issues := proxyValidationEnv.Compile(normalized)
	if issues != nil && issues.Err() != nil {
		return fmt.Errorf("CEL compile error: %s", issues.Err().Error())
	}
	if ast.OutputType() != cel.BoolType {
		return fmt.Errorf("CEL expression must evaluate to bool, got %s", ast.OutputType().String())
	}
	return nil
}

// createCELEnvironment creates a standard routing CEL environment.
func createCELEnvironment() (*cel.Env, error) {
	return CreateCELEnvironment(CELOptions{})
}

// CreateCELEnvironment creates a CEL environment for routing or proxy rules.
func CreateCELEnvironment(opts CELOptions) (*cel.Env, error) {
	envOpts := []cel.EnvOption{
		// Basic request context
		cel.Variable("model", cel.StringType),
		cel.Variable("provider", cel.StringType),
		cel.Variable("request_type", cel.StringType),

		// Headers and params (dynamic from request)
		cel.Variable("headers", cel.MapType(cel.StringType, cel.StringType)),
		cel.Variable("params", cel.MapType(cel.StringType, cel.StringType)),

		// VirtualKey/Team/Customer context
		cel.Variable("virtual_key_id", cel.StringType),
		cel.Variable("virtual_key_name", cel.StringType),
		cel.Variable("user_id", cel.StringType),
		cel.Variable("team_id", cel.StringType),
		cel.Variable("team_name", cel.StringType),
		cel.Variable("customer_id", cel.StringType),
		cel.Variable("customer_name", cel.StringType),

		// Rate limit & budget status (real-time capacity metrics as percentages)
		cel.Variable("tokens_used", cel.DoubleType),
		cel.Variable("request", cel.DoubleType),
		cel.Variable("budget_used", cel.DoubleType),

		// Complexity tier. When analysis is unavailable, evaluation marks this
		// variable as CEL unknown so complexity-dependent predicates do not match.
		cel.Variable("complexity_tier", cel.StringType),

		// Lazy request-derived variables. Populated on demand only when an active
		// rule depends on them.
		cel.Variable("effort", cel.StringType),
		cel.Variable("total_tokens", cel.IntType),
		cel.Variable("last_user_message", cel.StringType),
	}
	if opts.IncludeProxyFields {
		envOpts = append(envOpts,
			cel.Variable("system_prompt", cel.StringType),
			cel.Variable("agent", cel.StringType),
			cel.Variable("path", cel.StringType),
			cel.Variable("method", cel.StringType),
			cel.Variable("body", cel.MapType(cel.StringType, cel.DynType)),
		)
	}
	return cel.NewEnv(envOpts...)
}
