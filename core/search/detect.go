package search

import (
	"bytes"
	"strings"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/tidwall/gjson"
)

// WebSearchIntent classifies whether an incoming request expresses web search intent
// and whether other non-search tools are present alongside it.
type WebSearchIntent uint8

const (
	// WebSearchIntentNone indicates the request carries no web search tools or options.
	WebSearchIntentNone WebSearchIntent = iota
	// WebSearchIntentPure indicates the request asks for web search with no other non-search tools.
	WebSearchIntentPure
	// WebSearchIntentMultiTool indicates the request asks for web search alongside other non-search tools.
	WebSearchIntentMultiTool
)

// IsNativeWebSearchToolType reports whether toolType identifies a native/hosted web search tool
// across OpenAI (web_search, web_search_preview*), Anthropic (web_search_*), Gemini
// (google_search, google_search_retrieval), or OpenRouter (openrouter:web_search).
func IsNativeWebSearchToolType(toolType string) bool {
	if toolType == "" {
		return false
	}
	if strings.HasPrefix(toolType, "web_search") {
		return true
	}
	if toolType == schemas.ResponsesToolTypeOpenRouterPrefix+"web_search" {
		return true
	}
	switch toolType {
	case "google_search", "googleSearch", "google_search_retrieval", "googleSearchRetrieval":
		return true
	default:
		return false
	}
}

// IsNativeWebSearchChatTool reports whether a ChatTool represents a native web search tool.
// A client-defined function tool named "web_search" (Type == "function") is treated as a
// client function unless its Type/Name explicitly denotes a native search tool; function tools
// explicitly named "google_search" or "google_search_retrieval" are also recognized.
func IsNativeWebSearchChatTool(tool *schemas.ChatTool) bool {
	if tool == nil {
		return false
	}
	if IsNativeWebSearchToolType(string(tool.Type)) {
		return true
	}
	if tool.Type == "" && IsNativeWebSearchToolType(tool.Name) {
		return true
	}
	if tool.Function != nil {
		switch tool.Function.Name {
		case "google_search", "googleSearch", "google_search_retrieval", "googleSearchRetrieval":
			return true
		}
	}
	return false
}

// IsNativeWebSearchResponsesTool reports whether a ResponsesTool represents a native web search tool.
func IsNativeWebSearchResponsesTool(tool *schemas.ResponsesTool) bool {
	if tool == nil {
		return false
	}
	if IsNativeWebSearchToolType(string(tool.Type)) {
		return true
	}
	if tool.Name != nil && tool.Type == "" && IsNativeWebSearchToolType(*tool.Name) {
		return true
	}
	return false
}

// DetectWebSearchIntent inspects req and classifies its web search intent.
// Non-search requests take a zero-allocation fast path returning WebSearchIntentNone.
func DetectWebSearchIntent(req *schemas.BifrostRequest) WebSearchIntent {
	if req == nil {
		return WebSearchIntentNone
	}
	switch req.RequestType {
	case schemas.ChatCompletionRequest, schemas.ChatCompletionStreamRequest:
		if req.ChatRequest == nil || req.ChatRequest.Params == nil {
			return WebSearchIntentNone
		}
		params := req.ChatRequest.Params
		hasWebSearch := params.WebSearchOptions != nil
		hasOtherTools := false
		for i := range params.Tools {
			if IsNativeWebSearchChatTool(&params.Tools[i]) {
				hasWebSearch = true
			} else {
				hasOtherTools = true
			}
			if hasWebSearch && hasOtherTools {
				return WebSearchIntentMultiTool
			}
		}
		if !hasWebSearch {
			return WebSearchIntentNone
		}
		if hasOtherTools {
			return WebSearchIntentMultiTool
		}
		return WebSearchIntentPure

	case schemas.ResponsesRequest, schemas.ResponsesStreamRequest:
		if req.ResponsesRequest == nil || req.ResponsesRequest.Params == nil {
			return WebSearchIntentNone
		}
		params := req.ResponsesRequest.Params
		hasWebSearch := false
		hasOtherTools := false
		for i := range params.Tools {
			if IsNativeWebSearchResponsesTool(&params.Tools[i]) {
				hasWebSearch = true
			} else {
				hasOtherTools = true
			}
			if hasWebSearch && hasOtherTools {
				return WebSearchIntentMultiTool
			}
		}
		if !hasWebSearch {
			return WebSearchIntentNone
		}
		if hasOtherTools {
			return WebSearchIntentMultiTool
		}
		return WebSearchIntentPure

	default:
		return WebSearchIntentNone
	}
}

// DetectProxyWebSearchIntent inspects raw JSON proxy request payloads (e.g. Antigravity,
// Gemini generateContent, OpenAI Chat/Responses, Anthropic Messages) for web search tools
// or web_search_options. Non-search bodies exit after a single byte scan with zero allocations.
func DetectProxyWebSearchIntent(body []byte) WebSearchIntent {
	if len(body) == 0 {
		return WebSearchIntentNone
	}
	// Zero-allocation fast path: every supported web search marker contains "search" or "Search".
	if !bytes.Contains(body, []byte("search")) && !bytes.Contains(body, []byte("Search")) {
		return WebSearchIntentNone
	}

	hasWebSearch := false
	hasOtherTools := false

	// Check web_search_options on top-level or nested request object.
	if gjson.GetBytes(body, "web_search_options").Exists() || gjson.GetBytes(body, "request.web_search_options").Exists() {
		hasWebSearch = true
	}

	inspectTools := func(tools gjson.Result) {
		if !tools.IsArray() {
			return
		}
		tools.ForEach(func(_, item gjson.Result) bool {
			itemHasSearch := false
			if t := item.Get("type").String(); IsNativeWebSearchToolType(t) {
				itemHasSearch = true
			} else if item.Get("googleSearch").Exists() ||
				item.Get("google_search").Exists() ||
				item.Get("googleSearchRetrieval").Exists() ||
				item.Get("google_search_retrieval").Exists() {
				itemHasSearch = true
			} else if fnName := item.Get("function.name").String(); IsNativeWebSearchToolType(fnName) && strings.Contains(fnName, "google_search") {
				itemHasSearch = true
			}
			if itemHasSearch {
				hasWebSearch = true
			} else {
				hasOtherTools = true
			}
			if item.Get("functionDeclarations").Exists() || item.Get("function_declarations").Exists() {
				hasOtherTools = true
			}
			return !(hasWebSearch && hasOtherTools)
		})
	}

	inspectTools(gjson.GetBytes(body, "tools"))
	if !(hasWebSearch && hasOtherTools) {
		inspectTools(gjson.GetBytes(body, "request.tools"))
	}

	if !hasWebSearch {
		return WebSearchIntentNone
	}
	if hasOtherTools {
		return WebSearchIntentMultiTool
	}
	return WebSearchIntentPure
}

// NormalizeProviderModel splits slash-delimited "provider/model" values when provider is empty,
// or strips a redundant matching provider prefix from model.
func NormalizeProviderModel(provider, model string) (string, string) {
	p := strings.TrimSpace(provider)
	m := strings.TrimSpace(model)
	if m == "" {
		return p, m
	}
	if p == "" {
		if prefix, rest, ok := strings.Cut(m, "/"); ok && strings.TrimSpace(prefix) != "" && strings.TrimSpace(rest) != "" {
			return strings.TrimSpace(prefix), strings.TrimSpace(rest)
		}
		return "", m
	}
	if prefix, rest, ok := strings.Cut(m, "/"); ok && strings.EqualFold(strings.TrimSpace(prefix), p) && strings.TrimSpace(rest) != "" {
		return p, strings.TrimSpace(rest)
	}
	return p, m
}

// ExtractSearchRequestFromBifrostRequest extracts a BifrostSearchRequest (query + search options)
// from an incoming Chat or Responses request for CEL evaluation and pure short-circuit execution.
func ExtractSearchRequestFromBifrostRequest(req *schemas.BifrostRequest) *schemas.BifrostSearchRequest {
	if req == nil {
		return &schemas.BifrostSearchRequest{}
	}
	provider, model, _ := req.GetRequestFields()
	normProv, normModel := NormalizeProviderModel(string(provider), model)
	out := &schemas.BifrostSearchRequest{
		Provider: normProv,
		Model:    normModel,
	}

	switch req.RequestType {
	case schemas.ChatCompletionRequest, schemas.ChatCompletionStreamRequest:
		if req.ChatRequest != nil {
			out.Query = lastUserTextFromChat(req.ChatRequest.Input)
			if req.ChatRequest.Params != nil {
				if opts := req.ChatRequest.Params.WebSearchOptions; opts != nil {
					if opts.SearchContextSize != nil {
						switch strings.ToLower(*opts.SearchContextSize) {
						case "high":
							out.SearchDepth = "advanced"
						case "low", "medium":
							out.SearchDepth = "basic"
						}
					}
					if opts.Filters != nil {
						out.IncludeDomains = opts.Filters.AllowedDomains
					}
					if opts.UserLocation != nil && opts.UserLocation.Approximate != nil && opts.UserLocation.Approximate.Country != nil {
						out.Country = *opts.UserLocation.Approximate.Country
					}
				}
				for i := range req.ChatRequest.Params.Tools {
					t := &req.ChatRequest.Params.Tools[i]
					if len(t.AllowedDomains) > 0 && len(out.IncludeDomains) == 0 {
						out.IncludeDomains = t.AllowedDomains
					}
					if len(t.BlockedDomains) > 0 && len(out.ExcludeDomains) == 0 {
						out.ExcludeDomains = t.BlockedDomains
					}
					if t.UserLocation != nil && t.UserLocation.Country != nil && out.Country == "" {
						out.Country = *t.UserLocation.Country
					}
				}
			}
		}
	case schemas.ResponsesRequest, schemas.ResponsesStreamRequest:
		if req.ResponsesRequest != nil {
			out.Query = lastUserTextFromResponses(req.ResponsesRequest.Input)
			if req.ResponsesRequest.Params != nil {
				for i := range req.ResponsesRequest.Params.Tools {
					ws := req.ResponsesRequest.Params.Tools[i].ResponsesToolWebSearch
					if ws == nil {
						continue
					}
					if ws.SearchContextSize != nil && out.SearchDepth == "" {
						switch strings.ToLower(*ws.SearchContextSize) {
						case "high":
							out.SearchDepth = "advanced"
						case "low", "medium":
							out.SearchDepth = "basic"
						}
					}
					if ws.Filters != nil {
						if len(ws.Filters.AllowedDomains) > 0 && len(out.IncludeDomains) == 0 {
							out.IncludeDomains = ws.Filters.AllowedDomains
						}
						if len(ws.Filters.BlockedDomains) > 0 && len(out.ExcludeDomains) == 0 {
							out.ExcludeDomains = ws.Filters.BlockedDomains
						}
					}
					if ws.UserLocation != nil && ws.UserLocation.Country != nil && out.Country == "" {
						out.Country = *ws.UserLocation.Country
					}
				}
			}
		}
	}
	return out
}

// ExtractSearchQueryFromProxyBody extracts the last user message text from an Antigravity,
// Gemini, Chat, or Responses raw JSON payload.
func ExtractSearchQueryFromProxyBody(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	// Antigravity / Gemini contents[].parts[].text
	if contents := gjson.GetBytes(body, "request.contents"); contents.IsArray() {
		if q := lastUserTextFromGeminiJSON(contents); q != "" {
			return q
		}
	}
	if contents := gjson.GetBytes(body, "contents"); contents.IsArray() {
		if q := lastUserTextFromGeminiJSON(contents); q != "" {
			return q
		}
	}
	// OpenAI Chat / Anthropic messages[].content
	if msgs := gjson.GetBytes(body, "messages"); msgs.IsArray() {
		var last string
		msgs.ForEach(func(_, m gjson.Result) bool {
			if m.Get("role").String() != "user" {
				return true
			}
			c := m.Get("content")
			if c.Type == gjson.String {
				if s := strings.TrimSpace(c.String()); s != "" {
					last = s
				}
			} else if c.IsArray() {
				var parts []string
				c.ForEach(func(_, b gjson.Result) bool {
					if txt := strings.TrimSpace(b.Get("text").String()); txt != "" {
						parts = append(parts, txt)
					}
					return true
				})
				if len(parts) > 0 {
					last = strings.Join(parts, "\n")
				}
			}
			return true
		})
		if last != "" {
			return last
		}
	}
	return ""
}

func lastUserTextFromGeminiJSON(contents gjson.Result) string {
	var last string
	contents.ForEach(func(_, item gjson.Result) bool {
		role := item.Get("role").String()
		if role != "" && role != "user" {
			return true
		}
		var parts []string
		item.Get("parts").ForEach(func(_, p gjson.Result) bool {
			if txt := strings.TrimSpace(p.Get("text").String()); txt != "" {
				parts = append(parts, txt)
			}
			return true
		})
		if len(parts) > 0 {
			last = strings.Join(parts, "\n")
		}
		return true
	})
	return last
}

func lastUserTextFromChat(msgs []schemas.ChatMessage) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != schemas.ChatMessageRoleUser || msgs[i].Content == nil {
			continue
		}
		if msgs[i].Content.ContentStr != nil && strings.TrimSpace(*msgs[i].Content.ContentStr) != "" {
			return strings.TrimSpace(*msgs[i].Content.ContentStr)
		}
		if len(msgs[i].Content.ContentBlocks) > 0 {
			var parts []string
			for _, b := range msgs[i].Content.ContentBlocks {
				if b.Text != nil && strings.TrimSpace(*b.Text) != "" {
					parts = append(parts, strings.TrimSpace(*b.Text))
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n")
			}
		}
	}
	return ""
}

func lastUserTextFromResponses(msgs []schemas.ResponsesMessage) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != nil && *msgs[i].Role != schemas.ResponsesInputMessageRoleUser {
			continue
		}
		if msgs[i].Content == nil {
			continue
		}
		if msgs[i].Content.ContentStr != nil && strings.TrimSpace(*msgs[i].Content.ContentStr) != "" {
			return strings.TrimSpace(*msgs[i].Content.ContentStr)
		}
		if len(msgs[i].Content.ContentBlocks) > 0 {
			var parts []string
			for _, b := range msgs[i].Content.ContentBlocks {
				if b.Text != nil && strings.TrimSpace(*b.Text) != "" {
					parts = append(parts, strings.TrimSpace(*b.Text))
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "\n")
			}
		}
	}
	return ""
}

// ParseSearchToolArguments extracts BifrostSearchRequest fields from a web_search function tool call's JSON arguments.
func ParseSearchToolArguments(arguments string) *schemas.BifrostSearchRequest {
	var args struct {
		Query          string   `json:"query"`
		Q              string   `json:"q"`
		MaxResults     int      `json:"max_results"`
		NumResults     int      `json:"numResults"`
		Count          int      `json:"count"`
		SearchDepth    string   `json:"search_depth"`
		Topic          string   `json:"topic"`
		Category       string   `json:"category"`
		TimeRange      string   `json:"time_range"`
		IncludeDomains []string `json:"include_domains"`
		ExcludeDomains []string `json:"exclude_domains"`
		Country        string   `json:"country"`
	}
	if strings.TrimSpace(arguments) != "" {
		_ = sonic.Unmarshal([]byte(arguments), &args)
	}
	q := strings.TrimSpace(args.Query)
	if q == "" {
		q = strings.TrimSpace(args.Q)
	}
	maxRes := args.MaxResults
	if maxRes <= 0 {
		if args.NumResults > 0 {
			maxRes = args.NumResults
		} else if args.Count > 0 {
			maxRes = args.Count
		}
	}
	topic := strings.TrimSpace(args.Topic)
	if topic == "" {
		topic = strings.TrimSpace(args.Category)
	}
	return &schemas.BifrostSearchRequest{
		Query:          q,
		MaxResults:     maxRes,
		SearchDepth:    strings.TrimSpace(args.SearchDepth),
		Topic:          topic,
		TimeRange:      strings.TrimSpace(args.TimeRange),
		IncludeDomains: args.IncludeDomains,
		ExcludeDomains: args.ExcludeDomains,
		Country:        strings.TrimSpace(args.Country),
	}
}
