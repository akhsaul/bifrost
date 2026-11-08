package qoder

import (
	"encoding/json"
	"net/http"
	"testing"

	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToQoderChatRequest_Basic(t *testing.T) {
	temp := 0.7
	maxTokens := 2048
	topP := 0.9
	streamOpts := &schemas.ChatStreamOptions{}

	req := &schemas.BifrostChatRequest{
		Model: "claude-3-7-sonnet",
		Input: []schemas.ChatMessage{
			{
				Role: schemas.ChatMessageRoleSystem,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("You are a helpful coding assistant."),
				},
			},
			{
				Role: schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("Write a quicksort in Go"),
				},
			},
		},
		Params: &schemas.ChatParameters{
			Temperature:         &temp,
			MaxCompletionTokens: &maxTokens,
			TopP:                &topP,
			StreamOptions:       streamOpts,
		},
	}

	qoderReq, err := ToQoderChatRequest(req)
	require.NoError(t, err)
	require.NotNil(t, qoderReq)

	assert.Equal(t, "claude-3-7-sonnet", qoderReq.ModelConfig.Key)
	assert.Equal(t, "Claude 3.7 Sonnet", qoderReq.ModelConfig.DisplayName)
	assert.True(t, qoderReq.ModelConfig.IsReasoning)
	assert.True(t, qoderReq.ModelConfig.IsVL)
	assert.True(t, qoderReq.Stream)
	assert.Equal(t, "You are a helpful coding assistant.", qoderReq.System)

	require.Len(t, qoderReq.Messages, 2)
	assert.Equal(t, "system", qoderReq.Messages[0].Role)
	assert.Equal(t, "You are a helpful coding assistant.", qoderReq.Messages[0].Content)
	assert.Equal(t, "user", qoderReq.Messages[1].Role)
	assert.Equal(t, "Write a quicksort in Go", qoderReq.Messages[1].Content)

	require.NotNil(t, qoderReq.Parameters.Temperature)
	assert.Equal(t, 0.7, *qoderReq.Parameters.Temperature)
	require.NotNil(t, qoderReq.Parameters.MaxTokens)
	assert.Equal(t, 2048, *qoderReq.Parameters.MaxTokens)
	require.NotNil(t, qoderReq.Parameters.TopP)
	assert.Equal(t, 0.9, *qoderReq.Parameters.TopP)

	require.NotNil(t, qoderReq.ChatContext)
	assert.Equal(t, "Write a quicksort in Go", qoderReq.ChatContext.Text)
}

func TestToQoderChatRequest_ToolsAndAssistant(t *testing.T) {
	toolCallID := "call_123"
	fnName := "get_weather"
	tcType := "function"

	req := &schemas.BifrostChatRequest{
		Model: "gpt-4o",
		Input: []schemas.ChatMessage{
			{
				Role: schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("What is the weather in Tokyo?"),
				},
			},
			{
				Role: schemas.ChatMessageRoleAssistant,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("Checking weather..."),
				},
				ChatAssistantMessage: &schemas.ChatAssistantMessage{
					Reasoning: schemas.Ptr("User asked for weather."),
					ToolCalls: []schemas.ChatAssistantMessageToolCall{
						{
							ID:   &toolCallID,
							Type: &tcType,
							Function: schemas.ChatAssistantMessageToolCallFunction{
								Name:      &fnName,
								Arguments: `{"location":"Tokyo"}`,
							},
						},
					},
				},
			},
			{
				Role: schemas.ChatMessageRoleTool,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr(`{"temp": 22, "unit": "celsius"}`),
				},
				ChatToolMessage: &schemas.ChatToolMessage{
					ToolCallID: &toolCallID,
				},
			},
		},
		Params: &schemas.ChatParameters{
			Tools: []schemas.ChatTool{
				{
					Type: schemas.ChatToolTypeFunction,
					Function: &schemas.ChatToolFunction{
						Name:        "get_weather",
						Description: schemas.Ptr("Get current weather"),
						Parameters: &schemas.ToolFunctionParameters{
							Type: "object",
						},
					},
				},
			},
		},
	}

	qoderReq, err := ToQoderChatRequest(req)
	require.NoError(t, err)
	require.NotNil(t, qoderReq)

	require.Len(t, qoderReq.Messages, 3)

	// Assistant check
	asstMsg := qoderReq.Messages[1]
	assert.Equal(t, "assistant", asstMsg.Role)
	assert.Equal(t, "Checking weather...", asstMsg.Content)
	assert.Equal(t, "User asked for weather.", asstMsg.ReasoningContent)
	require.Len(t, asstMsg.ToolCalls, 1)
	assert.Equal(t, "call_123", asstMsg.ToolCalls[0].ID)
	assert.Equal(t, "get_weather", asstMsg.ToolCalls[0].Function.Name)
	assert.Equal(t, `{"location":"Tokyo"}`, asstMsg.ToolCalls[0].Function.Arguments)

	// Tool message check
	toolMsg := qoderReq.Messages[2]
	assert.Equal(t, "tool", toolMsg.Role)
	assert.Equal(t, "call_123", toolMsg.ToolCallID)
	assert.Equal(t, `{"temp": 22, "unit": "celsius"}`, toolMsg.Content)

	// Tools check
	require.Len(t, qoderReq.Tools, 1)
	assert.Equal(t, "get_weather", qoderReq.Tools[0].Function.Name)
	assert.Equal(t, "Get current weather", qoderReq.Tools[0].Function.Description)
}

func TestHandleQoderStreamChunk_Envelope(t *testing.T) {
	// Sample envelope based on payload-chat.json
	chunkJSON := `{"id":"chatcmpl-test1234","object":"chat.completion.chunk","created":1741234567,"model":"claude-3-7-sonnet","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello world"},"finish_reason":null}]}`
	envelope := QoderStreamEnvelope{
		StatusCodeValue: 200,
		StatusCode:      "OK",
		Body:            chunkJSON,
	}

	envelopeBytes, err := json.Marshal(envelope)
	require.NoError(t, err)

	chunk, isDone, streamErr := HandleQoderStreamChunk(envelopeBytes)
	require.Nil(t, streamErr)
	assert.False(t, isDone)
	require.NotNil(t, chunk)
	require.NotNil(t, chunk.BifrostChatResponse)

	assert.Equal(t, "chatcmpl-test1234", chunk.BifrostChatResponse.ID)
	require.Len(t, chunk.BifrostChatResponse.Choices, 1)
	choice := chunk.BifrostChatResponse.Choices[0]
	require.NotNil(t, choice.ChatStreamResponseChoice)
	require.NotNil(t, choice.ChatStreamResponseChoice.Delta)
	require.NotNil(t, choice.ChatStreamResponseChoice.Delta.Content)
	assert.Equal(t, "Hello world", *choice.ChatStreamResponseChoice.Delta.Content)
}

func TestHandleQoderStreamChunk_ControlMarkers(t *testing.T) {
	// 1. [NOT_EXCEED_QUOTA]
	chunk, isDone, err := HandleQoderStreamChunk([]byte("[NOT_EXCEED_QUOTA]"))
	assert.Nil(t, err)
	assert.False(t, isDone)
	assert.Nil(t, chunk)

	// 2. [EXCEED_QUOTA]
	chunk, isDone, err = HandleQoderStreamChunk([]byte("[EXCEED_QUOTA]"))
	assert.Nil(t, err)
	assert.False(t, isDone)
	assert.Nil(t, chunk)

	// 3. [NOTIFICATIONS]#...
	chunk, isDone, err = HandleQoderStreamChunk([]byte("[NOTIFICATIONS]#some_notification_data"))
	assert.Nil(t, err)
	assert.False(t, isDone)
	assert.Nil(t, chunk)

	// 4. [DONE]
	chunk, isDone, err = HandleQoderStreamChunk([]byte("[DONE]"))
	assert.Nil(t, err)
	assert.True(t, isDone)
	assert.Nil(t, chunk)
}

func TestHandleQoderStreamChunk_EnvelopeErrors(t *testing.T) {
	// Error with status code inside envelope
	envelope := QoderStreamEnvelope{
		StatusCodeValue: 429,
		StatusCode:      "TOO_MANY_REQUESTS",
		Body:            `{"code":"110","message":"Daily usage limit reached"}`,
	}
	envelopeBytes, err := json.Marshal(envelope)
	require.NoError(t, err)

	chunk, isDone, streamErr := HandleQoderStreamChunk(envelopeBytes)
	assert.False(t, isDone)
	assert.Nil(t, chunk)
	require.NotNil(t, streamErr)
	assert.Equal(t, http.StatusTooManyRequests, *streamErr.StatusCode)
	assert.Contains(t, streamErr.Error.Message, "Daily usage limit reached")
}

func TestParseQoderError_Codes(t *testing.T) {
	tests := []struct {
		name           string
		body           string
		status         int
		expectedStatus int
		expectedType   string
	}{
		{
			name:           "101 Auth Failed",
			body:           `{"code":"101","message":"Invalid token"}`,
			status:         401,
			expectedStatus: 401,
			expectedType:   "authentication_error",
		},
		{
			name:           "110 Rate Limit",
			body:           `{"code":"110","message":"Chat quota exceeded"}`,
			status:         429,
			expectedStatus: 429,
			expectedType:   "rate_limit_exceeded",
		},
		{
			name:           "406 Content Filter",
			body:           `{"code":"406","message":"Sensitive content detected"}`,
			status:         400,
			expectedStatus: 400,
			expectedType:   "invalid_request_error",
		},
		{
			name:           "500 Internal Error",
			body:           `{"code":"500","message":"Server error occurred"}`,
			status:         500,
			expectedStatus: 500,
			expectedType:   "internal_server_error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bErr := parseQoderErrorBytes([]byte(tc.body), tc.status)
			require.NotNil(t, bErr)
			assert.Equal(t, tc.expectedStatus, *bErr.StatusCode)
			assert.Equal(t, tc.expectedType, *bErr.Type)
		})
	}
}

func TestGetKnownModelInfo(t *testing.T) {
	name, isReasoning, isVL, maxTokens := GetKnownModelInfo("claude-3-7-sonnet")
	assert.Equal(t, "Claude 3.7 Sonnet", name)
	assert.True(t, isReasoning)
	assert.True(t, isVL)
	assert.Equal(t, 200000, maxTokens)

	name, isReasoning, isVL, maxTokens = GetKnownModelInfo("deepseek-r1")
	assert.Equal(t, "DeepSeek R1", name)
	assert.True(t, isReasoning)
	assert.False(t, isVL)
	assert.Equal(t, 64000, maxTokens)

	name, isReasoning, isVL, maxTokens = GetKnownModelInfo("unknown-model-xyz")
	assert.Equal(t, "unknown-model-xyz", name)
	assert.False(t, isReasoning)
	assert.False(t, isVL)
	assert.Equal(t, 128000, maxTokens)
}

func BenchmarkToQoderChatRequest(b *testing.B) {
	temp := 0.7
	maxTokens := 2048
	req := &schemas.BifrostChatRequest{
		Model: "claude-3-7-sonnet",
		Input: []schemas.ChatMessage{
			{
				Role: schemas.ChatMessageRoleSystem,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("System prompt"),
				},
			},
			{
				Role: schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("User query"),
				},
			},
		},
		Params: &schemas.ChatParameters{
			Temperature:         &temp,
			MaxCompletionTokens: &maxTokens,
		},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ToQoderChatRequest(req)
	}
}

func BenchmarkHandleQoderStreamChunk(b *testing.B) {
	payload := []byte(`{"statusCodeValue":200,"statusCode":"OK","body":"{\"id\":\"chatcmpl-bench\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"test\"}}]}"}`)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = HandleQoderStreamChunk(payload)
	}
}
