package antigravity

import (
	"os"
	"strings"
	"testing"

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
	body := []byte(`{"model":"gemini-3.8-flash","request":{"systemInstruction":{"parts":[{"text":"<user_rules>\nDefault rules\n</user_rules>"}]}}}`)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res := CustomizeAntigravitySystemInstruction(body)
		if !strings.Contains(string(res), "- Selalu berikan") {
			b.Fatal("unexpected result")
		}
	}
}
