# Implementation Plan: Unified Dashboard Statistics, Durable Metadata Separation & Proxy Payload Offloading

**Branch**: `feature/custom-provider` (Spec `010-unified-dashboard-stats-metadata`) | **Date**: 2026-12-06 | **Spec**: [spec.md](file:///mnt/ssdbtrfs/projects/bifrost/specs/010-unified-dashboard-stats-metadata/spec.md)

**Input**: Feature specification from [spec.md](file:///mnt/ssdbtrfs/projects/bifrost/specs/010-unified-dashboard-stats-metadata/spec.md) and baseline reference commit `c9351e4378377efd16e09207a264752ff8da283b` (reconciling the incomplete/buggy changes in `3baa730d84ae79cbbe3123846e23e8b16b93a868`).

---

## Summary

1. **Unified Workspace Dashboard (`All` / `General LLM` / `Proxy`) & Date-Range Fixes (P1)**:
   - Replace the duplicated `SourcePanels` / `sourceSplit[T]` design from `3baa730d8` with a single unified Workspace Dashboard view where `source=all` merges General LLM (`logs`) and Proxy inference (`/v1internal:streamGenerateContent` under `/antigravity`) in a single query path across all KPIs, histograms, weighted averages, exact latency percentiles, model/dimension rankings, `compare_to_previous`, `group_by=model`, sidebar filters, and CSV/PDF exports.
   - Fix `DateTimePickerWithRange` (`ui/components/ui/datePickerWithRange.tsx`) so clicking a start date in September does not collapse to a 1-day range and erase multi-month selection when picking an end date in December, and accept both RFC3339Nano and Unix epoch timestamps cleanly in backend `logging.go` handlers.
2. **Permanent Statistical Metadata Separation & Backfill (P2)**:
   - Introduce a payload-free, permanently retained per-request table `llm_stat_records` (composite key `(source, id)`) across RDB (SQLite, PostgreSQL, MySQL) and ClickHouse (`ReplacingMergeTree(ver)` with no TTL).
   - Sync writes, updates, and cost recalculations asynchronously at the store/batch layer (zero hot-path latency). Never delete `llm_stat_records` during log retention (`DeleteLogsBatch`, `DeleteProxyLogs*Batch`, ClickHouse TTL) or manual deletes (`DeleteLog`, `DeleteLogs`, `DeleteProxyLogs`).
   - Re-point PostgreSQL materialized views (`mv_logs_hourly` / `mv_filter_*`) to `llm_stat_records` (with `source`) and run an idempotent, checkpointed background backfill from existing `logs` and inference `proxy_logs`.
3. **Proxy Logs Offloading to Object Storage / MinIO (P3)**:
   - Implement full `ProxyLog` payload offloading, `uploadKindProxyMerge` reconciliation, `FindProxyLog` / `GetProxyLogTrace` hydration, and `DeleteProxyLogs` object cleanup inside `HybridLogStore` (`framework/logstore/hybrid.go` & `payload.go`), reusing `ProxyLog.HasObject`, `{prefix}/proxy-logs/YYYY/MM/DD/HH/{id}{ext}`, and existing object-store settings.
4. **Proxy Logs Lazy Filter Loading & Refetch-on-Open Parity (P2)**:
   - Add `?q=` server-side search, allowlisted `dimensions`, 30-day cutoff, `limit = 1000`, `omitempty` JSON tags, and concurrent execution to `GET /api/proxy/logs/filterdata`.
   - Update `proxyControlApi.ts` and `ProxyFilterSidebar` (`ui/components/filters/proxyFilterSidebar.tsx`) for zero initial fetches when collapsed, `refetchOnMountOrArgChange: true` on every dropdown open, live server-side `q` search, and unified `MetadataFilterSection` search/custom input parity with `/workspace/logs`.

---

## Technical Context

**Language/Version**: Go `1.27.4` (`go.work` multi-module workspace: `core`, `framework`, `transports`, `plugins/*`); TypeScript + React (Next.js/TanStack Router, Vite) in `ui/`.  
**Primary Dependencies**: GORM (SQLite, PostgreSQL, MySQL), ClickHouse driver, `fasthttp` + `fasthttp/router`, `sonic`, `objectstore` (MinIO/S3, GCS, Azure, Parquet), Sidekiq job runner; React, RTK Query (`@reduxjs/toolkit`), `nuqs`, `react-day-picker` (`DateTimePickerWithRange`), Recharts, Radix UI.  
**Storage**: Relational DB (SQLite/PostgreSQL/MySQL) or ClickHouse via `LogStore` (`RDBLogStore` / `ClickHouseLogStore`), optionally wrapped by `HybridLogStore` + `objectstore.ObjectStore` (MinIO/S3/GCS/Azure).  
**Testing**: Go `testing` + `testify` (`go test ./logstore/...`, `go test ./bifrost-http/handlers/...`, `cd plugins/logging && go test ./...`), Vitest (`cd ui && pnpm exec vitest run`), and live dev server verification (`make dev` on `http://localhost:2972`, no `make build` needed in dev).  
**Target Platform**: Linux server + Web UI (`localhost:2972` in dev).  
**Project Type**: Multi-module Go backend + React/TypeScript SPA frontend.  
**Performance Goals**: Zero added allocations/DB calls on synchronous LLM/HTTP request paths (all log/stat persistence stays inside existing async batch writers); multi-month (90+ day) dashboard queries < 3s; 0 eager `/api/proxy/logs/filterdata` calls on collapsed Proxy Logs sidebar mount.  
**Constraints**:
- Never modify `GOCACHE` or `GOTMPDIR` env vars without explicit user confirmation.
- Use `pnpm` only in `ui/` (never `npm`/`npx`).
- Preserve `/antigravity` isolation in raw `proxy_logs` vs `logs` (`TestProxyRequestIsolation_WritesProxyLogsOnly`).
- Never store stream-sized buffers in `BifrostContext`.
- Only commit files we modified ourselves; never touch staged files belonging to others.  
**Scale/Scope**: Multi-month analytical queries across millions of `llm_stat_records` rows, high-volume streaming/non-streaming proxy requests, and 13+ dashboard endpoints + 18 proxy filter dimensions.

---

## Constitution Check

*GATE: Checked pre-Phase 0 and re-verified post-Phase 1 design.*

1. **Multi-module `go.work` & `pnpm` discipline**: All Go changes stay cleanly scoped inside `framework/logstore`, `transports/bifrost-http/handlers`, `transports/bifrost-http/proxy`, and `plugins/logging` (`go mod tidy` only inside touched module if dependencies change — none needed); all UI changes use `pnpm` inside `ui/`. **PASS**.
2. **Request-flow cost & async isolation (`AGENTS.md`)**: Neither `llm_stat_records` writes nor ProxyLog MinIO uploads execute on the synchronous inference request path; both run inside existing async background workers (`LoggerPlugin.batchWriter`, `ProxyLogWriter`, `HybridLogStore.uploadQueues`, and background backfill). Benchmarks (`Benchmark* -benchmem`) will be added/run for any modified request-path or hot store helpers. **PASS**.
3. **Proxy vs General raw-log isolation**: `logs` and `proxy_logs` remain completely separate raw-log tables (`BatchCreateProxyLogsIfNotExists` stays isolated from `logs`). Only analytical metadata is normalized into `llm_stat_records` with explicit `source IN ('general', 'proxy')`. **PASS**.
4. **`c9351e43` baseline alignment**: Reverting/replacing the split-panel `sourcePanels.tsx` and `sourceSplit[T]` regressions from `3baa730d8` restores clean single-panel dashboard ergonomics from `c9351e43` while delivering unified `All`/`General`/`Proxy` querying. **PASS**.

---

## Project Structure

### Documentation (this feature)

```text
specs/010-unified-dashboard-stats-metadata/
├── plan.md              # This file (/speckit-plan output)
├── spec.md              # Feature specification + clarifications
├── research.md          # Phase 0 findings & decisions
├── data-model.md        # Phase 1 schema, partitioning & state transitions
├── quickstart.md        # Phase 1 end-to-end validation scenarios
├── checklists/
│   └── requirements.md  # Spec quality checklist
└── contracts/
    └── api-contracts.md # Phase 1 HTTP, UI & filter contracts
```

### Source Code (affected repository directories)

```text
framework/logstore/
├── tables.go                 # LLMStatRecord model & helper builders
├── migrations.go             # llm_stat_records table & indexes (SQLite/Postgres/MySQL)
├── clickhousemigrate.go      # llm_stat_records ReplacingMergeTree(ver) (no TTL)
├── store.go                  # LogStore interface updates (dashboard source, filterdata q/limit)
├── rdb.go                    # Stats/histograms/rankings/filterdata queries on llm_stat_records + sync hooks + backfill
├── matviews.go               # Re-point mv_logs_hourly & mv_filter_* to llm_stat_records (with source)
├── clickhousestore.go        # ClickHouse write/update sync + MarkHasObject("proxy_logs")
├── proxylogs.go              # ProxyLogFilterData omitempty, q search, 30d cutoff, inference classification
├── payload.go                # ProxyLog payload extraction/merging/clearing + proxyLogKey
├── hybrid.go                 # HybridLogStore ProxyLog offload/merge/hydrate/trace/delete + stats metadata extraction pre-strip
└── *_test.go                 # Unit/integration tests for stats separation, backfill, proxy offloading, unified queries

plugins/logging/
├── writer.go                 # Ensure proxy & general batch create/update preserve stats metadata
├── proxy.go                  # Proxy inference classification & cost recalc stats sync
└── costrecalc.go             # Cost recalc stats sync verification

transports/bifrost-http/handlers/
├── logging.go                # Unified source routing, RFC3339Nano+Unix timestamp parsing, compare_to_previous & group_by parity
├── logging_source.go         # Unified source dispatch & /api/logs/filterdata?source=...
└── proxy_logs.go             # /api/proxy/logs/filterdata dimensions allowlist, q search, limit

ui/
├── components/ui/datePickerWithRange.tsx             # Fix multi-month range collapse & preset-to-custom 00:00..23:59 transition
├── components/filters/logsFilterSidebar.tsx          # Source-aware filterdata & hiding general-only facets in proxy mode
├── components/filters/proxyFilterSidebar.tsx         # Lazy-load + refetch-on-open + server q search + MetadataFilterSection parity
├── lib/store/apis/logsApi.ts                         # DashboardDataSource ("all"|"general"|"proxy"), source on filterdata
├── lib/store/apis/proxyControlApi.ts                 # getProxyLogFilterData { dimensions, q } + sorted params
└── app/workspace/dashboard/                          # Remove SourcePanels duplication; unified single-panel views & exports
```

**Structure Decision**: Multi-module Go backend (`framework`, `plugins/logging`, `transports`) + Vite/React SPA (`ui/`), preserving existing module boundaries and `go.work` workspace structure.

---

## Implementation Phases Overview

1. **Phase A — Permanent Statistical Metadata Table & Idempotent Backfill (`framework/logstore`, `plugins/logging`)**:
   - Create `llm_stat_records` schema & migrations (RDB + ClickHouse without TTL) and `llm_stats_backfill_state`.
   - Implement extraction helpers (`NewLLMStatRecordFromLog`, `NewLLMStatRecordFromProxyLog` gated by `IsProxyDashboardInference`) and store-layer transactional/batch sync on `Create*`, `BatchCreate*`, `Update*`, `BulkUpdateCost`, `Flush*` (ignoring `Delete*` & retention batches).
   - Add resumable idempotent background backfill from existing `logs` and inference `proxy_logs`, and update PostgreSQL `mv_logs_hourly` / `mv_filter_*` to read from `llm_stat_records`.
2. **Phase B — Unified Dashboard Queries, Date Range Fix & Source-Aware Filters (`framework/logstore`, `handlers`, `ui/`)**:
   - Route all Workspace Dashboard stats, histograms, rankings, and `/api/logs/filterdata` queries through `llm_stat_records` filtered by `source` (`all` = no filter, `general` = `'general'`, `proxy` = `'proxy'`), supporting `compare_to_previous` and `group_by=model` uniformly across all 3 modes.
   - Fix `logging.go` timestamp parsing (`RFC3339Nano` + Unix seconds/millis, 400 on malformed) and `DateTimePickerWithRange` multi-month range selection.
   - Remove `SourcePanels` / `sourceSplit` duplication so `All` renders one unified dashboard and unified CSV/PDF export, and make `LogsFilterSidebar` source-aware.
3. **Phase C — Proxy Logs Object Storage (MinIO) Offloading (`framework/logstore`)**:
   - Implement `HybridLogStore` ProxyLog upload (`uploadKindProxy` / `uploadKindProxyMerge`), DB preview/pricing preservation, `FindProxyLog` & `GetProxyLogTrace` hydration, `DeleteProxyLogs` S3 batch deletion, and `ClickHouseLogStore.MarkHasObject` `"proxy_logs"` support.
4. **Phase D — Proxy Logs Lazy Filter & Refetch-on-Open Parity (`framework/logstore`, `handlers`, `ui/`)**:
   - Upgrade `GET /api/proxy/logs/filterdata`, `proxyControlApi.ts`, and `ProxyFilterSidebar` for lazy loading, refetch-on-open (`refetchOnMountOrArgChange: true`), server `?q=` search, and unified `MetadataFilterSection` UX matching `/workspace/logs`.

---

## Complexity Tracking

No constitution violations. Reusing `llm_stat_records` as a single unified analytical table eliminates `UNION ALL` duplication across 16 query methods while simultaneously solving permanent stats retention and `All`-mode exact percentiles.
