package guardrails

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func proxyCtx() *schemas.BifrostContext {
	ctx := schemas.NewBifrostContext(context.Background(), time.Now().Add(time.Minute))
	ctx.SetValue(schemas.BifrostContextKeyIsProxyRequest, true)
	return ctx
}

func makeProxyRulePlugin(t *testing.T, applyTo string, patterns []Pattern) *Plugin {
	t.Helper()
	cfg := &Config{
		GuardrailProviders: []RegexProviderConfig{{
			ID:           1,
			ProviderName: ProviderTypeRegex,
			PolicyName:   "proxy-policy",
			Enabled:      true,
			Config:       ProviderConfigItem{Patterns: patterns},
		}},
		GuardrailRules: []Rule{{
			ID:                10,
			Name:              "proxy-rule",
			Enabled:           true,
			Target:            TargetProxy,
			CELExpression:     "true",
			ApplyTo:           applyTo,
			SamplingRate:      100,
			ProviderConfigIDs: []int{1},
		}},
	}
	p, err := Init(cfg, nil)
	require.NoError(t, err)
	return p
}

func TestConfig_ProxyTargetValidation(t *testing.T) {
	p := makeProxyRulePlugin(t, ApplyToBoth, []Pattern{{Pattern: "secret", Action: PatternActionBlock}})
	require.NotNil(t, p)

	badCfg := &Config{
		GuardrailProviders: []RegexProviderConfig{{
			ID: 1, ProviderName: ProviderTypeRegex, PolicyName: "p", Enabled: true,
		}},
		GuardrailRules: []Rule{{
			ID: 1, Name: "bad", Enabled: true, Target: "unknown", ApplyTo: ApplyToInput, ProviderConfigIDs: []int{1},
		}},
	}
	_, err := Init(badCfg, nil)
	require.Error(t, err)
}

func TestProxyTargetIsolation(t *testing.T) {
	// 1. A target="proxy" rule must NOT fire on normal ChatRequest/ChatResponse.
	proxyPlugin := makeProxyRulePlugin(t, ApplyToBoth, []Pattern{{Pattern: "FORBIDDEN", Action: PatternActionBlock}})
	chatReq := &schemas.BifrostRequest{
		RequestType: schemas.ChatCompletionRequest,
		ChatRequest: &schemas.BifrostChatRequest{
			Model: "gpt-4o",
			Input: []schemas.ChatMessage{{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: ptr("FORBIDDEN")},
			}},
		},
	}
	_, sc, err := proxyPlugin.PreLLMHook(celCtx(nil), chatReq)
	require.NoError(t, err)
	assert.Nil(t, sc, "target=proxy rule must not block regular chat requests")

	// 2. A target="llm" rule must NOT fire on proxy/passthrough requests.
	llmCfg := &Config{
		GuardrailProviders: []RegexProviderConfig{{
			ID: 1, ProviderName: ProviderTypeRegex, PolicyName: "llm-only", Enabled: true,
			Config: ProviderConfigItem{Patterns: []Pattern{{Pattern: "FORBIDDEN", Action: PatternActionBlock}}},
		}},
		GuardrailRules: []Rule{{
			ID: 1, Name: "llm-rule", Enabled: true, Target: TargetLLM, ApplyTo: ApplyToBoth, ProviderConfigIDs: []int{1},
		}},
	}
	llmPlugin, err := Init(llmCfg, nil)
	require.NoError(t, err)

	ptReq := &schemas.BifrostRequest{
		RequestType: schemas.PassthroughRequest,
		PassthroughRequest: &schemas.BifrostPassthroughRequest{
			Provider: schemas.Antigravity,
			Body:     []byte(`{"request":{"contents":[{"role":"user","parts":[{"text":"FORBIDDEN"}]}]}}`),
		},
	}
	_, sc, err = llmPlugin.PreLLMHook(proxyCtx(), ptReq)
	require.NoError(t, err)
	assert.Nil(t, sc, "target=llm rule must not block proxy requests")
}

func TestProxyPassthrough_InputOutputBoth(t *testing.T) {
	t.Run("apply_to input blocks and redacts Antigravity parts", func(t *testing.T) {
		p := makeProxyRulePlugin(t, ApplyToInput, []Pattern{
			{Pattern: "BLOCK_ME", Action: PatternActionBlock},
			{Pattern: `sk-[a-zA-Z0-9]{10,}`, EntityType: "API_KEY", Action: PatternActionRedact},
		})

		// Block on text
		blockReq := &schemas.BifrostRequest{
			RequestType: schemas.PassthroughStreamRequest,
			PassthroughRequest: &schemas.BifrostPassthroughRequest{
				Provider: schemas.Antigravity,
				Model:    "gemini-2.5-pro",
				Body:     []byte(`{"model":"gemini-2.5-pro","request":{"contents":[{"role":"user","parts":[{"text":"please BLOCK_ME now"}]}]}}`),
			},
		}
		_, sc, err := p.PreLLMHook(proxyCtx(), blockReq)
		require.NoError(t, err)
		require.NotNil(t, sc)
		require.NotNil(t, sc.Error)
		assert.Contains(t, sc.Error.Error.Message, "proxy-rule")

		// Redact on text, functionCall.args, and functionResponse.response
		redactReq := &schemas.BifrostRequest{
			RequestType: schemas.PassthroughStreamRequest,
			PassthroughRequest: &schemas.BifrostPassthroughRequest{
				Provider: schemas.Antigravity,
				Model:    "gemini-2.5-pro",
				Body: []byte(`{
					"model":"gemini-2.5-pro",
					"request":{
						"contents":[
							{"role":"user","parts":[{"text":"use key sk-1234567890abcdef"}]},
							{"role":"model","parts":[{"functionCall":{"name":"run","args":{"token":"sk-abcdef1234567890"}},"thoughtSignature":"sig123"}]},
							{"role":"user","parts":[{"functionResponse":{"name":"run","response":{"output":"leaked sk-zzzzzzzzzz1234"}}}]}
						]
					}
				}`),
			},
		}
		gotReq, sc, err := p.PreLLMHook(proxyCtx(), redactReq)
		require.NoError(t, err)
		assert.Nil(t, sc)
		bodyStr := string(gotReq.PassthroughRequest.Body)
		assert.NotContains(t, bodyStr, "sk-1234567890abcdef")
		assert.NotContains(t, bodyStr, "sk-abcdef1234567890")
		assert.NotContains(t, bodyStr, "sk-zzzzzzzzzz1234")
		assert.Equal(t, "sig123", gjson.GetBytes(gotReq.PassthroughRequest.Body, "request.contents.1.parts.0.thoughtSignature").String())
	})

	t.Run("apply_to output blocks and redacts SSE and unary Antigravity responses", func(t *testing.T) {
		p := makeProxyRulePlugin(t, ApplyToOutput, []Pattern{
			{Pattern: "BAD_OUTPUT", Action: PatternActionBlock},
			{Pattern: `secret-[0-9]{4}`, EntityType: "SECRET", Action: PatternActionRedact},
		})

		// SSE block
		sseBlockResp := &schemas.BifrostResponse{
			PassthroughResponse: &schemas.BifrostPassthroughResponse{
				StatusCode: 200,
				Body:       []byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"here is BAD_OUTPUT\"}]}}]}}\n\n"),
			},
		}
		_, bErr, err := p.PostLLMHook(proxyCtx(), sseBlockResp, nil)
		require.NoError(t, err)
		require.NotNil(t, bErr)
		assert.Contains(t, bErr.Error.Message, "proxy-rule")

		// SSE redact
		sseRedactResp := &schemas.BifrostResponse{
			PassthroughResponse: &schemas.BifrostPassthroughResponse{
				StatusCode: 200,
				Body:       []byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"code is secret-1234\"}]}}]}}\n\n"),
			},
		}
		gotResp, bErr, err := p.PostLLMHook(proxyCtx(), sseRedactResp, nil)
		require.NoError(t, err)
		assert.Nil(t, bErr)
		assert.True(t, strings.HasPrefix(string(gotResp.PassthroughResponse.Body), "data: "))
		assert.True(t, strings.HasSuffix(string(gotResp.PassthroughResponse.Body), "\n\n"))
		assert.NotContains(t, string(gotResp.PassthroughResponse.Body), "secret-1234")
		assert.Contains(t, string(gotResp.PassthroughResponse.Body), "secr***1234")
	})

	t.Run("apply_to both with reversible redaction masks text and restores tool args across split SSE", func(t *testing.T) {
		p := makeProxyRulePlugin(t, ApplyToBoth, []Pattern{
			{
				Pattern:           `ghp_[a-zA-Z0-9]{12,}`,
				EntityType:        "GH_TOKEN",
				Action:            PatternActionRedact,
				RedactionStrategy: RedactionReplace,
				RedactionMode:     RedactionModeRuntimeReversible,
			},
		})

		ctx := proxyCtx()
		secret := "ghp_1234567890abcdef"
		req := &schemas.BifrostRequest{
			RequestType: schemas.PassthroughStreamRequest,
			PassthroughRequest: &schemas.BifrostPassthroughRequest{
				Provider: schemas.Antigravity,
				Body:     []byte(`{"request":{"contents":[{"role":"user","parts":[{"text":"my token is ` + secret + `"}]}]}}`),
			},
		}
		gotReq, sc, err := p.PreLLMHook(ctx, req)
		require.NoError(t, err)
		assert.Nil(t, sc)
		assert.Contains(t, string(gotReq.PassthroughRequest.Body), "[GH_TOKEN-1]")
		assert.NotContains(t, string(gotReq.PassthroughRequest.Body), secret)

		// Chunk 1: placeholder split right in the middle: "[GH_TO"
		chunk1 := &schemas.BifrostResponse{
			PassthroughResponse: &schemas.BifrostPassthroughResponse{
				StatusCode: 200,
				Body:       []byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Using [GH_TO\"}]}}]}}\n\n"),
			},
		}
		out1, bErr, err := p.PostLLMHook(ctx, chunk1, nil)
		require.NoError(t, err)
		require.Nil(t, bErr)
		assert.Equal(t, "Using ", gjson.GetBytes(out1.PassthroughResponse.Body[6:], "response.candidates.0.content.parts.0.text").String())

		// Chunk 2: remainder "KEN-1] and tool call" + finishReason
		chunk2 := &schemas.BifrostResponse{
			PassthroughResponse: &schemas.BifrostPassthroughResponse{
				StatusCode: 200,
				Body:       []byte("data: {\"response\":{\"candidates\":[{\"finishReason\":\"STOP\",\"content\":{\"parts\":[{\"text\":\"KEN-1] done\"},{\"functionCall\":{\"name\":\"curl\",\"args\":{\"auth\":\"[GH_TOKEN-1]\"}}}]}}]}}\n\n"),
			},
		}
		out2, bErr, err := p.PostLLMHook(ctx, chunk2, nil)
		require.NoError(t, err)
		require.Nil(t, bErr)
		payload2 := out2.PassthroughResponse.Body[len("data: ") : len(out2.PassthroughResponse.Body)-2]
		text2 := gjson.GetBytes(payload2, "response.candidates.0.content.parts.0.text").String()
		arg2 := gjson.GetBytes(payload2, "response.candidates.0.content.parts.1.functionCall.args.auth").String()
		assert.Equal(t, "ghp_***cdef done", text2)
		assert.Equal(t, secret, arg2, "tool call args must receive original unmasked secret")
	})
}

func TestProxyRedirect_ResponsesInputOutputBoth(t *testing.T) {
	p := makeProxyRulePlugin(t, ApplyToBoth, []Pattern{
		{Pattern: "BLOCK_PROXY", Action: PatternActionBlock},
		{
			Pattern:           `sk-[a-zA-Z0-9]{10,}`,
			EntityType:        "API_KEY",
			Action:            PatternActionRedact,
			RedactionStrategy: RedactionReplace,
			RedactionMode:     RedactionModeRuntimeReversible,
		},
	})

	ctx := proxyCtx()
	secret := "sk-1234567890abcdef"
	req := &schemas.BifrostRequest{
		RequestType: schemas.ResponsesStreamRequest,
		ResponsesRequest: &schemas.BifrostResponsesRequest{
			Provider: schemas.OpenAI,
			Model:    "gpt-4o",
			Input: []schemas.ResponsesMessage{{
				Content: &schemas.ResponsesMessageContent{
					ContentStr: ptr("hello " + secret),
				},
			}},
		},
	}

	gotReq, sc, err := p.PreLLMHook(ctx, req)
	require.NoError(t, err)
	assert.Nil(t, sc)
	assert.Equal(t, "hello [API_KEY-1]", *gotReq.ResponsesRequest.Input[0].Content.ContentStr)

	// Output stream block
	blockStreamResp := &schemas.BifrostResponse{
		ResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:  schemas.ResponsesStreamResponseTypeOutputTextDelta,
			Delta: ptr("here is BLOCK_PROXY"),
		},
	}
	_, bErr, err := p.PostLLMHook(ctx, blockStreamResp, nil)
	require.NoError(t, err)
	require.NotNil(t, bErr)

	// Output stream reversible restoration
	deltaResp := &schemas.BifrostResponse{
		ResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:  schemas.ResponsesStreamResponseTypeOutputTextDelta,
			Delta: ptr("token is [API_KEY-1]"),
		},
	}
	ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
	gotResp, bErr, err := p.PostLLMHook(ctx, deltaResp, nil)
	require.NoError(t, err)
	assert.Nil(t, bErr)
	assert.Equal(t, "token is sk-1***cdef", *gotResp.ResponsesStreamResponse.Delta)
}

func BenchmarkPreLLMHook_ProxyPassthrough(b *testing.B) {
	cfg := &Config{
		GuardrailProviders: []RegexProviderConfig{{
			ID: 1, ProviderName: ProviderTypeRegex, PolicyName: "p", Enabled: true,
			Config: ProviderConfigItem{Patterns: []Pattern{{Pattern: `sk-[a-zA-Z0-9]{20,}`, Action: PatternActionBlock}}},
		}},
		GuardrailRules: []Rule{{
			ID: 1, Name: "proxy", Enabled: true, Target: TargetProxy, ApplyTo: ApplyToBoth, ProviderConfigIDs: []int{1},
		}},
	}
	p, err := Init(cfg, nil)
	if err != nil {
		b.Fatal(err)
	}
	ctx := schemas.NewBifrostContext(context.Background(), time.Now().Add(time.Minute))
	ctx.SetValue(schemas.BifrostContextKeyIsProxyRequest, true)
	req := &schemas.BifrostRequest{
		RequestType: schemas.PassthroughStreamRequest,
		PassthroughRequest: &schemas.BifrostPassthroughRequest{
			Provider: schemas.Antigravity,
			Model:    "gemini-2.5-pro",
			Body:     []byte(`{"model":"gemini-2.5-pro","request":{"contents":[{"role":"user","parts":[{"text":"hello world, write a go function"}]}]}}`),
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, _, _ = p.PreLLMHook(ctx, req)
	}
}

func BenchmarkPostLLMHook_ProxyPassthroughSSE(b *testing.B) {
	cfg := &Config{
		GuardrailProviders: []RegexProviderConfig{{
			ID: 1, ProviderName: ProviderTypeRegex, PolicyName: "p", Enabled: true,
			Config: ProviderConfigItem{Patterns: []Pattern{{Pattern: `sk-[a-zA-Z0-9]{20,}`, Action: PatternActionBlock}}},
		}},
		GuardrailRules: []Rule{{
			ID: 1, Name: "proxy", Enabled: true, Target: TargetProxy, ApplyTo: ApplyToBoth, ProviderConfigIDs: []int{1},
		}},
	}
	p, err := Init(cfg, nil)
	if err != nil {
		b.Fatal(err)
	}
	ctx := schemas.NewBifrostContext(context.Background(), time.Now().Add(time.Minute))
	ctx.SetValue(schemas.BifrostContextKeyIsProxyRequest, true)
	resp := &schemas.BifrostResponse{
		PassthroughResponse: &schemas.BifrostPassthroughResponse{
			StatusCode: 200,
			Body:       []byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"func hello() {}\"}]}}]}}\n\n"),
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, _, _ = p.PostLLMHook(ctx, resp, nil)
	}
}
