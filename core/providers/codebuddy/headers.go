package codebuddy

import (
	"crypto/rand"
	"fmt"
	"strings"

	"github.com/maximhq/bifrost/core/schemas"
)

// GenerateUUID generates a random UUID v4 formatted string.
func GenerateUUID() string {
	var uuid [16]byte
	_, _ = rand.Read(uuid[:])
	uuid[6] = (uuid[6] & 0x0f) | 0x40 // version 4
	uuid[8] = (uuid[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		uuid[0:4], uuid[4:6], uuid[6:8], uuid[8:10], uuid[10:16])
}

// GenerateHexUUID generates a 32-character lowercase hex string representing a UUID v4 without hyphens.
func GenerateHexUUID() string {
	var uuid [16]byte
	_, _ = rand.Read(uuid[:])
	uuid[6] = (uuid[6] & 0x0f) | 0x40 // version 4
	uuid[8] = (uuid[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%032x", uuid)
}

// ResolveConversationID resolves the X-Conversation-ID for one request with the following priority:
// 1. Per-request context extra headers (x-conversation-id)
// 2. Request body extra params (conversation_id or x-conversation-id)
// 3. Bifrost context RequestID
// 4. Config-level extra headers (X-Conversation-ID)
// 5. Fresh generated UUID v4
func ResolveConversationID(ctx *schemas.BifrostContext, configExtraHeaders map[string]schemas.SecretVar, request *schemas.BifrostChatRequest) string {
	if ctx != nil {
		if ctxHeaders, ok := ctx.Value(schemas.BifrostContextKeyExtraHeaders).(map[string][]string); ok {
			for k, vs := range ctxHeaders {
				if strings.EqualFold(k, "x-conversation-id") && len(vs) > 0 && strings.TrimSpace(vs[0]) != "" {
					return vs[0]
				}
			}
		}
	}
	if request != nil {
		for _, k := range []string{"x-conversation-id", "conversation_id"} {
			if v, ok := request.GetExtraParams()[k]; ok {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return s
				}
			}
		}
	}
	if ctx != nil {
		if reqID, ok := ctx.Value(schemas.BifrostContextKeyRequestID).(string); ok && strings.TrimSpace(reqID) != "" {
			return reqID
		}
	}
	for k, v := range configExtraHeaders {
		if strings.EqualFold(k, "x-conversation-id") && strings.TrimSpace(v.GetValue()) != "" {
			return v.GetValue()
		}
	}
	return GenerateUUID()
}

// ResolveConversationRequestID resolves the X-Conversation-Request-ID for one request with the following priority:
// 1. Per-request context extra headers (x-conversation-request-id)
// 2. Request body extra params (conversation_request_id or x-conversation-request-id)
// 3. Bifrost context RequestID (hex-formatted if UUID)
// 4. Config-level extra headers (X-Conversation-Request-ID)
// 5. Fresh generated 32-character hex UUID
func ResolveConversationRequestID(ctx *schemas.BifrostContext, configExtraHeaders map[string]schemas.SecretVar, request *schemas.BifrostChatRequest) string {
	if ctx != nil {
		if ctxHeaders, ok := ctx.Value(schemas.BifrostContextKeyExtraHeaders).(map[string][]string); ok {
			for k, vs := range ctxHeaders {
				if strings.EqualFold(k, "x-conversation-request-id") && len(vs) > 0 && strings.TrimSpace(vs[0]) != "" {
					return vs[0]
				}
			}
		}
	}
	if request != nil {
		for _, k := range []string{"x-conversation-request-id", "conversation_request_id"} {
			if v, ok := request.GetExtraParams()[k]; ok {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return s
				}
			}
		}
	}
	if ctx != nil {
		if reqID, ok := ctx.Value(schemas.BifrostContextKeyRequestID).(string); ok && strings.TrimSpace(reqID) != "" {
			return strings.ReplaceAll(reqID, "-", "")
		}
	}
	for k, v := range configExtraHeaders {
		if strings.EqualFold(k, "x-conversation-request-id") && strings.TrimSpace(v.GetValue()) != "" {
			return v.GetValue()
		}
	}
	return GenerateHexUUID()
}

// ResolveConversationMessageID resolves the X-Conversation-Message-ID for one request with the following priority:
// 1. Per-request context extra headers (x-conversation-message-id)
// 2. Request body extra params (conversation_message_id or x-conversation-message-id)
// 3. Config-level extra headers (X-Conversation-Message-ID)
// 4. Fresh generated 32-character hex UUID
func ResolveConversationMessageID(ctx *schemas.BifrostContext, configExtraHeaders map[string]schemas.SecretVar, request *schemas.BifrostChatRequest) string {
	if ctx != nil {
		if ctxHeaders, ok := ctx.Value(schemas.BifrostContextKeyExtraHeaders).(map[string][]string); ok {
			for k, vs := range ctxHeaders {
				if strings.EqualFold(k, "x-conversation-message-id") && len(vs) > 0 && strings.TrimSpace(vs[0]) != "" {
					return vs[0]
				}
			}
		}
	}
	if request != nil {
		for _, k := range []string{"x-conversation-message-id", "conversation_message_id"} {
			if v, ok := request.GetExtraParams()[k]; ok {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return s
				}
			}
		}
	}
	for k, v := range configExtraHeaders {
		if strings.EqualFold(k, "x-conversation-message-id") && strings.TrimSpace(v.GetValue()) != "" {
			return v.GetValue()
		}
	}
	return GenerateHexUUID()
}

// setHeaderCaseInsensitive sets a header, replacing any existing key that
// matches case-insensitively so defaults cannot linger under another casing.
func setHeaderCaseInsensitive(headers map[string]schemas.SecretVar, key string, value schemas.SecretVar) {
	for existingKey := range headers {
		if strings.EqualFold(existingKey, key) {
			delete(headers, existingKey)
			break
		}
	}
	headers[key] = value
}

// BuildHeaders constructs the CodeBuddy client and request headers for one chat completion.
// Authorization is intentionally NOT set here; it is resolved from credentials by the caller.
func BuildHeaders(
	ctx *schemas.BifrostContext,
	configExtraHeaders map[string]schemas.SecretVar,
	request *schemas.BifrostChatRequest,
	userID string,
) map[string]schemas.SecretVar {
	conversationID := ResolveConversationID(ctx, configExtraHeaders, request)
	conversationRequestID := ResolveConversationRequestID(ctx, configExtraHeaders, request)
	conversationMessageID := ResolveConversationMessageID(ctx, configExtraHeaders, request)

	headers := map[string]schemas.SecretVar{
		"User-Agent":                *schemas.NewSecretVar(DefaultUserAgent),
		"X-Domain":                  *schemas.NewSecretVar(DefaultDomain),
		"X-Product":                 *schemas.NewSecretVar(DefaultProduct),
		"X-Conversation-ID":         *schemas.NewSecretVar(conversationID),
		"X-Conversation-Request-ID": *schemas.NewSecretVar(conversationRequestID),
		"X-Conversation-Message-ID": *schemas.NewSecretVar(conversationMessageID),
		"X-Request-ID":              *schemas.NewSecretVar(conversationMessageID),
		"X-Requested-With":          *schemas.NewSecretVar("XMLHttpRequest"),
		"X-Agent-Purpose":           *schemas.NewSecretVar("conversation"),
		"X-Agent-Type":              *schemas.NewSecretVar("main"),
		"X-Agent-Intent":            *schemas.NewSecretVar("craft"),
		"X-Agent-Runtime":           *schemas.NewSecretVar("other"),
		"X-IDE-Type":                *schemas.NewSecretVar("CLI"),
		"X-IDE-Name":                *schemas.NewSecretVar("CLI"),
		"X-IDE-Version":             *schemas.NewSecretVar("2.181.0"),
		"x-codebuddy-request":       *schemas.NewSecretVar("1"),
		"X-Private-Data":            *schemas.NewSecretVar("false"),
	}

	if strings.TrimSpace(userID) != "" {
		headers["X-User-Id"] = *schemas.NewSecretVar(strings.TrimSpace(userID))
	}

	// Config-level extra headers override defaults (except authorization and x-conversation-id if present).
	for k, v := range configExtraHeaders {
		if strings.EqualFold(k, "authorization") {
			continue
		}
		setHeaderCaseInsensitive(headers, k, v)
	}

	// Per-request context extra headers have the highest priority.
	if ctx != nil {
		if ctxHeaders, ok := ctx.Value(schemas.BifrostContextKeyExtraHeaders).(map[string][]string); ok {
			for k, vs := range ctxHeaders {
				if len(vs) == 0 {
					continue
				}
				if strings.EqualFold(k, "authorization") {
					continue
				}
				setHeaderCaseInsensitive(headers, k, *schemas.NewSecretVar(vs[0]))
			}
		}
	}

	return headers
}

// BuildModelsHeaders constructs the headers needed for GET /v3/config.
func BuildModelsHeaders(
	ctx *schemas.BifrostContext,
	configExtraHeaders map[string]schemas.SecretVar,
	userID string,
) map[string]schemas.SecretVar {
	reqID := ""
	if ctx != nil {
		if v, ok := ctx.Value(schemas.BifrostContextKeyRequestID).(string); ok && strings.TrimSpace(v) != "" {
			reqID = v
		}
	}
	if reqID == "" {
		reqID = GenerateUUID()
	}

	headers := map[string]schemas.SecretVar{
		"Accept":           *schemas.NewSecretVar("application/json, text/plain, */*"),
		"User-Agent":       *schemas.NewSecretVar(DefaultUserAgent),
		"X-Domain":         *schemas.NewSecretVar(DefaultDomain),
		"X-Product":        *schemas.NewSecretVar(DefaultProduct),
		"X-Request-Id":     *schemas.NewSecretVar(reqID),
		"X-Requested-With": *schemas.NewSecretVar("XMLHttpRequest"),
	}

	if strings.TrimSpace(userID) != "" {
		headers["X-User-Id"] = *schemas.NewSecretVar(strings.TrimSpace(userID))
	}

	for k, v := range configExtraHeaders {
		if strings.EqualFold(k, "authorization") {
			continue
		}
		setHeaderCaseInsensitive(headers, k, v)
	}

	if ctx != nil {
		if ctxHeaders, ok := ctx.Value(schemas.BifrostContextKeyExtraHeaders).(map[string][]string); ok {
			for k, vs := range ctxHeaders {
				if len(vs) == 0 {
					continue
				}
				if strings.EqualFold(k, "authorization") {
					continue
				}
				setHeaderCaseInsensitive(headers, k, *schemas.NewSecretVar(vs[0]))
			}
		}
	}

	return headers
}
