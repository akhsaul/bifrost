package proxy

import (
	"strings"

	"github.com/bytedance/sonic"
	"github.com/tidwall/gjson"
)

// ExtractAntigravityProxyContext extracts EvaluationContext from an incoming Antigravity request.
func ExtractAntigravityProxyContext(body []byte, path, method string, headers map[string]string) *EvaluationContext {
	evalCtx := &EvaluationContext{
		Path:    path,
		Method:  method,
		Headers: make(map[string]string, len(headers)),
	}

	// Copy headers with lowercase keys for case-insensitive CEL lookups
	for k, v := range headers {
		evalCtx.Headers[strings.ToLower(k)] = v
	}

	if len(body) > 0 {
		// 1. Extract system_prompt from request.systemInstruction.parts
		parts := gjson.GetBytes(body, "request.systemInstruction.parts")
		if parts.Exists() && parts.IsArray() {
			var sb strings.Builder
			for i, p := range parts.Array() {
				txt := p.Get("text").String()
				if txt != "" {
					if i > 0 && sb.Len() > 0 {
						sb.WriteString("\n")
					}
					sb.WriteString(txt)
				}
			}
			evalCtx.SystemPrompt = sb.String()
		}

		// 2. Extract model
		evalCtx.Model = gjson.GetBytes(body, "model").String()

		// 3. Extract agent
		// Priority: x-agent header > User-Agent header > body.userAgent > body.requestType
		if agent := evalCtx.Headers["x-agent"]; agent != "" {
			evalCtx.Agent = agent
		} else if subagent := evalCtx.Headers["x-subagent"]; subagent != "" {
			evalCtx.Agent = subagent
		} else if ua := evalCtx.Headers["user-agent"]; ua != "" {
			evalCtx.Agent = ua
		} else if bUA := gjson.GetBytes(body, "userAgent").String(); bUA != "" {
			evalCtx.Agent = bUA
		} else if reqType := gjson.GetBytes(body, "requestType").String(); reqType != "" {
			evalCtx.Agent = reqType
		}

		// 4. Parse body as map[string]any for CEL
		var bodyMap map[string]any
		if err := sonic.Unmarshal(body, &bodyMap); err == nil {
			evalCtx.Body = bodyMap
		}
	}

	if evalCtx.Body == nil {
		evalCtx.Body = make(map[string]any)
	}

	return evalCtx
}
