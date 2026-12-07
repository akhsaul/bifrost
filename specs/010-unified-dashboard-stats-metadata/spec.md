# Feature Specification: Unified Dashboard Statistics, Durable Metadata Separation & Proxy Payload Offloading

**Feature Branch**: `feature/custom-provider`

**Created**: 2026-12-06

**Status**: Draft

**Input**: User description: "saat ini fitur workspace dashboard yang berisi statistik belum bisa menampilkan statistik dari proxy dan general LLM. saya ingin statistik di dashboard menampilkan data dari proxy dan general LLM. bahkan web ui dashboard tidak bisa menampilkan data statistik dengan mode ALL/proxy/general LLM padahal date range sudah dipilih dari bulan september hingga sekarang. file pada commit 3baa730d84ae79cbbe3123846e23e8b16b93a868 sepertinya belum sesuai keinginan saya... setelah masalah dashboard selesai maka nanti saya ingin memisahkan data request/response dan metadata karena seingat saya jika request/log dihapus maka metadata seperti input token, cache token, cost, etc maka akan hilang juga dan saya tidak mau metadata tersebut hilang, metadata tersebut untuk statistik dan tidak boleh hilang. saya juga ingat bahwa proxy logs saat ini tidak masuk ke minio/tempat lain jika user mengaktifkannya (saat ini disimpan ke sqllite saja padahal saya sudah memakai minio)"

## Clarifications

### Session 2026-12-06

- Q: How should "All" mode present combined General LLM and Proxy statistics in the Workspace Dashboard? → A: Full unified aggregation in a single dashboard view—all KPIs, time-series charts, and rankings combine General LLM and Proxy totals into one cohesive view without duplicating panels.
- Q: Which proxy traffic should be included in Proxy and All statistics on the Workspace Dashboard? → A: Only inference proxy traffic (across all proxy scopes); non-inference proxy requests (such as tunnels, telemetry, health checks, or auxiliary non-LLM calls) are excluded from Workspace Dashboard statistics.
- Q: How long should separated statistical metadata be retained, and should existing logs be backfilled? → A: Statistical metadata is retained permanently (never automatically purged by log retention or removed by manual log deletion), and existing logs currently stored in the database are backfilled into the separated metadata store.
- Q: How should Proxy Logs filter dropdowns load selectable values? → A: Match the General Logs filter behavior—filter dimensions must not be eagerly loaded on page open; each dropdown fetches (and re-fetches/searches on demand) its selectable values only when the user opens or searches within that specific filter dropdown, keeping initial page rendering fast.
- Q: Which proxy requests should be classified as "inference" traffic and counted in Workspace Dashboard statistics? → A: Traffic entering the `/antigravity` proxy scope is classified as Proxy, and within it only inference/chat traffic (specifically `/v1internal:streamGenerateContent` inference requests) counts as Proxy inference for dashboard statistics; forward-proxy traffic (`/antigravity/proxy`) and all other `/antigravity` auxiliary endpoints are non-inference and excluded from dashboard stats, while all non-`/antigravity` traffic (including direct LLM passthrough) belongs to General LLM.
- Q: After detailed request/response logs are deleted or expired, what level of filtering must still work on historical Workspace Dashboard statistics? → A: Full per-request granularity—one lightweight statistical metadata record per request (without request/response bodies or headers) preserves all sidebar filter dimensions (virtual key, team, customer, user, app, custom metadata tags, status) and exact latency percentiles after logs are deleted.
- Q: When an operator opens, closes, and re-opens a filter dropdown in Proxy Logs, should it always re-fetch fresh options? → A: Yes—always fetch fresh selectable options from the API every time a filter dropdown is opened as well as when searching within it, while keeping closed dropdowns unfetched on initial page load.
- Q: When external object storage (such as MinIO) is enabled, what should happen to older proxy logs already stored locally in the database? → A: Offload all newly recorded proxy logs automatically to object storage; previously stored local proxy logs remain readable directly from the local database until their payload retention expires.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Reliable Workspace Dashboard Statistics Across All, Proxy, and General LLM Modes (Priority: P1)

An operator opens the Workspace Dashboard to monitor overall AI gateway usage, token consumption, cache efficiency, spend, latency, throughput, and rankings across a chosen time window (including multi-month custom date ranges such as September through the present). They can switch seamlessly between **All** (both General LLM and Proxy traffic), **General LLM** only, and **Proxy** only, and see accurate, non-empty statistics whenever matching records exist in the selected date range—without broken charts, missing series, or duplicated stacked dashboards that fail to reflect the chosen mode.

**Why this priority**: The Workspace Dashboard is the primary operational visibility tool. Until users can reliably inspect both General LLM and Proxy statistics across All, Proxy, and General LLM modes over arbitrary historical date ranges, they cannot monitor cost, token usage, or traffic health.

**Independent Test**: Seed both General LLM and Proxy traffic spanning multiple months (including September to the current date), open the Workspace Dashboard, select a multi-month custom date range, and verify that switching between **All**, **General LLM**, and **Proxy** displays accurate KPIs, time-series charts, provider breakdowns, and rankings for each mode, and that sidebar filter options reflect the selected source(s).

**Acceptance Scenarios**:

1. **Given** historical usage records exist for both General LLM traffic and Proxy traffic between September and the current date, **When** an operator selects a custom date range from September to now and chooses **All**, **General LLM**, or **Proxy** mode, **Then** all dashboard charts, summary metrics, and rankings display accurate statistics matching the selected mode and date range rather than empty or missing views.
2. **Given** an operator selects **All** mode in the Workspace Dashboard, **When** both General LLM and Proxy inference records exist in the selected window, **Then** the dashboard displays a single unified view whose KPIs, time-series charts, provider breakdowns, and rankings merge General LLM and Proxy figures into combined totals without rendering duplicated panels.
3. **Given** an operator selects **Proxy** or **All** mode in the Workspace Dashboard, **When** they open sidebar filters (such as providers, models, virtual keys, or apps) or switch across dashboard tabs (Overview, Provider Usage, Model Rankings, Dimension Rankings), **Then** filter options and displayed statistics accurately include Proxy inference requests (specifically `/v1internal:streamGenerateContent` requests under the proxy scope) while excluding non-inference proxy requests (such as forward-proxy traffic and auxiliary endpoints) and attributing all non-proxy traffic (including direct LLM passthrough) to General LLM.
4. **Given** an operator exports dashboard reports (data or visual report) while in **All**, **General LLM**, or **Proxy** mode, **When** the export completes, **Then** the exported figures match the exact statistics shown on screen for the selected source and date range.

---

### User Story 2 - Separation of Statistical Metadata from Request/Response Payloads (Priority: P2)

An operator configures short log retention windows (for example, purging detailed request/response logs after 3 to 30 days to control storage size) or manually deletes sensitive or unwanted log entries from the Logs or Proxy Logs views. Even after those request/response records are deleted, all statistical metadata—including request timestamps, status, provider, model, input/prompt tokens, output/completion tokens, cached tokens, total tokens, cost breakdowns (input, output, additional, total cost), latency/overhead measurements, and attribution dimensions—remains preserved in durable statistical metadata records so that historical dashboard charts, rankings, and spend reports from months earlier remain complete and accurate.

**Why this priority**: Without separating statistical metadata from bulky request/response logs, any retention cleanup or manual log deletion erases historical billing, token, and cache analytics—making multi-month dashboard views incomplete over time.

**Independent Test**: Record General LLM and Proxy requests with token, cache-token, cost, latency, and attribution data; trigger both manual log deletion and automated log retention expiration; verify the raw request/response log entries are no longer returned in log viewers while the Workspace Dashboard still reports identical historical statistics across the deleted period.

**Acceptance Scenarios**:

1. **Given** General LLM and Proxy requests have been logged with input tokens, cached tokens, completion tokens, total tokens, cost details, and latency, **When** automated log retention expires and deletes the detailed request/response log records, **Then** the statistical metadata remains intact and Workspace Dashboard queries over that historical range still report the exact original totals and breakdowns.
2. **Given** an operator manually deletes one or more individual log entries from General LLM Logs or Proxy Logs, **When** the deletion completes, **Then** the detailed request/response records are removed from log search and detail views, while all statistical metadata (tokens, cached tokens, cost, request count, latency, attribution) remains preserved for dashboard statistics.
3. **Given** existing General LLM and Proxy log records are already stored in the system prior to enabling metadata separation, **When** the system runs or upgrades, **Then** existing un-purged records are backfilled into the separated statistical metadata store, and all statistical metadata is retained permanently with no automatic expiration even after raw request/response logs expire or are manually deleted.
4. **Given** a cost recalculation or late billing update occurs on still-retained logs, **When** the cost or token figures are updated, **Then** the corresponding statistical metadata reflects the updated values without creating duplicate counts.

---

### User Story 3 - Offloading Proxy Log Payloads to Configured Object Storage (Priority: P3)

An administrator configures external object storage (such as MinIO or another S3-compatible object store) to offload bulky request and response payloads out of the local relational database. Both General LLM logs and Proxy logs automatically offload their heavy request/response bodies and headers to the configured object storage while keeping lightweight index references locally, and viewing an offloaded proxy log detail transparently retrieves and displays the full payload from object storage.

**Why this priority**: Currently, even when object storage is active, proxy traffic writes full request/response bodies directly into the local database, causing unbounded local database growth and inconsistent storage behavior compared to General LLM logs.

**Independent Test**: Enable object storage (such as MinIO), send requests through both General LLM and Proxy endpoints, verify that proxy log request/response payloads are stored as objects in the configured object storage rather than bloating the local database, and verify that opening a proxy log entry in the UI retrieves and renders the full request/response content transparently.

**Acceptance Scenarios**:

1. **Given** external object storage (such as MinIO) is enabled and configured, **When** requests are processed through Proxy endpoints (including streaming and non-streaming requests), **Then** bulky request/response payloads and headers are uploaded to the configured object storage and replaced locally by lightweight references, matching the offloading behavior used for General LLM logs.
2. **Given** a proxy log entry has had its payload offloaded to object storage, **When** an operator inspects that proxy log's detail view in the UI, **Then** the system transparently fetches and displays the full request, response, and metadata as if it were stored locally.
3. **Given** external object storage is temporarily unreachable or returns a write error during proxy log ingestion, **When** a proxy request completes, **Then** the system preserves the local record safely without losing statistical metadata or crashing request handling, and reports the upload issue cleanly.
4. **Given** object storage is not configured or is disabled, **When** proxy requests are logged, **Then** proxy logs continue operating normally in the local database with no change in behavior.

---

### User Story 4 - On-Demand Lazy Filter Loading in Proxy Logs Parity with General Logs (Priority: P2)

An operator opens the Proxy Logs page to inspect or filter proxy requests. To ensure the page renders immediately without eagerly fetching all filter dimensions, log rows, or heavy metadata upfront, filter dropdowns remain unloaded until expanded. When the operator opens a specific filter dropdown (such as **Models**, **Providers**, **Virtual Keys**, **Apps**, or **Metadata**) or types a search query inside it, the interface fetches the selectable options for that specific dimension on demand—matching the fast, incremental filter behavior of the General Logs page.

**Why this priority**: Eagerly fetching all filter facets and full datasets on page load slows down initial rendering and wastes backend queries; aligning Proxy Logs filter loading with General Logs keeps navigation snappy even with large traffic histories.

**Independent Test**: Open the Proxy Logs page with network monitoring enabled; verify that closed filter dropdowns trigger zero facet-list requests on initial render, and verify that opening a specific filter dropdown (e.g., **Models**) or typing a filter search query triggers an on-demand fetch for only that dimension and refreshes the selectable list.

**Acceptance Scenarios**:

1. **Given** an operator navigates to the Proxy Logs page with all sidebar filter sections collapsed, **When** the page loads initially, **Then** the UI renders the traffic table and metrics without eagerly requesting options for unopened filter dropdowns.
2. **Given** an operator is on the Proxy Logs page, **When** they expand a specific filter dropdown (such as **Models**) or enter a search term inside that dropdown, **Then** the system fetches fresh matching values for that dimension on demand and displays a loading indicator until the options arrive.
3. **Given** an operator reloads or re-opens a filter dropdown after new proxy traffic has arrived, **When** they open the dropdown or search within it, **Then** newly observed values appear without requiring a full-page reload or eagerly loading unrelated dimensions.

---

### Edge Cases

- What happens when a user selects a custom date range spanning several months (e.g., September to December) where only one source (only Proxy or only General LLM) has data? The dashboard must show the available data cleanly for **All** and the active source, and display a clear zero/empty state for the inactive source without hiding the active one or throwing errors.
- What happens when a user switches rapidly between **All**, **General LLM**, and **Proxy** modes or changes custom date ranges from predefined presets (e.g., "1h") to multi-month custom ranges? Previous period parameters must never override the newly selected explicit date range, and stale responses from an earlier mode must not overwrite the newly selected mode's view.
- What happens when detailed request/response logs have already been deleted (so log search returns empty for an older month) while statistical metadata exists? Dashboard KPIs, histograms, and rankings must return the preserved metadata, while log-detail drilldowns clearly indicate that raw payloads have been purged or expired.
- What happens when a user filters dashboard statistics by content-specific criteria (such as full-text body search) on a historical range whose payloads have already been purged? Metadata-level filters (provider, model, virtual key, team, user, status, app, tags) continue working on preserved metadata, while body-content filters apply only to logs whose payloads still exist.
- What happens when a proxy request is a non-inference call (such as a tunnel connection, telemetry ping, or non-LLM passthrough)? It continues to appear in the Proxy Logs traffic monitor as expected, while being excluded from Workspace Dashboard inference statistics in both **Proxy** and **All** modes so LLM metrics (request volume, success rate, latency, tokens, cost) remain accurate.
- What happens when object storage is enabled after some proxy logs were already stored locally in the database? Newly created proxy logs offload to object storage immediately, and previously stored local proxy logs remain readable in the detail view.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: The Workspace Dashboard MUST support three traffic source modes—**All**, **General LLM**, and **Proxy**—across all LLM dashboard tabs (Overview, Provider Usage, Model Rankings, and Dimension Rankings) and export actions.
- **FR-002**: Selecting a custom date range (including multi-month spans such as September through the present) MUST clear any active relative time preset and consistently query both General LLM and Proxy statistics across the full selected start and end timestamps without truncating or failing due to window length.
- **FR-003**: In **All** mode, the Workspace Dashboard MUST merge General LLM and Proxy inference statistics into a single unified dashboard view (combining totals, time-bucketed chart metrics, weighted latency/throughput/success rates, and rankings) without duplicating panels per source.
- **FR-004**: Dashboard sidebar filter options and filter application MUST work accurately across General LLM and Proxy inference data so filtering by provider, model, virtual key, status, app, or attribution dimension does not silently exclude valid Proxy or General LLM statistics.
- **FR-005**: Proxy statistics on the Workspace Dashboard (in both **Proxy** and **All** modes) MUST count only inference requests within the proxy scope (specifically `/v1internal:streamGenerateContent` inference traffic under the `/antigravity` proxy entry) and MUST exclude forward-proxy traffic (`/antigravity/proxy`) and other non-inference proxy requests; all requests outside the proxy scope (including direct LLM passthrough) MUST be attributed to **General LLM**.
- **FR-006**: The system MUST store one lightweight analytical/statistical metadata record per request (capturing request ID, source type, timestamp, status, provider, model, alias, prompt/input tokens, completion/output tokens, cached read/write tokens, total tokens, input/output/additional/total cost, latency, upstream/overhead latency, and all attribution dimensions such as virtual key, team, customer, business unit, project, user, app, and custom metadata tags) separately from request/response payload storage for both General LLM and Proxy traffic, so all dashboard filters and latency percentiles remain functional after raw logs are deleted.
- **FR-007**: Deleting request/response log records—whether through automated retention cleanup or manual deletion by an operator—MUST NOT delete or diminish the corresponding statistical metadata used by dashboard statistics, histograms, and rankings.
- **FR-008**: Separated statistical metadata MUST be retained permanently by default (never automatically expired by log retention schedules), and existing General LLM and Proxy logs present in the database at upgrade time MUST be backfilled into the separated metadata store idempotently without duplicate counting.
- **FR-009**: Updating token counts or recalculating costs on existing logs MUST keep the separated statistical metadata synchronized without double-counting requests, tokens, or costs.
- **FR-010**: When external object storage (such as MinIO or S3-compatible storage) is enabled, the system MUST asynchronously offload newly recorded Proxy log request/response payloads and headers to object storage, keeping only lightweight reference metadata in the primary database, consistent with General LLM log offloading; previously stored local proxy logs MUST remain readable from the local database until their payload retention expires.
- **FR-011**: When inspecting an offloaded Proxy log entry, the system MUST transparently retrieve and reconstruct the full payload from object storage (and support batch/single retrieval without errors if an object is missing or expired).
- **FR-012**: Object storage offloading for Proxy logs MUST respect configured payload exclusion and content-hiding policies and degrade gracefully (retaining data locally or logging warnings without dropping statistical metadata or blocking proxy traffic) if object storage is unavailable.
- **FR-013**: The Proxy Logs filter sidebar MUST match the General Logs filter sidebar's lazy-loading behavior: unopened filter dropdowns MUST NOT trigger filter-option queries on initial page load, and every time a filter dropdown is opened or searched within (e.g., Models, Providers, Virtual Keys, Apps, Target Domains), it MUST fetch fresh selectable options for that specific dimension on demand.

### Key Entities *(include if feature involves data)*

- **Request Log Payload**: The detailed, potentially large record of an individual General LLM or Proxy interaction (request/response bodies, message history, headers, tool definitions, error raw bodies, and content preview), stored locally or offloaded to object storage and subject to payload retention and manual deletion.
- **Statistical Metadata Record**: A lightweight, durable per-request record capturing quantitative and dimensional metrics for each General LLM or Proxy request (source classification, timestamp, status, latency, overhead, token counts including cached tokens, cost breakdown, model, provider, custom metadata tags, and governance/attribution identifiers), stored independently from payload lifecycle so full dashboard filtering, percentiles, and historical statistics persist after logs are deleted.
- **Dashboard Source Selection**: The user-selected traffic scope (**All**, **General LLM**, or **Proxy**) applied consistently across summary KPIs, time-series histograms, rankings, sidebar filters, and exports for a chosen date range.
- **Offloaded Payload Reference**: Metadata linking a local Proxy or General LLM log index entry to its externally stored object location and format in configured object storage (such as MinIO).

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: Operators switching between **All**, **General LLM**, and **Proxy** modes over a multi-month custom date range (e.g., 90+ days) see matching, non-zero statistics and charts whenever underlying records exist, with 100% consistency between on-screen totals and exported reports.
- **SC-002**: After deleting 100% of expired or manually selected request/response log records for a historical time window, Workspace Dashboard queries for that window retain 100% of original request counts, input/output/cached token totals, and cost totals (0% statistical data loss).
- **SC-003**: When external object storage (such as MinIO) is enabled, 100% of eligible Proxy log request/response payloads are offloaded to object storage rather than retained as full payloads in the local database, reducing local database payload storage growth for proxy traffic while keeping 100% of offloaded entries viewable in log details.
- **SC-004**: Dashboard queries over multi-month date ranges complete within normal interactive expectations (under 3 seconds for typical workloads) across all three source modes without errors or unresponsive UI states.
- **SC-005**: Opening the Proxy Logs page with collapsed filter sections performs zero facet-option requests for unopened dropdowns on initial render, and every dropdown open or in-dropdown search fetches fresh options for only that requested dimension.

## Assumptions

- Existing authentication, role-based access scoping, and governance attribution rules apply identically to unified dashboard statistics and separated statistical metadata.
- Object storage configuration (such as MinIO credentials, bucket, prefix, and format preferences) already exists for General LLM logs and will be reused for Proxy log offloading without requiring a separate storage configuration.
- Existing General LLM and Proxy log ingestion pipelines already capture token usage (including cached tokens), cost, latency, and attribution fields at request completion time, so no changes to upstream provider API protocols are required.
- Statistical metadata is queryable even if the user disables payload logging or purges raw request/response bodies.
