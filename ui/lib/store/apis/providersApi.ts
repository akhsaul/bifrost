import {
	AddProviderRequest,
	CreateProviderKeyRequest,
	GithubCopilotDeviceCode,
	GithubCopilotSignInPollResult,
	ListProviderKeysResponse,
	ListProvidersResponse,
	ModelProvider,
	ModelProviderKey,
	ModelProviderName,
	UpdateProviderRequest,
	UpdateProviderKeyRequest,
} from "@/lib/types/config";
import { DBKey, PricingOverrideMatchType, PricingOverridePatch, PricingOverrideScopeKind } from "@/lib/types/governance";
import { baseApi } from "./baseApi";

function sortProviders(a: ModelProvider, b: ModelProvider) {
	const aIsCustom = !!a.custom_provider_config;
	const bIsCustom = !!b.custom_provider_config;
	if (aIsCustom !== bIsCustom) return aIsCustom ? 1 : -1;
	return a.name.localeCompare(b.name);
}

// Types for models API
export interface ModelResponse {
	name: string;
	provider: string;
	is_deprecated?: boolean;
	accessible_by_keys?: string[];
	additional_attributes?: Record<string, string>;
}

export interface ListModelsResponse {
	classifier_score_supported?: boolean;
	models: ModelResponse[];
	total: number;
}

export interface ModelArchitecture {
	modality?: string;
	tokenizer?: string;
	instruct_type?: string;
	input_modalities?: string[];
	output_modalities?: string[];
}

export interface QuotaBucket {
	bucket_id: string;
	display_name: string;
	window: string;
	reset_time: string;
	description?: string;
	usage_label?: string;
	remaining_fraction: number;
}

export interface QuotaGroup {
	display_name: string;
	description?: string;
	buckets: QuotaBucket[];
}

export interface ModelQuotaInfo {
	model: string;
	display_name?: string;
	remaining_fraction: number;
	reset_time: string;
	reset_after: number;
	is_limited: boolean;
}

export interface KeyQuotaSummary {
	key_id: string;
	provider: string;
	groups?: QuotaGroup[];
	models?: Record<string, ModelQuotaInfo>;
	fetched_at: string;
	description?: string;
}

// ModelDetails is the shape returned by /api/models/details — used by the
// model-catalog Models tab to list (model, provider) entries with their
// capability and pricing metadata.
export interface ModelDetails {
	name: string;
	provider: string;
	context_length?: number;
	max_input_tokens?: number;
	max_output_tokens?: number;
	input_cost_per_token?: number;
	output_cost_per_token?: number;
	cache_creation_input_token_cost?: number;
	cache_read_input_token_cost?: number;
	architecture?: ModelArchitecture;
	is_deprecated?: boolean;
	additional_attributes?: Record<string, string>;
	accessible_by_keys?: string[];
	// Post-override value of each displayed cost, present only for the fields
	// the applied override actually changes — render those struck through.
	overridden_pricing?: ModelOverriddenPricing;
	// Which override produced overridden_pricing.
	applied_override_id?: string;
	// Every override matching this model, including virtual-key/user/provider-key
	// scoped ones that do NOT affect overridden_pricing (shown informationally).
	// Resolve against ListModelDetailsResponse.pricing_overrides.
	pricing_override_ids?: string[];
}

export interface ModelOverriddenPricing {
	input_cost_per_token?: number;
	output_cost_per_token?: number;
	cache_creation_input_token_cost?: number;
	cache_read_input_token_cost?: number;
}

// ModelPricingOverrideSummary mirrors PricingOverride but carries the patch
// already parsed — /api/models/details returns an object where the governance
// API returns a JSON string.
export interface ModelPricingOverrideSummary {
	id: string;
	name: string;
	scope_kind: PricingOverrideScopeKind;
	user_id?: string;
	virtual_key_id?: string;
	provider_id?: string;
	provider_key_id?: string;
	match_type: PricingOverrideMatchType;
	pattern: string;
	request_types?: string[];
	patch: PricingOverridePatch;
}

export interface ListModelDetailsResponse {
	models: ModelDetails[];
	total: number;
	// Overrides referenced by any row, keyed by ID and deduplicated.
	pricing_overrides?: Record<string, ModelPricingOverrideSummary>;
}

// ModelPricingAttributesEntry is the body element for PUT /api/models/catalog.
// (model, provider) is the natural key on governance_model_pricing. An empty
// or omitted additional_attributes clears the column for that row.
export interface ModelPricingAttributesEntry {
	model: string;
	provider: string;
	additional_attributes?: Record<string, string>;
}

// Datasheet editor (/api/models/datasheet). A datasheet override is the
// user's edit of one synced entry; the server re-applies it after every
// datasheet sync, so upstream updates never undo it.
export interface DatasheetPricingRow {
	model: string;
	provider: string;
	mode: string;
	base_model?: string;
	context_length?: number;
	max_input_tokens?: number;
	max_output_tokens?: number;
	is_deprecated?: boolean;
	input_cost_per_token?: number;
	output_cost_per_token?: number;
	[key: string]: unknown;
}

export interface DatasheetOverride {
	id: string;
	provider: string;
	model: string;
	// Empty applies the pricing patch to every mode of the model.
	mode: string;
	is_custom: boolean;
	pricing_patch?: Record<string, unknown>;
	params_patch?: Record<string, unknown>;
	// Upstream value of each patched key when the override was saved.
	baseline?: { pricing?: Record<string, unknown>; params?: Record<string, unknown> };
	config_hash?: string;
	created_at: string;
	updated_at: string;
}

export interface DatasheetEntry {
	provider: string;
	model: string;
	mode: string;
	is_custom: boolean;
	upstream: DatasheetPricingRow | null;
	effective: DatasheetPricingRow | null;
	overrides?: DatasheetOverride[];
	// Patched fields whose upstream value changed since the save, as "pricing.<key>" or "params.<key>".
	drifted_fields?: string[];
}

export interface DatasheetEntryDetail extends DatasheetEntry {
	upstream_params?: Record<string, unknown>;
	effective_params?: Record<string, unknown>;
}

export interface ListDatasheetEntriesResponse {
	entries: DatasheetEntry[];
	count: number;
	total_count: number;
	limit: number;
	offset: number;
}

export interface GetDatasheetEntriesRequest {
	query?: string;
	provider?: string;
	overridden_only?: boolean;
	limit?: number;
	offset?: number;
}

export interface DatasheetEntryTarget {
	provider: string;
	model: string;
	mode: string;
}

// An empty pricing_patch and params_patch on a non-custom target removes its override.
export interface SaveDatasheetOverrideRequest extends DatasheetEntryTarget {
	is_custom?: boolean;
	pricing_patch?: Record<string, unknown>;
	params_patch?: Record<string, unknown>;
}

export interface GetModelsRequest {
	query?: string;
	provider?: string;
	keys?: string[];
	vks?: string[];
	limit?: number;
	offset?: number;
	unfiltered?: boolean;
	/** Virtual-key value (sk-bf-…) sent as x-bf-vk so the listing is scoped to what the key may reach. */
	virtualKeyValue?: string;
	/** Lists only models that serve decisions natively. */
	decisions?: boolean;
	classifierText?: boolean;
	classifierScore?: boolean;
}

export interface GetBaseModelsRequest {
	query?: string;
	limit?: number;
}

export interface ModelDatasheetParameter {
	id: string;
	label: string;
	helpText?: string;
	type: string;
	accesorKey?: string;
	default?: any;
	multiple?: boolean;
	range?: { min: number; max: number; step?: number };
	array?: { type: string; maxElements?: number; minElements?: number };
	options?: { label: string; value: string; subFields?: ModelDatasheetParameter[] }[];
}

export interface ModelDatasheetResponse {
	model_parameters?: ModelDatasheetParameter[];
	max_input_tokens?: number;
	max_output_tokens?: number;
	max_tokens?: number;
	mode?: string;
	provider?: string;
	base_model?: string;
	supports_vision?: boolean;
	[key: string]: any;
}

export interface ListBaseModelsResponse {
	models: string[];
	total: number;
}

export interface AntigravityAuthUrlResponse {
	auth_url: string;
	client_id: string;
	code_verifier?: string;
	state?: string;
}

export interface AntigravityExchangeRequest {
	code: string;
	redirect_uri?: string;
	client_id?: string;
	client_secret?: string;
	code_verifier?: string;
	state?: string;
}

export interface AntigravityExchangeResponse {
	refresh_token: string;
	access_token: string;
	project_id: string;
	client_id?: string;
	client_secret?: string;
	email?: string;
	name?: string;
}

export interface ClineDeviceChallenge {
	device_code: string;
	user_code: string;
	verification_uri: string;
	verification_uri_complete: string;
	expires_in: number;
	interval: number;
}

export interface ClineDevicePollRequest {
	device_code: string;
	client_id?: string;
}

export interface ZedLoginChallenge {
	session_id: string;
	login_url: string;
	expires_in: number;
}

export interface CodeBuddyOAuthChallenge {
	state: string;
	auth_url: string;
}

export interface CodeBuddyOAuthPollRequest {
	state: string;
}

export interface CodeBuddyOAuthPollResponse {
	status: "pending" | "success";
	access_token?: string;
	refresh_token?: string;
	expires_in?: number;
	user_id?: string;
	email?: string;
}

export interface ZedLoginPollRequest {
	session_id: string;
}

export interface ZedLoginPollResponse {
	status: "pending" | "success" | "expired" | "error";
	user_id?: string;
	access_token?: string;
	username?: string;
	organization_id?: string;
	message?: string;
}

export interface ClineDevicePollResponse {
	status: "pending" | "success" | "expired" | "denied" | "error";
	refresh_token?: string;
	access_token?: string;
	email?: string;
	message?: string;
}

export interface TraycerDeviceChallenge {
	device_code: string;
	user_code: string;
	verification_uri: string;
	verification_uri_complete: string;
	expires_in: number;
	interval: number;
}

export interface TraycerDevicePollRequest {
	device_code: string;
	key_name?: string;
}

export interface TraycerDevicePollResponse {
	status: "pending" | "success" | "expired" | "denied" | "error";
	refresh_token?: string;
	access_token?: string;
	email?: string;
	user_id?: string;
	message?: string;
}

export interface KiroOAuthChallenge {
	state: string;
	auth_url: string;
	redirect_uri: string;
	expires_in: number;
}

export interface KiroOAuthPollRequest {
	state: string;
	key_name?: string;
}

export interface KiroOAuthExchangeRequest {
	state: string;
	callback_url?: string;
	code?: string;
	redirect_uri?: string;
	key_name?: string;
}

export interface KiroOAuthPollResponse {
	status: "pending" | "success" | "expired" | "denied" | "error";
	refresh_token?: string;
	access_token?: string;
	profile_arn?: string;
	user_id?: string;
	email?: string;
	message?: string;
}

export interface CodexAuthUrlResponse {
	auth_url: string;
	code_verifier: string;
	state: string;
	client_id: string;
}

export interface CodexExchangeRequest {
	code: string;
	redirect_uri?: string;
	client_id?: string;
	code_verifier?: string;
	state?: string;
}

export interface CodexExchangeResponse {
	refresh_token: string;
	access_token?: string;
	account_id?: string;
	email?: string;
}

type UpdateProviderMutationArg = UpdateProviderRequest & {
	name: ModelProviderName;
};

// Used when a model has no datasheet entry (404). Parameter names and help text normally come from the
// server-provided datasheet in English, so this fallback mirrors it instead of adding a translated variant.
const DEFAULT_MODEL_PARAMETERS: ModelDatasheetResponse = {
	mode: "chat",
	base_model: "default",
	model_parameters: [
		{
			id: "temperature",
			label: "Temperature", // i18n-ignore
			helpText:
				"What sampling temperature to use, between 0 and 2. Higher values like 0.8 will make the output more random, while lower values like 0.2 will make it more focused and deterministic.",
			type: "number",
			range: { min: 0, max: 2, step: 0.01 },
		},
		{
			id: "max_tokens",
			label: "Max Tokens", // i18n-ignore
			helpText: "The maximum number of tokens that can be generated in the Result.",
			type: "number",
			range: { min: 1, max: 8192, step: 1 },
		},
		{
			id: "stream",
			label: "Stream", // i18n-ignore
			helpText:
				"The stream parameter in the API controls whether the response is sent in incremental updates, like tokenized data as it's generated, or as a complete result in one go.",
			type: "boolean",
		},
	],
};

export const providersApi = baseApi.injectEndpoints({
	endpoints: (builder) => ({
		// Get all providers
		getProviders: builder.query<ModelProvider[], void>({
			query: () => "/providers",
			transformResponse: (response: ListProvidersResponse): ModelProvider[] => (response.providers ?? []).sort(sortProviders),
			providesTags: ["Providers"],
		}),

		// Get single provider
		getProvider: builder.query<ModelProvider, string>({
			query: (provider) => `/providers/${encodeURIComponent(provider)}`,
			providesTags: (result, error, provider) => [{ type: "Providers", id: provider }],
		}),

		getProviderKeys: builder.query<ModelProviderKey[], string>({
			query: (provider) => `/providers/${encodeURIComponent(provider)}/keys`,
			transformResponse: (response: ListProviderKeysResponse) => response.keys ?? [],
			providesTags: (result, error, provider) => [{ type: "ProviderKeys", id: provider }],
		}),

		getProviderKey: builder.query<ModelProviderKey, { provider: string; keyId: string }>({
			query: ({ provider, keyId }) => `/providers/${encodeURIComponent(provider)}/keys/${encodeURIComponent(keyId)}`,
			providesTags: (result, error, { provider }) => [{ type: "ProviderKeys", id: provider }],
		}),

		// GitHub Copilot "Sign in with GitHub" (device flow). The gateway talks to GitHub; the UI
		// shows the code and polls, and puts the returned token in the key's value.
		startGithubCopilotSignIn: builder.mutation<GithubCopilotDeviceCode, { provider: string }>({
			query: ({ provider }) => ({ url: `/providers/${encodeURIComponent(provider)}/sign-in`, method: "POST" }),
		}),

		pollGithubCopilotSignIn: builder.mutation<GithubCopilotSignInPollResult, { provider: string; deviceCode: string }>({
			query: ({ provider, deviceCode }) => ({
				url: `/providers/${encodeURIComponent(provider)}/sign-in/poll`,
				method: "POST",
				body: { device_code: deviceCode },
			}),
		}),

		// Create new provider
		createProvider: builder.mutation<ModelProvider, AddProviderRequest>({
			query: (data) => ({
				url: "/providers",
				method: "POST",
				body: data,
			}),
			async onQueryStarted(arg, { dispatch, queryFulfilled }) {
				try {
					const { data: newProvider } = await queryFulfilled;
					dispatch(
						providersApi.util.updateQueryData("getProviders", undefined, (draft) => {
							draft.push(newProvider);
							draft.sort(sortProviders);
						}),
					);
				} catch {}
			},
		}),

		// Update existing provider
		updateProvider: builder.mutation<ModelProvider, UpdateProviderMutationArg>({
			query: ({ name, ...body }) => ({
				url: `/providers/${encodeURIComponent(name)}`,
				method: "PUT",
				body,
			}),
			invalidatesTags: (result, error, arg) => [{ type: "ProviderKeys", id: arg.name }, "DBKeys", "VirtualKeys"],
			async onQueryStarted(arg, { dispatch, queryFulfilled }) {
				try {
					const { data: updatedProvider } = await queryFulfilled;
					dispatch(
						providersApi.util.updateQueryData("getProviders", undefined, (draft) => {
							const index = draft.findIndex((p) => p.name === arg.name);
							if (index !== -1) {
								draft[index] = updatedProvider;
							}
						}),
					);
					dispatch(providersApi.util.updateQueryData("getProvider", arg.name, () => updatedProvider));
				} catch {}
			},
		}),

		createProviderKey: builder.mutation<ModelProviderKey, { provider: string; key: CreateProviderKeyRequest }>({
			query: ({ provider, key }) => ({
				url: `/providers/${encodeURIComponent(provider)}/keys`,
				method: "POST",
				body: key,
			}),
			async onQueryStarted({ provider }, { dispatch, queryFulfilled }) {
				try {
					const { data: newKey } = await queryFulfilled;
					dispatch(
						providersApi.util.updateQueryData("getProviderKeys", provider, (draft) => {
							const exists = draft.some((k) => k.id === newKey.id);
							if (!exists) {
								draft.push(newKey);
							}
						}),
					);
					dispatch(
						providersApi.util.updateQueryData("getAllKeys", undefined, (draft) => {
							const exists = draft.some((k) => k.key_id === newKey.id);
							if (!exists) {
								draft.push({
									key_id: newKey.id,
									name: newKey.name,
									provider_id: "",
									models: newKey.models ?? [],
									provider: provider as ModelProviderName,
								});
							}
						}),
					);
				} catch {}
			},
		}),

		updateProviderKey: builder.mutation<ModelProviderKey, { provider: string; keyId: string; key: UpdateProviderKeyRequest }>({
			query: ({ provider, keyId, key }) => ({
				url: `/providers/${encodeURIComponent(provider)}/keys/${encodeURIComponent(keyId)}`,
				method: "PUT",
				body: key,
			}),
			async onQueryStarted({ provider, keyId }, { dispatch, queryFulfilled }) {
				try {
					const { data: updatedKey } = await queryFulfilled;
					dispatch(
						providersApi.util.updateQueryData("getProviderKeys", provider, (draft) => {
							const index = draft.findIndex((key) => key.id === keyId);
							if (index !== -1) {
								draft[index] = updatedKey;
							}
						}),
					);
					dispatch(providersApi.util.updateQueryData("getProviderKey", { provider, keyId }, () => updatedKey));
					dispatch(
						providersApi.util.updateQueryData("getAllKeys", undefined, (draft) => {
							const index = draft.findIndex((k) => k.key_id === keyId);
							if (index !== -1) {
								// `enabled` has to ride along: callers filter providers on it
								// (the complexity router only offers providers with a serving
								// key), so dropping it leaves a toggled key looking unchanged
								// here until the next full refetch.
								draft[index] = {
									...draft[index],
									name: updatedKey.name,
									models: updatedKey.models ?? [],
									enabled: updatedKey.enabled,
								};
							}
						}),
					);
				} catch {}
			},
		}),

		deleteProviderKey: builder.mutation<ModelProviderKey, { provider: string; keyId: string }>({
			query: ({ provider, keyId }) => ({
				url: `/providers/${encodeURIComponent(provider)}/keys/${encodeURIComponent(keyId)}`,
				method: "DELETE",
			}),
			async onQueryStarted({ provider, keyId }, { dispatch, queryFulfilled }) {
				try {
					await queryFulfilled;
					dispatch(
						providersApi.util.updateQueryData("getProviderKeys", provider, (draft) => {
							const index = draft.findIndex((key) => key.id === keyId);
							if (index !== -1) {
								draft.splice(index, 1);
							}
						}),
					);
					dispatch(
						providersApi.util.updateQueryData("getAllKeys", undefined, (draft) => {
							const index = draft.findIndex((k) => k.key_id === keyId);
							if (index !== -1) {
								draft.splice(index, 1);
							}
						}),
					);
				} catch {}
			},
		}),

		// Delete provider
		deleteProvider: builder.mutation<ModelProviderName, string>({
			query: (provider) => ({
				url: `/providers/${encodeURIComponent(provider)}`,
				method: "DELETE",
			}),
			invalidatesTags: ["VirtualKeys"],
			async onQueryStarted(providerName, { dispatch, queryFulfilled }) {
				try {
					await queryFulfilled;
					dispatch(
						providersApi.util.updateQueryData("getProviders", undefined, (draft) => {
							const index = draft.findIndex((p) => p.name === providerName);
							if (index !== -1) {
								draft.splice(index, 1);
							}
						}),
					);
					dispatch(
						providersApi.util.updateQueryData("getProviderKeys", providerName, (draft) => {
							draft.splice(0, draft.length);
						}),
					);
					dispatch(
						providersApi.util.updateQueryData("getAllKeys", undefined, (draft) => draft.filter((key) => key.provider !== providerName)),
					);
				} catch {}
			},
		}),

		// Re-run model discovery across every enabled key of a provider. The
		// catalog otherwise refreshes on the configured interval, so this is how
		// an operator picks up a newly served model straight away.
		//
		// The server answers 409 when a refresh for the same provider is already
		// running, which the caller surfaces rather than retrying.
		refreshProviderModels: builder.mutation<ModelProviderKey[], string>({
			query: (provider) => ({
				url: `/providers/${encodeURIComponent(provider)}/refresh-models`,
				method: "POST",
			}),
			transformResponse: (response: ListProviderKeysResponse) => response.keys ?? [],
			// The provider's own key rows come back in the response and are
			// patched in below. "DBKeys" covers getAllKeys, whose DBKey.models is
			// the same per-key model list a refresh rewrites; without it the
			// routing-rule, pricing-override and virtual-key pickers keep showing
			// the pre-refresh models, since a query only refetches on a tag it
			// provides itself.
			invalidatesTags: ["Models", "DBKeys"],
			async onQueryStarted(provider, { dispatch, queryFulfilled }) {
				try {
					const { data: refreshedKeys } = await queryFulfilled;
					dispatch(providersApi.util.updateQueryData("getProviderKeys", provider, () => refreshedKeys));
				} catch {}
			},
		}),

		// Re-run model discovery for a single key.
		refreshProviderKeyModels: builder.mutation<ModelProviderKey, { provider: string; keyId: string }>({
			query: ({ provider, keyId }) => ({
				url: `/providers/${encodeURIComponent(provider)}/keys/${encodeURIComponent(keyId)}/refresh-models`,
				method: "POST",
			}),
			// See refreshProviderModels above for why "DBKeys" is invalidated
			// alongside "Models".
			invalidatesTags: ["Models", "DBKeys"],
			async onQueryStarted({ provider, keyId }, { dispatch, queryFulfilled }) {
				try {
					const { data: refreshedKey } = await queryFulfilled;
					// Patch in place so the discovery status icon repaints without
					// a refetch, matching how updateProviderKey behaves.
					dispatch(
						providersApi.util.updateQueryData("getProviderKeys", provider, (draft) => {
							const index = draft.findIndex((key) => key.id === keyId);
							if (index !== -1) {
								draft[index] = refreshedKey;
							}
						}),
					);
					dispatch(providersApi.util.updateQueryData("getProviderKey", { provider, keyId }, () => refreshedKey));
				} catch {}
			},
		}),

		// Get all available keys from all providers for governance selection
		getAllKeys: builder.query<DBKey[], void>({
			query: () => "/keys",
			providesTags: ["DBKeys"],
		}),

		// Get models with optional filtering.
		// virtualKeyValue is the VK secret: it is sent as the x-bf-vk header so
		// the server scopes the listing to what that key may reach. Only call
		// sites that already hold the secret (a revealed key the user chose)
		// pass it; every other caller leaves it unset.
		getModels: builder.query<ListModelsResponse, GetModelsRequest>({
			query: ({ query, provider, keys, vks, limit, offset, unfiltered, virtualKeyValue, decisions, classifierText, classifierScore }) => {
				const params = new URLSearchParams();
				if (query) params.append("query", query);
				if (provider) params.append("provider", provider);
				if (keys && keys.length > 0) params.append("keys", keys.join(","));
				if (vks && vks.length > 0) params.append("vks", vks.join(","));
				if (limit !== undefined) params.append("limit", limit.toString());
				if (offset !== undefined) params.append("offset", offset.toString());
				if (unfiltered !== undefined) params.append("unfiltered", unfiltered.toString());
				if (classifierScore) params.append("classifier_score", "true");
				if (classifierText) params.append("classifier_text", "true");
				if (decisions) params.append("decisions", "true");
				return {
					url: `/models?${params.toString()}`,
					...(virtualKeyValue ? { headers: { "x-bf-vk": virtualKeyValue } } : {}),
				};
			},
			providesTags: ["Models"],
		}),

		// Get distinct base model names from the catalog
		getBaseModels: builder.query<ListBaseModelsResponse, GetBaseModelsRequest>({
			query: ({ query, limit }) => {
				const params = new URLSearchParams();
				if (query) params.append("query", query);
				if (limit !== undefined) params.append("limit", limit.toString());
				return `/models/base?${params.toString()}`;
			},
			providesTags: ["BaseModels"],
		}),

		// Get model parameters (parameters, capabilities) from local API.
		// Falls back to default parameters if the API returns an error (e.g. model not found).
		// The optional provider disambiguates same-named models served by
		// different providers (e.g. a gateway row vs its base-provider row);
		// the server answers strictly and 404s when that provider has no row.
		// Tagged Datasheet: a datasheet override changes the parameters it returns.
		getModelParameters: builder.query<ModelDatasheetResponse, string | { model: string; provider?: string }>({
			queryFn: async (arg, _queryApi, _extraOptions, baseQuery) => {
				const model = typeof arg === "string" ? arg : arg.model;
				const provider = typeof arg === "string" ? undefined : arg.provider;
				const params = new URLSearchParams({ model });
				if (provider) params.set("provider", provider);
				const result = await baseQuery(`/models/parameters?${params.toString()}`);
				if (result.error) {
					// If the model is not found, return the default parameters
					if ((result.error as any)?.status === 404) {
						return { data: DEFAULT_MODEL_PARAMETERS };
					}
					return { error: result.error };
				}
				return { data: result.data as ModelDatasheetResponse };
			},
			providesTags: ["Datasheet"],
		}),

		// List models with capability metadata + additional_attributes via the
		// existing /api/models/details endpoint. Backs the model-catalog
		// Models tab. Server filters by model-name substring (`query`) and by
		// exact provider; the high default limit covers the typical catalog
		// size (under 1500 rows).
		getModelDetails: builder.query<
			ListModelDetailsResponse,
			{
				query?: string;
				provider?: string;
				limit?: number;
				offset?: number;
				unfiltered?: boolean;
				/** VK secret sent as x-bf-vk; scopes rows to what the key may reach. */
				virtualKeyValue?: string;
			}
		>({
			query: ({ query, provider, limit, offset, unfiltered, virtualKeyValue }) => {
				const params = new URLSearchParams();
				if (query) params.append("query", query);
				if (provider) params.append("provider", provider);
				if (limit !== undefined) params.append("limit", String(limit));
				if (offset !== undefined && offset > 0) params.append("offset", String(offset));
				if (unfiltered !== undefined) params.append("unfiltered", String(unfiltered));
				const qs = params.toString();
				return {
					url: `/models/details${qs ? `?${qs}` : ""}`,
					...(virtualKeyValue ? { headers: { "x-bf-vk": virtualKeyValue } } : {}),
				};
			},
			providesTags: ["Models"],
		}),

		// Batch upsert additional_attributes on existing pricing rows. The
		// pricing row must already exist for each (model, provider); a missing
		// row surfaces as a 400. An entry with an empty additional_attributes
		// map clears the column for that row.
		upsertModelCatalogEntries: builder.mutation<void, ModelPricingAttributesEntry[]>({
			query: (entries) => ({
				url: "/models/catalog",
				method: "PUT",
				body: entries,
			}),
			invalidatesTags: ["Models"],
		}),

		// Antigravity OAuth endpoints
		getAntigravityAuthUrl: builder.query<AntigravityAuthUrlResponse, { redirect_uri?: string; state?: string } | void>({
			query: (params) => ({
				url: "/providers/antigravity/oauth/auth-url",
				params: params || {},
			}),
		}),

		exchangeAntigravityAuthCode: builder.mutation<AntigravityExchangeResponse, AntigravityExchangeRequest>({
			query: (body) => ({
				url: "/providers/antigravity/oauth/exchange",
				method: "POST",
				body,
			}),
		}),

		// Cline OAuth (WorkOS device flow) endpoints
		startClineDeviceFlow: builder.mutation<ClineDeviceChallenge, { client_id?: string } | void>({
			query: (body) => ({
				url: "/providers/cline/oauth/device",
				method: "POST",
				body: body || {},
			}),
		}),

		// Codex OAuth (PKCE browser-login) endpoints
		getCodexAuthUrl: builder.query<CodexAuthUrlResponse, { redirect_uri?: string; state?: string; client_id?: string } | void>({
			query: (params) => ({
				url: "/providers/codex/oauth/auth-url",
				params: params || {},
			}),
		}),

		exchangeCodexAuthCode: builder.mutation<CodexExchangeResponse, CodexExchangeRequest>({
			query: (body) => ({
				url: "/providers/codex/oauth/exchange",
				method: "POST",
				body,
			}),
		}),

		startZedLoginFlow: builder.mutation<ZedLoginChallenge, { signin_base_url?: string; system_id?: string } | void>({
			query: (body) => ({
				url: "/providers/zed/oauth/device",
				method: "POST",
				body: body || {},
			}),
		}),

		pollZedLoginAuth: builder.mutation<ZedLoginPollResponse, ZedLoginPollRequest>({
			query: (body) => ({
				url: "/providers/zed/oauth/poll",
				method: "POST",
				body,
			}),
		}),

		pollClineDeviceAuth: builder.mutation<ClineDevicePollResponse, ClineDevicePollRequest>({
			query: (body) => ({
				url: "/providers/cline/oauth/poll",
				method: "POST",
				body,
			}),
		}),

		startCodeBuddyOAuthState: builder.mutation<CodeBuddyOAuthChallenge, void>({
			query: () => ({
				url: "/providers/codebuddy/oauth/state",
				method: "POST",
			}),
		}),

		pollCodeBuddyOAuthToken: builder.mutation<CodeBuddyOAuthPollResponse, CodeBuddyOAuthPollRequest>({
			query: (body) => ({
				url: "/providers/codebuddy/oauth/poll",
				method: "POST",
				body,
			}),
		}),

		startTraycerDeviceFlow: builder.mutation<TraycerDeviceChallenge, { host_label?: string } | void>({
			query: (body) => ({
				url: "/providers/traycer/oauth/device",
				method: "POST",
				body: body || {},
			}),
		}),

		pollTraycerDeviceAuth: builder.mutation<TraycerDevicePollResponse, TraycerDevicePollRequest>({
			query: (body) => ({
				url: "/providers/traycer/oauth/poll",
				method: "POST",
				body,
			}),
		}),

		startKiroOAuthFlow: builder.mutation<KiroOAuthChallenge, { key_name?: string } | void>({
			query: (body) => ({
				url: "/providers/kiro/oauth/start",
				method: "POST",
				body: body || {},
			}),
		}),

		pollKiroOAuthFlow: builder.mutation<KiroOAuthPollResponse, KiroOAuthPollRequest>({
			query: (body) => ({
				url: "/providers/kiro/oauth/poll",
				method: "POST",
				body,
			}),
		}),

		exchangeKiroOAuthCode: builder.mutation<KiroOAuthPollResponse, KiroOAuthExchangeRequest>({
			query: (body) => ({
				url: "/providers/kiro/oauth/exchange",
				method: "POST",
				body,
			}),
		}),

		// Active Quota Endpoints
		getKeyQuota: builder.query<KeyQuotaSummary, { provider: string; key_id: string }>({
			query: ({ provider, key_id }) => ({
				url: `/providers/${provider}/keys/${encodeURIComponent(key_id)}/quota`,
			}),
		}),

		getModelsQuota: builder.query<Record<string, ModelQuotaInfo>, { provider: string; key_id: string }>({
			query: ({ provider, key_id }) => ({
				url: `/providers/${provider}/keys/${encodeURIComponent(key_id)}/models-quota`,
			}),
		}),

		getDatasheetEntries: builder.query<ListDatasheetEntriesResponse, GetDatasheetEntriesRequest>({
			query: ({ query, provider, overridden_only, limit, offset }) => ({
				url: "/models/datasheet",
				params: {
					...(query && { query }),
					...(provider && { provider }),
					...(overridden_only && { overridden_only: true }),
					...(limit !== undefined && { limit }),
					...(offset !== undefined && { offset }),
				},
			}),
			providesTags: ["Datasheet"],
		}),

		getDatasheetEntry: builder.query<DatasheetEntryDetail, DatasheetEntryTarget>({
			query: ({ provider, model, mode }) => ({
				url: "/models/datasheet/entry",
				params: { provider, model, mode },
			}),
			providesTags: ["Datasheet"],
		}),

		// Overrides change effective prices and limits everywhere models are listed.
		saveDatasheetOverride: builder.mutation<{ message: string; override: DatasheetOverride | null }, SaveDatasheetOverrideRequest>({
			query: (body) => ({
				url: "/models/datasheet/overrides",
				method: "PUT",
				body,
			}),
			invalidatesTags: ["Datasheet", "Models"],
		}),

		deleteDatasheetOverride: builder.mutation<{ message: string }, string>({
			query: (id) => ({
				url: `/models/datasheet/overrides/${encodeURIComponent(id)}`,
				method: "DELETE",
			}),
			invalidatesTags: ["Datasheet", "Models"],
		}),
	}),
});

export const {
	useGetProvidersQuery,
	useGetProviderQuery,
	useGetProviderKeysQuery,
	useGetProviderKeyQuery,
	useCreateProviderMutation,
	useUpdateProviderMutation,
	useCreateProviderKeyMutation,
	useUpdateProviderKeyMutation,
	useDeleteProviderKeyMutation,
	useRefreshProviderModelsMutation,
	useRefreshProviderKeyModelsMutation,
	useDeleteProviderMutation,
	useGetAllKeysQuery,
	useGetModelsQuery,
	useGetBaseModelsQuery,
	useLazyGetProvidersQuery,
	useLazyGetProviderQuery,
	useLazyGetProviderKeysQuery,
	useLazyGetProviderKeyQuery,
	useLazyGetAllKeysQuery,
	useLazyGetModelsQuery,
	useGetModelParametersQuery,
	useLazyGetModelParametersQuery,
	useGetModelDetailsQuery,
	useLazyGetModelDetailsQuery,
	useUpsertModelCatalogEntriesMutation,
	useGetAntigravityAuthUrlQuery,
	useLazyGetAntigravityAuthUrlQuery,
	useExchangeAntigravityAuthCodeMutation,
	useStartClineDeviceFlowMutation,
	usePollClineDeviceAuthMutation,
	useGetCodexAuthUrlQuery,
	useLazyGetCodexAuthUrlQuery,
	useExchangeCodexAuthCodeMutation,
	useStartZedLoginFlowMutation,
	usePollZedLoginAuthMutation,
	useStartCodeBuddyOAuthStateMutation,
	usePollCodeBuddyOAuthTokenMutation,
	useStartTraycerDeviceFlowMutation,
	usePollTraycerDeviceAuthMutation,
	useStartKiroOAuthFlowMutation,
	usePollKiroOAuthFlowMutation,
	useExchangeKiroOAuthCodeMutation,
	useGetKeyQuotaQuery,
	useLazyGetKeyQuotaQuery,
	useGetModelsQuotaQuery,
	useLazyGetModelsQuotaQuery,
	useStartGithubCopilotSignInMutation,
	usePollGithubCopilotSignInMutation,
	useGetDatasheetEntriesQuery,
	useGetDatasheetEntryQuery,
	useSaveDatasheetOverrideMutation,
	useDeleteDatasheetOverrideMutation,
} = providersApi;