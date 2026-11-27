/**
 * Circuit Breaker RTK Query API
 * Provides unified status, usage quota refresh polling, and cooldown reset endpoints.
 */

import { baseApi } from "./baseApi";
import type { KeyQuotaSummary } from "./providersApi";

export type TripReason = "passive_429" | "quota_exhausted" | "auth_error";

export interface TrippedKeyEntry {
	key_id: string;
	provider: string;
	model: string;
	tripped_at: string;
	reset_time: string;
	reason: string;
	status_code: number;
	trip_reason: TripReason;
	reasons?: TripReason[];
	key_name?: string;
}

export interface QuotaRefreshError {
	provider: string;
	key_id: string;
	key_name?: string;
	error: string;
}

export interface CircuitBreakerStatusResponse {
	plugin_enabled: boolean;
	tripped: TrippedKeyEntry[];
	quota_summaries: KeyQuotaSummary[];
	errors: QuotaRefreshError[];
}

export interface ResetCircuitBreakerRequest {
	reset_all?: boolean;
	key_id?: string;
	provider?: string;
	model?: string;
}

export interface ResetCircuitBreakerResponse {
	message: string;
}

export const circuitBreakerApi = baseApi.injectEndpoints({
	endpoints: (builder) => ({
		getCircuitBreakerStatus: builder.query<CircuitBreakerStatusResponse, void>({
			query: () => ({
				url: "/circuit-breaker/status",
				method: "GET",
			}),
			providesTags: ["CircuitBreakerState"],
		}),

		refreshCircuitBreakerUsages: builder.mutation<CircuitBreakerStatusResponse, void>({
			query: () => ({
				url: "/circuit-breaker/refresh",
				method: "POST",
			}),
			async onQueryStarted(_arg, { dispatch, queryFulfilled }) {
				try {
					const { data } = await queryFulfilled;
					dispatch(circuitBreakerApi.util.upsertQueryData("getCircuitBreakerStatus", undefined, data));
				} catch {
					// Failures are surfaced inline by CircuitBreakerView.
				}
			},
		}),

		resetCircuitBreaker: builder.mutation<ResetCircuitBreakerResponse, ResetCircuitBreakerRequest>({
			query: (body) => ({
				url: "/circuit-breaker/reset",
				method: "POST",
				body,
			}),
			invalidatesTags: ["CircuitBreakerState"],
		}),
	}),
});

export const {
	useGetCircuitBreakerStatusQuery,
	useRefreshCircuitBreakerUsagesMutation,
	useResetCircuitBreakerMutation,
} = circuitBreakerApi;
