package handlers

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/sonic"
	"github.com/fasthttp/router"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/plugins/circuitbreaker"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/valyala/fasthttp"
	"golang.org/x/sync/singleflight"
)

// TrippedKeyEntry extends circuitbreaker.BreakerStatus with an optional resolved key name.
type TrippedKeyEntry struct {
	circuitbreaker.BreakerStatus
	KeyName string `json:"key_name,omitempty"`
}

// QuotaRefreshError reports a single key probe failure during POST /api/circuit-breaker/refresh.
type QuotaRefreshError struct {
	Provider string `json:"provider"`
	KeyID    string `json:"key_id"`
	KeyName  string `json:"key_name,omitempty"`
	Error    string `json:"error"`
}

// CircuitBreakerStatusResponse is returned by GET /api/circuit-breaker/status and POST /api/circuit-breaker/refresh.
type CircuitBreakerStatusResponse struct {
	PluginEnabled  bool                      `json:"plugin_enabled"`
	Tripped        []TrippedKeyEntry         `json:"tripped"`
	QuotaSummaries []schemas.KeyQuotaSummary `json:"quota_summaries"`
	Errors         []QuotaRefreshError       `json:"errors"`
}

// ResetCircuitBreakerRequest is accepted by POST /api/circuit-breaker/reset.
type ResetCircuitBreakerRequest struct {
	ResetAll bool   `json:"reset_all,omitempty"`
	KeyID    string `json:"key_id,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// ResetCircuitBreakerResponse is returned by POST /api/circuit-breaker/reset.
type ResetCircuitBreakerResponse struct {
	Message string `json:"message"`
}

// CircuitBreakerHandler exposes management endpoints for the circuit breaker plugin and active quota cache.
type CircuitBreakerHandler struct {
	pluginResolver func() *circuitbreaker.Plugin
	inMemoryStore  *lib.Config
	client         *bifrost.Bifrost
	refreshGroup   singleflight.Group
}

// NewCircuitBreakerHandler creates a CircuitBreakerHandler resolving the live circuit breaker plugin per request.
func NewCircuitBreakerHandler(pluginResolver func() *circuitbreaker.Plugin, inMemoryStore *lib.Config, client *bifrost.Bifrost) *CircuitBreakerHandler {
	return &CircuitBreakerHandler{
		pluginResolver: pluginResolver,
		inMemoryStore:  inMemoryStore,
		client:         client,
	}
}

// RegisterRoutes registers circuit breaker management routes.
func (h *CircuitBreakerHandler) RegisterRoutes(r *router.Router, middlewares ...schemas.BifrostHTTPMiddleware) {
	register := func(method, path string, handler fasthttp.RequestHandler) {
		r.Handle(method, path, lib.ChainMiddlewares(handler, middlewares...))
	}

	register(fasthttp.MethodGet, "/api/circuit-breaker/status", h.getStatus)
	register(fasthttp.MethodPost, "/api/circuit-breaker/refresh", h.refreshUsages)
	register(fasthttp.MethodPost, "/api/circuit-breaker/reset", h.reset)
}

func (h *CircuitBreakerHandler) resolvePlugin() *circuitbreaker.Plugin {
	if h == nil || h.pluginResolver == nil {
		return nil
	}
	return h.pluginResolver()
}

func (h *CircuitBreakerHandler) lookupKeyName(provider schemas.ModelProvider, keyID string) string {
	if h.inMemoryStore == nil || keyID == "" {
		return ""
	}
	k, err := h.inMemoryStore.GetProviderKeyRedacted(provider, keyID)
	if err != nil || k == nil {
		return ""
	}
	return k.Name
}

func (h *CircuitBreakerHandler) buildStatusResponse(cb *circuitbreaker.Plugin, errs []QuotaRefreshError) CircuitBreakerStatusResponse {
	if errs == nil {
		errs = []QuotaRefreshError{}
	}
	if cb == nil {
		return CircuitBreakerStatusResponse{
			PluginEnabled:  false,
			Tripped:        []TrippedKeyEntry{},
			QuotaSummaries: []schemas.KeyQuotaSummary{},
			Errors:         errs,
		}
	}

	store := cb.GetStore()
	trippedStatuses := store.GetAllTripped(time.Now())
	tripped := make([]TrippedKeyEntry, 0, len(trippedStatuses))
	for _, st := range trippedStatuses {
		tripped = append(tripped, TrippedKeyEntry{
			BreakerStatus: st,
			KeyName:       h.lookupKeyName(st.Provider, st.KeyID),
		})
	}
	summaries := store.GetQuotaSummaries()
	if summaries == nil {
		summaries = []schemas.KeyQuotaSummary{}
	}

	return CircuitBreakerStatusResponse{
		PluginEnabled:  true,
		Tripped:        tripped,
		QuotaSummaries: summaries,
		Errors:         errs,
	}
}

func (h *CircuitBreakerHandler) getStatus(ctx *fasthttp.RequestCtx) {
	SendJSON(ctx, h.buildStatusResponse(h.resolvePlugin(), nil))
}

type quotaProbeTarget struct {
	providerKey schemas.ModelProvider
	prov        schemas.Provider
	quotaProv   schemas.QuotaInfoProvider
	key         schemas.Key
}

func (h *CircuitBreakerHandler) refreshUsages(ctx *fasthttp.RequestCtx) {
	val, err, _ := h.refreshGroup.Do("refresh", func() (any, error) {
		cb := h.resolvePlugin()

		if h.inMemoryStore == nil || h.client == nil {
			resp := h.buildStatusResponse(cb, nil)
			return resp, nil
		}

		providers, err := h.inMemoryStore.GetAllProviders()
		if err != nil {
			return CircuitBreakerStatusResponse{}, fmt.Errorf("failed to list providers: %w", err)
		}

		activeKeys := make(map[string]struct{})
		var targets []quotaProbeTarget

		for _, providerKey := range providers {
			provInstance := h.client.GetProviderByKey(providerKey)
			if provInstance == nil {
				continue
			}
			quotaProv, ok := provInstance.(schemas.QuotaInfoProvider)
			if !ok {
				continue
			}
			keys, err := h.inMemoryStore.GetProviderKeysRaw(providerKey)
			if err != nil {
				continue
			}
			for _, key := range keys {
				if key.Enabled != nil && !*key.Enabled {
					continue
				}
				activeKeys[string(providerKey)+"::"+key.ID] = struct{}{}
				targets = append(targets, quotaProbeTarget{
					providerKey: providerKey,
					prov:        provInstance,
					quotaProv:   quotaProv,
					key:         key,
				})
			}
		}

		if cb != nil {
			cb.GetStore().PruneQuotaSummaries(activeKeys)
		}

		var mu sync.Mutex
		var errs []QuotaRefreshError
		var directSummaries []schemas.KeyQuotaSummary

		const workerCount = 4
		ch := make(chan quotaProbeTarget, len(targets))
		for _, tgt := range targets {
			ch <- tgt
		}
		close(ch)

		var wg sync.WaitGroup
		nWorkers := workerCount
		if len(targets) < nWorkers {
			nWorkers = len(targets)
		}
		for i := 0; i < nWorkers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for tgt := range ch {
					probeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					bCtx := schemas.NewBifrostContext(probeCtx, time.Now().Add(10*time.Second))

					var summary *schemas.KeyQuotaSummary
					var probeErr error
					if cb != nil {
						summary, probeErr = cb.SyncQuota(bCtx, tgt.prov, tgt.key)
					} else {
						var bErr *schemas.BifrostError
						summary, bErr = tgt.quotaProv.GetKeyQuotaSummary(bCtx, tgt.key)
						if bErr != nil {
							probeErr = errors.New(bErr.GetErrorString())
						}
					}
					cancel()

					mu.Lock()
					if probeErr != nil {
						errs = append(errs, QuotaRefreshError{
							Provider: string(tgt.providerKey),
							KeyID:    tgt.key.ID,
							KeyName:  tgt.key.Name,
							Error:    probeErr.Error(),
						})
					} else if cb == nil && summary != nil {
						directSummaries = append(directSummaries, *summary)
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()

		sort.Slice(errs, func(i, j int) bool {
			if errs[i].Provider != errs[j].Provider {
				return errs[i].Provider < errs[j].Provider
			}
			return errs[i].KeyID < errs[j].KeyID
		})

		if cb == nil {
			sort.Slice(directSummaries, func(i, j int) bool {
				if directSummaries[i].Provider != directSummaries[j].Provider {
					return directSummaries[i].Provider < directSummaries[j].Provider
				}
				return directSummaries[i].KeyID < directSummaries[j].KeyID
			})
			if directSummaries == nil {
				directSummaries = []schemas.KeyQuotaSummary{}
			}
			if errs == nil {
				errs = []QuotaRefreshError{}
			}
			return CircuitBreakerStatusResponse{
				PluginEnabled:  false,
				Tripped:        []TrippedKeyEntry{},
				QuotaSummaries: directSummaries,
				Errors:         errs,
			}, nil
		}

		return h.buildStatusResponse(cb, errs), nil
	})
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, err.Error())
		return
	}

	SendJSON(ctx, val)
}

func (h *CircuitBreakerHandler) reset(ctx *fasthttp.RequestCtx) {
	cb := h.resolvePlugin()
	if cb == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "circuit breaker plugin is disabled")
		return
	}

	var req ResetCircuitBreakerRequest
	if len(ctx.PostBody()) > 0 {
		if err := sonic.Unmarshal(ctx.PostBody(), &req); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, "Invalid JSON")
			return
		}
	}

	req.KeyID = strings.TrimSpace(req.KeyID)
	req.Provider = strings.TrimSpace(req.Provider)
	req.Model = strings.TrimSpace(req.Model)

	if req.ResetAll && (req.KeyID != "" || req.Provider != "" || req.Model != "") {
		SendError(ctx, fasthttp.StatusBadRequest, "reset_all cannot be combined with key_id, provider, or model")
		return
	}

	store := cb.GetStore()
	if req.ResetAll || (req.KeyID == "" && req.Provider == "" && req.Model == "") {
		store.ResetAll()
		SendJSON(ctx, ResetCircuitBreakerResponse{Message: "Circuit breaker state reset"})
		return
	}

	if req.Provider != "" && req.KeyID == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "key_id is required when provider is specified")
		return
	}
	if req.KeyID != "" && req.Provider == "" {
		SendError(ctx, fasthttp.StatusBadRequest, "provider is required when key_id is specified")
		return
	}
	if req.Model != "" && (req.KeyID == "" || req.Provider == "") {
		SendError(ctx, fasthttp.StatusBadRequest, "key_id and provider are required when model is specified")
		return
	}

	provider := schemas.ModelProvider(req.Provider)
	if req.Model == "" {
		store.ResetKey(req.KeyID, provider)
		SendJSON(ctx, ResetCircuitBreakerResponse{Message: "Circuit breaker key state reset"})
		return
	}

	store.Reset(req.KeyID, provider, req.Model)
	SendJSON(ctx, ResetCircuitBreakerResponse{Message: "Circuit breaker target state reset"})
}
