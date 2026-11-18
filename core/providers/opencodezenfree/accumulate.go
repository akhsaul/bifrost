package opencodezenfree

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"

	"github.com/bytedance/sonic"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

// forcedStreamMarker keys the unary stream:true forcing flag. Only the unary
// (non-stream) entry points apply it; streaming paths pass through untouched.
//
// The marker travels on ExtraParams (never serialized by the converters —
// the streaming handlers set the wire stream field themselves), so the
// forcing is observable in tests without changing wire bytes.
const forcedStreamMarker = "opencode_zen_free_forced_stream"

// forceStreamTrueChat returns a copy of the chat request carrying an explicit
// stream:true marker for the unary fan-in path, plus a release function.
func forceStreamTrueChat(request *schemas.BifrostChatRequest) (*schemas.BifrostChatRequest, func()) {
	if request == nil {
		return nil, func() {}
	}
	forced := *request
	extra := make(map[string]interface{}, 1)
	if forced.Params != nil {
		for k, v := range forced.Params.ExtraParams {
			extra[k] = v
		}
	}
	extra[forcedStreamMarker] = true
	if forced.Params == nil {
		forced.Params = &schemas.ChatParameters{}
	} else {
		paramsCopy := *forced.Params
		forced.Params = &paramsCopy
	}
	forced.Params.ExtraParams = extra
	return &forced, func() {}
}

// forceStreamTrueResponses is the responses-shape counterpart of
// forceStreamTrueChat.
func forceStreamTrueResponses(request *schemas.BifrostResponsesRequest) (*schemas.BifrostResponsesRequest, func()) {
	if request == nil {
		return nil, func() {}
	}
	forced := *request
	extra := make(map[string]interface{}, 1)
	if forced.Params != nil {
		for k, v := range forced.Params.ExtraParams {
			extra[k] = v
		}
	}
	extra[forcedStreamMarker] = true
	if forced.Params == nil {
		forced.Params = &schemas.ResponsesParameters{}
	} else {
		paramsCopy := *forced.Params
		forced.Params = &paramsCopy
	}
	forced.Params.ExtraParams = extra
	return &forced, func() {}
}

// forcedStreamTrue reports whether a request carries the unary fan-in marker.
func forcedStreamTrue(extra map[string]interface{}) bool {
	if len(extra) == 0 {
		return false
	}
	v, ok := extra[forcedStreamMarker]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}

// unaryRawCapture records raw request/response payloads inside the streaming
// post-hook runner BEFORE BuildClientStreamChunk strips them when
// BifrostContextKeyDropRawRequestFromClient / DropRawResponseFromClient are true
// (the normal store_raw_request_response=true, send_back_raw_*=false logging
// configuration). Without this, forced stream:true unary fan-in calls only see
// stripped chunks on responseChan and lose raw payloads before core's
// PostLLMHook runs.
type unaryRawCapture struct {
	mu         sync.Mutex
	rawRequest any
	rawFrames  []string
	errRawReq  any
	errRawResp any
}

func newUnaryRawCaptureHook(captureReq, captureResp bool) (*unaryRawCapture, schemas.PostHookRunner) {
	if !captureReq && !captureResp {
		return nil, identityPostHookRunner
	}
	c := &unaryRawCapture{}
	hook := func(_ *schemas.BifrostContext, result *schemas.BifrostResponse, bifrostErr *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
		if result != nil {
			if ef := result.GetExtraFields(); ef != nil && ((captureReq && ef.RawRequest != nil) || (captureResp && ef.RawResponse != nil)) {
				c.mu.Lock()
				if captureReq && ef.RawRequest != nil && c.rawRequest == nil {
					c.rawRequest = ef.RawRequest
				}
				if captureResp && ef.RawResponse != nil {
					c.rawFrames = collectRawFrame(ef.RawResponse, c.rawFrames)
				}
				c.mu.Unlock()
			}
		}
		if bifrostErr != nil && ((captureReq && bifrostErr.ExtraFields.RawRequest != nil) || (captureResp && bifrostErr.ExtraFields.RawResponse != nil)) {
			c.mu.Lock()
			if captureReq && bifrostErr.ExtraFields.RawRequest != nil && c.errRawReq == nil {
				c.errRawReq = bifrostErr.ExtraFields.RawRequest
			}
			if captureResp && bifrostErr.ExtraFields.RawResponse != nil && c.errRawResp == nil {
				c.errRawResp = bifrostErr.ExtraFields.RawResponse
			}
			c.mu.Unlock()
		}
		return result, bifrostErr
	}
	return c, hook
}

func (c *unaryRawCapture) applyToResponse(extra *schemas.BifrostResponseExtraFields) {
	if c == nil || extra == nil {
		return
	}
	c.mu.Lock()
	attachAccumulatedRaw(extra, c.rawRequest, c.rawFrames)
	c.mu.Unlock()
}

func (c *unaryRawCapture) applyToError(bErr *schemas.BifrostError) *schemas.BifrostError {
	if c == nil || bErr == nil {
		return bErr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if bErr.ExtraFields.RawRequest == nil {
		if c.errRawReq != nil {
			bErr.ExtraFields.RawRequest = c.errRawReq
		} else if c.rawRequest != nil {
			bErr.ExtraFields.RawRequest = c.rawRequest
		}
	}
	if bErr.ExtraFields.RawResponse == nil {
		if c.errRawResp != nil {
			bErr.ExtraFields.RawResponse = c.errRawResp
		} else if len(c.rawFrames) > 0 {
			var tmp schemas.BifrostResponseExtraFields
			attachAccumulatedRaw(&tmp, nil, c.rawFrames)
			bErr.ExtraFields.RawResponse = tmp.RawResponse
		}
	}
	return bErr
}

// collectRawFrame extracts a non-empty raw SSE frame string from a chunk's
// ExtraFields.RawResponse. Only called when ExtraFields.RawResponse != nil.
func collectRawFrame(raw any, frames []string) []string {
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			frames = append(frames, v)
		}
	case []byte:
		if len(bytes.TrimSpace(v)) > 0 {
			frames = append(frames, string(v))
		}
	case json.RawMessage:
		if len(bytes.TrimSpace(v)) > 0 {
			frames = append(frames, string(v))
		}
	default:
		if b, err := sonic.Marshal(v); err == nil && len(bytes.TrimSpace(b)) > 0 {
			frames = append(frames, string(b))
		}
	}
	return frames
}

// attachAccumulatedRaw folds the collected raw capture into extra so logging
// (store_raw_request_response) and send-back see it on the unary fan-in
// response. Single JSON frames stay as json.RawMessage; multiple frames are
// joined with "\n\n" matching normal streaming raw_response logs.
func attachAccumulatedRaw(extra *schemas.BifrostResponseExtraFields, rawRequest any, rawFrames []string) {
	if rawRequest != nil && extra.RawRequest == nil {
		extra.RawRequest = rawRequest
	}
	if len(rawFrames) == 0 || extra.RawResponse != nil {
		return
	}
	if len(rawFrames) == 1 && json.Valid([]byte(rawFrames[0])) {
		extra.RawResponse = json.RawMessage(rawFrames[0])
		return
	}
	extra.RawResponse = strings.Join(rawFrames, "\n\n")
}

// accumulateChatStream drains a chat stream channel (the provider's own
// streaming path, already forced to stream:true) into one unary chat
// response. Text deltas concatenate in arrival order; tool-call argument
// fragments concatenate per tool index; reasoning, refusal, and annotations
// merge the same way. Usage takes the last (authoritative) frame; id, model,
// and created pin to the first frame that carries them.
//
// A stream that yields no content chunk but ends cleanly still returns a
// response (empty choice, finish reason when observed) rather than nil, so
// unary callers never face an empty success. The first error chunk aborts
// the drain and surfaces as the unary error — on unsupported-format signals
// the caller advances the endpoint fallback chain.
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
		rawRequest  any
		rawFrames   []string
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
		if chatResp.ExtraFields.RawRequest != nil && rawRequest == nil {
			rawRequest = chatResp.ExtraFields.RawRequest
		}
		if chatResp.ExtraFields.RawResponse != nil {
			rawFrames = collectRawFrame(chatResp.ExtraFields.RawResponse, rawFrames)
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
	attachAccumulatedRaw(&extraFields, rawRequest, rawFrames)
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

// accumulateResponsesStream drains a responses stream channel into one unary
// responses response. The terminal response.completed event carries the full
// response, so it is preferred verbatim; when the stream ends without one
// (deltas only), the text deltas concatenate into a single output message.
// The first error chunk aborts the drain and surfaces as the unary error.
func accumulateResponsesStream(stream chan *schemas.BifrostStreamChunk, model string) (*schemas.BifrostResponsesResponse, *schemas.BifrostError) {
	var (
		completed  *schemas.BifrostResponsesResponse
		text       strings.Builder
		id         *string
		created    int
		respModel  string
		usage      *schemas.ResponsesResponseUsage
		extra      schemas.BifrostResponseExtraFields
		rawRequest any
		rawFrames  []string
		sawChunk   bool
	)
	for chunk := range stream {
		if chunk == nil {
			continue
		}
		if chunk.BifrostError != nil && chunk.BifrostError.Error != nil {
			return nil, chunk.BifrostError
		}
		ev := chunk.BifrostResponsesStreamResponse
		if ev == nil {
			continue
		}
		sawChunk = true
		switch ev.Type {
		case schemas.ResponsesStreamResponseTypeCompleted, schemas.ResponsesStreamResponseTypeIncomplete:
			if ev.Response != nil {
				completed = ev.Response
			}
		case schemas.ResponsesStreamResponseTypeOutputTextDelta:
			if ev.Delta != nil {
				text.WriteString(*ev.Delta)
			}
			if ev.Response != nil {
				if id == nil && ev.Response.ID != nil {
					id = ev.Response.ID
				}
				if ev.Response.Model != "" {
					respModel = ev.Response.Model
				}
				if ev.Response.Usage != nil {
					usage = ev.Response.Usage
				}
			}
		case schemas.ResponsesStreamResponseTypeOutputItemDone:
			if ev.Item != nil && ev.Item.Content != nil && ev.Item.Content.ContentStr != nil {
				text.WriteString(*ev.Item.Content.ContentStr)
			}
		}
		if ev.Response != nil && ev.Response.Usage != nil {
			usage = ev.Response.Usage
		}
		extra.Latency = ev.ExtraFields.Latency
		if ev.ExtraFields.ProviderResponseHeaders != nil {
			extra.ProviderResponseHeaders = ev.ExtraFields.ProviderResponseHeaders
		}
		if ev.ExtraFields.RawRequest != nil && rawRequest == nil {
			rawRequest = ev.ExtraFields.RawRequest
		}
		if ev.ExtraFields.RawResponse != nil {
			rawFrames = collectRawFrame(ev.ExtraFields.RawResponse, rawFrames)
		}
	}
	if completed != nil {
		if completed.ExtraFields.Latency == 0 {
			completed.ExtraFields.Latency = extra.Latency
		}
		if completed.ExtraFields.ProviderResponseHeaders == nil {
			completed.ExtraFields.ProviderResponseHeaders = extra.ProviderResponseHeaders
		}
		attachAccumulatedRaw(&completed.ExtraFields, rawRequest, rawFrames)
		return completed, nil
	}
	attachAccumulatedRaw(&extra, rawRequest, rawFrames)
	if !sawChunk {
		return &schemas.BifrostResponsesResponse{Model: model, ExtraFields: extra}, nil
	}
	out := &schemas.BifrostResponsesResponse{
		Model:       model,
		Usage:       usage,
		ExtraFields: extra,
	}
	if id != nil {
		out.ID = id
	}
	if respModel != "" {
		out.Model = respModel
	}
	out.CreatedAt = created
	content := text.String()
	out.Output = []schemas.ResponsesMessage{
		{
			Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleAssistant),
			Content: &schemas.ResponsesMessageContent{ContentStr: &content},
		},
	}
	return out, nil
}
