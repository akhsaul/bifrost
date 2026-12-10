# Bug Fix: Enforce Unique Target Priorities and Align Strategy Validation/Runtime

- **Slug**: proxy-rules-strategy-validation
- **Fixed**: 2026-12-10T11:51:42+07:00
- **Assessment**: ./assessment.md
- **Status**: applied

## Summary

Enforced unique target priority ranks in `strategy: "priority"` and unique per-card model priorities in `strategy: "group_adaptive"` across both backend validation and the Proxy/Routing Rules UI sheets, while fixing `group_adaptive` edit roundtrip regrouping, `adaptive`/`group_adaptive` graceful weighted degradation, provider-card `(provider, key_id)` grouping, and empty-model stats fallback in `adaptiverouting`.

## Changes

| File | Change | Notes |
|------|--------|-------|
| `transports/bifrost-http/handlers/routing.go` | modified | Updated `validateRoutingTargets` to reject duplicate target priorities (`strategy == "priority"`, including legacy integer rank weights) and duplicate model priorities within a `(provider, key_id)` card (`strategy == "group_adaptive"`). |
| `plugins/routing/rules/engine.go` | modified | Updated `selectRuleTarget` and added `degradeGroupAdaptiveTarget` so `adaptive` and `group_adaptive` degrade to weighted selection (`pickWeighted` or card-weighted + `selectPriorityRuleTarget`) when selectors are `nil` or return `ok == false`, and preserved `picked.KeyID` for `group_adaptive` sibling fallbacks. |
| `plugins/adaptiverouting/plugin.go` | modified | Updated `SelectOptimalTargetWithBaseWeights` to fall back from `{Provider, "", KeyID}` to `{Provider}` when `TotalRequests == 0`; updated `GroupAdaptiveTargetSelector` to group cards by `(provider, key_id)`, include `KeyID` in rotation keys, and fall back to `{Provider}` stats when key-level provider stats have 0 requests. |
| `ui/app/workspace/proxy-rules/proxyRules.utils.ts` | modified | Updated `toProxyTargetFormData` to regroup `group_adaptive` targets by `(provider, key_id)` sorted by priority; added `getNextTargetPriority`, `computeProxyTotalWeight`, and `validateProxyTargets`. |
| `ui/app/workspace/proxy-rules/views/proxyRuleSheet.tsx` | modified | Updated `addTarget` (`maxPriority + 1` / remaining card weight), `updateTargetModels` (non-colliding priorities + `model` sync), `totalWeight` (`computeProxyTotalWeight`), `onSubmit` (`validateProxyTargets`), and `ProxyTargetRow` priority `<Input>` so clearing/editing does not snap mid-typing to `1`. |
| `ui/app/workspace/routing-rules/views/routingRuleSheet.tsx` | modified | Added duplicate target priority, duplicate `(provider, model, key_id)`, and duplicate `group_adaptive` model priority validation on submit; computed `totalWeight` across distinct `(provider, key_id)` cards; prevented priority/model-priority `<Input>` mid-typing snap-back and fixed `updateTargetModels` priority assignment. |
| `transports/bifrost-http/handlers/routing_test.go` | added test | Added `TestValidateRoutingTargets_PriorityAndGroupAdaptive`. |
| `transports/bifrost-http/handlers/proxy_test.go` | added test | Added `TestProxyHandler_StrategyTargetPriorityValidation`. |
| `plugins/routing/rules/engine_test.go` | added test | Added `TestEvaluateRoutingRules_AdaptiveAndGroupAdaptiveDegradation`. |
| `plugins/adaptiverouting/plugin_test.go` | added test | Added `TestAdaptiveRouting_GroupAdaptiveKeyedCardsAndEmptyModelStatsFallback`. |
| `ui/app/workspace/proxy-rules/proxyRules.utils.test.ts` | added tests | Added Vitest coverage for `group_adaptive` `(provider, key_id)` regrouping, weight summing, duplicate target priority, duplicate identity, and duplicate model priority validation. |

## Tests Added or Updated

- `transports/bifrost-http/handlers/routing_test.go::TestValidateRoutingTargets_PriorityAndGroupAdaptive` — verifies duplicate target priority ranks (dedicated and legacy weight-encoded) and duplicate `group_adaptive` card model priorities return validation errors, while multi-card `(provider, key_id)` configs with independent model priorities pass.
- `transports/bifrost-http/handlers/proxy_test.go::TestProxyHandler_StrategyTargetPriorityValidation` — verifies `createProxyRule` and `updateProxyRule` return 400 on duplicate target priorities or duplicate `group_adaptive` card model priorities, and return 201 on valid distinct priorities and multi-card `group_adaptive` targets.
- `plugins/routing/rules/engine_test.go::TestEvaluateRoutingRules_AdaptiveAndGroupAdaptiveDegradation` — verifies `adaptive` (`ok == false`) degrades to `pickWeighted`, and `group_adaptive` (`selector == nil` or `ok == false`) degrades to card-weighted selection with priority-ordered in-card fallbacks.
- `plugins/adaptiverouting/plugin_test.go::TestAdaptiveRouting_GroupAdaptiveKeyedCardsAndEmptyModelStatsFallback` — verifies `AdaptiveTargetSelector` falls back to provider-level stats when `Model == ""` and `GroupAdaptiveTargetSelector` groups and scores `(provider, key_id)` cards independently.
- `ui/app/workspace/proxy-rules/proxyRules.utils.test.ts` — verifies `toProxyTargetFormData`, `computeProxyTotalWeight`, and `validateProxyTargets` for `group_adaptive` regrouping and duplicate priority/target detection.

## Local Verification

- Commands run:
  - `cd plugins/routing && go vet ./... && go test -count=1 ./...` → passed (`ok plugins/routing 33.771s`, `ok plugins/routing/rules 0.481s`, and complexity subpackages)
  - `cd plugins/adaptiverouting && go vet . && go test -count=1 ./...` → passed (`ok plugins/adaptiverouting 0.055s`)
  - `cd transports && go vet ./bifrost-http/handlers/... && go test -count=1 -run "TestValidateRoutingTargets|TestRoutingRule|TestRoutingTarget|TestProxyHandler|TestProxyBlockRules" ./bifrost-http/handlers/...` → passed (`ok 3.235s`)
  - `cd transports && go test -count=1 -run "TestValidate|TestRouting|TestProxy" ./bifrost-http/handlers/...` → passed (`ok 6.860s`)
  - `cd ui && pnpm exec oxlint app/workspace/proxy-rules/proxyRules.utils.ts app/workspace/proxy-rules/proxyRules.utils.test.ts app/workspace/proxy-rules/views/proxyRuleSheet.tsx app/workspace/routing-rules/views/routingRuleSheet.tsx && pnpm exec vitest run app/workspace/proxy-rules/proxyRules.utils.test.ts` → passed (`Found 8 warnings and 0 errors`; `Test Files 1 passed (1)`, `Tests 5 passed (5)`)
  - `cd ui && pnpm exec ... && pnpm exec vite build` → passed (`✓ built in 12.73s`)
- Note: An initial run of `TestAdaptiveRouting_Level1ModelCatalogResolution` in `plugins/adaptiverouting` had hit its stochastic `ExplorationFloor` (~5% exploration branch); re-running `go test -count=1 ./...` in `plugins/adaptiverouting` passed cleanly (`0.055s`). Additionally, an earlier unfiltered `cd transports && go test -count=1 ./bifrost-http/lib/...` run exceeded 120s and was cancelled because `transports/bifrost-http/lib` was unmodified and outside the change set.

## Deviations from Assessment

- Did not need to modify `transports/bifrost-http/handlers/proxy.go` separately because both `createProxyRule`/`updateProxyRule` (via `buildAndValidateProxyTargets`) and `createRoutingRule`/`updateRoutingRule` validate normalized targets through `validateRoutingTargets` in `transports/bifrost-http/handlers/routing.go`.

## Follow-ups

- Run `/speckit-bug-test slug=proxy-rules-strategy-validation` to verify UI form interactions (React component / Playwright E2E) and live API CRUD/runtime behavior end-to-end.
