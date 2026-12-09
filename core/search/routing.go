package search

import (
	"fmt"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/cel-go/cel"
	"github.com/maximhq/bifrost/core/schemas"
)

type searchCandidate struct {
	targetType    string
	provider      string
	model         string
	keyID         string
	matchedRuleID string
	matchedRule   string
}

type compiledSearchRule struct {
	rule    schemas.SearchRoutingRule
	program cel.Program
}

func compileSearchRule(rule schemas.SearchRoutingRule) (compiledSearchRule, error) {
	prg, err := compileSearchCEL(rule.CelExpression)
	if err != nil {
		return compiledSearchRule{}, err
	}
	return compiledSearchRule{
		rule:    rule,
		program: prg,
	}, nil
}

// evaluateSearchCEL compiles and evaluates expr against ec.
// Used primarily by unit tests; production rule evaluation uses pre-compiled programs.
func evaluateSearchCEL(expr string, ec SearchEvalContext) bool {
	prg, err := compileSearchCEL(expr)
	if err != nil {
		return false
	}
	matched, err := evalCompiledCEL(prg, ec.ToCELVars())
	return err == nil && matched
}

func ruleMatchesScope(rule schemas.SearchRoutingRule, ec SearchEvalContext) bool {
	scopeID := ""
	if rule.ScopeID != nil {
		scopeID = strings.TrimSpace(*rule.ScopeID)
	}
	switch rule.Scope {
	case "", "global":
		return true
	case "virtual_key":
		return scopeID != "" && (ec.VirtualKeyID == scopeID || ec.VirtualKeyName == scopeID)
	case "team":
		return scopeID != "" && (ec.TeamID == scopeID || ec.TeamName == scopeID)
	case "customer":
		return scopeID != "" && (ec.CustomerID == scopeID || ec.CustomerName == scopeID)
	case "user":
		return scopeID != "" && ec.UserID == scopeID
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
