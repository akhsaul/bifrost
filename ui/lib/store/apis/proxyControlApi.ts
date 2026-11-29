import type {
	CreateProxyBlockRuleRequest,
	GetProxyBlockRulesResponse,
	ProxyBlockRule,
	ProxyCAInfo,
	ProxyLog,
	ProxyLogFilterData,
	ProxyLogFilters,
	ProxyLogPagination,
	ProxyLogSearchResponse,
	ProxyLogStats,
	UpdateProxyBlockRuleRequest,
} from "@/lib/types/proxyControl";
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
	if (filters.start_time) params.set("start_time", filters.start_time);
	if (filters.end_time) params.set("end_time", filters.end_time);
	return params.toString();
}

export const proxyControlApi = baseApi.injectEndpoints({
	endpoints: (builder) => ({
		getProxyLogs: builder.query<ProxyLogSearchResponse, { filters: ProxyLogFilters; pagination: ProxyLogPagination }>({
			query: ({ filters, pagination }) => {
				const qs = buildProxyLogQuery(filters, pagination);
				return { url: qs ? `/proxy/logs?${qs}` : "/proxy/logs" };
			},
			providesTags: ["ProxyLogs"],
		}),
		getProxyLog: builder.query<ProxyLog, string>({
			query: (id) => ({ url: `/proxy/logs/${encodeURIComponent(id)}` }),
			providesTags: (_r, _e, id) => [{ type: "ProxyLogs", id }],
		}),
		getProxyLogStats: builder.query<ProxyLogStats, ProxyLogFilters>({
			query: (filters) => {
				const qs = buildProxyLogQuery(filters);
				return { url: qs ? `/proxy/logs/stats?${qs}` : "/proxy/logs/stats" };
			},
			providesTags: ["ProxyLogs"],
		}),
		getProxyLogFilterData: builder.query<ProxyLogFilterData, void>({
			query: () => ({ url: "/proxy/logs/filterdata" }),
			providesTags: ["ProxyLogs"],
		}),
		deleteProxyLogs: builder.mutation<{ message: string }, string[]>({
			query: (ids) => ({ url: "/proxy/logs", method: "DELETE", body: { ids } }),
			invalidatesTags: ["ProxyLogs"],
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
	useGetProxyLogStatsQuery,
	useGetProxyLogFilterDataQuery,
	useDeleteProxyLogsMutation,
	useGetProxyBlockRulesQuery,
	useCreateProxyBlockRuleMutation,
	useUpdateProxyBlockRuleMutation,
	useDeleteProxyBlockRuleMutation,
	useGetProxyCAInfoQuery,
} = proxyControlApi;
