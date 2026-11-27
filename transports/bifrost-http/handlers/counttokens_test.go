package handlers

import (
	"context"
	"testing"

	"github.com/fasthttp/router"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/counttoken"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/valyala/fasthttp"
)

func TestDetectCountTokensProvider(t *testing.T) {
	tests := []struct {
		model string
		want  schemas.ModelProvider
	}{
		{model: "gemini-3.8-flash", want: schemas.Gemini},
		{model: "gemini-2.5-pro", want: schemas.Gemini},
		{model: "models/gemini-2.5-flash", want: schemas.Gemini},
		{model: "google/gemini-3.8-flash", want: schemas.Gemini},
		{model: "claude-sonnet-4-5", want: schemas.Anthropic},
		{model: "anthropic.claude-3-7-sonnet", want: schemas.Anthropic},
		{model: "gpt-4o-mini", want: schemas.OpenAI},
		{model: "o3-mini", want: schemas.OpenAI},
		{model: "deepseek-chat", want: schemas.DeepSeek},
		{model: "command-r-plus", want: schemas.Cohere},
		{model: "anthropic/claude-opus-4", want: schemas.Anthropic},
		{model: "openai/gpt-4o", want: schemas.OpenAI},
		{model: "supermemory-heavy", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.model, func(t *testing.T) {
			if got := detectCountTokensProvider(tc.model); got != tc.want {
				t.Fatalf("detectCountTokensProvider(%q) = %q, want %q", tc.model, got, tc.want)
			}
		})
	}
}

func TestNormalizeCountTokensModelForProvider(t *testing.T) {
	cfg := &lib.Config{
		Providers: map[schemas.ModelProvider]configstore.ProviderConfig{
			schemas.Gemini: {
				Keys: []schemas.Key{
					{
						ID:     "k1",
						Models: schemas.WhiteList{"gemini-3.8-flash", "gemini-embedding-001"},
					},
				},
			},
		},
	}

	if got := normalizeCountTokensModelForProvider(cfg, schemas.Gemini, "gemini-3-8-flash"); got != "gemini-3.8-flash" {
		t.Fatalf("expected gemini-3-8-flash -> gemini-3.8-flash, got %q", got)
	}
	if got := normalizeCountTokensModelForProvider(cfg, schemas.Gemini, "google/gemini-3.8-flash"); got != "gemini-3.8-flash" {
		t.Fatalf("expected google/gemini-3.8-flash -> gemini-3.8-flash, got %q", got)
	}
	if got := normalizeCountTokensModelForProvider(cfg, schemas.Gemini, "models/gemini-3-8-flash"); got != "gemini-3.8-flash" {
		t.Fatalf("expected models/gemini-3-8-flash -> gemini-3.8-flash, got %q", got)
	}
}

func TestPrepareUnifiedCountTokensRequest_AllFormats(t *testing.T) {
	cfg := &lib.Config{
		Providers: map[schemas.ModelProvider]configstore.ProviderConfig{
			schemas.Gemini: {
				Keys: []schemas.Key{
					{
						ID:     "k1",
						Models: schemas.WhiteList{"gemini-3.8-flash"},
					},
				},
			},
		},
	}

	t.Run("openai_responses_with_gemini_model", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{"model":"gemini-3.8-flash","input":[{"role":"user","content":"hello world"}]}`)
		bifrostCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		req, err := prepareUnifiedCountTokensRequest(ctx, cfg, bifrostCtx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.Provider != schemas.Gemini || req.Model != "gemini-3.8-flash" {
			t.Fatalf("got provider=%q model=%q, want gemini/gemini-3.8-flash", req.Provider, req.Model)
		}
		if len(req.Input) != 1 {
			t.Fatalf("expected 1 input item, got %d", len(req.Input))
		}
	})

	t.Run("openai_chat_with_gpt_model", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"count these tokens"}]}`)
		bifrostCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		req, err := prepareUnifiedCountTokensRequest(ctx, cfg, bifrostCtx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.Provider != schemas.OpenAI || req.Model != "gpt-4o-mini" {
			t.Fatalf("got provider=%q model=%q, want openai/gpt-4o-mini", req.Provider, req.Model)
		}
		if len(req.Input) != 1 {
			t.Fatalf("expected 1 input item, got %d", len(req.Input))
		}
	})

	t.Run("anthropic_messages_with_claude_model", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{"model":"claude-sonnet-4-5","system":"be concise","messages":[{"role":"user","content":"hello claude"}]}`)
		bifrostCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		req, err := prepareUnifiedCountTokensRequest(ctx, cfg, bifrostCtx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.Provider != schemas.Anthropic || req.Model != "claude-sonnet-4-5" {
			t.Fatalf("got provider=%q model=%q, want anthropic/claude-sonnet-4-5", req.Provider, req.Model)
		}
		if len(req.Input) == 0 {
			t.Fatalf("expected non-empty input items")
		}
	})

	t.Run("gemini_contents_format", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{"model":"models/gemini-3-8-flash","contents":[{"role":"user","parts":[{"text":"hello gemini"}]}]}`)
		bifrostCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		req, err := prepareUnifiedCountTokensRequest(ctx, cfg, bifrostCtx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.Provider != schemas.Gemini || req.Model != "gemini-3.8-flash" {
			t.Fatalf("got provider=%q model=%q, want gemini/gemini-3.8-flash", req.Provider, req.Model)
		}
		if len(req.Input) != 1 {
			t.Fatalf("expected 1 input item, got %d", len(req.Input))
		}
	})

	t.Run("gemini_generate_content_request_envelope", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{"generateContentRequest":{"model":"gemini-3.8-flash","contents":[{"role":"user","parts":[{"text":"enveloped"}]}]}}`)
		bifrostCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		req, err := prepareUnifiedCountTokensRequest(ctx, cfg, bifrostCtx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.Provider != schemas.Gemini || req.Model != "gemini-3.8-flash" {
			t.Fatalf("got provider=%q model=%q, want gemini/gemini-3.8-flash", req.Provider, req.Model)
		}
		if len(req.Input) != 1 {
			t.Fatalf("expected 1 input item, got %d", len(req.Input))
		}
	})

	t.Run("gomemory_hybrid_payload_with_routing_alias", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{"model":"supermemory-heavy","input":[{"role":"user","content":"count me"}],"messages":[{"role":"user","content":"count me"}]}`)
		bifrostCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		req, err := prepareUnifiedCountTokensRequest(ctx, cfg, bifrostCtx)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if req.Provider != "" || req.Model != "supermemory-heavy" {
			t.Fatalf("got provider=%q model=%q, want empty provider and model supermemory-heavy", req.Provider, req.Model)
		}
		if len(req.Input) != 1 {
			t.Fatalf("expected 1 input item, got %d", len(req.Input))
		}
	})
}

func TestUnifiedCountTokensPathMapping(t *testing.T) {
	if got, ok := PathToTypeMapping["/v1/count_tokens"]; !ok || got != schemas.CountTokensRequest {
		t.Fatalf("PathToTypeMapping[%q] = (%q, %v), want %q", "/v1/count_tokens", got, ok, schemas.CountTokensRequest)
	}
	for _, forbidden := range []string{"/count_token", "/counttokens", "/count_tokens", "/v1/count_token", "/v1/counttokens"} {
		if got, ok := PathToTypeMapping[forbidden]; ok {
			t.Fatalf("PathToTypeMapping[%q] unexpectedly registered as %q", forbidden, got)
		}
	}
}

func TestUnifiedCountTokensRegisteredRoutes(t *testing.T) {
	r := router.New()
	(&CompletionHandler{config: &lib.Config{ClientConfig: &configstore.ClientConfig{}}}).RegisterRoutes(r)

	t.Run("allows_v1_count_tokens", func(t *testing.T) {
		var ctx fasthttp.RequestCtx
		ctx.Request.Header.SetMethod(fasthttp.MethodPost)
		ctx.Request.SetRequestURI("/v1/count_tokens")
		r.Handler(&ctx)
		if ctx.Response.StatusCode() != fasthttp.StatusBadRequest {
			t.Fatalf("POST /v1/count_tokens status = %d, want %d (routed to unifiedCountTokens)", ctx.Response.StatusCode(), fasthttp.StatusBadRequest)
		}
	})

	for _, forbidden := range []string{"/count_token", "/counttokens", "/count_tokens", "/v1/count_token", "/v1/counttokens"} {
		t.Run("rejects_"+forbidden, func(t *testing.T) {
			var ctx fasthttp.RequestCtx
			ctx.Request.Header.SetMethod(fasthttp.MethodPost)
			ctx.Request.SetRequestURI(forbidden)
			r.Handler(&ctx)
			if ctx.Response.StatusCode() != fasthttp.StatusNotFound {
				t.Fatalf("POST %s status = %d, want %d", forbidden, ctx.Response.StatusCode(), fasthttp.StatusNotFound)
			}
		})
	}
}

func TestApplyCountTokenRule(t *testing.T) {
	store := newMockCountTokenRuleConfigStore()
	requireNoErr := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	requireNoErr(store.CreateCountTokenRule(context.Background(), &configstoreTables.TableCountTokenRule{
		ID:             "rule-alias",
		Name:           "Alias Supermemory Fast",
		Enabled:        bifrost.Ptr(true),
		Priority:       1,
		CelExpression:  `model == "supermemory-fast"`,
		TargetProvider: "gemini",
		TargetModel:    bifrost.Ptr("gemini-3-8-flash"),
		TargetKeyID:    bifrost.Ptr("key-gem-1"),
	}))
	requireNoErr(store.CreateCountTokenRule(context.Background(), &configstoreTables.TableCountTokenRule{
		ID:             "rule-header-only-prov",
		Name:           "Header Provider Override",
		Enabled:        bifrost.Ptr(true),
		Priority:       5,
		CelExpression:  `headers["X-Client"] == "gomemory"`,
		TargetProvider: "anthropic",
	}))

	engine, err := counttoken.NewEngine(store, nil)
	requireNoErr(err)

	cfg := &lib.Config{
		Providers: map[schemas.ModelProvider]configstore.ProviderConfig{
			schemas.Gemini: {
				Keys: []schemas.Key{
					{ID: "key-gem-1", Models: schemas.WhiteList{"gemini-3.8-flash"}},
				},
			},
		},
	}

	t.Run("matches_alias_pins_provider_model_and_key", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		bifrostCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		req := &schemas.BifrostResponsesRequest{
			Model:     "supermemory-fast",
			Fallbacks: []schemas.Fallback{{Provider: schemas.OpenAI, Model: "gpt-4o"}},
		}

		matched := applyCountTokenRule(ctx, cfg, engine, bifrostCtx, req)
		if !matched {
			t.Fatalf("expected rule to match")
		}
		if req.Provider != schemas.Gemini || req.Model != "gemini-3.8-flash" {
			t.Fatalf("got provider=%q model=%q, want gemini/gemini-3.8-flash", req.Provider, req.Model)
		}
		if len(req.Fallbacks) != 0 {
			t.Fatalf("expected fallbacks cleared, got %v", req.Fallbacks)
		}
		if keyID, _ := bifrostCtx.Value(schemas.BifrostContextKeyAPIKeyID).(string); keyID != "key-gem-1" {
			t.Fatalf("got keyID=%q, want key-gem-1", keyID)
		}
		if flag, _ := bifrostCtx.Value(schemas.BifrostContextKeyCountTokenRuleMatched).(bool); !flag {
			t.Fatalf("expected BifrostContextKeyCountTokenRuleMatched=true")
		}
	})

	t.Run("matches_header_keeps_incoming_model_when_target_model_empty", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.Header.Set("X-Client", "gomemory")
		bifrostCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		req := &schemas.BifrostResponsesRequest{
			Provider: schemas.OpenAI,
			Model:    "claude-sonnet-4-5",
		}

		matched := applyCountTokenRule(ctx, cfg, engine, bifrostCtx, req)
		if !matched {
			t.Fatalf("expected header rule to match")
		}
		if req.Provider != schemas.Anthropic || req.Model != "claude-sonnet-4-5" {
			t.Fatalf("got provider=%q model=%q, want anthropic/claude-sonnet-4-5", req.Provider, req.Model)
		}
		if keyID, _ := bifrostCtx.Value(schemas.BifrostContextKeyAPIKeyID).(string); keyID != "" {
			t.Fatalf("expected empty keyID, got %q", keyID)
		}
	})

	t.Run("unmatched_returns_false_and_leaves_context_clean", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		bifrostCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		req := &schemas.BifrostResponsesRequest{
			Provider: schemas.OpenAI,
			Model:    "gpt-4o",
		}

		matched := applyCountTokenRule(ctx, cfg, engine, bifrostCtx, req)
		if matched {
			t.Fatalf("expected no rule match")
		}
		if flag, _ := bifrostCtx.Value(schemas.BifrostContextKeyCountTokenRuleMatched).(bool); flag {
			t.Fatalf("did not expect BifrostContextKeyCountTokenRuleMatched to be set")
		}
	})
}
