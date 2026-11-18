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
