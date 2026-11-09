package traycer

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/sonic"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/providers/utils/tokencache"
	schemas "github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

type traycerRotationState struct {
	mu               sync.Mutex
	knownRefresh     map[string]struct{}
	rotatedRefresh   string
	lastAccessToken  string
	skipInitialToken bool
}

// TraycerProvider implements the schemas.Provider interface for Traycer.
type TraycerProvider struct {
	logger               schemas.Logger
	client               *fasthttp.Client
	streamingClient      *fasthttp.Client
	networkConfig        schemas.NetworkConfig
	sendBackRawRequest   bool
	sendBackRawResponse  bool
	customProviderConfig *schemas.CustomProviderConfig
	keyCredentialUpdater schemas.KeyCredentialUpdater
	tokens               *tokencache.Cache[string]
	rotationStates       sync.Map // cacheKey -> *traycerRotationState
	authnBaseURL         string
}

// NewTraycerProvider creates a new Traycer provider instance.
func NewTraycerProvider(config *schemas.ProviderConfig, logger schemas.Logger) (*TraycerProvider, error) {
	config.CheckAndSetDefaults()

	requestTimeout := time.Second * time.Duration(config.NetworkConfig.DefaultRequestTimeoutInSeconds)
	client := &fasthttp.Client{
		ReadTimeout:         requestTimeout,
		WriteTimeout:        requestTimeout,
		MaxConnsPerHost:     config.NetworkConfig.MaxConnsPerHost,
		MaxIdleConnDuration: time.Second * time.Duration(config.NetworkConfig.KeepAliveTimeoutInSeconds),
		MaxConnWaitTimeout:  requestTimeout,
		MaxConnDuration:     time.Second * time.Duration(schemas.DefaultMaxConnDurationInSeconds),
		ConnPoolStrategy:    fasthttp.FIFO,
	}

	client = providerUtils.ConfigureProxy(client, config.ProxyConfig, logger)
	client = providerUtils.ConfigureDialer(client, config.NetworkConfig.AllowPrivateNetwork)
	client = providerUtils.ConfigureTLS(client, config.NetworkConfig, logger)
	streamingClient := providerUtils.BuildStreamingClient(client)

	if config.NetworkConfig.BaseURL == "" {
		config.NetworkConfig.BaseURL = DefaultServerBaseURL
	}
	config.NetworkConfig.BaseURL = strings.TrimRight(config.NetworkConfig.BaseURL, "/")

	authnBase := DefaultAuthnBaseURL
	if envAuthn := os.Getenv("TRAYCER_AUTHN_BASE_URL"); envAuthn != "" {
		authnBase = envAuthn
	}

	return &TraycerProvider{
		logger:               logger,
		client:               client,
		streamingClient:      streamingClient,
		networkConfig:        config.NetworkConfig,
		sendBackRawRequest:   config.SendBackRawRequest,
		sendBackRawResponse:  config.SendBackRawResponse,
		customProviderConfig: config.CustomProviderConfig,
		keyCredentialUpdater: config.KeyCredentialUpdater,
		tokens:               tokencache.New[string](tokencache.Options{}),
		authnBaseURL:         authnBase,
	}, nil
}

// GetProviderKey returns the provider identifier for Traycer.
func (provider *TraycerProvider) GetProviderKey() schemas.ModelProvider {
	return schemas.Traycer
}

func (provider *TraycerProvider) getRotationState(cacheKey string) *traycerRotationState {
	if existing, ok := provider.rotationStates.Load(cacheKey); ok {
		return existing.(*traycerRotationState)
	}
	actual, _ := provider.rotationStates.LoadOrStore(cacheKey, &traycerRotationState{})
	return actual.(*traycerRotationState)
}

func extractKeyCredentials(key schemas.Key) (string, string) {
	explicitVal := strings.TrimSpace(key.Value.GetValue())
	var explicitRefresh string
	if key.TraycerKeyConfig != nil {
		if acc := strings.TrimSpace(key.TraycerKeyConfig.AccessToken.GetValue()); acc != "" {
			explicitVal = acc
		}
		explicitRefresh = strings.TrimSpace(key.TraycerKeyConfig.RefreshToken.GetValue())
	}
	return ResolveInitialToken(explicitVal, explicitRefresh)
}

// invalidateAccessToken evicts a cached OAuth access token after an upstream 401 so
// the next resolveAccessToken call forces a fresh token exchange via the refresh token.
func (provider *TraycerProvider) invalidateAccessToken(key schemas.Key) bool {
	_, refreshToken := extractKeyCredentials(key)
	if refreshToken == "" {
		return false
	}
	cacheKey := traycerCacheKey(key, refreshToken)
	rotState := provider.getRotationState(cacheKey)
	rotState.mu.Lock()
	rotState.skipInitialToken = true
	rotState.mu.Unlock()
	provider.tokens.Invalidate(cacheKey)
	return true
}

func isUnauthorizedError(bErr *schemas.BifrostError) bool {
	return bErr != nil && bErr.StatusCode != nil && *bErr.StatusCode == fasthttp.StatusUnauthorized
}

// resolveAccessToken resolves a valid JWT access token for the request.
func (provider *TraycerProvider) resolveAccessToken(ctx *schemas.BifrostContext, key schemas.Key) (string, *schemas.BifrostError) {
	token, refreshToken := extractKeyCredentials(key)

	// If no refresh token is available, return the static/environment token if present
	if refreshToken == "" {
		if token != "" {
			return token, nil
		}
		return "", &schemas.BifrostError{
			StatusCode: &[]int{fasthttp.StatusUnauthorized}[0],
			Error:      &schemas.ErrorField{Message: "traycer: no credentials found. Please sign in via device authorization or provide an access token."},
		}
	}

	// Use tokencache to exchange or refresh the token
	cacheKey := traycerCacheKey(key, refreshToken)

	entry, bErr := provider.tokens.Get(ctx, cacheKey, func(c context.Context, prev *tokencache.Entry[string]) (*tokencache.Entry[string], *schemas.BifrostError) {
		rotState := provider.getRotationState(cacheKey)
		rotState.mu.Lock()
		if rotState.knownRefresh == nil {
			rotState.knownRefresh = make(map[string]struct{})
		}
		if _, known := rotState.knownRefresh[refreshToken]; !known {
			if len(rotState.knownRefresh) > 0 {
				// A genuinely new refresh token was configured on this key (e.g. re-login).
				rotState.knownRefresh = make(map[string]struct{})
				rotState.rotatedRefresh = ""
				rotState.lastAccessToken = ""
				rotState.skipInitialToken = false
			}
			rotState.knownRefresh[refreshToken] = struct{}{}
		}
		activeRefresh := refreshToken
		if rotState.rotatedRefresh != "" {
			activeRefresh = rotState.rotatedRefresh
		}
		lastToken := rotState.lastAccessToken
		skipInitial := rotState.skipInitialToken
		rotState.mu.Unlock()

		if prev != nil && prev.Value != "" {
			lastToken = prev.Value
		} else if lastToken == "" {
			lastToken = token
		}

		// If initial token is unexpired, has not been invalidated, and we have not rotated yet, use it directly
		if prev == nil && !skipInitial && activeRefresh == refreshToken && token != "" {
			if exp, ok := parseJWTExpiry(token); ok && time.Until(exp) > 60*time.Second {
				return &tokencache.Entry[string]{
					Value:     token,
					ExpiresAt: exp,
					RefreshAt: exp.Add(-60 * time.Second),
				}, nil
			}
		}

		newAccess, newRefresh, err := RefreshAccessToken(c, provider.client, activeRefresh, lastToken, provider.authnBaseURL)
		if err != nil {
			// Only fall back to initial token if it has not been invalidated and is actually unexpired
			if !skipInitial && token != "" {
				if exp, ok := parseJWTExpiry(token); ok && time.Until(exp) > 60*time.Second {
					return &tokencache.Entry[string]{
						Value:     token,
						ExpiresAt: exp,
						RefreshAt: exp.Add(-60 * time.Second),
					}, nil
				}
			}
			return nil, err
		}

		persistedRefresh := activeRefresh
		if trimmed := strings.TrimSpace(newRefresh); trimmed != "" {
			persistedRefresh = trimmed
		}

		rotState.mu.Lock()
		if rotState.knownRefresh == nil {
			rotState.knownRefresh = make(map[string]struct{})
		}
		rotState.knownRefresh[activeRefresh] = struct{}{}
		rotState.knownRefresh[persistedRefresh] = struct{}{}
		rotState.rotatedRefresh = persistedRefresh
		rotState.lastAccessToken = newAccess
		rotState.skipInitialToken = true
		rotState.mu.Unlock()

		if provider.keyCredentialUpdater != nil && key.ID != "" && (persistedRefresh != "" || newAccess != "") {
			go func(kID, rTok, aTok string) {
				_ = provider.keyCredentialUpdater(context.Background(), schemas.Traycer, kID, schemas.KeyCredentialUpdate{
					RefreshToken: rTok,
					AccessToken:  aTok,
				})
			}(key.ID, persistedRefresh, newAccess)
		}

		expiresAt := extractJWTExpiry(newAccess)
		return &tokencache.Entry[string]{
			Value:     newAccess,
			ExpiresAt: expiresAt,
			RefreshAt: expiresAt.Add(-60 * time.Second),
		}, nil
	})

	if bErr != nil {
		return "", bErr
	}
	return entry.Value, nil
}

func traycerCacheKey(key schemas.Key, refreshToken string) string {
	if id := strings.TrimSpace(key.ID); id != "" {
		return "traycer:key:" + id
	}
	h := sha256.New()
	h.Write([]byte(refreshToken))
	return "traycer:rt:" + hex.EncodeToString(h.Sum(nil))
}

func parseJWTExpiry(token string) (time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) >= 2 {
		payloadSegment := parts[1]
		if data, err := base64.RawURLEncoding.DecodeString(payloadSegment); err == nil {
			var claims struct {
				Exp int64 `json:"exp"`
			}
			if err := sonic.Unmarshal(data, &claims); err == nil && claims.Exp > 0 {
				return time.Unix(claims.Exp, 0), true
			}
		} else {
			switch len(payloadSegment) % 4 {
			case 2:
				payloadSegment += "=="
			case 3:
				payloadSegment += "="
			}
			if data, err := base64.URLEncoding.DecodeString(payloadSegment); err == nil {
				var claims struct {
					Exp int64 `json:"exp"`
				}
				if err := sonic.Unmarshal(data, &claims); err == nil && claims.Exp > 0 {
					return time.Unix(claims.Exp, 0), true
				}
			}
		}
	}
	return time.Time{}, false
}

func extractJWTExpiry(token string) time.Time {
	if exp, ok := parseJWTExpiry(token); ok {
		return exp
	}
	// Fallback: 15 minutes from now
	return time.Now().Add(15 * time.Minute)
}

// Unsupported or Unimplemented schemas.Provider methods

func (provider *TraycerProvider) ModelRetrieve(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostModelRetrieveRequest) (*schemas.BifrostModelRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("model retrieve", provider.GetProviderKey())
}

func (provider *TraycerProvider) TextCompletion(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostTextCompletionRequest) (*schemas.BifrostTextCompletionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("text completion", provider.GetProviderKey())
}

func (provider *TraycerProvider) TextCompletionStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostTextCompletionRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("text completion stream", provider.GetProviderKey())
}

func (provider *TraycerProvider) Responses(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostResponsesResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("responses", provider.GetProviderKey())
}

func (provider *TraycerProvider) ResponsesStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostResponsesRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("responses stream", provider.GetProviderKey())
}

func (provider *TraycerProvider) Embedding(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostEmbeddingRequest) (*schemas.BifrostEmbeddingResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("embedding", provider.GetProviderKey())
}

func (provider *TraycerProvider) Speech(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostSpeechRequest) (*schemas.BifrostSpeechResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("speech", provider.GetProviderKey())
}

func (provider *TraycerProvider) SpeechStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostSpeechRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("speech stream", provider.GetProviderKey())
}

func (provider *TraycerProvider) Transcription(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostTranscriptionRequest) (*schemas.BifrostTranscriptionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("transcription", provider.GetProviderKey())
}

func (provider *TraycerProvider) TranscriptionStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostTranscriptionRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("transcription stream", provider.GetProviderKey())
}

func (provider *TraycerProvider) Rerank(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostRerankRequest) (*schemas.BifrostRerankResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("rerank", provider.GetProviderKey())
}

func (provider *TraycerProvider) Decision(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostDecisionRequest) (*schemas.BifrostDecisionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("decision", provider.GetProviderKey())
}

func (provider *TraycerProvider) OCR(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostOCRRequest) (*schemas.BifrostOCRResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("ocr", provider.GetProviderKey())
}

func (provider *TraycerProvider) ImageGeneration(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostImageGenerationRequest) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("image generation", provider.GetProviderKey())
}

func (provider *TraycerProvider) ImageGenerationStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostImageGenerationRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("image generation stream", provider.GetProviderKey())
}

func (provider *TraycerProvider) ImageEdit(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostImageEditRequest) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("image edit", provider.GetProviderKey())
}

func (provider *TraycerProvider) ImageEditStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostImageEditRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("image edit stream", provider.GetProviderKey())
}

func (provider *TraycerProvider) ImageVariation(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostImageVariationRequest) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("image variation", provider.GetProviderKey())
}

func (provider *TraycerProvider) VideoGeneration(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoGenerationRequest) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("video generation", provider.GetProviderKey())
}

func (provider *TraycerProvider) VideoEdit(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoEditRequest) (*schemas.BifrostVideoEditResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("video edit", provider.GetProviderKey())
}

func (provider *TraycerProvider) VideoRetrieve(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoRetrieveRequest) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("video retrieve", provider.GetProviderKey())
}

func (provider *TraycerProvider) VideoDownload(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoDownloadRequest) (*schemas.BifrostVideoDownloadResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("video download", provider.GetProviderKey())
}

func (provider *TraycerProvider) VideoDelete(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoDeleteRequest) (*schemas.BifrostVideoDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("video delete", provider.GetProviderKey())
}

func (provider *TraycerProvider) VideoList(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoListRequest) (*schemas.BifrostVideoListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("video list", provider.GetProviderKey())
}

func (provider *TraycerProvider) VideoRemix(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoRemixRequest) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("video remix", provider.GetProviderKey())
}

func (provider *TraycerProvider) BatchCreate(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostBatchCreateRequest) (*schemas.BifrostBatchCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("batch create", provider.GetProviderKey())
}

func (provider *TraycerProvider) BatchList(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostBatchListRequest) (*schemas.BifrostBatchListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("batch list", provider.GetProviderKey())
}

func (provider *TraycerProvider) BatchRetrieve(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostBatchRetrieveRequest) (*schemas.BifrostBatchRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("batch retrieve", provider.GetProviderKey())
}

func (provider *TraycerProvider) BatchCancel(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostBatchCancelRequest) (*schemas.BifrostBatchCancelResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("batch cancel", provider.GetProviderKey())
}

func (provider *TraycerProvider) BatchDelete(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostBatchDeleteRequest) (*schemas.BifrostBatchDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("batch delete", provider.GetProviderKey())
}

func (provider *TraycerProvider) BatchResults(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostBatchResultsRequest) (*schemas.BifrostBatchResultsResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("batch results", provider.GetProviderKey())
}

func (provider *TraycerProvider) FileUpload(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostFileUploadRequest) (*schemas.BifrostFileUploadResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("file upload", provider.GetProviderKey())
}

func (provider *TraycerProvider) FileList(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostFileListRequest) (*schemas.BifrostFileListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("file list", provider.GetProviderKey())
}

func (provider *TraycerProvider) FileRetrieve(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostFileRetrieveRequest) (*schemas.BifrostFileRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("file retrieve", provider.GetProviderKey())
}

func (provider *TraycerProvider) FileDelete(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostFileDeleteRequest) (*schemas.BifrostFileDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("file delete", provider.GetProviderKey())
}

func (provider *TraycerProvider) FileContent(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostFileContentRequest) (*schemas.BifrostFileContentResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("file content", provider.GetProviderKey())
}

func (provider *TraycerProvider) CachedContentCreate(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostCachedContentCreateRequest) (*schemas.BifrostCachedContentCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("cached content create", provider.GetProviderKey())
}

func (provider *TraycerProvider) CachedContentList(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostCachedContentListRequest) (*schemas.BifrostCachedContentListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("cached content list", provider.GetProviderKey())
}

func (provider *TraycerProvider) CachedContentRetrieve(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostCachedContentRetrieveRequest) (*schemas.BifrostCachedContentRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("cached content retrieve", provider.GetProviderKey())
}

func (provider *TraycerProvider) CachedContentUpdate(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostCachedContentUpdateRequest) (*schemas.BifrostCachedContentUpdateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("cached content update", provider.GetProviderKey())
}

func (provider *TraycerProvider) CachedContentDelete(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostCachedContentDeleteRequest) (*schemas.BifrostCachedContentDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("cached content delete", provider.GetProviderKey())
}

func (provider *TraycerProvider) CountTokens(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("count tokens", provider.GetProviderKey())
}

func (provider *TraycerProvider) Compaction(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostCompactionRequest) (*schemas.BifrostCompactionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("compaction", provider.GetProviderKey())
}

func (provider *TraycerProvider) ContainerCreate(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostContainerCreateRequest) (*schemas.BifrostContainerCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("container create", provider.GetProviderKey())
}

func (provider *TraycerProvider) ContainerList(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerListRequest) (*schemas.BifrostContainerListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("container list", provider.GetProviderKey())
}

func (provider *TraycerProvider) ContainerRetrieve(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerRetrieveRequest) (*schemas.BifrostContainerRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("container retrieve", provider.GetProviderKey())
}

func (provider *TraycerProvider) ContainerDelete(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerDeleteRequest) (*schemas.BifrostContainerDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("container delete", provider.GetProviderKey())
}

func (provider *TraycerProvider) ContainerFileCreate(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostContainerFileCreateRequest) (*schemas.BifrostContainerFileCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("container file create", provider.GetProviderKey())
}

func (provider *TraycerProvider) ContainerFileList(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerFileListRequest) (*schemas.BifrostContainerFileListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("container file list", provider.GetProviderKey())
}

func (provider *TraycerProvider) ContainerFileRetrieve(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerFileRetrieveRequest) (*schemas.BifrostContainerFileRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("container file retrieve", provider.GetProviderKey())
}

func (provider *TraycerProvider) ContainerFileContent(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerFileContentRequest) (*schemas.BifrostContainerFileContentResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("container file content", provider.GetProviderKey())
}

func (provider *TraycerProvider) ContainerFileDelete(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerFileDeleteRequest) (*schemas.BifrostContainerFileDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("container file delete", provider.GetProviderKey())
}

func (provider *TraycerProvider) Passthrough(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostPassthroughRequest) (*schemas.BifrostPassthroughResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("passthrough", provider.GetProviderKey())
}

func (provider *TraycerProvider) PassthroughStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostPassthroughRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError("passthrough stream", provider.GetProviderKey())
}
