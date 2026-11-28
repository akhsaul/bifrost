package counttoken

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/google/cel-go/cel"
	"github.com/maximhq/bifrost/core/providers/gemini"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/routing"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
)

// RuleProvider defines the interface to fetch count token routing rules.
type RuleProvider interface {
	GetCountTokenRules(ctx context.Context) ([]configstoreTables.TableCountTokenRule, error)
}

// EvaluationContext holds the request attributes exposed to count token CEL rules.
type EvaluationContext struct {
	Model    string
	Provider string
	Headers  map[string]string
}

// Decision represents the resolved destination when a count token routing rule matches.
type Decision struct {
	RuleID         string
	RuleName       string
	TargetProvider string
	TargetModel    string
	TargetKeyID    string
}

type compiledRule struct {
	id             string
	name           string
	targetProvider string
	targetModel    string
	targetKeyID    string
	program        cel.Program
}

// Engine evaluates dedicated POST /v1/count_tokens routing rules against an EvaluationContext.
// Enabled rules and their compiled CEL programs are held in an immutable atomic snapshot rebuilt
// on startup and whenever rules change, keeping request evaluation lock-free and DB-free.
type Engine struct {
	ruleProvider RuleProvider
	logger       schemas.Logger
	celEnv       *cel.Env
	snapshot     atomic.Pointer[[]compiledRule]
}

var (
	defaultCelEnv     *cel.Env
	defaultCelEnvOnce sync.Once
	defaultCelEnvErr  error
)

func getDefaultCelEnv() (*cel.Env, error) {
	defaultCelEnvOnce.Do(func() {
		defaultCelEnv, defaultCelEnvErr = cel.NewEnv(
			cel.Variable("model", cel.StringType),
			cel.Variable("provider", cel.StringType),
			cel.Variable("headers", cel.MapType(cel.StringType, cel.StringType)),
		)
	})
	return defaultCelEnv, defaultCelEnvErr
}

// ValidateCELExpression validates a count token CEL expression against strictly the allowed
// variables (model, provider, headers) and ensures it compiles to a boolean expression.
func ValidateCELExpression(expression string) error {
	expr := strings.TrimSpace(expression)
	if expr == "" {
		return fmt.Errorf("CEL expression cannot be empty")
	}
	normalized := routing.NormalizeMapKeysInCEL(expr)
	if err := routing.ValidateCELExpression(normalized); err != nil {
		return err
	}
	env, err := getDefaultCelEnv()
	if err != nil {
		return fmt.Errorf("failed to get CEL environment: %w", err)
	}
	ast, issues := env.Compile(normalized)
	if issues != nil && issues.Err() != nil {
		return fmt.Errorf("CEL compile error: %w", issues.Err())
	}
	if ast.OutputType() != cel.BoolType {
		return fmt.Errorf("CEL expression must evaluate to boolean, got %v", ast.OutputType())
	}
	return nil
}

// NewEngine creates a count token routing engine and warms its compiled rule snapshot.
func NewEngine(ruleProvider RuleProvider, logger schemas.Logger) (*Engine, error) {
	if ruleProvider == nil {
		return nil, fmt.Errorf("ruleProvider cannot be nil")
	}

	env, err := getDefaultCelEnv()
	if err != nil {
		return nil, fmt.Errorf("failed to create CEL environment: %w", err)
	}

	engine := &Engine{
		ruleProvider: ruleProvider,
		logger:       logger,
		celEnv:       env,
	}

	if err := engine.Reload(context.Background()); err != nil && logger != nil {
		logger.Warn("[CountTokenEngine] Initial rule load failed (starting with empty snapshot): %v", err)
	}

	return engine, nil
}

// Reload fetches persisted count token rules, compiles enabled rules sorted by priority,
// and atomically swaps the active snapshot.
func (e *Engine) Reload(ctx context.Context) error {
	rules, err := e.ruleProvider.GetCountTokenRules(ctx)
	if err != nil {
		return fmt.Errorf("failed to fetch count token rules: %w", err)
	}

	sort.SliceStable(rules, func(i, j int) bool {
		if rules[i].Priority != rules[j].Priority {
			return rules[i].Priority < rules[j].Priority
		}
		if !rules[i].CreatedAt.Equal(rules[j].CreatedAt) {
			return rules[i].CreatedAt.After(rules[j].CreatedAt)
		}
		return rules[i].ID < rules[j].ID
	})

	compiled := make([]compiledRule, 0, len(rules))
	for _, rule := range rules {
		if !rule.EnabledValue() {
			continue
		}
		expr := strings.TrimSpace(rule.CelExpression)
		if expr == "" {
			continue
		}
		normalized := routing.NormalizeMapKeysInCEL(expr)
		if err := routing.ValidateCELExpression(normalized); err != nil {
			if e.logger != nil {
				e.logger.Warn("[CountTokenEngine] Rule %q failed CEL format validation %q: %v", rule.Name, expr, err)
			}
			continue
		}
		ast, issues := e.celEnv.Compile(normalized)
		if issues != nil && issues.Err() != nil {
			if e.logger != nil {
				e.logger.Warn("[CountTokenEngine] Rule %q failed CEL compile %q: %v", rule.Name, expr, issues.Err())
			}
			continue
		}
		if ast.OutputType() != cel.BoolType {
			if e.logger != nil {
				e.logger.Warn("[CountTokenEngine] Rule %q CEL expression %q must return bool, got %v", rule.Name, expr, ast.OutputType())
			}
			continue
		}
		prg, err := e.celEnv.Program(ast)
		if err != nil {
			if e.logger != nil {
				e.logger.Warn("[CountTokenEngine] Rule %q failed CEL program creation %q: %v", rule.Name, expr, err)
			}
			continue
		}

		targetModel := ""
		if rule.TargetModel != nil {
			targetModel = strings.TrimSpace(*rule.TargetModel)
		}
		targetKeyID := ""
		if rule.TargetKeyID != nil {
			targetKeyID = strings.TrimSpace(*rule.TargetKeyID)
		}

		compiled = append(compiled, compiledRule{
			id:             rule.ID,
			name:           rule.Name,
			targetProvider: strings.TrimSpace(rule.TargetProvider),
			targetModel:    targetModel,
			targetKeyID:    targetKeyID,
			program:        prg,
		})
	}

	e.snapshot.Store(&compiled)
	return nil
}

// HasRules reports whether at least one enabled count token rule is active.
func (e *Engine) HasRules() bool {
	if e == nil {
		return false
	}
	ptr := e.snapshot.Load()
	return ptr != nil && len(*ptr) > 0
}

// Evaluate runs active count token rules in priority order and returns the first match.
func (e *Engine) Evaluate(evalCtx *EvaluationContext) *Decision {
	if e == nil || evalCtx == nil {
		return nil
	}
	ptr := e.snapshot.Load()
	if ptr == nil || len(*ptr) == 0 {
		return nil
	}

	normalizedHeaders := make(map[string]string, len(evalCtx.Headers))
	for k, v := range evalCtx.Headers {
		normalizedHeaders[strings.ToLower(k)] = v
	}

	variables := map[string]any{
		"model":    evalCtx.Model,
		"provider": evalCtx.Provider,
		"headers":  normalizedHeaders,
	}

	for _, rule := range *ptr {
		out, _, err := rule.program.Eval(variables)
		if err != nil {
			if !strings.Contains(err.Error(), "no such key") && e.logger != nil {
				e.logger.Debug("[CountTokenEngine] Rule %q eval error: %v", rule.name, err)
			}
			continue
		}
		matched, ok := out.Value().(bool)
		if ok && matched {
			return &Decision{
				RuleID:         rule.id,
				RuleName:       rule.name,
				TargetProvider: rule.targetProvider,
				TargetModel:    rule.targetModel,
				TargetKeyID:    rule.targetKeyID,
			}
		}
	}
	return nil
}

// CanonicalModelMatchKey strips dots, hyphens, underscores, and common Gemini
// prefixes for tolerant matching between model naming variants
// (e.g. "gemini-3-8-flash" vs "gemini-3.8-flash").
func CanonicalModelMatchKey(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	lower = strings.TrimPrefix(lower, "models/")
	lower = strings.TrimPrefix(lower, "google/")
	replacer := strings.NewReplacer("-", "", ".", "", "_", "")
	return replacer.Replace(lower)
}

// NormalizeModelForProvider cleans provider prefixes and, if a key whitelist
// uses a dot/hyphen variant (e.g. "gemini-3.8-flash" vs "gemini-3-8-flash"),
// resolves to the key-supported model ID configured in Bifrost.
func NormalizeModelForProvider(config *lib.Config, provider schemas.ModelProvider, model string) string {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" {
		return ""
	}
	if parsedProv, parsedModel := schemas.ParseModelString(trimmed, provider); parsedProv != "" && parsedModel != "" {
		trimmed = parsedModel
	}
	if provider == schemas.Gemini {
		trimmed = strings.TrimPrefix(trimmed, "models/")
		trimmed = gemini.NormalizeModelName(trimmed)
		if idx := strings.Index(strings.ToLower(trimmed), "google/"); idx == 0 {
			trimmed = trimmed[len("google/"):]
		}
		trimmed = strings.TrimPrefix(trimmed, "models/")
	}

	if config == nil || provider == "" {
		return trimmed
	}
	provCfg, err := config.GetProviderConfigRaw(provider)
	if err != nil || provCfg == nil || len(provCfg.Keys) == 0 {
		return trimmed
	}

	// If any configured key already allows the exact model (or is unrestricted), keep it unchanged.
	for _, k := range provCfg.Keys {
		if k.BlacklistedModels.Contains(trimmed) {
			continue
		}
		if k.Models.IsAllowed(trimmed) {
			return trimmed
		}
	}

	// Otherwise look for a canonical match (e.g. "gemini-3-8-flash" -> "gemini-3.8-flash").
	targetCanonical := CanonicalModelMatchKey(trimmed)
	for _, k := range provCfg.Keys {
		for _, candidate := range k.Models {
			if k.BlacklistedModels.Contains(candidate) {
				continue
			}
			if CanonicalModelMatchKey(candidate) == targetCanonical {
				return candidate
			}
		}
	}

	return trimmed
}
