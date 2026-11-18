package codebuddy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

type dummyTestLogger struct{}

func (dummyTestLogger) Debug(string, ...any)                   {}
func (dummyTestLogger) Info(string, ...any)                    {}
func (dummyTestLogger) Warn(string, ...any)                    {}
func (dummyTestLogger) Error(string, ...any)                   {}
func (dummyTestLogger) Fatal(string, ...any)                   {}
func (dummyTestLogger) SetLevel(schemas.LogLevel)              {}
func (dummyTestLogger) SetOutputType(schemas.LoggerOutputType) {}
func (dummyTestLogger) LogHTTPRequest(schemas.LogLevel, string) schemas.LogEventBuilder {
	return schemas.NoopLogEvent
}

func testLogger() schemas.Logger {
	return dummyTestLogger{}
}

func testContext() *schemas.BifrostContext {
	return schemas.NewBifrostContext(context.Background(), time.Time{})
}

func TestCodeBuddyProvider_Construction(t *testing.T) {
	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: "",
		},
	}
	provider, err := NewCodeBuddyProvider(cfg, testLogger())
	require.NoError(t, err)
	assert.Equal(t, schemas.CodeBuddy, provider.GetProviderKey())
	assert.Equal(t, DefaultBaseURL, provider.networkConfig.BaseURL)
	assert.Equal(t, ChatPath, provider.chatPath)
	assert.Equal(t, AuthRefreshPath, provider.refreshPath)
}

func TestCodeBuddy_Headers(t *testing.T) {
	ctx := testContext()
	ctx.SetValue(schemas.BifrostContextKeyRequestID, "req-12345")
	extra := map[string]schemas.SecretVar{
		"X-Custom-Header": *schemas.NewSecretVar("custom-value"),
	}
	req := &schemas.BifrostChatRequest{
		Model: DefaultModel,
	}

	headers := BuildHeaders(ctx, extra, req, "user-abc-123")
	ua := headers["User-Agent"]
	assert.Equal(t, DefaultUserAgent, ua.GetValue())
	dom := headers["X-Domain"]
	assert.Equal(t, DefaultDomain, dom.GetValue())
	prod := headers["X-Product"]
	assert.Equal(t, DefaultProduct, prod.GetValue())
	purp := headers["X-Agent-Purpose"]
	assert.Equal(t, "conversation", purp.GetValue())
	atyp := headers["X-Agent-Type"]
	assert.Equal(t, "main", atyp.GetValue())
	aint := headers["X-Agent-Intent"]
	assert.Equal(t, "craft", aint.GetValue())
	arun := headers["X-Agent-Runtime"]
	assert.Equal(t, "other", arun.GetValue())
	ide := headers["X-IDE-Type"]
	assert.Equal(t, "CLI", ide.GetValue())
	cbr := headers["x-codebuddy-request"]
	assert.Equal(t, "1", cbr.GetValue())
	uid := headers["X-User-Id"]
	assert.Equal(t, "user-abc-123", uid.GetValue())
	cust := headers["X-Custom-Header"]
	assert.Equal(t, "custom-value", cust.GetValue())
	conv := headers["X-Conversation-ID"]
	assert.NotEmpty(t, conv.GetValue())
	convReq := headers["X-Conversation-Request-ID"]
	assert.NotEmpty(t, convReq.GetValue())
	convMsg := headers["X-Conversation-Message-ID"]
	assert.NotEmpty(t, convMsg.GetValue())
	reqId := headers["X-Request-ID"]
	assert.NotEmpty(t, reqId.GetValue())
	xhr := headers["X-Requested-With"]
	assert.Equal(t, "XMLHttpRequest", xhr.GetValue())
}

func TestCodeBuddy_NormalizeRequest(t *testing.T) {
	t.Run("InjectsDefaultSystemPromptWhenMissing", func(t *testing.T) {
		req := &schemas.BifrostChatRequest{
			Model: DefaultModel,
			Input: []schemas.ChatMessage{
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hello")}},
			},
		}
		normalized := normalizeCodeBuddyRequest(req)
		require.NotNil(t, normalized)
		require.Len(t, normalized.Input, 2)
		assert.Equal(t, schemas.ChatMessageRoleSystem, normalized.Input[0].Role)
		assert.Equal(t, "you are helpfull assistant!", *normalized.Input[0].Content.ContentStr)
		assert.Equal(t, schemas.ChatMessageRoleUser, normalized.Input[1].Role)
		assert.Equal(t, "hello", *normalized.Input[1].Content.ContentStr)
	})

	t.Run("PreservesExistingSystemPrompt", func(t *testing.T) {
		customPrompt := "custom system prompt"
		req := &schemas.BifrostChatRequest{
			Model: DefaultModel,
			Input: []schemas.ChatMessage{
				{Role: schemas.ChatMessageRoleSystem, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr(customPrompt)}},
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hello")}},
			},
		}
		normalized := normalizeCodeBuddyRequest(req)
		require.NotNil(t, normalized)
		require.Len(t, normalized.Input, 2)
		assert.Equal(t, schemas.ChatMessageRoleSystem, normalized.Input[0].Role)
		assert.Equal(t, customPrompt, *normalized.Input[0].Content.ContentStr)
	})

	t.Run("HandlesNilOrEmptyInput", func(t *testing.T) {
		assert.Nil(t, normalizeCodeBuddyRequest(nil))

		req := &schemas.BifrostChatRequest{Model: DefaultModel}
		normalized := normalizeCodeBuddyRequest(req)
		require.NotNil(t, normalized)
		require.Len(t, normalized.Input, 1)
		assert.Equal(t, schemas.ChatMessageRoleSystem, normalized.Input[0].Role)
		assert.Equal(t, "you are helpfull assistant!", *normalized.Input[0].Content.ContentStr)
	})
}

func TestCodeBuddy_ExtractSubAndEmailFromJWT(t *testing.T) {
	// Sample dummy JWT with sub and email
	// payload: {"sub":"883dc005-7020-4df9-afac-f7b5afd8f45f","email":"test@example.com","preferred_username":"test@example.com"}
	// base64 url-encoded payload: eyJzdWIiOiI4ODNkYzAwNS03MDIwLTRkZjktYWZhYy1mN2I1YWZkOGY0NWYiLCJlbWFpbCI6InRlc3RAZXhhbXBsZS5jb20iLCJwcmVmZXJyZWRfdXNlcm5hbWUiOiJ0ZXN0QGV4YW1wbGUuY29tIn0
	token := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiI4ODNkYzAwNS03MDIwLTRkZjktYWZhYy1mN2I1YWZkOGY0NWYiLCJlbWFpbCI6InRlc3RAZXhhbXBsZS5jb20iLCJwcmVmZXJyZWRfdXNlcm5hbWUiOiJ0ZXN0QGV4YW1wbGUuY29tIn0.dummy-sig"

	sub := extractSubFromJWT(token)
	assert.Equal(t, "883dc005-7020-4df9-afac-f7b5afd8f45f", sub)

	email := extractEmailFromJWT(token)
	assert.Equal(t, "test@example.com", email)
}

func TestCodeBuddy_OAuthFlow(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, AuthStatePath):
			assert.Equal(t, "CLI", r.URL.Query().Get("platform"))
			assert.Equal(t, "true", r.Header.Get("x-no-authorization"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "OK",
				"data": map[string]string{
					"state":   "state-xyz-123",
					"authUrl": "https://www.codebuddy.ai/login?platform=CLI&state=state-xyz-123",
				},
			})
		case strings.HasPrefix(r.URL.Path, AuthTokenPath):
			assert.Equal(t, "state-xyz-123", r.URL.Query().Get("state"))
			if r.Header.Get("X-Simulate-Pending") == "1" {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 11217,
					"msg":  "login ing...",
				})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "OK",
				"data": map[string]any{
					"accessToken":  "access-token-new",
					"refreshToken": "refresh-token-new",
					"expiresIn":    3600,
				},
			})
		case strings.HasPrefix(r.URL.Path, AccountPath):
			assert.Equal(t, "Bearer access-token-new", r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "OK",
				"data": map[string]string{
					"uid":      "user-uid-999",
					"nickname": "developer@codebuddy.test",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ctx := context.Background()

	// 1. Start flow
	challenge, bErr := StartOAuthFlow(ctx, nil, server.URL)
	require.Nil(t, bErr)
	require.NotNil(t, challenge)
	assert.Equal(t, "state-xyz-123", challenge.State)
	assert.Contains(t, challenge.AuthURL, "state-xyz-123")

	// 2. Poll flow success
	pollResult, bErr := PollOAuthToken(ctx, nil, "state-xyz-123", server.URL)
	require.Nil(t, bErr)
	require.NotNil(t, pollResult)
	assert.Equal(t, PollStatusSuccess, pollResult.Status)
	assert.Equal(t, "access-token-new", pollResult.AccessToken)
	assert.Equal(t, "refresh-token-new", pollResult.RefreshToken)
	assert.Equal(t, "user-uid-999", pollResult.UserID)
	assert.Equal(t, "developer@codebuddy.test", pollResult.Email)
}

func TestCodeBuddy_ChatCompletion_UnaryAndStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == ChatPath {
			assert.Equal(t, "Bearer static-token-abc", r.Header.Get("Authorization"))
			assert.Equal(t, "CLI", r.Header.Get("X-IDE-Type"))
			assert.Equal(t, "1", r.Header.Get("x-codebuddy-request"))
			assert.NotEmpty(t, r.Header.Get("X-Conversation-Request-ID"))
			assert.NotEmpty(t, r.Header.Get("X-Conversation-Message-ID"))
			assert.NotEmpty(t, r.Header.Get("X-Request-ID"))
			assert.Equal(t, "XMLHttpRequest", r.Header.Get("X-Requested-With"))

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"id\":\"chunk-1\",\"choices\":[{\"delta\":{\"content\":\"Hello from \"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"chunk-2\",\"choices\":[{\"delta\":{\"content\":\"CodeBuddy!\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	provider, err := NewCodeBuddyProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}, testLogger())
	require.NoError(t, err)

	key := schemas.Key{
		ID:    "key-1",
		Value: *schemas.NewSecretVar("static-token-abc"),
	}

	// 1. Test Unary Chat Completion (internally streams and accumulates)
	ctx := testContext()
	req := &schemas.BifrostChatRequest{
		Model: DefaultModel,
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	}
	resp, bErr := provider.ChatCompletion(ctx, key, req)
	require.Nil(t, bErr)
	require.NotNil(t, resp)
	assert.Equal(t, "chunk-1", resp.ID)
	require.NotEmpty(t, resp.Choices)
	assert.Equal(t, "Hello from CodeBuddy!", *resp.Choices[0].Message.Content.ContentStr)

	// 2. Test Streaming Chat Completion
	ctxStream := testContext()
	reqStream := &schemas.BifrostChatRequest{
		Model: DefaultModel,
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	}
	postHookRunner := func(_ *schemas.BifrostContext, result *schemas.BifrostResponse, err *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
		return result, err
	}
	streamChan, bErr := provider.ChatCompletionStream(ctxStream, postHookRunner, nil, key, reqStream)
	require.Nil(t, bErr)
	require.NotNil(t, streamChan)

	var receivedContent []string
	for chunk := range streamChan {
		if chunk != nil && chunk.BifrostChatResponse != nil && len(chunk.BifrostChatResponse.Choices) > 0 {
			if content := chunk.BifrostChatResponse.Choices[0].Delta.Content; content != nil && *content != "" {
				receivedContent = append(receivedContent, *content)
			}
		}
	}
	assert.Equal(t, []string{"Hello from ", "CodeBuddy!"}, receivedContent)
}

func TestCodeBuddy_ListModels(t *testing.T) {
	t.Run("NoKeys_Fallback", func(t *testing.T) {
		provider, err := NewCodeBuddyProvider(&schemas.ProviderConfig{}, testLogger())
		require.NoError(t, err)

		resp, bErr := provider.ListModels(testContext(), nil, &schemas.BifrostListModelsRequest{})
		require.Nil(t, bErr)
		require.NotNil(t, resp)
		assert.NotEmpty(t, resp.Data)
		assert.Equal(t, string(schemas.CodeBuddy)+"/"+DefaultModel, resp.Data[0].ID)
		assert.Equal(t, "codebuddy", *resp.Data[0].OwnedBy)
	})

	t.Run("WithKeys_FetchSuccess", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == ConfigPath {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "Bearer test-api-key", r.Header.Get("Authorization"))
				assert.Equal(t, DefaultUserAgent, r.Header.Get("User-Agent"))
				assert.Equal(t, DefaultDomain, r.Header.Get("X-Domain"))
				assert.Equal(t, DefaultProduct, r.Header.Get("X-Product"))
				assert.Equal(t, "test-user-id", r.Header.Get("X-User-Id"))
				assert.Equal(t, "XMLHttpRequest", r.Header.Get("X-Requested-With"))
				assert.NotEmpty(t, r.Header.Get("X-Request-Id"))

				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"msg":  "OK",
					"data": map[string]any{
						"models": []map[string]any{
							{
								"id":              "deepseek-v4.1-flash",
								"name":            "Deepseek-V4.1-Flash",
								"descriptionEn":   "DeepSeek flagship model",
								"maxAllowedSize":  1000000,
								"maxInputTokens":  1000000,
								"maxOutputTokens": 128000,
								"supportsImages":  true,
								"onlyReasoning":   true,
								"reasoning": map[string]any{
									"defaultEffort":    "high",
									"supportedEfforts": []string{"low", "high", "max"},
								},
								"contextWindow": map[string]any{
									"defaultLength":    300000,
									"supportedLengths": []int{300000, 1000000},
								},
							},
							{
								"id":   "gpt-6-astra",
								"name": "GPT-6-Astra",
							},
						},
					},
				})
				return
			}
			http.NotFound(w, r)
		}))
		defer server.Close()

		provider, err := NewCodeBuddyProvider(&schemas.ProviderConfig{
			NetworkConfig: schemas.NetworkConfig{
				BaseURL: server.URL,
			},
		}, testLogger())
		require.NoError(t, err)

		key := schemas.Key{
			ID:    "key-1",
			Value: *schemas.NewSecretVar("test-api-key"),
			CodeBuddyKeyConfig: &schemas.CodeBuddyKeyConfig{
				UserID: *schemas.NewSecretVar("test-user-id"),
			},
		}

		resp, bErr := provider.ListModels(testContext(), []schemas.Key{key}, &schemas.BifrostListModelsRequest{
			Unfiltered: true,
		})
		require.Nil(t, bErr)
		require.NotNil(t, resp)
		assert.Len(t, resp.Data, 2)

		m0 := resp.Data[0]
		assert.Equal(t, "codebuddy/deepseek-v4.1-flash", m0.ID)
		assert.Equal(t, "Deepseek-V4.1-Flash", *m0.Name)
		assert.Equal(t, "DeepSeek flagship model", *m0.Description)
		assert.Equal(t, 300000, *m0.ContextLength)
		assert.Equal(t, 1000000, *m0.MaxInputTokens)
		assert.Equal(t, 128000, *m0.MaxOutputTokens)
		require.NotNil(t, m0.Reasoning)
		assert.Equal(t, "high", *m0.Reasoning.DefaultEffort)
		assert.Equal(t, []string{"low", "high", "max"}, m0.Reasoning.SupportedEfforts)
		assert.True(t, *m0.Reasoning.Mandatory)
		require.NotNil(t, m0.Architecture)
		assert.Contains(t, m0.Architecture.InputModalities, "image")
	})

	t.Run("WithKeys_UnauthorizedRetry", func(t *testing.T) {
		configAttempts := 0
		refreshAttempts := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case ConfigPath:
				configAttempts++
				if configAttempts == 1 {
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": 401,
						"msg":  "unauthorized",
					})
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"msg":  "OK",
					"data": map[string]any{
						"models": []map[string]any{
							{"id": "deepseek-v4.1-flash", "name": "Deepseek-V4.1-Flash"},
						},
					},
				})
			case AuthRefreshPath:
				refreshAttempts++
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"msg":  "OK",
					"data": map[string]any{
						"accessToken":  "new-valid-token",
						"refreshToken": "new-refresh-token",
						"expiresIn":    3600,
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		provider, err := NewCodeBuddyProvider(&schemas.ProviderConfig{
			NetworkConfig: schemas.NetworkConfig{
				BaseURL: server.URL,
			},
		}, testLogger())
		require.NoError(t, err)

		key := schemas.Key{
			ID: "oauth-key",
			CodeBuddyKeyConfig: &schemas.CodeBuddyKeyConfig{
				AccessToken:  *schemas.NewSecretVar("eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyLTEiLCJleHAiOjI1MzQwMjMwMDc5OX0.dummy"),
				RefreshToken: *schemas.NewSecretVar("valid-refresh-token"),
				UserID:       *schemas.NewSecretVar("user-1"),
			},
		}

		resp, bErr := provider.ListModels(testContext(), []schemas.Key{key}, &schemas.BifrostListModelsRequest{
			Unfiltered: true,
		})
		require.Nil(t, bErr)
		require.NotNil(t, resp)
		assert.Equal(t, 2, configAttempts)
		assert.Equal(t, 2, refreshAttempts)
		assert.Len(t, resp.Data, 1)
		assert.Equal(t, "codebuddy/deepseek-v4.1-flash", resp.Data[0].ID)
	})
}

func TestCodeBuddy_TokenRefreshRotation(t *testing.T) {
	refreshCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == AuthRefreshPath {
			refreshCount++
			assert.Equal(t, "plugin", r.Header.Get("x-auth-refresh-source"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "OK",
				"data": map[string]any{
					"accessToken":  "refreshed-access-token",
					"refreshToken": "rotated-refresh-token",
					"expiresIn":    3600,
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	key := schemas.Key{
		ID: "oauth-key-1",
		CodeBuddyKeyConfig: &schemas.CodeBuddyKeyConfig{
			RefreshToken: *schemas.NewSecretVar("initial-refresh-token"),
			UserID:       *schemas.NewSecretVar("user-1"),
		},
	}

	authVal, uid, isOAuth, bErr := resolveCredentials(testContext(), key, nil, server.URL+AuthRefreshPath, nil)
	require.Nil(t, bErr)
	assert.True(t, isOAuth)
	assert.Equal(t, "Bearer refreshed-access-token", authVal)
	assert.Equal(t, "user-1", uid)
	assert.Equal(t, 1, refreshCount)

	// Second call should hit the in-memory cache and not call the server again
	authVal2, uid2, isOAuth2, bErr2 := resolveCredentials(testContext(), key, nil, server.URL+AuthRefreshPath, nil)
	require.Nil(t, bErr2)
	assert.True(t, isOAuth2)
	assert.Equal(t, "Bearer refreshed-access-token", authVal2)
	assert.Equal(t, "user-1", uid2)
	assert.Equal(t, 1, refreshCount) // Still 1!
}

func TestCodeBuddy_ErrorParsing(t *testing.T) {
	// 1. OpenAI shape error
	resp := &fasthttp.Response{}
	resp.SetStatusCode(http.StatusBadRequest)
	resp.SetBody([]byte(`{"error":{"message":"Invalid model parameter","type":"invalid_request_error","code":"invalid_model"}}`))
	bErr := parseCodeBuddyError(resp)
	require.NotNil(t, bErr)
	assert.Equal(t, "Invalid model parameter", bErr.Error.Message)
	assert.Equal(t, "invalid_request_error", *bErr.Error.Type)

	// 2. Native CodeBuddy shape error
	resp2 := &fasthttp.Response{}
	resp2.SetStatusCode(http.StatusUnauthorized)
	resp2.SetBody([]byte(`{"code":10401,"msg":"token expired or invalid"}`))
	bErr2 := parseCodeBuddyError(resp2)
	require.NotNil(t, bErr2)
	assert.Equal(t, "token expired or invalid", bErr2.Error.Message)
	assert.Equal(t, "10401", *bErr2.Error.Type)
}

func BenchmarkCodeBuddy_BuildHeaders(b *testing.B) {
	ctx := testContext()
	ctx.SetValue(schemas.BifrostContextKeyRequestID, "req-12345")
	extra := map[string]schemas.SecretVar{
		"X-Custom-Header": *schemas.NewSecretVar("custom-value"),
	}
	req := &schemas.BifrostChatRequest{
		Model: DefaultModel,
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = BuildHeaders(ctx, extra, req, "user-abc-123")
	}
}

func BenchmarkCodeBuddy_NormalizeRequest(b *testing.B) {
	req := &schemas.BifrostChatRequest{
		Model: DefaultModel,
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hello")}},
		},
	}

	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = normalizeCodeBuddyRequest(req)
	}
}

func BenchmarkCodeBuddy_AccumulateChatStream(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ch := make(chan *schemas.BifrostStreamChunk, 3)
		ch <- &schemas.BifrostStreamChunk{
			BifrostChatResponse: &schemas.BifrostChatResponse{
				ID: "chunk-1",
				Choices: []schemas.BifrostResponseChoice{
					{
						ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
							Delta: &schemas.ChatStreamResponseChoiceDelta{
								Content: schemas.Ptr("Hello "),
							},
						},
					},
				},
			},
		}
		ch <- &schemas.BifrostStreamChunk{
			BifrostChatResponse: &schemas.BifrostChatResponse{
				Choices: []schemas.BifrostResponseChoice{
					{
						ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
							Delta: &schemas.ChatStreamResponseChoiceDelta{
								Content: schemas.Ptr("world!"),
							},
						},
					},
				},
			},
		}
		close(ch)
		_, _ = accumulateChatStream(ch, DefaultModel)
	}
}

func TestCodeBuddy_UnaryRawCapture(t *testing.T) {
	frame1 := `{"id":"cb-1","model":"deepseek-v4.1-flash","created":1700000000,"choices":[{"index":0,"delta":{"role":"assistant","content":"Hello "}}]}`
	frame2 := `{"id":"cb-1","model":"deepseek-v4.1-flash","created":1700000000,"choices":[{"index":0,"delta":{"content":"world"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", frame1, frame2)
	}))
	defer server.Close()

	provider, err := NewCodeBuddyProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{BaseURL: server.URL},
	}, testLogger())
	require.NoError(t, err)

	key := schemas.Key{Value: *schemas.NewSecretVar("cb-static-key")}

	t.Run("PreservesRawUnderDropFromClient_ChatCompletion", func(t *testing.T) {
		ctx := testContext()
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawRequest, true)
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawResponse, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawRequestFromClient, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawResponseFromClient, true)

		resp, bErr := provider.ChatCompletion(ctx, key, &schemas.BifrostChatRequest{
			Model: "deepseek-v4.1-flash",
			Input: []schemas.ChatMessage{
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
			},
		})
		require.Nil(t, bErr)
		require.NotNil(t, resp)
		assert.Equal(t, "Hello world", *resp.Choices[0].ChatNonStreamResponseChoice.Message.Content.ContentStr)

		require.NotNil(t, resp.ExtraFields.RawRequest)
		_, err := sonic.Marshal(resp.ExtraFields.RawRequest)
		require.NoError(t, err)

		rawRespStr, ok := resp.ExtraFields.RawResponse.(string)
		require.True(t, ok, "multi-frame RawResponse must be string, got %T", resp.ExtraFields.RawResponse)
		assert.Equal(t, frame1+"\n\n"+frame2, rawRespStr)
		_, err = sonic.Marshal(resp.ExtraFields.RawResponse)
		require.NoError(t, err)
	})

	t.Run("PreservesRawUnderDropFromClient_Responses", func(t *testing.T) {
		ctx := testContext()
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawRequest, true)
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawResponse, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawRequestFromClient, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawResponseFromClient, true)

		resp, bErr := provider.Responses(ctx, key, &schemas.BifrostResponsesRequest{
			Model: "deepseek-v4.1-flash",
			Input: []schemas.ResponsesMessage{
				{Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser), Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hi")}},
			},
		})
		require.Nil(t, bErr)
		require.NotNil(t, resp)
		require.NotNil(t, resp.ExtraFields.RawRequest)
		assert.Equal(t, frame1+"\n\n"+frame2, resp.ExtraFields.RawResponse)
	})

	t.Run("DisabledLeavesRawNil", func(t *testing.T) {
		ctx := testContext()
		resp, bErr := provider.ChatCompletion(ctx, key, &schemas.BifrostChatRequest{
			Model: "deepseek-v4.1-flash",
			Input: []schemas.ChatMessage{
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
			},
		})
		require.Nil(t, bErr)
		require.NotNil(t, resp)
		assert.Nil(t, resp.ExtraFields.RawRequest)
		assert.Nil(t, resp.ExtraFields.RawResponse)
	})

	t.Run("PreservesErrorRawUnderDropFromClient", func(t *testing.T) {
		errServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"bad request"}}`))
		}))
		defer errServer.Close()

		errProvider, err := NewCodeBuddyProvider(&schemas.ProviderConfig{
			NetworkConfig: schemas.NetworkConfig{BaseURL: errServer.URL},
		}, testLogger())
		require.NoError(t, err)

		ctx := testContext()
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawRequest, true)
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawResponse, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawRequestFromClient, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawResponseFromClient, true)

		_, bErr := errProvider.ChatCompletion(ctx, key, &schemas.BifrostChatRequest{
			Model: "deepseek-v4.1-flash",
			Input: []schemas.ChatMessage{
				{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
			},
		})
		require.NotNil(t, bErr)
		assert.NotNil(t, bErr.ExtraFields.RawRequest)
		assert.NotNil(t, bErr.ExtraFields.RawResponse)
	})
}
