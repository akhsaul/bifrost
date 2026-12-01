package proxy

import (
	"strings"
	"testing"

	"github.com/maximhq/bifrost/core/providers/antigravity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestProxyCustomInstructions_DefaultTemplateDisabled(t *testing.T) {
	assert.False(t, HardcodedProxyFullSystemPrompt.Enabled, "proxy full system prompt must be disabled by default")

	expectedTags := []string{
		"user_rules",
		"guidelines",
		"identity",
		"communication_style",
		"user_information",
		"skills",
		"subagents",
		"messaging",
		"conversation_transcript",
		"artifacts",
		"slash_commands",
		"mcp_servers",
	}
	require.Len(t, HardcodedProxyInstructionBlocks, len(expectedTags))
	seen := make(map[string]bool, len(expectedTags))
	for _, block := range HardcodedProxyInstructionBlocks {
		if block.Tag == "guidelines" {
			assert.True(t, block.Enabled, "proxy block %q must be enabled by default", block.Tag)
		} else {
			assert.False(t, block.Enabled, "proxy block %q must be disabled by default", block.Tag)
		}
		seen[block.Tag] = true
	}
	for _, tag := range expectedTags {
		assert.True(t, seen[tag], "missing expected template tag %q", tag)
	}

	raw := []byte(`{"model":"gemini-2.5-flash","request":{"systemInstruction":{"parts":[{"text":"<user_rules>original</user_rules><guidelines>original</guidelines>"}]}}}`)
	out := CustomizeProxySystemInstruction(raw)
	got := gjson.GetBytes(out, "request.systemInstruction.parts.0.text").String()
	assert.Contains(t, got, "<user_rules>original</user_rules>")
	assert.Contains(t, got, "Always follow user request!")
	assert.NotContains(t, got, "<guidelines>original</guidelines>")
}

func TestProxyCustomInstructions_ActiveOverridesAndSpecialOpSkipping(t *testing.T) {
	origFull := HardcodedProxyFullSystemPrompt
	origBlocks := make([]antigravity.CustomInstructionBlock, len(HardcodedProxyInstructionBlocks))
	copy(origBlocks, HardcodedProxyInstructionBlocks)
	defer func() {
		HardcodedProxyFullSystemPrompt = origFull
		HardcodedProxyInstructionBlocks = origBlocks
	}()

	t.Run("active block override rewrites matching tag", func(t *testing.T) {
		HardcodedProxyFullSystemPrompt.Enabled = false
		HardcodedProxyInstructionBlocks = []antigravity.CustomInstructionBlock{
			{Tag: "user_rules", Replacement: "PROXY_RULE_BODY", WrapWithTag: true, Enabled: true},
		}

		raw := []byte(`{"model":"gemini-2.5-flash","request":{"systemInstruction":{"parts":[{"text":"<user_rules>old</user_rules><guidelines>keep</guidelines>"}]}}}`)
		out := CustomizeProxySystemInstruction(raw)
		got := gjson.GetBytes(out, "request.systemInstruction.parts.0.text").String()
		assert.Contains(t, got, "<user_rules>\nPROXY_RULE_BODY\n</user_rules>")
		assert.Contains(t, got, "<guidelines>keep</guidelines>")
	})

	t.Run("active full prompt replaces chat systemInstruction", func(t *testing.T) {
		HardcodedProxyFullSystemPrompt = antigravity.FullSystemPromptOverride{
			Enabled: true,
			Prompt:  "PROXY_FULL_PROMPT",
		}
		raw := []byte(`{"model":"gemini-2.5-flash","request":{"systemInstruction":{"parts":[{"text":"Original instruction"}]}}}`)
		out := CustomizeProxySystemInstruction(raw)
		assert.Equal(t, "PROXY_FULL_PROMPT", gjson.GetBytes(out, "request.systemInstruction.parts.0.text").String())
	})

	t.Run("skips checkpoint and web_search special operations", func(t *testing.T) {
		HardcodedProxyFullSystemPrompt = antigravity.FullSystemPromptOverride{
			Enabled: true,
			Prompt:  "PROXY_FULL_PROMPT",
		}
		HardcodedProxyInstructionBlocks = []antigravity.CustomInstructionBlock{
			{Tag: "guidelines", Replacement: "PROXY_GUIDELINES", WrapWithTag: true, Enabled: true},
		}

		checkpointBody := []byte(`{"requestType":"checkpoint","request":{"systemInstruction":{"parts":[{"text":"You are a conversation title generator. <guidelines>orig</guidelines>"}]}}}`)
		assert.Equal(t, checkpointBody, CustomizeProxySystemInstruction(checkpointBody))

		webSearchBody := []byte(`{"requestType":"web_search","request":{"systemInstruction":{"parts":[{"text":"You are a search engine bot. <guidelines>orig</guidelines>"}]}}}`)
		assert.Equal(t, webSearchBody, CustomizeProxySystemInstruction(webSearchBody))
	})
}

func BenchmarkCustomizeProxySystemInstruction_DisabledFastPath(b *testing.B) {
	body := []byte(`{"model":"gemini-2.5-flash","request":{"systemInstruction":{"parts":[{"text":"<user_rules>Default rules</user_rules><guidelines>Default guidelines</guidelines>"}]}}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := CustomizeProxySystemInstruction(body)
		if len(res) == 0 {
			b.Fatal("unexpected empty result")
		}
	}
}

func BenchmarkCustomizeProxySystemInstruction_BlockEnabled(b *testing.B) {
	origBlocks := make([]antigravity.CustomInstructionBlock, len(HardcodedProxyInstructionBlocks))
	copy(origBlocks, HardcodedProxyInstructionBlocks)
	HardcodedProxyInstructionBlocks = []antigravity.CustomInstructionBlock{
		{Tag: "user_rules", Replacement: "PROXY_RULE", WrapWithTag: true, Enabled: true},
	}
	defer func() { HardcodedProxyInstructionBlocks = origBlocks }()

	body := []byte(`{"model":"gemini-2.5-flash","request":{"systemInstruction":{"parts":[{"text":"<user_rules>Default</user_rules>"}]}}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := CustomizeProxySystemInstruction(body)
		if !strings.Contains(string(res), "PROXY_RULE") {
			b.Fatal("unexpected result")
		}
	}
}
