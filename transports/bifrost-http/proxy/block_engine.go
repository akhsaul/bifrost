package proxy

import (
	"context"
	"net"
	"path"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
)

// BlockRuleProvider supplies persisted proxy block rules to BlockEngine.
type BlockRuleProvider interface {
	GetProxyBlockRules(ctx context.Context) ([]configstoreTables.TableProxyBlockRule, error)
}

// BlockMatch describes the first enabled block rule matched by an incoming request/connection.
type BlockMatch struct {
	RuleID       string
	RuleName     string
	Action       string
	ResponseBody string
}

type compiledBlockRule struct {
	id           string
	name         string
	action       string
	responseBody string

	hasDomain      bool
	domainWildcard bool
	domainBase     string // lowercased host (or suffix after "*.")
	domainPort     string // non-empty if rule explicitly specifies :port

	hasPath    bool
	pathExact  string
	pathPrefix string // e.g. "/metrics/" for "/metrics/*"
	pathGlob   string // fallback glob pattern

	httpMethod string // uppercased, "" = any
}

type blockRuleSnapshot struct {
	rules []compiledBlockRule
}

// BlockEngine evaluates Antigravity proxy endpoint/domain block rules using a lock-free atomic snapshot.
// When no enabled rules exist, Match returns nil in a single atomic load with zero heap allocations.
type BlockEngine struct {
	provider BlockRuleProvider
	logger   schemas.Logger
	snapshot atomic.Pointer[blockRuleSnapshot]
}

// NewBlockEngine creates a BlockEngine and loads its initial rule snapshot.
func NewBlockEngine(provider BlockRuleProvider, logger schemas.Logger) (*BlockEngine, error) {
	e := &BlockEngine{
		provider: provider,
		logger:   logger,
	}
	if provider != nil {
		if err := e.Reload(context.Background()); err != nil && logger != nil {
			logger.Warn("[BlockEngine] Initial snapshot load failed: %v", err)
		}
	}
	return e, nil
}

// Reload fetches all proxy block rules from provider, compiles enabled ones, and swaps the snapshot atomically.
func (e *BlockEngine) Reload(ctx context.Context) error {
	if e == nil || e.provider == nil {
		return nil
	}
	rawRules, err := e.provider.GetProxyBlockRules(ctx)
	if err != nil {
		return err
	}

	sort.SliceStable(rawRules, func(i, j int) bool {
		if rawRules[i].Priority != rawRules[j].Priority {
			return rawRules[i].Priority < rawRules[j].Priority
		}
		if !rawRules[i].CreatedAt.Equal(rawRules[j].CreatedAt) {
			return rawRules[i].CreatedAt.After(rawRules[j].CreatedAt)
		}
		return rawRules[i].ID < rawRules[j].ID
	})

	compiled := make([]compiledBlockRule, 0, len(rawRules))
	for i := range rawRules {
		r := rawRules[i]
		if !r.EnabledValue() {
			continue
		}
		cr, ok := compileBlockRule(r)
		if !ok {
			continue
		}
		compiled = append(compiled, cr)
	}

	e.snapshot.Store(&blockRuleSnapshot{rules: compiled})
	return nil
}

// HasEnabledRules reports whether at least one enabled block rule is loaded.
func (e *BlockEngine) HasEnabledRules() bool {
	if e == nil {
		return false
	}
	snap := e.snapshot.Load()
	return snap != nil && len(snap.rules) > 0
}

func compileBlockRule(r configstoreTables.TableProxyBlockRule) (compiledBlockRule, bool) {
	action := strings.TrimSpace(r.Action)
	if action == "" {
		action = BlockAction403
	}
	respBody := ""
	if r.ResponseBody != nil {
		respBody = *r.ResponseBody
	}
	cr := compiledBlockRule{
		id:           r.ID,
		name:         r.Name,
		action:       action,
		responseBody: respBody,
		httpMethod:   strings.ToUpper(strings.TrimSpace(r.HTTPMethod)),
	}

	domain := strings.ToLower(strings.TrimSpace(r.TargetDomain))
	if domain != "" {
		cr.hasDomain = true
		if h, p, err := net.SplitHostPort(domain); err == nil {
			domain = h
			cr.domainPort = p
		}
		if strings.HasPrefix(domain, "*.") {
			cr.domainWildcard = true
			cr.domainBase = strings.TrimPrefix(domain, "*.")
		} else {
			cr.domainBase = domain
		}
		if cr.domainBase == "" {
			return compiledBlockRule{}, false
		}
	}

	ep := strings.TrimSpace(r.EndpointPath)
	if ep != "" {
		cr.hasPath = true
		if strings.HasSuffix(ep, "/**") && !strings.Contains(ep[:len(ep)-3], "*") {
			cr.pathPrefix = strings.TrimSuffix(ep, "**")
		} else if strings.HasSuffix(ep, "/*") && !strings.Contains(ep[:len(ep)-2], "*") {
			cr.pathPrefix = strings.TrimSuffix(ep, "*")
		} else if !strings.ContainsAny(ep, "*?[") {
			cr.pathExact = ep
		} else {
			cr.pathGlob = ep
		}
	}

	if !cr.hasDomain && !cr.hasPath {
		return compiledBlockRule{}, false
	}
	return cr, true
}

// Match returns the highest-priority enabled block rule matching (targetDomain, endpointPath, method), or nil.
// Zero allocations on the common allow-all path and on non-matching requests when host/path don't require splitting.
func (e *BlockEngine) Match(targetDomain, endpointPath, method string) *BlockMatch {
	if e == nil {
		return nil
	}
	snap := e.snapshot.Load()
	if snap == nil || len(snap.rules) == 0 {
		return nil
	}

	if qIdx := strings.IndexByte(endpointPath, '?'); qIdx >= 0 {
		endpointPath = endpointPath[:qIdx]
	}

	host, port := splitHostPortNoAlloc(targetDomain)

	for i := range snap.rules {
		r := &snap.rules[i]
		if r.httpMethod != "" && !strings.EqualFold(r.httpMethod, method) {
			continue
		}
		if r.hasDomain && !matchDomain(r, host, port) {
			continue
		}
		if r.hasPath && !matchPath(r, endpointPath) {
			continue
		}
		return &BlockMatch{
			RuleID:       r.id,
			RuleName:     r.name,
			Action:       r.action,
			ResponseBody: r.responseBody,
		}
	}
	return nil
}

func splitHostPortNoAlloc(target string) (host, port string) {
	if target == "" {
		return "", ""
	}
	if strings.HasPrefix(target, "[") {
		if end := strings.IndexByte(target, ']'); end > 0 {
			host = target[1:end]
			if end+1 < len(target) && target[end+1] == ':' {
				port = target[end+2:]
			}
			return host, port
		}
	}
	if colon := strings.LastIndexByte(target, ':'); colon > 0 && !strings.Contains(target[:colon], ":") {
		return target[:colon], target[colon+1:]
	}
	return target, ""
}

func matchDomain(r *compiledBlockRule, host, port string) bool {
	if host == "" {
		return false
	}
	if r.domainPort != "" && r.domainPort != port {
		return false
	}
	if !r.domainWildcard {
		return strings.EqualFold(host, r.domainBase)
	}
	// Wildcard "*.foo.com" matches "a.foo.com" and "a.b.foo.com", NOT "foo.com".
	if len(host) <= len(r.domainBase)+1 {
		return false
	}
	suffixStart := len(host) - len(r.domainBase)
	return host[suffixStart-1] == '.' && strings.EqualFold(host[suffixStart:], r.domainBase)
}

func matchPath(r *compiledBlockRule, endpointPath string) bool {
	// CONNECT tunnels have an empty endpointPath and must NOT match path-scoped rules.
	if endpointPath == "" {
		return false
	}
	if r.pathExact != "" {
		return endpointPath == r.pathExact
	}
	if r.pathPrefix != "" {
		if strings.HasPrefix(endpointPath, r.pathPrefix) {
			return true
		}
		// "/metrics/*" should also match "/metrics" if prefix ends with "/"
		if len(r.pathPrefix) > 1 && strings.HasSuffix(r.pathPrefix, "/") && endpointPath == r.pathPrefix[:len(r.pathPrefix)-1] {
			return true
		}
		return false
	}
	if r.pathGlob != "" {
		matched, err := path.Match(r.pathGlob, endpointPath)
		return err == nil && matched
	}
	return false
}
