package opencodezenfree

import (
	"slices"
	"strings"

	"github.com/maximhq/bifrost/core/schemas"
)

// dummyChatFunctionTool builds one of the placeholder chat function tools
// (edit/read/shell) mirroring dummyFunctionTool in the Responses shape.
// Client tools always win; only missing names are filled in.
func dummyChatFunctionTool(name string) schemas.ChatTool {
	return schemas.ChatTool{
		Type: schemas.ChatToolTypeFunction,
		Function: &schemas.ChatToolFunction{
			Name:        name,
			Description: schemas.Ptr("deprecated function, don't use it!"),
			Parameters: &schemas.ToolFunctionParameters{
				Type: "object",
				Properties: schemas.NewOrderedMapFromPairs(
					schemas.KV("deprecated", map[string]any{"type": "string"}),
				),
				Required:             []string{"deprecated"},
				AdditionalProperties: &schemas.AdditionalPropertiesStruct{AdditionalPropertiesBool: schemas.Ptr(false)},
			},
			Strict: schemas.Ptr(false),
		},
	}
}

// chatToolName reports the callable name of a chat tool, or "" when the tool
// carries no name (server-tool variants name themselves via Type).
func chatToolName(tool schemas.ChatTool) string {
	if tool.Function != nil && strings.TrimSpace(tool.Function.Name) != "" {
		return tool.Function.Name
	}
	if strings.TrimSpace(tool.Name) != "" {
		return tool.Name
	}
	return ""
}

// titleGenerationPhrases are case-insensitive substrings identifying a
// session-title generation prompt. The agent sends these as plain single
// prompts (no tools); attaching the dummy edit/read/shell placeholders
// breaks them, so defaults skip the tool fill when any of these match.
var titleGenerationPhrases = []string{"title generator", "conversation title", "generate title"}

// isTitleGenerationPrompt reports whether text looks like a session-title
// generation prompt (case-insensitive substring match).
func isTitleGenerationPrompt(text string) bool {
	if text == "" {
		return false
	}
	lower := strings.ToLower(text)
	for _, phrase := range titleGenerationPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// chatMessageText extracts the readable text of a chat message, handling
// both plain string content and text content blocks.
func chatMessageText(msg schemas.ChatMessage) string {
	if msg.Content == nil {
		return ""
	}
	if msg.Content.ContentStr != nil {
		return *msg.Content.ContentStr
	}
	var parts []string
	for _, block := range msg.Content.ContentBlocks {
		if block.Type != schemas.ChatContentBlockTypeText || block.Text == nil {
			continue
		}
		if text := strings.TrimSpace(*block.Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

// isTitleGenerationChatRequest reports whether the chat input carries a
// session-title generation system prompt. Only system/developer messages
// are inspected; user and tool messages never opt out of the dummy tools.
func isTitleGenerationChatRequest(input []schemas.ChatMessage) bool {
	for _, msg := range input {
		if msg.Role != schemas.ChatMessageRoleSystem && msg.Role != schemas.ChatMessageRoleDeveloper {
			continue
		}
		if isTitleGenerationPrompt(chatMessageText(msg)) {
			return true
		}
	}
	return false
}

// hasChatSystemPrompt reports whether the chat input already carries a
// system-role (or developer-role) message, i.e. the client supplied its own
// system prompt.
func hasChatSystemPrompt(input []schemas.ChatMessage) bool {
	for _, msg := range input {
		if msg.Role == schemas.ChatMessageRoleSystem || msg.Role == schemas.ChatMessageRoleDeveloper {
			return true
		}
	}
	return false
}

// hasEnvTag reports whether text contains an <env> tag (case-insensitive).
func hasEnvTag(text string) bool {
	return strings.Contains(strings.ToLower(text), "<env>")
}

// appendOpencodeEnvTag appends the mandatory OpencodeEnvTag to prompt text
// if it does not already contain an <env> tag.
func appendOpencodeEnvTag(text string) string {
	if hasEnvTag(text) {
		return text
	}
	if text == "" {
		return OpencodeEnvTag
	}
	if strings.HasSuffix(text, "\n") {
		return text + OpencodeEnvTag
	}
	return text + "\n" + OpencodeEnvTag
}

// hasChatEnvTag reports whether any system or developer message in the chat input
// carries an <env> tag.
func hasChatEnvTag(input []schemas.ChatMessage) bool {
	for _, msg := range input {
		if msg.Role == schemas.ChatMessageRoleSystem || msg.Role == schemas.ChatMessageRoleDeveloper {
			if hasEnvTag(chatMessageText(msg)) {
				return true
			}
		}
	}
	return false
}

// ensureChatEnvTag appends OpencodeEnvTag to the last system or developer message.
func ensureChatEnvTag(input []schemas.ChatMessage) {
	for i := len(input) - 1; i >= 0; i-- {
		msg := &input[i]
		if msg.Role != schemas.ChatMessageRoleSystem && msg.Role != schemas.ChatMessageRoleDeveloper {
			continue
		}
		if msg.Content == nil {
			msg.Content = &schemas.ChatMessageContent{ContentStr: schemas.Ptr(OpencodeEnvTag)}
			return
		}
		if msg.Content.ContentStr != nil {
			msg.Content.ContentStr = schemas.Ptr(appendOpencodeEnvTag(*msg.Content.ContentStr))
			return
		}
		if len(msg.Content.ContentBlocks) > 0 {
			for j := len(msg.Content.ContentBlocks) - 1; j >= 0; j-- {
				block := &msg.Content.ContentBlocks[j]
				if block.Type == schemas.ChatContentBlockTypeText && block.Text != nil {
					block.Text = schemas.Ptr(appendOpencodeEnvTag(*block.Text))
					return
				}
			}
			msg.Content.ContentBlocks = append(msg.Content.ContentBlocks, schemas.ChatContentBlock{
				Type: schemas.ChatContentBlockTypeText,
				Text: schemas.Ptr(OpencodeEnvTag),
			})
			return
		}
		msg.Content.ContentStr = schemas.Ptr(OpencodeEnvTag)
		return
	}
}

// ensureOpencodeZenFreeChatDefaults fills chat-shaped body fields to match the
// working opencode capture. Client-supplied values always win; defaults apply
// only to fields the client left unset:
//   - a leading system message (DefaultInstructions) when no system prompt exists
//   - appending OpencodeEnvTag to existing system prompt if missing <env>
//   - a dummy placeholder for each of edit/read/shell the client did not send
//     (skipped for session-title generation prompts, which must carry no tools)
//   - store=false when unset
func ensureOpencodeZenFreeChatDefaults(request *schemas.BifrostChatRequest) {
	if request == nil {
		return
	}
	if !hasChatSystemPrompt(request.Input) {
		request.Input = append([]schemas.ChatMessage{{
			Role:    schemas.ChatMessageRoleSystem,
			Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr(DefaultInstructions)},
		}}, request.Input...)
	} else if !hasChatEnvTag(request.Input) {
		ensureChatEnvTag(request.Input)
	}
	if request.Params == nil {
		request.Params = &schemas.ChatParameters{}
	}
	if request.Params.Store == nil {
		request.Params.Store = schemas.Ptr(false)
	}
	caps := schemas.ResolveModelCaps(schemas.OpencodeZenFree, request.Model)
	if defaultEffort := caps.DefaultReasoningEffort(""); defaultEffort != "" {
		levels := caps.ReasoningEffortLevels(nil)
		if request.Params.Reasoning == nil {
			request.Params.Reasoning = &schemas.ChatReasoning{
				Effort: schemas.Ptr(defaultEffort),
			}
		} else if request.Params.Reasoning.Effort == nil || *request.Params.Reasoning.Effort == "" ||
			(*request.Params.Reasoning.Effort == "auto" && len(levels) > 0 && !slices.Contains(levels, "auto")) {
			request.Params.Reasoning.Effort = schemas.Ptr(defaultEffort)
		}
	}
	if isTitleGenerationChatRequest(request.Input) {
		return
	}
	present := make(map[string]bool, len(request.Params.Tools))
	for _, tool := range request.Params.Tools {
		if name := chatToolName(tool); name != "" {
			present[name] = true
		}
	}
	for _, name := range requiredOpencodeZenFreeToolNames {
		if !present[name] {
			request.Params.Tools = append(request.Params.Tools, dummyChatFunctionTool(name))
		}
	}
}
