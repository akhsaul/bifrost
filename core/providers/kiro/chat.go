package kiro

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/bytedance/sonic"
	"github.com/cespare/xxhash/v2"
	"github.com/google/uuid"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

// maxKiroToolUseIDLen is the longest toolUseId Kiro accepts. Verified live against
// kiro/claude-haiku-5.5: a 64-char id returns 200, a 65-char id returns 400
// "Invalid tool use format".
const maxKiroToolUseIDLen = 64

// normalizeKiroToolUseID makes a tool call id acceptable to Kiro. Ids within the limit
// are returned untouched (only a length check on the common path). Longer ids, such as
// Gemini's "<id>_ts_<thoughtSignature>", first lose the signature, and if still too
// long are replaced by a hash of the id. The mapping is deterministic, so a tool call
// and its tool result always normalize to the same value.
func normalizeKiroToolUseID(id string) string {
	if len(id) <= maxKiroToolUseIDLen {
		return id
	}
	id = providerUtils.StripThoughtSignature(id)
	if len(id) <= maxKiroToolUseIDLen {
		return providerUtils.SanitizeAnthropicToolUseID(id)
	}
	return fmt.Sprintf("call_%016x", xxhash.Sum64String(id))
}

// ToKiroChatRequest converts a BifrostChatRequest into Kiro's GenerateAssistantResponse payload.
// This is a pure transformation function with no network or logging side effects.
func ToKiroChatRequest(
	ctx *schemas.BifrostContext,
	request *schemas.BifrostChatRequest,
	profileARN string,
) (*KiroGenerateAssistantResponseRequest, error) {
	if request == nil || request.Model == "" {
		return nil, fmt.Errorf("model is required")
	}

	modelID := strings.TrimSpace(request.Model)
	if strings.TrimSpace(profileARN) == "" {
		profileARN = DefaultProfileARN
	}

	var systemParts []string
	var nonSystem []schemas.ChatMessage
	for _, msg := range request.Input {
		if msg.Role == schemas.ChatMessageRoleSystem || msg.Role == schemas.ChatMessageRoleDeveloper {
			if txt := extractMessageText(msg); txt != "" {
				systemParts = append(systemParts, txt)
			}
			continue
		}
		nonSystem = append(nonSystem, msg)
	}
	systemPrefix := strings.Join(systemParts, "\n\n")

	var tools []KiroTool
	if request.Params != nil && len(request.Params.Tools) > 0 {
		tools = make([]KiroTool, 0, len(request.Params.Tools))
		for _, t := range request.Params.Tools {
			if t.Function == nil || strings.TrimSpace(t.Function.Name) == "" {
				continue
			}
			var schemaJSON interface{} = map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}
			if t.Function.Parameters != nil {
				schemaJSON = t.Function.Parameters
			}
			desc := ""
			if t.Function.Description != nil {
				desc = *t.Function.Description
			}
			tools = append(tools, KiroTool{
				ToolSpecification: KiroToolSpecification{
					Name:        t.Function.Name,
					Description: desc,
					InputSchema: KiroToolInputSchema{JSON: schemaJSON},
				},
			})
		}
	}

	// Build alternating history + currentMessage.
	// Consecutive tool messages are grouped into a single userInputMessage with toolResults.
	var history []KiroHistoryMessage
	var pendingToolResults []KiroToolResult

	flushToolResultsAsHistory := func() {
		if len(pendingToolResults) == 0 {
			return
		}
		history = append(history, KiroHistoryMessage{
			UserInputMessage: &KiroUserInputMessage{
				Content: "",
				UserInputMessageContext: &KiroUserInputMessageContext{
					ToolResults: pendingToolResults,
				},
				Origin:  DefaultOrigin,
				ModelID: modelID,
			},
		})
		pendingToolResults = nil
	}

	for _, msg := range nonSystem {
		switch msg.Role {
		case schemas.ChatMessageRoleTool:
			toolUseID := ""
			if msg.ChatToolMessage != nil && msg.ChatToolMessage.ToolCallID != nil {
				toolUseID = normalizeKiroToolUseID(*msg.ChatToolMessage.ToolCallID)
			}
			if toolUseID == "" {
				toolUseID = "tool_call"
			}
			text := extractMessageText(msg)
			pendingToolResults = append(pendingToolResults, KiroToolResult{
				ToolUseID: toolUseID,
				Content:   []KiroToolResultContentBlock{{Text: text}},
				Status:    "success",
			})

		case schemas.ChatMessageRoleAssistant:
			flushToolResultsAsHistory()
			content := extractMessageText(msg)
			var toolUses []KiroToolUse
			if msg.ChatAssistantMessage != nil && len(msg.ChatAssistantMessage.ToolCalls) > 0 {
				toolUses = make([]KiroToolUse, 0, len(msg.ChatAssistantMessage.ToolCalls))
				for _, tc := range msg.ChatAssistantMessage.ToolCalls {
					id := ""
					if tc.ID != nil {
						id = normalizeKiroToolUseID(*tc.ID)
					}
					name := ""
					if tc.Function.Name != nil {
						name = *tc.Function.Name
					}
					var inputObj interface{} = map[string]interface{}{}
					if strings.TrimSpace(tc.Function.Arguments) != "" {
						var parsed interface{}
						if err := sonic.Unmarshal([]byte(tc.Function.Arguments), &parsed); err == nil {
							inputObj = parsed
						}
					}
					toolUses = append(toolUses, KiroToolUse{
						ToolUseID: id,
						Name:      name,
						Input:     inputObj,
					})
				}
			}
			reasoning := buildKiroReasoningContent(modelID, msg.ChatAssistantMessage)
			history = append(history, KiroHistoryMessage{
				AssistantResponseMessage: &KiroAssistantResponseMessage{
					Content:          content,
					ToolUses:         toolUses,
					ReasoningContent: reasoning,
				},
			})

		default: // user
			content := extractMessageText(msg)
			images := extractMessageImages(msg)
			var msgCtx *KiroUserInputMessageContext
			if len(pendingToolResults) > 0 {
				msgCtx = &KiroUserInputMessageContext{
					ToolResults: pendingToolResults,
				}
				pendingToolResults = nil
			}
			history = append(history, KiroHistoryMessage{
				UserInputMessage: &KiroUserInputMessage{
					Content:                 content,
					Images:                  images,
					UserInputMessageContext: msgCtx,
					Origin:                  DefaultOrigin,
					ModelID:                 modelID,
				},
			})
		}
	}

	var currentUserMsg KiroUserInputMessage
	if len(pendingToolResults) > 0 {
		// Trailing tool results become the current turn's userInputMessage.
		currentUserMsg = KiroUserInputMessage{
			Content: "",
			UserInputMessageContext: &KiroUserInputMessageContext{
				ToolResults: pendingToolResults,
			},
			Origin:  DefaultOrigin,
			ModelID: modelID,
		}
	} else if len(history) > 0 && history[len(history)-1].UserInputMessage != nil {
		// Pop the last user message as currentMessage.
		currentUserMsg = *history[len(history)-1].UserInputMessage
		history = history[:len(history)-1]
	} else {
		currentUserMsg = KiroUserInputMessage{
			Content: "",
			Origin:  DefaultOrigin,
			ModelID: modelID,
		}
	}

	// Approach B: Synthetic Turn for System Instructions.
	// When client provides a system prompt, keep it as-is without modification.
	// When client does not provide a system prompt, fallback to DefaultSystemPrompt.
	// In both cases, prepend synthetic [userInputMessage, assistantResponseMessage] turns to history.
	effectiveSystemPrompt := strings.TrimSpace(systemPrefix)
	if effectiveSystemPrompt == "" {
		effectiveSystemPrompt = DefaultSystemPrompt
	} else {
		effectiveSystemPrompt = systemPrefix
	}

	syntheticTurn := []KiroHistoryMessage{
		{
			UserInputMessage: &KiroUserInputMessage{
				Content: effectiveSystemPrompt,
				Origin:  DefaultOrigin,
				ModelID: modelID,
			},
		},
		{
			AssistantResponseMessage: &KiroAssistantResponseMessage{
				Content: DefaultSyntheticAssistantResponse,
			},
		},
	}
	history = append(syntheticTurn, history...)

	if len(tools) > 0 {
		if currentUserMsg.UserInputMessageContext == nil {
			currentUserMsg.UserInputMessageContext = &KiroUserInputMessageContext{}
		}
		currentUserMsg.UserInputMessageContext.Tools = tools
	}

	conversationID := generateUUID()
	if ctx != nil {
		if reqID, ok := ctx.Value(schemas.BifrostContextKeyRequestID).(string); ok && strings.TrimSpace(reqID) != "" {
			conversationID = reqID
		}
	}

	additionalFields := buildAdditionalModelRequestFields(modelID, request.Params)

	return &KiroGenerateAssistantResponseRequest{
		ConversationState: KiroConversationState{
			ConversationID:  conversationID,
			History:         history,
			CurrentMessage:  KiroCurrentMessage{UserInputMessage: currentUserMsg},
			ChatTriggerType: "MANUAL",
			AgentTaskType:   "vibe",
		},
		ProfileARN:                   profileARN,
		AdditionalModelRequestFields: additionalFields,
	}, nil
}

func buildAdditionalModelRequestFields(modelID string, params *schemas.ChatParameters) map[string]interface{} {
	if params == nil {
		return nil
	}
	fields := make(map[string]interface{})
	isClaude := strings.HasPrefix(strings.ToLower(modelID), "claude-")

	if params.MaxCompletionTokens != nil && *params.MaxCompletionTokens > 0 {
		if isClaude {
			maxTok := *params.MaxCompletionTokens
			if maxTok < 1024 {
				maxTok = 1024
			}
			fields["max_tokens"] = maxTok
		}
	}

	if params.Reasoning != nil {
		effort := ""
		if params.Reasoning.Effort != nil {
			effort = strings.ToLower(strings.TrimSpace(*params.Reasoning.Effort))
		}
		if isClaude {
			if effort == "none" || effort == "disabled" {
				fields["thinking"] = map[string]interface{}{"type": "disabled"}
			} else if effort != "" {
				fields["thinking"] = map[string]interface{}{"type": "adaptive"}
				fields["output_config"] = map[string]interface{}{"effort": effort}
			}
		} else if effort != "" {
			fields["reasoning"] = map[string]interface{}{"effort": effort}
		}
	}

	if len(fields) == 0 {
		return nil
	}
	return fields
}

// buildKiroReasoningContent maps assistant reasoning history to Kiro's ReasoningContent.
// Claude models require a cryptographic signature on every thinking block; unsigned or
// cross-provider reasoning (e.g. from Gemini/Antigravity) is omitted so the backend
// does not reject the request with ValidationException.
func buildKiroReasoningContent(modelID string, msg *schemas.ChatAssistantMessage) *KiroReasoningContent {
	if msg == nil {
		return nil
	}
	if len(msg.ReasoningDetails) == 0 && (msg.Reasoning == nil || *msg.Reasoning == "") {
		return nil
	}

	isClaude := strings.HasPrefix(strings.ToLower(modelID), "claude-")
	if len(msg.ReasoningDetails) > 0 {
		var textBuf strings.Builder
		var signature string
		for _, detail := range msg.ReasoningDetails {
			if detail.Type != schemas.BifrostReasoningDetailsTypeText {
				continue
			}
			if detail.Text != nil && *detail.Text != "" {
				textBuf.WriteString(*detail.Text)
			}
			if detail.Signature != nil && strings.TrimSpace(*detail.Signature) != "" {
				signature = *detail.Signature
			}
		}
		if signature != "" {
			text := textBuf.String()
			if text == "" && msg.Reasoning != nil {
				text = *msg.Reasoning
			}
			return &KiroReasoningContent{
				ReasoningText: &KiroReasoningText{
					Text:      text,
					Signature: signature,
				},
			}
		}
	}

	if isClaude {
		return nil
	}
	if msg.Reasoning != nil && *msg.Reasoning != "" {
		return &KiroReasoningContent{
			ReasoningText: &KiroReasoningText{
				Text: *msg.Reasoning,
			},
		}
	}
	return nil
}

func extractMessageText(msg schemas.ChatMessage) string {
	if msg.Content == nil {
		return ""
	}
	if msg.Content.ContentStr != nil {
		return *msg.Content.ContentStr
	}
	if len(msg.Content.ContentBlocks) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, block := range msg.Content.ContentBlocks {
		if block.Text != nil && *block.Text != "" {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(*block.Text)
		}
	}
	return sb.String()
}

func extractMessageImages(msg schemas.ChatMessage) []KiroImageBlock {
	if msg.Content == nil || len(msg.Content.ContentBlocks) == 0 {
		return nil
	}
	var images []KiroImageBlock
	for _, block := range msg.Content.ContentBlocks {
		if block.Type != schemas.ChatContentBlockTypeImage || block.ImageURLStruct == nil {
			continue
		}
		rawURL := strings.TrimSpace(block.ImageURLStruct.URL)
		if !strings.HasPrefix(rawURL, "data:") {
			continue
		}
		commaIdx := strings.IndexByte(rawURL, ',')
		if commaIdx < 0 {
			continue
		}
		meta := rawURL[5:commaIdx]
		dataPart := rawURL[commaIdx+1:]
		format := "png"
		if strings.Contains(meta, "image/jpeg") || strings.Contains(meta, "image/jpg") {
			format = "jpeg"
		} else if strings.Contains(meta, "image/gif") {
			format = "gif"
		} else if strings.Contains(meta, "image/webp") {
			format = "webp"
		}
		decoded, err := base64.StdEncoding.DecodeString(dataPart)
		if err != nil {
			continue
		}
		images = append(images, KiroImageBlock{
			Format: format,
			Source: KiroImageSource{Bytes: decoded},
		})
	}
	return images
}

// ChatCompletionStream executes a streaming chat completion request against runtime.us-east-1.kiro.dev.
func (provider *KiroProvider) ChatCompletionStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostChatRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.Kiro, provider.customProviderConfig, schemas.ChatCompletionStreamRequest); err != nil {
		return nil, err
	}
	if request == nil || request.Model == "" {
		return nil, providerUtils.NewBifrostOperationError("model is required", nil)
	}

	creds, bErr := provider.resolveCredentials(ctx, key)
	if bErr != nil {
		return nil, bErr
	}

	stream, err := provider.doChatCompletionStream(ctx, postHookRunner, postHookSpanFinalizer, creds, request)
	if err != nil && isUnauthorizedError(err) && provider.invalidateAccessToken(key) {
		creds, bErr = provider.resolveCredentials(ctx, key)
		if bErr != nil {
			return nil, bErr
		}
		return provider.doChatCompletionStream(ctx, postHookRunner, postHookSpanFinalizer, creds, request)
	}
	return stream, err
}

func (provider *KiroProvider) doChatCompletionStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	creds *kiroTokenEntry,
	request *schemas.BifrostChatRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	kiroReq, convErr := ToKiroChatRequest(ctx, request, creds.ProfileARN)
	if convErr != nil {
		return nil, providerUtils.NewBifrostOperationError(convErr.Error(), convErr)
	}

	jsonBody, err := sonic.Marshal(kiroReq)
	if err != nil {
		return nil, providerUtils.NewBifrostOperationError("failed to marshal kiro request", err)
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	resp.StreamBody = true
	defer fasthttp.ReleaseRequest(req)

	url := provider.networkConfig.BaseURL + providerUtils.GetPathFromContext(ctx, "/")
	req.SetRequestURI(url)
	req.Header.SetMethod(http.MethodPost)
	SetStreamingHeaders(req, creds.AccessToken)
	providerUtils.SetExtraHeaders(ctx, req, provider.networkConfig.ExtraHeaders, nil)
	req.SetBody(jsonBody)

	sendBackRawRequest := providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest)
	sendBackRawResponse := providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse)
	isResponsesToChatCompletionsFallback, _ := ctx.Value(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback).(bool)
	activeRequestType := schemas.ChatCompletionStreamRequest
	if isResponsesToChatCompletionsFallback {
		activeRequestType = schemas.ResponsesStreamRequest
	}

	activeClient := providerUtils.PrepareResponseStreaming(ctx, provider.streamingClient, resp)

	startTime := time.Now()
	doErr := providerUtils.DoStreamingRequest(ctx, activeClient, req, resp)
	latency := time.Since(startTime)
	if doErr != nil {
		defer providerUtils.ReleaseStreamingResponse(ctx, resp)
		if errors.Is(doErr, context.Canceled) {
			return nil, providerUtils.EnrichError(ctx, &schemas.BifrostError{
				IsBifrostError: false,
				Error: &schemas.ErrorField{
					Type:    schemas.Ptr(schemas.RequestCancelled),
					Message: schemas.ErrRequestCancelled,
					Error:   doErr,
				},
			}, jsonBody, nil, sendBackRawRequest, sendBackRawResponse, latency)
		}
		if errors.Is(doErr, fasthttp.ErrTimeout) || errors.Is(doErr, context.DeadlineExceeded) {
			return nil, providerUtils.EnrichError(ctx, providerUtils.NewBifrostTimeoutError(schemas.ErrProviderRequestTimedOut, doErr), jsonBody, nil, sendBackRawRequest, sendBackRawResponse, latency)
		}
		return nil, providerUtils.EnrichError(ctx, providerUtils.NewBifrostUpstreamConnectionError(schemas.ErrProviderDoRequest, doErr), jsonBody, nil, sendBackRawRequest, sendBackRawResponse, latency)
	}

	respHeaders := providerUtils.ExtractProviderResponseHeaders(resp)
	ctx.SetValue(schemas.BifrostContextKeyProviderResponseHeaders, respHeaders)

	if resp.StatusCode() != fasthttp.StatusOK {
		defer providerUtils.ReleaseStreamingResponse(ctx, resp)
		providerUtils.MaterializeStreamErrorBody(ctx, resp)
		parsedErr := ParseKiroError(resp, activeRequestType, request.Model)
		errBody := append([]byte(nil), resp.Body()...)
		return nil, providerUtils.EnrichError(ctx, parsedErr, jsonBody, errBody, sendBackRawRequest, sendBackRawResponse, latency)
	}

	responseChan := make(chan *schemas.BifrostStreamChunk, schemas.DefaultStreamBufferSize)

	go func() {
		defer providerUtils.EnsureStreamFinalizerCalled(ctx, postHookSpanFinalizer)
		defer func() {
			if ctx.Err() == context.Canceled {
				providerUtils.HandleStreamCancellation(ctx, postHookRunner, responseChan, provider.logger, postHookSpanFinalizer, jsonBody)
			} else if ctx.Err() == context.DeadlineExceeded {
				providerUtils.HandleStreamTimeout(ctx, postHookRunner, responseChan, provider.logger, postHookSpanFinalizer, jsonBody)
			}
			providerUtils.CloseStream(ctx, responseChan)
		}()
		defer providerUtils.RecoverStreamPanic(ctx, postHookRunner, responseChan, provider.logger, postHookSpanFinalizer)
		defer providerUtils.ReleaseStreamingResponse(ctx, resp)

		reader, releaseGzip := providerUtils.DecompressStreamBody(resp)
		defer releaseGzip()

		reader, stopIdleTimeout := providerUtils.NewIdleTimeoutReader(reader, resp.BodyStream(), providerUtils.GetStreamIdleTimeout(ctx), ctx)
		defer stopIdleTimeout()

		stopCancellation := providerUtils.SetupStreamCancellation(ctx, resp.BodyStream(), provider.logger)
		defer stopCancellation()

		decoder := eventstream.NewDecoder()
		payloadBuf := make([]byte, 0, 64*1024)

		streamID := "chatcmpl-" + uuid.New().String()
		chunkIndex := 0
		lastChunkTime := startTime
		var finishReason *string
		var streamUsage *schemas.BifrostLLMUsage
		trackedUsage := &schemas.BifrostLLMUsage{}
		ctx.SetValue(schemas.BifrostContextKeyStreamAccumulatedUsage, trackedUsage)

		toolIndices := make(map[string]uint16)
		var nextToolIndex uint16
		sawToolUse := false
		var rawPayloads []string

		var responsesStreamState *schemas.ChatToResponsesStreamState
		if isResponsesToChatCompletionsFallback {
			responsesStreamState = schemas.AcquireChatToResponsesStreamState()
			defer schemas.ReleaseChatToResponsesStreamState(responsesStreamState)
		}

		emitStreamChunk := func(chunkResp *schemas.BifrostChatResponse, isFinal bool) bool {
			if chunkResp == nil {
				return true
			}
			if !isResponsesToChatCompletionsFallback {
				chunkResp.ExtraFields.Provider = schemas.Kiro
				chunkResp.ExtraFields.RequestType = schemas.ChatCompletionStreamRequest
				if respHeaders != nil {
					chunkResp.ExtraFields.ProviderResponseHeaders = respHeaders
				}
				if isFinal {
					chunkResp.ExtraFields.Latency = time.Since(startTime).Milliseconds()
					if sendBackRawRequest {
						providerUtils.ParseAndSetRawRequest(&chunkResp.ExtraFields, jsonBody)
					}
					if sendBackRawResponse && len(rawPayloads) > 0 {
						chunkResp.ExtraFields.RawResponse = strings.Join(rawPayloads, "\n\n")
						rawPayloads = nil
					}
					ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
				} else {
					chunkResp.ExtraFields.ChunkIndex = chunkIndex
					chunkResp.ExtraFields.Latency = time.Since(lastChunkTime).Milliseconds()
					if sendBackRawResponse && len(rawPayloads) > 0 {
						chunkResp.ExtraFields.RawResponse = strings.Join(rawPayloads, "\n\n")
						rawPayloads = nil
					}
					lastChunkTime = time.Now()
					chunkIndex++
				}
				providerUtils.ProcessAndSendResponse(ctx, postHookRunner, providerUtils.GetBifrostResponseForStreamResponse(nil, chunkResp, nil, nil, nil, nil), responseChan, postHookSpanFinalizer)
				return true
			}

			if isFinal && !responsesStreamState.HasEmittedCreated &&
				len(chunkResp.Choices) > 0 &&
				chunkResp.Choices[0].ChatStreamResponseChoice != nil &&
				chunkResp.Choices[0].ChatStreamResponseChoice.Delta != nil &&
				chunkResp.Choices[0].ChatStreamResponseChoice.Delta.Role == nil {
				chunkResp.Choices[0].ChatStreamResponseChoice.Delta.Role = schemas.Ptr(string(schemas.ChatMessageRoleAssistant))
			}

			chunkResp.ExtraFields.Provider = schemas.Kiro
			chunkResp.ExtraFields.RequestType = schemas.ResponsesStreamRequest
			convStart := time.Now()
			spreadResponses := chunkResp.ToBifrostResponsesStreamResponse(responsesStreamState)
			schemas.AddStreamConvert(ctx, time.Since(convStart))
			if len(spreadResponses) == 0 {
				return true
			}

			rawIdx := providerUtils.ResponsesStreamRawIndex(spreadResponses, 0)
			lastValidIdx := -1
			if isFinal {
				for i := len(spreadResponses) - 1; i >= 0; i-- {
					if spreadResponses[i] != nil {
						lastValidIdx = i
						break
					}
				}
			}

			for i, sr := range spreadResponses {
				if sr == nil {
					continue
				}
				if sr.Type == schemas.ResponsesStreamResponseTypeError {
					errOut := &schemas.BifrostError{
						Type:           schemas.Ptr(string(schemas.ResponsesStreamResponseTypeError)),
						IsBifrostError: false,
						Error:          &schemas.ErrorField{},
						ExtraFields: schemas.BifrostErrorExtraFields{
							Provider:    schemas.Kiro,
							RequestType: activeRequestType,
						},
					}
					if sr.Message != nil {
						errOut.Error.Message = *sr.Message
					}
					if sr.Param != nil {
						errOut.Error.Param = *sr.Param
					}
					if sr.Code != nil {
						errOut.Error.Code = sr.Code
					}
					ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
					providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, providerUtils.EnrichError(ctx, errOut, jsonBody, nil, sendBackRawRequest, sendBackRawResponse, time.Since(startTime)), responseChan, provider.logger, postHookSpanFinalizer)
					return false
				}

				sr.ExtraFields.Provider = schemas.Kiro
				sr.ExtraFields.RequestType = schemas.ResponsesStreamRequest
				sr.ExtraFields.ConvertedRequestType = schemas.ChatCompletionRequest
				sr.ExtraFields.ChunkIndex = sr.SequenceNumber
				if respHeaders != nil {
					sr.ExtraFields.ProviderResponseHeaders = respHeaders
				}

				if isFinal && i == lastValidIdx {
					sr.ExtraFields.Latency = time.Since(startTime).Milliseconds()
					if sendBackRawRequest {
						providerUtils.ParseAndSetRawRequest(&sr.ExtraFields, jsonBody)
					}
					if sendBackRawResponse && len(rawPayloads) > 0 {
						sr.ExtraFields.RawResponse = strings.Join(rawPayloads, "\n\n")
						rawPayloads = nil
					}
					ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
				} else {
					sr.ExtraFields.Latency = time.Since(lastChunkTime).Milliseconds()
					lastChunkTime = time.Now()
					if !isFinal && sendBackRawResponse && i == rawIdx && len(rawPayloads) > 0 {
						sr.ExtraFields.RawResponse = strings.Join(rawPayloads, "\n\n")
						rawPayloads = nil
					}
				}
				providerUtils.ProcessAndSendResponse(ctx, postHookRunner, providerUtils.GetBifrostResponseForStreamResponse(nil, nil, sr, nil, nil, nil), responseChan, postHookSpanFinalizer)
			}

			if !isFinal {
				chunkIndex++
			}
			return true
		}

		updateDimensions := func(key, val string) {
			dims, _ := ctx.Value(schemas.BifrostContextKeyDimensions).(map[string]string)
			newDims := make(map[string]string, len(dims)+1)
			for k, v := range dims {
				newDims[k] = v
			}
			newDims[key] = val
			ctx.SetValue(schemas.BifrostContextKeyDimensions, newDims)
		}

		for {
			if ctx.Err() != nil {
				return
			}

			msg, err := decoder.Decode(reader, payloadBuf)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if err == io.EOF {
					break
				}
				ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
				providerUtils.ProcessAndSendError(ctx, postHookRunner, err, responseChan, provider.logger, postHookSpanFinalizer)
				return
			}

			if msgTypeHeader := msg.Headers.Get(":message-type"); msgTypeHeader != nil && msgTypeHeader.String() != "event" {
				excType := msgTypeHeader.String()
				if excHeader := msg.Headers.Get(":exception-type"); excHeader != nil && excHeader.String() != "" {
					excType = excHeader.String()
				}
				ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
				streamErr := ParseKiroEventStreamException(excType, msg.Payload, activeRequestType, request.Model)
				providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, providerUtils.EnrichError(ctx, streamErr, jsonBody, msg.Payload, sendBackRawRequest, sendBackRawResponse, time.Since(startTime)), responseChan, provider.logger, postHookSpanFinalizer)
				return
			}

			eventType := ""
			if etHeader := msg.Headers.Get(":event-type"); etHeader != nil {
				eventType = etHeader.String()
			}

			if len(msg.Payload) == 0 {
				continue
			}

			switch eventType {
			case "initial-response":
				var initEvt KiroInitialResponseEvent
				if err := sonic.Unmarshal(msg.Payload, &initEvt); err == nil && strings.TrimSpace(initEvt.ConversationID) != "" {
					streamID = initEvt.ConversationID
				}
				if sendBackRawResponse {
					rawPayloads = append(rawPayloads, formatEventStreamFrame(&msg))
				}

			case "assistantResponseEvent":
				var evt KiroAssistantResponseEvent
				if err := sonic.Unmarshal(msg.Payload, &evt); err != nil {
					continue
				}
				if evt.Content == "" {
					continue
				}
				content := evt.Content
				chunkResp := providerUtils.CreateBifrostChatCompletionChunkResponse(streamID, nil, nil, chunkIndex, request.Model, int(startTime.Unix()))
				chunkResp.Choices[0].ChatStreamResponseChoice.Delta.Role = schemas.Ptr(string(schemas.ChatMessageRoleAssistant))
				chunkResp.Choices[0].ChatStreamResponseChoice.Delta.Content = &content
				if sendBackRawResponse {
					rawPayloads = append(rawPayloads, formatEventStreamFrame(&msg))
				}
				if !emitStreamChunk(chunkResp, false) {
					return
				}

			case "reasoningContentEvent":
				var evt KiroReasoningContentEvent
				if err := sonic.Unmarshal(msg.Payload, &evt); err != nil {
					continue
				}
				if evt.Text == "" && evt.Signature == "" {
					continue
				}
				chunkResp := providerUtils.CreateBifrostChatCompletionChunkResponse(streamID, nil, nil, chunkIndex, request.Model, int(startTime.Unix()))
				chunkResp.Choices[0].ChatStreamResponseChoice.Delta.Role = schemas.Ptr(string(schemas.ChatMessageRoleAssistant))
				detail := schemas.ChatReasoningDetails{
					Index: 0,
					Type:  schemas.BifrostReasoningDetailsTypeText,
				}
				if evt.Text != "" {
					reasoning := evt.Text
					chunkResp.Choices[0].ChatStreamResponseChoice.Delta.Reasoning = &reasoning
					detail.Text = &reasoning
				}
				if evt.Signature != "" {
					sig := evt.Signature
					detail.Signature = &sig
				}
				chunkResp.Choices[0].ChatStreamResponseChoice.Delta.ReasoningDetails = []schemas.ChatReasoningDetails{detail}
				if sendBackRawResponse {
					rawPayloads = append(rawPayloads, formatEventStreamFrame(&msg))
				}
				if !emitStreamChunk(chunkResp, false) {
					return
				}

			case "toolUseEvent":
				var evt KiroToolUseEvent
				if err := sonic.Unmarshal(msg.Payload, &evt); err != nil {
					continue
				}
				sawToolUse = true
				toolKey := evt.ToolUseID
				if toolKey == "" {
					toolKey = evt.Name
				}
				idx, exists := toolIndices[toolKey]
				if !exists {
					idx = nextToolIndex
					toolIndices[toolKey] = idx
					nextToolIndex++
				}

				argsDelta := extractToolInputDelta(evt.Input)
				tc := schemas.ChatAssistantMessageToolCall{
					Index: idx,
					Type:  schemas.Ptr("function"),
					Function: schemas.ChatAssistantMessageToolCallFunction{
						Arguments: argsDelta,
					},
				}
				if evt.ToolUseID != "" {
					id := evt.ToolUseID
					tc.ID = &id
				}
				if evt.Name != "" {
					name := evt.Name
					tc.Function.Name = &name
				}

				chunkResp := providerUtils.CreateBifrostChatCompletionChunkResponse(streamID, nil, nil, chunkIndex, request.Model, int(startTime.Unix()))
				chunkResp.Choices[0].ChatStreamResponseChoice.Delta.Role = schemas.Ptr(string(schemas.ChatMessageRoleAssistant))
				chunkResp.Choices[0].ChatStreamResponseChoice.Delta.ToolCalls = []schemas.ChatAssistantMessageToolCall{tc}
				if sendBackRawResponse {
					rawPayloads = append(rawPayloads, formatEventStreamFrame(&msg))
				}
				if !emitStreamChunk(chunkResp, false) {
					return
				}

			case "metadataEvent", "messageMetadataEvent":
				var evt KiroMetadataEvent
				if err := sonic.Unmarshal(msg.Payload, &evt); err == nil {
					if evt.StopReason != "" {
						mapped := mapKiroStopReason(evt.StopReason)
						finishReason = &mapped
					}
					if evt.TokenUsage != nil {
						promptTokens := evt.TokenUsage.UncachedInputTokens + evt.TokenUsage.CacheReadInputTokens + evt.TokenUsage.CacheWriteInputTokens
						completionTokens := evt.TokenUsage.OutputTokens
						totalTokens := evt.TokenUsage.TotalTokens
						if totalTokens == 0 {
							totalTokens = promptTokens + completionTokens
						}
						trackedUsage.PromptTokens = promptTokens
						trackedUsage.CompletionTokens = completionTokens
						trackedUsage.TotalTokens = totalTokens
						if evt.TokenUsage.CacheReadInputTokens > 0 || evt.TokenUsage.CacheWriteInputTokens > 0 {
							trackedUsage.PromptTokensDetails = &schemas.ChatPromptTokensDetails{
								CachedReadTokens:  evt.TokenUsage.CacheReadInputTokens,
								CachedWriteTokens: evt.TokenUsage.CacheWriteInputTokens,
							}
						}
						streamUsage = trackedUsage
						updateDimensions("kiro_prompt_tokens", fmt.Sprintf("%d", promptTokens))
						updateDimensions("kiro_completion_tokens", fmt.Sprintf("%d", completionTokens))
						updateDimensions("kiro_total_tokens", fmt.Sprintf("%d", totalTokens))
					}
				}
				if sendBackRawResponse {
					rawPayloads = append(rawPayloads, formatEventStreamFrame(&msg))
				}

			case "contextUsageEvent":
				var evt KiroContextUsageEvent
				if err := sonic.Unmarshal(msg.Payload, &evt); err == nil {
					updateDimensions("kiro_context_usage_(%)", fmt.Sprintf("%.2f", evt.ContextUsagePercentage))
				}
				if sendBackRawResponse {
					rawPayloads = append(rawPayloads, formatEventStreamFrame(&msg))
				}

			case "meteringEvent":
				var evt KiroMeteringEvent
				if err := sonic.Unmarshal(msg.Payload, &evt); err == nil {
					if trackedUsage.Cost == nil {
						trackedUsage.Cost = &schemas.BifrostCost{}
					}
					trackedUsage.Cost.TotalCost = evt.Usage
					streamUsage = trackedUsage

					updateDimensions("kiro_credits_usage", strconv.FormatFloat(evt.Usage, 'f', -1, 64))
				}
				if sendBackRawResponse {
					rawPayloads = append(rawPayloads, formatEventStreamFrame(&msg))
				}

			case "invalidStateEvent":
				ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
				streamErr := ParseKiroEventStreamException("InvalidStateEvent", msg.Payload, activeRequestType, request.Model)
				providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, providerUtils.EnrichError(ctx, streamErr, jsonBody, msg.Payload, sendBackRawRequest, sendBackRawResponse, time.Since(startTime)), responseChan, provider.logger, postHookSpanFinalizer)
				return

			default:
				if sendBackRawResponse {
					rawPayloads = append(rawPayloads, formatEventStreamFrame(&msg))
				}
			}
		}

		if finishReason == nil {
			if sawToolUse {
				finishReason = schemas.Ptr("tool_calls")
			} else {
				finishReason = schemas.Ptr("stop")
			}
		}

		if streamUsage == nil && trackedUsage != nil && (trackedUsage.Cost != nil || trackedUsage.TotalTokens > 0) {
			streamUsage = trackedUsage
		}

		finalChunk := providerUtils.CreateBifrostChatCompletionChunkResponse(streamID, streamUsage, finishReason, chunkIndex, request.Model, int(startTime.Unix()))
		emitStreamChunk(finalChunk, true)
	}()

	return responseChan, nil
}

func extractToolInputDelta(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if err := sonic.Unmarshal(raw, &s); err == nil {
			return s
		}
	}
	return string(raw)
}

func mapKiroStopReason(reason string) string {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "END_TURN":
		return "stop"
	case "TOOL_USE":
		return "tool_calls"
	case "MAX_TOKENS":
		return "length"
	case "CONTENT_FILTERED", "GUARDRAIL_INTERVENED":
		return "content_filter"
	default:
		return strings.ToLower(strings.TrimSpace(reason))
	}
}

// ChatCompletion executes a unary chat completion request by accumulating Kiro's EventStream response.
func (provider *KiroProvider) ChatCompletion(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostChatRequest,
) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.Kiro, provider.customProviderConfig, schemas.ChatCompletionRequest); err != nil {
		return nil, err
	}
	if request == nil || request.Model == "" {
		return nil, providerUtils.NewBifrostOperationError("model is required", nil)
	}

	captureReq := providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest)
	captureResp := providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse)
	rawCapture, postHookRunner := providerUtils.NewUnaryRawCaptureHook(captureReq, captureResp)

	streamChan, bErr := provider.ChatCompletionStream(ctx, postHookRunner, nil, key, request)
	if bErr != nil {
		return nil, rawCapture.ApplyToError(bErr)
	}

	accumulatedResp := &schemas.BifrostChatResponse{
		ID:      "chatcmpl-" + uuid.New().String(),
		Object:  "chat.completion",
		Created: int(time.Now().Unix()),
		Model:   request.Model,
		Choices: []schemas.BifrostResponseChoice{
			{
				Index: 0,
				ChatNonStreamResponseChoice: &schemas.ChatNonStreamResponseChoice{
					Message: &schemas.ChatMessage{
						Role:    schemas.ChatMessageRoleAssistant,
						Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("")},
					},
				},
			},
		},
	}

	var (
		contentBuilder   strings.Builder
		reasoningBuilder strings.Builder
		extraFields      schemas.BifrostResponseExtraFields
		rawRequest       any
		rawFrames        []string
	)
	type toolAcc struct {
		call schemas.ChatAssistantMessageToolCall
		args strings.Builder
	}
	var toolOrder []uint16
	toolMap := make(map[uint16]*toolAcc)

	for chunk := range streamChan {
		if chunk == nil {
			continue
		}
		if chunk.BifrostError != nil {
			return nil, rawCapture.ApplyToError(chunk.BifrostError)
		}
		if chunk.BifrostChatResponse == nil {
			continue
		}
		cr := chunk.BifrostChatResponse
		extraFields.Latency = cr.ExtraFields.Latency
		if cr.ExtraFields.ProviderResponseHeaders != nil {
			extraFields.ProviderResponseHeaders = cr.ExtraFields.ProviderResponseHeaders
		}
		if cr.ExtraFields.RawRequest != nil && rawRequest == nil {
			rawRequest = cr.ExtraFields.RawRequest
		}
		if cr.ExtraFields.RawResponse != nil {
			rawFrames = providerUtils.CollectRawFrame(cr.ExtraFields.RawResponse, rawFrames)
		}
		if cr.ID != "" {
			accumulatedResp.ID = cr.ID
		}
		if cr.Model != "" {
			accumulatedResp.Model = cr.Model
		}
		if cr.Usage != nil {
			accumulatedResp.Usage = cr.Usage
		}
		for _, ch := range cr.Choices {
			if ch.FinishReason != nil && *ch.FinishReason != "" {
				accumulatedResp.Choices[0].FinishReason = ch.FinishReason
			}
			if ch.ChatStreamResponseChoice == nil || ch.ChatStreamResponseChoice.Delta == nil {
				continue
			}
			delta := ch.ChatStreamResponseChoice.Delta
			if delta.Content != nil {
				contentBuilder.WriteString(*delta.Content)
			}
			if delta.Reasoning != nil {
				reasoningBuilder.WriteString(*delta.Reasoning)
			}
			for _, tc := range delta.ToolCalls {
				acc, exists := toolMap[tc.Index]
				if !exists {
					acc = &toolAcc{call: tc}
					toolMap[tc.Index] = acc
					toolOrder = append(toolOrder, tc.Index)
				} else {
					if tc.ID != nil && *tc.ID != "" {
						acc.call.ID = tc.ID
					}
					if tc.Function.Name != nil && *tc.Function.Name != "" {
						acc.call.Function.Name = tc.Function.Name
					}
				}
				acc.args.WriteString(tc.Function.Arguments)
			}
		}
	}

	finalContent := contentBuilder.String()
	accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.Content = &schemas.ChatMessageContent{
		ContentStr: &finalContent,
	}

	if reasoningBuilder.Len() > 0 {
		reasoningStr := reasoningBuilder.String()
		accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage = &schemas.ChatAssistantMessage{
			Reasoning: &reasoningStr,
		}
	}

	if len(toolOrder) > 0 {
		if accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage == nil {
			accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage = &schemas.ChatAssistantMessage{}
		}
		calls := make([]schemas.ChatAssistantMessageToolCall, 0, len(toolOrder))
		for _, idx := range toolOrder {
			acc := toolMap[idx]
			acc.call.Function.Arguments = acc.args.String()
			calls = append(calls, acc.call)
		}
		accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage.ToolCalls = calls
		if accumulatedResp.Choices[0].FinishReason == nil {
			accumulatedResp.Choices[0].FinishReason = schemas.Ptr("tool_calls")
		}
	} else if accumulatedResp.Choices[0].FinishReason == nil {
		accumulatedResp.Choices[0].FinishReason = schemas.Ptr("stop")
	}

	extraFields.Provider = schemas.Kiro
	extraFields.RequestType = schemas.ChatCompletionRequest
	providerUtils.AttachAccumulatedRaw(&extraFields, rawRequest, rawFrames)
	rawCapture.ApplyToResponse(&extraFields)
	accumulatedResp.ExtraFields = extraFields

	return accumulatedResp, nil
}

// Responses executes a Responses API request by translating to ChatCompletion.
func (provider *KiroProvider) Responses(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostResponsesRequest,
) (*schemas.BifrostResponsesResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.Kiro, provider.customProviderConfig, schemas.ResponsesRequest); err != nil {
		return nil, err
	}
	chatResponse, err := provider.ChatCompletion(ctx, key, request.ToChatRequest())
	if err != nil {
		return nil, err
	}
	return chatResponse.ToBifrostResponsesResponse(), nil
}

// ResponsesStream executes a streaming Responses API request by translating to ChatCompletionStream.
func (provider *KiroProvider) ResponsesStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostResponsesRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.Kiro, provider.customProviderConfig, schemas.ResponsesStreamRequest); err != nil {
		return nil, err
	}
	prevFallback, hadPrevFallback := ctx.Value(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback).(bool)
	ctx.SetValue(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback, true)
	stream, err := provider.ChatCompletionStream(ctx, postHookRunner, postHookSpanFinalizer, key, request.ToChatRequest())
	if err != nil {
		if hadPrevFallback {
			ctx.SetValue(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback, prevFallback)
		} else {
			ctx.ClearValue(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback)
		}
		return nil, err
	}
	return stream, nil
}

func formatEventStreamFrame(msg *eventstream.Message) string {
	if msg == nil {
		return ""
	}
	var sb strings.Builder
	for _, h := range msg.Headers {
		sb.WriteString(h.Name)
		sb.WriteString(": ")
		sb.WriteString(h.Value.String())
		sb.WriteByte('\n')
	}
	sb.Write(msg.Payload)
	return sb.String()
}
