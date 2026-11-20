package routing

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/kvstore"
	"github.com/maximhq/bifrost/plugins/routing/rules"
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
