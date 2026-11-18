package codebuddy

// Default configuration constants for the CodeBuddy provider.
const (
	DefaultBaseURL      = "https://www.codebuddy.ai"
	DefaultModel        = "deepseek-v4.1-flash"
	DefaultUserAgent    = "CLI/2.181.0 CodeBuddy/2.181.0"
	DefaultDomain       = "www.codebuddy.ai"
	DefaultProduct      = "SaaS"
	DefaultSystemPrompt = "you are helpfull assistant!"

	// Paths
	ChatPath        = "/v2/chat/completions"
	AuthStatePath   = "/v2/plugin/auth/state"
	AuthTokenPath   = "/v2/plugin/auth/token"
	AuthRefreshPath = "/v2/plugin/auth/token/refresh"
	AccountPath     = "/v2/plugin/login/account"
	ConfigPath      = "/v3/config"

	// OAuth polling statuses
	PollStatusPending = "pending"
	PollStatusSuccess = "success"
	PollStatusExpired = "expired"
	PollStatusDenied  = "denied"
	PollStatusError   = "error"

	// CodeBuddy specific API response codes
	CodeBuddyCodeSuccess      = 0
	CodeBuddyCodeLoginPending = 11217
)

// CodeBuddyOAuthStateResponse is the upstream response from POST /v2/plugin/auth/state?platform=CLI.
type CodeBuddyOAuthStateResponse struct {
	Code      int    `json:"code"`
	Msg       string `json:"msg"`
	RequestID string `json:"requestId,omitempty"`
	Data      struct {
		State   string `json:"state"`
		AuthURL string `json:"authUrl"`
	} `json:"data"`
}

// CodeBuddyOAuthTokenResponse is the upstream response from GET /v2/plugin/auth/token?state=<state>.
type CodeBuddyOAuthTokenResponse struct {
	Code      int                 `json:"code"`
	Msg       string              `json:"msg"`
	RequestID string              `json:"requestId,omitempty"`
	Data      *CodeBuddyTokenData `json:"data,omitempty"`
}

// CodeBuddyTokenData holds token material returned by CodeBuddy auth endpoints.
type CodeBuddyTokenData struct {
	AccessToken      string `json:"accessToken"`
	RefreshToken     string `json:"refreshToken"`
	ExpiresIn        int    `json:"expiresIn"`
	RefreshExpiresIn int    `json:"refreshExpiresIn"`
	TokenType        string `json:"tokenType"`
	SessionState     string `json:"sessionState"`
	Scope            string `json:"scope"`
	Domain           string `json:"domain"`
}

// CodeBuddyAccountResponse is the upstream response from GET /v2/plugin/login/account?state=<state>.
type CodeBuddyAccountResponse struct {
	Code      int    `json:"code"`
	Msg       string `json:"msg"`
	RequestID string `json:"requestId,omitempty"`
	Data      struct {
		UID      string `json:"uid"`
		Nickname string `json:"nickname"`
		UIN      string `json:"uin"`
		Type     string `json:"type"`
	} `json:"data"`
}

// CodeBuddyErrorResponse is an upstream error payload.
type CodeBuddyErrorResponse struct {
	Code      int    `json:"code"`
	Msg       string `json:"msg"`
	RequestID string `json:"requestId,omitempty"`
	Error     *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    string `json:"code"`
	} `json:"error,omitempty"`
}

// CodeBuddyOAuthChallenge is returned to the UI when starting an OAuth flow.
type CodeBuddyOAuthChallenge struct {
	State   string `json:"state"`
	AuthURL string `json:"auth_url"`
}

// CodeBuddyOAuthPollResult is the result returned by a poll operation.
type CodeBuddyOAuthPollResult struct {
	Status       string `json:"status"` // pending | success | expired | denied | error
	AccessToken  string `json:"access_token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
	UserID       string `json:"user_id,omitempty"`
	Email        string `json:"email,omitempty"`
	Message      string `json:"message,omitempty"`
}

// CodeBuddyConfigResponse is the upstream response from GET /v3/config.
type CodeBuddyConfigResponse struct {
	Code      int                 `json:"code"`
	Msg       string              `json:"msg"`
	RequestID string              `json:"requestId,omitempty"`
	Data      CodeBuddyConfigData `json:"data"`
}

// CodeBuddyConfigData holds the data field from GET /v3/config.
type CodeBuddyConfigData struct {
	Models []CodeBuddyModel `json:"models"`
}

// CodeBuddyModel represents one model definition in the CodeBuddy catalog.
type CodeBuddyModel struct {
	ID                string                       `json:"id"`
	Name              string                       `json:"name,omitempty"`
	DescriptionEn     string                       `json:"descriptionEn,omitempty"`
	DescriptionZh     string                       `json:"descriptionZh,omitempty"`
	Credits           string                       `json:"credits,omitempty"`
	IsDefault         bool                         `json:"isDefault,omitempty"`
	MaxAllowedSize    int                          `json:"maxAllowedSize,omitempty"`
	MaxInputTokens    int                          `json:"maxInputTokens,omitempty"`
	MaxOutputTokens   int                          `json:"maxOutputTokens,omitempty"`
	SupportsImages    bool                         `json:"supportsImages,omitempty"`
	SupportsReasoning bool                         `json:"supportsReasoning,omitempty"`
	SupportsToolCall  bool                         `json:"supportsToolCall,omitempty"`
	OnlyReasoning     bool                         `json:"onlyReasoning,omitempty"`
	Temperature       *float64                     `json:"temperature,omitempty"`
	Vendor            string                       `json:"vendor,omitempty"`
	Tags              []string                     `json:"tags,omitempty"`
	ContextWindow     *CodeBuddyModelContextWindow `json:"contextWindow,omitempty"`
	Reasoning         *CodeBuddyReasoningConfig    `json:"reasoning,omitempty"`
}

// CodeBuddyModelContextWindow holds context window details.
type CodeBuddyModelContextWindow struct {
	DefaultLength    int   `json:"defaultLength,omitempty"`
	SupportedLengths []int `json:"supportedLengths,omitempty"`
}

// CodeBuddyReasoningConfig holds reasoning parameters for thinking models.
type CodeBuddyReasoningConfig struct {
	Effort             string   `json:"effort,omitempty"`
	DefaultEffort      string   `json:"defaultEffort,omitempty"`
	SupportedEfforts   []string `json:"supportedEfforts,omitempty"`
	Summary            string   `json:"summary,omitempty"`
	CanDisableThinking *bool    `json:"canDisableThinking,omitempty"`
}
