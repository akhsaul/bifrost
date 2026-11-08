package qoder

import (
	"encoding/json"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/google/uuid"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

// ToQoderChatRequest transforms a BifrostChatRequest into a QoderChatRequest.
func ToQoderChatRequest(request *schemas.BifrostChatRequest) (*QoderChatRequest, error) {
	reqID := uuid.New().String()

	modelKey := request.Model
	if modelKey == "" {
		modelKey = "auto"
	}
	displayName, isReasoning, isVL, maxInputTokens := GetKnownModelInfo(modelKey)

	isStream := false
	if request.Params != nil && request.Params.StreamOptions != nil {
		isStream = true
	}

	qoderReq := &QoderChatRequest{
		RequestID:      reqID,
		ChatRecordID:   reqID,
		RequestSetID:   reqID,
		SessionID:      reqID,
		Stream:         isStream,
		ChatTask:       "FREE_INPUT",
		IsReply:        true,
		IsRetry:        false,
		Source:         1,
		Version:        "3",
		AgentID:        "agent_common",
		AliyunUserType: "",
		SessionType:    "agent",
		TaskID:         "common",
		ModelConfig: QoderModelConfig{
			Key:            modelKey,
			DisplayName:    displayName,
			Model:          "",
			Source:         DefaultModelSource,
			Format:         "openai",
			IsVL:           isVL,
			IsReasoning:    isReasoning,
			MaxInputTokens: maxInputTokens,
		},
	}

	// Parameters mapping
	if request.Params != nil {
		if request.Params.Temperature != nil {
			qoderReq.Parameters.Temperature = request.Params.Temperature
		}
		if request.Params.MaxCompletionTokens != nil {
			qoderReq.Parameters.MaxTokens = request.Params.MaxCompletionTokens
		}
		if len(request.Params.Stop) > 0 {
			qoderReq.Parameters.Stop = request.Params.Stop
		}
		if request.Params.TopP != nil {
			qoderReq.Parameters.TopP = request.Params.TopP
		}
		if request.Params.TopK != nil {
			qoderReq.Parameters.TopK = request.Params.TopK
		}
		if request.Params.Reasoning != nil && request.Params.Reasoning.Effort != nil {
			qoderReq.Parameters.ReasoningEffort = *request.Params.Reasoning.Effort
		}

		// Tools conversion
		if len(request.Params.Tools) > 0 {
			for _, tool := range request.Params.Tools {
				if tool.Type == "function" && tool.Function != nil {
					desc := ""
					if tool.Function.Description != nil {
						desc = *tool.Function.Description
					}
					qoderReq.Tools = append(qoderReq.Tools, QoderTool{
						Type: "function",
						Function: QoderFunction{
							Name:        tool.Function.Name,
							Description: desc,
							Parameters:  tool.Function.Parameters,
						},
					})
				}
			}
		}
	}

	var lastUserText string

	// Messages conversion
	for _, msg := range request.Input {
		role := strings.ToLower(string(msg.Role))
		text := extractMessageContent(msg.Content)

		switch role {
		case "system":
			if qoderReq.System == "" {
				qoderReq.System = text
			} else {
				qoderReq.System += "\n" + text
			}
			qoderReq.Messages = append(qoderReq.Messages, QoderMessage{
				Role:    "system",
				Content: text,
			})
		case "user":
			lastUserText = text
			qoderReq.Messages = append(qoderReq.Messages, QoderMessage{
				Role:    "user",
				Content: text,
			})
		case "assistant":
			qMsg := QoderMessage{
				Role:    "assistant",
				Content: text,
			}
			if msg.ChatAssistantMessage != nil {
				if msg.ChatAssistantMessage.Reasoning != nil && *msg.ChatAssistantMessage.Reasoning != "" {
					qMsg.ReasoningContent = *msg.ChatAssistantMessage.Reasoning
				}
				if len(msg.ChatAssistantMessage.ToolCalls) > 0 {
					for _, tc := range msg.ChatAssistantMessage.ToolCalls {
						tcID := ""
						if tc.ID != nil {
							tcID = *tc.ID
						}
						tcType := "function"
						if tc.Type != nil {
							tcType = *tc.Type
						}
						fnName := ""
						if tc.Function.Name != nil {
							fnName = *tc.Function.Name
						}
						qMsg.ToolCalls = append(qMsg.ToolCalls, QoderToolCall{
							ID:   tcID,
							Type: tcType,
							Function: QoderFunctionCall{
								Name:      fnName,
								Arguments: tc.Function.Arguments,
							},
						})
					}
				}
			}
			qoderReq.Messages = append(qoderReq.Messages, qMsg)
		case "tool":
			toolCallID := ""
			isErr := false
			if msg.ChatToolMessage != nil {
				if msg.ChatToolMessage.ToolCallID != nil {
					toolCallID = *msg.ChatToolMessage.ToolCallID
				}
				if msg.ChatToolMessage.IsError != nil {
					isErr = *msg.ChatToolMessage.IsError
				}
			}
			qoderReq.Messages = append(qoderReq.Messages, QoderMessage{
				Role:       "tool",
				Content:    text,
				ToolCallID: toolCallID,
				IsError:    isErr,
			})
		}
	}

	// ChatContext mapping
	qoderReq.ChatContext = &QoderChatContext{
		Text:     lastUserText,
		Features: []string{},
		Extra: QoderChatContextExtra{
			Context: []any{},
			ModelConfig: QoderContextModelMeta{
				Key:         modelKey,
				IsReasoning: isReasoning,
			},
			OriginalContent: lastUserText,
		},
	}

	return qoderReq, nil
}

// ToBifrostChatResponse converts a parsed OpenAI-compatible JSON chunk/response body to BifrostChatResponse.
func ToBifrostChatResponse(bodyBytes []byte) (*schemas.BifrostChatResponse, error) {
	var resp schemas.BifrostChatResponse
	if err := sonic.Unmarshal(bodyBytes, &resp); err != nil {
		if errJSON := json.Unmarshal(bodyBytes, &resp); errJSON != nil {
			return nil, err
		}
	}
	return &resp, nil
}

// HandleQoderStreamChunk extracts the OpenAI chunk from Qoder SSE envelope.
// Returns (chunk, isDone, error).
func HandleQoderStreamChunk(data []byte) (*schemas.BifrostStreamChunk, bool, *schemas.BifrostError) {
	strData := strings.TrimSpace(string(data))
	if strData == "" {
		return nil, false, nil
	}

	// Check done marker
	if strData == MarkerDone {
		return nil, true, nil
	}

	// Check control or quota notification marker
	if IsControlOrNotificationMarker(strData) {
		return nil, false, nil
	}

	// 1. Parse Qoder Stream Envelope
	var envelope QoderStreamEnvelope
	if err := sonic.Unmarshal(data, &envelope); err != nil {
		if errJSON := json.Unmarshal(data, &envelope); errJSON != nil {
			// Not a JSON envelope, might be direct OpenAI chunk
			var directResp schemas.BifrostChatResponse
			if errDirect := sonic.Unmarshal(data, &directResp); errDirect == nil && len(directResp.Choices) > 0 {
				return &schemas.BifrostStreamChunk{BifrostChatResponse: &directResp}, false, nil
			}
			return nil, false, nil
		}
	}

	// 2. Check HTTP status code inside envelope
	if envelope.StatusCodeValue != 0 && envelope.StatusCodeValue != 200 {
		return nil, false, ParseQoderBodyError(envelope.Body, envelope.StatusCodeValue)
	}

	bodyStr := strings.TrimSpace(envelope.Body)
	if bodyStr == "" {
		return nil, false, nil
	}
	if bodyStr == MarkerDone {
		return nil, true, nil
	}
	if IsControlOrNotificationMarker(bodyStr) {
		return nil, false, nil
	}

	// 3. Parse inner body as OpenAI chunk
	var chatResp schemas.BifrostChatResponse
	if err := sonic.Unmarshal([]byte(bodyStr), &chatResp); err != nil {
		if errJSON := json.Unmarshal([]byte(bodyStr), &chatResp); errJSON != nil {
			// Check if body contains error structure
			return nil, false, ParseQoderBodyError(bodyStr, 200)
		}
	}

	return &schemas.BifrostStreamChunk{
		BifrostChatResponse: &chatResp,
	}, false, nil
}

// extractMessageContent extracts string text from schemas.ChatMessageContent.
func extractMessageContent(content *schemas.ChatMessageContent) string {
	if content == nil {
		return ""
	}
	if content.ContentStr != nil {
		return *content.ContentStr
	}
	if len(content.ContentBlocks) > 0 {
		var sb strings.Builder
		for _, block := range content.ContentBlocks {
			if block.Text != nil {
				sb.WriteString(*block.Text)
			}
		}
		return sb.String()
	}
	return ""
}
