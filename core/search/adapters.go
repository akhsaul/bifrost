package search

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/gjson"
)

const (
	defaultTavilyBaseURL = "https://api.tavily.com"
	defaultExaBaseURL    = "https://api.exa.ai"
	defaultBraveBaseURL  = "https://api.search.brave.com"

	defaultTavilyCostPerSearch = 0.008
	defaultExaCostPerSearch    = 0.005
	defaultBraveCostPerSearch  = 0.005
)

// LLMInvoker is the narrow slice of Bifrost inference that LLM-backed search uses.
type LLMInvoker interface {
	ResponsesRequest(ctx *schemas.BifrostContext, req *schemas.BifrostResponsesRequest) (*schemas.BifrostResponsesResponse, *schemas.BifrostError)
	ChatCompletionRequest(ctx *schemas.BifrostContext, req *schemas.BifrostChatRequest) (*schemas.BifrostChatResponse, *schemas.BifrostError)
}

// upstreamError carries the HTTP status code from a failed search service request.
type upstreamError struct {
	statusCode int
	message    string
}

func (e *upstreamError) Error() string {
	return fmt.Sprintf("upstream search failed (status %d): %s", e.statusCode, e.message)
}

func executeTavilySearch(ctx context.Context, client *http.Client, baseURL, apiKey string, costPerSearch *float64, req *schemas.BifrostSearchRequest) (*schemas.BifrostSearchResponse, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultTavilyBaseURL
	}
	maxResults := req.MaxResults
	if maxResults <= 0 {
		maxResults = 5
	}
	depth := req.SearchDepth
	if depth == "" {
		depth = "basic"
	}
	includeAnswer := true
	if req.IncludeAnswer != nil {
		includeAnswer = *req.IncludeAnswer
	}
	payload := map[string]any{
		"query":          req.Query,
		"max_results":    maxResults,
		"search_depth":   depth,
		"include_answer": includeAnswer,
	}
	if req.Topic != "" {
		payload["topic"] = req.Topic
	}
	if req.TimeRange != "" {
		payload["time_range"] = req.TimeRange
	}
	if len(req.IncludeDomains) > 0 {
		payload["include_domains"] = req.IncludeDomains
	}
	if len(req.ExcludeDomains) > 0 {
		payload["exclude_domains"] = req.ExcludeDomains
	}
	if req.Country != "" {
		payload["country"] = req.Country
	}

	bodyBytes, err := sonic.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/search", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &upstreamError{statusCode: resp.StatusCode, message: strings.TrimSpace(string(respBody))}
	}

	var parsed struct {
		Answer  string `json:"answer"`
		Results []struct {
			Title         string  `json:"title"`
			URL           string  `json:"url"`
			Content       string  `json:"content"`
			Score         float64 `json:"score"`
			PublishedDate string  `json:"published_date"`
		} `json:"results"`
	}
	if err := sonic.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("decode tavily response: %w", err)
	}

	items := make([]schemas.SearchResultItem, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		items = append(items, schemas.SearchResultItem{
			Title:         r.Title,
			URL:           r.URL,
			Content:       r.Content,
			Score:         r.Score,
			PublishedDate: r.PublishedDate,
		})
	}

	unitCost := defaultTavilyCostPerSearch
	if costPerSearch != nil && *costPerSearch >= 0 {
		unitCost = *costPerSearch
	}
	credits := gjson.GetBytes(respBody, "usage.credits").Float()
	if credits <= 0 {
		if depth == "advanced" {
			credits = 2
		} else {
			credits = 1
		}
	}

	return &schemas.BifrostSearchResponse{
		Query:       req.Query,
		ServiceType: string(schemas.SearchServiceTavily),
		Answer:      parsed.Answer,
		Results:     items,
		Usage: schemas.SearchUsage{
			SearchRequests: 1,
			Cost:           credits * unitCost,
		},
	}, nil
}

func executeExaSearch(ctx context.Context, client *http.Client, baseURL, apiKey string, costPerSearch *float64, req *schemas.BifrostSearchRequest) (*schemas.BifrostSearchResponse, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultExaBaseURL
	}
	maxResults := req.MaxResults
	if maxResults <= 0 {
		maxResults = 5
	}
	payload := map[string]any{
		"query":      req.Query,
		"numResults": maxResults,
		"contents": map[string]any{
			"text": true,
		},
	}
	if len(req.IncludeDomains) > 0 {
		payload["includeDomains"] = req.IncludeDomains
	}
	if len(req.ExcludeDomains) > 0 {
		payload["excludeDomains"] = req.ExcludeDomains
	}
	if req.Topic == "news" {
		payload["category"] = "news"
	}

	bodyBytes, err := sonic.Marshal(payload)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/search", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", apiKey)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &upstreamError{statusCode: resp.StatusCode, message: strings.TrimSpace(string(respBody))}
	}

	var parsed struct {
		Results []struct {
			Title         string  `json:"title"`
			URL           string  `json:"url"`
			Text          string  `json:"text"`
			Summary       string  `json:"summary"`
			Score         float64 `json:"score"`
			PublishedDate string  `json:"publishedDate"`
		} `json:"results"`
	}
	if err := sonic.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("decode exa response: %w", err)
	}

	items := make([]schemas.SearchResultItem, 0, len(parsed.Results))
	for _, r := range parsed.Results {
		content := r.Text
		if content == "" {
			content = r.Summary
		}
		items = append(items, schemas.SearchResultItem{
			Title:         r.Title,
			URL:           r.URL,
			Content:       content,
			Score:         r.Score,
			PublishedDate: r.PublishedDate,
		})
	}

	cost := gjson.GetBytes(respBody, "costDollars.total").Float()
	if cost <= 0 {
		if costPerSearch != nil && *costPerSearch >= 0 {
			cost = *costPerSearch
		} else {
			cost = defaultExaCostPerSearch
		}
	}

	return &schemas.BifrostSearchResponse{
		Query:       req.Query,
		ServiceType: string(schemas.SearchServiceExa),
		Results:     items,
		Usage: schemas.SearchUsage{
			SearchRequests: 1,
			Cost:           cost,
		},
	}, nil
}

func executeBraveSearch(ctx context.Context, client *http.Client, baseURL, apiKey string, costPerSearch *float64, req *schemas.BifrostSearchRequest) (*schemas.BifrostSearchResponse, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = defaultBraveBaseURL
	}
	maxResults := req.MaxResults
	if maxResults <= 0 {
		maxResults = 5
	}
	q := url.Values{}
	q.Set("q", req.Query)
	q.Set("count", strconv.Itoa(maxResults))
	switch req.TimeRange {
	case "day":
		q.Set("freshness", "pd")
	case "week":
		q.Set("freshness", "pw")
	case "month":
		q.Set("freshness", "pm")
	case "year":
		q.Set("freshness", "py")
	}
	if req.Country != "" {
		q.Set("country", req.Country)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/res/v1/web/search?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("X-Subscription-Token", apiKey)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &upstreamError{statusCode: resp.StatusCode, message: strings.TrimSpace(string(respBody))}
	}

	var parsed struct {
		Web struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
				Age         string `json:"age"`
			} `json:"results"`
		} `json:"web"`
	}
	if err := sonic.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("decode brave response: %w", err)
	}

	items := make([]schemas.SearchResultItem, 0, len(parsed.Web.Results))
	for _, r := range parsed.Web.Results {
		items = append(items, schemas.SearchResultItem{
			Title:         r.Title,
			URL:           r.URL,
			Content:       r.Description,
			PublishedDate: r.Age,
		})
	}

	cost := defaultBraveCostPerSearch
	if costPerSearch != nil && *costPerSearch >= 0 {
		cost = *costPerSearch
	}

	return &schemas.BifrostSearchResponse{
		Query:       req.Query,
		ServiceType: string(schemas.SearchServiceBrave),
		Results:     items,
		Usage: schemas.SearchUsage{
			SearchRequests: 1,
			Cost:           cost,
		},
	}, nil
}

// newLLMSearchCallContext creates a child context for an internal LLM-backed
// gateway web search call. It preserves caller cancellation/deadlines without
// imposing a hardcoded timeout over the target provider's configured timeout,
// mints a fresh RequestID (linking ParentRequestID when present), blocks
// recursive gateway web_search injection, and shadows parent-only proxy, trace,
// routing, and body-transport state so sub-requests cannot collide with the
// caller's log row or trace handoff.
func newLLMSearchCallContext(parent *schemas.BifrostContext, keyID string) (*schemas.BifrostContext, context.CancelFunc) {
	callCtx, cancel := schemas.NewBifrostContextWithCancel(parent)
	// First write allocates callCtx's own map so subsequent ClearValue calls shadow parent keys.
	callCtx.SetValue(schemas.BifrostContextKeyInGatewayWebSearch, true)
	callCtx.SetValue(schemas.BifrostContextKeyRequestID, uuid.New().String())
	if parent != nil {
		if parentReqID, ok := parent.Value(schemas.BifrostContextKeyRequestID).(string); ok && parentReqID != "" {
			callCtx.SetValue(schemas.BifrostContextKeyParentRequestID, parentReqID)
		}
	}

	// Isolate logging, proxy, trace, and agent state from the caller's request.
	callCtx.ClearValue(schemas.BifrostContextKeyFallbackRequestID)
	callCtx.ClearValue(schemas.BifrostContextKeyFallbackIndex)
	callCtx.ClearValue(schemas.BifrostContextKeyIsProxyRequest)
	callCtx.ClearValue(schemas.BifrostContextKeyProxyRuleMatched)
	callCtx.ClearValue(schemas.BifrostContextKeyProxyLogMeta)
	callCtx.ClearValue(schemas.BifrostContextKeyProxyLogHandled)
	callCtx.ClearValue(schemas.BifrostContextKeyTraceID)
	callCtx.ClearValue(schemas.BifrostContextKeyExportTraceID)
	callCtx.ClearValue(schemas.BifrostContextKeyParentSpanID)
	callCtx.ClearValue(schemas.BifrostContextKeySpanID)
	callCtx.ClearValue(schemas.BifrostContextKeyDeferTraceCompletion)
	callCtx.ClearValue(schemas.BifrostContextKeyTraceCompleter)
	callCtx.ClearValue(schemas.BifrostContextKeyRoutingInfo)
	callCtx.ClearValue(schemas.BifrostContextKeyRoutingEnginesUsed)
	callCtx.ClearValue(schemas.BifrostContextKeyRoutingEngineLogs)
	callCtx.ClearValue(schemas.BifrostContextKeyAttemptTrail)
	callCtx.ClearValue(schemas.BifrostContextKeyMCPAgentServedRoute)
	callCtx.ClearValue(schemas.BifrostContextKeyInjectedToolsExecuted)
	callCtx.ClearValue(schemas.BifrostContextKeyStreamTurnPending)
	callCtx.ClearValue(schemas.BifrostContextKeyChangeRequestType)
	callCtx.ClearValue(schemas.BifrostContextKeyRequestStartTime)
	callCtx.ClearValue(schemas.BifrostContextKeyStreamStartTime)

	// Clear caller key-routing and body-transport overrides (mirrors ClearContextForInternalRequest).
	callCtx.ClearValue(schemas.BifrostContextKeyGovernanceIncludeOnlyKeys)
	callCtx.ClearValue(schemas.BifrostContextKeyRoutingPinnedAPIKeyID)
	callCtx.ClearValue(schemas.BifrostContextKeyAPIKeyID)
	callCtx.ClearValue(schemas.BifrostContextKeyAPIKeyName)
	callCtx.ClearValue(schemas.BifrostContextKeyDirectKey)
	callCtx.ClearValue(schemas.BifrostContextKeySkipKeySelection)
	callCtx.ClearValue(schemas.BifrostContextKeyLoadBalancerAttempt)
	callCtx.ClearValue(schemas.BifrostContextKeySelectedKeyID)
	callCtx.ClearValue(schemas.BifrostContextKeySelectedKeyName)
	callCtx.ClearValue(schemas.BifrostContextKeyUseRawRequestBody)
	callCtx.ClearValue(schemas.BifrostContextKeyRawRequestBodyTextRewriter)
	callCtx.ClearValue(schemas.BifrostContextKeySendBackRawRequest)
	callCtx.ClearValue(schemas.BifrostContextKeySendBackRawResponse)
	callCtx.ClearValue(schemas.BifrostContextKeyPassthroughOverridesPresent)
	callCtx.ClearValue(schemas.BifrostContextKeyJobAccounting)
	callCtx.ClearValue(schemas.BifrostContextKeyStreamProviderJob)
	callCtx.ClearValue(schemas.BifrostContextKeyLargePayloadMode)
	callCtx.ClearValue(schemas.BifrostContextKeyLargeResponseMode)
	callCtx.ClearValue(schemas.BifrostContextKeyExtraHeaders)
	callCtx.ClearValue(schemas.BifrostContextKeyPassthroughHeaders)
	callCtx.ClearValue(schemas.BifrostContextKeyURLPath)
	callCtx.ClearValue(schemas.BifrostContextKeyRequestedEffort)
	callCtx.ClearValue(schemas.BifrostContextKeyResolvedEffort)
	callCtx.ClearValue(schemas.BifrostContextKeyAnthropicNativeRequestSurface)
	callCtx.ClearValue(schemas.BifrostContextKeyGenAITranslationRefusal)
	callCtx.ClearValue(schemas.BifrostContextKeyInteractionsAPI)
	callCtx.ClearValue(schemas.BifrostContextKeyInteractionsLocation)
	callCtx.ClearValue(schemas.BifrostContextKeyInteractionsProject)

	if keyID != "" {
		callCtx.SetValue(schemas.BifrostContextKeyAPIKeyID, keyID)
	}
	return callCtx, cancel
}

func isSearchContextAbortError(bifrostErr *schemas.BifrostError) bool {
	if bifrostErr == nil {
		return false
	}
	if bifrostErr.StatusCode != nil && (*bifrostErr.StatusCode == 499 || *bifrostErr.StatusCode == 504) {
		return true
	}
	if bifrostErr.Error != nil && bifrostErr.Error.Type != nil {
		return *bifrostErr.Error.Type == schemas.RequestTimedOut || *bifrostErr.Error.Type == schemas.RequestCancelled
	}
	return false
}

func executeLLMSearch(ctx *schemas.BifrostContext, invoker LLMInvoker, llmProvider schemas.ModelProvider, model, keyID string, costPerSearch *float64, req *schemas.BifrostSearchRequest) (*schemas.BifrostSearchResponse, error) {
	if invoker == nil {
		return nil, fmt.Errorf("llm invoker is not configured")
	}
	callCtx, cancel := newLLMSearchCallContext(ctx, keyID)
	defer cancel()

	prompt := fmt.Sprintf("Search the web for: %s\nProvide a concise, factual summary and cite the relevant web sources.", req.Query)

	// Perplexity performs native web search on ChatCompletionRequest directly.
	if llmProvider == schemas.Perplexity {
		return executeLLMChatSearch(callCtx, invoker, llmProvider, model, prompt, costPerSearch, req)
	}

	webSearchTool := schemas.ResponsesTool{
		Type:                   schemas.ResponsesToolTypeWebSearch,
		ResponsesToolWebSearch: &schemas.ResponsesToolWebSearch{},
	}
	if req.SearchDepth == "advanced" {
		high := "high"
		webSearchTool.ResponsesToolWebSearch.SearchContextSize = &high
	}
	if len(req.IncludeDomains) > 0 {
		webSearchTool.ResponsesToolWebSearch.Filters = &schemas.ResponsesToolWebSearchFilters{
			AllowedDomains: req.IncludeDomains,
		}
	}
	if req.Country != "" {
		approx := "approximate"
		country := req.Country
		webSearchTool.ResponsesToolWebSearch.UserLocation = &schemas.ResponsesToolWebSearchUserLocation{
			Type:    &approx,
			Country: &country,
		}
	}

	role := schemas.ResponsesInputMessageRoleUser
	responsesReq := &schemas.BifrostResponsesRequest{
		Provider: llmProvider,
		Model:    model,
		Input: []schemas.ResponsesMessage{
			{
				Role:    &role,
				Content: &schemas.ResponsesMessageContent{ContentStr: &prompt},
			},
		},
		Params: &schemas.ResponsesParameters{
			Tools: []schemas.ResponsesTool{webSearchTool},
		},
	}

	resp, bifrostErr := invoker.ResponsesRequest(callCtx, responsesReq)
	if bifrostErr != nil {
		if (ctx != nil && ctx.Err() != nil) || isSearchContextAbortError(bifrostErr) {
			return nil, fmt.Errorf("llm search (%s/%s) failed: %s", llmProvider, model, bifrostErr.GetErrorString())
		}
		// Fall back to ChatCompletionRequest with web_search_options if the provider only supports chat completions.
		// Mint a fresh isolated context so the fallback gets its own RequestID.
		chatCtx, chatCancel := newLLMSearchCallContext(ctx, keyID)
		defer chatCancel()
		chatResp, chatErr := executeLLMChatSearch(chatCtx, invoker, llmProvider, model, prompt, costPerSearch, req)
		if chatErr == nil {
			return chatResp, nil
		}
		return nil, fmt.Errorf("llm search (%s/%s) failed: %s", llmProvider, model, bifrostErr.GetErrorString())
	}
	if resp == nil {
		return nil, fmt.Errorf("llm search (%s/%s) returned empty response", llmProvider, model)
	}

	var answerBuilder strings.Builder
	var items []schemas.SearchResultItem
	seenURLs := make(map[string]struct{})
	addResult := func(title, rawURL, snippet string) {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			return
		}
		if _, exists := seenURLs[rawURL]; exists {
			return
		}
		seenURLs[rawURL] = struct{}{}
		if title == "" {
			title = rawURL
		}
		items = append(items, schemas.SearchResultItem{
			Title:   title,
			URL:     rawURL,
			Content: snippet,
		})
	}

	for _, out := range resp.Output {
		if out.Type != nil && *out.Type == schemas.ResponsesMessageTypeWebSearchCall {
			if out.ResponsesToolMessage != nil && out.ResponsesToolMessage.Action != nil && out.ResponsesToolMessage.Action.ResponsesWebSearchToolCallAction != nil {
				for _, src := range out.ResponsesToolMessage.Action.ResponsesWebSearchToolCallAction.Sources {
					title := src.Name
					if src.Title != nil {
						title = *src.Title
					}
					addResult(title, src.URL, "")
				}
			}
		}
		if out.Type != nil && *out.Type == schemas.ResponsesMessageTypeMessage && out.Content != nil {
			if out.Content.ContentStr != nil && *out.Content.ContentStr != "" {
				if answerBuilder.Len() > 0 {
					answerBuilder.WriteString("\n")
				}
				answerBuilder.WriteString(*out.Content.ContentStr)
			}
			for _, block := range out.Content.ContentBlocks {
				if block.Text != nil && *block.Text != "" {
					if answerBuilder.Len() > 0 {
						answerBuilder.WriteString("\n")
					}
					answerBuilder.WriteString(*block.Text)
				}
				if block.ResponsesOutputMessageContentText != nil {
					for _, ann := range block.ResponsesOutputMessageContentText.Annotations {
						if ann.URL != nil {
							title := ""
							if ann.Title != nil {
								title = *ann.Title
							}
							addResult(title, *ann.URL, "")
						}
					}
				}
			}
		}
	}

	if req.MaxResults > 0 && len(items) > req.MaxResults {
		items = items[:req.MaxResults]
	}

	usage := schemas.SearchUsage{SearchRequests: 1}
	if resp.Usage != nil {
		usage.InputTokens = resp.Usage.InputTokens
		usage.OutputTokens = resp.Usage.OutputTokens
		usage.TotalTokens = resp.Usage.TotalTokens
		if resp.Usage.Cost != nil {
			usage.Cost = resp.Usage.Cost.TotalCost
		}
	}
	if usage.Cost <= 0 && costPerSearch != nil && *costPerSearch >= 0 {
		usage.Cost = *costPerSearch
	}

	return &schemas.BifrostSearchResponse{
		Query:       req.Query,
		ServiceType: string(schemas.SearchProviderTypeLLM),
		Model:       model,
		Answer:      answerBuilder.String(),
		Results:     items,
		Usage:       usage,
	}, nil
}

func executeLLMChatSearch(ctx *schemas.BifrostContext, invoker LLMInvoker, llmProvider schemas.ModelProvider, model, prompt string, costPerSearch *float64, req *schemas.BifrostSearchRequest) (*schemas.BifrostSearchResponse, error) {
	extra := map[string]any{}
	if len(req.IncludeDomains) > 0 {
		extra["search_domain_filter"] = req.IncludeDomains
	}
	if req.TimeRange != "" {
		extra["search_recency_filter"] = req.TimeRange
	}
	webOpts := &schemas.ChatWebSearchOptions{}
	if req.SearchDepth == "advanced" {
		high := "high"
		webOpts.SearchContextSize = &high
	}
	chatReq := &schemas.BifrostChatRequest{
		Provider: llmProvider,
		Model:    model,
		Input: []schemas.ChatMessage{
			{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: &prompt},
			},
		},
		Params: &schemas.ChatParameters{
			WebSearchOptions: webOpts,
			ExtraParams:      extra,
		},
	}

	resp, bifrostErr := invoker.ChatCompletionRequest(ctx, chatReq)
	if bifrostErr != nil {
		return nil, fmt.Errorf("llm chat search (%s/%s) failed: %s", llmProvider, model, bifrostErr.GetErrorString())
	}
	if resp == nil || len(resp.Choices) == 0 || resp.Choices[0].Message == nil {
		return nil, fmt.Errorf("llm chat search (%s/%s) returned no choices", llmProvider, model)
	}

	msg := resp.Choices[0].Message
	answer := ""
	if msg.Content != nil {
		if msg.Content.ContentStr != nil {
			answer = *msg.Content.ContentStr
		} else {
			var sb strings.Builder
			for _, b := range msg.Content.ContentBlocks {
				if b.Text != nil {
					sb.WriteString(*b.Text)
				}
			}
			answer = sb.String()
		}
	}

	var items []schemas.SearchResultItem
	seenURLs := make(map[string]struct{})
	addResult := func(title, rawURL, snippet, date string) {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			return
		}
		if _, exists := seenURLs[rawURL]; exists {
			return
		}
		seenURLs[rawURL] = struct{}{}
		if title == "" {
			title = rawURL
		}
		items = append(items, schemas.SearchResultItem{
			Title:         title,
			URL:           rawURL,
			Content:       snippet,
			PublishedDate: date,
		})
	}

	if msg.ChatAssistantMessage != nil {
		for _, ann := range msg.ChatAssistantMessage.Annotations {
			if ann.URLCitation.URL != nil {
				snippet := ""
				if ann.URLCitation.Text != nil {
					snippet = *ann.URLCitation.Text
				}
				addResult(ann.URLCitation.Title, *ann.URLCitation.URL, snippet, "")
			}
		}
	}
	for _, sr := range resp.SearchResults {
		date := ""
		if sr.Date != nil {
			date = *sr.Date
		}
		snippet := ""
		if sr.Snippet != nil {
			snippet = *sr.Snippet
		}
		addResult(sr.Title, sr.URL, snippet, date)
	}
	for _, c := range resp.Citations {
		addResult(c, c, "", "")
	}

	if req.MaxResults > 0 && len(items) > req.MaxResults {
		items = items[:req.MaxResults]
	}

	usage := schemas.SearchUsage{SearchRequests: 1}
	if resp.Usage != nil {
		usage.InputTokens = resp.Usage.PromptTokens
		usage.OutputTokens = resp.Usage.CompletionTokens
		usage.TotalTokens = resp.Usage.TotalTokens
		if resp.Usage.Cost != nil {
			usage.Cost = resp.Usage.Cost.TotalCost
		}
	}
	if usage.Cost <= 0 && costPerSearch != nil && *costPerSearch >= 0 {
		usage.Cost = *costPerSearch
	}

	return &schemas.BifrostSearchResponse{
		Query:       req.Query,
		ServiceType: string(schemas.SearchProviderTypeLLM),
		Model:       model,
		Answer:      answer,
		Results:     items,
		Usage:       usage,
	}, nil
}
