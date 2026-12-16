package transport

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
)

type mockDoer struct {
	fn func(req *fhttp.Request) (*fhttp.Response, error)
}

func (m *mockDoer) Do(req *fhttp.Request) (*fhttp.Response, error) {
	return m.fn(req)
}

func (m *mockDoer) CloseIdleConnections() {}

type failingBody struct {
	err error
}

func (f *failingBody) Read([]byte) (int, error) { return 0, f.err }
func (f *failingBody) Close() error             { return nil }

func TestStealthClientFirstByteTimeoutSetsPreHeaderAndShouldRetry(t *testing.T) {
	sc, err := NewStealthClient(ClientConfig{
		Timeout:          time.Second,
		FirstByteTimeout: 40 * time.Millisecond,
		CustomDoer: &mockDoer{
			fn: func(req *fhttp.Request) (*fhttp.Response, error) {
				<-req.Context().Done()
				return nil, req.Context().Err()
			},
		},
	})
	if err != nil {
		t.Fatalf("NewStealthClient failed: %v", err)
	}

	_, err = sc.Do(context.Background(), RequestOptions{
		Method: "GET",
		URL:    "https://gemini.google.com/app",
	})
	if err == nil {
		t.Fatal("expected first-byte timeout error, got nil")
	}
	var ue *UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("expected *UpstreamError, got %T (%v)", err, err)
	}
	if ue.Code != "upstream_connect_timeout" || ue.StatusCode != 504 {
		t.Fatalf("unexpected error code/status: code=%q status=%d", ue.Code, ue.StatusCode)
	}
	if !ue.PreHeader {
		t.Fatal("expected PreHeader=true for first-byte timeout")
	}
	if !ShouldRetryFreshSocket(err) {
		t.Fatal("expected ShouldRetryFreshSocket(err) to be true")
	}
}

func TestStealthClientPreHeaderTransportErrorIsRetryable(t *testing.T) {
	sc, err := NewStealthClient(ClientConfig{
		Timeout:          time.Second,
		FirstByteTimeout: time.Second,
		CustomDoer: &mockDoer{
			fn: func(req *fhttp.Request) (*fhttp.Response, error) {
				return nil, io.EOF
			},
		},
	})
	if err != nil {
		t.Fatalf("NewStealthClient failed: %v", err)
	}

	_, err = sc.Do(context.Background(), RequestOptions{
		Method: "POST",
		URL:    "https://gemini.google.com/_/BardChatUi/data/batchexecute",
	})
	if err == nil {
		t.Fatal("expected transport error, got nil")
	}
	var ue *UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("expected *UpstreamError, got %T", err)
	}
	if ue.Code != "upstream_transport_error" || !ue.PreHeader {
		t.Fatalf("expected pre-header upstream_transport_error, got code=%q preHeader=%v", ue.Code, ue.PreHeader)
	}
	if !ShouldRetryFreshSocket(err) {
		t.Fatal("expected ShouldRetryFreshSocket(err) to be true for pre-header EOF")
	}
}

func TestStealthClientPostHeaderErrorIsNotRetryable(t *testing.T) {
	sc, err := NewStealthClient(ClientConfig{
		Timeout:          time.Second,
		FirstByteTimeout: time.Second,
		CustomDoer: &mockDoer{
			fn: func(req *fhttp.Request) (*fhttp.Response, error) {
				return &fhttp.Response{
					StatusCode: 200,
					Header:     fhttp.Header{},
					Body:       &failingBody{err: errors.New("stream reset mid-body")},
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("NewStealthClient failed: %v", err)
	}

	_, err = sc.Do(context.Background(), RequestOptions{
		Method: "POST",
		URL:    "https://gemini.google.com/_/BardChatUi/data/assistant.lamda.BardFrontendService/StreamGenerate",
		OnChunk: func(string) error {
			return nil
		},
	})
	if err == nil {
		t.Fatal("expected body read error, got nil")
	}
	var ue *UpstreamError
	if !errors.As(err, &ue) {
		t.Fatalf("expected *UpstreamError, got %T", err)
	}
	if ue.PreHeader {
		t.Fatal("expected PreHeader=false after HTTP headers arrived")
	}
	if ShouldRetryFreshSocket(err) {
		t.Fatal("expected ShouldRetryFreshSocket(err) to be false for post-header error")
	}
	if !strings.Contains(ue.Message, "stream reset mid-body") {
		t.Fatalf("unexpected error message: %q", ue.Message)
	}
}
