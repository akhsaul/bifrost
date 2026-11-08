package qoder

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

// ParseQoderError converts a fasthttp.Response error into a BifrostError.
func ParseQoderError(resp *fasthttp.Response, requestType schemas.RequestType, provider schemas.ModelProvider, model string) *schemas.BifrostError {
	statusCode := resp.StatusCode()
	bodyBytes := resp.Body()

	bifrostErr := parseQoderErrorBytes(bodyBytes, statusCode)
	bifrostErr.PopulateExtraFields(requestType, provider, model, model)
	return bifrostErr
}

// ParseQoderBodyError parses error fields from an extracted SSE envelope body string.
func ParseQoderBodyError(bodyStr string, envelopeStatusCode int) *schemas.BifrostError {
	var errResp QoderErrorResponse
	if err := json.Unmarshal([]byte(bodyStr), &errResp); err == nil && errResp.Code != "" {
		return mapQoderCodeToBifrostError(errResp.Code, errResp.Message, envelopeStatusCode)
	}

	// Fallback when body is raw string error
	msg := strings.TrimSpace(bodyStr)
	if msg == "" {
		msg = fmt.Sprintf("Qoder API returned status %d", envelopeStatusCode)
	}

	status := envelopeStatusCode
	if status <= 0 {
		status = http.StatusInternalServerError
	}

	return newBifrostError(status, msg, errorTypeForStatus(status), nil)
}

// parseQoderErrorBytes attempts to unmarshal error details from response bytes.
func parseQoderErrorBytes(bodyBytes []byte, statusCode int) *schemas.BifrostError {
	if len(bodyBytes) == 0 {
		return newBifrostError(statusCode, http.StatusText(statusCode), errorTypeForStatus(statusCode), nil)
	}

	// 1. Try Qoder envelope or direct error response
	var errResp QoderErrorResponse
	if err := json.Unmarshal(bodyBytes, &errResp); err == nil {
		if errResp.Code != "" {
			return mapQoderCodeToBifrostError(errResp.Code, errResp.Message, statusCode)
		}
		if errResp.MsgInfo != "" || errResp.Message != "" {
			msg := errResp.Message
			if msg == "" {
				msg = errResp.MsgInfo
			}
			st := statusCode
			if errResp.MsgCode > 0 {
				st = errResp.MsgCode
			}
			return newBifrostError(st, msg, errorTypeForStatus(st), nil)
		}
	}

	// 2. Try SSE envelope structure if raw SSE error was returned
	var envelope QoderStreamEnvelope
	if err := json.Unmarshal(bodyBytes, &envelope); err == nil && envelope.Body != "" {
		return ParseQoderBodyError(envelope.Body, envelope.StatusCodeValue)
	}

	// Fallback raw text
	return newBifrostError(statusCode, string(bodyBytes), errorTypeForStatus(statusCode), nil)
}

// mapQoderCodeToBifrostError maps Qoder dynamic error codes to standard HTTP statuses and Bifrost errors.
func mapQoderCodeToBifrostError(code string, rawMessage string, defaultStatus int) *schemas.BifrostError {
	cleanMessage := extractCleanMessage(code, rawMessage)
	allowFallbacks := true
	disallowFallbacks := false

	switch code {
	case "101":
		return newBifrostError(http.StatusUnauthorized, "Qoder authentication failed: "+cleanMessage, "authentication_error", &disallowFallbacks)
	case "103":
		return newBifrostError(http.StatusConflict, "Qoder duplicate request ID: "+cleanMessage, "invalid_request_error", &disallowFallbacks)
	case "104":
		return newBifrostError(http.StatusForbidden, "Qoder access restricted: "+cleanMessage, "permission_denied", &disallowFallbacks)
	case "105":
		return newBifrostError(http.StatusUnauthorized, "Qoder login expired: "+cleanMessage, "authentication_error", &disallowFallbacks)
	case "110":
		return newBifrostError(http.StatusTooManyRequests, "Qoder daily chat usage limit reached: "+cleanMessage, "rate_limit_exceeded", &allowFallbacks)
	case "112", "113", "114", "115", "116", "117", "118", "119":
		return newBifrostError(http.StatusTooManyRequests, "Qoder credit/quota exhausted: "+cleanMessage, "rate_limit_exceeded", &allowFallbacks)
	case "406":
		return newBifrostError(http.StatusBadRequest, "Qoder sensitive content filtered: "+cleanMessage, "invalid_request_error", &disallowFallbacks)
	case "416":
		return newBifrostError(http.StatusBadRequest, "Qoder safety policy triggered: "+cleanMessage, "invalid_request_error", &disallowFallbacks)
	case "429":
		return newBifrostError(http.StatusTooManyRequests, "Qoder model busy: "+cleanMessage, "rate_limit_exceeded", &allowFallbacks)
	case "500", "10500", "10501":
		return newBifrostError(http.StatusInternalServerError, "Qoder internal server error: "+cleanMessage, "internal_server_error", &allowFallbacks)
	default:
		// Check if numeric HTTP status code
		if numCode, err := strconv.Atoi(code); err == nil && numCode >= 400 && numCode <= 599 {
			return newBifrostError(numCode, cleanMessage, errorTypeForStatus(numCode), nil)
		}

		status := defaultStatus
		if status <= 0 {
			status = http.StatusInternalServerError
		}
		return newBifrostError(status, fmt.Sprintf("Qoder error (code %s): %s", code, cleanMessage), errorTypeForStatus(status), nil)
	}
}

// extractCleanMessage unescapes nested JSON error messages if present.
func extractCleanMessage(code string, raw string) string {
	if raw == "" {
		return fmt.Sprintf("Error code %s", code)
	}

	// Message might be a nested JSON string, e.g. "{\"pricingUrl\":\"https://qoder.com/pricing\"}"
	var nested map[string]any
	if err := json.Unmarshal([]byte(raw), &nested); err == nil {
		if msg, ok := nested["message"].(string); ok && msg != "" {
			return msg
		}
		if pricingUrl, ok := nested["pricingUrl"].(string); ok && pricingUrl != "" {
			return fmt.Sprintf("Upgrade plan at %s", pricingUrl)
		}
	}

	return raw
}

func errorTypeForStatus(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_denied"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusTooManyRequests:
		return "rate_limit_exceeded"
	default:
		if status >= 500 {
			return "internal_server_error"
		}
		return "api_error"
	}
}

func newBifrostError(statusCode int, message string, errType string, allowFallbacks *bool) *schemas.BifrostError {
	return &schemas.BifrostError{
		StatusCode:     &statusCode,
		Type:           &errType,
		IsBifrostError: false,
		Error: &schemas.ErrorField{
			Message: message,
			Type:    &errType,
		},
		AllowFallbacks: allowFallbacks,
	}
}
