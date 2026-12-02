import { FilterSidebarTrigger } from "@/components/filters/filterSidebarTrigger";
import { CheckboxFilterItem, FilterSection, SearchableCheckboxList, useAutoFocusOnOpen } from "@/components/filters/primitives";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ScrollArea } from "@/components/ui/scrollArea";
import { useIsMobile } from "@/hooks/use-mobile";
import { useGetProxyLogFilterDataQuery } from "@/lib/store";
import type { ProxyDisposition, ProxyEntryChannel, ProxyLogFilters, ProxyLogStatus } from "@/lib/types/proxyControl";
import { metadataFilterValueCount, toggleMetadataFilterValue } from "@/lib/utils/metadataFilters";
import { PanelLeftClose, RotateCcw } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";

const COLLAPSE_STORAGE_KEY = "proxy-filter-sidebar-collapsed";

const STATUS_OPTIONS: { value: ProxyLogStatus; label: string }[] = [
	{ value: "success", label: "Success" },
	{ value: "blocked", label: "Blocked" },
	{ value: "error", label: "Error" },
	{ value: "processing", label: "Processing" },
	{ value: "cancelled", label: "Cancelled" },
];

const CHANNEL_OPTIONS: { value: ProxyEntryChannel; label: string }[] = [
	{ value: "inference", label: "Inference" },
	{ value: "chat", label: "Chat" },
	{ value: "passthrough", label: "Passthrough" },
	{ value: "forward_proxy", label: "Forward Proxy" },
];

const DISPOSITION_OPTIONS: { value: ProxyDisposition; label: string }[] = [
	{ value: "routed", label: "Routed" },
	{ value: "passthrough", label: "Passthrough" },
	{ value: "tunneled", label: "Tunneled" },
	{ value: "blocked", label: "Blocked" },
	{ value: "error", label: "Error" },
];

const COMPLEXITY_TIERS = ["SIMPLE", "MEDIUM", "COMPLEX"];
const CACHE_HIT_TYPES = ["direct", "semantic"];

interface ProxyFilterSidebarProps {
	filters: ProxyLogFilters;
	onFiltersChange: (filters: ProxyLogFilters) => void;
}

type ArrayFilterKey =
	| "status"
	| "entry_channels"
	| "dispositions"
	| "target_domains"
	| "http_methods"
	| "block_rule_ids"
	| "matched_rule_ids"
	| "providers"
	| "models"
	| "aliases"
	| "objects"
	| "selected_key_ids"
	| "virtual_key_ids"
	| "routing_rule_ids"
	| "routing_engine_used"
	| "apps"
	| "stop_reasons"
	| "tool_call_names"
	| "complexity_tiers"
	| "complexity_mechanisms"
	| "cache_hit_types";

function toggleArrayFilter<K extends ArrayFilterKey>(
	filters: ProxyLogFilters,
	key: K,
	value: NonNullable<ProxyLogFilters[K]>[number],
): ProxyLogFilters {
	const current = (filters[key] as unknown[] | undefined) ?? [];
	const exists = current.includes(value);
	const next = exists ? current.filter((v) => v !== value) : [...current, value];
	return { ...filters, [key]: next.length > 0 ? next : undefined };
}

function SearchableFacetSection({
	title,
	items,
	selected,
	onToggle,
	defaultOpen = false,
	placeholder,
	testIdPrefix,
	loading,
	normalizeTestIdKey = true,
	allowCustom = false,
}: {
	title: string;
	items: { key: string; label: string }[];
	selected: string[];
	onToggle: (key: string) => void;
	defaultOpen?: boolean;
	placeholder?: string;
	testIdPrefix: string;
	loading?: boolean;
	normalizeTestIdKey?: boolean;
	allowCustom?: boolean;
}) {
	const [isOpen, setIsOpen] = useState(defaultOpen || selected.length > 0);
	const inputRef = useAutoFocusOnOpen(isOpen);

	const mergedItems = useMemo(() => {
		const map = new Map<string, string>();
		for (const item of items) map.set(item.key, item.label);
		for (const key of selected) {
			if (!map.has(key)) map.set(key, key);
		}
		return Array.from(map.entries()).map(([key, label]) => ({ key, label }));
	}, [items, selected]);

	return (
		<FilterSection
			title={title}
			defaultOpen={isOpen}
			onOpenChange={setIsOpen}
			loading={loading}
			testId={`${testIdPrefix}-toggle`}
		>
			{mergedItems.length === 0 && !allowCustom ? (
				<div className="text-muted-foreground px-3 py-2 text-xs">No values observed</div>
			) : (
				<SearchableCheckboxList
					items={mergedItems}
					isSelected={(k) => selected.includes(k)}
					onToggle={onToggle}
					placeholder={placeholder}
					inputRef={inputRef}
					testIdPrefix={testIdPrefix}
					normalizeTestIdKey={normalizeTestIdKey}
					allowCustom={allowCustom}
				/>
			)}
		</FilterSection>
	);
}

function RangeFilterSection({
	title,
	minValue,
	maxValue,
	minPlaceholder,
	maxPlaceholder,
	step = "any",
	onChange,
	testIdPrefix,
}: {
	title: string;
	minValue?: number;
	maxValue?: number;
	minPlaceholder: string;
	maxPlaceholder: string;
	step?: string;
	onChange: (min?: number, max?: number) => void;
	testIdPrefix: string;
}) {
	const hasVal = minValue !== undefined || maxValue !== undefined;
	return (
		<FilterSection title={title} defaultOpen={hasVal} testId={`${testIdPrefix}-toggle`}>
			<div className="grid grid-cols-2 gap-2 p-2.5">
				<Input
					type="number"
					min="0"
					step={step}
					placeholder={minPlaceholder}
					value={minValue ?? ""}
					onChange={(e) => {
						const v = e.target.value === "" ? undefined : Number(e.target.value);
						onChange(v !== undefined && !Number.isNaN(v) ? v : undefined, maxValue);
					}}
					className="h-7 text-xs"
					data-testid={`${testIdPrefix}-min`}
				/>
				<Input
					type="number"
					min="0"
					step={step}
					placeholder={maxPlaceholder}
					value={maxValue ?? ""}
					onChange={(e) => {
						const v = e.target.value === "" ? undefined : Number(e.target.value);
						onChange(minValue, v !== undefined && !Number.isNaN(v) ? v : undefined);
					}}
					className="h-7 text-xs"
					data-testid={`${testIdPrefix}-max`}
				/>
			</div>
		</FilterSection>
	);
}

export function ProxyFilterSidebar({ filters, onFiltersChange }: ProxyFilterSidebarProps) {
	const isMobile = useIsMobile();
	const [collapsed, setCollapsed] = useState(false);

	useEffect(() => {
		if (typeof window === "undefined") return;
		if (isMobile) {
			setCollapsed(true);
			return;
		}
		setCollapsed(window.localStorage.getItem(COLLAPSE_STORAGE_KEY) === "true");
	}, [isMobile]);

	const toggleCollapsed = useCallback(() => {
		setCollapsed((prev) => {
			const next = !prev;
			if (typeof window !== "undefined") {
				window.localStorage.setItem(COLLAPSE_STORAGE_KEY, String(next));
			}
			return next;
		});
	}, []);

	const { data: filterData, isLoading } = useGetProxyLogFilterDataQuery();

	const activeFilterCount = useMemo(() => {
		const excludedKeys = new Set([
			"proxy_scope",
			"start_time",
			"end_time",
			"period",
			"timezone",
			"search",
			"content_search",
			"request_id",
			"roots_only",
			"metadata_filters",
		]);
		const baseCount = Object.entries(filters).reduce((count, [key, val]) => {
			if (excludedKeys.has(key)) return count;
			if (Array.isArray(val)) return count + val.length;
			if (typeof val === "boolean") return count + 1;
			return count + (val !== undefined && val !== "" ? 1 : 0);
		}, 0);
		return baseCount + metadataFilterValueCount(filters.metadata_filters);
	}, [filters]);

	const handleReset = useCallback(() => {
		onFiltersChange({
			proxy_scope: filters.proxy_scope,
			start_time: filters.start_time,
			end_time: filters.end_time,
			period: filters.period,
			timezone: filters.timezone,
		});
	}, [filters.proxy_scope, filters.start_time, filters.end_time, filters.period, filters.timezone, onFiltersChange]);

	if (collapsed) {
		return <FilterSidebarTrigger activeFilterCount={activeFilterCount} onClick={toggleCollapsed} testId="proxy-filter-sidebar-trigger" />;
	}

	const metadataEntries = Object.entries(filterData?.metadata_keys ?? {}).sort(([a], [b]) => a.localeCompare(b));

	return (
		<div
			className="bg-card fixed inset-y-2 left-2 z-40 flex h-auto w-[calc(100vw-1rem)] max-w-72 shrink-0 flex-col rounded-md border shadow-xl md:static md:h-full md:w-64 md:max-w-none md:rounded-md md:shadow-none"
			data-testid="proxy-filter-sidebar"
		>
			<div className="flex h-11 items-center justify-between border-b pr-2 pl-5">
				<span className="text-sm font-semibold">Filters</span>
				<div className="flex items-center gap-1">
					{activeFilterCount > 0 && (
						<Button
							variant="outline"
							size="sm"
							className="text-muted-foreground h-7 px-2 text-xs"
							onClick={handleReset}
							data-testid="proxy-filter-reset-btn"
						>
							<RotateCcw className="size-3" />
							Reset
						</Button>
					)}
					<Button
						variant="ghost"
						size="icon"
						className="size-7"
						onClick={toggleCollapsed}
						title="Hide filters"
						aria-label="Hide filters"
						data-testid="proxy-filter-collapse-btn"
					>
						<PanelLeftClose className="size-4" />
					</Button>
				</div>
			</div>

			<ScrollArea className="flex flex-1 overflow-y-auto p-2 pb-0" viewportClassName="no-table">
				<div className="flex grow flex-col gap-1">
					<FilterSection title="Status" defaultOpen testId="proxy-status-filter-toggle">
						{STATUS_OPTIONS.map((opt) => (
							<CheckboxFilterItem
								key={opt.value}
								label={opt.label}
								checked={(filters.status ?? []).includes(opt.value)}
								onCheckedChange={() => onFiltersChange(toggleArrayFilter(filters, "status", opt.value))}
								testId={`proxy-status-filter-checkbox-${opt.value}`}
							/>
						))}
					</FilterSection>

					<FilterSection
						title="Disposition"
						defaultOpen={(filters.dispositions?.length ?? 0) > 0}
						testId="proxy-disposition-filter-toggle"
					>
						{DISPOSITION_OPTIONS.map((opt) => (
							<CheckboxFilterItem
								key={opt.value}
								label={opt.label}
								checked={(filters.dispositions ?? []).includes(opt.value)}
								onCheckedChange={() => onFiltersChange(toggleArrayFilter(filters, "dispositions", opt.value))}
								testId={`proxy-disposition-filter-checkbox-${opt.value}`}
							/>
						))}
					</FilterSection>

					<FilterSection
						title="Entry Channel"
						defaultOpen={(filters.entry_channels?.length ?? 0) > 0}
						testId="proxy-channel-filter-toggle"
					>
						{CHANNEL_OPTIONS.map((opt) => (
							<CheckboxFilterItem
								key={opt.value}
								label={opt.label}
								checked={(filters.entry_channels ?? []).includes(opt.value)}
								onCheckedChange={() => onFiltersChange(toggleArrayFilter(filters, "entry_channels", opt.value))}
								testId={`proxy-channel-filter-checkbox-${opt.value}`}
							/>
						))}
					</FilterSection>

					<SearchableFacetSection
						title="Target Domain"
						items={(filterData?.target_domains ?? []).map((d) => ({ key: d, label: d }))}
						selected={filters.target_domains ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "target_domains", key))}
						placeholder="Search domains..."
						testIdPrefix="proxy-domain-filter"
						loading={isLoading}
						allowCustom
					/>

					<SearchableFacetSection
						title="HTTP Method"
						items={(filterData?.http_methods ?? []).map((m) => ({ key: m, label: m }))}
						selected={filters.http_methods ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "http_methods", key))}
						placeholder="Filter method..."
						testIdPrefix="proxy-method-filter"
						loading={isLoading}
					/>

					<FilterSection title="Endpoint Path" defaultOpen={!!filters.endpoint_path} testId="proxy-endpoint-filter-toggle">
						<div className="p-2.5">
							<Input
								placeholder="e.g. :streamGenerateContent"
								value={filters.endpoint_path ?? ""}
								onChange={(e) =>
									onFiltersChange({ ...filters, endpoint_path: e.target.value ? e.target.value : undefined })
								}
								className="h-7 text-xs"
								data-testid="proxy-endpoint-path-input"
							/>
						</div>
					</FilterSection>

					<SearchableFacetSection
						title="Provider"
						items={(filterData?.providers ?? []).map((p) => ({ key: p, label: p }))}
						selected={filters.providers ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "providers", key))}
						placeholder="Search providers..."
						testIdPrefix="proxy-provider-filter"
						loading={isLoading}
					/>

					<SearchableFacetSection
						title="Model"
						items={(filterData?.models ?? []).map((m) => ({ key: m, label: m }))}
						selected={filters.models ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "models", key))}
						placeholder="Search models..."
						testIdPrefix="proxy-model-filter"
						loading={isLoading}
						allowCustom
					/>

					<SearchableFacetSection
						title="Alias"
						items={(filterData?.aliases ?? []).map((a) => ({ key: a, label: a }))}
						selected={filters.aliases ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "aliases", key))}
						placeholder="Search aliases..."
						testIdPrefix="proxy-alias-filter"
						loading={isLoading}
					/>

					<SearchableFacetSection
						title="Selected Key"
						items={(filterData?.selected_keys ?? []).map((k) => ({ key: k.id, label: k.name || k.id }))}
						selected={filters.selected_key_ids ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "selected_key_ids", key))}
						placeholder="Search keys..."
						testIdPrefix="proxy-selected-key-filter"
						loading={isLoading}
					/>

					<SearchableFacetSection
						title="Virtual Key"
						items={(filterData?.virtual_keys ?? []).map((vk) => ({ key: vk.id, label: vk.name || vk.id }))}
						selected={filters.virtual_key_ids ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "virtual_key_ids", key))}
						placeholder="Search virtual keys..."
						testIdPrefix="proxy-vk-filter"
						loading={isLoading}
					/>

					<SearchableFacetSection
						title="Routing Rule"
						items={(filterData?.routing_rules ?? []).map((r) => ({ key: r.id, label: r.name || r.id }))}
						selected={filters.routing_rule_ids ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "routing_rule_ids", key))}
						placeholder="Search routing rules..."
						testIdPrefix="proxy-routing-rule-filter"
						loading={isLoading}
					/>

					<SearchableFacetSection
						title="Matched Proxy Rule"
						items={(filterData?.matched_rules ?? []).map((r) => ({ key: r.id, label: r.name }))}
						selected={filters.matched_rule_ids ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "matched_rule_ids", key))}
						placeholder="Search matched rules..."
						testIdPrefix="proxy-matched-rule-filter"
						loading={isLoading}
					/>

					<SearchableFacetSection
						title="Block Rule"
						items={(filterData?.block_rules ?? []).map((r) => ({ key: r.id, label: r.name }))}
						selected={filters.block_rule_ids ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "block_rule_ids", key))}
						placeholder="Search block rules..."
						testIdPrefix="proxy-block-rule-filter"
						loading={isLoading}
					/>

					<SearchableFacetSection
						title="Routing Engine"
						items={(filterData?.routing_engines ?? []).map((e) => ({ key: e, label: e }))}
						selected={filters.routing_engine_used ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "routing_engine_used", key))}
						placeholder="Search engines..."
						testIdPrefix="proxy-routing-engine-filter"
						loading={isLoading}
					/>

					<SearchableFacetSection
						title="Client App"
						items={(filterData?.apps ?? []).map((a) => ({ key: a, label: a }))}
						selected={filters.apps ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "apps", key))}
						placeholder="Search apps..."
						testIdPrefix="proxy-app-filter"
						loading={isLoading}
					/>

					<SearchableFacetSection
						title="Stop Reason"
						items={(filterData?.stop_reasons ?? []).map((s) => ({ key: s, label: s }))}
						selected={filters.stop_reasons ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "stop_reasons", key))}
						placeholder="Search stop reasons..."
						testIdPrefix="proxy-stop-reason-filter"
						loading={isLoading}
					/>

					<SearchableFacetSection
						title="Tool Calls"
						items={(filterData?.tool_call_names ?? []).map((n) => ({ key: n, label: n }))}
						selected={filters.tool_call_names ?? []}
						onToggle={(key) => onFiltersChange(toggleArrayFilter(filters, "tool_call_names", key))}
						placeholder="Search tool names..."
						testIdPrefix="proxy-tool-call-filter"
						loading={isLoading}
					/>

					<FilterSection
						title="Complexity Tier"
						defaultOpen={(filters.complexity_tiers?.length ?? 0) > 0}
						testId="proxy-complexity-filter-toggle"
					>
						{COMPLEXITY_TIERS.map((tier) => (
							<CheckboxFilterItem
								key={tier}
								label={tier}
								checked={(filters.complexity_tiers ?? []).includes(tier)}
								onCheckedChange={() => onFiltersChange(toggleArrayFilter(filters, "complexity_tiers", tier))}
								testId={`proxy-complexity-checkbox-${tier.toLowerCase()}`}
							/>
						))}
					</FilterSection>

					<FilterSection
						title="Cache & Stream"
						defaultOpen={
							filters.stream !== undefined ||
							(filters.cache_hit_types?.length ?? 0) > 0 ||
							!!filters.missing_cost_only
						}
						testId="proxy-cache-stream-filter-toggle"
					>
						<CheckboxFilterItem
							label="Streaming only"
							checked={filters.stream === true}
							onCheckedChange={() =>
								onFiltersChange({ ...filters, stream: filters.stream === true ? undefined : true })
							}
							testId="proxy-stream-only-checkbox"
						/>
						<CheckboxFilterItem
							label="Non-streaming only"
							checked={filters.stream === false}
							onCheckedChange={() =>
								onFiltersChange({ ...filters, stream: filters.stream === false ? undefined : false })
							}
							testId="proxy-non-stream-only-checkbox"
						/>
						<CheckboxFilterItem
							label="Missing cost only"
							checked={filters.missing_cost_only === true}
							onCheckedChange={() =>
								onFiltersChange({ ...filters, missing_cost_only: filters.missing_cost_only ? undefined : true })
							}
							testId="proxy-missing-cost-checkbox"
						/>
						{CACHE_HIT_TYPES.map((hit) => (
							<CheckboxFilterItem
								key={hit}
								label={`Cache: ${hit}`}
								checked={(filters.cache_hit_types ?? []).includes(hit)}
								onCheckedChange={() => onFiltersChange(toggleArrayFilter(filters, "cache_hit_types", hit))}
								testId={`proxy-cache-hit-${hit}-checkbox`}
							/>
						))}
					</FilterSection>

					<RangeFilterSection
						title="Latency (ms)"
						minValue={filters.min_latency}
						maxValue={filters.max_latency}
						minPlaceholder="Min ms"
						maxPlaceholder="Max ms"
						onChange={(min_latency, max_latency) => onFiltersChange({ ...filters, min_latency, max_latency })}
						testIdPrefix="proxy-latency-range"
					/>

					<RangeFilterSection
						title="Tokens"
						minValue={filters.min_tokens}
						maxValue={filters.max_tokens}
						minPlaceholder="Min tokens"
						maxPlaceholder="Max tokens"
						step="1"
						onChange={(min_tokens, max_tokens) => onFiltersChange({ ...filters, min_tokens, max_tokens })}
						testIdPrefix="proxy-tokens-range"
					/>

					<RangeFilterSection
						title="Cost (USD)"
						minValue={filters.min_cost}
						maxValue={filters.max_cost}
						minPlaceholder="Min $"
						maxPlaceholder="Max $"
						step="0.0001"
						onChange={(min_cost, max_cost) => onFiltersChange({ ...filters, min_cost, max_cost })}
						testIdPrefix="proxy-cost-range"
					/>

					{metadataEntries.map(([metaKey, values]) => {
						const selectedMeta = filters.metadata_filters?.[metaKey] ?? [];
						return (
							<SearchableFacetSection
								key={metaKey}
								title={`Metadata: ${metaKey}`}
								items={values.map((v) => ({ key: v, label: v }))}
								selected={selectedMeta}
								onToggle={(value) => {
									const nextMeta = toggleMetadataFilterValue(filters.metadata_filters, metaKey, value);
									onFiltersChange({ ...filters, metadata_filters: nextMeta });
								}}
								placeholder={`Search ${metaKey}...`}
								testIdPrefix={`proxy-meta-${metaKey}`}
							/>
						);
					})}
				</div>
			</ScrollArea>
		</div>
	);
}
