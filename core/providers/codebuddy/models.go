package codebuddy

import (
	"net/http"
	"strings"

	"github.com/bytedance/sonic"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

// ListModels performs a list models request to the CodeBuddy API via GET /v3/config.
func (provider *CodeBuddyProvider) ListModels(
	ctx *schemas.BifrostContext,
	keys []schemas.Key,
	request *schemas.BifrostListModelsRequest,
) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	if len(keys) == 0 {
		return &schemas.BifrostListModelsResponse{
			Data: []schemas.Model{
				{
					ID:      string(schemas.CodeBuddy) + "/" + DefaultModel,
					Name:    schemas.Ptr("Deepseek-V4.1-Flash"),
					OwnedBy: schemas.Ptr("codebuddy"),
				},
			},
		}, nil
	}

	return providerUtils.HandleMultipleListModelsRequests(
		ctx,
		keys,
		request,
		provider.listModelsByKey,
	)
}

func (provider *CodeBuddyProvider) listModelsByKey(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostListModelsRequest,
) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	unfiltered := request != nil && request.Unfiltered

	authValue, userID, isOAuth, bErr := provider.resolveAuth(ctx, key)
	if bErr != nil {
		return nil, bErr
	}

	resp, err := provider.fetchModels(ctx, authValue, userID, key, unfiltered)
	if err != nil && isOAuth && isUnauthorized(err) {
		invalidateCachedToken(key)
		if authValue, userID, _, bErr = provider.resolveAuth(ctx, key); bErr != nil {
			return nil, bErr
		}
		resp, err = provider.fetchModels(ctx, authValue, userID, key, unfiltered)
	}
	return resp, err
}

func (provider *CodeBuddyProvider) fetchModels(
	ctx *schemas.BifrostContext,
	authValue string,
	userID string,
	key schemas.Key,
	unfiltered bool,
) (*schemas.BifrostListModelsResponse, *schemas.BifrostError) {
	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	headers := BuildModelsHeaders(ctx, provider.networkConfig.ExtraHeaders, userID)
	providerUtils.SetExtraHeaders(ctx, req, headers, nil)

	req.Header.SetMethod(http.MethodGet)
	req.Header.SetContentType("application/json")
	if strings.TrimSpace(authValue) != "" {
		req.Header.Set("Authorization", authValue)
	}

	url := provider.networkConfig.BaseURL + providerUtils.GetPathFromContext(ctx, provider.configPath)
	req.SetRequestURI(url)

	latency, bifrostErr, wait := providerUtils.MakeRequestWithContext(ctx, provider.client, req, resp)
	defer wait()
	if bifrostErr != nil {
		return nil, bifrostErr
	}

	ctx.SetValue(schemas.BifrostContextKeyProviderResponseHeaders, providerUtils.ExtractProviderResponseHeaders(resp))

	if resp.StatusCode() != fasthttp.StatusOK {
		return nil, providerUtils.SetErrorLatency(parseCodeBuddyError(resp), latency)
	}

	responseBody := append([]byte(nil), resp.Body()...)
	var configResp CodeBuddyConfigResponse
	if err := sonic.Unmarshal(responseBody, &configResp); err != nil {
		return nil, providerUtils.SetErrorLatency(
			providerUtils.NewProviderAPIError("codebuddy: could not parse models config response", err, resp.StatusCode(), nil, nil),
			latency,
		)
	}

	if configResp.Code != CodeBuddyCodeSuccess && configResp.Code != 0 {
		return nil, providerUtils.SetErrorLatency(
			providerUtils.NewProviderAPIError("codebuddy: "+configResp.Msg, nil, resp.StatusCode(), nil, nil),
			latency,
		)
	}

	response := configResp.ToBifrostListModelsResponse(key.Models, key.BlacklistedModels, key.Aliases, unfiltered)
	response.ExtraFields.Latency = latency.Milliseconds()
	if providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse) {
		response.ExtraFields.RawResponse = string(responseBody)
	}

	return response, nil
}

// ToBifrostListModelsResponse converts CodeBuddy models to Bifrost models schema.
func (configResp *CodeBuddyConfigResponse) ToBifrostListModelsResponse(
	allowedModels schemas.WhiteList,
	blacklistedModels schemas.BlackList,
	aliases schemas.KeyAliases,
	unfiltered bool,
) *schemas.BifrostListModelsResponse {
	response := &schemas.BifrostListModelsResponse{
		Data: make([]schemas.Model, 0, len(configResp.Data.Models)),
	}

	pipeline := &providerUtils.ListModelsPipeline{
		AllowedModels:     allowedModels,
		BlacklistedModels: blacklistedModels,
		Aliases:           aliases,
		Unfiltered:        unfiltered,
		ProviderKey:       schemas.CodeBuddy,
		MatchFns:          providerUtils.DefaultMatchFns(),
	}
	if !unfiltered && pipeline.ShouldEarlyExit() {
		return response
	}

	included := make(map[string]bool)
	for _, m := range configResp.Data.Models {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}

		for _, result := range pipeline.FilterModel(id) {
			entry := schemas.Model{
				ID:      string(schemas.CodeBuddy) + "/" + result.ResolvedID,
				OwnedBy: schemas.Ptr("codebuddy"),
			}
			if m.Name != "" {
				entry.Name = schemas.Ptr(m.Name)
			}
			if m.DescriptionEn != "" {
				entry.Description = schemas.Ptr(m.DescriptionEn)
			} else if m.DescriptionZh != "" {
				entry.Description = schemas.Ptr(m.DescriptionZh)
			}
			if m.ContextWindow != nil && m.ContextWindow.DefaultLength > 0 {
				entry.ContextLength = schemas.Ptr(m.ContextWindow.DefaultLength)
			} else if m.MaxAllowedSize > 0 {
				entry.ContextLength = schemas.Ptr(m.MaxAllowedSize)
			} else if m.MaxInputTokens > 0 {
				entry.ContextLength = schemas.Ptr(m.MaxInputTokens)
			}
			if m.MaxInputTokens > 0 {
				entry.MaxInputTokens = schemas.Ptr(m.MaxInputTokens)
			}
			if m.MaxOutputTokens > 0 {
				entry.MaxOutputTokens = schemas.Ptr(m.MaxOutputTokens)
			}
			if m.Reasoning != nil || m.SupportsReasoning {
				reasoning := &schemas.ModelReasoning{}
				if m.Reasoning != nil {
					if m.Reasoning.DefaultEffort != "" {
						reasoning.DefaultEffort = schemas.Ptr(m.Reasoning.DefaultEffort)
					} else if m.Reasoning.Effort != "" {
						reasoning.DefaultEffort = schemas.Ptr(m.Reasoning.Effort)
					}
					if len(m.Reasoning.SupportedEfforts) > 0 {
						reasoning.SupportedEfforts = m.Reasoning.SupportedEfforts
					}
					if m.Reasoning.CanDisableThinking != nil {
						mandatory := !*m.Reasoning.CanDisableThinking
						reasoning.Mandatory = schemas.Ptr(mandatory)
					} else if m.OnlyReasoning {
						reasoning.Mandatory = schemas.Ptr(true)
					}
				} else if m.OnlyReasoning {
					reasoning.Mandatory = schemas.Ptr(true)
				}
				entry.Reasoning = reasoning
			}
			if m.SupportsImages {
				entry.Architecture = &schemas.Architecture{
					InputModalities: []string{"text", "image"},
				}
			}
			if result.AliasValue != "" {
				entry.Alias = schemas.Ptr(result.AliasValue)
			}

			response.Data = append(response.Data, entry)
			included[strings.ToLower(result.ResolvedID)] = true
		}
	}

	response.Data = append(response.Data, pipeline.BackfillModels(included)...)
	return response
}
