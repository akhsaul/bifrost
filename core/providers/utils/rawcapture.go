package utils

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"

	"github.com/bytedance/sonic"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

// NoopPostHookRunner passes streaming chunks through untouched without allocating.
func NoopPostHookRunner(_ *schemas.BifrostContext, result *schemas.BifrostResponse, bifrostErr *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
	return result, bifrostErr
}

// UnaryStreamRawCapture records raw request and response payloads inside a
// streaming PostHookRunner before BuildClientStreamChunk strips them when
// BifrostContextKeyDropRawRequestFromClient / DropRawResponseFromClient are true
// (the standard store_raw_request_response=true, send_back_raw_*=false logging
// configuration). Without this, unary stream-to-response accumulators only
// receive stripped chunks on responseChan and lose raw payloads before core's
// PostLLMHook runs.
type UnaryStreamRawCapture struct {
	mu         sync.Mutex
	rawRequest any
	rawFrames  []string
	errRawReq  any
	errRawResp any
}

// NewUnaryRawCaptureHook returns a capture holder and PostHookRunner for unary
// stream-to-response providers. When both captureReq and captureResp are false,
// it returns (nil, NoopPostHookRunner) with zero allocations.
func NewUnaryRawCaptureHook(captureReq, captureResp bool) (*UnaryStreamRawCapture, schemas.PostHookRunner) {
	if !captureReq && !captureResp {
		return nil, NoopPostHookRunner
	}
	c := &UnaryStreamRawCapture{}
	hook := func(_ *schemas.BifrostContext, result *schemas.BifrostResponse, bifrostErr *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError) {
		if result != nil {
			if ef := result.GetExtraFields(); ef != nil && ((captureReq && ef.RawRequest != nil) || (captureResp && ef.RawResponse != nil)) {
				c.mu.Lock()
				if captureReq && ef.RawRequest != nil && c.rawRequest == nil {
					c.rawRequest = ef.RawRequest
				}
				if captureResp && ef.RawResponse != nil {
					c.rawFrames = CollectRawFrame(ef.RawResponse, c.rawFrames)
				}
				c.mu.Unlock()
			}
		}
		if bifrostErr != nil && ((captureReq && bifrostErr.ExtraFields.RawRequest != nil) || (captureResp && bifrostErr.ExtraFields.RawResponse != nil)) {
			c.mu.Lock()
			if captureReq && bifrostErr.ExtraFields.RawRequest != nil && c.errRawReq == nil {
				c.errRawReq = bifrostErr.ExtraFields.RawRequest
			}
			if captureResp && bifrostErr.ExtraFields.RawResponse != nil && c.errRawResp == nil {
				c.errRawResp = bifrostErr.ExtraFields.RawResponse
			}
			c.mu.Unlock()
		}
		return result, bifrostErr
	}
	return c, hook
}

// ApplyToResponse attaches captured raw request and response payloads to extra.
// Nil-safe so disabled captures are no-ops.
func (c *UnaryStreamRawCapture) ApplyToResponse(extra *schemas.BifrostResponseExtraFields) {
	if c == nil || extra == nil {
		return
	}
	c.mu.Lock()
	AttachAccumulatedRaw(extra, c.rawRequest, c.rawFrames)
	c.mu.Unlock()
}

// ApplyToError backfills captured raw request and response payloads onto bErr
// when they were stripped by BuildClientStreamChunk. Nil-safe on receiver and arg.
func (c *UnaryStreamRawCapture) ApplyToError(bErr *schemas.BifrostError) *schemas.BifrostError {
	if c == nil || bErr == nil {
		return bErr
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if bErr.ExtraFields.RawRequest == nil {
		if c.errRawReq != nil {
			bErr.ExtraFields.RawRequest = c.errRawReq
		} else if c.rawRequest != nil {
			bErr.ExtraFields.RawRequest = c.rawRequest
		}
	}
	if bErr.ExtraFields.RawResponse == nil {
		if c.errRawResp != nil {
			bErr.ExtraFields.RawResponse = c.errRawResp
		} else if len(c.rawFrames) > 0 {
			var tmp schemas.BifrostResponseExtraFields
			AttachAccumulatedRaw(&tmp, nil, c.rawFrames)
			bErr.ExtraFields.RawResponse = tmp.RawResponse
		}
	}
	return bErr
}

// CollectRawFrame appends a non-empty raw SSE/stream frame string extracted from
// ExtraFields.RawResponse. Callers should guard with RawResponse != nil.
func CollectRawFrame(raw any, frames []string) []string {
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			frames = append(frames, v)
		}
	case []byte:
		if len(bytes.TrimSpace(v)) > 0 {
			frames = append(frames, string(v))
		}
	case json.RawMessage:
		if len(bytes.TrimSpace(v)) > 0 {
			frames = append(frames, string(v))
		}
	default:
		if b, err := sonic.Marshal(v); err == nil && len(bytes.TrimSpace(b)) > 0 {
			frames = append(frames, string(b))
		}
	}
	return frames
}

// AttachAccumulatedRaw populates extra.RawRequest and extra.RawResponse from
// captured stream frames. Single valid JSON frames remain json.RawMessage;
// multi-frame or non-JSON responses are joined verbatim with "\n\n" as string
// (matching streaming logs without wrapping in a JSON array).
func AttachAccumulatedRaw(extra *schemas.BifrostResponseExtraFields, rawRequest any, rawFrames []string) {
	if extra == nil {
		return
	}
	if rawRequest != nil && extra.RawRequest == nil {
		extra.RawRequest = rawRequest
	}
	if len(rawFrames) == 0 || extra.RawResponse != nil {
		return
	}
	if len(rawFrames) == 1 && json.Valid([]byte(rawFrames[0])) {
		extra.RawResponse = json.RawMessage(rawFrames[0])
		return
	}
	extra.RawResponse = strings.Join(rawFrames, "\n\n")
}
