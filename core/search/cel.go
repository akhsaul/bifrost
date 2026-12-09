package search

import (
	"fmt"
	"strings"
	"sync"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
	"github.com/maximhq/bifrost/core/schemas"
)

var (
	searchCELEnvOnce sync.Once
	searchCELEnv     *cel.Env
	searchCELEnvErr  error
)

// getSearchCELEnv builds and caches the shared cel.Env declaring every canonical
// variable exposed to Search Routing Rule CEL expressions.
func getSearchCELEnv() (*cel.Env, error) {
	searchCELEnvOnce.Do(func() {
		searchCELEnv, searchCELEnvErr = cel.NewEnv(
			ext.Strings(),
			cel.OptionalTypes(),
			cel.CrossTypeNumericComparisons(true),

			// Core request & model identity
			cel.Variable("model", cel.StringType),
			cel.Variable("provider", cel.StringType),
			cel.Variable("headers", cel.MapType(cel.StringType, cel.StringType)),
			cel.Variable("query_params", cel.MapType(cel.StringType, cel.StringType)),
			cel.Variable("params", cel.MapType(cel.StringType, cel.StringType)), // backward-compatible alias
			cel.Variable("request", cel.MapType(cel.StringType, cel.DynType)),
			cel.Variable("reasoning_effort", cel.StringType),

			// Search context
			cel.Variable("search_query", cel.StringType),
			cel.Variable("query", cel.StringType), // backward-compatible alias
			cel.Variable("search_depth", cel.StringType),
			cel.Variable("topic", cel.StringType),
			cel.Variable("time_range", cel.StringType),
			cel.Variable("country", cel.StringType),

			// Governance & usage metrics
			cel.Variable("budget_used", cel.DoubleType),
			cel.Variable("tokens_used", cel.DoubleType),
			cel.Variable("virtual_key_id", cel.StringType),
			cel.Variable("virtual_key_name", cel.StringType),
			cel.Variable("team_id", cel.StringType),
			cel.Variable("team_name", cel.StringType),
			cel.Variable("customer_id", cel.StringType),
			cel.Variable("customer_name", cel.StringType),
			cel.Variable("user_id", cel.StringType),
		)
	})
	return searchCELEnv, searchCELEnvErr
}

// ValidateCEL parses and type-checks a Search Routing Rule CEL expression,
// rejecting syntax errors, unknown variables, and non-boolean expressions.
func ValidateCEL(expr string) error {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil
	}
	_, err := compileSearchCEL(trimmed)
	return err
}

// compileSearchCEL compiles expr into a ready-to-evaluate cel.Program.
// Empty expressions return nil program (match-all within scope).
func compileSearchCEL(expr string) (cel.Program, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, nil
	}
	env, err := getSearchCELEnv()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize search CEL environment: %w", err)
	}
	ast, issues := env.Compile(trimmed)
	if issues != nil && issues.Err() != nil {
		return nil, fmt.Errorf("invalid CEL expression: %s", issues.Err().Error())
	}
	if ast.OutputType() != cel.BoolType {
		return nil, fmt.Errorf("CEL expression must evaluate to bool, got %s", ast.OutputType())
	}
	prg, err := env.Program(ast)
	if err != nil {
		return nil, fmt.Errorf("failed to compile CEL program: %w", err)
	}
	return prg, nil
}

// evalCompiledCEL executes a pre-compiled cel.Program against vars.
// A nil program represents an empty (match-all) expression and returns true.
func evalCompiledCEL(prg cel.Program, vars map[string]any) (bool, error) {
	if prg == nil {
		return true, nil
	}
	out, _, err := prg.Eval(vars)
	if err != nil {
		return false, err
	}
	matched, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("CEL expression did not return bool, got %T", out.Value())
	}
	return matched, nil
}

// SearchEvalInput carries optional request metadata extracted from the gateway
// or HTTP handler layer for populating SearchEvalContext.
type SearchEvalInput struct {
	RequestType     string
	RequestPath     string
	RequestMethod   string
	Stream          bool
	HasOtherTools   bool
	ReasoningEffort string
	BudgetUsed      float64
	TokensUsed      float64
}

// SearchEvalContext holds the immutable per-request attributes exposed to CEL rule evaluation.
type SearchEvalContext struct {
	Model           string
	Provider        string
	Headers         map[string]string
	QueryParams     map[string]string
	RequestPath     string
	RequestMethod   string
	RequestType     string
	Stream          bool
	HasOtherTools   bool
	BudgetUsed      float64
	TokensUsed      float64
	ReasoningEffort string
	SearchQuery     string
	SearchDepth     string
	Topic           string
	TimeRange       string
	Country         string
	VirtualKeyID    string
	VirtualKeyName  string
	TeamID          string
	TeamName        string
	CustomerID      string
	CustomerName    string
	UserID          string
}

// BuildSearchEvalContext extracts all canonical CEL variables from ctx, req, and optional input,
// populating safe zero-value defaults when optional fields are absent.
func BuildSearchEvalContext(ctx *schemas.BifrostContext, req *schemas.BifrostSearchRequest, input *SearchEvalInput) SearchEvalContext {
	var rawProv, rawModel string
	var ec SearchEvalContext
	if req != nil {
		rawProv = req.Provider
		rawModel = req.Model
		ec.SearchQuery = req.Query
		ec.SearchDepth = req.SearchDepth
		ec.Topic = req.Topic
		ec.TimeRange = req.TimeRange
		ec.Country = req.Country
	}
	ec.Provider, ec.Model = NormalizeProviderModel(rawProv, rawModel)
	ec.Headers = map[string]string{}
	ec.QueryParams = map[string]string{}
	ec.RequestType = "search"
	ec.RequestMethod = "POST"

	if input != nil {
		if input.RequestType != "" {
			ec.RequestType = input.RequestType
		}
		if input.RequestPath != "" {
			ec.RequestPath = input.RequestPath
		}
		if input.RequestMethod != "" {
			ec.RequestMethod = input.RequestMethod
		}
		ec.Stream = input.Stream
		ec.HasOtherTools = input.HasOtherTools
		ec.ReasoningEffort = strings.ToLower(strings.TrimSpace(input.ReasoningEffort))
		ec.BudgetUsed = input.BudgetUsed
		ec.TokensUsed = input.TokensUsed
	}

	if ctx == nil {
		return ec
	}

	// Governance identity: Grant().Identity() is primary, falling back to legacy context keys.
	if g := ctx.Grant(); g != nil && g.Identity() != nil {
		id := g.Identity()
		if vk := id.VirtualKey(); vk != nil {
			ec.VirtualKeyID = vk.ID
			ec.VirtualKeyName = vk.Name
		}
		if teams := id.Teams(); len(teams) > 0 {
			ec.TeamID = teams[0].ID
			ec.TeamName = teams[0].Name
		}
		if customers := id.Customers(); len(customers) > 0 {
			ec.CustomerID = customers[0].ID
			ec.CustomerName = customers[0].Name
		}
		if u := id.User(); u != nil {
			ec.UserID = u.ID
		}
	}
	if ec.VirtualKeyID == "" {
		if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceVirtualKeyID).(string); ok {
			ec.VirtualKeyID = v
		}
	}
	if ec.VirtualKeyName == "" {
		if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceVirtualKeyName).(string); ok {
			ec.VirtualKeyName = v
		}
	}
	if ec.TeamID == "" {
		if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceTeamID).(string); ok {
			ec.TeamID = v
		}
	}
	if ec.TeamName == "" {
		if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceTeamName).(string); ok {
			ec.TeamName = v
		}
	}
	if ec.CustomerID == "" {
		if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceCustomerID).(string); ok {
			ec.CustomerID = v
		}
	}
	if ec.CustomerName == "" {
		if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceCustomerName).(string); ok {
			ec.CustomerName = v
		}
	}
	if ec.UserID == "" {
		if v, ok := ctx.Value(schemas.BifrostContextKeyUserID).(string); ok {
			ec.UserID = v
		}
	}

	// Headers (lowercased keys).
	if hdrs, ok := ctx.Value(schemas.BifrostContextKeyRequestHeaders).(map[string]string); ok && len(hdrs) > 0 {
		ec.Headers = hdrs
	} else if hdrs, ok := ctx.Value(schemas.BifrostContextKeyExtraHeaders).(map[string][]string); ok && len(hdrs) > 0 {
		ec.Headers = make(map[string]string, len(hdrs))
		for k, vals := range hdrs {
			if len(vals) > 0 {
				ec.Headers[strings.ToLower(k)] = vals[0]
			}
		}
	}

	// Query params.
	if q, ok := ctx.Value(schemas.BifrostContextKeyRequestQuery).(map[string]string); ok && len(q) > 0 {
		ec.QueryParams = q
	} else if q, ok := ctx.Value(schemas.BifrostContextKey("params")).(map[string]string); ok && len(q) > 0 {
		ec.QueryParams = q
	}

	// Request metadata fallbacks from context.
	if ec.RequestPath == "" {
		if p, ok := ctx.Value(schemas.BifrostContextKeyHTTPRoute).(string); ok && p != "" {
			ec.RequestPath = p
		} else if p, ok := ctx.Value(schemas.BifrostContextKeyURLPath).(string); ok && p != "" {
			ec.RequestPath = p
		}
	}
	if ec.ReasoningEffort == "" {
		if e, ok := ctx.Value(schemas.BifrostContextKeyRequestedEffort).(string); ok && e != "" {
			ec.ReasoningEffort = strings.ToLower(strings.TrimSpace(e))
		}
	}
	return ec
}

// ToCELVars materializes SearchEvalContext into a map ready for cel.Program.Eval.
func (ec SearchEvalContext) ToCELVars() map[string]any {
	headers := ec.Headers
	if headers == nil {
		headers = map[string]string{}
	}
	queryParams := ec.QueryParams
	if queryParams == nil {
		queryParams = map[string]string{}
	}
	return map[string]any{
		"model":            ec.Model,
		"provider":         ec.Provider,
		"headers":          headers,
		"query_params":     queryParams,
		"params":           queryParams,
		"reasoning_effort": ec.ReasoningEffort,
		"request": map[string]any{
			"path":            ec.RequestPath,
			"method":          ec.RequestMethod,
			"type":            ec.RequestType,
			"stream":          ec.Stream,
			"has_other_tools": ec.HasOtherTools,
		},
		"budget_used":      ec.BudgetUsed,
		"tokens_used":      ec.TokensUsed,
		"search_query":     ec.SearchQuery,
		"query":            ec.SearchQuery,
		"search_depth":     ec.SearchDepth,
		"topic":            ec.Topic,
		"time_range":       ec.TimeRange,
		"country":          ec.Country,
		"virtual_key_id":   ec.VirtualKeyID,
		"virtual_key_name": ec.VirtualKeyName,
		"team_id":          ec.TeamID,
		"team_name":        ec.TeamName,
		"customer_id":      ec.CustomerID,
		"customer_name":    ec.CustomerName,
		"user_id":          ec.UserID,
	}
}
