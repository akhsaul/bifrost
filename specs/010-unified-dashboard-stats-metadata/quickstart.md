# Validation Quickstart: Unified Dashboard Statistics, Durable Metadata & Proxy Offloading

**Feature**: `010-unified-dashboard-stats-metadata` | **Date**: 2026-12-06  
**Dev Runtime Note**: Local development server on `http://localhost:2972` runs via `make dev` (hot reload for UI and Go backend; `make build` is not needed during dev verification).

---

## Prerequisites
- Go workspace (`go.work`, Go 1.27.4) and `pnpm` in `ui/`.
- Running Bifrost dev instance (`make dev` on `localhost:2972`) or isolated unit/integration test runners (`go test`, `pnpm exec vitest run`).
- Optional for Scenario 3 (MinIO): MinIO / S3-compatible object storage enabled in Bifrost config.

---

## Scenario 1: Unified Workspace Dashboard Across `All`, `General LLM`, and `Proxy` + Multi-Month Date Range (US1)
1. Seed or generate both **General LLM** logs (e.g., `/v1/chat/completions`, passthrough) and **Proxy inference** logs (`/antigravity` with `/v1internal:streamGenerateContent`) plus **Proxy non-inference** logs (`/antigravity/proxy` forward proxy / telemetry) spanning multiple months (e.g., September through December).
2. Open `http://localhost:2972/workspace/dashboard`.
3. Open the date-range picker, click a start date in September, navigate to December, and click today's date:
   - **Expected**: The picker retains the full September-to-December span (00:00 to 23:59) without collapsing to a single day, clears the `1h` preset, and issues unified dashboard queries with `start_time` and `end_time`.
4. Switch the source selector between **All**, **General LLM**, and **Proxy**:
   - **Expected**:
     - **General LLM**: shows only General LLM totals/charts/rankings.
     - **Proxy**: shows only Proxy inference (`/v1internal:streamGenerateContent`) totals/charts/rankings across all proxy scopes; non-inference forward-proxy/telemetry calls are excluded.
     - **All**: displays **one unified dashboard view** (no duplicated stacked panels) whose KPIs, histograms, weighted averages, percentiles, and rankings equal the combined General LLM + Proxy inference traffic.
5. Open sidebar filter dropdowns (Providers, Models, Virtual Keys, Apps) in each mode and export CSV/PDF:
   - **Expected**: Filter options match the selected mode, and exported CSV/PDF numbers match the on-screen unified totals 100%.

---

## Scenario 2: Permanent Statistical Metadata Survival Across Log Retention & Manual Deletion (US2)
1. Verify historical logs from both `logs` and `proxy_logs` are backfilled into `llm_stat_records` (check row counts match General LLM + Proxy inference logs, with zero duplicates on repeated startup/backfill).
2. Record initial Workspace Dashboard totals (requests, prompt/completion/cached tokens, total cost, latency) for a test window in **All**, **General LLM**, and **Proxy** modes.
3. Manually delete one or more General LLM logs (`DELETE /api/logs`) and Proxy inference logs (`DELETE /api/proxy/logs`), and run retention cleanup (`LogsCleaner` with a short cutoff) so raw log records are deleted from `logs` and `proxy_logs`.
4. Re-query `/workspace/logs`, `/workspace/proxy`, and `/workspace/dashboard`:
   - **Expected**: Deleted logs no longer appear in log search or detail views, while Workspace Dashboard KPIs, histograms, percentiles, and rankings retain **100%** of the original request counts, input/output/cached tokens, and costs.
5. Run cost recalculation (`POST /api/logs/recalculate-cost` or `POST /api/proxy/logs/recalculate-cost`) on retained logs:
   - **Expected**: Updated cost/token figures synchronize to `llm_stat_records` without double-counting requests.

---

## Scenario 3: Proxy Logs Offloading to Object Storage / MinIO (US3)
1. Configure and enable object storage (MinIO) in Bifrost log storage settings.
2. Send new requests through `/antigravity` (inference and forward-proxy / blocked).
3. Inspect the local database `proxy_logs` row and MinIO bucket:
   - **Expected**: `has_object = true` on eligible `proxy_logs` rows, heavy body/header columns are stripped from SQLite/Postgres (keeping lightweight DB previews, `token_usage`, `cache_debug`, and scalar indexes), and `{prefix}/proxy-logs/YYYY/MM/DD/HH/{id}.json.gz` (or `.parquet`) exists in MinIO.
4. Open the Proxy Log detail drawer in `http://localhost:2972/workspace/proxy`:
   - **Expected**: Full request headers, outgoing headers, request body, and response body render identically to locally stored logs.
5. Delete a specific offloaded proxy log (`DELETE /api/proxy/logs`):
   - **Expected**: DB row and MinIO object are removed, while `llm_stat_records` (if inference) remains intact.

---

## Scenario 4: Proxy Logs On-Demand Lazy Filter Loading & Refetch-on-Open (US4)
1. Open `http://localhost:2972/workspace/proxy` with browser DevTools Network tab open.
   - **Expected**: Initial render performs **0** requests to `/api/proxy/logs/filterdata` for collapsed filter sections.
2. Expand the **Models** dropdown in the left filter sidebar:
   - **Expected**: Triggers `GET /api/proxy/logs/filterdata?dimensions=models`.
3. Type a search term inside **Models**:
   - **Expected**: Debounces and triggers `GET /api/proxy/logs/filterdata?dimensions=models&q=<term>`; even if 0 matches return, the search input remains mounted.
4. Close **Models**, ingest/send a request with a new model name, then re-open **Models**:
   - **Expected**: Re-opening triggers a fresh `GET /api/proxy/logs/filterdata?dimensions=models` request and displays the newly observed model immediately.

---

## Automated Test Verification Commands
```bash
# Backend logstore & handlers unit/integration tests
cd framework && go test ./logstore/...
cd transports && go test ./bifrost-http/handlers/...
cd plugins/logging && go test ./...

# Frontend unit & component tests
cd ui && pnpm exec vitest run
```
