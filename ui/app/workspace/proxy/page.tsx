import { ProxyFilterSidebar } from "@/components/filters/proxyFilterSidebar";
import { useColumnConfig } from "@/components/table";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useWebSocket } from "@/hooks/useWebSocket";
import { useTablePageSizePreference } from "@/lib/hooks/useTablePageSizePreference";
import {
	getErrorMessage,
	useDeleteProxyLogsMutation,
	useGetProxyCAInfoQuery,
	useGetProxyLogsCostHistogramQuery,
	useGetProxyLogsHistogramQuery,
	useGetProxyLogsLatencyHistogramQuery,
	useGetProxyLogsQuery,
	useGetProxyLogsTokenHistogramQuery,
	useGetProxyLogStatsQuery,
	useLazyGetProxyLogsQuery,
} from "@/lib/store";
import type { ProxyBlockAction, ProxyLog, ProxyLogFilters, ProxyLogPagination } from "@/lib/types/proxyControl";
import { getRangeForPeriod } from "@/lib/utils/timeRange";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import { Check, Copy, Info, ShieldCheck } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { toast } from "sonner";
import { ProxyBlockRuleSheet } from "./views/proxyBlockRuleSheet";
import { ProxyBlockRulesView } from "./views/proxyBlockRulesView";
import { ProxyHeaderView } from "./views/proxyHeaderView";
import { ProxyLogDetailSheet } from "./views/proxyLogDetailSheet";
import { ProxyMetricStrip } from "./views/proxyMetricStrip";
import { PROXY_TABLE_COLUMN_IDS, PROXY_TABLE_COLUMN_LABELS, ProxyTrafficTable } from "./views/proxyTrafficTable";
import { ProxyVolumeChart } from "./views/proxyVolumeChart";

type BlockPreset = {
	name?: string;
	target_domain?: string;
	endpoint_path?: string;
	http_method?: string;
	action?: ProxyBlockAction;
};

export default function ProxyDashboardPage() {
	const hasLogsDelete = useRbac(RbacResource.Logs, RbacOperation.Delete);
	const hasRoutingCreate = useRbac(RbacResource.RoutingRules, RbacOperation.Create);
	const hasRoutingUpdate = useRbac(RbacResource.RoutingRules, RbacOperation.Update);
	const hasRoutingDelete = useRbac(RbacResource.RoutingRules, RbacOperation.Delete);

	const [activeTab, setActiveTab] = useState<"logs" | "block-rules">("logs");
	const [period, setPeriod] = useState<string>("24h");
	const [polling, setPolling] = useState<boolean>(true);
	const [grouped, setGrouped] = useState<boolean>(false);
	const [isChartOpen, setIsChartOpen] = useState<boolean>(true);
	const [isZoomed, setIsZoomed] = useState<boolean>(false);

	const [filters, setFilters] = useState<ProxyLogFilters>(() => {
		const { from, to } = getRangeForPeriod("24h");
		return {
			proxy_scope: "antigravity",
			period: "24h",
			start_time: from.toISOString(),
			end_time: to.toISOString(),
		};
	});

	const [pageSizePref] = useTablePageSizePreference("bifrost.proxyLogs.pageSize");
	const [pagination, setPagination] = useState<ProxyLogPagination>({
		limit: pageSizePref || 25,
		offset: 0,
		sort_by: "timestamp",
		order: "desc",
	});

	const {
		entries: columnEntries,
		columnOrder,
		columnVisibility,
		columnPinning,
		toggleVisibility: onToggleColumnVisibility,
		togglePin: onTogglePin,
		reorder: onReorderColumns,
		reset: onResetColumns,
	} = useColumnConfig({
		columnIds: [...PROXY_TABLE_COLUMN_IDS],
		paramName: "proxy_cols",
		fixedColumns: { left: ["select", "expand"], right: ["actions"] },
		storageKey: "bifrost.proxyLogs.columns",
	});

	const queryFilters: ProxyLogFilters = useMemo(
		() => ({
			...filters,
			roots_only: grouped ? true : filters.roots_only,
		}),
		[filters, grouped],
	);

	const queryPollingOpts = polling ? { pollingInterval: 10000, skipPollingIfUnfocused: true } : undefined;

	const {
		data: logsData,
		isFetching: isFetchingLogs,
		refetch: refetchLogs,
	} = useGetProxyLogsQuery({ filters: queryFilters, pagination }, queryPollingOpts);

	const {
		data: statsData,
		isFetching: isFetchingStats,
		error: statsError,
		refetch: refetchStats,
	} = useGetProxyLogStatsQuery(queryFilters, queryPollingOpts);

	const { data: volumeHistogram, refetch: refetchVolume } = useGetProxyLogsHistogramQuery(queryFilters, queryPollingOpts);
	const { data: tokenHistogram, refetch: refetchTokens } = useGetProxyLogsTokenHistogramQuery(queryFilters, queryPollingOpts);
	const { data: costHistogram, refetch: refetchCost } = useGetProxyLogsCostHistogramQuery(
		{ filters: queryFilters },
		queryPollingOpts,
	);
	const { data: latencyHistogram, refetch: refetchLatency } = useGetProxyLogsLatencyHistogramQuery(
		queryFilters,
		queryPollingOpts,
	);
	const { data: caInfo } = useGetProxyCAInfoQuery();

	const [deleteProxyLogs] = useDeleteProxyLogsMutation();
	const [triggerChainQuery] = useLazyGetProxyLogsQuery();

	const [selectedLog, setSelectedLog] = useState<ProxyLog | null>(null);
	const [detailOpen, setDetailOpen] = useState(false);
	const [openLogId, setOpenLogId] = useState<string | null>(null);
	const [blockSheetOpen, setBlockSheetOpen] = useState(false);
	const [blockPreset, setBlockPreset] = useState<BlockPreset | null>(null);

	const [selectedIds, setSelectedIds] = useState<string[]>([]);
	const [expandedChainIds, setExpandedChainIds] = useState<Set<string>>(() => new Set());
	const [loadingChainIds, setLoadingChainIds] = useState<Set<string>>(() => new Set());
	const [chainChildrenMap, setChainChildrenMap] = useState<Record<string, ProxyLog[]>>({});

	const refreshAll = useCallback(() => {
		void refetchLogs();
		void refetchStats();
		void refetchVolume();
		void refetchTokens();
		void refetchCost();
		void refetchLatency();
	}, [refetchLogs, refetchStats, refetchVolume, refetchTokens, refetchCost, refetchLatency]);

	const { subscribe } = useWebSocket();
	useEffect(() => {
		const unsubscribe = subscribe("proxy_log", () => {
			if (polling) {
				refreshAll();
			}
		});
		return unsubscribe;
	}, [subscribe, polling, refreshAll]);

	const handleFiltersChange = useCallback((next: ProxyLogFilters) => {
		setFilters(next);
		setPagination((prev) => ({ ...prev, offset: 0 }));
		setExpandedChainIds(new Set());
		setChainChildrenMap({});
	}, []);

	const handlePeriodChange = useCallback((nextPeriod?: string, from?: Date, to?: Date) => {
		setIsZoomed(false);
		if (nextPeriod) {
			const range = getRangeForPeriod(nextPeriod);
			setPeriod(nextPeriod);
			setPolling(true);
			setFilters((prev) => ({
				...prev,
				period: nextPeriod,
				start_time: (from ?? range.from).toISOString(),
				end_time: (to ?? range.to).toISOString(),
			}));
		} else if (from && to) {
			setPeriod("");
			setPolling(false);
			setFilters((prev) => ({
				...prev,
				period: undefined,
				start_time: from.toISOString(),
				end_time: to.toISOString(),
			}));
		}
		setPagination((prev) => ({ ...prev, offset: 0 }));
	}, []);

	const handleTimeRangeZoom = useCallback((startSec: number, endSec: number) => {
		setIsZoomed(true);
		setPeriod("");
		setPolling(false);
		setFilters((prev) => ({
			...prev,
			period: undefined,
			start_time: new Date(startSec * 1000).toISOString(),
			end_time: new Date(endSec * 1000).toISOString(),
		}));
		setPagination((prev) => ({ ...prev, offset: 0 }));
	}, []);

	const handleResetZoom = useCallback(() => {
		handlePeriodChange("24h");
	}, [handlePeriodChange]);

	const handleToggleChain = useCallback(
		async (rootLog: ProxyLog) => {
			if (expandedChainIds.has(rootLog.id)) {
				setExpandedChainIds((prev) => {
					const next = new Set(prev);
					next.delete(rootLog.id);
					return next;
				});
				return;
			}
			setExpandedChainIds((prev) => new Set(prev).add(rootLog.id));
			if (chainChildrenMap[rootLog.id]) return;

			setLoadingChainIds((prev) => new Set(prev).add(rootLog.id));
			try {
				const resp = await triggerChainQuery(
					{
						filters: { proxy_scope: "antigravity", parent_request_id: rootLog.id },
						pagination: { limit: 100, offset: 0, sort_by: "timestamp", order: "asc" },
					},
					false,
				).unwrap();
				const children = (resp.logs ?? []).filter((c) => c.id !== rootLog.id);
				setChainChildrenMap((prev) => ({ ...prev, [rootLog.id]: children }));
			} catch (err) {
				toast.error(getErrorMessage(err));
			} finally {
				setLoadingChainIds((prev) => {
					const next = new Set(prev);
					next.delete(rootLog.id);
					return next;
				});
			}
		},
		[expandedChainIds, chainChildrenMap, triggerChainQuery],
	);

	const handleDeleteLog = useCallback(
		async (id: string) => {
			try {
				await deleteProxyLogs([id]).unwrap();
				setSelectedIds((prev) => prev.filter((x) => x !== id));
				if (selectedLog?.id === id) {
					setDetailOpen(false);
					setSelectedLog(null);
				}
				toast.success("Proxy log deleted.");
				refreshAll();
			} catch (err) {
				toast.error(getErrorMessage(err));
			}
		},
		[deleteProxyLogs, selectedLog, refreshAll],
	);

	const handleBulkDelete = useCallback(async () => {
		if (selectedIds.length === 0) return;
		try {
			await deleteProxyLogs(selectedIds).unwrap();
			toast.success(`Deleted ${selectedIds.length} proxy log(s).`);
			setSelectedIds([]);
			refreshAll();
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	}, [deleteProxyLogs, selectedIds, refreshAll]);

	const handleQuickBlock = useCallback((log: ProxyLog) => {
		setBlockPreset({
			name: `Block ${log.target_domain}${log.endpoint_path ? ` ${log.endpoint_path}` : ""}`,
			target_domain: log.target_domain,
			endpoint_path: log.endpoint_path,
			http_method: log.http_method,
			action: log.entry_channel === "forward_proxy" && log.http_method === "CONNECT" ? "refuse_tunnel" : "block_403",
		});
		setBlockSheetOpen(true);
	}, []);

	const startUnix = filters.start_time ? Math.floor(new Date(filters.start_time).getTime() / 1000) : Math.floor(Date.now() / 1000) - 86400;
	const endUnix = filters.end_time ? Math.floor(new Date(filters.end_time).getTime() / 1000) : Math.floor(Date.now() / 1000);

	const logs = logsData?.logs ?? [];
	const totalCount = logsData?.pagination?.total_count ?? statsData?.total_requests ?? logs.length;

	const [copiedEnv, setCopiedEnv] = useState(false);

	const handleCopyEnv = useCallback(async () => {
		const proxyUrl = typeof window !== "undefined" ? window.location.origin : "http://127.0.0.1:8080";
		const lines = [`export HTTP_PROXY="${proxyUrl}"`, `export HTTPS_PROXY="${proxyUrl}"`];
		if (caInfo?.ca_cert_path) {
			lines.push(
				`export NODE_EXTRA_CA_CERTS="${caInfo.ca_cert_path}"`,
				`export SSL_CERT_FILE="${caInfo.ca_cert_path}"`,
				`export REQUESTS_CA_BUNDLE="${caInfo.ca_cert_path}"`,
			);
		}
		try {
			await navigator.clipboard.writeText(lines.join("\n"));
			setCopiedEnv(true);
			toast.success("Proxy environment variables copied to clipboard");
			setTimeout(() => setCopiedEnv(false), 2000);
		} catch {
			toast.error("Failed to copy environment variables");
		}
	}, [caInfo?.ca_cert_path]);

	const effectiveDetailLog = openLogId ? ({ ...(selectedLog ?? logs[0]), id: openLogId } as ProxyLog) : selectedLog;

	return (
		<div className="flex h-full min-h-0 flex-col gap-3 p-4">
			<Tabs value={activeTab} onValueChange={(v) => setActiveTab(v as "logs" | "block-rules")} className="flex min-h-0 flex-1 flex-col gap-3">
				<div className="flex flex-wrap items-center justify-between gap-3">
					<div className="flex items-center gap-3">
						<div className="flex items-center gap-1.5">
							<h1 className="text-base font-semibold tracking-tight">Proxy Dashboard</h1>
							<Tooltip>
								<TooltipTrigger asChild>
									<button
										type="button"
										aria-label="About Proxy Dashboard"
										className="text-muted-foreground hover:text-foreground inline-flex items-center rounded-sm p-0.5 transition-colors"
									>
										<Info className="h-3.5 w-3.5" />
									</button>
								</TooltipTrigger>
								<TooltipContent side="bottom" className="max-w-xs text-xs">
									Monitor and filter isolated Antigravity proxy traffic, fallback chains, cost metrics, and blocklist rules.
								</TooltipContent>
							</Tooltip>
						</div>

						<TabsList className="h-8 w-fit">
							<TabsTrigger value="logs" data-testid="proxy-tab-logs" className="text-xs">
								Traffic Logs
							</TabsTrigger>
							<TabsTrigger value="block-rules" data-testid="proxy-tab-block-rules" className="text-xs">
								Blocklist Rules
							</TabsTrigger>
						</TabsList>
					</div>

					{caInfo?.enabled && (
						<div className="flex items-center gap-1.5">
							<Tooltip>
								<TooltipTrigger asChild>
									<Badge
										variant="outline"
										data-testid="proxy-ca-banner"
										className="text-muted-foreground inline-flex cursor-default items-center gap-1.5 px-2 py-0.5 text-xs font-normal"
									>
										<ShieldCheck className="h-3.5 w-3.5 text-emerald-500" />
										MITM CA Ready
									</Badge>
								</TooltipTrigger>
								<TooltipContent side="bottom" className="max-w-sm text-xs">
									Forward Proxy MITM CA Ready — HTTPS CONNECT inspection is active
									{caInfo.ca_cert_path ? ` (CA cert: ${caInfo.ca_cert_path})` : ""}.
								</TooltipContent>
							</Tooltip>
							<Button
								type="button"
								variant="outline"
								size="sm"
								onClick={handleCopyEnv}
								data-testid="proxy-copy-env-btn"
								className="h-6 gap-1 px-2 text-xs"
							>
								{copiedEnv ? <Check className="h-3 w-3 text-emerald-500" /> : <Copy className="h-3 w-3" />}
								Copy Env
							</Button>
						</div>
					)}
				</div>

				<TabsContent value="logs" className="mt-0 flex min-h-0 flex-1 gap-4">
					<ProxyFilterSidebar filters={filters} onFiltersChange={handleFiltersChange} />

					<div className="flex min-w-0 flex-1 flex-col gap-3 overflow-y-auto">
						<ProxyHeaderView
							filters={filters}
							onFiltersChange={handleFiltersChange}
							onRefresh={refreshAll}
							loading={isFetchingLogs || isFetchingStats}
							polling={polling}
							onPollToggle={setPolling}
							grouped={grouped}
							onGroupedToggle={(next) => {
								setGrouped(next);
								setPagination((prev) => ({ ...prev, offset: 0 }));
							}}
							period={period}
							onPeriodChange={handlePeriodChange}
							totalLogs={totalCount}
							currentPageLogs={logs}
							selectedIds={hasLogsDelete ? selectedIds : []}
							onBulkDelete={hasLogsDelete ? handleBulkDelete : undefined}
							sortBy={pagination.sort_by}
							order={pagination.order}
							columnEntries={columnEntries}
							columnLabels={PROXY_TABLE_COLUMN_LABELS}
							onToggleColumnVisibility={onToggleColumnVisibility}
							onResetColumns={onResetColumns}
						/>

						<ProxyMetricStrip
							stats={statsData}
							histogram={volumeHistogram}
							tokenHistogram={tokenHistogram}
							costHistogram={costHistogram}
							latencyHistogram={latencyHistogram}
							loading={isFetchingStats && !statsData}
							error={statsError}
						/>

						<ProxyVolumeChart
							histogram={volumeHistogram ?? null}
							costHistogram={costHistogram ?? null}
							latencyHistogram={latencyHistogram ?? null}
							loading={isFetchingStats && !volumeHistogram}
							startTime={startUnix}
							endTime={endUnix}
							period={period}
							isZoomed={isZoomed}
							onTimeRangeChange={handleTimeRangeZoom}
							onResetZoom={handleResetZoom}
							isOpen={isChartOpen}
							onOpenChange={setIsChartOpen}
						/>

						<ProxyTrafficTable
							logs={logs}
							totalCount={totalCount}
							pagination={pagination}
							onPaginationChange={setPagination}
							onSelectLog={(row) => {
								setOpenLogId(null);
								setSelectedLog(row);
								setDetailOpen(true);
							}}
							onDeleteLog={hasLogsDelete ? handleDeleteLog : undefined}
							loading={isFetchingLogs}
							grouped={grouped}
							expandedChainIds={expandedChainIds}
							loadingChainIds={loadingChainIds}
							chainChildrenMap={chainChildrenMap}
							onToggleChain={handleToggleChain}
							selectedIds={hasLogsDelete ? selectedIds : undefined}
							onSelectionChange={hasLogsDelete ? setSelectedIds : undefined}
							columnEntries={columnEntries}
							columnOrder={columnOrder}
							columnVisibility={columnVisibility}
							columnPinning={columnPinning}
							onToggleColumnVisibility={onToggleColumnVisibility}
							onTogglePin={onTogglePin}
							onReorderColumns={onReorderColumns}
						/>
					</div>
				</TabsContent>

				<TabsContent value="block-rules" className="mt-0 flex-1">
					<ProxyBlockRulesView
						canCreate={hasRoutingCreate}
						canUpdate={hasRoutingUpdate}
						canDelete={hasRoutingDelete}
					/>
				</TabsContent>
			</Tabs>

			<ProxyLogDetailSheet
				log={effectiveDetailLog}
				open={detailOpen}
				onOpenChange={(next) => {
					setDetailOpen(next);
					if (!next) setOpenLogId(null);
				}}
				onQuickBlock={hasRoutingCreate ? handleQuickBlock : undefined}
				onDelete={hasLogsDelete ? (item) => void handleDeleteLog(item.id) : undefined}
				onFilterByParentRequestId={(parentId) => {
					handleFiltersChange({ ...filters, parent_request_id: parentId });
					setDetailOpen(false);
				}}
				onOpenLog={(id) => {
					setOpenLogId(id);
					setDetailOpen(true);
				}}
			/>

			<ProxyBlockRuleSheet open={blockSheetOpen} onOpenChange={setBlockSheetOpen} preset={blockPreset} />
		</div>
	);
}
