package kiro

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

const (
	oauthHTTPTimeout      = 15 * time.Second
	oauthSessionTTL       = 10 * time.Minute
	defaultRedirectPort   = 3128
	defaultLoginOption    = "github"
	oauthPollPending      = "pending"
	oauthPollSuccess      = "success"
	oauthPollExpired      = "expired"
	oauthPollError        = "error"
	oauthCallbackPath     = "/oauth/callback"
)

type kiroOAuthSession struct {
	state        string
	codeVerifier string
	redirectURI  string
	authBaseURL  string
	mgmtBaseURL  string
	createdAt    time.Time
	listener     net.Listener
	result       *KiroOAuthPollResult
	done         bool
	mu           sync.Mutex
}

var (
	kiroOAuthPool      sync.Map // state -> *kiroOAuthSession
	latestCodeVerifier sync.Map // "latest" -> string
	oauthClientOnce    sync.Once
	oauthClient        *fasthttp.Client
)

// OAuthFlowClient returns a shared fasthttp.Client for Kiro OAuth calls.
func OAuthFlowClient() *fasthttp.Client {
	oauthClientOnce.Do(func() {
		oauthClient = &fasthttp.Client{
			ReadTimeout:         oauthHTTPTimeout,
			WriteTimeout:        oauthHTTPTimeout,
			MaxConnsPerHost:     50,
			MaxIdleConnDuration: 30 * time.Second,
		}
	})
	return oauthClient
}

func generateRandomBase64URL(numBytes int) string {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return generateUUID()
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func computeCodeChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// StartOAuthFlow starts a Kiro PKCE browser OAuth flow and opens an ephemeral loopback
// listener on 127.0.0.1:0 so local callbacks complete automatically via PollOAuthFlow.
// Remote deployments can also paste the redirect URL into ExchangeOAuthCode.
func StartOAuthFlow(
	ctx context.Context,
	portalBaseURL string,
	authBaseURL string,
	mgmtBaseURL string,
	customRedirectURI string,
) (*KiroOAuthChallenge, *schemas.BifrostError) {
	_ = ctx
	portalBase := resolveURL(portalBaseURL, DefaultPortalBaseURL)
	authBase := resolveURL(authBaseURL, DefaultAuthBaseURL)
	mgmtBase := resolveURL(mgmtBaseURL, DefaultManagementBaseURL)

	state := generateUUID()
	verifier := generateRandomBase64URL(32)
	challenge := computeCodeChallengeS256(verifier)

	var listener net.Listener
	var port int
	customURI := strings.TrimSpace(customRedirectURI)
	if customURI == "" {
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", defaultRedirectPort)); err == nil {
			listener = l
			port = defaultRedirectPort
		} else if l, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
			listener = l
			port = l.Addr().(*net.TCPAddr).Port
		} else {
			port = defaultRedirectPort
		}
	}

	var baseOrigin string
	var callbackURI string
	if customURI != "" {
		trimmed := strings.TrimRight(customURI, "/")
		baseOrigin = strings.TrimSuffix(trimmed, oauthCallbackPath)
		baseOrigin = strings.TrimRight(baseOrigin, "/")
		callbackURI = baseOrigin + oauthCallbackPath
	} else {
		baseOrigin = "http://localhost:" + strconv.Itoa(port)
		callbackURI = baseOrigin + oauthCallbackPath
	}

	session := &kiroOAuthSession{
		state:        state,
		codeVerifier: verifier,
		redirectURI:  callbackURI,
		authBaseURL:  authBase,
		mgmtBaseURL:  mgmtBase,
		createdAt:    time.Now(),
		listener:     listener,
	}
	kiroOAuthPool.Store(state, session)
	latestCodeVerifier.Store("latest", verifier)

	if listener != nil {
		go serveKiroOAuthCallback(session)
	}

	// Kiro portal (app.kiro.dev/signin) appends "/oauth/callback?login_option=<option>"
	// to redirect_uri. We must pass only the base loopback origin to prevent duplicate
	// "/oauth/callback/oauth/callback" path mismatch in Amazon Cognito.
	authURL := portalBase + "/signin?state=" + url.QueryEscape(state) +
		"&code_challenge=" + url.QueryEscape(challenge) +
		"&code_challenge_method=S256" +
		"&redirect_uri=" + url.QueryEscape(baseOrigin) +
		"&redirect_from=kirocli"

	return &KiroOAuthChallenge{
		State:        state,
		AuthURL:      authURL,
		CodeVerifier: verifier,
		RedirectURI:  callbackURI,
		ExpiresIn:    int(oauthSessionTTL.Seconds()),
	}, nil
}

func serveKiroOAuthCallback(session *kiroOAuthSession) {
	mux := http.NewServeMux()
	mux.HandleFunc(oauthCallbackPath, func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRemote(r.RemoteAddr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		q := r.URL.Query()
		if errParam := strings.TrimSpace(q.Get("error")); errParam != "" {
			errDesc := strings.TrimSpace(q.Get("error_description"))
			msg := errParam
			if errDesc != "" {
				msg += ": " + errDesc
			}
			session.mu.Lock()
			session.result = &KiroOAuthPollResult{Status: oauthPollError, Message: msg}
			session.done = true
			session.mu.Unlock()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "<html><body><h2>Kiro authentication failed</h2><p>%s</p></body></html>", html.EscapeString(msg))
			return
		}

		code := strings.TrimSpace(q.Get("code"))
		cbState := strings.TrimSpace(q.Get("state"))
		loginOption := strings.TrimSpace(q.Get("login_option"))
		if code == "" {
			http.Error(w, "missing authorization code", http.StatusBadRequest)
			return
		}
		if cbState != "" && cbState != session.state {
			http.Error(w, "state mismatch", http.StatusBadRequest)
			return
		}

		result, bErr := ExchangeOAuthCode(
			r.Context(),
			OAuthFlowClient(),
			code,
			session.state,
			session.codeVerifier,
			session.redirectURI,
			loginOption,
			session.authBaseURL,
			session.mgmtBaseURL,
		)
		session.mu.Lock()
		if bErr != nil {
			msg := "Kiro token exchange failed"
			if bErr.Error != nil && bErr.Error.Message != "" {
				msg = bErr.Error.Message
			}
			session.result = &KiroOAuthPollResult{Status: oauthPollError, Message: msg}
		} else {
			session.result = result
		}
		session.done = true
		session.mu.Unlock()

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if bErr != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "<html><body><h2>Kiro authentication failed</h2><p>%s</p></body></html>", html.EscapeString(session.result.Message))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "<html><body><h2>Kiro authenticated successfully</h2><p>You can close this tab and return to Bifrost.</p></body></html>")
	})

	server := &http.Server{
		Handler:     mux,
		ReadTimeout: 30 * time.Second,
	}
	go func() {
		time.Sleep(oauthSessionTTL)
		_ = session.listener.Close()
	}()
	_ = server.Serve(session.listener)
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// PollOAuthFlow performs one non-blocking check on an in-flight OAuth session.
func PollOAuthFlow(ctx context.Context, state string) (*KiroOAuthPollResult, *schemas.BifrostError) {
	_ = ctx
	state = strings.TrimSpace(state)
	if state == "" {
		return nil, newConfigurationError("kiro: state is required to poll OAuth flow")
	}

	raw, ok := kiroOAuthPool.Load(state)
	if !ok {
		return &KiroOAuthPollResult{
			Status:  oauthPollExpired,
			Message: "The login session expired. Start over to get a new one.",
		}, nil
	}
	session := raw.(*kiroOAuthSession)
	if time.Since(session.createdAt) > oauthSessionTTL {
		kiroOAuthPool.Delete(state)
		if session.listener != nil {
			_ = session.listener.Close()
		}
		return &KiroOAuthPollResult{
			Status:  oauthPollExpired,
			Message: "The login session expired. Start over to get a new one.",
		}, nil
	}

	session.mu.Lock()
	done := session.done
	res := session.result
	session.mu.Unlock()

	if !done {
		return &KiroOAuthPollResult{Status: oauthPollPending}, nil
	}

	kiroOAuthPool.Delete(state)
	if session.listener != nil {
		_ = session.listener.Close()
	}
	if res == nil {
		return &KiroOAuthPollResult{Status: oauthPollError, Message: "missing OAuth result"}, nil
	}
	return res, nil
}

// GetPendingCodeVerifier returns the stored PKCE verifier for a given state, or empty if absent.
func GetPendingCodeVerifier(state string) (verifier string, redirectURI string) {
	if state != "" {
		if raw, ok := kiroOAuthPool.Load(state); ok {
			s := raw.(*kiroOAuthSession)
			return s.codeVerifier, s.redirectURI
		}
	}
	return "", ""
}

// GetLatestCodeVerifier returns the most recently generated PKCE code verifier.
func GetLatestCodeVerifier() string {
	if raw, ok := latestCodeVerifier.Load("latest"); ok {
		return raw.(string)
	}
	return ""
}

// ExchangeOAuthCode exchanges an authorization code (or full localhost redirect URL)
// at POST /oauth/token and resolves the user's Kiro metadata.
func ExchangeOAuthCode(
	ctx context.Context,
	client *fasthttp.Client,
	rawCodeOrURL string,
	state string,
	codeVerifier string,
	redirectURI string,
	loginOption string,
	authBaseURL string,
	mgmtBaseURL string,
) (*KiroOAuthPollResult, *schemas.BifrostError) {
	_ = ctx
	if client == nil {
		client = OAuthFlowClient()
	}

	code := strings.TrimSpace(rawCodeOrURL)
	if code == "" {
		return nil, newConfigurationError("kiro: authorization code is required")
	}

	// If the operator pasted the full redirect URL, extract code, state, redirect_uri, and login_option.
	if strings.Contains(code, "?") || strings.Contains(code, "code=") {
		parseTarget := code
		if !strings.HasPrefix(parseTarget, "http://") && !strings.HasPrefix(parseTarget, "https://") {
			parseTarget = "http://localhost:" + strconv.Itoa(defaultRedirectPort) + oauthCallbackPath + "?" + strings.TrimPrefix(parseTarget, "?")
		}
		if parsed, err := url.Parse(parseTarget); err == nil {
			q := parsed.Query()
			if c := strings.TrimSpace(q.Get("code")); c != "" {
				code = c
			}
			if s := strings.TrimSpace(q.Get("state")); s != "" && state == "" {
				state = s
			}
			if lo := strings.TrimSpace(q.Get("login_option")); lo != "" && loginOption == "" {
				loginOption = lo
			}
			if redirectURI == "" && parsed.Host != "" {
				redirectURI = parsed.Scheme + "://" + parsed.Host + parsed.Path
			}
		}
	}

	if strings.TrimSpace(codeVerifier) == "" || strings.TrimSpace(redirectURI) == "" {
		pendingVerifier, pendingRedirect := GetPendingCodeVerifier(state)
		if strings.TrimSpace(codeVerifier) == "" {
			codeVerifier = pendingVerifier
		}
		if strings.TrimSpace(redirectURI) == "" {
			redirectURI = pendingRedirect
		}
	}
	if strings.TrimSpace(codeVerifier) == "" {
		codeVerifier = GetLatestCodeVerifier()
	}
	if strings.TrimSpace(codeVerifier) == "" {
		return nil, newConfigurationError("kiro: code_verifier is required to exchange the authorization code")
	}
	if strings.TrimSpace(redirectURI) == "" {
		redirectURI = "http://localhost:" + strconv.Itoa(defaultRedirectPort) + oauthCallbackPath
	} else if !strings.Contains(redirectURI, oauthCallbackPath) {
		redirectURI = strings.TrimRight(redirectURI, "/") + oauthCallbackPath
	}

	// Kiro /oauth/token expects redirect_uri to include ?login_option=<github|google>.
	finalRedirectURI := ensureLoginOptionQuery(redirectURI, loginOption)

	payload := KiroOAuthTokenRequest{
		Code:         code,
		CodeVerifier: codeVerifier,
		RedirectURI:  finalRedirectURI,
	}
	body, err := sonic.Marshal(payload)
	if err != nil {
		return nil, newConfigurationError(fmt.Sprintf("kiro: failed to marshal token exchange request: %v", err))
	}

	authBase := resolveURL(authBaseURL, DefaultAuthBaseURL)
	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.SetRequestURI(authBase + "/oauth/token")
	req.Header.SetMethod(fasthttp.MethodPost)
	req.Header.SetContentType("application/json")
	req.Header.Set("User-Agent", DefaultAuthUserAgent)
	req.Header.Set("Accept", "*/*")
	req.SetBody(body)

	if err := client.DoTimeout(req, resp, oauthHTTPTimeout); err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("kiro: failed to reach auth service: %v", err)},
		}
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, ParseKiroError(resp, schemas.RequestType("oauth_token"), "")
	}

	var tokenResp KiroOAuthTokenResponse
	if err := sonic.Unmarshal(resp.Body(), &tokenResp); err != nil {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("kiro: failed to parse token exchange response: %v", err)},
		}
	}
	if strings.TrimSpace(tokenResp.AccessToken) == "" || strings.TrimSpace(tokenResp.RefreshToken) == "" {
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error:      &schemas.ErrorField{Message: "kiro: token exchange response missing accessToken or refreshToken"},
		}
	}

	profileARN := strings.TrimSpace(tokenResp.ProfileARN)
	if profileARN == "" {
		profileARN = DefaultProfileARN
	}

	var userID, email string
	if limits, err := FetchUsageLimits(ctx, client, tokenResp.AccessToken, profileARN, mgmtBaseURL); err == nil && limits != nil && limits.UserInfo != nil {
		userID = strings.TrimSpace(limits.UserInfo.UserID)
		email = strings.TrimSpace(limits.UserInfo.Email)
	}

	return &KiroOAuthPollResult{
		Status:       oauthPollSuccess,
		RefreshToken: tokenResp.RefreshToken,
		AccessToken:  tokenResp.AccessToken,
		ProfileARN:   profileARN,
		UserID:       userID,
		Email:        email,
		ExpiresIn:    tokenResp.ExpiresIn,
	}, nil
}

func ensureLoginOptionQuery(redirectURI, loginOption string) string {
	u, err := url.Parse(strings.TrimSpace(redirectURI))
	if err != nil {
		return redirectURI
	}
	q := u.Query()
	if q.Get("login_option") == "" {
		opt := strings.TrimSpace(loginOption)
		if opt == "" {
			opt = defaultLoginOption
		}
		q.Set("login_option", opt)
		u.RawQuery = q.Encode()
	}
	return u.String()
}

// RefreshAccessToken exchanges a refreshToken at POST /refreshToken for a new accessToken and rotated refreshToken.
func RefreshAccessToken(
	ctx context.Context,
	client *fasthttp.Client,
	refreshToken string,
	authBaseURL string,
) (accessToken string, newRefreshToken string, profileARN string, expiresIn int, bErr *schemas.BifrostError) {
	_ = ctx
	if strings.TrimSpace(refreshToken) == "" {
		return "", "", "", 0, newConfigurationError("kiro: refresh token is required")
	}
	if client == nil {
		client = OAuthFlowClient()
	}

	body, err := sonic.Marshal(KiroRefreshTokenRequest{RefreshToken: strings.TrimSpace(refreshToken)})
	if err != nil {
		return "", "", "", 0, newConfigurationError(fmt.Sprintf("kiro: failed to marshal refresh request: %v", err))
	}

	authBase := resolveURL(authBaseURL, DefaultAuthBaseURL)
	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.SetRequestURI(authBase + "/refreshToken")
	req.Header.SetMethod(fasthttp.MethodPost)
	req.Header.SetContentType("application/json")
	req.Header.Set("User-Agent", DefaultAuthUserAgent)
	req.Header.Set("Accept", "*/*")
	req.SetBody(body)

	if err := client.DoTimeout(req, resp, oauthHTTPTimeout); err != nil {
		return "", "", "", 0, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("kiro: failed to reach token refresh endpoint: %v", err)},
		}
	}
	if resp.StatusCode() != http.StatusOK {
		return "", "", "", 0, ParseKiroError(resp, schemas.RequestType("token_refresh"), "")
	}

	var tokenResp KiroOAuthTokenResponse
	if err := sonic.Unmarshal(resp.Body(), &tokenResp); err != nil {
		return "", "", "", 0, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error:      &schemas.ErrorField{Message: fmt.Sprintf("kiro: failed to parse token refresh response: %v", err)},
		}
	}
	if strings.TrimSpace(tokenResp.AccessToken) == "" {
		return "", "", "", 0, &schemas.BifrostError{
			StatusCode: schemas.Ptr(http.StatusBadGateway),
			Error:      &schemas.ErrorField{Message: "kiro: token refresh response missing accessToken"},
		}
	}

	return tokenResp.AccessToken, tokenResp.RefreshToken, tokenResp.ProfileARN, tokenResp.ExpiresIn, nil
}

// FetchUsageLimits queries AmazonCodeWhispererService.GetUsageLimits on management.us-east-1.kiro.dev.
func FetchUsageLimits(
	ctx context.Context,
	client *fasthttp.Client,
	accessToken string,
	profileARN string,
	mgmtBaseURL string,
) (*KiroGetUsageLimitsResponse, error) {
	_ = ctx
	if client == nil {
		client = OAuthFlowClient()
	}
	if strings.TrimSpace(profileARN) == "" {
		profileARN = DefaultProfileARN
	}
	mgmtBase := resolveURL(mgmtBaseURL, DefaultManagementBaseURL)

	payload := KiroGetUsageLimitsRequest{
		ProfileARN:      profileARN,
		Origin:          DefaultOrigin,
		IsEmailRequired: true,
	}
	body, err := sonic.Marshal(payload)
	if err != nil {
		return nil, err
	}

	reqURL := mgmtBase + "/?profileArn=" + url.QueryEscape(profileARN) + "&origin=" + DefaultOrigin + "&isEmailRequired=true"
	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	req.SetRequestURI(reqURL)
	req.Header.SetMethod(fasthttp.MethodPost)
	SetManagementHeaders(req, accessToken)
	req.SetBody(body)

	if err := client.DoTimeout(req, resp, oauthHTTPTimeout); err != nil {
		return nil, err
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, fmt.Errorf("kiro get usage limits returned HTTP %d", resp.StatusCode())
	}

	var out KiroGetUsageLimitsResponse
	if err := sonic.Unmarshal(resp.Body(), &out); err != nil {
		return nil, err
	}
	return &out, nil
}
