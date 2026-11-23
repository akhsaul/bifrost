package opencodezenfree

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

// Compile-time check that opencodeZenFreeProvider satisfies the full Provider interface.
var _ schemas.Provider = (*opencodeZenFreeProvider)(nil)

func TestOpencodeZenFreeProviderConstructor(t *testing.T) {
	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	if provider.GetProviderKey() != schemas.OpencodeZenFree {
		t.Errorf("expected provider key %s, got %s", schemas.OpencodeZenFree, provider.GetProviderKey())
	}
	if provider.networkConfig.BaseURL != DefaultBaseURL {
		t.Errorf("expected base URL %s, got %s", DefaultBaseURL, provider.networkConfig.BaseURL)
	}
}

func TestOpencodeZenFreeMandatoryHeadersAndReasoning(t *testing.T) {
	type capturedRequest struct {
		method  string
		path    string
		headers map[string]string
		body    map[string]any
	}

	var (
		mu       sync.Mutex
		captures []capturedRequest
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		var payload map[string]any
		_ = json.Unmarshal(bodyBytes, &payload)

		capturedHeaders := make(map[string]string)
		for k, v := range r.Header {
			if len(v) > 0 {
				capturedHeaders[k] = v[0]
			}
		}

		mu.Lock()
		captures = append(captures, capturedRequest{
			method:  r.Method,
			path:    r.URL.Path,
			headers: capturedHeaders,
			body:    payload,
		})
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("who are you?"),
				},
			},
		},
	}

	resp, bErr := provider.Responses(ctx, schemas.Key{}, req)
	if bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}
	if resp == nil || resp.ID == nil || *resp.ID != "resp_123" {
		t.Fatalf("unexpected response: %+v", resp)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(captures) != 1 {
		t.Fatalf("expected 1 captured request, got %d", len(captures))
	}

	capReq := captures[0]
	if capReq.path != opencodeZenFreeResponsesPath {
		t.Errorf("expected path %s, got %s", opencodeZenFreeResponsesPath, capReq.path)
	}

	// Verify headers match the working opencode capture
	expectedHeaders := map[string]string{
		"Authorization":     "Bearer public",
		"User-Agent":        DefaultUserAgent,
		"X-Opencode-Client": "cli",
	}

	for k, expectedVal := range expectedHeaders {
		gotVal, ok := capReq.headers[k]
		if !ok || gotVal != expectedVal {
			t.Errorf("header %q = %q (present=%v), want %q", k, gotVal, ok, expectedVal)
		}
	}
	for _, removed := range []string{
		"Http-Referer", "X-Title", "X-Stainless-Arch", "X-Stainless-Lang",
		"X-Stainless-Os", "X-Stainless-Runtime",
	} {
		if _, ok := capReq.headers[removed]; ok {
			t.Errorf("header %q must not be sent", removed)
		}
	}

	// Dynamic x-opencode-session header: ses_<12hex><14base62>; the quartet must agree.
	sessionHdr, hasSession := capReq.headers["X-Opencode-Session"]
	if !hasSession {
		t.Errorf("missing x-opencode-session header")
	} else {
		re := regexp.MustCompile(`^ses_[0-9a-f]{12}[0-9A-Za-z]{14}$`)
		if !re.MatchString(sessionHdr) {
			t.Errorf("x-opencode-session %q does not match regex %s", sessionHdr, re.String())
		}
		for _, hdr := range []string{"X-Opencode-Session-Id", "X-Session-Affinity", "X-Session-Id"} {
			if capReq.headers[hdr] != sessionHdr {
				t.Errorf("session quartet diverged: session=%q %s=%q", sessionHdr, hdr, capReq.headers[hdr])
			}
		}
	}
	orgHdr, hasOrg := capReq.headers["X-Opencode-Org-Id"]
	if !hasOrg {
		t.Errorf("missing x-opencode-org-id header")
	} else {
		re := regexp.MustCompile(`^org_01[0-9A-HJKMNP-TV-Z]{24}$`)
		if !re.MatchString(orgHdr) {
			t.Errorf("x-opencode-org-id %q does not match regex %s", orgHdr, re.String())
		}
	}
	projHdr, hasProj := capReq.headers["X-Opencode-Project"]
	if !hasProj {
		t.Errorf("missing x-opencode-project header")
	} else {
		re := regexp.MustCompile(`^[0-9a-f]{40}$`)
		if !re.MatchString(projHdr) {
			t.Errorf("x-opencode-project %q does not match 40-hex SHA1", projHdr)
		}
	}
	// traceparent/b3 must share trace-id and span-id.
	traceparent, hasTP := capReq.headers["Traceparent"]
	b3, hasB3 := capReq.headers["B3"]
	if !hasTP || !hasB3 {
		t.Errorf("missing trace headers (traceparent=%v b3=%v)", hasTP, hasB3)
	} else {
		parts := strings.Split(traceparent, "-")
		if len(parts) != 4 || !strings.HasPrefix(b3, parts[1]+"-"+parts[2]+"-1-") {
			t.Errorf("trace headers diverged: traceparent=%q b3=%q", traceparent, b3)
		}
	}

	// Verify reasoning and store injected into request body
	reasoningObj, hasReasoning := capReq.body["reasoning"].(map[string]any)
	if !hasReasoning {
		t.Fatalf("request body missing 'reasoning' object: %+v", capReq.body)
	}
	if reasoningObj["effort"] != "auto" {
		t.Errorf("expected reasoning.effort 'auto', got %v", reasoningObj["effort"])
	}
	if reasoningObj["summary"] != "auto" {
		t.Errorf("expected reasoning.summary 'auto', got %v", reasoningObj["summary"])
	}

	storeVal, hasStore := capReq.body["store"].(bool)
	if !hasStore || storeVal != false {
		t.Errorf("expected store: false, got %v (present=%v)", storeVal, hasStore)
	}

	// Verify instructions, prompt_cache_key (== session), and dummy tools
	if capReq.body["instructions"] != DefaultInstructions {
		t.Errorf("expected instructions %q, got %v", DefaultInstructions, capReq.body["instructions"])
	}
	if capReq.body["prompt_cache_key"] != sessionHdr {
		t.Errorf("expected prompt_cache_key == session %q, got %v", sessionHdr, capReq.body["prompt_cache_key"])
	}
	tools, hasTools := capReq.body["tools"].([]any)
	if !hasTools || len(tools) != 3 {
		t.Fatalf("expected 3 default tools, got %v (present=%v)", capReq.body["tools"], hasTools)
	}
	for i, want := range []string{"edit", "read", "shell"} {
		tool, ok := tools[i].(map[string]any)
		if !ok || tool["name"] != want || tool["type"] != "function" {
			t.Errorf("tool[%d] = %v, want function tool %q", i, tools[i], want)
		}
	}
}

func TestOpencodeZenFreeStreamingHeaders(t *testing.T) {
	var capturedAccept string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_stream\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("streaming test"),
				},
			},
		},
	}

	postHookRunner := func(_ *schemas.BifrostContext, result *schemas.BifrostResponse, _ *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
		return result, nil
	}
	stream, bErr := provider.ResponsesStream(ctx, postHookRunner, nil, schemas.Key{}, req)
	if bErr != nil {
		t.Fatalf("ResponsesStream failed: %v", bErr.Error)
	}
	if stream != nil {
		for range stream {
		}
	}

	if capturedAccept != "text/event-stream" {
		t.Errorf("streaming accept header = %q, want text/event-stream", capturedAccept)
	}
}

func TestOpencodeZenFreeWorkingDirectorySystemPromptDerivesProjectID(t *testing.T) {
	var capturedProject string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedProject = r.Header.Get("X-Opencode-Project")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_stream\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	p, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("unexpected constructor error: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Params: &schemas.ResponsesParameters{
			Instructions: schemas.Ptr("You are an assistant.\nWorking directory: /mnt/data/Projects/bifrost\n"),
		},
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hello"),
				},
			},
		},
	}
	postHookRunner := func(_ *schemas.BifrostContext, result *schemas.BifrostResponse, _ *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
		return result, nil
	}
	stream, bifrostErr := p.ResponsesStream(ctx, postHookRunner, nil, schemas.Key{}, req)
	if bifrostErr != nil {
		t.Fatalf("unexpected responses error: %v", bifrostErr)
	}
	if stream != nil {
		for range stream {
		}
	}

	wantProject := SHA1String("/mnt/data/Projects/bifrost")
	if capturedProject != wantProject {
		t.Errorf("expected X-Opencode-Project %q, got %q", wantProject, capturedProject)
	}
}

func TestOpencodeZenFreeChatCompletionAndReasoning(t *testing.T) {
	var (
		mu         sync.Mutex
		calledPath string
		body       map[string]any
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(bodyBytes, &payload)

		mu.Lock()
		calledPath = r.URL.Path
		body = payload
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"sequence_number\":1,\"delta\":\"hello\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":2,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"status\":\"completed\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	chatReq := &schemas.BifrostChatRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ChatMessage{
			{
				Role: schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("hello"),
				},
			},
		},
	}

	resp, bErr := provider.ChatCompletion(ctx, schemas.Key{}, chatReq)
	if bErr != nil {
		t.Fatalf("ChatCompletion failed: %v", bErr.Error)
	}
	if resp == nil || len(resp.Choices) == 0 {
		t.Fatalf("unexpected ChatCompletion response: %+v", resp)
	}
	choice := resp.Choices[0]
	if choice.ChatNonStreamResponseChoice == nil || choice.ChatNonStreamResponseChoice.Message == nil || choice.ChatNonStreamResponseChoice.Message.Content == nil || choice.ChatNonStreamResponseChoice.Message.Content.ContentStr == nil || *choice.ChatNonStreamResponseChoice.Message.Content.ContentStr != "hello" {
		t.Fatalf("unexpected ChatCompletion response content: %+v", resp)
	}

	mu.Lock()
	defer mu.Unlock()
	if calledPath != opencodeZenFreeResponsesPath {
		t.Errorf("expected path %s, got %s", opencodeZenFreeResponsesPath, calledPath)
	}
	// Verify input array exists (Responses API format)
	if _, hasInput := body["input"]; !hasInput {
		t.Errorf("expected 'input' field in request body, got %v", body)
	}
	// Verify reasoning effort and summary
	reasoningObj, hasReasoning := body["reasoning"].(map[string]any)
	if !hasReasoning {
		t.Fatalf("request body missing 'reasoning' object: %+v", body)
	}
	if reasoningObj["effort"] != "auto" {
		t.Errorf("expected reasoning.effort 'auto', got %v", reasoningObj["effort"])
	}
	if reasoningObj["summary"] != "auto" {
		t.Errorf("expected reasoning.summary 'auto', got %v", reasoningObj["summary"])
	}
	if storeVal, hasStore := body["store"].(bool); !hasStore || storeVal != false {
		t.Errorf("expected store: false, got %v (present=%v)", storeVal, hasStore)
	}
	if body["instructions"] != DefaultInstructions {
		t.Errorf("expected instructions %q, got %v", DefaultInstructions, body["instructions"])
	}
	if tools, ok := body["tools"].([]any); !ok || len(tools) != 3 {
		t.Errorf("expected 3 default tools on chat path, got %v", body["tools"])
	}
}

// TestOpencodeZenFreeChatStreamOptionsDroppedOnResponsesPath pins that a chat
// request with stream_options.include_usage (what OpenCode CLI and most OpenAI
// clients send) does not leak an empty "stream_options": {} into the Responses
// body this provider sends. The upstream rejects that object on models served
// through portable routing, e.g.:
//
//	stream_options: requires a native Responses target; portable routing
//	requires the full conversation in input
func TestOpencodeZenFreeChatStreamOptionsDroppedOnResponsesPath(t *testing.T) {
	var (
		mu         sync.Mutex
		calledPath string
		body       map[string]any
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(bodyBytes, &payload)

		mu.Lock()
		calledPath = r.URL.Path
		body = payload
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"sequence_number\":1,\"delta\":\"hello\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":2,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"status\":\"completed\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	chatReq := &schemas.BifrostChatRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ChatMessage{
			{
				Role: schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("hello"),
				},
			},
		},
		Params: &schemas.ChatParameters{
			StreamOptions: &schemas.ChatStreamOptions{IncludeUsage: schemas.Ptr(true)},
		},
	}

	if _, bErr := provider.ChatCompletion(ctx, schemas.Key{}, chatReq); bErr != nil {
		t.Fatalf("ChatCompletion failed: %v", bErr.Error)
	}

	mu.Lock()
	defer mu.Unlock()
	if calledPath != opencodeZenFreeResponsesPath {
		t.Fatalf("expected path %s, got %s", opencodeZenFreeResponsesPath, calledPath)
	}
	if streamOptions, ok := body["stream_options"]; ok {
		t.Fatalf("Responses body must not carry stream_options for an include_usage-only chat request, got %v", streamOptions)
	}
}

func TestOpencodeZenFreeChatCompletionStreaming(t *testing.T) {
	var (
		mu         sync.Mutex
		calledPath string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calledPath = r.URL.Path
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_item.added\",\"sequence_number\":1,\"item\":{\"type\":\"message\",\"role\":\"assistant\"}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"sequence_number\":2,\"delta\":\"hello stream\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":3,\"response\":{\"id\":\"resp_stream\",\"object\":\"response\",\"status\":\"completed\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	chatReq := &schemas.BifrostChatRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ChatMessage{
			{
				Role: schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("streaming test"),
				},
			},
		},
	}

	postHookRunner := func(_ *schemas.BifrostContext, result *schemas.BifrostResponse, _ *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
		return result, nil
	}
	stream, bErr := provider.ChatCompletionStream(ctx, postHookRunner, nil, schemas.Key{}, chatReq)
	if bErr != nil {
		t.Fatalf("ChatCompletionStream failed: %v", bErr.Error)
	}
	if stream == nil {
		t.Fatal("expected non-nil stream channel")
	}

	var chunks []*schemas.BifrostStreamChunk
	for chunk := range stream {
		chunks = append(chunks, chunk)
	}

	mu.Lock()
	defer mu.Unlock()
	if calledPath != opencodeZenFreeResponsesPath {
		t.Errorf("expected path %s, got %s", opencodeZenFreeResponsesPath, calledPath)
	}

	foundDelta := false
	for _, ch := range chunks {
		if ch.BifrostChatResponse != nil && len(ch.BifrostChatResponse.Choices) > 0 {
			choice := ch.BifrostChatResponse.Choices[0]
			if choice.ChatStreamResponseChoice != nil && choice.ChatStreamResponseChoice.Delta != nil && choice.ChatStreamResponseChoice.Delta.Content != nil {
				if *choice.ChatStreamResponseChoice.Delta.Content == "hello stream" {
					foundDelta = true
				}
			}
		}
	}
	if !foundDelta {
		t.Errorf("did not find converted delta content 'hello stream' in stream chunks: %+v", chunks)
	}
}

func TestOpencodeZenFreeListModels(t *testing.T) {
	var (
		mu         sync.Mutex
		calledPath string
		headers    map[string]string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calledPath = r.URL.Path
		headers = make(map[string]string)
		for k, vs := range r.Header {
			if len(vs) > 0 {
				headers[k] = vs[0]
			}
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"object":"list","data":[{"id":"muse-spark-1.3-contributor-free","object":"model","created":1700000000,"owned_by":"opencode"}]}`)
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	keys := []schemas.Key{
		{
			ID:     "opencode-zen-free-default",
			Name:   "default",
			Weight: 1.0,
			Models: schemas.WhiteList{"*"},
		},
	}
	resp, bErr := provider.ListModels(ctx, keys, &schemas.BifrostListModelsRequest{})
	if bErr != nil {
		t.Fatalf("ListModels failed: %v", bErr.Error)
	}
	if resp == nil || len(resp.Data) != 1 || resp.Data[0].ID != "opencode-zen-free/muse-spark-1.3-contributor-free" {
		t.Fatalf("unexpected ListModels response: %+v", resp)
	}

	mu.Lock()
	defer mu.Unlock()
	if calledPath != "/v1/models" {
		t.Errorf("expected path /v1/models, got %s", calledPath)
	}
	// Verify headers match the working opencode capture
	if auth, exists := headers["Authorization"]; !exists || auth != DefaultAuth {
		t.Errorf("expected Authorization header %q, got %q (exists=%v)", DefaultAuth, auth, exists)
	}
	if headers["User-Agent"] != DefaultUserAgent {
		t.Errorf("expected User-Agent %q, got %q", DefaultUserAgent, headers["User-Agent"])
	}
	if headers["X-Opencode-Client"] != "cli" {
		t.Errorf("expected X-Opencode-Client cli, got %q", headers["X-Opencode-Client"])
	}
	if _, hasSession := headers["X-Opencode-Session"]; !hasSession {
		t.Errorf("expected X-Opencode-Session header to be present")
	}
	if _, ok := headers["X-Opencode-Project"]; !ok {
		t.Errorf("expected X-Opencode-Project header to be present")
	}
	if _, ok := headers["Traceparent"]; !ok {
		t.Errorf("expected Traceparent header to be present")
	}
	if _, ok := headers["B3"]; !ok {
		t.Errorf("expected B3 header to be present")
	}
}

func TestOpencodeZenFreeListModelsKeyless(t *testing.T) {
	var (
		mu         sync.Mutex
		calledPath string
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calledPath = r.URL.Path
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"object":"list","data":[{"id":"muse-spark-1.3-contributor-free","object":"model","created":1700000000,"owned_by":"opencode"}]}`)
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	// Zero keys — the keyless path must still hit /v1/models and surface a
	// provider-level KeyStatus with the empty sentinel KeyID.
	resp, bErr := provider.ListModels(ctx, nil, &schemas.BifrostListModelsRequest{})
	if bErr != nil {
		t.Fatalf("ListModels (keyless) failed: %v", bErr.Error)
	}
	if resp == nil || len(resp.Data) != 1 || resp.Data[0].ID != "opencode-zen-free/muse-spark-1.3-contributor-free" {
		t.Fatalf("unexpected keyless ListModels response: %+v", resp)
	}
	if len(resp.KeyStatuses) != 1 || resp.KeyStatuses[0].KeyID != "" || resp.KeyStatuses[0].Provider != schemas.OpencodeZenFree {
		t.Fatalf("expected one provider-level KeyStatus with empty KeyID, got %+v", resp.KeyStatuses)
	}

	mu.Lock()
	defer mu.Unlock()
	if calledPath != "/v1/models" {
		t.Errorf("expected path /v1/models, got %s", calledPath)
	}
}

func TestOpencodeZenFreeClientValuesWinOverDefaults(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	customName := "my_tool"
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hi"),
				},
			},
		},
		Params: &schemas.ResponsesParameters{
			Instructions:   schemas.Ptr("custom instructions"),
			PromptCacheKey: schemas.Ptr("custom-cache-key"),
			Reasoning: &schemas.ResponsesParametersReasoning{
				Effort:  schemas.Ptr("xhigh"),
				Summary: schemas.Ptr("detailed"),
			},
			Tools: []schemas.ResponsesTool{
				{
					Type: schemas.ResponsesToolTypeFunction,
					Name: &customName,
					ResponsesToolFunction: &schemas.ResponsesToolFunction{
						Strict: schemas.Ptr(false),
					},
				},
			},
		},
	}

	if _, bErr := provider.Responses(ctx, schemas.Key{}, req); bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}

	reasoningObj, ok := body["reasoning"].(map[string]any)
	if !ok {
		t.Fatalf("request body missing 'reasoning' object: %+v", body)
	}
	if reasoningObj["effort"] != "xhigh" {
		t.Errorf("client reasoning.effort must win, got %v", reasoningObj["effort"])
	}
	if reasoningObj["summary"] != "detailed" {
		t.Errorf("client reasoning.summary must win, got %v", reasoningObj["summary"])
	}
	wantInstructions := "custom instructions\n" + OpencodeEnvTag
	if body["instructions"] != wantInstructions {
		t.Errorf("client instructions must have env tag added, got %v, want %v", body["instructions"], wantInstructions)
	}
	if body["prompt_cache_key"] != "custom-cache-key" {
		t.Errorf("client prompt_cache_key must win, got %v", body["prompt_cache_key"])
	}
	tools, ok := body["tools"].([]any)
	if !ok || len(tools) != 4 {
		t.Fatalf("client tools must win plus missing dummies filled (4 tools), got %v", body["tools"])
	}
	if tool, ok := tools[0].(map[string]any); !ok || tool["name"] != customName {
		t.Errorf("client tool must win, got %v", tools[0])
	}
	names := map[string]bool{}
	for _, item := range tools {
		if tool, ok := item.(map[string]any); ok {
			if name, ok := tool["name"].(string); ok {
				names[name] = true
			}
		}
	}
	for _, want := range []string{"edit", "read", "shell"} {
		if !names[want] {
			t.Errorf("missing dummy tool %q must have been filled in, got names %v", want, names)
		}
	}
}

func TestOpencodeZenFreePartialToolsMerge(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	// Client sends a REAL "read" tool plus an unrelated custom tool: only the
	// missing edit/shell dummies may be added, and the client's read must stay.
	clientReadDesc := "real read implementation"
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hi"),
				},
			},
		},
		Params: &schemas.ResponsesParameters{
			Tools: []schemas.ResponsesTool{
				{
					Type:        schemas.ResponsesToolTypeFunction,
					Name:        schemas.Ptr("read"),
					Description: schemas.Ptr(clientReadDesc),
					ResponsesToolFunction: &schemas.ResponsesToolFunction{
						Strict: schemas.Ptr(false),
					},
				},
				{
					Type: schemas.ResponsesToolTypeFunction,
					Name: schemas.Ptr("custom"),
					ResponsesToolFunction: &schemas.ResponsesToolFunction{
						Strict: schemas.Ptr(false),
					},
				},
			},
		},
	}

	if _, bErr := provider.Responses(ctx, schemas.Key{}, req); bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}

	tools, ok := body["tools"].([]any)
	if !ok || len(tools) != 4 {
		t.Fatalf("expected 4 tools (2 client + 2 missing dummies), got %v", body["tools"])
	}
	byName := map[string]map[string]any{}
	for _, item := range tools {
		tool, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("tool entry is not an object: %v", item)
		}
		name, _ := tool["name"].(string)
		byName[name] = tool
	}
	if byName["read"]["description"] != clientReadDesc {
		t.Errorf("client 'read' tool must not be overwritten, got %v", byName["read"])
	}
	if byName["custom"] == nil {
		t.Errorf("client 'custom' tool must be preserved, got names %v", byName)
	}
	for _, want := range []string{"edit", "shell"} {
		if byName[want] == nil {
			t.Errorf("missing dummy %q must have been filled in", want)
		}
	}
}

func TestOpencodeZenFreeSystemPromptExtractedToInstructions(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleSystem),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("Be concise."),
				},
			},
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hi"),
				},
			},
		},
	}

	if _, bErr := provider.Responses(ctx, schemas.Key{}, req); bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}

	wantInstructions := "Be concise.\n" + OpencodeEnvTag
	if body["instructions"] != wantInstructions {
		t.Errorf("system message must move to instructions with env tag, got %v, want %v", body["instructions"], wantInstructions)
	}
	input, ok := body["input"].([]any)
	if !ok {
		t.Fatalf("expected input array, got %v", body["input"])
	}
	for _, item := range input {
		if msg, ok := item.(map[string]any); ok && msg["role"] == "system" {
			t.Errorf("system message must be removed from input, got %v", body["input"])
		}
	}
	if len(input) != 1 {
		t.Errorf("expected 1 remaining input message, got %v", body["input"])
	}

	// Test that if system message already carries <env>, it is kept as-is without appending another <env>
	alreadyEnvReq := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleSystem),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("Be concise.\n<env>Working directory: /my/project</env>"),
				},
			},
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hi"),
				},
			},
		},
	}
	if _, bErr := provider.Responses(schemas.NewBifrostContext(nil, time.Time{}), schemas.Key{}, alreadyEnvReq); bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}
	if body["instructions"] != "Be concise.\n<env>Working directory: /my/project</env>" {
		t.Errorf("existing <env> must not be duplicated, got %v", body["instructions"])
	}
}

func TestOpencodeZenFreeExplicitInstructionsUntouched(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleSystem),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("system stays"),
				},
			},
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hi"),
				},
			},
		},
		Params: &schemas.ResponsesParameters{
			Instructions: schemas.Ptr("explicit"),
		},
	}

	if _, bErr := provider.Responses(ctx, schemas.Key{}, req); bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}

	wantExplicit := "explicit\n" + OpencodeEnvTag
	if body["instructions"] != wantExplicit {
		t.Errorf("explicit instructions without env must get env tag, got %v, want %v", body["instructions"], wantExplicit)
	}
	input, ok := body["input"].([]any)
	if !ok || len(input) != 2 {
		t.Errorf("input must be untouched when instructions are explicit, got %v", body["input"])
	}

	// Test that explicit instructions already containing <env> remain untouched.
	alreadyExplicitReq := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hi"),
				},
			},
		},
		Params: &schemas.ResponsesParameters{
			Instructions: schemas.Ptr("explicit\n<env>Working directory: /my/project</env>"),
		},
	}
	if _, bErr := provider.Responses(schemas.NewBifrostContext(nil, time.Time{}), schemas.Key{}, alreadyExplicitReq); bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}
	if body["instructions"] != "explicit\n<env>Working directory: /my/project</env>" {
		t.Errorf("explicit instructions with env must be preserved as-is, got %v", body["instructions"])
	}
}

func TestOpencodeZenFreeReasoningItemWithoutSummary(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	// Shape of opencode-req-bug.json: a reasoning item carrying only
	// reasoning_text content (no summary key) at input[2]. The upstream
	// rejects it with "`input[2]` missing required field `summary`".
	reasoningType := schemas.ResponsesMessageTypeReasoning
	reasoningText := "Let me investigate the codebase first."
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("plan reminder"),
				},
			},
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("help me fix embedding"),
				},
			},
			{
				ID:   schemas.Ptr("rs_3fc246866df43e3b9ac9e7f97f38c4c34ae1801703c759dee6"),
				Type: &reasoningType,
				Content: &schemas.ResponsesMessageContent{
					ContentBlocks: []schemas.ResponsesMessageContentBlock{
						{
							Type: schemas.ResponsesOutputMessageContentTypeReasoning,
							Text: &reasoningText,
						},
					},
				},
			},
		},
	}

	if _, bErr := provider.Responses(ctx, schemas.Key{}, req); bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}

	input, ok := body["input"].([]any)
	if !ok || len(input) != 3 {
		t.Fatalf("expected 3 input items on the wire, got %v", body["input"])
	}
	item, ok := input[2].(map[string]any)
	if !ok {
		t.Fatalf("input[2] is not an object: %v", input[2])
	}
	summary, ok := item["summary"].([]any)
	if !ok || len(summary) == 0 {
		t.Fatalf("input[2] must carry a non-empty summary array, got %v", item["summary"])
	}
	entry, ok := summary[0].(map[string]any)
	if !ok || entry["type"] != "summary_text" || entry["text"] != reasoningText {
		t.Errorf("summary must be converted from reasoning_text content, got %v", summary[0])
	}
	if content, hasContent := item["content"]; hasContent {
		t.Errorf("reasoning_text content must be removed after conversion, got %v", content)
	}
}

func TestOpencodeZenFreeMintedReasoningIDStripped(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	// Bifrost-minted id (rs_<50hex>, as produced by chat→responses conversion)
	// with summary but no encrypted_content: a dangling server reference the
	// upstream rejects with "was not found or has expired". The id must go,
	// the summary text must stay as context.
	reasoningType := schemas.ResponsesMessageTypeReasoning
	summaryText := "thinking out loud"
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hi"),
				},
			},
			{
				ID:   schemas.Ptr("rs_8cba6e71bc32a717b4bb24f25a58741111e23baf71bf30a897"),
				Type: &reasoningType,
				ResponsesReasoning: &schemas.ResponsesReasoning{
					Summary: []schemas.ResponsesReasoningSummary{
						{Type: schemas.ResponsesReasoningContentBlockTypeSummaryText, Text: summaryText},
					},
				},
			},
		},
	}

	if _, bErr := provider.Responses(ctx, schemas.Key{}, req); bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}

	input, ok := body["input"].([]any)
	if !ok || len(input) != 2 {
		t.Fatalf("expected 2 input items on the wire, got %v", body["input"])
	}
	item, ok := input[1].(map[string]any)
	if !ok {
		t.Fatalf("input[1] is not an object: %v", input[1])
	}
	if id, hasID := item["id"]; hasID {
		t.Errorf("dangling reasoning id must be stripped, got %v", id)
	}
	summary, ok := item["summary"].([]any)
	if !ok || len(summary) != 1 {
		t.Fatalf("summary must be preserved as context, got %v", item["summary"])
	}
	if entry, ok := summary[0].(map[string]any); !ok || entry["text"] != summaryText {
		t.Errorf("summary text must be preserved, got %v", summary[0])
	}
}

func TestOpencodeZenFreeGenuineReasoningStateRestored(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	// Genuine server-issued replay state (compound id + encrypted_content, as
	// in the working direct capture): the shared converter strips the blob
	// for unknown models, so the provider must restore it and keep the id.
	reasoningType := schemas.ResponsesMessageTypeReasoning
	genuineID := "rs_6aba254700e7cd92187d4a10:rs_01a0e721a0577245b00d933b8f5c8b04"
	blob := "gfp_encrypted_blob"
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hi"),
				},
			},
			{
				ID:   schemas.Ptr(genuineID),
				Type: &reasoningType,
				ResponsesReasoning: &schemas.ResponsesReasoning{
					Summary: []schemas.ResponsesReasoningSummary{
						{Type: schemas.ResponsesReasoningContentBlockTypeSummaryText, Text: "prior thinking"},
					},
					EncryptedContent: &blob,
				},
			},
		},
	}

	if _, bErr := provider.Responses(ctx, schemas.Key{}, req); bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}

	input, ok := body["input"].([]any)
	if !ok || len(input) != 2 {
		t.Fatalf("expected 2 input items on the wire, got %v", body["input"])
	}
	item, ok := input[1].(map[string]any)
	if !ok {
		t.Fatalf("input[1] is not an object: %v", input[1])
	}
	if item["id"] != genuineID {
		t.Errorf("genuine reasoning id must be kept, got %v", item["id"])
	}
	if item["encrypted_content"] != blob {
		t.Errorf("encrypted_content must be restored on the wire, got %v", item["encrypted_content"])
	}
}

func TestOpencodeZenFreeIncludeReasoningEncryptedDefault(t *testing.T) {
	var body map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_123\",\"object\":\"response\",\"model\":\"muse-spark-1.3-contributor-free\",\"output\":[]}}\n\n")
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark-1.3-contributor-free",
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr("hi"),
				},
			},
		},
		Params: &schemas.ResponsesParameters{
			Include: []string{"code_interpreter_call.outputs"},
		},
	}

	if _, bErr := provider.Responses(ctx, schemas.Key{}, req); bErr != nil {
		t.Fatalf("Responses request failed: %v", bErr.Error)
	}

	include, ok := body["include"].([]any)
	if !ok {
		t.Fatalf("expected include array on the wire, got %v", body["include"])
	}
	found := map[string]bool{}
	for _, v := range include {
		if s, ok := v.(string); ok {
			found[s] = true
		}
	}
	if !found["code_interpreter_call.outputs"] {
		t.Errorf("client include value must be preserved, got %v", body["include"])
	}
	if !found["reasoning.encrypted_content"] {
		t.Errorf("reasoning.encrypted_content must be defaulted, got %v", body["include"])
	}
}

func TestOpencodeZenFreeErrorParsing(t *testing.T) {
	resp := &fasthttp.Response{}
	resp.SetStatusCode(fasthttp.StatusBadRequest)
	resp.SetBodyString(`{"type": "error", "error": {"type": "invalid_request", "message": "unknown free model"}}`)

	bErr := parseOpencodeZenFreeError(resp)
	if bErr == nil {
		t.Fatal("expected non-nil BifrostError")
	}
	if bErr.Error.Message != "unknown free model" {
		t.Errorf("expected error message 'unknown free model', got %q", bErr.Error.Message)
	}
	if bErr.Error.Type == nil || *bErr.Error.Type != "invalid_request" {
		t.Errorf("expected error type 'invalid_request', got %v", bErr.Error.Type)
	}
}

func TestOpencodeZenFreeUnsupportedOperations(t *testing.T) {
	cfg := &schemas.ProviderConfig{}
	p, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	if _, bErr := p.TextCompletion(ctx, schemas.Key{}, nil); bErr == nil {
		t.Error("expected error for unsupported TextCompletion")
	}
	if _, bErr := p.Embedding(ctx, schemas.Key{}, nil); bErr == nil {
		t.Error("expected error for unsupported Embedding")
	}
	if _, bErr := p.Speech(ctx, schemas.Key{}, nil); bErr == nil {
		t.Error("expected error for unsupported Speech")
	}
	if _, bErr := p.ImageGeneration(ctx, schemas.Key{}, nil); bErr == nil {
		t.Error("expected error for unsupported ImageGeneration")
	}
	if _, bErr := p.CountTokens(ctx, schemas.Key{}, nil); bErr == nil {
		t.Error("expected error for unsupported CountTokens")
	}
}

func TestOpencodeZenFreeSupportsEndpoint(t *testing.T) {
	yes := true
	setResolver := func(endpoints []string) {
		t.Helper()
		schemas.SetCapabilityResolver(func(_ schemas.ModelProvider, _ string) *schemas.ModelCapabilities {
			return &schemas.ModelCapabilities{SupportedEndpoints: endpoints}
		})
		t.Cleanup(func() { schemas.SetCapabilityResolver(nil) })
		_ = yes
	}

	setResolver([]string{"/v1/chat/completions"})
	if !schemas.ResolveModelCaps(schemas.OpencodeZenFree, "space-bunny-free").SupportsEndpoint("/v1/chat/completions", false) {
		t.Error("expected chat endpoint match")
	}
	if schemas.ResolveModelCaps(schemas.OpencodeZenFree, "space-bunny-free").SupportsEndpoint("/v1/responses", true) {
		t.Error("expected responses endpoint mismatch")
	}
	// Empty fragment never matches.
	setResolver([]string{"/v1/chat/completions"})
	if schemas.ResolveModelCaps(schemas.OpencodeZenFree, "m").SupportsEndpoint("", true) != true {
		t.Error("expected empty fragment to answer fallback")
	}
	if schemas.ResolveModelCaps(schemas.OpencodeZenFree, "m").SupportsEndpoint("", false) != false {
		t.Error("expected empty fragment to answer fallback=false")
	}
	// No record answers fallback.
	schemas.SetCapabilityResolver(func(_ schemas.ModelProvider, _ string) *schemas.ModelCapabilities { return nil })
	t.Cleanup(func() { schemas.SetCapabilityResolver(nil) })
	if !schemas.ResolveModelCaps(schemas.OpencodeZenFree, "m").SupportsEndpoint("/v1/chat/completions", true) {
		t.Error("expected nil record to answer fallback=true")
	}
	if schemas.ResolveModelCaps(schemas.OpencodeZenFree, "m").SupportsEndpoint("/v1/chat/completions", false) {
		t.Error("expected nil record to answer fallback=false")
	}
}

func TestOpencodeZenFreeClassify(t *testing.T) {
	schemas.SetCapabilityResolver(func(_ schemas.ModelProvider, m string) *schemas.ModelCapabilities {
		switch m {
		case "space-bunny-free", "opencode-zen/space-bunny-free":
			return &schemas.ModelCapabilities{SupportedEndpoints: []string{"/v1/chat/completions"}}
		case "qwen3.5-plus":
			return &schemas.ModelCapabilities{SupportedEndpoints: []string{"/v1/messages"}}
		case "muse-spark-1.3-contributor-free":
			return &schemas.ModelCapabilities{SupportedEndpoints: []string{"/v1/responses"}}
		}
		return nil
	})
	t.Cleanup(func() { schemas.SetCapabilityResolver(nil) })
	ctx := schemas.NewBifrostContext(nil, time.Time{})

	cases := []struct {
		model string
		want  opencodeZenFreeEndpoint
	}{
		{"muse-spark-1.3-contributor-free", opencodeZenFreeEndpointResponses},
		{"space-bunny-free", opencodeZenFreeEndpointChat},
		{"qwen3.5-plus", opencodeZenFreeEndpointMessages},
		{"gemini-3-flash", opencodeZenFreeEndpointGemini},
		{"GEMINI-2.5-pro", opencodeZenFreeEndpointGemini},
		{"opencode-zen/space-bunny-free", opencodeZenFreeEndpointChat},
		{"unknown-model-xyz", opencodeZenFreeEndpointResponses},
	}
	for _, tc := range cases {
		if got := classifyOpencodeZenFreeModel(ctx, tc.model); got != tc.want {
			t.Errorf("classify(%q) = %v, want %v", tc.model, got, tc.want)
		}
	}

	// Gemini is terminal: never in the fallback chain.
	chain := opencodeZenFreeFallbackChain(opencodeZenFreeEndpointChat)
	if len(chain) != 3 || chain[0] != opencodeZenFreeEndpointChat {
		t.Errorf("fallback chain from chat = %v, want [chat responses messages]", chain)
	}
	for _, e := range chain {
		if e == opencodeZenFreeEndpointGemini {
			t.Error("gemini must never appear in the fallback chain")
		}
	}
}

func TestOpencodeZenFreeUnsupportedFormatError(t *testing.T) {
	formatErr := &schemas.BifrostError{Error: &schemas.ErrorField{Message: "Model space-bunny-free is not supported for format openai"}}
	if !isUnsupportedFormatError(formatErr) {
		t.Error("expected format error to match")
	}
	for _, msg := range []string{
		"OpenCode's free tier can only be used from within OpenCode",
		"Missing API key.",
		"Internal server error",
		"",
	} {
		if isUnsupportedFormatError(&schemas.BifrostError{Error: &schemas.ErrorField{Message: msg}}) {
			t.Errorf("message %q must not match as format error", msg)
		}
	}
	if isUnsupportedFormatError(nil) {
		t.Error("nil error must not match")
	}
}

func TestOpencodeZenFreeChatDefaults(t *testing.T) {
	// Default system prompt + dummy tools + store=false.
	req := &schemas.BifrostChatRequest{
		Model: "space-bunny-free",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	}
	ensureOpencodeZenFreeChatDefaults(req)
	if len(req.Input) != 2 || req.Input[0].Role != schemas.ChatMessageRoleSystem {
		t.Fatalf("expected leading system message, got %+v", req.Input)
	}
	if req.Input[0].Content == nil || req.Input[0].Content.ContentStr == nil || *req.Input[0].Content.ContentStr != DefaultInstructions {
		t.Errorf("expected default instructions, got %+v", req.Input[0].Content)
	}
	if req.Params == nil || req.Params.Store == nil || *req.Params.Store != false {
		t.Errorf("expected store=false, got %+v", req.Params)
	}
	if len(req.Params.Tools) != 3 {
		t.Fatalf("expected 3 dummy tools, got %+v", req.Params.Tools)
	}

	// Client system prompt and tools win.
	custom := &schemas.BifrostChatRequest{
		Model: "space-bunny-free",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleSystem, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("custom")}},
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
		Params: &schemas.ChatParameters{
			Tools: []schemas.ChatTool{{
				Type:     schemas.ChatToolTypeFunction,
				Function: &schemas.ChatToolFunction{Name: "edit"},
			}},
		},
	}
	ensureOpencodeZenFreeChatDefaults(custom)
	wantCustom := "custom\n" + OpencodeEnvTag
	if len(custom.Input) != 2 || *custom.Input[0].Content.ContentStr != wantCustom {
		t.Errorf("client system prompt without env must get env tag, got %+v, want %q", custom.Input, wantCustom)
	}
	names := map[string]bool{}
	for _, tool := range custom.Params.Tools {
		if tool.Function != nil {
			names[tool.Function.Name] = true
		}
	}
	if len(custom.Params.Tools) != 3 || !names["edit"] || !names["read"] || !names["shell"] {
		t.Errorf("expected edit kept + read/shell filled, got %+v", custom.Params.Tools)
	}

	// Client system prompt already having <env> is preserved as-is.
	alreadyEnvChat := &schemas.BifrostChatRequest{
		Model: "space-bunny-free",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleSystem, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("custom\n<env>Working directory: /custom</env>")}},
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	}
	ensureOpencodeZenFreeChatDefaults(alreadyEnvChat)
	if len(alreadyEnvChat.Input) != 2 || *alreadyEnvChat.Input[0].Content.ContentStr != "custom\n<env>Working directory: /custom</env>" {
		t.Errorf("client system prompt with env must not be modified, got %+v", alreadyEnvChat.Input)
	}
}

func TestOpencodeZenFreeChatTitleGenerationPreservesDummyTools(t *testing.T) {
	// Title generation requests must still receive dummy tools (edit/read/shell)
	// while keeping the other defaults (system prompt preserved, store=false).
	for _, prompt := range []string{
		"You are a title generator for chat sessions.",
		"Generate a conversation title from the messages below.",
		"Please generate title: hello world",
		"PLEASE GENERATE TITLE FOR THIS SESSION",
	} {
		req := &schemas.BifrostChatRequest{
			Model: "space-bunny-free",
			Input: []schemas.ChatMessage{
				{Role: schemas.ChatMessageRoleSystem, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr(prompt)}},
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
			},
		}
		ensureOpencodeZenFreeChatDefaults(req)
		if len(req.Params.Tools) != 3 {
			t.Errorf("prompt %q: expected 3 dummy tools, got %+v", prompt, req.Params.Tools)
		}
		if req.Params.Store == nil || *req.Params.Store != false {
			t.Errorf("prompt %q: expected store=false, got %+v", prompt, req.Params)
		}
		wantPrompt := prompt + "\n" + OpencodeEnvTag
		if len(req.Input) != 2 || *req.Input[0].Content.ContentStr != wantPrompt {
			t.Errorf("prompt %q: system prompt must be preserved with env tag, got %+v, want %q", prompt, req.Input, wantPrompt)
		}
	}

	// Title prompt already carrying <env> must still get dummy tools and keep prompt untouched.
	alreadyEnvTitle := &schemas.BifrostChatRequest{
		Model: "space-bunny-free",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleSystem, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("title generator\n<env>Working directory: /foo</env>")}},
		},
	}
	ensureOpencodeZenFreeChatDefaults(alreadyEnvTitle)
	if len(alreadyEnvTitle.Params.Tools) != 3 {
		t.Errorf("expected 3 dummy tools for title prompt with env, got %+v", alreadyEnvTitle.Params.Tools)
	}
	if *alreadyEnvTitle.Input[0].Content.ContentStr != "title generator\n<env>Working directory: /foo</env>" {
		t.Errorf("title prompt with env must be preserved as-is, got %q", *alreadyEnvTitle.Input[0].Content.ContentStr)
	}

	// Content-block system prompt with a title phrase must also get dummy tools.
	blockReq := &schemas.BifrostChatRequest{
		Model: "space-bunny-free",
		Input: []schemas.ChatMessage{{
			Role: schemas.ChatMessageRoleSystem,
			Content: &schemas.ChatMessageContent{ContentBlocks: []schemas.ChatContentBlock{{
				Type: schemas.ChatContentBlockTypeText,
				Text: schemas.Ptr("act as a conversation title helper"),
			}}},
		}},
	}
	ensureOpencodeZenFreeChatDefaults(blockReq)
	if len(blockReq.Params.Tools) != 3 {
		t.Errorf("expected 3 dummy tools for block content title prompt, got %+v", blockReq.Params.Tools)
	}

	// Title phrase in a user message must still get the dummy tools.
	userReq := &schemas.BifrostChatRequest{
		Model: "space-bunny-free",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleSystem, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("custom")}},
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("generate title for my essay")}},
		},
	}
	ensureOpencodeZenFreeChatDefaults(userReq)
	if len(userReq.Params.Tools) != 3 {
		t.Errorf("user-message title phrase must get 3 dummy tools, got %+v", userReq.Params.Tools)
	}

	// Client-sent tools on a title request must be preserved as-is.
	clientTools := &schemas.BifrostChatRequest{
		Model: "space-bunny-free",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleSystem, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("title generator")}},
		},
		Params: &schemas.ChatParameters{
			Tools: []schemas.ChatTool{{
				Type:     schemas.ChatToolTypeFunction,
				Function: &schemas.ChatToolFunction{Name: "mytool"},
			}},
		},
	}
	ensureOpencodeZenFreeChatDefaults(clientTools)
	if len(clientTools.Params.Tools) != 4 || clientTools.Params.Tools[0].Function.Name != "mytool" {
		t.Errorf("client tools must be preserved on title requests with missing dummy tools appended, got %+v", clientTools.Params.Tools)
	}
}

func TestOpencodeZenFreeResponsesTitleGenerationPreservesDummyTools(t *testing.T) {
	// Title phrase in top-level instructions must still receive dummy tools.
	for _, instructions := range []string{
		"You are a title generator for chat sessions.",
		"Generate a conversation title from the messages below.",
		"PLEASE GENERATE TITLE FOR THIS SESSION",
	} {
		req := &schemas.BifrostResponsesRequest{
			Model: "muse-spark",
			Params: &schemas.ResponsesParameters{
				Instructions: schemas.Ptr(instructions),
			},
			Input: []schemas.ResponsesMessage{{
				Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hi")},
			}},
		}
		ensureOpencodeZenFreeDefaults(req, "ses_test")
		if len(req.Params.Tools) != 3 {
			t.Errorf("instructions %q: expected 3 dummy tools, got %+v", instructions, req.Params.Tools)
		}
		if req.Params.Store == nil || *req.Params.Store != false {
			t.Errorf("instructions %q: expected store=false, got %+v", instructions, req.Params)
		}
	}

	// Title phrase in a system input item (hoisted to instructions) must
	// also receive dummy tools.
	hoistReq := &schemas.BifrostResponsesRequest{
		Model: "muse-spark",
		Input: []schemas.ResponsesMessage{
			{
				Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleSystem),
				Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("you are a conversation title assistant")},
			},
			{
				Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hi")},
			},
		},
	}
	ensureOpencodeZenFreeDefaults(hoistReq, "ses_test")
	if len(hoistReq.Params.Tools) != 3 {
		t.Errorf("expected 3 dummy tools for hoisted title prompt, got %+v", hoistReq.Params.Tools)
	}
	wantTitle := "you are a conversation title assistant\n" + OpencodeEnvTag
	if hoistReq.Params.Instructions == nil || *hoistReq.Params.Instructions != wantTitle {
		t.Errorf("title system prompt must be hoisted to instructions with env tag, got %+v, want %q", hoistReq.Params.Instructions, wantTitle)
	}

	// Hoisted title prompt that already has <env> must remain untouched and receive dummy tools.
	alreadyEnvHoistReq := &schemas.BifrostResponsesRequest{
		Model: "muse-spark",
		Input: []schemas.ResponsesMessage{
			{
				Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleSystem),
				Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("you are a conversation title assistant\n<env>Working directory: /my/dir</env>")},
			},
			{
				Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hi")},
			},
		},
	}
	ensureOpencodeZenFreeDefaults(alreadyEnvHoistReq, "ses_test")
	if len(alreadyEnvHoistReq.Params.Tools) != 3 {
		t.Errorf("expected 3 dummy tools for already-env hoisted title prompt, got %+v", alreadyEnvHoistReq.Params.Tools)
	}
	if *alreadyEnvHoistReq.Params.Instructions != "you are a conversation title assistant\n<env>Working directory: /my/dir</env>" {
		t.Errorf("already-env title prompt must be preserved as-is, got %q", *alreadyEnvHoistReq.Params.Instructions)
	}

	// Non-title requests still get the 3 dummy tools.
	normal := &schemas.BifrostResponsesRequest{
		Model: "muse-spark",
		Input: []schemas.ResponsesMessage{{
			Role:    schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
			Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hi")},
		}},
	}
	ensureOpencodeZenFreeDefaults(normal, "ses_test")
	if len(normal.Params.Tools) != 3 {
		t.Errorf("expected 3 dummy tools for normal requests, got %+v", normal.Params.Tools)
	}
}

func TestOpencodeZenFreeSpaceBunnyHitsChatCompletions(t *testing.T) {
	var (
		mu         sync.Mutex
		calledPath string
		body       map[string]any
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(bodyBytes, &payload)
		mu.Lock()
		calledPath = r.URL.Path
		body = payload
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"space-bunny-free\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hi\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"space-bunny-free\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1,\"total_tokens\":4}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}))
	defer server.Close()

	schemas.SetCapabilityResolver(func(_ schemas.ModelProvider, m string) *schemas.ModelCapabilities {
		if m == "space-bunny-free" {
			return &schemas.ModelCapabilities{SupportedEndpoints: []string{"/v1/chat/completions"}}
		}
		return nil
	})
	t.Cleanup(func() { schemas.SetCapabilityResolver(nil) })

	cfg := &schemas.ProviderConfig{NetworkConfig: schemas.NetworkConfig{BaseURL: server.URL}}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	resp, bErr := provider.ChatCompletion(ctx, schemas.Key{}, &schemas.BifrostChatRequest{
		Model: "space-bunny-free",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	})
	if bErr != nil {
		t.Fatalf("ChatCompletion failed: %v", bErr.Error)
	}
	if resp == nil || len(resp.Choices) == 0 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	msg := resp.Choices[0].ChatNonStreamResponseChoice
	if msg == nil || msg.Message == nil || msg.Message.Content == nil || msg.Message.Content.ContentStr == nil || *msg.Message.Content.ContentStr != "hi" {
		t.Fatalf("expected accumulated content 'hi', got %+v", resp)
	}
	mu.Lock()
	defer mu.Unlock()
	if calledPath != opencodeZenFreeChatPath {
		t.Errorf("expected path %s, got %s", opencodeZenFreeChatPath, calledPath)
	}
	if _, ok := body["messages"]; !ok {
		t.Errorf("expected OpenAI chat 'messages' on the wire, got %v", body)
	}
	if _, ok := body["stream"]; !ok {
		t.Errorf("expected stream:true on the wire, got %v", body)
	}
	// Chat defaults travel on the chat path too.
	foundSystem := false
	if msgs, ok := body["messages"].([]any); ok {
		for _, m := range msgs {
			if mm, ok := m.(map[string]any); ok && mm["role"] == "system" {
				foundSystem = true
			}
		}
	}
	if !foundSystem {
		t.Errorf("expected default system message on the wire, got %v", body["messages"])
	}
}

func TestOpencodeZenFreeFallbackChatToResponses(t *testing.T) {
	var (
		mu    sync.Mutex
		paths []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == opencodeZenFreeChatPath {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, `{"type":"error","error":{"type":"ModelError","message":"Model mystery-model is not supported for format openai"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":1,\"response\":{\"id\":\"resp_fb\",\"object\":\"response\",\"status\":\"completed\",\"model\":\"mystery-model\",\"output\":[]}}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}))
	defer server.Close()

	// Datasheet says chat; the gateway rejects it as the wrong format, so the
	// provider must fall through to responses.
	schemas.SetCapabilityResolver(func(_ schemas.ModelProvider, m string) *schemas.ModelCapabilities {
		if m == "mystery-model" {
			return &schemas.ModelCapabilities{SupportedEndpoints: []string{"/v1/chat/completions"}}
		}
		return nil
	})
	t.Cleanup(func() { schemas.SetCapabilityResolver(nil) })

	cfg := &schemas.ProviderConfig{NetworkConfig: schemas.NetworkConfig{BaseURL: server.URL}}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	resp, bErr := provider.Responses(ctx, schemas.Key{}, &schemas.BifrostResponsesRequest{
		Model: "mystery-model",
		Input: []schemas.ResponsesMessage{
			{Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser), Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	})
	if bErr != nil {
		t.Fatalf("Responses failed: %v", bErr.Error)
	}
	if resp == nil || resp.ID == nil || *resp.ID != "resp_fb" {
		t.Fatalf("expected fallback responses body, got %+v", resp)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 2 || paths[0] != opencodeZenFreeChatPath || paths[1] != opencodeZenFreeResponsesPath {
		t.Errorf("expected [chat responses] attempt order, got %v", paths)
	}
}

func TestOpencodeZenFreeNonFormatErrorDoesNotFallback(t *testing.T) {
	var (
		mu    sync.Mutex
		calls int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"type":"error","error":{"type":"FreeTierError","message":"Error from provider (Console): OpenCode's free tier can only be used from within OpenCode"}}`)
	}))
	defer server.Close()

	schemas.SetCapabilityResolver(func(_ schemas.ModelProvider, m string) *schemas.ModelCapabilities {
		if m == "mystery-model" {
			return &schemas.ModelCapabilities{SupportedEndpoints: []string{"/v1/chat/completions"}}
		}
		return nil
	})
	t.Cleanup(func() { schemas.SetCapabilityResolver(nil) })

	cfg := &schemas.ProviderConfig{NetworkConfig: schemas.NetworkConfig{BaseURL: server.URL}}
	provider, err := NewOpencodeZenFreeProvider(cfg, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	if _, bErr := provider.ChatCompletion(ctx, schemas.Key{}, &schemas.BifrostChatRequest{
		Model: "mystery-model",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	}); bErr == nil {
		t.Fatal("expected the FreeTier error to surface")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Errorf("expected exactly 1 attempt (no fallback on non-format errors), got %d", calls)
	}
}

func TestOpencodeZenFreeAccumulateChatStream(t *testing.T) {
	ch := make(chan *schemas.BifrostStreamChunk, 4)
	content1, content2 := "hello ", "world"
	ch <- &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{
		ID: "chatcmpl-1", Model: "m", Created: 7,
		Choices: []schemas.BifrostResponseChoice{{Index: 0, ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
			Delta: &schemas.ChatStreamResponseChoiceDelta{Role: schemas.Ptr("assistant"), Content: &content1},
		}}},
	}}
	args1, args2 := `{"a":`, `1}`
	ch <- &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{
		ID: "chatcmpl-1", Model: "m",
		Choices: []schemas.BifrostResponseChoice{{Index: 0, ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
			Delta: &schemas.ChatStreamResponseChoiceDelta{
				Content:   &content2,
				ToolCalls: []schemas.ChatAssistantMessageToolCall{{Index: 0, Function: schemas.ChatAssistantMessageToolCallFunction{Arguments: args1}}},
			},
		}}},
	}}
	stop := "stop"
	ch <- &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{
		ID: "chatcmpl-1", Model: "m",
		Choices: []schemas.BifrostResponseChoice{{Index: 0, FinishReason: &stop, ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
			Delta: &schemas.ChatStreamResponseChoiceDelta{
				ToolCalls: []schemas.ChatAssistantMessageToolCall{{Index: 0, Function: schemas.ChatAssistantMessageToolCallFunction{Arguments: args2}}},
			},
		}}},
		Usage: &schemas.BifrostLLMUsage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5},
	}}
	close(ch)
	resp, bErr := accumulateChatStream(ch, "m")
	if bErr != nil {
		t.Fatalf("accumulate failed: %v", bErr.Error)
	}
	got := resp.Choices[0].ChatNonStreamResponseChoice.Message.Content.ContentStr
	if got == nil || *got != "hello world" {
		t.Errorf("expected merged content, got %v", got)
	}
	calls := resp.Choices[0].ChatNonStreamResponseChoice.Message.ChatAssistantMessage.ToolCalls
	if len(calls) != 1 || calls[0].Function.Arguments != `{"a":1}` {
		t.Errorf("expected merged tool args, got %+v", calls)
	}
	if resp.Choices[0].FinishReason == nil || *resp.Choices[0].FinishReason != "stop" {
		t.Errorf("expected finish stop, got %+v", resp.Choices[0].FinishReason)
	}
	if resp.Usage == nil || resp.Usage.TotalTokens != 5 {
		t.Errorf("expected usage passthrough, got %+v", resp.Usage)
	}
}

func TestOpencodeZenFreeUnaryForcesStream(t *testing.T) {
	plain := &schemas.BifrostChatRequest{Model: "m", Input: []schemas.ChatMessage{
		{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
	}}
	if plain.Params != nil {
		t.Fatal("precondition: no params")
	}
	forced, release := forceStreamTrueChat(plain)
	defer release()
	if plain.Params != nil {
		t.Error("forcing must not mutate the caller's request")
	}
	if forced.Params == nil || !forcedStreamTrue(forced.Params.ExtraParams) {
		t.Error("expected forced marker on the copy")
	}

	plainResp := &schemas.BifrostResponsesRequest{Model: "m"}
	forcedResp, releaseResp := forceStreamTrueResponses(plainResp)
	defer releaseResp()
	if plainResp.Params != nil {
		t.Error("forcing must not mutate the caller's responses request")
	}
	if forcedResp.Params == nil || !forcedStreamTrue(forcedResp.Params.ExtraParams) {
		t.Error("expected forced marker on the responses copy")
	}
}

func BenchmarkEnsureOpencodeZenFreeChatDefaults_WithEnv(b *testing.B) {
	req := &schemas.BifrostChatRequest{
		Model: "space-bunny-free",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleSystem, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("You are an assistant\n<env>Working directory: /foo</env>")}},
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ensureOpencodeZenFreeChatDefaults(req)
	}
}

func BenchmarkEnsureOpencodeZenFreeChatDefaults_WithoutEnv(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		req := &schemas.BifrostChatRequest{
			Model: "space-bunny-free",
			Input: []schemas.ChatMessage{
				{Role: schemas.ChatMessageRoleSystem, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("You are an assistant")}},
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
			},
		}
		ensureOpencodeZenFreeChatDefaults(req)
	}
}

func BenchmarkEnsureOpencodeZenFreeDefaults_WithEnv(b *testing.B) {
	req := &schemas.BifrostResponsesRequest{
		Model: "muse-spark",
		Params: &schemas.ResponsesParameters{
			Instructions: schemas.Ptr("You are an assistant\n<env>Working directory: /foo</env>"),
		},
		Input: []schemas.ResponsesMessage{
			{Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser), Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ensureOpencodeZenFreeDefaults(req, "ses_123")
	}
}

func TestOpencodeZenFreeAccumulateChatStream_RawCapture(t *testing.T) {
	t.Run("multi-frame JSON capture", func(t *testing.T) {
		ch := make(chan *schemas.BifrostStreamChunk, 2)
		ch <- &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{
			ID: "c1", Model: "m",
			Choices: []schemas.BifrostResponseChoice{{Index: 0, ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
				Delta: &schemas.ChatStreamResponseChoiceDelta{Content: schemas.Ptr("hi ")},
			}}},
			ExtraFields: schemas.BifrostResponseExtraFields{
				RawResponse: `{"id":"c1","choices":[{"delta":{"content":"hi "}}]}`,
			},
		}}
		ch <- &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{
			ID: "c1", Model: "m",
			Choices: []schemas.BifrostResponseChoice{{Index: 0, FinishReason: schemas.Ptr("stop"), ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
				Delta: &schemas.ChatStreamResponseChoiceDelta{Content: schemas.Ptr("there")},
			}}},
			ExtraFields: schemas.BifrostResponseExtraFields{
				RawRequest:  json.RawMessage(`{"model":"m","stream":true}`),
				RawResponse: `{"id":"c1","choices":[{"delta":{"content":"there"},"finish_reason":"stop"}]}`,
			},
		}}
		close(ch)

		resp, bErr := accumulateChatStream(ch, "m")
		if bErr != nil {
			t.Fatalf("unexpected error: %v", bErr)
		}
		if resp.ExtraFields.RawRequest == nil {
			t.Fatal("expected RawRequest to be preserved")
		}
		reqBytes, err := sonic.Marshal(resp.ExtraFields.RawRequest)
		if err != nil || !strings.Contains(string(reqBytes), `"stream":true`) {
			t.Fatalf("unexpected RawRequest marshal: %s (err=%v)", reqBytes, err)
		}
		if resp.ExtraFields.RawResponse == nil {
			t.Fatal("expected RawResponse to be preserved")
		}
		rawRespStr, ok := resp.ExtraFields.RawResponse.(string)
		if !ok {
			t.Fatalf("expected multi-frame RawResponse as string, got %T", resp.ExtraFields.RawResponse)
		}
		frames := strings.Split(rawRespStr, "\n\n")
		if len(frames) != 2 {
			t.Fatalf("expected 2 newline-separated frames, got %q", rawRespStr)
		}
	})

	t.Run("capture off leaves raw nil", func(t *testing.T) {
		ch := make(chan *schemas.BifrostStreamChunk, 1)
		ch <- &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{
			ID: "c1", Model: "m",
			Choices: []schemas.BifrostResponseChoice{{Index: 0, ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
				Delta: &schemas.ChatStreamResponseChoiceDelta{Content: schemas.Ptr("hi")},
			}}},
		}}
		close(ch)

		resp, bErr := accumulateChatStream(ch, "m")
		if bErr != nil {
			t.Fatalf("unexpected error: %v", bErr)
		}
		if resp.ExtraFields.RawRequest != nil || resp.ExtraFields.RawResponse != nil {
			t.Fatalf("expected raw fields nil, got req=%v resp=%v", resp.ExtraFields.RawRequest, resp.ExtraFields.RawResponse)
		}
	})
}

func TestOpencodeZenFreeAccumulateResponsesStream_RawCapture(t *testing.T) {
	t.Run("completed event preserves raw request, multi-frame raw response, latency, and headers", func(t *testing.T) {
		ch := make(chan *schemas.BifrostStreamChunk, 2)
		ch <- &schemas.BifrostStreamChunk{BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:           schemas.ResponsesStreamResponseTypeOutputTextDelta,
			SequenceNumber: 1,
			Delta:          schemas.Ptr("3 + 4 = 7"),
			ExtraFields: schemas.BifrostResponseExtraFields{
				RawResponse: `{"type":"response.output_text.delta","delta":"3 + 4 = 7"}`,
			},
		}}
		ch <- &schemas.BifrostStreamChunk{BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:           schemas.ResponsesStreamResponseTypeCompleted,
			SequenceNumber: 2,
			Response: &schemas.BifrostResponsesResponse{
				ID:    schemas.Ptr("resp_1"),
				Model: "deepseek-v4.1-flash-free",
			},
			ExtraFields: schemas.BifrostResponseExtraFields{
				Latency:                 42,
				ProviderResponseHeaders: map[string]string{"x-test": "1"},
				RawRequest:              json.RawMessage(`{"model":"deepseek-v4.1-flash-free","stream":true}`),
				RawResponse:             `{"type":"response.completed","response":{"id":"resp_1"}}`,
			},
		}}
		close(ch)

		resp, bErr := accumulateResponsesStream(ch, "deepseek-v4.1-flash-free")
		if bErr != nil {
			t.Fatalf("unexpected error: %v", bErr)
		}
		if resp.ExtraFields.Latency != 42 {
			t.Errorf("expected latency 42, got %d", resp.ExtraFields.Latency)
		}
		if resp.ExtraFields.ProviderResponseHeaders["x-test"] != "1" {
			t.Errorf("expected headers preserved, got %v", resp.ExtraFields.ProviderResponseHeaders)
		}
		reqBytes, err := sonic.Marshal(resp.ExtraFields.RawRequest)
		if err != nil || !strings.Contains(string(reqBytes), `"deepseek-v4.1-flash-free"`) {
			t.Fatalf("unexpected RawRequest: %s (err=%v)", reqBytes, err)
		}
		rawRespStr, ok := resp.ExtraFields.RawResponse.(string)
		if !ok {
			t.Fatalf("expected multi-frame RawResponse as string, got %T", resp.ExtraFields.RawResponse)
		}
		frames := strings.Split(rawRespStr, "\n\n")
		if len(frames) != 2 {
			t.Fatalf("expected 2 newline-separated frames, got %q", rawRespStr)
		}
	})

	t.Run("deltas-only fallback preserves raw capture", func(t *testing.T) {
		ch := make(chan *schemas.BifrostStreamChunk, 1)
		ch <- &schemas.BifrostStreamChunk{BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:  schemas.ResponsesStreamResponseTypeOutputTextDelta,
			Delta: schemas.Ptr("hello"),
			ExtraFields: schemas.BifrostResponseExtraFields{
				RawRequest:  json.RawMessage(`{"model":"m","stream":true}`),
				RawResponse: `{"type":"response.output_text.delta","delta":"hello"}`,
			},
		}}
		close(ch)

		resp, bErr := accumulateResponsesStream(ch, "m")
		if bErr != nil {
			t.Fatalf("unexpected error: %v", bErr)
		}
		if resp.ExtraFields.RawRequest == nil || resp.ExtraFields.RawResponse == nil {
			t.Fatalf("expected raw fields preserved on deltas-only path, got req=%v resp=%v", resp.ExtraFields.RawRequest, resp.ExtraFields.RawResponse)
		}
	})
}

func TestOpencodeZenFreeUnaryRawCapture_EndToEnd(t *testing.T) {
	var (
		mu          sync.Mutex
		sawStreamed bool
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(bodyBytes, &payload)
		if s, ok := payload["stream"].(bool); ok && s {
			mu.Lock()
			sawStreamed = true
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"model\":\"deepseek-v4.1-flash-free\"}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"sequence_number\":1,\"delta\":\"7\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"sequence_number\":2,\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"model\":\"deepseek-v4.1-flash-free\",\"status\":\"completed\",\"output\":[{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"7\"}]}]}}\n\n")
	}))
	defer server.Close()

	provider, err := NewOpencodeZenFreeProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{BaseURL: server.URL},
	}, nil)
	if err != nil {
		t.Fatalf("NewOpencodeZenFreeProvider failed: %v", err)
	}

	// Capture on with DropRaw*FromClient=true (mirrors applyRawCaptureSignals
	// when store_raw_request_response=true and send_back_raw_*=false).
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	ctx.SetValue(schemas.BifrostContextKeyCaptureRawRequest, true)
	ctx.SetValue(schemas.BifrostContextKeyCaptureRawResponse, true)
	ctx.SetValue(schemas.BifrostContextKeyDropRawRequestFromClient, true)
	ctx.SetValue(schemas.BifrostContextKeyDropRawResponseFromClient, true)

	chatResp, bErr := provider.ChatCompletion(ctx, schemas.Key{}, &schemas.BifrostChatRequest{
		Model: "deepseek-v4.1-flash-free",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("3+4?")}},
		},
	})
	if bErr != nil {
		t.Fatalf("ChatCompletion failed: %v", bErr)
	}
	mu.Lock()
	streamed := sawStreamed
	mu.Unlock()
	if !streamed {
		t.Error("expected unary ChatCompletion to force stream:true on wire")
	}
	if chatResp.ExtraFields.RawRequest == nil {
		t.Fatal("expected ExtraFields.RawRequest on unary ChatCompletion")
	}
	reqBytes, mErr := sonic.Marshal(chatResp.ExtraFields.RawRequest)
	if mErr != nil || !strings.Contains(string(reqBytes), `"stream":true`) {
		t.Fatalf("expected valid marshaled RawRequest with stream:true, got %s (err=%v)", reqBytes, mErr)
	}
	if chatResp.ExtraFields.RawResponse == nil {
		t.Fatal("expected ExtraFields.RawResponse on unary ChatCompletion")
	}
	rawRespStr, ok := chatResp.ExtraFields.RawResponse.(string)
	if !ok || !strings.Contains(rawRespStr, "response.completed") || !strings.Contains(rawRespStr, "response.created") || !strings.Contains(rawRespStr, "\n\n") {
		t.Fatalf("expected newline-separated SSE frames string in RawResponse, got %T: %v", chatResp.ExtraFields.RawResponse, chatResp.ExtraFields.RawResponse)
	}

	// Capture off: both must remain nil.
	plainCtx := schemas.NewBifrostContext(nil, time.Time{})
	plainResp, bErr := provider.ChatCompletion(plainCtx, schemas.Key{}, &schemas.BifrostChatRequest{
		Model: "deepseek-v4.1-flash-free",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("3+4?")}},
		},
	})
	if bErr != nil {
		t.Fatalf("plain ChatCompletion failed: %v", bErr)
	}
	if plainResp.ExtraFields.RawRequest != nil || plainResp.ExtraFields.RawResponse != nil {
		t.Errorf("expected nil raw fields when capture is off, got req=%v resp=%v", plainResp.ExtraFields.RawRequest, plainResp.ExtraFields.RawResponse)
	}
}

func BenchmarkAccumulateChatStream_WithoutRaw(b *testing.B) {
	c1, c2, stop := "hello ", "world", "stop"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ch := make(chan *schemas.BifrostStreamChunk, 2)
		ch <- &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{
			ID: "c1", Model: "m",
			Choices: []schemas.BifrostResponseChoice{{Index: 0, ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
				Delta: &schemas.ChatStreamResponseChoiceDelta{Content: &c1},
			}}},
		}}
		ch <- &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{
			ID: "c1", Model: "m",
			Choices: []schemas.BifrostResponseChoice{{Index: 0, FinishReason: &stop, ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
				Delta: &schemas.ChatStreamResponseChoiceDelta{Content: &c2},
			}}},
		}}
		close(ch)
		_, _ = accumulateChatStream(ch, "m")
	}
}

func BenchmarkAccumulateChatStream_WithRaw(b *testing.B) {
	c1, c2, stop := "hello ", "world", "stop"
	rawReq := json.RawMessage(`{"model":"m","stream":true}`)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ch := make(chan *schemas.BifrostStreamChunk, 2)
		ch <- &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{
			ID: "c1", Model: "m",
			Choices: []schemas.BifrostResponseChoice{{Index: 0, ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
				Delta: &schemas.ChatStreamResponseChoiceDelta{Content: &c1},
			}}},
			ExtraFields: schemas.BifrostResponseExtraFields{
				RawResponse: `{"id":"c1","choices":[{"delta":{"content":"hello "}}]}`,
			},
		}}
		ch <- &schemas.BifrostStreamChunk{BifrostChatResponse: &schemas.BifrostChatResponse{
			ID: "c1", Model: "m",
			Choices: []schemas.BifrostResponseChoice{{Index: 0, FinishReason: &stop, ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
				Delta: &schemas.ChatStreamResponseChoiceDelta{Content: &c2},
			}}},
			ExtraFields: schemas.BifrostResponseExtraFields{
				RawRequest:  rawReq,
				RawResponse: `{"id":"c1","choices":[{"delta":{"content":"world"},"finish_reason":"stop"}]}`,
			},
		}}
		close(ch)
		_, _ = accumulateChatStream(ch, "m")
	}
}

func BenchmarkAccumulateResponsesStream_WithoutRaw(b *testing.B) {
	delta := "hello"
	id := "resp_1"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ch := make(chan *schemas.BifrostStreamChunk, 2)
		ch <- &schemas.BifrostStreamChunk{BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:  schemas.ResponsesStreamResponseTypeOutputTextDelta,
			Delta: &delta,
		}}
		ch <- &schemas.BifrostStreamChunk{BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:     schemas.ResponsesStreamResponseTypeCompleted,
			Response: &schemas.BifrostResponsesResponse{ID: &id, Model: "m"},
		}}
		close(ch)
		_, _ = accumulateResponsesStream(ch, "m")
	}
}

func BenchmarkAccumulateResponsesStream_WithRaw(b *testing.B) {
	delta := "hello"
	id := "resp_1"
	rawReq := json.RawMessage(`{"model":"m","stream":true}`)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ch := make(chan *schemas.BifrostStreamChunk, 2)
		ch <- &schemas.BifrostStreamChunk{BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:  schemas.ResponsesStreamResponseTypeOutputTextDelta,
			Delta: &delta,
			ExtraFields: schemas.BifrostResponseExtraFields{
				RawResponse: `{"type":"response.output_text.delta","delta":"hello"}`,
			},
		}}
		ch <- &schemas.BifrostStreamChunk{BifrostResponsesStreamResponse: &schemas.BifrostResponsesStreamResponse{
			Type:     schemas.ResponsesStreamResponseTypeCompleted,
			Response: &schemas.BifrostResponsesResponse{ID: &id, Model: "m"},
			ExtraFields: schemas.BifrostResponseExtraFields{
				RawRequest:  rawReq,
				RawResponse: `{"type":"response.completed","response":{"id":"resp_1"}}`,
			},
		}}
		close(ch)
		_, _ = accumulateResponsesStream(ch, "m")
	}
}
