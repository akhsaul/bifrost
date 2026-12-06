package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/providers/gemini"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

const (
	MaxAntigravityClaudeOutputTokens = 16384
)

// ToAntigravityChatRequest converts a BifrostChatRequest into an AntigravityRequestEnvelope.
func ToAntigravityChatRequest(
	ctx *schemas.BifrostContext,
	bifrostReq *schemas.BifrostChatRequest,
	projectID string,
) (*AntigravityRequestEnvelope, []byte, error) {
	if bifrostReq == nil {
		return nil, nil, nil
	}

	resolvedModel := ResolveModel(bifrostReq.Model)
	origModel := bifrostReq.Model
	bifrostReq.Model = resolvedModel
	defer func() {
		bifrostReq.Model = origModel
	}()

	geminiReq, err := gemini.ToGeminiChatCompletionRequest(ctx, bifrostReq)
	if err != nil {
		return nil, nil, err
	}

	sanitizeAntigravityRequest(geminiReq, resolvedModel)

	isWebSearch := prepareAntigravityRequest(geminiReq, extractMaxResultCount(bifrostReq.Params))

	// The Antigravity internal API only accepts the Gemini proto Schema form
	// ("parameters" with UPPERCASE types), not parametersJsonSchema.
	if err := convertToolsToAntigravityFormat(geminiReq.Tools); err != nil {
		return nil, nil, err
	}

	if !isWebSearch {
		// The agy CLI always sends a thinkingConfig; the Antigravity endpoint
		// expects one even when the client sends no reasoning parameters. Inject
		// the agy default (dynamic budget) only when none was derived from the
		// client request.
		applyDefaultThinkingConfig(geminiReq)
	}

	var sysInstruction *gemini.Content
	if geminiReq.SystemInstruction != nil && len(geminiReq.SystemInstruction.Parts) > 0 {
		sysInstruction = geminiReq.SystemInstruction
	}

	var genConfig *gemini.GenerationConfig
	if geminiReq.GenerationConfig.CandidateCount > 0 ||
		geminiReq.GenerationConfig.MaxOutputTokens > 0 ||
		geminiReq.GenerationConfig.Temperature != nil ||
		geminiReq.GenerationConfig.TopP != nil ||
		geminiReq.GenerationConfig.TopK != nil ||
		len(geminiReq.GenerationConfig.StopSequences) > 0 ||
		geminiReq.GenerationConfig.ThinkingConfig != nil {
		cfgCopy := geminiReq.GenerationConfig
		genConfig = &cfgCopy
	}

	var sessionID, reqID string
	requestType := "agent"
	if isWebSearch {
		requestType = "web_search"
	} else {
		sessionID = GenerateAntigravitySessionID()
		reqID = GenerateAntigravityRequestID(sessionID, resolvedModel, "agent", len(geminiReq.Contents))
	}

	innerReq := &AntigravityInnerRequest{
		SessionID:         sessionID,
		Contents:          geminiReq.Contents,
		SystemInstruction: sysInstruction,
		GenerationConfig:  genConfig,
		SafetySettings:    geminiReq.SafetySettings,
		Tools:             geminiReq.Tools,
		// ToolConfig is rejected with 400 by daily-cloudcode-pa.googleapis.com
		ToolConfig: nil,
	}

	envelope := &AntigravityRequestEnvelope{
		Project:     projectID,
		Model:       resolvedModel,
		UserAgent:   "antigravity",
		RequestID:   reqID,
		RequestType: requestType,
		Request:     innerReq,
	}

	jsonBytes, err := sonic.Marshal(envelope)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal Antigravity request envelope: %w", err)
	}

	return envelope, jsonBytes, nil
}

// ToAntigravityResponsesRequest converts a BifrostResponsesRequest into an AntigravityRequestEnvelope.
func ToAntigravityResponsesRequest(
	ctx *schemas.BifrostContext,
	bifrostReq *schemas.BifrostResponsesRequest,
	projectID string,
) (*AntigravityRequestEnvelope, []byte, error) {
	if bifrostReq == nil {
		return nil, nil, nil
	}

	resolvedModel := ResolveModel(bifrostReq.Model)
	origModel := bifrostReq.Model
	bifrostReq.Model = resolvedModel
	defer func() {
		bifrostReq.Model = origModel
	}()

	geminiReq, err := gemini.ToGeminiResponsesRequest(ctx, bifrostReq)
	if err != nil {
		return nil, nil, err
	}

	sanitizeAntigravityRequest(geminiReq, resolvedModel)

	isWebSearch := prepareAntigravityRequest(geminiReq, extractResponsesMaxResultCount(bifrostReq.Params))

	// The Antigravity internal API only accepts the Gemini proto Schema form
	// ("parameters" with UPPERCASE types), not parametersJsonSchema.
	if err := convertToolsToAntigravityFormat(geminiReq.Tools); err != nil {
		return nil, nil, err
	}

	if !isWebSearch {
		// The agy CLI always sends a thinkingConfig; the Antigravity endpoint
		// expects one even when the client sends no reasoning parameters. Inject
		// the agy default (dynamic budget) only when none was derived from the
		// client request.
		applyDefaultThinkingConfig(geminiReq)
	}

	var sysInstruction *gemini.Content
	if geminiReq.SystemInstruction != nil && len(geminiReq.SystemInstruction.Parts) > 0 {
		sysInstruction = geminiReq.SystemInstruction
	}

	var genConfig *gemini.GenerationConfig
	if geminiReq.GenerationConfig.CandidateCount > 0 ||
		geminiReq.GenerationConfig.MaxOutputTokens > 0 ||
		geminiReq.GenerationConfig.Temperature != nil ||
		geminiReq.GenerationConfig.TopP != nil ||
		geminiReq.GenerationConfig.TopK != nil ||
		len(geminiReq.GenerationConfig.StopSequences) > 0 ||
		geminiReq.GenerationConfig.ThinkingConfig != nil {
		cfgCopy := geminiReq.GenerationConfig
		genConfig = &cfgCopy
	}

	var sessionID, reqID string
	requestType := "agent"
	if isWebSearch {
		requestType = "web_search"
	} else {
		sessionID = GenerateAntigravitySessionID()
		reqID = GenerateAntigravityRequestID(sessionID, resolvedModel, "agent", len(geminiReq.Contents))
	}

	innerReq := &AntigravityInnerRequest{
		SessionID:         sessionID,
		Contents:          geminiReq.Contents,
		SystemInstruction: sysInstruction,
		GenerationConfig:  genConfig,
		SafetySettings:    geminiReq.SafetySettings,
		Tools:             geminiReq.Tools,
		// ToolConfig is rejected with 400 by daily-cloudcode-pa.googleapis.com
		ToolConfig: nil,
	}

	envelope := &AntigravityRequestEnvelope{
		Project:     projectID,
		Model:       resolvedModel,
		UserAgent:   "antigravity",
		RequestID:   reqID,
		RequestType: requestType,
		Request:     innerReq,
	}

	jsonBytes, err := sonic.Marshal(envelope)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal Antigravity request envelope: %w", err)
	}

	return envelope, jsonBytes, nil
}

// prepareAntigravityRequest adjusts tools, enhancedContent, systemInstruction,
// and candidateCount for Antigravity, and reports whether the request is a
// pure web_search request.
func prepareAntigravityRequest(geminiReq *gemini.GeminiGenerationRequest, maxResultsOverride *int) bool {
	hasGoogleSearch := false
	hasFunctionTools := false
	for _, tool := range geminiReq.Tools {
		if tool.GoogleSearch != nil {
			hasGoogleSearch = true
		}
		if len(tool.FunctionDeclarations) > 0 {
			hasFunctionTools = true
		}
	}

	// Antigravity internal endpoint rejects tool combinations ("Please enable tool_config.include_server_side_tool_invocations").
	// But sending tool_config itself returns "Unknown name toolConfig".
	// Therefore, if function declarations exist alongside GoogleSearch, drop GoogleSearch to prevent 400.
	if hasFunctionTools && hasGoogleSearch {
		var filtered []gemini.Tool
		for _, tool := range geminiReq.Tools {
			if len(tool.FunctionDeclarations) > 0 {
				filtered = append(filtered, tool)
			}
		}
		geminiReq.Tools = filtered
		hasGoogleSearch = false
	}

	isWebSearch := hasGoogleSearch && !hasFunctionTools

	if isWebSearch {
		maxCount := int32(5)
		if maxResultsOverride != nil && *maxResultsOverride > 0 {
			maxCount = int32(*maxResultsOverride)
		}
		for i := range geminiReq.Tools {
			if geminiReq.Tools[i].GoogleSearch != nil {
				gs := geminiReq.Tools[i].GoogleSearch
				if gs.EnhancedContent == nil {
					gs.EnhancedContent = &gemini.GoogleSearchEnhancedContent{}
				}
				if gs.EnhancedContent.ImageSearch == nil {
					gs.EnhancedContent.ImageSearch = &gemini.GoogleSearchImageSearchConfig{
						MaxResultCount: maxCount,
					}
				} else if gs.EnhancedContent.ImageSearch.MaxResultCount == 0 {
					gs.EnhancedContent.ImageSearch.MaxResultCount = maxCount
				}
			}
		}

		// Web search in Antigravity always uses its dedicated search engine bot prompt
		geminiReq.SystemInstruction = &gemini.Content{
			Role: "user",
			Parts: []*gemini.Part{
				{
					Text: "You are a search engine bot. You will be given a query from a user. Your task is to search the web for relevant information that will help the user. You MUST perform a web search. Do not respond or interact with the user, please respond as if they typed the query into a search bar.",
				},
			},
		}

		geminiReq.GenerationConfig.CandidateCount = 1
	}

	return isWebSearch
}

func extractMaxResultCount(params *schemas.ChatParameters) *int {
	if params == nil {
		return nil
	}
	if params.ExtraParams != nil {
		for _, key := range []string{"max_result_count", "maxResultCount", "image_search_max_result_count", "imageSearchMaxResultCount"} {
			if val, ok := params.ExtraParams[key]; ok {
				switch v := val.(type) {
				case int:
					return &v
				case int32:
					iv := int(v)
					return &iv
				case int64:
					iv := int(v)
					return &iv
				case float64:
					iv := int(v)
					return &iv
				}
			}
		}
	}
	for _, tool := range params.Tools {
		if tool.MaxUses != nil && *tool.MaxUses > 0 {
			return tool.MaxUses
		}
	}
	return nil
}

func extractResponsesMaxResultCount(params *schemas.ResponsesParameters) *int {
	if params == nil {
		return nil
	}
	if params.ExtraParams != nil {
		for _, key := range []string{"max_result_count", "maxResultCount", "image_search_max_result_count", "imageSearchMaxResultCount"} {
			if val, ok := params.ExtraParams[key]; ok {
				switch v := val.(type) {
				case int:
					return &v
				case int32:
					iv := int(v)
					return &iv
				case int64:
					iv := int(v)
					return &iv
				case float64:
					iv := int(v)
					return &iv
				}
			}
		}
	}
	return nil
}

// sanitizeAntigravityRequest applies provider-specific safety and model adjustments.
func sanitizeAntigravityRequest(req *gemini.GeminiGenerationRequest, model string) {
	if req == nil {
		return
	}

	if HardcodedFullSystemPrompt.Enabled {
		existingText := ""
		if req.SystemInstruction != nil && len(req.SystemInstruction.Parts) > 0 {
			existingText = req.SystemInstruction.Parts[0].Text
		}

		if !ShouldSkipSystemPromptOverride(nil, existingText) {
			prompt := normalizeReplacementNewlines(HardcodedFullSystemPrompt.Prompt)
			req.SystemInstruction = &gemini.Content{
				Role: "user",
				Parts: []*gemini.Part{
					{Text: prompt},
				},
			}
		}
	} else if req.SystemInstruction != nil {
		// Sanitize competitive system prompt strings that Google Cloud Code flags and apply custom overrides
		blockedPhrase := "You are a Claude agent, built on Anthropic's Claude Agent SDK."
		for i := range req.SystemInstruction.Parts {
			if strings.Contains(req.SystemInstruction.Parts[i].Text, blockedPhrase) {
				req.SystemInstruction.Parts[i].Text = strings.ReplaceAll(req.SystemInstruction.Parts[i].Text, blockedPhrase, "")
			}
			req.SystemInstruction.Parts[i].Text = ApplyCustomInstructionOverrides(req.SystemInstruction.Parts[i].Text)
		}
	}

	isClaude := strings.Contains(strings.ToLower(model), "claude")

	if isClaude {
		// Strip trailing assistant turns for Claude models
		if len(req.Contents) > 1 {
			for len(req.Contents) > 1 && req.Contents[len(req.Contents)-1].Role == "model" {
				req.Contents = req.Contents[:len(req.Contents)-1]
			}
		}

		// Clamp max output tokens to 16384 for Claude
		if req.GenerationConfig.MaxOutputTokens > MaxAntigravityClaudeOutputTokens {
			req.GenerationConfig.MaxOutputTokens = MaxAntigravityClaudeOutputTokens
		}
	}

	// Filter unsupported safety categories
	if len(req.SafetySettings) > 0 {
		var filtered []gemini.SafetySetting
		for _, s := range req.SafetySettings {
			if s.Category != "HARM_CATEGORY_CIVIC_INTEGRITY" {
				filtered = append(filtered, s)
			}
		}
		req.SafetySettings = filtered
	}
}

// HandleAntigravityChatCompletion executes a unary chat completion request.
func HandleAntigravityChatCompletion(
	ctx *schemas.BifrostContext,
	client *fasthttp.Client,
	url string,
	jsonBody []byte,
	headers map[string]string,
	extraHeaders map[string]schemas.SecretVar,
	rawModel string,
	sendBackRawRequest bool,
	sendBackRawResponse bool,
	logger schemas.Logger,
) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.Header.SetMethod(http.MethodPost)
	req.SetRequestURI(url)
	req.Header.SetContentType("application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	providerUtils.SetExtraHeaders(ctx, req, extraHeaders, nil)
	req.SetBody(jsonBody)

	latency, bifrostErr, wait := providerUtils.MakeRequestWithContext(ctx, client, req, resp)
	defer wait()

	if bifrostErr != nil {
		return nil, providerUtils.EnrichError(ctx, bifrostErr, jsonBody, nil, sendBackRawRequest, sendBackRawResponse, latency)
	}

	if resp.StatusCode() != fasthttp.StatusOK {
		return nil, providerUtils.EnrichError(ctx, parseAntigravityError(resp, rawModel, schemas.ChatCompletionRequest), jsonBody, resp.Body(), sendBackRawRequest, sendBackRawResponse, latency)
	}

	body := resp.Body()
	accumulated := &gemini.GenerateContentResponse{}
	streamState := gemini.NewGeminiStreamState()

	// Parse SSE lines or standard JSON body
	if bytes.Contains(body, []byte("data:")) {
		scanner := bufio.NewScanner(bytes.NewReader(body))
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 || bytes.Equal(line, []byte("data: [DONE]")) {
				continue
			}
			if bytes.HasPrefix(line, []byte("data:")) {
				data := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
				if len(data) == 0 {
					continue
				}
				chunkResp, err := parseAntigravityChunk(data)
				if err == nil && chunkResp != nil {
					mergeGeminiResponses(accumulated, chunkResp)
				}
			}
		}
	} else {
		chunkResp, err := parseAntigravityChunk(body)
		if err != nil {
			return nil, providerUtils.EnrichError(ctx, providerUtils.NewBifrostOperationError("failed to decode Antigravity response", err), jsonBody, body, sendBackRawRequest, sendBackRawResponse, latency)
		}
		if chunkResp != nil {
			accumulated = chunkResp
		}
	}

	chatResp := accumulated.ToBifrostChatResponse()
	if chatResp != nil {
		chatResp.Model = rawModel
		chatResp.ExtraFields = schemas.BifrostResponseExtraFields{
			Provider: schemas.Antigravity,
			Latency:  latency.Milliseconds(),
		}
		if sendBackRawRequest {
			providerUtils.ParseAndSetRawRequest(&chatResp.ExtraFields, jsonBody)
		}
		if sendBackRawResponse {
			var rawResp interface{}
			if err := sonic.Unmarshal(body, &rawResp); err == nil {
				chatResp.ExtraFields.RawResponse = rawResp
			} else {
				chatResp.ExtraFields.RawResponse = string(body)
			}
		}
	}
	_ = streamState

	return chatResp, nil
}

// HandleAntigravityChatCompletionStream executes a streaming chat completion request.
func HandleAntigravityChatCompletionStream(
	ctx *schemas.BifrostContext,
	client *fasthttp.Client,
	url string,
	jsonBody []byte,
	headers map[string]string,
	extraHeaders map[string]schemas.SecretVar,
	rawModel string,
	streamIdleTimeoutInSeconds int,
	sendBackRawRequest bool,
	sendBackRawResponse bool,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	logger schemas.Logger,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	providerUtils.SetStreamIdleTimeoutIfEmpty(ctx, streamIdleTimeoutInSeconds)
	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	resp.StreamBody = true
	defer fasthttp.ReleaseRequest(req)

	req.Header.SetMethod(http.MethodPost)
	req.SetRequestURI(url)
	req.Header.SetContentType("application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	providerUtils.SetExtraHeaders(ctx, req, extraHeaders, nil)
	req.SetBody(jsonBody)

	startTime := time.Now()
	doErr := providerUtils.DoStreamingRequest(ctx, client, req, resp)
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
		return nil, providerUtils.EnrichError(ctx, providerUtils.NewBifrostOperationError(schemas.ErrProviderDoRequest, doErr), jsonBody, nil, sendBackRawRequest, sendBackRawResponse, latency)
	}

	if resp.StatusCode() != fasthttp.StatusOK {
		defer providerUtils.ReleaseStreamingResponse(ctx, resp)
		respBody := append([]byte(nil), resp.Body()...)
		return nil, providerUtils.EnrichError(ctx, parseAntigravityError(resp, rawModel, schemas.ChatCompletionRequest), jsonBody, respBody, sendBackRawRequest, sendBackRawResponse, latency)
	}

	isResponsesToChatCompletionsFallback := false
	var responsesStreamState *schemas.ChatToResponsesStreamState
	if fallback, ok := ctx.Value(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback).(bool); ok && fallback {
		isResponsesToChatCompletionsFallback = true
		responsesStreamState = schemas.AcquireChatToResponsesStreamState()
	}

	responseChan := make(chan *schemas.BifrostStreamChunk, schemas.DefaultStreamBufferSize)

	go func() {
		defer providerUtils.EnsureStreamFinalizerCalled(ctx, postHookSpanFinalizer)
		defer func() {
			if ctx.Err() == context.Canceled {
				providerUtils.HandleStreamCancellation(ctx, postHookRunner, responseChan, logger, postHookSpanFinalizer, jsonBody)
			} else if ctx.Err() == context.DeadlineExceeded {
				providerUtils.HandleStreamTimeout(ctx, postHookRunner, responseChan, logger, postHookSpanFinalizer, jsonBody)
			}
			if responsesStreamState != nil {
				schemas.ReleaseChatToResponsesStreamState(responsesStreamState)
			}
			providerUtils.CloseStream(ctx, responseChan)
		}()
		defer providerUtils.RecoverStreamPanic(ctx, postHookRunner, responseChan, logger, postHookSpanFinalizer)
		defer providerUtils.ReleaseStreamingResponse(ctx, resp)

		if resp.BodyStream() == nil {
			bifrostErr := providerUtils.NewBifrostOperationError(
				"Provider returned an empty response",
				fmt.Errorf("provider returned an empty response"),
			)
			ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
			providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, providerUtils.EnrichError(ctx, bifrostErr, jsonBody, nil, sendBackRawRequest, sendBackRawResponse, latency), responseChan, logger, postHookSpanFinalizer)
			return
		}

		decompressedReader, releaseGzip := providerUtils.DecompressStreamBody(resp)
		defer releaseGzip()

		decompressedReader, stopIdleTimeout := providerUtils.NewIdleTimeoutReader(decompressedReader, resp.BodyStream(), providerUtils.GetStreamIdleTimeout(ctx), ctx)
		defer stopIdleTimeout()

		stopCancellation := providerUtils.SetupStreamCancellation(ctx, resp.BodyStream(), logger)
		defer stopCancellation()

		sseReader := providerUtils.GetSSEDataReader(ctx, decompressedReader)
		chunkIndex := 0
		lastChunkTime := startTime
		var responseID string
		streamState := gemini.NewGeminiStreamState()
		streamUsage := &schemas.BifrostLLMUsage{}
		ctx.SetValue(schemas.BifrostContextKeyStreamAccumulatedUsage, streamUsage)

		var pendingRawFrames []string
		pendingRawBytes := 0
		rawCaptureTruncated := false
		const maxPendingRawBytes = 1 << 20 // 1 MiB
		queueRawFrame := func(frame string) {
			if pendingRawBytes+len(frame) > maxPendingRawBytes {
				if !rawCaptureTruncated {
					rawCaptureTruncated = true
					if logger != nil {
						logger.Warn("antigravity streamed over %d bytes of frames that produce no client chunk; raw response capture is truncated for this request", maxPendingRawBytes)
					}
				}
				return
			}
			pendingRawFrames = append(pendingRawFrames, frame)
			pendingRawBytes += len(frame)
		}
		drainPendingRawFrames := func() string {
			if len(pendingRawFrames) == 0 {
				return ""
			}
			joined := strings.Join(pendingRawFrames, "\n\n")
			pendingRawFrames = pendingRawFrames[:0]
			pendingRawBytes = 0
			return joined
		}
		var pendingFinalEvent *schemas.BifrostResponsesStreamResponse

	readLoop:
		for {
			if ctx.Err() != nil {
				return
			}
			eventData, readErr := sseReader.ReadDataLine()
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				if ctx.Err() != nil {
					return
				}
				if isResponsesToChatCompletionsFallback && errors.Is(readErr, providerUtils.ErrStreamIdleTimeout) && pendingFinalEvent != nil {
					ctx.SetValue(schemas.BifrostContextKeyStreamParkedAfterFinish, true)
					break
				}
				ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
				if logger != nil {
					logger.Warn("Error reading Antigravity stream: %v", readErr)
				}
				providerUtils.ProcessAndSendError(ctx, postHookRunner, readErr, responseChan, logger, postHookSpanFinalizer)
				return
			}

			geminiResponse, err := parseAntigravityChunk(eventData)
			if err != nil {
				if logger != nil {
					logger.Warn("Failed to process Antigravity stream chunk: %v", err)
				}
				continue
			}

			if geminiResponse == nil {
				continue
			}

			if isResponsesToChatCompletionsFallback && sendBackRawResponse {
				queueRawFrame(string(eventData))
			}

			if geminiResponse.ResponseID != "" && responseID == "" {
				responseID = geminiResponse.ResponseID
			}

			// Antigravity streams emit a trailing metadata-only frame (e.g.
			// {"response":{},"metadata":{"safetySignals":...}}) after the
			// finishReason chunk. It carries no candidates or promptFeedback;
			// passing it to ToBifrostChatCompletionStream would synthesize a
			// spurious MALFORMED_FUNCTION_CALL finish chunk and re-trigger
			// terminal Responses events.
			if len(geminiResponse.Candidates) == 0 && geminiResponse.PromptFeedback == nil {
				if geminiResponse.UsageMetadata == nil || (isResponsesToChatCompletionsFallback && pendingFinalEvent != nil) {
					applyGeminiUsageMetadata(streamUsage, geminiResponse.UsageMetadata)
					continue
				}
			}

			responses, bifrostErr, isLastChunk := geminiResponse.ToBifrostChatCompletionStream(streamState)
			if bifrostErr != nil {
				ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
				providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, providerUtils.EnrichError(ctx, bifrostErr, jsonBody, nil, sendBackRawRequest, sendBackRawResponse, latency), responseChan, logger, postHookSpanFinalizer)
				return
			}

			if isResponsesToChatCompletionsFallback {
				if len(responses) == 0 {
					applyGeminiUsageMetadata(streamUsage, geminiResponse.UsageMetadata)
				}
				for _, response := range responses {
					if response == nil {
						continue
					}
					response.ID = responseID
					if rawModel != "" {
						response.Model = rawModel
					}
					if response.Usage != nil {
						*streamUsage = *response.Usage
					}
					response.ExtraFields = schemas.BifrostResponseExtraFields{
						Provider:    schemas.Antigravity,
						RequestType: schemas.ResponsesStreamRequest,
					}
					convStart := time.Now()
					spreadResponses := response.ToBifrostResponsesStreamResponse(responsesStreamState)
					schemas.AddStreamConvert(ctx, time.Since(convStart))
					rawIdx := providerUtils.ResponsesStreamRawIndex(spreadResponses, 0)
					for j, sr := range spreadResponses {
						if sr == nil {
							continue
						}
						if sr.Type == schemas.ResponsesStreamResponseTypeError {
							errOut := &schemas.BifrostError{
								Type:           schemas.Ptr(string(schemas.ResponsesStreamResponseTypeError)),
								IsBifrostError: false,
								Error:          &schemas.ErrorField{},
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
							providerUtils.ProcessAndSendBifrostError(ctx, postHookRunner, providerUtils.EnrichError(ctx, errOut, jsonBody, nil, sendBackRawRequest, sendBackRawResponse, latency), responseChan, logger, postHookSpanFinalizer)
							return
						}
						sr.ExtraFields.Provider = schemas.Antigravity
						sr.ExtraFields.RequestType = schemas.ResponsesStreamRequest
						sr.ExtraFields.ConvertedRequestType = schemas.ChatCompletionRequest
						sr.ExtraFields.ChunkIndex = sr.SequenceNumber
						if sendBackRawResponse && j == rawIdx {
							if drained := drainPendingRawFrames(); drained != "" {
								sr.ExtraFields.RawResponse = drained
							}
						}
						if sr.Type == schemas.ResponsesStreamResponseTypeCompleted || sr.Type == schemas.ResponsesStreamResponseTypeIncomplete {
							pendingFinalEvent = sr
							providerUtils.SSEEndOnCommentAfterFinish(sseReader)
							continue
						}
						sr.ExtraFields.Latency = time.Since(lastChunkTime).Milliseconds()
						lastChunkTime = time.Now()
						providerUtils.ProcessAndSendResponse(ctx, postHookRunner, providerUtils.GetBifrostResponseForStreamResponse(nil, nil, sr, nil, nil, nil), responseChan, postHookSpanFinalizer)
					}
				}
				continue
			}

			for i, response := range responses {
				if response == nil {
					continue
				}
				isLastDelta := isLastChunk && i == len(responses)-1
				response.ID = responseID
				if rawModel != "" {
					response.Model = rawModel
				}
				if response.Usage != nil {
					*streamUsage = *response.Usage
				}
				response.ExtraFields = schemas.BifrostResponseExtraFields{
					ChunkIndex: chunkIndex,
					Latency:    time.Since(lastChunkTime).Milliseconds(),
					Provider:   schemas.Antigravity,
				}
				if isLastDelta {
					ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
				}
				if sendBackRawRequest {
					providerUtils.ParseAndSetRawRequest(&response.ExtraFields, jsonBody)
				}
				if sendBackRawResponse && i == len(responses)-1 {
					response.ExtraFields.RawResponse = string(eventData)
				}

				lastChunkTime = time.Now()
				chunkIndex++

				if isLastDelta {
					response.ExtraFields.Latency = time.Since(startTime).Milliseconds()
					ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
					providerUtils.ProcessAndSendResponse(ctx, postHookRunner, providerUtils.GetBifrostResponseForStreamResponse(nil, response, nil, nil, nil, nil), responseChan, postHookSpanFinalizer)
					break readLoop
				}

				// Process response through post-hooks and send to channel
				providerUtils.ProcessAndSendResponse(ctx, postHookRunner, providerUtils.GetBifrostResponseForStreamResponse(nil, response, nil, nil, nil, nil), responseChan, postHookSpanFinalizer)
			}
		}

		if isResponsesToChatCompletionsFallback && ctx.Err() == nil {
			if pendingFinalEvent == nil {
				final := providerUtils.CreateBifrostChatCompletionChunkResponse(responseID, streamUsage, schemas.Ptr("stop"), chunkIndex, rawModel, 0)
				final.ExtraFields.Provider = schemas.Antigravity
				final.ExtraFields.RequestType = schemas.ResponsesStreamRequest
				convStart := time.Now()
				spreadResponses := final.ToBifrostResponsesStreamResponse(responsesStreamState)
				schemas.AddStreamConvert(ctx, time.Since(convStart))
				for _, sr := range spreadResponses {
					if sr == nil {
						continue
					}
					sr.ExtraFields.Provider = schemas.Antigravity
					sr.ExtraFields.RequestType = schemas.ResponsesStreamRequest
					sr.ExtraFields.ConvertedRequestType = schemas.ChatCompletionRequest
					sr.ExtraFields.ChunkIndex = sr.SequenceNumber
					if sr.Type == schemas.ResponsesStreamResponseTypeCompleted || sr.Type == schemas.ResponsesStreamResponseTypeIncomplete {
						pendingFinalEvent = sr
						continue
					}
					sr.ExtraFields.Latency = time.Since(lastChunkTime).Milliseconds()
					lastChunkTime = time.Now()
					providerUtils.ProcessAndSendResponse(ctx, postHookRunner, providerUtils.GetBifrostResponseForStreamResponse(nil, nil, sr, nil, nil, nil), responseChan, postHookSpanFinalizer)
				}
			}
			if pendingFinalEvent != nil {
				if pendingFinalEvent.Response != nil && (streamUsage.PromptTokens > 0 || streamUsage.CompletionTokens > 0 || streamUsage.TotalTokens > 0) {
					pendingFinalEvent.Response.Usage = streamUsage.ToResponsesResponseUsage()
				}
				if sendBackRawRequest {
					providerUtils.ParseAndSetRawRequest(&pendingFinalEvent.ExtraFields, jsonBody)
				}
				if sendBackRawResponse {
					if trailing := drainPendingRawFrames(); trailing != "" {
						if existing, ok := pendingFinalEvent.ExtraFields.RawResponse.(string); ok && existing != "" {
							pendingFinalEvent.ExtraFields.RawResponse = existing + "\n\n" + trailing
						} else {
							pendingFinalEvent.ExtraFields.RawResponse = trailing
						}
					}
				}
				pendingFinalEvent.ExtraFields.Provider = schemas.Antigravity
				pendingFinalEvent.ExtraFields.RequestType = schemas.ResponsesStreamRequest
				pendingFinalEvent.ExtraFields.ConvertedRequestType = schemas.ChatCompletionRequest
				pendingFinalEvent.ExtraFields.ChunkIndex = pendingFinalEvent.SequenceNumber
				pendingFinalEvent.ExtraFields.Latency = time.Since(startTime).Milliseconds()
				ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
				providerUtils.ProcessAndSendResponse(ctx, postHookRunner, providerUtils.GetBifrostResponseForStreamResponse(nil, nil, pendingFinalEvent, nil, nil, nil), responseChan, postHookSpanFinalizer)
			}
		}
	}()

	return responseChan, nil
}

// parseAntigravityChunk unmarshals an Antigravity SSE data payload into GenerateContentResponse.
func parseAntigravityChunk(data []byte) (*gemini.GenerateContentResponse, error) {
	if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
		return nil, nil
	}

	var chunk AntigravitySSEChunk
	if err := sonic.Unmarshal(data, &chunk); err == nil {
		if chunk.Response != nil {
			return chunk.Response, nil
		}
		if len(chunk.Candidates) > 0 {
			return &gemini.GenerateContentResponse{
				Candidates:    chunk.Candidates,
				UsageMetadata: chunk.UsageMetadata,
			}, nil
		}
		if chunk.Markdown != "" {
			return &gemini.GenerateContentResponse{
				Candidates: []*gemini.Candidate{
					{
						Content: &gemini.Content{
							Role: "model",
							Parts: []*gemini.Part{
								{Text: chunk.Markdown},
							},
						},
					},
				},
				UsageMetadata: chunk.UsageMetadata,
			}, nil
		}
	}

	// Try direct GenerateContentResponse unmarshal
	var direct gemini.GenerateContentResponse
	if err := sonic.Unmarshal(data, &direct); err == nil && len(direct.Candidates) > 0 {
		return &direct, nil
	}

	return nil, fmt.Errorf("unknown Antigravity stream chunk format: %s", string(data))
}

// mergeGeminiResponses accumulates streaming chunks into a single response.
func mergeGeminiResponses(target *gemini.GenerateContentResponse, source *gemini.GenerateContentResponse) {
	if source == nil {
		return
	}
	if target.ResponseID == "" && source.ResponseID != "" {
		target.ResponseID = source.ResponseID
	}
	if target.ModelVersion == "" && source.ModelVersion != "" {
		target.ModelVersion = source.ModelVersion
	}
	if source.UsageMetadata != nil {
		target.UsageMetadata = source.UsageMetadata
	}
	if len(source.Candidates) > 0 {
		if len(target.Candidates) == 0 {
			target.Candidates = append(target.Candidates, source.Candidates[0])
		} else {
			targetCandidate := target.Candidates[0]
			sourceCandidate := source.Candidates[0]
			if sourceCandidate.FinishReason != "" {
				targetCandidate.FinishReason = sourceCandidate.FinishReason
			}
			if sourceCandidate.Content != nil {
				if targetCandidate.Content == nil {
					targetCandidate.Content = sourceCandidate.Content
				} else {
					targetCandidate.Content.Parts = append(targetCandidate.Content.Parts, sourceCandidate.Content.Parts...)
				}
			}
		}
	}
}

func applyGeminiUsageMetadata(dst *schemas.BifrostLLMUsage, src *gemini.GenerateContentResponseUsageMetadata) {
	if dst == nil || src == nil {
		return
	}
	dst.PromptTokens = int(src.PromptTokenCount)
	dst.CompletionTokens = int(src.CandidatesTokenCount)
	dst.TotalTokens = int(src.TotalTokenCount)
	if src.CachedContentTokenCount > 0 {
		dst.PromptTokensDetails = &schemas.ChatPromptTokensDetails{
			CachedReadTokens: int(src.CachedContentTokenCount),
		}
	}
}
