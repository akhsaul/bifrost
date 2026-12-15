package geminiweb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/cookies"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/gemini"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/transport"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

const (
	defaultMaxPromptChars    = 850000
	defaultMaxOldToolChars   = 32000
	defaultNoFrameTimeout    = 180 * time.Second
	largePromptNoFrameBytes  = 200000
	videoCacheMaxEntries     = 16
	videoCacheTTL            = 30 * time.Minute
	maxCachedVideoTotalBytes = 128 << 20 // 128 MiB bounded cache

	defaultRotateInterval  = 9 * time.Minute
	rotationTickInterval   = 15 * time.Second
	rotationRequestTimeout = 15 * time.Second
	rotationMinSpacing     = 2500 * time.Millisecond
)

type cachedVideo struct {
	id          string
	model       string
	prompt      string
	contentType string
	data        []byte
	createdAt   time.Time
}

type managedAccount struct {
	client       *gemini.AccountClient
	lastUsedUnix atomic.Int64 // UnixNano of last getClient hit (zero-alloc on hot path)
	rotateMu     sync.Mutex
	nextRotateAt time.Time
}

// accountManager caches one *gemini.AccountClient per credential hash so
// TLS sessions, XSRF/bootstrap tokens, rotated cookies, and model catalogs
// are reused across requests instead of rebuilt per request. It also runs
// staggered background cookie keepalive rotation and persists rotated cookies
// under a per-credential state file so sessions survive restarts.
type accountManager struct {
	pool           *transport.Pool
	rotator        *cookies.Rotator
	proxyURL       string
	stateDir       string
	logger         schemas.Logger
	rotateInterval time.Duration
	clients        sync.Map // map[string]*managedAccount

	rotateOnce sync.Once
	stopCh     chan struct{}
	stopOnce   sync.Once

	videoMu    sync.Mutex
	videos     map[string]*cachedVideo
	videoOrder []string
	videoBytes int
}

func defaultCookieStateDir() string {
	cacheDir, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(cacheDir) == "" {
		return ""
	}
	return filepath.Join(cacheDir, "bifrost", "gemini-web")
}

func newAccountManager(proxyConfig *schemas.ProxyConfig, logger schemas.Logger) *accountManager {
	return newAccountManagerWithOptions(proxyConfig, logger, defaultCookieStateDir(), defaultRotateInterval)
}

func newAccountManagerWithOptions(
	proxyConfig *schemas.ProxyConfig,
	logger schemas.Logger,
	stateDir string,
	rotateInterval time.Duration,
) *accountManager {
	return &accountManager{
		pool:           transport.NewPool(transport.PoolOptions{}),
		rotator:        cookies.NewRotator(),
		proxyURL:       formatProxyURL(proxyConfig),
		stateDir:       strings.TrimSpace(stateDir),
		logger:         logger,
		rotateInterval: rotateInterval,
		stopCh:         make(chan struct{}),
		videos:         make(map[string]*cachedVideo),
	}
}

// Close stops the background cookie rotation goroutine if running.
func (m *accountManager) Close() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
}

func formatProxyURL(cfg *schemas.ProxyConfig) string {
	if cfg == nil || cfg.Type == schemas.NoProxy || cfg.URL == nil {
		return ""
	}
	raw := strings.TrimSpace(cfg.URL.GetValue())
	if raw == "" {
		return ""
	}
	var user, pass string
	if cfg.Username != nil {
		user = cfg.Username.GetValue()
	}
	if cfg.Password != nil {
		pass = cfg.Password.GetValue()
	}
	if user != "" || pass != "" {
		if u, err := url.Parse(raw); err == nil && u.User == nil {
			u.User = url.UserPassword(user, pass)
			return u.String()
		}
	}
	return raw
}

// parseKeyCookies accepts raw Cookie headers, Cookie-Editor JSON arrays,
// or gsb account JSON payloads stored in Key.Value or GeminiWebKeyConfig.Cookies.
func parseKeyCookies(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("gemini-web Google session cookies are empty")
	}
	header, _, err := cookies.ParseImportPayload(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid gemini-web cookies: %w", err)
	}
	if strings.TrimSpace(header) == "" {
		return "", fmt.Errorf("no valid Google session cookies found")
	}
	return header, nil
}

// ValidateCookies verifies that raw cookie input parses cleanly and includes
// at least one core Google auth cookie (__Secure-1PSID or SID).
func ValidateCookies(raw string) error {
	header, err := parseKeyCookies(raw)
	if err != nil {
		return err
	}
	parsed := cookies.ParseHeader(header)
	if strings.TrimSpace(parsed["__Secure-1PSID"]) == "" && strings.TrimSpace(parsed["SID"]) == "" {
		return fmt.Errorf("missing required Google session cookie (__Secure-1PSID or SID)")
	}
	return nil
}

func credentialCacheKey(keyID, cookieHeader string) string {
	h := sha256.Sum256([]byte(keyID + "|" + cookieHeader))
	return hex.EncodeToString(h[:12])
}

func (m *accountManager) stateFilePath(cacheKey string) string {
	if m.stateDir == "" {
		return ""
	}
	return filepath.Join(m.stateDir, cacheKey+".json")
}

func extractRawKeyCookies(key schemas.Key) string {
	if key.GeminiWebKeyConfig != nil {
		if raw := strings.TrimSpace(key.GeminiWebKeyConfig.Cookies.GetValue()); raw != "" {
			return raw
		}
	}
	return key.Value.GetValue()
}

func (m *accountManager) getClient(key schemas.Key) (*gemini.AccountClient, error) {
	cookieHeader, err := parseKeyCookies(extractRawKeyCookies(key))
	if err != nil {
		return nil, err
	}
	acctID := strings.TrimSpace(key.ID)
	if acctID == "" {
		acctID = strings.TrimSpace(key.Name)
	}
	cacheKey := credentialCacheKey(acctID, cookieHeader)
	if acctID == "" {
		acctID = "gw-" + cacheKey[:8]
	}

	nowNano := time.Now().UnixNano()
	if existing, ok := m.clients.Load(cacheKey); ok {
		entry := existing.(*managedAccount)
		entry.lastUsedUnix.Store(nowNano)
		return entry.client, nil
	}

	statePath := m.stateFilePath(cacheKey)
	var client *gemini.AccountClient
	if statePath != "" {
		if loaded, loadErr := gemini.LoadAccountFromFile(statePath, m.pool, m.rotator); loadErr == nil && loaded != nil && strings.TrimSpace(loaded.CookieHeader()) != "" {
			loaded.ID = acctID
			client = loaded
		}
	}
	if client == nil {
		client = gemini.NewAccountClient(acctID, cookieHeader, statePath, m.pool, m.rotator)
	}
	client.SetRuntimeOptions("en", "", "web", "", m.proxyURL)

	entry := &managedAccount{client: client}
	entry.lastUsedUnix.Store(nowNano)
	actual, loaded := m.clients.LoadOrStore(cacheKey, entry)
	res := actual.(*managedAccount)
	if loaded {
		res.lastUsedUnix.Store(nowNano)
	} else {
		m.ensureRotationLoop()
	}
	return res.client, nil
}

func (m *accountManager) ensureRotationLoop() {
	if m.rotateInterval <= 0 {
		return
	}
	m.rotateOnce.Do(func() {
		go m.rotationLoop()
	})
}

func (m *accountManager) rotationLoop() {
	ticker := time.NewTicker(rotationTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case now := <-ticker.C:
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				select {
				case <-m.stopCh:
					cancel()
				case <-done:
				}
			}()
			m.runRotationStep(ctx, now)
			close(done)
			cancel()
		}
	}
}

func (m *accountManager) snapshotAccounts() []*managedAccount {
	var accounts []*managedAccount
	m.clients.Range(func(_, v any) bool {
		if acct, ok := v.(*managedAccount); ok && acct != nil && acct.client != nil {
			accounts = append(accounts, acct)
		}
		return true
	})
	return accounts
}

// runRotationStep performs one staggered rotation check across all cached accounts,
// mirroring gsb's adaptive interval + idle backoff + jitter + decollision rules.
func (m *accountManager) runRotationStep(ctx context.Context, now time.Time) {
	if m.rotateInterval <= 0 {
		return
	}
	accounts := m.snapshotAccounts()
	if len(accounts) == 0 {
		return
	}

	baseDefault := cookies.ClampRotateInterval(0, m.rotateInterval)
	needsDecollide := false

	for _, acct := range accounts {
		acct.rotateMu.Lock()
		nextRot := acct.nextRotateAt
		if nextRot.IsZero() {
			nextRot = now.Add(jitterRange(baseDefault/10, baseDefault/2))
			acct.nextRotateAt = nextRot
			needsDecollide = true
		}
		acct.rotateMu.Unlock()

		if now.Before(nextRot) {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if m.pool != nil {
			if sess := m.pool.Existing(acct.client.ID); sess != nil && sess.Busy() {
				continue
			}
		}

		rCtx, rCancel := context.WithTimeout(ctx, rotationRequestTimeout)
		res, err := acct.client.RotateCookies(rCtx)
		rCancel()

		var serverInterval time.Duration
		if res != nil {
			serverInterval = res.NextInterval
		}
		var lastUsed time.Time
		if ts := acct.lastUsedUnix.Load(); ts > 0 {
			lastUsed = time.Unix(0, ts)
		}
		nextDelay := computeNextRotateDelay(serverInterval, m.rotateInterval, lastUsed, now, randDuration)

		acct.rotateMu.Lock()
		acct.nextRotateAt = now.Add(nextDelay)
		acct.rotateMu.Unlock()
		needsDecollide = true

		if m.logger != nil {
			switch {
			case err != nil:
				m.logger.Warn("gemini-web: cookie rotation error for %s: %v", acct.client.ID, err)
			case res != nil && res.Rotated:
				m.logger.Debug("gemini-web: rotated session cookies for %s (HTTP %d, next in %s)", acct.client.ID, res.Status, nextDelay.Round(time.Second))
			case res != nil && (res.Status == 401 || res.Status == 403):
				m.logger.Warn("gemini-web: cookie rotation rejected for %s (HTTP %d): session expired, re-paste cookies", acct.client.ID, res.Status)
			}
		}
	}

	if needsDecollide {
		decollideRotationTimers(accounts, rotationMinSpacing)
	}
}

// computeNextRotateDelay mirrors gsb's rotation pacing:
//   - Clamp server-suggested interval (or default 9m) into [60s, 3600s].
//   - Double the interval (up to 3600s) when the account has been idle for > 2*base.
//   - Add random jitter in [0, base/3] so rotations are never metronomic.
func computeNextRotateDelay(
	serverInterval time.Duration,
	defaultInterval time.Duration,
	lastUsed time.Time,
	now time.Time,
	randFn func(time.Duration) time.Duration,
) time.Duration {
	base := cookies.ClampRotateInterval(serverInterval, defaultInterval)
	if lastUsed.IsZero() || now.Sub(lastUsed) > 2*base {
		base = cookies.ClampRotateInterval(base*2, defaultInterval)
	}
	jitter := time.Duration(0)
	if randFn != nil && base >= 3 {
		jitter = randFn(base / 3)
	}
	return base + jitter
}

// decollideRotationTimers ensures no two accounts are scheduled to rotate
// within minSpacing of each other.
func decollideRotationTimers(accounts []*managedAccount, minSpacing time.Duration) {
	if len(accounts) < 2 || minSpacing <= 0 {
		return
	}
	type slot struct {
		acct *managedAccount
		at   time.Time
	}
	slots := make([]slot, 0, len(accounts))
	for _, a := range accounts {
		a.rotateMu.Lock()
		t := a.nextRotateAt
		a.rotateMu.Unlock()
		if !t.IsZero() {
			slots = append(slots, slot{acct: a, at: t})
		}
	}
	sort.Slice(slots, func(i, j int) bool {
		return slots[i].at.Before(slots[j].at)
	})
	for i := 1; i < len(slots); i++ {
		minNext := slots[i-1].at.Add(minSpacing)
		if slots[i].at.Before(minNext) {
			slots[i].at = minNext
			slots[i].acct.rotateMu.Lock()
			slots[i].acct.nextRotateAt = minNext
			slots[i].acct.rotateMu.Unlock()
		}
	}
}

func jitterRange(minD, maxD time.Duration) time.Duration {
	if maxD <= minD {
		return minD
	}
	return minD + randDuration(maxD-minD)
}

func randDuration(maxD time.Duration) time.Duration {
	if maxD <= 0 {
		return 0
	}
	return time.Duration(rand.Int63n(int64(maxD)))
}

// resolveModel finds a matching ModelInfo from the account's live catalog.
func (m *accountManager) resolveModel(ctx context.Context, client *gemini.AccountClient, requested string) (*gemini.ModelInfo, error) {
	res, err := client.AvailableModels(ctx, false)
	if err != nil {
		return nil, err
	}
	if res == nil || len(res.Models) == 0 {
		return nil, fmt.Errorf("gemini-web account returned no available models")
	}
	cleanReq, _ := gemini.ParseModelRequest(stripProviderPrefix(requested))
	if cleanReq != "" {
		for i := range res.Models {
			if gemini.MatchesModel(res.Models[i], cleanReq) {
				matched := res.Models[i]
				return &matched, nil
			}
		}
		if baseReq, _ := splitEffortSuffix(cleanReq); baseReq != cleanReq {
			for i := range res.Models {
				if gemini.MatchesModel(res.Models[i], baseReq) {
					matched := res.Models[i]
					return &matched, nil
				}
			}
		}
	}
	// Fallback to the first available model when no model or alias matched.
	fallback := res.Models[0]
	return &fallback, nil
}

func (m *accountManager) putVideo(v *cachedVideo) {
	m.videoMu.Lock()
	defer m.videoMu.Unlock()
	now := time.Now()
	m.evictVideosLocked(now, len(v.data))
	if prev, ok := m.videos[v.id]; ok {
		m.videoBytes -= len(prev.data)
	} else {
		m.videoOrder = append(m.videoOrder, v.id)
	}
	m.videos[v.id] = v
	m.videoBytes += len(v.data)
}

func (m *accountManager) getVideo(id string) (*cachedVideo, bool) {
	m.videoMu.Lock()
	defer m.videoMu.Unlock()
	now := time.Now()
	m.evictVideosLocked(now, 0)
	v, ok := m.videos[id]
	return v, ok
}

func (m *accountManager) evictVideosLocked(now time.Time, incoming int) {
	kept := m.videoOrder[:0]
	for _, id := range m.videoOrder {
		v := m.videos[id]
		if v == nil {
			continue
		}
		expired := now.Sub(v.createdAt) > videoCacheTTL
		overLimit := len(kept) >= videoCacheMaxEntries || (m.videoBytes+incoming > maxCachedVideoTotalBytes)
		if expired || overLimit {
			m.videoBytes -= len(v.data)
			delete(m.videos, id)
			continue
		}
		kept = append(kept, id)
	}
	m.videoOrder = kept
}
