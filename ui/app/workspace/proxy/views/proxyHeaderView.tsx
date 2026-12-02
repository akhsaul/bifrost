import { ColumnConfigDropdown, type ColumnConfigEntry } from "@/components/table";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DateTimePickerWithRange } from "@/components/ui/datePickerWithRange";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import {
	DropdownMenu,
	DropdownMenuContent,
	DropdownMenuItem,
	DropdownMenuRadioGroup,
	DropdownMenuRadioItem,
	DropdownMenuSeparator,
	DropdownMenuTrigger,
} from "@/components/ui/dropdownMenu";
import { Input } from "@/components/ui/input";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useTimezonePreference } from "@/lib/hooks/useTimezonePreference";
import {
	getErrorMessage,
	useCancelProxyRecalculateCostJobMutation,
	useGetProxyRecalculateCostStatusQuery,
	useLazyGetProxyLogsQuery,
	useLazyGetProxyLogStatsQuery,
	useRecalculateProxyLogCostsMutation,
} from "@/lib/store";
import type { ProxyLog, ProxyLogFilters, ProxyRecalcJobStatus } from "@/lib/types/proxyControl";
import { downloadCSV } from "@/lib/utils/csv";
import { formatLogSearchInput, isLogIdSearch, type LogSearchMode, parseLogSearchInput } from "@/lib/utils/logSearch";
import { formatCompactNumber } from "@/lib/utils/numbers";
import { getRangeForPeriod, TIME_PERIODS } from "@/lib/utils/timeRange";
import { Calculator, Check, ChevronDown, Download, ListTree, MoreVertical, Radio, RefreshCw, Search, Trash2 } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { toast } from "sonner";

const PROXY_RECALC_TOAST_ID = "proxy-logs-recalculate-costs";

function isTerminalRecalcStatus(status: ProxyRecalcJobStatus["status"]): boolean {
	return status === "completed" || status === "failed" || status === "cancelled";
}

function escapeCSVField(value: unknown): string {
	const str = value == null ? "" : String(value);
	if (/[",\n\r]/.test(str)) {
		return `"${str.replace(/"/g, '""')}"`;
	}
	return str;
}

function proxyLogsToCSV(rows: ProxyLog[]): string {
	const headers = [
		"id",
		"timestamp",
		"status",
		"disposition",
		"entry_channel",
		"http_method",
		"target_domain",
		"endpoint_path",
		"status_code",
		"provider",
		"model",
		"latency_ms",
		"prompt_tokens",
		"completion_tokens",
		"total_tokens",
		"cost_usd",
		"bytes_in",
		"bytes_out",
		"matched_rule_name",
		"block_rule_name",
		"error_message",
	];
	const lines = [headers.join(",")];
	for (const r of rows) {
		lines.push(
			[
				r.id,
				r.timestamp,
				r.status,
				r.disposition,
				r.entry_channel,
				r.http_method,
				r.target_domain,
				r.endpoint_path,
				r.status_code,
				r.provider ?? "",
				r.model ?? "",
				r.latency ?? "",
				r.prompt_tokens ?? r.token_usage?.prompt_tokens ?? "",
				r.completion_tokens ?? r.token_usage?.completion_tokens ?? "",
				r.total_tokens ?? r.token_usage?.total_tokens ?? "",
				r.cost ?? "",
				r.bytes_in,
				r.bytes_out,
				r.matched_rule_name ?? "",
				r.block_rule_name ?? "",
				r.error_message ?? "",
			]
				.map(escapeCSVField)
				.join(","),
		);
	}
	return lines.join("\n");
}

interface ProxyHeaderViewProps {
	filters: ProxyLogFilters;
	onFiltersChange: (filters: ProxyLogFilters) => void;
	onRefresh: () => void;
	loading?: boolean;
	polling: boolean;
	onPollToggle: (enabled: boolean) => void;
	grouped: boolean;
	onGroupedToggle: (enabled: boolean) => void;
	period: string;
	onPeriodChange: (period?: string, from?: Date, to?: Date) => void;
	totalLogs: number;
	currentPageLogs?: ProxyLog[];
	selectedIds?: string[];
	onBulkDelete?: () => void;
	sortBy?: "timestamp" | "latency" | "tokens" | "cost";
	order?: "asc" | "desc";
	columnEntries?: ColumnConfigEntry[];
	columnLabels?: Record<string, string>;
	onToggleColumnVisibility?: (id: string) => void;
	onResetColumns?: () => void;
}

export function ProxyHeaderView({
	filters,
	onFiltersChange,
	onRefresh,
	loading = false,
	polling,
	onPollToggle,
	grouped,
	onGroupedToggle,
	period,
	onPeriodChange,
	totalLogs,
	currentPageLogs = [],
	selectedIds = [],
	onBulkDelete,
	sortBy = "timestamp",
	order = "desc",
	columnEntries,
	columnLabels,
	onToggleColumnVisibility,
	onResetColumns,
}: ProxyHeaderViewProps) {
	const [timezone, setTimezone] = useTimezonePreference();
	const [searchMode, setSearchMode] = useState<LogSearchMode>("auto");
	const searchModeRef = useRef<LogSearchMode>(searchMode);
	useEffect(() => {
		searchModeRef.current = searchMode;
	}, [searchMode]);

	const [localSearch, setLocalSearch] = useState(() => formatLogSearchInput(filters));
	const searchTimeoutRef = useRef<NodeJS.Timeout | undefined>(undefined);
	const filtersRef = useRef(filters);
	useEffect(() => {
		filtersRef.current = filters;
	}, [filters]);

	const { content_search: contentSearchFilter, request_id: requestIDFilter } = filters;
	useEffect(() => {
		setLocalSearch(
			formatLogSearchInput({ content_search: contentSearchFilter, request_id: requestIDFilter }, searchModeRef.current),
		);
	}, [contentSearchFilter, requestIDFilter]);

	useEffect(() => {
		return () => {
			if (searchTimeoutRef.current) clearTimeout(searchTimeoutRef.current);
		};
	}, []);

	const [startTime, setStartTime] = useState<Date | undefined>(filters.start_time ? new Date(filters.start_time) : undefined);
	const [endTime, setEndTime] = useState<Date | undefined>(filters.end_time ? new Date(filters.end_time) : undefined);
	useEffect(() => {
		setStartTime(filters.start_time ? new Date(filters.start_time) : undefined);
		setEndTime(filters.end_time ? new Date(filters.end_time) : undefined);
	}, [filters.start_time, filters.end_time]);

	const handleSearchChange = useCallback(
		(value: string, mode: LogSearchMode) => {
			setLocalSearch(value);
			if (searchTimeoutRef.current) clearTimeout(searchTimeoutRef.current);
			const { request_id = "", content_search = "" } = parseLogSearchInput(value, mode);
			searchTimeoutRef.current = setTimeout(
				() => {
					onFiltersChange({
						...filtersRef.current,
						request_id: request_id || undefined,
						content_search: content_search || undefined,
						search: undefined,
					});
				},
				request_id ? 0 : 400,
			);
		},
		[onFiltersChange],
	);

	const handleSearchModeChange = useCallback(
		(mode: LogSearchMode) => {
			setSearchMode(mode);
			handleSearchChange(localSearch, mode);
		},
		[handleSearchChange, localSearch],
	);

	const isIdSearch = searchMode === "auto" && isLogIdSearch(localSearch);

	// Recalculate cost workflow
	const [recalcDialogOpen, setRecalcDialogOpen] = useState(false);
	const [recalcMode, setRecalcMode] = useState<"missing" | "all">("missing");
	const [activeRecalcJobId, setActiveRecalcJobId] = useState<string | null>(null);
	const activeRecalcJobIdRef = useRef<string | null>(null);
	useEffect(() => {
		activeRecalcJobIdRef.current = activeRecalcJobId;
	}, [activeRecalcJobId]);

	const [triggerMissingStats, { data: missingStats, isFetching: isCheckingMissing }] = useLazyGetProxyLogStatsQuery();
	const [startRecalcCost] = useRecalculateProxyLogCostsMutation();
	const [cancelRecalcJob] = useCancelProxyRecalculateCostJobMutation();
	const { data: recalcJobStatus } = useGetProxyRecalculateCostStatusQuery(
		activeRecalcJobId ? { id: activeRecalcJobId } : undefined,
		{ pollingInterval: 2000, skip: !activeRecalcJobId },
	);

	useEffect(() => {
		if (!activeRecalcJobId || !recalcJobStatus) return;
		if (recalcJobStatus.id && recalcJobStatus.id !== activeRecalcJobId) return;
		if (isTerminalRecalcStatus(recalcJobStatus.status)) {
			setActiveRecalcJobId(null);
			if (recalcJobStatus.status === "completed") {
				toast.success(`Cost recalculation finished (${recalcJobStatus.updated} updated, ${recalcJobStatus.skipped} skipped).`, {
					id: PROXY_RECALC_TOAST_ID,
				});
				onRefresh();
			} else if (recalcJobStatus.status === "cancelled") {
				toast.info(`Cost recalculation cancelled (${recalcJobStatus.updated} updated before stop).`, {
					id: PROXY_RECALC_TOAST_ID,
				});
				onRefresh();
			} else {
				toast.error(recalcJobStatus.last_error || "Cost recalculation failed.", { id: PROXY_RECALC_TOAST_ID });
			}
			return;
		}
		toast.loading(
			`Recalculating costs: ${recalcJobStatus.processed}/${recalcJobStatus.total || "?"} processed...`,
			{
				id: PROXY_RECALC_TOAST_ID,
				action: {
					label: "Cancel",
					onClick: () => {
						const jobId = activeRecalcJobIdRef.current;
						if (jobId) void cancelRecalcJob({ id: jobId });
					},
				},
			},
		);
	}, [activeRecalcJobId, recalcJobStatus, cancelRecalcJob, onRefresh]);

	const handleOpenRecalcDialog = () => {
		setRecalcMode("missing");
		setRecalcDialogOpen(true);
		triggerMissingStats({ ...filters, missing_cost_only: true }, false);
	};

	const handleConfirmRecalc = async () => {
		setRecalcDialogOpen(false);
		toast.loading("Starting proxy cost recalculation...", { id: PROXY_RECALC_TOAST_ID });
		try {
			const res = await startRecalcCost({
				filters: recalcMode === "missing" ? { ...filters, missing_cost_only: true } : filters,
			}).unwrap();
			const maybeJob = res as unknown as ProxyRecalcJobStatus;
			if (maybeJob.id) {
				setActiveRecalcJobId(maybeJob.id);
			} else {
				toast.success(
					`Updated ${res.updated} proxy log(s) (${res.skipped} skipped).`,
					{ id: PROXY_RECALC_TOAST_ID },
				);
				onRefresh();
			}
		} catch (err) {
			toast.error(getErrorMessage(err), { id: PROXY_RECALC_TOAST_ID });
		}
	};

	// CSV Export workflow
	const [isExporting, setIsExporting] = useState(false);
	const [triggerGetProxyLogs] = useLazyGetProxyLogsQuery();

	const handleExportCSV = async (scope: "page" | "all") => {
		if (scope === "page") {
			if (currentPageLogs.length === 0) {
				toast.info("No proxy logs on the current page to export.");
				return;
			}
			downloadCSV(proxyLogsToCSV(currentPageLogs), `proxy-logs-page-${Date.now()}.csv`);
			toast.success(`Exported ${currentPageLogs.length} proxy log(s).`);
			return;
		}
		setIsExporting(true);
		try {
			const collected: ProxyLog[] = [];
			const pageSize = 500;
			let offset = 0;
			const maxRows = 10000;
			while (collected.length < maxRows) {
				const resp = await triggerGetProxyLogs(
					{
						filters,
						pagination: { limit: pageSize, offset, sort_by: sortBy, order },
					},
					false,
				).unwrap();
				collected.push(...resp.logs);
				if (resp.logs.length < pageSize || collected.length >= (resp.pagination.total_count ?? collected.length)) {
					break;
				}
				offset += pageSize;
			}
			if (collected.length === 0) {
				toast.info("No matching proxy logs to export.");
				return;
			}
			downloadCSV(proxyLogsToCSV(collected.slice(0, maxRows)), `proxy-logs-${Date.now()}.csv`);
			toast.success(`Exported ${collected.length} proxy log(s).`);
		} catch (err) {
			toast.error(getErrorMessage(err));
		} finally {
			setIsExporting(false);
		}
	};

	const missingCount = missingStats?.total_requests;

	return (
		<div className="@container/proxy-header flex flex-col gap-2">
			<div className="flex grow flex-wrap items-center justify-start gap-2 @4xl/proxy-header:flex-nowrap @4xl/proxy-header:justify-between">
				<Button
					data-testid="proxy-refresh-btn"
					variant="outline"
					size="sm"
					className="h-7.5 flex-1 disabled:opacity-100 @4xl/proxy-header:flex-none"
					onClick={onRefresh}
					disabled={loading}
				>
					<RefreshCw className={`h-4 w-4 ${loading ? "animate-spin" : ""}`} />
					Refresh
				</Button>

				<Button
					data-testid="proxy-live-btn"
					variant={polling ? "default" : "outline"}
					size="sm"
					className="h-7.5 flex-1 @4xl/proxy-header:flex-none"
					onClick={() => onPollToggle(!polling)}
				>
					<Radio className={`h-4 w-4 ${polling ? "animate-pulse" : ""}`} />
					Live
				</Button>

				<Tooltip>
					<TooltipTrigger asChild>
						<Button
							data-testid="proxy-group-chains-btn"
							variant={grouped ? "default" : "outline"}
							size="sm"
							className="h-7.5 flex-1 @4xl/proxy-header:flex-none"
							onClick={() => onGroupedToggle(!grouped)}
						>
							<ListTree className="h-4 w-4" />
							Grouped
						</Button>
					</TooltipTrigger>
					<TooltipContent sideOffset={6} className="max-w-64">
						Group fallback retries into their root request row and expand attempts inline.
					</TooltipContent>
				</Tooltip>

				<div className="border-input flex h-7.5 min-w-[12rem] flex-1 basis-full items-center overflow-hidden rounded-sm border @4xl/proxy-header:basis-auto">
					<Search className="text-muted-foreground mr-2 ml-2 size-4 shrink-0" />
					<Input
						type="text"
						data-testid="proxy-search-input"
						className="!h-7 rounded-none border-none bg-transparent shadow-none outline-none focus-visible:ring-0"
						placeholder={
							searchMode === "request_id"
								? "Exact request ID..."
								: searchMode === "content"
									? "Search content, model, path, domain..."
									: "Search path, domain, content, or paste request ID..."
						}
						value={localSearch}
						onChange={(e) => handleSearchChange(e.target.value, searchMode)}
					/>
					{isIdSearch && (
						<Badge variant="secondary" className="mr-2 shrink-0 px-1.5 py-0 text-[10px]" data-testid="proxy-search-id-badge">
							ID
						</Badge>
					)}
					<DropdownMenu>
						<DropdownMenuTrigger asChild>
							<Button
								variant="ghost"
								size="sm"
								className="text-muted-foreground h-7 shrink-0 rounded-none text-xs"
								data-testid="proxy-search-mode-trigger"
							>
								{searchMode === "request_id" ? "Request ID" : searchMode === "content" ? "Content" : "Auto"}
								<ChevronDown className="size-3" />
							</Button>
						</DropdownMenuTrigger>
						<DropdownMenuContent align="end" className="w-44">
							<DropdownMenuRadioGroup value={searchMode} onValueChange={(v) => handleSearchModeChange(v as LogSearchMode)}>
								<DropdownMenuRadioItem value="auto" className="text-xs" data-testid="proxy-search-mode-auto">
									Auto (smart detect)
								</DropdownMenuRadioItem>
								<DropdownMenuRadioItem value="content" className="text-xs" data-testid="proxy-search-mode-content">
									Content &amp; endpoint
								</DropdownMenuRadioItem>
								<DropdownMenuRadioItem value="request_id" className="text-xs" data-testid="proxy-search-mode-request-id">
									Exact Request ID
								</DropdownMenuRadioItem>
							</DropdownMenuRadioGroup>
						</DropdownMenuContent>
					</DropdownMenu>
				</div>

				<DateTimePickerWithRange
					className="flex-1 @4xl/proxy-header:flex-none"
					buttonClassName="w-full @4xl/proxy-header:w-auto"
					triggerTestId="proxy-filter-date-range"
					dateTime={{ from: startTime, to: endTime }}
					predefinedPeriod={period || undefined}
					showTimezone
					timezone={timezone}
					onTimezoneChange={setTimezone}
					onDateTimeUpdate={(p) => {
						setStartTime(p.from);
						setEndTime(p.to);
						onPeriodChange(undefined, p.from, p.to);
					}}
					preDefinedPeriods={TIME_PERIODS}
					onPredefinedPeriodChange={(periodValue) => {
						if (!periodValue) return;
						const { from, to } = getRangeForPeriod(periodValue);
						setStartTime(from);
						setEndTime(to);
						onPeriodChange(periodValue, from, to);
					}}
				/>

				{columnEntries && columnLabels && onToggleColumnVisibility && onResetColumns && (
					<ColumnConfigDropdown
						entries={columnEntries}
						labels={columnLabels}
						onToggleVisibility={onToggleColumnVisibility}
						onReset={onResetColumns}
					/>
				)}

				{selectedIds.length > 0 && onBulkDelete && (
					<Button
						variant="destructive"
						size="sm"
						className="h-7.5"
						onClick={onBulkDelete}
						data-testid="proxy-bulk-delete-btn"
					>
						<Trash2 className="mr-1 h-3.5 w-3.5" />
						Delete ({selectedIds.length})
					</Button>
				)}

				<DropdownMenu>
					<DropdownMenuTrigger asChild>
						<Button
							variant="outline"
							size="sm"
							className="h-7.5 w-7.5"
							aria-label="More actions"
							data-testid="proxy-more-actions-btn"
						>
							<MoreVertical className="h-4 w-4" />
						</Button>
					</DropdownMenuTrigger>
					<DropdownMenuContent align="end" className="w-60">
						<DropdownMenuItem
							className="cursor-pointer"
							disabled={isExporting}
							onSelect={() => void handleExportCSV("page")}
							data-testid="proxy-export-page-btn"
						>
							<Download className="mr-2 h-4 w-4" />
							Export current page (CSV)
						</DropdownMenuItem>
						<DropdownMenuItem
							className="cursor-pointer"
							disabled={isExporting || totalLogs === 0}
							onSelect={() => void handleExportCSV("all")}
							data-testid="proxy-export-all-btn"
						>
							<Download className="mr-2 h-4 w-4" />
							Export filtered logs (CSV)
						</DropdownMenuItem>
						<DropdownMenuSeparator />
						<DropdownMenuItem
							className="cursor-pointer"
							disabled={!!activeRecalcJobId}
							onSelect={handleOpenRecalcDialog}
							data-testid="proxy-recalculate-costs-btn"
						>
							<Calculator className="mr-2 h-4 w-4" />
							Recalculate Costs
						</DropdownMenuItem>
					</DropdownMenuContent>
				</DropdownMenu>
			</div>

			<Dialog open={recalcDialogOpen} onOpenChange={setRecalcDialogOpen}>
				<DialogContent className="sm:max-w-[460px]">
					<DialogHeader>
						<DialogTitle>Recalculate Proxy Log Costs</DialogTitle>
						<DialogDescription>
							Recompute costs for matching Antigravity proxy logs using current model pricing catalog rates.
						</DialogDescription>
					</DialogHeader>
					<div className="flex flex-col gap-2">
						<button
							type="button"
							onClick={() => {
								setRecalcMode("missing");
								triggerMissingStats({ ...filters, missing_cost_only: true }, false);
							}}
							className={`flex items-start justify-between rounded-md border p-3 text-left text-sm ${
								recalcMode === "missing" ? "border-primary bg-primary/5" : "border-border"
							}`}
						>
							<div>
								<div className="font-medium">Missing cost only</div>
								<div className="text-muted-foreground text-xs">
									{isCheckingMissing
										? "Checking..."
										: missingCount !== undefined
											? `${formatCompactNumber(missingCount)} matching log(s) missing cost`
											: "Only recalculate rows with zero/null cost"}
								</div>
							</div>
							{recalcMode === "missing" && <Check className="text-primary mt-0.5 h-4 w-4" />}
						</button>
						<button
							type="button"
							onClick={() => setRecalcMode("all")}
							className={`flex items-start justify-between rounded-md border p-3 text-left text-sm ${
								recalcMode === "all" ? "border-primary bg-primary/5" : "border-border"
							}`}
						>
							<div>
								<div className="font-medium">All matching logs</div>
								<div className="text-muted-foreground text-xs">
									{formatCompactNumber(totalLogs)} total matching log(s) in current window
								</div>
							</div>
							{recalcMode === "all" && <Check className="text-primary mt-0.5 h-4 w-4" />}
						</button>
					</div>
					<DialogFooter>
						<Button variant="outline" onClick={() => setRecalcDialogOpen(false)}>
							Cancel
						</Button>
						<Button
							onClick={() => void handleConfirmRecalc()}
							disabled={recalcMode === "missing" ? missingCount === 0 : totalLogs === 0}
							data-testid="confirm-proxy-recalc-btn"
						>
							Recalculate
						</Button>
					</DialogFooter>
				</DialogContent>
			</Dialog>
		</div>
	);
}
