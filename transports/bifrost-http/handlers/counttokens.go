package handlers

import (
	"fmt"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/providers/anthropic"
	"github.com/maximhq/bifrost/core/providers/gemini"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/counttoken"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/tidwall/gjson"
	"github.com/valyala/fasthttp"
)

type countTokensPayloadFormat string

const (
	countTokensFormatOpenAIResponses countTokensPayloadFormat = "openai_responses"
	countTokensFormatOpenAIChat      countTokensPayloadFormat = "openai_chat"
	countTokensFormatAnthropic       countTokensPayloadFormat = "anthropic"
	countTokensFormatGemini          countTokensPayloadFormat = "gemini"
)

// detectCountTokensPayloadFormat inspects top-level JSON fields to identify
// whether a request uses Gemini, OpenAI Responses, Anthropic Messages, or
// OpenAI Chat Completions schema.
func detectCountTokensPayloadFormat(body []byte) countTokensPayloadFormat {
	parsed := gjson.ParseBytes(body)

	// OpenAI Responses / Bifrost native format takes priority if "input" is set.
	if parsed.Get("input").Exists() {
		return countTokensFormatOpenAIResponses
	}

	// Gemini countTokens format uses "contents" or "(generateContentRequest|generate_content_request)".
	if parsed.Get("contents").Exists() ||
		parsed.Get("generateContentRequest").Exists() ||
		parsed.Get("generate_content_request").Exists() ||
		parsed.Get("systemInstruction").Exists() ||
		parsed.Get("system_instruction").Exists() {
		return countTokensFormatGemini
	}

	// Distinguish Anthropic Messages vs OpenAI Chat Completions when "messages" is present.
	if parsed.Get("system").Exists() ||
		parsed.Get("max_tokens").Exists() ||
		parsed.Get("thinking").Exists() ||
		parsed.Get("stop_sequences").Exists() ||
		parsed.Get("anthropic_version").Exists() ||
		parsed.Get("output_config").Exists() ||
		parsed.Get("output_format").Exists() ||
		parsed.Get("mcp_servers").Exists() ||
		parsed.Get("safeguards").Exists() ||
		parsed.Get("cache_control").Exists() {
		return countTokensFormatAnthropic
	}

	// Check Anthropic tool schema ("input_schema") or Anthropic message content block types.
	if tools := parsed.Get("tools"); tools.Exists() && tools.IsArray() {
		for _, tool := range tools.Array() {
			if tool.Get("input_schema").Exists() {
				return countTokensFormatAnthropic
			}
		}
	}
	if messages := parsed.Get("messages"); messages.Exists() && messages.IsArray() {
		for _, msg := range messages.Array() {
			content := msg.Get("content")
			if content.IsArray() {
				for _, block := range content.Array() {
					switch block.Get("type").String() {
					case "tool_use", "tool_result", "thinking", "redacted_thinking", "document":
						return countTokensFormatAnthropic
					}
				}
			}
		}
		return countTokensFormatOpenAIChat
	}

	return countTokensFormatOpenAIResponses
}

// detectCountTokensProvider infers a Bifrost provider from the model name when
// no explicit provider prefix was given.
func detectCountTokensProvider(model string) schemas.ModelProvider {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" {
		return ""
	}
	if explicit, _ := schemas.ParseModelString(trimmed, ""); explicit != "" {
		return explicit
	}

	lower := strings.ToLower(trimmed)
	switch {
	case schemas.IsGeminiModel(lower) || strings.HasPrefix(lower, "models/gemini"):
		return schemas.Gemini
	case schemas.IsAnthropicModel(lower) || strings.Contains(lower, "anthropic"):
		return schemas.Anthropic
	case schemas.IsDeepSeekModel(lower):
		return schemas.DeepSeek
	case schemas.IsCohereModel(lower) || strings.Contains(lower, "command"):
		return schemas.Cohere
	case schemas.IsOpenAIModel(lower) ||
		strings.Contains(lower, "gpt") ||
		strings.Contains(lower, "chatgpt") ||
		strings.Contains(lower, "codex"):
		return schemas.OpenAI
	default:
		return ""
	}
}

// canonicalModelMatchKey strips dots and hyphens for tolerant matching between
// model naming variants (e.g. "gemini-3-8-flash" vs "gemini-3.8-flash").
func canonicalModelMatchKey(model string) string {
	lower := strings.ToLower(strings.TrimSpace(model))
	lower = strings.TrimPrefix(lower, "models/")
	lower = strings.TrimPrefix(lower, "google/")
	replacer := strings.NewReplacer("-", "", ".", "", "_", "")
	return replacer.Replace(lower)
}

// normalizeCountTokensModelForProvider cleans provider prefixes and, if a key whitelist
// uses a dot/hyphen variant (e.g. "gemini-3.8-flash" vs "gemini-3-8-flash"), resolves
// to the key-supported model ID configured in Bifrost.
func normalizeCountTokensModelForProvider(config *lib.Config, provider schemas.ModelProvider, model string) string {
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
	targetCanonical := canonicalModelMatchKey(trimmed)
	for _, k := range provCfg.Keys {
		for _, candidate := range k.Models {
			if k.BlacklistedModels.Contains(candidate) {
				continue
			}
			if canonicalModelMatchKey(candidate) == targetCanonical {
				return candidate
			}
		}
	}

	return trimmed
}

func normalizeAnthropicResponsesInputBlocks(req *schemas.BifrostResponsesRequest) {
	if req == nil {
		return
	}
	for i := range req.Input {
		msg := &req.Input[i]
		if msg.Content != nil && msg.Content.ContentStr != nil {
			text := msg.Content.ContentStr
			blockType := schemas.ResponsesInputMessageContentBlockTypeText
			if msg.Role != nil && *msg.Role == schemas.ResponsesInputMessageRoleAssistant {
				blockType = schemas.ResponsesOutputMessageContentTypeText
			}
			msg.Content = &schemas.ResponsesMessageContent{
				ContentBlocks: []schemas.ResponsesMessageContentBlock{{
					Type: blockType,
					Text: text,
				}},
			}
		}
	}
}

func resolveUnifiedCountTokensModelAndProvider(config *lib.Config, rawModel string) (schemas.ModelProvider, string, error) {
	rawModel = strings.TrimSpace(rawModel)
	if rawModel == "" {
		return "", "", fmt.Errorf("model is required")
	}

	provider, modelName := schemas.ParseModelString(rawModel, "")
	if provider == "" {
		if detected := detectCountTokensProvider(rawModel); detected != "" {
			provider = detected
			modelName = normalizeCountTokensModelForProvider(config, provider, rawModel)
		}
	} else {
		modelName = normalizeCountTokensModelForProvider(config, provider, modelName)
	}
	return provider, modelName, nil
}

func prepareUnifiedCountTokensRequest(ctx *fasthttp.RequestCtx, config *lib.Config, bifrostCtx *schemas.BifrostContext) (*schemas.BifrostResponsesRequest, error) {
	body := ctx.Request.Body()
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil, fmt.Errorf("request body is required")
	}

	switch detectCountTokensPayloadFormat(body) {
	case countTokensFormatOpenAIResponses:
		_, bifrostReq, err := prepareResponsesRequest(ctx, config)
		if err != nil {
			return nil, err
		}
		if bifrostReq.Provider == "" {
			if detected := detectCountTokensProvider(bifrostReq.Model); detected != "" {
				bifrostReq.Provider = detected
				bifrostReq.Model = normalizeCountTokensModelForProvider(config, detected, bifrostReq.Model)
			}
		} else {
			bifrostReq.Model = normalizeCountTokensModelForProvider(config, bifrostReq.Provider, bifrostReq.Model)
		}
		return bifrostReq, nil

	case countTokensFormatGemini:
		var geminiReq gemini.GeminiCountTokensRequest
		if err := sonic.Unmarshal(body, &geminiReq); err != nil {
			return nil, fmt.Errorf("invalid Gemini count tokens request: %w", err)
		}
		rawModel := strings.TrimSpace(geminiReq.Model)
		if rawModel == "" && geminiReq.GenerateContentRequest != nil {
			rawModel = strings.TrimSpace(geminiReq.GenerateContentRequest.Model)
		}
		provider, modelName, err := resolveUnifiedCountTokensModelAndProvider(config, rawModel)
		if err != nil {
			return nil, err
		}
		// Keep Gemini default when payload is in Gemini format and no other provider was matched.
		if provider == "" {
			provider = schemas.Gemini
			modelName = normalizeCountTokensModelForProvider(config, provider, modelName)
		}
		geminiReq.Model = modelName
		genReq := geminiReq.ToGeminiGenerationRequest()
		if genReq == nil || len(genReq.Contents) == 0 {
			return nil, fmt.Errorf("contents is required for Gemini count tokens request")
		}
		bifrostReq := genReq.ToBifrostResponsesRequest(bifrostCtx)
		if bifrostReq == nil {
			return nil, fmt.Errorf("failed to convert Gemini request")
		}
		bifrostReq.Provider = provider
		bifrostReq.Model = modelName
		if len(geminiReq.Fallbacks) > 0 {
			fallbacks, err := parseFallbacks(geminiReq.Fallbacks)
			if err != nil {
				return nil, err
			}
			bifrostReq.Fallbacks = fallbacks
		}
		return bifrostReq, nil

	case countTokensFormatAnthropic:
		var anthropicReq anthropic.AnthropicMessageRequest
		if err := sonic.Unmarshal(body, &anthropicReq); err != nil {
			return nil, fmt.Errorf("invalid Anthropic count tokens request: %w", err)
		}
		if len(anthropicReq.Messages) == 0 {
			return nil, fmt.Errorf("messages is required for Anthropic count tokens request")
		}
		provider, modelName, err := resolveUnifiedCountTokensModelAndProvider(config, anthropicReq.Model)
		if err != nil {
			return nil, err
		}
		anthropicReq.Model = modelName
		bifrostReq := anthropicReq.ToBifrostResponsesRequest(bifrostCtx)
		if bifrostReq == nil {
			return nil, fmt.Errorf("failed to convert Anthropic request")
		}
		normalizeAnthropicResponsesInputBlocks(bifrostReq)
		if provider != "" {
			bifrostReq.Provider = provider
		}
		bifrostReq.Model = modelName
		return bifrostReq, nil

	case countTokensFormatOpenAIChat:
		var chatReq ChatRequest
		if err := sonic.Unmarshal(body, &chatReq); err != nil {
			return nil, fmt.Errorf("invalid OpenAI chat count tokens request: %w", err)
		}
		if len(chatReq.Messages) == 0 {
			return nil, fmt.Errorf("messages is required for count tokens request")
		}
		provider, modelName, err := resolveUnifiedCountTokensModelAndProvider(config, chatReq.Model)
		if err != nil {
			return nil, err
		}
		fallbacks, err := parseFallbacks(chatReq.Fallbacks)
		if err != nil {
			return nil, err
		}
		var input []schemas.ResponsesMessage
		for i := range chatReq.Messages {
			input = append(input, chatReq.Messages[i].ToResponsesMessages()...)
		}
		if len(input) == 0 {
			return nil, fmt.Errorf("messages could not be converted for count tokens request")
		}
		var params *schemas.ResponsesParameters
		if chatReq.ChatParameters != nil && len(chatReq.ChatParameters.ExtraParams) > 0 {
			params = &schemas.ResponsesParameters{
				ExtraParams: chatReq.ChatParameters.ExtraParams,
			}
		}
		return &schemas.BifrostResponsesRequest{
			Provider:  provider,
			Model:     modelName,
			Input:     input,
			Params:    params,
			Fallbacks: fallbacks,
		}, nil

	default:
		return nil, fmt.Errorf("unsupported count tokens request format")
	}
}

func shouldRetryCountTokensOnDetectedProvider(bifrostErr *schemas.BifrostError) bool {
	if bifrostErr == nil || bifrostErr.Error == nil || bifrostErr.Error.Code == nil {
		return false
	}
	switch *bifrostErr.Error.Code {
	case "unsupported_operation", "no_key_supports_model":
		return true
	default:
		return false
	}
}

func applyCountTokenRule(ctx *fasthttp.RequestCtx, config *lib.Config, engine *counttoken.Engine, bifrostCtx *schemas.BifrostContext, bifrostReq *schemas.BifrostResponsesRequest) bool {
	if engine == nil || !engine.HasRules() || bifrostReq == nil {
		return false
	}

	var headers map[string]string
	if ctx != nil {
		headers = make(map[string]string)
		for key, value := range ctx.Request.Header.All() {
			headers[strings.ToLower(string(key))] = string(value)
		}
	}

	decision := engine.Evaluate(&counttoken.EvaluationContext{
		Model:    bifrostReq.Model,
		Provider: string(bifrostReq.Provider),
		Headers:  headers,
	})
	if decision == nil {
		return false
	}

	if targetProv := strings.TrimSpace(decision.TargetProvider); targetProv != "" {
		bifrostReq.Provider = schemas.ModelProvider(targetProv)
	}
	if targetModel := strings.TrimSpace(decision.TargetModel); targetModel != "" {
		bifrostReq.Model = normalizeCountTokensModelForProvider(config, bifrostReq.Provider, targetModel)
	} else {
		bifrostReq.Model = normalizeCountTokensModelForProvider(config, bifrostReq.Provider, bifrostReq.Model)
	}
	bifrostReq.Fallbacks = nil

	if bifrostCtx != nil {
		if targetKeyID := strings.TrimSpace(decision.TargetKeyID); targetKeyID != "" {
			bifrostCtx.SetValue(schemas.BifrostContextKeyAPIKeyID, targetKeyID)
		}
		bifrostCtx.SetValue(schemas.BifrostContextKeyCountTokenRuleMatched, true)
	}
	return true
}

// unifiedCountTokens handles POST /v1/count_tokens.
// It accepts OpenAI (Responses or Chat), Anthropic Messages, and Gemini countTokens payloads,
// applies dedicated count token routing rules when matched, otherwise detects the target provider
// from the model name and reroutes alias-resolved models whose target provider does not support
// count_tokens (e.g., coarena -> gemini).
func (h *CompletionHandler) unifiedCountTokens(ctx *fasthttp.RequestCtx) {
	bifrostCtx, cancel := lib.ConvertToBifrostContext(ctx, h.config)
	if bifrostCtx == nil {
		SendError(ctx, fasthttp.StatusBadRequest, "Failed to convert context")
		return
	}
	defer cancel()

	bifrostReq, err := prepareUnifiedCountTokensRequest(ctx, h.config, bifrostCtx)
	if err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	ruleMatched := applyCountTokenRule(ctx, h.config, h.countTokenEngine, bifrostCtx, bifrostReq)

	response, bifrostErr := h.client.CountTokensRequest(bifrostCtx, bifrostReq)
	if !ruleMatched && bifrostErr != nil && shouldRetryCountTokensOnDetectedProvider(bifrostErr) {
		resolvedModel := strings.TrimSpace(bifrostErr.ExtraFields.ResolvedModelUsed)
		if resolvedModel == "" {
			resolvedModel = bifrostReq.Model
		}
		detectedProvider := detectCountTokensProvider(resolvedModel)
		if detectedProvider != "" {
			normalizedModel := normalizeCountTokensModelForProvider(h.config, detectedProvider, resolvedModel)
			if detectedProvider != bifrostErr.ExtraFields.Provider || normalizedModel != bifrostReq.Model {
				if retryCtx, retryCancel := lib.ConvertToBifrostContext(ctx, h.config); retryCtx != nil {
					retryReq := *bifrostReq
					retryReq.Provider = detectedProvider
					retryReq.Model = normalizedModel
					retryReq.Fallbacks = nil
					retryResp, retryErr := h.client.CountTokensRequest(retryCtx, &retryReq)
					if retryErr == nil && retryResp != nil {
						lib.ApplyBifrostResponseHeaders(ctx, retryCtx, retryResp.ExtraFields)
						if streamLargeResponseIfActive(ctx, retryCtx) {
							retryCancel()
							return
						}
						SendJSON(ctx, retryResp)
						retryCancel()
						return
					}
					if retryErr != nil {
						bifrostErr = retryErr
						bifrostCtx = retryCtx
						defer retryCancel()
					} else {
						retryCancel()
					}
				}
			}
		}
	}

	if bifrostErr != nil {
		forwardProviderHeadersFromContext(ctx, bifrostCtx)
		SendBifrostError(ctx, bifrostErr)
		return
	}

	lib.ApplyBifrostResponseHeaders(ctx, bifrostCtx, response.ExtraFields)
	if streamLargeResponseIfActive(ctx, bifrostCtx) {
		return
	}
	SendJSON(ctx, response)
}
