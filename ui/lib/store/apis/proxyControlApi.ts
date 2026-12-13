import type {
	CreateProxyBlockRuleRequest,
	GetProxyBlockRulesResponse,
	ProxyBlockRule,
	ProxyCAInfo,
	ProxyCostHistogramResponse,
	ProxyLatencyHistogramResponse,
	ProxyLog,
	ProxyLogFilterData,
	ProxyLogFilters,
	ProxyLogPagination,
	ProxyLogSearchResponse,
	ProxyLogsHistogramResponse,
	ProxyLogStats,
	ProxyLogTraceResponse,
	ProxyRecalcJobStatus,
	ProxyRecalculateCostResponse,
	ProxyRetentionSettings,
	ProxyTokenHistogramResponse,
	UpdateProxyBlockRuleRequest,
} from "@/lib/types/proxyControl";
import { metadataFilterQueryValue, normalizeMetadataFilters } from "@/lib/utils/metadataFilters";
import { getPeriodTimezone, withPeriodTimezone } from "@/lib/utils/timeRange";
import { baseApi } from "./baseApi";

export function buildProxyLogQuery(filters: ProxyLogFilters, pagination?: ProxyLogPagination): string {
	const params = new URLSearchParams();
	if (pagination) {
		params.set("limit", String(pagination.limit));
		params.set("offset", String(pagination.offset));
		params.set("sort_by", pagination.sort_by);
		params.set("order", pagination.order);
	}
	if (filters.proxy_scope) params.set("proxy_scope", filters.proxy_scope);
	if (filters.status?.length) params.set("status", filters.status.join(","));
	if (filters.dispositions?.length) params.set("dispositions", filters.dispositions.join(","));
	if (filters.entry_channels?.length) params.set("entry_channels", filters.entry_channels.join(","));
	if (filters.target_domains?.length) params.set("target_domains", filters.target_domains.join(","));
	if (filters.http_methods?.length) params.set("http_methods", filters.http_methods.join(","));
	if (filters.block_rule_ids?.length) params.set("block_rule_ids", filters.block_rule_ids.join(","));
	if (filters.matched_rule_ids?.length) params.set("matched_rule_ids", filters.matched_rule_ids.join(","));
	if (filters.endpoint_path) params.set("endpoint_path", filters.endpoint_path);
	if (filters.search) params.set("search", filters.search);
	if (filters.content_search) params.set("content_search", filters.content_search);
	if (filters.request_id) params.set("request_id", filters.request_id);
	if (filters.parent_request_id) params.set("parent_request_id", filters.parent_request_id);
	if (filters.roots_only) params.set("roots_only", "true");
	if (filters.providers?.length) params.set("providers", filters.providers.join(","));
	if (filters.models?.length) params.set("models", filters.models.join(","));
	if (filters.aliases?.length) params.set("aliases", filters.aliases.join(","));
	if (filters.objects?.length) params.set("objects", filters.objects.join(","));
	if (filters.selected_key_ids?.length) params.set("selected_key_ids", filters.selected_key_ids.join(","));
	if (filters.virtual_key_ids?.length) params.set("virtual_key_ids", filters.virtual_key_ids.join(","));
	if (filters.routing_rule_ids?.length) params.set("routing_rule_ids", filters.routing_rule_ids.join(","));
	if (filters.model_router_ids?.length) params.set("model_router_ids", filters.model_router_ids.join(","));
	if (filters.routing_engine_used?.length) params.set("routing_engine_used", filters.routing_engine_used.join(","));
	if (filters.apps?.length) params.set("apps", JSON.stringify(filters.apps));
	if (filters.user_agents?.length) params.set("user_agents", JSON.stringify(filters.user_agents));
	if (filters.stop_reasons?.length) params.set("stop_reasons", filters.stop_reasons.join(","));
	if (filters.tool_call_names?.length) params.set("tool_call_names", filters.tool_call_names.join(","));
	if (filters.complexity_tiers?.length) params.set("complexity_tiers", filters.complexity_tiers.join(","));
	if (filters.complexity_mechanisms?.length) params.set("complexity_mechanisms", filters.complexity_mechanisms.join(","));
	if (filters.cache_hit_types?.length) params.set("cache_hit_types", filters.cache_hit_types.join(","));
	if (filters.stream !== undefined) params.set("stream", filters.stream ? "true" : "false");
	if (filters.missing_cost_only) params.set("missing_cost_only", "true");
	if (filters.min_latency !== undefined) params.set("min_latency", String(filters.min_latency));
	if (filters.max_latency !== undefined) params.set("max_latency", String(filters.max_latency));
	if (filters.min_tokens !== undefined) params.set("min_tokens", String(filters.min_tokens));
	if (filters.max_tokens !== undefined) params.set("max_tokens", String(filters.max_tokens));
	if (filters.min_cost !== undefined) params.set("min_cost", String(filters.min_cost));
	if (filters.max_cost !== undefined) params.set("max_cost", String(filters.max_cost));
	for (const [key, values] of Object.entries(normalizeMetadataFilters(filters.metadata_filters) ?? {})) {
		params.set(`metadata_${key}`, metadataFilterQueryValue(values));
	}
	if (filters.period) {
		params.set("period", filters.period);
		const tz = filters.timezone || getPeriodTimezone(filters.period);
		if (tz) params.set("timezone", tz);
	} else {
		if (filters.start_time) params.set("start_time", filters.start_time);
		if (filters.end_time) params.set("end_time", filters.end_time);
		if (filters.timezone) params.set("timezone", filters.timezone);
	}
	return params.toString();
}

export const proxyControlApi = baseApi.injectEndpoints({
	endpoints: (builder) => ({
		getProxyLogs: builder.query<ProxyLogSearchResponse, { filters: ProxyLogFilters; pagination: ProxyLogPagination }>({
			query: ({ filters, pagination }) => {
				const qs = buildProxyLogQuery(filters, pagination);
				return { url: qs ? `/proxy/logs?${qs}&skip_stats=true` : "/proxy/logs?skip_stats=true" };
			},
			providesTags: ["ProxyLogs"],
		}),
		getProxyLog: builder.query<ProxyLog, string>({
			query: (id) => ({ url: `/proxy/logs/${encodeURIComponent(id)}` }),
			providesTags: (_r, _e, id) => [{ type: "ProxyLogs", id }],
		}),
		getProxyLogTrace: builder.query<ProxyLogTraceResponse, string>({
			query: (id) => ({ url: `/proxy/logs/${encodeURIComponent(id)}/trace` }),
			providesTags: (_r, _e, id) => [{ type: "ProxyLogs", id: `trace-${id}` }],
		}),
		getProxyLogStats: builder.query<ProxyLogStats, ProxyLogFilters>({
			query: (filters) => {
				const qs = buildProxyLogQuery(filters);
				return { url: qs ? `/proxy/logs/stats?${qs}` : "/proxy/logs/stats" };
			},
			providesTags: ["ProxyLogs"],
		}),
		getProxyLogsHistogram: builder.query<ProxyLogsHistogramResponse, ProxyLogFilters>({
			query: (filters) => {
				const qs = buildProxyLogQuery(filters);
				return { url: qs ? `/proxy/logs/histogram?${qs}` : "/proxy/logs/histogram" };
			},
			providesTags: ["ProxyLogs"],
		}),
		getProxyLogsTokenHistogram: builder.query<ProxyTokenHistogramResponse, ProxyLogFilters>({
			query: (filters) => {
				const qs = buildProxyLogQuery(filters);
				return { url: qs ? `/proxy/logs/histogram/tokens?${qs}` : "/proxy/logs/histogram/tokens" };
			},
			providesTags: ["ProxyLogs"],
		}),
		getProxyLogsCostHistogram: builder.query<ProxyCostHistogramResponse, { filters: ProxyLogFilters; bucketSizeSeconds?: number }>({
			query: ({ filters, bucketSizeSeconds }) => {
				const qs = buildProxyLogQuery(filters);
				const extra = bucketSizeSeconds ? `bucket_size=${bucketSizeSeconds}` : "";
				const joined = [qs, extra].filter(Boolean).join("&");
				return { url: joined ? `/proxy/logs/histogram/cost?${joined}` : "/proxy/logs/histogram/cost" };
			},
			providesTags: ["ProxyLogs"],
		}),
		getProxyLogsLatencyHistogram: builder.query<ProxyLatencyHistogramResponse, ProxyLogFilters>({
			query: (filters) => {
				const qs = buildProxyLogQuery(filters);
				return { url: qs ? `/proxy/logs/histogram/latency?${qs}` : "/proxy/logs/histogram/latency" };
			},
			providesTags: ["ProxyLogs"],
		}),
		getProxyLogFilterData: builder.query<ProxyLogFilterData, { dimensions?: string[]; q?: string } | void>({
			query: (args) => {
				const params = new URLSearchParams();
				if (args?.dimensions && args.dimensions.length > 0) {
					params.set("dimensions", [...args.dimensions].sort().join(","));
				}
				if (args?.q) {
					params.set("q", args.q);
				}
				const qs = params.toString();
				return { url: qs ? `/proxy/logs/filterdata?${qs}` : "/proxy/logs/filterdata" };
			},
			providesTags: ["ProxyLogs"],
		}),
		deleteProxyLogs: builder.mutation<{ message: string }, string[]>({
			query: (ids) => ({ url: "/proxy/logs", method: "DELETE", body: { ids } }),
			invalidatesTags: ["ProxyLogs"],
		}),
		recalculateProxyLogCosts: builder.mutation<ProxyRecalculateCostResponse, { filters: ProxyLogFilters; limit?: number }>({
			query: ({ filters, limit }) => ({
				url: "/proxy/logs/recalculate-cost",
				method: "POST",
				body: { filters: withPeriodTimezone(filters), limit },
			}),
			invalidatesTags: ["ProxyLogs"],
		}),
		getProxyRecalculateCostStatus: builder.query<ProxyRecalcJobStatus, { id?: string } | void>({
			query: (arg) => ({
				url: "/proxy/logs/recalculate-cost/status",
				params: arg?.id ? { id: arg.id } : {},
			}),
		}),
		cancelProxyRecalculateCostJob: builder.mutation<ProxyRecalcJobStatus, { id?: string } | void>({
			query: (arg) => ({
				url: "/proxy/logs/recalculate-cost/cancel",
				method: "POST",
				body: arg?.id ? { id: arg.id } : {},
			}),
			invalidatesTags: ["ProxyLogs"],
		}),

		getProxySettings: builder.query<ProxyRetentionSettings, void>({
			query: () => ({ url: "/proxy/settings", method: "GET" }),
			providesTags: ["ProxySettings"],
		}),
		updateProxySettings: builder.mutation<ProxyRetentionSettings, ProxyRetentionSettings>({
			query: (body) => ({ url: "/proxy/settings", method: "PUT", body }),
			invalidatesTags: ["ProxySettings"],
		}),

		getProxyBlockRules: builder.query<GetProxyBlockRulesResponse, void>({
			query: () => ({ url: "/proxy/block-rules", method: "GET" }),
			providesTags: ["ProxyBlockRules"],
		}),
		createProxyBlockRule: builder.mutation<ProxyBlockRule, CreateProxyBlockRuleRequest>({
			query: (body) => ({ url: "/proxy/block-rules", method: "POST", body }),
			invalidatesTags: ["ProxyBlockRules"],
		}),
		updateProxyBlockRule: builder.mutation<ProxyBlockRule, { id: string; data: UpdateProxyBlockRuleRequest }>({
			query: ({ id, data }) => ({ url: `/proxy/block-rules/${encodeURIComponent(id)}`, method: "PUT", body: data }),
			invalidatesTags: ["ProxyBlockRules"],
		}),
		deleteProxyBlockRule: builder.mutation<{ message: string }, string>({
			query: (id) => ({ url: `/proxy/block-rules/${encodeURIComponent(id)}`, method: "DELETE" }),
			invalidatesTags: ["ProxyBlockRules"],
		}),

		getProxyCAInfo: builder.query<ProxyCAInfo, void>({
			query: () => ({ url: "/proxy/ca-info", method: "GET" }),
		}),
	}),
});

export const {
	useGetProxyLogsQuery,
	useLazyGetProxyLogsQuery,
	useGetProxyLogQuery,
	useGetProxyLogTraceQuery,
	useGetProxyLogStatsQuery,
	useLazyGetProxyLogStatsQuery,
	useGetProxyLogsHistogramQuery,
	useGetProxyLogsTokenHistogramQuery,
	useGetProxyLogsCostHistogramQuery,
	useGetProxyLogsLatencyHistogramQuery,
	useGetProxyLogFilterDataQuery,
	useDeleteProxyLogsMutation,
	useRecalculateProxyLogCostsMutation,
	useGetProxyRecalculateCostStatusQuery,
	useCancelProxyRecalculateCostJobMutation,
	useGetProxySettingsQuery,
	useUpdateProxySettingsMutation,
	useGetProxyBlockRulesQuery,
	useCreateProxyBlockRuleMutation,
	useUpdateProxyBlockRuleMutation,
	useDeleteProxyBlockRuleMutation,
	useGetProxyCAInfoQuery,
} = proxyControlApi;