// Package antigravity implements the Antigravity (Google Cloud Code / Gemini Code Assist) provider for Bifrost.
package antigravity

import (
	"github.com/maximhq/bifrost/core/providers/gemini"
)

// AntigravityCredentials represents the credentials extracted from an Antigravity key.
type AntigravityCredentials struct {
	ProjectID     string `json:"project_id,omitempty"`
	RefreshToken  string `json:"refresh_token,omitempty"`
	AccessToken   string `json:"access_token,omitempty"`
	ClientID      string `json:"client_id,omitempty"`
	ClientSecret  string `json:"client_secret,omitempty"`
	ClientProfile string `json:"client_profile,omitempty"`
	Email         string `json:"email,omitempty"`
	Name          string `json:"name,omitempty"`
}

// GoogleUserInfo represents the response from Google OAuth2 userinfo endpoint (https://www.googleapis.com/oauth2/v2/userinfo).
type GoogleUserInfo struct {
	ID            string `json:"id"`
	Email         string `json:"email"`
	VerifiedEmail bool   `json:"verified_email"`
	Name          string `json:"name"`
	GivenName     string `json:"given_name"`
	FamilyName    string `json:"family_name"`
	Picture       string `json:"picture"`
}

// AntigravityModelQuotaInfo represents model-level quota info in fetchAvailableModels response.
type AntigravityModelQuotaInfo struct {
	RemainingFraction float64 `json:"remainingFraction"`
	ResetTime         string  `json:"resetTime"`
}

// AntigravityModelDetails represents individual model metadata in fetchAvailableModels.
type AntigravityModelDetails struct {
	DisplayName                                 string                     `json:"displayName"`
	MaxTokens                                   int                        `json:"maxTokens"`
	MaxOutputTokens                             int                        `json:"maxOutputTokens"`
	SupportsImages                              bool                       `json:"supportsImages"`
	SupportsThinking                            bool                       `json:"supportsThinking"`
	SupportsVideo                               bool                       `json:"supportsVideo"`
	IsInternal                                  bool                       `json:"isInternal"`
	ThinkingBudget                              int                        `json:"thinkingBudget,omitempty"`
	MinThinkingBudget                           int                        `json:"minThinkingBudget,omitempty"`
	Recommended                                 bool                       `json:"recommended,omitempty"`
	TagTitle                                    string                     `json:"tagTitle,omitempty"`
	TagDescription                              string                     `json:"tagDescription,omitempty"`
	Model                                       string                     `json:"model,omitempty"`
	APIProvider                                 string                     `json:"apiProvider,omitempty"`
	ModelProvider                               string                     `json:"modelProvider,omitempty"`
	VertexModelID                               string                     `json:"vertexModelId,omitempty"`
	QuotaInfo                                   *AntigravityModelQuotaInfo `json:"quotaInfo,omitempty"`
	SupportedMimeTypes                          map[string]bool            `json:"supportedMimeTypes,omitempty"`
	SupportsCumulativeContext                   bool                       `json:"supportsCumulativeContext,omitempty"`
	SupportsEstimateTokenCounter                bool                       `json:"supportsEstimateTokenCounter,omitempty"`
	PromptTemplaterType                         string                     `json:"promptTemplaterType,omitempty"`
	ToolFormatterType                           string                     `json:"toolFormatterType,omitempty"`
	RequiresLeadInGeneration                    bool                       `json:"requiresLeadInGeneration,omitempty"`
	RequiresNoXmlToolExamples                   bool                       `json:"requiresNoXmlToolExamples,omitempty"`
	RequiresImageOutputOutsideFunctionResponses bool                       `json:"requiresImageOutputOutsideFunctionResponses,omitempty"`
}

// AntigravityAgentModelGroup represents a group of models inside an agentModelSort item.
type AntigravityAgentModelGroup struct {
	ModelIDs []string `json:"modelIds"`
}

// AntigravityAgentModelSort represents a sorting group containing multiple model groups.
type AntigravityAgentModelSort struct {
	DisplayName string                       `json:"displayName"`
	Groups      []AntigravityAgentModelGroup `json:"groups"`
}

// AntigravityFetchModelsResponse is the top-level payload returned by /v1internal:fetchAvailableModels.
type AntigravityFetchModelsResponse struct {
	Models                     map[string]AntigravityModelDetails `json:"models"`
	AgentModelSorts            []AntigravityAgentModelSort        `json:"agentModelSorts,omitempty"`
	WebSearchModelIDs          []string                           `json:"webSearchModelIds,omitempty"`
	DefaultAgentModelID        string                             `json:"defaultAgentModelId,omitempty"`
	CommandModelIDs            []string                           `json:"commandModelIds,omitempty"`
	TabModelIDs                []string                           `json:"tabModelIds,omitempty"`
	ImageGenerationModelIDs    []string                           `json:"imageGenerationModelIds,omitempty"`
	MqueryModelIDs             []string                           `json:"mqueryModelIds,omitempty"`
	DeprecatedModelIDs         any                                `json:"deprecatedModelIds,omitempty"`
	CommitMessageModelIDs      []string                           `json:"commitMessageModelIds,omitempty"`
	AudioTranscriptionModelIDs []string                           `json:"audioTranscriptionModelIds,omitempty"`
	TieredModelIDs             any                                `json:"tieredModelIds,omitempty"`
}

// AntigravityQuotaBucket represents bucket inside group in retrieveUserQuotaSummary.
type AntigravityQuotaBucket struct {
	BucketID          string  `json:"bucketId"`
	DisplayName       string  `json:"displayName"`
	Window            string  `json:"window"`
	ResetTime         string  `json:"resetTime"`
	Description       string  `json:"description,omitempty"`
	RemainingFraction float64 `json:"remainingFraction"`
}

// AntigravityQuotaGroup represents group inside retrieveUserQuotaSummary.
type AntigravityQuotaGroup struct {
	DisplayName string                   `json:"displayName"`
	Description string                   `json:"description,omitempty"`
	Buckets     []AntigravityQuotaBucket `json:"buckets"`
}

// AntigravityUserQuotaSummaryResponse represents the payload returned by /v1internal:retrieveUserQuotaSummary.
type AntigravityUserQuotaSummaryResponse struct {
	Groups      []AntigravityQuotaGroup `json:"groups"`
	Description string                  `json:"description,omitempty"`
}

// AntigravityInnerRequest represents the inner request payload for generateContent and streamGenerateContent.
type AntigravityInnerRequest struct {
	SessionID         string                   `json:"sessionId,omitempty"`
	Contents          []gemini.Content         `json:"contents,omitempty"`
	SystemInstruction *gemini.Content          `json:"systemInstruction,omitempty"`
	GenerationConfig  *gemini.GenerationConfig `json:"generationConfig,omitempty"`
	SafetySettings    []gemini.SafetySetting   `json:"safetySettings,omitempty"`
	Tools             []gemini.Tool            `json:"tools,omitempty"`
	ToolConfig        *gemini.ToolConfig       `json:"toolConfig,omitempty"`
}

// AntigravityRequestEnvelope is the top-level envelope required by Google Cloud Code API endpoints.
type AntigravityRequestEnvelope struct {
	Project            string                   `json:"project"`
	Model              string                   `json:"model,omitempty"`
	UserAgent          string                   `json:"userAgent"` // "antigravity"
	RequestID          string                   `json:"requestId,omitempty"`
	RequestType        string                   `json:"requestType"` // "agent" or "web_search"
	Request            *AntigravityInnerRequest `json:"request"`
	EnabledCreditTypes []string                 `json:"enabledCreditTypes,omitempty"`
}

// AntigravityTokenResponse represents the response from the Google OAuth2 token refresh endpoint.
type AntigravityTokenResponse struct {
	AccessToken  string `json:"access_token"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
	Scope        string `json:"scope,omitempty"`
	TokenType    string `json:"token_type,omitempty"`
	Error        string `json:"error,omitempty"`
	ErrorDesc    string `json:"error_description,omitempty"`
}

// AntigravityLoadCodeAssistResponse represents the response from /v1internal:loadCodeAssist.
type AntigravityLoadCodeAssistResponse struct {
	CloudAICompanionProject interface{} `json:"cloudaicompanionProject"`
}

// AntigravitySSEChunk represents an SSE data chunk returned from /v1internal:streamGenerateContent.
type AntigravitySSEChunk struct {
	Response      *gemini.GenerateContentResponse              `json:"response,omitempty"`
	Candidates    []*gemini.Candidate                          `json:"candidates,omitempty"`
	UsageMetadata *gemini.GenerateContentResponseUsageMetadata `json:"usageMetadata,omitempty"`
	Markdown      string                                       `json:"markdown,omitempty"`
	Error         *AntigravityErrorPayload                     `json:"error,omitempty"`
}

// AntigravityErrorDetail represents a structured detail entry in Google Cloud Code error responses.
type AntigravityErrorDetail struct {
	Type     string            `json:"@type,omitempty"`
	Reason   string            `json:"reason,omitempty"`
	Domain   string            `json:"domain,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// AntigravityErrorPayload represents an error payload in Antigravity responses.
type AntigravityErrorPayload struct {
	Code    int                      `json:"code"`
	Message string                   `json:"message"`
	Status  string                   `json:"status"`
	Details []AntigravityErrorDetail `json:"details,omitempty"`
}
