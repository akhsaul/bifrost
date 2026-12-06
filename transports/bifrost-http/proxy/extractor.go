package proxy

import (
	"strings"

	"github.com/bytedance/sonic"
	"github.com/tidwall/gjson"
)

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

func (e *EvaluationContext) extractLastUserMessage() string {
	if e == nil || len(e.RawBody) == 0 {
		return ""
	}
	contents := gjson.GetBytes(e.RawBody, "request.contents")
	if !contents.Exists() || !contents.IsArray() {
		return ""
	}
	arr := contents.Array()
	for i := len(arr) - 1; i >= 0; i-- {
		msg := arr[i]
		role := msg.Get("role")
		if role.Type == gjson.String && role.Str != "" && role.Str != "user" {
			continue
		}
		parts := msg.Get("parts")
		if !parts.Exists() || !parts.IsArray() {
			continue
		}
		var sb strings.Builder
		for _, p := range parts.Array() {
			txt := p.Get("text")
			if txt.Type == gjson.String && txt.Str != "" {
				if sb.Len() > 0 {
					sb.WriteString("\n")
				}
				sb.WriteString(txt.Str)
			}
		}
		if sb.Len() > 0 {
			return sb.String()
		}
	}
	return ""
}

func (e *EvaluationContext) extractBodyMap() map[string]any {
	if e == nil {
		return map[string]any{}
	}
	if e.Body != nil {
		return e.Body
	}
	if len(e.RawBody) == 0 {
		return map[string]any{}
	}
	var bodyMap map[string]any
	if err := sonic.Unmarshal(e.RawBody, &bodyMap); err != nil || bodyMap == nil {
		return map[string]any{}
	}
	e.Body = bodyMap
	return bodyMap
}
