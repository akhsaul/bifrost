package zed

import (
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/providers/anthropic"
	"github.com/maximhq/bifrost/core/providers/gemini"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/schemas"
)

// chatForwarder converts one /completions NDJSON stream into Bifrost chat
// chunks (or Responses stream events when BifrostContextKeyIsResponsesToChatCompletionFallback
// is set) and forwards them. One forwarder serves one streaming request; it
// is not safe for concurrent use.
type chatForwarder struct {
	ch                   chan *schemas.BifrostStreamChunk
	model                string
	innerProvider        string
	anthropicState       *anthropic.AnthropicStreamState
	geminiState          *gemini.GeminiStreamState
	isResponsesFallback  bool
	responsesStreamState *schemas.ChatToResponsesStreamState
	pendingFinalEvent    *schemas.BifrostResponsesStreamResponse
	sendBackRawResponse  bool
	pendingRawFrames     []string
	jsonBody             []byte
	startTime            time.Time
	chunkIndex           int
	lastChunkTime        time.Time
	messageID            string
	usage                *schemas.BifrostLLMUsage
	postHookRunner       schemas.PostHookRunner
}

// newChatForwarder creates a forwarder for one streaming request.
func newChatForwarder(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, ch chan *schemas.BifrostStreamChunk, model, innerProvider string, jsonBody []byte, startTime time.Time, sendBackRawResponse bool) *chatForwarder {
	streamUsage := &schemas.BifrostLLMUsage{}
	ctx.SetValue(schemas.BifrostContextKeyStreamAccumulatedUsage, streamUsage)
	isResponsesFallback := false
	var responsesStreamState *schemas.ChatToResponsesStreamState
	if fallback, ok := ctx.Value(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback).(bool); ok && fallback {
		isResponsesFallback = true
		responsesStreamState = schemas.AcquireChatToResponsesStreamState()
	}
	return &chatForwarder{
		model:                model,
		innerProvider:        innerProvider,
		anthropicState:       anthropic.NewAnthropicStreamState(),
		geminiState:          gemini.NewGeminiStreamState(),
		isResponsesFallback:  isResponsesFallback,
		responsesStreamState: responsesStreamState,
		sendBackRawResponse:  sendBackRawResponse,
		jsonBody:             jsonBody,
		startTime:            startTime,
		lastChunkTime:        startTime,
		usage:                streamUsage,
		postHookRunner:       postHookRunner,
		ch:                   ch,
	}
}

// close releases pooled per-stream state held by the forwarder.
func (f *chatForwarder) close() {
	if f.responsesStreamState != nil {
		schemas.ReleaseChatToResponsesStreamState(f.responsesStreamState)
		f.responsesStreamState = nil
	}
}

// drainPendingRawFrames joins and clears buffered raw NDJSON lines.
func (f *chatForwarder) drainPendingRawFrames() string {
	if len(f.pendingRawFrames) == 0 {
		return ""
	}
	joined := strings.Join(f.pendingRawFrames, "\n")
	f.pendingRawFrames = f.pendingRawFrames[:0]
	return joined
}

// feedLine parses one NDJSON line, converts its event, and forwards the
// resulting chunks. The terminal marker is a no-op here: finish() emits the
// final chunk after the read loop drains.
func (f *chatForwarder) feedLine(ctx *schemas.BifrostContext, line []byte, sendBackRawResponse bool) *schemas.BifrostError {
	if sendBackRawResponse && len(line) > 0 {
		f.pendingRawFrames = append(f.pendingRawFrames, string(line))
	}
	var parsed ZedStreamLine
	if err := sonic.Unmarshal(line, &parsed); err != nil {
		return nil
	}
	if len(parsed.Status) > 0 {
		return parsed.statusError()
	}
	if parsed.Event == nil {
		return nil
	}
	foldForwarderUsage(f.usage, f.innerProvider, parsed.Event.Raw)
	eventBytes, err := sonic.Marshal(parsed.Event.Raw)
	if err != nil || len(eventBytes) == 0 {
		return nil
	}
	switch f.innerProvider {
	case ZedInnerAnthropic:
		return f.feedAnthropic(ctx, eventBytes, "")
	case ZedInnerGoogle:
		return f.feedGemini(ctx, eventBytes, "")
	default:
		return f.feedOpenAI(ctx, eventBytes, "")
	}
}

// feedAnthropic converts one inner Anthropic event and forwards it.
func (f *chatForwarder) feedAnthropic(ctx *schemas.BifrostContext, eventBytes []byte, raw string) *schemas.BifrostError {
	var event anthropic.AnthropicStreamEvent
	if err := sonic.Unmarshal(eventBytes, &event); err != nil {
		return nil
	}
	delta, bErr, _ := event.ToBifrostChatCompletionStream(ctx, "", f.anthropicState)
	if bErr != nil {
		return bErr
	}
	if delta != nil {
		f.emit(ctx, delta, raw)
	}
	return nil
}

// feedGemini converts one inner Gemini event and forwards resulting deltas.
func (f *chatForwarder) feedGemini(ctx *schemas.BifrostContext, eventBytes []byte, raw string) *schemas.BifrostError {
	var parsed gemini.GenerateContentResponse
	if err := sonic.Unmarshal(eventBytes, &parsed); err != nil {
		return nil
	}
	deltas, bErr, _ := parsed.ToBifrostChatCompletionStream(f.geminiState)
	if bErr != nil {
		return bErr
	}
	for _, delta := range deltas {
		if delta != nil {
			f.emit(ctx, delta, raw)
		}
	}
	return nil
}

// feedOpenAI converts one inner OpenAI Responses event and forwards it as a
// chat chunk via ToBifrostChatResponse.
func (f *chatForwarder) feedOpenAI(ctx *schemas.BifrostContext, eventBytes []byte, raw string) *schemas.BifrostError {
	var streamResp schemas.BifrostResponsesStreamResponse
	if err := sonic.Unmarshal(eventBytes, &streamResp); err != nil {
		return nil
	}
	if streamResp.Type == schemas.ResponsesStreamResponseTypeError {
		return responsesStreamError(&streamResp)
	}
	delta := streamResp.ToBifrostChatResponse()
	if delta == nil {
		return nil
	}
	f.emit(ctx, delta, raw)
	return nil
}

// emit stamps one converted delta and forwards it through post-hooks.
func (f *chatForwarder) emit(ctx *schemas.BifrostContext, delta *schemas.BifrostChatResponse, raw string) {
	if delta.ID == "" {
		delta.ID = f.messageID
	} else if f.messageID == "" {
		f.messageID = delta.ID
	}
	if delta.Model == "" {
		delta.Model = f.model
	}
	if delta.Usage != nil {
		mergeUsage(f.usage, delta.Usage)
	}
	delta.ExtraFields.Provider = schemas.Zed

	if f.isResponsesFallback {
		delta.ExtraFields.RequestType = schemas.ResponsesStreamRequest
		convStart := now()
		spreadResponses := delta.ToBifrostResponsesStreamResponse(f.responsesStreamState)
		schemas.AddStreamConvert(ctx, since(convStart))
		if len(spreadResponses) == 0 {
			return
		}
		rawIdx := providerUtils.ResponsesStreamRawIndex(spreadResponses, 0)
		for i, resp := range spreadResponses {
			if resp == nil {
				continue
			}
			resp.ExtraFields.Provider = schemas.Zed
			resp.ExtraFields.RequestType = schemas.ResponsesStreamRequest
			resp.ExtraFields.ConvertedRequestType = schemas.ChatCompletionRequest
			resp.ExtraFields.ChunkIndex = resp.SequenceNumber
			if f.sendBackRawResponse && i == rawIdx {
				if drained := f.drainPendingRawFrames(); drained != "" {
					resp.ExtraFields.RawResponse = drained
				}
			}
			if resp.Type == schemas.ResponsesStreamResponseTypeCompleted || resp.Type == schemas.ResponsesStreamResponseTypeIncomplete {
				f.pendingFinalEvent = resp
				continue
			}
			resp.ExtraFields.Latency = time.Since(f.lastChunkTime).Milliseconds()
			f.lastChunkTime = now()
			providerUtils.ProcessAndSendResponse(ctx, f.postHookRunner,
				providerUtils.GetBifrostResponseForStreamResponse(nil, nil, resp, nil, nil, nil), f.responseChan(), nil)
		}
		return
	}

	delta.ExtraFields.ChunkIndex = f.chunkIndex
	delta.ExtraFields.Latency = time.Since(f.lastChunkTime).Milliseconds()
	delta.ExtraFields.RequestType = schemas.ChatCompletionStreamRequest
	f.lastChunkTime = now()
	f.chunkIndex++
	if f.sendBackRawResponse {
		if drained := f.drainPendingRawFrames(); drained != "" {
			delta.ExtraFields.RawResponse = drained
		} else if raw != "" {
			delta.ExtraFields.RawResponse = raw
		}
	}
	providerUtils.ProcessAndSendResponse(ctx, f.postHookRunner,
		providerUtils.GetBifrostResponseForStreamResponse(nil, delta, nil, nil, nil, nil), f.responseChan(), nil)
}

// responseChan is set per stream; stashed here so emit stays small.
func (f *chatForwarder) responseChan() chan *schemas.BifrostStreamChunk {
	return f.ch
}

// finish emits the terminal chunk carrying the final usage.
func (f *chatForwarder) finish(ctx *schemas.BifrostContext, startTime time.Time, sendBackRawRequest bool) {
	if f.isResponsesFallback {
		if f.pendingFinalEvent == nil {
			final := providerUtils.CreateBifrostChatCompletionChunkResponse(f.messageID, f.usage, schemas.Ptr("stop"), f.chunkIndex, f.model, 0)
			final.ExtraFields.Provider = schemas.Zed
			final.ExtraFields.RequestType = schemas.ResponsesStreamRequest
			convStart := now()
			spreadResponses := final.ToBifrostResponsesStreamResponse(f.responsesStreamState)
			schemas.AddStreamConvert(ctx, since(convStart))
			for _, resp := range spreadResponses {
				if resp == nil {
					continue
				}
				resp.ExtraFields.Provider = schemas.Zed
				resp.ExtraFields.RequestType = schemas.ResponsesStreamRequest
				resp.ExtraFields.ConvertedRequestType = schemas.ChatCompletionRequest
				resp.ExtraFields.ChunkIndex = resp.SequenceNumber
				if resp.Type == schemas.ResponsesStreamResponseTypeCompleted || resp.Type == schemas.ResponsesStreamResponseTypeIncomplete {
					f.pendingFinalEvent = resp
					continue
				}
				resp.ExtraFields.Latency = time.Since(f.lastChunkTime).Milliseconds()
				f.lastChunkTime = now()
				providerUtils.ProcessAndSendResponse(ctx, f.postHookRunner,
					providerUtils.GetBifrostResponseForStreamResponse(nil, nil, resp, nil, nil, nil), f.responseChan(), nil)
			}
		}
		if f.pendingFinalEvent != nil {
			if f.pendingFinalEvent.Response != nil && f.usage != nil && (f.usage.PromptTokens > 0 || f.usage.CompletionTokens > 0 || f.usage.TotalTokens > 0) {
				f.pendingFinalEvent.Response.Usage = f.usage.ToResponsesResponseUsage()
			}
			if sendBackRawRequest {
				providerUtils.ParseAndSetRawRequest(&f.pendingFinalEvent.ExtraFields, f.jsonBody)
			}
			if f.sendBackRawResponse {
				if trailing := f.drainPendingRawFrames(); trailing != "" {
					if existing, ok := f.pendingFinalEvent.ExtraFields.RawResponse.(string); ok && existing != "" {
						f.pendingFinalEvent.ExtraFields.RawResponse = existing + "\n" + trailing
					} else {
						f.pendingFinalEvent.ExtraFields.RawResponse = trailing
					}
				}
			}
			f.pendingFinalEvent.ExtraFields.Provider = schemas.Zed
			f.pendingFinalEvent.ExtraFields.RequestType = schemas.ResponsesStreamRequest
			f.pendingFinalEvent.ExtraFields.ConvertedRequestType = schemas.ChatCompletionRequest
			f.pendingFinalEvent.ExtraFields.ChunkIndex = f.pendingFinalEvent.SequenceNumber
			f.pendingFinalEvent.ExtraFields.Latency = time.Since(startTime).Milliseconds()
			ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
			providerUtils.ProcessAndSendResponse(ctx, f.postHookRunner,
				providerUtils.GetBifrostResponseForStreamResponse(nil, nil, f.pendingFinalEvent, nil, nil, nil), f.responseChan(), nil)
			return
		}
	}

	final := providerUtils.CreateBifrostChatCompletionChunkResponse(f.messageID, f.usage, schemas.Ptr("stop"), f.chunkIndex, f.model, 0)
	final.ExtraFields.Provider = schemas.Zed
	final.ExtraFields.RequestType = schemas.ChatCompletionStreamRequest
	if sendBackRawRequest {
		providerUtils.ParseAndSetRawRequest(&final.ExtraFields, f.jsonBody)
	}
	if f.sendBackRawResponse {
		if trailing := f.drainPendingRawFrames(); trailing != "" {
			final.ExtraFields.RawResponse = trailing
		}
	}
	final.ExtraFields.Latency = time.Since(startTime).Milliseconds()
	ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
	providerUtils.ProcessAndSendResponse(ctx, f.postHookRunner,
		providerUtils.GetBifrostResponseForStreamResponse(nil, final, nil, nil, nil, nil), f.responseChan(), nil)
}

// foldForwarderUsage extracts usage from one raw wire event, mirroring the
// accumulator's foldEventUsage for the streaming path.
func foldForwarderUsage(usage *schemas.BifrostLLMUsage, innerProvider string, raw map[string]interface{}) {
	acc := &chatAccumulator{usage: usage, innerProvider: innerProvider}
	acc.foldEventUsage(raw)
}
