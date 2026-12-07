---

description: "Task list for Unified Dashboard Statistics, Durable Metadata Separation, Proxy Lazy Filters & Proxy Payload Offloading"
---

# Tasks: Unified Dashboard Statistics, Durable Metadata Separation & Proxy Payload Offloading

**Input**: Design documents from `/specs/010-unified-dashboard-stats-metadata/`
**Prerequisites**: [plan.md](file:///mnt/ssdbtrfs/projects/bifrost/specs/010-unified-dashboard-stats-metadata/plan.md), [spec.md](file:///mnt/ssdbtrfs/projects/bifrost/specs/010-unified-dashboard-stats-metadata/spec.md), [research.md](file:///mnt/ssdbtrfs/projects/bifrost/specs/010-unified-dashboard-stats-metadata/research.md), [data-model.md](file:///mnt/ssdbtrfs/projects/bifrost/specs/010-unified-dashboard-stats-metadata/data-model.md), [api-contracts.md](file:///mnt/ssdbtrfs/projects/bifrost/specs/010-unified-dashboard-stats-metadata/contracts/api-contracts.md), [quickstart.md](file:///mnt/ssdbtrfs/projects/bifrost/specs/010-unified-dashboard-stats-metadata/quickstart.md)

**Organization**: Tasks are grouped by user story in priority order (P1 → P2 → P3) so each increment can be implemented, tested, and verified independently.

## Format: `[ID] [P?] [Story] Description`

- **[P]**: Can run in parallel (different files, no dependencies on incomplete tasks)
- **[Story]**: User story label (`[US1]`, `[US2]`, `[US3]`, `[US4]`) — omitted on Setup, Foundational, and Polish phases
- Exact file paths and `data-model.md` entity/field citations are included in task descriptions

---

## Phase 1: Setup (Baseline Verification & Workspace Prep)

**Purpose**: Establish baseline test health and verify `c9351e4378377efd16e09207a264752ff8da283b` vs `3baa730d84ae79cbbe3123846e23e8b16b93a868` reference points before edits.

- [X] T001 Verify the diff inventory between baseline `c9351e4378377efd16e09207a264752ff8da283b` and `3baa730d84ae79cbbe3123846e23e8b16b93a868` already documented in `specs/010-unified-dashboard-stats-metadata/research.md` matches the current repository state before editing
- [X] T002 [P] Verify existing Go logstore and handler test suites compile and run cleanly in `framework/logstore/` and `transports/bifrost-http/handlers/`
- [X] T003 [P] Verify existing frontend Vitest suite runs cleanly via `pnpm exec vitest run` in `ui/`

---

## Phase 2: Foundational (Blocking Prerequisites)

**Purpose**: Define the shared permanent metadata model (`LLMStatRecord`), database migrations (RDB + ClickHouse without TTL), backfill checkpoint model (`LLMStatsBackfillState`), extraction/eligibility helpers, and `LogStore` / `SearchFilters` interface extensions required by all user stories.

**⚠️ CRITICAL**: Complete this phase before beginning user story phases.

- [X] T004 Define `LLMStatRecord` struct and `TableName() ("llm_stat_records")` in `framework/logstore/tables.go` citing all constrained fields from `data-model.md`: `LLMStatRecord.Source`, `LLMStatRecord.ID`, `LLMStatRecord.Timestamp`, `LLMStatRecord.CreatedAt`, `LLMStatRecord.ParentRequestID`, `LLMStatRecord.FallbackIndex`, `LLMStatRecord.SessionID`, `LLMStatRecord.AgentCorrelationID`, `LLMStatRecord.ObjectType`, `LLMStatRecord.IsPassthrough`, `LLMStatRecord.Status`, `LLMStatRecord.StopReason`, `LLMStatRecord.Provider`, `LLMStatRecord.Model`, `LLMStatRecord.CanonicalModelName`, `LLMStatRecord.Alias`, `LLMStatRecord.Stream`, `LLMStatRecord.Latency`, `LLMStatRecord.UpstreamLatency`, `LLMStatRecord.OverheadLatency`, `LLMStatRecord.PromptTokens`, `LLMStatRecord.CompletionTokens`, `LLMStatRecord.TotalTokens`, `LLMStatRecord.CachedReadTokens`, `LLMStatRecord.CachedWriteTokens`, `LLMStatRecord.Cost`, `LLMStatRecord.InputCost`, `LLMStatRecord.OutputCost`, `LLMStatRecord.AdditionalCost`, `LLMStatRecord.IsBatchEcho`, `LLMStatRecord.SelectedKeyID`, `LLMStatRecord.SelectedKeyName`, `LLMStatRecord.VirtualKeyID`, `LLMStatRecord.VirtualKeyName`, `LLMStatRecord.RoutingRuleID`, `LLMStatRecord.RoutingRuleName`, `LLMStatRecord.ModelRouterID`, `LLMStatRecord.ModelRouterName`, `LLMStatRecord.RoutingEnginesUsedStr`, `LLMStatRecord.ToolCallNamesStr`, `LLMStatRecord.ComplexityTier`, `LLMStatRecord.ComplexityMechanism`, `LLMStatRecord.UserID`, `LLMStatRecord.UserName`, `LLMStatRecord.TeamID`, `LLMStatRecord.TeamName`, `LLMStatRecord.TeamIDs`, `LLMStatRecord.TeamNames`, `LLMStatRecord.CustomerID`, `LLMStatRecord.CustomerName`, `LLMStatRecord.CustomerIDs`, `LLMStatRecord.CustomerNames`, `LLMStatRecord.BusinessUnitID`, `LLMStatRecord.BusinessUnitName`, `LLMStatRecord.BusinessUnitIDs`, `LLMStatRecord.BusinessUnitNames`, `LLMStatRecord.ProjectID`, `LLMStatRecord.ProjectName`, `LLMStatRecord.App`, `LLMStatRecord.UserAgent`, `LLMStatRecord.CacheHitType`, `LLMStatRecord.ErrorType`, `LLMStatRecord.ErrorCode`, `LLMStatRecord.HTTPStatusCode`, `LLMStatRecord.GuardrailOutcome`, `LLMStatRecord.GuardrailRules`, `LLMStatRecord.GuardrailActions`, and `LLMStatRecord.Metadata`
- [X] T005 Define `LLMStatsBackfillState` model (`llm_stats_backfill_state`) in `framework/logstore/tables.go` citing `data-model.md` (`LLMStatsBackfillState.Source`, `LLMStatsBackfillState.LastTimestamp`, `LLMStatsBackfillState.LastID`, `LLMStatsBackfillState.Completed`, `LLMStatsBackfillState.RowsMigrated`, `LLMStatsBackfillState.UpdatedAt`) and add `Source string` (`"" | "all" | "general" | "proxy"`) to `SearchFilters`
- [X] T006 Implement `IsProxyDashboardInference(*ProxyLog) bool` (citing `data-model.md` `ProxyLog.EndpointPath`, `ProxyLog.EntryChannel`, `ProxyLog.IsPassthrough`), `NewLLMStatRecordFromLog(*Log)`, and `NewLLMStatRecordFromProxyLog(*ProxyLog)` (including `CachedReadTokens`/`CachedWriteTokens` extraction from `TokenUsageParsed.PromptTokensDetails`, `cache_hit_type`, `error_type`, `error_code`, `http_status_code`, `guardrail_outcome`, `guardrail_rules`, `guardrail_actions`, `is_batch_echo`, and sanitized `metadata` extraction) in `framework/logstore/stats_records.go`
- [X] T007 [P] Add RDB migration `migrationAddLLMStatRecordsTable` creating `llm_stat_records` (composite PK `(source, id)` and all analytical/DAC indexes per `data-model.md`) and `llm_stats_backfill_state` in `framework/logstore/migrations.go`
- [X] T008 [P] Add ClickHouse migration creating `llm_stat_records` (`ENGINE = ReplacingMergeTree(ver)`, `PARTITION BY toYYYYMM(timestamp)`, `ORDER BY (source, timestamp, id)`, explicitly NO TTL per `data-model.md`) and `llm_stats_backfill_state` in `framework/logstore/clickhousemigrate.go`
- [X] T009 Update `LogStore` interface in `framework/logstore/store.go` (and `HybridLogStore` pass-throughs in `framework/logstore/hybrid.go`) for source-aware `GetAvailableFilterData` / distinct methods and updated `GetProxyLogFilterData(ctx context.Context, dimensions []string, limit int, query string) (*ProxyLogFilterData, error)`

**Checkpoint**: Foundation ready — user story phases can now proceed in priority order.

---

## Phase 3: User Story 1 - Reliable Workspace Dashboard Statistics Across All, Proxy, and General LLM Modes (Priority: P1) 🎯 MVP

**Goal**: Deliver accurate, unified single-panel Workspace Dashboard statistics across **All**, **General LLM**, and **Proxy** modes (counting only `/v1internal:streamGenerateContent` under `/antigravity` as Proxy inference) over arbitrary multi-month custom date ranges (e.g., September to present), with source-aware sidebar filters and unified exports.

**Independent Test**: Seed General LLM logs, Proxy inference logs (`/v1internal:streamGenerateContent`), and non-inference proxy logs (`/antigravity/proxy` / telemetry) spanning September through December; select September–December in the dashboard calendar; switch between **All**, **General LLM**, and **Proxy** and verify unified totals, weighted averages, exact p90/p95/p99 percentiles, `compare_to_previous` trends, rankings, sidebar filter options, and CSV/PDF exports match expected values.

### Implementation for User Story 1

- [X] T010 [US1] Implement `applyStatRecordFilters` and `scopedStatsDB` on `RDBLogStore` reading `llm_stat_records` (filtering `source` when `"general"` or `"proxy"` and reading both when `"all"` or omitted with `SearchFilters.Source`, preserving `agent_logs` and `warp_topic_assignments` joins and DAC scopes) in `framework/logstore/stats_queries.go`
- [X] T011 [US1] Route `GetStats`, `GetHistogram`, `GetTokenHistogram`, `GetCostHistogram`, `GetModelHistogram`, `GetLatencyHistogram`, `GetThroughputHistogram`, `GetProviderCostHistogram`, `GetProviderTokenHistogram`, `GetProviderLatencyHistogram`, `GetProviderThroughputHistogram`, `GetDimensionCostHistogram`, `GetDimensionTokenHistogram`, `GetDimensionLatencyHistogram`, `GetModelRankings`, and `GetDimensionRankings` in `framework/logstore/rdb.go` to query `llm_stat_records` uniformly across `"general"`, `"proxy"`, and `"all"` (preserving `ModelGroupBy` and exact percentiles)
- [X] T012 [US1] Add source-aware distinct query support (`GetDistinctModels`, `GetDistinctAliases`, `GetDistinctKeyPairs`, `GetDistinctRoutingEngines`, `GetDistinctToolCallNames`, `GetDistinctStopReasons`, `GetDistinctUserAgents`, `GetDistinctApps`, `GetDistinctMetadataKeys` reading `llm_stat_records` filtered by `source`) in `framework/logstore/rdb.go` and `transports/bifrost-http/handlers/logging.go`
- [X] T013 [US1] Replace `sourceSplit[T]` / `serveBySource` split dispatch in `transports/bifrost-http/handlers/logging_source.go` and `transports/bifrost-http/handlers/logging.go` so `source=all|general|proxy` returns the unified single payload contract per `contracts/api-contracts.md` across all 16 dashboard endpoints (including `compare_to_previous=true`, `group_by=model`, and `applyCurrentRankingNames`) and `/api/logs/filterdata`
- [X] T014 [US1] Update timestamp parsing in `transports/bifrost-http/handlers/logging.go` (`getLogs`, `getLogsStats`, `parseHistogramFilters`) to accept both `RFC3339Nano` and Unix epoch seconds/milliseconds and return HTTP `400` on malformed timestamps per `contracts/api-contracts.md`
- [X] T015 [P] [US1] Fix `DateTimePickerWithRange` in `ui/components/ui/datePickerWithRange.tsx` so clicking a start date retains `{ from, to: undefined }` until the second date click completes the multi-month range (allowing single-day on second click of the same date) and defaults preset-to-custom transitions to `00:00`–`23:59`
- [X] T016 [P] [US1] Update `ui/lib/store/apis/logsApi.ts` so `DashboardDataSource` supports `"all" | "general" | "proxy"`, `sourceParams` sends `source` on dashboard stats/histograms/rankings and `getAvailableFilterData`, and `ui/app/workspace/dashboard/components/dashboardSourceSelector.tsx` matches `"all" | "general" | "proxy"`
- [X] T017 [US1] Remove `SourcePanels` dual-panel duplication in `ui/app/workspace/dashboard/page.tsx` and delete/retire `ui/app/workspace/dashboard/components/sourcePanels.tsx` so **All**, **General LLM**, and **Proxy** each render one unified dashboard view and unified CSV/PDF export (`ui/app/workspace/dashboard/components/exportPopover.tsx`, `ui/app/workspace/dashboard/utils/exportUtils.ts`)
- [X] T018 [US1] Update `LogsFilterSidebar` in `ui/components/filters/logsFilterSidebar.tsx` to accept `source`, pass `source` to `useGetAvailableFilterDataQuery`, query observed providers for `proxy`/`all`, and hide/disable general-only sections (`Teams`, `Customers`, `Business Units`, `Projects`, `Users`, `Topics`, `Agents`, `Guardrails`) when `source === "proxy"`
- [X] T019 [P] [US1] Add Go tests for unified `all`/`general`/`proxy` stats, percentiles, `compare_to_previous`, `group_by=model`, timestamp parsing, and proxy inference vs non-inference filtering in `framework/logstore/stats_records_test.go` and `transports/bifrost-http/handlers/logging_source_test.go`
- [X] T020 [P] [US1] Add Vitest tests covering multi-month `DateTimePickerWithRange` selection, unified `All` dashboard rendering/export, and source-aware filter sidebar in `ui/app/workspace/dashboard/dashboardSourceUnified.test.tsx` and `ui/components/ui/datePickerWithRange.test.tsx`

**Checkpoint**: User Story 1 (MVP) is complete and independently testable across backend and Web UI.

---

## Phase 4: User Story 2 - Separation of Statistical Metadata from Request/Response Payloads (Priority: P2)

**Goal**: Ensure `llm_stat_records` stays synchronized on every async write, update, and cost recalculation, remains immune to log retention and manual deletion, re-points PostgreSQL materialized views onto `llm_stat_records`, and idempotently backfills existing historical logs.

**Independent Test**: Write General LLM and Proxy inference logs with prompt, completion, cached tokens, cost, latency, and metadata tags; trigger both manual deletions (`DELETE /api/logs`, `DELETE /api/proxy/logs`) and retention expiry (`DeleteLogsBatch`, `DeleteProxyLogs*Batch`); confirm raw logs disappear from log search while Workspace Dashboard reports 100% unchanged historical KPIs, histograms, percentiles, and rankings; verify cost recalculation updates `llm_stat_records` without double-counting; verify backfill is resumable and idempotent.

### Implementation for User Story 2

- [X] T021 [US2] Add transactional `llm_stat_records` upserts (`Create`, `CreateIfNotExists`, `BatchCreateIfNotExists`, `BatchCreateProxyLogsIfNotExists` gated by `IsProxyDashboardInference`) in `framework/logstore/rdb.go`, `framework/logstore/proxylogs.go`, and `framework/logstore/clickhousestore.go`
- [X] T022 [US2] Add `llm_stat_records` update and cost-recalculation synchronization (`Update`, `BatchUpdate`, `BulkUpdateCost`, `UpdateProxyLog`) plus stale `"processing"` cleanup (`Flush`, `FlushProxyLogs`) in `framework/logstore/rdb.go`, `framework/logstore/proxylogs.go`, and `framework/logstore/clickhousestore.go` (preserving `llm_stat_records` on `DeleteLog`, `DeleteLogs`, `DeleteLogsBatch`, `DeleteProxyLogs`, `DeleteProxyLogsBatch`, `DeleteProxyLogsNonStreamGenerateBatch`, `DeleteProxyLogsStreamGenerateBatch`)
- [X] T023 [US2] Capture statistical metadata fields (`cache_hit_type`, `error_type`, `error_code`, `http_status_code`, `guardrail_outcome`, `is_batch_echo`, `metadata`) in `HybridLogStore` before `prepareDBEntry` strips payload columns in `framework/logstore/hybrid.go` so offloaded logs populate full `llm_stat_records`
- [X] T024 [US2] Re-point PostgreSQL materialized views (`mv_logs_hourly` with `source` column and `mv_filter_*`) to query `llm_stat_records` instead of `logs` in `framework/logstore/matviews.go` and `framework/logstore/migrations.go` so matview refreshes never erase expired hours
- [X] T025 [US2] Implement resumable, keyset-cursor, idempotent background backfill (`RunLLMStatsBackfill`) migrating existing `logs` (`source = "general"`) and inference `proxy_logs` (`source = "proxy"`) into `llm_stat_records` using `LLMStatsBackfillState` checkpoints in `framework/logstore/stats_backfill.go` and trigger startup background execution alongside `LogsCleaner`/`AsyncJobCleaner` initialization in `transports/bifrost-http/server/server.go`
- [X] T026 [US2] Verify `RunCostRecalcJob` (`plugins/logging/costrecalc.go`) and `RunProxyCostRecalcJob` (`plugins/logging/proxy.go`) update `llm_stat_records` costs (including `additional_cost`) without duplicate counting
- [X] T027 [P] [US2] Add comprehensive Go tests verifying stats survival after manual deletion, retention batch deletion, `Flush`, `HybridLogStore` pre-strip extraction, cost recalculation sync, and idempotent resumable backfill in `framework/logstore/stats_retention_backfill_test.go`

**Checkpoint**: Statistical metadata is permanently separated from payload lifecycle and historical logs are backfilled.

---

## Phase 5: User Story 4 - On-Demand Lazy Filter Loading in Proxy Logs Parity with General Logs (Priority: P2)

**Goal**: Align `/workspace/proxy` filter dropdowns (`ProxyFilterSidebar` + `GET /api/proxy/logs/filterdata`) with `/workspace/logs` so initial page render performs zero facet queries for closed sections, every dropdown open fetches fresh options (`refetchOnMountOrArgChange: true`), and typing searches server-side via `?q=`.

**Independent Test**: Open `/workspace/proxy` with Network monitoring and all filter sections collapsed; verify zero `/api/proxy/logs/filterdata` calls on load; expand **Models** and verify a dimension-scoped request fires; type a query and verify `?dimensions=models&q=...` fires without unmounting the input on 0 matches; close **Models**, ingest a new model, re-open **Models**, and verify a fresh refetch displays the new model.

### Implementation for User Story 4

- [X] T028 [US4] Update `ProxyLogFilterData` struct in `framework/logstore/proxylogs.go` to add `omitempty` tags on all slice/map fields (`data-model.md` `ProxyLogFilterData`) and implement `GetProxyLogFilterData(ctx, dimensions, limit, query)` with dialect-aware `?q=` filtering (`applyLikeFilter` + `splitCommaListValues`), 30-day recency cutoff (`defaultFilterDataCutoffDays = 30`), `limit = 1000`, `isMetadataSystemKey` exclusion, and `errgroup.SetLimit(4)` execution
- [X] T029 [US4] Update `ProxyLogsHandler.getFilterData` and `parseProxyFilterDimensions` in `transports/bifrost-http/handlers/proxy_logs.go` to allowlist/deduplicate/sort `dimensions`, parse `?q=`, and pass `defaultFilterDataLimit` (1000) per `contracts/api-contracts.md`
- [X] T030 [P] [US4] Update `getProxyLogFilterData` in `ui/lib/store/apis/proxyControlApi.ts` to accept `{ dimensions?: string[]; q?: string } | void`, sort `dimensions`, and serialize with `URLSearchParams` per `contracts/api-contracts.md`
- [X] T031 [US4] Update `SearchableFacetSection` and `MetadataFilterSection` in `ui/components/filters/proxyFilterSidebar.tsx` to use `skip: !isOpen && !hasActive`, `refetchOnMountOrArgChange: true`, server-side `searchQuery` (`q`), keep `<SearchableCheckboxList>` mounted on 0-hit searches, reset `searchQuery` on collapse, eliminate duplicate child `metadata_keys` queries, and add global search + per-key custom value input in `MetadataFilterSection`
- [X] T032 [P] [US4] Add Go tests for `GetProxyLogFilterData` (`?q=`, 30d cutoff, allowlist validation, `omitempty` JSON output) in `framework/logstore/proxylogs_test.go` and handler tests in `transports/bifrost-http/handlers/proxy_logs_test.go`
- [X] T033 [P] [US4] Update Vitest tests in `ui/app/workspace/proxy/proxyParity.test.tsx` to assert 0 initial calls when collapsed, `?q=` forwarding, 0-hit search input retention, and refetch-on-open (`refetchOnMountOrArgChange: true`)

**Checkpoint**: Proxy Logs filter sidebar achieves full lazy-load, server search, and refetch-on-open parity with General Logs.

---

## Phase 6: User Story 3 - Offloading Proxy Log Payloads to Configured Object Storage (Priority: P3)

**Goal**: Offload eligible `ProxyLog` payloads (`request_headers`, `outgoing_headers`, `raw_query`, `request_body`, `response_body`, `input_history`, `responses_input_history`, `output_message`, `responses_output`, `params`, `tools`, `tool_calls`, `routing_metadata`, `plugin_logs`, `raw_request`, `raw_response`, error raw bodies) to configured object storage (MinIO/S3/GCS/Parquet) via `HybridLogStore`, keeping DB previews and pricing metadata (`token_usage`, `cache_debug`) local, hydrating transparently on detail/trace reads, and cleaning objects on manual delete.

**Independent Test**: Enable MinIO/in-memory `ObjectStore` with `HybridLogStore`; ingest streaming, non-streaming, reconciled, and content-hidden proxy logs; verify `has_object = true` in DB, `{prefix}/proxy-logs/YYYY/MM/DD/HH/{id}{ext}` exists in object storage, bulky columns are stripped from DB while previews and `token_usage`/`cache_debug` remain resident, `FindProxyLog` and `GetProxyLogTrace` hydrate full payloads (and skip hydration when `ContentHidden = true`), and `DeleteProxyLogs` removes both DB rows and S3 objects.

### Implementation for User Story 3

- [X] T034 [P] [US3] Add `proxyLogKey` (`{prefix}/proxy-logs/YYYY/MM/DD/HH/{id}{ext}`), `ExtractProxyPayloadFiltered`, `PrepareProxyDBEntryWithPolicy`, `MergeProxyPayloadFromJSON`, `isProxyPayloadEmpty`, and `skipsProxyOffload` in `framework/logstore/payload.go` citing `data-model.md` `ProxyLog.HasObject`, `ProxyLog.ContentHidden`, `ProxyLog.ContentSummary`, and 2048-rune preview handling on `ProxyLog.RequestBody` / `ProxyLog.ResponseBody`
- [X] T035 [P] [US3] Add `"proxy_logs"` support to `ClickHouseLogStore.MarkHasObject` in `framework/logstore/clickhousestore.go`
- [X] T036 [US3] Implement `uploadKindProxy` and `uploadKindProxyMerge` in `framework/logstore/hybrid.go` (`markTable`, `processUpload` existence check + `UpdateProxyLog` `has_object` flip, `mergeIntoStoredProxyObject`), and shallow-copy offloading in `HybridLogStore.BatchCreateProxyLogsIfNotExists` (propagating `ContentSummary` back to caller entries and enqueuing only newly inserted IDs)
- [X] T037 [US3] Implement payload-aware `HybridLogStore.UpdateProxyLog` (fast-passing scalar/cost updates, stripping/previewing payload keys + enqueuing `uploadKindProxyMerge` on `uploadShard(id)`) in `framework/logstore/hybrid.go`
- [X] T038 [US3] Implement `HybridLogStore.FindProxyLog` hydration (`hydrateProxyLog`, enforcing `HasObject && !ContentHidden` and graceful S3 fallback including clear missing/purged payload handling), `HybridLogStore.GetProxyLogTrace` (hydrating `Root` + `Attempts` without duplicate fetches and rebuilding `Trace` nodes), and `HybridLogStore.DeleteProxyLogs` (pre-lookup `HasObject` keys + `objects.DeleteBatch`) in `framework/logstore/hybrid.go`
- [X] T039 [P] [US3] Add `HybridLogStore` ProxyLog unit & integration tests (JSON + Parquet, `uploadKindProxyMerge`, `excludedPayloadFields`, `excludedRequestTypes`, `ContentHidden`, `FindProxyLog`, `GetProxyLogTrace`, `DeleteProxyLogs`, and graceful S3 error handling) in `framework/logstore/hybrid_proxy_test.go`

**Checkpoint**: Proxy log offloading, hydration, trace hydration, and deletion cleanup work consistently with General LLM logs.

---

## Phase 7: Polish, Benchmarks & End-to-End Validation

**Purpose**: Verify request-path performance guarantees (`AGENTS.md`), run full multi-module test suites, and execute all live scenarios from `quickstart.md` against `make dev` (`http://localhost:2972`).

- [X] T040 [P] Add and run `-benchmem` microbenchmarks for `NewLLMStatRecordFromLog`, `NewLLMStatRecordFromProxyLog`, `PrepareProxyDBEntryWithPolicy`, and `GetStats` plus a seeded multi-month (90+ day) `GetStats`/histogram/rankings latency check (`< 3s` per `SC-004`) in `framework/logstore/stats_bench_test.go`
- [X] T041 [P] Run full Go test suites (`cd framework && go test ./logstore/...`, `cd transports && go test ./bifrost-http/handlers/... ./bifrost-http/proxy/...`, `cd plugins/logging && go test ./...`) and fix any regressions
- [X] T042 [P] Run full frontend Vitest suite (`cd ui && pnpm exec vitest run`) and TypeScript check (`cd ui && pnpm exec tsc --noEmit`)
- [ ] T043 Validate all 4 end-to-end scenarios in `specs/010-unified-dashboard-stats-metadata/quickstart.md` against running `make dev` (`http://localhost:2972`) covering Sept–Now custom range, All/General/Proxy modes, metadata survival after deletion (including purged/expired log-detail empty/indication state), MinIO proxy offloading, and Proxy Logs lazy filter refetch-on-open

---

## Dependencies & Execution Order

### Phase Dependencies

- **Phase 1 (Setup)**: Starts immediately.
- **Phase 2 (Foundational)**: Depends on Phase 1 — BLOCKS Phases 3, 4, 5, and 6.
- **Phase 3 (US1 - P1 MVP)**: Depends on Phase 2. Delivers working unified Workspace Dashboard across `All`/`General`/`Proxy` and multi-month date range fix.
- **Phase 4 (US2 - P2)**: Depends on Phase 2 (and coordinates with US1's `llm_stat_records` read path so writes/retention/backfill populate what US1 reads).
- **Phase 5 (US4 - P2)**: Depends on Phase 2 (`T009`). Fully independent of US1, US2, and US3 — can run in parallel with Phase 4 or Phase 6!
- **Phase 6 (US3 - P3)**: Depends on Phase 2 (`T009`) and coordinates cleanly with Phase 4 (`T023` pre-strip extraction in `HybridLogStore`).
- **Phase 7 (Polish)**: Depends on Phases 3–6.

### Parallel Opportunities

- **Within Phase 2**: `T007` (RDB migration) and `T008` (ClickHouse migration) can run in parallel once `T004`/`T005` models are defined.
- **Within Phase 3 (US1)**: Frontend tasks `T015`, `T016` can run in parallel with backend tasks `T010`–`T014`; tests `T019` and `T020` run in parallel.
- **Within Phase 5 (US4)**: Backend (`T028`–`T029`) and frontend (`T030`–`T031`) can proceed in parallel once `contracts/api-contracts.md` is fixed; `T032` and `T033` run in parallel.
- **Within Phase 6 (US3)**: `T034` (`payload.go`) and `T035` (`clickhousestore.go`) run in parallel before `T036`–`T038` (`hybrid.go`).
- **Across Stories**: Phase 5 (US4 Proxy Lazy Filters) has zero overlap with Phases 3/4 and can be developed in parallel by a separate developer/agent.

---

## Parallel Example: User Story 1 & User Story 4

```bash
# US1 Parallel Frontend + Backend split:
Task: "T010 [US1] Implement applyStatRecordFilters and scopedStatsDB in framework/logstore/stats_queries.go"
Task: "T015 [P] [US1] Fix DateTimePickerWithRange in ui/components/ui/datePickerWithRange.tsx"
Task: "T016 [P] [US1] Update DashboardDataSource in ui/lib/store/apis/logsApi.ts"

# US4 Parallel Frontend + Backend split:
Task: "T028 [US4] Update ProxyLogFilterData & GetProxyLogFilterData in framework/logstore/proxylogs.go"
Task: "T030 [P] [US4] Update getProxyLogFilterData in ui/lib/store/apis/proxyControlApi.ts"
```

---

## Implementation Strategy

### MVP First (User Story 1 Only)

1. Complete Phase 1 (Setup) + Phase 2 (Foundational `llm_stat_records` schema, migrations, extraction helpers).
2. Complete Phase 3 (US1: Unified `All`/`General`/`Proxy` queries + `DateTimePickerWithRange` multi-month fix + unified Dashboard UI + source-aware sidebar) + minimal live write/backfill hook (`T021` + `T025`) if testing against existing live September–December data.
3. **STOP and VALIDATE**: Test multi-month September–December range across **All**, **General LLM**, and **Proxy** on `http://localhost:2972/workspace/dashboard`.

### Incremental Delivery

1. **MVP (Phase 1–3)**: Unified Workspace Dashboard works reliably across `All`, `General LLM`, and `Proxy` over multi-month date ranges.
2. **Increment 2 (Phase 4 — US2)**: Full metadata permanence across retention/manual deletions, matviews re-pointed, resumable backfill complete.
3. **Increment 3 (Phase 5 — US4)**: Proxy Logs lazy filter loading, server `?q=` search, and refetch-on-open parity.
4. **Increment 4 (Phase 6 — US3)**: Proxy Logs MinIO/object storage offloading, hydration, trace hydration, and deletion cleanup.
5. **Final Validation (Phase 7)**: Benchmarks, full Go/Vitest suites, and live `quickstart.md` verification on `localhost:2972`.
