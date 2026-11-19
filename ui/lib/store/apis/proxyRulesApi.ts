/**
 * Proxy Rules RTK Query API
 * Handles all API communication for proxy rules CRUD operations
 */

import { ProxyRule, GetProxyRulesResponse, CreateProxyRuleRequest, UpdateProxyRuleRequest } from "@/lib/types/proxyRules";
import { baseApi } from "./baseApi";

export const proxyRulesApi = baseApi.injectEndpoints({
	endpoints: (builder) => ({
		// Get all proxy rules
		getProxyRules: builder.query<GetProxyRulesResponse, void>({
			query: () => ({
				url: "/proxy/rules",
				method: "GET",
			}),
			providesTags: ["ProxyRules"],
		}),

		// Get a single proxy rule
		getProxyRule: builder.query<ProxyRule, string>({
			query: (id) => ({
				url: `/proxy/rules/${id}`,
				method: "GET",
			}),
			providesTags: (result, error, arg) => [{ type: "ProxyRules", id: arg }],
		}),

		// Create a new proxy rule
		createProxyRule: builder.mutation<ProxyRule, CreateProxyRuleRequest>({
			query: (body) => ({
				url: "/proxy/rules",
				method: "POST",
				body,
			}),
			async onQueryStarted(arg, { dispatch, queryFulfilled }) {
				try {
					const { data: newRule } = await queryFulfilled;
					dispatch(
						proxyRulesApi.util.updateQueryData("getProxyRules", undefined, (draft) => {
							if (!draft.rules) draft.rules = [];
							draft.rules.unshift(newRule);
							draft.count = (draft.count || 0) + 1;
						}),
					);
					dispatch(proxyRulesApi.util.updateQueryData("getProxyRule", newRule.id, () => newRule));
				} catch {}
			},
		}),

		// Update an existing proxy rule
		updateProxyRule: builder.mutation<ProxyRule, { id: string; data: UpdateProxyRuleRequest }>({
			query: ({ id, data }) => ({
				url: `/proxy/rules/${id}`,
				method: "PUT",
				body: data,
			}),
			async onQueryStarted({ id }, { dispatch, queryFulfilled }) {
				try {
					const { data: updatedRule } = await queryFulfilled;
					dispatch(
						proxyRulesApi.util.updateQueryData("getProxyRules", undefined, (draft) => {
							if (!draft.rules) return;
							const index = draft.rules.findIndex((r) => r.id === id);
							if (index !== -1) {
								draft.rules[index] = updatedRule;
							}
						}),
					);
					dispatch(proxyRulesApi.util.updateQueryData("getProxyRule", updatedRule.id, () => updatedRule));
				} catch {}
			},
		}),

		// Delete a proxy rule
		deleteProxyRule: builder.mutation<void, string>({
			query: (id) => ({
				url: `/proxy/rules/${id}`,
				method: "DELETE",
			}),
			async onQueryStarted(ruleId, { dispatch, queryFulfilled }) {
				try {
					await queryFulfilled;
					dispatch(
						proxyRulesApi.util.updateQueryData("getProxyRules", undefined, (draft) => {
							if (!draft.rules) return;
							const before = draft.rules.length;
							draft.rules = draft.rules.filter((r) => r.id !== ruleId);
							if (draft.rules.length < before) {
								draft.count = Math.max(0, (draft.count || 0) - 1);
							}
						}),
					);
				} catch {}
			},
		}),
	}),
});

export const {
	useGetProxyRulesQuery,
	useGetProxyRuleQuery,
	useCreateProxyRuleMutation,
	useUpdateProxyRuleMutation,
	useDeleteProxyRuleMutation,
} = proxyRulesApi;
