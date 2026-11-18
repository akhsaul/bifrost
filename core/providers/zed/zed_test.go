package zed_test

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/providers/zed"
	"github.com/maximhq/bifrost/core/schemas"
)

func testContext() *schemas.BifrostContext {
	return schemas.NewBifrostContext(context.Background(), time.Time{})
}

func TestBuildHeadersCompletions(t *testing.T) {
	headers := zed.BuildHeaders(testContext(), nil, true)
	for _, k := range []string{"user-agent", "x-zed-version", "x-zed-client-supports-status-messages", "x-zed-client-supports-stream-ended-request-completion-status"} {
		if _, ok := headers[k]; !ok {
			t.Errorf("missing header %q", k)
		}
	}
	if headers["user-agent"] != zed.DefaultUserAgent {
		t.Errorf("user-agent = %q, want %q", headers["user-agent"], zed.DefaultUserAgent)
	}
	if _, ok := headers["authorization"]; ok {
		t.Error("authorization must never be set by BuildHeaders")
	}
}

func TestBuildHeadersUserAuth(t *testing.T) {
	headers := zed.BuildHeaders(testContext(), nil, false)
	if _, ok := headers["x-zed-system-id"]; !ok {
		t.Error("user-auth headers must include x-zed-system-id")
	}
	if _, ok := headers["x-zed-version"]; ok {
		t.Error("user-auth headers must not include x-zed-version")
	}
}

func TestBuildHeadersOverrides(t *testing.T) {
	headers := zed.BuildHeaders(nil, map[string]schemas.SecretVar{
		"User-Agent":    *schemas.NewSecretVar("custom/1.0"),
		"authorization": *schemas.NewSecretVar("evil"),
	}, true)
	if headers["User-Agent"] != "custom/1.0" {
		t.Errorf("config user-agent = %q, want custom/1.0", headers["User-Agent"])
	}
	for k := range headers {
		if strings.EqualFold(k, "authorization") {
			t.Fatal("config must not inject authorization via BuildHeaders")
		}
	}
}

func TestUnsupportedOperations(t *testing.T) {
	provider, err := zed.NewZedProvider(&schemas.ProviderConfig{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, bErr := provider.Embedding(testContext(), schemas.Key{}, &schemas.BifrostEmbeddingRequest{}); bErr == nil {
		t.Error("Embedding should be unsupported")
	}
	if _, bErr := provider.TextCompletion(testContext(), schemas.Key{}, &schemas.BifrostTextCompletionRequest{}); bErr == nil {
		t.Error("TextCompletion should be unsupported")
	}
	if _, bErr := provider.CountTokens(testContext(), schemas.Key{}, &schemas.BifrostResponsesRequest{}); bErr == nil {
		t.Error("CountTokens should be unsupported")
	}
}

// TestStartLoginURLShape pins the editor's native_app_signin contract:
// signin lives on the base domain (zed.dev, NOT cloud.zed.dev), the query
// carries native_app_port + native_app_public_key, and there is no
// redirect_uri — the editor binds 127.0.0.1:0 and hands Zed only the port.
func TestStartLoginURLShape(t *testing.T) {
	challenge, bErr := zed.StartLogin(testContext(), "", "")
	if bErr != nil {
		t.Fatalf("StartLogin: %v", bErr)
	}
	if challenge == nil || challenge.LoginURL == "" || challenge.SessionID == "" {
		t.Fatal("StartLogin must return session_id + login_url")
	}
	u, err := url.Parse(challenge.LoginURL)
	if err != nil {
		t.Fatalf("LoginURL does not parse: %v", err)
	}
	if u.Host != "zed.dev" {
		t.Errorf("LoginURL host = %q, want zed.dev (auth domain, not cloud.zed.dev)", u.Host)
	}
	if u.Path != "/native_app_signin" {
		t.Errorf("LoginURL path = %q, want /native_app_signin", u.Path)
	}
	q := u.Query()
	if q.Get("native_app_port") == "" {
		t.Error("LoginURL must carry native_app_port (the loopback listener port)")
	}
	if q.Get("native_app_public_key") == "" {
		t.Error("LoginURL must carry native_app_public_key")
	}
	if _, present := q["redirect_uri"]; present {
		t.Error("LoginURL must NOT carry redirect_uri (editor sends port only)")
	}
	// The public key must be BASE64_URL_SAFE(PKCS1 DER) decodable (padded,
	// like the editor's rpc auth TryFrom<PublicKey>).
	der, err := base64.URLEncoding.DecodeString(q.Get("native_app_public_key"))
	if err != nil || len(der) == 0 {
		t.Fatalf("native_app_public_key is not base64url: %v", err)
	}
	if _, err := x509.ParsePKCS1PublicKey(der); err != nil {
		t.Errorf("native_app_public_key is not a PKCS1 DER RSA key: %v", err)
	}
	// Polling a fresh session before the browser lands must be pending.
	res, bErr := zed.PollLogin(testContext(), challenge.SessionID)
	if bErr != nil {
		t.Fatalf("PollLogin: %v", bErr)
	}
	if res.Status != zed.LoginPollPending {
		t.Errorf("fresh login poll = %q, want pending", res.Status)
	}
}

// TestVerifyLoginAgainstUsersMe pins the OAuth completion step: the freshly
// decrypted (user_id, access_token) pair is verified once against
// GET /client/users/me, and the poll result carries the username +
// organization_id the key form needs to save safely.
func TestVerifyLoginAgainstUsersMe(t *testing.T) {
	const userID = "123456"
	const blob = `{"version":2,"id":"client_token_abc","token":"tok_xyz"}`
	stub := zed.NewUsersMeStub(t,
		userID+" "+blob,
		`{"user":{"id":123456,"username":"akhsaul"},"default_organization_id":"org_01test"}`,
		200,
	)
	username, orgID, bErr := zed.VerifyLoginForTest(stub, "", userID, blob)
	if bErr != nil {
		t.Fatalf("VerifyLoginForTest: %v", bErr)
	}
	if username != "akhsaul" {
		t.Errorf("username = %q, want akhsaul", username)
	}
	if orgID != "org_01test" {
		t.Errorf("organization_id = %q, want org_01test", orgID)
	}
}

// TestVerifyLoginRejectsBadCredentials pins the failure side: a users/me
// rejection must surface as an error, never as an empty success the form
// would then try to save.
func TestVerifyLoginRejectsBadCredentials(t *testing.T) {
	stub := zed.NewUsersMeStub(t,
		"123456 right-blob",
		`{}`,
		200,
	)
	_, _, bErr := zed.VerifyLoginForTest(stub, "", "123456", "wrong-blob")
	if bErr == nil {
		t.Fatal("VerifyLoginForTest with a rejected credential must return an error")
	}
}

func TestZed_UnaryRawCaptureNDJSON(t *testing.T) {
	line1 := `{"event":{"type":"response.created","sequence_number":0,"response":{"id":"resp_zed_1","object":"response","model":"gpt-5-nano"}}}`
	line2 := `{"event":{"type":"response.output_text.delta","sequence_number":1,"item_id":"msg_1","output_index":0,"content_index":0,"delta":"Halo"}}`
	line3 := `{"event":{"type":"response.completed","sequence_number":2,"response":{"id":"resp_zed_1","object":"response","model":"gpt-5-nano","status":"completed","usage":{"input_tokens":4,"output_tokens":1,"total_tokens":5}}}}`
	line4 := `{"status":"stream_ended"}`
	wantNDJSON := strings.Join([]string{line1, line2, line3, line4}, "\n")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/client/llm_tokens":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"llm-tok-test"}`))
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"provider":"open_ai","id":"gpt-5-nano","display_name":"GPT-5 Nano"}]}`))
		case "/completions":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = fmt.Fprint(w, wantNDJSON+"\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	provider, err := zed.NewZedProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{BaseURL: server.URL},
	}, nil)
	if err != nil {
		t.Fatalf("NewZedProvider: %v", err)
	}

	key := schemas.Key{
		ID: "zed-test-key",
		ZedKeyConfig: &schemas.ZedKeyConfig{
			UserID:         *schemas.NewSecretVar("uid-1"),
			AccessToken:    *schemas.NewSecretVar("tok-1"),
			OrganizationID: schemas.NewSecretVar("org-1"),
		},
	}

	req := &schemas.BifrostChatRequest{
		Model: "gpt-5-nano",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	}

	t.Run("PreservesNDJSONRawUnderDropFromClient_ChatCompletion", func(t *testing.T) {
		ctx := testContext()
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawRequest, true)
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawResponse, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawRequestFromClient, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawResponseFromClient, true)

		resp, bErr := provider.ChatCompletion(ctx, key, req)
		if bErr != nil {
			t.Fatalf("ChatCompletion: %v", bErr.Error)
		}
		if resp.ExtraFields.RawRequest == nil {
			t.Fatal("expected RawRequest")
		}
		if _, err := sonic.Marshal(resp.ExtraFields.RawRequest); err != nil {
			t.Fatalf("sonic.Marshal(RawRequest): %v", err)
		}
		rawResp, ok := resp.ExtraFields.RawResponse.(string)
		if !ok {
			t.Fatalf("expected multi-line NDJSON RawResponse as string, got %T", resp.ExtraFields.RawResponse)
		}
		if rawResp != wantNDJSON {
			t.Fatalf("RawResponse = %q, want %q", rawResp, wantNDJSON)
		}
		if _, err := sonic.Marshal(resp.ExtraFields.RawResponse); err != nil {
			t.Fatalf("sonic.Marshal(RawResponse): %v", err)
		}
	})

	t.Run("PreservesNDJSONRawUnderDropFromClient_Responses", func(t *testing.T) {
		ctx := testContext()
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawRequest, true)
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawResponse, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawRequestFromClient, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawResponseFromClient, true)

		resp, bErr := provider.Responses(ctx, key, &schemas.BifrostResponsesRequest{
			Model: "gpt-5-nano",
			Input: []schemas.ResponsesMessage{
				{Role: schemas.Ptr(schemas.ResponsesInputMessageRoleUser), Content: &schemas.ResponsesMessageContent{ContentStr: schemas.Ptr("hi")}},
			},
		})
		if bErr != nil {
			t.Fatalf("Responses: %v", bErr.Error)
		}
		if resp.ExtraFields.RawRequest == nil {
			t.Fatal("expected RawRequest")
		}
		if resp.ExtraFields.RawResponse != wantNDJSON {
			t.Fatalf("RawResponse = %#v, want %q", resp.ExtraFields.RawResponse, wantNDJSON)
		}
	})

	t.Run("DisabledLeavesRawNil", func(t *testing.T) {
		resp, bErr := provider.ChatCompletion(testContext(), key, req)
		if bErr != nil {
			t.Fatalf("ChatCompletion: %v", bErr.Error)
		}
		if resp.ExtraFields.RawRequest != nil || resp.ExtraFields.RawResponse != nil {
			t.Fatalf("expected nil raw fields when disabled, got req=%v resp=%v", resp.ExtraFields.RawRequest, resp.ExtraFields.RawResponse)
		}
	})

	t.Run("PreservesPartialNDJSONOnTruncatedStreamError", func(t *testing.T) {
		truncServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/client/llm_tokens":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"token":"llm-tok-trunc"}`))
			case "/models":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"models":[{"provider":"open_ai","id":"gpt-5-nano","display_name":"GPT-5 Nano"}]}`))
			case "/completions":
				w.Header().Set("Content-Type", "application/x-ndjson")
				_, _ = fmt.Fprint(w, line1+"\n")
			default:
				http.NotFound(w, r)
			}
		}))
		defer truncServer.Close()

		truncProvider, err := zed.NewZedProvider(&schemas.ProviderConfig{
			NetworkConfig: schemas.NetworkConfig{BaseURL: truncServer.URL},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		truncKey := schemas.Key{
			ID: "zed-trunc-key",
			ZedKeyConfig: &schemas.ZedKeyConfig{
				UserID:         *schemas.NewSecretVar("uid-trunc"),
				AccessToken:    *schemas.NewSecretVar("tok-trunc"),
				OrganizationID: schemas.NewSecretVar("org-trunc"),
			},
		}
		ctx := testContext()
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawRequest, true)
		ctx.SetValue(schemas.BifrostContextKeyCaptureRawResponse, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawRequestFromClient, true)
		ctx.SetValue(schemas.BifrostContextKeyDropRawResponseFromClient, true)

		_, bErr := truncProvider.ChatCompletion(ctx, truncKey, req)
		if bErr == nil {
			t.Fatal("expected stream truncated error")
		}
		if bErr.ExtraFields.RawRequest == nil || bErr.ExtraFields.RawResponse == nil {
			t.Fatalf("expected raw request/response on truncated stream error, got req=%v resp=%v", bErr.ExtraFields.RawRequest, bErr.ExtraFields.RawResponse)
		}
	})
}

func BenchmarkZed_ChatCompletion(b *testing.B) {
	line1 := `{"event":{"type":"response.created","sequence_number":0,"response":{"id":"resp_zed_b","object":"response","model":"gpt-5-nano"}}}`
	line2 := `{"event":{"type":"response.output_text.delta","sequence_number":1,"item_id":"msg_1","output_index":0,"content_index":0,"delta":"Halo"}}`
	line3 := `{"event":{"type":"response.completed","sequence_number":2,"response":{"id":"resp_zed_b","object":"response","model":"gpt-5-nano","status":"completed"}}}`
	line4 := `{"status":"stream_ended"}`
	payload := strings.Join([]string{line1, line2, line3, line4}, "\n") + "\n"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/client/llm_tokens":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"token":"llm-tok-bench"}`))
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"provider":"open_ai","id":"gpt-5-nano","display_name":"GPT-5 Nano"}]}`))
		case "/completions":
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = fmt.Fprint(w, payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	provider, err := zed.NewZedProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{BaseURL: server.URL},
	}, nil)
	if err != nil {
		b.Fatal(err)
	}
	key := schemas.Key{
		ID: "zed-bench-key",
		ZedKeyConfig: &schemas.ZedKeyConfig{
			UserID:         *schemas.NewSecretVar("uid-bench"),
			AccessToken:    *schemas.NewSecretVar("tok-bench"),
			OrganizationID: schemas.NewSecretVar("org-bench"),
		},
	}
	req := &schemas.BifrostChatRequest{
		Model: "gpt-5-nano",
		Input: []schemas.ChatMessage{
			{Role: schemas.ChatMessageRoleUser, Content: &schemas.ChatMessageContent{ContentStr: schemas.Ptr("hi")}},
		},
	}

	b.Run("NoCapture", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ctx := testContext()
			if _, bErr := provider.ChatCompletion(ctx, key, req); bErr != nil {
				b.Fatal(bErr)
			}
		}
	})

	b.Run("WithCapture", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ctx := testContext()
			ctx.SetValue(schemas.BifrostContextKeyCaptureRawRequest, true)
			ctx.SetValue(schemas.BifrostContextKeyCaptureRawResponse, true)
			ctx.SetValue(schemas.BifrostContextKeyDropRawRequestFromClient, true)
			ctx.SetValue(schemas.BifrostContextKeyDropRawResponseFromClient, true)
			if _, bErr := provider.ChatCompletion(ctx, key, req); bErr != nil {
				b.Fatal(bErr)
			}
		}
	})
}
