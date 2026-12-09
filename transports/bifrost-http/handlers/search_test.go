package handlers

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/bytedance/sonic"
	"github.com/fasthttp/router"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/core/search"
	"github.com/maximhq/bifrost/framework/configstore"
	"github.com/maximhq/bifrost/framework/modelcatalog"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

type mockSearchTargetStore struct {
	lib.HandlerStore
	providers []schemas.ModelProvider
	keys      map[schemas.ModelProvider][]schemas.Key
	catalog   *modelcatalog.ModelCatalog
}

func (m *mockSearchTargetStore) GetAllProviders() ([]schemas.ModelProvider, error) {
	return m.providers, nil
}

func (m *mockSearchTargetStore) GetProviderKeysRedacted(provider schemas.ModelProvider) ([]schemas.Key, error) {
	return m.keys[provider], nil
}

func (m *mockSearchTargetStore) GetModelCatalog() *modelcatalog.ModelCatalog {
	return m.catalog
}

func (m *mockSearchTargetStore) GetCustomProviderPassthrough(_ schemas.ModelProvider) (schemas.ModelProvider, bool, bool) {
	return "", false, false
}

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

	// 1. Create Dedicated Tavily Search Provider with timeout_seconds and multi-key priority
	status, body := call(fasthttp.MethodPost, "/api/search/providers", `{
		"name": "tavily-main",
		"type": "service",
		"service_type": "tavily",
		"timeout_seconds": 15,
		"base_url": "`+tavilySrv.URL+`",
		"keys": [{"name": "key-1", "value": "tvly-secret-123", "weight": 1, "priority": 1}],
		"budget": {"max_limit": 10, "reset_duration": "1M"},
		"rate_limit": {"request_max_limit": 100, "request_reset_duration": "1d"}
	}`)
	require.Equal(t, fasthttp.StatusCreated, status, string(body))

	// 2. Reject new type: "llm" creation in /api/search/providers
	status, body = call(fasthttp.MethodPost, "/api/search/providers", `{
		"name": "gemini-flash",
		"type": "llm",
		"llm_provider": "gemini",
		"models": ["gemini-3.8-flash"]
	}`)
	require.Equal(t, fasthttp.StatusBadRequest, status, string(body))
	assert.Contains(t, string(body), "/workspace/providers")

	// 3. List providers (verify secret redaction + timeout_seconds)
	status, body = call(fasthttp.MethodGet, "/api/search/providers", "")
	require.Equal(t, fasthttp.StatusOK, status)
	assert.NotContains(t, string(body), "tvly-secret-123")
	assert.Contains(t, string(body), `"timeout_seconds":15`)

	// 4. Validate CEL endpoint rejects invalid expressions and accepts valid ones
	status, body = call(fasthttp.MethodPost, "/api/search/routing-rules/validate-cel", `{"cel_expression":"unknown_var == \"x\""}`)
	require.Equal(t, fasthttp.StatusOK, status)
	assert.Contains(t, string(body), `"valid":false`)

	status, body = call(fasthttp.MethodPost, "/api/search/routing-rules/validate-cel", `{"cel_expression":"budget_used > 50 && model == \"gemini-3.5-flash-lite\""}`)
	require.Equal(t, fasthttp.StatusOK, status)
	assert.Contains(t, string(body), `"valid":true`)

	// 5. Create Search Routing Rule with invalid CEL -> 400
	status, body = call(fasthttp.MethodPost, "/api/search/routing-rules", `{
		"name": "Invalid CEL Rule",
		"enabled": true,
		"scope": "global",
		"cel_expression": "model",
		"targets": [{"target_type":"service","provider": "tavily-main", "priority": 1, "weight": 1}]
	}`)
	require.Equal(t, fasthttp.StatusBadRequest, status, string(body))

	// 6. Create valid Search Routing Rule targeting dedicated service + LLM fallback
	status, body = call(fasthttp.MethodPost, "/api/search/routing-rules", `{
		"name": "Default Search Route",
		"enabled": true,
		"scope": "global",
		"strategy": "priority",
		"priority": 0,
		"targets": [{"target_type":"service","provider": "tavily-main", "priority": 1, "weight": 1}],
		"fallbacks": [{"target_type":"llm","provider": "gemini", "model": "gemini-2.5-flash"}]
	}`)
	require.Equal(t, fasthttp.StatusCreated, status, string(body))

	// 7. Execute POST /v1/search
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

func TestSearchHandler_ListLLMTargetsFiltersByWebSearchCapability(t *testing.T) {
	dir := t.TempDir()
	pricingPath := filepath.Join(dir, "pricing.json")
	paramsPath := filepath.Join(dir, "params.json")
	catalogJSON := []byte(`{
		"gemini/gemini-2.5-flash": {"provider":"gemini","mode":"chat","base_model":"gemini-2.5-flash","supports_web_search":true},
		"gemini/text-embedding-004": {"provider":"gemini","mode":"embedding","base_model":"text-embedding-004","supports_web_search":false},
		"ollama/llama3.2": {"provider":"ollama","mode":"chat","base_model":"llama3.2","supports_web_search":false}
	}`)
	require.NoError(t, os.WriteFile(pricingPath, catalogJSON, 0o600))
	require.NoError(t, os.WriteFile(paramsPath, catalogJSON, 0o600))

	cs, err := configstore.NewConfigStore(t.Context(), &configstore.Config{
		Enabled: true,
		Type:    configstore.ConfigStoreTypeSQLite,
		Config:  &configstore.SQLiteConfig{Path: filepath.Join(dir, "config.db")},
	}, bifrost.NewNoOpLogger())
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close(t.Context()) })

	pricingURL, paramsURL := "file://"+pricingPath, "file://"+paramsPath
	disabled := int64(0)
	cat, err := modelcatalog.Init(t.Context(), &modelcatalog.Config{
		PricingURL:           &pricingURL,
		ModelParametersURL:   &paramsURL,
		MCPLibrarySyncInterval: &disabled,
	}, cs, bifrost.NewNoOpLogger())
	require.NoError(t, err)
	t.Cleanup(func() { _ = cat.Cleanup() })

	geminiKeys := []schemas.Key{
		{ID: "gem-k1", Name: "gemini-primary", Enabled: new(true), Models: schemas.WhiteList{"*"}},
		{ID: "gem-k2", Name: "gemini-disabled", Enabled: new(false), Models: schemas.WhiteList{"*"}},
	}
	ollamaKeys := []schemas.Key{
		{ID: "ollama-k1", Name: "ollama-local", Enabled: new(true), Models: schemas.WhiteList{"*"}},
	}
	cat.SetKeyConfigForProvider(schemas.Gemini, geminiKeys)
	cat.SetKeyConfigForProvider(schemas.Ollama, ollamaKeys)
	store := &mockSearchTargetStore{
		providers: []schemas.ModelProvider{schemas.Gemini, schemas.Ollama},
		keys: map[schemas.ModelProvider][]schemas.Key{
			schemas.Gemini: geminiKeys,
			schemas.Ollama: ollamaKeys,
		},
		catalog: cat,
	}

	mgr := search.NewManager(nil, nil, nil)
	handler := NewSearchHandler(mgr, store)
	r := router.New()
	handler.RegisterRoutes(r)

	var ctx fasthttp.RequestCtx
	ctx.Request.Header.SetMethod(fasthttp.MethodGet)
	ctx.Request.SetRequestURI("/api/search/llm-targets")
	r.Handler(&ctx)
	require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())

	var resp struct {
		Providers []SearchLLMTargetProvider `json:"providers"`
	}
	require.NoError(t, sonic.Unmarshal(ctx.Response.Body(), &resp))
	require.Len(t, resp.Providers, 1, "ollama has no web-search-capable models and must be excluded")
	assert.Equal(t, "gemini", resp.Providers[0].Provider)
	assert.Equal(t, []string{"gemini-2.5-flash"}, resp.Providers[0].Models)
	require.Len(t, resp.Providers[0].Keys, 1)
	assert.Equal(t, "gem-k1", resp.Providers[0].Keys[0].ID)
}

func TestSearchHandler_AliasesExplicitTargetsAndNoMatchError(t *testing.T) {
	var seenExaBody string
	exaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(b)
		seenExaBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Exa Result","url":"https://exa.ai/doc","text":"ok","score":0.9}]}`))
	}))
	defer exaSrv.Close()

	mgr := search.NewManager(nil, nil, nil)
	mgr.SetHTTPClient(exaSrv.Client())
	_, err := mgr.UpsertProvider(t.Context(), &schemas.SearchProviderConfig{
		Name:        "exa",
		Type:        schemas.SearchProviderTypeService,
		ServiceType: schemas.SearchServiceExa,
		BaseURL:     exaSrv.URL,
		Keys:        []schemas.SearchKey{{Name: "k1", Value: *schemas.NewSecretVar("exa-k1"), Weight: 1}},
	}, true)
	require.NoError(t, err)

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

	// 1. No rule + no explicit target -> 404 clear error
	status, body := call(fasthttp.MethodPost, "/v1/search", `{"query":"bifrost"}`)
	assert.Equal(t, fasthttp.StatusNotFound, status, string(body))
	assert.Contains(t, string(body), "no search routing rule matched")

	// 2. Exa/Brave aliases + model: "exa" -> resolves to dedicated search provider exa
	status, body = call(fasthttp.MethodPost, "/v1/search", `{"q":"bifrost gateway","numResults":3,"includeDomains":["go.dev"],"category":"news","model":"exa"}`)
	require.Equal(t, fasthttp.StatusOK, status, string(body))
	var resp schemas.BifrostSearchResponse
	require.NoError(t, sonic.Unmarshal(body, &resp))
	assert.Equal(t, "exa", resp.Provider)
	assert.Contains(t, seenExaBody, `"numResults":3`)
	assert.Contains(t, seenExaBody, `"includeDomains":["go.dev"]`)
	assert.Contains(t, seenExaBody, `"category":"news"`)

	// 3. Slash-delimited provider/model splits before CEL evaluation
	status, body = call(fasthttp.MethodPost, "/api/search/routing-rules", `{
		"name": "Antigravity Search to Exa",
		"enabled": true,
		"scope": "global",
		"strategy": "priority",
		"priority": 0,
		"cel_expression": "provider == \"antigravity\" && model == \"gemini-3.5-flash-lite\"",
		"targets": [{"target_type":"service","provider":"exa","priority":1,"weight":1}]
	}`)
	require.Equal(t, fasthttp.StatusCreated, status, string(body))

	status, body = call(fasthttp.MethodPost, "/v1/search", `{"query":"bifrost","count":4,"model":"antigravity/gemini-3.5-flash-lite"}`)
	require.Equal(t, fasthttp.StatusOK, status, string(body))
	require.NoError(t, sonic.Unmarshal(body, &resp))
	assert.Equal(t, "exa", resp.Provider)
	assert.Equal(t, "Antigravity Search to Exa", resp.MatchedRuleName)
}
