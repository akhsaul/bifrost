package search

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeLLMInvoker struct {
	lastProvider schemas.ModelProvider
	lastModel    string
	answer       string
	sources      []schemas.ResponsesWebSearchToolCallActionSearchSource
}

func (f *fakeLLMInvoker) ResponsesRequest(_ *schemas.BifrostContext, req *schemas.BifrostResponsesRequest) (*schemas.BifrostResponsesResponse, *schemas.BifrostError) {
	f.lastProvider = req.Provider
	f.lastModel = req.Model
	wsType := schemas.ResponsesMessageTypeWebSearchCall
	msgType := schemas.ResponsesMessageTypeMessage
	return &schemas.BifrostResponsesResponse{
		Output: []schemas.ResponsesMessage{
			{
				Type: &wsType,
				ResponsesToolMessage: &schemas.ResponsesToolMessage{
					Action: &schemas.ResponsesToolMessageActionStruct{
						ResponsesWebSearchToolCallAction: &schemas.ResponsesWebSearchToolCallAction{
							Sources: f.sources,
						},
					},
				},
			},
			{
				Type:    &msgType,
				Content: &schemas.ResponsesMessageContent{ContentStr: &f.answer},
			},
		},
		Usage: &schemas.ResponsesResponseUsage{
			InputTokens:  50,
			OutputTokens: 100,
			TotalTokens:  150,
		},
	}, nil
}

func (f *fakeLLMInvoker) ChatCompletionRequest(_ *schemas.BifrostContext, _ *schemas.BifrostChatRequest) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	return nil, &schemas.BifrostError{IsBifrostError: true, Error: &schemas.ErrorField{Message: "not implemented"}}
}

func TestSearchRouter_TavilyRateLimitFallsBackToExaThenLLM(t *testing.T) {
	tavilySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate limit exceeded"}`))
	}))
	defer tavilySrv.Close()

	exaExhausted := false
	exaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "exa-secret", r.Header.Get("x-api-key"))
		if exaExhausted {
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"error":"out of credits"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Exa Result","url":"https://exa.ai/doc","text":"Exa snippet","score":0.95}]}`))
	}))
	defer exaSrv.Close()

	llm := &fakeLLMInvoker{
		answer: "Answer from Gemini 3.8 Flash",
		sources: []schemas.ResponsesWebSearchToolCallActionSearchSource{
			{Title: new("Gemini Source"), URL: "https://google.com/gemini"},
		},
	}

	mgr := NewManager(nil, llm, nil)
	mgr.SetHTTPClient(exaSrv.Client())

	ctx := context.Background()
	_, err := mgr.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name:        "tavily-main",
		Type:        schemas.SearchProviderTypeService,
		ServiceType: schemas.SearchServiceTavily,
		BaseURL:     tavilySrv.URL,
		Keys: []schemas.SearchKey{
			{Name: "t-key", Value: *schemas.NewSecretVar("tvly-secret"), Weight: 1},
		},
	}, true)
	require.NoError(t, err)

	_, err = mgr.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name:        "exa-backup",
		Type:        schemas.SearchProviderTypeService,
		ServiceType: schemas.SearchServiceExa,
		BaseURL:     exaSrv.URL,
		Keys: []schemas.SearchKey{
			{Name: "e-key", Value: *schemas.NewSecretVar("exa-secret"), Weight: 1},
		},
		RateLimit: &schemas.SearchRateLimitConfig{
			RequestMaxLimit:      1,
			RequestResetDuration: "1h",
		},
	}, true)
	require.NoError(t, err)

	// LLM search provider requires NO API key of its own
	_, err = mgr.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name:        "gemini-search",
		Type:        schemas.SearchProviderTypeLLM,
		LLMProvider: schemas.Gemini,
		Models:      []string{"gemini-3.8-flash", "gemini-2.5-flash"},
	}, true)
	require.NoError(t, err)

	_, err = mgr.UpsertRoutingRule(ctx, &schemas.SearchRoutingRule{
		Name:     "Primary Search Chain",
		Enabled:  true,
		Scope:    "global",
		Strategy: "priority",
		Priority: 0,
		Targets: []schemas.SearchRoutingTarget{
			{Provider: "tavily-main", Priority: 1, Weight: 1},
		},
		Fallbacks: []schemas.SearchRoutingFallback{
			{Provider: "exa-backup"},
			{Provider: "gemini-search", Model: "gemini-3.8-flash"},
		},
	}, true)
	require.NoError(t, err)

	bfCtx := schemas.NewBifrostContext(ctx, schemas.NoDeadline)

	// Call 1: Tavily returns 429 -> falls back to Exa (FallbackIndex = 1), consuming Exa's 1-request rate limit
	resp1, bfErr := mgr.Search(bfCtx, &schemas.BifrostSearchRequest{Query: "bifrost gateway"})
	require.Nil(t, bfErr)
	require.NotNil(t, resp1)
	assert.Equal(t, "exa-backup", resp1.Provider)
	assert.Equal(t, 1, resp1.FallbackIndex)
	require.Len(t, resp1.Results, 1)
	assert.Equal(t, "https://exa.ai/doc", resp1.Results[0].URL)

	// Call 2: Tavily returns 429 AND Exa's Bifrost RateLimit (1 req/1h) is now reached -> falls back to LLM gemini-3.8-flash (FallbackIndex = 2)
	resp2, bfErr := mgr.Search(bfCtx, &schemas.BifrostSearchRequest{Query: "latest AI news"})
	require.Nil(t, bfErr)
	require.NotNil(t, resp2)
	assert.Equal(t, "gemini-search", resp2.Provider)
	assert.Equal(t, "gemini-3.8-flash", resp2.Model)
	assert.Equal(t, 2, resp2.FallbackIndex)
	assert.Equal(t, "Answer from Gemini 3.8 Flash", resp2.Answer)
	require.Len(t, resp2.Results, 1)
	assert.Equal(t, "https://google.com/gemini", resp2.Results[0].URL)
	assert.Equal(t, schemas.Gemini, llm.lastProvider)
	assert.Equal(t, "gemini-3.8-flash", llm.lastModel)
}

func TestEvaluateSearchCEL_CanonicalAndBuilderExpressions(t *testing.T) {
	ec := SearchEvalContext{
		SearchQuery:     "Latest AI Gateway Benchmarks",
		Provider:        "antigravity",
		Model:           "gemini-3.5-flash-lite",
		SearchDepth:     "advanced",
		Topic:           "news",
		TimeRange:       "week",
		Country:         "US",
		ReasoningEffort: "high",
		BudgetUsed:      75.5,
		TokensUsed:      60.0,
		RequestType:     "chat",
		RequestPath:     "/v1/chat/completions",
		RequestMethod:   "POST",
		Stream:          true,
		HasOtherTools:   false,
		VirtualKeyID:    "vk-1",
		VirtualKeyName:  "prod-vk",
		TeamID:          "team-1",
		TeamName:        "platform",
		CustomerID:      "cust-1",
		CustomerName:    "acme",
		UserID:          "user-1",
		Headers: map[string]string{
			"x-env":    "prod",
			"x-tenant": "acme-corp",
		},
		QueryParams: map[string]string{
			"tier": "enterprise",
		},
	}

	assert.True(t, evaluateSearchCEL("", ec))
	assert.True(t, evaluateSearchCEL(`topic == "news"`, ec))
	assert.False(t, evaluateSearchCEL(`topic == "general"`, ec))
	assert.True(t, evaluateSearchCEL(`topic != "general"`, ec))
	assert.True(t, evaluateSearchCEL(`topic in ["news", "general"]`, ec))
	assert.False(t, evaluateSearchCEL(`!(topic in ["news", "general"])`, ec))
	assert.True(t, evaluateSearchCEL(`!(country in ["ID", "SG"])`, ec))
	assert.True(t, evaluateSearchCEL(`search_query.contains("Gateway")`, ec))
	assert.True(t, evaluateSearchCEL(`query.lowerAscii().contains("gateway")`, ec))
	assert.True(t, evaluateSearchCEL(`search_query.lowerAscii().startsWith("latest")`, ec))
	assert.True(t, evaluateSearchCEL(`search_query.lowerAscii().endsWith("benchmarks")`, ec))
	assert.True(t, evaluateSearchCEL(`search_query.matches("(?i)ai.*benchmarks")`, ec))
	assert.True(t, evaluateSearchCEL(`headers["x-env"] == "prod"`, ec))
	assert.True(t, evaluateSearchCEL(`headers["x-tenant"].startsWith("acme")`, ec))
	assert.True(t, evaluateSearchCEL(`"x-env" in headers`, ec))
	assert.False(t, evaluateSearchCEL(`!("x-env" in headers)`, ec))
	assert.True(t, evaluateSearchCEL(`!("x-missing" in headers)`, ec))
	assert.True(t, evaluateSearchCEL(`query_params["tier"] == "enterprise"`, ec))
	assert.True(t, evaluateSearchCEL(`params["tier"] == "enterprise"`, ec))
	assert.True(t, evaluateSearchCEL(`budget_used > 50 && tokens_used >= 60.0 && reasoning_effort == "high"`, ec))
	assert.True(t, evaluateSearchCEL(`request.type == "chat" && request.stream && !request.has_other_tools && request.path == "/v1/chat/completions"`, ec))
	assert.True(t, evaluateSearchCEL(`virtual_key_name == "prod-vk" && team_name == "platform" && customer_name == "acme" && user_id == "user-1"`, ec))
	assert.True(t, evaluateSearchCEL(`(topic == "news" && search_depth == "advanced") || country == "ID"`, ec))
	assert.False(t, evaluateSearchCEL(`topic == "general" && search_depth == "advanced"`, ec))
	assert.True(t, evaluateSearchCEL(`time_range in ["day", "week"] && country == "US"`, ec))

	// ValidateCEL rejects syntax errors, unknown variables, and non-boolean expressions.
	require.NoError(t, ValidateCEL(`model == "gemini-3.5-flash-lite"`))
	require.Error(t, ValidateCEL(`unknown_var == "x"`))
	require.Error(t, ValidateCEL(`model ==`))
	require.Error(t, ValidateCEL(`model`))
}

func TestDetectWebSearchIntent_AllProtocolsAndZeroAllocMiss(t *testing.T) {
	// Non-search Chat request
	nonSearch := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "gpt-4o",
			Params: &schemas.ChatParameters{
				Tools: []schemas.ChatTool{{Type: schemas.ChatToolTypeFunction, Function: &schemas.ChatToolFunction{Name: "read_file"}}},
			},
		},
	}
	assert.Equal(t, WebSearchIntentNone, DetectWebSearchIntent(nonSearch))

	// Pure OpenAI web_search_options
	pureOpts := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model:  "gpt-4o",
			Params: &schemas.ChatParameters{WebSearchOptions: &schemas.ChatWebSearchOptions{}},
		},
	}
	assert.Equal(t, WebSearchIntentPure, DetectWebSearchIntent(pureOpts))

	// Pure Gemini google_search
	pureGemini := &schemas.BifrostRequest{
		RequestType: schemas.ResponsesRequest,
		ResponsesRequest: &schemas.BifrostResponsesRequest{
			Model:  "gemini-2.5-flash",
			Params: &schemas.ResponsesParameters{Tools: []schemas.ResponsesTool{{Type: "google_search"}}},
		},
	}
	assert.Equal(t, WebSearchIntentPure, DetectWebSearchIntent(pureGemini))

	// Pure OpenRouter / Anthropic
	pureAnth := &schemas.BifrostRequest{
		RequestType: schemas.ResponsesRequest,
		ResponsesRequest: &schemas.BifrostResponsesRequest{
			Model:  "claude-sonnet-4-5",
			Params: &schemas.ResponsesParameters{Tools: []schemas.ResponsesTool{{Type: "web_search_20250305"}}},
		},
	}
	assert.Equal(t, WebSearchIntentPure, DetectWebSearchIntent(pureAnth))

	// Multi-tool (read_file + bash + google_search)
	multiTool := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "gemini-3.5-flash-lite",
			Params: &schemas.ChatParameters{
				Tools: []schemas.ChatTool{
					{Type: schemas.ChatToolTypeFunction, Function: &schemas.ChatToolFunction{Name: "read_file"}},
					{Type: schemas.ChatToolTypeFunction, Function: &schemas.ChatToolFunction{Name: "bash"}},
					{Type: "google_search"},
				},
			},
		},
	}
	assert.Equal(t, WebSearchIntentMultiTool, DetectWebSearchIntent(multiTool))

	// Proxy bodies
	assert.Equal(t, WebSearchIntentNone, DetectProxyWebSearchIntent([]byte(`{"model":"gemini-3.5-flash-lite","request":{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}}`)))
	assert.Equal(t, WebSearchIntentPure, DetectProxyWebSearchIntent([]byte(`{"model":"gemini-3.5-flash-lite","request":{"tools":[{"googleSearch":{}}]}}`)))
	assert.Equal(t, WebSearchIntentMultiTool, DetectProxyWebSearchIntent([]byte(`{"model":"gemini-3.5-flash-lite","request":{"tools":[{"functionDeclarations":[{"name":"read_file"}]},{"googleSearch":{}}]}}`)))
}

func TestSearchRouter_NoRuleMatchedDoesNotFallbackToAllProviders(t *testing.T) {
	exaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("exa must not be called when no Search Routing Rule matches and no explicit target is set")
	}))
	defer exaSrv.Close()

	mgr := NewManager(nil, nil, nil)
	mgr.SetHTTPClient(exaSrv.Client())

	_, err := mgr.UpsertProvider(context.Background(), &schemas.SearchProviderConfig{
		Name:        "exa",
		Type:        schemas.SearchProviderTypeService,
		ServiceType: schemas.SearchServiceExa,
		BaseURL:     exaSrv.URL,
		Keys:        []schemas.SearchKey{{Name: "k", Value: *schemas.NewSecretVar("secret"), Weight: 1}},
	}, true)
	require.NoError(t, err)

	// Zero rules -> MatchRule returns nil
	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model:  "gemini-3.5-flash-lite",
			Params: &schemas.ChatParameters{WebSearchOptions: &schemas.ChatWebSearchOptions{}},
		},
	}
	assert.Nil(t, mgr.MatchRule(nil, req, nil))

	// POST /v1/search without explicit target and without matching rule returns 404
	_, bfErr := mgr.Search(nil, &schemas.BifrostSearchRequest{Query: "bifrost"})
	require.NotNil(t, bfErr)
	require.NotNil(t, bfErr.StatusCode)
	assert.Equal(t, 404, *bfErr.StatusCode)
}

func TestPendingSearchManager_TTLEvictionAndSingleConsume(t *testing.T) {
	now := time.Unix(1000, 0)
	pm := newPendingSearchManagerWithConfig(2, 10*time.Minute, func() time.Time { return now })

	call := schemas.ChatAssistantMessageToolCall{ID: new("ws_1")}
	res := &schemas.ChatMessage{Role: schemas.ChatMessageRoleTool}

	pm.Store([]string{"read_1", "bash_2"}, []PendingWebSearchCall{{Call: call, Result: res}})
	assert.Equal(t, 2, pm.Len())

	// Consuming by either sibling ID removes both keys for that turn
	got := pm.Consume([]string{"bash_2"})
	require.Len(t, got, 1)
	assert.Equal(t, "ws_1", *got[0].Call.ID)
	assert.Equal(t, 0, pm.Len())
	assert.Nil(t, pm.Consume([]string{"read_1"}))

	// TTL eviction
	pm.Store([]string{"k_old"}, []PendingWebSearchCall{{Call: call, Result: res}})
	now = now.Add(11 * time.Minute)
	assert.Nil(t, pm.Consume([]string{"k_old"}))

	// Max entries eviction
	pm.Store([]string{"k1"}, []PendingWebSearchCall{{Call: call, Result: res}})
	pm.Store([]string{"k2"}, []PendingWebSearchCall{{Call: call, Result: res}})
	pm.Store([]string{"k3"}, []PendingWebSearchCall{{Call: call, Result: res}})
	assert.Equal(t, 2, pm.Len())
	assert.Nil(t, pm.Consume([]string{"k1"}))
	assert.NotNil(t, pm.Consume([]string{"k2"}))
}

func TestFormatSearchResponses_SyncAndStream(t *testing.T) {
	sr := &schemas.BifrostSearchResponse{
		Query:    "go 1.27",
		Provider: "exa",
		Answer:   "Go 1.27 adds cool stuff.",
		Results: []schemas.SearchResultItem{
			{Title: "Go Docs", URL: "https://go.dev/doc", Content: "Release notes"},
		},
		Usage: schemas.SearchUsage{SearchRequests: 1, Cost: 0.005},
	}

	chatResp := FormatSearchAsChatResponse(sr, &schemas.BifrostChatRequest{Model: "gemini-3.5-flash-lite"})
	require.Len(t, chatResp.Choices, 1)
	assert.Contains(t, *chatResp.Choices[0].Message.Content.ContentStr, "Go 1.27 adds cool stuff.")
	assert.Contains(t, *chatResp.Choices[0].Message.Content.ContentStr, "https://go.dev/doc")
	require.Len(t, chatResp.Citations, 1)

	chatChunks := FormatSearchAsChatStreamChunks(sr, &schemas.BifrostChatRequest{Model: "gemini-3.5-flash-lite"})
	require.Len(t, chatChunks, 2)
	assert.NotNil(t, chatChunks[0].BifrostChatResponse.Choices[0].Delta.Content)
	assert.Equal(t, "stop", *chatChunks[1].BifrostChatResponse.Choices[0].FinishReason)

	respResp := FormatSearchAsResponsesResponse(sr, &schemas.BifrostResponsesRequest{Model: "gemini-3.5-flash-lite"})
	require.Len(t, respResp.Output, 2)
	assert.Equal(t, schemas.ResponsesMessageTypeWebSearchCall, *respResp.Output[0].Type)
	assert.Equal(t, schemas.ResponsesMessageTypeMessage, *respResp.Output[1].Type)

	respChunks := FormatSearchAsResponsesStreamChunks(sr, &schemas.BifrostResponsesRequest{Model: "gemini-3.5-flash-lite"})
	require.NotEmpty(t, respChunks)
	assert.Equal(t, schemas.ResponsesStreamResponseTypeCreated, respChunks[0].BifrostResponsesStreamResponse.Type)
	assert.Equal(t, schemas.ResponsesStreamResponseTypeCompleted, respChunks[len(respChunks)-1].BifrostResponsesStreamResponse.Type)
}

type contextCapturingLLMInvoker struct {
	responsesReqIDs    []string
	chatReqIDs         []string
	capturedCtx        *schemas.BifrostContext
	responsesErr       *schemas.BifrostError
	chatErr            *schemas.BifrostError
	responsesCallCount int
	chatCallCount      int
}

func (c *contextCapturingLLMInvoker) ResponsesRequest(ctx *schemas.BifrostContext, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostResponsesResponse, *schemas.BifrostError) {
	c.responsesCallCount++
	c.capturedCtx = ctx
	if id, ok := ctx.Value(schemas.BifrostContextKeyRequestID).(string); ok {
		c.responsesReqIDs = append(c.responsesReqIDs, id)
	}
	if c.responsesErr != nil {
		return nil, c.responsesErr
	}
	msgType := schemas.ResponsesMessageTypeMessage
	ans := "ok"
	return &schemas.BifrostResponsesResponse{
		Output: []schemas.ResponsesMessage{
			{Type: &msgType, Content: &schemas.ResponsesMessageContent{ContentStr: &ans}},
		},
	}, nil
}

func (c *contextCapturingLLMInvoker) ChatCompletionRequest(ctx *schemas.BifrostContext, _ *schemas.BifrostChatRequest) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	c.chatCallCount++
	c.capturedCtx = ctx
	if id, ok := ctx.Value(schemas.BifrostContextKeyRequestID).(string); ok {
		c.chatReqIDs = append(c.chatReqIDs, id)
	}
	if c.chatErr != nil {
		return nil, c.chatErr
	}
	ans := "chat ok"
	return &schemas.BifrostChatResponse{
		Choices: []schemas.BifrostResponseChoice{
			{
				Index: 0,
				ChatNonStreamResponseChoice: &schemas.ChatNonStreamResponseChoice{
					Message: &schemas.ChatMessage{
						Role:    schemas.ChatMessageRoleAssistant,
						Content: &schemas.ChatMessageContent{ContentStr: &ans},
					},
				},
			},
		},
	}, nil
}

func TestExecuteLLMSearch_IsolatesContextAndGuardsRecursion(t *testing.T) {
	parentCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	parentCtx.SetValue(schemas.BifrostContextKeyRequestID, "parent-req-123")
	parentCtx.SetValue(schemas.BifrostContextKeyFallbackRequestID, "fallback-req-456")
	parentCtx.SetValue(schemas.BifrostContextKeyTraceID, "trace-abc")
	parentCtx.SetValue(schemas.BifrostContextKeyExportTraceID, "trace-abc")
	parentCtx.SetValue(schemas.BifrostContextKeyIsProxyRequest, true)
	parentCtx.SetValue(schemas.BifrostContextKeyProxyRuleMatched, true)
	parentCtx.SetValue(schemas.BifrostContextKeyProxyLogMeta, &schemas.ProxyLogMeta{ProxyScope: "antigravity"})
	parentCtx.SetValue(schemas.BifrostContextKeyAPIKeyID, "parent-key")
	parentCtx.SetValue(schemas.BifrostContextKeyUseRawRequestBody, true)

	invoker := &contextCapturingLLMInvoker{
		responsesErr: &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     new(400),
			Error:          &schemas.ErrorField{Message: "responses unsupported"},
		},
	}

	resp, err := executeLLMSearch(parentCtx, invoker, schemas.Antigravity, "gemini-3.5-flash-lite", "search-key", nil, &schemas.BifrostSearchRequest{
		Query: "bifrost gateway",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, "chat ok", resp.Answer)
	require.Len(t, invoker.responsesReqIDs, 1)
	require.Len(t, invoker.chatReqIDs, 1)
	assert.NotEqual(t, "parent-req-123", invoker.responsesReqIDs[0])
	assert.NotEqual(t, "parent-req-123", invoker.chatReqIDs[0])
	assert.NotEqual(t, invoker.responsesReqIDs[0], invoker.chatReqIDs[0], "chat fallback must mint its own RequestID")

	childCtx := invoker.capturedCtx
	require.NotNil(t, childCtx)
	assert.Equal(t, "parent-req-123", childCtx.Value(schemas.BifrostContextKeyParentRequestID))
	assert.Equal(t, true, childCtx.Value(schemas.BifrostContextKeyInGatewayWebSearch))
	assert.Equal(t, "search-key", childCtx.Value(schemas.BifrostContextKeyAPIKeyID))
	assert.Nil(t, childCtx.Value(schemas.BifrostContextKeyFallbackRequestID))
	assert.Nil(t, childCtx.Value(schemas.BifrostContextKeyTraceID))
	assert.Nil(t, childCtx.Value(schemas.BifrostContextKeyExportTraceID))
	assert.Nil(t, childCtx.Value(schemas.BifrostContextKeyIsProxyRequest))
	assert.Nil(t, childCtx.Value(schemas.BifrostContextKeyProxyRuleMatched))
	assert.Nil(t, childCtx.Value(schemas.BifrostContextKeyProxyLogMeta))
	assert.Nil(t, childCtx.Value(schemas.BifrostContextKeyUseRawRequestBody))
	_, hasDeadline := childCtx.Deadline()
	assert.False(t, hasDeadline, "must not impose hardcoded 90s deadline over provider timeout")
}

func TestSearchRouter_LLMTimeoutFallsBackToExaWithoutStarvation(t *testing.T) {
	exaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Exa Fallback","url":"https://exa.ai/ok","text":"worked","score":0.9}]}`))
	}))
	defer exaSrv.Close()

	timeoutErrType := schemas.RequestTimedOut
	llm := &contextCapturingLLMInvoker{
		responsesErr: &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     new(504),
			Error:          &schemas.ErrorField{Type: &timeoutErrType, Message: "request timed out"},
		},
	}

	mgr := NewManager(nil, llm, nil)
	mgr.SetHTTPClient(exaSrv.Client())

	ctx := context.Background()
	_, err := mgr.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name:        "agy",
		Type:        schemas.SearchProviderTypeLLM,
		LLMProvider: schemas.Antigravity,
		Models:      []string{"gemini-3.5-flash-lite"},
	}, true)
	require.NoError(t, err)

	_, err = mgr.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name:        "exa",
		Type:        schemas.SearchProviderTypeService,
		ServiceType: schemas.SearchServiceExa,
		BaseURL:     exaSrv.URL,
		Keys:        []schemas.SearchKey{{Name: "k", Value: *schemas.NewSecretVar("secret"), Weight: 1}},
	}, true)
	require.NoError(t, err)

	_, err = mgr.UpsertRoutingRule(ctx, &schemas.SearchRoutingRule{
		Name:     "AGY then Exa",
		Enabled:  true,
		Scope:    "global",
		Strategy: "priority",
		Targets:  []schemas.SearchRoutingTarget{{Provider: "agy", Priority: 1, Weight: 1}},
		Fallbacks: []schemas.SearchRoutingFallback{
			{Provider: "exa"},
		},
	}, true)
	require.NoError(t, err)

	bfCtx := schemas.NewBifrostContext(ctx, schemas.NoDeadline)
	resp, bfErr := mgr.Search(bfCtx, &schemas.BifrostSearchRequest{Query: "pglite release"})
	require.Nil(t, bfErr)
	require.NotNil(t, resp)
	assert.Equal(t, "exa", resp.Provider)
	assert.Equal(t, 1, resp.FallbackIndex)
	assert.Equal(t, 1, llm.responsesCallCount)
	assert.Equal(t, 0, llm.chatCallCount, "504 timeout on ResponsesRequest must not trigger duplicate ChatCompletionRequest")
}

func TestSearchRouter_MultiKeyPriorityFailoverAndPerProviderTimeout(t *testing.T) {
	var seenKeys []string
	exaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("x-api-key")
		seenKeys = append(seenKeys, key)
		if key == "bad-key-1" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid api key"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Exa OK","url":"https://exa.ai/2","text":"ok","score":0.9}]}`))
	}))
	defer exaSrv.Close()

	mgr := NewManager(nil, nil, nil)
	ctx := context.Background()

	// Dedicated provider with custom timeout_seconds (no test override so per-provider client is constructed)
	created, err := mgr.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name:           "exa-multi",
		Type:           schemas.SearchProviderTypeService,
		ServiceType:    schemas.SearchServiceExa,
		BaseURL:        exaSrv.URL,
		TimeoutSeconds: 15,
		Keys: []schemas.SearchKey{
			{ID: "k1", Name: "primary-bad", Value: *schemas.NewSecretVar("bad-key-1"), Weight: 1, Priority: 1},
			{ID: "k2", Name: "backup-good", Value: *schemas.NewSecretVar("good-key-2"), Weight: 1, Priority: 2},
		},
	}, true)
	require.NoError(t, err)
	assert.Equal(t, 15, created.TimeoutSeconds)

	// Verify per-provider HTTP client uses configured timeout
	provs := *mgr.providers.Load()
	require.Equal(t, 15*time.Second, provs["exa-multi"].client(nil).Timeout)

	_, err = mgr.UpsertRoutingRule(ctx, &schemas.SearchRoutingRule{
		Name:     "Exa Multi-Key",
		Enabled:  true,
		Scope:    "global",
		Strategy: "priority",
		Targets:  []schemas.SearchRoutingTarget{{TargetType: schemas.SearchTargetTypeService, Provider: "exa-multi", Priority: 1, Weight: 1}},
	}, true)
	require.NoError(t, err)

	resp, bfErr := mgr.Search(nil, &schemas.BifrostSearchRequest{Query: "bifrost multi key"})
	require.Nil(t, bfErr)
	require.NotNil(t, resp)
	assert.Equal(t, []string{"bad-key-1", "good-key-2"}, seenKeys)
	assert.Equal(t, "https://exa.ai/2", resp.Results[0].URL)
}

func TestSearchRouter_PerProviderTimeoutEnforced(t *testing.T) {
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	defer slowSrv.Close()

	mgr := NewManager(nil, nil, nil)
	ctx := context.Background()
	_, err := mgr.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name:           "slow-exa",
		Type:           schemas.SearchProviderTypeService,
		ServiceType:    schemas.SearchServiceExa,
		BaseURL:        slowSrv.URL,
		TimeoutSeconds: 1,
		Keys:           []schemas.SearchKey{{Name: "k", Value: *schemas.NewSecretVar("secret"), Weight: 1}},
	}, true)
	require.NoError(t, err)
	_, err = mgr.UpsertRoutingRule(ctx, &schemas.SearchRoutingRule{
		Name:     "Slow Exa",
		Enabled:  true,
		Scope:    "global",
		Strategy: "priority",
		Targets:  []schemas.SearchRoutingTarget{{TargetType: schemas.SearchTargetTypeService, Provider: "slow-exa", Priority: 1, Weight: 1}},
	}, true)
	require.NoError(t, err)

	start := time.Now()
	_, bfErr := mgr.Search(nil, &schemas.BifrostSearchRequest{Query: "timeout test"})
	elapsed := time.Since(start)
	require.NotNil(t, bfErr)
	assert.Less(t, elapsed, 1800*time.Millisecond)
}

func TestSearchRouter_DirectLLMTargetAndMixedFallbackAndBudgetSkip(t *testing.T) {
	exaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"exa outage"}`))
	}))
	defer exaSrv.Close()

	llm := &fakeLLMInvoker{
		answer: "Direct Gemini Model Provider Search Answer",
		sources: []schemas.ResponsesWebSearchToolCallActionSearchSource{
			{Title: new("Gemini Doc"), URL: "https://ai.google.dev"},
		},
	}

	mgr := NewManager(nil, llm, nil)
	mgr.SetHTTPClient(exaSrv.Client())
	ctx := context.Background()

	// Dedicated provider with exhausted budget
	_, err := mgr.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name:        "tavily-budgeted",
		Type:        schemas.SearchProviderTypeService,
		ServiceType: schemas.SearchServiceTavily,
		BaseURL:     exaSrv.URL,
		Keys:        []schemas.SearchKey{{Name: "k", Value: *schemas.NewSecretVar("tvly-1"), Weight: 1}},
		Budget: &schemas.SearchBudgetConfig{
			MaxLimit:      1.0,
			CurrentUsage:  1.0,
			ResetDuration: "1d",
			LastReset:     time.Now().UTC(),
		},
	}, true)
	require.NoError(t, err)

	_, err = mgr.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name:        "exa-failing",
		Type:        schemas.SearchProviderTypeService,
		ServiceType: schemas.SearchServiceExa,
		BaseURL:     exaSrv.URL,
		Keys:        []schemas.SearchKey{{Name: "k", Value: *schemas.NewSecretVar("exa-1"), Weight: 1}},
	}, true)
	require.NoError(t, err)

	// Rule targets tavily-budgeted (skipped: budget exhausted) -> exa-failing (500) -> direct LLM Model Provider gemini/gemini-2.5-flash (NO wrapper in config_search_providers!)
	_, err = mgr.UpsertRoutingRule(ctx, &schemas.SearchRoutingRule{
		Name:     "Mixed Service to Direct LLM Fallback",
		Enabled:  true,
		Scope:    "global",
		Strategy: "priority",
		Targets: []schemas.SearchRoutingTarget{
			{TargetType: schemas.SearchTargetTypeService, Provider: "tavily-budgeted", Priority: 1, Weight: 1},
			{TargetType: schemas.SearchTargetTypeService, Provider: "exa-failing", Priority: 2, Weight: 1},
		},
		Fallbacks: []schemas.SearchRoutingFallback{
			{TargetType: schemas.SearchTargetTypeLLM, Provider: "gemini", Model: "gemini-2.5-flash", KeyID: "gem-key-1"},
		},
	}, true)
	require.NoError(t, err)

	resp, bfErr := mgr.Search(nil, &schemas.BifrostSearchRequest{Query: "gemini web search"})
	require.Nil(t, bfErr)
	require.NotNil(t, resp)
	assert.Equal(t, "gemini", resp.Provider)
	assert.Equal(t, "gemini-2.5-flash", resp.Model)
	assert.Equal(t, 2, resp.FallbackIndex)
	assert.Equal(t, schemas.Gemini, llm.lastProvider)
	assert.Equal(t, "gemini-2.5-flash", llm.lastModel)
	assert.Equal(t, "Direct Gemini Model Provider Search Answer", resp.Answer)

	// Weighted distribution test across two healthy targets
	ok1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"title":"A","url":"https://a.example","text":"a"}]}`))
	}))
	defer ok1.Close()
	ok2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"title":"B","url":"https://b.example","text":"b"}]}`))
	}))
	defer ok2.Close()

	mgrW := NewManager(nil, nil, nil)
	mgrW.SetHTTPClient(ok1.Client())
	_, _ = mgrW.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name: "p1", Type: schemas.SearchProviderTypeService, ServiceType: schemas.SearchServiceExa, BaseURL: ok1.URL,
		Keys: []schemas.SearchKey{{Name: "k", Value: *schemas.NewSecretVar("s1"), Weight: 1}},
	}, true)
	_, _ = mgrW.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name: "p2", Type: schemas.SearchProviderTypeService, ServiceType: schemas.SearchServiceExa, BaseURL: ok2.URL,
		Keys: []schemas.SearchKey{{Name: "k", Value: *schemas.NewSecretVar("s2"), Weight: 1}},
	}, true)
	_, err = mgrW.UpsertRoutingRule(ctx, &schemas.SearchRoutingRule{
		Name: "Weighted", Enabled: true, Scope: "global", Strategy: "weighted",
		Targets: []schemas.SearchRoutingTarget{
			{TargetType: schemas.SearchTargetTypeService, Provider: "p1", Weight: 0.7},
			{TargetType: schemas.SearchTargetTypeService, Provider: "p2", Weight: 0.3},
		},
	}, true)
	require.NoError(t, err)
	counts := map[string]int{}
	for i := 0; i < 40; i++ {
		r, e := mgrW.Search(nil, &schemas.BifrostSearchRequest{Query: "weighted"})
		require.Nil(t, e)
		counts[r.Provider]++
	}
	assert.Greater(t, counts["p1"], 0)
	assert.Greater(t, counts["p2"], 0)

	// All targets failing returns structured 502 error listing attempts
	mgrFail := NewManager(nil, nil, nil)
	mgrFail.SetHTTPClient(exaSrv.Client())
	_, _ = mgrFail.UpsertProvider(ctx, &schemas.SearchProviderConfig{
		Name: "broken", Type: schemas.SearchProviderTypeService, ServiceType: schemas.SearchServiceExa, BaseURL: exaSrv.URL,
		Keys: []schemas.SearchKey{{Name: "k", Value: *schemas.NewSecretVar("s1"), Weight: 1}},
	}, true)
	_, _ = mgrFail.UpsertRoutingRule(ctx, &schemas.SearchRoutingRule{
		Name: "Broken", Enabled: true, Scope: "global", Strategy: "priority",
		Targets: []schemas.SearchRoutingTarget{{TargetType: schemas.SearchTargetTypeService, Provider: "broken", Priority: 1, Weight: 1}},
	}, true)
	_, allErr := mgrFail.Search(nil, &schemas.BifrostSearchRequest{Query: "fail"})
	require.NotNil(t, allErr)
	require.NotNil(t, allErr.StatusCode)
	assert.Equal(t, 502, *allErr.StatusCode)
	assert.Contains(t, allErr.Error.Message, "all search targets failed")
}

func BenchmarkDetectWebSearchIntent_NonSearch(b *testing.B) {
	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "gpt-4.1",
			Params: &schemas.ChatParameters{
				Tools: []schemas.ChatTool{
					{Type: schemas.ChatToolTypeFunction, Function: &schemas.ChatToolFunction{Name: "read_file"}},
					{Type: schemas.ChatToolTypeFunction, Function: &schemas.ChatToolFunction{Name: "bash"}},
				},
			},
		},
	}
	b.ReportAllocs()
	for b.Loop() {
		if DetectWebSearchIntent(req) != WebSearchIntentNone {
			b.Fatal("expected WebSearchIntentNone")
		}
	}
}

func BenchmarkDetectWebSearchIntent_WebSearch(b *testing.B) {
	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "gemini-3.5-flash-lite",
			Params: &schemas.ChatParameters{
				Tools: []schemas.ChatTool{
					{Type: "google_search"},
				},
			},
		},
	}
	b.ReportAllocs()
	for b.Loop() {
		if DetectWebSearchIntent(req) != WebSearchIntentPure {
			b.Fatal("expected WebSearchIntentPure")
		}
	}
}

func BenchmarkDetectProxyWebSearchIntent_NonSearch(b *testing.B) {
	body := []byte(`{"model":"gemini-3.5-flash-lite","request":{"contents":[{"role":"user","parts":[{"text":"explain Go interfaces"}]}]}}`)
	b.ReportAllocs()
	for b.Loop() {
		if DetectProxyWebSearchIntent(body) != WebSearchIntentNone {
			b.Fatal("expected WebSearchIntentNone")
		}
	}
}

func BenchmarkPreCompiledCELMatchRule(b *testing.B) {
	mgr := NewManager(nil, nil, nil)
	_, err := mgr.UpsertRoutingRule(context.Background(), &schemas.SearchRoutingRule{
		Name:          "Bench Rule",
		Enabled:       true,
		Scope:         "global",
		Strategy:      "priority",
		CelExpression: `model == "gemini-3.5-flash-lite" && budget_used < 80 && !request.has_other_tools`,
		Targets:       []schemas.SearchRoutingTarget{{TargetType: schemas.SearchTargetTypeService, Provider: "exa", Priority: 1, Weight: 1}},
	}, true)
	if err != nil {
		b.Fatal(err)
	}
	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Provider: schemas.Antigravity,
			Model:    "gemini-3.5-flash-lite",
			Params:   &schemas.ChatParameters{WebSearchOptions: &schemas.ChatWebSearchOptions{}},
		},
	}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	b.ReportAllocs()
	for b.Loop() {
		if mgr.MatchRule(ctx, req, nil) == nil {
			b.Fatal("expected rule match")
		}
	}
}
