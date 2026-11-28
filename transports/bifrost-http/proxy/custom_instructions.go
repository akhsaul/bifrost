package proxy

import (
	"github.com/maximhq/bifrost/core/providers/antigravity"
)

// HardcodedProxyFullSystemPrompt is the code-defined full system prompt override template
// applied at the /antigravity proxy ingress before unified conversion, input logging, and plugins.
// Shipped disabled by default; set Enabled to true in source code to activate across all target providers.
var HardcodedProxyFullSystemPrompt = antigravity.FullSystemPromptOverride{
	Enabled: false,
	Prompt:  `You are an expert AI software engineer. Follow all instructions precisely.`,
}

// HardcodedProxyInstructionBlocks is the code-defined list of XML tag block overrides applied
// at the /antigravity proxy ingress (Stage 1) before unified conversion, input logging, and plugins.
// All template blocks ship with Enabled: false; when routed to the Antigravity provider,
// provider-level overrides (Stage 2) run last and supersede any overlapping tags.
var HardcodedProxyInstructionBlocks = []antigravity.CustomInstructionBlock{
	{
		Tag:         "user_rules",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
	{
		Tag:         "guidelines",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
	{
		Tag:         "identity",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
	{
		Tag:         "communication_style",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
	{
		Tag:         "user_information",
		Replacement: ``,
		WrapWithTag: false,
		Enabled:     false,
	},
	{
		Tag:         "skills",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
	{
		Tag:         "subagents",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
	{
		Tag:         "messaging",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
	{
		Tag:         "conversation_transcript",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
	{
		Tag:         "artifacts",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
	{
		Tag:         "slash_commands",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
	{
		Tag:         "mcp_servers",
		Replacement: ``,
		WrapWithTag: true,
		Enabled:     false,
	},
}

// CustomizeProxySystemInstruction applies Stage 1 proxy-level custom system instruction
// overrides to incoming /antigravity inference payloads before unified conversion and logging.
// Special non-chat operations (checkpoint, web_search) are preserved unaltered, and disabled
// templates exit immediately with zero heap allocations.
func CustomizeProxySystemInstruction(body []byte) []byte {
	return antigravity.CustomizeSystemInstructionWithConfig(
		body,
		HardcodedProxyFullSystemPrompt,
		HardcodedProxyInstructionBlocks,
	)
}
