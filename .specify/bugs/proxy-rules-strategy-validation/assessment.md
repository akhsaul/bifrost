# Bug Assessment: Duplicate Target Priorities and Input/Logic Bugs Across Routing & Proxy Strategies

- **Slug**: proxy-rules-strategy-validation
- **Created**: 2026-12-10T01:15:30+07:00
- **Source**: pasted text
- **Verdict**: valid
- **Severity**: high

## Report (verbatim or summarized)

> saya juga menemukan bug lain yaitu angka priority order bisa sama, misal di set angka 2 untuk 2 target tersebut dan backend atau web ui tidak komplain
> /speckit-bug-assess coba cek lain seperti static weight, adaptive, group adaptive, apakah ada kesalahan input/logic?

## Symptom

1. **Duplicate target priority numbers (`priority` strategy)**: When configuring two or more targets with `strategy: "priority"`, both the backend API and the Web UI accept duplicate priority ranks (e.g., two targets both assigned priority `2`). Because DB preloads sort targets by `weight DESC, provider ASC, model ASC, key_id ASC` rather than user input order, tie-breaking becomes opaque and unstable across saves.
2. **Audit across all 4 strategies (`priority`, `weighted`, `adaptive`, `group_adaptive`)** also uncovered multiple input-handling, edit-roundtrip, and runtime-logic bugs:
   - **`priority`**: Duplicate target priorities accepted by backend & UI; Proxy Rule UI `addTarget` generates colliding priority (`prev.length + 1` instead of `maxPriority + 1`); priority `<Input>` forces cleared/zero input back to `1` mid-typing.
   - **`group_adaptive` (Proxy Rules UI & Runtime)**:
     - Re-editing a saved multi-model `group_adaptive` Proxy Rule breaks completely because `toProxyTargetFormData` does not regroup expanded DB target rows by `(provider, key_id)` and sums duplicated per-model weights (`> 1.0`), blocking save and leaving the multi-model selector empty.
     - `ProxyRuleDialog.totalWeight` does not deduplicate weights per provider card (unlike `RoutingRuleDialog`).
     - Runtime `GroupAdaptiveTargetSelector` groups targets only by `provider` (ignoring `key_id`) and reads only the first target's weight, mismatching backend validation (`provider|key_id`).
     - `AdaptiveRouting` disabled (`!p.config.Enabled`) causes `group_adaptive` rules to be silently skipped (`matched but no valid targets`) instead of falling back to `pickWeighted`.
     - `GroupAdaptiveTargetSelector` drops `KeyID` pins when multiple targets share `(provider, model)` with different `key_id`s, and ignores cross-provider fallback targets in `rule.Targets`.
   - **`adaptive`**:
     - Targets that omit `model` ("Incoming model") build `TargetID{Provider, Model: "", KeyID}`, whereas `PostLLMHook` only records metrics when `model != ""` and never records `Model: ""`, so `adaptive` rules without explicit target models never adapt from EWMA stats.
     - UI (`proxyRuleSheet.tsx` & `routingRuleSheet.tsx`) allows `weight == 0` in `addTarget` on proxy rules and does not validate duplicate `(provider, model, key_id)` before submit (caught only by backend 400).
     - (Note: Adaptive Routing has since been updated to be always-on / non-disableable across plugin, server, API handlers, and UI.)
   - **`weighted` (Static Weighted)**:
     - Core selection logic (`pickWeighted`) and backend sum-to-1 validation are sound, but `ProxyRuleDialog.addTarget` initializes new targets with `weight: 0` (unlike `RoutingRuleDialog` which pre-fills remaining weight `1 - sum`), and UI has no pre-submit duplicate `(provider, model, key_id)` check.

## Reproduction

1. **Duplicate target priority (`priority`)**:
   - Open Proxy Rules (or Routing Rules) → Create/Edit rule → select Strategy `Priority Order`.
   - Add 2 targets (different provider/model/key_id) and set both targets' `Priority` inputs to `2`.
   - Submit the form: UI passes validation and `POST/PUT /api/proxy/rules` (or `/api/governance/routing-rules`) returns `201`/`200` without error.
2. **Re-editing a `group_adaptive` Proxy Rule with 2+ models**:
   - Create a Proxy Rule with Strategy `Group Adaptive`, Target 1 `provider: openai`, `weight: 1`, `models: ["gpt-4o", "gpt-4o-mini"]`.
   - Backend expands `models` into 2 `TableProxyTarget` rows, each with `weight: 1`.
   - Re-open the rule in `ProxyRuleDialog`: UI displays 2 separate target cards with `weight: 1` each (`Total weight: 2.0000 (must equal 1.0)`), empty multi-model picker, and blocks saving.
3. **`adaptive` / `group_adaptive` rule skipped when Adaptive Routing plugin is disabled**:
   - Disable `adaptive_routing` plugin in config while keeping a Proxy/Routing rule with `strategy: "adaptive"` or `"group_adaptive"`.
   - Send a matching request: `selectRuleTarget` returns `ok=false` and `EvaluateRules` skips the matched rule entirely.

## Suspected Code Paths

- `transports/bifrost-http/handlers/routing.go:407-466` (`validateRoutingTargets`) — shared by both `proxy.go:189,567` and `routing.go:814,991`; validates `*t.Priority >= 1` for `priority` strategy and `(provider, model, key_id)` uniqueness, but never rejects duplicate `priority` integers across targets. For `group_adaptive`, counts distinct `provider|keyID` weights (`provKey`), which disagrees with runtime grouping.
- `ui/app/workspace/proxy-rules/views/proxyRuleSheet.tsx:278-287` (`addTarget`) — sets `priority: prev.length + 1` (collides if an earlier row was deleted or given a higher number) and `weight: 0` (instead of remaining weight).
- `ui/app/workspace/proxy-rules/views/proxyRuleSheet.tsx:346,365-384,665-674` — missing duplicate `priority` check across targets; `totalWeight` sums every row blindly even for `group_adaptive`; missing duplicate `(provider, model, key_id)` check.
- `ui/app/workspace/proxy-rules/views/proxyRuleSheet.tsx:802-803` & `ui/app/workspace/routing-rules/views/routingRuleSheet.tsx:1022-1023` — `Number.parseInt(e.target.value, 10) || 1` coerces empty/invalid edits back to `1` immediately on keystroke.
- `ui/app/workspace/proxy-rules/proxyRules.utils.ts:28-45` (`toProxyTargetFormData`) — does not regroup expanded `group_adaptive` target rows by `(provider, key_id)` into `models[]`, breaking edit roundtrips for multi-model `group_adaptive` proxy rules (contrast `ui/app/workspace/routing-rules/views/routingRuleSheet.tsx:217-242`).
- `ui/app/workspace/routing-rules/views/routingRuleSheet.tsx:391-412` — missing duplicate `priority` check across targets (both top-level `priority` targets and `group_adaptive` `target.models` priorities at lines 1162-1169); missing duplicate `(provider, model, key_id)` check.
- `plugins/routing/rules/engine.go:624-641` (`selectRuleTarget`) — when `AdaptiveTargetSelector` or `GroupAdaptiveTargetSelector` returns `ok=false` (e.g., adaptive routing plugin disabled), returns `false` instead of falling back to `pickWeighted`.
- `plugins/adaptiverouting/plugin.go:616-618,644-650,466` — returns `false` when `!p.config.Enabled`; uses `Model: ""` when target omits model while `PostLLMHook` never records `Model: ""` metrics.
- `plugins/adaptiverouting/plugin.go:701-763` (`GroupAdaptiveTargetSelector`) — returns `false` when `!p.config.Enabled`; groups candidate cards by `provider` only (dropping distinct `key_id` weights when two cards share a provider).
- `framework/configstore/rdb.go:6681-6686,7070-7076` — preloads `Targets` ordered by `weight DESC, provider ASC, model ASC, key_id ASC`, not user insertion order.

## Root Cause Hypothesis

1. **Missing target priority uniqueness validation**: Target-level priority validation (`validateRoutingTargets` and both UI sheets) only enforced `>= 1` because `specs/006-proxy-rule-unique-priority` only addressed rule-level `priority` uniqueness within a scope, leaving target-level `priority` collisions unchecked.
2. **Incomplete `group_adaptive` / `adaptive` parity in Proxy Rules & selector contracts**: Multi-model `group_adaptive` card regrouping was implemented in `routingRuleSheet.tsx` but omitted from `proxyRules.utils.ts` / `proxyRuleSheet.tsx`; `validateRoutingTargets` keyed `group_adaptive` provider cards by `provider|keyID` while `GroupAdaptiveTargetSelector` grouped by `provider` alone; and `selectRuleTarget` treated disabled adaptive selectors as invalid targets rather than degrading gracefully to weighted selection.

Confidence: **high**.

## Proposed Remediation

**Preferred**:
1. **Enforce unique target priorities (`strategy == "priority"`) in backend & UI**:
   - In `transports/bifrost-http/handlers/routing.go` (`validateRoutingTargets`), track seen target priority integers (`*t.Priority`, or legacy integer `t.Weight` when `t.Priority == nil`) when `strategy == "priority"` and return a clear `400` error on duplicates (e.g., `"duplicate target priority %d: each target must have a unique priority >= 1"`). Also verify whether existing DB rows from config/migrations can carry duplicates (if `validateRoutingTargets` only runs on API create/update, existing DB rows remain readable at runtime via `sort.SliceStable`, while edits require resolving duplicates).
   - In `ui/app/workspace/proxy-rules/views/proxyRuleSheet.tsx` and `ui/app/workspace/routing-rules/views/routingRuleSheet.tsx`:
     - Validate that all target `priority` values are unique integers `>= 1` before submitting, showing a clear inline/toast error naming the duplicate priority.
     - In `proxyRuleSheet.tsx`, change `addTarget` to compute `maxPriority + 1` for `priority` strategy and `remainingWeight` for weight-based strategies (matching `routingRuleSheet.tsx`).
     - In `TargetRow` / `ProxyTargetRow`, allow clearing/typing in the priority input cleanly (or clamp on blur) without snapping to `1` mid-edit, and validate `(provider, model, key_id)` uniqueness client-side as well.
     - For `group_adaptive` model priorities inside a card (`routingRuleSheet.tsx:1162-1169`), also enforce unique model priorities `>= 1` within each target card (and reject duplicate `models[].priority` in `normalizeRoutingTargets` / `normalizeProxyTargetModels` when `len(Models) > 1`).
2. **Fix `group_adaptive` round-trip & weight calculation in Proxy Rules UI**:
   - Update `toProxyTargetFormData` in `ui/app/workspace/proxy-rules/proxyRules.utils.ts` (and `proxyRuleSheet.tsx`) to regroup expanded `group_adaptive` target rows by `(provider, key_id)` into `models[]` sorted by `priority` (matching `routingRuleSheet.tsx:217-242`), and compute `totalWeight` across distinct `(provider, key_id)` cards in `proxyRuleSheet.tsx`.
3. **Align `group_adaptive` runtime grouping & graceful adaptive degradation**:
   - In `plugins/routing/rules/engine.go` (`selectRuleTarget`), when `rule.Strategy == "adaptive"` or `"group_adaptive"` has a nil selector or the selector returns `ok == false` (e.g., `adaptive_routing` plugin disabled), fall back to `pickWeighted` (for `group_adaptive`, weighting by provider card or normalized weights) instead of skipping the entire matched rule.
   - Align `GroupAdaptiveTargetSelector` (`plugins/adaptiverouting/plugin.go:708-763`) with `validateRoutingTargets`: group provider cards by `(provider, key_id)` (or disallow duplicate provider cards with different weights in `validateRoutingTargets` if `group_adaptive` is intended to be strictly one card per provider), and handle `Model == ""` stats lookup in `AdaptiveTargetSelector` by falling back to provider-level `TargetID{Provider}` stats when `t.Model == nil || *t.Model == ""`.

**Alternatives**:
- *Scope fix strictly to duplicate target priority validation*: Only add duplicate `priority` checks in `validateRoutingTargets`, `proxyRuleSheet.tsx`, and `routingRuleSheet.tsx`, and file `group_adaptive` / `adaptive` fixes as separate bug tickets. Trade-off: faster/smaller diff for the immediate priority bug, while leaving the `group_adaptive` Proxy Rule edit-blocker and disabled-plugin rule-skip unfixed.

**Files likely to change**:
- `transports/bifrost-http/handlers/routing.go`
- `transports/bifrost-http/handlers/routing_test.go`
- `transports/bifrost-http/handlers/proxy_test.go`
- `transports/bifrost-http/handlers/governance_test.go`
- `ui/app/workspace/proxy-rules/proxyRules.utils.ts`
- `ui/app/workspace/proxy-rules/proxyRules.utils.test.ts`
- `ui/app/workspace/proxy-rules/views/proxyRuleSheet.tsx`
- `ui/app/workspace/routing-rules/views/routingRuleSheet.tsx`
- `plugins/routing/rules/engine.go`
- `plugins/routing/rules/engine_test.go`
- `plugins/adaptiverouting/plugin.go`
- `plugins/adaptiverouting/plugin_test.go`

**Tests to add or update**:
- Backend handler tests (`routing_test.go`, `proxy_test.go`, `governance_test.go`): reject duplicate target priorities in `strategy: "priority"` (both `priority` field and legacy `weight` rank), reject duplicate `models[].priority` within a `group_adaptive` card, and allow distinct priorities `>= 1`.
- UI utility tests (`proxyRules.utils.test.ts`): verify `toProxyTargetFormData` regroups expanded `group_adaptive` targets into cards with `models[]` and single card weight.
- Rules & adaptive tests (`plugins/routing/rules/engine_test.go`, `plugins/adaptiverouting/plugin_test.go`): verify `adaptive`/`group_adaptive` degrade to `pickWeighted` when adaptive routing is disabled, `group_adaptive` preserves distinct `(provider, key_id)` card weights, and `adaptive` targets omitting `Model` use provider-level stats instead of empty stats.

## Risks & Considerations

- **Existing configs with duplicate target priorities**: Legacy rules already saved in SQLite/Postgres or `config.json` with duplicate target priorities will continue to work at runtime (thanks to `sort.SliceStable`), and API `PUT` updates that submit targets will prompt the user to assign distinct priority integers. (Check `transports/bifrost-http/lib/config_test.go` to ensure startup config sync does not unexpectedly fail if `config.json` tests use equal priorities.)
- **Group Adaptive card semantics**: Decide whether `group_adaptive` should allow multiple cards for the same provider with different `key_id`s (fixing runtime `GroupAdaptiveTargetSelector` to key by `(provider, key_id)`) or require one card per provider. Fixing runtime grouping to match `validateRoutingTargets` (`provider|keyID`) avoids breaking existing `provider|keyID` rules.
- **UI build & tests**: Any UI changes must be verified with `cd ui && pnpm run format && pnpm run build` and `pnpm exec vitest run`.

## Open Questions

- [NEEDS CLARIFICATION: Should `group_adaptive` allow two separate cards for the same provider with different `key_id`s (so runtime groups by `provider|key_id` matching backend validation), or enforce at most one card per provider?]
- [NEEDS CLARIFICATION: Should this `/speckit-bug-fix` fix only the duplicate target priority + UI/backend validation + `group_adaptive` Proxy Rule edit bug, or include all runtime `adaptive`/`group_adaptive` fixes in `plugins/adaptiverouting` and `plugins/routing/rules`?]
