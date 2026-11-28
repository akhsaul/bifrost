package antigravity

import (
	"compress/gzip"
	"crypto/tls"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/valyala/fasthttp"
)

func TestAntigravityTLSConfig(t *testing.T) {
	cfg := BuildAntigravityTLSConfig(schemas.NetworkConfig{}, nil, nil)
	require.NotNil(t, cfg)

	assert.Equal(t, uint16(tls.VersionTLS12), cfg.MinVersion)
	assert.Equal(t, uint16(tls.VersionTLS13), cfg.MaxVersion)
	assert.Equal(t, AgyCipherSuites, cfg.CipherSuites)
	assert.Equal(t, AgyCurvePreferences, cfg.CurvePreferences)
	assert.Equal(t, []string{"http/1.1"}, cfg.NextProtos)
	assert.NotNil(t, cfg.ClientSessionCache)
	assert.False(t, cfg.SessionTicketsDisabled)
}

func TestInjectAntigravityProject(t *testing.T) {
	t.Run("empty body", func(t *testing.T) {
		assert.Empty(t, injectAntigravityProject(nil, "my-proj"))
	})

	t.Run("empty project", func(t *testing.T) {
		body := []byte(`{"project":"old-proj"}`)
		assert.Equal(t, body, injectAntigravityProject(body, ""))
	})

	t.Run("no project in body", func(t *testing.T) {
		body := []byte(`{"model":"gemini-3.8-flash-low"}`)
		assert.Equal(t, body, injectAntigravityProject(body, "my-proj"))
	})

	t.Run("replace existing project", func(t *testing.T) {
		body := []byte(`{"project":"old-project-123","model":"gemini-3.8-flash-low"}`)
		res := injectAntigravityProject(body, "projects/new-project-456")
		assert.Equal(t, "projects/new-project-456", gjson.GetBytes(res, "project").String())
		assert.Equal(t, "gemini-3.8-flash-low", gjson.GetBytes(res, "model").String())
	})
}

func TestExtractAntigravityPassthroughUsage(t *testing.T) {
	t.Run("nested response envelope with caching", func(t *testing.T) {
		payload := []byte(`{
			"response": {
				"candidates": [{"content": {"parts": [{"text": "Hello world"}]}}],
				"usageMetadata": {
					"promptTokenCount": 4080,
					"candidatesTokenCount": 5,
					"totalTokenCount": 4085,
					"cachedContentTokenCount": 4080
				}
			}
		}`)

		assert.True(t, HasAntigravityPassthroughUsage(payload))
		usage := ExtractAntigravityPassthroughUsage("/v1internal:streamGenerateContent", nil, payload)
		require.NotNil(t, usage)
		require.NotNil(t, usage.LLMUsage)
		assert.Equal(t, 4080, usage.LLMUsage.PromptTokens)
		assert.Equal(t, 5, usage.LLMUsage.CompletionTokens)
		assert.Equal(t, 4085, usage.LLMUsage.TotalTokens)
		require.NotNil(t, usage.LLMUsage.PromptTokensDetails)
		assert.Equal(t, 4080, usage.LLMUsage.PromptTokensDetails.CachedReadTokens)
	})

	t.Run("top level usageMetadata without caching", func(t *testing.T) {
		payload := []byte(`{
			"candidates": [{"content": {"parts": [{"text": "OK"}]}}],
			"usageMetadata": {
				"promptTokenCount": 150,
				"candidatesTokenCount": 20,
				"totalTokenCount": 170
			}
		}`)

		assert.True(t, HasAntigravityPassthroughUsage(payload))
		usage := ExtractAntigravityPassthroughUsage("/v1internal:generateContent", nil, payload)
		require.NotNil(t, usage)
		require.NotNil(t, usage.LLMUsage)
		assert.Equal(t, 150, usage.LLMUsage.PromptTokens)
		assert.Equal(t, 20, usage.LLMUsage.CompletionTokens)
		assert.Equal(t, 170, usage.LLMUsage.TotalTokens)
		assert.Nil(t, usage.LLMUsage.PromptTokensDetails)
	})

	t.Run("no usageMetadata", func(t *testing.T) {
		payload := []byte(`{"cloudaicompanionProject":"projects/123"}`)
		assert.False(t, HasAntigravityPassthroughUsage(payload))
		assert.Nil(t, ExtractAntigravityPassthroughUsage("/v1internal:loadCodeAssist", nil, payload))
	})
}

func TestAntigravityPassthrough_Execution(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer test-access-token", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("X-Request-Id"))

		if r.URL.Path == "/v1internal:loadCodeAssist" {
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, "antigravity/test", r.Header.Get("User-Agent"))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"cloudaicompanionProject":"projects/p-12345"}`))
			return
		}

		if r.URL.Path == "/v1internal:streamGenerateContent" {
			assert.Equal(t, "gzip", r.Header.Get("Accept-Encoding"))
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Content-Encoding", "gzip")
			w.WriteHeader(http.StatusOK)
			gz := gzip.NewWriter(w)
			_, _ = fmt.Fprintf(gz, "data: %s\n\n", `{"response":{"candidates":[{"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":1,"totalTokenCount":21,"cachedContentTokenCount":15}}}`)
			_ = gz.Close()
			return
		}

		http.NotFound(w, r)
	}))
	defer ts.Close()

	provider, err := NewAntigravityProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL: ts.URL,
		},
	}, nil)
	require.NoError(t, err)

	ctx := schemas.NewBifrostContext(nil, time.Now().Add(10*time.Second))
	testKey := schemas.Key{
		ID:     "test-key-id",
		Value:  *schemas.NewSecretVar("test-key-val"),
		Models: []string{"gemini-3.8-flash-low"},
		AntigravityKeyConfig: &schemas.AntigravityKeyConfig{
			AccessToken: schemas.NewSecretVar("test-access-token"),
			ProjectID:   schemas.NewSecretVar("projects/p-12345"),
		},
	}

	// 1. Test Unary Passthrough (loadCodeAssist)
	t.Run("unary passthrough", func(t *testing.T) {
		resp, bErr := provider.Passthrough(ctx, testKey, &schemas.BifrostPassthroughRequest{
			Method: http.MethodPost,
			Path:   "/v1internal:loadCodeAssist",
			SafeHeaders: map[string]string{
				"content-type":  "application/json",
				"user-agent":    "antigravity/test",
				"authorization": "Bearer caller-token",
			},
			Body: []byte(`{"metadata":{"ideType":"GEMINI"}}`),
		})
		require.Nil(t, bErr)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Contains(t, string(resp.Body), "projects/p-12345")
	})

	// 2. Test Streaming Passthrough with Accept-Encoding: gzip (streamGenerateContent)
	t.Run("streaming passthrough with gzip", func(t *testing.T) {
		noHooks := func(_ *schemas.BifrostContext, result *schemas.BifrostResponse, err *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
			return result, err
		}
		ch, bErr := provider.PassthroughStream(ctx, noHooks, nil, testKey, &schemas.BifrostPassthroughRequest{
			Method:   http.MethodPost,
			Path:     "/v1internal:streamGenerateContent",
			RawQuery: "alt=sse",
			SafeHeaders: map[string]string{
				"accept-encoding": "gzip",
				"content-type":    "application/json",
				"user-agent":      "antigravity/test",
			},
			Body: []byte(`{"model":"gemini-3.8-flash-low","project":"projects/p-12345"}`),
		})
		require.Nil(t, bErr)
		require.NotNil(t, ch)

		var chunks []*schemas.BifrostStreamChunk
		for chunk := range ch {
			chunks = append(chunks, chunk)
		}
		require.NotEmpty(t, chunks)
		// Last chunk should contain raw request and parsed usage (including cached read tokens) from gzip stream
		finalChunk := chunks[len(chunks)-1]
		require.NotNil(t, finalChunk.PassthroughUsage)
		assert.Equal(t, 20, finalChunk.PassthroughUsage.LLMUsage.PromptTokens)
		require.NotNil(t, finalChunk.PassthroughUsage.LLMUsage.PromptTokensDetails)
		assert.Equal(t, 15, finalChunk.PassthroughUsage.LLMUsage.PromptTokensDetails.CachedReadTokens)
	})
}

func TestAntigravityPassthrough_ErrorSurfacingAndCallerAuth(t *testing.T) {
	errorStatuses := []struct {
		name           string
		status         int
		body           string
		wantType       string
		wantAllowFback *bool
	}{
		{
			name:     "401 unauthenticated allows fallback",
			status:   http.StatusUnauthorized,
			body:     `{"error":{"code":401,"message":"Invalid token","status":"UNAUTHENTICATED"}}`,
			wantType: "UNAUTHENTICATED",
		},
		{
			name:     "403 permission denied allows fallback",
			status:   http.StatusForbidden,
			body:     `{"error":{"code":403,"message":"Forbidden","status":"PERMISSION_DENIED"}}`,
			wantType: "PERMISSION_DENIED",
		},
		{
			name:           "429 rate limit",
			status:         http.StatusTooManyRequests,
			body:           `{"error":{"code":429,"message":"Quota exhausted","status":"RESOURCE_EXHAUSTED"}}`,
			wantType:       "RESOURCE_EXHAUSTED",
			wantAllowFback: schemas.Ptr(true),
		},
		{
			name:           "500 api error",
			status:         http.StatusInternalServerError,
			body:           `{"error":{"code":500,"message":"Internal error","status":"INTERNAL"}}`,
			wantType:       "INTERNAL",
			wantAllowFback: schemas.Ptr(true),
		},
	}

	for _, tc := range errorStatuses {
		t.Run("unary_"+tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "12")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer ts.Close()

			provider, err := NewAntigravityProvider(&schemas.ProviderConfig{
				NetworkConfig: schemas.NetworkConfig{BaseURL: ts.URL},
			}, nil)
			require.NoError(t, err)

			ctx := schemas.NewBifrostContext(nil, time.Now().Add(5*time.Second))
			key := schemas.Key{
				ID: "k1",
				AntigravityKeyConfig: &schemas.AntigravityKeyConfig{
					AccessToken: schemas.NewSecretVar("tok"),
					ProjectID:   schemas.NewSecretVar("proj"),
				},
			}
			resp, bErr := provider.Passthrough(ctx, key, &schemas.BifrostPassthroughRequest{
				Method: http.MethodPost,
				Path:   "/v1internal:generateContent",
				Model:  "gemini-3-flash",
				Body:   []byte(`{"model":"gemini-3-flash"}`),
			})
			assert.Nil(t, resp)
			require.NotNil(t, bErr)
			require.NotNil(t, bErr.StatusCode)
			assert.Equal(t, tc.status, *bErr.StatusCode)
			assert.Equal(t, schemas.PassthroughRequest, bErr.ExtraFields.RequestType)
			assert.JSONEq(t, tc.body, string(bErr.ExtraFields.NativeErrorResponse))
			require.NotNil(t, bErr.Error.Type)
			assert.Equal(t, tc.wantType, *bErr.Error.Type)
			assert.Equal(t, tc.wantAllowFback, bErr.AllowFallbacks)
		})

		t.Run("stream_gzip_"+tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Encoding", "gzip")
				w.WriteHeader(tc.status)
				gz := gzip.NewWriter(w)
				_, _ = gz.Write([]byte(tc.body))
				_ = gz.Close()
			}))
			defer ts.Close()

			provider, err := NewAntigravityProvider(&schemas.ProviderConfig{
				NetworkConfig: schemas.NetworkConfig{BaseURL: ts.URL},
			}, nil)
			require.NoError(t, err)

			ctx := schemas.NewBifrostContext(nil, time.Now().Add(5*time.Second))
			key := schemas.Key{
				ID: "k1",
				AntigravityKeyConfig: &schemas.AntigravityKeyConfig{
					AccessToken: schemas.NewSecretVar("tok"),
					ProjectID:   schemas.NewSecretVar("proj"),
				},
			}
			noHooks := func(_ *schemas.BifrostContext, res *schemas.BifrostResponse, e *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
				return res, e
			}
			ch, bErr := provider.PassthroughStream(ctx, noHooks, nil, key, &schemas.BifrostPassthroughRequest{
				Method: http.MethodPost,
				Path:   "/v1internal:streamGenerateContent",
				Model:  "gemini-3-flash",
				Body:   []byte(`{"model":"gemini-3-flash"}`),
			})
			assert.Nil(t, ch)
			require.NotNil(t, bErr)
			require.NotNil(t, bErr.StatusCode)
			assert.Equal(t, tc.status, *bErr.StatusCode)
			assert.Equal(t, schemas.PassthroughStreamRequest, bErr.ExtraFields.RequestType)
			assert.JSONEq(t, tc.body, string(bErr.ExtraFields.NativeErrorResponse))
		})
	}

	t.Run("skip_key_selection_requires_https_and_caller_auth", func(t *testing.T) {
		httpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer httpTS.Close()

		httpProvider, err := NewAntigravityProvider(&schemas.ProviderConfig{
			NetworkConfig: schemas.NetworkConfig{BaseURL: httpTS.URL},
		}, nil)
		require.NoError(t, err)

		ctx := schemas.NewBifrostContext(nil, time.Now().Add(5*time.Second))
		ctx.SetValue(schemas.BifrostContextKeySkipKeySelection, true)

		// Missing caller authorization -> 401
		_, bErr := httpProvider.Passthrough(ctx, schemas.Key{}, &schemas.BifrostPassthroughRequest{
			Method: http.MethodPost,
			Path:   "/v1internal:loadCodeAssist",
			Body:   []byte(`{}`),
		})
		require.NotNil(t, bErr)
		require.NotNil(t, bErr.StatusCode)
		assert.Equal(t, http.StatusUnauthorized, *bErr.StatusCode)

		// Non-HTTPS BaseURL with caller authorization -> 401
		_, bErr = httpProvider.Passthrough(ctx, schemas.Key{}, &schemas.BifrostPassthroughRequest{
			Method:      http.MethodPost,
			Path:        "/v1internal:loadCodeAssist",
			SafeHeaders: map[string]string{"authorization": "Bearer caller-oauth"},
			Body:        []byte(`{}`),
		})
		require.NotNil(t, bErr)
		require.NotNil(t, bErr.StatusCode)
		assert.Equal(t, http.StatusUnauthorized, *bErr.StatusCode)

		// HTTPS BaseURL forwards caller Authorization untouched without injecting project
		var gotAuth, gotBody string
		httpsTS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			buf := make([]byte, r.ContentLength)
			_, _ = r.Body.Read(buf)
			gotBody = string(buf)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"cloudaicompanionProject":"projects/caller"}`))
		}))
		defer httpsTS.Close()

		httpsProvider, err := NewAntigravityProvider(&schemas.ProviderConfig{
			NetworkConfig: schemas.NetworkConfig{
				BaseURL:            httpsTS.URL,
				InsecureSkipVerify: true,
			},
		}, nil)
		require.NoError(t, err)

		resp, bErr := httpsProvider.Passthrough(ctx, schemas.Key{}, &schemas.BifrostPassthroughRequest{
			Method:      http.MethodPost,
			Path:        "/v1internal:loadCodeAssist",
			SafeHeaders: map[string]string{"authorization": "Bearer caller-oauth"},
			Body:        []byte(`{"project":"caller-proj"}`),
		})
		require.Nil(t, bErr)
		require.NotNil(t, resp)
		assert.Equal(t, "Bearer caller-oauth", gotAuth)
		assert.Contains(t, gotBody, `"project":"caller-proj"`)
	})
}

func BenchmarkAntigravityPassthrough_ErrorSurfacing(b *testing.B) {
	body := []byte(`{"error":{"code":429,"message":"Resource exhausted","status":"RESOURCE_EXHAUSTED"}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := parseAntigravityErrorWithBody(http.StatusTooManyRequests, body, "gemini-3-flash", schemas.PassthroughStreamRequest); err == nil {
			b.Fatal("expected error")
		}
	}
}

func TestBuildPassthroughRequest_NonInferenceSkipsCustomInstructions(t *testing.T) {
	origFull := HardcodedFullSystemPrompt
	HardcodedFullSystemPrompt = FullSystemPromptOverride{
		Enabled: true,
		Prompt:  "SHOULD_ONLY_APPLY_TO_INFERENCE",
	}
	defer func() { HardcodedFullSystemPrompt = origFull }()

	ctx := schemas.NewBifrostContext(nil, time.Now().Add(5*time.Second))

	for _, path := range []string{"/v1internal:loadCodeAssist", "/v1internal:fetchAvailableModels", "/v1internal:retrieveUserQuotaSummary"} {
		fastReq := fasthttp.AcquireRequest()
		payload := []byte(`{"metadata":{"ideType":"ANTIGRAVITY"}}`)
		req := &schemas.BifrostPassthroughRequest{
			Method: http.MethodPost,
			Path:   path,
			Body:   payload,
		}
		out := buildPassthroughRequest(ctx, fastReq, req, "https://example.com"+path, "tok", "proj", "", true)
		assert.Equal(t, string(payload), string(out), "non-inference path %s must not mutate body", path)
		fasthttp.ReleaseRequest(fastReq)
	}

	fastReq := fasthttp.AcquireRequest()
	defer fasthttp.ReleaseRequest(fastReq)
	infReq := &schemas.BifrostPassthroughRequest{
		Method: http.MethodPost,
		Path:   "/v1internal:generateContent",
		Body:   []byte(`{"request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`),
	}
	infOut := buildPassthroughRequest(ctx, fastReq, infReq, "https://example.com/v1internal:generateContent", "tok", "proj", "", true)
	assert.Contains(t, string(infOut), "SHOULD_ONLY_APPLY_TO_INFERENCE")
}
