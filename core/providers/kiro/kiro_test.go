package kiro

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/bytedance/sonic"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type testLogger struct{}

func (testLogger) Debug(string, ...any)                   {}
func (testLogger) Info(string, ...any)                    {}
func (testLogger) Warn(string, ...any)                    {}
func (testLogger) Error(string, ...any)                   {}
func (testLogger) Fatal(string, ...any)                   {}
func (testLogger) SetLevel(schemas.LogLevel)              {}
func (testLogger) SetOutputType(schemas.LoggerOutputType) {}
func (testLogger) LogHTTPRequest(schemas.LogLevel, string) schemas.LogEventBuilder {
	return schemas.NoopLogEvent
}

func encodeEventStreamFrame(t *testing.T, msgType, eventOrErrType string, payload interface{}) []byte {
	t.Helper()
	raw, err := sonic.Marshal(payload)
	require.NoError(t, err)

	var headers eventstream.Headers
	headers.Set(":message-type", eventstream.StringValue(msgType))
	if msgType == "exception" {
		headers.Set(":exception-type", eventstream.StringValue(eventOrErrType))
	} else {
		headers.Set(":event-type", eventstream.StringValue(eventOrErrType))
	}
	headers.Set(":content-type", eventstream.StringValue("application/json"))

	var buf bytes.Buffer
	enc := eventstream.NewEncoder()
	require.NoError(t, enc.Encode(&buf, eventstream.Message{
		Headers: headers,
		Payload: raw,
	}))
	return buf.Bytes()
}

func TestStartOAuthFlowAndPollCallback(t *testing.T) {
	var tokenCalls atomic.Int32
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			tokenCalls.Add(1)
			assert.Equal(t, DefaultAuthUserAgent, r.Header.Get("User-Agent"))
			var req KiroOAuthTokenRequest
			require.NoError(t, sonic.ConfigDefault.NewDecoder(r.Body).Decode(&req))
			assert.Equal(t, "auth-code-123", req.Code)
			assert.NotEmpty(t, req.CodeVerifier)
			assert.Contains(t, req.RedirectURI, "login_option=github")
			w.Header().Set("Content-Type", "application/json")
			_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroOAuthTokenResponse{
				AccessToken:  "aoa-access-1",
				RefreshToken: "aor-refresh-1",
				ExpiresIn:    3600,
				ProfileARN:   "arn:aws:codewhisperer:us-east-1:123456789012:profile/test",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer authSrv.Close()

	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && r.Header.Get("X-Amz-Target") == TargetGetUsageLimits {
			assert.Equal(t, "true", r.URL.Query().Get("isEmailRequired"))
			assert.Equal(t, "Bearer aoa-access-1", r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroGetUsageLimitsResponse{
				UserInfo: &struct {
					UserID string `json:"userId"`
					Email  string `json:"email,omitempty"`
				}{
					UserID: "usr-kiro-1",
					Email:  "dev@example.com",
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer mgmtSrv.Close()

	challenge, bErr := StartOAuthFlow(context.Background(), "", authSrv.URL, mgmtSrv.URL, "")
	require.Nil(t, bErr)
	require.NotNil(t, challenge)
	assert.Contains(t, challenge.AuthURL, "code_challenge_method=S256")
	assert.Contains(t, challenge.AuthURL, "redirect_from=kirocli")
	assert.Contains(t, challenge.RedirectURI, "http://localhost:")
	assert.True(t, strings.HasSuffix(challenge.RedirectURI, oauthCallbackPath))
	// Ensure the portal redirect_uri parameter has NO /oauth/callback to avoid Cognito duplicate path mismatch.
	assert.NotContains(t, challenge.AuthURL, "oauth%2Fcallback")
	assert.NotContains(t, challenge.AuthURL, "oauth/callback")

	// Verify custom redirect URI handling strips callback from portal AuthURL and retains it on RedirectURI.
	customChallenge, customErr := StartOAuthFlow(context.Background(), "", authSrv.URL, mgmtSrv.URL, "http://localhost:9999/oauth/callback")
	require.Nil(t, customErr)
	require.NotNil(t, customChallenge)
	assert.Contains(t, customChallenge.AuthURL, "redirect_uri=http%3A%2F%2Flocalhost%3A9999&")
	assert.Equal(t, "http://localhost:9999/oauth/callback", customChallenge.RedirectURI)

	// Simulate browser redirect back to the loopback listener.
	cbURL := challenge.RedirectURI + "?code=auth-code-123&state=" + url.QueryEscape(challenge.State) + "&login_option=github"
	resp, err := http.Get(cbURL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	res, pollErr := PollOAuthFlow(context.Background(), challenge.State)
	require.Nil(t, pollErr)
	require.NotNil(t, res)
	assert.Equal(t, oauthPollSuccess, res.Status)
	assert.Equal(t, "aoa-access-1", res.AccessToken)
	assert.Equal(t, "aor-refresh-1", res.RefreshToken)
	assert.Equal(t, "arn:aws:codewhisperer:us-east-1:123456789012:profile/test", res.ProfileARN)
	assert.Equal(t, "usr-kiro-1", res.UserID)
	assert.Equal(t, "dev@example.com", res.Email)
	assert.Equal(t, int32(1), tokenCalls.Load())
}

func TestRefreshTokenRotationAndPersistence(t *testing.T) {
	var refreshCalls atomic.Int32
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/refreshToken" {
			refreshCalls.Add(1)
			var req KiroRefreshTokenRequest
			require.NoError(t, sonic.ConfigDefault.NewDecoder(r.Body).Decode(&req))
			assert.Equal(t, "initial-refresh", req.RefreshToken)
			w.Header().Set("Content-Type", "application/json")
			_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroOAuthTokenResponse{
				AccessToken:  "fresh-access-2",
				RefreshToken: "rotated-refresh-2",
				ExpiresIn:    3600,
				ProfileARN:   "arn:aws:codewhisperer:us-east-1:123456789012:profile/rotated",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer authSrv.Close()

	t.Setenv("KIRO_AUTH_BASE_URL", authSrv.URL)

	var persistedRefresh atomic.Value
	var persistedAccess atomic.Value
	doneCh := make(chan struct{}, 1)

	provider, err := NewKiroProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.DefaultNetworkConfig,
		KeyCredentialUpdater: func(_ context.Context, _ schemas.ModelProvider, keyID string, update schemas.KeyCredentialUpdate) error {
			assert.Equal(t, "key-1", keyID)
			persistedRefresh.Store(update.RefreshToken)
			persistedAccess.Store(update.AccessToken)
			select {
			case doneCh <- struct{}{}:
			default:
			}
			return nil
		},
	}, testLogger{})
	require.NoError(t, err)

	key := schemas.Key{
		ID: "key-1",
		KiroKeyConfig: &schemas.KiroKeyConfig{
			RefreshToken: *schemas.NewSecretVar("initial-refresh"),
		},
	}

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	entry, bErr := provider.resolveCredentials(ctx, key)
	require.Nil(t, bErr)
	require.NotNil(t, entry)
	assert.Equal(t, "fresh-access-2", entry.AccessToken)
	assert.Equal(t, "arn:aws:codewhisperer:us-east-1:123456789012:profile/rotated", entry.ProfileARN)
	assert.Equal(t, int32(1), refreshCalls.Load())

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for KeyCredentialUpdater")
	}
	assert.Equal(t, "rotated-refresh-2", persistedRefresh.Load())
	assert.Equal(t, "fresh-access-2", persistedAccess.Load())

	// Second lookup hits tokencache without another HTTP refresh.
	entry2, bErr2 := provider.resolveCredentials(ctx, key)
	require.Nil(t, bErr2)
	assert.Equal(t, "fresh-access-2", entry2.AccessToken)
	assert.Equal(t, int32(1), refreshCalls.Load())
}

func TestToKiroChatRequest(t *testing.T) {
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	req := &schemas.BifrostChatRequest{
		Provider: schemas.Kiro,
		Model:    "claude-sonnet-4.5",
		Input: []schemas.ChatMessage{
			{
				Role:    schemas.ChatMessageRoleSystem,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Be concise.")},
			},
			{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Check weather in Jakarta")},
			},
			{
				Role: schemas.ChatMessageRoleAssistant,
				ChatAssistantMessage: &schemas.ChatAssistantMessage{
					ToolCalls: []schemas.ChatAssistantMessageToolCall{
						{
							ID: schemas.Ptr("call_1"),
							Function: schemas.ChatAssistantMessageToolCallFunction{
								Name:      schemas.Ptr("get_weather"),
								Arguments: `{"city":"Jakarta"}`,
							},
						},
					},
				},
			},
			{
				Role:    schemas.ChatMessageRoleTool,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr(`{"temp":31}`)},
				ChatToolMessage: &schemas.ChatToolMessage{
					ToolCallID: schemas.Ptr("call_1"),
				},
			},
		},
		Params: &schemas.ChatParameters{
			Tools: []schemas.ChatTool{
				{
					Type: schemas.ChatToolTypeFunction,
					Function: &schemas.ChatToolFunction{
						Name:        "get_weather",
						Description: schemas.Ptr("Get weather"),
					},
				},
			},
		},
	}

	kiroReq, err := ToKiroChatRequest(ctx, req, "arn:aws:codewhisperer:us-east-1:123:profile/p1")
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:codewhisperer:us-east-1:123:profile/p1", kiroReq.ProfileARN)
	// Approach B synthetic turn: history has synthetic user (0), synthetic assistant (1),
	// followed by user "Check weather in Jakarta" (2), and assistant tool call (3).
	require.Len(t, kiroReq.ConversationState.History, 4)
	require.NotNil(t, kiroReq.ConversationState.History[0].UserInputMessage)
	assert.Equal(t, "Be concise.", kiroReq.ConversationState.History[0].UserInputMessage.Content)
	require.NotNil(t, kiroReq.ConversationState.History[1].AssistantResponseMessage)
	assert.Equal(t, DefaultSyntheticAssistantResponse, kiroReq.ConversationState.History[1].AssistantResponseMessage.Content)

	require.NotNil(t, kiroReq.ConversationState.History[2].UserInputMessage)
	assert.Equal(t, "Check weather in Jakarta", kiroReq.ConversationState.History[2].UserInputMessage.Content)
	require.NotNil(t, kiroReq.ConversationState.History[3].AssistantResponseMessage)
	require.Len(t, kiroReq.ConversationState.History[3].AssistantResponseMessage.ToolUses, 1)
	assert.Equal(t, "get_weather", kiroReq.ConversationState.History[3].AssistantResponseMessage.ToolUses[0].Name)

	// Test default system prompt when client sends no system prompt
	reqNoSystem := &schemas.BifrostChatRequest{
		Provider: schemas.Kiro,
		Model:    "claude-sonnet-4.5",
		Input: []schemas.ChatMessage{
			{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Hello")},
			},
		},
	}
	kiroReqNoSys, err := ToKiroChatRequest(ctx, reqNoSystem, "")
	require.NoError(t, err)
	require.Len(t, kiroReqNoSys.ConversationState.History, 2)
	assert.Equal(t, DefaultSystemPrompt, kiroReqNoSys.ConversationState.History[0].UserInputMessage.Content)
	assert.Equal(t, DefaultSyntheticAssistantResponse, kiroReqNoSys.ConversationState.History[1].AssistantResponseMessage.Content)
	assert.Equal(t, "Hello", kiroReqNoSys.ConversationState.CurrentMessage.UserInputMessage.Content)

	// CurrentMessage should hold the pending tool result.
	cur := kiroReq.ConversationState.CurrentMessage.UserInputMessage
	require.NotNil(t, cur)
	require.NotNil(t, cur.UserInputMessageContext)
	require.Len(t, cur.UserInputMessageContext.ToolResults, 1)
	assert.Equal(t, "call_1", cur.UserInputMessageContext.ToolResults[0].ToolUseID)
	require.Len(t, cur.UserInputMessageContext.Tools, 1)
	assert.Equal(t, "get_weather", cur.UserInputMessageContext.Tools[0].ToolSpecification.Name)
}

func TestChatCompletionStreamAndUnaryAnd401Retry(t *testing.T) {
	var authCalls atomic.Int32
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/refreshToken" {
			authCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroOAuthTokenResponse{
				AccessToken:  "refreshed-access",
				RefreshToken: "refreshed-refresh",
				ExpiresIn:    3600,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer authSrv.Close()

	var runtimeCalls atomic.Int32
	runtimeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/", r.URL.Path)
		assert.Equal(t, TargetGenerateAssistantResponse, r.Header.Get("X-Amz-Target"))
		callNum := runtimeCalls.Add(1)
		if callNum == 1 {
			// First call with stale initial token returns 401 so provider invalidates & retries.
			assert.Equal(t, "Bearer stale-access", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"expired token"}`))
			return
		}
		assert.Equal(t, "Bearer refreshed-access", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "reasoningContentEvent", map[string]interface{}{
			"text": "thinking...",
		}))
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "assistantResponseEvent", map[string]interface{}{
			"content": "Hello ",
		}))
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "assistantResponseEvent", map[string]interface{}{
			"content": "Kiro!",
		}))
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "contextUsageEvent", map[string]interface{}{
			"contextUsagePercentage": 12.5,
		}))
	}))
	defer runtimeSrv.Close()

	t.Setenv("KIRO_AUTH_BASE_URL", authSrv.URL)

	provider, err := NewKiroProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL:                        runtimeSrv.URL,
			DefaultRequestTimeoutInSeconds: 10,
			MaxConnsPerHost:                10,
		},
	}, testLogger{})
	require.NoError(t, err)

	key := schemas.Key{
		ID: "key-retry",
		KiroKeyConfig: &schemas.KiroKeyConfig{
			AccessToken:  *schemas.NewSecretVar("stale-access"),
			RefreshToken: *schemas.NewSecretVar("refresh-1"),
		},
	}

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	resp, bErr := provider.ChatCompletion(ctx, key, &schemas.BifrostChatRequest{
		Provider: schemas.Kiro,
		Model:    "claude-sonnet-4.5",
		Input: []schemas.ChatMessage{
			{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Hi")},
			},
		},
	})
	require.Nil(t, bErr)
	require.NotNil(t, resp)
	require.Len(t, resp.Choices, 1)
	require.NotNil(t, resp.Choices[0].Message)
	require.NotNil(t, resp.Choices[0].Message.Content)
	require.NotNil(t, resp.Choices[0].Message.Content.ContentStr)
	assert.Equal(t, "Hello Kiro!", *resp.Choices[0].Message.Content.ContentStr)
	assert.Equal(t, int32(2), runtimeCalls.Load())
	assert.Equal(t, int32(1), authCalls.Load())
}

func TestListModels(t *testing.T) {
	mgmtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/", r.URL.Path)
		assert.Equal(t, TargetListAvailableModels, r.Header.Get("X-Amz-Target"))
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroListModelsResponse{
			Models: []KiroModelInfo{
				{
					ModelID:     "claude-sonnet-4.5",
					ModelName:   "Claude Sonnet 4.5",
					Description: "Sonnet 4.5",
					TokenLimits: &KiroTokenLimits{MaxInputTokens: 200000, MaxOutputTokens: 64000},
				},
			},
		})
	}))
	defer mgmtSrv.Close()

	t.Setenv("KIRO_MANAGEMENT_BASE_URL", mgmtSrv.URL)

	provider, err := NewKiroProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			DefaultRequestTimeoutInSeconds: 10,
			MaxConnsPerHost:                10,
		},
	}, testLogger{})
	require.NoError(t, err)

	key := schemas.Key{
		ID:     "key-models",
		Value:  *schemas.NewSecretVar("static-access-token"),
		Models: schemas.WhiteList{"*"},
	}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	res, bErr := provider.ListModels(ctx, []schemas.Key{key}, &schemas.BifrostListModelsRequest{Provider: schemas.Kiro})
	require.Nil(t, bErr)
	require.NotNil(t, res)
	require.Len(t, res.Data, 1)
	assert.True(t, strings.HasSuffix(res.Data[0].ID, "claude-sonnet-4.5"))
	require.Len(t, res.KeyStatuses, 1)
	assert.Equal(t, "key-models", res.KeyStatuses[0].KeyID)
	assert.Equal(t, schemas.KeyStatusSuccess, res.KeyStatuses[0].Status)
	assert.Equal(t, schemas.Kiro, res.KeyStatuses[0].Provider)

	// Test failure KeyStatuses reporting
	badKey := schemas.Key{
		ID: "bad-key",
	}
	_, badErr := provider.ListModels(ctx, []schemas.Key{badKey}, &schemas.BifrostListModelsRequest{Provider: schemas.Kiro})
	require.NotNil(t, badErr)
	require.Len(t, badErr.ExtraFields.KeyStatuses, 1)
	assert.Equal(t, "bad-key", badErr.ExtraFields.KeyStatuses[0].KeyID)
	assert.Equal(t, schemas.KeyStatusListModelsFailed, badErr.ExtraFields.KeyStatuses[0].Status)
}

func BenchmarkToKiroChatRequest(b *testing.B) {
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	req := &schemas.BifrostChatRequest{
		Provider: schemas.Kiro,
		Model:    "claude-sonnet-4.5",
		Input: []schemas.ChatMessage{
			{
				Role:    schemas.ChatMessageRoleSystem,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("You are helpful.")},
			},
			{
				Role:    schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Explain Go channels.")},
			},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := ToKiroChatRequest(ctx, req, DefaultProfileARN)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkKiroResolveCredentials(b *testing.B) {
	provider, err := NewKiroProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.DefaultNetworkConfig,
	}, testLogger{})
	if err != nil {
		b.Fatal(err)
	}
	key := schemas.Key{
		ID: "bench-key",
		KiroKeyConfig: &schemas.KiroKeyConfig{
			AccessToken:  *schemas.NewSecretVar("cached-access"),
			RefreshToken: *schemas.NewSecretVar("cached-refresh"),
			ProfileARN:   *schemas.NewSecretVar(DefaultProfileARN),
		},
	}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	// Warm the tokencache.
	if _, bErr := provider.resolveCredentials(ctx, key); bErr != nil {
		b.Fatal(bErr)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, bErr := provider.resolveCredentials(ctx, key); bErr != nil {
			b.Fatal(bErr)
		}
	}
}

func newMockKiroStreamProvider(t *testing.T, sendRaw bool, handler http.HandlerFunc) (*KiroProvider, *httptest.Server, schemas.Key) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	provider, err := NewKiroProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL:                        srv.URL,
			DefaultRequestTimeoutInSeconds: 10,
			MaxConnsPerHost:                10,
		},
		SendBackRawRequest:  sendRaw,
		SendBackRawResponse: sendRaw,
	}, testLogger{})
	require.NoError(t, err)

	key := schemas.Key{
		ID: "key-stream-test",
		KiroKeyConfig: &schemas.KiroKeyConfig{
			AccessToken: *schemas.NewSecretVar("test-access-token"),
			ProfileARN:  *schemas.NewSecretVar(DefaultProfileARN),
		},
	}
	return provider, srv, key
}

func newTestResponsesRequest(model, prompt string) *schemas.BifrostResponsesRequest {
	return &schemas.BifrostResponsesRequest{
		Provider: schemas.Kiro,
		Model:    model,
		Input: []schemas.ResponsesMessage{
			{
				Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser),
				Content: &schemas.ResponsesMessageContent{
					ContentStr: schemas.Ptr(prompt),
				},
			},
		},
	}
}

func collectResponsesStream(
	t *testing.T,
	provider *KiroProvider,
	ctx *schemas.BifrostContext,
	key schemas.Key,
	req *schemas.BifrostResponsesRequest,
) ([]*schemas.BifrostStreamChunk, []*schemas.BifrostResponse, []*schemas.BifrostError, *schemas.BifrostError) {
	t.Helper()
	var hookResponses []*schemas.BifrostResponse
	var hookErrors []*schemas.BifrostError
	postHook := func(_ *schemas.BifrostContext, resp *schemas.BifrostResponse, bErr *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
		if resp != nil {
			hookResponses = append(hookResponses, resp)
		}
		if bErr != nil {
			hookErrors = append(hookErrors, bErr)
		}
		return resp, bErr
	}
	stream, bErr := provider.ResponsesStream(ctx, postHook, nil, key, req)
	if bErr != nil {
		return nil, hookResponses, hookErrors, bErr
	}
	var chunks []*schemas.BifrostStreamChunk
	for ch := range stream {
		chunks = append(chunks, ch)
	}
	return chunks, hookResponses, hookErrors, nil
}

func TestResponsesStreamLoggingAndRawCapture(t *testing.T) {
	t.Run("text response with raw capture and usage", func(t *testing.T) {
		provider, _, key := newMockKiroStreamProvider(t, true, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "initial-response", map[string]any{
				"conversationId": "conv-resp-1",
			}))
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "assistantResponseEvent", map[string]any{
				"content": "Hello ",
			}))
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "assistantResponseEvent", map[string]any{
				"content": "world!",
			}))
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "metadataEvent", map[string]any{
				"stopReason": "END_TURN",
				"tokenUsage": map[string]any{
					"uncachedInputTokens":   10,
					"cacheReadInputTokens":  2,
					"cacheWriteInputTokens": 3,
					"outputTokens":          7,
					"totalTokens":           22,
				},
			}))
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		chunks, hookResponses, hookErrors, bErr := collectResponsesStream(t, provider, ctx, key, newTestResponsesRequest("claude-sonnet-4.5", "Say hi"))
		require.Nil(t, bErr)
		require.Empty(t, hookErrors)
		require.NotEmpty(t, chunks)
		require.Len(t, hookResponses, len(chunks))

		var eventTypes []schemas.ResponsesStreamResponseType
		var rawResponseChunks []string
		var rawRequest any
		for i, ch := range chunks {
			require.Nil(t, ch.BifrostError)
			require.Nil(t, ch.BifrostChatResponse, "fallback stream must not emit ChatResponse on chunk %d", i)
			require.NotNil(t, ch.BifrostResponsesStreamResponse)
			require.NotNil(t, hookResponses[i].ResponsesStreamResponse)
			require.Nil(t, hookResponses[i].ChatResponse)

			sr := ch.BifrostResponsesStreamResponse
			eventTypes = append(eventTypes, sr.Type)
			assert.Equal(t, schemas.Kiro, sr.ExtraFields.Provider)
			assert.Equal(t, schemas.ResponsesStreamRequest, sr.ExtraFields.RequestType)
			assert.Equal(t, schemas.ChatCompletionRequest, sr.ExtraFields.ConvertedRequestType)
			assert.Equal(t, sr.SequenceNumber, sr.ExtraFields.ChunkIndex)
			if sr.ExtraFields.RawResponse != nil {
				if rawStr, ok := sr.ExtraFields.RawResponse.(string); ok && rawStr != "" {
					rawResponseChunks = append(rawResponseChunks, rawStr)
				}
			}
			if sr.ExtraFields.RawRequest != nil {
				rawRequest = sr.ExtraFields.RawRequest
			}
		}

		assert.Equal(t, schemas.ResponsesStreamResponseTypeCreated, eventTypes[0])
		assert.Equal(t, schemas.ResponsesStreamResponseTypeInProgress, eventTypes[1])
		assert.Equal(t, schemas.ResponsesStreamResponseTypeCompleted, eventTypes[len(eventTypes)-1])
		assert.Contains(t, eventTypes, schemas.ResponsesStreamResponseTypeOutputTextDelta)
		assert.Contains(t, eventTypes, schemas.ResponsesStreamResponseTypeOutputItemDone)

		// Verify raw captures: RawResponse is non-duplicated across expanded events and contains all upstream frames.
		combinedRaw := strings.Join(rawResponseChunks, "\n\n")
		assert.Equal(t, 1, strings.Count(combinedRaw, "conv-resp-1"))
		assert.Equal(t, 1, strings.Count(combinedRaw, `"Hello "`))
		assert.Equal(t, 1, strings.Count(combinedRaw, `"world!"`))
		assert.Equal(t, 1, strings.Count(combinedRaw, "END_TURN"))
		require.NotNil(t, rawRequest)

		// Verify terminal event metadata and StreamEndIndicator.
		lastSR := chunks[len(chunks)-1].BifrostResponsesStreamResponse
		require.NotNil(t, lastSR.Response)
		require.NotNil(t, lastSR.Response.StopReason)
		assert.Equal(t, "stop", *lastSR.Response.StopReason)
		require.NotNil(t, lastSR.Response.Usage)
		assert.Equal(t, 15, lastSR.Response.Usage.InputTokens)
		assert.Equal(t, 7, lastSR.Response.Usage.OutputTokens)
		assert.Equal(t, 22, lastSR.Response.Usage.TotalTokens)
		require.Len(t, lastSR.Response.Output, 1)
		require.NotNil(t, lastSR.Response.Output[0].Content)
		require.Len(t, lastSR.Response.Output[0].Content.ContentBlocks, 1)
		require.NotNil(t, lastSR.Response.Output[0].Content.ContentBlocks[0].Text)
		assert.Equal(t, "Hello world!", *lastSR.Response.Output[0].Content.ContentBlocks[0].Text)
		assert.Equal(t, true, ctx.Value(schemas.BifrostContextKeyStreamEndIndicator))
	})

	t.Run("metadata-only stream backfills created and in_progress lifecycle events", func(t *testing.T) {
		provider, _, key := newMockKiroStreamProvider(t, true, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "initial-response", map[string]any{
				"conversationId": "conv-meta-only",
			}))
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "metadataEvent", map[string]any{
				"stopReason": "END_TURN",
			}))
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "meteringEvent", map[string]any{
				"usage": 0.0025,
			}))
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		chunks, _, hookErrors, bErr := collectResponsesStream(t, provider, ctx, key, newTestResponsesRequest("claude-sonnet-4.5", "Ping"))
		require.Nil(t, bErr)
		require.Empty(t, hookErrors)
		require.Len(t, chunks, 3)

		assert.Equal(t, schemas.ResponsesStreamResponseTypeCreated, chunks[0].BifrostResponsesStreamResponse.Type)
		assert.Equal(t, schemas.ResponsesStreamResponseTypeInProgress, chunks[1].BifrostResponsesStreamResponse.Type)
		assert.Equal(t, schemas.ResponsesStreamResponseTypeCompleted, chunks[2].BifrostResponsesStreamResponse.Type)

		lastSR := chunks[2].BifrostResponsesStreamResponse
		require.NotNil(t, lastSR.Response)
		require.NotNil(t, lastSR.Response.StopReason)
		assert.Equal(t, "stop", *lastSR.Response.StopReason)
		require.NotNil(t, lastSR.ExtraFields.RawRequest)
		assert.NotNil(t, lastSR.ExtraFields.RawResponse)
		assert.Equal(t, true, ctx.Value(schemas.BifrostContextKeyStreamEndIndicator))
	})
}

func TestResponsesStreamReasoningAndToolCalls(t *testing.T) {
	t.Run("reasoning text and tool calls stream in order", func(t *testing.T) {
		provider, _, key := newMockKiroStreamProvider(t, false, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "reasoningContentEvent", map[string]any{
				"text": "Need to look up weather.",
			}))
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "assistantResponseEvent", map[string]any{
				"content": "Checking Jakarta weather.",
			}))
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "toolUseEvent", map[string]any{
				"toolUseId": "call_weather_1",
				"name":      "get_weather",
				"input":     `{"city":`,
			}))
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "toolUseEvent", map[string]any{
				"toolUseId": "call_weather_1",
				"name":      "get_weather",
				"input":     `"Jakarta"}`,
			}))
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "metadataEvent", map[string]any{
				"stopReason": "TOOL_USE",
				"tokenUsage": map[string]any{
					"uncachedInputTokens": 20,
					"outputTokens":        15,
					"totalTokens":         35,
				},
			}))
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		chunks, _, hookErrors, bErr := collectResponsesStream(t, provider, ctx, key, newTestResponsesRequest("claude-sonnet-4.5", "Weather in Jakarta"))
		require.Nil(t, bErr)
		require.Empty(t, hookErrors)
		require.NotEmpty(t, chunks)

		var types []schemas.ResponsesStreamResponseType
		var reasoningDeltas, textDeltas, argDeltas strings.Builder
		for idx, ch := range chunks {
			sr := ch.BifrostResponsesStreamResponse
			require.NotNil(t, sr)
			assert.Equal(t, idx, sr.SequenceNumber)
			assert.Equal(t, idx, sr.ExtraFields.ChunkIndex)
			types = append(types, sr.Type)
			switch sr.Type {
			case schemas.ResponsesStreamResponseTypeReasoningSummaryTextDelta:
				if sr.Delta != nil {
					reasoningDeltas.WriteString(*sr.Delta)
				}
			case schemas.ResponsesStreamResponseTypeOutputTextDelta:
				if sr.Delta != nil {
					textDeltas.WriteString(*sr.Delta)
				}
			case schemas.ResponsesStreamResponseTypeFunctionCallArgumentsDelta:
				if sr.Delta != nil {
					argDeltas.WriteString(*sr.Delta)
				}
			}
		}

		assert.Equal(t, "Need to look up weather.", reasoningDeltas.String())
		assert.Equal(t, "Checking Jakarta weather.", textDeltas.String())
		assert.Equal(t, `{"city":"Jakarta"}`, argDeltas.String())

		// Ordering assertions: reasoning delta before text delta before function call delta before completed.
		rIdx := indexOfEventType(types, schemas.ResponsesStreamResponseTypeReasoningSummaryTextDelta)
		tIdx := indexOfEventType(types, schemas.ResponsesStreamResponseTypeOutputTextDelta)
		fIdx := indexOfEventType(types, schemas.ResponsesStreamResponseTypeFunctionCallArgumentsDelta)
		fDoneIdx := indexOfEventType(types, schemas.ResponsesStreamResponseTypeFunctionCallArgumentsDone)
		assert.True(t, rIdx >= 0 && tIdx > rIdx && fIdx > tIdx && fDoneIdx > fIdx, "unexpected event order: %v", types)
		assert.Equal(t, schemas.ResponsesStreamResponseTypeCompleted, types[len(types)-1])

		lastSR := chunks[len(chunks)-1].BifrostResponsesStreamResponse
		require.NotNil(t, lastSR.Response)
		require.NotNil(t, lastSR.Response.StopReason)
		assert.Equal(t, "tool_calls", *lastSR.Response.StopReason)
		require.Len(t, lastSR.Response.Output, 3)
	})

	t.Run("tool-only stream defaults stop reason to tool_calls", func(t *testing.T) {
		provider, _, key := newMockKiroStreamProvider(t, false, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "toolUseEvent", map[string]any{
				"toolUseId": "call_only_1",
				"name":      "ping",
				"input":     `{"ok":true}`,
			}))
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		chunks, _, hookErrors, bErr := collectResponsesStream(t, provider, ctx, key, newTestResponsesRequest("claude-sonnet-4.5", "Run tool"))
		require.Nil(t, bErr)
		require.Empty(t, hookErrors)
		lastSR := chunks[len(chunks)-1].BifrostResponsesStreamResponse
		require.NotNil(t, lastSR.Response)
		require.NotNil(t, lastSR.Response.StopReason)
		assert.Equal(t, "tool_calls", *lastSR.Response.StopReason)
	})
}

func TestResponsesStreamErrorPaths(t *testing.T) {
	t.Run("pre-stream HTTP error restores fallback key and keeps ResponsesStreamRequest type", func(t *testing.T) {
		provider, _, key := newMockKiroStreamProvider(t, true, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"__type":"ValidationException","message":"bad input"}`))
		})

		// Case 1: No prior fallback key on context -> cleared after error.
		ctxNoPrev := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		_, _, _, bErr := collectResponsesStream(t, provider, ctxNoPrev, key, newTestResponsesRequest("claude-sonnet-4.5", "bad"))
		require.NotNil(t, bErr)
		assert.Equal(t, schemas.ResponsesStreamRequest, bErr.ExtraFields.RequestType)
		assert.Nil(t, ctxNoPrev.Value(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback))

		// Case 2: Prior false fallback key -> restored to false after error.
		ctxPrevFalse := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		ctxPrevFalse.SetValue(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback, false)
		_, _, _, bErr2 := collectResponsesStream(t, provider, ctxPrevFalse, key, newTestResponsesRequest("claude-sonnet-4.5", "bad"))
		require.NotNil(t, bErr2)
		assert.Equal(t, false, ctxPrevFalse.Value(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback))
	})

	t.Run("mid-stream exception frame emits BifrostError with ResponsesStreamRequest", func(t *testing.T) {
		provider, _, key := newMockKiroStreamProvider(t, true, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "assistantResponseEvent", map[string]any{
				"content": "partial",
			}))
			_, _ = w.Write(encodeEventStreamFrame(t, "exception", "ThrottlingException", map[string]any{
				"message": "rate limit exceeded",
			}))
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		chunks, _, hookErrors, bErr := collectResponsesStream(t, provider, ctx, key, newTestResponsesRequest("claude-sonnet-4.5", "hi"))
		require.Nil(t, bErr)
		require.Len(t, hookErrors, 1)
		assert.Equal(t, schemas.ResponsesStreamRequest, hookErrors[0].ExtraFields.RequestType)
		assert.Equal(t, true, ctx.Value(schemas.BifrostContextKeyStreamEndIndicator))
		require.NotEmpty(t, chunks)
		lastErr := chunks[len(chunks)-1].BifrostError
		require.NotNil(t, lastErr)
		assert.Equal(t, schemas.ResponsesStreamRequest, lastErr.ExtraFields.RequestType)
		assert.Contains(t, lastErr.Error.Message, "rate limit exceeded")
	})

	t.Run("invalidStateEvent emits BifrostError with ResponsesStreamRequest", func(t *testing.T) {
		provider, _, key := newMockKiroStreamProvider(t, true, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			_, _ = w.Write(encodeEventStreamFrame(t, "event", "invalidStateEvent", map[string]any{
				"message": "invalid conversation state",
			}))
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		chunks, _, hookErrors, bErr := collectResponsesStream(t, provider, ctx, key, newTestResponsesRequest("claude-sonnet-4.5", "hi"))
		require.Nil(t, bErr)
		require.Len(t, hookErrors, 1)
		assert.Equal(t, schemas.ResponsesStreamRequest, hookErrors[0].ExtraFields.RequestType)
		assert.Equal(t, true, ctx.Value(schemas.BifrostContextKeyStreamEndIndicator))
		require.Len(t, chunks, 1)
		require.NotNil(t, chunks[0].BifrostError)
		assert.Equal(t, schemas.ResponsesStreamRequest, chunks[0].BifrostError.ExtraFields.RequestType)
	})

	t.Run("mid-stream decode error emits error chunk and sets StreamEndIndicator", func(t *testing.T) {
		provider, _, key := newMockKiroStreamProvider(t, false, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			// Truncated/corrupt EventStream bytes trigger decoder failure.
			_, _ = w.Write([]byte{0x00, 0x00, 0x00, 0x20, 0xff, 0xff})
		})

		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		chunks, _, hookErrors, bErr := collectResponsesStream(t, provider, ctx, key, newTestResponsesRequest("claude-sonnet-4.5", "hi"))
		require.Nil(t, bErr)
		require.Len(t, hookErrors, 1)
		assert.Equal(t, true, ctx.Value(schemas.BifrostContextKeyStreamEndIndicator))
		require.Len(t, chunks, 1)
		require.NotNil(t, chunks[0].BifrostError)
	})
}

func TestToKiroChatRequestReasoningSignatures(t *testing.T) {
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)

	t.Run("drops unsigned cross-provider reasoning for Claude models while preserving tool calls", func(t *testing.T) {
		req := &schemas.BifrostChatRequest{
			Provider: schemas.Kiro,
			Model:    "claude-haiku-5.5",
			Input: []schemas.ChatMessage{
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Check file")}},
				{
					Role:    schemas.ChatMessageRoleAssistant,
					Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("")},
					ChatAssistantMessage: &schemas.ChatAssistantMessage{
						Reasoning: schemas.Ptr("Gemini thought without Claude signature"),
						ReasoningDetails: []schemas.ChatReasoningDetails{
							{Index: 0, Type: schemas.BifrostReasoningDetailsTypeEncrypted, Data: schemas.Ptr("gemini-encrypted-blob")},
							{Index: 1, Type: schemas.BifrostReasoningDetailsTypeText, Text: schemas.Ptr("Gemini thought without Claude signature")},
						},
						ToolCalls: []schemas.ChatAssistantMessageToolCall{
							{
								ID:   schemas.Ptr("call_1"),
								Type: schemas.Ptr("function"),
								Function: schemas.ChatAssistantMessageToolCallFunction{
									Name:      schemas.Ptr("read_file"),
									Arguments: `{"Path":"a.go"}`,
								},
							},
						},
					},
				},
				{
					Role:            schemas.ChatMessageRoleTool,
					Content:         &schemas.ChatMessageContent{ContentStr: schemas.Ptr("ok")},
					ChatToolMessage: &schemas.ChatToolMessage{ToolCallID: schemas.Ptr("call_1")},
				},
			},
		}

		kiroReq, err := ToKiroChatRequest(ctx, req, DefaultProfileARN)
		require.NoError(t, err)
		require.Len(t, kiroReq.ConversationState.History, 4) // 2 synthetic + user + assistant
		assistantMsg := kiroReq.ConversationState.History[3].AssistantResponseMessage
		require.NotNil(t, assistantMsg)
		assert.Nil(t, assistantMsg.ReasoningContent, "unsigned reasoning must be stripped for Claude")
		require.Len(t, assistantMsg.ToolUses, 1)
		assert.Equal(t, "read_file", assistantMsg.ToolUses[0].Name)
	})

	t.Run("preserves reasoning and signature when valid signature is present", func(t *testing.T) {
		req := &schemas.BifrostChatRequest{
			Provider: schemas.Kiro,
			Model:    "claude-haiku-5.5",
			Input: []schemas.ChatMessage{
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Hi")}},
				{
					Role:    schemas.ChatMessageRoleAssistant,
					Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Hello")},
					ChatAssistantMessage: &schemas.ChatAssistantMessage{
						Reasoning: schemas.Ptr("Step 1"),
						ReasoningDetails: []schemas.ChatReasoningDetails{
							{Index: 0, Type: schemas.BifrostReasoningDetailsTypeText, Text: schemas.Ptr("Step 1")},
							{Index: 1, Type: schemas.BifrostReasoningDetailsTypeText, Signature: schemas.Ptr("claude-sig-123")},
						},
					},
				},
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Next")}},
			},
		}

		kiroReq, err := ToKiroChatRequest(ctx, req, DefaultProfileARN)
		require.NoError(t, err)
		require.Len(t, kiroReq.ConversationState.History, 4)
		assistantMsg := kiroReq.ConversationState.History[3].AssistantResponseMessage
		require.NotNil(t, assistantMsg)
		require.NotNil(t, assistantMsg.ReasoningContent)
		require.NotNil(t, assistantMsg.ReasoningContent.ReasoningText)
		assert.Equal(t, "Step 1", assistantMsg.ReasoningContent.ReasoningText.Text)
		assert.Equal(t, "claude-sig-123", assistantMsg.ReasoningContent.ReasoningText.Signature)
	})

	t.Run("preserves unsigned reasoning for non-Claude models", func(t *testing.T) {
		req := &schemas.BifrostChatRequest{
			Provider: schemas.Kiro,
			Model:    "deepseek-r1",
			Input: []schemas.ChatMessage{
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Hi")}},
				{
					Role:    schemas.ChatMessageRoleAssistant,
					Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Hello")},
					ChatAssistantMessage: &schemas.ChatAssistantMessage{
						Reasoning: schemas.Ptr("Unsigned thought"),
					},
				},
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Next")}},
			},
		}

		kiroReq, err := ToKiroChatRequest(ctx, req, DefaultProfileARN)
		require.NoError(t, err)
		assistantMsg := kiroReq.ConversationState.History[3].AssistantResponseMessage
		require.NotNil(t, assistantMsg)
		require.NotNil(t, assistantMsg.ReasoningContent)
		require.NotNil(t, assistantMsg.ReasoningContent.ReasoningText)
		assert.Equal(t, "Unsigned thought", assistantMsg.ReasoningContent.ReasoningText.Text)
		assert.Empty(t, assistantMsg.ReasoningContent.ReasoningText.Signature)
	})
}

func TestChatCompletionStreamReasoningSignature(t *testing.T) {
	provider, _, key := newMockKiroStreamProvider(t, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "reasoningContentEvent", map[string]any{
			"text": "Analyzing...",
		}))
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "reasoningContentEvent", map[string]any{
			"signature": "sig-abc-123",
		}))
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "assistantResponseEvent", map[string]any{
			"content": "Done.",
		}))
		_, _ = w.Write(encodeEventStreamFrame(t, "event", "metadataEvent", map[string]any{
			"stopReason": "END_TURN",
		}))
	})

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	stream, bErr := provider.ChatCompletionStream(ctx, func(ctx *schemas.BifrostContext, resp *schemas.BifrostResponse, err *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
		return resp, err
	}, nil, key, &schemas.BifrostChatRequest{
		Provider: schemas.Kiro,
		Model:    "claude-haiku-5.5",
		Input:    []schemas.ChatMessage{{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Hi")}}},
	})
	require.Nil(t, bErr)

	var gotReasoning string
	var gotSignature string
	for ch := range stream {
		require.Nil(t, ch.BifrostError)
		if ch.BifrostChatResponse != nil && len(ch.BifrostChatResponse.Choices) > 0 && ch.BifrostChatResponse.Choices[0].ChatStreamResponseChoice != nil {
			delta := ch.BifrostChatResponse.Choices[0].ChatStreamResponseChoice.Delta
			if delta != nil {
				if delta.Reasoning != nil {
					gotReasoning += *delta.Reasoning
				}
				for _, rd := range delta.ReasoningDetails {
					if rd.Signature != nil {
						gotSignature += *rd.Signature
					}
				}
			}
		}
	}

	assert.Equal(t, "Analyzing...", gotReasoning)
	assert.Equal(t, "sig-abc-123", gotSignature)
}

func indexOfEventType(types []schemas.ResponsesStreamResponseType, target schemas.ResponsesStreamResponseType) int {
	for i, typ := range types {
		if typ == target {
			return i
		}
	}
	return -1
}

func BenchmarkKiroResponsesStreamConversion(b *testing.B) {
	deltaChunk := providerUtils.CreateBifrostChatCompletionChunkResponse("conv-bench", nil, nil, 0, "claude-sonnet-4.5", 1700000000)
	deltaChunk.Choices[0].ChatStreamResponseChoice.Delta.Role = schemas.Ptr(string(schemas.ChatMessageRoleAssistant))
	deltaChunk.Choices[0].ChatStreamResponseChoice.Delta.Content = schemas.Ptr("Hello world")

	finalChunk := providerUtils.CreateBifrostChatCompletionChunkResponse("conv-bench", &schemas.BifrostLLMUsage{
		PromptTokens:     10,
		CompletionTokens: 2,
		TotalTokens:      12,
	}, schemas.Ptr("stop"), 1, "claude-sonnet-4.5", 1700000000)

	b.Run("ResponsesStreamFallback", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			state := schemas.AcquireChatToResponsesStreamState()
			spread1 := deltaChunk.ToBifrostResponsesStreamResponse(state)
			_ = providerUtils.ResponsesStreamRawIndex(spread1, 0)
			spread2 := finalChunk.ToBifrostResponsesStreamResponse(state)
			_ = len(spread2)
			schemas.ReleaseChatToResponsesStreamState(state)
		}
	})

	b.Run("ChatCompletionStreamDirect", func(b *testing.B) {
		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			isFallback, _ := ctx.Value(schemas.BifrostContextKeyIsResponsesToChatCompletionFallback).(bool)
			if isFallback {
				b.Fatal("unexpected fallback flag")
			}
			deltaChunk.ExtraFields.Provider = schemas.Kiro
			deltaChunk.ExtraFields.RequestType = schemas.ChatCompletionStreamRequest
			finalChunk.ExtraFields.Provider = schemas.Kiro
			finalChunk.ExtraFields.RequestType = schemas.ChatCompletionStreamRequest
		}
	})
}

// kiroToolIDRequest builds a request with one assistant tool call and its tool result.
func kiroToolIDRequest(callID, resultID string) *schemas.BifrostChatRequest {
	return &schemas.BifrostChatRequest{
		Provider: schemas.Kiro,
		Model:    "claude-haiku-5.5",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Call get_time")}},
			{
				Role: schemas.ChatMessageRoleAssistant,
				ChatAssistantMessage: &schemas.ChatAssistantMessage{ToolCalls: []schemas.ChatAssistantMessageToolCall{{
					ID:       schemas.Ptr(callID),
					Function: schemas.ChatAssistantMessageToolCallFunction{Name: schemas.Ptr("get_time"), Arguments: `{"tz":"UTC"}`},
				}}},
			},
			{
				Role:            schemas.ChatMessageRoleTool,
				Content:         &schemas.ChatMessageContent{ContentStr: schemas.Ptr("12:00")},
				ChatToolMessage: &schemas.ChatToolMessage{ToolCallID: schemas.Ptr(resultID)},
			},
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("Summarize")}},
		},
	}
}

// kiroToolIDs returns the toolUseId values of the assistant tool use and the tool result.
func kiroToolIDs(t *testing.T, req *schemas.BifrostChatRequest) (useID, resultID string) {
	t.Helper()
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	kiroReq, err := ToKiroChatRequest(ctx, req, DefaultProfileARN)
	require.NoError(t, err)
	for _, h := range kiroReq.ConversationState.History {
		if h.AssistantResponseMessage != nil {
			for _, tu := range h.AssistantResponseMessage.ToolUses {
				useID = tu.ToolUseID
			}
		}
		if h.UserInputMessage != nil && h.UserInputMessage.UserInputMessageContext != nil {
			for _, tr := range h.UserInputMessage.UserInputMessageContext.ToolResults {
				resultID = tr.ToolUseID
			}
		}
	}
	// The last user message is popped from history into the current message.
	if msgCtx := kiroReq.ConversationState.CurrentMessage.UserInputMessage.UserInputMessageContext; msgCtx != nil {
		for _, tr := range msgCtx.ToolResults {
			resultID = tr.ToolUseID
		}
	}
	return useID, resultID
}

func TestToKiroChatRequestToolUseIDNormalization(t *testing.T) {
	longSig := strings.Repeat("A", 2048)
	safe := regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

	t.Run("gemini signature id is shortened and pairs", func(t *testing.T) {
		id := "call_1_ts_" + longSig
		useID, resultID := kiroToolIDs(t, kiroToolIDRequest(id, id))
		assert.Equal(t, "call_1", useID)
		assert.Equal(t, useID, resultID)
	})
	t.Run("long id without signature is hashed within limit", func(t *testing.T) {
		id := strings.Repeat("x", 200)
		useID, resultID := kiroToolIDs(t, kiroToolIDRequest(id, id))
		assert.LessOrEqual(t, len(useID), maxKiroToolUseIDLen)
		assert.Regexp(t, safe, useID)
		assert.Equal(t, useID, resultID)
	})
	t.Run("short and 64-char ids pass through", func(t *testing.T) {
		exact := "call_1_ts_" + strings.Repeat("A", maxKiroToolUseIDLen-10)
		for _, id := range []string{"call_1", exact} {
			useID, resultID := kiroToolIDs(t, kiroToolIDRequest(id, id))
			assert.Equal(t, id, useID)
			assert.Equal(t, id, resultID)
		}
	})
	t.Run("distinct long ids with different bases do not collide", func(t *testing.T) {
		a, _ := kiroToolIDs(t, kiroToolIDRequest("call_1_ts_"+longSig, "call_1_ts_"+longSig))
		b, _ := kiroToolIDs(t, kiroToolIDRequest("call_2_ts_"+longSig, "call_2_ts_"+longSig))
		assert.NotEqual(t, a, b)
	})
	t.Run("input request is not mutated", func(t *testing.T) {
		id := "call_1_ts_" + longSig
		req := kiroToolIDRequest(id, id)
		kiroToolIDs(t, req)
		assert.Equal(t, id, *req.Input[1].ChatAssistantMessage.ToolCalls[0].ID)
		assert.Equal(t, id, *req.Input[2].ChatToolMessage.ToolCallID)
	})
}

func BenchmarkToKiroChatRequestToolIDs(b *testing.B) {
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	long := "call_1_ts_" + strings.Repeat("A", 2048)
	for name, id := range map[string]string{"short": "call_1", "gemini_signature": long} {
		req := kiroToolIDRequest(id, id)
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := ToKiroChatRequest(ctx, req, DefaultProfileARN); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
