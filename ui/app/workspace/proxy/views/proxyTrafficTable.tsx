import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdownMenu";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { ProxyLog, ProxyLogPagination } from "@/lib/types/proxyControl";
import { ChevronLeft, ChevronRight, Globe, MoreHorizontal, ShieldBan } from "lucide-react";

interface ProxyTrafficTableProps {
	logs: ProxyLog[];
	totalItems: number;
	loading?: boolean;
	pagination: ProxyLogPagination;
	onPaginationChange: (next: ProxyLogPagination) => void;
	onRowClick: (log: ProxyLog) => void;
	onBlockEndpoint?: (log: ProxyLog) => void;
	onBlockDomain?: (log: ProxyLog) => void;
	canBlock?: boolean;
}

const CHANNEL_LABELS: Record<string, string> = {
	inference: "Inference",
	chat: "Chat",
	passthrough: "Passthrough",
	forward_proxy: "Forward Proxy",
};

function statusBadgeVariant(status: string): "default" | "secondary" | "destructive" | "outline" {
	switch (status) {
		case "success":
			return "secondary";
		case "blocked":
			return "outline";
		case "error":
		case "cancelled":
			return "destructive";
		default:
			return "outline";
	}
}

function dispositionBadgeClass(disposition: string): string {
	switch (disposition) {
		case "routed":
			return "border-blue-500/30 bg-blue-500/10 text-blue-600 dark:text-blue-400";
		case "passthrough":
			return "border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400";
		case "tunneled":
			return "border-purple-500/30 bg-purple-500/10 text-purple-600 dark:text-purple-400";
		case "blocked":
			return "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-400";
		case "error":
			return "border-destructive/40 bg-destructive/10 text-destructive";
		default:
			return "";
	}
}

export function ProxyTrafficTable({
	logs,
	totalItems,
	loading,
	pagination,
	onPaginationChange,
	onRowClick,
	onBlockEndpoint,
	onBlockDomain,
	canBlock,
}: ProxyTrafficTableProps) {
	const currentPage = totalItems > 0 ? Math.floor(pagination.offset / pagination.limit) + 1 : 0;
	const totalPages = totalItems > 0 ? Math.ceil(totalItems / pagination.limit) : 0;
	const hasPrev = pagination.offset > 0;
	const hasNext = pagination.offset + pagination.limit < totalItems;

	return (
		<div className="flex min-h-0 flex-1 flex-col rounded-md border" data-testid="proxy-traffic-table">
			<div className="min-h-0 flex-1 overflow-auto">
				<Table>
					<TableHeader>
						<TableRow>
							<TableHead className="w-[155px]">Timestamp</TableHead>
							<TableHead className="w-[84px]">Method</TableHead>
							<TableHead>Target Domain</TableHead>
							<TableHead>Endpoint Path</TableHead>
							<TableHead className="w-[116px]">Channel</TableHead>
							<TableHead className="w-[110px]">Disposition</TableHead>
							<TableHead className="w-[82px]">Status</TableHead>
							<TableHead className="w-[86px] text-right">Latency</TableHead>
							<TableHead>Rule</TableHead>
							{canBlock && <TableHead className="w-[52px]" />}
						</TableRow>
					</TableHeader>
					<TableBody>
						{loading && logs.length === 0 ? (
							<TableRow>
								<TableCell colSpan={canBlock ? 10 : 9} className="text-muted-foreground h-24 text-center text-sm">
									Loading proxy traffic...
								</TableCell>
							</TableRow>
						) : logs.length === 0 ? (
							<TableRow>
								<TableCell colSpan={canBlock ? 10 : 9} className="text-muted-foreground h-24 text-center text-sm">
									No proxy traffic matches the current filters.
								</TableCell>
							</TableRow>
						) : (
							logs.map((log) => (
								<TableRow
									key={log.id}
									className="hover:bg-muted/50 cursor-pointer"
									data-testid="proxy-traffic-row"
									onClick={() => onRowClick(log)}
								>
									<TableCell className="text-muted-foreground font-mono text-xs whitespace-nowrap">
										{new Date(log.timestamp).toLocaleString()}
									</TableCell>
									<TableCell>
										<Badge variant="outline" className="font-mono text-[11px]">
											{log.http_method}
										</Badge>
									</TableCell>
									<TableCell className="max-w-[210px] truncate font-mono text-xs" title={log.target_domain}>
										{log.target_domain || "—"}
									</TableCell>
									<TableCell className="max-w-[260px] truncate font-mono text-xs" title={log.endpoint_path}>
										{log.endpoint_path || (log.http_method === "CONNECT" ? "(TLS tunnel)" : "/")}
									</TableCell>
									<TableCell>
										<Badge variant="secondary" className="text-[11px] font-normal">
											{CHANNEL_LABELS[log.entry_channel] ?? log.entry_channel}
										</Badge>
									</TableCell>
									<TableCell>
										<Badge variant="outline" className={`text-[11px] capitalize ${dispositionBadgeClass(log.disposition)}`}>
											{log.disposition}
										</Badge>
									</TableCell>
									<TableCell>
										<Badge variant={statusBadgeVariant(log.status)} className="font-mono text-[11px]">
											{log.status_code || log.status}
										</Badge>
									</TableCell>
									<TableCell className="text-muted-foreground text-right font-mono text-xs whitespace-nowrap">
										{log.latency !== undefined ? `${log.latency.toFixed(1)} ms` : "—"}
									</TableCell>
									<TableCell className="max-w-[180px] truncate text-xs">
										{log.block_rule_name ? (
											<Badge variant="outline" className="border-amber-500/40 bg-amber-500/10 text-[11px] text-amber-700 dark:text-amber-400">
												{log.block_rule_name}
											</Badge>
										) : log.matched_rule_name ? (
											<Badge variant="outline" className="text-[11px]">
												{log.matched_rule_name}
											</Badge>
										) : (
											<span className="text-muted-foreground">—</span>
										)}
									</TableCell>
									{canBlock && (
										<TableCell onClick={(e) => e.stopPropagation()}>
											<DropdownMenu>
												<DropdownMenuTrigger asChild>
													<Button variant="ghost" size="icon" className="h-7 w-7" aria-label="Row actions" data-testid="proxy-row-actions-btn">
														<MoreHorizontal className="h-4 w-4" />
													</Button>
												</DropdownMenuTrigger>
												<DropdownMenuContent align="end">
													{log.endpoint_path && onBlockEndpoint && (
														<DropdownMenuItem onClick={() => onBlockEndpoint(log)} data-testid="proxy-block-endpoint-action">
															<ShieldBan className="mr-2 h-4 w-4" />
															Block Endpoint
														</DropdownMenuItem>
													)}
													{log.target_domain && onBlockDomain && (
														<DropdownMenuItem onClick={() => onBlockDomain(log)} data-testid="proxy-block-domain-action">
															<Globe className="mr-2 h-4 w-4" />
															Block Domain
														</DropdownMenuItem>
													)}
												</DropdownMenuContent>
											</DropdownMenu>
										</TableCell>
									)}
								</TableRow>
							))
						)}
					</TableBody>
				</Table>
			</div>

			<div className="flex items-center justify-between border-t px-3 py-2 text-xs">
				<span className="text-muted-foreground">
					{totalItems > 0
						? `Showing ${pagination.offset + 1}–${Math.min(pagination.offset + pagination.limit, totalItems)} of ${totalItems}`
						: "0 entries"}
				</span>
				<div className="flex items-center gap-2">
					<span className="text-muted-foreground">
						Page {currentPage} of {totalPages || 1}
					</span>
					<Button
						variant="outline"
						size="icon"
						className="h-7 w-7"
						disabled={!hasPrev}
						onClick={() => onPaginationChange({ ...pagination, offset: Math.max(0, pagination.offset - pagination.limit) })}
						aria-label="Previous page"
					>
						<ChevronLeft className="h-3.5 w-3.5" />
					</Button>
					<Button
						variant="outline"
						size="icon"
						className="h-7 w-7"
						disabled={!hasNext}
						onClick={() => onPaginationChange({ ...pagination, offset: pagination.offset + pagination.limit })}
						aria-label="Next page"
					>
						<ChevronRight className="h-3.5 w-3.5" />
					</Button>
				</div>
			</div>
		</div>
	);
}
