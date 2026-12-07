# Phase 0 Research: Unified Dashboard Statistics, Durable Metadata Separation & Proxy Payload Offloading

**Feature Branch**: `feature/custom-provider` (Spec `010-unified-dashboard-stats-metadata`)  
**Date**: 2026-12-06  
**Baseline Reference**: `c9351e4378377efd16e09207a264752ff8da283b` (`HEAD~1`) vs buggy commit `3baa730d84ae79cbbe3123846e23e8b16b93a868` (`HEAD`)

---

## 1. Why `3baa730d8` Failed & Why Multi-Month Custom Date Ranges Returned Empty

### Decision
Revert the split-panel `SourcePanels` UI approach and `sourceSplit[T]` backend response from `3baa730d8`, fix the calendar date-range selection bug in `DateTimePickerWithRange` (`ui/components/ui/datePickerWithRange.tsx`), align timestamp parsing across all dashboard endpoints, and power all three Workspace Dashboard modes (`all`, `general`, `proxy`) from a single unified permanent statistical metadata table (`llm_stat_records`).

### Findings & Root Causes
1. **Broken multi-month range selection in `DateTimePickerWithRange` (`ui/components/ui/datePickerWithRange.tsx:241-262`)**:
   - In `mode="range"`, `onSelect` executes `if (!range.to) { range.to = range.from; }` on the first calendar click and immediately triggers `onDateTimeUpdate` + `setDate({ from, to: from })`.
   - Because `selected={date}` now has both `from` and `to` populated, clicking the end date (e.g., clicking Sept 1 then Dec 6) causes `react-day-picker` to start a **new** 1-day range `{ from: Dec 6, to: undefined }`, which again collapses to `{ Dec 6, Dec 6 }`. Users could never select a multi-month range from September to December cleanly.
   - Additionally, `extractTime` (`lines 86-100, 166-169`) inherited the active `"1h"` window's wall-clock hours/minutes (e.g., `14:40`–`15:40`) instead of `00:00`–`23:59` when transitioning from a preset period to custom calendar dates.
2. **Duplicated stacked panels instead of unified `All` mode (`ui/app/workspace/dashboard/components/sourcePanels.tsx`, `logsApi.ts`)**:
   - `3baa730d8` added `source=all` on the backend returning `sourceSplit[T]{General, Proxy}`, while `ui/lib/store/apis/logsApi.ts:35-37` only typed `"general" | "proxy"` and `SourcePanels` mounted two full tab trees stacked vertically.
   - On enterprise dimension tabs (`team`, `customer`, `business_unit`, `project`, `user`), the Proxy panel always rendered empty because `proxy_logs` lacks those columns.
   - Proxy stats omitted `compare_to_previous`, `model_group_by`, `direct_cache_hits`/`semantic_cache_hits`, and `applyCurrentRankingNames`.
   - `LogsFilterSidebar` (`ui/app/workspace/dashboard/page.tsx:502`) was never passed `source`, querying only `/api/logs/filterdata` (`logs` table).
3. **30-day default retention purged historical `proxy_logs` (`framework/logstore/cleaner.go:67, 248-315`)**:
   - `defaultProxyRetentionDays = 30` deleted `proxy_logs` (including `/v1internal:streamGenerateContent`) older than 30 days, erasing September–early November proxy statistics.
4. **Silent timestamp parsing failures on `/api/logs/*` (`transports/bifrost-http/handlers/logging.go:1453-1468, 1789-1804`)**:
   - General logging handlers only parsed `time.RFC3339Nano` and silently ignored errors (falling back to unbounded time), whereas `parseProxyLogTimeParam` accepted RFC3339Nano and Unix seconds/millis and returned HTTP 400 on invalid input.

### Alternatives Considered
- **Client-side merging of `sourceSplit[T]{General, Proxy}`**: Rejected because weighted averages (`SuccessRate`, `AverageLatency`, `Throughput`), rankings (`limit` after combining), and especially latency percentiles (`p90`, `p95`, `p99`) **cannot** be mathematically merged from two pre-computed payloads.
- **`UNION ALL` across `logs` + `proxy_logs` at query time**: Rejected because once `logs` or `proxy_logs` expire via retention or manual deletion, historical data is still lost; querying across wide TOAST-heavy payload tables is also slower than querying a slim dedicated metadata table.

---

## 2. Proxy Inference Definition vs General LLM Classification

### Decision
Maintain strict table isolation for raw logs (`logs` vs `proxy_logs`), and classify dashboard traffic consistently:
- **General LLM (`source = "general"`)**: All requests recorded in `logs` (every non-`/antigravity` API request, including direct provider passthrough endpoints like `/openai_passthrough`, `/anthropic_passthrough`, `/genai_passthrough`).
- **Proxy Inference (`source = "proxy"`)**: Only inference requests entering under the `/antigravity` proxy scope — specifically requests whose `endpoint_path` matches `/v1internal:streamGenerateContent` (or `entry_channel == "inference"` with `endpoint_path` containing `streamGenerateContent`, excluding `/antigravity/proxy` forward-proxy traffic, `passthrough`, tunnels, telemetry, and auxiliary `/antigravity` endpoints).

### Rationale
- Verified in `transports/bifrost-http/integrations/router.go:710-712, 1068-1192` and `plugins/logging/proxy.go:85-251`: `/antigravity` inference requests (`/v1internal:streamGenerateContent`) write to `proxy_logs` with `entry_channel = "inference"` (or `"blocked"`/`"error"` when blocked/errored on that inference endpoint) and `endpoint_path = "/v1internal:streamGenerateContent"`.
- Forward proxy traffic (`/antigravity/proxy`) and non-inference `/antigravity` endpoints remain visible in `/workspace/proxy` (Proxy Traffic Monitor) but are excluded from `llm_stat_records` so Workspace Dashboard metrics reflect pure LLM inference across `All`, `General LLM`, and `Proxy`.

### Alternatives Considered
- Filtering at read time over all `proxy_logs`: Rejected because once `proxy_logs` expire (default 30d), historical inference stats would disappear, and scanning non-inference proxy rows slows dashboard queries.

---

## 3. Permanent Statistical Metadata Separation & Idempotent Backfill

### Decision
Introduce a single, slim, permanent per-request statistical metadata table **`llm_stat_records`** (mapped by composite identity `(source, id)` where `source` is `'general'` or `'proxy'`) in both RDB (`SQLite`, `PostgreSQL`, `MySQL`) and ClickHouse (`ReplacingMergeTree(ver)` with **no TTL**).

### Rationale
1. **Full per-request filterability & exact percentiles**: Storing one lightweight payload-free row per request preserves every sidebar filter (`virtual_key_id`, `selected_key_id`, `routing_rule_id`, `model_router_id`, `team_id`/`team_ids`, `customer_id`/`customer_ids`, `business_unit_id`/`business_unit_ids`, `project_id`, `user_id`, `app`, `user_agent`, `alias`, `canonical_model_name`, `stop_reason`, `tool_call_names`, `complexity_tier`, `complexity_mechanism`, `routing_engines_used`, `cache_hit_type`, `error_type`, `error_code`, `http_status_code`, `guardrail_blocked`, `guardrail_detected`, `is_batch_echo`, `metadata` JSON, numeric ranges) and exact `p90/p95/p99` latency/overhead percentiles even after raw `logs` and `proxy_logs` are purged or manually deleted.
2. **Zero request-hot-path overhead**: `LoggerPlugin` (`plugins/logging/writer.go`) and `ProxyLogWriter` (`transports/bifrost-http/proxy/logger.go`) already batch DB writes asynchronously off the request thread. Writing/updating `llm_stat_records` inside the store layer (`RDBLogStore` transaction / `ClickHouseLogStore` batch) adds zero latency to LLM inference responses.
3. **Permanent retention invariant**:
   - `DeleteLogsBatch`, `DeleteProxyLogs*Batch`, ClickHouse `logs` TTL, `DeleteLog`, `DeleteLogs`, and `DeleteProxyLogs` **never delete** from `llm_stat_records`.
   - Only `Flush` / `FlushProxyLogs` (which reap abandoned `"processing"` rows that never reached terminal state) clean matching `"processing"` rows from `llm_stat_records`.
4. **Update & Cost Recalculation sync**:
   - `Update`, `BatchUpdate`, `BulkUpdateCost`, and `UpdateProxyLog` update the corresponding fields (`status`, `latency`, `upstream_latency`, `overhead_latency`, token counts, costs, `cache_hit_type`, `error_*`, `guardrail_*`, `content_hidden` does NOT hide stats) in `llm_stat_records` idempotently (`ON CONFLICT (source, id) DO UPDATE` / ClickHouse `ver` re-insert) without double-counting.
   - In `HybridLogStore`, extracted scalar summaries (`cache_hit_type`, `error_type`, `error_code`, `http_status_code`, `guardrail_*`, `is_batch_echo`) are captured **before** `prepareDBEntry` strips heavy payload columns for object storage.
5. **PostgreSQL Materialized Views**:
   - Update `mv_logs_hourly` and `mv_filter_*` (or add `source` column to `mv_logs_hourly`) to query `llm_stat_records` instead of `logs`, so materialized views never lose historical hours when `logs` retention runs and refresh much faster without TOASTed payload columns.
6. **Idempotent Backfill**:
   - Background resumable keyset-cursor backfill (migrating existing `logs` → `source='general'` and inference `proxy_logs` → `source='proxy'`) using `INSERT ... ON CONFLICT (source, id) DO NOTHING` (RDB) / `chFilterMissing` (ClickHouse), persisted with a checkpoint cursor so live writes are never overwritten by stale rows and restarts resume cleanly.

### Alternatives Considered
- **Pre-aggregated hourly rollup table only**: Rejected per Clarification Q2 — loses per-request filter combinations (custom metadata tags, numeric ranges, exact latency percentiles, `UserFacingSuccessRate` fallback chains).
- **Two separate `log_stat_entries` and `proxy_log_stat_entries` tables**: Rejected because unifying them into `llm_stat_records` with a `source` column eliminates `UNION ALL` complexity across 13+ dashboard queries, keeps percentiles trivial, and allows a single `WHERE source IN (...)` filter.

---

## 4. Proxy Logs Offloading to Configured Object Storage (MinIO / S3)

### Decision
Implement full `ProxyLog` offloading, merge-reconcile, hydration, trace hydration, and explicit-delete cleanup in `HybridLogStore` (`framework/logstore/hybrid.go` & `framework/logstore/payload.go`), reusing the existing `objectstore.ObjectStore` configuration (`dir = "proxy-logs"`), sharded worker queues (`uploadKindProxy`, `uploadKindProxyMerge`), and `ProxyLog.HasObject` column.

### Findings & Design Details
1. **Deterministic Object Keys (`payload.go`)**:
   - `{prefix}/proxy-logs/YYYY/MM/DD/HH/{id}{ext}` (`.json.gz` or `.parquet`), matching `Log` and `MCPToolLog`. `ProxyLog` already has `has_object` (`migrations.go:6192`, `clickhousemigrate.go:802`), so **no DB schema migration** is required for object storage offloading.
   - Add `"proxy_logs"` support to `markTable(kind)` (`hybrid.go`) and `ClickHouseLogStore.MarkHasObject` (`clickhousestore.go:855`).
2. **DB-Resident vs Offloaded `ProxyLog` Fields**:
   - **Keep DB-resident** (unless `ContentHidden` forces offload, except pricing/operational):
     - All scalar/index/analytics fields (`proxy_scope`, `entry_channel`, `http_method`, `target_domain`, `endpoint_path`, `disposition`, `status`, `status_code`, `latency`, tokens, costs, routing/rule IDs, `has_object`, `content_hidden`).
     - `metadata` (for `metadata_filters` & `GetProxyLogFilterData`).
     - `token_usage` & `cache_debug` (pricing metadata, matching `Log`'s `prepareDBEntry`, so `RunProxyCostRecalcJob` never hits lossy stubs).
     - `guardrail_debug` & stripped `error_details` (via `databaseResidentPayloadFields` / `moveErrorRawBodiesToObject`).
     - Previews on non-hidden rows: `ContentSummary` (max 2048B), trimmed last user message in `input_history` / `responses_input_history`, and bounded `2048`-rune previews of `request_body`/`response_body` when non-empty (so list/search views remain fast with zero S3 reads).
   - **Offload to Object Storage**:
     - `request_headers`, `outgoing_headers`, `raw_query`, `request_body`, `response_body`, `input_history`, `responses_input_history`, `output_message`, `responses_output`, `params`, `tools`, `tool_calls`, `routing_metadata`, `plugin_logs`, `raw_request`, `raw_response`, plus full `error_details` (and `token_usage`/`cache_debug`/`metadata` snapshots).
     - Skip empty-payload uploads (e.g., headerless/bodyless `CONNECT` tunnels or initial `"processing"` rows with no content).
     - Respect `excludedPayloadFields`, `excludedRequestTypes`, and `ContentHidden` (hidden rows offload payloads and strip DB content, and `hydrateProxyLog` skips hydration when `ContentHidden` is true).
3. **Write, Reconcile, Read, Trace & Delete**:
   - `BatchCreateProxyLogsIfNotExists`: shallow-copy entries before stripping DB fields (preserving caller pointers for WebSocket broadcasts and `llm_stat_records` sync), insert via `h.inner`, and enqueue `uploadKindProxy` ONLY for newly inserted IDs.
   - `UpdateProxyLog`: fast-pass scalar/cost updates straight to `h.inner`; if `updates` carries offloadable payload fields (e.g., `LoggerPlugin` reconcile of evicted partial rows), strip/preview payload keys in `dbUpdates` and enqueue `uploadKindProxyMerge` onto `uploadShard(id)` to merge onto the stored object.
   - `FindProxyLog`: call `h.inner.FindProxyLog`, then `hydrateProxyLog` if `HasObject && !ContentHidden` (degrade gracefully on S3 read failure).
   - `GetProxyLogTrace`: call `h.inner.GetProxyLogTrace`, hydrate `Root` and `Attempts` (avoiding duplicate S3 fetches for shared pointers), and rebuild `Trace` nodes from hydrated entries.
   - `DeleteProxyLogs`: lookup `Timestamp` + `HasObject` before `h.inner.DeleteProxyLogs`, then `h.objects.DeleteBatch(ctx, keys)` (with alternate extension keys). Retention batch deletes (`DeleteProxyLogs*Batch`) delegate to `h.inner` (objects expire via bucket lifecycle policy, matching `DeleteLogsBatch`).
4. **Backward Compatibility**: Previously stored local `proxy_logs` rows have `has_object = false` and stay readable directly from DB until retention expires.

---

## 5. Proxy Logs Lazy Filter Loading & Refetch-on-Open Parity

### Decision
Bring `GET /api/proxy/logs/filterdata`, `proxyControlApi.ts`, and `ProxyFilterSidebar` (`ui/components/filters/proxyFilterSidebar.tsx`) to full behavioral parity with General Logs (`GET /api/logs/filterdata` + `LogsFilterSidebar`) while adding explicit **refetch-on-open** when expanding dropdowns.

### Findings & Gap Resolution
1. **Backend (`framework/logstore/proxylogs.go` & `transports/bifrost-http/handlers/proxy_logs.go`)**:
   - Update `GetProxyLogFilterData(ctx, dimensions []string, limit int, query string)` to accept `?q=` search and `limit = 1000` (`defaultFilterDataLimit`), apply dialect-aware case-insensitive `LIKE`/`ILIKE` filtering across SQL queries and `splitCommaListValues` / `metadata_keys` (excluding `isMetadataSystemKey`), bound non-metadata scans with `defaultFilterDataCutoffDays` (30d), validate/canonicalize `dimensions` against an allowlist, execute requested dimensions concurrently via `errgroup.SetLimit(4)`, and add `omitempty` tags to all `ProxyLogFilterData` slice fields so single-dimension responses don't emit `null` placeholders.
2. **RTK Query (`ui/lib/store/apis/proxyControlApi.ts`)**:
   - Update `getProxyLogFilterData` arg type to `{ dimensions?: string[]; q?: string } | void`, sort `dimensions`, and serialize with `URLSearchParams` (matching `logsApi.ts:468-484`).
3. **Frontend Sidebar (`ui/components/filters/proxyFilterSidebar.tsx`)**:
   - Add `searchQuery` state + `onSearch={setSearchQuery}` + `fetching={isFetching}` to `SearchableFacetSection`, passing `{ dimensions: [dimension], q: searchQuery || undefined }` to `useGetProxyLogFilterDataQuery`.
   - Keep `<SearchableCheckboxList>` mounted whenever `isOpen` is true (do not swap to `"No values observed"` on 0 search hits when `searchQuery !== ""`, preventing the search input from unmounting mid-typing).
   - **Refetch-on-open**: Use `{ skip: !isOpen && !hasActive, refetchOnMountOrArgChange: true }` (or `refetch()` when `!isUninitialized` on `onOpenChange(true)`) and reset `searchQuery` on collapse (`onOpenChange(false)`), so every open fetches fresh options while closed sections trigger zero requests on initial render. Keep `loading={isFetching && !data}` so previously fetched items stay visible without skeleton flicker during background refresh.
   - Fix `MetadataFilterSection` so nested metadata keys render directly from the parent's single `metadata_keys` query (eliminating duplicate queries), add global `q` search + per-key custom value input, and sync `defaultOpen={defaultOpen || hasActive}` when filters update externally.
