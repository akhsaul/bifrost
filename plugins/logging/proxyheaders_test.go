package logging

import (
	"context"
	"testing"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCaptureLoggingHeaders_ExcludesProxyHeadersForRegularRequests(t *testing.T) {
	plugin := &LoggerPlugin{}
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	ctx.SetValue(schemas.BifrostContextKeyRequestHeaders, map[string]string{
		"user-agent":    "openai-python/1.0",
		"authorization": "Bearer sk-123",
	})

	got := plugin.captureLoggingHeaders(ctx)
	assert.Nil(t, got)
}

func TestCaptureProxyHeaders_RespectsConfigRedactionAndRequestIDOrigin(t *testing.T) {
	t.Run("no redact config retains authorization verbatim and drops gateway x-request-id", func(t *testing.T) {
		plugin := &LoggerPlugin{}
		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		ctx.SetValue(schemas.BifrostContextKeyRequestHeaders, map[string]string{
			"authorization":   "Bearer agy-raw-token",
			"accept-encoding": "gzip",
			"user-agent":      "antigravity/2.1.1",
			"x-bf-vk":         "vk-secret",
			"x-request-id":    "gateway-generated-uuid",
		})
		ctx.SetValue(schemas.BifrostContextKeyGeneratedRequestID, true)

		got := plugin.captureProxyHeaders(ctx)
		require.NotNil(t, got)
		assert.Equal(t, "Bearer agy-raw-token", got["authorization"])
		assert.Equal(t, "gzip", got["accept-encoding"])
		assert.Equal(t, "antigravity/2.1.1", got["user-agent"])
		assert.NotContains(t, got, "x-bf-vk")
		assert.NotContains(t, got, "x-request-id")
	})

	t.Run("redact_sensitive_headers config controls redaction and preserves caller x-request-id", func(t *testing.T) {
		redact := []string{"Authorization", "Cookie"}
		plugin := &LoggerPlugin{redactSensitiveHeaders: &redact}
		ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		ctx.SetValue(schemas.BifrostContextKeyRequestHeaders, map[string]string{
			"authorization": "Bearer agy-raw-token",
			"cookie":        "sid=abc",
			"x-request-id":  "caller-req-42",
			"user-agent":    "antigravity/2.1.1",
		})

		got := plugin.captureProxyHeaders(ctx)
		require.NotNil(t, got)
		assert.Equal(t, "[REDACTED]", got["authorization"])
		assert.Equal(t, "[REDACTED]", got["cookie"])
		assert.Equal(t, "caller-req-42", got["x-request-id"])
		assert.Equal(t, "antigravity/2.1.1", got["user-agent"])
	})
}
