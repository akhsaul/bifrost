package integrations

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/core/search"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

func TestAntigravityProxy_SearchRuleGatingAndPassthrough(t *testing.T) {
	exaCalls := 0
	exaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exaCalls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Exa Go","url":"https://go.dev","content":"Go 1.27","score":0.95}]}`))
	}))
	defer exaSrv.Close()

	mgr := search.NewManager(nil, nil, nil)
	mgr.SetHTTPClient(exaSrv.Client())
	_, err := mgr.UpsertProvider(t.Context(), &schemas.SearchProviderConfig{
		Name:        "exa",
		Type:        schemas.SearchProviderTypeService,
		ServiceType: schemas.SearchServiceExa,
		BaseURL:     exaSrv.URL,
		Keys:        []schemas.SearchKey{{Name: "k1", Value: *schemas.NewSecretVar("secret"), Weight: 1}},
	}, true)
	require.NoError(t, err)

	g := NewGenericRouter(nil, &mockHandlerStore{}, nil, nil, &PassthroughConfig{
		Provider: schemas.Antigravity,
	}, &testLogger{})
	g.SetSearchManager(mgr)

	payload := `{"model":"gemini-3.5-flash-lite","request":{"contents":[{"role":"user","parts":[{"text":"latest go release"}]}],"tools":[{"googleSearch":{}}]}}`

	// 1. With ZERO Search Routing Rules: search manager MUST NOT hijack the Antigravity proxy request.
	// Since proxyEngine is nil here, handleAntigravityProxyWithMeta falls through to normal proxy rule check (403 no proxy rule matched),
	// proving Exa was NOT called.
	var ctx1 fasthttp.RequestCtx
	ctx1.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx1.Request.SetRequestURI("/antigravity/v1internal:generateContent")
	ctx1.Request.SetBodyString(payload)
	handled := g.handleAntigravityProxyWithMeta(&ctx1, "/v1internal:generateContent", []byte(payload), ctx1.Time(), "inference", "", nil, false)
	assert.True(t, handled)
	assert.Equal(t, 0, exaCalls, "exa must NOT be called when no Search Routing Rule matches")
	assert.NotEqual(t, fasthttp.StatusOK, ctx1.Response.StatusCode())

	// 2. Add matching Search Routing Rule -> pure Antigravity googleSearch request short-circuits to Exa (sync).
	_, err = mgr.UpsertRoutingRule(t.Context(), &schemas.SearchRoutingRule{
		Name:          "Antigravity Gemini Search to Exa",
		Enabled:       true,
		Scope:         "global",
		Strategy:      "priority",
		CelExpression: `provider == "antigravity" && model == "gemini-3.5-flash-lite"`,
		Targets:       []schemas.SearchRoutingTarget{{TargetType: schemas.SearchTargetTypeService, Provider: "exa", Priority: 1, Weight: 1}},
	}, true)
	require.NoError(t, err)

	var ctx2 fasthttp.RequestCtx
	ctx2.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx2.Request.SetRequestURI("/antigravity/v1internal:generateContent")
	ctx2.Request.SetBodyString(payload)
	handled = g.handleAntigravityProxyWithMeta(&ctx2, "/v1internal:generateContent", []byte(payload), ctx2.Time(), "inference", "", nil, false)
	assert.True(t, handled)
	assert.Equal(t, 1, exaCalls)
	assert.Equal(t, fasthttp.StatusOK, ctx2.Response.StatusCode())
	assert.Contains(t, string(ctx2.Response.Body()), "https://go.dev")

	// 3. Streaming Antigravity googleSearch request also short-circuits cleanly as SSE.
	var ctx3 fasthttp.RequestCtx
	ctx3.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx3.Request.SetRequestURI("/antigravity/v1internal:streamGenerateContent?alt=sse")
	ctx3.Request.SetBodyString(payload)
	handled = g.handleAntigravityProxyWithMeta(&ctx3, "/v1internal:streamGenerateContent", []byte(payload), ctx3.Time(), "inference", "", nil, false)
	assert.True(t, handled)
	assert.Equal(t, 2, exaCalls)
	assert.Equal(t, fasthttp.StatusOK, ctx3.Response.StatusCode())
	assert.Contains(t, string(ctx3.Response.Body()), "data: ")
	assert.Contains(t, string(ctx3.Response.Body()), "https://go.dev")
}
