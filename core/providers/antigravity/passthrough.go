package antigravity

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"github.com/valyala/fasthttp"
)

// buildPassthroughRequest populates fasthttpReq with the proxy's incoming headers and body,
// replacing only Authorization with the Bifrost key's token and syncing the JSON "project" field.
func buildPassthroughRequest(
	ctx *schemas.BifrostContext,
	fasthttpReq *fasthttp.Request,
	req *schemas.BifrostPassthroughRequest,
	reqURL string,
	token string,
	projectID string,
) []byte {
	fasthttpReq.Header.SetMethod(req.Method)
	fasthttpReq.SetRequestURI(reqURL)
	fasthttpReq.Header.Set("Authorization", "Bearer "+token)

	for k, v := range req.SafeHeaders {
		lk := strings.ToLower(k)
		if lk == "authorization" || lk == "proxy-authorization" || lk == "host" {
			continue
		}
		fasthttpReq.Header.Set(k, v)
	}

	body := injectAntigravityProject(req.Body, projectID)
	body = CustomizeAntigravitySystemInstruction(body)
	req.Body = body
	fasthttpReq.SetBody(body)

	providerUtils.SnapshotOutgoingHeaders(ctx, fasthttpReq)
	return body
}

// Passthrough executes a non-streaming passthrough request to the Antigravity backend.
func (provider *AntigravityProvider) Passthrough(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	req *schemas.BifrostPassthroughRequest,
) (*schemas.BifrostPassthroughResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.Antigravity, provider.customProviderConfig, schemas.PassthroughRequest); err != nil {
		return nil, err
	}

	token, projectID, bifrostErr := GetAccessTokenAndProject(ctx, provider.client, key, provider.networkConfig.BaseURL, provider.logger)
	if bifrostErr != nil {
		return nil, bifrostErr
	}

	reqURL, err := providerUtils.BuildPassthroughURL(provider.networkConfig.BaseURL, req.Path, req.RawQuery)
	if err != nil {
		return nil, providerUtils.NewBifrostBadRequestError(err.Error())
	}

	fasthttpReq := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseResponse(resp)
	defer fasthttp.ReleaseRequest(fasthttpReq)

	body := buildPassthroughRequest(ctx, fasthttpReq, req, reqURL, token, projectID)

	latency, bifrostErr, wait := providerUtils.MakeRequestWithContext(ctx, provider.client, fasthttpReq, resp)
	defer wait()
	if bifrostErr != nil {
		return nil, bifrostErr
	}

	headers := providerUtils.ExtractPassthroughProviderResponseHeaders(resp)
	ctx.SetValue(schemas.BifrostContextKeyProviderResponseHeaders, headers)

	respBody, err := providerUtils.CheckAndDecodeBody(resp)
	if err != nil {
		return nil, providerUtils.NewBifrostOperationError("failed to decode response body", err)
	}

	var passthroughUsage *schemas.BifrostPassthroughUsage
	if resp.StatusCode() >= 200 && resp.StatusCode() < 300 {
		passthroughUsage = ExtractAntigravityPassthroughUsage(req.Path, body, respBody)
	}

	bifrostResponse := &schemas.BifrostPassthroughResponse{
		StatusCode: resp.StatusCode(),
		Headers:    headers,
		Body:       respBody,
		ExtraFields: schemas.BifrostResponseExtraFields{
			Latency:                 latency.Milliseconds(),
			ProviderResponseHeaders: headers,
			PassthroughPath:         req.Path,
			RawRequest:              body,
		},
		PassthroughUsage: passthroughUsage,
	}

	return bifrostResponse, nil
}

// lazyGzipStreamReader initializes pooled gzip decompression on first Read() inside the
// streaming goroutine (while idle timeout and cancellation are active) and forwards Close()
// to the underlying stream so cancellation unblocks reads immediately.
type lazyGzipStreamReader struct {
	resp      *fasthttp.Response
	raw       io.Reader
	mu        sync.Mutex
	inited    bool
	reader    io.Reader
	releaseFn func()
}

func (r *lazyGzipStreamReader) Read(p []byte) (int, error) {
	if !r.inited {
		r.mu.Lock()
		if !r.inited {
			decompressed, release := providerUtils.DecompressStreamBody(r.resp)
			r.reader = decompressed
			r.releaseFn = release
			r.inited = true
		}
		r.mu.Unlock()
	}
	return r.reader.Read(p)
}

func (r *lazyGzipStreamReader) Close() error {
	if closer, ok := r.raw.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

func (r *lazyGzipStreamReader) Release() {
	r.mu.Lock()
	fn := r.releaseFn
	r.releaseFn = nil
	r.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// PassthroughStream executes a streaming passthrough request to the Antigravity backend.
func (provider *AntigravityProvider) PassthroughStream(
	ctx *schemas.BifrostContext,
	postHookRunner schemas.PostHookRunner,
	postHookSpanFinalizer func(context.Context),
	key schemas.Key,
	req *schemas.BifrostPassthroughRequest,
) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.Antigravity, provider.customProviderConfig, schemas.PassthroughStreamRequest); err != nil {
		return nil, err
	}

	token, projectID, bifrostErr := GetAccessTokenAndProject(ctx, provider.client, key, provider.networkConfig.BaseURL, provider.logger)
	if bifrostErr != nil {
		return nil, bifrostErr
	}

	reqURL, err := providerUtils.BuildPassthroughURL(provider.networkConfig.BaseURL, req.Path, req.RawQuery)
	if err != nil {
		return nil, providerUtils.NewBifrostBadRequestError(err.Error())
	}

	startTime := time.Now()

	fasthttpReq := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	resp.StreamBody = true
	defer fasthttp.ReleaseRequest(fasthttpReq)

	body := buildPassthroughRequest(ctx, fasthttpReq, req, reqURL, token, projectID)

	activeClient := providerUtils.PrepareResponseStreaming(ctx, provider.streamingClient, resp)
	err = providerUtils.DoStreamingRequest(ctx, activeClient, fasthttpReq, resp)
	latency := time.Since(startTime)
	if err != nil {
		providerUtils.ReleaseStreamingResponse(ctx, resp)
		if errors.Is(err, context.Canceled) {
			return nil, providerUtils.SetErrorLatency(&schemas.BifrostError{
				IsBifrostError: false,
				Error: &schemas.ErrorField{
					Type:    schemas.Ptr(schemas.RequestCancelled),
					Message: schemas.ErrRequestCancelled,
					Error:   err,
				},
			}, latency)
		}
		if errors.Is(err, fasthttp.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) {
			return nil, providerUtils.SetErrorLatency(providerUtils.NewBifrostTimeoutError(schemas.ErrProviderRequestTimedOut, err), latency)
		}
		return nil, providerUtils.SetErrorLatency(providerUtils.NewBifrostUpstreamConnectionError(schemas.ErrProviderDoRequest, err), latency)
	}

	headers := providerUtils.ExtractPassthroughProviderResponseHeaders(resp)
	ctx.SetValue(schemas.BifrostContextKeyProviderResponseHeaders, headers)

	bodyStream := resp.BodyStream()
	if bodyStream == nil {
		providerUtils.ReleaseStreamingResponse(ctx, resp)
		return nil, providerUtils.NewBifrostOperationError(
			"provider returned an empty stream body",
			fmt.Errorf("provider returned an empty stream body"),
		)
	}

	var streamReader io.Reader = bodyStream
	var onClose func()
	if strings.Contains(strings.ToLower(string(resp.Header.Peek("Content-Encoding"))), "gzip") {
		lazy := &lazyGzipStreamReader{
			resp: resp,
			raw:  bodyStream,
		}
		streamReader = lazy
		onClose = lazy.Release
	}

	providerUtils.SetStreamIdleTimeoutIfEmpty(ctx, provider.networkConfig.StreamIdleTimeoutInSeconds)

	return providerUtils.StreamPassthrough(
		ctx, postHookRunner, postHookSpanFinalizer, resp, streamReader,
		providerUtils.PassthroughStreamParams{
			StatusCode:           resp.StatusCode(),
			Headers:              headers,
			Path:                 req.Path,
			RawRequest:           body,
			CancellationBody:     body,
			StartTime:            startTime,
			FrameSSEForPostHooks: true,
			Logger:               provider.logger,
			HasUsage:             HasAntigravityPassthroughUsage,
			OnClose:              onClose,
			Observe: func(event []byte) *schemas.BifrostPassthroughUsage {
				return ExtractAntigravityPassthroughUsage(req.Path, body, event)
			},
		},
	), nil
}

// injectAntigravityProject ensures the request body matches the authenticated key's project ID
// when present in the JSON payload.
func injectAntigravityProject(body []byte, projectID string) []byte {
	if len(body) == 0 || projectID == "" {
		return body
	}
	if !gjson.GetBytes(body, "project").Exists() {
		return body
	}
	newBody, err := sjson.SetBytes(body, "project", projectID)
	if err != nil {
		return body
	}
	return newBody
}

// HasAntigravityPassthroughUsage reports whether an SSE chunk or response body contains usageMetadata.
func HasAntigravityPassthroughUsage(event []byte) bool {
	return providerUtils.GetJSONField(event, "response.usageMetadata").Exists() ||
		providerUtils.GetJSONField(event, "usageMetadata").Exists()
}

// ExtractAntigravityPassthroughUsage parses prompt token, completion token, total token,
// and cached content token count from an Antigravity response payload or SSE chunk.
func ExtractAntigravityPassthroughUsage(_ string, _, body []byte) *schemas.BifrostPassthroughUsage {
	usageMeta := providerUtils.GetJSONField(body, "response.usageMetadata")
	if !usageMeta.Exists() {
		usageMeta = providerUtils.GetJSONField(body, "usageMetadata")
	}
	if !usageMeta.Exists() {
		return nil
	}

	promptTokens := int(usageMeta.Get("promptTokenCount").Int())
	candidatesTokens := int(usageMeta.Get("candidatesTokenCount").Int())
	totalTokens := int(usageMeta.Get("totalTokenCount").Int())
	cachedTokens := int(usageMeta.Get("cachedContentTokenCount").Int())

	llmUsage := &schemas.BifrostLLMUsage{
		PromptTokens:     promptTokens,
		CompletionTokens: candidatesTokens,
		TotalTokens:      totalTokens,
	}
	if cachedTokens > 0 {
		llmUsage.PromptTokensDetails = &schemas.ChatPromptTokensDetails{
			CachedReadTokens: cachedTokens,
		}
	}

	return &schemas.BifrostPassthroughUsage{
		LLMUsage: llmUsage,
	}
}
