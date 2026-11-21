package kiro

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/bytedance/sonic"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

type kiroAPIErrorEnvelope struct {
	Type    string `json:"__type,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// ParseKiroError converts a non-200 fasthttp.Response from Kiro into a *schemas.BifrostError.
func ParseKiroError(resp *fasthttp.Response, requestType schemas.RequestType, model string) *schemas.BifrostError {
	statusCode := resp.StatusCode()
	body := resp.Body()

	var env kiroAPIErrorEnvelope
	_ = sonic.Unmarshal(body, &env)

	errType := strings.TrimSpace(env.Type)
	if errType == "" {
		errType = strings.TrimSpace(string(resp.Header.Peek("x-amzn-errortype")))
	}
	if errType == "" {
		errType = strings.TrimSpace(env.Code)
	}
	if idx := strings.LastIndex(errType, "#"); idx >= 0 && idx+1 < len(errType) {
		errType = errType[idx+1:]
	}

	msg := strings.TrimSpace(env.Message)
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	if msg == "" {
		msg = fmt.Sprintf("kiro API error (HTTP %d)", statusCode)
	}

	if errType != "" && !strings.Contains(msg, errType) {
		msg = fmt.Sprintf("%s: %s", errType, msg)
	}

	lower := strings.ToLower(errType + " " + msg)
	if strings.Contains(lower, "accessdenied") || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "invalid token") || strings.Contains(lower, "invalidtoken") || strings.Contains(lower, "expiredtoken") {
		statusCode = http.StatusUnauthorized
	}

	bErr := &schemas.BifrostError{
		IsBifrostError: false,
		StatusCode:     schemas.Ptr(statusCode),
		Error: &schemas.ErrorField{
			Type:    schemas.Ptr(errType),
			Message: msg,
		},
		ExtraFields: schemas.BifrostErrorExtraFields{
			Provider:    schemas.Kiro,
			RequestType: requestType,
		},
	}
	return bErr
}

// ParseKiroEventStreamException converts an AWS EventStream exception frame into a *schemas.BifrostError.
func ParseKiroEventStreamException(excType string, payload []byte, requestType schemas.RequestType, model string) *schemas.BifrostError {
	var env kiroAPIErrorEnvelope
	_ = sonic.Unmarshal(payload, &env)

	msg := strings.TrimSpace(env.Message)
	if msg == "" {
		msg = strings.TrimSpace(string(payload))
	}
	if msg == "" {
		msg = fmt.Sprintf("kiro stream exception: %s", excType)
	}

	statusCode := http.StatusBadGateway
	lower := strings.ToLower(excType)
	switch {
	case strings.Contains(lower, "throttling") || strings.Contains(lower, "toomanyrequests"):
		statusCode = http.StatusTooManyRequests
	case strings.Contains(lower, "accessdenied") || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "invalidtoken"):
		statusCode = http.StatusUnauthorized
	case strings.Contains(lower, "validation") || strings.Contains(lower, "invalid") || strings.Contains(lower, "tool") || strings.Contains(lower, "prompttoolong") || strings.Contains(lower, "contentlength"):
		statusCode = http.StatusBadRequest
	case strings.Contains(lower, "serviceunavailable") || strings.Contains(lower, "temporarilyunavailable"):
		statusCode = http.StatusServiceUnavailable
	}

	return &schemas.BifrostError{
		IsBifrostError: false,
		StatusCode:     schemas.Ptr(statusCode),
		Error: &schemas.ErrorField{
			Type:    schemas.Ptr(excType),
			Message: msg,
		},
		ExtraFields: schemas.BifrostErrorExtraFields{
			Provider:    schemas.Kiro,
			RequestType: requestType,
		},
	}
}

func newConfigurationError(msg string) *schemas.BifrostError {
	return providerUtils.NewConfigurationError(msg)
}
