import {
	AlertDialog,
	AlertDialogAction,
	AlertDialogCancel,
	AlertDialogContent,
	AlertDialogDescription,
	AlertDialogFooter,
	AlertDialogHeader,
	AlertDialogTitle,
} from "@/components/ui/alertDialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { getErrorMessage } from "@/lib/store";
import {
	type KeyQuotaSummary,
	type TrippedKeyEntry,
	useGetAllKeysQuery,
	useGetCircuitBreakerStatusQuery,
	useRefreshCircuitBreakerUsagesMutation,
	useResetCircuitBreakerMutation,
} from "@/lib/store";
import { AlertTriangle, CheckCircle2, Clock, KeyRound, RefreshCw, RotateCcw, ShieldAlert, Sparkles, Zap } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { toast } from "sonner";
import {
	formatCountdown,
	formatTripReasonLabel,
	getTripReasonBadgeClass,
	sortQuotaSummaries,
} from "./circuitBreakerView.utils";

interface KeyQuotaCardProps {
	summary: KeyQuotaSummary;
	keyName?: string;
}

function KeyQuotaCard({ summary, keyName }: KeyQuotaCardProps) {
	const weeklyBucket = summary.groups?.flatMap((g) => g.buckets).find((b) => b.bucket_id.includes("weekly"));
	const fiveHourBucket = summary.groups?.flatMap((g) => g.buckets).find((b) => b.bucket_id.includes("5h"));

	const weeklyFraction = weeklyBucket?.remaining_fraction ?? 1.0;
	const fiveHourFraction = fiveHourBucket?.remaining_fraction ?? 1.0;

	const isFiveHourLimited = fiveHourFraction <= 0;
	const isWeeklyLimited = weeklyFraction <= 0;
	const isTripped = isFiveHourLimited || isWeeklyLimited;

	const modelList = summary.models
		? Object.values(summary.models).sort((a, b) => {
				const isLimitedA = a.is_limited || a.remaining_fraction <= 0;
				const isLimitedB = b.is_limited || b.remaining_fraction <= 0;
				if (isLimitedA !== isLimitedB) {
					return isLimitedA ? -1 : 1;
				}
				const fracA = a.remaining_fraction ?? 1.0;
				const fracB = b.remaining_fraction ?? 1.0;
				if (Math.abs(fracA - fracB) > 0.001) {
					return fracA - fracB;
				}
				const nameA = (a.display_name || a.model || "").toLowerCase();
				const nameB = (b.display_name || b.model || "").toLowerCase();
				return nameA.localeCompare(nameB);
			})
		: [];
	const limitedModels = modelList.filter((m) => m.is_limited || m.remaining_fraction <= 0);

	const formatResetTime = (dateStr?: string) => {
		if (!dateStr) return null;
		try {
			const date = new Date(dateStr);
			if (isNaN(date.getTime())) return null;
			const browserLocale =
				(typeof navigator !== "undefined" && (navigator.languages?.[0] || navigator.language)) ||
				Intl.DateTimeFormat().resolvedOptions().locale ||
				undefined;

			const datePart = date.toLocaleDateString(browserLocale, {
				day: "numeric",
				month: "short",
				year: "2-digit",
			});

			const timePart = date.toLocaleTimeString("en", {
				second: "2-digit",
				minute: "2-digit",
				hour: "numeric",
				hour12: false,
			});

			return `${datePart} ${timePart}`;
		} catch {
			return null;
		}
	};

	const weeklyResetFormatted = formatResetTime(weeklyBucket?.reset_time);
	const fiveHourResetFormatted = formatResetTime(fiveHourBucket?.reset_time);

	return (
		<Card className="shadow-sm">
			<CardHeader className="flex flex-row items-center justify-between pb-2">
				<div className="space-y-1">
					<CardTitle className="flex items-center gap-2 capitalize">
						<Sparkles className="h-4 w-4 text-amber-500" />
						{keyName || summary.key_id}
					</CardTitle>
					<CardDescription className="flex items-center gap-1.5 font-mono text-xs">
						<KeyRound className="h-3 w-3" />
						{summary.key_id} ({summary.provider})
					</CardDescription>
				</div>
				<Badge
					variant="outline"
					className={
						isTripped || limitedModels.length > 0
							? "border-rose-500/20 bg-rose-500/10 text-rose-600"
							: "border-emerald-500/20 bg-emerald-500/10 text-emerald-600"
					}
				>
					{isTripped
						? "Key Rate Limited"
						: limitedModels.length > 0
							? `${limitedModels.length} Model${limitedModels.length > 1 ? "s" : ""} Limited`
							: "Healthy"}
				</Badge>
			</CardHeader>
			<CardContent className="flex flex-col gap-4">
				{/* Quota overview buckets */}
				<div className="bg-muted/30 flex flex-col gap-3 rounded-md border p-4">
					<div className="flex flex-col gap-1">
						<div className="flex items-center justify-between">
							<div className="flex items-center gap-1.5">
								<span className="text-sm font-medium">{weeklyBucket?.display_name || "Weekly Limit"}</span>
								{weeklyResetFormatted && <span className="text-muted-foreground text-[11px]">(Resets at {weeklyResetFormatted})</span>}
							</div>
							<span className="text-muted-foreground font-mono text-xs">{(weeklyFraction * 100).toFixed(1)}% Remaining</span>
						</div>
						<Progress value={weeklyFraction * 100} className="h-2" />
					</div>

					<div className="flex flex-col gap-1 pt-1">
						<div className="flex items-center justify-between">
							<div className="flex items-center gap-1.5">
								<span className="text-sm font-medium">{fiveHourBucket?.display_name || "5-Hour Sliding Window"}</span>
								{fiveHourResetFormatted && (
									<span className="text-muted-foreground text-[11px]">(Resets at {fiveHourResetFormatted})</span>
								)}
							</div>
							<span className={`font-mono text-xs font-semibold ${fiveHourFraction < 0.2 ? "text-rose-600" : "text-amber-600"}`}>
								{(fiveHourFraction * 100).toFixed(1)}% Remaining
							</span>
						</div>
						<Progress value={fiveHourFraction * 100} className="h-2" />
					</div>
				</div>

				{/* Affected Models / Model Quotas Section */}
				{modelList.length > 0 && (
					<div className="bg-muted/10 flex flex-col gap-2 rounded-md border p-3">
						<div className="flex items-center justify-between pb-1">
							<span className="text-foreground text-xs font-semibold tracking-wider uppercase">Models & Quota Allocation</span>
							<span className="text-muted-foreground text-[11px]">{modelList.length} models tracked</span>
						</div>

						<div className="flex max-h-48 flex-col gap-2 overflow-y-auto pr-1">
							{modelList.map((modelInfo) => {
								const modelDisplayName = modelInfo.display_name?.trim() || modelInfo.model?.trim() || "";
								if (!modelDisplayName) return null;

								const modelFraction = modelInfo.remaining_fraction ?? 1.0;
								const isModelLimited = modelInfo.is_limited || modelFraction <= 0;

								return (
									<div
										key={modelInfo.model}
										className="bg-background/60 border-border/50 flex items-center justify-between rounded border px-2 py-1 text-xs"
									>
										<div className="flex flex-col truncate pr-2">
											<span className="text-foreground truncate font-medium">{modelDisplayName}</span>
											{modelInfo.display_name && modelInfo.model && modelInfo.display_name !== modelInfo.model && (
												<span className="text-muted-foreground truncate font-mono text-[10px]">{modelInfo.model}</span>
											)}
										</div>

										<div className="flex shrink-0 items-center gap-2">
											<span
												className={`font-mono text-[11px] font-semibold ${
													isModelLimited ? "text-rose-600" : modelFraction < 0.3 ? "text-amber-600" : "text-emerald-600"
												}`}
											>
												{(modelFraction * 100).toFixed(0)}%
											</span>
											{isModelLimited && (
												<Badge variant="outline" className="border-rose-500/20 bg-rose-500/10 px-1 py-0 text-[10px] text-rose-600">
													Limited
												</Badge>
											)}
										</div>
									</div>
								);
							})}
						</div>
					</div>
				)}

				<div className="flex items-center justify-between pt-1">
					<div className="text-muted-foreground flex items-center gap-1.5 text-xs">
						<Clock className="h-3.5 w-3.5" />
						<span>{fiveHourResetFormatted ? `5h Window Resets at ${fiveHourResetFormatted}` : "Sliding 5h auto-refreshes"}</span>
					</div>
				</div>
			</CardContent>
		</Card>
	);
}

export default function CircuitBreakerView() {
	const [initialized, setInitialized] = useState(false);
	const [refreshError, setRefreshError] = useState<string | null>(null);
	const [confirmResetAll, setConfirmResetAll] = useState(false);

	const { data: allKeysData = [] } = useGetAllKeysQuery();
	const {
		data: statusData,
		isFetching: isStatusFetching,
		error: statusError,
	} = useGetCircuitBreakerStatusQuery(undefined, { skip: !initialized });
	const [refreshUsages, { isLoading: isRefreshing }] = useRefreshCircuitBreakerUsagesMutation();
	const [resetCircuitBreaker, { isLoading: isResetting }] = useResetCircuitBreakerMutation();

	const keyNameLookup = useMemo(() => {
		const map = new Map<string, string>();
		for (const k of allKeysData) {
			map.set(`${k.provider}::${k.key_id}`, k.name);
		}
		return map;
	}, [allKeysData]);

	const runRefresh = useCallback(async () => {
		setRefreshError(null);
		try {
			await refreshUsages().unwrap();
		} catch (err: unknown) {
			setRefreshError(getErrorMessage(err));
		} finally {
			setInitialized(true);
		}
	}, [refreshUsages]);

	useEffect(() => {
		void runRefresh();
	}, [runRefresh]);

	const handleResetEntry = async (entry: TrippedKeyEntry) => {
		try {
			await resetCircuitBreaker({
				key_id: entry.key_id,
				provider: entry.provider,
				model: entry.model === "*" ? undefined : entry.model,
			}).unwrap();
			toast.success("Circuit breaker cooldown cleared");
		} catch (err: unknown) {
			toast.error("Failed to reset cooldown", { description: getErrorMessage(err) });
		}
	};

	const handleResetAll = async () => {
		try {
			await resetCircuitBreaker({ reset_all: true }).unwrap();
			toast.success("All circuit breaker cooldowns cleared");
			setConfirmResetAll(false);
		} catch (err: unknown) {
			toast.error("Failed to reset all cooldowns", { description: getErrorMessage(err) });
		}
	};

	const isBusy = isStatusFetching || isRefreshing;
	const pluginEnabled = statusData?.plugin_enabled ?? true;
	const trippedEntries = statusData?.tripped ?? [];
	const quotaSummaries = useMemo(() => sortQuotaSummaries(statusData?.quota_summaries ?? []), [statusData?.quota_summaries]);
	const probeErrors = statusData?.errors ?? [];
	const combinedError = refreshError || (statusError ? getErrorMessage(statusError) : null);

	return (
		<div className="flex flex-col gap-6 p-6">
			{/* Header Section */}
			<div className="flex flex-col gap-2 md:flex-row md:items-center md:justify-between">
				<div>
					<h1 className="text-2xl font-bold tracking-tight">Circuit Breaker & Quota Monitor</h1>
					<p className="text-muted-foreground text-sm">
						Proactively monitor rate limits, active cooldowns across all providers, and per-account usage quotas.
					</p>
				</div>
				<div className="flex items-center gap-2">
					{pluginEnabled && trippedEntries.length > 0 && (
						<Button
							variant="outline"
							size="sm"
							onClick={() => setConfirmResetAll(true)}
							disabled={isResetting}
							className="text-destructive border-destructive/30 hover:bg-destructive/10 flex items-center gap-2"
						>
							<RotateCcw className="h-4 w-4" />
							Reset All
						</Button>
					)}
					<Button
						variant="outline"
						size="sm"
						onClick={() => void runRefresh()}
						disabled={isBusy}
						className="flex items-center gap-2"
					>
						<RefreshCw className={`h-4 w-4 ${isBusy ? "animate-spin" : ""}`} />
						Refresh Usages
					</Button>
				</div>
			</div>

			{combinedError && (
				<div className="border-destructive/30 bg-destructive/10 text-destructive flex items-start gap-2.5 rounded-lg border p-3 text-sm">
					<AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
					<span>{combinedError}</span>
				</div>
			)}

			{probeErrors.length > 0 && (
				<div className="rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-700 dark:text-amber-400">
					<div className="mb-1 font-semibold">Some usage probes reported errors:</div>
					<ul className="list-disc space-y-0.5 pl-4">
						{probeErrors.map((e) => (
							<li key={`${e.provider}-${e.key_id}`}>
								{e.provider} / {e.key_name || e.key_id}: {e.error}
							</li>
						))}
					</ul>
				</div>
			)}

			{statusData && !pluginEnabled && (
				<Card className="border-amber-500/30 bg-amber-500/5 shadow-sm">
					<CardHeader className="pb-3">
						<CardTitle className="flex items-center gap-2 text-base">
							<ShieldAlert className="h-4 w-4 text-amber-500" />
							Circuit Breaker Plugin Disabled
						</CardTitle>
						<CardDescription>
							The Circuit Breaker plugin is currently disabled or unloaded. Cooldown tracking and resets are inactive, though active quota
							probes remain available via Refresh Usages.
						</CardDescription>
					</CardHeader>
				</Card>
			)}

			{/* Info Banner */}
			<div className="bg-primary/5 border-primary/20 flex items-start gap-3 rounded-lg border p-4">
				<Zap className="text-primary mt-0.5 h-5 w-5 shrink-0" />
				<div className="text-sm">
					<p className="text-foreground font-medium">Multi-Account & Dual-Cause Cooldown Isolation</p>
					<p className="text-muted-foreground mt-0.5">
						Active trips track rate limits (429), quota exhaustion, and credential errors (401) independently across all providers so healthy keys
						keep serving traffic seamlessly.
					</p>
				</div>
			</div>

			{/* Tripped Keys & Cooldowns Table */}
			<Card className="shadow-sm">
				<CardHeader className="flex flex-row items-center justify-between pb-3">
					<div>
						<CardTitle className="flex items-center gap-2 text-base">
							<ShieldAlert className="h-4 w-4 text-blue-500" />
							Tripped Keys & Cooldowns
						</CardTitle>
						<CardDescription>Active cooldown windows across all providers and models</CardDescription>
					</div>
					<Badge
						variant="outline"
						className={
							trippedEntries.length > 0
								? "border-rose-500/20 bg-rose-500/10 text-rose-600"
								: "border-emerald-500/20 bg-emerald-500/10 text-emerald-600"
						}
					>
						{trippedEntries.length > 0 ? `${trippedEntries.length} Tripped` : "All Healthy"}
					</Badge>
				</CardHeader>
				<CardContent>
					{trippedEntries.length === 0 ? (
						<div className="text-muted-foreground flex flex-col items-center justify-center py-6 text-center">
							<CheckCircle2 className="mb-2 h-9 w-9 text-emerald-500/80" />
							<p className="text-foreground text-sm font-medium">No Active Key Cooldowns</p>
							<p className="mt-1 max-w-md text-xs">
								{pluginEnabled
									? "All provider keys and models are healthy in the active rotation pool."
									: "Circuit breaker cooldown tracking is disabled."}
							</p>
						</div>
					) : (
						<div className="rounded-sm border">
							<Table>
								<TableHeader>
									<TableRow>
										<TableHead>Provider / Key</TableHead>
										<TableHead>Model</TableHead>
										<TableHead>Trip Reason</TableHead>
										<TableHead>Remaining Cooldown</TableHead>
										<TableHead>Details</TableHead>
										<TableHead className="text-right">Action</TableHead>
									</TableRow>
								</TableHeader>
								<TableBody>
									{trippedEntries.map((entry) => {
										const resolvedName = entry.key_name || keyNameLookup.get(`${entry.provider}::${entry.key_id}`) || entry.key_id;
										return (
											<TableRow key={`${entry.provider}-${entry.key_id}-${entry.model}`}>
												<TableCell>
													<div className="flex flex-col">
														<span className="text-xs font-semibold capitalize">{entry.provider}</span>
														<span className="text-muted-foreground font-mono text-[11px]" title={entry.key_id}>
															{resolvedName}
														</span>
													</div>
												</TableCell>
												<TableCell className="font-mono text-xs">
													{entry.model === "*" ? "All Models (Key-wide)" : entry.model}
												</TableCell>
												<TableCell>
													<div className="flex flex-wrap items-center gap-1">
														<Badge variant="outline" className={`text-[11px] ${getTripReasonBadgeClass(entry.trip_reason)}`}>
															{formatTripReasonLabel(entry.trip_reason)}
														</Badge>
														{(entry.reasons ?? [])
															.filter((r) => r !== entry.trip_reason)
															.map((r) => (
																<Badge key={r} variant="secondary" className="text-[10px]">
																	{formatTripReasonLabel(r)}
																</Badge>
															))}
													</div>
												</TableCell>
												<TableCell className="font-mono text-xs">{formatCountdown(entry.reset_time)}</TableCell>
												<TableCell className="text-muted-foreground max-w-xs truncate text-xs" title={entry.reason}>
													{entry.reason || "—"}
												</TableCell>
												<TableCell className="text-right">
													<Button
														size="sm"
														variant="outline"
														className="h-7 text-xs"
														disabled={!pluginEnabled || isResetting}
														onClick={() => void handleResetEntry(entry)}
													>
														Reset
													</Button>
												</TableCell>
											</TableRow>
										);
									})}
								</TableBody>
							</Table>
						</div>
					)}
				</CardContent>
			</Card>

			{/* Quota Cards */}
			<div className="grid grid-cols-1 gap-6 md:grid-cols-2">
				{quotaSummaries.length > 0 ? (
					quotaSummaries.map((summary) => (
						<KeyQuotaCard
							key={`${summary.provider}::${summary.key_id}`}
							summary={summary}
							keyName={keyNameLookup.get(`${summary.provider}::${summary.key_id}`)}
						/>
					))
				) : (
					<Card className="shadow-sm md:col-span-2">
						<CardHeader className="pb-3">
							<CardTitle className="flex items-center gap-2 text-base">
								<Sparkles className="h-4 w-4 text-amber-500" />
								{initialized ? "No Quota Summaries Available" : "Loading Quota Summaries..."}
							</CardTitle>
							<CardDescription>
								{initialized
									? "No enabled quota-reporting provider keys returned usage data. Click Refresh Usages after configuring quota-capable keys."
									: "Fetching active quota usage summaries across configured providers..."}
							</CardDescription>
						</CardHeader>
					</Card>
				)}
			</div>

			<AlertDialog open={confirmResetAll} onOpenChange={setConfirmResetAll}>
				<AlertDialogContent>
					<AlertDialogHeader>
						<AlertDialogTitle>Reset All Cooldowns</AlertDialogTitle>
						<AlertDialogDescription>
							Are you sure you want to clear all active circuit breaker cooldowns across all providers and keys?
						</AlertDialogDescription>
					</AlertDialogHeader>
					<AlertDialogFooter>
						<AlertDialogCancel disabled={isResetting}>Cancel</AlertDialogCancel>
						<AlertDialogAction onClick={() => void handleResetAll()} disabled={isResetting} className="bg-destructive hover:bg-destructive/90">
							{isResetting ? "Resetting..." : "Reset All"}
						</AlertDialogAction>
					</AlertDialogFooter>
				</AlertDialogContent>
			</AlertDialog>
		</div>
	);
}
