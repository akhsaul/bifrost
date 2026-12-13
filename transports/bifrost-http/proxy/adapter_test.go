package proxy

import (
	"bufio"
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToBifrostResponsesRequest_ShortPrompt(t *testing.T) {
	// Antigravity request payload with short prompt "hi"
	rawPayload := []byte(`{
		"project": "aicode-consumers",
		"model": "gemini-3.8-flash-low",
		"request": {
			"contents": [
				{
					"role": "user",
					"parts": [{"text": "hi"}]
				}
			],
			"systemInstruction": {
				"role": "user",
				"parts": [{"text": "You are a helpful assistant."}]
			},
			"generationConfig": {
				"maxOutputTokens": 16,
				"temperature": 0.7
			}
		}
	}`)

	ctx := schemas.NewBifrostContext(context.Background(), time.Now().Add(time.Minute))

	bifrostReq, err := ToBifrostResponsesRequest(ctx, rawPayload, schemas.Zed, "gpt-5-nano")
	require.NoError(t, err)
	require.NotNil(t, bifrostReq)

	assert.Equal(t, schemas.Zed, bifrostReq.Provider)
	assert.Equal(t, "gpt-5-nano", bifrostReq.Model)
	require.NotNil(t, bifrostReq.Params)
	assert.Nil(t, bifrostReq.Params.Reasoning)
	assert.Equal(t, 16, *bifrostReq.Params.MaxOutputTokens)

	// Check messages: system prompt + user message
	require.Len(t, bifrostReq.Input, 2)
	assert.Equal(t, schemas.ResponsesInputMessageRoleSystem, *bifrostReq.Input[0].Role)
	assert.Equal(t, "You are a helpful assistant.", *bifrostReq.Input[0].Content.ContentStr)

	assert.Equal(t, schemas.ResponsesInputMessageRoleUser, *bifrostReq.Input[1].Role)
	assert.Equal(t, "hi", *bifrostReq.Input[1].Content.ContentBlocks[0].Text)
}

func TestStreamBifrostResponsesToAntigravitySSE(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	streamChan := make(chan *schemas.BifrostStreamChunk, 2)

	deltaText := "Hello"
	streamChan <- &schemas.BifrostStreamChunk{
		BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:  schemas.ResponsesStreamResponseTypeOutputTextDelta,
			Delta: &deltaText,
		},
	}
	close(streamChan)

	err := StreamBifrostResponsesToAntigravitySSE(w, streamChan, "gpt-5-nano", nil)
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "data: {")
	assert.Contains(t, output, `"candidates"`)
	assert.Contains(t, output, `"text":"Hello"`)
	assert.Contains(t, output, `"role":"model"`)
}

func TestToBifrostResponsesRequest_ThinkingConfigConversion(t *testing.T) {
	testCases := []struct {
		name          string
		thinkingLevel string
		wantEffort    string
	}{
		{
			name:          "medium thinking level",
			thinkingLevel: "MEDIUM",
			wantEffort:    "medium",
		},
		{
			name:          "low thinking level",
			thinkingLevel: "LOW",
			wantEffort:    "low",
		},
		{
			name:          "high thinking level",
			thinkingLevel: "HIGH",
			wantEffort:    "high",
		},
		{
			name:          "minimal thinking level",
			thinkingLevel: "MINIMAL",
			wantEffort:    "minimal",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rawPayload := []byte(`{
				"project": "aicode-consumers",
				"model": "gemini-3.8-flash-low",
				"request": {
					"contents": [
						{
							"role": "user",
							"parts": [{"text": "hi"}]
						}
					],
					"generationConfig": {
						"maxOutputTokens": 32768,
						"thinkingConfig": {
							"includeThoughts": true,
							"thinkingLevel": "` + tc.thinkingLevel + `"
						}
					}
				}
			}`)

			ctx := schemas.NewBifrostContext(context.Background(), time.Now().Add(time.Minute))
			// Verify automatic conversion from thinkingConfig
			bifrostReq, err := ToBifrostResponsesRequest(ctx, rawPayload, schemas.Zed, "gpt-5-nano")
			require.NoError(t, err)
			require.NotNil(t, bifrostReq)
			require.NotNil(t, bifrostReq.Params)
			require.NotNil(t, bifrostReq.Params.Reasoning, "Reasoning params should be populated from thinkingConfig")
			assert.Equal(t, tc.wantEffort, *bifrostReq.Params.Reasoning.Effort)
			assert.Equal(t, 32768, *bifrostReq.Params.MaxOutputTokens)
		})
	}
}

func TestToBifrostResponsesRequestWithMetadata_CatalogEffortNormalization(t *testing.T) {
	schemas.SetCapabilityResolver(func(provider schemas.ModelProvider, model string) *schemas.ModelCapabilities {
		if provider == schemas.OpencodeZenFree && model == "deepseek-v4.1-flash-free" {
			return &schemas.ModelCapabilities{
				ReasoningEffortLevels: []string{"low", "high", "max"},
			}
		}
		return nil
	})
	t.Cleanup(func() { schemas.SetCapabilityResolver(nil) })

	rawPayload := []byte(`{
		"project": "aicode-consumers",
		"model": "gemini-3.8-flash-medium",
		"request": {
			"contents": [
				{
					"role": "user",
					"parts": [{"text": "5+3"}]
				}
			],
			"generationConfig": {
				"maxOutputTokens": 32768,
				"thinkingConfig": {
					"includeThoughts": true,
					"thinkingLevel": "MEDIUM"
				}
			}
		}
	}`)

	ctx := schemas.NewBifrostContext(context.Background(), time.Now().Add(time.Minute))
	bifrostReq, meta, err := ToBifrostResponsesRequestWithMetadata(
		ctx,
		rawPayload,
		schemas.OpencodeZenFree,
		"deepseek-v4.1-flash-free",
	)
	require.NoError(t, err)
	require.NotNil(t, bifrostReq)
	require.NotNil(t, meta)

	assert.Equal(t, "gemini-3.8-flash-medium", meta.ClientModel)
	assert.Equal(t, "MEDIUM", meta.ClientThinkingLevel)
	assert.Equal(t, "medium", meta.ClientEffort)
	assert.True(t, meta.EffortConvertedByCatalog)
	assert.Equal(t, "high", meta.FinalEffort)
	assert.Equal(t, "high", *bifrostReq.Params.Reasoning.Effort)
	assert.Equal(t, []string{"low", "high", "max"}, meta.SupportedEffortLevels)
}

func TestToBifrostResponsesRequestWithMetadata_InnerRequestModelFallback(t *testing.T) {
	rawPayload := []byte(`{
		"request": {
			"model": "gemini-2.5-flash",
			"contents": [{"role": "user", "parts": [{"text": "ping"}]}]
		}
	}`)

	ctx := schemas.NewBifrostContext(context.Background(), time.Now().Add(time.Minute))
	bifrostReq, meta, err := ToBifrostResponsesRequestWithMetadata(ctx, rawPayload, schemas.Antigravity, "")
	require.NoError(t, err)
	require.NotNil(t, bifrostReq)
	require.NotNil(t, meta)
	assert.Equal(t, "gemini-2.5-flash", meta.ClientModel)
	assert.Equal(t, "gemini-2.5-flash", bifrostReq.Model)
}

func TestToAntigravityGenerateContentResponse_And_SSEError(t *testing.T) {
	resp := &schemas.BifrostResponsesResponse{
		ID: schemas.Ptr("resp-1"),
		Output: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleAssistant),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hello"),
				},
			},
		},
	}
	wrapped := ToAntigravityGenerateContentResponse(resp)
	require.NotNil(t, wrapped)
	assert.Contains(t, wrapped, "response")
	assert.Nil(t, ToAntigravityGenerateContentResponse(nil))

	// SSE error chunk serialization via gemini.ToGeminiError
	ch := make(chan *schemas.BifrostStreamChunk, 1)
	ch <- &schemas.BifrostStreamChunk{
		BifrostError: &schemas.BifrostError{
			StatusCode: bifrost.Ptr(429),
			Error:      &schemas.ErrorField{Message: "rate limited"},
		},
	}
	close(ch)

	var out strings.Builder
	bw := bufio.NewWriter(&out)
	err := StreamBifrostResponsesToAntigravitySSE(bw, ch, "gemini-2.5-flash", nil)
	require.NoError(t, err)
	assert.Contains(t, out.String(), `"error"`)
	assert.Contains(t, out.String(), `429`)
	assert.Contains(t, out.String(), `rate limited`)
}

func TestStreamBifrostResponsesWithFirstChunkToAntigravitySSE_ReasoningToolCallsUsage(t *testing.T) {
	role := schemas.ResponsesInputMessageRoleAssistant
	reasoningType := schemas.ResponsesMessageTypeReasoning
	textType := schemas.ResponsesMessageTypeMessage
	toolType := schemas.ResponsesMessageTypeFunctionCall

	streamChan := make(chan *schemas.BifrostStreamChunk, 8)
	streamChan <- &schemas.BifrostStreamChunk{
		BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:           schemas.ResponsesStreamResponseTypeReasoningSummaryTextDelta,
			SequenceNumber: 0,
			Delta:          schemas.Ptr("Thinking step"),
		},
	}
	streamChan <- &schemas.BifrostStreamChunk{
		BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:           schemas.ResponsesStreamResponseTypeOutputTextDelta,
			SequenceNumber: 1,
			Delta:          schemas.Ptr("Answer text"),
		},
	}
	streamChan <- &schemas.BifrostStreamChunk{
		BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:           schemas.ResponsesStreamResponseTypeOutputItemAdded,
			SequenceNumber: 2,
			OutputIndex:    schemas.Ptr(2),
			Item: &schemas.ResponsesMessage{
				Type: &toolType,
				Role: &role,
				ResponsesToolMessage: &schemas.ResponsesToolMessage{
					CallID: schemas.Ptr("call_1"),
					Name:   schemas.Ptr("read_file"),
				},
			},
		},
	}
	streamChan <- &schemas.BifrostStreamChunk{
		BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:           schemas.ResponsesStreamResponseTypeFunctionCallArgumentsDone,
			SequenceNumber: 3,
			OutputIndex:    schemas.Ptr(2),
			Arguments:      schemas.Ptr(`{"path":"main.go"}`),
		},
	}
	streamChan <- &schemas.BifrostStreamChunk{
		BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:           schemas.ResponsesStreamResponseTypeCompleted,
			SequenceNumber: 4,
			Response: &schemas.BifrostResponsesResponse{
				StopReason: schemas.Ptr("tool_calls"),
				Usage: &schemas.ResponsesResponseUsage{
					InputTokens:  12,
					OutputTokens: 8,
					TotalTokens:  20,
				},
				Output: []schemas.ResponsesMessage{
					{Type: &reasoningType, Role: &role},
					{Type: &textType, Role: &role},
					{Type: &toolType, Role: &role},
				},
			},
		},
	}
	close(streamChan)

	firstChunk := <-streamChan
	var out strings.Builder
	bw := bufio.NewWriter(&out)
	err := StreamBifrostResponsesWithFirstChunkToAntigravitySSE(bw, firstChunk, streamChan, "claude-sonnet-4.5", nil)
	require.NoError(t, err)

	output := out.String()
	assert.Contains(t, output, `"thought":true`)
	assert.Contains(t, output, `"text":"Thinking step"`)
	assert.Contains(t, output, `"text":"Answer text"`)
	assert.Contains(t, output, `"functionCall"`)
	assert.Contains(t, output, `"name":"read_file"`)
	assert.Contains(t, output, `"usageMetadata"`)
	assert.Contains(t, output, `"totalTokenCount":20`)
	assert.Equal(t, 1, strings.Count(output, `"functionCall"`))
}

func TestToBifrostResponsesRequest_ProtoIntegerSchemaTypes(t *testing.T) {
	rawPayload := []byte(`{
		"project": "aicode-consumers",
		"model": "gemini-4-hydrogen-high",
		"request": {
			"contents": [
				{
					"role": "user",
					"parts": [{"text": "read main.go"}]
				}
			],
			"tools": [
				{
					"functionDeclarations": [
						{
							"name": "read_file",
							"description": "Read a file",
							"parameters": {
								"type": 6,
								"properties": {
									"ByteOffset": {"type": 3, "description": "Byte offset into the line range."},
									"Path": {"type": 1, "description": "Absolute file path"},
									"Flags": {"type": 5, "items": {"type": 4}}
								},
								"required": ["Path"]
							}
						}
					]
				}
			]
		}
	}`)

	ctx := schemas.NewBifrostContext(context.Background(), time.Now().Add(time.Minute))
	bifrostReq, err := ToBifrostResponsesRequest(ctx, rawPayload, schemas.OpenAI, "gpt-5")
	require.NoError(t, err)
	require.NotNil(t, bifrostReq)
	require.NotNil(t, bifrostReq.Params)
	require.Len(t, bifrostReq.Params.Tools, 1)

	tool := bifrostReq.Params.Tools[0]
	require.NotNil(t, tool.ResponsesToolFunction)
	require.NotNil(t, tool.ResponsesToolFunction.Parameters)
	assert.Equal(t, "object", tool.ResponsesToolFunction.Parameters.Type)

	props := tool.ResponsesToolFunction.Parameters.Properties
	require.NotNil(t, props)
	byteOffsetProp, ok := props.Get("ByteOffset")
	require.True(t, ok)
	byteOffsetMap, ok := byteOffsetProp.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "integer", byteOffsetMap["type"])

	pathProp, ok := props.Get("Path")
	require.True(t, ok)
	pathMap, ok := pathProp.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "string", pathMap["type"])
}

func TestToBifrostResponsesRequest_NumericThinkingLevelXHigh(t *testing.T) {
	rawPayload := []byte(`{
		"project": "aicode-consumers",
		"model": "gemini-4-hydrogen-xhigh",
		"request": {
			"contents": [
				{
					"role": "user",
					"parts": [{"text": "continue"}]
				}
			],
			"generationConfig": {
				"thinkingConfig": {
					"includeThoughts": true,
					"thinkingLevel": 100
				}
			}
		}
	}`)

	ctx := schemas.NewBifrostContext(context.Background(), time.Now().Add(time.Minute))
	bifrostReq, meta, err := ToBifrostResponsesRequestWithMetadata(ctx, rawPayload, schemas.OpenAI, "gpt-5")
	require.NoError(t, err)
	require.NotNil(t, bifrostReq)
	require.NotNil(t, bifrostReq.Params)
	require.NotNil(t, bifrostReq.Params.Reasoning)
	require.NotNil(t, bifrostReq.Params.Reasoning.Effort)
	assert.Equal(t, "xhigh", *bifrostReq.Params.Reasoning.Effort)
	assert.Equal(t, "XHIGH", meta.ClientThinkingLevel)
	assert.Equal(t, "xhigh", meta.ClientEffort)
}
