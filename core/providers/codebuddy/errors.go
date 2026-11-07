package codebuddy

import (
	"fmt"
	"strings"

	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/gjson"
	"github.com/valyala/fasthttp"
)

// parseCodeBuddyError parses CodeBuddy API error responses into a BifrostError.
// CodeBuddy can report errors in OpenAI error format {"error": {"message": ...}}
// or CodeBuddy native format {"code": ..., "msg": ...}.
func parseCodeBuddyError(resp *fasthttp.Response) *schemas.BifrostError {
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
		} else if msgVal := gjson.GetBytes(body, "msg"); msgVal.Exists() && msgVal.String() != "" && msgVal.String() != "OK" {
			bifrostErr.Error.Message = msgVal.String()
			if codeVal := gjson.GetBytes(body, "code"); codeVal.Exists() {
				codeStr := codeVal.String()
				bifrostErr.Error.Type = &codeStr
			}
		} else if messageVal := gjson.GetBytes(body, "message"); messageVal.Exists() && messageVal.String() != "" {
			bifrostErr.Error.Message = messageVal.String()
		}
	}

	if strings.TrimSpace(bifrostErr.Error.Message) == "" {
		if bifrostErr.StatusCode != nil {
			bifrostErr.Error.Message = fmt.Sprintf("codebuddy: provider API error (status %d)", *bifrostErr.StatusCode)
		} else {
			bifrostErr.Error.Message = "codebuddy: provider API error"
		}
	}

	return bifrostErr
}
