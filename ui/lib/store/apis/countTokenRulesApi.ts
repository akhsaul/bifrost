/**
 * Count Token Rules RTK Query API
 * Handles all API communication for POST /v1/count_tokens routing rules CRUD operations
 */

import {
	CountTokenRule,
	CreateCountTokenRuleRequest,
	GetCountTokenRulesResponse,
	UpdateCountTokenRuleRequest,
} from "@/lib/types/countTokenRules";
import { baseApi } from "./baseApi";

export const countTokenRulesApi = baseApi.injectEndpoints({
	endpoints: (builder) => ({
		getCountTokenRules: builder.query<GetCountTokenRulesResponse, void>({
			query: () => ({
				url: "/count-token/rules",
				method: "GET",
			}),
			providesTags: ["CountTokenRules"],
		}),

		getCountTokenRule: builder.query<CountTokenRule, string>({
			query: (id) => ({
				url: `/count-token/rules/${id}`,
				method: "GET",
			}),
			providesTags: (result, error, arg) => [{ type: "CountTokenRules", id: arg }],
		}),

		createCountTokenRule: builder.mutation<CountTokenRule, CreateCountTokenRuleRequest>({
			query: (body) => ({
				url: "/count-token/rules",
				method: "POST",
				body,
			}),
			async onQueryStarted(_arg, { dispatch, queryFulfilled }) {
				try {
					const { data: newRule } = await queryFulfilled;
					dispatch(
						countTokenRulesApi.util.updateQueryData("getCountTokenRules", undefined, (draft) => {
							if (!draft.rules) draft.rules = [];
							draft.rules.unshift(newRule);
							draft.count = (draft.count || 0) + 1;
						}),
					);
					dispatch(countTokenRulesApi.util.updateQueryData("getCountTokenRule", newRule.id, () => newRule));
				} catch {}
			},
		}),

		updateCountTokenRule: builder.mutation<CountTokenRule, { id: string; data: UpdateCountTokenRuleRequest }>({
			query: ({ id, data }) => ({
				url: `/count-token/rules/${id}`,
				method: "PUT",
				body: data,
			}),
			async onQueryStarted({ id }, { dispatch, queryFulfilled }) {
				try {
					const { data: updatedRule } = await queryFulfilled;
					dispatch(
						countTokenRulesApi.util.updateQueryData("getCountTokenRules", undefined, (draft) => {
							if (!draft.rules) return;
							const index = draft.rules.findIndex((r) => r.id === id);
							if (index !== -1) {
								draft.rules[index] = updatedRule;
							}
						}),
					);
					dispatch(countTokenRulesApi.util.updateQueryData("getCountTokenRule", updatedRule.id, () => updatedRule));
				} catch {}
			},
		}),

		deleteCountTokenRule: builder.mutation<void, string>({
			query: (id) => ({
				url: `/count-token/rules/${id}`,
				method: "DELETE",
			}),
			async onQueryStarted(ruleId, { dispatch, queryFulfilled }) {
				try {
					await queryFulfilled;
					dispatch(
						countTokenRulesApi.util.updateQueryData("getCountTokenRules", undefined, (draft) => {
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
	useGetCountTokenRulesQuery,
	useGetCountTokenRuleQuery,
	useCreateCountTokenRuleMutation,
	useUpdateCountTokenRuleMutation,
	useDeleteCountTokenRuleMutation,
} = countTokenRulesApi;