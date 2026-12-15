---
name: bifrost-new-provider
description: >-
  Step-by-step guide and checklist for creating or refactoring a Bifrost LLM provider across
  core, configstore, transports, and Web UI. Use whenever adding a new provider, wiring
  non-API-key or OAuth credentials, fixing raw JSON logging, or implementing streaming
  converters (ChatCompletionStream / ResponsesStream).
---

# Creating a New Provider in Bifrost

Follow this end-to-end checklist when adding a new provider (`<name>`) to Bifrost.

## 1. Discovery & User Clarification (Before Coding)

1. **Inspect the upstream wire protocol** before writing converters:
   - Exact endpoint URLs, auth headers/cookies/tokens, request JSON shape, and response framing (SSE, NDJSON, AWS EventStream, batchexecute, etc.).
   - How reasoning/thinking levels, tool calls, images/attachments, finish reasons, and inline error frames are represented.
   - Whether upstream exposes quota/rate-limit endpoints (candidate for `schemas.QuotaInfoProvider`) or requires credential/cookie rotation.
2. **Ask the user about extra per-key options & quota info**:
   - Whenever the upstream supports optional payload/header/account parameters (e.g., `temporary` / incognito chat, Google Cloud `project_id`, `profile_arn`, region, account context), **explicitly ask the user** whether to expose them as a toggle (`Switch`) or custom input field per key in the Web UI.
   - **Explicitly ask the user whether the provider exposes quota / usage info** (e.g., remaining credits, rolling 5h/weekly windows, per-model limits). If yes, implement `schemas.QuotaInfoProvider` (`GetKeyQuotaSummary`, `GetModelsQuota`) so Bifrost's Circuit Breaker plugin and `/api/circuit-breaker` handler automatically discover, display, and trip exhausted keys.

## 2. Core Provider & Streaming Invariants (`core/`)

1. **Register provider**:
   - Add `ModelProvider` constant and append to `StandardProviders` in `core/schemas/bifrost.go`.
   - Wire constructor in `core/bifrost.go`.
   - Add key validation in `core/utils.go`.
   - If the provider uses non-API-key credentials or extra per-key options, add `<Name>KeyConfig` (using `SecretVar` for secrets) to `schemas.Key` in `core/schemas/account.go`.
2. **Streaming & format conversion accuracy**:
   - Understand how upstream emits partial deltas vs cumulative frames, candidate IDs, completion flags, and inline error replies.
   - **Never emit a `200 OK` terminal chunk when output is empty** (no text and no tool calls, or incomplete stream). Emit a `502` via `providerUtils.ProcessAndSendBifrostError` so Bifrost logs it as an error and triggers retries/fallbacks.
   - **`ResponsesStream` fallback**: If `ResponsesStream` sets `BifrostContextKeyIsResponsesToChatCompletionFallback` and delegates to `ChatCompletionStream`, `ChatCompletionStream` **must** check that flag, acquire `schemas.AcquireChatToResponsesStreamState()` **only after all early error returns** (immediately before spawning the goroutine with `defer schemas.ReleaseChatToResponsesStreamState(state)`), convert every `BifrostChatResponse` chunk with `chunkResp.ToBifrostResponsesStreamResponse(state)`, and send `providerUtils.GetBifrostResponseForStreamResponse(nil, nil, resp, nil, nil, nil)`. Without this, `ResponsesStream` consumers (including Antigravity proxy) drop all text, reasoning, and tool calls.
   - **Plain-text fallback when tools are active**: When a custom/prompt-based tool interpreter returns `(nil, nil)` (no tool calls emitted), **fall back to the model's `finalText`** — never treat `interpreted == nil` as empty output and turn a valid text reply into a `502` error.
   - **Honor `network_config` timeouts in custom transports**: If the provider uses a custom HTTP/uTLS/WebSocket transport with its own first-byte, stall, or no-frame timers, wire `provider.networkConfig.StreamIdleTimeoutInSeconds` into those timers instead of hardcoding lower caps that silently override user configuration.
   - **Streaming client**: Derive a sibling streaming HTTP client with `providerUtils.BuildStreamingClient` (or `BuildStreamingHTTPClient`) so streams are not killed by unary `ReadTimeout`.
   - **Reasoning effort suffixes**: If models accept effort suffixes (`-minimal`, `-low`, `-medium`, `-high`, `-xhigh` or `@think=...`), parse them cleanly before model lookup and effort mapping.
3. **Raw JSON Logging (`store_raw_request_response` / `send_back_raw_*`)**:
   - Check `providerUtils.ShouldSendBackRawRequest(ctx, provider.sendBackRawRequest)` and `providerUtils.ShouldSendBackRawResponse(ctx, provider.sendBackRawResponse)` (keep work behind these checks so the common path adds **zero allocations**).
   - Populate `ExtraFields.RawRequest` and `ExtraFields.RawResponse` on **both** the terminal success chunk (`ChatCompletionStream` and `ResponsesStream` fallback `response.completed`) **and every `*schemas.BifrostError` path** (pre-stream setup errors, non-200 responses, transport/stall errors, and validation/tool-parse errors) as well as unary responses.
   - **Verify streaming transports actually populate raw body**: Callback-based streaming transports (`OnChunk`) often skip buffering `resp.Body`. When `captureResp` is true, explicitly accumulate raw chunks into a bounded buffer (e.g., 2 MiB cap, zero-alloc when disabled) and return partial captured bytes even on mid-stream or non-200 errors.
4. **Multi-key `ListModels` & Circuit Breaker Quota**:
   - Implement `ListModels` via `providerUtils.HandleMultipleListModelsRequests`.
   - If upstream exposes quota/limits, implement `schemas.QuotaInfoProvider` (`GetKeyQuotaSummary`, `GetModelsQuota`) so the Circuit Breaker plugin and HTTP handler auto-discover it.

## 3. Persistence, Encryption & Validation (`framework/` & `transports/`)

When `<Name>KeyConfig` is added:
1. **`framework/configstore/tables/key.go`**: Add embedded DB columns, virtual struct field, `BeforeSave` serialization + `encryptSecretVarPtr`, and `AfterFind` `decryptSecretVarPtr` + reconstruction.
2. **`framework/configstore/migrations.go`**: Register an additive, non-rollbackable migration adding the new `config_keys` columns.
3. **`framework/configstore/rdb.go`**: Copy `<Name>KeyConfig` in all `TableKey <-> schemas.Key` conversions.
4. **`framework/configstore/clientconfig.go`**: Redact secret fields in `Redacted()` and include `<Name>KeyConfig` in the key config hash.
5. **`transports/bifrost-http/lib/config.go`**: Wire `<Name>KeyConfig` in DB load and redaction copy.
6. **`transports/bifrost-http/handlers/provider_keys.go`**: Preserve redacted secrets on update, and validate credential format on create/update (reject missing required cookies/tokens immediately).
7. **`transports/config.schema.json`**: Add `<name>_key`, `<name>_provider`, and provider enum entry.

## 4. Web UI (`ui/`)

1. **Constants & Types**:
   - Add provider to `ui/lib/constants/{logs.ts,config.ts,icons.tsx}`.
   - Add `<Name>KeyConfig` to `ui/lib/types/config.ts`, Zod schema + completeness check to `ui/lib/types/schemas.ts`, and provider form validation to `ui/lib/schemas/providerForm.ts`.
2. **Non-API-key Providers** (`ui/app/workspace/providers/fragments/apiKeysFormFragment.tsx` & `modelProviderKeysTableView.tsx`):
   - **Hide the default API Key input** (`!is<Name> &&`) — never leave a misleading "API Key" box for cookie/OAuth/custom-auth providers.
   - Render custom inputs (e.g., `<SecretVarInput variant="textarea" rows={4} />` for cookies/JSON, `Switch` for boolean toggles like `temporary`, `Input` for plain metadata) with redaction notice and clear helper text.
   - Update the keys table column header in `modelProviderKeysTableView.tsx` from `"API Key"` to an appropriate label (e.g., `"Google Account"`).
3. **OAuth Providers** (`apiKeysFormFragment.tsx`):
   - **Auto-fill `key.name`** from the authenticated account identifier (e.g., email / user ID) when `key.name` is empty after OAuth completes.
   - **Include a "Copy Link" button** for the OAuth authorization URL so users on headless/remote machines can copy and open it in another browser.

## 5. Verification

Run after all edits (using `pnpm` for UI, never `npm`/`npx`, and without altering `GOCACHE`/`GOTMPDIR`):
1. `cd core && go test -v -bench=. -benchmem ./providers/<name>/... && go build .`
2. `cd framework && go build ./configstore/...`
3. `cd transports && go build -o /dev/null ./bifrost-http`
4. `cd ui && pnpm exec tsc --noEmit`
5. Verify raw JSON capture in unit tests (and live `/api/logs/<id>` if applicable) for **all three cases**: streaming success, mid-stream error, and chunk-0 startup error (0 chunks emitted before error), confirming both `raw_request` and `raw_response` are populated when capture is enabled and `nil` when disabled.
