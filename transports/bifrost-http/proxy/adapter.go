package proxy

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/providers/antigravity"
	"github.com/maximhq/bifrost/core/providers/gemini"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/gjson"
)

// ToBifrostResponsesRequest converts an Antigravity request body to a BifrostResponsesRequest.
func ToBifrostResponsesRequest(
	ctx *schemas.BifrostContext,
	body []byte,
	targetProvider schemas.ModelProvider,
	targetModel string,
	targetReasoningEffort string,
) (*schemas.BifrostResponsesRequest, error) {
	req, _, err := ToBifrostResponsesRequestWithMetadata(ctx, body, targetProvider, targetModel, targetReasoningEffort)
	return req, err
}

// ToBifrostResponsesRequestWithMetadata converts an Antigravity request body to a
// BifrostResponsesRequest and returns ConversionMetadata describing the original
// client model/thinking settings and any model-catalog effort normalization.
func ToBifrostResponsesRequestWithMetadata(
	ctx *schemas.BifrostContext,
	body []byte,
	targetProvider schemas.ModelProvider,
	targetModel string,
	targetReasoningEffort string,
) (*schemas.BifrostResponsesRequest, *ConversionMetadata, error) {
	var envelope antigravity.AntigravityRequestEnvelope
	if err := sonic.Unmarshal(body, &envelope); err != nil {
		return nil, nil, fmt.Errorf("failed to unmarshal Antigravity request envelope: %w", err)
	}

	if envelope.Request == nil {
		return nil, nil, fmt.Errorf("antigravity inner request is nil")
	}

	clientModel := strings.TrimSpace(envelope.Model)
	if clientModel == "" {
		clientModel = strings.TrimSpace(gjson.GetBytes(body, "request.model").String())
	}

	meta := &ConversionMetadata{
		ClientModel: clientModel,
	}
	if envelope.Request.GenerationConfig != nil && envelope.Request.GenerationConfig.ThinkingConfig != nil {
		tc := envelope.Request.GenerationConfig.ThinkingConfig
		if tc.ThinkingLevel != nil {
			meta.ClientThinkingLevel = *tc.ThinkingLevel
		}
		if tc.ThinkingBudget != nil {
			b := int(*tc.ThinkingBudget)
			meta.ClientThinkingBudget = &b
		}
	}

	effModel := targetModel
	if effModel == "" {
		effModel = clientModel
	}

	geminiReq := &gemini.GeminiGenerationRequest{
		Model:             effModel,
		Contents:          envelope.Request.Contents,
		SystemInstruction: envelope.Request.SystemInstruction,
		SafetySettings:    envelope.Request.SafetySettings,
		Tools:             envelope.Request.Tools,
		ToolConfig:        envelope.Request.ToolConfig,
	}
	if envelope.Request.GenerationConfig != nil {
		geminiReq.GenerationConfig = *envelope.Request.GenerationConfig
	}

	bifrostReq := geminiReq.ToBifrostResponsesRequest(ctx)
	if bifrostReq == nil {
		return nil, nil, fmt.Errorf("failed to convert Antigravity request to Bifrost responses request")
	}

	bifrostReq.Provider = targetProvider
	bifrostReq.Model = effModel

	if bifrostReq.Params != nil && bifrostReq.Params.Reasoning != nil && bifrostReq.Params.Reasoning.Effort != nil {
		meta.ClientEffort = *bifrostReq.Params.Reasoning.Effort
	}

	if targetReasoningEffort != "" {
		if bifrostReq.Params == nil {
			bifrostReq.Params = &schemas.ResponsesParameters{}
		}
		bifrostReq.Params.Reasoning = &schemas.ResponsesParametersReasoning{
			Effort: schemas.Ptr(targetReasoningEffort),
		}
	}

	if bifrostReq.Params != nil && bifrostReq.Params.Reasoning != nil && bifrostReq.Params.Reasoning.Effort != nil && *bifrostReq.Params.Reasoning.Effort != "" {
		baseProvider := schemas.ResolveBaseProvider(ctx, targetProvider)
		canonicalModel := schemas.ResolveCanonicalModel(ctx, effModel)
		caps := schemas.ResolveModelCaps(baseProvider, canonicalModel)
		if rec := caps.Record(); rec != nil && (len(rec.ReasoningEffortLevels) > 0 || len(rec.ReasoningEffortRenames) > 0) {
			currentEffort := *bifrostReq.Params.Reasoning.Effort
			normalized := caps.NormalizeReasoningEffort(currentEffort, nil)
			if normalized != currentEffort {
				bifrostReq.Params.Reasoning.Effort = schemas.Ptr(normalized)
				meta.EffortConvertedByCatalog = true
				meta.SupportedEffortLevels = caps.ReasoningEffortLevels(nil)
			}
		}
		meta.FinalEffort = *bifrostReq.Params.Reasoning.Effort
	}

	return bifrostReq, meta, nil
}

// ToAntigravityGenerateContentResponse wraps a BifrostResponsesResponse inside the Antigravity
// unary JSON envelope {"response": ...}.
func ToAntigravityGenerateContentResponse(resp *schemas.BifrostResponsesResponse) map[string]any {
	if resp == nil {
		return nil
	}
	return map[string]any{
		"response": gemini.ToGeminiResponsesResponse(resp),
	}
}

// StreamBifrostResponsesToAntigravitySSE reads stream chunks from Bifrost and writes them as Antigravity SSE.
func StreamBifrostResponsesToAntigravitySSE(
	w *bufio.Writer,
	streamChan chan *schemas.BifrostStreamChunk,
	modelVersion string,
	logger schemas.Logger,
) error {
	return StreamBifrostResponsesWithFirstChunkToAntigravitySSE(w, nil, streamChan, modelVersion, logger)
}

// StreamBifrostResponsesWithFirstChunkToAntigravitySSE writes an optional pre-read first chunk
// followed by remaining stream chunks from Bifrost as Antigravity SSE.
func StreamBifrostResponsesWithFirstChunkToAntigravitySSE(
	w *bufio.Writer,
	firstChunk *schemas.BifrostStreamChunk,
	streamChan chan *schemas.BifrostStreamChunk,
	modelVersion string,
	logger schemas.Logger,
) error {
	if firstChunk == nil && streamChan == nil {
		return nil
	}

	streamState := gemini.NewBifrostToGeminiStreamState()
	writeChunk := func(chunk *schemas.BifrostStreamChunk) (done bool, err error) {
		if chunk == nil {
			return false, nil
		}
		if chunk.BifrostError != nil {
			gemErr := gemini.ToGeminiError(chunk.BifrostError)
			if data, marshalErr := sonic.Marshal(gemErr); marshalErr == nil {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
				_ = w.Flush()
			}
			return true, nil
		}

		// Handle ResponsesStreamResponse (primary)
		if chunk.BifrostResponsesStreamResponse != nil {
			geminiResp := gemini.ToGeminiResponsesStreamResponse(chunk.BifrostResponsesStreamResponse, streamState)
			if geminiResp != nil {
				if geminiResp.ModelVersion == "" {
					geminiResp.ModelVersion = modelVersion
				}

				sseEnvelope := map[string]any{
					"response": geminiResp,
				}
				data, err := sonic.Marshal(sseEnvelope)
				if err != nil {
					if logger != nil {
						logger.Warn("[ProxyAdapter] Failed to marshal SSE chunk: %v", err)
					}
					return false, nil
				}

				if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
					return true, err
				}
				if err := w.Flush(); err != nil {
					return true, err
				}
			}
		} else if chunk.BifrostChatResponse != nil && len(chunk.BifrostChatResponse.Choices) > 0 {
			// Fallback: ChatCompletion chunk
			choice := chunk.BifrostChatResponse.Choices[0]
			var parts []*gemini.Part
			if choice.Delta != nil && choice.Delta.Content != nil && *choice.Delta.Content != "" {
				parts = append(parts, &gemini.Part{Text: *choice.Delta.Content})
			}
			if len(parts) > 0 || choice.FinishReason != nil {
				geminiResp := &gemini.GenerateContentResponse{
					Candidates: []*gemini.Candidate{
						{
							Content: &gemini.Content{
								Parts: parts,
								Role:  "model",
							},
						},
					},
					ModelVersion: modelVersion,
				}
				if choice.FinishReason != nil {
					geminiResp.Candidates[0].FinishReason = gemini.FinishReason(strings.ToUpper(*choice.FinishReason))
				}

				sseEnvelope := map[string]any{
					"response": geminiResp,
				}
				data, err := sonic.Marshal(sseEnvelope)
				if err == nil {
					_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
					_ = w.Flush()
				}
			}
		}
		return false, nil
	}

	if firstChunk != nil {
		if done, err := writeChunk(firstChunk); done || err != nil {
			return err
		}
	}
	if streamChan == nil {
		return nil
	}
	for chunk := range streamChan {
		if done, err := writeChunk(chunk); done || err != nil {
			return err
		}
	}

	return nil
}
