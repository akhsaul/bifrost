package kiro

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

// ListModels retrieves available Kiro models from KiroControlPlaneBearerService.ListAvailableModels.
func (provider *KiroProvider) ListModels(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostListModelsRequest,
) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.Kiro, provider.customProviderConfig, schemas.ListModelsRequest); err != nil {
		return nil, err
	}

	if len(keys) == 0 {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(fasthttp.StatusUnauthorized),
			Error:      &schemas.ErrorField{Message: "kiro: no keys configured"},
		}
	}

	return providerUtils.HandleMultipleListModelsRequests(
		ctx,
		keys,
		request,
		provider.listModelsByKey,
	)
}

func (provider *KiroProvider) listModelsByKey(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostListModelsRequest,
) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	creds, bErr := provider.resolveCredentials(ctx, key)
	if bErr != nil {
		return nil, bErr
	}

	resp, bErr := provider.doListModels(ctx, creds, key, request)
	if bErr != nil && isUnauthorizedError(bErr) && provider.invalidateAccessToken(key) {
		creds, bErr = provider.resolveCredentials(ctx, key)
		if bErr != nil {
			return nil, bErr
		}
		return provider.doListModels(ctx, creds, key, request)
	}
	return resp, bErr
}

func (provider *KiroProvider) doListModels(
	ctx *schemas.BifrostContext,
	creds *kiroTokenEntry,
	key schemas.Key,
	request *schemas.BifrostListModelsRequest,
) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	unfiltered := request != nil && request.Unfiltered
	profileARN := strings.TrimSpace(creds.ProfileARN)
	if profileARN == "" {
		profileARN = DefaultProfileARN
	}

	reqBody := KiroListModelsRequest{
		Origin:     DefaultOrigin,
		ProfileARN: profileARN,
	}
	bodyBytes, err := sonic.Marshal(reqBody)
	if err != nil {
		return nil, newConfigurationError(fmt.Sprintf("kiro: failed to marshal list models request: %v", err))
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	reqURL := provider.managementBaseURL + "/?origin=" + DefaultOrigin + "&profileArn=" + url.QueryEscape(profileARN)
	req.SetRequestURI(reqURL)
	req.Header.SetMethod(http.MethodPost)
	SetControlPlaneHeaders(req, creds.AccessToken)
	providerUtils.SetExtraHeaders(ctx, req, provider.networkConfig.ExtraHeaders, nil)
	req.SetBody(bodyBytes)

	startTime := time.Now()
	if err := provider.client.DoTimeout(req, resp, time.Duration(provider.networkConfig.DefaultRequestTimeoutInSeconds)*time.Second); err != nil {
		return nil, providerUtils.EnrichError(
			ctx,
			providerUtils.NewBifrostUpstreamConnectionError(schemas.ErrProviderDoRequest, err),
			bodyBytes,
			nil,
			false,
			false,
			time.Since(startTime),
		)
	}
	latency := time.Since(startTime)

	if resp.StatusCode() != fasthttp.StatusOK {
		return nil, providerUtils.EnrichError(
			ctx,
			ParseKiroError(resp, schemas.ListModelsRequest, ""),
			bodyBytes,
			resp.Body(),
			false,
			false,
			latency,
		)
	}

	var kiroResp KiroListModelsResponse
	if err := sonic.Unmarshal(resp.Body(), &kiroResp); err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("kiro: failed to parse model list response: %v", err)},
		}
	}

	pipeline := &providerUtils.ListModelsPipeline{
		AllowedModels:     key.Models,
		BlacklistedModels: key.BlacklistedModels,
		Aliases:           key.Aliases,
		Unfiltered:        unfiltered,
		ProviderKey:       schemas.Kiro,
		MatchFns:          providerUtils.DefaultMatchFns(),
	}

	out := &schemas.BifrostListModelsResponse{
		Data: make([]schemas.Model, 0, len(kiroResp.Models)),
	}
	out.ExtraFields.Latency = latency.Milliseconds()
	out.ExtraFields.Provider = schemas.Kiro

	if !unfiltered && pipeline.ShouldEarlyExit() {
		return out, nil
	}

	included := make(map[string]bool)
	for _, m := range kiroResp.Models {
		id := strings.TrimSpace(m.ModelID)
		if id == "" {
			continue
		}
		for _, result := range pipeline.FilterModel(id) {
			resolvedKey := strings.ToLower(result.ResolvedID)
			if included[resolvedKey] {
				continue
			}
			name := strings.TrimSpace(m.ModelName)
			if name == "" {
				name = id
			}
			model := schemas.Model{
				ID:   string(schemas.Kiro) + "/" + result.ResolvedID,
				Name: schemas.Ptr(name),
			}
			if m.Description != "" {
				desc := m.Description
				model.Description = &desc
			}
			if m.TokenLimits != nil {
				if m.TokenLimits.MaxInputTokens > 0 {
					maxIn := m.TokenLimits.MaxInputTokens
					model.ContextLength = &maxIn
					model.MaxInputTokens = &maxIn
				}
				if m.TokenLimits.MaxOutputTokens > 0 {
					maxOut := m.TokenLimits.MaxOutputTokens
					model.MaxOutputTokens = &maxOut
				}
			}
			if result.AliasValue != "" {
				model.Alias = schemas.Ptr(result.AliasValue)
			}
			out.Data = append(out.Data, model)
			included[resolvedKey] = true
		}
	}

	out.Data = append(out.Data, pipeline.BackfillModels(included)...)
	return out, nil
}
