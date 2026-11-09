package traycer_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/providers/traycer"
	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

func newTestContext() *schemas.BifrostContext {
	return schemas.NewBifrostContext(context.Background(), time.Now().Add(10*time.Second))
}

func TestTraycerDeviceAuthStart(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v3/auth/device/authorize", r.URL.Path)
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		var req map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.Equal(t, "cli", req["client_id"])

		resp := traycer.TraycerDeviceChallenge{
			DeviceCode:              "dev_12345",
			UserCode:                "ABCD-EFGH",
			VerificationURI:         "https://authn.traycer.ai/device",
			VerificationURIComplete: "https://authn.traycer.ai/device?user_code=ABCD-EFGH",
			ExpiresIn:               900,
			Interval:                5,
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	client := &fasthttp.Client{}
	challenge, err := traycer.StartDeviceAuth(context.Background(), client, "cli", "test-host", server.URL)
	require.Nil(t, err)
	require.NotNil(t, challenge)
	assert.Equal(t, "dev_12345", challenge.DeviceCode)
	assert.Equal(t, "ABCD-EFGH", challenge.UserCode)
	assert.Equal(t, 900, challenge.ExpiresIn)
	assert.Equal(t, 5, challenge.Interval)
}

func TestTraycerDeviceAuthPoll(t *testing.T) {
	t.Run("pending", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/v3/auth/device/token", r.URL.Path)
			w.WriteHeader(428) // Precondition Required
		}))
		defer server.Close()

		client := &fasthttp.Client{}
		res, err := traycer.PollDeviceAuth(context.Background(), client, "cli", "dev_123", server.URL)
		require.Nil(t, err)
		require.NotNil(t, res)
		assert.Equal(t, traycer.DevicePollPending, res.Status)
	})

	t.Run("slow_down", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "10")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer server.Close()

		client := &fasthttp.Client{}
		res, err := traycer.PollDeviceAuth(context.Background(), client, "cli", "dev_123", server.URL)
		require.Nil(t, err)
		require.NotNil(t, res)
		assert.Equal(t, traycer.DevicePollSlowDown, res.Status)
		assert.Equal(t, 10, res.RetryAfter)
	})

	t.Run("success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v3/auth/device/token" {
				resp := traycer.TraycerRefreshResponse{
					Token:        "access-token-123",
					RefreshToken: "refresh-token-456",
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			if r.URL.Path == "/api/v3/user" {
				assert.Equal(t, "Bearer access-token-123", r.Header.Get("Authorization"))
				resp := traycer.TraycerUserResponse{
					User: traycer.TraycerUserIdentity{
						ID:    "usr-789",
						Email: "test@example.com",
						Name:  "Test User",
					},
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(resp)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		defer server.Close()

		client := &fasthttp.Client{}
		res, err := traycer.PollDeviceAuth(context.Background(), client, "cli", "dev_123", server.URL)
		require.Nil(t, err)
		require.NotNil(t, res)
		assert.Equal(t, traycer.DevicePollSuccess, res.Status)
		assert.Equal(t, "access-token-123", res.Token)
		assert.Equal(t, "refresh-token-456", res.RefreshToken)
		require.NotNil(t, res.User)
		assert.Equal(t, "usr-789", res.User.ID)
		assert.Equal(t, "test@example.com", res.User.Email)
	})
}

func TestTraycerRefreshAccessToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v3/auth/refresh", r.URL.Path)
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, "old-refresh-token", body["refreshToken"])

		resp := traycer.TraycerRefreshResponse{
			Token:        "new-access-token",
			RefreshToken: "new-refresh-token",
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	client := &fasthttp.Client{}
	access, refresh, err := traycer.RefreshAccessToken(context.Background(), client, "old-refresh-token", "old-access", server.URL)
	require.Nil(t, err)
	assert.Equal(t, "new-access-token", access)
	assert.Equal(t, "new-refresh-token", refresh)
}

func TestTraycerListModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/traycer/models", r.URL.Path)
		assert.Equal(t, "Bearer test-jwt-token", r.Header.Get("Authorization"))
		assert.Equal(t, "PERSONAL", r.Header.Get("x-traycer-account-context"))

		models := []traycer.TraycerModelInfo{
			{
				ID:              "gemini-4-argon",
				Name:            "Gemini 4 Argon",
				Provider:        "gemini",
				UpstreamModelID: "gemini-4-argon",
				ContextWindow:   1050000,
				MaxOutputTokens: 65536,
				SupportsImages:  true,
			},
			{
				ID:              "gpt-6-astra",
				Name:            "GPT-6 Astra",
				Provider:        "openai",
				UpstreamModelID: "gpt-6-astra",
				ContextWindow:   1050000,
				MaxOutputTokens: 128000,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(models)
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	p, err := traycer.NewTraycerProvider(cfg, nil)
	require.NoError(t, err)

	ctx := newTestContext()
	key := schemas.Key{
		Value:  *schemas.NewSecretVar("test-jwt-token"),
		Models: schemas.WhiteList{"*"},
	}

	resp, bErr := p.ListModels(ctx, []schemas.Key{key}, &schemas.BifrostListModelsRequest{Provider: schemas.Traycer})
	require.Nil(t, bErr)
	require.NotNil(t, resp)
	assert.Len(t, resp.Data, 2)
	assert.Equal(t, "gemini-4-argon", resp.Data[0].ID)
	assert.Equal(t, "Gemini 4 Argon", *resp.Data[0].Name)
	assert.Equal(t, "gpt-6-astra", resp.Data[1].ID)
}

func TestTraycerChatCompletionGemini(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/inference/gemini/models/gemini-4-argon:generateContent", r.URL.Path)
		assert.Equal(t, "Bearer test-jwt-token", r.Header.Get("Authorization"))
		assert.NotEmpty(t, r.Header.Get("x-traycer-message-id"))

		resp := map[string]interface{}{
			"candidates": []map[string]interface{}{
				{
					"content": map[string]interface{}{
						"role": "model",
						"parts": []map[string]interface{}{
							{"text": "Hello from Gemini 4 Argon!"},
						},
					},
					"finishReason": "STOP",
					"index":        0,
				},
			},
			"usageMetadata": map[string]interface{}{
				"promptTokenCount":     10,
				"candidatesTokenCount": 6,
				"totalTokenCount":      16,
			},
			"modelVersion": "gemini-4-argon",
			"responseId":   "resp-12345",
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	p, err := traycer.NewTraycerProvider(cfg, nil)
	require.NoError(t, err)

	ctx := newTestContext()
	key := schemas.Key{
		Value: *schemas.NewSecretVar("test-jwt-token"),
	}

	req := &schemas.BifrostChatRequest{
		Provider: schemas.Traycer,
		Model:    "gemini-4-argon",
		Input: []schemas.ChatMessage{
			{
				Role: "user",
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("Hello!"),
				},
			},
		},
	}

	resp, bErr := p.ChatCompletion(ctx, key, req)
	require.Nil(t, bErr)
	require.NotNil(t, resp)
	assert.Equal(t, "gemini-4-argon", resp.Model)
	require.NotEmpty(t, resp.Choices)
	require.NotNil(t, resp.Choices[0].Message.Content)
	require.NotNil(t, resp.Choices[0].Message.Content.ContentStr)
	assert.Equal(t, "Hello from Gemini 4 Argon!", *resp.Choices[0].Message.Content.ContentStr)
}

func TestTraycerChatCompletionOpenAI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/inference/openai/chat/completions", r.URL.Path)
		assert.Equal(t, "Bearer test-jwt-token", r.Header.Get("Authorization"))

		resp := map[string]interface{}{
			"id":      "chatcmpl-astra-123",
			"object":  "chat.completion",
			"created": 1794133400,
			"model":   "gpt-6-astra",
			"choices": []map[string]interface{}{
				{
					"index": 0,
					"message": map[string]interface{}{
						"role":    "assistant",
						"content": "Hello from GPT-6 Astra!",
					},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]interface{}{
				"prompt_tokens":     15,
				"completion_tokens": 6,
				"total_tokens":      21,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	p, err := traycer.NewTraycerProvider(cfg, nil)
	require.NoError(t, err)

	ctx := newTestContext()
	key := schemas.Key{
		Value: *schemas.NewSecretVar("test-jwt-token"),
	}

	req := &schemas.BifrostChatRequest{
		Provider: schemas.Traycer,
		Model:    "gpt-6-astra",
		Input: []schemas.ChatMessage{
			{
				Role: "user",
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("Hello GPT!"),
				},
			},
		},
	}

	resp, bErr := p.ChatCompletion(ctx, key, req)
	require.Nil(t, bErr)
	require.NotNil(t, resp)
	assert.Equal(t, "gpt-6-astra", resp.Model)
	require.NotEmpty(t, resp.Choices)
	require.NotNil(t, resp.Choices[0].Message.Content)
	require.NotNil(t, resp.Choices[0].Message.Content.ContentStr)
	assert.Equal(t, "Hello from GPT-6 Astra!", *resp.Choices[0].Message.Content.ContentStr)
}

func TestTraycerDynamicHeaders(t *testing.T) {
	testCases := []struct {
		name          string
		prompt        string
		contentBlocks []schemas.ChatContentBlock
		expectedB64   string
	}{
		{
			name:        "Flow 97 prompt 'hello'",
			prompt:      "hello",
			expectedB64: "aGVsbG8=",
		},
		{
			name:        "Flow 293 prompt 'hello, you are gemini argon?'",
			prompt:      "hello, you are gemini argon?",
			expectedB64: "aGVsbG8sIHlvdSBhcmUgZ2VtaW5pIGFyZ29uPw==",
		},
		{
			name: "Multiblock content",
			contentBlocks: []schemas.ChatContentBlock{
				{
					Type: schemas.ChatContentBlockTypeText,
					Text: schemas.Ptr("Hello from "),
				},
				{
					Type: schemas.ChatContentBlockTypeText,
					Text: schemas.Ptr("multiple blocks"),
				},
			},
			expectedB64: "SGVsbG8gZnJvbSBtdWx0aXBsZSBibG9ja3M=",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var receivedMsgID string
			var receivedUserQuery string
			var receivedAccountContext string

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				receivedMsgID = r.Header.Get("x-traycer-message-id")
				receivedUserQuery = r.Header.Get("x-traycer-user-query")
				receivedAccountContext = r.Header.Get("x-traycer-account-context")

				resp := map[string]interface{}{
					"candidates": []map[string]interface{}{
						{
							"content": map[string]interface{}{
								"role":  "model",
								"parts": []map[string]interface{}{{"text": "OK"}},
							},
						},
					},
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(resp)
			}))
			defer server.Close()

			cfg := &schemas.ProviderConfig{
				NetworkConfig: schemas.NetworkConfig{
					BaseURL: server.URL,
				},
			}
			p, err := traycer.NewTraycerProvider(cfg, nil)
			require.NoError(t, err)

			var content schemas.ChatMessageContent
			if tc.prompt != "" {
				content.ContentStr = &tc.prompt
			} else {
				content.ContentBlocks = tc.contentBlocks
			}

			req := &schemas.BifrostChatRequest{
				Provider: schemas.Traycer,
				Model:    "gemini-4-argon",
				Input: []schemas.ChatMessage{
					{
						Role:    schemas.ChatMessageRoleUser,
						Content: &content,
					},
				},
			}

			key := schemas.Key{
				Value: *schemas.NewSecretVar("test-jwt"),
			}

			_, bErr := p.ChatCompletion(newTestContext(), key, req)
			require.Nil(t, bErr)

			// 1. Verify x-traycer-user-query matches expected base64
			assert.Equal(t, tc.expectedB64, receivedUserQuery, "x-traycer-user-query must be dynamically base64-encoded")

			// 2. Verify x-traycer-message-id format: msg_<32 hex chars>
			assert.True(t, len(receivedMsgID) == 36, "x-traycer-message-id should have length 36 (msg_ + 32 hex chars)")
			assert.Equal(t, "msg_", receivedMsgID[:4])

			// 3. Verify x-traycer-account-context default
			assert.Equal(t, "PERSONAL", receivedAccountContext)
		})
	}
}

func TestTraycerChatCompletionStreamGemini(t *testing.T) {
	var receivedMsgID string
	var receivedUserQuery string
	var receivedAccountContext string
	var receivedPath string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedPath = r.URL.Path + "?" + r.URL.RawQuery
		receivedMsgID = r.Header.Get("x-traycer-message-id")
		receivedUserQuery = r.Header.Get("x-traycer-user-query")
		receivedAccountContext = r.Header.Get("x-traycer-account-context")

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"candidates\": [{\"content\": {\"parts\": [{\"text\": \"chunk1\"}], \"role\": \"model\"}, \"index\": 0}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"candidates\": [{\"content\": {\"parts\": [{\"text\": \"chunk2\"}], \"role\": \"model\"}, \"index\": 0}], \"usageMetadata\": {\"promptTokenCount\": 5, \"candidatesTokenCount\": 2, \"totalTokenCount\": 7}}\n\n"))
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	p, err := traycer.NewTraycerProvider(cfg, nil)
	require.NoError(t, err)

	req := &schemas.BifrostChatRequest{
		Provider: schemas.Traycer,
		Model:    "gemini-4-argon",
		Input: []schemas.ChatMessage{
			{
				Role: schemas.ChatMessageRoleUser,
				Content: &schemas.ChatMessageContent{
					ContentStr: schemas.Ptr("hello, you are gemini argon?"),
				},
			},
		},
	}

	key := schemas.Key{
		Value: *schemas.NewSecretVar("test-jwt"),
	}

	noopPostHook := func(ctx *schemas.BifrostContext, res *schemas.BifrostResponse, err *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
		return res, err
	}

	streamChan, bErr := p.ChatCompletionStream(newTestContext(), noopPostHook, func(context.Context) {}, key, req)
	require.Nil(t, bErr)
	require.NotNil(t, streamChan)

	var chunks []*schemas.BifrostStreamChunk
	for chunk := range streamChan {
		chunks = append(chunks, chunk)
	}
	assert.NotEmpty(t, chunks)

	// Verify exact match with MITM flow 293
	assert.Equal(t, "/inference/gemini/models/gemini-4-argon:streamGenerateContent?alt=sse", receivedPath)
	assert.Equal(t, "aGVsbG8sIHlvdSBhcmUgZ2VtaW5pIGFyZ29uPw==", receivedUserQuery)
	assert.True(t, len(receivedMsgID) == 36)
	assert.Equal(t, "msg_", receivedMsgID[:4])
	assert.Equal(t, "PERSONAL", receivedAccountContext)
}

func makeTestJWT(exp time.Time) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(map[string]int64{"exp": exp.Unix()})
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	return header + "." + payload + ".sig"
}

func TestTraycerRefreshTokenRotationAndPersistence(t *testing.T) {
	token1 := makeTestJWT(time.Now().Add(30 * time.Second)) // within 60s refresh margin so next call refreshes again
	token2 := makeTestJWT(time.Now().Add(30 * time.Second))
	token3 := makeTestJWT(time.Now().Add(2 * time.Hour))

	refreshCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/auth/refresh":
			refreshCalls++
			var body map[string]string
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			w.Header().Set("Content-Type", "application/json")
			switch refreshCalls {
			case 1:
				if body["refreshToken"] != "refresh-1" {
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "expected refresh-1"})
					return
				}
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(traycer.TraycerRefreshResponse{
					Token:        token1,
					RefreshToken: "refresh-2",
				})
			case 2:
				if body["refreshToken"] != "refresh-2" {
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "reused old refresh token: " + body["refreshToken"]})
					return
				}
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(traycer.TraycerRefreshResponse{
					Token:        token2,
					RefreshToken: "refresh-3",
				})
			case 3:
				if body["refreshToken"] != "refresh-3" {
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": "Refresh token has already been used: " + body["refreshToken"]})
					return
				}
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(traycer.TraycerRefreshResponse{
					Token:        token3,
					RefreshToken: "refresh-4",
				})
			default:
				w.WriteHeader(http.StatusInternalServerError)
			}
		case "/inference/gemini/models/gemini-4-argon:generateContent":
			auth := r.Header.Get("Authorization")
			if auth != "Bearer "+token1 && auth != "Bearer "+token2 && auth != "Bearer "+token3 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"statusCode":401,"error":"Unauthorized"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"OK"}]},"finishReason":"STOP"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	t.Setenv("TRAYCER_AUTHN_BASE_URL", server.URL)

	updateCh := make(chan schemas.KeyCredentialUpdate, 4)
	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
		KeyCredentialUpdater: func(_ context.Context, provider schemas.ModelProvider, keyID string, updates schemas.KeyCredentialUpdate) error {
			if provider == schemas.Traycer && keyID == "key-rot-1" {
				updateCh <- updates
			}
			return nil
		},
	}
	p, err := traycer.NewTraycerProvider(cfg, nil)
	require.NoError(t, err)

	expiredInitToken := makeTestJWT(time.Now().Add(-1 * time.Hour))
	key := schemas.Key{
		ID:    "key-rot-1",
		Value: *schemas.NewSecretVar(expiredInitToken),
		TraycerKeyConfig: &schemas.TraycerKeyConfig{
			AccessToken:  *schemas.NewSecretVar(expiredInitToken),
			RefreshToken: *schemas.NewSecretVar("refresh-1"),
		},
	}
	req := &schemas.BifrostChatRequest{
		Provider: schemas.Traycer,
		Model:    "gemini-4-argon",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	}

	// First call: refreshes refresh-1 -> refresh-2 (token1 has <60s left so it is immediately due for refresh on next call)
	resp1, bErr1 := p.ChatCompletion(newTestContext(), key, req)
	require.Nil(t, bErr1)
	require.NotNil(t, resp1)

	select {
	case upd := <-updateCh:
		assert.Equal(t, "refresh-2", upd.RefreshToken)
		assert.Equal(t, token1, upd.AccessToken)
	case <-time.After(2 * time.Second):
		t.Fatal("expected KeyCredentialUpdater to be called with rotated refresh token")
	}

	// Second call: must use rotated refresh-2 -> refresh-3
	resp2, bErr2 := p.ChatCompletion(newTestContext(), key, req)
	require.Nil(t, bErr2)
	require.NotNil(t, resp2)
	assert.Equal(t, 2, refreshCalls)

	// Third call: simulate lagging in-memory key still holding intermediate refresh-2 while rotatedRefresh is refresh-3
	laggingKey := key
	laggingCfg := *key.TraycerKeyConfig
	laggingCfg.RefreshToken = *schemas.NewSecretVar("refresh-2")
	laggingKey.TraycerKeyConfig = &laggingCfg

	resp3, bErr3 := p.ChatCompletion(newTestContext(), laggingKey, req)
	require.Nil(t, bErr3)
	require.NotNil(t, resp3)
	assert.Equal(t, 3, refreshCalls)
}

func TestTraycerRefreshFailureDoesNotFallbackToExpiredToken(t *testing.T) {
	inferenceCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/auth/refresh":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","message":"refresh token expired"}`))
		case "/inference/gemini/models/gemini-4-argon:generateContent":
			inferenceCalled = true
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"statusCode":401,"error":"Unauthorized"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	t.Setenv("TRAYCER_AUTHN_BASE_URL", server.URL)

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
		SendBackRawRequest:  true,
		SendBackRawResponse: true,
	}
	p, err := traycer.NewTraycerProvider(cfg, nil)
	require.NoError(t, err)

	expiredToken := makeTestJWT(time.Now().Add(-2 * time.Hour))
	key := schemas.Key{
		ID:    "key-expired-1",
		Value: *schemas.NewSecretVar(expiredToken),
		TraycerKeyConfig: &schemas.TraycerKeyConfig{
			AccessToken:  *schemas.NewSecretVar(expiredToken),
			RefreshToken: *schemas.NewSecretVar("dead-refresh-token"),
		},
	}
	req := &schemas.BifrostChatRequest{
		Provider: schemas.Traycer,
		Model:    "gemini-4-argon",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hello")}},
		},
	}

	_, bErr := p.ChatCompletion(newTestContext(), key, req)
	require.NotNil(t, bErr)
	assert.False(t, inferenceCalled, "must not send expired initial token to inference endpoint when refresh fails")
	assert.NotNil(t, bErr.ExtraFields.RawRequest, "error should include raw request")
	assert.NotNil(t, bErr.ExtraFields.RawResponse, "error should include raw response")
}

func TestTraycer401InvalidateAndRetry(t *testing.T) {
	initialToken := makeTestJWT(time.Now().Add(1 * time.Hour))
	freshToken := makeTestJWT(time.Now().Add(2 * time.Hour))

	inferenceCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/auth/refresh":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(traycer.TraycerRefreshResponse{
				Token:        freshToken,
				RefreshToken: "rotated-refresh",
			})
		case "/inference/gemini/models/gemini-4-argon:generateContent":
			inferenceCalls++
			if r.Header.Get("Authorization") != "Bearer "+freshToken {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"statusCode":401,"error":"Unauthorized","code":"UNAUTHORIZED"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"recovered"}]},"finishReason":"STOP"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	t.Setenv("TRAYCER_AUTHN_BASE_URL", server.URL)

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
	}
	p, err := traycer.NewTraycerProvider(cfg, nil)
	require.NoError(t, err)

	key := schemas.Key{
		ID:    "key-401-retry",
		Value: *schemas.NewSecretVar(initialToken),
		TraycerKeyConfig: &schemas.TraycerKeyConfig{
			AccessToken:  *schemas.NewSecretVar(initialToken),
			RefreshToken: *schemas.NewSecretVar("valid-refresh"),
		},
	}
	req := &schemas.BifrostChatRequest{
		Provider: schemas.Traycer,
		Model:    "gemini-4-argon",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hello")}},
		},
	}

	resp, bErr := p.ChatCompletion(newTestContext(), key, req)
	require.Nil(t, bErr)
	require.NotNil(t, resp)
	assert.Equal(t, 2, inferenceCalls)
}

func TestTraycerGeminiErrorIncludesRawRequestAndRawResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid argument"}}`))
	}))
	defer server.Close()

	cfg := &schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: server.URL,
		},
		SendBackRawRequest:  true,
		SendBackRawResponse: true,
	}
	p, err := traycer.NewTraycerProvider(cfg, nil)
	require.NoError(t, err)

	key := schemas.Key{
		Value: *schemas.NewSecretVar("test-jwt-token"),
	}
	req := &schemas.BifrostChatRequest{
		Provider: schemas.Traycer,
		Model:    "gemini-4-argon",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hello")}},
		},
	}

	_, bErr := p.ChatCompletion(newTestContext(), key, req)
	require.NotNil(t, bErr)
	assert.NotNil(t, bErr.ExtraFields.RawRequest, "RawRequest should be populated on Gemini error")
	assert.NotNil(t, bErr.ExtraFields.RawResponse, "RawResponse should be populated on Gemini error")
}
