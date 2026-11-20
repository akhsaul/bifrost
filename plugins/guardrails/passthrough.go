package guardrails

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// evaluateAndRewriteText runs a single rule's providers (regex + secrets) against text.
// Returns (shortCircuitError, updatedText).
func (p *Plugin) evaluateAndRewriteText(
	ctx *schemas.BifrostContext,
	rule *Rule,
	text string,
	phase schemas.RedactionPhase,
	contextLabel string,
) (*schemas.BifrostError, string) {
	if text == "" {
		return nil, text
	}
	newText := text
	for _, pid := range rule.ProviderConfigIDs {
		if patterns, ok := p.config.patterns[pid]; ok && len(patterns) > 0 {
			blocked, updated, detected := evaluatePatterns(ctx, patterns, newText, phase)
			if len(detected) > 0 {
				p.logWarn("guardrails: rule %q detected %d match(es) on %s: %v", rule.Name, len(detected), contextLabel, detected)
			}
			if len(blocked) > 0 {
				return blockError(rule, blocked), text
			}
			newText = updated
		}
		if sec, ok := p.config.secrets[pid]; ok && sec != nil {
			blocked, updated, detected := sec.evaluate(ctx, newText, phase)
			if len(detected) > 0 {
				p.logWarn("guardrails: rule %q (secrets) detected %d secret(s) on %s: %v", rule.Name, len(detected), contextLabel, detected)
			}
			if len(blocked) > 0 {
				return blockErrorSimple(rule, fmt.Sprintf("detected secrets (%s)", strings.Join(blocked, ", "))), text
			}
			newText = updated
		}
	}
	return nil, newText
}

// walkJSONStrings recursively visits all string values inside a decoded JSON value
// (map[string]any, []any, string) and applies fn(s). Returns (mutatedValue, changed, err).
func walkJSONStrings(v any, fn func(string) (*schemas.BifrostError, string)) (any, bool, *schemas.BifrostError) {
	switch val := v.(type) {
	case string:
		errResp, updated := fn(val)
		if errResp != nil {
			return v, false, errResp
		}
		return updated, updated != val, nil
	case []any:
		changed := false
		for i, elem := range val {
			next, c, errResp := walkJSONStrings(elem, fn)
			if errResp != nil {
				return v, false, errResp
			}
			if c {
				val[i] = next
				changed = true
			}
		}
		return val, changed, nil
	case map[string]any:
		changed := false
		for k, elem := range val {
			next, c, errResp := walkJSONStrings(elem, fn)
			if errResp != nil {
				return v, false, errResp
			}
			if c {
				val[k] = next
				changed = true
			}
		}
		return val, changed, nil
	default:
		return v, false, nil
	}
}

// collectJSONStrings appends all string values found inside a gjson.Result to b.
func collectJSONStrings(res gjson.Result, b *strings.Builder) {
	if !res.Exists() {
		return
	}
	switch res.Type {
	case gjson.String:
		if s := res.String(); s != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(s)
		}
	case gjson.JSON:
		res.ForEach(func(_, v gjson.Result) bool {
			collectJSONStrings(v, b)
			return true
		})
	}
}

// antigravityContentPrefix returns "request." when request.contents exists, else "".
func antigravityContentPrefix(body []byte) string {
	if gjson.GetBytes(body, "request.contents").Exists() || gjson.GetBytes(body, "request.systemInstruction").Exists() {
		return "request."
	}
	return ""
}

// antigravityResponsePrefix returns "response." when response.candidates exists, else "".
func antigravityResponsePrefix(body []byte) string {
	if gjson.GetBytes(body, "response.candidates").Exists() {
		return "response."
	}
	return ""
}

// extractPassthroughRequestText concatenates text from an Antigravity passthrough request body.
func extractPassthroughRequestText(req *schemas.BifrostPassthroughRequest) string {
	if req == nil || len(req.Body) == 0 {
		return ""
	}
	prefix := antigravityContentPrefix(req.Body)
	var b strings.Builder

	if sysParts := gjson.GetBytes(req.Body, prefix+"systemInstruction.parts"); sysParts.IsArray() {
		for _, part := range sysParts.Array() {
			if txt := part.Get("text").String(); txt != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(txt)
			}
		}
	}

	if contents := gjson.GetBytes(req.Body, prefix+"contents"); contents.IsArray() {
		for _, content := range contents.Array() {
			parts := content.Get("parts")
			if !parts.IsArray() {
				continue
			}
			for _, part := range parts.Array() {
				if txt := part.Get("text").String(); txt != "" {
					if b.Len() > 0 {
						b.WriteByte('\n')
					}
					b.WriteString(txt)
				}
				if args := part.Get("functionCall.args"); args.Exists() {
					collectJSONStrings(args, &b)
				}
				if resp := part.Get("functionResponse.response"); resp.Exists() {
					collectJSONStrings(resp, &b)
				}
				if respParts := part.Get("functionResponse.parts"); respParts.IsArray() {
					for _, rp := range respParts.Array() {
						if txt := rp.Get("text").String(); txt != "" {
							if b.Len() > 0 {
								b.WriteByte('\n')
							}
							b.WriteString(txt)
						}
					}
				}
			}
		}
	}
	return b.String()
}

// applyRulesToPassthroughRequest evaluates rule against an Antigravity passthrough request body.
func (p *Plugin) applyRulesToPassthroughRequest(
	ctx *schemas.BifrostContext,
	rule *Rule,
	req *schemas.BifrostPassthroughRequest,
) *schemas.LLMPluginShortCircuit {
	if req == nil || len(req.Body) == 0 || !gjson.ValidBytes(req.Body) {
		return nil
	}

	body := req.Body
	prefix := antigravityContentPrefix(body)
	mutated := false

	evalText := func(path, label string) *schemas.LLMPluginShortCircuit {
		res := gjson.GetBytes(body, path)
		if !res.Exists() || res.Type != gjson.String {
			return nil
		}
		orig := res.String()
		errResp, updated := p.evaluateAndRewriteText(ctx, rule, orig, schemas.RedactionPhaseInput, label)
		if errResp != nil {
			return &schemas.LLMPluginShortCircuit{Error: errResp}
		}
		if updated != orig {
			if nb, err := sjson.SetBytes(body, path, updated); err == nil {
				body = nb
				mutated = true
			}
		}
		return nil
	}

	evalJSONObject := func(path, label string) *schemas.LLMPluginShortCircuit {
		res := gjson.GetBytes(body, path)
		if !res.Exists() || res.Raw == "" {
			return nil
		}
		var parsed any
		if err := sonic.Unmarshal([]byte(res.Raw), &parsed); err != nil {
			return nil
		}
		next, changed, errResp := walkJSONStrings(parsed, func(s string) (*schemas.BifrostError, string) {
			return p.evaluateAndRewriteText(ctx, rule, s, schemas.RedactionPhaseInput, label)
		})
		if errResp != nil {
			return &schemas.LLMPluginShortCircuit{Error: errResp}
		}
		if changed {
			if nb, err := sjson.SetBytes(body, path, next); err == nil {
				body = nb
				mutated = true
			}
		}
		return nil
	}

	if sysParts := gjson.GetBytes(body, prefix+"systemInstruction.parts"); sysParts.IsArray() {
		n := len(sysParts.Array())
		for i := 0; i < n; i++ {
			if sc := evalText(fmt.Sprintf("%ssystemInstruction.parts.%d.text", prefix, i), "proxy systemInstruction"); sc != nil {
				return sc
			}
		}
	}

	if contents := gjson.GetBytes(body, prefix+"contents"); contents.IsArray() {
		numContents := len(contents.Array())
		for ci := 0; ci < numContents; ci++ {
			parts := gjson.GetBytes(body, fmt.Sprintf("%scontents.%d.parts", prefix, ci))
			if !parts.IsArray() {
				continue
			}
			numParts := len(parts.Array())
			for pi := 0; pi < numParts; pi++ {
				partPrefix := fmt.Sprintf("%scontents.%d.parts.%d", prefix, ci, pi)
				if sc := evalText(partPrefix+".text", "proxy input"); sc != nil {
					return sc
				}
				if sc := evalJSONObject(partPrefix+".functionCall.args", "proxy functionCall.args"); sc != nil {
					return sc
				}
				if sc := evalJSONObject(partPrefix+".functionResponse.response", "proxy functionResponse.response"); sc != nil {
					return sc
				}
				if respParts := gjson.GetBytes(body, partPrefix+".functionResponse.parts"); respParts.IsArray() {
					numRP := len(respParts.Array())
					for rpi := 0; rpi < numRP; rpi++ {
						if sc := evalText(fmt.Sprintf("%s.functionResponse.parts.%d.text", partPrefix, rpi), "proxy functionResponse.parts"); sc != nil {
							return sc
						}
					}
				}
			}
		}
	}

	// Prompt Guardrails (LLM Judge)
	for _, pid := range rule.ProviderConfigIDs {
		if judge, ok := p.config.judges[pid]; ok && judge != nil {
			text := extractPassthroughRequestText(&schemas.BifrostPassthroughRequest{Body: body})
			if blocked, reason, err := judge.evaluate(ctx, text); err != nil {
				p.logWarn("guardrails: rule %q prompt judge error on proxy input: %v", rule.Name, err)
			} else if blocked {
				return blockShortCircuitSimple(rule, reason)
			}
		}
	}

	if mutated {
		req.Body = body
	}
	return nil
}

// extractPassthroughJSONPayload extracts the JSON payload from either a raw JSON body
// or an SSE frame ("data: <json>"). Returns (jsonBytes, isSSE, prefixBeforeJSON, suffixAfterJSON).
func extractPassthroughJSONPayload(raw []byte) (jsonBytes []byte, isSSE bool, ssePrefix []byte, sseSuffix []byte) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, false, nil, nil
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		return raw, false, nil, nil
	}
	// Look for "data:" line inside an SSE frame
	idx := bytes.Index(raw, []byte("data:"))
	if idx < 0 {
		return nil, true, nil, nil
	}
	afterData := idx + len("data:")
	if afterData < len(raw) && raw[afterData] == ' ' {
		afterData++
	}
	lineEnd := bytes.IndexByte(raw[afterData:], '\n')
	var payload []byte
	var suffix []byte
	if lineEnd >= 0 {
		payload = bytes.TrimRight(raw[afterData:afterData+lineEnd], "\r")
		suffix = raw[afterData+lineEnd:]
	} else {
		payload = bytes.TrimRight(raw[afterData:], "\r")
	}
	pTrimmed := bytes.TrimSpace(payload)
	if len(pTrimmed) == 0 || bytes.Equal(pTrimmed, []byte("[DONE]")) || !gjson.ValidBytes(pTrimmed) {
		return nil, true, nil, nil
	}
	return pTrimmed, true, raw[:afterData], suffix
}

// extractPassthroughResponseText concatenates text from an Antigravity passthrough response body or SSE frame.
func extractPassthroughResponseText(resp *schemas.BifrostPassthroughResponse) string {
	if resp == nil || len(resp.Body) == 0 {
		return ""
	}
	jsonBytes, _, _, _ := extractPassthroughJSONPayload(resp.Body)
	if len(jsonBytes) == 0 {
		return ""
	}
	prefix := antigravityResponsePrefix(jsonBytes)
	cands := gjson.GetBytes(jsonBytes, prefix+"candidates")
	if !cands.IsArray() {
		return ""
	}
	var b strings.Builder
	for _, cand := range cands.Array() {
		parts := cand.Get("content.parts")
		if !parts.IsArray() {
			continue
		}
		for _, part := range parts.Array() {
			if txt := part.Get("text").String(); txt != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(txt)
			}
			if args := part.Get("functionCall.args"); args.Exists() {
				collectJSONStrings(args, &b)
			}
		}
	}
	return b.String()
}

// applyRulesToPassthroughResponse evaluates output guardrail rules against an Antigravity
// passthrough response (unary JSON or SSE frame).
func (p *Plugin) applyRulesToPassthroughResponse(
	ctx *schemas.BifrostContext,
	rule *Rule,
	resp *schemas.BifrostPassthroughResponse,
) *schemas.BifrostError {
	if resp == nil || len(resp.Body) == 0 {
		return nil
	}
	jsonBytes, isSSE, ssePrefix, sseSuffix := extractPassthroughJSONPayload(resp.Body)
	if len(jsonBytes) == 0 {
		return nil
	}
	prefix := antigravityResponsePrefix(jsonBytes)
	cands := gjson.GetBytes(jsonBytes, prefix+"candidates")
	if !cands.IsArray() {
		return nil
	}

	mutated := false
	numCands := len(cands.Array())
	for ci := 0; ci < numCands; ci++ {
		parts := gjson.GetBytes(jsonBytes, fmt.Sprintf("%scandidates.%d.content.parts", prefix, ci))
		if !parts.IsArray() {
			continue
		}
		numParts := len(parts.Array())
		for pi := 0; pi < numParts; pi++ {
			partPrefix := fmt.Sprintf("%scandidates.%d.content.parts.%d", prefix, ci, pi)

			// 1. part.text
			if textRes := gjson.GetBytes(jsonBytes, partPrefix+".text"); textRes.Exists() && textRes.Type == gjson.String {
				orig := textRes.String()
				errResp, updated := p.evaluateAndRewriteText(ctx, rule, orig, schemas.RedactionPhaseOutput, "proxy output")
				if errResp != nil {
					return errResp
				}
				if updated != orig {
					if nb, err := sjson.SetBytes(jsonBytes, partPrefix+".text", updated); err == nil {
						jsonBytes = nb
						mutated = true
					}
				}
			}

			// 2. part.functionCall.args
			if argsRes := gjson.GetBytes(jsonBytes, partPrefix+".functionCall.args"); argsRes.Exists() && argsRes.Raw != "" {
				var parsed any
				if err := sonic.Unmarshal([]byte(argsRes.Raw), &parsed); err == nil {
					next, changed, errResp := walkJSONStrings(parsed, func(s string) (*schemas.BifrostError, string) {
						return p.evaluateAndRewriteText(ctx, rule, s, schemas.RedactionPhaseOutput, "proxy output functionCall.args")
					})
					if errResp != nil {
						return errResp
					}
					if changed {
						if nb, err := sjson.SetBytes(jsonBytes, partPrefix+".functionCall.args", next); err == nil {
							jsonBytes = nb
							mutated = true
						}
					}
				}
			}
		}
	}

	// Prompt Guardrails (LLM Judge)
	for _, pid := range rule.ProviderConfigIDs {
		if judge, ok := p.config.judges[pid]; ok && judge != nil {
			text := extractPassthroughResponseText(&schemas.BifrostPassthroughResponse{Body: jsonBytes})
			if blocked, reason, err := judge.evaluate(ctx, text); err != nil {
				p.logWarn("guardrails: rule %q prompt judge error on proxy output: %v", rule.Name, err)
			} else if blocked {
				return blockErrorSimple(rule, reason)
			}
		}
	}

	if mutated {
		if isSSE {
			out := make([]byte, 0, len(ssePrefix)+len(jsonBytes)+len(sseSuffix))
			out = append(out, ssePrefix...)
			out = append(out, jsonBytes...)
			out = append(out, sseSuffix...)
			resp.Body = out
		} else {
			resp.Body = jsonBytes
		}
	}
	return nil
}

// restorePassthroughEgress restores reversible redaction placeholders on Antigravity
// passthrough responses:
// - parts[].text -> partially masked (e.g. ghp_***cdef), with streaming carry buffer for SSE
// - parts[].functionCall.args -> original full secret
func restorePassthroughEgress(resp *schemas.BifrostPassthroughResponse, ctx *schemas.BifrostContext) {
	if resp == nil || len(resp.Body) == 0 || ctx == nil {
		return
	}
	tracker := GetOrCreateTracker(ctx)
	if !tracker.HasTokens() {
		return
	}

	jsonBytes, isSSE, ssePrefix, sseSuffix := extractPassthroughJSONPayload(resp.Body)
	if len(jsonBytes) == 0 {
		return
	}
	prefix := antigravityResponsePrefix(jsonBytes)
	cands := gjson.GetBytes(jsonBytes, prefix+"candidates")
	if !cands.IsArray() {
		return
	}

	maskedMap := tracker.GetAllTokensToMasked()
	secretMap := tracker.GetAllTokensToSecret()
	isStreamEnd := false
	if v := ctx.Value(schemas.BifrostContextKeyStreamEndIndicator); v != nil {
		if b, ok := v.(bool); ok && b {
			isStreamEnd = true
		}
	}

	mutated := false
	numCands := len(cands.Array())
	for ci := 0; ci < numCands; ci++ {
		finishReason := gjson.GetBytes(jsonBytes, fmt.Sprintf("%scandidates.%d.finishReason", prefix, ci)).String()
		isLast := isStreamEnd || finishReason != ""

		parts := gjson.GetBytes(jsonBytes, fmt.Sprintf("%scandidates.%d.content.parts", prefix, ci))
		lastTextPartIdx := -1
		if parts.IsArray() {
			numParts := len(parts.Array())
			for pi := 0; pi < numParts; pi++ {
				partPrefix := fmt.Sprintf("%scandidates.%d.content.parts.%d", prefix, ci, pi)

				// 1. part.text -> partially masked
				if textRes := gjson.GetBytes(jsonBytes, partPrefix+".text"); textRes.Exists() && textRes.Type == gjson.String {
					lastTextPartIdx = pi
					orig := textRes.String()
					var updated string
					if isSSE {
						updated = tracker.StreamReplaceContent(ci, orig, isLast)
					} else {
						updated = replacePlaceholders(orig, maskedMap)
					}
					if updated != orig {
						if nb, err := sjson.SetBytes(jsonBytes, partPrefix+".text", updated); err == nil {
							jsonBytes = nb
							mutated = true
						}
					}
				}

				// 2. part.functionCall.args -> original full secret
				if argsRes := gjson.GetBytes(jsonBytes, partPrefix+".functionCall.args"); argsRes.Exists() && argsRes.Raw != "" {
					var parsed any
					if err := sonic.Unmarshal([]byte(argsRes.Raw), &parsed); err == nil {
						next, changed, _ := walkJSONStrings(parsed, func(s string) (*schemas.BifrostError, string) {
							return nil, replacePlaceholders(s, secretMap)
						})
						if changed {
							if nb, err := sjson.SetBytes(jsonBytes, partPrefix+".functionCall.args", next); err == nil {
								jsonBytes = nb
								mutated = true
							}
						}
					}
				}
			}
		}

		// Flush any held carry buffer on stream/candidate completion
		if isSSE && isLast {
			if flushed := tracker.FlushContentCarry(ci); flushed != "" {
				if lastTextPartIdx >= 0 {
					path := fmt.Sprintf("%scandidates.%d.content.parts.%d.text", prefix, ci, lastTextPartIdx)
					cur := gjson.GetBytes(jsonBytes, path).String()
					if nb, err := sjson.SetBytes(jsonBytes, path, cur+flushed); err == nil {
						jsonBytes = nb
						mutated = true
					}
				} else {
					partIdx := 0
					if parts.IsArray() {
						partIdx = len(parts.Array())
					}
					path := fmt.Sprintf("%scandidates.%d.content.parts.%d.text", prefix, ci, partIdx)
					if nb, err := sjson.SetBytes(jsonBytes, path, flushed); err == nil {
						jsonBytes = nb
						mutated = true
					}
				}
			}
		}
	}

	if mutated {
		if isSSE {
			out := make([]byte, 0, len(ssePrefix)+len(jsonBytes)+len(sseSuffix))
			out = append(out, ssePrefix...)
			out = append(out, jsonBytes...)
			out = append(out, sseSuffix...)
			resp.Body = out
		} else {
			resp.Body = jsonBytes
		}
	}
}

// extractResponsesRequestText concatenates text from a BifrostResponsesRequest.
func extractResponsesRequestText(req *schemas.BifrostResponsesRequest) string {
	if req == nil {
		return ""
	}
	var b strings.Builder
	if req.Params != nil && req.Params.Instructions != nil && *req.Params.Instructions != "" {
		b.WriteString(*req.Params.Instructions)
	}
	for i := range req.Input {
		msg := &req.Input[i]
		if msg.Content != nil {
			if msg.Content.ContentStr != nil && *msg.Content.ContentStr != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(*msg.Content.ContentStr)
			}
			for j := range msg.Content.ContentBlocks {
				if blk := &msg.Content.ContentBlocks[j]; blk.Text != nil && *blk.Text != "" {
					if b.Len() > 0 {
						b.WriteByte('\n')
					}
					b.WriteString(*blk.Text)
				}
			}
		}
		if msg.ResponsesToolMessage != nil {
			if msg.ResponsesToolMessage.Arguments != nil && *msg.ResponsesToolMessage.Arguments != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(*msg.ResponsesToolMessage.Arguments)
			}
			if msg.ResponsesToolMessage.Output != nil {
				if msg.ResponsesToolMessage.Output.ResponsesToolCallOutputStr != nil && *msg.ResponsesToolMessage.Output.ResponsesToolCallOutputStr != "" {
					if b.Len() > 0 {
						b.WriteByte('\n')
					}
					b.WriteString(*msg.ResponsesToolMessage.Output.ResponsesToolCallOutputStr)
				}
				for j := range msg.ResponsesToolMessage.Output.ResponsesFunctionToolCallOutputBlocks {
					if blk := &msg.ResponsesToolMessage.Output.ResponsesFunctionToolCallOutputBlocks[j]; blk.Text != nil && *blk.Text != "" {
						if b.Len() > 0 {
							b.WriteByte('\n')
						}
						b.WriteString(*blk.Text)
					}
				}
			}
		}
	}
	return b.String()
}

// applyRulesToResponsesRequest evaluates rule against a BifrostResponsesRequest.
func (p *Plugin) applyRulesToResponsesRequest(
	ctx *schemas.BifrostContext,
	rule *Rule,
	req *schemas.BifrostResponsesRequest,
) *schemas.LLMPluginShortCircuit {
	if req == nil {
		return nil
	}
	if req.Params != nil && req.Params.Instructions != nil && *req.Params.Instructions != "" {
		errResp, updated := p.evaluateAndRewriteText(ctx, rule, *req.Params.Instructions, schemas.RedactionPhaseInput, "proxy instructions")
		if errResp != nil {
			return &schemas.LLMPluginShortCircuit{Error: errResp}
		}
		if updated != *req.Params.Instructions {
			req.Params.Instructions = ptr(updated)
		}
	}

	for i := range req.Input {
		msg := &req.Input[i]
		if msg.Content != nil {
			if msg.Content.ContentStr != nil {
				errResp, updated := p.evaluateAndRewriteText(ctx, rule, *msg.Content.ContentStr, schemas.RedactionPhaseInput, "proxy input")
				if errResp != nil {
					return &schemas.LLMPluginShortCircuit{Error: errResp}
				}
				if updated != *msg.Content.ContentStr {
					msg.Content.ContentStr = ptr(updated)
				}
			}
			for j := range msg.Content.ContentBlocks {
				blk := &msg.Content.ContentBlocks[j]
				if blk.Text != nil {
					errResp, updated := p.evaluateAndRewriteText(ctx, rule, *blk.Text, schemas.RedactionPhaseInput, "proxy input block")
					if errResp != nil {
						return &schemas.LLMPluginShortCircuit{Error: errResp}
					}
					if updated != *blk.Text {
						blk.Text = ptr(updated)
					}
				}
			}
		}
		if msg.ResponsesToolMessage != nil {
			if msg.ResponsesToolMessage.Arguments != nil && *msg.ResponsesToolMessage.Arguments != "" {
				errResp, updated := p.evaluateAndRewriteText(ctx, rule, *msg.ResponsesToolMessage.Arguments, schemas.RedactionPhaseInput, "proxy tool arguments")
				if errResp != nil {
					return &schemas.LLMPluginShortCircuit{Error: errResp}
				}
				if updated != *msg.ResponsesToolMessage.Arguments {
					msg.ResponsesToolMessage.Arguments = ptr(updated)
				}
			}
			if msg.ResponsesToolMessage.Output != nil {
				if msg.ResponsesToolMessage.Output.ResponsesToolCallOutputStr != nil {
					errResp, updated := p.evaluateAndRewriteText(ctx, rule, *msg.ResponsesToolMessage.Output.ResponsesToolCallOutputStr, schemas.RedactionPhaseInput, "proxy tool output")
					if errResp != nil {
						return &schemas.LLMPluginShortCircuit{Error: errResp}
					}
					if updated != *msg.ResponsesToolMessage.Output.ResponsesToolCallOutputStr {
						msg.ResponsesToolMessage.Output.ResponsesToolCallOutputStr = ptr(updated)
					}
				}
				for j := range msg.ResponsesToolMessage.Output.ResponsesFunctionToolCallOutputBlocks {
					blk := &msg.ResponsesToolMessage.Output.ResponsesFunctionToolCallOutputBlocks[j]
					if blk.Text != nil {
						errResp, updated := p.evaluateAndRewriteText(ctx, rule, *blk.Text, schemas.RedactionPhaseInput, "proxy tool output block")
						if errResp != nil {
							return &schemas.LLMPluginShortCircuit{Error: errResp}
						}
						if updated != *blk.Text {
							blk.Text = ptr(updated)
						}
					}
				}
			}
		}
	}

	// Prompt Guardrails (LLM Judge)
	for _, pid := range rule.ProviderConfigIDs {
		if judge, ok := p.config.judges[pid]; ok && judge != nil {
			text := extractResponsesRequestText(req)
			if blocked, reason, err := judge.evaluate(ctx, text); err != nil {
				p.logWarn("guardrails: rule %q prompt judge error on proxy responses input: %v", rule.Name, err)
			} else if blocked {
				return blockShortCircuitSimple(rule, reason)
			}
		}
	}

	return nil
}

// extractResponsesResponseText concatenates text from a BifrostResponsesResponse or BifrostResponsesStreamResponse.
func extractResponsesResponseText(resp *schemas.BifrostResponse) string {
	if resp == nil {
		return ""
	}
	var b strings.Builder
	if resp.ResponsesResponse != nil {
		for i := range resp.ResponsesResponse.Output {
			item := &resp.ResponsesResponse.Output[i]
			if item.Content != nil {
				if item.Content.ContentStr != nil && *item.Content.ContentStr != "" {
					if b.Len() > 0 {
						b.WriteByte('\n')
					}
					b.WriteString(*item.Content.ContentStr)
				}
				for j := range item.Content.ContentBlocks {
					if blk := &item.Content.ContentBlocks[j]; blk.Text != nil && *blk.Text != "" {
						if b.Len() > 0 {
							b.WriteByte('\n')
						}
						b.WriteString(*blk.Text)
					}
				}
			}
			if item.ResponsesToolMessage != nil && item.ResponsesToolMessage.Arguments != nil && *item.ResponsesToolMessage.Arguments != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(*item.ResponsesToolMessage.Arguments)
			}
		}
	}
	if resp.ResponsesStreamResponse != nil {
		sr := resp.ResponsesStreamResponse
		if sr.Delta != nil && *sr.Delta != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(*sr.Delta)
		}
		if sr.Text != nil && *sr.Text != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(*sr.Text)
		}
		if sr.Arguments != nil && *sr.Arguments != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(*sr.Arguments)
		}
		if sr.Part != nil && sr.Part.Text != nil && *sr.Part.Text != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(*sr.Part.Text)
		}
	}
	return b.String()
}

// applyRulesToResponsesResponse evaluates rule against a BifrostResponsesResponse or BifrostResponsesStreamResponse.
func (p *Plugin) applyRulesToResponsesResponse(
	ctx *schemas.BifrostContext,
	rule *Rule,
	resp *schemas.BifrostResponse,
) *schemas.BifrostError {
	if resp == nil {
		return nil
	}
	if resp.ResponsesResponse != nil {
		for i := range resp.ResponsesResponse.Output {
			item := &resp.ResponsesResponse.Output[i]
			if item.Content != nil {
				if item.Content.ContentStr != nil {
					errResp, updated := p.evaluateAndRewriteText(ctx, rule, *item.Content.ContentStr, schemas.RedactionPhaseOutput, "proxy output")
					if errResp != nil {
						return errResp
					}
					if updated != *item.Content.ContentStr {
						item.Content.ContentStr = ptr(updated)
					}
				}
				for j := range item.Content.ContentBlocks {
					blk := &item.Content.ContentBlocks[j]
					if blk.Text != nil {
						errResp, updated := p.evaluateAndRewriteText(ctx, rule, *blk.Text, schemas.RedactionPhaseOutput, "proxy output block")
						if errResp != nil {
							return errResp
						}
						if updated != *blk.Text {
							blk.Text = ptr(updated)
						}
					}
				}
			}
			if item.ResponsesToolMessage != nil && item.ResponsesToolMessage.Arguments != nil && *item.ResponsesToolMessage.Arguments != "" {
				errResp, updated := p.evaluateAndRewriteText(ctx, rule, *item.ResponsesToolMessage.Arguments, schemas.RedactionPhaseOutput, "proxy output tool arguments")
				if errResp != nil {
					return errResp
				}
				if updated != *item.ResponsesToolMessage.Arguments {
					item.ResponsesToolMessage.Arguments = ptr(updated)
				}
			}
		}
	}

	if resp.ResponsesStreamResponse != nil {
		sr := resp.ResponsesStreamResponse
		if sr.Delta != nil && *sr.Delta != "" {
			errResp, updated := p.evaluateAndRewriteText(ctx, rule, *sr.Delta, schemas.RedactionPhaseOutput, "proxy stream delta")
			if errResp != nil {
				return errResp
			}
			if updated != *sr.Delta {
				sr.Delta = ptr(updated)
			}
		}
		if sr.Text != nil && *sr.Text != "" {
			errResp, updated := p.evaluateAndRewriteText(ctx, rule, *sr.Text, schemas.RedactionPhaseOutput, "proxy stream text")
			if errResp != nil {
				return errResp
			}
			if updated != *sr.Text {
				sr.Text = ptr(updated)
			}
		}
		if sr.Arguments != nil && *sr.Arguments != "" {
			errResp, updated := p.evaluateAndRewriteText(ctx, rule, *sr.Arguments, schemas.RedactionPhaseOutput, "proxy stream arguments")
			if errResp != nil {
				return errResp
			}
			if updated != *sr.Arguments {
				sr.Arguments = ptr(updated)
			}
		}
		if sr.Part != nil && sr.Part.Text != nil && *sr.Part.Text != "" {
			errResp, updated := p.evaluateAndRewriteText(ctx, rule, *sr.Part.Text, schemas.RedactionPhaseOutput, "proxy stream part")
			if errResp != nil {
				return errResp
			}
			if updated != *sr.Part.Text {
				sr.Part.Text = ptr(updated)
			}
		}
		if sr.Item != nil {
			if sr.Item.Content != nil {
				if sr.Item.Content.ContentStr != nil {
					errResp, updated := p.evaluateAndRewriteText(ctx, rule, *sr.Item.Content.ContentStr, schemas.RedactionPhaseOutput, "proxy stream item")
					if errResp != nil {
						return errResp
					}
					if updated != *sr.Item.Content.ContentStr {
						sr.Item.Content.ContentStr = ptr(updated)
					}
				}
				for j := range sr.Item.Content.ContentBlocks {
					blk := &sr.Item.Content.ContentBlocks[j]
					if blk.Text != nil {
						errResp, updated := p.evaluateAndRewriteText(ctx, rule, *blk.Text, schemas.RedactionPhaseOutput, "proxy stream item block")
						if errResp != nil {
							return errResp
						}
						if updated != *blk.Text {
							blk.Text = ptr(updated)
						}
					}
				}
			}
			if sr.Item.ResponsesToolMessage != nil && sr.Item.ResponsesToolMessage.Arguments != nil && *sr.Item.ResponsesToolMessage.Arguments != "" {
				errResp, updated := p.evaluateAndRewriteText(ctx, rule, *sr.Item.ResponsesToolMessage.Arguments, schemas.RedactionPhaseOutput, "proxy stream item tool arguments")
				if errResp != nil {
					return errResp
				}
				if updated != *sr.Item.ResponsesToolMessage.Arguments {
					sr.Item.ResponsesToolMessage.Arguments = ptr(updated)
				}
			}
		}
	}

	// Prompt Guardrails (LLM Judge)
	for _, pid := range rule.ProviderConfigIDs {
		if judge, ok := p.config.judges[pid]; ok && judge != nil {
			text := extractResponsesResponseText(resp)
			if blocked, reason, err := judge.evaluate(ctx, text); err != nil {
				p.logWarn("guardrails: rule %q prompt judge error on proxy responses output: %v", rule.Name, err)
			} else if blocked {
				return blockErrorSimple(rule, reason)
			}
		}
	}

	return nil
}
