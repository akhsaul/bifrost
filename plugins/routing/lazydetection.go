package routing

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/kvstore"
	"github.com/maximhq/bifrost/framework/modelcatalog"
)

const (
	routingTotalTokensKind    = "routing-total-tokens"
	defaultCountTokensTimeout = 2 * time.Second
)

// CountTokensRequestExecutor invokes the count_tokens endpoint on the bifrost
// client. Wired by the HTTP server after the bifrost client is constructed.
type CountTokensRequestExecutor func(ctx *schemas.BifrostContext, req *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError)

// CountTokensExecutorSetter is implemented by routing plugins that accept a
// CountTokensRequestExecutor.
type CountTokensExecutorSetter interface {
	SetCountTokensRequestExecutor(CountTokensRequestExecutor)
}

// ModelCatalogSetter is implemented by routing plugins that accept a ModelCatalog
// for resolving token-counting providers when model families are unrecognized.
type ModelCatalogSetter interface {
	SetModelCatalog(*modelcatalog.ModelCatalog)
}

// SetCountTokensRequestExecutor wires up the function used to count input tokens
// on the first turn of a session when a routing rule references total_tokens.
func (p *RoutingPlugin) SetCountTokensRequestExecutor(executor CountTokensRequestExecutor) {
	if executor == nil {
		p.countTokensRequestExecutor.Store(nil)
		return
	}
	p.countTokensRequestExecutor.Store(&executor)
}

func (p *RoutingPlugin) countTokensExecutor() CountTokensRequestExecutor {
	if ptr := p.countTokensRequestExecutor.Load(); ptr != nil {
		return *ptr
	}
	return nil
}

// SetModelCatalog supplies the model catalog used as a fallback when resolving
// the token-counting provider for an unrecognized model name.
func (p *RoutingPlugin) SetModelCatalog(catalog *modelcatalog.ModelCatalog) {
	if catalog == nil {
		p.modelCatalog.Store(nil)
		return
	}
	p.modelCatalog.Store(catalog)
}

// sessionTokenStore keeps the latest provider-reported total_tokens per session
// (and subagent, via complexityStateKey) so turn 2+ reuse response usage metadata
// without calling CountTokensRequest again.
type sessionTokenStore struct {
	store schemas.KVStore
}

func sessionTokenKey(ctx *schemas.BifrostContext) string {
	return complexityStateKey(ctx, routingTotalTokensKind)
}

func (s *sessionTokenStore) load(key string) (int, bool, error) {
	if s == nil || s.store == nil {
		return 0, false, nil
	}
	raw, err := s.store.Get(key)
	if errors.Is(err, kvstore.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	switch v := raw.(type) {
	case int:
		return v, v > 0, nil
	case int64:
		return int(v), v > 0, nil
	case float64:
		return int(v), int(v) > 0, nil
	case string:
		n, convErr := strconv.Atoi(strings.TrimSpace(v))
		if convErr != nil {
			return 0, false, convErr
		}
		return n, n > 0, nil
	case []byte:
		var n int
		if err := json.Unmarshal(v, &n); err == nil {
			return n, n > 0, nil
		}
		n, convErr := strconv.Atoi(strings.TrimSpace(string(v)))
		if convErr != nil {
			return 0, false, convErr
		}
		return n, n > 0, nil
	default:
		return 0, false, fmt.Errorf("unexpected stored token count type %T", raw)
	}
}

func (s *sessionTokenStore) save(key string, totalTokens int, ttl time.Duration) error {
	if s == nil || s.store == nil || totalTokens <= 0 {
		return nil
	}
	if ttl <= 0 {
		ttl = schemas.DefaultSessionStickyTTL
	}
	return s.store.SetWithTTL(key, strconv.Itoa(totalTokens), ttl)
}

// extractRequestEffort extracts the reasoning effort level from a normalized
// BifrostRequest without mutating it.
func extractRequestEffort(req *schemas.BifrostRequest) string {
	if req == nil {
		return ""
	}
	if req.ChatRequest != nil && req.ChatRequest.Params != nil &&
		req.ChatRequest.Params.Reasoning != nil && req.ChatRequest.Params.Reasoning.Effort != nil {
		return strings.ToLower(strings.TrimSpace(*req.ChatRequest.Params.Reasoning.Effort))
	}
	if req.ResponsesRequest != nil {
		// Check trailing per-message output_config.effort overrides first.
		for i := len(req.ResponsesRequest.Input) - 1; i >= 0; i-- {
			msg := req.ResponsesRequest.Input[i]
			if msg.OutputConfig != nil && msg.OutputConfig.Effort != nil {
				if effort := strings.ToLower(strings.TrimSpace(*msg.OutputConfig.Effort)); effort != "" {
					return effort
				}
			}
		}
		if req.ResponsesRequest.Params != nil && req.ResponsesRequest.Params.Reasoning != nil && req.ResponsesRequest.Params.Reasoning.Effort != nil {
			return strings.ToLower(strings.TrimSpace(*req.ResponsesRequest.Params.Reasoning.Effort))
		}
	}
	return ""
}

// extractLastUserMessage returns the latest non-empty user-role message text
// from Chat, Responses, or TextCompletion requests.
func extractLastUserMessage(req *schemas.BifrostRequest) string {
	if req == nil {
		return ""
	}
	switch {
	case req.ChatRequest != nil:
		for i := len(req.ChatRequest.Input) - 1; i >= 0; i-- {
			msg := req.ChatRequest.Input[i]
			if msg.Role != schemas.ChatMessageRoleUser {
				continue
			}
			if text := strings.TrimSpace(extractChatContentText(msg.Content)); text != "" {
				return text
			}
		}
	case req.ResponsesRequest != nil:
		for i := len(req.ResponsesRequest.Input) - 1; i >= 0; i-- {
			msg := req.ResponsesRequest.Input[i]
			if msg.Role == nil || *msg.Role != schemas.ResponsesInputMessageRoleUser {
				continue
			}
			if text := strings.TrimSpace(extractResponsesContentText(msg.Content)); text != "" {
				return text
			}
		}
	case req.TextCompletionRequest != nil:
		if req.TextCompletionRequest.Input != nil && req.TextCompletionRequest.Input.PromptStr != nil {
			return strings.TrimSpace(*req.TextCompletionRequest.Input.PromptStr)
		}
	}
	return ""
}

func extractChatContentText(content *schemas.ChatMessageContent) string {
	if content == nil {
		return ""
	}
	if content.ContentStr != nil {
		return *content.ContentStr
	}
	var parts []string
	for _, block := range content.ContentBlocks {
		if (block.Type == "" || block.Type == schemas.ChatContentBlockTypeText) && block.Text != nil && *block.Text != "" {
			parts = append(parts, *block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func extractResponsesContentText(content *schemas.ResponsesMessageContent) string {
	if content == nil {
		return ""
	}
	if content.ContentStr != nil {
		return *content.ContentStr
	}
	var parts []string
	for _, block := range content.ContentBlocks {
		if (block.Type == "" ||
			block.Type == schemas.ResponsesInputMessageContentBlockTypeText ||
			block.Type == schemas.ResponsesOutputMessageContentTypeText) &&
			block.Text != nil && *block.Text != "" {
			parts = append(parts, *block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// ComputeTotalTokensForRequest exposes lazy token count calculation for proxy rule evaluation.
func (p *RoutingPlugin) ComputeTotalTokensForRequest(
	ctx *schemas.BifrostContext,
	req *schemas.BifrostRequest,
	currentProvider schemas.ModelProvider,
	currentModel string,
) (int64, bool) {
	if p == nil || ctx == nil || req == nil {
		return 0, false
	}
	return p.computeTotalTokens(ctx, req, currentProvider, currentModel)
}

// computeTotalTokens returns the total token count for the request.
// On turn 2+ of a session, it reuses the provider-reported usage metadata cached
// in KVStore by PostLLMHook. On turn 1 (or when no session is cached), it invokes
// CountTokensRequest once against the provider matching the model's format.
func (p *RoutingPlugin) computeTotalTokens(
	ctx *schemas.BifrostContext,
	req *schemas.BifrostRequest,
	currentProvider schemas.ModelProvider,
	currentModel string,
) (int64, bool) {
	if ctx == nil || req == nil {
		return 0, false
	}
	sessionID, _ := ctx.Value(schemas.BifrostContextKeySessionID).(string)
	if sessionID != "" && p.tokenStore != nil {
		if tokens, found, err := p.tokenStore.load(sessionTokenKey(ctx)); err != nil {
			if p.logger != nil {
				p.logger.Warn("[Routing] failed to load session total_tokens: %v", err)
			}
		} else if found && tokens > 0 {
			ctx.AppendRoutingEngineLog(schemas.RoutingEngineRoutingRule, schemas.LogLevelInfo,
				fmt.Sprintf("Routing total_tokens reused from session usage metadata: total_tokens=%d", tokens))
			return int64(tokens), true
		}
	}

	executor := p.countTokensExecutor()
	if executor == nil {
		return 0, false
	}

	targetProvider, targetModel := resolveCountTokensTarget(ctx, currentProvider, currentModel, p.modelCatalog.Load())
	if targetProvider == "" || targetModel == "" {
		return 0, false
	}

	countReq := buildCountTokensResponsesRequest(req, targetProvider, targetModel)
	if countReq == nil {
		return 0, false
	}

	countCtx := schemas.NewBifrostContext(ctx, time.Now().Add(defaultCountTokensTimeout))
	defer countCtx.Cancel()
	bifrost.PrepareContextForInternalRequest(countCtx)

	resp, bifrostErr := executor(countCtx, countReq)
	if bifrostErr != nil || resp == nil {
		if bifrostErr != nil {
			ctx.AppendRoutingEngineLog(schemas.RoutingEngineRoutingRule, schemas.LogLevelWarn,
				fmt.Sprintf("Routing total_tokens count call to %s/%s failed: %s", targetProvider, targetModel, bifrostErr.GetErrorString()))
		}
		return 0, false
	}

	tokens := resp.InputTokens
	if resp.TotalTokens != nil && *resp.TotalTokens > 0 {
		tokens = *resp.TotalTokens
	}
	if tokens <= 0 {
		return 0, false
	}

	if sessionID != "" && p.tokenStore != nil {
		if err := p.tokenStore.save(sessionTokenKey(ctx), tokens, complexityTurnTierTTL(ctx)); err != nil && p.logger != nil {
			p.logger.Warn("[Routing] failed to save initial session total_tokens: %v", err)
		}
	}

	ctx.AppendRoutingEngineLog(schemas.RoutingEngineRoutingRule, schemas.LogLevelInfo,
		fmt.Sprintf("Routing total_tokens counted via %s/%s: total_tokens=%d", targetProvider, targetModel, tokens))
	return int64(tokens), true
}

var integrationTypeToCountProvider = map[string]schemas.ModelProvider{
	"openai":    schemas.OpenAI,
	"anthropic": schemas.Anthropic,
	"genai":     schemas.Gemini,
	"bedrock":   schemas.Bedrock,
	"cohere":    schemas.Cohere,
}

// resolveCountTokensTarget picks the provider and bare model name for CountTokensRequest
// based on model family ("gemini" -> gemini, "claude" -> anthropic, "gpt"/"o1"/"o3"/"o4" -> openai),
// falling back to the request provider, model catalog, or ingress integration type.
func resolveCountTokensTarget(
	ctx *schemas.BifrostContext,
	currentProvider schemas.ModelProvider,
	currentModel string,
	catalog *modelcatalog.ModelCatalog,
) (schemas.ModelProvider, string) {
	parsedProvider, bareModel := schemas.ParseModelString(currentModel, "")
	if bareModel == "" {
		bareModel = strings.TrimSpace(currentModel)
	}
	if bareModel == "" {
		return "", ""
	}

	lower := strings.ToLower(bareModel)
	switch {
	case strings.Contains(lower, "gemini"):
		return schemas.Gemini, bareModel
	case strings.Contains(lower, "claude"):
		return schemas.Anthropic, bareModel
	case strings.Contains(lower, "gpt"),
		strings.Contains(lower, "chatgpt"),
		hasOpenAIReasoningModelPrefix(lower):
		return schemas.OpenAI, bareModel
	}

	if currentProvider != "" {
		return currentProvider, bareModel
	}
	if parsedProvider != "" {
		return parsedProvider, bareModel
	}
	if catalog != nil {
		if providers := catalog.GetProvidersForModel(bareModel); len(providers) > 0 {
			return providers[0], bareModel
		}
	}
	if ctx != nil {
		if integrationType, _ := ctx.Value(schemas.BifrostContextKeyIntegrationType).(string); integrationType != "" {
			if prov, ok := integrationTypeToCountProvider[strings.ToLower(integrationType)]; ok {
				return prov, bareModel
			}
		}
	}
	return "", ""
}

func hasOpenAIReasoningModelPrefix(lowerModel string) bool {
	for _, prefix := range []string{"o1-", "o1_", "o3-", "o3_", "o4-", "o4_"} {
		if strings.HasPrefix(lowerModel, prefix) {
			return true
		}
	}
	return lowerModel == "o1" || lowerModel == "o3" || lowerModel == "o4"
}

func buildCountTokensResponsesRequest(
	req *schemas.BifrostRequest,
	provider schemas.ModelProvider,
	model string,
) *schemas.BifrostResponsesRequest {
	if req == nil {
		return nil
	}
	switch {
	case req.ResponsesRequest != nil:
		cp := *req.ResponsesRequest
		cp.Provider = provider
		cp.Model = model
		cp.Fallbacks = nil
		return &cp
	case req.ChatRequest != nil:
		converted := req.ChatRequest.ToResponsesRequest()
		if converted == nil {
			return nil
		}
		converted.Provider = provider
		converted.Model = model
		converted.Fallbacks = nil
		return converted
	case req.TextCompletionRequest != nil:
		if req.TextCompletionRequest.Input == nil || req.TextCompletionRequest.Input.PromptStr == nil {
			return nil
		}
		prompt := *req.TextCompletionRequest.Input.PromptStr
		if strings.TrimSpace(prompt) == "" {
			return nil
		}
		return &schemas.BifrostResponsesRequest{
			Provider: provider,
			Model:    model,
			Input: []schemas.ResponsesMessage{
				{
					Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
					Content: &schemas.ResponsesMessageContent{ContentStr: &prompt},
				},
			},
		}
	default:
		return nil
	}
}

// persistSessionTotalTokens saves the provider-reported total_tokens from
// response usage metadata into the session KVStore so subsequent turns reuse it.
func (p *RoutingPlugin) persistSessionTotalTokens(ctx *schemas.BifrostContext, resp *schemas.BifrostResponse) {
	if p == nil || p.tokenStore == nil || ctx == nil || resp == nil {
		return
	}
	sessionID, _ := ctx.Value(schemas.BifrostContextKeySessionID).(string)
	if sessionID == "" {
		return
	}
	totalTokens := extractResponseTotalTokens(resp)
	if totalTokens <= 0 {
		return
	}
	if err := p.tokenStore.save(sessionTokenKey(ctx), totalTokens, complexityTurnTierTTL(ctx)); err != nil && p.logger != nil {
		p.logger.Warn("[Routing] failed to persist session total_tokens: %v", err)
	}
}

func extractResponseTotalTokens(resp *schemas.BifrostResponse) int {
	if resp == nil {
		return 0
	}
	var usage *schemas.BifrostLLMUsage
	switch {
	case resp.ChatResponse != nil && resp.ChatResponse.Usage != nil:
		usage = resp.ChatResponse.Usage
	case resp.TextCompletionResponse != nil && resp.TextCompletionResponse.Usage != nil:
		usage = resp.TextCompletionResponse.Usage
	case resp.PassthroughResponse != nil && resp.PassthroughResponse.PassthroughUsage != nil && resp.PassthroughResponse.PassthroughUsage.LLMUsage != nil:
		usage = resp.PassthroughResponse.PassthroughUsage.LLMUsage
	}
	if usage != nil {
		if usage.TotalTokens > 0 {
			return usage.TotalTokens
		}
		if sum := usage.PromptTokens + usage.CompletionTokens; sum > 0 {
			return sum
		}
	}
	// Responses API uses InputTokens / OutputTokens / TotalTokens on ResponsesResponseUsage.
	var rUsage *schemas.ResponsesResponseUsage
	switch {
	case resp.ResponsesResponse != nil && resp.ResponsesResponse.Usage != nil:
		rUsage = resp.ResponsesResponse.Usage
	case resp.ResponsesStreamResponse != nil && resp.ResponsesStreamResponse.Response != nil && resp.ResponsesStreamResponse.Response.Usage != nil:
		rUsage = resp.ResponsesStreamResponse.Response.Usage
	}
	if rUsage != nil {
		if rUsage.TotalTokens > 0 {
			return rUsage.TotalTokens
		}
		if sum := rUsage.InputTokens + rUsage.OutputTokens; sum > 0 {
			return sum
		}
	}
	return 0
}
