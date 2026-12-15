package geminiweb

import (
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/gemini"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/toolbridge"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

func TestParseKeyCookies(t *testing.T) {
	t.Run("raw cookie header", func(t *testing.T) {
		got, err := parseKeyCookies("SID=s1; __Secure-1PSID=p1; __Secure-1PSIDTS=ts1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == "" {
			t.Fatal("expected non-empty cookie header")
		}
	})

	t.Run("gsb account json", func(t *testing.T) {
		got, err := parseKeyCookies(`{"cookies":"SID=s1; __Secure-1PSID=p1; __Secure-1PSIDTS=ts1"}`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == "" {
			t.Fatal("expected non-empty cookie header")
		}
	})

	t.Run("cookie-editor json array", func(t *testing.T) {
		got, err := parseKeyCookies(`[{"name":"__Secure-1PSID","value":"p1","domain":".google.com"},{"name":"__Secure-1PSIDTS","value":"ts1","domain":".google.com"}]`)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == "" {
			t.Fatal("expected non-empty cookie header")
		}
	})

	t.Run("empty rejected", func(t *testing.T) {
		if _, err := parseKeyCookies("   "); err == nil {
			t.Fatal("expected error for empty cookies")
		}
	})
}

func TestNoFrameTimeoutForPayload(t *testing.T) {
	hydrogen := gemini.ModelInfo{ModelID: "56fdd199312815e2", ModelName: "gemini-4-hydrogen"}
	neon := gemini.ModelInfo{ModelID: "e6fa609c3fa255c0", ModelName: "gemini-4-neon"}

	if got := noFrameTimeoutForPayload(hydrogen, "low", 1000, 0); got != 30*time.Second {
		t.Fatalf("small low hydrogen expected 30s, got %v", got)
	}
	if got := noFrameTimeoutForPayload(neon, "low", 1000, 0); got != 45*time.Second {
		t.Fatalf("small low neon expected 45s, got %v", got)
	}
	if got := noFrameTimeoutForPayload(hydrogen, "low", 1000, 4); got != defaultNoFrameTimeout {
		t.Fatalf("with attachments expected %v, got %v", defaultNoFrameTimeout, got)
	}
	if got := noFrameTimeoutForPayload(hydrogen, "low", largePromptNoFrameBytes+1, 0); got != defaultNoFrameTimeout {
		t.Fatalf("large prompt expected %v, got %v", defaultNoFrameTimeout, got)
	}
	if got := noFrameTimeoutForPayload(hydrogen, "medium", 1000, 0); got != defaultNoFrameTimeout {
		t.Fatalf("medium effort expected %v, got %v", defaultNoFrameTimeout, got)
	}
}

func TestResolveThinkingEffort(t *testing.T) {
	if got := resolveThinkingEffort("gemini-web/gemini-4-hydrogen@think=low", nil); got != "low" {
		t.Fatalf("expected inline low, got %q", got)
	}
	if got := resolveThinkingEffort("gemini-4-hydrogen-low", nil); got != "low" {
		t.Fatalf("expected suffix low, got %q", got)
	}
	if base, eff := splitEffortSuffix("gemini-4-hydrogen-low"); base != "gemini-4-hydrogen" || eff != "low" {
		t.Fatalf("expected splitEffortSuffix(gemini-4-hydrogen-low)=(gemini-4-hydrogen, low), got (%q, %q)", base, eff)
	}
	if base, eff := splitEffortSuffix("gemini-4-carbon-xhigh"); base != "gemini-4-carbon" || eff != "xhigh" {
		t.Fatalf("expected splitEffortSuffix(gemini-4-carbon-xhigh)=(gemini-4-carbon, xhigh), got (%q, %q)", base, eff)
	}
	if got := resolveThinkingEffort("gemini-4-carbon-xhigh", nil); got != "xhigh" {
		t.Fatalf("expected suffix xhigh, got %q", got)
	}
	high := "high"
	params := &schemas.ChatParameters{Reasoning: &schemas.ChatReasoning{Effort: &high}}
	if got := resolveThinkingEffort("gemini-4-hydrogen", params); got != "high" {
		t.Fatalf("expected params high, got %q", got)
	}
}

func TestToRawMessages(t *testing.T) {
	txt := "Describe this image"
	msgs := []schemas.ChatMessage{
		{
			Role: schemas.ChatMessageRoleUser,
			Content: &schemas.ChatMessageContent{
				ContentBlocks: []schemas.ChatContentBlock{
					{Type: schemas.ChatContentBlockTypeText, Text: &txt},
					{
						Type: schemas.ChatContentBlockTypeImage,
						ImageURLStruct: &schemas.ChatInputImage{
							URL: "data:image/png;base64,iVBORw0KGgo=",
						},
					},
				},
			},
		},
	}
	raw := toRawMessages(msgs)
	if len(raw) != 1 {
		t.Fatalf("expected 1 message, got %d", len(raw))
	}
	parts, ok := raw[0]["content"].([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("expected 2 content parts, got %#v", raw[0]["content"])
	}
}

func TestProviderInterfaceCompliance(t *testing.T) {
	p, err := NewGeminiWebProvider(&schemas.ProviderConfig{}, nil)
	if err != nil {
		t.Fatalf("NewGeminiWebProvider failed: %v", err)
	}
	var _ schemas.Provider = p
	if p.GetProviderKey() != schemas.GeminiWeb {
		t.Fatalf("expected provider key %q, got %q", schemas.GeminiWeb, p.GetProviderKey())
	}
}

func TestValidateStreamCompletion(t *testing.T) {
	if err := validateStreamCompletion(false, false, ""); err == nil {
		t.Fatal("expected error when no candidate selected")
	}
	if err := validateStreamCompletion(true, false, "partial"); err == nil {
		t.Fatal("expected error when stream did not complete")
	}
	if err := validateStreamCompletion(true, true, "   "); err == nil {
		t.Fatal("expected error when final text is empty")
	}
	if err := validateStreamCompletion(true, true, "hello world"); err != nil {
		t.Fatalf("unexpected error for valid reply: %v", err)
	}
}

func TestValidateCookiesAndExtract(t *testing.T) {
	if err := ValidateCookies("FOO=bar; BAZ=qux"); err == nil {
		t.Fatal("expected error when __Secure-1PSID and SID are both missing")
	}
	if err := ValidateCookies("__Secure-1PSID=abc; __Secure-1PSIDTS=def"); err != nil {
		t.Fatalf("expected valid cookies with __Secure-1PSID, got: %v", err)
	}
	if err := ValidateCookies("SID=xyz; HSID=123"); err != nil {
		t.Fatalf("expected valid cookies with SID, got: %v", err)
	}

	key := schemas.Key{
		ID:    "k-gw",
		Value: *schemas.NewSecretVar("SID=legacy"),
		GeminiWebKeyConfig: &schemas.GeminiWebKeyConfig{
			Cookies:   *schemas.NewSecretVar("__Secure-1PSID=preferred"),
			Temporary: true,
		},
	}
	if got := extractRawKeyCookies(key); got != "__Secure-1PSID=preferred" {
		t.Fatalf("expected GeminiWebKeyConfig.Cookies to take precedence, got %q", got)
	}
}

func TestResponsesStreamFallbackToolCalls(t *testing.T) {
	state := schemas.AcquireChatToResponsesStreamState()
	defer schemas.ReleaseChatToResponsesStreamState(state)

	role := string(schemas.ChatMessageRoleAssistant)
	calls := toBifrostToolCalls([]toolbridge.Call{
		{Name: "read_file", Arguments: map[string]any{"Path": "/tmp/a.txt"}},
	})
	tcChunk := &schemas.BifrostChatResponse{
		ID:     "chatcmpl-test",
		Object: "chat.completion.chunk",
		Model:  "gemini-4-hydrogen",
		Choices: []schemas.BifrostResponseChoice{
			{
				Index: 0,
				ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
					Delta: &schemas.ChatStreamResponseChoiceDelta{
						Role:      &role,
						ToolCalls: calls,
					},
				},
			},
		},
	}

	var events []*schemas.BifrostResponsesStreamResponse
	events = append(events, tcChunk.ToBifrostResponsesStreamResponse(state)...)

	fr := "tool_calls"
	finalChunk := providerUtils.CreateBifrostChatCompletionChunkResponse("chatcmpl-test", &schemas.BifrostLLMUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}, &fr, 1, "gemini-4-hydrogen", 0)
	events = append(events, finalChunk.ToBifrostResponsesStreamResponse(state)...)

	var sawFunctionCallItem, sawCompleted bool
	for _, ev := range events {
		if ev == nil {
			continue
		}
		if ev.Type == schemas.ResponsesStreamResponseTypeOutputItemAdded && ev.Item != nil && ev.Item.Type != nil && *ev.Item.Type == schemas.ResponsesMessageTypeFunctionCall {
			sawFunctionCallItem = true
		}
		if ev.Type == schemas.ResponsesStreamResponseTypeCompleted {
			sawCompleted = true
		}
	}
	if !sawFunctionCallItem {
		t.Fatalf("expected Responses output_item.added for function_call, got %d events", len(events))
	}
	if !sawCompleted {
		t.Fatalf("expected Responses response.completed event, got %d events", len(events))
	}
}

func TestChatCompletionStreamAttachesRawRequestOnError(t *testing.T) {
	p, err := NewGeminiWebProvider(&schemas.ProviderConfig{
		SendBackRawRequest:  true,
		SendBackRawResponse: true,
	}, nil)
	if err != nil {
		t.Fatalf("NewGeminiWebProvider failed: %v", err)
	}
	defer p.manager.Close()

	ctx := schemas.NewBifrostContext(t.Context(), schemas.NoDeadline)
	req := &schemas.BifrostChatRequest{
		Provider: schemas.GeminiWeb,
		Model:    "gemini-4-neon",
	}
	// Empty key triggers an early error in getClient; RawRequest must still be attached.
	_, bErr := p.ChatCompletionStream(ctx, nil, nil, schemas.Key{}, req)
	if bErr == nil {
		t.Fatal("expected error for empty key")
	}
	rawReq, ok := bErr.ExtraFields.RawRequest.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any RawRequest on error, got %T (%v)", bErr.ExtraFields.RawRequest, bErr.ExtraFields.RawRequest)
	}
	if rawReq["model"] != "gemini-4-neon" {
		t.Fatalf("expected RawRequest.model=gemini-4-neon, got %v", rawReq["model"])
	}

	// When raw capture is disabled, RawRequest must remain nil.
	pDisabled, err := NewGeminiWebProvider(&schemas.ProviderConfig{}, nil)
	if err != nil {
		t.Fatalf("NewGeminiWebProvider failed: %v", err)
	}
	defer pDisabled.manager.Close()
	_, bErr2 := pDisabled.ChatCompletionStream(ctx, nil, nil, schemas.Key{}, req)
	if bErr2 == nil {
		t.Fatal("expected error for empty key")
	}
	if bErr2.ExtraFields.RawRequest != nil {
		t.Fatalf("expected nil RawRequest when capture disabled, got %v", bErr2.ExtraFields.RawRequest)
	}
}

func BenchmarkToRawMessages(b *testing.B) {
	txt := "Hello Gemini Web"
	msgs := []schemas.ChatMessage{
		{Role: schemas.ChatMessageRoleSystem, Content: &schemas.ChatMessageContent{ContentStr: &txt}},
		{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: &txt}},
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = toRawMessages(msgs)
	}
}

func BenchmarkAccountManagerGetClientCached(b *testing.B) {
	mgr := newAccountManagerWithOptions(nil, nil, "", 0)
	defer mgr.Close()
	key := schemas.Key{
		ID:    "k1",
		Value: *schemas.NewSecretVar("SID=s1; __Secure-1PSID=p1; __Secure-1PSIDTS=ts1"),
	}
	if _, err := mgr.getClient(key); err != nil {
		b.Fatalf("warmup failed: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := mgr.getClient(key); err != nil {
			b.Fatal(err)
		}
	}
}
