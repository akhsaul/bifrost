package traycer

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/providers/gemini"
	"github.com/maximhq/bifrost/core/providers/openai"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

// ChatCompletion handles non-streaming chat requests, dispatching to Gemini or OpenAI endpoint.
func (provider *TraycerProvider) ChatCompletion(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostChatRequest) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	if request == nil || request.Model == "" {
		return nil, providerUtils.NewBifrostOperationError("model is required", nil)
	}

	token, bErr := provider.resolveAccessToken(ctx, key)
	if bErr != nil {
		return nil, provider.enrichChatTokenError(ctx, bErr, request)
	}

	accountContext := DefaultAccountContext
	if key.TraycerKeyConfig != nil && key.TraycerKeyConfig.AccountContext != "" {
		accountContext = key.TraycerKeyConfig.AccountContext
	}

	resp, err := provider.doChatCompletion(ctx, token, accountContext, key, request)
	if err != nil && isUnauthorizedError(err) && provider.invalidateAccessToken(key) {
		token, bErr = provider.resolveAccessToken(ctx, key)
		if bErr != nil {
			return nil, provider.enrichChatTokenError(ctx, bErr, request)
		}
		return provider.doChatCompletion(ctx, token, accountContext, key, request)
	}
	return resp, err
}

func (provider *TraycerProvider) doChatCompletion(ctx *schemas.BifrostContext, token, accountContext string, key schemas.Key, request *schemas.BifrostChatRequest) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	if IsGeminiModel(request.Model, "") {
		return provider.handleGeminiChatCompletion(ctx, token, accountContext, key, request)
	}
	return provider.handleOpenAIChatCompletion(ctx, token, accountContext, key, request)
}

// ChatCompletionStream handles streaming chat requests via SSE.
func (provider *TraycerProvider) ChatCompletionStream(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, postHookSpanFinalizer func(context.Context), key schemas.Key, request *schemas.BifrostChatRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	if request == nil || request.Model == "" {
		return nil, providerUtils.NewBifrostOperationError("model is required", nil)
	}

	token, bErr := provider.resolveAccessToken(ctx, key)
	if bErr != nil {
		return nil, provider.enrichChatTokenError(ctx, bErr, request)
	}

	accountContext := DefaultAccountContext
	if key.TraycerKeyConfig != nil && key.TraycerKeyConfig.AccountContext != "" {
		accountContext = key.TraycerKeyConfig.AccountContext
	}

	stream, err := provider.doChatCompletionStream(ctx, postHookRunner, postHookSpanFinalizer, token, accountContext, key, request)
	if err != nil && isUnauthorizedError(err) && provider.invalidateAccessToken(key) {
		token, bErr = provider.resolveAccessToken(ctx, key)
		if bErr != nil {
			return nil, provider.enrichChatTokenError(ctx, bErr, request)
		}
		return provider.doChatCompletionStream(ctx, postHookRunner, postHookSpanFinalizer, token, accountContext, key, request)
	}
	return stream, err
}

func (provider *TraycerProvider) doChatCompletionStream(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, postHookSpanFinalizer func(context.Context), token, accountContext string, key schemas.Key, request *schemas.BifrostChatRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	if IsGeminiModel(request.Model, "") {
		return provider.handleGeminiChatCompletionStream(ctx, postHookRunner, postHookSpanFinalizer, token, accountContext, key, request)
	}
	return provider.handleOpenAIChatCompletionStream(ctx, postHookRunner, postHookSpanFinalizer, token, accountContext, key, request)
}

func (provider *TraycerProvider) enrichChatTokenError(ctx *schemas.BifrostContext, bErr *schemas.BifrostError, request *schemas.BifrostChatRequest) *schemas.BifrostError {
	if bErr == nil {
		return nil
	}
	var jsonData []byte
	if providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest) && request != nil {
		if IsGeminiModel(request.Model, "") {
			jsonData, _ = providerUtils.CheckContextAndGetRequestBody(ctx, request, func() (providerUtils.RequestBodyWithExtraParams, error) {
				return gemini.ToGeminiChatCompletionRequest(ctx, request)
			})
		} else {
			jsonData, _ = providerUtils.CheckContextAndGetRequestBody(ctx, request, func() (providerUtils.RequestBodyWithExtraParams, error) {
				return openai.ToOpenAIChatRequest(ctx, request), nil
			})
		}
	}
	existingRawResp := bErr.ExtraFields.RawResponse
	enriched := providerUtils.EnrichError(ctx, bErr, jsonData, nil, provider.sendBackRawRequest, provider.sendBackRawResponse)
	if providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse) && enriched.ExtraFields.RawResponse == nil {
		enriched.ExtraFields.RawResponse = existingRawResp
	}
	return enriched
}

// handleGeminiChatCompletion executes a unary request against /inference/gemini/models/{model}:generateContent
func (provider *TraycerProvider) handleGeminiChatCompletion(ctx *schemas.BifrostContext, token, accountContext string, key schemas.Key, request *schemas.BifrostChatRequest) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	jsonData, err := providerUtils.CheckContextAndGetRequestBody(
		ctx,
		request,
		func() (providerUtils.RequestBodyWithExtraParams, error) {
			return gemini.ToGeminiChatCompletionRequest(ctx, request)
		})
	if err != nil {
		return nil, err
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	urlPath := providerUtils.GetPathFromContext(ctx, "/inference/gemini/models/"+request.Model+":generateContent")
	reqURL := provider.networkConfig.BaseURL + urlPath
	req.SetRequestURI(reqURL)
	req.Header.SetMethod(http.MethodPost)
	req.Header.SetContentType("application/json")
	SetInferenceHeaders(req, token, accountContext, extractUserQuery(request))
	providerUtils.SetExtraHeaders(ctx, req, provider.networkConfig.ExtraHeaders, nil)
	req.SetBody(jsonData)

	latency, bifrostErr, wait := providerUtils.MakeRequestWithContext(ctx, provider.client, req, resp)
	defer wait()
	if bifrostErr != nil {
		return nil, bifrostErr
	}

	providerResponseHeaders := providerUtils.ExtractProviderResponseHeaders(resp)
	if providerResponseHeaders != nil {
		ctx.SetValue(schemas.BifrostContextKeyProviderResponseHeaders, providerResponseHeaders)
	}

	if resp.StatusCode() != fasthttp.StatusOK {
		return nil, providerUtils.EnrichError(ctx, parseTraycerErrorWithMetadata(resp, schemas.ChatCompletionRequest, request.Model), jsonData, resp.Body(), provider.sendBackRawRequest, provider.sendBackRawResponse, latency)
	}

	var geminiResp gemini.GenerateContentResponse
	if err := sonic.Unmarshal(resp.Body(), &geminiResp); err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusBadGateway}[0],
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("failed to parse Gemini response: %v", err)},
		}
	}

	bifrostResponse := geminiResp.ToBifrostChatResponse()
	if bifrostResponse == nil {
		bifrostResponse = &schemas.BifrostChatResponse{}
	}
	bifrostResponse.ExtraFields.Latency = latency.Milliseconds()
	bifrostResponse.ExtraFields.ProviderResponseHeaders = providerResponseHeaders

	if providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest) {
		providerUtils.ParseAndSetRawRequest(&bifrostResponse.ExtraFields, jsonData)
	}
	if providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse) {
		bifrostResponse.ExtraFields.RawResponse = append([]byte(nil), resp.Body()...)
	}

	return bifrostResponse, nil
}

// handleGeminiChatCompletionStream executes a streaming request against /inference/gemini/models/{model}:streamGenerateContent?alt=sse
func (provider *TraycerProvider) handleGeminiChatCompletionStream(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, postHookSpanFinalizer func(context.Context), token, accountContext string, key schemas.Key, request *schemas.BifrostChatRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	jsonData, err := providerUtils.CheckContextAndGetRequestBody(
		ctx,
		request,
		func() (providerUtils.RequestBodyWithExtraParams, error) {
			return gemini.ToGeminiChatCompletionRequest(ctx, request)
		})
	if err != nil {
		return nil, err
	}

	headers := map[string]string{
		"Authorization":             "Bearer " + token,
		"x-traycer-account-context": accountContext,
		"x-traycer-message-id":      GenerateMessageID(),
		"Accept":                    "text/event-stream",
		"Cache-Control":             "no-cache",
	}
	if query := extractUserQuery(request); query != "" {
		headers["x-traycer-user-query"] = SetQueryHeader(query)
	}

	urlPath := providerUtils.GetPathFromContext(ctx, "/inference/gemini/models/"+request.Model+":streamGenerateContent?alt=sse")
	streamURL := provider.networkConfig.BaseURL + urlPath

	return gemini.HandleGeminiChatCompletionStream(
		ctx,
		provider.streamingClient,
		streamURL,
		jsonData,
		headers,
		provider.networkConfig.ExtraHeaders,
		provider.networkConfig.StreamIdleTimeoutInSeconds,
		providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest),
		providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse),
		schemas.Traycer,
		request.Model,
		postHookRunner,
		nil,
		provider.logger,
		postHookSpanFinalizer,
	)
}

// handleOpenAIChatCompletion executes a unary request against /inference/openai/chat/completions
func (provider *TraycerProvider) handleOpenAIChatCompletion(ctx *schemas.BifrostContext, token, accountContext string, key schemas.Key, request *schemas.BifrostChatRequest) (*schemas.BifrostChatResponse, *schemas.BifrostError) {
	authKey := key
	authKey.Value = *schemas.NewSecretVar(token)

	urlPath := providerUtils.GetPathFromContext(ctx, "/inference/openai/chat/completions")
	chatURL := provider.networkConfig.BaseURL + urlPath

	extraHeaders := make(map[string]schemas.SecretVar)
	for k, v := range provider.networkConfig.ExtraHeaders {
		extraHeaders[k] = v
	}
	extraHeaders["x-traycer-account-context"] = *schemas.NewSecretVar(accountContext)
	extraHeaders["x-traycer-message-id"] = *schemas.NewSecretVar(GenerateMessageID())
	if q := extractUserQuery(request); q != "" {
		extraHeaders["x-traycer-user-query"] = *schemas.NewSecretVar(SetQueryHeader(q))
	}

	return openai.HandleOpenAIChatCompletionRequest(
		ctx,
		provider.client,
		chatURL,
		request,
		openai.BearerAuthHeader(authKey),
		extraHeaders,
		providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest),
		providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse),
		schemas.Traycer,
		nil,
		parseTraycerError,
		nil,
		provider.logger,
	)
}

// handleOpenAIChatCompletionStream executes a streaming request against /inference/openai/chat/completions
func (provider *TraycerProvider) handleOpenAIChatCompletionStream(ctx *schemas.BifrostContext, postHookRunner schemas.PostHookRunner, postHookSpanFinalizer func(context.Context), token, accountContext string, key schemas.Key, request *schemas.BifrostChatRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	authKey := key
	authKey.Value = *schemas.NewSecretVar(token)

	urlPath := providerUtils.GetPathFromContext(ctx, "/inference/openai/chat/completions")
	chatURL := provider.networkConfig.BaseURL + urlPath

	extraHeaders := make(map[string]schemas.SecretVar)
	for k, v := range provider.networkConfig.ExtraHeaders {
		extraHeaders[k] = v
	}
	extraHeaders["x-traycer-account-context"] = *schemas.NewSecretVar(accountContext)
	extraHeaders["x-traycer-message-id"] = *schemas.NewSecretVar(GenerateMessageID())
	if q := extractUserQuery(request); q != "" {
		extraHeaders["x-traycer-user-query"] = *schemas.NewSecretVar(SetQueryHeader(q))
	}

	return openai.HandleOpenAIChatCompletionStreaming(
		ctx,
		provider.streamingClient,
		chatURL,
		request,
		openai.BearerAuthHeader(authKey),
		extraHeaders,
		provider.networkConfig.StreamIdleTimeoutInSeconds,
		providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest),
		providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse),
		schemas.Traycer,
		postHookRunner,
		nil,
		nil,
		parseTraycerError,
		nil,
		nil,
		nil,
		provider.logger,
		postHookSpanFinalizer,
	)
}

func extractUserQuery(request *schemas.BifrostChatRequest) string {
	if request == nil || len(request.Input) == 0 {
		return ""
	}
	for i := len(request.Input) - 1; i >= 0; i-- {
		msg := request.Input[i]
		if (msg.Role == schemas.ChatMessageRoleUser || msg.Role == "user") && msg.Content != nil {
			if msg.Content.ContentStr != nil {
				if str := strings.TrimSpace(*msg.Content.ContentStr); str != "" {
					return str
				}
			}
			if len(msg.Content.ContentBlocks) > 0 {
				var sb strings.Builder
				for _, block := range msg.Content.ContentBlocks {
					if block.Text != nil {
						sb.WriteString(*block.Text)
					}
				}
				if str := strings.TrimSpace(sb.String()); str != "" {
					return str
				}
			}
		}
	}
	return ""
}

func SetQueryHeader(query string) string {
	if query == "" {
		return ""
	}
	return base64.StdEncoding.EncodeToString([]byte(query))
}
