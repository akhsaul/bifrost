package traycer

import (
	"fmt"
	"strings"

	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/gjson"
	"github.com/valyala/fasthttp"
)

// parseTraycerError parses Traycer API error responses into a BifrostError.
func parseTraycerError(resp *fasthttp.Response) *schemas.BifrostError {
	return parseTraycerErrorWithMetadata(resp, schemas.ChatCompletionRequest, "")
}

// parseTraycerErrorWithMetadata parses Traycer API error responses with explicit request metadata.
func parseTraycerErrorWithMetadata(resp *fasthttp.Response, requestType schemas.RequestType, model string) *schemas.BifrostError {
	var fallback any
	bifrostErr := providerUtils.HandleProviderAPIError(resp, &fallback)
	if bifrostErr == nil {
		bifrostErr = &schemas.BifrostError{}
	}
	if bifrostErr.Error == nil {
		bifrostErr.Error = &schemas.ErrorField{}
	}

	if body := resp.Body(); len(body) > 0 {
		if errVal := gjson.GetBytes(body, "error"); errVal.Exists() {
			switch {
			case errVal.Type == gjson.String && errVal.String() != "":
				bifrostErr.Error.Message = errVal.String()
			case errVal.IsObject():
				if msg := errVal.Get("message").String(); msg != "" {
					bifrostErr.Error.Message = msg
				}
				if typ := errVal.Get("type").String(); typ != "" {
					bifrostErr.Error.Type = &typ
				} else if code := errVal.Get("code").String(); code != "" {
					bifrostErr.Error.Type = &code
				}
			}
		} else if msg := gjson.GetBytes(body, "message").String(); msg != "" {
			bifrostErr.Error.Message = msg
		}
	}

	if strings.TrimSpace(bifrostErr.Error.Message) == "" {
		if bifrostErr.StatusCode != nil {
			bifrostErr.Error.Message = fmt.Sprintf("traycer: provider API error (status %d)", *bifrostErr.StatusCode)
		} else {
			bifrostErr.Error.Message = "traycer: provider API error"
		}
	}

	bifrostErr.ExtraFields.Provider = schemas.Traycer
	bifrostErr.ExtraFields.OriginalModelRequested = model
	bifrostErr.ExtraFields.RequestType = requestType

	return bifrostErr
}
