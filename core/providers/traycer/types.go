package traycer

// Device flow poll status constants.
const (
	DevicePollPending  = "pending"
	DevicePollSuccess  = "success"
	DevicePollSlowDown = "slow_down"
	DevicePollExpired  = "expired"
	DevicePollDenied   = "denied"
	DevicePollError    = "error"
)

// TraycerDeviceChallenge represents the initial response from the device authorization endpoint.
type TraycerDeviceChallenge struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// TraycerDevicePollResult is the outcome of a device flow token poll attempt.
type TraycerDevicePollResult struct {
	Status       string               `json:"status"` // pending | success | slow_down | expired | denied | error
	Token        string               `json:"token,omitempty"`
	AccessToken  string               `json:"access_token,omitempty"`
	RefreshToken string               `json:"refresh_token,omitempty"`
	Email        string               `json:"email,omitempty"`
	UserID       string               `json:"user_id,omitempty"`
	User         *TraycerUserIdentity `json:"user,omitempty"`
	Message      string               `json:"message,omitempty"`
	RetryAfter   int                  `json:"retry_after,omitempty"`
}

// TraycerUserIdentity represents user identity fields.
type TraycerUserIdentity struct {
	ID    string `json:"id"`
	Email string `json:"email,omitempty"`
	Name  string `json:"name,omitempty"`
}

// TraycerUserResponse represents the response from GET /api/v3/user.
type TraycerUserResponse struct {
	User TraycerUserIdentity `json:"user"`
}

// TraycerRefreshResponse represents the response from POST /api/v3/auth/refresh.
type TraycerRefreshResponse struct {
	Token        string `json:"token"`
	RefreshToken string `json:"refreshToken"`
}

// TraycerCredentials represents saved on-disk credentials (e.g. ~/.traycer/cli/credentials).
type TraycerCredentials struct {
	Token        string               `json:"token"`
	RefreshToken string               `json:"refreshToken"`
	SavedAt      string               `json:"savedAt,omitempty"`
	User         *TraycerUserIdentity `json:"user,omitempty"`
}

// TraycerModelInfo represents a model entry from GET /api/traycer/models.
type TraycerModelInfo struct {
	ID                     string `json:"id"`
	Name                   string `json:"name"`
	Description            string `json:"description,omitempty"`
	Provider               string `json:"provider"`
	UpstreamModelID        string `json:"upstreamModelId,omitempty"`
	ContextWindow          int    `json:"contextWindow,omitempty"`
	MaxOutputTokens        int    `json:"maxOutputTokens,omitempty"`
	SupportsImages         bool   `json:"supportsImages,omitempty"`
	DefaultReasoningEffort string `json:"defaultReasoningEffort,omitempty"`
}

// Gemini inference payload types for /inference/gemini/models/{model}:generateContent

// TraycerGeminiPart represents a content part in Gemini payload.
type TraycerGeminiPart struct {
	Text       string             `json:"text,omitempty"`
	InlineData *TraycerGeminiBlob `json:"inlineData,omitempty"`
}

// TraycerGeminiBlob represents inline base64 data.
type TraycerGeminiBlob struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

// TraycerGeminiContent represents one turn in Gemini chat contents.
type TraycerGeminiContent struct {
	Role  string              `json:"role,omitempty"`
	Parts []TraycerGeminiPart `json:"parts"`
}

// TraycerGeminiGenerationConfig represents generation options for Gemini.
type TraycerGeminiGenerationConfig struct {
	Temperature     *float64 `json:"temperature,omitempty"`
	TopP            *float64 `json:"topP,omitempty"`
	TopK            *int     `json:"topK,omitempty"`
	MaxOutputTokens *int     `json:"maxOutputTokens,omitempty"`
	StopSequences   []string `json:"stopSequences,omitempty"`
}

// TraycerGeminiRequest represents the full Gemini generateContent request body.
type TraycerGeminiRequest struct {
	Contents          []TraycerGeminiContent         `json:"contents"`
	SystemInstruction *TraycerGeminiContent          `json:"systemInstruction,omitempty"`
	GenerationConfig  *TraycerGeminiGenerationConfig `json:"generationConfig,omitempty"`
}

// TraycerGeminiCandidate represents a generated candidate from Gemini.
type TraycerGeminiCandidate struct {
	Content      TraycerGeminiContent `json:"content"`
	FinishReason string               `json:"finishReason,omitempty"`
	Index        int                  `json:"index,omitempty"`
}

// TraycerGeminiUsageMetadata represents token counts in Gemini response.
type TraycerGeminiUsageMetadata struct {
	PromptTokenCount     int `json:"promptTokenCount,omitempty"`
	CandidatesTokenCount int `json:"candidatesTokenCount,omitempty"`
	TotalTokenCount      int `json:"totalTokenCount,omitempty"`
}

// TraycerGeminiResponse represents the response from Gemini generateContent (unary and SSE chunk).
type TraycerGeminiResponse struct {
	Candidates    []TraycerGeminiCandidate    `json:"candidates,omitempty"`
	UsageMetadata *TraycerGeminiUsageMetadata `json:"usageMetadata,omitempty"`
	ModelVersion  string                      `json:"modelVersion,omitempty"`
	ResponseID    string                      `json:"responseId,omitempty"`
}
