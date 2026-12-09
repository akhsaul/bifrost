import {
	CreateSearchRoutingRuleRequest,
	GetSearchLLMTargetsResponse,
	GetSearchProvidersResponse,
	GetSearchRoutingRulesParams,
	GetSearchRoutingRulesResponse,
	SearchProviderConfig,
	SearchRoutingRule,
	UpdateSearchRoutingRuleRequest,
	ValidateSearchCELResponse,
} from "@/lib/types/search";
import { baseApi } from "./baseApi";

export const searchApi = baseApi.injectEndpoints({
	endpoints: (builder) => ({
		getSearchProviders: builder.query<GetSearchProvidersResponse, { search?: string } | void>({
			query: (params) => ({
				url: "/search/providers",
				params: params?.search ? { search: params.search } : undefined,
			}),
			providesTags: ["SearchProviders"],
		}),

		getSearchProvider: builder.query<SearchProviderConfig, string>({
			query: (name) => `/search/providers/${encodeURIComponent(name)}`,
			providesTags: (_result, _error, name) => [{ type: "SearchProviders", id: name }],
		}),

		createSearchProvider: builder.mutation<SearchProviderConfig, SearchProviderConfig>({
			query: (body) => ({
				url: "/search/providers",
				method: "POST",
				body,
			}),
			invalidatesTags: ["SearchProviders"],
		}),

		updateSearchProvider: builder.mutation<SearchProviderConfig, { name: string; data: SearchProviderConfig }>({
			query: ({ name, data }) => ({
				url: `/search/providers/${encodeURIComponent(name)}`,
				method: "PUT",
				body: data,
			}),
			invalidatesTags: (_result, _error, { name }) => ["SearchProviders", { type: "SearchProviders", id: name }],
		}),

		resetSearchProviderUsage: builder.mutation<SearchProviderConfig, string>({
			query: (name) => ({
				url: `/search/providers/${encodeURIComponent(name)}/reset-usage`,
				method: "POST",
			}),
			invalidatesTags: (_result, _error, name) => ["SearchProviders", { type: "SearchProviders", id: name }],
		}),

		deleteSearchProvider: builder.mutation<void, string>({
			query: (name) => ({
				url: `/search/providers/${encodeURIComponent(name)}`,
				method: "DELETE",
			}),
			invalidatesTags: ["SearchProviders"],
		}),

		getSearchLLMTargets: builder.query<GetSearchLLMTargetsResponse, void>({
			query: () => "/search/llm-targets",
		}),

		validateSearchCEL: builder.mutation<ValidateSearchCELResponse, { cel_expression: string }>({
			query: (body) => ({
				url: "/search/routing-rules/validate-cel",
				method: "POST",
				body,
			}),
		}),

		getSearchRoutingRules: builder.query<GetSearchRoutingRulesResponse, GetSearchRoutingRulesParams | void>({
			query: (params) => ({
				url: "/search/routing-rules",
				params: {
					...(params?.limit && { limit: params.limit }),
					...(params?.offset !== undefined && { offset: params.offset }),
					...(params?.search && { search: params.search }),
				},
			}),
			providesTags: ["SearchRoutingRules"],
		}),

		getSearchRoutingRule: builder.query<SearchRoutingRule, string>({
			query: (id) => `/search/routing-rules/${encodeURIComponent(id)}`,
			transformResponse: (response: { rule: SearchRoutingRule }) => response.rule,
			providesTags: (_result, _error, id) => [{ type: "SearchRoutingRules", id }],
		}),

		createSearchRoutingRule: builder.mutation<SearchRoutingRule, CreateSearchRoutingRuleRequest>({
			query: (body) => ({
				url: "/search/routing-rules",
				method: "POST",
				body,
			}),
			transformResponse: (response: { rule: SearchRoutingRule }) => response.rule,
			invalidatesTags: ["SearchRoutingRules"],
		}),

		updateSearchRoutingRule: builder.mutation<SearchRoutingRule, { id: string; data: UpdateSearchRoutingRuleRequest }>({
			query: ({ id, data }) => ({
				url: `/search/routing-rules/${encodeURIComponent(id)}`,
				method: "PUT",
				body: data,
			}),
			transformResponse: (response: { rule: SearchRoutingRule }) => response.rule,
			invalidatesTags: (_result, _error, { id }) => ["SearchRoutingRules", { type: "SearchRoutingRules", id }],
		}),

		deleteSearchRoutingRule: builder.mutation<void, string>({
			query: (id) => ({
				url: `/search/routing-rules/${encodeURIComponent(id)}`,
				method: "DELETE",
			}),
			invalidatesTags: ["SearchRoutingRules"],
		}),
	}),
});

export const {
	useGetSearchProvidersQuery,
	useGetSearchProviderQuery,
	useCreateSearchProviderMutation,
	useUpdateSearchProviderMutation,
	useResetSearchProviderUsageMutation,
	useDeleteSearchProviderMutation,
	useGetSearchLLMTargetsQuery,
	useValidateSearchCELMutation,
	useGetSearchRoutingRulesQuery,
	useGetSearchRoutingRuleQuery,
	useCreateSearchRoutingRuleMutation,
	useUpdateSearchRoutingRuleMutation,
	useDeleteSearchRoutingRuleMutation,
} = searchApi;
