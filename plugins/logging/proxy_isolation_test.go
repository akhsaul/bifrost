package logging

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxyRequestIsolation_WritesProxyLogsOnly(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	plugin, err := Init(ctx, &Config{
		Writer: &logstore.WriterConfig{
			MaxBatchSize:       1,
			BatchInterval:      "10ms",
			WriteQueueCapacity: 64,
		},
	}, testLogger{}, store, nil, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = plugin.Cleanup() })

	var mu sync.Mutex
	var llmCallbacks []*logstore.Log
	var proxyCallbacks []*logstore.ProxyLog
	plugin.SetLogCallback(func(_ context.Context, entry *logstore.Log) {
		if entry != nil {
			mu.Lock()
			llmCallbacks = append(llmCallbacks, entry)
			mu.Unlock()
		}
	})
	plugin.SetProxyLogCallback(func(_ string, entry *logstore.ProxyLog) {
		if entry != nil {
			mu.Lock()
			proxyCallbacks = append(proxyCallbacks, entry)
			mu.Unlock()
		}
	})

	// 1. Proxy request (/antigravity) must go exclusively to proxy_logs + SetProxyLogCallback.
	proxyReqID := "ag-isolated-1"
	proxyCtx := schemas.NewBifrostContext(ctx, schemas.NoDeadline)
	proxyCtx.SetValue(schemas.BifrostContextKeyRequestID, proxyReqID)
	proxyCtx.SetValue(schemas.BifrostContextKeyIsProxyRequest, true)
	proxyCtx.SetValue(schemas.BifrostContextKeyProxyRuleMatched, true)
	proxyCtx.SetValue(schemas.BifrostContextKeySelectedKeyID, "key-ag-1")
	proxyCtx.SetValue(schemas.BifrostContextKeySelectedKeyName, "AG Key")
	proxyMeta := &schemas.ProxyLogMeta{
		ProxyScope:      "antigravity",
		EntryChannel:    "inference",
		HTTPMethod:      "POST",
		TargetDomain:    "daily-cloudcode-pa.googleapis.com",
		EndpointPath:    "/v1internal:generateContent",
		MatchedRuleID:   "rule-1",
		MatchedRuleName: "Antigravity Rule",
		Disposition:     "routed",
	}
	proxyCtx.SetValue(schemas.BifrostContextKeyProxyLogMeta, proxyMeta)

	proxyReq := &schemas.BifrostRequest{
		RequestType: schemas.ResponsesRequest,
		ResponsesRequest: &schemas.BifrostResponsesRequest{
			Provider: schemas.Antigravity,
			Model:    "gemini-2.5-flash",
			Params:   &schemas.ResponsesParameters{},
			Input: []schemas.ResponsesMessage{
				{
					Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
					Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hello from antigravity")},
				},
			},
		},
	}
	_, _, err = plugin.PreLLMHook(proxyCtx, proxyReq)
	require.NoError(t, err)
	assert.True(t, proxyMeta.IsHandled(), "LoggerPlugin must mark ProxyLogMeta handled")

	proxyResp := &schemas.BifrostResponse{
		ResponsesResponse: &schemas.BifrostResponsesResponse{
			Model: "gemini-2.5-flash",
			Output: []schemas.ResponsesMessage{
				{
					Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleAssistant),
					Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("isolated response")},
				},
			},
			Usage: &schemas.ResponsesResponseUsage{
				InputTokens:  11,
				OutputTokens: 7,
				TotalTokens:  18,
			},
			ExtraFields: schemas.BifrostResponseExtraFields{
				RequestType:            schemas.ResponsesRequest,
				Provider:               schemas.Antigravity,
				OriginalModelRequested: "gemini-2.5-flash",
			},
		},
	}
	_, _, err = plugin.PostLLMHook(proxyCtx, proxyResp, nil)
	require.NoError(t, err)

	// 2. Standard non-proxy LLM request must go exclusively to logs + SetLogCallback.
	stdReqID := "std-llm-1"
	stdCtx := schemas.NewBifrostContext(ctx, schemas.NoDeadline)
	stdCtx.SetValue(schemas.BifrostContextKeyRequestID, stdReqID)
	stdReq := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Provider: schemas.OpenAI,
			Model:    "gpt-4o",
			Params:   &schemas.ChatParameters{},
			Input: []schemas.ChatMessage{
				{
					Role:    schemas.ChatMessageRoleUser,
					Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hello standard llm")},
				},
			},
		},
	}
	_, _, err = plugin.PreLLMHook(stdCtx, stdReq)
	require.NoError(t, err)

	stdResp := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			Model: "gpt-4o",
			Choices: []schemas.BifrostResponseChoice{
				{
					Index: 0,
					ChatNonStreamResponseChoice: &schemas.ChatNonStreamResponseChoice{
						Message: &schemas.ChatMessage{
							Role:    schemas.ChatMessageRoleAssistant,
							Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("standard reply")},
						},
					},
				},
			},
			Usage: &schemas.BifrostLLMUsage{
				PromptTokens:     5,
				CompletionTokens: 4,
				TotalTokens:      9,
			},
			ExtraFields: schemas.BifrostResponseExtraFields{
				RequestType:            schemas.ChatCompletionRequest,
				Provider:               schemas.OpenAI,
				OriginalModelRequested: "gpt-4o",
			},
		},
	}
	_, _, err = plugin.PostLLMHook(stdCtx, stdResp, nil)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		if _, err := store.FindProxyLog(ctx, proxyReqID); err != nil {
			return false
		}
		if _, err := store.FindByID(ctx, stdReqID); err != nil {
			return false
		}
		return true
	}, 5*time.Second, 20*time.Millisecond)

	// Verify strict table isolation.
	_, err = store.FindByID(ctx, proxyReqID)
	assert.ErrorIs(t, err, logstore.ErrNotFound, "proxy request must NEVER be written to logs")

	_, err = store.FindProxyLog(ctx, stdReqID)
	assert.ErrorIs(t, err, logstore.ErrNotFound, "standard LLM request must NEVER be written to proxy_logs")

	// Verify proxy_logs row carries full LLM observability + proxy metadata.
	pEntry, err := store.FindProxyLog(ctx, proxyReqID)
	require.NoError(t, err)
	assert.Equal(t, "antigravity", pEntry.ProxyScope)
	assert.Equal(t, "inference", pEntry.EntryChannel)
	assert.Equal(t, "/v1internal:generateContent", pEntry.EndpointPath)
	assert.Equal(t, "daily-cloudcode-pa.googleapis.com", pEntry.TargetDomain)
	assert.Equal(t, "rule-1", *pEntry.MatchedRuleID)
	assert.Equal(t, string(schemas.Antigravity), pEntry.Provider)
	assert.Equal(t, "gemini-2.5-flash", pEntry.Model)
	assert.Equal(t, 18, pEntry.TotalTokens)
	assert.Equal(t, "success", pEntry.Status)

	// Verify callbacks are strictly partitioned.
	mu.Lock()
	defer mu.Unlock()
	for _, l := range llmCallbacks {
		assert.NotEqual(t, proxyReqID, l.ID, "SetLogCallback must not fire for proxy request")
	}
	for _, p := range proxyCallbacks {
		assert.NotEqual(t, stdReqID, p.ID, "SetProxyLogCallback must not fire for standard LLM request")
	}
}

func BenchmarkPrePostLLMHook_StandardNonProxy(b *testing.B) {
	ctx := context.Background()
	store := newTestStore(b)
	plugin, err := Init(ctx, &Config{
		DisableContentLogging: schemas.Ptr(true),
		Writer: &logstore.WriterConfig{
			MaxBatchSize:       64,
			BatchInterval:      "100ms",
			WriteQueueCapacity: 4096,
		},
	}, testLogger{}, store, nil, nil, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = plugin.Cleanup() }()

	req := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Provider: schemas.OpenAI,
			Model:    "gpt-4o",
			Params:   &schemas.ChatParameters{},
			Input: []schemas.ChatMessage{
				{
					Role:    schemas.ChatMessageRoleUser,
					Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("benchmark prompt")},
				},
			},
		},
	}
	resp := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			Model: "gpt-4o",
			Choices: []schemas.BifrostResponseChoice{
				{
					Index: 0,
					ChatNonStreamResponseChoice: &schemas.ChatNonStreamResponseChoice{
						Message: &schemas.ChatMessage{
							Role:    schemas.ChatMessageRoleAssistant,
							Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("benchmark response")},
						},
					},
				},
			},
			Usage: &schemas.BifrostLLMUsage{PromptTokens: 5, CompletionTokens: 3, TotalTokens: 8},
			ExtraFields: schemas.BifrostResponseExtraFields{
				RequestType:            schemas.ChatCompletionRequest,
				Provider:               schemas.OpenAI,
				OriginalModelRequested: "gpt-4o",
			},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reqCtx := schemas.NewBifrostContext(ctx, schemas.NoDeadline)
		reqCtx.SetValue(schemas.BifrostContextKeyRequestID, fmt.Sprintf("bench-std-%d", i))
		_, _, _ = plugin.PreLLMHook(reqCtx, req)
		_, _, _ = plugin.PostLLMHook(reqCtx, resp, nil)
	}
}
