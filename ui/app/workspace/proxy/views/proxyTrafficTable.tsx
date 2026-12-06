import {
	buildPinStyle,
	type ColumnConfigEntry,
	DraggableColumnHeader,
	PIN_SHADOW_LEFT,
	PIN_SHADOW_RIGHT,
	useHeaderCellRefs,
	usePinOffsets,
} from "@/components/table";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { ComboboxSelect, type ComboboxSelectOption } from "@/components/ui/combobox";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { AttributionCell } from "@/components/logAttributionCell";
import { DEFAULT_PAGE_SIZE_OPTIONS, useTablePageSizePreference } from "@/lib/hooks/useTablePageSizePreference";
import { getLocale } from "@/lib/i18n";
import type { DisplayProxyLog, ProxyLog, ProxyLogPagination } from "@/lib/types/proxyControl";
import { cn } from "@/lib/utils";
import { formatCurrencyNumber, formatCompactNumber } from "@/lib/utils/numbers";
import type { ColumnDef, ColumnOrderState, ColumnPinningState, SortingState, VisibilityState } from "@tanstack/react-table";
import { flexRender, getCoreRowModel, useReactTable } from "@tanstack/react-table";
import {
	ArrowDown,
	ArrowUp,
	ArrowUpDown,
	ChevronDown,
	ChevronLeft,
	ChevronRight,
	CornerDownRight,
	Loader2,
	Trash2,
} from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";

export const PROXY_TABLE_COLUMN_IDS = [
	"timestamp",
	"status",
	"entry_channel",
	"target_domain",
	"endpoint_path",
	"model",
	"key",
	"tokens",
	"cost",
	"latency",
	"rule",
	"bytes",
] as const;

export const PROXY_TABLE_COLUMN_LABELS: Record<string, string> = {
	timestamp: "Time",
	status: "Status",
	entry_channel: "Channel",
	target_domain: "Target Domain",
	endpoint_path: "Endpoint",
	model: "Model",
	key: "Key",
	tokens: "Tokens",
	cost: "Cost",
	latency: "Latency",
	rule: "Rule",
	bytes: "Bytes",
};

interface ProxyTrafficTableProps {
	logs: ProxyLog[];
	totalCount?: number;
	totalItems?: number;
	pagination: ProxyLogPagination;
	onPaginationChange: (next: ProxyLogPagination) => void;
	onSelectLog?: (log: ProxyLog) => void;
	onDeleteLog?: (id: string) => void;
	loading?: boolean;
	grouped?: boolean;
	expandedChainIds?: Set<string>;
	loadingChainIds?: Set<string>;
	chainChildrenMap?: Record<string, ProxyLog[]>;
	onToggleChain?: (log: ProxyLog) => void;
	selectedIds?: string[];
	onSelectionChange?: (ids: string[]) => void;
	columnEntries?: ColumnConfigEntry[];
	columnOrder?: ColumnOrderState;
	columnVisibility?: VisibilityState;
	columnPinning?: ColumnPinningState;
	onToggleColumnVisibility?: (id: string) => void;
	onTogglePin?: (id: string, side: "left" | "right") => void;
	onReorderColumns?: (entries: ColumnConfigEntry[]) => void;
}

const CHANNEL_LABELS: Record<string, string> = {
	inference: "Inference",
	chat: "Chat",
	passthrough: "Passthrough",
	forward_proxy: "Forward Proxy",
};

const DISPOSITION_LABELS: Record<string, string> = {
	routed: "Routed",
	passthrough: "Passthrough",
	tunneled: "Tunneled",
	blocked: "Blocked",
	error: "Error",
};

const STATUS_BADGE_CLASS: Record<string, string> = {
	success: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400 border-emerald-500/20",
	blocked: "bg-amber-500/10 text-amber-700 dark:text-amber-400 border-amber-500/20",
	error: "bg-destructive/10 text-destructive border-destructive/20",
	processing: "bg-blue-500/10 text-blue-700 dark:text-blue-400 border-blue-500/20",
	cancelled: "bg-muted text-muted-foreground border-border",
};

function formatBytesShort(bytes: number): string {
	if (!bytes || bytes <= 0) return "0 B";
	if (bytes < 1024) return `${bytes} B`;
	if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
	return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function formatTimeShort(iso: string): string {
	if (!iso) return "-";
	const d = new Date(iso);
	if (Number.isNaN(d.getTime())) return iso;
	return d.toLocaleString(getLocale(), {
		month: "short",
		day: "2-digit",
		hour: "2-digit",
		minute: "2-digit",
		second: "2-digit",
		hour12: false,
	});
}

function SortIcon({ active, order }: { active: boolean; order: "asc" | "desc" }) {
	if (!active) return <ArrowUpDown className="ml-1 inline h-3 w-3 opacity-50" />;
	return order === "asc" ? <ArrowUp className="ml-1 inline h-3 w-3" /> : <ArrowDown className="ml-1 inline h-3 w-3" />;
}

export function ProxyTrafficTable({
	logs,
	totalCount,
	totalItems,
	pagination,
	onPaginationChange,
	onSelectLog,
	onDeleteLog,
	loading = false,
	grouped = false,
	expandedChainIds,
	loadingChainIds,
	chainChildrenMap,
	onToggleChain,
	selectedIds = [],
	onSelectionChange,
	columnEntries,
	columnOrder,
	columnVisibility,
	columnPinning,
	onToggleColumnVisibility,
	onTogglePin,
	onReorderColumns,
}: ProxyTrafficTableProps) {
	const total = totalCount ?? totalItems ?? pagination.total_count ?? logs.length;
	const [pageSizePref, setPageSizePref] = useTablePageSizePreference("bifrost.proxyLogs.pageSize");
	const [sorting, setSorting] = useState<SortingState>([{ id: pagination.sort_by, desc: pagination.order === "desc" }]);

	useEffect(() => {
		setSorting([{ id: pagination.sort_by, desc: pagination.order === "desc" }]);
	}, [pagination.sort_by, pagination.order]);

	const paginationRef = useRef(pagination);
	useEffect(() => {
		paginationRef.current = pagination;
	}, [pagination]);

	const displayRows: DisplayProxyLog[] = useMemo(() => {
		if (!grouped || !expandedChainIds || !chainChildrenMap) {
			return logs;
		}
		const out: DisplayProxyLog[] = [];
		for (const row of logs) {
			out.push(row);
			if (expandedChainIds.has(row.id)) {
				const children = chainChildrenMap[row.id] ?? [];
				children.forEach((child, idx) => {
					out.push({
						...child,
						__chainChild: true,
						__depth: 1,
						__isLast: idx === children.length - 1,
					});
				});
			}
		}
		return out;
	}, [logs, grouped, expandedChainIds, chainChildrenMap]);

	const allVisibleSelected = logs.length > 0 && logs.every((row) => selectedIds.includes(row.id));
	const someVisibleSelected = logs.some((row) => selectedIds.includes(row.id)) && !allVisibleSelected;

	const toggleAll = useCallback(() => {
		if (!onSelectionChange) return;
		if (allVisibleSelected) {
			const pageSet = new Set(logs.map((r) => r.id));
			onSelectionChange(selectedIds.filter((id) => !pageSet.has(id)));
		} else {
			const next = new Set(selectedIds);
			for (const row of logs) next.add(row.id);
			onSelectionChange(Array.from(next));
		}
	}, [allVisibleSelected, logs, onSelectionChange, selectedIds]);

	const toggleRow = useCallback(
		(id: string) => {
			if (!onSelectionChange) return;
			if (selectedIds.includes(id)) {
				onSelectionChange(selectedIds.filter((x) => x !== id));
			} else {
				onSelectionChange([...selectedIds, id]);
			}
		},
		[onSelectionChange, selectedIds],
	);

	const handleSort = useCallback(
		(sortKey: ProxyLogPagination["sort_by"]) => {
			const isSame = pagination.sort_by === sortKey;
			const nextOrder: "asc" | "desc" = isSame && pagination.order === "desc" ? "asc" : "desc";
			onPaginationChange({
				...pagination,
				sort_by: sortKey,
				order: nextOrder,
				offset: 0,
			});
		},
		[pagination, onPaginationChange],
	);

	const columns: ColumnDef<DisplayProxyLog>[] = useMemo(() => {
		const cols: ColumnDef<DisplayProxyLog>[] = [];

		if (onSelectionChange) {
			cols.push({
				id: "select",
				size: 36,
				header: () => (
					<div className="flex items-center justify-center" onClick={(e) => e.stopPropagation()}>
						<Checkbox
							checked={allVisibleSelected ? true : someVisibleSelected ? "indeterminate" : false}
							onCheckedChange={toggleAll}
							aria-label="Select all rows"
							data-testid="proxy-select-all-checkbox"
						/>
					</div>
				),
				cell: ({ row }) => (
					<div className="flex items-center justify-center" onClick={(e) => e.stopPropagation()}>
						<Checkbox
							checked={selectedIds.includes(row.original.id)}
							onCheckedChange={() => toggleRow(row.original.id)}
							aria-label={`Select row ${row.original.id}`}
							data-testid={`proxy-row-checkbox-${row.original.id}`}
						/>
					</div>
				),
			});
		}

		if (grouped) {
			cols.push({
				id: "expand",
				size: 34,
				header: () => null,
				cell: ({ row }) => {
					const item = row.original;
					if (item.__chainChild) {
						return (
							<div className="text-muted-foreground flex items-center justify-center">
								<CornerDownRight className="h-3.5 w-3.5" />
							</div>
						);
					}
					if (!item.child_count || item.child_count <= 0) return null;
					const expanded = expandedChainIds?.has(item.id) ?? false;
					const busy = loadingChainIds?.has(item.id) ?? false;
					return (
						<button
							type="button"
							className="hover:bg-muted flex h-6 w-6 items-center justify-center rounded"
							onClick={(e) => {
								e.stopPropagation();
								onToggleChain?.(item);
							}}
							aria-label={expanded ? "Collapse fallback chain" : "Expand fallback chain"}
							data-testid={`proxy-expand-chain-${item.id}`}
						>
							{busy ? (
								<Loader2 className="h-3.5 w-3.5 animate-spin" />
							) : expanded ? (
								<ChevronDown className="h-3.5 w-3.5" />
							) : (
								<ChevronRight className="h-3.5 w-3.5" />
							)}
						</button>
					);
				},
			});
		}

		cols.push(
			{
				id: "timestamp",
				accessorKey: "timestamp",
				size: 148,
				header: () => (
					<button
						type="button"
						className="flex items-center text-xs font-medium hover:underline"
						onClick={() => handleSort("timestamp")}
						data-testid="proxy-sort-timestamp"
					>
						Time
						<SortIcon active={pagination.sort_by === "timestamp"} order={pagination.order} />
					</button>
				),
				cell: ({ row }) => (
					<span className="text-muted-foreground font-mono text-xs whitespace-nowrap">
						{formatTimeShort(row.original.timestamp)}
					</span>
				),
			},
			{
				id: "status",
				accessorKey: "status",
				size: 140,
				header: () => <span className="text-xs font-medium">Status</span>,
				cell: ({ row }) => {
					const r = row.original;
					const cls = STATUS_BADGE_CLASS[r.status] ?? STATUS_BADGE_CLASS.cancelled;
					return (
						<div className="flex items-center gap-1.5">
							<Badge variant="outline" className={cn("h-5 px-1.5 text-[11px] capitalize", cls)}>
								{r.status}
							</Badge>
							<span className="text-muted-foreground font-mono text-[11px]">{r.status_code || ""}</span>
						</div>
					);
				},
			},
			{
				id: "entry_channel",
				accessorKey: "entry_channel",
				size: 112,
				header: () => <span className="text-xs font-medium">Channel</span>,
				cell: ({ row }) => (
					<div className="flex flex-col text-xs">
						<span className="font-medium">{CHANNEL_LABELS[row.original.entry_channel] ?? row.original.entry_channel}</span>
						<span className="text-muted-foreground text-[11px]">
							{DISPOSITION_LABELS[row.original.disposition] ?? row.original.disposition}
						</span>
					</div>
				),
			},
			{
				id: "target_domain",
				accessorKey: "target_domain",
				size: 190,
				header: () => <span className="text-xs font-medium">Target Domain</span>,
				cell: ({ row }) => (
					<span className="block truncate font-mono text-xs" title={row.original.target_domain}>
						{row.original.target_domain || "-"}
					</span>
				),
			},
			{
				id: "endpoint_path",
				accessorKey: "endpoint_path",
				size: 230,
				header: () => <span className="text-xs font-medium">Endpoint</span>,
				cell: ({ row }) => (
					<div className="flex items-center gap-1.5 overflow-hidden">
						<Badge variant="secondary" className="h-4.5 shrink-0 px-1 font-mono text-[10px]">
							{row.original.http_method}
						</Badge>
						<span className="truncate font-mono text-xs" title={row.original.endpoint_path}>
							{row.original.endpoint_path || "/"}
						</span>
					</div>
				),
			},
			{
				id: "model",
				accessorKey: "model",
				size: 185,
				header: () => <span className="text-xs font-medium">Model / Provider</span>,
				cell: ({ row }) => {
					const r = row.original;
					return (
						<div className="flex min-w-0 flex-col">
							<span className="truncate text-xs font-medium" title={r.model}>
								{r.model || "-"}
							</span>
							{r.provider && (
								<span className="text-muted-foreground truncate text-[11px]">{r.provider}</span>
							)}
						</div>
					);
				},
			},
			{
				id: "key",
				size: 150,
				header: () => <span className="text-xs font-medium">Key</span>,
				cell: ({ row }) => <AttributionCell name={row.original.selected_key_name} id={row.original.selected_key_id} />,
			},
			{
				id: "tokens",
				accessorKey: "total_tokens",
				size: 110,
				header: () => (
					<button
						type="button"
						className="flex items-center text-xs font-medium hover:underline"
						onClick={() => handleSort("tokens")}
						data-testid="proxy-sort-tokens"
					>
						Tokens
						<SortIcon active={pagination.sort_by === "tokens"} order={pagination.order} />
					</button>
				),
				cell: ({ row }) => {
					const r = row.original;
					const totalTok = r.total_tokens ?? r.token_usage?.total_tokens ?? 0;
					const childrenTok = r.children_tokens ?? 0;
					const displayTok = totalTok + (grouped ? childrenTok : 0);
					return (
						<span className="font-mono text-xs tabular-nums">
							{displayTok > 0 ? formatCompactNumber(displayTok) : "-"}
						</span>
					);
				},
			},
			{
				id: "cost",
				accessorKey: "cost",
				size: 100,
				header: () => (
					<button
						type="button"
						className="flex items-center text-xs font-medium hover:underline"
						onClick={() => handleSort("cost")}
						data-testid="proxy-sort-cost"
					>
						Cost
						<SortIcon active={pagination.sort_by === "cost"} order={pagination.order} />
					</button>
				),
				cell: ({ row }) => {
					const r = row.original;
					const totalCost = (r.cost ?? 0) + (grouped ? r.children_cost ?? 0 : 0);
					return (
						<span className="font-mono text-xs tabular-nums">
							{totalCost > 0 ? formatCurrencyNumber(totalCost) : "-"}
						</span>
					);
				},
			},
			{
				id: "latency",
				accessorKey: "latency",
				size: 98,
				header: () => (
					<button
						type="button"
						className="flex items-center text-xs font-medium hover:underline"
						onClick={() => handleSort("latency")}
						data-testid="proxy-sort-latency"
					>
						Latency
						<SortIcon active={pagination.sort_by === "latency"} order={pagination.order} />
					</button>
				),
				cell: ({ row }) => (
					<span className="font-mono text-xs tabular-nums">
						{row.original.latency !== undefined && row.original.latency !== null
							? `${row.original.latency.toFixed(0)} ms`
							: "-"}
					</span>
				),
			},
			{
				id: "rule",
				size: 150,
				header: () => <span className="text-xs font-medium">Rule</span>,
				cell: ({ row }) => {
					const r = row.original;
					if (r.block_rule_name) {
						return (
							<Badge variant="outline" className="border-amber-500/30 bg-amber-500/10 text-[11px] text-amber-700 dark:text-amber-300">
								Block: {r.block_rule_name}
							</Badge>
						);
					}
					if (r.matched_rule_name) {
						return (
							<Badge variant="secondary" className="text-[11px]">
								{r.matched_rule_name}
							</Badge>
						);
					}
					return <span className="text-muted-foreground text-xs">-</span>;
				},
			},
			{
				id: "bytes",
				size: 100,
				header: () => <span className="text-xs font-medium">Bytes</span>,
				cell: ({ row }) => (
					<span className="text-muted-foreground font-mono text-[11px] tabular-nums">
						{formatBytesShort(row.original.bytes_in + row.original.bytes_out)}
					</span>
				),
			},
		);

		if (onDeleteLog) {
			cols.push({
				id: "actions",
				size: 48,
				header: () => null,
				cell: ({ row }) => (
					<div className="flex justify-end" onClick={(e) => e.stopPropagation()}>
						<Button
							variant="ghost"
							size="icon"
							className="text-muted-foreground hover:text-destructive h-7 w-7"
							onClick={() => onDeleteLog(row.original.id)}
							aria-label={`Delete log ${row.original.id}`}
							data-testid={`proxy-delete-row-${row.original.id}`}
						>
							<Trash2 className="h-3.5 w-3.5" />
						</Button>
					</div>
				),
			});
		}

		return cols;
	}, [
		allVisibleSelected,
		expandedChainIds,
		grouped,
		handleSort,
		loadingChainIds,
		onDeleteLog,
		onSelectionChange,
		onToggleChain,
		pagination.order,
		pagination.sort_by,
		selectedIds,
		someVisibleSelected,
		toggleAll,
		toggleRow,
	]);

	const fixedColumnIds = useMemo(() => new Set<string>(["select", "expand", "actions"]), []);
	const { headerCellRefs, setHeaderCellRef } = useHeaderCellRefs();
	const effectivePinning: ColumnPinningState = useMemo(
		() => columnPinning ?? { left: [], right: [] },
		[columnPinning],
	);
	const pinOffsets = usePinOffsets(headerCellRefs, effectivePinning);
	const lastLeftPinId = effectivePinning.left?.at(-1);
	const firstRightPinId = effectivePinning.right?.at(0);

	const handleColumnDrop = useCallback(
		(draggedId: string, targetId: string) => {
			if (!columnEntries || !onReorderColumns) return;
			const next = [...columnEntries];
			const draggedIdx = next.findIndex((e) => e.id === draggedId);
			const targetIdx = next.findIndex((e) => e.id === targetId);
			if (draggedIdx === -1 || targetIdx === -1) return;
			const [moved] = next.splice(draggedIdx, 1);
			next.splice(targetIdx, 0, moved);
			onReorderColumns(next);
		},
		[columnEntries, onReorderColumns],
	);

	const table = useReactTable({
		data: displayRows,
		columns,
		getCoreRowModel: getCoreRowModel(),
		manualPagination: true,
		manualSorting: true,
		state: {
			sorting,
			...(columnOrder ? { columnOrder } : {}),
			...(columnVisibility ? { columnVisibility } : {}),
			...(columnPinning ? { columnPinning } : {}),
		},
	});

	const pageSizeOptions: ComboboxSelectOption[] = useMemo(() => {
		const opts = new Set<number>([...DEFAULT_PAGE_SIZE_OPTIONS, pagination.limit || 10]);
		return Array.from(opts)
			.sort((a, b) => a - b)
			.map((n) => ({ label: String(n), value: String(n) }));
	}, [pagination.limit]);

	const handlePageSizeChange = (val: string | null) => {
		if (!val) return;
		const nextLimit = Number.parseInt(val, 10);
		if (!Number.isFinite(nextLimit) || nextLimit < 1) return;
		setPageSizePref(nextLimit);
		onPaginationChange({ ...paginationRef.current, limit: nextLimit, offset: 0 });
	};

	const startItem = total === 0 ? 0 : pagination.offset + 1;
	const endItem = Math.min(pagination.offset + logs.length, total);
	const canPrev = pagination.offset > 0;
	const canNext = pagination.offset + logs.length < total;

	return (
		<div className="flex flex-1 flex-col gap-3" data-testid="proxy-traffic-table-wrapper">
			<div className="bg-card overflow-hidden rounded-md border">
				<div className="overflow-x-auto">
					<Table data-testid="proxy-traffic-table">
						<TableHeader>
							{table.getHeaderGroups().map((headerGroup) => (
								<TableRow key={headerGroup.id}>
									{headerGroup.headers.map((header) => {
										const isConfigurable =
											!!columnEntries &&
											!!onToggleColumnVisibility &&
											!!onTogglePin &&
											!fixedColumnIds.has(header.id);
										if (isConfigurable) {
											return (
												<DraggableColumnHeader
													key={header.id}
													header={header}
													isConfigurable
													pinStyle={buildPinStyle(header.column, pinOffsets)}
													onHide={onToggleColumnVisibility}
													onPin={onTogglePin}
													onDrop={handleColumnDrop}
													cellRef={setHeaderCellRef(header.id)}
												/>
											);
										}
										return (
											<TableHead
												key={header.id}
												style={{ width: header.getSize(), minWidth: header.getSize() }}
												className="h-10 px-3 text-left align-middle whitespace-nowrap"
											>
												{header.isPlaceholder ? null : flexRender(header.column.columnDef.header, header.getContext())}
											</TableHead>
										);
									})}
								</TableRow>
							))}
						</TableHeader>
						<TableBody>
							{loading && logs.length === 0 ? (
								<TableRow>
									<TableCell colSpan={columns.length} className="h-24 text-center">
										<div className="text-muted-foreground flex items-center justify-center gap-2 text-sm">
											<Loader2 className="h-4 w-4 animate-spin" />
											Loading proxy traffic...
										</div>
									</TableCell>
								</TableRow>
							) : displayRows.length === 0 ? (
								<TableRow>
									<TableCell colSpan={columns.length} className="text-muted-foreground h-24 text-center text-sm">
										No proxy logs match the current filters.
									</TableCell>
								</TableRow>
							) : (
								table.getRowModel().rows.map((row) => {
									const item = row.original;
									return (
										<TableRow
											key={`${item.id}-${item.__chainChild ? `child-${item.fallback_index ?? 0}` : "root"}`}
											onClick={() => onSelectLog?.(item)}
											className={cn(
												"group/table-row cursor-pointer transition-colors",
												item.__chainChild && "bg-muted/30",
											)}
											data-testid={`proxy-log-row-${item.id}`}
										>
											{row.getVisibleCells().map((cell) => {
												const pinned = cell.column.getIsPinned();
												return (
													<TableCell
														key={cell.id}
														style={{
															width: cell.column.getSize(),
															minWidth: cell.column.getSize(),
															maxWidth: cell.column.getSize(),
															...buildPinStyle(cell.column, pinOffsets),
														}}
														className={cn(
															"px-3 py-2 align-middle",
															pinned && "bg-card",
															cell.column.id === lastLeftPinId && PIN_SHADOW_LEFT,
															cell.column.id === firstRightPinId && PIN_SHADOW_RIGHT,
														)}
													>
														{flexRender(cell.column.columnDef.cell, cell.getContext())}
													</TableCell>
												);
											})}
										</TableRow>
									);
								})
							)}
						</TableBody>
					</Table>
				</div>
			</div>

			<div className="flex shrink-0 flex-wrap items-center justify-between gap-2 text-xs" data-testid="proxy-pagination">
				<div className="text-muted-foreground">
					Showing {startItem.toLocaleString(getLocale())}–{endItem.toLocaleString(getLocale())} of{" "}
					{total.toLocaleString(getLocale())} entries
				</div>

				<div className="flex items-center gap-3">
					<div className="flex items-center gap-1.5">
						<span className="text-muted-foreground">Rows per page</span>
						<ComboboxSelect
							options={pageSizeOptions}
							value={String(pagination.limit || pageSizePref || 10)}
							onValueChange={handlePageSizeChange}
							disableSearch
							hideClear
							className="h-7 w-fit gap-1 text-xs"
							aria-label="Rows per page"
							data-testid="proxy-page-size-select"
						/>
					</div>

					<div className="flex items-center gap-1.5">
						<Button
							variant="outline"
							size="sm"
							className="h-7 px-2"
							disabled={!canPrev || loading}
							onClick={() =>
								onPaginationChange({
									...pagination,
									offset: Math.max(0, pagination.offset - pagination.limit),
								})
							}
							data-testid="proxy-prev-page-btn"
						>
							<ChevronLeft className="h-3.5 w-3.5" />
							Prev
						</Button>
						<Button
							variant="outline"
							size="sm"
							className="h-7 px-2"
							disabled={!canNext || loading}
							onClick={() =>
								onPaginationChange({
									...pagination,
									offset: pagination.offset + pagination.limit,
								})
							}
							data-testid="proxy-next-page-btn"
						>
							Next
							<ChevronRight className="h-3.5 w-3.5" />
						</Button>
					</div>
				</div>
			</div>
		</div>
	);
}
