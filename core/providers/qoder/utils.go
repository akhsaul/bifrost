package qoder

import (
	"strings"

	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

const (
	// DefaultBaseURL points to Qoder's primary inference endpoint (Singapore region).
	DefaultBaseURL = "https://api2.qoder.sh"

	// DefaultChatPath is the SSE endpoint for agent chat generation.
	DefaultChatPath = "/algo/api/v2/service/pro/sse/agent_chat_generation?FetchKeys=llm_model_result&AgentId=agent_common"

	// DefaultModelsPath is the model list discovery endpoint.
	DefaultModelsPath = "/algo/api/v2/model/list"

	// Default Cosy protocol header values.
	DefaultCosyVersion         = "1.1.84"
	DefaultCosyClientType      = "5"
	DefaultCosyBusinessProduct = "cli"
	DefaultCosyBusinessType    = "agent"
	DefaultCosyScene           = "assistant"
	DefaultCosyDataPolicy      = "agree"
	DefaultLoginVersion        = "v2"
	DefaultModelSource         = "system"
	DefaultCosyMachineOS       = "x86_64_linux"
	DefaultUserAgent           = "undici"

	// Notification and quota markers in SSE streams.
	MarkerNotExceedQuota = "[NOT_EXCEED_QUOTA]"
	MarkerExceedQuota    = "[EXCEED_QUOTA]"
	PrefixNotifications  = "[NOTIFICATIONS]#"
	MarkerDone           = "[DONE]"
)

// SetDefaultHeaders populates mandatory and optional Qoder Cosy headers onto fasthttp.Request.
func SetDefaultHeaders(req *fasthttp.Request, key schemas.Key, model string) {
	// Authorization Bearer
	if keyVal := key.Value.GetValue(); keyVal != "" {
		token := strings.TrimSpace(keyVal)
		if strings.HasPrefix(token, "Bearer ") {
			req.Header.Set("Authorization", token)
		} else {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}

	// Mandatory Cosy Protocol Headers
	req.Header.Set("Cosy-Version", DefaultCosyVersion)
	req.Header.Set("Cosy-ClientType", DefaultCosyClientType)
	req.Header.Set("Cosy-Business-Product", DefaultCosyBusinessProduct)
	req.Header.Set("Cosy-Business-Type", DefaultCosyBusinessType)
	req.Header.Set("Cosy-Scene", DefaultCosyScene)
	req.Header.Set("Cosy-Data-Policy", DefaultCosyDataPolicy)
	req.Header.Set("Login-Version", DefaultLoginVersion)
	req.Header.Set("Cosy-MachineOS", DefaultCosyMachineOS)
	req.Header.Set("User-Agent", DefaultUserAgent)

	// Model routing headers
	if model == "" {
		model = "auto"
	}
	req.Header.Set("X-Model-Key", model)
	req.Header.Set("X-Model-Source", DefaultModelSource)
}

// IsControlOrNotificationMarker checks if an SSE line is a control signal that should be skipped.
func IsControlOrNotificationMarker(data string) bool {
	trimmed := strings.TrimSpace(data)
	if trimmed == "" {
		return true
	}
	if trimmed == MarkerNotExceedQuota {
		return true
	}
	if strings.HasPrefix(trimmed, MarkerExceedQuota) {
		return true
	}
	if strings.HasPrefix(trimmed, PrefixNotifications) {
		return true
	}
	return false
}

// GetKnownModelInfo returns metadata for known Qoder model keys.
func GetKnownModelInfo(modelKey string) (displayName string, isReasoning bool, isVL bool, maxTokens int) {
	switch strings.ToLower(modelKey) {
	case "claude-3-7-sonnet", "claude-3-7-sonnet-thought":
		return "Claude 3.7 Sonnet", true, true, 200000
	case "claude-3-5-sonnet":
		return "Claude 3.5 Sonnet", false, true, 200000
	case "claude-3-5-haiku":
		return "Claude 3.5 Haiku", false, false, 200000
	case "gpt-4o":
		return "GPT-4o", false, true, 128000
	case "gpt-4o-mini":
		return "GPT-4o-mini", false, true, 128000
	case "o1", "o3-mini":
		return modelKey, true, false, 200000
	case "deepseek-r1":
		return "DeepSeek R1", true, false, 64000
	case "deepseek-v3":
		return "DeepSeek V3", false, false, 64000
	case "qwen-2.5-coder-32b":
		return "Qwen 2.5 Coder 32B", false, false, 32768
	default:
		return modelKey, false, false, 128000
	}
}
