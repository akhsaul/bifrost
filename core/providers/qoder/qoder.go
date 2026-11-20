package qoder

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/google/uuid"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

// QoderProvider implements the schemas.Provider interface for Qoder AI Gateway.
type QoderProvider struct {
	logger               schemas.Logger
	customProviderConfig *schemas.CustomProviderConfig
	networkConfig        schemas.NetworkConfig
	client               *fasthttp.Client
	streamingClient      *fasthttp.Client
	chatPath             string
	modelsPath           string
	sendBackRawRequest   bool
	sendBackRawResponse  bool
}

// NewQoderProvider creates and initializes a new QoderProvider instance.
func NewQoderProvider(config *schemas.ProviderConfig, logger schemas.Logger) (*QoderProvider, error) {
	if config == nil {
		config = &schemas.ProviderConfig{}
	}
	if config.NetworkConfig.BaseURL == "" {
		config.NetworkConfig.BaseURL = DefaultBaseURL
	}

	client := &fasthttp.Client{
		MaxConnsPerHost:     config.NetworkConfig.MaxConnsPerHost,
		MaxIdleConnDuration: 30 * time.Second,
		ReadTimeout:         30 * time.Second,
		WriteTimeout:        30 * time.Second,
	}

	streamingClient := providerUtils.BuildStreamingClient(client)

	provider := &QoderProvider{
		logger:               logger,
		customProviderConfig: config.CustomProviderConfig,
		networkConfig:        config.NetworkConfig,
		client:               client,
		streamingClient:      streamingClient,
		chatPath:             DefaultChatPath,
		modelsPath:           DefaultModelsPath,
		sendBackRawRequest:   config.SendBackRawRequest,
		sendBackRawResponse:  config.SendBackRawResponse,
	}

	return provider, nil
}

// GetProviderKey returns the ModelProvider identifier.
func (provider *QoderProvider) GetProviderKey() schemas.ModelProvider {
	return schemas.Qoder
}

// ListModels retrieves the list of supported chat models from Qoder.
func (provider *QoderProvider) ListModels(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostListModelsRequest,
) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.Qoder, provider.customProviderConfig, schemas.ListModelsRequest); err != nil {
		return nil, err
	}

	var key schemas.Key
	if len(keys) > 0 {
		key = keys[0]
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	url := provider.networkConfig.BaseURL + providerUtils.GetPathFromContext(ctx, provider.modelsPath)
	req.Header.SetMethod(http.MethodGet)
	req.SetRequestURI(url)
	req.Header.Set("Accept", "application/json")

	SetDefaultHeaders(req, key, "auto")
	providerUtils.SetExtraHeaders(ctx, req, provider.networkConfig.ExtraHeaders, nil)

	startTime := time.Now()
	err := provider.client.Do(req, resp)
	latency := time.Since(startTime)
	if err != nil {
		return nil, providerUtils.EnrichError(ctx, providerUtils.NewBifrostUpstreamConnectionError(schemas.ErrProviderDoRequest, err), nil, nil, false, false, latency)
	}

	if resp.StatusCode() != fasthttp.StatusOK {
		return nil, providerUtils.EnrichError(ctx, ParseQoderError(resp, schemas.ListModelsRequest, schemas.Qoder, ""), nil, nil, false, false, latency)
	}

	bodyBytes := resp.Body()
	var qoderModels QoderModelListResponse
	if err := sonic.Unmarshal(bodyBytes, &qoderModels); err != nil {
		if errJSON := json.Unmarshal(bodyBytes, &qoderModels); errJSON != nil {
			return nil, providerUtils.EnrichError(ctx, &schemas.BifrostError{
				StatusCode: schemas.Ptr(http.StatusInternalServerError),
				Error: &schemas.ErrorField{
					Message: "Failed to unmarshal Qoder model list: " + err.Error(),
				},
			}, nil, nil, false, false, latency)
		}
	}

	response := &schemas.BifrostListModelsResponse{
		Data: make([]schemas.Model, 0, len(qoderModels.Chat)),
	}

	for _, m := range qoderModels.Chat {
		modelKey := m.Key
		response.Data = append(response.Data, schemas.Model{
			ID:      modelKey,
			Name:    schemas.Ptr(modelKey),
			OwnedBy: schemas.Ptr("qoder"),
		})
	}

	return response, nil
}

// ModelRetrieve is not supported for Qoder.
func (provider *QoderProvider) ModelRetrieve(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostModelRetrieveRequest,
) (*schemas.BifrostModelRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ModelRetrieveRequest, provider.GetProviderKey())
}

// ChatCompletionStream handles streaming for Qoder agent chat completions.
func (provider *QoderProvider) ChatCompletionStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostChatRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.Qoder, provider.customProviderConfig, schemas.ChatCompletionStreamRequest); err != nil {
		return nil, err
	}

	qoderReq, err := ToQoderChatRequest(request)
	if err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadRequest),
			Type:       schemas.Ptr("invalid_request_error"),
			Error: &schemas.ErrorField{
				Message: "Failed to convert request to Qoder schema: " + err.Error(),
			},
		}
	}

	jsonBody, err := sonic.Marshal(qoderReq)
	if err != nil {
		jsonBody, err = json.Marshal(qoderReq)
		if err != nil {
			return nil, &schemas.BifrostError{
				StatusCode: schemas.Ptr(http.StatusBadRequest),
				Type:       schemas.Ptr("invalid_request_error"),
				Error: &schemas.ErrorField{
					Message: "Failed to marshal Qoder request: " + err.Error(),
				},
			}
		}
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	resp.StreamBody = true
	defer fasthttp.ReleaseRequest(req)

	url := provider.networkConfig.BaseURL + providerUtils.GetPathFromContext(ctx, provider.chatPath)
	req.Header.SetMethod(http.MethodPost)
	req.SetRequestURI(url)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")

	SetDefaultHeaders(req, key, request.Model)
	providerUtils.SetExtraHeaders(ctx, req, provider.networkConfig.ExtraHeaders, nil)
	req.SetBody(jsonBody)

	sendBackRawRequest := providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest)
	sendBackRawResponse := providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse)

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

	ctx.SetValue(schemas.BifrostContextKeyProviderResponseHeaders, providerUtils.ExtractProviderResponseHeaders(resp))

	if resp.StatusCode() != fasthttp.StatusOK {
		defer providerUtils.ReleaseStreamingResponse(ctx, resp)
		providerUtils.MaterializeStreamErrorBody(ctx, resp)
		parsedErr := ParseQoderError(resp, schemas.ChatCompletionStreamRequest, schemas.Qoder, request.Model)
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

		reader, nonSSE := providerUtils.DrainNonSSEStreamReader(resp, reader)
		if nonSSE != nil {
			ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
			providerUtils.ProcessAndSendNonSSEStreamError(ctx, postHookRunner, nonSSE, responseChan, provider.logger, postHookSpanFinalizer)
			return
		}

		sseReader := providerUtils.GetSSEDataReader(ctx, reader)
		chunkIndex := 0
		lastChunkTime := startTime
		lastID := ""
		lastModel := request.Model
		var finishReason *string
		var streamUsage *schemas.BifrostLLMUsage
		trackedUsage := &schemas.BifrostLLMUsage{}
		ctx.SetValue(schemas.BifrostContextKeyStreamAccumulatedUsage, trackedUsage)

		for {
			if ctx.Err() != nil {
				return
			}

			dataBytes, readErr := sseReader.ReadDataLine()
			if readErr != nil {
				if ctx.Err() != nil {
					return
				}
				if readErr != io.EOF {
					ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
					providerUtils.ProcessAndSendError(ctx, postHookRunner, readErr, responseChan, provider.logger, postHookSpanFinalizer)
					return
				}
				break
			}

			if len(dataBytes) == 0 {
				continue
			}

			chunk, isDone, streamErr := HandleQoderStreamChunk(dataBytes)
			if streamErr != nil {
				ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
				providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, providerUtils.EnrichError(ctx, streamErr, jsonBody, nil, sendBackRawRequest, sendBackRawResponse, latency), responseChan, provider.logger, postHookSpanFinalizer)
				return
			}

			if isDone {
				break
			}

			if chunk != nil && chunk.BifrostChatResponse != nil {
				cr := chunk.BifrostChatResponse
				if cr.ID != "" {
					lastID = cr.ID
				}
				if cr.Model != "" {
					lastModel = cr.Model
				}
				if cr.Usage != nil {
					*trackedUsage = *cr.Usage
					streamUsage = trackedUsage
				}
				for _, ch := range cr.Choices {
					if ch.FinishReason != nil && *ch.FinishReason != "" {
						finishReason = ch.FinishReason
					}
				}
				cr.ExtraFields.Provider = schemas.Qoder
				cr.ExtraFields.RequestType = schemas.ChatCompletionStreamRequest
				cr.ExtraFields.ChunkIndex = chunkIndex
				cr.ExtraFields.Latency = time.Since(lastChunkTime).Milliseconds()
				if sendBackRawResponse {
					cr.ExtraFields.RawResponse = string(dataBytes)
				}
				lastChunkTime = time.Now()
				chunkIndex++
				providerUtils.ProcessAndSendResponse(ctx, postHookRunner, providerUtils.GetBifrostResponseForStreamResponse(nil, cr, nil, nil, nil, nil), responseChan, postHookSpanFinalizer)
			}
		}

		finalChunk := providerUtils.CreateBifrostChatCompletionChunkResponse(lastID, streamUsage, finishReason, chunkIndex, lastModel, 0)
		finalChunk.ExtraFields.Provider = schemas.Qoder
		finalChunk.ExtraFields.RequestType = schemas.ChatCompletionStreamRequest
		finalChunk.ExtraFields.Latency = time.Since(startTime).Milliseconds()
		if sendBackRawRequest {
			providerUtils.ParseAndSetRawRequest(&finalChunk.ExtraFields, jsonBody)
		}
		ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
		providerUtils.ProcessAndSendResponse(ctx, postHookRunner, providerUtils.GetBifrostResponseForStreamResponse(nil, finalChunk, nil, nil, nil, nil), responseChan, postHookSpanFinalizer)
	}()

	return responseChan, nil
}

// ChatCompletion performs a unary chat completion by aggregating the stream.
func (provider *QoderProvider) ChatCompletion(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostChatRequest,
) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.Qoder, provider.customProviderConfig, schemas.ChatCompletionRequest); err != nil {
		return nil, err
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
	toolCallsMap := make(map[string]*schemas.ChatAssistantMessageToolCall)

	for chunk := range streamChan {
		if chunk == nil {
			continue
		}
		if chunk.BifrostError != nil {
			return nil, rawCapture.ApplyToError(chunk.BifrostError)
		}

		if chunk.BifrostChatResponse != nil {
			chatResp := chunk.BifrostChatResponse
			extraFields.Latency = chatResp.ExtraFields.Latency
			if chatResp.ExtraFields.ProviderResponseHeaders != nil {
				extraFields.ProviderResponseHeaders = chatResp.ExtraFields.ProviderResponseHeaders
			}
			if chatResp.ExtraFields.RawRequest != nil && rawRequest == nil {
				rawRequest = chatResp.ExtraFields.RawRequest
			}
			if chatResp.ExtraFields.RawResponse != nil {
				rawFrames = providerUtils.CollectRawFrame(chatResp.ExtraFields.RawResponse, rawFrames)
			}
			if chatResp.ID != "" {
				accumulatedResp.ID = chatResp.ID
			}
			if chatResp.Model != "" {
				accumulatedResp.Model = chatResp.Model
			}

			for _, ch := range chatResp.Choices {
				if ch.ChatStreamResponseChoice != nil && ch.ChatStreamResponseChoice.Delta != nil {
					delta := ch.ChatStreamResponseChoice.Delta
					if delta.Content != nil {
						contentBuilder.WriteString(*delta.Content)
					}
					if delta.Reasoning != nil {
						reasoningBuilder.WriteString(*delta.Reasoning)
					}
					if len(delta.ToolCalls) > 0 {
						for _, tc := range delta.ToolCalls {
							id := ""
							if tc.ID != nil {
								id = *tc.ID
							}
							if id == "" {
								id = "call_0"
							}
							existing, exists := toolCallsMap[id]
							if !exists {
								newTC := tc
								toolCallsMap[id] = &newTC
							} else {
								if tc.Function.Name != nil && *tc.Function.Name != "" {
									existing.Function.Name = tc.Function.Name
								}
								existing.Function.Arguments += tc.Function.Arguments
							}
						}
					}
					if ch.FinishReason != nil {
						accumulatedResp.Choices[0].FinishReason = ch.FinishReason
					}
				}
			}

			if chatResp.Usage != nil {
				accumulatedResp.Usage = chatResp.Usage
			}
		}
	}

	finalContent := contentBuilder.String()
	accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.Content = &schemas.ChatMessageContent{
		ContentStr: &finalContent,
	}

	if reasoningBuilder.Len() > 0 {
		reasoningStr := reasoningBuilder.String()
		if accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage == nil {
			accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage = &schemas.ChatAssistantMessage{}
		}
		accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage.Reasoning = &reasoningStr
	}

	if len(toolCallsMap) > 0 {
		if accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage == nil {
			accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage = &schemas.ChatAssistantMessage{}
		}
		for _, tc := range toolCallsMap {
			accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage.ToolCalls = append(
				accumulatedResp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage.ToolCalls,
				*tc,
			)
		}
		stopReason := "tool_calls"
		accumulatedResp.Choices[0].FinishReason = &stopReason
	} else if accumulatedResp.Choices[0].FinishReason == nil {
		stopReason := "stop"
		accumulatedResp.Choices[0].FinishReason = &stopReason
	}

	extraFields.Provider = schemas.Qoder
	extraFields.RequestType = schemas.ChatCompletionRequest
	providerUtils.AttachAccumulatedRaw(&extraFields, rawRequest, rawFrames)
	rawCapture.ApplyToResponse(&extraFields)
	accumulatedResp.ExtraFields = extraFields

	return accumulatedResp, nil
}

// Responses is not supported for Qoder.
func (provider *QoderProvider) Responses(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostResponsesRequest,
) (*schemas.BifrostResponsesResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ResponsesRequest, provider.GetProviderKey())
}

// ResponsesStream is not supported for Qoder.
func (provider *QoderProvider) ResponsesStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostResponsesRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ResponsesStreamRequest, provider.GetProviderKey())
}

// CountTokens is not supported for Qoder.
func (provider *QoderProvider) CountTokens(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostResponsesRequest,
) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CountTokensRequest, provider.GetProviderKey())
}

// Compaction is not supported for Qoder.
func (provider *QoderProvider) Compaction(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostCompactionRequest,
) (*schemas.BifrostCompactionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CompactionRequest, provider.GetProviderKey())
}

// TextCompletion is not supported for Qoder.
func (provider *QoderProvider) TextCompletion(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostTextCompletionRequest,
) (*schemas.BifrostTextCompletionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TextCompletionRequest, provider.GetProviderKey())
}

// TextCompletionStream is not supported for Qoder.
func (provider *QoderProvider) TextCompletionStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostTextCompletionRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TextCompletionStreamRequest, provider.GetProviderKey())
}

// Embedding is not supported for Qoder.
func (provider *QoderProvider) Embedding(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostEmbeddingRequest,
) (*schemas.BifrostEmbeddingResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.EmbeddingRequest, provider.GetProviderKey())
}

// Rerank is not supported for Qoder.
func (provider *QoderProvider) Rerank(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostRerankRequest,
) (*schemas.BifrostRerankResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.RerankRequest, provider.GetProviderKey())
}

// Decision is not supported for Qoder.
func (provider *QoderProvider) Decision(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostDecisionRequest,
) (*schemas.BifrostDecisionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.DecisionRequest, provider.GetProviderKey())
}

// OCR is not supported for Qoder.
func (provider *QoderProvider) OCR(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostOCRRequest,
) (*schemas.BifrostOCRResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.OCRRequest, provider.GetProviderKey())
}

// Speech is not supported for Qoder.
func (provider *QoderProvider) Speech(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostSpeechRequest,
) (*schemas.BifrostSpeechResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.SpeechRequest, provider.GetProviderKey())
}

// SpeechStream is not supported for Qoder.
func (provider *QoderProvider) SpeechStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostSpeechRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.SpeechStreamRequest, provider.GetProviderKey())
}

// Transcription is not supported for Qoder.
func (provider *QoderProvider) Transcription(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostTranscriptionRequest,
) (*schemas.BifrostTranscriptionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TranscriptionRequest, provider.GetProviderKey())
}

// TranscriptionStream is not supported for Qoder.
func (provider *QoderProvider) TranscriptionStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostTranscriptionRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TranscriptionStreamRequest, provider.GetProviderKey())
}

// ImageGeneration is not supported for Qoder.
func (provider *QoderProvider) ImageGeneration(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostImageGenerationRequest,
) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageGenerationRequest, provider.GetProviderKey())
}

// ImageGenerationStream is not supported for Qoder.
func (provider *QoderProvider) ImageGenerationStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostImageGenerationRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageGenerationStreamRequest, provider.GetProviderKey())
}

// ImageEdit is not supported for Qoder.
func (provider *QoderProvider) ImageEdit(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostImageEditRequest,
) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageEditRequest, provider.GetProviderKey())
}

// ImageEditStream is not supported for Qoder.
func (provider *QoderProvider) ImageEditStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	request *schemas.BifrostImageEditRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageEditStreamRequest, provider.GetProviderKey())
}

// ImageVariation is not supported for Qoder.
func (provider *QoderProvider) ImageVariation(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostImageVariationRequest,
) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageVariationRequest, provider.GetProviderKey())
}

// VideoGeneration is not supported for Qoder.
func (provider *QoderProvider) VideoGeneration(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostVideoGenerationRequest,
) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoGenerationRequest, provider.GetProviderKey())
}

// VideoEdit is not supported for Qoder.
func (provider *QoderProvider) VideoEdit(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostVideoEditRequest,
) (*schemas.BifrostVideoEditResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoEditRequest, provider.GetProviderKey())
}

// VideoRetrieve is not supported for Qoder.
func (provider *QoderProvider) VideoRetrieve(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostVideoRetrieveRequest,
) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoRetrieveRequest, provider.GetProviderKey())
}

// VideoDownload is not supported for Qoder.
func (provider *QoderProvider) VideoDownload(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostVideoDownloadRequest,
) (*schemas.BifrostVideoDownloadResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoDownloadRequest, provider.GetProviderKey())
}

// VideoDelete is not supported for Qoder.
func (provider *QoderProvider) VideoDelete(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostVideoDeleteRequest,
) (*schemas.BifrostVideoDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoDeleteRequest, provider.GetProviderKey())
}

// VideoList is not supported for Qoder.
func (provider *QoderProvider) VideoList(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostVideoListRequest,
) (*schemas.BifrostVideoListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoListRequest, provider.GetProviderKey())
}

// VideoRemix is not supported for Qoder.
func (provider *QoderProvider) VideoRemix(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostVideoRemixRequest,
) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoRemixRequest, provider.GetProviderKey())
}

// BatchCreate is not supported for Qoder.
func (provider *QoderProvider) BatchCreate(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostBatchCreateRequest,
) (*schemas.BifrostBatchCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchCreateRequest, provider.GetProviderKey())
}

// BatchList is not supported for Qoder.
func (provider *QoderProvider) BatchList(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostBatchListRequest,
) (*schemas.BifrostBatchListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchListRequest, provider.GetProviderKey())
}

// BatchRetrieve is not supported for Qoder.
func (provider *QoderProvider) BatchRetrieve(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostBatchRetrieveRequest,
) (*schemas.BifrostBatchRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchRetrieveRequest, provider.GetProviderKey())
}

// BatchCancel is not supported for Qoder.
func (provider *QoderProvider) BatchCancel(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostBatchCancelRequest,
) (*schemas.BifrostBatchCancelResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchCancelRequest, provider.GetProviderKey())
}

// BatchDelete is not supported for Qoder.
func (provider *QoderProvider) BatchDelete(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostBatchDeleteRequest,
) (*schemas.BifrostBatchDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchDeleteRequest, provider.GetProviderKey())
}

// BatchResults is not supported for Qoder.
func (provider *QoderProvider) BatchResults(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostBatchResultsRequest,
) (*schemas.BifrostBatchResultsResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchResultsRequest, provider.GetProviderKey())
}

// FileUpload is not supported for Qoder.
func (provider *QoderProvider) FileUpload(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostFileUploadRequest,
) (*schemas.BifrostFileUploadResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileUploadRequest, provider.GetProviderKey())
}

// FileList is not supported for Qoder.
func (provider *QoderProvider) FileList(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostFileListRequest,
) (*schemas.BifrostFileListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileListRequest, provider.GetProviderKey())
}

// FileRetrieve is not supported for Qoder.
func (provider *QoderProvider) FileRetrieve(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostFileRetrieveRequest,
) (*schemas.BifrostFileRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileRetrieveRequest, provider.GetProviderKey())
}

// FileDelete is not supported for Qoder.
func (provider *QoderProvider) FileDelete(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostFileDeleteRequest,
) (*schemas.BifrostFileDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileDeleteRequest, provider.GetProviderKey())
}

// FileContent is not supported for Qoder.
func (provider *QoderProvider) FileContent(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostFileContentRequest,
) (*schemas.BifrostFileContentResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileContentRequest, provider.GetProviderKey())
}

// CachedContentCreate is not supported for Qoder.
func (provider *QoderProvider) CachedContentCreate(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostCachedContentCreateRequest,
) (*schemas.BifrostCachedContentCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentCreateRequest, provider.GetProviderKey())
}

// CachedContentList is not supported for Qoder.
func (provider *QoderProvider) CachedContentList(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostCachedContentListRequest,
) (*schemas.BifrostCachedContentListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentListRequest, provider.GetProviderKey())
}

// CachedContentRetrieve is not supported for Qoder.
func (provider *QoderProvider) CachedContentRetrieve(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostCachedContentRetrieveRequest,
) (*schemas.BifrostCachedContentRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentRetrieveRequest, provider.GetProviderKey())
}

// CachedContentUpdate is not supported for Qoder.
func (provider *QoderProvider) CachedContentUpdate(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostCachedContentUpdateRequest,
) (*schemas.BifrostCachedContentUpdateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentUpdateRequest, provider.GetProviderKey())
}

// CachedContentDelete is not supported for Qoder.
func (provider *QoderProvider) CachedContentDelete(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostCachedContentDeleteRequest,
) (*schemas.BifrostCachedContentDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentDeleteRequest, provider.GetProviderKey())
}

// ContainerCreate is not supported for Qoder.
func (provider *QoderProvider) ContainerCreate(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostContainerCreateRequest,
) (*schemas.BifrostContainerCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerCreateRequest, provider.GetProviderKey())
}

// ContainerList is not supported for Qoder.
func (provider *QoderProvider) ContainerList(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostContainerListRequest,
) (*schemas.BifrostContainerListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerListRequest, provider.GetProviderKey())
}

// ContainerRetrieve is not supported for Qoder.
func (provider *QoderProvider) ContainerRetrieve(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostContainerRetrieveRequest,
) (*schemas.BifrostContainerRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerRetrieveRequest, provider.GetProviderKey())
}

// ContainerDelete is not supported for Qoder.
func (provider *QoderProvider) ContainerDelete(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostContainerDeleteRequest,
) (*schemas.BifrostContainerDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerDeleteRequest, provider.GetProviderKey())
}

// ContainerFileCreate is not supported for Qoder.
func (provider *QoderProvider) ContainerFileCreate(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostContainerFileCreateRequest,
) (*schemas.BifrostContainerFileCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileCreateRequest, provider.GetProviderKey())
}

// ContainerFileList is not supported for Qoder.
func (provider *QoderProvider) ContainerFileList(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostContainerFileListRequest,
) (*schemas.BifrostContainerFileListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileListRequest, provider.GetProviderKey())
}

// ContainerFileRetrieve is not supported for Qoder.
func (provider *QoderProvider) ContainerFileRetrieve(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostContainerFileRetrieveRequest,
) (*schemas.BifrostContainerFileRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileRetrieveRequest, provider.GetProviderKey())
}

// ContainerFileDelete is not supported for Qoder.
func (provider *QoderProvider) ContainerFileDelete(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostContainerFileDeleteRequest,
) (*schemas.BifrostContainerFileDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileDeleteRequest, provider.GetProviderKey())
}

// ContainerFileContent is not supported for Qoder.
func (provider *QoderProvider) ContainerFileContent(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostContainerFileContentRequest,
) (*schemas.BifrostContainerFileContentResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileContentRequest, provider.GetProviderKey())
}

// Passthrough executes a non-streaming passthrough.
func (provider *QoderProvider) Passthrough(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	req *schemas.BifrostPassthroughRequest,
) (*schemas.BifrostPassthroughResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.PassthroughRequest, provider.GetProviderKey())
}

// PassthroughStream executes a streaming passthrough.
func (provider *QoderProvider) PassthroughStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	req *schemas.BifrostPassthroughRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.PassthroughStreamRequest, provider.GetProviderKey())
}
