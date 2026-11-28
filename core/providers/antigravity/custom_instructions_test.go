package antigravity

import (
	"os"
	"strings"
	"testing"

	"github.com/maximhq/bifrost/core/providers/gemini"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestApplyCustomInstructionOverrides(t *testing.T) {
	// Preserve original HardcodedInstructionBlocks and restore after test
	originalBlocks := HardcodedInstructionBlocks
	defer func() {
		HardcodedInstructionBlocks = originalBlocks
	}()

	t.Run("wrap with tag enabled", func(t *testing.T) {
		HardcodedInstructionBlocks = []CustomInstructionBlock{
			{
				Tag:         "user_rules",
				Replacement: "- Custom rule 1\n- Custom rule 2",
				WrapWithTag: true,
				Enabled:     true,
			},
		}

		input := `<identity>I am AI</identity>
<user_rules>
Old default rule A
Old default rule B
</user_rules>
<guidelines>Keep comments</guidelines>`

		result := ApplyCustomInstructionOverrides(input)
		assert.Contains(t, result, "<user_rules>\n- Custom rule 1\n- Custom rule 2\n</user_rules>")
		assert.NotContains(t, result, "Old default rule A")
		assert.Contains(t, result, "<identity>I am AI</identity>")
		assert.Contains(t, result, "<guidelines>Keep comments</guidelines>")
	})

	t.Run("raw replacement without tag wrapping", func(t *testing.T) {
		HardcodedInstructionBlocks = []CustomInstructionBlock{
			{
				Tag:         "guidelines",
				Replacement: "CUSTOM_RAW_GUIDELINES",
				WrapWithTag: false,
				Enabled:     true,
			},
		}

		input := `<guidelines>Old guidelines</guidelines>`
		result := ApplyCustomInstructionOverrides(input)
		assert.Equal(t, "CUSTOM_RAW_GUIDELINES", result)
	})

	t.Run("strip block completely", func(t *testing.T) {
		HardcodedInstructionBlocks = []CustomInstructionBlock{
			{
				Tag:         "user_information",
				Replacement: "",
				WrapWithTag: false,
				Enabled:     true,
			},
		}

		input := `prefix <user_information>OS: Linux</user_information> suffix`
		result := ApplyCustomInstructionOverrides(input)
		assert.Equal(t, "prefix  suffix", result)
	})

	t.Run("disabled block is skipped", func(t *testing.T) {
		HardcodedInstructionBlocks = []CustomInstructionBlock{
			{
				Tag:         "identity",
				Replacement: "New Identity",
				WrapWithTag: true,
				Enabled:     false,
			},
		}

		input := `<identity>Old Identity</identity>`
		result := ApplyCustomInstructionOverrides(input)
		assert.Equal(t, input, result)
	})

	t.Run("tag with attributes is matched and replaced", func(t *testing.T) {
		HardcodedInstructionBlocks = []CustomInstructionBlock{
			{
				Tag:         "user_rules",
				Replacement: "New Rule",
				WrapWithTag: true,
				Enabled:     true,
			},
		}

		input := `<user_rules version="2" priority="high">Old Rules</user_rules>`
		result := ApplyCustomInstructionOverrides(input)
		assert.Equal(t, "<user_rules>\nNew Rule\n</user_rules>", result)
	})

	t.Run("literal backslash-n in backticks converts to real newline", func(t *testing.T) {
		HardcodedInstructionBlocks = []CustomInstructionBlock{
			{
				Tag:         "user_rules",
				Replacement: `- Baris 1\n- Baris 2\n- Baris 3`,
				WrapWithTag: true,
				Enabled:     true,
			},
		}

		input := `<user_rules>Old Rules</user_rules>`
		result := ApplyCustomInstructionOverrides(input)
		expected := "<user_rules>\n- Baris 1\n- Baris 2\n- Baris 3\n</user_rules>"
		assert.Equal(t, expected, result)
	})

	t.Run("empty text returns empty", func(t *testing.T) {
		assert.Empty(t, ApplyCustomInstructionOverrides(""))
	})
}

func TestCustomizeAntigravitySystemInstruction(t *testing.T) {
	originalBlocks := HardcodedInstructionBlocks
	defer func() {
		HardcodedInstructionBlocks = originalBlocks
	}()

	HardcodedInstructionBlocks = []CustomInstructionBlock{
		{
			Tag:         "user_rules",
			Replacement: "- Aturan kustom A\n- Aturan kustom B",
			WrapWithTag: true,
			Enabled:     true,
		},
		{
			Tag:         "guidelines",
			Replacement: "- Panduan kustom A",
			WrapWithTag: true,
			Enabled:     true,
		},
	}

	t.Run("empty body returns unchanged", func(t *testing.T) {
		assert.Empty(t, CustomizeAntigravitySystemInstruction(nil))
		assert.Empty(t, CustomizeAntigravitySystemInstruction([]byte{}))
	})

	t.Run("no systemInstruction returns identical bytes", func(t *testing.T) {
		body := []byte(`{"model":"gemini-3.8-flash","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
		res := CustomizeAntigravitySystemInstruction(body)
		assert.Equal(t, body, res)
	})

	t.Run("systemInstruction without active tags returns identical bytes", func(t *testing.T) {
		body := []byte(`{"request":{"systemInstruction":{"parts":[{"text":"<unrelated_tag>something</unrelated_tag>"}]}}}`)
		res := CustomizeAntigravitySystemInstruction(body)
		assert.Equal(t, body, res)
	})

	t.Run("replaces user_rules and guidelines in request.systemInstruction envelope", func(t *testing.T) {
		raw := `{
			"project": "my-project",
			"model": "gemini-3.8-flash-high",
			"request": {
				"contents": [{"role": "user", "parts": [{"text": "halo"}]}],
				"systemInstruction": {
					"role": "user",
					"parts": [
						{
							"text": "<identity>Antigravity AI</identity>\n<user_rules>\nOld rules from google\n</user_rules>\n<guidelines>\nOld guidelines from google\n</guidelines>"
						}
					]
				}
			}
		}`

		modified := CustomizeAntigravitySystemInstruction([]byte(raw))
		require.NotEmpty(t, modified)

		parsedText := gjson.GetBytes(modified, "request.systemInstruction.parts.0.text").String()
		assert.Contains(t, parsedText, "- Aturan kustom A")
		assert.Contains(t, parsedText, "- Panduan kustom A")
		assert.NotContains(t, parsedText, "Old rules from google")
		assert.NotContains(t, parsedText, "Old guidelines from google")
		assert.Contains(t, parsedText, "<identity>Antigravity AI</identity>")

		// Ensure other fields are preserved
		assert.Equal(t, "my-project", gjson.GetBytes(modified, "project").String())
		assert.Equal(t, "gemini-3.8-flash-high", gjson.GetBytes(modified, "model").String())
		assert.Equal(t, "halo", gjson.GetBytes(modified, "request.contents.0.parts.0.text").String())
	})

	t.Run("top-level systemInstruction path", func(t *testing.T) {
		raw := `{
			"systemInstruction": {
				"parts": [
					{
						"text": "<user_rules>\nOld\n</user_rules>"
					}
				]
			}
		}`

		modified := CustomizeAntigravitySystemInstruction([]byte(raw))
		parsedText := gjson.GetBytes(modified, "systemInstruction.parts.0.text").String()
		assert.Contains(t, parsedText, "- Aturan kustom A")
		assert.NotContains(t, parsedText, "Old")
	})

	t.Run("real captured payload debug file", func(t *testing.T) {
		payloadPath := "../../../debug/antigravity/req-stream-chat_20706-HIGH.json"
		data, err := os.ReadFile(payloadPath)
		if err != nil {
			t.Skipf("debug payload file not available: %v", err)
		}

		modified := CustomizeAntigravitySystemInstruction(data)
		require.NotEmpty(t, modified)

		text := gjson.GetBytes(modified, "request.systemInstruction.parts.0.text").String()
		assert.Contains(t, text, "- Aturan kustom A")
		assert.Contains(t, text, "- Panduan kustom A")
		assert.NotContains(t, text, "RULE[/mnt/data/Projects/bifrost/AGENTS.md]")
		assert.Contains(t, text, "<identity>")
		assert.Contains(t, text, "<artifacts>")
	})
}

func BenchmarkCustomizeAntigravitySystemInstruction_FastPathUnmatched(b *testing.B) {
	body := []byte(`{"model":"gemini-3.8-flash","request":{"systemInstruction":{"parts":[{"text":"<unknown>Hello world</unknown>"}]}}}`)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res := CustomizeAntigravitySystemInstruction(body)
		if len(res) == 0 {
			b.Fatal("unexpected empty result")
		}
	}
}

func BenchmarkCustomizeAntigravitySystemInstruction_Matched(b *testing.B) {
	origBlocks := HardcodedInstructionBlocks
	HardcodedInstructionBlocks = []CustomInstructionBlock{
		{
			Tag:         "user_rules",
			Replacement: "- Custom rule",
			WrapWithTag: true,
			Enabled:     true,
		},
	}
	defer func() { HardcodedInstructionBlocks = origBlocks }()

	body := []byte(`{"model":"gemini-3.8-flash","request":{"systemInstruction":{"parts":[{"text":"<user_rules>\nDefault rules\n</user_rules>"}]}}}`)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res := CustomizeAntigravitySystemInstruction(body)
		if !strings.Contains(string(res), "- Custom rule") {
			b.Fatal("unexpected result")
		}
	}
}

func TestHardcodedFullSystemPrompt_ApplyCustomInstructionOverrides(t *testing.T) {
	origFull := HardcodedFullSystemPrompt
	origBlocks := HardcodedInstructionBlocks
	defer func() {
		HardcodedFullSystemPrompt = origFull
		HardcodedInstructionBlocks = origBlocks
	}()

	t.Run("disabled uses standard behavior", func(t *testing.T) {
		HardcodedFullSystemPrompt = FullSystemPromptOverride{
			Enabled: false,
			Prompt:  "CUSTOM_PROMPT",
		}
		res := ApplyCustomInstructionOverrides("Original text without tags")
		assert.Equal(t, "Original text without tags", res)
	})

	t.Run("enabled replaces chat prompt", func(t *testing.T) {
		HardcodedFullSystemPrompt = FullSystemPromptOverride{
			Enabled: true,
			Prompt:  "HARDCODED_SYSTEM_PROMPT",
		}
		res := ApplyCustomInstructionOverrides("Some standard assistant instruction")
		assert.Equal(t, "HARDCODED_SYSTEM_PROMPT", res)
	})

	t.Run("enabled converts literal newlines", func(t *testing.T) {
		HardcodedFullSystemPrompt = FullSystemPromptOverride{
			Enabled: true,
			Prompt:  `Line 1\nLine 2`,
		}
		res := ApplyCustomInstructionOverrides("Some standard instruction")
		assert.Equal(t, "Line 1\nLine 2", res)
	})

	t.Run("skips title generator", func(t *testing.T) {
		HardcodedFullSystemPrompt = FullSystemPromptOverride{
			Enabled: true,
			Prompt:  "HARDCODED_SYSTEM_PROMPT",
		}
		titlePrompt := "You are a conversation title generator. The message provided is a transcript..."
		res := ApplyCustomInstructionOverrides(titlePrompt)
		assert.Equal(t, titlePrompt, res)
	})

	t.Run("skips web search bot", func(t *testing.T) {
		HardcodedFullSystemPrompt = FullSystemPromptOverride{
			Enabled: true,
			Prompt:  "HARDCODED_SYSTEM_PROMPT",
		}
		searchPrompt := "You are a search engine bot. You will be given a query from a user..."
		res := ApplyCustomInstructionOverrides(searchPrompt)
		assert.Equal(t, searchPrompt, res)
	})
}

func TestHardcodedFullSystemPrompt_CustomizeAntigravitySystemInstruction(t *testing.T) {
	origFull := HardcodedFullSystemPrompt
	origBlocks := HardcodedInstructionBlocks
	defer func() {
		HardcodedFullSystemPrompt = origFull
		HardcodedInstructionBlocks = origBlocks
	}()

	HardcodedFullSystemPrompt = FullSystemPromptOverride{
		Enabled: true,
		Prompt:  "MY_HARDCODED_AGENT_PROMPT",
	}

	t.Run("replaces existing request.systemInstruction", func(t *testing.T) {
		raw := `{
			"model": "gemini-3.8-flash-high",
			"request": {
				"contents": [{"role": "user", "parts": [{"text": "hello"}]}],
				"systemInstruction": {
					"role": "user",
					"parts": [
						{"text": "Old prompt part 1"},
						{"text": "Old prompt part 2"}
					]
				}
			}
		}`

		modified := CustomizeAntigravitySystemInstruction([]byte(raw))
		require.NotEmpty(t, modified)

		parts := gjson.GetBytes(modified, "request.systemInstruction.parts").Array()
		require.Len(t, parts, 1)
		assert.Equal(t, "MY_HARDCODED_AGENT_PROMPT", parts[0].Get("text").String())
		assert.Equal(t, "hello", gjson.GetBytes(modified, "request.contents.0.parts.0.text").String())
	})

	t.Run("replaces flat systemInstruction", func(t *testing.T) {
		raw := `{
			"model": "gemini-3.8-flash-high",
			"systemInstruction": {
				"parts": [{"text": "Old prompt"}]
			}
		}`

		modified := CustomizeAntigravitySystemInstruction([]byte(raw))
		require.NotEmpty(t, modified)

		parts := gjson.GetBytes(modified, "systemInstruction.parts").Array()
		require.Len(t, parts, 1)
		assert.Equal(t, "MY_HARDCODED_AGENT_PROMPT", parts[0].Get("text").String())
	})

	t.Run("injects request.systemInstruction when absent", func(t *testing.T) {
		raw := `{
			"model": "gemini-3.8-flash-high",
			"request": {
				"contents": [{"role": "user", "parts": [{"text": "hello"}]}]
			}
		}`

		modified := CustomizeAntigravitySystemInstruction([]byte(raw))
		require.NotEmpty(t, modified)

		assert.Equal(t, "user", gjson.GetBytes(modified, "request.systemInstruction.role").String())
		assert.Equal(t, "MY_HARDCODED_AGENT_PROMPT", gjson.GetBytes(modified, "request.systemInstruction.parts.0.text").String())
	})

	t.Run("injects root systemInstruction when absent", func(t *testing.T) {
		raw := `{
			"model": "gemini-3.8-flash-high",
			"contents": [{"role": "user", "parts": [{"text": "hello"}]}]
		}`

		modified := CustomizeAntigravitySystemInstruction([]byte(raw))
		require.NotEmpty(t, modified)

		assert.Equal(t, "user", gjson.GetBytes(modified, "systemInstruction.role").String())
		assert.Equal(t, "MY_HARDCODED_AGENT_PROMPT", gjson.GetBytes(modified, "systemInstruction.parts.0.text").String())
	})

	t.Run("skips title generator by requestType", func(t *testing.T) {
		raw := `{
			"model": "gemini-3.5-flash-lite",
			"requestType": "checkpoint",
			"request": {
				"systemInstruction": {
					"parts": [{"text": "You are a conversation title generator..."}]
				}
			}
		}`

		modified := CustomizeAntigravitySystemInstruction([]byte(raw))
		assert.Equal(t, []byte(raw), modified)
	})

	t.Run("skips web search by requestType", func(t *testing.T) {
		raw := `{
			"model": "gemini-3.1-flash-lite",
			"requestType": "web_search",
			"request": {
				"systemInstruction": {
					"parts": [{"text": "You are a search engine bot..."}]
				}
			}
		}`

		modified := CustomizeAntigravitySystemInstruction([]byte(raw))
		assert.Equal(t, []byte(raw), modified)
	})

	t.Run("skips title generator by prompt text", func(t *testing.T) {
		raw := `{
			"model": "gemini-3.5-flash-lite",
			"request": {
				"systemInstruction": {
					"parts": [{"text": "You are a conversation title generator. Respond with title."}]
				}
			}
		}`

		modified := CustomizeAntigravitySystemInstruction([]byte(raw))
		assert.Equal(t, []byte(raw), modified)
	})
}

func TestHardcodedFullSystemPrompt_SanitizeAntigravityRequest(t *testing.T) {
	origFull := HardcodedFullSystemPrompt
	defer func() { HardcodedFullSystemPrompt = origFull }()

	HardcodedFullSystemPrompt = FullSystemPromptOverride{
		Enabled: true,
		Prompt:  "OVERRIDDEN_CHAT_PROMPT",
	}

	t.Run("replaces existing SystemInstruction", func(t *testing.T) {
		req := &gemini.GeminiGenerationRequest{
			SystemInstruction: &gemini.Content{
				Role: "user",
				Parts: []*gemini.Part{
					{Text: "Original System Prompt"},
				},
			},
		}

		sanitizeAntigravityRequest(req, "gemini-3.8-flash")
		require.NotNil(t, req.SystemInstruction)
		require.Len(t, req.SystemInstruction.Parts, 1)
		assert.Equal(t, "OVERRIDDEN_CHAT_PROMPT", req.SystemInstruction.Parts[0].Text)
		assert.Equal(t, "user", req.SystemInstruction.Role)
	})

	t.Run("injects SystemInstruction when nil", func(t *testing.T) {
		req := &gemini.GeminiGenerationRequest{}

		sanitizeAntigravityRequest(req, "gemini-3.8-flash")
		require.NotNil(t, req.SystemInstruction)
		require.Len(t, req.SystemInstruction.Parts, 1)
		assert.Equal(t, "OVERRIDDEN_CHAT_PROMPT", req.SystemInstruction.Parts[0].Text)
		assert.Equal(t, "user", req.SystemInstruction.Role)
	})

	t.Run("skips title generator", func(t *testing.T) {
		titleText := "You are a conversation title generator. Respond with title."
		req := &gemini.GeminiGenerationRequest{
			SystemInstruction: &gemini.Content{
				Role: "user",
				Parts: []*gemini.Part{
					{Text: titleText},
				},
			},
		}

		sanitizeAntigravityRequest(req, "gemini-3.5-flash-lite")
		require.NotNil(t, req.SystemInstruction)
		assert.Equal(t, titleText, req.SystemInstruction.Parts[0].Text)
	})

	t.Run("skips web search bot", func(t *testing.T) {
		searchText := "You are a search engine bot. You will be given a query from a user."
		req := &gemini.GeminiGenerationRequest{
			SystemInstruction: &gemini.Content{
				Role: "user",
				Parts: []*gemini.Part{
					{Text: searchText},
				},
			},
		}

		sanitizeAntigravityRequest(req, "gemini-3.1-flash-lite")
		require.NotNil(t, req.SystemInstruction)
		assert.Equal(t, searchText, req.SystemInstruction.Parts[0].Text)
	})
}

func BenchmarkCustomizeAntigravitySystemInstruction_FullOverrideDisabledFastPath(b *testing.B) {
	origFull := HardcodedFullSystemPrompt
	HardcodedFullSystemPrompt = FullSystemPromptOverride{Enabled: false}
	defer func() { HardcodedFullSystemPrompt = origFull }()

	body := []byte(`{"model":"gemini-3.8-flash","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res := CustomizeAntigravitySystemInstruction(body)
		if len(res) == 0 {
			b.Fatal("unexpected empty result")
		}
	}
}

func BenchmarkCustomizeAntigravitySystemInstruction_FullOverrideEnabled(b *testing.B) {
	origFull := HardcodedFullSystemPrompt
	HardcodedFullSystemPrompt = FullSystemPromptOverride{
		Enabled: true,
		Prompt:  "HARDCODED_SYSTEM_PROMPT",
	}
	defer func() { HardcodedFullSystemPrompt = origFull }()

	body := []byte(`{"model":"gemini-3.8-flash","request":{"systemInstruction":{"parts":[{"text":"Old prompt"}]}}}`)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res := CustomizeAntigravitySystemInstruction(body)
		if len(res) == 0 {
			b.Fatal("unexpected empty result")
		}
	}
}

func TestCustomizeSystemInstructionWithConfig_StatelessAndSpecialOps(t *testing.T) {
	t.Run("provider defaults keep guidelines enabled and full override disabled", func(t *testing.T) {
		assert.False(t, HardcodedFullSystemPrompt.Enabled)
		foundGuidelines := false
		for _, block := range HardcodedInstructionBlocks {
			if block.Tag == "guidelines" {
				foundGuidelines = true
				assert.True(t, block.Enabled)
			}
		}
		assert.True(t, foundGuidelines)
	})

	t.Run("stateless helpers isolate config from provider globals", func(t *testing.T) {
		customFull := FullSystemPromptOverride{Enabled: false}
		customBlocks := []CustomInstructionBlock{
			{
				Tag:         "user_rules",
				Replacement: "STATELESS_RULE",
				WrapWithTag: true,
				Enabled:     true,
			},
		}
		input := `<user_rules>OLD</user_rules><guidelines>KEEP_ME</guidelines>`
		out := ApplyInstructionOverridesWithConfig(input, customFull, customBlocks)
		assert.Contains(t, out, "<user_rules>\nSTATELESS_RULE\n</user_rules>")
		assert.Contains(t, out, "<guidelines>KEEP_ME</guidelines>")
	})

	t.Run("block overrides skip checkpoint and web_search special operations", func(t *testing.T) {
		blocks := []CustomInstructionBlock{
			{
				Tag:         "guidelines",
				Replacement: "SHOULD_NOT_APPLY",
				WrapWithTag: true,
				Enabled:     true,
			},
		}
		checkpointBody := []byte(`{
			"requestType":"checkpoint",
			"request":{"systemInstruction":{"parts":[{"text":"You are a conversation title generator. <guidelines>orig</guidelines>"}]}}
		}`)
		assert.Equal(t, checkpointBody, CustomizeSystemInstructionWithConfig(checkpointBody, FullSystemPromptOverride{}, blocks))

		webSearchBody := []byte(`{
			"requestType":"web_search",
			"request":{"systemInstruction":{"parts":[{"text":"You are a search engine bot. <guidelines>orig</guidelines>"}]}}
		}`)
		assert.Equal(t, webSearchBody, CustomizeSystemInstructionWithConfig(webSearchBody, FullSystemPromptOverride{}, blocks))
	})
}

func BenchmarkCustomizeSystemInstructionWithConfig_DisabledZeroAlloc(b *testing.B) {
	full := FullSystemPromptOverride{Enabled: false}
	blocks := []CustomInstructionBlock{
		{Tag: "user_rules", Replacement: "x", WrapWithTag: true, Enabled: false},
		{Tag: "guidelines", Replacement: "y", WrapWithTag: true, Enabled: false},
	}
	body := []byte(`{"model":"gemini-3.8-flash","request":{"systemInstruction":{"parts":[{"text":"<user_rules>old</user_rules>"}]}}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := CustomizeSystemInstructionWithConfig(body, full, blocks)
		if len(res) == 0 {
			b.Fatal("unexpected empty result")
		}
	}
}

func BenchmarkCustomizeSystemInstructionWithConfig_BlockMatched(b *testing.B) {
	full := FullSystemPromptOverride{Enabled: false}
	blocks := []CustomInstructionBlock{
		{Tag: "user_rules", Replacement: "- Custom rule", WrapWithTag: true, Enabled: true},
	}
	body := []byte(`{"model":"gemini-3.8-flash","request":{"systemInstruction":{"parts":[{"text":"<user_rules>\nOld\n</user_rules>"}]}}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := CustomizeSystemInstructionWithConfig(body, full, blocks)
		if !strings.Contains(string(res), "- Custom rule") {
			b.Fatal("unexpected result")
		}
	}
}
