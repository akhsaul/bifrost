package routing

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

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

// CountTokenRuleDecision describes the count-token target selected by a Count Token Rule.
type CountTokenRuleDecision struct {
	RuleID         string
	RuleName       string
	TargetProvider schemas.ModelProvider
	TargetModel    string
	TargetKeyID    string
}

// CountTokenRuleResolver evaluates Count Token Rules for a routing/proxy total_tokens lookup.
// Implementations must return nil when no enabled rule matches.
type CountTokenRuleResolver func(
	ctx *schemas.BifrostContext,
	provider schemas.ModelProvider,
	model string,
	headers map[string]string,
) *CountTokenRuleDecision

// CountTokenRuleResolverSetter is implemented by routing plugins that support Count Token Rules.
type CountTokenRuleResolverSetter interface {
	SetCountTokenRuleResolver(CountTokenRuleResolver)
}

// SetCountTokenRuleResolver wires up the Count Token Rule resolver used during
// Turn-1 total_tokens evaluation.
func (p *RoutingPlugin) SetCountTokenRuleResolver(resolver CountTokenRuleResolver) {
	if resolver == nil {
		p.countTokenRuleResolver.Store(nil)
		return
	}
	p.countTokenRuleResolver.Store(&resolver)
}

func (p *RoutingPlugin) countTokenRuleResolverValue() CountTokenRuleResolver {
	if ptr := p.countTokenRuleResolver.Load(); ptr != nil {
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

// ComputeTotalTokensForRequest exposes lazy token count calculation for routing and proxy rule evaluation.
func (p *RoutingPlugin) ComputeTotalTokensForRequest(
	ctx *schemas.BifrostContext,
	req *schemas.BifrostRequest,
	currentProvider schemas.ModelProvider,
	currentModel string,
	engine string,
) (int64, bool) {
	if p == nil || ctx == nil || req == nil {
		return 0, false
	}
	return p.computeTotalTokens(ctx, req, currentProvider, currentModel, engine)
}

// computeTotalTokens returns the total token count for the request.
// On turn 2+ of a session, it computes an incremental estimate from the stored baseline
// without calling CountTokensRequest again. On turn 1 (or when no session baseline is cached),
// it resolves the token-counting target via Count Token Rules first, falling back to
// heuristic provider resolution only when no rule matches.
func (p *RoutingPlugin) computeTotalTokens(
	ctx *schemas.BifrostContext,
	req *schemas.BifrostRequest,
	currentProvider schemas.ModelProvider,
	currentModel string,
	engine string,
) (int64, bool) {
	if ctx == nil || req == nil {
		return 0, false
	}
	if engine == "" {
		engine = schemas.RoutingEngineRoutingRule
	}

	sessionID, _ := ctx.Value(schemas.BifrostContextKeySessionID).(string)
	if sessionID != "" && p.tokenStore != nil {
		if prev, found, err := p.tokenStore.load(sessionTokenKey(ctx)); err != nil {
			if p.logger != nil {
				p.logger.Warn("[Routing] failed to load session total_tokens: %v", err)
			}
		} else if found && prev > 0 {
			kind, charCount := classifyTrailingTurnItem(req)
			var next int
			switch kind {
			case turnItemUser:
				next = prev + prev/10
				ctx.AppendRoutingEngineLog(engine, schemas.LogLevelInfo,
					fmt.Sprintf("Routing total_tokens estimated for Turn 2+ (user_plus_10pct): prev=%d, total_tokens=%d", prev, next))
			case turnItemNonUser:
				next = prev + charCount/4
				ctx.AppendRoutingEngineLog(engine, schemas.LogLevelInfo,
					fmt.Sprintf("Routing total_tokens estimated for Turn 2+ (non_user_chars_div_4): prev=%d, chars=%d, total_tokens=%d", prev, charCount, next))
			default:
				next = prev
				ctx.AppendRoutingEngineLog(engine, schemas.LogLevelInfo,
					fmt.Sprintf("Routing total_tokens preserved for Turn 2+ (empty): prev=%d, total_tokens=%d", prev, next))
			}
			if err := p.tokenStore.save(sessionTokenKey(ctx), next, complexityTurnTierTTL(ctx)); err != nil && p.logger != nil {
				p.logger.Warn("[Routing] failed to save Turn 2+ session total_tokens: %v", err)
			}
			return int64(next), true
		}
	}

	executor := p.countTokensExecutor()
	if executor == nil {
		return 0, false
	}

	var matchedRule *CountTokenRuleDecision
	if resolver := p.countTokenRuleResolverValue(); resolver != nil {
		headers, _ := ctx.Value(schemas.BifrostContextKeyRequestHeaders).(map[string]string)
		matchedRule = resolver(ctx, currentProvider, currentModel, headers)
	}

	var targetProvider schemas.ModelProvider
	var targetModel string
	var targetKeyID string
	if matchedRule != nil {
		targetProvider = matchedRule.TargetProvider
		targetModel = strings.TrimSpace(matchedRule.TargetModel)
		if targetModel == "" {
			if _, bare := schemas.ParseModelString(currentModel, targetProvider); bare != "" {
				targetModel = bare
			} else {
				targetModel = strings.TrimSpace(currentModel)
			}
		}
		targetKeyID = strings.TrimSpace(matchedRule.TargetKeyID)
		if targetProvider == "" || targetModel == "" {
			ctx.AppendRoutingEngineLog(engine, schemas.LogLevelWarn,
				fmt.Sprintf("Routing total_tokens count_token_rule %q matched with incomplete target (provider=%q, model=%q); treating total_tokens as unavailable",
					matchedRule.RuleName, targetProvider, targetModel))
			return 0, false
		}
	} else {
		targetProvider, targetModel = resolveCountTokensTarget(ctx, currentProvider, currentModel, p.modelCatalog.Load())
		if targetProvider == "" || targetModel == "" {
			ctx.AppendRoutingEngineLog(engine, schemas.LogLevelWarn,
				fmt.Sprintf("Routing total_tokens fallback could not resolve count_tokens target for provider=%q, model=%q", currentProvider, currentModel))
			return 0, false
		}
	}

	countReq := buildCountTokensResponsesRequest(req, targetProvider, targetModel)
	if countReq == nil {
		if matchedRule != nil {
			ctx.AppendRoutingEngineLog(engine, schemas.LogLevelWarn,
				fmt.Sprintf("Routing total_tokens count_token_rule %q failed to build CountTokensRequest for %s/%s",
					matchedRule.RuleName, targetProvider, targetModel))
		}
		return 0, false
	}

	countCtx := schemas.NewBifrostContext(ctx, time.Now().Add(defaultCountTokensTimeout))
	defer countCtx.Cancel()
	bifrost.PrepareContextForInternalRequest(countCtx)
	if matchedRule != nil {
		countCtx.SetValue(schemas.BifrostContextKeyCountTokenRuleMatched, true)
		if targetKeyID != "" {
			countCtx.SetValue(schemas.BifrostContextKeyAPIKeyID, targetKeyID)
		}
	}

	resp, bifrostErr := executor(countCtx, countReq)
	if bifrostErr != nil || resp == nil {
		errMsg := "empty response"
		if bifrostErr != nil {
			errMsg = bifrostErr.GetErrorString()
		}
		if matchedRule != nil {
			ctx.AppendRoutingEngineLog(engine, schemas.LogLevelWarn,
				fmt.Sprintf("Routing total_tokens count_token_rule %q count call to %s/%s failed: %s",
					matchedRule.RuleName, targetProvider, targetModel, errMsg))
		} else {
			ctx.AppendRoutingEngineLog(engine, schemas.LogLevelWarn,
				fmt.Sprintf("Routing total_tokens fallback count call to %s/%s failed: %s",
					targetProvider, targetModel, errMsg))
		}
		return 0, false
	}

	tokens := resp.InputTokens
	if resp.TotalTokens != nil && *resp.TotalTokens > 0 {
		tokens = *resp.TotalTokens
	}
	if tokens <= 0 {
		if matchedRule != nil {
			ctx.AppendRoutingEngineLog(engine, schemas.LogLevelWarn,
				fmt.Sprintf("Routing total_tokens count_token_rule %q returned non-positive count (%d) from %s/%s",
					matchedRule.RuleName, tokens, targetProvider, targetModel))
		} else {
			ctx.AppendRoutingEngineLog(engine, schemas.LogLevelWarn,
				fmt.Sprintf("Routing total_tokens fallback returned non-positive count (%d) from %s/%s",
					tokens, targetProvider, targetModel))
		}
		return 0, false
	}

	if sessionID != "" && p.tokenStore != nil {
		if err := p.tokenStore.save(sessionTokenKey(ctx), tokens, complexityTurnTierTTL(ctx)); err != nil && p.logger != nil {
			p.logger.Warn("[Routing] failed to save initial session total_tokens: %v", err)
		}
	}

	if matchedRule != nil {
		ctx.AppendRoutingEngineLog(engine, schemas.LogLevelInfo,
			fmt.Sprintf("Routing total_tokens counted via count_token_rule %q (%s/%s): total_tokens=%d",
				matchedRule.RuleName, targetProvider, targetModel, tokens))
	} else {
		ctx.AppendRoutingEngineLog(engine, schemas.LogLevelInfo,
			fmt.Sprintf("Routing total_tokens counted via fallback %s/%s: total_tokens=%d",
				targetProvider, targetModel, tokens))
	}
	return int64(tokens), true
}

type turnItemKind uint8

const (
	turnItemEmpty turnItemKind = iota
	turnItemUser
	turnItemNonUser
)

// classifyTrailingTurnItem inspects the normalized trailing item of req (read-only)
// and classifies it as empty, user message (+10%), or non-user content (+chars/4).
func classifyTrailingTurnItem(req *schemas.BifrostRequest) (turnItemKind, int) {
	if req == nil {
		return turnItemEmpty, 0
	}
	switch {
	case req.ResponsesRequest != nil:
		input := req.ResponsesRequest.Input
		if len(input) == 0 {
			return turnItemEmpty, 0
		}
		last := &input[len(input)-1]
		isUserMsg := (last.Type == nil || *last.Type == "" || *last.Type == schemas.ResponsesMessageTypeMessage) &&
			last.Role != nil && *last.Role == schemas.ResponsesInputMessageRoleUser
		if isUserMsg {
			return turnItemUser, 0
		}
		return turnItemNonUser, countTrailingResponsesItemChars(last)

	case req.ChatRequest != nil:
		input := req.ChatRequest.Input
		if len(input) == 0 {
			return turnItemEmpty, 0
		}
		last := &input[len(input)-1]
		if last.Role == schemas.ChatMessageRoleUser {
			return turnItemUser, 0
		}
		return turnItemNonUser, countTrailingChatItemChars(last)

	case req.TextCompletionRequest != nil:
		if req.TextCompletionRequest.Input != nil && req.TextCompletionRequest.Input.PromptStr != nil &&
			strings.TrimSpace(*req.TextCompletionRequest.Input.PromptStr) != "" {
			return turnItemUser, 0
		}
		return turnItemEmpty, 0

	default:
		return turnItemEmpty, 0
	}
}

func addRuneCountPtr(total *int, s *string) {
	if s != nil {
		*total += utf8.RuneCountInString(*s)
	}
}

func addRuneCountStr(total *int, s string) {
	if s != "" {
		*total += utf8.RuneCountInString(s)
	}
}

func countResponsesContentBlocksChars(blocks []schemas.ResponsesMessageContentBlock) int {
	total := 0
	for i := range blocks {
		b := &blocks[i]
		addRuneCountPtr(&total, b.Text)
		if b.ResponsesOutputMessageContentRefusal != nil {
			addRuneCountStr(&total, b.Refusal)
		}
		if b.ResponsesOutputMessageContentRenderedContent != nil {
			addRuneCountStr(&total, b.RenderedContent)
		}
		if b.ResponsesOutputMessageContentCompaction != nil {
			addRuneCountStr(&total, b.Summary)
		}
		addRuneCountPtr(&total, b.ToolName)
	}
	return total
}

func countTrailingResponsesItemChars(msg *schemas.ResponsesMessage) int {
	if msg == nil {
		return 0
	}
	total := 0
	if msg.Content != nil {
		addRuneCountPtr(&total, msg.Content.ContentStr)
		total += countResponsesContentBlocksChars(msg.Content.ContentBlocks)
	}
	if msg.ResponsesReasoning != nil {
		for i := range msg.Summary {
			addRuneCountStr(&total, msg.Summary[i].Text)
		}
	}
	if msg.ResponsesToolMessage != nil {
		addRuneCountPtr(&total, msg.Name)
		addRuneCountPtr(&total, msg.Namespace)
		addRuneCountPtr(&total, msg.Arguments)
		if msg.Output != nil {
			addRuneCountPtr(&total, msg.Output.ResponsesToolCallOutputStr)
			total += countResponsesContentBlocksChars(msg.Output.ResponsesFunctionToolCallOutputBlocks)
			for i := range msg.Output.ResponsesShellCallOutput {
				addRuneCountStr(&total, msg.Output.ResponsesShellCallOutput[i].Stdout)
				addRuneCountStr(&total, msg.Output.ResponsesShellCallOutput[i].Stderr)
			}
		}
		if msg.Action != nil {
			addRuneCountPtr(&total, msg.Action.ResponsesToolCallActionStr)
			if a := msg.Action.ResponsesWebSearchToolCallAction; a != nil {
				addRuneCountPtr(&total, a.Query)
				addRuneCountPtr(&total, a.URL)
				addRuneCountPtr(&total, a.Pattern)
				for _, q := range a.Queries {
					addRuneCountStr(&total, q)
				}
				for _, q := range a.ImageQueries {
					addRuneCountStr(&total, q)
				}
			}
			if a := msg.Action.ResponsesWebFetchToolCallAction; a != nil {
				addRuneCountStr(&total, a.URL)
			}
			if a := msg.Action.ResponsesLocalShellToolCallAction; a != nil {
				for _, cmd := range a.Command {
					addRuneCountStr(&total, cmd)
				}
				addRuneCountPtr(&total, a.WorkingDirectory)
			}
			if a := msg.Action.ResponsesShellToolCallAction; a != nil {
				for _, cmd := range a.Commands {
					addRuneCountStr(&total, cmd)
				}
			}
			if a := msg.Action.ResponsesMCPApprovalRequestAction; a != nil {
				addRuneCountStr(&total, a.Name)
				addRuneCountStr(&total, a.ServerLabel)
				addRuneCountStr(&total, a.Arguments)
			}
			if a := msg.Action.ResponsesComputerToolCallAction; a != nil {
				addRuneCountPtr(&total, a.Text)
				for _, k := range a.Keys {
					addRuneCountStr(&total, k)
				}
			}
		}
		if msg.ResponsesCustomToolCall != nil {
			addRuneCountStr(&total, msg.ResponsesCustomToolCall.Input)
		}
		if msg.ResponsesCodeInterpreterToolCall != nil {
			addRuneCountPtr(&total, msg.ResponsesCodeInterpreterToolCall.Code)
			for i := range msg.ResponsesCodeInterpreterToolCall.Outputs {
				out := &msg.ResponsesCodeInterpreterToolCall.Outputs[i]
				if out.ResponsesCodeInterpreterOutputLogs != nil {
					addRuneCountStr(&total, out.ResponsesCodeInterpreterOutputLogs.Logs)
				}
				if out.ResponsesCodeInterpreterOutputImage != nil {
					addRuneCountStr(&total, out.ResponsesCodeInterpreterOutputImage.URL)
				}
			}
		}
		if msg.ResponsesApplyPatchCall != nil && msg.ResponsesApplyPatchCall.Operation != nil {
			op := msg.ResponsesApplyPatchCall.Operation
			addRuneCountStr(&total, op.Type)
			addRuneCountStr(&total, op.Path)
			addRuneCountPtr(&total, op.Diff)
		}
		if msg.ResponsesAdvisorCall != nil {
			addRuneCountPtr(&total, msg.ResponsesAdvisorCall.Text)
		}
		if msg.ResponsesWebFetchCall != nil {
			addRuneCountPtr(&total, msg.ResponsesWebFetchCall.URL)
			if msg.ResponsesWebFetchCall.Document != nil {
				addRuneCountPtr(&total, msg.ResponsesWebFetchCall.Document.Text)
				addRuneCountPtr(&total, msg.ResponsesWebFetchCall.Document.Title)
				addRuneCountPtr(&total, msg.ResponsesWebFetchCall.Document.Context)
			}
		}
		if msg.ResponsesCodeExecutionCall != nil {
			ce := msg.ResponsesCodeExecutionCall
			addRuneCountStr(&total, ce.ToolName)
			addRuneCountPtr(&total, ce.Input)
			addRuneCountPtr(&total, ce.Stdout)
			addRuneCountPtr(&total, ce.Stderr)
			addRuneCountPtr(&total, ce.FileContent)
			for _, line := range ce.Lines {
				addRuneCountStr(&total, line)
			}
		}
		if msg.ResponsesMCPApprovalResponse != nil {
			addRuneCountPtr(&total, msg.ResponsesMCPApprovalResponse.Reason)
		}
		if msg.ResponsesToolSearchCall != nil {
			for _, ref := range msg.ResponsesToolSearchCall.ToolReferences {
				addRuneCountStr(&total, ref)
			}
		}
		if msg.Error != nil {
			addRuneCountStr(&total, msg.Error.Text())
		}
	}
	if len(msg.ToolSearchOutputTools) > 0 {
		total += utf8.RuneCount(msg.ToolSearchOutputTools)
	}
	if len(msg.AdditionalTools) > 0 {
		total += utf8.RuneCount(msg.AdditionalTools)
	}
	if total == 0 && msg.IsVerbatimItem() {
		if raw, err := json.Marshal(msg); err == nil {
			total += utf8.RuneCount(raw)
		}
	}
	return total
}

func countTrailingChatItemChars(msg *schemas.ChatMessage) int {
	if msg == nil {
		return 0
	}
	total := 0
	if msg.Content != nil {
		addRuneCountPtr(&total, msg.Content.ContentStr)
		for i := range msg.Content.ContentBlocks {
			b := &msg.Content.ContentBlocks[i]
			addRuneCountPtr(&total, b.Text)
			addRuneCountPtr(&total, b.Refusal)
		}
	}
	if msg.ChatAssistantMessage != nil {
		addRuneCountPtr(&total, msg.ChatAssistantMessage.Refusal)
		addRuneCountPtr(&total, msg.ChatAssistantMessage.Reasoning)
		for i := range msg.ChatAssistantMessage.ReasoningDetails {
			rd := &msg.ChatAssistantMessage.ReasoningDetails[i]
			addRuneCountPtr(&total, rd.Text)
			addRuneCountPtr(&total, rd.Summary)
		}
		for i := range msg.ChatAssistantMessage.ToolCalls {
			tc := &msg.ChatAssistantMessage.ToolCalls[i]
			addRuneCountPtr(&total, tc.Function.Name)
			addRuneCountStr(&total, tc.Function.Arguments)
			if tc.Custom != nil {
				addRuneCountPtr(&total, tc.Custom.Name)
				addRuneCountStr(&total, tc.Custom.Input)
			}
		}
		for i := range msg.ChatAssistantMessage.Annotations {
			ann := &msg.ChatAssistantMessage.Annotations[i]
			addRuneCountStr(&total, ann.URLCitation.Title)
			addRuneCountPtr(&total, ann.URLCitation.Text)
		}
	}
	return total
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
