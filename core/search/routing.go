package search

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

type searchCandidate struct {
	provider      string
	model         string
	keyID         string
	matchedRuleID string
	matchedRule   string
}

type searchEvalContext struct {
	query          string
	provider       string
	model          string
	searchDepth    string
	topic          string
	virtualKeyID   string
	virtualKeyName string
	teamID         string
	teamName       string
	customerID     string
	customerName   string
	userID         string
	headers        map[string]string
}

func extractEvalContext(ctx *schemas.BifrostContext, req *schemas.BifrostSearchRequest) searchEvalContext {
	ec := searchEvalContext{
		query:       req.Query,
		provider:    req.Provider,
		model:       req.Model,
		searchDepth: req.SearchDepth,
		topic:       req.Topic,
	}
	if ctx == nil {
		return ec
	}
	if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceVirtualKeyID).(string); ok {
		ec.virtualKeyID = v
	}
	if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceVirtualKeyName).(string); ok {
		ec.virtualKeyName = v
	}
	if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceTeamID).(string); ok {
		ec.teamID = v
	}
	if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceTeamName).(string); ok {
		ec.teamName = v
	}
	if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceCustomerID).(string); ok {
		ec.customerID = v
	}
	if v, ok := ctx.Value(schemas.BifrostContextKeyGovernanceCustomerName).(string); ok {
		ec.customerName = v
	}
	if v, ok := ctx.Value(schemas.BifrostContextKeyUserID).(string); ok {
		ec.userID = v
	}
	if hdrs, ok := ctx.Value(schemas.BifrostContextKeyExtraHeaders).(map[string][]string); ok {
		ec.headers = make(map[string]string, len(hdrs))
		for k, vals := range hdrs {
			if len(vals) > 0 {
				ec.headers[strings.ToLower(k)] = vals[0]
			}
		}
	}
	return ec
}

func ruleMatchesScope(rule schemas.SearchRoutingRule, ec searchEvalContext) bool {
	scopeID := ""
	if rule.ScopeID != nil {
		scopeID = strings.TrimSpace(*rule.ScopeID)
	}
	switch rule.Scope {
	case "", "global":
		return true
	case "virtual_key":
		return scopeID != "" && (ec.virtualKeyID == scopeID || ec.virtualKeyName == scopeID)
	case "team":
		return scopeID != "" && (ec.teamID == scopeID || ec.teamName == scopeID)
	case "customer":
		return scopeID != "" && (ec.customerID == scopeID || ec.customerName == scopeID)
	case "user":
		return scopeID != "" && ec.userID == scopeID
	default:
		return false
	}
}

func scopeRank(scope string) int {
	switch scope {
	case "virtual_key":
		return 0
	case "user":
		return 1
	case "team":
		return 2
	case "customer":
		return 3
	default:
		return 4
	}
}

var (
	reEqString      = regexp.MustCompile(`^\s*([a-zA-Z0-9_.\[\]"'-]+)\s*(==|!=)\s*"([^"]*)"\s*$`)
	reMatchesString = regexp.MustCompile(`^\s*([a-zA-Z0-9_]+)\.matches\("([^"]*)"\)\s*$`)
	reContains      = regexp.MustCompile(`^\s*([a-zA-Z0-9_]+)\.contains\("([^"]*)"\)\s*$`)
	reHeaderLookup  = regexp.MustCompile(`^headers\["([^"]+)"\]$`)
)

func resolveEvalField(field string, ec searchEvalContext) string {
	field = strings.TrimSpace(field)
	switch field {
	case "query":
		return ec.query
	case "provider":
		return ec.provider
	case "model":
		return ec.model
	case "search_depth":
		return ec.searchDepth
	case "topic":
		return ec.topic
	case "virtual_key":
		return ec.virtualKeyID
	case "team":
		return ec.teamID
	case "customer":
		return ec.customerID
	case "user":
		return ec.userID
	}
	if m := reHeaderLookup.FindStringSubmatch(field); len(m) == 2 {
		if ec.headers != nil {
			return ec.headers[strings.ToLower(m[1])]
		}
	}
	return ""
}

// evaluateSearchCEL evaluates the rule's CEL expression against the search context.
// Empty or "true" expressions match all requests.
func evaluateSearchCEL(expr string, ec searchEvalContext) bool {
	expr = strings.TrimSpace(expr)
	if expr == "" || expr == "true" {
		return true
	}
	if expr == "false" {
		return false
	}
	// Support logical OR (||) and AND (&&) composition from the rule builder.
	if parts := splitTopLevel(expr, "||"); len(parts) > 1 {
		for _, p := range parts {
			if evaluateSearchCEL(p, ec) {
				return true
			}
		}
		return false
	}
	if parts := splitTopLevel(expr, "&&"); len(parts) > 1 {
		for _, p := range parts {
			if !evaluateSearchCEL(p, ec) {
				return false
			}
		}
		return true
	}
	expr = strings.TrimSpace(strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(expr), ")"), "("))
	if m := reEqString.FindStringSubmatch(expr); len(m) == 4 {
		actual := resolveEvalField(m[1], ec)
		if m[2] == "==" {
			return actual == m[3]
		}
		return actual != m[3]
	}
	if m := reMatchesString.FindStringSubmatch(expr); len(m) == 3 {
		actual := resolveEvalField(m[1], ec)
		matched, err := regexp.MatchString(m[2], actual)
		return err == nil && matched
	}
	if m := reContains.FindStringSubmatch(expr); len(m) == 3 {
		actual := resolveEvalField(m[1], ec)
		return strings.Contains(strings.ToLower(actual), strings.ToLower(m[2]))
	}
	return true
}

func splitTopLevel(s, sep string) []string {
	var out []string
	depth := 0
	inQuotes := false
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '"' && (i == 0 || s[i-1] != '\\') {
			inQuotes = !inQuotes
			continue
		}
		if inQuotes {
			continue
		}
		if ch == '(' {
			depth++
		} else if ch == ')' && depth > 0 {
			depth--
		} else if depth == 0 && strings.HasPrefix(s[i:], sep) {
			out = append(out, s[start:i])
			i += len(sep) - 1
			start = i + 1
		}
	}
	if len(out) == 0 {
		return nil
	}
	out = append(out, s[start:])
	return out
}

func orderRuleTargets(rule schemas.SearchRoutingRule) []schemas.SearchRoutingTarget {
	if len(rule.Targets) == 0 {
		return nil
	}
	targets := make([]schemas.SearchRoutingTarget, len(rule.Targets))
	copy(targets, rule.Targets)

	if rule.Strategy == "priority" {
		sort.SliceStable(targets, func(i, j int) bool {
			pi, pj := targets[i].Priority, targets[j].Priority
			if pi <= 0 {
				pi = i + 1
			}
			if pj <= 0 {
				pj = j + 1
			}
			return pi < pj
		})
		return targets
	}

	// Weighted / adaptive: pick first target by weighted random, then sort remaining by descending weight as backup.
	totalWeight := 0.0
	for _, t := range targets {
		if t.Weight > 0 {
			totalWeight += t.Weight
		}
	}
	if totalWeight <= 0 {
		return targets
	}
	r := rand.Float64() * totalWeight
	chosenIdx := 0
	acc := 0.0
	for i, t := range targets {
		if t.Weight <= 0 {
			continue
		}
		acc += t.Weight
		if r <= acc {
			chosenIdx = i
			break
		}
	}
	chosen := targets[chosenIdx]
	rest := make([]schemas.SearchRoutingTarget, 0, len(targets)-1)
	for i, t := range targets {
		if i != chosenIdx {
			rest = append(rest, t)
		}
	}
	sort.SliceStable(rest, func(i, j int) bool {
		return rest[i].Weight > rest[j].Weight
	})
	return append([]schemas.SearchRoutingTarget{chosen}, rest...)
}

func parseResetWindow(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 24 * time.Hour, nil
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d, nil
	}
	if len(s) < 2 {
		return 0, fmt.Errorf("invalid reset duration %q", s)
	}
	unit := s[len(s)-1]
	num, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || num <= 0 {
		return 0, fmt.Errorf("invalid reset duration %q", s)
	}
	switch unit {
	case 's':
		return time.Duration(num) * time.Second, nil
	case 'm':
		return time.Duration(num) * time.Minute, nil
	case 'h':
		return time.Duration(num) * time.Hour, nil
	case 'd':
		return time.Duration(num) * 24 * time.Hour, nil
	case 'w':
		return time.Duration(num) * 7 * 24 * time.Hour, nil
	case 'M':
		return time.Duration(num) * 30 * 24 * time.Hour, nil
	case 'Y', 'y':
		return time.Duration(num) * 365 * 24 * time.Hour, nil
	default:
		return 0, fmt.Errorf("unsupported duration unit in %q", s)
	}
}
