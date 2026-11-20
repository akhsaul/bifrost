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
