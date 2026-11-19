package proxy

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/google/cel-go/cel"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
)

// RuleProvider defines the interface to fetch proxy rules.
type RuleProvider interface {
	GetProxyRules(ctx context.Context) ([]configstoreTables.TableProxyRule, error)
}

// Engine evaluates proxy rules against an EvaluationContext using CEL.
type Engine struct {
	ruleProvider RuleProvider
	logger       schemas.Logger
	celEnv       *cel.Env
	cacheMu      sync.RWMutex
	programCache map[string]cel.Program
}

var (
	defaultCelEnv     *cel.Env
	defaultCelEnvOnce sync.Once
	defaultCelEnvErr  error
)

func getDefaultCelEnv() (*cel.Env, error) {
	defaultCelEnvOnce.Do(func() {
		defaultCelEnv, defaultCelEnvErr = cel.NewEnv(
			cel.Variable("system_prompt", cel.StringType),
			cel.Variable("agent", cel.StringType),
			cel.Variable("model", cel.StringType),
			cel.Variable("path", cel.StringType),
			cel.Variable("method", cel.StringType),
			cel.Variable("headers", cel.MapType(cel.StringType, cel.StringType)),
			cel.Variable("body", cel.MapType(cel.StringType, cel.DynType)),
		)
	})
	return defaultCelEnv, defaultCelEnvErr
}

// ValidateCELExpression validates that an expression is a valid CEL expression against the proxy context variables.
func ValidateCELExpression(expression string) error {
	expr := strings.TrimSpace(expression)
	if expr == "" {
		return fmt.Errorf("CEL expression cannot be empty")
	}
	env, err := getDefaultCelEnv()
	if err != nil {
		return fmt.Errorf("failed to get CEL environment: %w", err)
	}
	ast, issues := env.Compile(expr)
	if issues != nil && issues.Err() != nil {
		return fmt.Errorf("CEL compile error: %w", issues.Err())
	}
	if ast.OutputType() != cel.BoolType {
		return fmt.Errorf("CEL expression must evaluate to boolean, got %v", ast.OutputType())
	}
	return nil
}

// NewEngine creates a new proxy rules Engine.
func NewEngine(ruleProvider RuleProvider, logger schemas.Logger) (*Engine, error) {
	if ruleProvider == nil {
		return nil, fmt.Errorf("ruleProvider cannot be nil")
	}

	env, err := getDefaultCelEnv()
	if err != nil {
		return nil, fmt.Errorf("failed to create CEL environment: %w", err)
	}

	return &Engine{
		ruleProvider: ruleProvider,
		logger:       logger,
		celEnv:       env,
		programCache: make(map[string]cel.Program),
	}, nil
}

// getOrCompileProgram compiles or returns a cached CEL program.
func (e *Engine) getOrCompileProgram(expression string) (cel.Program, error) {
	e.cacheMu.RLock()
	prg, ok := e.programCache[expression]
	e.cacheMu.RUnlock()
	if ok {
		return prg, nil
	}

	ast, issues := e.celEnv.Compile(expression)
	if issues != nil && issues.Err() != nil {
		return nil, fmt.Errorf("compile error: %w", issues.Err())
	}

	prg, err := e.celEnv.Program(ast)
	if err != nil {
		return nil, fmt.Errorf("program creation error: %w", err)
	}

	e.cacheMu.Lock()
	e.programCache[expression] = prg
	e.cacheMu.Unlock()
	return prg, nil
}

// Evaluate evaluates enabled proxy rules against the given EvaluationContext in priority order.
func (e *Engine) Evaluate(ctx context.Context, evalCtx *EvaluationContext) (*ProxyDecision, error) {
	if evalCtx == nil {
		return nil, nil
	}

	rules, err := e.ruleProvider.GetProxyRules(ctx)
	if err != nil {
		if e.logger != nil {
			e.logger.Warn("[ProxyEngine] Failed to fetch proxy rules: %v", err)
		}
		return nil, err
	}

	sort.SliceStable(rules, func(i, j int) bool {
		return rules[i].Priority < rules[j].Priority
	})

	variables := map[string]any{
		"system_prompt": evalCtx.SystemPrompt,
		"agent":         evalCtx.Agent,
		"model":         evalCtx.Model,
		"path":          evalCtx.Path,
		"method":        evalCtx.Method,
		"headers":       evalCtx.Headers,
		"body":          evalCtx.Body,
	}

	for _, rule := range rules {
		if !rule.EnabledValue() {
			continue
		}

		expr := strings.TrimSpace(rule.CelExpression)
		if expr == "" {
			continue
		}

		prg, err := e.getOrCompileProgram(expr)
		if err != nil {
			if e.logger != nil {
				e.logger.Warn("[ProxyEngine] Rule %q has invalid CEL expression %q: %v", rule.Name, expr, err)
			}
			continue
		}

		out, _, err := prg.Eval(variables)
		if err != nil {
			// e.g. "no such key" in headers/body maps should gracefully count as non-match
			if !strings.Contains(err.Error(), "no such key") && e.logger != nil {
				e.logger.Debug("[ProxyEngine] Rule %q eval error: %v", rule.Name, err)
			}
			continue
		}

		matched, ok := out.Value().(bool)
		if ok && matched {
			targetModel := ""
			if rule.TargetModel != nil {
				targetModel = *rule.TargetModel
			}
			targetReasoningEffort := ""
			if rule.TargetReasoningEffort != nil {
				targetReasoningEffort = *rule.TargetReasoningEffort
			}
			targetKeyID := ""
			if rule.TargetKeyID != nil {
				targetKeyID = *rule.TargetKeyID
			}

			if e.logger != nil {
				e.logger.Info("[ProxyEngine] Rule %q matched (target=%s, model=%s, effort=%s)",
					rule.Name, rule.TargetProvider, targetModel, targetReasoningEffort)
			}

			return &ProxyDecision{
				TargetProvider:        schemas.ModelProvider(rule.TargetProvider),
				TargetModel:           targetModel,
				TargetReasoningEffort: targetReasoningEffort,
				TargetKeyID:           targetKeyID,
				MatchedRuleID:         rule.ID,
				MatchedRuleName:       rule.Name,
			}, nil
		}
	}

	return nil, nil
}
