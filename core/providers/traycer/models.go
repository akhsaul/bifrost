package traycer

import (
	"github.com/bytedance/sonic"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

// ListModels performs a list models request to Traycer's API.
func (provider *TraycerProvider) ListModels(ctx *schemas.BifrostContext, keys []schemas.Key, request *schemas.BifrostListModelsRequest) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	if len(keys) == 0 {
		// Use empty synthetic key to trigger default credential resolution
		keys = []schemas.Key{{}}
	}

	return providerUtils.HandleMultipleListModelsRequests(
		ctx,
		keys,
		request,
		provider.listModelsByKey,
	)
}

func (provider *TraycerProvider) listModelsByKey(ctx *schemas.BifrostContext, key schemas.Key, request *schemas.BifrostListModelsRequest) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	token, bErr := provider.resolveAccessToken(ctx, key)
	if bErr != nil {
		return nil, bErr
	}

	resp, err := provider.doListModelsByKey(ctx, token, key, request)
	if err != nil && isUnauthorizedError(err) && provider.invalidateAccessToken(key) {
		token, bErr = provider.resolveAccessToken(ctx, key)
		if bErr != nil {
			return nil, bErr
		}
		return provider.doListModelsByKey(ctx, token, key, request)
	}
	return resp, err
}

func (provider *TraycerProvider) doListModelsByKey(ctx *schemas.BifrostContext, token string, key schemas.Key, request *schemas.BifrostListModelsRequest) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	unfiltered := request != nil && request.Unfiltered

	accountContext := DefaultAccountContext
	if key.TraycerKeyConfig != nil && key.TraycerKeyConfig.AccountContext != "" {
		accountContext = key.TraycerKeyConfig.AccountContext
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	urlPath := providerUtils.GetPathFromContext(ctx, "/api/traycer/models?nativeProviders=gemini")
	reqURL := provider.networkConfig.BaseURL + urlPath
	req.SetRequestURI(reqURL)
	req.Header.SetMethod(fasthttp.MethodGet)
	SetInferenceHeaders(req, token, accountContext, "")
	providerUtils.SetExtraHeaders(ctx, req, provider.networkConfig.ExtraHeaders, nil)

	_, bifrostErr, wait := providerUtils.MakeRequestWithContext(ctx, provider.client, req, resp)
	defer wait()
	if bifrostErr != nil {
		return nil, bifrostErr
	}

	if resp.StatusCode() != fasthttp.StatusOK {
		return nil, parseTraycerErrorWithMetadata(resp, schemas.ListModelsRequest, "")
	}

	var rawModels []TraycerModelInfo
	if err := sonic.Unmarshal(resp.Body(), &rawModels); err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusBadGateway}[0],
			Error:      &schemas.ErrorField{Message: "failed to parse Traycer models response: " + err.Error()},
		}
	}

	pipeline := &providerUtils.ListModelsPipeline{
		AllowedModels:     key.Models,
		BlacklistedModels: key.BlacklistedModels,
		Aliases:           key.Aliases,
		Unfiltered:        unfiltered,
		ProviderKey:       schemas.Traycer,
		MatchFns:          providerUtils.DefaultMatchFns(),
	}

	bifrostResponse := &schemas.BifrostListModelsResponse{
		Data: make([]schemas.Model, 0, len(rawModels)),
	}

	if pipeline.ShouldEarlyExit() {
		return bifrostResponse, nil
	}

	for _, m := range rawModels {
		for _, result := range pipeline.FilterModel(m.ID) {
			modelName := m.Name
			if modelName == "" {
				modelName = m.ID
			}

			modelEntry := schemas.Model{
				ID:   result.ResolvedID,
				Name: &modelName,
			}
			if m.ContextWindow > 0 {
				modelEntry.ContextLength = schemas.Ptr(m.ContextWindow)
			}
			if m.MaxOutputTokens > 0 {
				modelEntry.MaxOutputTokens = schemas.Ptr(m.MaxOutputTokens)
			}
			if m.Description != "" {
				modelEntry.Description = schemas.Ptr(m.Description)
			}
			if m.Provider != "" {
				if modelEntry.AdditionalAttributes == nil {
					modelEntry.AdditionalAttributes = make(map[string]string)
				}
				modelEntry.AdditionalAttributes["upstream_provider"] = m.Provider
			}
			if m.UpstreamModelID != "" {
				if modelEntry.AdditionalAttributes == nil {
					modelEntry.AdditionalAttributes = make(map[string]string)
				}
				modelEntry.AdditionalAttributes["upstream_model_id"] = m.UpstreamModelID
			}

			bifrostResponse.Data = append(bifrostResponse.Data, modelEntry)
		}
	}

	return bifrostResponse, nil
}
