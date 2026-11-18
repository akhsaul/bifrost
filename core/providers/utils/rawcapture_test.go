package utils

import (
	"encoding/json"
	"testing"
	"time"

	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewUnaryRawCaptureHook_DisabledZeroState(t *testing.T) {
	capture, hook := NewUnaryRawCaptureHook(false, false)
	assert.Nil(t, capture)
	require.NotNil(t, hook)

	ctx := schemas.NewBifrostContext(nil, time.Time{})
	resp := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			ExtraFields: schemas.BifrostResponseExtraFields{
				RawRequest:  map[string]any{"model": "test"},
				RawResponse: `{"id":"1"}`,
			},
		},
	}
	gotResp, gotErr := hook(ctx, resp, nil)
	assert.Nil(t, gotErr)
	assert.Same(t, resp, gotResp)

	var extra schemas.BifrostResponseExtraFields
	capture.ApplyToResponse(&extra)
	assert.Nil(t, extra.RawRequest)
	assert.Nil(t, extra.RawResponse)

	bErr := &schemas.BifrostError{Error: &schemas.ErrorField{Message: "err"}}
	assert.Same(t, bErr, capture.ApplyToError(bErr))
}

func TestNewUnaryRawCaptureHook_CapturesBeforeBuildClientStreamChunkStrips(t *testing.T) {
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	ctx.SetValue(schemas.BifrostContextKeyDropRawRequestFromClient, true)
	ctx.SetValue(schemas.BifrostContextKeyDropRawResponseFromClient, true)

	capture, hook := NewUnaryRawCaptureHook(true, true)
	require.NotNil(t, capture)

	ch := make(chan *schemas.BifrostStreamChunk, 4)
	chunk1 := &schemas.BifrostChatResponse{
		ID: "c1",
		ExtraFields: schemas.BifrostResponseExtraFields{
			RawResponse: `{"id":"c1","choices":[{"delta":{"content":"hello "}}]}`,
		},
	}
	chunk2 := &schemas.BifrostChatResponse{
		ID: "c1",
		ExtraFields: schemas.BifrostResponseExtraFields{
			RawRequest:  json.RawMessage(`{"model":"m","stream":true}`),
			RawResponse: `{"id":"c1","choices":[{"delta":{"content":"world"}}]}`,
		},
	}

	ProcessAndSendResponse(ctx, hook, GetBifrostResponseForStreamResponse(nil, chunk1, nil, nil, nil, nil), ch, nil)
	ProcessAndSendResponse(ctx, hook, GetBifrostResponseForStreamResponse(nil, chunk2, nil, nil, nil, nil), ch, nil)
	close(ch)

	for streamChunk := range ch {
		require.NotNil(t, streamChunk.BifrostChatResponse)
		assert.Nil(t, streamChunk.BifrostChatResponse.ExtraFields.RawRequest, "client stream chunk must strip RawRequest")
		assert.Nil(t, streamChunk.BifrostChatResponse.ExtraFields.RawResponse, "client stream chunk must strip RawResponse")
	}

	var outExtra schemas.BifrostResponseExtraFields
	capture.ApplyToResponse(&outExtra)
	assert.Equal(t, json.RawMessage(`{"model":"m","stream":true}`), outExtra.RawRequest)
	assert.Equal(t, "{\"id\":\"c1\",\"choices\":[{\"delta\":{\"content\":\"hello \"}}]}\n\n{\"id\":\"c1\",\"choices\":[{\"delta\":{\"content\":\"world\"}}]}", outExtra.RawResponse)
}

func TestAttachAccumulatedRaw_SingleFrameRemainsRawMessage(t *testing.T) {
	var extra schemas.BifrostResponseExtraFields
	AttachAccumulatedRaw(&extra, `{"model":"m"}`, []string{`{"id":"resp_1"}`})
	assert.Equal(t, `{"model":"m"}`, extra.RawRequest)
	assert.Equal(t, json.RawMessage(`{"id":"resp_1"}`), extra.RawResponse)
}

func TestNewUnaryRawCaptureHook_ErrorCapture(t *testing.T) {
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	ctx.SetValue(schemas.BifrostContextKeyDropRawRequestFromClient, true)
	ctx.SetValue(schemas.BifrostContextKeyDropRawResponseFromClient, true)

	capture, hook := NewUnaryRawCaptureHook(true, true)
	ch := make(chan *schemas.BifrostStreamChunk, 2)

	bErr := &schemas.BifrostError{
		Error: &schemas.ErrorField{Message: "upstream boom"},
		ExtraFields: schemas.BifrostErrorExtraFields{
			RawRequest:  json.RawMessage(`{"model":"m"}`),
			RawResponse: `{"error":"boom"}`,
		},
	}
	ProcessAndSendBifrostError(ctx, hook, bErr, ch, nil, nil)
	close(ch)

	emitted := <-ch
	require.NotNil(t, emitted)
	require.NotNil(t, emitted.BifrostError)
	assert.Nil(t, emitted.BifrostError.ExtraFields.RawRequest)
	assert.Nil(t, emitted.BifrostError.ExtraFields.RawResponse)

	restored := capture.ApplyToError(emitted.BifrostError)
	assert.Equal(t, json.RawMessage(`{"model":"m"}`), restored.ExtraFields.RawRequest)
	assert.Equal(t, `{"error":"boom"}`, restored.ExtraFields.RawResponse)
}

func BenchmarkNewUnaryRawCaptureHook_Disabled(b *testing.B) {
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	resp := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{ID: "c1"},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c, hook := NewUnaryRawCaptureHook(false, false)
		_, _ = hook(ctx, resp, nil)
		c.ApplyToResponse(&resp.ChatResponse.ExtraFields)
	}
}

func BenchmarkNewUnaryRawCaptureHook_Enabled(b *testing.B) {
	ctx := schemas.NewBifrostContext(nil, time.Time{})
	req := json.RawMessage(`{"model":"m","stream":true}`)
	frame1 := `{"id":"c1","choices":[{"delta":{"content":"hello "}}]}`
	frame2 := `{"id":"c1","choices":[{"delta":{"content":"world"}}]}`
	resp1 := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			ExtraFields: schemas.BifrostResponseExtraFields{RawResponse: frame1},
		},
	}
	resp2 := &schemas.BifrostResponse{
		ChatResponse: &schemas.BifrostChatResponse{
			ExtraFields: schemas.BifrostResponseExtraFields{RawRequest: req, RawResponse: frame2},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c, hook := NewUnaryRawCaptureHook(true, true)
		_, _ = hook(ctx, resp1, nil)
		_, _ = hook(ctx, resp2, nil)
		var out schemas.BifrostResponseExtraFields
		c.ApplyToResponse(&out)
	}
}
