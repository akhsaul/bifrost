package proxy

import (
	"strings"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/gjson"
)

const maxLazyProxyBodyBytes = 1 << 20 // 1 MiB cap for CEL body map unmarshaling

// ExtractAntigravityProxyContext initializes a lazy EvaluationContext from an incoming Antigravity request.
// Expensive operations (body JSON map unmarshal, system_prompt assembly, agent lookup) execute only
// if an active proxy rule depends on them.
func ExtractAntigravityProxyContext(body []byte, path, method string, headers map[string]string, queryParams ...map[string]string) *EvaluationContext {
	evalCtx := &EvaluationContext{
		Path:    path,
		Method:  method,
		Headers: make(map[string]string, len(headers)),
		RawBody: body,
	}

	for k, v := range headers {
		evalCtx.Headers[strings.ToLower(k)] = v
	}
	if len(queryParams) > 0 && queryParams[0] != nil {
		evalCtx.QueryParams = make(map[string]string, len(queryParams[0]))
		for k, v := range queryParams[0] {
			evalCtx.QueryParams[strings.ToLower(k)] = v
		}
	}

	if len(body) > 0 {
		if m := strings.TrimSpace(gjson.GetBytes(body, "model").String()); m != "" {
			evalCtx.Model = m
		} else if rm := strings.TrimSpace(gjson.GetBytes(body, "request.model").String()); rm != "" {
			evalCtx.Model = rm
		}
	}

	return evalCtx
}

func (e *EvaluationContext) extractSystemPrompt() string {
	if e == nil {
		return ""
	}
	if e.SystemPrompt != "" || len(e.RawBody) == 0 {
		return e.SystemPrompt
	}
	parts := gjson.GetBytes(e.RawBody, "request.systemInstruction.parts")
	if !parts.Exists() || !parts.IsArray() {
		return ""
	}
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
	return sb.String()
}

func (e *EvaluationContext) extractAgent() string {
	if e == nil {
		return ""
	}
	if e.Agent != "" {
		return e.Agent
	}
	if agent := e.Headers["x-agent"]; agent != "" {
		return agent
	}
	if subagent := e.Headers["x-subagent"]; subagent != "" {
		return subagent
	}
	if ua := e.Headers["user-agent"]; ua != "" {
		return ua
	}
	if len(e.RawBody) > 0 {
		if bUA := gjson.GetBytes(e.RawBody, "userAgent").String(); bUA != "" {
			return bUA
		}
		if reqType := gjson.GetBytes(e.RawBody, "requestType").String(); reqType != "" {
			return reqType
		}
	}
	return ""
}

func (e *EvaluationContext) extractBodyMap(logger schemas.Logger) map[string]any {
	if e == nil {
		return map[string]any{}
	}
	if e.Body != nil {
		return e.Body
	}
	if len(e.RawBody) == 0 {
		return map[string]any{}
	}
	if len(e.RawBody) > maxLazyProxyBodyBytes {
		if logger != nil {
			logger.Warn("[ProxyEngine] Request body (%d bytes) exceeds 1 MiB limit; exposing empty body map to CEL", len(e.RawBody))
		}
		return map[string]any{}
	}
	var bodyMap map[string]any
	if err := sonic.Unmarshal(e.RawBody, &bodyMap); err != nil || bodyMap == nil {
		return map[string]any{}
	}
	return bodyMap
}
