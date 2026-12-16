package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/transport"
)

type scriptDoer struct {
	fn func(req *fhttp.Request) (*fhttp.Response, error)
}

func (s *scriptDoer) Do(req *fhttp.Request) (*fhttp.Response, error) {
	return s.fn(req)
}

func (s *scriptDoer) CloseIdleConnections() {}

type errReader struct {
	err error
}

func (e *errReader) Read([]byte) (int, error) { return 0, e.err }
func (e *errReader) Close() error             { return nil }

func makeTestAccountWithDoer(t *testing.T, fn func(req *fhttp.Request) (*fhttp.Response, error)) *AccountClient {
	t.Helper()
	pool := transport.NewPool(transport.PoolOptions{
		ClientConfig: transport.ClientConfig{
			Timeout:          2 * time.Second,
			FirstByteTimeout: 40 * time.Millisecond,
			CustomDoer:       &scriptDoer{fn: fn},
		},
	})
	ac := NewAccountClient("test-acct", "SID=s1; __Secure-1PSID=p1; __Secure-1PSIDTS=ts1", "", pool, nil)
	return ac
}

func TestAvailableModelsRetriesFreshSocketOnFirstByteTimeout(t *testing.T) {
	var calls atomic.Int32
	var getCalls atomic.Int32

	// Build a valid otAQ7b payload: pArr[15] contains model entries [id, cat, desc, ..., displayName@11, description@12]
	innerPayload := make([]any, 16)
	innerPayload[15] = []any{
		[]any{"e6fa609c3fa255c0", "Deeper analysis", nil, nil, nil, nil, nil, nil, nil, nil, nil, "4 Neon", "4 Neon"},
	}
	innerBytes, err := json.Marshal(innerPayload)
	if err != nil {
		t.Fatalf("marshal inner payload: %v", err)
	}
	outerBytes, err := json.Marshal([][]any{{"wrb.fr", "otAQ7b", string(innerBytes), nil, nil, nil, "generic"}})
	if err != nil {
		t.Fatalf("marshal outer payload: %v", err)
	}
	batchResp := ")]}'\n" + string(outerBytes) + "\n"

	ac := makeTestAccountWithDoer(t, func(req *fhttp.Request) (*fhttp.Response, error) {
		n := calls.Add(1)
		if req.Method == http.MethodGet {
			g := getCalls.Add(1)
			if g == 1 {
				// Simulate a stale pooled socket timing out before response headers arrive.
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			return &fhttp.Response{
				StatusCode: 200,
				Header:     fhttp.Header{},
				Body:       io.NopCloser(strings.NewReader(`"SNlM0e":"at-token-123","cfb2h":"bl-1","FdrFJe":"sid-1"`)),
			}, nil
		}
		// batchexecute otAQ7b: succeed (also validate retry works if first batchexecute hung).
		if n == 3 {
			return &fhttp.Response{
				StatusCode: 200,
				Header:     fhttp.Header{},
				Body:       io.NopCloser(strings.NewReader(batchResp)),
			}, nil
		}
		return &fhttp.Response{
			StatusCode: 200,
			Header:     fhttp.Header{},
			Body:       io.NopCloser(strings.NewReader(batchResp)),
		}, nil
	})

	res, err := ac.AvailableModels(context.Background(), true)
	if err != nil {
		t.Fatalf("AvailableModels expected retry recovery, got error: %v", err)
	}
	if len(res.Models) != 1 || res.Models[0].ModelName != "gemini-4-neon" {
		t.Fatalf("unexpected models: %+v", res.Models)
	}
	if getCalls.Load() != 2 {
		t.Fatalf("expected 2 GET /app attempts (initial timeout + fresh-socket retry), got %d", getCalls.Load())
	}
}

func TestStreamGenerateLiveRetriesFreshSocketOnPreHeaderTimeout(t *testing.T) {
	var streamCalls atomic.Int32

	// Valid StreamGenerate wrb.fr envelope with candidate text + Done.
	innerResp, _ := json.Marshal([]any{
		[]any{"c_123", "r_123"},
		nil, nil, nil,
		[]any{
			[]any{"rc_1", []any{"hello world"}, nil, nil, nil, nil, nil, []any{2}},
		},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		"ctx-token",
	})
	wrbBytes, _ := json.Marshal([][]any{{"wrb.fr", nil, string(innerResp)}})
	streamBody := ")]}'\n" + string(wrbBytes) + "\n"

	ac := makeTestAccountWithDoer(t, func(req *fhttp.Request) (*fhttp.Response, error) {
		n := streamCalls.Add(1)
		if n == 1 {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		return &fhttp.Response{
			StatusCode: 200,
			Header:     fhttp.Header{},
			Body:       io.NopCloser(strings.NewReader(streamBody)),
		}, nil
	})
	ac.SetTokens("at-1", "bl-1", "sid-1")

	var gotText string
	res, err := ac.StreamGenerateLive(context.Background(), "hi", StreamOptions{
		Model: &ModelInfo{ModelID: "e6fa609c3fa255c0", ModelName: "gemini-4-neon", ModelNumber: 1},
	}, func(update *LineParseResult) error {
		for _, f := range update.Frames {
			if f.Text != "" {
				gotText = f.Text
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("StreamGenerateLive expected fresh-socket retry recovery, got error: %v", err)
	}
	if res == nil || res.Status != 200 {
		t.Fatalf("expected status 200, got %+v", res)
	}
	if gotText != "hello world" {
		t.Fatalf("expected text %q, got %q", "hello world", gotText)
	}
	if streamCalls.Load() != 2 {
		t.Fatalf("expected 2 StreamGenerate attempts, got %d", streamCalls.Load())
	}
}

func TestStreamGenerateLiveDoesNotRetryAfterHeadersReceived(t *testing.T) {
	var streamCalls atomic.Int32

	ac := makeTestAccountWithDoer(t, func(req *fhttp.Request) (*fhttp.Response, error) {
		streamCalls.Add(1)
		return &fhttp.Response{
			StatusCode: 200,
			Header:     fhttp.Header{},
			Body:       &errReader{err: errors.New("mid-stream reset")},
		}, nil
	})
	ac.SetTokens("at-1", "bl-1", "sid-1")

	_, err := ac.StreamGenerateLive(context.Background(), "hi", StreamOptions{
		Model: &ModelInfo{ModelID: "e6fa609c3fa255c0", ModelName: "gemini-4-neon", ModelNumber: 1},
	}, nil)
	if err == nil {
		t.Fatal("expected mid-stream error, got nil")
	}
	if streamCalls.Load() != 1 {
		t.Fatalf("expected no retry after headers arrived (1 attempt), got %d", streamCalls.Load())
	}
}
