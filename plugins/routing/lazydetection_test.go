package routing

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/kvstore"
	"github.com/maximhq/bifrost/plugins/routing/rules"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractRequestEffort(t *testing.T) {
	t.Run("chat request reasoning effort", func(t *testing.T) {
		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Params: &schemas.ChatParameters{
					Reasoning: &schemas.ChatReasoning{Effort: schemas.Ptr(" HIGH ")},
				},
			},
		}
		require.Equal(t, "high", extractRequestEffort(req))
	})

	t.Run("responses request per-message output_config overrides params effort", func(t *testing.T) {
		req := &schemas.BifrostRequest{
			RequestType: schemas.ResponsesRequest,
			ResponsesRequest: &schemas.BifrostResponsesRequest{
				Params: &schemas.ResponsesParameters{
					Reasoning: &schemas.ResponsesParametersReasoning{Effort: schemas.Ptr("low")},
				},
				Input: []schemas.ResponsesMessage{
					{
						Role:         schemas.Ptr(schemas.ResponsesInputMessageRoleSystem),
						OutputConfig: &schemas.ResponsesMessageOutputConfig{Effort: schemas.Ptr("xhigh")},
					},
				},
			},
		}
		require.Equal(t, "xhigh", extractRequestEffort(req))
	})
}

func TestExtractLastUserMessage(t *testing.T) {
	t.Run("chat request skips trailing assistant message", func(t *testing.T) {
		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Input: []schemas.ChatMessage{
					{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("first question")}},
					{Role: schemas.ChatMessageRoleAssistant, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("first answer")}},
					{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("  git commit please  ")}},
					{Role: schemas.ChatMessageRoleAssistant, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("working on it")}},
				},
			},
		}
		require.Equal(t, "git commit please", extractLastUserMessage(req))
	})

	t.Run("responses request reads latest user item", func(t *testing.T) {
		req := &schemas.BifrostRequest{
			RequestType: schemas.ResponsesRequest,
			ResponsesRequest: &schemas.BifrostResponsesRequest{
				Input: []schemas.ResponsesMessage{
					{Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser), Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("earlier")}},
					{Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser), Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("latest prompt")}},
				},
			},
		}
		require.Equal(t, "latest prompt", extractLastUserMessage(req))
	})
}

func TestResolveCountTokensTarget(t *testing.T) {
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	defer ctx.Cancel()

	prov, model := resolveCountTokensTarget(ctx, schemas.OpenRouter, "openrouter/google/gemini-2.5-flash", nil)
	require.Equal(t, schemas.Gemini, prov)
	require.Equal(t, "google/gemini-2.5-flash", model)

	prov, model = resolveCountTokensTarget(ctx, schemas.OpenRouter, "claude-sonnet-4-5", nil)
	require.Equal(t, schemas.Anthropic, prov)
	require.Equal(t, "claude-sonnet-4-5", model)

	prov, model = resolveCountTokensTarget(ctx, "", "gpt-5", nil)
	require.Equal(t, schemas.OpenAI, prov)
	require.Equal(t, "gpt-5", model)
}

func TestRoutingTotalTokens_SessionHitsOnceThenReusesResponseUsage(t *testing.T) {
	logger := rules.NewMockLogger()
	ruleStore, err := rules.NewLocalStore(context.Background(), logger, nil)
	require.NoError(t, err)

	enabled := true
	targetProvider := "anthropic"
	targetModel := "claude-opus-4-5"
	require.NoError(t, ruleStore.UpsertRule(context.Background(), &configstoreTables.TableRoutingRule{
		ID:            "rule-large-ctx",
		Name:          "Large context to opus",
		Scope:         "global",
		Priority:      1,
		Enabled:       &enabled,
		CelExpression: `total_tokens > 5000`,
		Targets:       []configstoreTables.TableRoutingTarget{{Provider: &targetProvider, Model: &targetModel, Weight: 1.0}},
	}))

	kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
	require.NoError(t, err)
	plugin, err := InitFromStore(context.Background(), &Config{KVStore: kv}, logger, nil, ruleStore, NewMockGovernance())
	require.NoError(t, err)
	defer plugin.Cleanup()

	var countCalls atomic.Int32
	var seenProvider schemas.ModelProvider
	plugin.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, req *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
		countCalls.Add(1)
		seenProvider = req.Provider
		total := 1200
		return &schemas.BifrostCountTokensResponse{
			InputTokens: 1200,
			TotalTokens: &total,
		}, nil
	})

	// Turn 1: hits CountTokensRequest once (1200 <= 5000, so rule does not match).
	ctx1 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	defer ctx1.Cancel()
	ctx1.SetValue(schemas.BifrostContextKeySessionID, "sess-token-1")
	req1 := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Provider: schemas.OpenRouter,
			Model:    "gemini-2.5-flash",
			Input:    []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}}},
		},
	}
	require.NoError(t, plugin.PreRequestHook(ctx1, req1))
	require.Equal(t, int32(1), countCalls.Load())
	require.Equal(t, schemas.Gemini, seenProvider)
	require.Equal(t, "gemini-2.5-flash", req1.ChatRequest.Model)

	// Simulate provider response in PostLLMHook with 7500 total tokens.
	resp1 := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			Usage: &schemas.BifrostLLMUsage{PromptTokens: 7000, CompletionTokens: 500, TotalTokens: 7500},
			ExtraFields: schemas.BifrostResponseExtraFields{
				RequestType: schemas.ChatCompletionRequest,
			},
		},
	}
	_, _, postErr := plugin.PostLLMHook(ctx1, resp1, nil)
	require.NoError(t, postErr)

	// Turn 2 in same session: reuses 7500 from KVStore (> 5000 -> matches!) without calling CountTokensRequest.
	ctx2 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	defer ctx2.Cancel()
	ctx2.SetValue(schemas.BifrostContextKeySessionID, "sess-token-1")
	req2 := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Provider: schemas.OpenRouter,
			Model:    "gemini-2.5-flash",
			Input:    []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("next")}}},
		},
	}
	require.NoError(t, plugin.PreRequestHook(ctx2, req2))
	require.Equal(t, int32(1), countCalls.Load(), "turn 2 must reuse cached usage metadata instead of calling CountTokensRequest")
	require.Equal(t, schemas.Anthropic, req2.ChatRequest.Provider)
	require.Equal(t, "claude-opus-4-5", req2.ChatRequest.Model)
}

func newLazyTestPlugin(t *testing.T, kv schemas.KVStore, routingRules ...*configstoreTables.TableRoutingRule) *RoutingPlugin {
	t.Helper()
	logger := rules.NewMockLogger()
	ruleStore, err := rules.NewLocalStore(context.Background(), logger, nil)
	require.NoError(t, err)
	for _, r := range routingRules {
		require.NoError(t, ruleStore.UpsertRule(context.Background(), r))
	}
	plugin, err := InitFromStore(context.Background(), &Config{KVStore: kv}, logger, nil, ruleStore, NewMockGovernance())
	require.NoError(t, err)
	t.Cleanup(func() { _ = plugin.Cleanup() })
	return plugin
}

func TestRoutingTotalTokens_CountTokenRuleTurn1(t *testing.T) {
	t.Run("unprefixed alias bifrost-test with TargetProvider and TargetModel leaves inference req unmutated by count rule", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv, &configstoreTables.TableRoutingRule{
			ID:            "route-alias",
			Name:          "Route Bifrost Test",
			Scope:         "global",
			Priority:      1,
			Enabled:       bifrost.Ptr(true),
			CelExpression: `model == "bifrost-test" && total_tokens > 0`,
			Targets: []configstoreTables.TableRoutingTarget{{
				Provider: bifrost.Ptr("anthropic"),
				Model:    bifrost.Ptr("claude-sonnet-4-5"),
				Weight:   1.0,
			}},
		})

		plugin.SetCountTokenRuleResolver(func(_ *schemas.BifrostContext, provider schemas.ModelProvider, model string, headers map[string]string) *CountTokenRuleDecision {
			if model == "bifrost-test" && headers["x-client"] == "agy" {
				return &CountTokenRuleDecision{
					RuleID:         "ct-1",
					RuleName:       "Bifrost Test Count Rule",
					TargetProvider: schemas.Gemini,
					TargetModel:    "gemini-2.5-flash",
				}
			}
			return nil
		})

		var countCalls atomic.Int32
		var countProv schemas.ModelProvider
		var countModel string
		var skipPipeline bool
		var ctMatched bool
		plugin.SetCountTokensRequestExecutor(func(cCtx *schemas.BifrostContext, cReq *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			countProv = cReq.Provider
			countModel = cReq.Model
			skipPipeline, _ = cCtx.Value(schemas.BifrostContextKeySkipPluginPipeline).(bool)
			ctMatched, _ = cCtx.Value(schemas.BifrostContextKeyCountTokenRuleMatched).(bool)
			total := 350
			return &schemas.BifrostCountTokensResponse{InputTokens: 350, TotalTokens: &total}, nil
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer ctx.Cancel()
		ctx.SetValue(schemas.BifrostContextKeySessionID, "sess-ct-1")
		ctx.SetValue(schemas.BifrostContextKeyRequestHeaders, map[string]string{"x-client": "agy"})

		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model:     "bifrost-test",
				Fallbacks: []schemas.Fallback{{Provider: schemas.OpenAI, Model: "gpt-4o"}},
				Input:     []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hello alias")}}},
			},
		}

		require.NoError(t, plugin.PreRequestHook(ctx, req))
		require.Equal(t, int32(1), countCalls.Load())
		require.Equal(t, schemas.Gemini, countProv)
		require.Equal(t, "gemini-2.5-flash", countModel)
		require.True(t, skipPipeline)
		require.True(t, ctMatched)

		// Inference request routed by the routing rule, not mutated to gemini/gemini-2.5-flash.
		require.Equal(t, schemas.Anthropic, req.ChatRequest.Provider)
		require.Equal(t, "claude-sonnet-4-5", req.ChatRequest.Model)
		require.Equal(t, []schemas.Fallback{{Provider: schemas.OpenAI, Model: "gpt-4o"}}, req.ChatRequest.Fallbacks)

		// Baseline persisted in sessionTokenStore.
		stored, found, loadErr := plugin.tokenStore.load(sessionTokenKey(ctx))
		require.NoError(t, loadErr)
		require.True(t, found)
		require.Equal(t, 350, stored)

		// Diagnostic log records count_token_rule source.
		var sawRuleLog bool
		for _, entry := range ctx.GetRoutingEngineLogs() {
			if strings.Contains(entry.Message, "count_token_rule") && strings.Contains(entry.Message, "Bifrost Test Count Rule") {
				sawRuleLog = true
			}
		}
		require.True(t, sawRuleLog)
	})

	t.Run("omitted TargetModel keeps request model and TargetKeyID survives PrepareContextForInternalRequest", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv, &configstoreTables.TableRoutingRule{
			ID:            "route-pin",
			Name:          "Route With Key Pin",
			Scope:         "global",
			Priority:      1,
			Enabled:       bifrost.Ptr(true),
			CelExpression: `total_tokens > 100`,
			Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("gpt-4o"), Weight: 1.0}},
		})

		plugin.SetCountTokenRuleResolver(func(_ *schemas.BifrostContext, _ schemas.ModelProvider, _ string, _ map[string]string) *CountTokenRuleDecision {
			return &CountTokenRuleDecision{
				RuleID:         "ct-pin",
				RuleName:       "Pin Key Rule",
				TargetProvider: schemas.Gemini,
				TargetModel:    "", // omitted -> keeps bare incoming model
				TargetKeyID:    "pinned-gem-key-9",
			}
		})

		var seenProv schemas.ModelProvider
		var seenModel string
		var seenKeyID string
		plugin.SetCountTokensRequestExecutor(func(cCtx *schemas.BifrostContext, cReq *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			seenProv = cReq.Provider
			seenModel = cReq.Model
			seenKeyID, _ = cCtx.Value(schemas.BifrostContextKeyAPIKeyID).(string)
			return &schemas.BifrostCountTokensResponse{InputTokens: 250}, nil
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer ctx.Cancel()
		// Caller had a different key pinned on parent context; PrepareContextForInternalRequest clears it
		// before Count Token Rule TargetKeyID is stamped.
		ctx.SetValue(schemas.BifrostContextKeyAPIKeyID, "caller-key-other")
		ctx.SetValue(schemas.BifrostContextKeySessionID, "sess-pin")

		req := &schemas.BifrostRequest{
			RequestType: schemas.ResponsesRequest,
			ResponsesRequest: &schemas.BifrostResponsesRequest{
				Model: "custom-model-v1",
				Input: []schemas.ResponsesMessage{{
					Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
					Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hi")},
				}},
			},
		}

		require.NoError(t, plugin.PreRequestHook(ctx, req))
		require.Equal(t, schemas.Gemini, seenProv)
		require.Equal(t, "custom-model-v1", seenModel)
		require.Equal(t, "pinned-gem-key-9", seenKeyID)
		require.Equal(t, schemas.OpenAI, req.ResponsesRequest.Provider)
		require.Equal(t, "gpt-4o", req.ResponsesRequest.Model)
	})

	t.Run("strict no-fallback when matched Count Token Rule call fails or returns non-positive", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv, &configstoreTables.TableRoutingRule{
			ID:            "route-fail",
			Name:          "Route On Total Tokens",
			Scope:         "global",
			Priority:      1,
			Enabled:       bifrost.Ptr(true),
			CelExpression: `total_tokens < 999999`,
			Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("gpt-4o"), Weight: 1.0}},
		})

		plugin.SetCountTokenRuleResolver(func(_ *schemas.BifrostContext, _ schemas.ModelProvider, _ string, _ map[string]string) *CountTokenRuleDecision {
			return &CountTokenRuleDecision{
				RuleID:         "ct-bad",
				RuleName:       "Failing Count Rule",
				TargetProvider: schemas.Anthropic,
				TargetModel:    "claude-sonnet-4-5",
			}
		})

		var countCalls atomic.Int32
		plugin.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, req *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			require.Equal(t, schemas.Anthropic, req.Provider)
			return nil, &schemas.BifrostError{Error: &schemas.ErrorField{Message: "upstream 503"}}
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer ctx.Cancel()
		ctx.SetValue(schemas.BifrostContextKeySessionID, "sess-fail")
		// Even though incoming model is gpt-4o (heuristic would resolve openai), matched rule failure MUST NOT fallback.
		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "gpt-4o",
				Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}}},
			},
		}

		require.NoError(t, plugin.PreRequestHook(ctx, req))
		require.Equal(t, int32(1), countCalls.Load(), "must not retry heuristic fallback after matched rule failure")
		// total_tokens is unknown -> even `total_tokens < 999999` must not match!
		require.Equal(t, schemas.ModelProvider(""), req.ChatRequest.Provider)
		require.Equal(t, "gpt-4o", req.ChatRequest.Model)

		// Nothing saved to sessionTokenStore.
		_, found, loadErr := plugin.tokenStore.load(sessionTokenKey(ctx))
		require.NoError(t, loadErr)
		require.False(t, found)

		var sawWarn bool
		for _, entry := range ctx.GetRoutingEngineLogs() {
			if entry.Level == schemas.LogLevelWarn && strings.Contains(entry.Message, "Failing Count Rule") {
				sawWarn = true
			}
		}
		require.True(t, sawWarn)
	})

	t.Run("heuristic fallback when no Count Token Rule matches", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv, &configstoreTables.TableRoutingRule{
			ID:            "route-fb",
			Name:          "Route Fallback",
			Scope:         "global",
			Priority:      1,
			Enabled:       bifrost.Ptr(true),
			CelExpression: `total_tokens > 100`,
			Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("anthropic"), Model: bifrost.Ptr("claude-opus-4-5"), Weight: 1.0}},
		})
		plugin.SetCountTokenRuleResolver(func(_ *schemas.BifrostContext, _ schemas.ModelProvider, _ string, _ map[string]string) *CountTokenRuleDecision {
			return nil
		})

		var seenProv schemas.ModelProvider
		var ctMatched bool
		plugin.SetCountTokensRequestExecutor(func(cCtx *schemas.BifrostContext, req *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			seenProv = req.Provider
			ctMatched, _ = cCtx.Value(schemas.BifrostContextKeyCountTokenRuleMatched).(bool)
			return &schemas.BifrostCountTokensResponse{InputTokens: 200}, nil
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer ctx.Cancel()
		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "gemini-2.5-flash",
				Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}}},
			},
		}

		require.NoError(t, plugin.PreRequestHook(ctx, req))
		require.Equal(t, schemas.Gemini, seenProv)
		require.False(t, ctMatched)
		require.Equal(t, schemas.Anthropic, req.ChatRequest.Provider)
		require.Equal(t, "claude-opus-4-5", req.ChatRequest.Model)
	})

	t.Run("stateless request without sessionID performs no KV read or write", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv, &configstoreTables.TableRoutingRule{
			ID:            "route-stateless",
			Name:          "Stateless",
			Scope:         "global",
			Priority:      1,
			Enabled:       bifrost.Ptr(true),
			CelExpression: `total_tokens > 10`,
			Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("gpt-4o"), Weight: 1.0}},
		})
		plugin.SetCountTokenRuleResolver(func(_ *schemas.BifrostContext, _ schemas.ModelProvider, _ string, _ map[string]string) *CountTokenRuleDecision {
			return &CountTokenRuleDecision{
				RuleID:         "ct-stateless",
				RuleName:       "Stateless CT",
				TargetProvider: schemas.Gemini,
				TargetModel:    "gemini-2.5-flash",
			}
		})

		var countCalls atomic.Int32
		plugin.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			return &schemas.BifrostCountTokensResponse{InputTokens: 50}, nil
		})

		for i := 0; i < 2; i++ {
			ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
			req := &schemas.BifrostRequest{
				RequestType: schemas.ChatCompletionRequest,
				ChatRequest: &schemas.BifrostChatRequest{
					Model: "bifrost-test",
					Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}}},
				},
			}
			require.NoError(t, plugin.PreRequestHook(ctx, req))
			_, found, loadErr := plugin.tokenStore.load(sessionTokenKey(ctx))
			require.NoError(t, loadErr)
			require.False(t, found)
			ctx.Cancel()
		}
		require.Equal(t, int32(2), countCalls.Load(), "stateless requests must evaluate Turn 1 each time without KV persistence")
	})

	t.Run("internal CountTokensRequest with SkipPluginPipeline and CountTokenRuleMatched skips routing", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv, &configstoreTables.TableRoutingRule{
			ID:            "route-loop",
			Name:          "Would Recurse",
			Scope:         "global",
			Priority:      1,
			Enabled:       bifrost.Ptr(true),
			CelExpression: `total_tokens > 0`,
			Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("gpt-4o"), Weight: 1.0}},
		})
		var recursiveCalls atomic.Int32
		plugin.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			recursiveCalls.Add(1)
			return &schemas.BifrostCountTokensResponse{InputTokens: 10}, nil
		})

		internalCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer internalCtx.Cancel()
		bifrost.PrepareContextForInternalRequest(internalCtx)
		internalCtx.SetValue(schemas.BifrostContextKeyCountTokenRuleMatched, true)

		internalReq := &schemas.BifrostRequest{
			RequestType: schemas.CountTokensRequest,
			CountTokensRequest: &schemas.BifrostResponsesRequest{
				Provider: schemas.Gemini,
				Model:    "gemini-2.5-flash",
			},
		}
		require.NoError(t, plugin.PreRequestHook(internalCtx, internalReq))
		require.Equal(t, int32(0), recursiveCalls.Load())
		require.Equal(t, schemas.Gemini, internalReq.CountTokensRequest.Provider)
	})
}

func TestRoutingTotalTokens_LazySkipAndOncePerPass(t *testing.T) {
	t.Run("higher priority rule without total_tokens skips counting and KV writes", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv,
			&configstoreTables.TableRoutingRule{
				ID:            "rule-fast",
				Name:          "Fast Alias",
				Scope:         "global",
				Priority:      1,
				Enabled:       bifrost.Ptr(true),
				CelExpression: `model == "fast-alias"`,
				Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("gpt-4o-mini"), Weight: 1.0}},
			},
			&configstoreTables.TableRoutingRule{
				ID:            "rule-tokens",
				Name:          "Token Rule",
				Scope:         "global",
				Priority:      2,
				Enabled:       bifrost.Ptr(true),
				CelExpression: `total_tokens > 0`,
				Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("anthropic"), Model: bifrost.Ptr("claude-sonnet-4-5"), Weight: 1.0}},
			},
		)

		var countCalls atomic.Int32
		plugin.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			return &schemas.BifrostCountTokensResponse{InputTokens: 100}, nil
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer ctx.Cancel()
		ctx.SetValue(schemas.BifrostContextKeySessionID, "sess-lazy-1")
		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "fast-alias",
				Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}}},
			},
		}

		require.NoError(t, plugin.PreRequestHook(ctx, req))
		require.Equal(t, int32(0), countCalls.Load())
		require.Equal(t, schemas.OpenAI, req.ChatRequest.Provider)
		_, found, loadErr := plugin.tokenStore.load(sessionTokenKey(ctx))
		require.NoError(t, loadErr)
		require.False(t, found)
	})

	t.Run("short-circuited model && total_tokens rule executes zero count calls", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv, &configstoreTables.TableRoutingRule{
			ID:            "rule-sc",
			Name:          "Short Circuit",
			Scope:         "global",
			Priority:      1,
			Enabled:       bifrost.Ptr(true),
			CelExpression: `model == "bifrost-test" && total_tokens > 0`,
			Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("anthropic"), Model: bifrost.Ptr("claude-sonnet-4-5"), Weight: 1.0}},
		})

		var countCalls atomic.Int32
		plugin.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			return &schemas.BifrostCountTokensResponse{InputTokens: 100}, nil
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer ctx.Cancel()
		ctx.SetValue(schemas.BifrostContextKeySessionID, "sess-lazy-sc")
		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "other-model",
				Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}}},
			},
		}

		require.NoError(t, plugin.PreRequestHook(ctx, req))
		require.Equal(t, int32(0), countCalls.Load())
		_, found, loadErr := plugin.tokenStore.load(sessionTokenKey(ctx))
		require.NoError(t, loadErr)
		require.False(t, found)
	})

	t.Run("multiple and chained total_tokens rules compute at most once per pass", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv,
			&configstoreTables.TableRoutingRule{
				ID:            "rule-chain-1",
				Name:          "Chain Step 1",
				Scope:         "global",
				Priority:      1,
				Enabled:       bifrost.Ptr(true),
				ChainRule:     true,
				CelExpression: `total_tokens > 100`,
				Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("gpt-4o-mini"), Weight: 1.0}},
			},
			&configstoreTables.TableRoutingRule{
				ID:            "rule-chain-2",
				Name:          "Chain Step 2",
				Scope:         "global",
				Priority:      2,
				Enabled:       bifrost.Ptr(true),
				CelExpression: `total_tokens <= 500`,
				Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("anthropic"), Model: bifrost.Ptr("claude-haiku-4-5"), Weight: 1.0}},
			},
		)
		plugin.SetCountTokenRuleResolver(func(_ *schemas.BifrostContext, _ schemas.ModelProvider, _ string, _ map[string]string) *CountTokenRuleDecision {
			return &CountTokenRuleDecision{
				RuleID:         "ct-multi",
				RuleName:       "CT Multi",
				TargetProvider: schemas.Gemini,
				TargetModel:    "gemini-2.5-flash",
			}
		})

		var countCalls atomic.Int32
		plugin.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			return &schemas.BifrostCountTokensResponse{InputTokens: 300}, nil
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer ctx.Cancel()
		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "bifrost-test",
				Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}}},
			},
		}

		require.NoError(t, plugin.PreRequestHook(ctx, req))
		require.Equal(t, int32(1), countCalls.Load())
		require.Equal(t, schemas.Anthropic, req.ChatRequest.Provider)
		require.Equal(t, "claude-haiku-4-5", req.ChatRequest.Model)
	})

	t.Run("Turn-1 failure leaves total_tokens unavailable across chained rules without re-calling executor", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv,
			&configstoreTables.TableRoutingRule{
				ID:            "rule-chain-init",
				Name:          "Chain Init",
				Scope:         "global",
				Priority:      1,
				Enabled:       bifrost.Ptr(true),
				ChainRule:     true,
				CelExpression: `model == "bifrost-test" || total_tokens > 0`,
				Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("step-1"), Weight: 1.0}},
			},
			&configstoreTables.TableRoutingRule{
				ID:            "rule-chain-fail-1",
				Name:          "Check 1",
				Scope:         "global",
				Priority:      2,
				Enabled:       bifrost.Ptr(true),
				CelExpression: `total_tokens > 100`,
				Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("anthropic"), Model: bifrost.Ptr("wrong-1"), Weight: 1.0}},
			},
			&configstoreTables.TableRoutingRule{
				ID:            "rule-chain-fail-2",
				Name:          "Check 2",
				Scope:         "global",
				Priority:      3,
				Enabled:       bifrost.Ptr(true),
				CelExpression: `total_tokens < 100`,
				Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("anthropic"), Model: bifrost.Ptr("wrong-2"), Weight: 1.0}},
			},
		)
		plugin.SetCountTokenRuleResolver(func(_ *schemas.BifrostContext, _ schemas.ModelProvider, _ string, _ map[string]string) *CountTokenRuleDecision {
			return &CountTokenRuleDecision{
				RuleID:         "ct-err",
				RuleName:       "CT Err",
				TargetProvider: schemas.Gemini,
				TargetModel:    "gemini-2.5-flash",
			}
		})

		var countCalls atomic.Int32
		plugin.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			return nil, &schemas.BifrostError{Error: &schemas.ErrorField{Message: "boom"}}
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer ctx.Cancel()
		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "bifrost-test",
				Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}}},
			},
		}

		require.NoError(t, plugin.PreRequestHook(ctx, req))
		require.Equal(t, int32(1), countCalls.Load())
		// Only Chain Init matched; Check 1 and Check 2 both see total_tokens as unknown and do not match.
		require.Equal(t, schemas.OpenAI, req.ChatRequest.Provider)
		require.Equal(t, "step-1", req.ChatRequest.Model)
	})
}

func TestRoutingTotalTokens_Turn2PlusIncrementalEstimation(t *testing.T) {
	t.Run("trailing user (+10% truncation), tool/function_call_output (+chars/4), function_call/assistant (+chars/4), consecutive accumulation, and PostLLMHook refresh", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv,
			&configstoreTables.TableRoutingRule{
				ID:            "rule-high",
				Name:          "High Tokens",
				Scope:         "global",
				Priority:      1,
				Enabled:       bifrost.Ptr(true),
				CelExpression: `total_tokens >= 1250`,
				Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("anthropic"), Model: bifrost.Ptr("claude-opus-4-5"), Weight: 1.0}},
			},
			&configstoreTables.TableRoutingRule{
				ID:            "rule-mid",
				Name:          "Mid Tokens",
				Scope:         "global",
				Priority:      2,
				Enabled:       bifrost.Ptr(true),
				CelExpression: `total_tokens > 0`,
				Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("gpt-4o-mini"), Weight: 1.0}},
			},
		)

		var countCalls atomic.Int32
		plugin.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			return &schemas.BifrostCountTokensResponse{InputTokens: 1000}, nil
		})
		plugin.SetCountTokenRuleResolver(func(_ *schemas.BifrostContext, _ schemas.ModelProvider, _ string, _ map[string]string) *CountTokenRuleDecision {
			return &CountTokenRuleDecision{
				RuleID:         "ct-1",
				RuleName:       "CT Rule",
				TargetProvider: schemas.Gemini,
				TargetModel:    "gemini-2.5-flash",
			}
		})

		sessID := "sess-multi-turn"

		// Turn 1: establishes baseline = 1000 via CountTokensRequest.
		ctx1 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		ctx1.SetValue(schemas.BifrostContextKeySessionID, sessID)
		req1 := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "bifrost-test",
				Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("start")}}},
			},
		}
		require.NoError(t, plugin.PreRequestHook(ctx1, req1))
		ctx1.Cancel()
		require.Equal(t, int32(1), countCalls.Load())
		require.Equal(t, "gpt-4o-mini", req1.ChatRequest.Model)

		// Turn 2: trailing user message -> 1000 + 1000/10 = 1100 (0 external calls).
		ctx2 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		ctx2.SetValue(schemas.BifrostContextKeySessionID, sessID)
		req2 := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "bifrost-test",
				Input: []schemas.ChatMessage{
					{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("start")}},
					{Role: schemas.ChatMessageRoleAssistant, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("ok")}},
					{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("next question")}},
				},
			},
		}
		require.NoError(t, plugin.PreRequestHook(ctx2, req2))
		require.Equal(t, int32(1), countCalls.Load())
		stored2, found2, err := plugin.tokenStore.load(sessionTokenKey(ctx2))
		require.NoError(t, err)
		require.True(t, found2)
		require.Equal(t, 1100, stored2)
		assert.Contains(t, logsSummary(ctx2.GetRoutingEngineLogs()), "user_plus_10pct")
		ctx2.Cancel()

		// Turn 3: trailing tool result with 400 chars -> 1100 + 400/4 = 1200 (0 external calls).
		ctx3 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		ctx3.SetValue(schemas.BifrostContextKeySessionID, sessID)
		req3 := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "bifrost-test",
				Input: []schemas.ChatMessage{
					{Role: schemas.ChatMessageRoleTool, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr(strings.Repeat("x", 400))}},
				},
			},
		}
		require.NoError(t, plugin.PreRequestHook(ctx3, req3))
		require.Equal(t, int32(1), countCalls.Load())
		stored3, found3, err := plugin.tokenStore.load(sessionTokenKey(ctx3))
		require.NoError(t, err)
		require.True(t, found3)
		require.Equal(t, 1200, stored3)
		require.Equal(t, "gpt-4o-mini", req3.ChatRequest.Model)
		assert.Contains(t, logsSummary(ctx3.GetRoutingEngineLogs()), "non_user_chars_div_4")
		ctx3.Cancel()

		// Turn 4 (consecutive tool/assistant turn without PostLLMHook): trailing assistant message with 200 chars -> 1200 + 200/4 = 1250 -> matches rule-high!
		ctx4 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		ctx4.SetValue(schemas.BifrostContextKeySessionID, sessID)
		req4 := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "bifrost-test",
				Input: []schemas.ChatMessage{
					{Role: schemas.ChatMessageRoleAssistant, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr(strings.Repeat("y", 200))}},
				},
			},
		}
		require.NoError(t, plugin.PreRequestHook(ctx4, req4))
		require.Equal(t, int32(1), countCalls.Load())
		stored4, found4, err := plugin.tokenStore.load(sessionTokenKey(ctx4))
		require.NoError(t, err)
		require.True(t, found4)
		require.Equal(t, 1250, stored4)
		require.Equal(t, schemas.Anthropic, req4.ChatRequest.Provider)
		require.Equal(t, "claude-opus-4-5", req4.ChatRequest.Model)

		// PostLLMHook refreshes stored baseline with actual provider usage.total_tokens = 2000.
		_, _, postErr := plugin.PostLLMHook(ctx4, &schemas.BifrostResponse{
			ChatResponse: &schemas.BifrostChatResponse{
				Usage:       &schemas.BifrostLLMUsage{PromptTokens: 1800, CompletionTokens: 200, TotalTokens: 2000},
				ExtraFields: schemas.BifrostResponseExtraFields{RequestType: schemas.ChatCompletionRequest},
			},
		}, nil)
		require.NoError(t, postErr)
		storedPost, foundPost, err := plugin.tokenStore.load(sessionTokenKey(ctx4))
		require.NoError(t, err)
		require.True(t, foundPost)
		require.Equal(t, 2000, storedPost)
		ctx4.Cancel()
	})

	t.Run("integer truncation for user +10%, <4 chars, 0 chars, empty input, and normalized split tool outputs", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)
		plugin := newLazyTestPlugin(t, kv)

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer ctx.Cancel()
		ctx.SetValue(schemas.BifrostContextKeySessionID, "sess-edge")

		// Seed 105 -> trailing user -> 105 + 10 = 115
		require.NoError(t, plugin.tokenStore.save(sessionTokenKey(ctx), 105, time.Minute))
		v, ok := plugin.computeTotalTokens(ctx, &schemas.BifrostRequest{
			RequestType: schemas.ResponsesRequest,
			ResponsesRequest: &schemas.BifrostResponsesRequest{
				Input: []schemas.ResponsesMessage{{
					Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
					Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hi")},
				}},
			},
		}, "", "bifrost-test", schemas.RoutingEngineRoutingRule)
		require.True(t, ok)
		require.Equal(t, int64(115), v)

		// Normalized split Anthropic tool_result / Gemini functionResponse -> function_call_output with 3 chars -> +0 -> 115
		v, ok = plugin.computeTotalTokens(ctx, &schemas.BifrostRequest{
			RequestType: schemas.ResponsesRequest,
			ResponsesRequest: &schemas.BifrostResponsesRequest{
				Input: []schemas.ResponsesMessage{
					{
						Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
						Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("preceding user text")},
					},
					{
						Type: schemas.Ptr(schemas.ResponsesMessageTypeFunctionCallOutput),
						ResponsesToolMessage: &schemas.ResponsesToolMessage{
							CallID: schemas.Ptr("call_1"),
							Output: &schemas.ResponsesToolMessageOutputStruct{
								ResponsesToolCallOutputStr: schemas.Ptr("abc"), // 3 chars -> 3/4 = 0
							},
						},
					},
				},
			},
		}, "", "bifrost-test", schemas.RoutingEngineRoutingRule)
		require.True(t, ok)
		require.Equal(t, int64(115), v)

		// Normalized function_call item: Name (10) + Arguments (14) = 24 chars -> +6 -> 121
		v, ok = plugin.computeTotalTokens(ctx, &schemas.BifrostRequest{
			RequestType: schemas.ResponsesRequest,
			ResponsesRequest: &schemas.BifrostResponsesRequest{
				Input: []schemas.ResponsesMessage{{
					Type: schemas.Ptr(schemas.ResponsesMessageTypeFunctionCall),
					ResponsesToolMessage: &schemas.ResponsesToolMessage{
						Name:      schemas.Ptr("get_status"),     // 10
						Arguments: schemas.Ptr(`{"id":"12345"}`), // 14
					},
				}},
			},
		}, "", "bifrost-test", schemas.RoutingEngineRoutingRule)
		require.True(t, ok)
		require.Equal(t, int64(121), v)

		// 0-char tool output -> +0 -> 121
		v, ok = plugin.computeTotalTokens(ctx, &schemas.BifrostRequest{
			RequestType: schemas.ResponsesRequest,
			ResponsesRequest: &schemas.BifrostResponsesRequest{
				Input: []schemas.ResponsesMessage{{
					Type: schemas.Ptr(schemas.ResponsesMessageTypeFunctionCallOutput),
					ResponsesToolMessage: &schemas.ResponsesToolMessage{
						Output: &schemas.ResponsesToolMessageOutputStruct{
							ResponsesToolCallOutputStr: schemas.Ptr(""),
						},
					},
				}},
			},
		}, "", "bifrost-test", schemas.RoutingEngineRoutingRule)
		require.True(t, ok)
		require.Equal(t, int64(121), v)

		// Empty input -> preserves 121
		v, ok = plugin.computeTotalTokens(ctx, &schemas.BifrostRequest{
			RequestType:      schemas.ResponsesRequest,
			ResponsesRequest: &schemas.BifrostResponsesRequest{},
		}, "", "bifrost-test", schemas.RoutingEngineRoutingRule)
		require.True(t, ok)
		require.Equal(t, int64(121), v)
	})

	t.Run("expired or missing baseline falls back to Turn-1 CountTokensRequest", func(t *testing.T) {
		kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
		require.NoError(t, err)

		plugin := newLazyTestPlugin(t, kv, &configstoreTables.TableRoutingRule{
			ID:            "rule-exp",
			Name:          "Expired Check",
			Scope:         "global",
			Priority:      1,
			Enabled:       bifrost.Ptr(true),
			CelExpression: `total_tokens > 0`,
			Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("gpt-4o"), Weight: 1.0}},
		})
		plugin.SetCountTokenRuleResolver(func(_ *schemas.BifrostContext, _ schemas.ModelProvider, _ string, _ map[string]string) *CountTokenRuleDecision {
			return &CountTokenRuleDecision{
				RuleID:         "ct-exp",
				RuleName:       "CT Exp",
				TargetProvider: schemas.Gemini,
				TargetModel:    "gemini-2.5-flash",
			}
		})

		var countCalls atomic.Int32
		plugin.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			return &schemas.BifrostCountTokensResponse{InputTokens: 800}, nil
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer ctx.Cancel()
		ctx.SetValue(schemas.BifrostContextKeySessionID, "sess-expired")
		// Write expired baseline
		require.NoError(t, kv.SetWithTTL(sessionTokenKey(ctx), "500", time.Millisecond))
		time.Sleep(15 * time.Millisecond)

		req := &schemas.BifrostRequest{
			RequestType: schemas.ChatCompletionRequest,
			ChatRequest: &schemas.BifrostChatRequest{
				Model: "bifrost-test",
				Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("refresh")}}},
			},
		}
		require.NoError(t, plugin.PreRequestHook(ctx, req))
		require.Equal(t, int32(1), countCalls.Load())
		stored, found, loadErr := plugin.tokenStore.load(sessionTokenKey(ctx))
		require.NoError(t, loadErr)
		require.True(t, found)
		require.Equal(t, 800, stored)
	})
}

func logsSummary(entries []schemas.RoutingEngineLogEntry) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e.Engine)
		b.WriteString(":")
		b.WriteString(e.Message)
		b.WriteString("\n")
	}
	return b.String()
}

func BenchmarkComputeTotalTokens_LazySkip(b *testing.B) {
	logger := rules.NewMockLogger()
	ruleStore, err := rules.NewLocalStore(context.Background(), logger, nil)
	require.NoError(b, err)
	require.NoError(b, ruleStore.UpsertRule(context.Background(), &configstoreTables.TableRoutingRule{
		ID:            "bench-skip",
		Name:          "Bench Skip",
		Scope:         "global",
		Priority:      1,
		Enabled:       bifrost.Ptr(true),
		CelExpression: `model == "other" && total_tokens > 0`,
		Targets:       []configstoreTables.TableRoutingTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("gpt-4o"), Weight: 1.0}},
	}))
	kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
	require.NoError(b, err)
	plugin, err := InitFromStore(context.Background(), &Config{KVStore: kv}, logger, nil, ruleStore, NewMockGovernance())
	require.NoError(b, err)
	defer plugin.Cleanup()

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	defer ctx.Cancel()
	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "fast-model",
			Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}}},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := plugin.PreRequestHook(ctx, req); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkComputeTotalTokens_Turn2User(b *testing.B) {
	logger := rules.NewMockLogger()
	ruleStore, err := rules.NewLocalStore(context.Background(), logger, nil)
	require.NoError(b, err)
	kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
	require.NoError(b, err)
	plugin, err := InitFromStore(context.Background(), &Config{KVStore: kv}, logger, nil, ruleStore, NewMockGovernance())
	require.NoError(b, err)
	defer plugin.Cleanup()

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	defer ctx.Cancel()
	ctx.SetValue(schemas.BifrostContextKeySessionID, "bench-user-sess")
	require.NoError(b, plugin.tokenStore.save(sessionTokenKey(ctx), 1000, time.Hour))

	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "bifrost-test",
			Input: []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("next")}}},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, ok := plugin.computeTotalTokens(ctx, req, "", "bifrost-test", schemas.RoutingEngineRoutingRule); !ok {
			b.Fatal("expected ok")
		}
	}
}

func BenchmarkComputeTotalTokens_Turn2NonUser(b *testing.B) {
	logger := rules.NewMockLogger()
	ruleStore, err := rules.NewLocalStore(context.Background(), logger, nil)
	require.NoError(b, err)
	kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
	require.NoError(b, err)
	plugin, err := InitFromStore(context.Background(), &Config{KVStore: kv}, logger, nil, ruleStore, NewMockGovernance())
	require.NoError(b, err)
	defer plugin.Cleanup()

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	defer ctx.Cancel()
	ctx.SetValue(schemas.BifrostContextKeySessionID, "bench-tool-sess")
	require.NoError(b, plugin.tokenStore.save(sessionTokenKey(ctx), 1000, time.Hour))

	payload := strings.Repeat("a", 400)
	req := &schemas.BifrostRequest{
		RequestType: schemas.ResponsesRequest,
		ResponsesRequest: &schemas.BifrostResponsesRequest{
			Model: "bifrost-test",
			Input: []schemas.ResponsesMessage{{
				Type: schemas.Ptr(schemas.ResponsesMessageTypeFunctionCallOutput),
				ResponsesToolMessage: &schemas.ResponsesToolMessage{
					Output: &schemas.ResponsesToolMessageOutputStruct{
						ResponsesToolCallOutputStr: &payload,
					},
				},
			}},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, ok := plugin.computeTotalTokens(ctx, req, "", "bifrost-test", schemas.RoutingEngineRoutingRule); !ok {
			b.Fatal("expected ok")
		}
	}
}
