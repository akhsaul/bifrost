# Interface & API Contracts: Unified Dashboard, Metadata Persistence & Proxy Filter Parity

**Feature**: `010-unified-dashboard-stats-metadata` | **Date**: 2026-12-06

---

## 1. Workspace Dashboard Endpoints (`/api/logs/*`)

All 13+ Workspace Dashboard endpoints + `/api/logs/filterdata` accept `source`:

- **Query Parameter**: `source` ∈ `{"all", "general", "proxy"}` (default when omitted: `"general"` for backward API compatibility; Web UI Dashboard defaults to `"all"`). Invalid values return `400 Bad Request`.
- **Unified Response Shape (`source = "all"` / `"general"` / `"proxy"`)**:
  - **Breaking fix vs `3baa730d8`**: `source=all` MUST return the **exact same single payload schema** (`LogStatsResponse`, `HistogramResult`, `TokenHistogramResult`, `CostHistogramResult`, `ModelHistogramResult`, `LatencyHistogramResult`, `ThroughputHistogramResult`, `Provider*HistogramResult`, `ModelRankingResult`, `DimensionRankingResult`) as `source=general` and `source=proxy` — NEVER `{ general, proxy }`.
  - Applies across:
    1. `GET /api/logs/stats` (including `compare_to_previous=true` across all 3 sources!)
    2. `GET /api/logs/histogram`
    3. `GET /api/logs/histogram/tokens`
    4. `GET /api/logs/histogram/cost`
    5. `GET /api/logs/histogram/models` (supports `group_by=model|model_provider` across all 3 sources)
    6. `GET /api/logs/histogram/latency`
    7. `GET /api/logs/histogram/throughput`
    8. `GET /api/logs/histogram/cost/by-provider`
    9. `GET /api/logs/histogram/tokens/by-provider`
    10. `GET /api/logs/histogram/latency/by-provider`
    11. `GET /api/logs/histogram/throughput/by-provider`
    12. `GET /api/logs/rankings` (supports `group_by`, `limit`, `all=true` across all 3 sources)
    13. `GET /api/logs/rankings/by-dimension` (supports `dimension`, `limit`, `all=true` + current name resolution across all 3 sources)
    14. `GET /api/logs/histogram/cost/by-dimension`, `/tokens/by-dimension`, `/latency/by-dimension`
    15. `GET /api/logs/filterdata?source=all|general|proxy&dimensions=...&q=...`
- **Timestamp Parsing Contract (`start_time`, `end_time`, `period`)**:
  - Accept both `RFC3339Nano` ISO-8601 strings and Unix epoch seconds / milliseconds.
  - Return `400 Bad Request` on malformed timestamps instead of silently falling back to an unbounded time window.
  - When `period` is present and non-empty, `ResolvePeriod(period, timezone)` overrides `start_time`/`end_time`. When `period` is omitted/empty, `start_time` and `end_time` define the exact window with no length cap.

---

## 2. Proxy Logs Filter Data Endpoint (`GET /api/proxy/logs/filterdata`)

- **Query Parameters**:
  - `dimensions`: optional comma-separated allowlisted dimension names (`target_domains`, `http_methods`, `entry_channels`, `dispositions`, `block_rules`, `matched_rules`, `providers`, `models`, `aliases`, `selected_keys`, `virtual_keys`, `routing_rules`, `routing_engines`, `stop_reasons`, `tool_call_names`, `apps`, `user_agents`, `metadata_keys`). Sorted & deduplicated canonically. Unknown dimensions ignored; empty defaults to all.
  - `q`: optional case-insensitive substring search filter applied server-side on the requested dimensions (both keys and values for `metadata_keys`).
- **Response Contract**:
  - Returns JSON object containing **only** the requested dimensions (`omitempty` on all slice/map fields so unrequested keys are omitted rather than `null`).
  - Bounded to recent 30 days (`defaultFilterDataCutoffDays = 30`) and max 1000 values per dimension (`defaultFilterDataLimit = 1000`), matching `GET /api/logs/filterdata`.
  - System metadata keys (`isMetadataSystemKey`) are excluded from `metadata_keys`.

---

## 3. UI & RTK Query Contracts

### 3.1 Dashboard (`ui/lib/store/apis/logsApi.ts`, `ui/app/workspace/dashboard/`)
- `DashboardDataSource = "all" | "general" | "proxy"`.
- `sourceParams(source)` sends `?source=${source}` when `source` is `"all"` or `"proxy"` (or always includes `source` when provided).
- Dashboard UI renders **one unified view** per tab regardless of whether `source` is `"all"`, `"general"`, or `"proxy"` (removing `SourcePanels` dual-panel duplication).
- `LogsFilterSidebar` accepts `source?: DashboardSource`, forwards `source` to `useGetAvailableFilterDataQuery`, and hides or disables general-only attribution sections (`Teams`, `Customers`, `Business Units`, `Projects`, `Users`, `Topics`, `Agents`, `Guardrails`) when `source === "proxy"`.
- `DateTimePickerWithRange`:
  - Clicking the first date of a range sets local `from` (`to = undefined`) without immediately emitting a 1-day range update, so the second click (even months later, e.g. Sept -> Dec) forms `{ from, to }` cleanly.
  - Switching from a preset `period` to custom calendar selection defaults `from` time to `00:00` and `to` time to `23:59` (and supports single-day selection on second click of the same date).
- Dashboard CSV/PDF Export (`exportUtils.ts` / `exportPopover.tsx`): exports the unified view directly when `source === "all"` (single set of CSV sheets and single PDF section per tab matching on-screen totals).

### 3.2 Proxy Logs Filter Sidebar (`ui/lib/store/apis/proxyControlApi.ts`, `ui/components/filters/proxyFilterSidebar.tsx`)
- `getProxyLogFilterData` accepts `{ dimensions?: string[]; q?: string } | void`, sorts `dimensions`, and encodes `dimensions` + `q` via `URLSearchParams`.
- Each collapsible facet section:
  - Initializes `skip: !isOpen && !hasActive` -> **zero** `/api/proxy/logs/filterdata` requests on initial page mount when filters are collapsed.
  - Passes `refetchOnMountOrArgChange: true` (and triggers `refetch()` when opened) so **every** dropdown open fetches fresh options from the API.
  - Tracks `searchQuery`, sends `q: searchQuery || undefined`, passes `onSearch={setSearchQuery}` and `fetching={isFetching}` to `SearchableCheckboxList`, keeps `SearchableCheckboxList` mounted when `searchQuery !== ""` (even on 0 hits), and resets `searchQuery` on collapse.
  - `MetadataFilterSection` uses one `metadata_keys` query with global `q` search + per-key custom value input (no duplicate child queries).
