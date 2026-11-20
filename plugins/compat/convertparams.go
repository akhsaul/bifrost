package compat

import (
	"fmt"

	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/schemas"
)

// convertUnsupportedParamValues fits the output cap, thinking budget, and
// reasoning effort to the model's limits, returning one "param: from -> to"
// entry per change. Only values the caller sent are touched. req must be a
// clone: fitted values are swapped in as new pointers, so the caller's request
// keeps what was sent.
func (p *CompatPlugin) convertUnsupportedParamValues(req *schemas.BifrostRequest, provider schemas.ModelProvider, model string) []string {
	if req == nil {
		return nil
	}
	var maxParam string
	var maxTokens, budget **int
	var effort **string
	switch {
	case req.ChatRequest != nil && req.ChatRequest.Params != nil:
		// max_tokens is folded into max_completion_tokens before PreLLMHook runs.
		maxParam, maxTokens = "max_completion_tokens", &req.ChatRequest.Params.MaxCompletionTokens
		if reasoning := req.ChatRequest.Params.Reasoning; reasoning != nil {
			budget = &reasoning.MaxTokens
			effort = &reasoning.Effort
		}
	case req.ResponsesRequest != nil && req.ResponsesRequest.Params != nil:
		maxParam, maxTokens = "max_output_tokens", &req.ResponsesRequest.Params.MaxOutputTokens
		if reasoning := req.ResponsesRequest.Params.Reasoning; reasoning != nil {
			budget = &reasoning.MaxTokens
			effort = &reasoning.Effort
		}
	case req.TextCompletionRequest != nil && req.TextCompletionRequest.Params != nil:
		maxParam, maxTokens = "max_tokens", &req.TextCompletionRequest.Params.MaxTokens
	default:
		return nil
	}
	var sentBudget *int
	if budget != nil {
		sentBudget = *budget
	}
	var sentEffort string
	if effort != nil && *effort != nil {
		sentEffort = **effort
	}
	if *maxTokens == nil && sentBudget == nil && sentEffort == "" {
		return nil
	}

	caps := schemas.ResolveModelCaps(provider, p.canonicalModel(provider, model))
	var changes []string
	if *maxTokens != nil || sentBudget != nil {
		// The catalog's pricing data is in memory, so this limit holds without a config store.
		var fittedMax, fittedBudget *int
		fittedMax, fittedBudget, changes = providerUtils.FitOutputTokens(caps, p.modelCatalog.GetMaxOutputTokens(model, provider), maxParam, *maxTokens, sentBudget)
		*maxTokens = fittedMax
		if budget != nil {
			*budget = fittedBudget
		}
	}
	if sentEffort != "" {
		if rec := caps.Record(); rec != nil && (len(rec.ReasoningEffortLevels) > 0 || len(rec.ReasoningEffortRenames) > 0) {
			normalized := caps.NormalizeReasoningEffort(sentEffort, nil)
			if normalized != sentEffort {
				*effort = schemas.Ptr(normalized)
				changes = append(changes, fmt.Sprintf("reasoning.effort: %s -> %s", sentEffort, normalized))
			}
		}
	}
	return changes
}

// supportedParameters returns the catalog allowlist for the model a key alias
// names, falling back to the requested name when that model has no list.
func (p *CompatPlugin) supportedParameters(provider schemas.ModelProvider, model string) []string {
	if canonical := p.canonicalModel(provider, model); canonical != model {
		if params := p.modelCatalog.GetSupportedParameters(canonical); params != nil {
			return params
		}
	}
	return p.modelCatalog.GetSupportedParameters(model)
}

// canonicalModel resolves a key alias to the model it names, so capability
// lookups and the built-in Claude and Gemini tables see the real model.
func (p *CompatPlugin) canonicalModel(provider schemas.ModelProvider, model string) string {
	alias, ok := p.modelCatalog.ResolveAlias(provider, model)
	if !ok {
		return model
	}
	if alias.Config.ModelName != nil && *alias.Config.ModelName != "" {
		return *alias.Config.ModelName
	}
	if alias.Config.ModelID != "" {
		return alias.Config.ModelID
	}
	return model
}