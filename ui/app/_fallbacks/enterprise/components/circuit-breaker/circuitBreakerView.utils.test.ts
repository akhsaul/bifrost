import { describe, expect, it } from "vitest";
import {
	extractQuotaBuckets,
	extractQuotaGroups,
	formatCountdown,
	formatTripReasonLabel,
	getTripReasonBadgeClass,
	groupTrippedByProvider,
	hasValidationRequiredForKey,
	isDisabledModel,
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

	it("formats auth_error with explicit status code when provided", () => {
		expect(formatTripReasonLabel("auth_error", 403)).toBe("Auth Error (403)");
		expect(formatTripReasonLabel("auth_error", 401)).toBe("Auth Error (401)");
	});

	it("detects -disabled models", () => {
		expect(isDisabledModel("claude-opus-5-5-disabled")).toBe(true);
		expect(isDisabledModel("gemini-4-neon-disabled")).toBe(true);
		expect(isDisabledModel("gemini-3-flash")).toBe(false);
		expect(isDisabledModel(undefined)).toBe(false);
	});

	it("extracts weekly-only, weekly+5h, and empty quota buckets accurately", () => {
		const weeklyOnly = extractQuotaBuckets({
			key_id: "k1",
			provider: "antigravity",
			fetched_at: "",
			groups: [
				{
					display_name: "Gemini Models",
					buckets: [
						{
							bucket_id: "gemini-weekly",
							display_name: "Weekly Limit Remaining",
							window: "weekly",
							remaining_fraction: 0.96,
							reset_time: "2026-12-12T03:50:19Z",
						},
					],
				},
			],
		});
		expect(weeklyOnly.weeklyBucket?.bucket_id).toBe("gemini-weekly");
		expect(weeklyOnly.fiveHourBucket).toBeUndefined();

		const both = extractQuotaBuckets({
			key_id: "k2",
			provider: "antigravity",
			fetched_at: "",
			groups: [
				{
					display_name: "Gemini Models",
					buckets: [
						{
							bucket_id: "gemini-weekly",
							display_name: "Weekly Limit",
							window: "weekly",
							remaining_fraction: 0.8,
							reset_time: "",
						},
						{
							bucket_id: "gemini-5h",
							display_name: "5h Limit",
							window: "5h",
							remaining_fraction: 0.5,
							reset_time: "",
						},
					],
				},
			],
		});
		expect(both.weeklyBucket?.remaining_fraction).toBe(0.8);
		expect(both.fiveHourBucket?.remaining_fraction).toBe(0.5);

		const empty = extractQuotaBuckets({
			key_id: "k3",
			provider: "antigravity",
			fetched_at: "",
			groups: [],
		});
		expect(empty.weeklyBucket).toBeUndefined();
		expect(empty.fiveHourBucket).toBeUndefined();
	});

	it("detects VALIDATION_REQUIRED from tripped entries or probe errors", () => {
		expect(
			hasValidationRequiredForKey(
				"antigravity",
				"k1",
				[
					{
						key_id: "k1",
						provider: "antigravity",
						model: "*",
						tripped_at: "",
						reset_time: "",
						reason: "Verify your account to continue. (VALIDATION_REQUIRED: https://accounts.google.com/...)",
						status_code: 403,
						trip_reason: "auth_error",
					},
				],
				[],
			),
		).toBe(true);

		expect(
			hasValidationRequiredForKey(
				"antigravity",
				"k2",
				[],
				[
					{
						provider: "antigravity",
						key_id: "k2",
						error: "failed to fetch quota summary from provider: Verify your account to continue. (VALIDATION_REQUIRED)",
					},
				],
			),
		).toBe(true);

		expect(hasValidationRequiredForKey("antigravity", "k3", [], [])).toBe(false);
		expect(
			hasValidationRequiredForKey(
				"antigravity",
				"k4",
				[],
				[],
				"Verify your account to continue. (VALIDATION_REQUIRED: https://accounts.google.com/...)",
			),
		).toBe(true);
	});

	it("extracts multiple quota groups with 2 weekly and 2 5h buckets", () => {
		const groups = extractQuotaGroups({
			key_id: "k-multi",
			provider: "antigravity",
			fetched_at: "",
			groups: [
				{
					display_name: "Gemini Models",
					description: "Models within this group: Gemini Flash, Gemini Pro",
					buckets: [
						{
							bucket_id: "gemini-weekly",
							display_name: "Weekly Limit Remaining",
							window: "weekly",
							remaining_fraction: 0.746,
							reset_time: "2026-10-09T16:37:41Z",
						},
						{
							bucket_id: "gemini-5h",
							display_name: "Five Hour Limit Remaining",
							window: "5h",
							remaining_fraction: 1,
							reset_time: "2026-10-07T07:17:56Z",
						},
					],
				},
				{
					display_name: "Claude and GPT models",
					description: "Models within this group: Claude Opus, Claude Sonnet, GPT-OSS",
					buckets: [
						{
							bucket_id: "3p-weekly",
							display_name: "Weekly Limit Remaining",
							window: "weekly",
							remaining_fraction: 0.496,
							reset_time: "2026-10-13T08:00:03Z",
						},
						{
							bucket_id: "3p-5h",
							display_name: "Five Hour Limit Remaining",
							window: "5h",
							remaining_fraction: 1,
							reset_time: "2026-10-07T07:17:56Z",
						},
					],
				},
			],
		});
		expect(groups).toHaveLength(2);
		expect(groups.flatMap((g) => g.buckets).map((b) => b.bucket_id)).toEqual([
			"gemini-weekly",
			"gemini-5h",
			"3p-weekly",
			"3p-5h",
		]);
	});
});
