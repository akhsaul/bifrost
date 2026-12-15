package geminiweb

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/gemini"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/prompt"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/toolbridge"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

// GeminiWebProvider implements schemas.Provider directly against Gemini Web
// using browserless Chrome uTLS + HTTP/2 and Google session cookies.
type GeminiWebProvider struct {
	logger               schemas.Logger
	customProviderConfig *schemas.CustomProviderConfig
	networkConfig        schemas.NetworkConfig
	manager              *accountManager
	sendBackRawRequest   bool
	sendBackRawResponse  bool
}

// NewGeminiWebProvider creates and initializes a new GeminiWebProvider instance.
func NewGeminiWebProvider(config *schemas.ProviderConfig, logger schemas.Logger) (*GeminiWebProvider, error) {
	if config == nil {
		config = &schemas.ProviderConfig{}
	}
	return &GeminiWebProvider{
		logger:               logger,
		customProviderConfig: config.CustomProviderConfig,
		networkConfig:        config.NetworkConfig,
		manager:              newAccountManager(config.ProxyConfig, logger),
		sendBackRawRequest:   config.SendBackRawRequest,
		sendBackRawResponse:  config.SendBackRawResponse,
	}, nil
}

// GetProviderKey returns the ModelProvider identifier.
func (provider *GeminiWebProvider) GetProviderKey() schemas.ModelProvider {
	return schemas.GeminiWeb
}

// ListModels dynamically fetches the live Gemini Web model catalog across configured keys.
func (provider *GeminiWebProvider) ListModels(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostListModelsRequest,
) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.GeminiWeb, provider.customProviderConfig, schemas.ListModelsRequest); err != nil {
		return nil, err
	}
	return providerUtils.HandleMultipleListModelsRequests(ctx, keys, request, provider.listModelsByKey)
}

func (provider *GeminiWebProvider) listModelsByKey(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostListModelsRequest,
) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	startTime := time.Now()
	client, err := provider.manager.getClient(key)
	if err != nil {
		return nil, toBifrostError(err, schemas.ListModelsRequest, "")
	}
	res, err := client.AvailableModels(ctx, false)
	if err != nil {
		return nil, toBifrostError(err, schemas.ListModelsRequest, "")
	}

	models := make([]schemas.Model, 0, len(res.Models))
	for _, m := range res.Models {
		limits, _ := gemini.ResolveModelLimits(m, 1048576, 65536)
		name := m.DisplayName
		if name == "" {
			name = m.ModelName
		}
		desc := m.Description
		ctxLen := limits.ContextWindow
		maxOut := limits.MaxOutput
		models = append(models, schemas.Model{
			ID:            string(schemas.GeminiWeb) + "/" + m.ModelName,
			Name:          schemas.Ptr(name),
			Description:   schemas.Ptr(desc),
			OwnedBy:       schemas.Ptr("google"),
			ContextLength: &ctxLen,
			MaxOutputTokens: &maxOut,
		})
	}

	return &schemas.BifrostListModelsResponse{
		Data: models,
		ExtraFields: schemas.BifrostResponseExtraFields{
			RequestType: schemas.ListModelsRequest,
			Provider:    schemas.GeminiWeb,
			Latency:     time.Since(startTime).Milliseconds(),
		},
	}, nil
}

// ChatCompletionStream executes a streaming chat completion against Gemini Web,
// supporting vision inputs, multi-turn history offloading, reasoning effort,
// prompt-based tool calling, and Google Search grounding citations.
func (provider *GeminiWebProvider) ChatCompletionStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostChatRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.GeminiWeb, provider.customProviderConfig, schemas.ChatCompletionStreamRequest); err != nil {
		return nil, err
	}
	if request == nil {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     schemas.Ptr(http.StatusBadRequest),
			Error:          &schemas.ErrorField{Message: "chat request is nil"},
		}
	}

	captureReq := providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest)
	captureResp := providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse)

	isResponsesFallback := false
	if fallback, ok := ctx.Value(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback).(bool); ok && fallback {
		isResponsesFallback = true
	}
	errReqType := schemas.ChatCompletionStreamRequest
	if isResponsesFallback {
		errReqType = schemas.ResponsesStreamRequest
	}

	var rawReqSnapshot map[string]any
	if captureReq {
		rawReqSnapshot = map[string]any{
			"model": request.Model,
		}
	}
	attachRawToErr := func(bErr *schemas.BifrostError, rawResp string) *schemas.BifrostError {
		if bErr == nil {
			return nil
		}
		if captureReq && rawReqSnapshot != nil && bErr.ExtraFields.RawRequest == nil {
			bErr.ExtraFields.RawRequest = rawReqSnapshot
		}
		if captureResp && rawResp != "" && bErr.ExtraFields.RawResponse == nil {
			bErr.ExtraFields.RawResponse = rawResp
		}
		return bErr
	}

	client, err := provider.manager.getClient(key)
	if err != nil {
		return nil, attachRawToErr(toBifrostError(err, errReqType, request.Model), "")
	}
	modelInfo, err := provider.manager.resolveModel(ctx, client, request.Model)
	if err != nil {
		return nil, attachRawToErr(toBifrostError(err, errReqType, request.Model), "")
	}

	rawMsgs := toRawMessages(request.Input)
	toolsRaw, toolChoiceRaw := toRawTools(request.Params)
	hasTools := toolsRaw != nil

	fullPrompt, overflowParts, _, err := prompt.FlattenMessagesWithStats(rawMsgs, toolsRaw, toolChoiceRaw, prompt.FlattenOptions{
		MaxPromptChars:  defaultMaxPromptChars,
		MaxOldToolChars: defaultMaxOldToolChars,
		AllowOverflow:   true,
	})
	if err != nil {
		return nil, attachRawToErr(toBifrostError(err, errReqType, request.Model), "")
	}
	imageParts := prompt.ExtractImageParts(rawMsgs)
	attachments := make([]prompt.AttachmentPart, 0, len(overflowParts)+len(imageParts))
	attachments = append(attachments, overflowParts...)
	attachments = append(attachments, imageParts...)

	effort := resolveThinkingEffort(request.Model, request.Params)
	thinkLvl := gemini.ThinkingLevelForModel(effort, *modelInfo, "medium")
	effectiveEffort := effort
	if effectiveEffort == "" {
		if name, ok := gemini.ThinkingLevelName(thinkLvl); ok {
			effectiveEffort = name
		}
	}

	temporaryChat := key.GeminiWebKeyConfig != nil && key.GeminiWebKeyConfig.Temporary
	if captureReq {
		rawReqSnapshot = map[string]any{
			"model":          request.Model,
			"resolved_model": modelInfo.ModelName,
			"model_id":       modelInfo.ModelID,
			"thinking_level": thinkLvl,
			"effort":         effectiveEffort,
			"temporary":      temporaryChat,
			"has_tools":      hasTools,
			"prompt":         fullPrompt,
		}
	}

	uploadedFiles := make([]gemini.UploadedFile, 0, len(attachments))
	for _, part := range attachments {
		uf, upErr := client.UploadFile(ctx, part.Data, part.Filename, part.ContentType)
		if upErr != nil {
			return nil, attachRawToErr(toBifrostError(fmt.Errorf("failed to upload attachment %s: %w", part.Filename, upErr), errReqType, request.Model), "")
		}
		uploadedFiles = append(uploadedFiles, uf)
	}

	if captureReq {
		attachNames := make([]string, 0, len(uploadedFiles))
		for _, uf := range uploadedFiles {
			attachNames = append(attachNames, uf.Filename)
		}
		rawReqSnapshot["attachments"] = attachNames
	}

	noFrameTimeout := noFrameTimeoutForPayload(*modelInfo, effectiveEffort, len(fullPrompt), len(uploadedFiles))
	var stallTimeout time.Duration
	if provider.networkConfig.StreamIdleTimeoutInSeconds > 0 {
		configuredIdle := time.Duration(provider.networkConfig.StreamIdleTimeoutInSeconds) * time.Second
		stallTimeout = configuredIdle
		if configuredIdle > noFrameTimeout {
			noFrameTimeout = configuredIdle
		}
	}

	opts := gemini.StreamOptions{
		Model:           modelInfo,
		ThinkingLevel:   thinkLvl,
		Temporary:       temporaryChat,
		Language:        "en",
		HasTools:        hasTools,
		Files:           uploadedFiles,
		ProtocolMode:    "web",
		PersonalContext: "off",
		NoFrameTimeout:  noFrameTimeout,
		StallTimeout:    stallTimeout,
		CaptureRawBody:  captureResp,
	}

	var responsesStreamState *schemas.ChatToResponsesStreamState
	if isResponsesFallback {
		responsesStreamState = schemas.AcquireChatToResponsesStreamState()
	}

	responseChan := make(chan *schemas.BifrostStreamChunk, schemas.DefaultStreamBufferSize)
	cmplID := "chatcmpl-" + uuid.New().String()
	startTime := time.Now()
	modelName := modelInfo.ModelName

	go func() {
		defer close(responseChan)
		defer func() {
			if responsesStreamState != nil {
				schemas.ReleaseChatToResponsesStreamState(responsesStreamState)
			}
			if postHookSpanFinalizer != nil {
				postHookSpanFinalizer(ctx)
			}
		}()

		var (
			chunkIndex    int
			lastChunkTime = startTime
			selected      bool
			candidateID   string
			done          bool
			sentText      string
			sentThought   string
			finalText     string
			finalThought  string
			rawRespBody   string
			sources       []gemini.GroundingSource
		)

		emitChatChunk := func(chunkResp *schemas.BifrostChatResponse, isFinal bool) {
			if isResponsesFallback {
				chunkResp.ExtraFields.Provider = schemas.GeminiWeb
				chunkResp.ExtraFields.RequestType = schemas.ResponsesStreamRequest
				chunkResp.ExtraFields.OriginalModelRequested = request.Model
				chunkResp.ExtraFields.ResolvedModelUsed = modelName
				chunkIndex++
				spreadResponses := chunkResp.ToBifrostResponsesStreamResponse(responsesStreamState)
				for _, resp := range spreadResponses {
					if resp == nil {
						continue
					}
					resp.ExtraFields.Provider = schemas.GeminiWeb
					resp.ExtraFields.RequestType = schemas.ResponsesStreamRequest
					resp.ExtraFields.ConvertedRequestType = schemas.ChatCompletionRequest
					resp.ExtraFields.OriginalModelRequested = request.Model
					resp.ExtraFields.ResolvedModelUsed = modelName
					resp.ExtraFields.ChunkIndex = resp.SequenceNumber
					if isFinal && (resp.Type == schemas.ResponsesStreamResponseTypeCompleted || resp.Type == schemas.ResponsesStreamResponseTypeIncomplete) {
						if captureReq && rawReqSnapshot != nil {
							resp.ExtraFields.RawRequest = rawReqSnapshot
						}
						if captureResp && rawRespBody != "" {
							resp.ExtraFields.RawResponse = rawRespBody
						}
						resp.ExtraFields.Latency = time.Since(startTime).Milliseconds()
						ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
					} else {
						resp.ExtraFields.Latency = time.Since(lastChunkTime).Milliseconds()
						lastChunkTime = time.Now()
					}
					providerUtils.ProcessAndSendResponse(
						ctx,
						postHookRunner,
						providerUtils.GetBifrostResponseForStreamResponse(nil, nil, resp, nil, nil, nil),
						responseChan,
						postHookSpanFinalizer,
					)
				}
				return
			}

			chunkResp.ExtraFields.Provider = schemas.GeminiWeb
			chunkResp.ExtraFields.RequestType = schemas.ChatCompletionStreamRequest
			chunkResp.ExtraFields.OriginalModelRequested = request.Model
			chunkResp.ExtraFields.ResolvedModelUsed = modelName
			chunkResp.ExtraFields.ChunkIndex = chunkIndex
			if isFinal {
				if captureReq && rawReqSnapshot != nil {
					chunkResp.ExtraFields.RawRequest = rawReqSnapshot
				}
				if captureResp && rawRespBody != "" {
					chunkResp.ExtraFields.RawResponse = rawRespBody
				}
				chunkResp.ExtraFields.Latency = time.Since(startTime).Milliseconds()
				ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
			} else {
				chunkResp.ExtraFields.Latency = time.Since(lastChunkTime).Milliseconds()
				lastChunkTime = time.Now()
			}
			chunkIndex++
			providerUtils.ProcessAndSendResponse(
				ctx,
				postHookRunner,
				providerUtils.GetBifrostResponseForStreamResponse(nil, chunkResp, nil, nil, nil, nil),
				responseChan,
				postHookSpanFinalizer,
			)
		}

		emitDelta := func(contentDelta, reasoningDelta string, toolCalls []schemas.ChatAssistantMessageToolCall) {
			delta := &schemas.ChatStreamResponseChoiceDelta{}
			if chunkIndex == 0 {
				role := string(schemas.ChatMessageRoleAssistant)
				delta.Role = &role
			}
			if contentDelta != "" {
				delta.Content = &contentDelta
			}
			if reasoningDelta != "" {
				delta.Reasoning = &reasoningDelta
			}
			if len(toolCalls) > 0 {
				delta.ToolCalls = toolCalls
			}
			chunkResp := &schemas.BifrostChatResponse{
				ID:      cmplID,
				Object:  "chat.completion.chunk",
				Created: int(time.Now().Unix()),
				Model:   modelName,
				Choices: []schemas.BifrostResponseChoice{
					{
						Index: 0,
						ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
							Delta: delta,
						},
					},
				},
			}
			emitChatChunk(chunkResp, false)
		}

		upstream, streamErr := client.StreamGenerateLive(ctx, fullPrompt, opts, func(update *gemini.LineParseResult) error {
			if len(update.GroundingSources) > 0 {
				sources = gemini.MergeGroundingSources(sources, update.GroundingSources)
			}
			for _, f := range update.Frames {
				if !selected {
					candidateID = f.RCID
					selected = true
				}
				if f.RCID != candidateID {
					continue
				}
				done = done || f.Done
				if len(f.GroundingSources) > 0 {
					sources = gemini.MergeGroundingSources(sources, f.GroundingSources)
				}
				if f.Thoughts != "" {
					finalThought = f.Thoughts
					if len(f.Thoughts) > len(sentThought) && strings.HasPrefix(f.Thoughts, sentThought) {
						emitDelta("", f.Thoughts[len(sentThought):], nil)
						sentThought = f.Thoughts
					}
				}
				if f.Text != "" {
					clean := toolbridge.StripToolGuard(f.Text)
					finalText = clean
					// When tools are active, buffer until completion so tool_calls JSON blocks never leak mid-stream.
					if !hasTools && len(clean) > len(sentText) && strings.HasPrefix(clean, sentText) {
						emitDelta(clean[len(sentText):], "", nil)
						sentText = clean
					}
				}
			}
			return nil
		})
		if captureResp && upstream != nil && upstream.Body != "" {
			rawRespBody = upstream.Body
		}
		if streamErr != nil {
			providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, attachRawToErr(toBifrostError(streamErr, errReqType, request.Model), rawRespBody), responseChan, provider.logger, postHookSpanFinalizer)
			return
		}
		if upstream == nil || upstream.Status != http.StatusOK {
			status := http.StatusBadGateway
			if upstream != nil && upstream.Status > 0 {
				status = upstream.Status
			}
			providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, attachRawToErr(toBifrostError(fmt.Errorf("upstream HTTP %d", status), errReqType, request.Model), rawRespBody), responseChan, provider.logger, postHookSpanFinalizer)
			return
		}
		if len(upstream.GroundingSources) > 0 {
			sources = gemini.MergeGroundingSources(sources, upstream.GroundingSources)
		}
		if compErr := validateStreamCompletion(selected, done, finalText); compErr != nil {
			providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, attachRawToErr(toBifrostError(compErr, errReqType, request.Model), rawRespBody), responseChan, provider.logger, postHookSpanFinalizer)
			return
		}

		finishReason := "stop"
		if hasTools {
			interpreted, interpErr := toolbridge.InterpretReply(finalText, toolsRaw, toolChoiceRaw)
			if interpErr != nil {
				providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, attachRawToErr(toBifrostError(interpErr, errReqType, request.Model), rawRespBody), responseChan, provider.logger, postHookSpanFinalizer)
				return
			}
			if interpreted != nil && len(interpreted.Calls) > 0 {
				finishReason = "tool_calls"
				if interpreted.Text != "" {
					emitDelta(interpreted.Text, "", nil)
					sentText = interpreted.Text
				}
				emitDelta("", "", toBifrostToolCalls(interpreted.Calls))
			} else {
				// InterpretReply returns (nil, nil) for a normal text reply with no tool calls;
				// fall back to finalText so plain assistant answers are not dropped.
				replyText := finalText
				if interpreted != nil {
					replyText = interpreted.Text
				}
				finalWithSources := appendGroundingSources(replyText, sources)
				if strings.TrimSpace(finalWithSources) == "" {
					providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, attachRawToErr(toBifrostError(fmt.Errorf("upstream returned empty output with no tool calls"), errReqType, request.Model), rawRespBody), responseChan, provider.logger, postHookSpanFinalizer)
					return
				}
				emitDelta(finalWithSources, "", nil)
				sentText = finalWithSources
			}
		} else {
			finalWithSources := appendGroundingSources(finalText, sources)
			if len(finalWithSources) > len(sentText) && strings.HasPrefix(finalWithSources, sentText) {
				emitDelta(finalWithSources[len(sentText):], "", nil)
			} else if sentText == "" && finalWithSources != "" {
				emitDelta(finalWithSources, "", nil)
			}
		}

		promptToks := prompt.EstimateTokens(fullPrompt)
		for _, p := range overflowParts {
			promptToks += prompt.EstimateTokens(string(p.Data))
		}
		completionToks := prompt.EstimateTokens(finalText + finalThought)
		usage := &schemas.BifrostLLMUsage{
			PromptTokens:     promptToks,
			CompletionTokens: completionToks,
			TotalTokens:      promptToks + completionToks,
		}

		finalChunk := providerUtils.CreateBifrostChatCompletionChunkResponse(cmplID, usage, &finishReason, chunkIndex, modelName, 0)
		emitChatChunk(finalChunk, true)
	}()

	return responseChan, nil
}

// validateStreamCompletion ensures Gemini Web produced a complete, non-empty,
// non-error candidate reply before emitting a terminal 200 OK chunk.
func validateStreamCompletion(selected, done bool, finalText string) error {
	if !selected || strings.TrimSpace(finalText) == "" {
		return fmt.Errorf("upstream completed without an answer (empty_upstream_response)")
	}
	if !done {
		return fmt.Errorf("upstream ended before the selected candidate completed (incomplete_upstream_response)")
	}
	if errReply := gemini.GeminiErrorReply(finalText); errReply != "" {
		return fmt.Errorf("upstream returned an error message instead of a reply: %q", errReply)
	}
	return nil
}

// ChatCompletion executes a unary chat completion by aggregating ChatCompletionStream.
func (provider *GeminiWebProvider) ChatCompletion(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostChatRequest,
) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.GeminiWeb, provider.customProviderConfig, schemas.ChatCompletionRequest); err != nil {
		return nil, err
	}

	captureReq := providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest)
	captureResp := providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse)
	rawCapture, postHookRunner := providerUtils.NewUnaryRawCaptureHook(captureReq, captureResp)

	streamChan, bErr := provider.ChatCompletionStream(ctx, postHookRunner, nil, key, request)
	if bErr != nil {
		return nil, rawCapture.ApplyToError(bErr)
	}

	var (
		contentBuilder   strings.Builder
		reasoningBuilder strings.Builder
		toolCalls        []schemas.ChatAssistantMessageToolCall
		finishReason     *string
		usage            *schemas.BifrostLLMUsage
		respID           = "chatcmpl-" + uuid.New().String()
		respModel        = request.Model
		extraFields      schemas.BifrostResponseExtraFields
	)

	for chunk := range streamChan {
		if chunk.BifrostError != nil {
			return nil, rawCapture.ApplyToError(chunk.BifrostError)
		}
		if chunk.BifrostChatResponse == nil {
			continue
		}
		cr := chunk.BifrostChatResponse
		if cr.ID != "" {
			respID = cr.ID
		}
		if cr.Model != "" {
			respModel = cr.Model
		}
		if cr.Usage != nil {
			usage = cr.Usage
		}
		extraFields = cr.ExtraFields
		for _, ch := range cr.Choices {
			if ch.ChatStreamResponseChoice != nil && ch.ChatStreamResponseChoice.Delta != nil {
				d := ch.ChatStreamResponseChoice.Delta
				if d.Content != nil {
					contentBuilder.WriteString(*d.Content)
				}
				if d.Reasoning != nil {
					reasoningBuilder.WriteString(*d.Reasoning)
				}
				if len(d.ToolCalls) > 0 {
					toolCalls = append(toolCalls, d.ToolCalls...)
				}
			}
			if ch.FinishReason != nil {
				finishReason = ch.FinishReason
			}
		}
	}

	finalContent := contentBuilder.String()
	msg := &schemas.ChatMessage{
		Role:    schemas.ChatMessageRoleAssistant,
		Content: &schemas.ChatMessageContent{ContentStr: &finalContent},
	}
	if reasoningBuilder.Len() > 0 || len(toolCalls) > 0 {
		msg.ChatAssistantMessage = &schemas.ChatAssistantMessage{}
		if reasoningBuilder.Len() > 0 {
			r := reasoningBuilder.String()
			msg.ChatAssistantMessage.Reasoning = &r
		}
		if len(toolCalls) > 0 {
			msg.ChatAssistantMessage.ToolCalls = toolCalls
		}
	}
	if finishReason == nil {
		fr := "stop"
		if len(toolCalls) > 0 {
			fr = "tool_calls"
		}
		finishReason = &fr
	}

	extraFields.Provider = schemas.GeminiWeb
	extraFields.RequestType = schemas.ChatCompletionRequest
	rawCapture.ApplyToResponse(&extraFields)

	return &schemas.BifrostChatResponse{
		ID:      respID,
		Object:  "chat.completion",
		Created: int(time.Now().Unix()),
		Model:   respModel,
		Choices: []schemas.BifrostResponseChoice{
			{
				Index:        0,
				FinishReason: finishReason,
				ChatNonStreamResponseChoice: &schemas.ChatNonStreamResponseChoice{
					Message: msg,
				},
			},
		},
		Usage:       usage,
		ExtraFields: extraFields,
	}, nil
}

// Responses executes an OpenAI Responses API request via ChatCompletion fallback.
func (provider *GeminiWebProvider) Responses(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostResponsesRequest,
) (*schemas.BifrostResponsesResponse, *schemas.BifrostError) {
	chatResp, err := provider.ChatCompletion(ctx, key, request.ToChatRequest())
	if err != nil {
		return nil, err
	}
	return chatResp.ToBifrostResponsesResponse(), nil
}

// ResponsesStream executes a streaming Responses API request via ChatCompletionStream fallback.
func (provider *GeminiWebProvider) ResponsesStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostResponsesRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	ctx.SetValue(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback, true)
	return provider.ChatCompletionStream(ctx, postHookRunner, postHookSpanFinalizer, key, request.ToChatRequest())
}

// --- Unsupported operations ---

func (provider *GeminiWebProvider) ModelRetrieve(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostModelRetrieveRequest) (*schemas.BifrostModelRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ModelRetrieveRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) TextCompletion(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostTextCompletionRequest) (*schemas.BifrostTextCompletionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TextCompletionRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) TextCompletionStream(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, postHookSpanFinalizer func(context.Context), key schemas.Key, request *schemas.BifrostTextCompletionRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TextCompletionStreamRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) CountTokens(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CountTokensRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) Compaction(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostCompactionRequest) (*schemas.BifrostCompactionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CompactionRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) Embedding(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostEmbeddingRequest) (*schemas.BifrostEmbeddingResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.EmbeddingRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) Rerank(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostRerankRequest) (*schemas.BifrostRerankResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.RerankRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) Decision(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostDecisionRequest) (*schemas.BifrostDecisionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.DecisionRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) OCR(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostOCRRequest) (*schemas.BifrostOCRResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.OCRRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) Speech(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostSpeechRequest) (*schemas.BifrostSpeechResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.SpeechRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) SpeechStream(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, postHookSpanFinalizer func(context.Context), key schemas.Key, request *schemas.BifrostSpeechRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.SpeechStreamRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) Transcription(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostTranscriptionRequest) (*schemas.BifrostTranscriptionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TranscriptionRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) TranscriptionStream(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, postHookSpanFinalizer func(context.Context), key schemas.Key, request *schemas.BifrostTranscriptionRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TranscriptionStreamRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ImageGenerationStream(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, postHookSpanFinalizer func(context.Context), key schemas.Key, request *schemas.BifrostImageGenerationRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageGenerationStreamRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ImageEdit(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostImageEditRequest) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageEditRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ImageEditStream(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, postHookSpanFinalizer func(context.Context), key schemas.Key, request *schemas.BifrostImageEditRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageEditStreamRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ImageVariation(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostImageVariationRequest) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageVariationRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) VideoEdit(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostVideoEditRequest) (*schemas.BifrostVideoEditResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoEditRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) VideoDelete(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostVideoDeleteRequest) (*schemas.BifrostVideoDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoDeleteRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) VideoList(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostVideoListRequest) (*schemas.BifrostVideoListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoListRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) VideoRemix(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostVideoRemixRequest) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoRemixRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) BatchCreate(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostBatchCreateRequest) (*schemas.BifrostBatchCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchCreateRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) BatchList(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostBatchListRequest) (*schemas.BifrostBatchListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchListRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) BatchRetrieve(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostBatchRetrieveRequest) (*schemas.BifrostBatchRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchRetrieveRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) BatchCancel(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostBatchCancelRequest) (*schemas.BifrostBatchCancelResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchCancelRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) BatchDelete(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostBatchDeleteRequest) (*schemas.BifrostBatchDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchDeleteRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) BatchResults(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostBatchResultsRequest) (*schemas.BifrostBatchResultsResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchResultsRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) FileUpload(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostFileUploadRequest) (*schemas.BifrostFileUploadResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileUploadRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) FileList(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostFileListRequest) (*schemas.BifrostFileListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileListRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) FileRetrieve(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostFileRetrieveRequest) (*schemas.BifrostFileRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileRetrieveRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) FileDelete(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostFileDeleteRequest) (*schemas.BifrostFileDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileDeleteRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) FileContent(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostFileContentRequest) (*schemas.BifrostFileContentResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileContentRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) CachedContentCreate(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostCachedContentCreateRequest) (*schemas.BifrostCachedContentCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentCreateRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) CachedContentList(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostCachedContentListRequest) (*schemas.BifrostCachedContentListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentListRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) CachedContentRetrieve(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostCachedContentRetrieveRequest) (*schemas.BifrostCachedContentRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentRetrieveRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) CachedContentUpdate(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostCachedContentUpdateRequest) (*schemas.BifrostCachedContentUpdateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentUpdateRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) CachedContentDelete(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostCachedContentDeleteRequest) (*schemas.BifrostCachedContentDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentDeleteRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ContainerCreate(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostContainerCreateRequest) (*schemas.BifrostContainerCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerCreateRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ContainerList(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostContainerListRequest) (*schemas.BifrostContainerListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerListRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ContainerRetrieve(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostContainerRetrieveRequest) (*schemas.BifrostContainerRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerRetrieveRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ContainerDelete(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostContainerDeleteRequest) (*schemas.BifrostContainerDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerDeleteRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ContainerFileCreate(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostContainerFileCreateRequest) (*schemas.BifrostContainerFileCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileCreateRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ContainerFileList(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostContainerFileListRequest) (*schemas.BifrostContainerFileListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileListRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ContainerFileRetrieve(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostContainerFileRetrieveRequest) (*schemas.BifrostContainerFileRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileRetrieveRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ContainerFileContent(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostContainerFileContentRequest) (*schemas.BifrostContainerFileContentResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileContentRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) ContainerFileDelete(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostContainerFileDeleteRequest) (*schemas.BifrostContainerFileDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileDeleteRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) Passthrough(ctx *schemas.BifrostContext, key schemas.Key, req *schemas.BifrostPassthroughRequest) (*schemas.BifrostPassthroughResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.PassthroughRequest, provider.GetProviderKey())
}

func (provider *GeminiWebProvider) PassthroughStream(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, postHookSpanFinalizer func(context.Context), key schemas.Key, req *schemas.BifrostPassthroughRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.PassthroughStreamRequest, provider.GetProviderKey())
}
