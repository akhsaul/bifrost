package server

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

const (
	// maxBootDiscoveryAttempts bounds both transient retry attempts on the
	// request-time gate and consecutive revoked-key probes during initial boot
	// discovery before the key is automatically disabled.
	maxBootDiscoveryAttempts = 3

	// bootRevokedRetryDelay spaces out immediate re-probes of a revoked key
	// during background boot discovery so the 3-attempt cap finishes quickly
	// without hammering upstream in a tight loop.
	bootRevokedRetryDelay = 150 * time.Millisecond
)

// liveModelTargetKey uniquely identifies one (provider, keyID) discovery unit.
// KeyID is "" for keyless providers.
type liveModelTargetKey struct {
	Provider schemas.ModelProvider
	KeyID    string
}

// liveKeyFetchResult captures the outcome of probing a single (provider, keyID)
// for live models during initial boot discovery and request-time catch-up.
type liveKeyFetchResult struct {
	FilteredOK   bool
	UnfilteredOK bool
	Retryable    bool
	Revoked      bool
	ErrMsg       string
}

type targetSyncState struct {
	needFiltered   bool
	needUnfiltered bool
	attempts       int
	revokedCount   int
	settled        bool
}

// liveModelFetcher probes a single (provider, keyID) for the requested directions.
type liveModelFetcher func(ctx context.Context, provider schemas.ModelProvider, keyID string, needFiltered, needUnfiltered bool) liveKeyFetchResult

// liveModelKeyDisabler disables a revoked key in-place without deleting it.
type liveModelKeyDisabler func(ctx context.Context, provider schemas.ModelProvider, keyID, reason string)

// liveModelKeyActiveChecker verifies whether a (provider, keyID) target is
// still configured, enabled, and allowed to call ListModelsRequest.
type liveModelKeyActiveChecker func(provider schemas.ModelProvider, keyID string) bool

// liveModelSyncGate coordinates non-blocking background model discovery at
// boot and holds incoming inference requests only while initial or boot-failed
// targets remain unsettled. Once every target has settled, isSettled() turns
// true and subsequent requests incur a single atomic load with zero allocations.
type liveModelSyncGate struct {
	settled atomic.Bool

	mu           sync.Mutex
	targets      map[liveModelTargetKey]*targetSyncState
	inFlight     bool
	inFlightDone chan struct{}

	baseCtx        context.Context
	cancel         context.CancelFunc
	fetchFn        liveModelFetcher
	disableFn      liveModelKeyDisabler
	isActiveFn     liveModelKeyActiveChecker
	revokedDelay   time.Duration
}

func newLiveModelSyncGate(
	baseCtx context.Context,
	targets []liveModelTargetKey,
	fetchFn liveModelFetcher,
	disableFn liveModelKeyDisabler,
	isActiveFn liveModelKeyActiveChecker,
) *liveModelSyncGate {
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(baseCtx)
	g := &liveModelSyncGate{
		targets:      make(map[liveModelTargetKey]*targetSyncState, len(targets)),
		baseCtx:      ctx,
		cancel:       cancel,
		fetchFn:      fetchFn,
		disableFn:    disableFn,
		isActiveFn:   isActiveFn,
		revokedDelay: bootRevokedRetryDelay,
	}
	for _, k := range targets {
		g.targets[k] = &targetSyncState{
			needFiltered:   true,
			needUnfiltered: true,
		}
	}
	if len(g.targets) == 0 {
		g.settled.Store(true)
	}
	return g
}

// isSettled reports whether all boot discovery targets have finished (succeeded,
// non-retryable, disabled, or reached the 3-attempt cap).
func (g *liveModelSyncGate) isSettled() bool {
	return g == nil || g.settled.Load()
}

// Stop cancels any in-flight background boot discovery pass.
func (g *liveModelSyncGate) Stop() {
	if g == nil || g.cancel == nil {
		return
	}
	g.cancel()
}

// MarkTargetSettled marks a target settled (e.g., when deleted or disabled
// externally) and updates the fast-path settled flag.
func (g *liveModelSyncGate) MarkTargetSettled(provider schemas.ModelProvider, keyID string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if st, ok := g.targets[liveModelTargetKey{Provider: provider, KeyID: keyID}]; ok {
		st.settled = true
		g.recomputeSettledLocked()
	}
}

// MarkProviderSettled marks every target for a provider settled (e.g., on provider removal).
func (g *liveModelSyncGate) MarkProviderSettled(provider schemas.ModelProvider) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for k, st := range g.targets {
		if k.Provider == provider {
			st.settled = true
		}
	}
	g.recomputeSettledLocked()
}

// StartBoot launches the initial live model discovery pass in the background.
func (g *liveModelSyncGate) StartBoot() {
	if g == nil || g.settled.Load() {
		return
	}
	g.mu.Lock()
	if g.inFlight || g.settled.Load() {
		g.mu.Unlock()
		return
	}
	keys := g.pendingKeysLocked()
	if len(keys) == 0 {
		g.settled.Store(true)
		g.mu.Unlock()
		return
	}
	done := make(chan struct{})
	g.inFlight = true
	g.inFlightDone = done
	g.mu.Unlock()

	go func() {
		g.runPass(keys, true, done)
	}()
}

// EnsureReady waits for any in-flight discovery pass and, if boot-failed or
// unfetched targets remain, runs a single coalesced catch-up pass before
// returning. Honors reqCtx cancellation so disconnected clients do not block.
func (g *liveModelSyncGate) EnsureReady(reqCtx context.Context) {
	if g.isSettled() {
		return
	}
	if reqCtx == nil {
		reqCtx = context.Background()
	}

	for {
		if g.settled.Load() {
			return
		}

		g.mu.Lock()
		if g.settled.Load() {
			g.mu.Unlock()
			return
		}
		if g.inFlight {
			waitCh := g.inFlightDone
			g.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-reqCtx.Done():
				return
			case <-g.baseCtx.Done():
				return
			}
		}

		keys := g.pendingKeysLocked()
		if len(keys) == 0 {
			g.settled.Store(true)
			g.mu.Unlock()
			return
		}

		done := make(chan struct{})
		g.inFlight = true
		g.inFlightDone = done
		g.mu.Unlock()

		go func() {
			g.runPass(keys, false, done)
		}()

		select {
		case <-done:
			// Re-check settled in case another goroutine finished or exhausted targets.
			return
		case <-reqCtx.Done():
			return
		case <-g.baseCtx.Done():
			return
		}
	}
}

func (g *liveModelSyncGate) pendingKeysLocked() []liveModelTargetKey {
	keys := make([]liveModelTargetKey, 0, len(g.targets))
	for k, st := range g.targets {
		if !st.settled {
			keys = append(keys, k)
		}
	}
	return keys
}

func (g *liveModelSyncGate) recomputeSettledLocked() {
	for _, st := range g.targets {
		if !st.settled {
			return
		}
	}
	g.settled.Store(true)
}

func (g *liveModelSyncGate) runPass(keys []liveModelTargetKey, isBootPass bool, done chan struct{}) {
	defer func() {
		g.mu.Lock()
		g.recomputeSettledLocked()
		g.inFlight = false
		if g.inFlightDone == done {
			g.inFlightDone = nil
		}
		close(done)
		g.mu.Unlock()
	}()

	sem := make(chan struct{}, liveRefreshProviderConcurrency)
	var wg sync.WaitGroup
	for _, k := range keys {
		if g.baseCtx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(target liveModelTargetKey) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-g.baseCtx.Done():
				return
			}
			g.processTarget(target, isBootPass)
		}(k)
	}
	wg.Wait()
}

func (g *liveModelSyncGate) processTarget(target liveModelTargetKey, isBootPass bool) {
	for {
		if g.baseCtx.Err() != nil {
			return
		}
		if g.isActiveFn != nil && !g.isActiveFn(target.Provider, target.KeyID) {
			g.MarkTargetSettled(target.Provider, target.KeyID)
			return
		}

		g.mu.Lock()
		st, ok := g.targets[target]
		if !ok || st.settled {
			g.mu.Unlock()
			return
		}
		needFiltered := st.needFiltered
		needUnfiltered := st.needUnfiltered
		g.mu.Unlock()

		res := g.fetchFn(g.baseCtx, target.Provider, target.KeyID, needFiltered, needUnfiltered)

		var shouldDisable bool
		var disableReason string
		var continueRevokedLoop bool

		g.mu.Lock()
		st, ok = g.targets[target]
		if !ok || st.settled {
			g.mu.Unlock()
			return
		}
		if res.FilteredOK {
			st.needFiltered = false
		}
		if res.UnfilteredOK {
			st.needUnfiltered = false
		}

		switch {
		case !st.needFiltered && !st.needUnfiltered:
			st.revokedCount = 0
			st.settled = true
		case res.Revoked && target.KeyID != "":
			st.attempts++
			st.revokedCount++
			if st.revokedCount >= maxBootDiscoveryAttempts {
				st.settled = true
				shouldDisable = true
				disableReason = res.ErrMsg
			} else if isBootPass && g.baseCtx.Err() == nil {
				continueRevokedLoop = true
			}
		case res.Retryable:
			st.revokedCount = 0
			st.attempts++
			if st.attempts >= maxBootDiscoveryAttempts {
				st.settled = true
			}
		default:
			// Non-retryable (e.g., 404, 400, or keyless auth error) settles immediately
			// so inference requests do not repeatedly stall on it.
			st.attempts++
			st.settled = true
		}
		g.mu.Unlock()

		if shouldDisable && g.disableFn != nil {
			g.disableFn(g.baseCtx, target.Provider, target.KeyID, disableReason)
			return
		}
		if !continueRevokedLoop {
			return
		}
		if g.revokedDelay > 0 {
			timer := time.NewTimer(g.revokedDelay)
			select {
			case <-g.baseCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

// isRetryableListModelsError reports whether a failed ListModelsRequest should
// be retried on the request-time catch-up gate (transient network/timeout/429/5xx).
func isRetryableListModelsError(bfErr *schemas.BifrostError) bool {
	if bfErr == nil || isRevokedCredentialError(bfErr) {
		return false
	}
	switch schemas.ClassifyErrorType(bfErr, schemas.ListModelsRequest) {
	case schemas.ErrorTypeProviderConnectionFailed,
		schemas.ErrorTypeProviderTimeout,
		schemas.ErrorTypeProviderServerError,
		schemas.ErrorTypeProviderOverloaded,
		schemas.ErrorTypeProviderRateLimited,
		schemas.ErrorTypeBifrostDropped:
		return true
	default:
		return false
	}
}

// isRevokedCredentialError reports whether a ListModels failure indicates a
// permanently revoked or rejected API credential/refresh token.
func isRevokedCredentialError(bfErr *schemas.BifrostError) bool {
	if bfErr == nil {
		return false
	}
	if schemas.ClassifyErrorType(bfErr, schemas.ListModelsRequest) == schemas.ErrorTypeProviderAuthFailed {
		return true
	}
	var msg, errType, code string
	if bfErr.Error != nil {
		msg = strings.ToLower(bfErr.Error.Message)
		if bfErr.Error.Type != nil {
			errType = strings.ToLower(*bfErr.Error.Type)
		}
		if bfErr.Error.Code != nil {
			code = strings.ToLower(*bfErr.Error.Code)
		}
	}
	for _, marker := range []string{
		"refresh family has been revoked",
		"token has been revoked",
		"token_revoked",
		"invalid_grant",
		"invalid_api_key",
		"authentication_error",
		"revoked",
	} {
		if strings.Contains(msg, marker) || strings.Contains(errType, marker) || strings.Contains(code, marker) {
			return true
		}
	}
	return false
}

// collectBootLiveModelTargets returns every active (provider, keyID) unit that
// participates in initial live model discovery.
func (s *BifrostHTTPServer) collectBootLiveModelTargets() []liveModelTargetKey {
	if s.Config == nil {
		return nil
	}
	providers, err := s.Config.GetAllProviders()
	if err != nil {
		return nil
	}
	var targets []liveModelTargetKey
	for _, provider := range providers {
		if pc, err := s.Config.GetProviderConfigRaw(provider); err == nil && pc != nil &&
			pc.CustomProviderConfig != nil &&
			!pc.CustomProviderConfig.IsOperationAllowed(schemas.ListModelsRequest) {
			continue
		}
		if isKeylessProvider(provider, s.Config) {
			targets = append(targets, liveModelTargetKey{Provider: provider, KeyID: ""})
			continue
		}
		keys, err := s.Config.GetProviderKeysRaw(provider)
		if err != nil || len(keys) == 0 {
			continue
		}
		for _, k := range keys {
			if keyEnabled(k) {
				targets = append(targets, liveModelTargetKey{Provider: provider, KeyID: k.ID})
			}
		}
	}
	return targets
}

// isLiveModelTargetActive reports whether the given (provider, keyID) is still
// configured, enabled, and permitted to run ListModelsRequest.
func (s *BifrostHTTPServer) isLiveModelTargetActive(provider schemas.ModelProvider, keyID string) bool {
	if s.Config == nil {
		return false
	}
	pc, err := s.Config.GetProviderConfigRaw(provider)
	if err != nil || pc == nil {
		return false
	}
	if pc.CustomProviderConfig != nil && !pc.CustomProviderConfig.IsOperationAllowed(schemas.ListModelsRequest) {
		return false
	}
	if isKeylessProvider(provider, s.Config) {
		return keyID == ""
	}
	if keyID == "" {
		return false
	}
	keys, err := s.Config.GetProviderKeysRaw(provider)
	if err != nil {
		return false
	}
	for _, k := range keys {
		if k.ID == keyID {
			return keyEnabled(k)
		}
	}
	return false
}

// disableRevokedKey turns off a key in-place (keeping it in DB/UI with its
// original error message as tooltip) and excludes it from core and ModelCatalog.
func (s *BifrostHTTPServer) disableRevokedKey(ctx context.Context, provider schemas.ModelProvider, keyID, reason string) {
	if s.Config == nil || keyID == "" {
		return
	}
	keys, err := s.Config.GetProviderKeysRaw(provider)
	if err != nil {
		return
	}
	var target *schemas.Key
	for i := range keys {
		if keys[i].ID == keyID {
			copyKey := keys[i]
			target = &copyKey
			break
		}
	}
	if target == nil || !keyEnabled(*target) {
		return
	}

	target.Enabled = schemas.Ptr(false)
	target.Status = schemas.KeyStatusListModelsFailed
	target.Description = reason

	if ctx == nil || ctx.Err() != nil {
		ctx = context.Background()
	}
	if err := s.Config.UpdateProviderKey(ctx, provider, keyID, *target); err != nil {
		logger.Warn("failed to disable revoked key %s (%s) for provider %s: %v", target.ID, target.Name, provider, err)
		return
	}
	if s.Config.ModelCatalog != nil {
		if err := s.OnKeyUpdated(ctx, provider, *target); err != nil {
			logger.Warn("failed to sync model catalog after disabling revoked key %s (%s) for provider %s: %v", target.ID, target.Name, provider, err)
		}
	}
	logger.Warn("disabled key %s (%s) for provider %s after %d consecutive revoked list-models responses: %s", target.ID, target.Name, provider, maxBootDiscoveryAttempts, reason)
}

// liveModelGateMiddleware holds incoming inference requests only while initial
// boot discovery or boot-failed catch-up targets are unsettled. Once settled,
// this performs a single atomic load with zero allocations.
func (s *BifrostHTTPServer) liveModelGateMiddleware() schemas.BifrostHTTPMiddleware {
	return func(next fasthttp.RequestHandler) fasthttp.RequestHandler {
		return func(ctx *fasthttp.RequestCtx) {
			if s.liveModelGate != nil && !s.liveModelGate.isSettled() {
				s.liveModelGate.EnsureReady(s.backgroundCtx())
			}
			next(ctx)
		}
	}
}
