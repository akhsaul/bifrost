# Bug Verification: Enforce Unique Target Priorities and Align Strategy Validation/Runtime

- **Slug**: proxy-rules-strategy-validation
- **Tested**: 2026-12-10T15:42:07+07:00
- **Assessment**: ./assessment.md
- **Fix**: ./fix.md
- **Result**: partial

## Summary

Backend validation, HTTP CRUD endpoints, adaptive routing selectors, and proxy-rules UI utility logic (`toProxyTargetFormData`, `computeProxyTotalWeight`, `validateProxyTargets`) all pass automated tests and static/build checks after the fix with zero regressions in the changed modules. The result is marked `partial` because live browser / React DOM form interaction for `ProxyRuleSheet` and `RoutingRuleSheet` (Assessment Reproduction steps 1 and 2 via Playwright E2E / live dev server) was not executed here.

## Checks Performed

| Check | Command / Action | Result | Notes |
|-------|------------------|--------|-------|
| Backend HTTP reproduction & handler regression suite | `cd transports && go vet ./bifrost-http/handlers/... && go test -count=1 ./bifrost-http/handlers/...` | pass | Full unfiltered handler suite passed (`551.468s`), including `TestValidateRoutingTargets_PriorityAndGroupAdaptive` and `TestProxyHandler_StrategyTargetPriorityValidation`. |
| Routing engine degradation & fallback regression suite | `cd plugins/routing && go vet ./... && go test -count=1 ./...` | pass | All 5 packages passed (`plugins/routing` `64.933s`, `plugins/routing/rules` `0.691s`, complexity packages), including `TestEvaluateRoutingRules_AdaptiveAndGroupAdaptiveDegradation`. |
| Adaptive routing runtime suite | `cd plugins/adaptiverouting && go vet . && go test -count=1 ./...` | pass | Passed (`0.277s`), including `TestAdaptiveRouting_GroupAdaptiveKeyedCardsAndEmptyModelStatsFallback` and `TestAdaptiveRouting_AlwaysEnabled`. |
| Configstore tables suite | `cd framework && go vet ./configstore/tables/... && go test -count=1 ./configstore/tables/...` | pass | Passed (`3.517s`). |
| UI lint, targeted Vitest, and production bundle | `cd ui && pnpm exec oxlint app/workspace/proxy-rules/proxyRules.utils.ts app/workspace/proxy-rules/proxyRules.utils.test.ts app/workspace/proxy-rules/views/proxyRuleSheet.tsx app/workspace/routing-rules/views/routingRuleSheet.tsx && pnpm exec vitest run app/workspace/proxy-rules app/workspace/routing-rules && pnpm exec vite build` | pass | `oxlint`: 8 pre-existing warnings, 0 errors; `vitest`: `2 passed (2)`, `28 passed (28)` (`celParser.test.ts` + `proxyRules.utils.test.ts`); `vite build`: built cleanly in `14.66s`. |
| Unfiltered full UI Vitest suite | `cd ui && pnpm exec vitest run` | cancelled | Cancelled after ~97s (36/186 files processed) because 2 unrelated i18n/number formatting tests failed (`lib/utils/numbers.test.ts`, `lib/i18n/resources.test.ts`). |
| Live Web UI / Playwright E2E reproduction | `tests/e2e/features/routing-rules/routing-rules.spec.ts` / manual sheet clicks in browser | not-run | Skipped: requires a running Bifrost dev server (`make dev`) and Playwright browser session; `<Input>` mid-typing behavior and toast UX in `ProxyRuleSheet`/`RoutingRuleSheet` were not exercised in a real DOM. |

## Output Excerpts

```text
ok  	github.com/maximhq/bifrost/plugins/adaptiverouting	0.277s
ok  	github.com/maximhq/bifrost/framework/configstore/tables	3.517s
ok  	github.com/maximhq/bifrost/plugins/routing	64.933s
ok  	github.com/maximhq/bifrost/plugins/routing/complexity	8.189s
ok  	github.com/maximhq/bifrost/plugins/routing/complexity/suggest	0.211s
ok  	github.com/maximhq/bifrost/plugins/routing/complexity/suggestrun	13.776s
ok  	github.com/maximhq/bifrost/plugins/routing/rules	0.691s
ok  	github.com/maximhq/bifrost/transports/v2/bifrost-http/handlers	551.468s
Found 8 warnings and 0 errors.
Test Files  2 passed (2)
     Tests  28 passed (28)
✓ built in 14.66s
```

## Residual Risks

- `ProxyRuleSheet` (`ui/app/workspace/proxy-rules/views/proxyRuleSheet.tsx`) and `RoutingRuleSheet` (`ui/app/workspace/routing-rules/views/routingRuleSheet.tsx`) React component DOM behavior (clearing numeric priority inputs without jumping back to `1`, toast error display on duplicate priorities, and editing a multi-model `group_adaptive` proxy rule via UI) has no React Testing Library / Playwright coverage yet; `proxyRules.utils.test.ts` only tests the extracted utility functions.
- Unrelated full-repo UI test failures exist in `ui/lib/utils/numbers.test.ts` and `ui/lib/i18n/resources.test.ts`.
- Pre-existing rules persisted in the database with duplicate target priorities remain runnable at runtime (`sort.SliceStable`) until edited via API/UI, at which point distinct priority ranks are required.

## Recommendation

Hold at `partial` until live Web UI verification is run (via `make dev` + manual check in Proxy Rules / Routing Rules sheets or `make run-e2e FLOW=routing-rules` against a running dev server) to confirm DOM input editing, toast messages, and multi-model `group_adaptive` Proxy Rule edit roundtrip in the browser. Backend API validation and adaptive/routing runtime behavior are verified and ready.
