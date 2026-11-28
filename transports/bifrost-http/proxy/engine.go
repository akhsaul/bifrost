package proxy

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/cel-go/cel"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/plugins/adaptiverouting"
	"github.com/maximhq/bifrost/plugins/governance"
	"github.com/maximhq/bifrost/plugins/routing"
	"github.com/maximhq/bifrost/plugins/routing/complexity"
	"github.com/maximhq/bifrost/plugins/routing/rules"
)

// RuleProvider defines the interface to fetch proxy rules.
type RuleProvider interface {
	GetProxyRules(ctx context.Context) ([]configstoreTables.TableProxyRule, error)
}

type noopLogger struct{}

func (noopLogger) Debug(string, ...any)                   {}
func (noopLogger) Info(string, ...any)                    {}
func (noopLogger) Warn(string, ...any)                    {}
func (noopLogger) Error(string, ...any)                   {}
func (noopLogger) Fatal(string, ...any)                   {}
func (noopLogger) SetLevel(schemas.LogLevel)              {}
func (noopLogger) SetOutputType(schemas.LoggerOutputType) {}
func (noopLogger) LogHTTPRequest(schemas.LogLevel, string) schemas.LogEventBuilder {
	return schemas.NoopLogEvent
}

type dynamicGovernanceStore struct {
	fn func() *governance.GovernancePlugin
}

func (d *dynamicGovernanceStore) GetBudgetAndRateLimitStatus(
	ctx *schemas.BifrostContext,
	provider schemas.ModelProvider,
	model string,
	budgetBaselines map[string]float64,
	tokenBaselines map[string]int64,
	requestBaselines map[string]int64,
) *governance.BudgetAndRateLimitStatus {
	if d == nil || d.fn == nil {
		return &governance.BudgetAndRateLimitStatus{}
	}
	gp := d.fn()
	if gp == nil {
		return &governance.BudgetAndRateLimitStatus{}
	}
	return gp.GetBudgetAndRateLimitStatus(ctx, provider, model, budgetBaselines, tokenBaselines, requestBaselines)
}

type noopRuleStore struct{}

func (noopRuleStore) HasRules(context.Context) bool { return false }
func (noopRuleStore) GetAllRules(context.Context) []*configstoreTables.TableRoutingRule {
	return nil
}
func (noopRuleStore) GetScopedRules(context.Context, string, string) []*configstoreTables.TableRoutingRule {
	return nil
}
func (noopRuleStore) GetProgram(context.Context, *configstoreTables.TableRoutingRule) (cel.Program, error) {
	return nil, nil
}
func (noopRuleStore) UpsertRule(context.Context, *configstoreTables.TableRoutingRule) error {
	return nil
}
func (noopRuleStore) DeleteRule(context.Context, string) error { return nil }

type proxyRuleSnapshot struct {
	hasEnabledRules bool
	needsGovernance bool
	needsAdaptive   bool
	byScope         map[string][]rules.Rule
	programs        map[string]cel.Program
}

func snapshotScopeKey(scope, scopeID string) string {
	if scope == "" || scope == "global" {
		return "global:"
	}
	return scope + ":" + scopeID
}

func (s *proxyRuleSnapshot) GetScopedRules(_ context.Context, scope string, scopeID string) []rules.Rule {
	if s == nil {
		return nil
	}
	return s.byScope[snapshotScopeKey(scope, scopeID)]
}

func (s *proxyRuleSnapshot) GetProgram(_ context.Context, rule rules.Rule) (cel.Program, error) {
	if s == nil {
		return nil, fmt.Errorf("proxy snapshot is nil")
	}
	if prog, ok := s.programs[rule.ID]; ok && prog != nil {
		return prog, nil
	}
	return nil, fmt.Errorf("compiled program not found for rule %s", rule.ID)
}

// EngineOption configures optional dynamic plugin resolvers for proxy.Engine.
type EngineOption func(*Engine)

// WithGovernancePluginResolver injects a dynamic lookup closure for GovernancePlugin.
func WithGovernancePluginResolver(fn func() *governance.GovernancePlugin) EngineOption {
	return func(e *Engine) { e.govFn = fn }
}

// WithRoutingPluginResolver injects a dynamic lookup closure for RoutingPlugin.
func WithRoutingPluginResolver(fn func() *routing.RoutingPlugin) EngineOption {
	return func(e *Engine) { e.routingFn = fn }
}

// WithAdaptiveRoutingPluginResolver injects a dynamic lookup closure for AdaptiveRoutingPlugin.
func WithAdaptiveRoutingPluginResolver(fn func() *adaptiverouting.Plugin) EngineOption {
	return func(e *Engine) { e.adaptiveFn = fn }
}

// Engine evaluates proxy rules using an atomic immutable snapshot and the shared rules.Engine.
type Engine struct {
	ruleProvider RuleProvider
	logger       schemas.Logger
	celEnv       *cel.Env
	sharedEngine *rules.Engine
	snapshot     atomic.Pointer[proxyRuleSnapshot]
	govFn        func() *governance.GovernancePlugin
	routingFn    func() *routing.RoutingPlugin
	adaptiveFn   func() *adaptiverouting.Plugin
}

// NewEngine creates a new proxy rules Engine and warms its atomic snapshot.
func NewEngine(ruleProvider RuleProvider, logger schemas.Logger, opts ...EngineOption) (*Engine, error) {
	if ruleProvider == nil {
		return nil, fmt.Errorf("ruleProvider cannot be nil")
	}

	env, err := rules.CreateCELEnvironment(rules.CELOptions{IncludeProxyFields: true})
	if err != nil {
		return nil, fmt.Errorf("failed to create proxy CEL environment: %w", err)
	}

	e := &Engine{
		ruleProvider: ruleProvider,
		logger:       logger,
		celEnv:       env,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}

	engineLogger := logger
	if engineLogger == nil {
		engineLogger = noopLogger{}
	}
	chainMaxDepth := rules.DefaultChainMaxDepth
	shared, err := rules.NewEngine(noopRuleStore{}, &dynamicGovernanceStore{fn: func() *governance.GovernancePlugin {
		if e.govFn != nil {
			return e.govFn()
		}
		return nil
	}}, engineLogger, &chainMaxDepth)
	if err != nil {
		return nil, fmt.Errorf("failed to create shared rule engine: %w", err)
	}
	e.sharedEngine = shared

	if err := e.Reload(context.Background()); err != nil && logger != nil {
		logger.Warn("[ProxyEngine] Initial snapshot load failed: %v", err)
	}
	return e, nil
}

// SetPluginResolvers updates the dynamic plugin resolver closures on an existing Engine.
func (e *Engine) SetPluginResolvers(
	govFn func() *governance.GovernancePlugin,
	routingFn func() *routing.RoutingPlugin,
	adaptiveFn func() *adaptiverouting.Plugin,
) {
	if e == nil {
		return
	}
	e.govFn = govFn
	e.routingFn = routingFn
	e.adaptiveFn = adaptiveFn
}

func exprNeedsGovernance(expr string) bool {
	for _, ident := range []string{
		"budget_used", "tokens_used", "request",
		"virtual_key_id", "virtual_key_name", "user_id",
		"team_id", "team_name", "customer_id", "customer_name",
	} {
		if strings.Contains(expr, ident) {
			return true
		}
	}
	return false
}

// Reload fetches all proxy rules, pre-compiles CEL programs, and atomically swaps the active snapshot.
func (e *Engine) Reload(ctx context.Context) error {
	if e == nil || e.ruleProvider == nil {
		return nil
	}
	rawRules, err := e.ruleProvider.GetProxyRules(ctx)
	if err != nil {
		return err
	}

	sort.SliceStable(rawRules, func(i, j int) bool {
		if rawRules[i].Priority != rawRules[j].Priority {
			return rawRules[i].Priority < rawRules[j].Priority
		}
		if !rawRules[i].CreatedAt.Equal(rawRules[j].CreatedAt) {
			return rawRules[i].CreatedAt.After(rawRules[j].CreatedAt)
		}
		return rawRules[i].ID < rawRules[j].ID
	})

	snap := &proxyRuleSnapshot{
		byScope:  make(map[string][]rules.Rule),
		programs: make(map[string]cel.Program),
	}

	for i := range rawRules {
		raw := rawRules[i]
		if !raw.EnabledValue() {
			continue
		}
		expr := strings.TrimSpace(raw.CelExpression)
		if expr == "" {
			continue
		}
		prog, compErr := rules.CompileRuleProgram(e.celEnv, expr)
		if compErr != nil {
			if e.logger != nil {
				e.logger.Warn("[ProxyEngine] Skipping rule %q due to CEL compile error: %v", raw.Name, compErr)
			}
			continue
		}

		adapted := rules.RuleFromProxyRule(&raw)
		snap.hasEnabledRules = true
		if adapted.Scope != "" && adapted.Scope != "global" || exprNeedsGovernance(expr) {
			snap.needsGovernance = true
		}
		if adapted.Strategy == "adaptive" || adapted.Strategy == "group_adaptive" {
			snap.needsAdaptive = true
		}
		scopeID := ""
		if adapted.ScopeID != nil {
			scopeID = *adapted.ScopeID
		}
		sk := snapshotScopeKey(adapted.Scope, scopeID)
		snap.byScope[sk] = append(snap.byScope[sk], adapted)
		snap.programs[adapted.ID] = prog
	}

	e.snapshot.Store(snap)
	return nil
}

// HasEnabledRules reports whether the active snapshot contains at least one compiled enabled rule.
func (e *Engine) HasEnabledRules() bool {
	if e == nil {
		return false
	}
	snap := e.snapshot.Load()
	return snap != nil && snap.hasEnabledRules
}

// NeedsGovernance reports whether any active rule relies on non-global scopes or governance variables.
func (e *Engine) NeedsGovernance() bool {
	if e == nil {
		return false
	}
	snap := e.snapshot.Load()
	return snap != nil && snap.needsGovernance
}

// Evaluate evaluates the atomic proxy rule snapshot against evalCtx and returns a ProxyDecision.
func (e *Engine) Evaluate(ctx context.Context, evalCtx *EvaluationContext) (*ProxyDecision, error) {
	if e == nil || evalCtx == nil {
		return nil, nil
	}
	snap := e.snapshot.Load()
	if snap == nil || !snap.hasEnabledRules {
		return nil, nil
	}

	bifrostCtx, ok := ctx.(*schemas.BifrostContext)
	if !ok || bifrostCtx == nil {
		bifrostCtx = schemas.NewBifrostContext(ctx, schemas.NoDeadline)
	}
	if len(evalCtx.Headers) > 0 {
		if existing, _ := bifrostCtx.Value(schemas.BifrostContextKeyRequestHeaders).(map[string]string); len(existing) == 0 {
			lowercased := make(map[string]string, len(evalCtx.Headers))
			for k, v := range evalCtx.Headers {
				lowercased[strings.ToLower(k)] = v
			}
			bifrostCtx.SetValue(schemas.BifrostContextKeyRequestHeaders, lowercased)
		}
	}

	scope := rules.GovernanceScope{
		VirtualKeyID:   bifrost.GetStringFromContext(bifrostCtx, schemas.BifrostContextKeyGovernanceVirtualKeyID),
		VirtualKeyName: bifrost.GetStringFromContext(bifrostCtx, schemas.BifrostContextKeyGovernanceVirtualKeyName),
		UserID:         bifrost.GetStringFromContext(bifrostCtx, schemas.BifrostContextKeyUserID),
		TeamID:         bifrost.GetStringFromContext(bifrostCtx, schemas.BifrostContextKeyGovernanceTeamID),
		TeamName:       bifrost.GetStringFromContext(bifrostCtx, schemas.BifrostContextKeyGovernanceTeamName),
		CustomerID:     bifrost.GetStringFromContext(bifrostCtx, schemas.BifrostContextKeyGovernanceCustomerID),
		CustomerName:   bifrost.GetStringFromContext(bifrostCtx, schemas.BifrostContextKeyGovernanceCustomerName),
	}

	var convOnce sync.Once
	var convertedReq *schemas.BifrostRequest
	ensureConverted := func() *schemas.BifrostRequest {
		convOnce.Do(func() {
			if len(evalCtx.RawBody) == 0 {
				return
			}
			respReq, _, err := ToBifrostResponsesRequestWithMetadata(bifrostCtx, evalCtx.RawBody, "", evalCtx.Model)
			if err != nil || respReq == nil {
				return
			}
			convertedReq = &schemas.BifrostRequest{
				RequestType:      schemas.ResponsesRequest,
				ResponsesRequest: respReq,
			}
		})
		return convertedReq
	}

	rEvalCtx := &rules.EvaluationContext{
		Scope:       scope,
		Provider:    schemas.Antigravity,
		Model:       evalCtx.Model,
		RequestType: string(schemas.PassthroughRequest),
		Path:        evalCtx.Path,
		Method:      evalCtx.Method,
		Headers:     evalCtx.Headers,
		QueryParams: evalCtx.QueryParams,
		ComputeBody: func() map[string]any {
			return evalCtx.extractBodyMap(e.logger)
		},
		ComputeSystemPrompt: func() string {
			return evalCtx.extractSystemPrompt()
		},
		ComputeAgent: func() string {
			return evalCtx.extractAgent()
		},
		ComputeEffort: func() string {
			if len(evalCtx.RawBody) == 0 {
				return ""
			}
			req := ensureConverted()
			if req != nil && req.ResponsesRequest != nil && req.ResponsesRequest.Params != nil &&
				req.ResponsesRequest.Params.Reasoning != nil && req.ResponsesRequest.Params.Reasoning.Effort != nil {
				return *req.ResponsesRequest.Params.Reasoning.Effort
			}
			return ""
		},
		ComputeLastUserMessage: func() string {
			body := evalCtx.extractBodyMap(e.logger)
			reqMap, _ := body["request"].(map[string]any)
			contents, _ := reqMap["contents"].([]any)
			for i := len(contents) - 1; i >= 0; i-- {
				msg, _ := contents[i].(map[string]any)
				if role, _ := msg["role"].(string); role != "" && role != "user" {
					continue
				}
				parts, _ := msg["parts"].([]any)
				var sb strings.Builder
				for _, p := range parts {
					part, _ := p.(map[string]any)
					if txt, _ := part["text"].(string); txt != "" {
						if sb.Len() > 0 {
							sb.WriteString("\n")
						}
						sb.WriteString(txt)
					}
				}
				if sb.Len() > 0 {
					return sb.String()
				}
			}
			return ""
		},
		ComputeComplexity: func() *complexity.ComplexityResult {
			if e.routingFn == nil {
				return nil
			}
			rp := e.routingFn()
			if rp == nil {
				return nil
			}
			req := ensureConverted()
			if req == nil {
				return nil
			}
			return rp.ComputeComplexityForRequest(bifrostCtx, req)
		},
		ComputeTotalTokens: func(provider schemas.ModelProvider, model string) (int64, bool) {
			if e.routingFn == nil {
				return 0, false
			}
			rp := e.routingFn()
			if rp == nil {
				return 0, false
			}
			req := ensureConverted()
			if req == nil {
				return 0, false
			}
			return rp.ComputeTotalTokensForRequest(bifrostCtx, req, provider, model, schemas.RoutingEngineProxyRule)
		},
	}

	if snap.needsAdaptive && e.adaptiveFn != nil {
		if ap := e.adaptiveFn(); ap != nil {
			rEvalCtx.AdaptiveTargetSelector = ap.AdaptiveTargetSelector()
			rEvalCtx.GroupAdaptiveTargetSelector = ap.GroupAdaptiveTargetSelector()
		}
	}

	decision, err := e.sharedEngine.EvaluateRules(bifrostCtx, rEvalCtx, snap, schemas.RoutingEngineProxyRule)
	if err != nil || decision == nil {
		return nil, err
	}

	if e.logger != nil {
		e.logger.Info("[ProxyEngine] Rule %q matched (target=%s, model=%s)",
			decision.MatchedRuleName, decision.Provider, decision.Model)
	}

	return &ProxyDecision{
		TargetProvider:        schemas.ModelProvider(decision.Provider),
		TargetModel:           decision.Model,
		TargetModelOverridden: decision.ModelOverridden,
		TargetKeyID:           decision.KeyID,
		Fallbacks:             decision.Fallbacks,
		TTFTTimeout:           decision.TTFTTimeout,
		MatchedRuleID:         decision.MatchedRuleID,
		MatchedRuleName:       decision.MatchedRuleName,
	}, nil
}

// GetScopeCacheStats returns active rule count in the current snapshot (helpful for diagnostics).
func (e *Engine) GetRuleCount() int {
	if e == nil {
		return 0
	}
	snap := e.snapshot.Load()
	if snap == nil {
		return 0
	}
	return len(snap.programs)
}

var _ = time.Millisecond
