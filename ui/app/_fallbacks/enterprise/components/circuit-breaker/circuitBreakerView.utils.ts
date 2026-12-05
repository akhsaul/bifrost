import type { KeyQuotaSummary } from "@/lib/store";
import type { QuotaRefreshError, TrippedKeyEntry, TripReason } from "@/lib/store/apis/circuitBreakerApi";

export function formatTripReasonLabel(reason: TripReason | string, statusCode?: number): string {
	switch (reason) {
		case "auth_error":
			return statusCode && statusCode > 0 ? `Auth Error (${statusCode})` : "Auth Error (401)";
		case "passive_429":
			return "Rate Limited (429)";
		case "quota_exhausted":
			return "Quota Exhausted";
		default:
			return reason || "Tripped";
	}
}

export function isDisabledModel(modelId?: string): boolean {
	return Boolean(modelId && modelId.trim().endsWith("-disabled"));
}

export function extractQuotaBuckets(summary: KeyQuotaSummary) {
	const allBuckets = summary.groups?.flatMap((g) => g.buckets ?? []) ?? [];
	const weeklyBucket = allBuckets.find((b) => b.window === "weekly" || b.bucket_id?.includes("weekly"));
	const fiveHourBucket = allBuckets.find((b) => b.window === "5h" || b.bucket_id?.includes("5h"));
	return { weeklyBucket, fiveHourBucket };
}

export function extractQuotaGroups(summary: KeyQuotaSummary) {
	return (summary.groups ?? [])
		.map((group) => ({
			...group,
			buckets: (group.buckets ?? []).filter(Boolean),
		}))
		.filter((group) => group.buckets.length > 0);
}

export function hasValidationRequiredForKey(
	provider: string,
	keyId: string,
	trippedEntries: TrippedKeyEntry[],
	probeErrors: QuotaRefreshError[],
	summaryDescription?: string,
): boolean {
	return (
		Boolean(summaryDescription?.includes("VALIDATION_REQUIRED")) ||
		trippedEntries.some(
			(t) => t.provider === provider && t.key_id === keyId && Boolean(t.reason?.includes("VALIDATION_REQUIRED")),
		) ||
		probeErrors.some((e) => e.provider === provider && e.key_id === keyId && Boolean(e.error?.includes("VALIDATION_REQUIRED")))
	);
}

export function getTripReasonBadgeClass(reason: TripReason | string): string {
	switch (reason) {
		case "auth_error":
			return "border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400";
		case "passive_429":
			return "border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400";
		case "quota_exhausted":
			return "border-rose-500/30 bg-rose-500/10 text-rose-600 dark:text-rose-400";
		default:
			return "border-muted bg-muted/50 text-muted-foreground";
	}
}

export function formatCountdown(resetTime: string, nowMs: number = Date.now()): string {
	if (!resetTime) return "—";
	const target = new Date(resetTime).getTime();
	if (Number.isNaN(target)) return "—";
	const diffMs = Math.max(0, target - nowMs);
	if (diffMs === 0) return "Expired";

	const totalSec = Math.floor(diffMs / 1000);
	const hours = Math.floor(totalSec / 3600);
	const minutes = Math.floor((totalSec % 3600) / 60);
	const seconds = totalSec % 60;

	if (hours > 0) {
		return `${hours}h ${minutes}m`;
	}
	if (minutes > 0) {
		return `${minutes}m ${seconds}s`;
	}
	return `${seconds}s`;
}

export function groupTrippedByProvider(tripped: TrippedKeyEntry[]): Array<{ provider: string; entries: TrippedKeyEntry[] }> {
	const groups = new Map<string, TrippedKeyEntry[]>();
	for (const entry of tripped) {
		const provider = entry.provider || "unknown";
		const list = groups.get(provider);
		if (list) {
			list.push(entry);
		} else {
			groups.set(provider, [entry]);
		}
	}
	return Array.from(groups.entries())
		.sort(([a], [b]) => a.localeCompare(b))
		.map(([provider, entries]) => ({
			provider,
			entries: [...entries].sort((a, b) => {
				if (a.key_id !== b.key_id) return a.key_id.localeCompare(b.key_id);
				return a.model.localeCompare(b.model);
			}),
		}));
}

export function sortQuotaSummaries(summaries: KeyQuotaSummary[]): KeyQuotaSummary[] {
	return [...summaries].sort((a, b) => {
		if (a.provider !== b.provider) return a.provider.localeCompare(b.provider);
		return a.key_id.localeCompare(b.key_id);
	});
}
