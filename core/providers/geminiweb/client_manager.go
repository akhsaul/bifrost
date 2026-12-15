package geminiweb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/cookies"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/gemini"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/transport"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

const (
	defaultMaxPromptChars      = 850000
	defaultMaxOldToolChars     = 32000
	defaultNoFrameTimeout      = 180 * time.Second
	largePromptNoFrameBytes    = 200000
	videoCacheMaxEntries       = 16
	videoCacheTTL              = 30 * time.Minute
	maxCachedVideoTotalBytes   = 128 << 20 // 128 MiB bounded cache
)

type cachedVideo struct {
	id          string
	model       string
	prompt      string
	contentType string
	data        []byte
	createdAt   time.Time
}

// accountManager caches one *gemini.AccountClient per credential hash so
// TLS sessions, XSRF/bootstrap tokens, rotated cookies, and model catalogs
// are reused across requests instead of rebuilt per request.
type accountManager struct {
	pool     *transport.Pool
	rotator  *cookies.Rotator
	proxyURL string
	clients  sync.Map // map[string]*gemini.AccountClient

	videoMu    sync.Mutex
	videos     map[string]*cachedVideo
	videoOrder []string
	videoBytes int
}

func newAccountManager(proxyConfig *schemas.ProxyConfig) *accountManager {
	proxyURL := formatProxyURL(proxyConfig)
	return &accountManager{
		pool:     transport.NewPool(transport.PoolOptions{}),
		rotator:  cookies.NewRotator(),
		proxyURL: proxyURL,
		videos:   make(map[string]*cachedVideo),
	}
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
// or gsb account JSON payloads stored in Key.Value.
func parseKeyCookies(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("gemini-web key value (Google session cookies) is empty")
	}
	header, _, err := cookies.ParseImportPayload(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid gemini-web cookies: %w", err)
	}
	if strings.TrimSpace(header) == "" {
		return "", fmt.Errorf("no valid Google session cookies found in key value")
	}
	return header, nil
}

func credentialCacheKey(keyID, cookieHeader string) string {
	h := sha256.Sum256([]byte(keyID + "|" + cookieHeader))
	return hex.EncodeToString(h[:12])
}

func (m *accountManager) getClient(key schemas.Key) (*gemini.AccountClient, error) {
	cookieHeader, err := parseKeyCookies(key.Value.GetValue())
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

	if existing, ok := m.clients.Load(cacheKey); ok {
		return existing.(*gemini.AccountClient), nil
	}

	client := gemini.NewAccountClient(acctID, cookieHeader, "", m.pool, m.rotator)
	client.SetRuntimeOptions("en", "", "web", "", m.proxyURL)
	actual, _ := m.clients.LoadOrStore(cacheKey, client)
	return actual.(*gemini.AccountClient), nil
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
