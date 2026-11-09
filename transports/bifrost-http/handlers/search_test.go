package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bytedance/sonic"
	"github.com/fasthttp/router"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/core/search"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

func TestSearchHandler_CRUDAndInference(t *testing.T) {
	tavilySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tvly-secret-123", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answer":"Bifrost is an AI gateway","results":[{"title":"Bifrost Docs","url":"https://docs.getbifrost.ai","content":"High performance AI gateway","score":0.99}]}`))
	}))
	defer tavilySrv.Close()

	mgr := search.NewManager(nil, nil, nil)
	mgr.SetHTTPClient(tavilySrv.Client())

	handler := NewSearchHandler(mgr, nil)
	r := router.New()
	handler.RegisterRoutes(r)
	handler.RegisterInferenceRoutes(r)

	call := func(method, path, body string) (int, []byte) {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(method)
		ctx.Request.SetRequestURI(path)
		if body != "" {
			ctx.Request.Header.SetContentType("application/json")
			ctx.Request.SetBodyString(body)
		}
		r.Handler(&ctx)
		return ctx.Response.StatusCode(), append([]byte(nil), ctx.Response.Body()...)
	}

	// 1. Create Tavily Search Provider
	status, body := call(fasthttp.MethodPost, "/api/search/providers", `{
		"name": "tavily-main",
		"type": "service",
		"service_type": "tavily",
		"base_url": "`+tavilySrv.URL+`",
		"keys": [{"name": "key-1", "value": "tvly-secret-123", "weight": 1}],
		"budget": {"max_limit": 10, "reset_duration": "1M"},
		"rate_limit": {"request_max_limit": 100, "request_reset_duration": "1d"}
	}`)
	require.Equal(t, fasthttp.StatusCreated, status, string(body))

	// 2. Create LLM Search Provider (no API key needed)
	status, body = call(fasthttp.MethodPost, "/api/search/providers", `{
		"name": "gemini-flash",
		"type": "llm",
		"llm_provider": "gemini",
		"models": ["gemini-3.8-flash"]
	}`)
	require.Equal(t, fasthttp.StatusCreated, status, string(body))

	// 3. List providers (verify secret redaction)
	status, body = call(fasthttp.MethodGet, "/api/search/providers", "")
	require.Equal(t, fasthttp.StatusOK, status)
	assert.NotContains(t, string(body), "tvly-secret-123")
	assert.Contains(t, string(body), "gemini-3.8-flash")

	// 4. Create Search Routing Rule
	status, body = call(fasthttp.MethodPost, "/api/search/routing-rules", `{
		"name": "Default Search Route",
		"enabled": true,
		"scope": "global",
		"strategy": "priority",
		"priority": 0,
		"targets": [{"provider": "tavily-main", "priority": 1, "weight": 1}],
		"fallbacks": [{"provider": "gemini-flash", "model": "gemini-3.8-flash"}]
	}`)
	require.Equal(t, fasthttp.StatusCreated, status, string(body))

	// 5. Execute POST /v1/search
	status, body = call(fasthttp.MethodPost, "/v1/search", `{"query": "what is bifrost"}`)
	require.Equal(t, fasthttp.StatusOK, status, string(body))

	var resp schemas.BifrostSearchResponse
	require.NoError(t, sonic.Unmarshal(body, &resp))
	assert.Equal(t, "tavily-main", resp.Provider)
	assert.Equal(t, "Default Search Route", resp.MatchedRuleName)
	assert.Equal(t, "Bifrost is an AI gateway", resp.Answer)
	require.Len(t, resp.Results, 1)
	assert.Equal(t, "https://docs.getbifrost.ai", resp.Results[0].URL)
}
