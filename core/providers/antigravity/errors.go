package antigravity

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/bytedance/sonic"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

// parseAntigravityError parses Google Cloud Code error responses into BifrostError.
func parseAntigravityError(resp *fasthttp.Response, model string, requestType schemas.RequestType) *schemas.BifrostError {
	return parseAntigravityErrorWithBody(resp.StatusCode(), resp.Body(), model, requestType)
}

// parseAntigravityErrorWithBody parses a raw Google Cloud Code error body into BifrostError.
func parseAntigravityErrorWithBody(statusCode int, body []byte, model string, requestType schemas.RequestType) *schemas.BifrostError {
	var errPayload struct {
		Error *AntigravityErrorPayload `json:"error"`
	}

	var nativeResp []byte
	if len(body) > 0 {
		nativeResp = make([]byte, len(body))
		copy(nativeResp, body)
	}

	bifrostErr := &schemas.BifrostError{
		StatusCode:     schemas.Ptr(statusCode),
		IsBifrostError: false,
		ExtraFields: schemas.BifrostErrorExtraFields{
			Provider:               schemas.Antigravity,
			OriginalModelRequested: model,
			RequestType:            requestType,
			NativeErrorResponse:    nativeResp,
		},
		Error: &schemas.ErrorField{
			Code:    schemas.Ptr(strconv.Itoa(statusCode)),
			Message: fmt.Sprintf("Antigravity API returned status %d", statusCode),
		},
	}

	if len(body) > 0 {
		if err := sonic.Unmarshal(body, &errPayload); err == nil && errPayload.Error != nil {
			if errPayload.Error.Message != "" {
				bifrostErr.Error.Message = errPayload.Error.Message
			}
			if errPayload.Error.Status != "" {
				bifrostErr.Error.Type = schemas.Ptr(errPayload.Error.Status)
			}
			if errPayload.Error.Code != 0 {
				bifrostErr.Error.Code = schemas.Ptr(strconv.Itoa(errPayload.Error.Code))
			}
			for _, detail := range errPayload.Error.Details {
				if detail.Reason == "VALIDATION_REQUIRED" {
					if validationURL := strings.TrimSpace(detail.Metadata["validation_url"]); validationURL != "" {
						bifrostErr.Error.Message = fmt.Sprintf("%s (VALIDATION_REQUIRED: %s)", bifrostErr.Error.Message, validationURL)
					} else {
						bifrostErr.Error.Message = fmt.Sprintf("%s (VALIDATION_REQUIRED)", bifrostErr.Error.Message)
					}
					break
				}
			}
		} else {
			bifrostErr.Error.Message = string(body)
		}
	}

	// Classify standard HTTP statuses
	switch statusCode {
	case 400:
		if bifrostErr.Error.Type == nil {
			bifrostErr.Error.Type = schemas.Ptr("invalid_request_error")
		}
	case 401:
		if bifrostErr.Error.Type == nil {
			bifrostErr.Error.Type = schemas.Ptr("authentication_error")
		}
	case 403:
		if bifrostErr.Error.Type == nil {
			bifrostErr.Error.Type = schemas.Ptr("permission_denied")
		}
	case 404:
		if bifrostErr.Error.Type == nil {
			bifrostErr.Error.Type = schemas.Ptr("not_found_error")
		}
	case 422:
		if bifrostErr.Error.Type == nil {
			bifrostErr.Error.Type = schemas.Ptr("unprocessable_entity")
		}
	case 429:
		if bifrostErr.Error.Type == nil {
			bifrostErr.Error.Type = schemas.Ptr("rate_limit_exceeded")
		}
		bifrostErr.AllowFallbacks = schemas.Ptr(true)
	case 500, 502, 503, 504:
		if bifrostErr.Error.Type == nil {
			bifrostErr.Error.Type = schemas.Ptr("api_error")
		}
		bifrostErr.AllowFallbacks = schemas.Ptr(true)
	}

	return bifrostErr
}

// newAuthenticationError creates a BifrostError for authentication failures.
func newAuthenticationError(message string, err error) *schemas.BifrostError {
	statusCode := 401
	errType := "authentication_error"
	return &schemas.BifrostError{
		IsBifrostError: true,
		StatusCode:     &statusCode,
		AllowFallbacks: schemas.Ptr(false),
		Error: &schemas.ErrorField{
			Message: message,
			Type:    &errType,
			Error:   err,
		},
		ExtraFields: schemas.BifrostErrorExtraFields{
			Provider: schemas.Antigravity,
		},
	}
}

// antigravityAPIError wraps a parsed *schemas.BifrostError so non-inference helpers
// returning Go errors can preserve HTTP status codes and structured details.
type antigravityAPIError struct {
	bifrostErr *schemas.BifrostError
}

func (e *antigravityAPIError) Error() string {
	if e == nil || e.bifrostErr == nil {
		return "antigravity API error"
	}
	if e.bifrostErr.StatusCode != nil {
		return fmt.Sprintf("status %d: %s", *e.bifrostErr.StatusCode, e.bifrostErr.GetErrorString())
	}
	return e.bifrostErr.GetErrorString()
}

func toBifrostAPIError(err error) *schemas.BifrostError {
	var apiErr *antigravityAPIError
	if errors.As(err, &apiErr) && apiErr.bifrostErr != nil {
		return apiErr.bifrostErr
	}
	return providerUtils.NewBifrostOperationError(schemas.ErrProviderDoRequest, err)
}

// isUnauthorized reports whether the error is an upstream 401 Unauthorized.
func isUnauthorized(bErr *schemas.BifrostError) bool {
	return bErr != nil && bErr.StatusCode != nil && *bErr.StatusCode == http.StatusUnauthorized
}

// isErrUnauthorized reports whether an error represents an HTTP 401 Unauthorized.
func isErrUnauthorized(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *antigravityAPIError
	if errors.As(err, &apiErr) && isUnauthorized(apiErr.bifrostErr) {
		return true
	}
	errStr := err.Error()
	return strings.Contains(errStr, "status 401") || strings.Contains(errStr, "401 Unauthorized")
}
