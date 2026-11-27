import { describe, expect, it } from "vitest";
import {
	formatCountdown,
	formatTripReasonLabel,
	getTripReasonBadgeClass,
	groupTrippedByProvider,
	sortQuotaSummaries,
} from "./circuitBreakerView.utils";
import type { TrippedKeyEntry } from "@/lib/store/apis/circuitBreakerApi";

describe("circuitBreakerView utilities", () => {
	it("formats trip reason badges consistently", () => {
		expect(formatTripReasonLabel("auth_error")).toBe("Auth Error (401)");
		expect(formatTripReasonLabel("passive_429")).toBe("Rate Limited (429)");
		expect(formatTripReasonLabel("quota_exhausted")).toBe("Quota Exhausted");
		expect(getTripReasonBadgeClass("auth_error")).toContain("red");
		expect(getTripReasonBadgeClass("passive_429")).toContain("amber");
		expect(getTripReasonBadgeClass("quota_exhausted")).toContain("rose");
	});

	it("groups and sorts tripped keys across multiple providers", () => {
		const entries: TrippedKeyEntry[] = [
			{
				key_id: "k2",
				provider: "openai",
				model: "gpt-5",
				tripped_at: "2026-01-01T00:00:00Z",
				reset_time: "2026-01-01T01:00:00Z",
				reason: "429",
				status_code: 429,
				trip_reason: "passive_429",
			},
			{
				key_id: "k1",
				provider: "antigravity",
				model: "*",
				tripped_at: "2026-01-01T00:00:00Z",
				reset_time: "2026-01-01T05:00:00Z",
				reason: "401",
				status_code: 401,
				trip_reason: "auth_error",
			},
			{
				key_id: "k1",
				provider: "antigravity",
				model: "gemini-3-flash",
				tripped_at: "2026-01-01T00:00:00Z",
				reset_time: "2026-01-01T02:00:00Z",
				reason: "exhausted",
				status_code: 429,
				trip_reason: "quota_exhausted",
			},
		];

		const grouped = groupTrippedByProvider(entries);
		expect(grouped.map((g) => g.provider)).toEqual(["antigravity", "openai"]);
		expect(grouped[0].entries.map((e) => e.model)).toEqual(["*", "gemini-3-flash"]);

		const nowMs = new Date("2026-01-01T00:00:00Z").getTime();
		expect(formatCountdown("2026-01-01T01:30:00Z", nowMs)).toBe("1h 30m");
		expect(formatCountdown("2026-01-01T00:00:45Z", nowMs)).toBe("45s");

		const sortedSummaries = sortQuotaSummaries([
			{ key_id: "b", provider: "zed", fetched_at: "" },
			{ key_id: "a", provider: "antigravity", fetched_at: "" },
		]);
		expect(sortedSummaries.map((s) => s.provider)).toEqual(["antigravity", "zed"]);
	});
});
