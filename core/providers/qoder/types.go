package qoder

// QoderChatRequest represents the request payload structure for Qoder's agent chat generation endpoint.
type QoderChatRequest struct {
	RequestID      string            `json:"request_id"`
	ChatRecordID   string            `json:"chat_record_id"`
	RequestSetID   string            `json:"request_set_id"`
	SessionID      string            `json:"session_id"`
	Stream         bool              `json:"stream"`
	ChatTask       string            `json:"chat_task"`
	IsReply        bool              `json:"is_reply"`
	IsRetry        bool              `json:"is_retry"`
	Source         int               `json:"source"`
	Version        string            `json:"version"`
	AgentID        string            `json:"agent_id"`
	AliyunUserType string            `json:"aliyun_user_type"`
	SessionType    string            `json:"session_type"`
	TaskID         string            `json:"task_id"`
	System         string            `json:"system,omitempty"`
	Messages       []QoderMessage    `json:"messages"`
	Tools          []QoderTool       `json:"tools,omitempty"`
	Parameters     QoderParameters   `json:"parameters"`
	ModelConfig    QoderModelConfig  `json:"model_config"`
	ChatContext    *QoderChatContext `json:"chat_context,omitempty"`
}

// QoderMessage represents a single chat message in Qoder format.
type QoderMessage struct {
	Role             string          `json:"role"`
	Content          any             `json:"content"`
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
	IsError          bool            `json:"is_error,omitempty"`
	ToolCalls        []QoderToolCall `json:"tool_calls,omitempty"`
}

// QoderToolCall represents a tool invocation request made by the assistant.
type QoderToolCall struct {
	ID       string            `json:"id"`
	Type     string            `json:"type"`
	Function QoderFunctionCall `json:"function"`
}

// QoderFunctionCall contains the function name and arguments string.
type QoderFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// QoderTool represents an available tool in OpenAI-compatible format.
type QoderTool struct {
	Type     string        `json:"type"`
	Function QoderFunction `json:"function"`
}

// QoderFunction contains details about the callable function.
type QoderFunction struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters,omitempty"`
}

// QoderParameters defines model inference parameters.
type QoderParameters struct {
	Temperature     *float64 `json:"temperature,omitempty"`
	MaxTokens       *int     `json:"max_tokens,omitempty"`
	Stop            any      `json:"stop,omitempty"`
	TopP            *float64 `json:"top_p,omitempty"`
	TopK            *int     `json:"top_k,omitempty"`
	ReasoningEffort string   `json:"reasoning_effort,omitempty"`
}

// QoderModelConfig defines the model parameters sent to Qoder backend.
type QoderModelConfig struct {
	Key            string `json:"key"`
	DisplayName    string `json:"display_name,omitempty"`
	Model          string `json:"model,omitempty"`
	Source         string `json:"source"`
	Format         string `json:"format"`
	IsVL           bool   `json:"is_vl"`
	IsReasoning    bool   `json:"is_reasoning"`
	MaxInputTokens int    `json:"max_input_tokens,omitempty"`
	APIKey         string `json:"api_key,omitempty"`
	URL            string `json:"url,omitempty"`
}

// QoderChatContext contains contextual prompt metadata.
type QoderChatContext struct {
	Text       string                `json:"text"`
	Features   []string              `json:"features"`
	Extra      QoderChatContextExtra `json:"extra"`
	ChatPrompt string                `json:"chat_prompt,omitempty"`
	ImageURLs  any                   `json:"image_urls,omitempty"`
}

// QoderChatContextExtra holds nested extra context information.
type QoderChatContextExtra struct {
	Context         []any                 `json:"context"`
	ModelConfig     QoderContextModelMeta `json:"modelConfig"`
	OriginalContent string                `json:"originalContent,omitempty"`
}

// QoderContextModelMeta contains basic model flags for chat context.
type QoderContextModelMeta struct {
	Key         string `json:"key"`
	IsReasoning bool   `json:"is_reasoning"`
}

// QoderStreamEnvelope represents the SSE data payload envelope returned by Qoder SSE stream.
type QoderStreamEnvelope struct {
	Headers         map[string][]string `json:"headers,omitempty"`
	Body            string              `json:"body"`
	StatusCodeValue int                 `json:"statusCodeValue"`
	StatusCode      string              `json:"statusCode"`
}

// QoderErrorResponse represents an error body returned by Qoder.
type QoderErrorResponse struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	MsgCode int    `json:"msgCode,omitempty"`
	MsgInfo string `json:"msgInfo,omitempty"`
	Success bool   `json:"success,omitempty"`
	TraceID string `json:"traceId,omitempty"`
}

// QoderModelListResponse represents the response structure of /algo/api/v2/model/list.
type QoderModelListResponse struct {
	Chat []QoderModelItem `json:"chat"`
}

// QoderModelItem represents a model entry in Qoder's catalog.
type QoderModelItem struct {
	Key            string `json:"key"`
	DisplayName    string `json:"display_name"`
	Format         string `json:"format"`
	Source         string `json:"source"`
	Enable         bool   `json:"enable"`
	IsVL           bool   `json:"is_vl"`
	IsReasoning    bool   `json:"is_reasoning"`
	MaxInputTokens int    `json:"max_input_tokens"`
}
