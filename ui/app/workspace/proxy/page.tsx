import PageTitle from "@/components/pageTitle";
import { Alert, AlertDescription } from "@/components/ui/alert";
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
import { Card, CardContent } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useWebSocket } from "@/hooks/useWebSocket";
import { parseAsSafeString } from "@/lib/queryParamsParser";
import {
	getErrorMessage,
	useCreateProxyBlockRuleMutation,
	useGetProxyBlockRulesQuery,
	useGetProxyCAInfoQuery,
	useGetProxyLogFilterDataQuery,
	useGetProxyLogsQuery,
	useGetProxyLogStatsQuery,
} from "@/lib/store";
import type { ProxyBlockAction, ProxyDisposition, ProxyEntryChannel, ProxyLog, ProxyLogFilters, ProxyLogPagination, ProxyLogStatus } from "@/lib/types/proxyControl";
import { getApiBaseUrl } from "@/lib/utils/port";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import { AlertCircle, Copy, Download, RefreshCw, ShieldBan, ShieldCheck } from "lucide-react";
import { parseAsInteger, useQueryStates } from "nuqs";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { toast } from "sonner";
import { ProxyBlockRulesView } from "./views/proxyBlockRulesView";
import { ProxyFilterBar, type ProxyDashboardFilterState, type TimeRangePreset } from "./views/proxyFilterBar";
import { ProxyLogDetailSheet } from "./views/proxyLogDetailSheet";
import { ProxyMetricStrip } from "./views/proxyMetricStrip";
import { ProxyTrafficTable } from "./views/proxyTrafficTable";

interface QuickBlockIntent {
	mode: "endpoint" | "domain";
	log: ProxyLog;
}

function resolveTimeWindow(preset: TimeRangePreset): { start_time?: string } {
	const now = Date.now();
	switch (preset) {
		case "15m":
			return { start_time: new Date(now - 15 * 60 * 1000).toISOString() };
		case "1h":
			return { start_time: new Date(now - 60 * 60 * 1000).toISOString() };
		case "24h":
			return { start_time: new Date(now - 24 * 60 * 60 * 1000).toISOString() };
		case "7d":
			return { start_time: new Date(now - 7 * 24 * 60 * 60 * 1000).toISOString() };
		case "all":
		default:
			return {};
	}
}

export default function ProxyDashboardPage() {
	const canCreateBlock = useRbac(RbacResource.Settings, RbacOperation.Create);
	const canUpdateBlock = useRbac(RbacResource.Settings, RbacOperation.Update);
	const canDeleteBlock = useRbac(RbacResource.Settings, RbacOperation.Delete);

	const [polling, setPolling] = useState(true);
	const [selectedLog, setSelectedLog] = useState<ProxyLog | null>(null);
	const [quickBlock, setQuickBlock] = useState<QuickBlockIntent | null>(null);
	const [quickBlockAction, setQuickBlockAction] = useState<ProxyBlockAction>("silent_204");

	const [urlState, setUrlState] = useQueryStates(
		{
			tab: parseAsSafeString.withDefault("traffic"),
			search: parseAsSafeString.withDefault(""),
			time: parseAsSafeString.withDefault("24h"),
			status: parseAsSafeString.withDefault("all"),
			channel: parseAsSafeString.withDefault("all"),
			disposition: parseAsSafeString.withDefault("all"),
			domain: parseAsSafeString.withDefault("all"),
			method: parseAsSafeString.withDefault("all"),
			limit: parseAsInteger.withDefault(25),
			offset: parseAsInteger.withDefault(0),
		},
		{ history: "replace" },
	);

	const filterBarState: ProxyDashboardFilterState = {
		search: urlState.search,
		timeRange: (urlState.time as TimeRangePreset) || "24h",
		status: (urlState.status as ProxyLogStatus | "all") || "all",
		entryChannel: (urlState.channel as ProxyEntryChannel | "all") || "all",
		disposition: (urlState.disposition as ProxyDisposition | "all") || "all",
		targetDomain: urlState.domain || "all",
		httpMethod: urlState.method || "all",
	};

	const pagination: ProxyLogPagination = useMemo(
		() => ({
			limit: urlState.limit || 25,
			offset: Math.max(0, urlState.offset || 0),
			sort_by: "timestamp",
			order: "desc",
		}),
		[urlState.limit, urlState.offset],
	);

	const filters: ProxyLogFilters = useMemo(() => {
		const next: ProxyLogFilters = { proxy_scope: "antigravity" };
		if (urlState.search) next.search = urlState.search;
		if (urlState.status !== "all") next.status = [urlState.status as ProxyLogStatus];
		if (urlState.channel !== "all") next.entry_channels = [urlState.channel as ProxyEntryChannel];
		if (urlState.disposition !== "all") next.dispositions = [urlState.disposition as ProxyDisposition];
		if (urlState.domain !== "all") next.target_domains = [urlState.domain];
		if (urlState.method !== "all") next.http_methods = [urlState.method];
		const { start_time } = resolveTimeWindow((urlState.time as TimeRangePreset) || "24h");
		if (start_time) next.start_time = start_time;
		return next;
	}, [urlState.search, urlState.status, urlState.channel, urlState.disposition, urlState.domain, urlState.method, urlState.time]);

	const {
		data: logsData,
		isLoading,
		isFetching,
		error,
		refetch,
	} = useGetProxyLogsQuery(
		{ filters, pagination },
		{ pollingInterval: polling ? 5000 : 0, skipPollingIfUnfocused: true },
	);
	const { data: statsData, isFetching: statsFetching, refetch: refetchStats } = useGetProxyLogStatsQuery(filters, {
		pollingInterval: polling ? 5000 : 0,
		skipPollingIfUnfocused: true,
	});
	const { data: filterData, refetch: refetchFilterData } = useGetProxyLogFilterDataQuery();
	const { data: blockRulesData } = useGetProxyBlockRulesQuery();
	const { data: caInfo } = useGetProxyCAInfoQuery();
	const [createBlockRule, { isLoading: isCreatingBlock }] = useCreateProxyBlockRuleMutation();

	const handleRefresh = useCallback(() => {
		void refetch();
		void refetchStats();
		void refetchFilterData();
	}, [refetch, refetchStats, refetchFilterData]);

	const { subscribe } = useWebSocket();
	const wsRefreshTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
	useEffect(() => {
		if (!polling) return;
		const unsubscribe = subscribe("proxy_log", () => {
			if (wsRefreshTimer.current) clearTimeout(wsRefreshTimer.current);
			wsRefreshTimer.current = setTimeout(() => {
				handleRefresh();
			}, 300);
		});
		return () => {
			unsubscribe();
			if (wsRefreshTimer.current) clearTimeout(wsRefreshTimer.current);
		};
	}, [polling, subscribe, handleRefresh]);

	const logs = logsData?.logs ?? [];
	const stats = statsData ?? logsData?.stats;
	const totalItems = logsData?.pagination?.total_count ?? 0;
	const blockRulesCount = blockRulesData?.rules?.length ?? 0;

	const handleFilterChange = (patch: Partial<ProxyDashboardFilterState>) => {
		void setUrlState({
			search: patch.search !== undefined ? patch.search : urlState.search,
			time: patch.timeRange !== undefined ? patch.timeRange : urlState.time,
			status: patch.status !== undefined ? patch.status : urlState.status,
			channel: patch.entryChannel !== undefined ? patch.entryChannel : urlState.channel,
			disposition: patch.disposition !== undefined ? patch.disposition : urlState.disposition,
			domain: patch.targetDomain !== undefined ? patch.targetDomain : urlState.domain,
			method: patch.httpMethod !== undefined ? patch.httpMethod : urlState.method,
			offset: 0,
		});
	};

	const handleResetFilters = () => {
		void setUrlState({
			search: "",
			time: "24h",
			status: "all",
			channel: "all",
			disposition: "all",
			domain: "all",
			method: "all",
			offset: 0,
		});
	};

	const openQuickBlock = (mode: "endpoint" | "domain", log: ProxyLog) => {
		const isConnect = log.http_method.toUpperCase() === "CONNECT";
		setQuickBlockAction(mode === "domain" && isConnect ? "refuse_tunnel" : log.entry_channel === "forward_proxy" ? "block_403" : "silent_204");
		setQuickBlock({ mode, log });
	};

	const handleConfirmQuickBlock = async () => {
		if (!quickBlock) return;
		const { mode, log } = quickBlock;
		const normalizedDomain = (log.target_domain || "").replace(/:\d+$/, "");
		const targetPath = mode === "endpoint" ? log.endpoint_path : "";
		const suffix = Math.random().toString(36).slice(2, 6);
		const ruleName =
			mode === "endpoint"
				? `Block ${log.endpoint_path || "/"} (${suffix})`
				: `Block ${normalizedDomain || log.target_domain} (${suffix})`;

		try {
			await createBlockRule({
				name: ruleName,
				enabled: true,
				priority: 100,
				target_domain: normalizedDomain,
				endpoint_path: targetPath,
				http_method: mode === "endpoint" ? log.http_method : "",
				action: quickBlockAction,
			}).unwrap();
			toast.success(mode === "endpoint" ? `Blocked endpoint ${targetPath}` : `Blocked domain ${normalizedDomain}`);
			setQuickBlock(null);
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	};

	const hasAnyFilteredParam =
		Boolean(urlState.search) ||
		urlState.status !== "all" ||
		urlState.channel !== "all" ||
		urlState.disposition !== "all" ||
		urlState.domain !== "all" ||
		urlState.method !== "all" ||
		urlState.time !== "24h";

	return (
		<div className="no-padding-parent mx-auto flex h-[calc(var(--app-content-viewport)_-_var(--app-bottom-padding))] min-h-0 w-full flex-col gap-4 overflow-hidden p-4" data-testid="proxy-dashboard-page">
			<PageTitle>Antigravity Proxy Traffic &amp; Controls</PageTitle>

			<div className="flex flex-wrap items-center justify-between gap-2">
				<div>
					<h1 className="text-lg font-semibold tracking-tight">Proxy Dashboard</h1>
					<p className="text-muted-foreground text-xs">
						Traffic routed through /antigravity, /antigravity/chat, and /antigravity/proxy forward proxy.
					</p>
				</div>
				<div className="flex items-center gap-2">
					<Button
						variant={polling ? "secondary" : "outline"}
						size="sm"
						onClick={() => setPolling((prev) => !prev)}
						data-testid="proxy-live-toggle-btn"
					>
						{polling ? "Live: On" : "Live: Off"}
					</Button>
					<Button
						variant="outline"
						size="sm"
						onClick={handleRefresh}
						disabled={isFetching || statsFetching}
						data-testid="proxy-refresh-btn"
					>
						<RefreshCw className={`mr-1.5 h-3.5 w-3.5 ${isFetching ? "animate-spin" : ""}`} />
						Refresh
					</Button>
				</div>
			</div>

			{Boolean(error) && (
				<Alert variant="destructive">
					<AlertCircle className="h-4 w-4" />
					<AlertDescription>{getErrorMessage(error)}</AlertDescription>
				</Alert>
			)}

			<ProxyMetricStrip stats={stats} loading={isLoading} />

			{caInfo?.enabled && (
				<div className="bg-muted/30 flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2 text-xs" data-testid="proxy-ca-banner">
					<div className="flex min-w-0 flex-wrap items-center gap-2">
						<Badge variant="outline" className="text-[11px]">
							HTTPS MITM Active
						</Badge>
						<span className="text-muted-foreground">
							To inspect HTTPS request/response headers &amp; bodies via <code className="font-mono">HTTPS_PROXY</code>, trust CA:
						</span>
						{caInfo.ca_cert_path && (
							<code className="bg-background max-w-[360px] truncate rounded border px-1.5 py-0.5 font-mono text-[11px]" title={caInfo.ca_cert_path}>
								{caInfo.ca_cert_path}
							</code>
						)}
					</div>
					<div className="flex items-center gap-1.5">
						{caInfo.ca_cert_path && (
							<Button
								variant="outline"
								size="sm"
								className="h-7 px-2 text-xs"
								onClick={() => {
									const cmd = `NODE_EXTRA_CA_CERTS="${caInfo.ca_cert_path}" SSL_CERT_FILE="${caInfo.ca_cert_path}" CLOUD_CODE_URL="${window.location.origin}/antigravity" HTTP_PROXY="${window.location.origin}/antigravity/proxy" HTTPS_PROXY="${window.location.origin}/antigravity/proxy" agy`;
									void navigator.clipboard?.writeText(cmd);
									toast.success("Copied env command with CA trust flags");
								}}
							>
								<Copy className="mr-1 h-3 w-3" />
								Copy CLI Env
							</Button>
						)}
						<Button variant="outline" size="sm" className="h-7 px-2 text-xs" asChild>
							<a href={`${getApiBaseUrl()}/proxy/ca.crt`} download="bifrost-proxy-ca.crt">
								<Download className="mr-1 h-3 w-3" />
								CA Cert
							</a>
						</Button>
					</div>
				</div>
			)}

			<Tabs
				value={urlState.tab === "blocklist" ? "blocklist" : "traffic"}
				onValueChange={(next) => void setUrlState({ tab: next })}
				className="flex min-h-0 flex-1 flex-col gap-3"
			>
				<TabsList className="w-fit">
					<TabsTrigger value="traffic" data-testid="proxy-tab-traffic">
						Live Traffic
					</TabsTrigger>
					<TabsTrigger value="blocklist" data-testid="proxy-tab-blocklist">
						<ShieldBan className="mr-1.5 h-3.5 w-3.5" />
						Blocklist Rules
						<Badge variant="secondary" className="ml-1.5 px-1.5 py-0 text-[10px]">
							{blockRulesCount}
						</Badge>
					</TabsTrigger>
				</TabsList>

				<TabsContent value="traffic" className="flex min-h-0 flex-1 flex-col gap-3">
					<ProxyFilterBar
						value={filterBarState}
						filterData={filterData}
						onChange={handleFilterChange}
						onReset={handleResetFilters}
					/>

					{!isLoading && logs.length === 0 && !logsData?.has_logs && !hasAnyFilteredParam ? (
						<Card className="shadow-none" data-testid="proxy-empty-state">
							<CardContent className="flex flex-col items-center justify-center py-14 text-center">
								<ShieldCheck className="text-muted-foreground mb-3 h-10 w-10" />
								<h2 className="text-base font-medium">No Antigravity proxy traffic recorded yet</h2>
								<p className="text-muted-foreground mt-1 max-w-md text-xs">
									Point Antigravity <code className="font-mono">CLOUD_CODE_URL</code> to{" "}
									<code className="font-mono">/antigravity</code> or configure{" "}
									<code className="font-mono">HTTP_PROXY</code> / <code className="font-mono">HTTPS_PROXY</code> to start capturing traffic.
								</p>
							</CardContent>
						</Card>
					) : (
						<ProxyTrafficTable
							logs={logs}
							totalItems={totalItems}
							loading={isLoading || isFetching}
							pagination={pagination}
							onPaginationChange={(next) => void setUrlState({ limit: next.limit, offset: next.offset })}
							onRowClick={setSelectedLog}
							onBlockEndpoint={(log) => openQuickBlock("endpoint", log)}
							onBlockDomain={(log) => openQuickBlock("domain", log)}
							canBlock={canCreateBlock}
						/>
					)}
				</TabsContent>

				<TabsContent value="blocklist" className="flex min-h-0 flex-1 flex-col">
					<ProxyBlockRulesView canCreate={canCreateBlock} canUpdate={canUpdateBlock} canDelete={canDeleteBlock} />
				</TabsContent>
			</Tabs>

			<ProxyLogDetailSheet
				log={selectedLog}
				onOpenChange={(open) => !open && setSelectedLog(null)}
				onBlockEndpoint={(log) => openQuickBlock("endpoint", log)}
				onBlockDomain={(log) => openQuickBlock("domain", log)}
				canBlock={canCreateBlock}
			/>

			<AlertDialog open={Boolean(quickBlock)} onOpenChange={(open) => !open && setQuickBlock(null)}>
				<AlertDialogContent data-testid="proxy-quick-block-dialog">
					<AlertDialogHeader>
						<AlertDialogTitle>
							{quickBlock?.mode === "endpoint" ? "Block Endpoint" : "Block Domain"}
						</AlertDialogTitle>
						<AlertDialogDescription>
							{quickBlock?.mode === "endpoint" ? (
								<>
									Create a block rule for <code className="font-mono">{quickBlock.log.http_method}</code>{" "}
									<code className="font-mono">{quickBlock.log.endpoint_path}</code> on{" "}
									<code className="font-mono">{(quickBlock.log.target_domain || "").replace(/:\d+$/, "")}</code>.
								</>
							) : (
								<>
									Block all traffic targeting{" "}
									<code className="font-mono">{(quickBlock?.log.target_domain || "").replace(/:\d+$/, "")}</code> before
									routing or CONNECT dialing.
								</>
							)}
						</AlertDialogDescription>
					</AlertDialogHeader>

					<div className="space-y-1.5 py-1">
						<Label className="text-xs">Enforcement Action</Label>
						<Select value={quickBlockAction} onValueChange={(v) => setQuickBlockAction(v as ProxyBlockAction)}>
							<SelectTrigger className="text-xs">
								<SelectValue />
							</SelectTrigger>
							<SelectContent>
								<SelectItem value="silent_204">Silent Drop (204 No Content)</SelectItem>
								<SelectItem value="silent_200">Silent Drop (200 OK)</SelectItem>
								<SelectItem value="block_403">Block (403 Forbidden)</SelectItem>
								<SelectItem value="refuse_tunnel">Refuse CONNECT Tunnel</SelectItem>
							</SelectContent>
						</Select>
					</div>

					<AlertDialogFooter>
						<AlertDialogCancel disabled={isCreatingBlock}>Cancel</AlertDialogCancel>
						<AlertDialogAction onClick={handleConfirmQuickBlock} disabled={isCreatingBlock} data-testid="proxy-quick-block-confirm">
							{isCreatingBlock ? "Blocking..." : "Confirm Block"}
						</AlertDialogAction>
					</AlertDialogFooter>
				</AlertDialogContent>
			</AlertDialog>
		</div>
	);
}
