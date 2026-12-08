package search

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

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

func TestEvaluateSearchCEL_VisualBuilderExpressions(t *testing.T) {
	ec := searchEvalContext{
		query:       "Latest AI Gateway Benchmarks",
		provider:    "tavily-main",
		model:       "gemini-3.8-flash",
		searchDepth: "advanced",
		topic:       "news",
		timeRange:   "week",
		country:     "US",
		headers: map[string]string{
			"x-env":    "prod",
			"x-tenant": "acme-corp",
		},
		params: map[string]string{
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
	assert.True(t, evaluateSearchCEL(`query.contains("gateway")`, ec))
	assert.True(t, evaluateSearchCEL(`query.startsWith("latest")`, ec))
	assert.True(t, evaluateSearchCEL(`query.endsWith("benchmarks")`, ec))
	assert.True(t, evaluateSearchCEL(`query.matches("(?i)ai.*benchmarks")`, ec))
	assert.True(t, evaluateSearchCEL(`headers["x-env"] == "prod"`, ec))
	assert.True(t, evaluateSearchCEL(`headers["x-tenant"].startsWith("acme")`, ec))
	assert.True(t, evaluateSearchCEL(`"x-env" in headers`, ec))
	assert.False(t, evaluateSearchCEL(`!("x-env" in headers)`, ec))
	assert.True(t, evaluateSearchCEL(`!("x-missing" in headers)`, ec))
	assert.True(t, evaluateSearchCEL(`params["tier"] == "enterprise"`, ec))
	assert.True(t, evaluateSearchCEL(`(topic == "news" && search_depth == "advanced") || country == "ID"`, ec))
	assert.False(t, evaluateSearchCEL(`topic == "general" && search_depth == "advanced"`, ec))
	assert.True(t, evaluateSearchCEL(`time_range in ["day", "week"] && country == "US"`, ec))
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
