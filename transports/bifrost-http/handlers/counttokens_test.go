package handlers

import (
	"context"
	"testing"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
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
	for _, p := range []string{"/v1/count_tokens", "/v1/counttokens", "/count_tokens", "/counttokens"} {
		if got, ok := PathToTypeMapping[p]; !ok || got != schemas.CountTokensRequest {
			t.Fatalf("PathToTypeMapping[%q] = (%q, %v), want %q", p, got, ok, schemas.CountTokensRequest)
		}
	}
}
