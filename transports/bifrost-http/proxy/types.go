package proxy

import (
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
)

// EvaluationContext holds the variables exposed to CEL for proxy rule evaluation.
type EvaluationContext struct {
	SystemPrompt string            `json:"system_prompt"`
	Agent        string            `json:"agent"`
	Model        string            `json:"model"`
	Path         string            `json:"path"`
	Method       string            `json:"method"`
	Headers      map[string]string `json:"headers"`
	QueryParams  map[string]string `json:"query_params,omitempty"`
	Body         map[string]any    `json:"body"`
	RawBody      []byte            `json:"-"`
}

// ProxyDecision represents the routing outcome from evaluating proxy rules.
type ProxyDecision struct {
	TargetProvider        schemas.ModelProvider               `json:"target_provider"`
	TargetModel           string                              `json:"target_model"`
	TargetModelOverridden bool                                `json:"target_model_overridden"`
	TargetReasoningEffort string                              `json:"target_reasoning_effort"`
	TargetKeyID           string                              `json:"target_key_id"`
	Fallbacks             []configstoreTables.RoutingFallback `json:"fallbacks,omitempty"`
	TTFTTimeout           time.Duration                       `json:"ttft_timeout,omitempty"`
	MatchedRuleID         string                              `json:"matched_rule_id"`
	MatchedRuleName       string                              `json:"matched_rule_name"`
}

// ConversionMetadata captures original client request details and any
// model-catalog normalization performed during proxy request conversion.
type ConversionMetadata struct {
	ClientModel              string   `json:"client_model"`
	ClientThinkingLevel      string   `json:"client_thinking_level,omitempty"`
	ClientThinkingBudget     *int     `json:"client_thinking_budget,omitempty"`
	ClientEffort             string   `json:"client_effort,omitempty"`
	FinalEffort              string   `json:"final_effort,omitempty"`
	EffortConvertedByCatalog bool     `json:"effort_converted_by_catalog,omitempty"`
	SupportedEffortLevels    []string `json:"supported_effort_levels,omitempty"`
}
