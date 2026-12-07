# Data Model: Unified Dashboard Statistics, Durable Metadata Separation & Proxy Payload Offloading

**Feature**: `010-unified-dashboard-stats-metadata` | **Date**: 2026-12-06

---

## 1. Core New Entity: `LLMStatRecord` (Table: `llm_stat_records`)

A lightweight, permanent, payload-free per-request analytical record shared across General LLM (`source = "general"`) and Proxy inference (`source = "proxy"`) traffic.

### Schema Fields

| Field (Go / Column) | Type | Nullable / Default | Purpose & Validation Rules |
|---|---|---|---|
| `Source` (`source`) | `varchar(16)` | PK (composite with `id`), `not null` | Must be `"general"` (from `logs`) or `"proxy"` (from inference `proxy_logs`). |
| `ID` (`id`) | `varchar(255)` | PK (composite with `source`), `not null` | Matches `Log.ID` or `ProxyLog.ID`. Guarantees idempotent upsert/backfill on `(source, id)`. |
| `Timestamp` (`timestamp`) | `timestamp` | `not null`, indexed | Primary time-window & histogram bucket column (UTC). |
| `CreatedAt` (`created_at`) | `timestamp` | `not null` | Record creation timestamp. |
| `ParentRequestID` (`parent_request_id`) | `varchar(255)` | nullable, indexed | Links fallback hops to root attempt for `UserFacingSuccessRate` & `roots_only`. |
| `FallbackIndex` (`fallback_index`) | `int` | `default:0` | `0` = user-facing root request; `> 0` = fallback attempt. |
| `SessionID` (`session_id`) | `varchar(255)` | nullable, indexed | Enables `agent_names` filter join to `agent_logs.context_id`. |
| `AgentCorrelationID` (`agent_correlation_id`) | `varchar(255)` | nullable, indexed | Caller agent correlation filter. |
| `ObjectType` (`object_type`) | `varchar(255)` | `not null`, indexed | Request type (`chat.completion`, `responses`, `embedding`, etc.) for `objects` filter, throughput eligibility, & hidden-request-type DAC. |
| `IsPassthrough` (`is_passthrough`) | `bool` | `default:false` | Supports `objects = ["passthrough"]` filter for general LLM passthrough traffic. |
| `Status` (`status`) | `varchar(50)` | `not null`, indexed | `"processing"`, `"success"`, `"error"`, `"cancelled"`, `"blocked"`. |
| `StopReason` (`stop_reason`) | `varchar(64)` | nullable, indexed | Response stop reason filter/dropdown. |
| `Provider` (`provider`) | `varchar(255)` | `not null`, indexed | Provider name (`openai`, `anthropic`, `antigravity`, etc.). |
| `Model` (`model`) | `varchar(255)` | `not null`, indexed | Wire model name. |
| `CanonicalModelName` (`canonical_model_name`) | `varchar(255)` | nullable | Supports `group_by=model` (`COALESCE(NULLIF(canonical_model_name, ''), model)`) and model filtering. |
| `Alias` (`alias`) | `varchar(255)` | nullable, indexed | Resolved model alias name. |
| `Stream` (`stream`) | `bool` | `default:false` | Streaming flag. |
| `Latency` (`latency`) | `float64` (`*float64`) | nullable | Total latency in ms; used for avg/p90/p95/p99 & throughput. |
| `UpstreamLatency` (`upstream_latency`) | `float64` (`*float64`) | nullable | Upstream socket latency in ms. |
| `OverheadLatency` (`overhead_latency`) | `float64` (`*float64`) | nullable | Gateway overhead latency in ms; used for overhead avg/p90/p95/p99. |
| `PromptTokens` (`prompt_tokens`) | `int` | `default:0` | Input/prompt token count. |
| `CompletionTokens` (`completion_tokens`) | `int` | `default:0` | Output/completion token count. |
| `TotalTokens` (`total_tokens`) | `int` | `default:0` | Total token count. |
| `CachedReadTokens` (`cached_read_tokens`) | `int` | `default:0` | Cached input read token count (External Cache Hit Rate meter). |
| `CachedWriteTokens` (`cached_write_tokens`) | `int` | `default:0` | Cached write token count (preserved alongside read tokens per FR-006). |
| `Cost` (`cost`) | `float64` (`*float64`) | nullable | Total request cost in USD. |
| `InputCost` (`input_cost`) | `float64` | `default:0` | Input token cost in USD. |
| `OutputCost` (`output_cost`) | `float64` | `default:0` | Output token cost in USD. |
| `AdditionalCost` (`additional_cost`) | `float64` | `default:0` | Additional sidecar cost (guardrail/MCP) in USD. |
| `IsBatchEcho` (`is_batch_echo`) | `bool` | `default:false` | Preserves `MissingCostOnly` exclusion of batch echo rows without storing `batch_debug` JSON. |
| `SelectedKeyID` (`selected_key_id`) | `varchar(255)` | nullable, indexed | Selected provider key ID. |
| `SelectedKeyName` (`selected_key_name`) | `varchar(255)` | nullable | Selected provider key display name. |
| `VirtualKeyID` (`virtual_key_id`) | `varchar(255)` | nullable, indexed | Governance Virtual Key ID. |
| `VirtualKeyName` (`virtual_key_name`) | `varchar(255)` | nullable | Governance Virtual Key name. |
| `RoutingRuleID` (`routing_rule_id`) | `varchar(255)` | nullable, indexed | Matched routing / proxy rule ID. |
| `RoutingRuleName` (`routing_rule_name`) | `varchar(255)` | nullable | Matched routing / proxy rule name. |
| `ModelRouterID` (`model_router_id`) | `varchar(255)` | nullable | Model router ID. |
| `ModelRouterName` (`model_router_name`) | `varchar(255)` | nullable | Model router name. |
| `RoutingEnginesUsedStr` (`routing_engines_used`) | `varchar(255)` | nullable | CSV of routing engines used. |
| `ToolCallNamesStr` (`tool_call_names`) | `text` | nullable | CSV of distinct function names called (capped 2048B). |
| `ComplexityTier` (`complexity_tier`) | `varchar(64)` | nullable | `SIMPLE`, `MEDIUM`, `COMPLEX`. |
| `ComplexityMechanism` (`complexity_mechanism`) | `varchar(64)` | nullable | `semantic`, `decision`, `llm`, `session`, `skipped`. |
| `UserID` (`user_id`) | `varchar(255)` | nullable, indexed | Governance User ID. |
| `UserName` (`user_name`) | `varchar(255)` | nullable | Governance User display name. |
| `TeamID` (`team_id`) | `varchar(255)` | nullable, indexed | Primary Team ID. |
| `TeamName` (`team_name`) | `varchar(255)` | nullable | Primary Team name. |
| `TeamIDs` (`team_ids`) | `text` | nullable | JSON array of multi-team IDs (DAC & rankings fan-out). |
| `TeamNames` (`team_names`) | `text` | nullable | JSON array of multi-team names. |
| `CustomerID` (`customer_id`) | `varchar(255)` | nullable, indexed | Primary Customer ID. |
| `CustomerName` (`customer_name`) | `varchar(255)` | nullable | Primary Customer name. |
| `CustomerIDs` (`customer_ids`) | `text` | nullable | JSON array of multi-customer IDs. |
| `CustomerNames` (`customer_names`) | `text` | nullable | JSON array of multi-customer names. |
| `BusinessUnitID` (`business_unit_id`) | `varchar(255)` | nullable, indexed | Primary Business Unit ID. |
| `BusinessUnitName` (`business_unit_name`) | `varchar(255)` | nullable | Primary Business Unit name. |
| `BusinessUnitIDs` (`business_unit_ids`) | `text` | nullable | JSON array of multi-BU IDs. |
| `BusinessUnitNames` (`business_unit_names`) | `text` | nullable | JSON array of multi-BU names. |
| `ProjectID` (`project_id`) | `varchar(255)` | nullable, indexed | Project ID. |
| `ProjectName` (`project_name`) | `varchar(255)` | nullable | Project name. |
| `App` (`app`) | `varchar(255)` | nullable, indexed | Detected client application label. |
| `UserAgent` (`user_agent`) | `varchar(512)` | nullable | Raw HTTP User-Agent string. |
| `CacheHitType` (`cache_hit_type`) | `varchar(32)` | nullable | Extracted `cache_debug.hit_type` (`"direct"` or `"semantic"`). |
| `ErrorType` (`error_type`) | `varchar(128)` | nullable | Extracted `error_details.error.type`. |
| `ErrorCode` (`error_code`) | `varchar(128)` | nullable | Extracted `error_details.error.code`. |
| `HTTPStatusCode` (`http_status_code`) | `int` | nullable | Extracted `error_details.status_code` (or `ProxyLog.StatusCode` on errors). |
| `GuardrailOutcome` (`guardrail_outcome`) | `varchar(32)` | nullable | Extracted `"blocked"`, `"detected"`, or empty. |
| `GuardrailRules` (`guardrail_rules`) | `text` | nullable | Extracted CSV/JSON of `guardrail_debug.judge_calls[].rule_name` (if needed for rankings). |
| `GuardrailActions` (`guardrail_actions`) | `text` | nullable | Extracted CSV/JSON of `guardrail_debug.judge_calls[].action`. |
| `Metadata` (`metadata`) | `text` | nullable | Sanitized caller metadata JSON (supports `metadata_filters` & `metadata_keys`). |

### Indexes & Storage Rules
- **RDB Indexes**: `(source, timestamp)`, `(timestamp)`, `(provider, timestamp)`, `(model, timestamp)`, `(status, timestamp)`, `(virtual_key_id, timestamp)`, `(user_id, timestamp)`, `(team_id, timestamp)`, `(customer_id, timestamp)`, `(business_unit_id, timestamp)`, `(project_id, timestamp)`, `(selected_key_id, timestamp)`, `(routing_rule_id, timestamp)`, `(parent_request_id)`, `(session_id)`.
- **ClickHouse**: `ENGINE = ReplacingMergeTree(ver)`, `PARTITION BY toYYYYMM(timestamp)`, `ORDER BY (source, timestamp, id)`, **NO TTL** (`SETTINGS index_granularity = 8192`).
- **Retention Invariant**: No retention cleaner or TTL ever deletes rows from `llm_stat_records`. Manual `DeleteLog`/`DeleteLogs`/`DeleteProxyLogs` never deletes from `llm_stat_records`. Only `Flush`/`FlushProxyLogs` (stale `"processing"` reaper) deletes rows where `status = 'processing' AND created_at < since`.

---

## 2. Classification & Extraction Rules

### Proxy Inference Eligibility Predicate (`IsProxyDashboardInference`)
A `ProxyLog` qualifies for `llm_stat_records` (`source = "proxy"`) **if and only if**:
1. `strings.Contains(strings.ToLower(entry.EndpointPath), "streamgeneratecontent")` (specifically `/v1internal:streamGenerateContent` under `/antigravity`), AND
2. `entry.EntryChannel != "forward_proxy"` and `!entry.IsPassthrough`.
   *(Note: Non-inference `/antigravity` endpoints, `/antigravity/proxy` forward-proxy tunnels/requests, and non-inference telemetry are written only to `proxy_logs` and excluded from `llm_stat_records`.)*

### Backfill Checkpoint Entity: `LLMStatsBackfillState` (Table: `llm_stats_backfill_state`)
Tracks resumable idempotent backfill from `logs` and `proxy_logs` into `llm_stat_records`:
- `Source` (`source`, `"general"` | `"proxy"`) — PK
- `LastTimestamp` (`last_timestamp`, `timestamp`)
- `LastID` (`last_id`, `varchar(255)`)
- `Completed` (`completed`, `bool`)
- `RowsMigrated` (`rows_migrated`, `int64`)
- `UpdatedAt` (`updated_at`, `timestamp`)

---

## 3. Existing Entity Extensions: `ProxyLog` & `HybridLogStore`

### `ProxyLog` (`framework/logstore/proxylogs.go`)
- **No schema changes required**: `ProxyLog` already defines `HasObject bool` (`gorm:"default:false" json:"has_object,omitempty"`).
- **Object Storage Key**: `{prefix}/proxy-logs/YYYY/MM/DD/HH/{id}{ext}` (`.json.gz` or `.parquet`).
- **Payload Field Partitioning**:
  - **Offloaded columns**: `request_headers`, `outgoing_headers`, `raw_query`, `request_body`, `response_body`, `input_history`, `responses_input_history`, `output_message`, `responses_output`, `params`, `tools`, `tool_calls`, `routing_metadata`, `plugin_logs`, `raw_request`, `raw_response`, plus raw bodies inside `error_details` (and full `error_details` when `ContentHidden = true`).
  - **DB-resident metadata/preview columns**: all scalar/index/analytics columns, `metadata`, `token_usage`, `cache_debug`, `guardrail_debug`, `error_details` (with `raw_request`/`raw_response` stripped), `content_summary`, and `2048`-rune previews of `request_body`/`response_body` (cleared when `ContentHidden = true`).
- **State Transitions**:
  - Insert (`HasObject = false`) → Async shard upload succeeds → `HasObject = true`.
  - Update (`UpdateProxyLog` with payload keys) → Enqueues `uploadKindProxyMerge` on same `uploadShard(id)` → Reads existing object, overlays updated fields, re-uploads, ensures `HasObject = true`.
  - `FindProxyLog` / `GetProxyLogTrace` → If `HasObject && !ContentHidden`, fetches & merges object payload before `DeserializeFields()`.
  - `DeleteProxyLogs` → Deletes DB rows + batches `objects.DeleteBatch` for keys with `HasObject = true` (does NOT delete from `llm_stat_records`).

---

## 4. Updated Filter Data Entity: `ProxyLogFilterData`

- Ensure all slice/map fields on `ProxyLogFilterData` (`target_domains`, `http_methods`, `entry_channels`, `dispositions`, `block_rules`, `matched_rules`, plus the 12 LLM parity fields) include `omitempty` JSON tags so single-dimension lazy requests return minimal JSON payloads without `null` placeholders.
- `ProxyLogFilterData` queries accept `(ctx, dimensions []string, limit int, query string)` with a 30-day recency window (`defaultFilterDataCutoffDays = 30`) and `limit = 1000`.
