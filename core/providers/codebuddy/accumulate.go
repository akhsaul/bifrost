package codebuddy

import (
	"strings"

	schemas "github.com/maximhq/bifrost/core/schemas"
)

// identityPostHookRunner passes streaming chunks through untouched during internal stream accumulation.
func identityPostHookRunner(_ *schemas.BifrostContext, result *schemas.BifrostResponse, bifrostErr *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
	return result, bifrostErr
}

// accumulateChatStream drains a chat stream channel into one unary chat response.
// Text deltas concatenate in arrival order; tool-call argument fragments concatenate
// per tool index; reasoning and refusal merge the same way. Usage takes the last
// frame; id, model, and created pin to the first frame that carries them.
func accumulateChatStream(stream chan *schemas.BifrostStreamChunk, model string) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	merged := &schemas.BifrostChatResponse{
		Model:  model,
		Object: "chat.completion",
	}
	type toolAcc struct {
		id        *string
		toolType  *string
		name      *string
		arguments strings.Builder
		index     uint16
		seen      bool
	}
	var (
		content     strings.Builder
		reasoning   strings.Builder
		refusal     strings.Builder
		tools       []toolAcc
		finish      *string
		created     int
		id          string
		respModel   string
		usage       *schemas.BifrostLLMUsage
		extraFields schemas.BifrostResponseExtraFields
		sawChunk    bool
	)
	ensureTool := func(index uint16) *toolAcc {
		for i := range tools {
			if tools[i].index == index {
				return &tools[i]
			}
		}
		tools = append(tools, toolAcc{index: index})
		return &tools[len(tools)-1]
	}
	for chunk := range stream {
		if chunk == nil {
			continue
		}
		if chunk.BifrostError != nil && chunk.BifrostError.Error != nil {
			return nil, chunk.BifrostError
		}
		chatResp := chunk.BifrostChatResponse
		if chatResp == nil && chunk.BifrostResponsesStreamResponse != nil {
			chatResp = chunk.BifrostResponsesStreamResponse.ToBifrostChatResponse()
		}
		if chatResp == nil {
			continue
		}
		sawChunk = true
		if id == "" && chatResp.ID != "" {
			id = chatResp.ID
		}
		if respModel == "" && chatResp.Model != "" {
			respModel = chatResp.Model
		}
		if created == 0 && chatResp.Created != 0 {
			created = chatResp.Created
		}
		if chatResp.Usage != nil {
			usage = chatResp.Usage
		}
		extraFields.Latency = chatResp.ExtraFields.Latency
		if chatResp.ExtraFields.ProviderResponseHeaders != nil {
			extraFields.ProviderResponseHeaders = chatResp.ExtraFields.ProviderResponseHeaders
		}
		if chatResp.ExtraFields.RawResponse != nil {
			extraFields.RawResponse = chatResp.ExtraFields.RawResponse
		}
		if chatResp.ExtraFields.RawRequest != nil {
			extraFields.RawRequest = chatResp.ExtraFields.RawRequest
		}
		for _, choice := range chatResp.Choices {
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				finish = choice.FinishReason
			}
			var delta *schemas.ChatStreamResponseChoiceDelta
			if choice.ChatStreamResponseChoice != nil {
				delta = choice.ChatStreamResponseChoice.Delta
			}
			if delta == nil {
				continue
			}
			if delta.Content != nil {
				content.WriteString(*delta.Content)
			}
			if delta.Reasoning != nil {
				reasoning.WriteString(*delta.Reasoning)
			}
			if delta.Refusal != nil {
				refusal.WriteString(*delta.Refusal)
			}
			for _, tc := range delta.ToolCalls {
				acc := ensureTool(tc.Index)
				acc.seen = true
				if tc.ID != nil {
					acc.id = tc.ID
				}
				if tc.Type != nil {
					acc.toolType = tc.Type
				}
				if tc.Function.Name != nil {
					name := *tc.Function.Name
					acc.name = &name
				}
				acc.arguments.WriteString(tc.Function.Arguments)
			}
		}
	}
	if !sawChunk && usage == nil {
		return merged, nil
	}
	if id != "" {
		merged.ID = id
	}
	if respModel != "" {
		merged.Model = respModel
	}
	merged.Created = created
	merged.Usage = usage
	merged.ExtraFields = extraFields
	message := schemas.ChatMessage{
		Role:    schemas.ChatMessageRoleAssistant,
		Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr(content.String())},
	}
	if reasoning.Len() > 0 {
		text := reasoning.String()
		message.ChatAssistantMessage = &schemas.ChatAssistantMessage{
			Reasoning: &text,
		}
	}
	if refusal.Len() > 0 {
		text := refusal.String()
		if message.ChatAssistantMessage == nil {
			message.ChatAssistantMessage = &schemas.ChatAssistantMessage{}
		}
		message.ChatAssistantMessage.Refusal = &text
	}
	if len(tools) > 0 {
		calls := make([]schemas.ChatAssistantMessageToolCall, 0, len(tools))
		for _, t := range tools {
			if !t.seen {
				continue
			}
			call := schemas.ChatAssistantMessageToolCall{
				Index: t.index,
				ID:    t.id,
				Type:  t.toolType,
				Function: schemas.ChatAssistantMessageToolCallFunction{
					Arguments: t.arguments.String(),
				},
			}
			if t.name != nil {
				name := *t.name
				call.Function.Name = &name
			}
			calls = append(calls, call)
		}
		if message.ChatAssistantMessage == nil {
			message.ChatAssistantMessage = &schemas.ChatAssistantMessage{}
		}
		message.ChatAssistantMessage.ToolCalls = calls
	}
	merged.Choices = []schemas.BifrostResponseChoice{
		{
			Index:        0,
			FinishReason: finish,
			ChatNonStreamResponseChoice: &schemas.ChatNonStreamResponseChoice{
				Message: &message,
			},
		},
	}
	return merged, nil
}
