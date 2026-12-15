package kiro

import "encoding/json"

// OAuth & Account Discovery types

type KiroOAuthTokenRequest struct {
	Code         string `json:"code"`
	CodeVerifier string `json:"code_verifier"`
	RedirectURI  string `json:"redirect_uri"`
}

type KiroOAuthTokenResponse struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresIn    int    `json:"expiresIn"`
	ProfileARN   string `json:"profileArn"`
}

type KiroRefreshTokenRequest struct {
	RefreshToken string `json:"refreshToken"`
}

type KiroOAuthChallenge struct {
	State        string `json:"state"`
	AuthURL      string `json:"auth_url"`
	CodeVerifier string `json:"code_verifier"`
	RedirectURI  string `json:"redirect_uri"`
	ExpiresIn    int    `json:"expires_in"`
}

type KiroOAuthPollResult struct {
	Status       string `json:"status"` // pending | success | expired | error
	RefreshToken string `json:"refresh_token,omitempty"`
	AccessToken  string `json:"access_token,omitempty"`
	ProfileARN   string `json:"profile_arn,omitempty"`
	UserID       string `json:"user_id,omitempty"`
	Email        string `json:"email,omitempty"`
	ExpiresIn    int    `json:"expires_in,omitempty"`
	Message      string `json:"message,omitempty"`
}

type KiroGetUsageLimitsRequest struct {
	ProfileARN      string `json:"profileArn"`
	Origin          string `json:"origin"`
	IsEmailRequired bool   `json:"isEmailRequired"`
}

type KiroUsageBonus struct {
	BonusCode    string  `json:"bonusCode,omitempty"`
	CurrentUsage float64 `json:"currentUsage,omitempty"`
	Description  string  `json:"description,omitempty"`
	DisplayName  string  `json:"displayName,omitempty"`
	ExpiresAt    float64 `json:"expiresAt,omitempty"`
	RedeemedAt   float64 `json:"redeemedAt,omitempty"`
	Status       string  `json:"status,omitempty"`
	UsageLimit   float64 `json:"usageLimit,omitempty"`
}

type KiroFreeTrialInfo struct {
	CurrentUsage              float64 `json:"currentUsage,omitempty"`
	CurrentUsageWithPrecision float64 `json:"currentUsageWithPrecision,omitempty"`
	FreeTrialExpiry           float64 `json:"freeTrialExpiry,omitempty"`
	FreeTrialStatus           string  `json:"freeTrialStatus,omitempty"`
	UsageLimit                float64 `json:"usageLimit,omitempty"`
	UsageLimitWithPrecision   float64 `json:"usageLimitWithPrecision,omitempty"`
}

type KiroUsageBreakdown struct {
	Bonuses                      []KiroUsageBonus   `json:"bonuses,omitempty"`
	Currency                     string             `json:"currency,omitempty"`
	CurrentOverages              float64            `json:"currentOverages,omitempty"`
	CurrentOveragesWithPrecision float64            `json:"currentOveragesWithPrecision,omitempty"`
	CurrentUsage                 float64            `json:"currentUsage,omitempty"`
	CurrentUsageWithPrecision    float64            `json:"currentUsageWithPrecision,omitempty"`
	DisplayName                  string             `json:"displayName,omitempty"`
	DisplayNamePlural            string             `json:"displayNamePlural,omitempty"`
	FreeTrialInfo                *KiroFreeTrialInfo `json:"freeTrialInfo,omitempty"`
	NextDateReset                float64            `json:"nextDateReset,omitempty"`
	OverageCap                   float64            `json:"overageCap,omitempty"`
	OverageCapWithPrecision      float64            `json:"overageCapWithPrecision,omitempty"`
	OverageCharges               float64            `json:"overageCharges,omitempty"`
	OverageRate                  float64            `json:"overageRate,omitempty"`
	ResourceType                 string             `json:"resourceType,omitempty"`
	Unit                         string             `json:"unit,omitempty"`
	UsageLimit                   float64            `json:"usageLimit,omitempty"`
	UsageLimitWithPrecision      float64            `json:"usageLimitWithPrecision,omitempty"`
}

type KiroGetUsageLimitsResponse struct {
	NextDateReset        float64 `json:"nextDateReset,omitempty"`
	OverageConfiguration *struct {
		OverageStatus string `json:"overageStatus,omitempty"`
	} `json:"overageConfiguration,omitempty"`
	SubscriptionInfo *struct {
		OverageCapability string `json:"overageCapability,omitempty"`
		SubscriptionTitle string `json:"subscriptionTitle"`
		Type              string `json:"type"`
		UpgradeCapability string `json:"upgradeCapability,omitempty"`
	} `json:"subscriptionInfo,omitempty"`
	UsageBreakdownList []KiroUsageBreakdown `json:"usageBreakdownList,omitempty"`
	UserInfo           *struct {
		UserID string `json:"userId"`
		Email  string `json:"email,omitempty"`
	} `json:"userInfo,omitempty"`
}

// Model Discovery types

type KiroListModelsRequest struct {
	Origin     string `json:"origin"`
	ProfileARN string `json:"profileArn"`
}

type KiroTokenLimits struct {
	MaxInputTokens  int `json:"maxInputTokens,omitempty"`
	MaxOutputTokens int `json:"maxOutputTokens,omitempty"`
}

type KiroModelInfo struct {
	ModelID             string           `json:"modelId"`
	ModelName           string           `json:"modelName"`
	Description         string           `json:"description,omitempty"`
	SupportedInputTypes []string         `json:"supportedInputTypes,omitempty"`
	TokenLimits         *KiroTokenLimits `json:"tokenLimits,omitempty"`
	RateMultiplier      float64          `json:"rateMultiplier,omitempty"`
	RateUnit            string           `json:"rateUnit,omitempty"`
}

type KiroListModelsResponse struct {
	DefaultModel *struct {
		ModelID string `json:"modelId"`
	} `json:"defaultModel,omitempty"`
	Models []KiroModelInfo `json:"models"`
}

// Runtime Inference Request types

type KiroGenerateAssistantResponseRequest struct {
	ConversationState             KiroConversationState  `json:"conversationState"`
	ProfileARN                    string                 `json:"profileArn,omitempty"`
	AdditionalModelRequestFields  map[string]interface{} `json:"additionalModelRequestFields,omitempty"`
}

type KiroConversationState struct {
	ConversationID  string               `json:"conversationId"`
	History         []KiroHistoryMessage `json:"history,omitempty"`
	CurrentMessage  KiroCurrentMessage   `json:"currentMessage"`
	ChatTriggerType string               `json:"chatTriggerType"`
	AgentTaskType   string               `json:"agentTaskType,omitempty"`
}

type KiroHistoryMessage struct {
	UserInputMessage         *KiroUserInputMessage         `json:"userInputMessage,omitempty"`
	AssistantResponseMessage *KiroAssistantResponseMessage `json:"assistantResponseMessage,omitempty"`
}

type KiroCurrentMessage struct {
	UserInputMessage KiroUserInputMessage `json:"userInputMessage"`
}

type KiroUserInputMessage struct {
	Content                 string                       `json:"content"`
	UserInputMessageContext *KiroUserInputMessageContext `json:"userInputMessageContext,omitempty"`
	Images                  []KiroImageBlock             `json:"images,omitempty"`
	Origin                  string                       `json:"origin,omitempty"`
	ModelID                 string                       `json:"modelId,omitempty"`
}

type KiroUserInputMessageContext struct {
	EnvState    *KiroEnvState    `json:"envState,omitempty"`
	Tools       []KiroTool       `json:"tools,omitempty"`
	ToolResults []KiroToolResult `json:"toolResults,omitempty"`
}

type KiroEnvState struct {
	OperatingSystem         string `json:"operatingSystem,omitempty"`
	CurrentWorkingDirectory string `json:"currentWorkingDirectory,omitempty"`
}

type KiroTool struct {
	ToolSpecification KiroToolSpecification `json:"toolSpecification"`
}

type KiroToolSpecification struct {
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	InputSchema KiroToolInputSchema `json:"inputSchema"`
}

type KiroToolInputSchema struct {
	JSON interface{} `json:"json"`
}

type KiroToolResult struct {
	ToolUseID string                       `json:"toolUseId"`
	Content   []KiroToolResultContentBlock `json:"content"`
	Status    string                       `json:"status,omitempty"`
}

type KiroToolResultContentBlock struct {
	Text string      `json:"text,omitempty"`
	JSON interface{} `json:"json,omitempty"`
}

type KiroAssistantResponseMessage struct {
	Content          string                `json:"content"`
	ToolUses         []KiroToolUse         `json:"toolUses,omitempty"`
	ReasoningContent *KiroReasoningContent `json:"reasoningContent,omitempty"`
}

type KiroToolUse struct {
	ToolUseID string      `json:"toolUseId"`
	Name      string      `json:"name"`
	Input     interface{} `json:"input"`
}

type KiroImageBlock struct {
	Format string          `json:"format"`
	Source KiroImageSource `json:"source"`
}

type KiroImageSource struct {
	Bytes []byte `json:"bytes"`
}

type KiroReasoningContent struct {
	ReasoningText   *KiroReasoningText `json:"reasoningText,omitempty"`
	RedactedContent []byte             `json:"redactedContent,omitempty"`
}

type KiroReasoningText struct {
	Text      string `json:"text"`
	Signature string `json:"signature,omitempty"`
}

// EventStream Response Event types

type KiroInitialResponseEvent struct {
	ConversationID string `json:"conversationId"`
}

type KiroAssistantResponseEvent struct {
	Content string `json:"content"`
}

type KiroReasoningContentEvent struct {
	Text            string `json:"text,omitempty"`
	Signature       string `json:"signature,omitempty"`
	RedactedContent []byte `json:"redactedContent,omitempty"`
}

type KiroToolUseEvent struct {
	ToolUseID string          `json:"toolUseId"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	Stop      bool            `json:"stop,omitempty"`
}

type KiroTokenUsage struct {
	UncachedInputTokens   int `json:"uncachedInputTokens,omitempty"`
	OutputTokens          int `json:"outputTokens,omitempty"`
	TotalTokens           int `json:"totalTokens,omitempty"`
	CacheReadInputTokens  int `json:"cacheReadInputTokens,omitempty"`
	CacheWriteInputTokens int `json:"cacheWriteInputTokens,omitempty"`
}

type KiroMetadataEvent struct {
	StopReason string          `json:"stopReason,omitempty"`
	TokenUsage *KiroTokenUsage `json:"tokenUsage,omitempty"`
}

type KiroInvalidStateEvent struct {
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type KiroContextUsageEvent struct {
	ContextUsagePercentage float64 `json:"contextUsagePercentage"`
}

type KiroMeteringEvent struct {
	Unit       string  `json:"unit"`
	UnitPlural string  `json:"unitPlural"`
	Usage      float64 `json:"usage"`
}
