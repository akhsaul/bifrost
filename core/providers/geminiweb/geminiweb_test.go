package geminiweb

import (
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/gemini"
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
