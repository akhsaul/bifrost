package geminiweb

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/gemini"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/toolbridge"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/transport"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

func stripProviderPrefix(model string) string {
	s := strings.TrimSpace(model)
	for _, prefix := range []string{"gemini-web/", "geminiweb/", "gsb/", "google/", "models/"} {
		if strings.HasPrefix(strings.ToLower(s), prefix) {
			return s[len(prefix):]
		}
	}
	return s
}

// splitEffortSuffix extracts a trailing -minimal/-low/-medium/-high/-xhigh thinking suffix
// (e.g. "gemini-4-hydrogen-low" -> "gemini-4-hydrogen", "low") when present.
func splitEffortSuffix(model string) (baseModel string, effort string) {
	lower := strings.ToLower(model)
	for _, suffix := range []string{"-minimal", "-low", "-medium", "-xhigh", "-high"} {
		if strings.HasSuffix(lower, suffix) && len(model) > len(suffix) {
			return model[:len(model)-len(suffix)], suffix[1:]
		}
	}
	return model, ""
}

// resolveThinkingEffort extracts the requested thinking effort from an inline
// @think= suffix, a trailing -low/-medium/-high/-minimal suffix, or Bifrost ChatParameters.
func resolveThinkingEffort(model string, params *schemas.ChatParameters) string {
	stripped := stripProviderPrefix(model)
	clean, inlineThink := gemini.ParseModelRequest(stripped)
	if inlineThink != "" {
		return strings.ToLower(strings.TrimSpace(inlineThink))
	}
	if _, suffixEffort := splitEffortSuffix(clean); suffixEffort != "" {
		return suffixEffort
	}
	if params != nil && params.Reasoning != nil && params.Reasoning.Effort != nil {
		if eff := strings.ToLower(strings.TrimSpace(*params.Reasoning.Effort)); eff != "" {
			return eff
		}
	}
	return ""
}

// noFrameTimeoutForPayload returns the first-frame watchdog deadline.
// Low-effort fast turns use a tighter 30s/45s cap for quick stall detection,
// while requests carrying file/image attachments or large prompts (>200K bytes)
// keep the full 180s deadline so upstream ingestion/prefill is not cut short.
func noFrameTimeoutForPayload(model gemini.ModelInfo, effort string, promptChars, attachmentCount int) time.Duration {
	if attachmentCount > 0 || promptChars > largePromptNoFrameBytes {
		return defaultNoFrameTimeout
	}
	if effort != "low" {
		return defaultNoFrameTimeout
	}
	name := strings.ToLower(model.ModelName + " " + model.ModelID)
	if strings.Contains(name, "hydrogen") || strings.Contains(name, "flash") ||
		strings.Contains(name, "lite") || strings.Contains(name, "adapts") || strings.Contains(name, "auto") {
		return 30 * time.Second
	}
	return 45 * time.Second
}

// toRawMessages converts Bifrost ChatMessages into OpenAI-shaped maps
// consumed by internal/prompt.FlattenMessagesWithStats.
func toRawMessages(messages []schemas.ChatMessage) []map[string]any {
	out := make([]map[string]any, 0, len(messages))
	for _, msg := range messages {
		m := map[string]any{
			"role": string(msg.Role),
		}
		if msg.Content != nil {
			if msg.Content.ContentStr != nil {
				m["content"] = *msg.Content.ContentStr
			} else if len(msg.Content.ContentBlocks) > 0 {
				parts := make([]any, 0, len(msg.Content.ContentBlocks))
				for _, b := range msg.Content.ContentBlocks {
					switch b.Type {
					case schemas.ChatContentBlockTypeText:
						if b.Text != nil {
							parts = append(parts, map[string]any{
								"type": "text",
								"text": *b.Text,
							})
						}
					case schemas.ChatContentBlockTypeImage:
						if b.ImageURLStruct != nil && b.ImageURLStruct.URL != "" {
							parts = append(parts, map[string]any{
								"type": "image_url",
								"image_url": map[string]any{
									"url": b.ImageURLStruct.URL,
								},
							})
						}
					}
				}
				m["content"] = parts
			}
		}
		if msg.ChatToolMessage != nil && msg.ChatToolMessage.ToolCallID != nil {
			m["tool_call_id"] = *msg.ChatToolMessage.ToolCallID
		}
		if msg.ChatAssistantMessage != nil && len(msg.ChatAssistantMessage.ToolCalls) > 0 {
			tcs := make([]any, 0, len(msg.ChatAssistantMessage.ToolCalls))
			for _, tc := range msg.ChatAssistantMessage.ToolCalls {
				fn := map[string]any{
					"arguments": tc.Function.Arguments,
				}
				if tc.Function.Name != nil {
					fn["name"] = *tc.Function.Name
				}
				entry := map[string]any{
					"type":     "function",
					"function": fn,
				}
				if tc.ID != nil {
					entry["id"] = *tc.ID
				}
				tcs = append(tcs, entry)
			}
			m["tool_calls"] = tcs
		}
		out = append(out, m)
	}
	return out
}

// toRawTools converts Bifrost ChatParameters.Tools and ToolChoice into generic
// JSON-compatible values consumed by internal/toolbridge and internal/prompt.
func toRawTools(params *schemas.ChatParameters) (toolsRaw any, toolChoiceRaw any) {
	if params == nil || len(params.Tools) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(params.Tools)
	if err == nil {
		var parsed any
		if json.Unmarshal(b, &parsed) == nil {
			toolsRaw = parsed
		}
	}
	if params.ToolChoice != nil {
		if tcBytes, err := json.Marshal(params.ToolChoice); err == nil {
			var parsedTC any
			if json.Unmarshal(tcBytes, &parsedTC) == nil {
				toolChoiceRaw = parsedTC
			}
		}
	}
	return toolsRaw, toolChoiceRaw
}

func toBifrostToolCalls(calls []toolbridge.Call) []schemas.ChatAssistantMessageToolCall {
	oaCalls := toolbridge.ToOpenAIToolCalls(calls)
	out := make([]schemas.ChatAssistantMessageToolCall, 0, len(oaCalls))
	for i, tc := range oaCalls {
		id := tc.ID
		typ := tc.Type
		name := tc.Function.Name
		out = append(out, schemas.ChatAssistantMessageToolCall{
			Index: uint16(i),
			Type:  &typ,
			ID:    &id,
			Function: schemas.ChatAssistantMessageToolCallFunction{
				Name:      &name,
				Arguments: tc.Function.Arguments,
			},
		})
	}
	return out
}

func appendGroundingSources(text string, sources []gemini.GroundingSource) string {
	if len(sources) == 0 {
		return text
	}
	var sb strings.Builder
	sb.WriteString(strings.TrimRight(text, "\n"))
	sb.WriteString("\n\n---\nSources:\n")
	for i, src := range sources {
		if src.URL == "" {
			continue
		}
		title := strings.TrimSpace(src.Title)
		if title == "" {
			title = src.URL
		}
		sb.WriteString(strconv.Itoa(i + 1))
		sb.WriteString(". ")
		sb.WriteString(title)
		sb.WriteString(" — ")
		sb.WriteString(src.URL)
		sb.WriteByte('\n')
	}
	return sb.String()
}

func toBifrostError(err error, reqType schemas.RequestType, model string) *schemas.BifrostError {
	if err == nil {
		return nil
	}
	status := http.StatusBadGateway
	errType := "upstream_error"
	var ue *transport.UpstreamError
	if errors.As(err, &ue) {
		if ue.StatusCode >= 400 && ue.StatusCode <= 599 {
			status = ue.StatusCode
		}
		if ue.Code != "" {
			errType = ue.Code
		}
	}
	return &schemas.BifrostError{
		IsBifrostError: false,
		StatusCode:     schemas.Ptr(status),
		Error: &schemas.ErrorField{
			Type:    schemas.Ptr(errType),
			Message: err.Error(),
		},
		ExtraFields: schemas.BifrostErrorExtraFields{
			Provider:               schemas.GeminiWeb,
			OriginalModelRequested: model,
			RequestType:            reqType,
		},
	}
}
