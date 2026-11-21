package kiro

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"sync"
	"time"

	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/providers/utils/tokencache"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

type kiroTokenEntry struct {
	AccessToken string
	ProfileARN  string
}

type kiroRotationState struct {
	mu               sync.Mutex
	knownRefresh     map[string]struct{}
	rotatedRefresh   string
	lastAccessToken  string
	lastProfileARN   string
	skipInitialToken bool
}

// KiroProvider implements the schemas.Provider interface for Kiro.
type KiroProvider struct {
	logger               schemas.Logger
	client               *fasthttp.Client
	streamingClient      *fasthttp.Client
	networkConfig        schemas.NetworkConfig
	sendBackRawRequest   bool
	sendBackRawResponse  bool
	customProviderConfig *schemas.CustomProviderConfig
	keyCredentialUpdater schemas.KeyCredentialUpdater
	tokens               *tokencache.Cache[*kiroTokenEntry]
	rotationStates       sync.Map // cacheKey -> *kiroRotationState
	authBaseURL          string
	managementBaseURL    string
}

// NewKiroProvider creates and initializes a new KiroProvider instance.
func NewKiroProvider(config *schemas.ProviderConfig, logger schemas.Logger) (*KiroProvider, error) {
	if config == nil {
		config = &schemas.ProviderConfig{}
	}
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
		config.NetworkConfig.BaseURL = DefaultRuntimeBaseURL
	}
	config.NetworkConfig.BaseURL = strings.TrimRight(config.NetworkConfig.BaseURL, "/")

	authBase := DefaultAuthBaseURL
	if envAuth := os.Getenv("KIRO_AUTH_BASE_URL"); envAuth != "" {
		authBase = strings.TrimRight(envAuth, "/")
	}
	mgmtBase := DefaultManagementBaseURL
	if envMgmt := os.Getenv("KIRO_MANAGEMENT_BASE_URL"); envMgmt != "" {
		mgmtBase = strings.TrimRight(envMgmt, "/")
	}

	return &KiroProvider{
		logger:               logger,
		client:               client,
		streamingClient:      streamingClient,
		networkConfig:        config.NetworkConfig,
		sendBackRawRequest:   config.SendBackRawRequest,
		sendBackRawResponse:  config.SendBackRawResponse,
		customProviderConfig: config.CustomProviderConfig,
		keyCredentialUpdater: config.KeyCredentialUpdater,
		tokens:               tokencache.New[*kiroTokenEntry](tokencache.Options{}),
		authBaseURL:          authBase,
		managementBaseURL:    mgmtBase,
	}, nil
}

// GetProviderKey returns the provider identifier for Kiro.
func (provider *KiroProvider) GetProviderKey() schemas.ModelProvider {
	return schemas.Kiro
}

func (provider *KiroProvider) getRotationState(cacheKey string) *kiroRotationState {
	if existing, ok := provider.rotationStates.Load(cacheKey); ok {
		return existing.(*kiroRotationState)
	}
	actual, _ := provider.rotationStates.LoadOrStore(cacheKey, &kiroRotationState{})
	return actual.(*kiroRotationState)
}

func extractKeyCredentials(key schemas.Key) (accessToken, refreshToken, profileARN string) {
	accessToken = strings.TrimSpace(key.Value.GetValue())
	if key.KiroKeyConfig != nil {
		if acc := strings.TrimSpace(key.KiroKeyConfig.AccessToken.GetValue()); acc != "" {
			accessToken = acc
		}
		refreshToken = strings.TrimSpace(key.KiroKeyConfig.RefreshToken.GetValue())
		profileARN = strings.TrimSpace(key.KiroKeyConfig.ProfileARN.GetValue())
	}
	if profileARN == "" {
		profileARN = DefaultProfileARN
	}
	return accessToken, refreshToken, profileARN
}

func kiroCacheKey(key schemas.Key, refreshToken string) string {
	if id := strings.TrimSpace(key.ID); id != "" {
		return "kiro:key:" + id
	}
	h := sha256.New()
	h.Write([]byte(refreshToken))
	return "kiro:rt:" + hex.EncodeToString(h.Sum(nil))
}

func isUnauthorizedError(bErr *schemas.BifrostError) bool {
	if bErr == nil {
		return false
	}
	if bErr.StatusCode != nil && (*bErr.StatusCode == fasthttp.StatusUnauthorized || *bErr.StatusCode == fasthttp.StatusForbidden) {
		return true
	}
	if bErr.Error != nil {
		msg := strings.ToLower(bErr.Error.Message)
		errType := ""
		if bErr.Error.Type != nil {
			errType = strings.ToLower(*bErr.Error.Type)
		}
		combined := msg + " " + errType
		if strings.Contains(combined, "accessdenied") || strings.Contains(combined, "invalid token") || strings.Contains(combined, "unauthorized") || strings.Contains(combined, "expiredtoken") {
			return true
		}
	}
	return false
}

// invalidateAccessToken evicts a cached OAuth access token after an upstream 401/403
// so the next resolveCredentials call forces a fresh /refreshToken exchange.
func (provider *KiroProvider) invalidateAccessToken(key schemas.Key) bool {
	_, refreshToken, _ := extractKeyCredentials(key)
	if refreshToken == "" {
		return false
	}
	cacheKey := kiroCacheKey(key, refreshToken)
	rotState := provider.getRotationState(cacheKey)
	rotState.mu.Lock()
	rotState.skipInitialToken = true
	rotState.mu.Unlock()
	provider.tokens.Invalidate(cacheKey)
	return true
}

func (provider *KiroProvider) resolveCredentials(ctx *schemas.BifrostContext, key schemas.Key) (*kiroTokenEntry, *schemas.BifrostError) {
	accessToken, refreshToken, profileARN := extractKeyCredentials(key)

	if refreshToken == "" {
		if accessToken != "" {
			return &kiroTokenEntry{
				AccessToken: accessToken,
				ProfileARN:  profileARN,
			}, nil
		}
		return nil, &schemas.BifrostError{
			StatusCode: schemas.Ptr(fasthttp.StatusUnauthorized),
			Error:      &schemas.ErrorField{Message: "kiro: no credentials found. Please sign in via OAuth or provide an access token."},
		}
	}

	cacheKey := kiroCacheKey(key, refreshToken)
	entry, bErr := provider.tokens.Get(ctx, cacheKey, func(c context.Context, prev *tokencache.Entry[*kiroTokenEntry]) (*tokencache.Entry[*kiroTokenEntry], *schemas.BifrostError) {
		rotState := provider.getRotationState(cacheKey)
		rotState.mu.Lock()
		if rotState.knownRefresh == nil {
			rotState.knownRefresh = make(map[string]struct{})
		}
		if _, known := rotState.knownRefresh[refreshToken]; !known {
			if len(rotState.knownRefresh) > 0 {
				rotState.knownRefresh = make(map[string]struct{})
				rotState.rotatedRefresh = ""
				rotState.lastAccessToken = ""
				rotState.lastProfileARN = ""
				rotState.skipInitialToken = false
			}
			rotState.knownRefresh[refreshToken] = struct{}{}
		}
		activeRefresh := refreshToken
		if rotState.rotatedRefresh != "" {
			activeRefresh = rotState.rotatedRefresh
		}
		skipInitial := rotState.skipInitialToken
		rotState.mu.Unlock()

		// If this is the initial lookup and we already have an access token that hasn't been invalidated,
		// refresh proactively only if prev is nil and skipInitial is true, or if no accessToken was provided.
		// Kiro accessTokens are opaque (aoaAAAA...) with 3600s TTL, so we only use the initial accessToken
		// once if provided and not yet invalidated, or refresh immediately when absent.
		if prev == nil && !skipInitial && activeRefresh == refreshToken && accessToken != "" {
			// Refresh immediately if no expiry is known? Wait: on initial OAuth login, accessToken is fresh for 3600s.
			// We cache it for 50 minutes (or until invalidated on 401).
			expiresAt := time.Now().Add(50 * time.Minute)
			return &tokencache.Entry[*kiroTokenEntry]{
				Value: &kiroTokenEntry{
					AccessToken: accessToken,
					ProfileARN:  profileARN,
				},
				ExpiresAt: expiresAt,
				RefreshAt: expiresAt.Add(-5 * time.Minute),
			}, nil
		}

		newAccess, newRefresh, newProfileARN, expiresIn, err := RefreshAccessToken(c, provider.client, activeRefresh, provider.authBaseURL)
		if err != nil {
			return nil, err
		}

		resolvedProfile := profileARN
		if strings.TrimSpace(newProfileARN) != "" {
			resolvedProfile = strings.TrimSpace(newProfileARN)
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
		rotState.lastProfileARN = resolvedProfile
		rotState.skipInitialToken = true
		rotState.mu.Unlock()

		if provider.keyCredentialUpdater != nil && key.ID != "" && (persistedRefresh != "" || newAccess != "") {
			go func(kID, rTok, aTok string) {
				_ = provider.keyCredentialUpdater(context.Background(), schemas.Kiro, kID, schemas.KeyCredentialUpdate{
					RefreshToken: rTok,
					AccessToken:  aTok,
				})
			}(key.ID, persistedRefresh, newAccess)
		}

		ttl := 55 * time.Minute
		if expiresIn > 120 {
			ttl = time.Duration(expiresIn-60) * time.Second
		}
		expiresAt := time.Now().Add(ttl)
		return &tokencache.Entry[*kiroTokenEntry]{
			Value: &kiroTokenEntry{
				AccessToken: newAccess,
				ProfileARN:  resolvedProfile,
			},
			ExpiresAt: expiresAt,
			RefreshAt: expiresAt.Add(-5 * time.Minute),
		}, nil
	})

	if bErr != nil {
		return nil, bErr
	}
	return entry.Value, nil
}

// Unsupported schemas.Provider methods

func (provider *KiroProvider) ModelRetrieve(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostModelRetrieveRequest) (*schemas.BifrostModelRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ModelRetrieveRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) TextCompletion(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostTextCompletionRequest) (*schemas.BifrostTextCompletionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TextCompletionRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) TextCompletionStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostTextCompletionRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TextCompletionStreamRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) Embedding(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostEmbeddingRequest) (*schemas.BifrostEmbeddingResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.EmbeddingRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) Speech(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostSpeechRequest) (*schemas.BifrostSpeechResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.SpeechRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) SpeechStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostSpeechRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.SpeechStreamRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) Transcription(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostTranscriptionRequest) (*schemas.BifrostTranscriptionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TranscriptionRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) TranscriptionStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostTranscriptionRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.TranscriptionStreamRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ImageGeneration(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostImageGenerationRequest) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageGenerationRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ImageGenerationStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostImageGenerationRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageGenerationStreamRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ImageEdit(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostImageEditRequest) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageEditRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ImageEditStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostImageEditRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageEditStreamRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ImageVariation(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostImageVariationRequest) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ImageVariationRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) VideoGeneration(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoGenerationRequest) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoGenerationRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) VideoRetrieve(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoRetrieveRequest) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoRetrieveRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) VideoDownload(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoDownloadRequest) (*schemas.BifrostVideoDownloadResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoDownloadRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) VideoDelete(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoDeleteRequest) (*schemas.BifrostVideoDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoDeleteRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) VideoList(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoListRequest) (*schemas.BifrostVideoListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoListRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) VideoRemix(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoRemixRequest) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoRemixRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) BatchCreate(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostBatchCreateRequest) (*schemas.BifrostBatchCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchCreateRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) BatchList(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostBatchListRequest) (*schemas.BifrostBatchListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchListRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) BatchRetrieve(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostBatchRetrieveRequest) (*schemas.BifrostBatchRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchRetrieveRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) BatchCancel(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostBatchCancelRequest) (*schemas.BifrostBatchCancelResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchCancelRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) BatchDelete(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostBatchDeleteRequest) (*schemas.BifrostBatchDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchDeleteRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) BatchResults(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostBatchResultsRequest) (*schemas.BifrostBatchResultsResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.BatchResultsRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) FileUpload(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostFileUploadRequest) (*schemas.BifrostFileUploadResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileUploadRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) FileList(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostFileListRequest) (*schemas.BifrostFileListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileListRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) FileRetrieve(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostFileRetrieveRequest) (*schemas.BifrostFileRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileRetrieveRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) FileDelete(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostFileDeleteRequest) (*schemas.BifrostFileDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileDeleteRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) FileContent(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostFileContentRequest) (*schemas.BifrostFileContentResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.FileContentRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) CachedContentCreate(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostCachedContentCreateRequest) (*schemas.BifrostCachedContentCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentCreateRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) CachedContentList(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostCachedContentListRequest) (*schemas.BifrostCachedContentListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentListRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) CachedContentRetrieve(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostCachedContentRetrieveRequest) (*schemas.BifrostCachedContentRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentRetrieveRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) CachedContentUpdate(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostCachedContentUpdateRequest) (*schemas.BifrostCachedContentUpdateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentUpdateRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) CachedContentDelete(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostCachedContentDeleteRequest) (*schemas.BifrostCachedContentDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CachedContentDeleteRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) Rerank(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostRerankRequest) (*schemas.BifrostRerankResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.RerankRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) OCR(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostOCRRequest) (*schemas.BifrostOCRResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.OCRRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) Decision(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostDecisionRequest) (*schemas.BifrostDecisionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.DecisionRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) CountTokens(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CountTokensRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) Compaction(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostCompactionRequest) (*schemas.BifrostCompactionResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.CompactionRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ContainerCreate(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostContainerCreateRequest) (*schemas.BifrostContainerCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerCreateRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ContainerList(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerListRequest) (*schemas.BifrostContainerListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerListRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ContainerRetrieve(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerRetrieveRequest) (*schemas.BifrostContainerRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerRetrieveRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ContainerDelete(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerDeleteRequest) (*schemas.BifrostContainerDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerDeleteRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ContainerFileCreate(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostContainerFileCreateRequest) (*schemas.BifrostContainerFileCreateResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileCreateRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ContainerFileList(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerFileListRequest) (*schemas.BifrostContainerFileListResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileListRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ContainerFileRetrieve(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerFileRetrieveRequest) (*schemas.BifrostContainerFileRetrieveResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileRetrieveRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ContainerFileContent(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerFileContentRequest) (*schemas.BifrostContainerFileContentResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileContentRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) ContainerFileDelete(_ *schemas.BifrostContext, _ []schemas.Key, _ *schemas.BifrostContainerFileDeleteRequest) (*schemas.BifrostContainerFileDeleteResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.ContainerFileDeleteRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) Passthrough(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostPassthroughRequest) (*schemas.BifrostPassthroughResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.PassthroughRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) PassthroughStream(_ *schemas.BifrostContext, _ schemas.PostHookRunner, _ func(context.Context), _ schemas.Key, _ *schemas.BifrostPassthroughRequest) (chan *schemas.BifrostStreamChunk, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.PassthroughStreamRequest, provider.GetProviderKey())
}

func (provider *KiroProvider) VideoEdit(_ *schemas.BifrostContext, _ schemas.Key, _ *schemas.BifrostVideoEditRequest) (*schemas.BifrostVideoEditResponse, *schemas.BifrostError) {
	return nil, providerUtils.NewUnsupportedOperationError(schemas.VideoEditRequest, provider.GetProviderKey())
}
