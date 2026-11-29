import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import type { ProxyDisposition, ProxyEntryChannel, ProxyLogFilterData, ProxyLogStatus } from "@/lib/types/proxyControl";
import { RotateCcw, Search } from "lucide-react";

export type TimeRangePreset = "15m" | "1h" | "24h" | "7d" | "all";

export interface ProxyDashboardFilterState {
	search: string;
	timeRange: TimeRangePreset;
	status: ProxyLogStatus | "all";
	entryChannel: ProxyEntryChannel | "all";
	disposition: ProxyDisposition | "all";
	targetDomain: string;
	httpMethod: string;
}

interface ProxyFilterBarProps {
	value: ProxyDashboardFilterState;
	filterData?: ProxyLogFilterData;
	onChange: (patch: Partial<ProxyDashboardFilterState>) => void;
	onReset: () => void;
}

const DEFAULT_DOMAINS: string[] = [];
const DEFAULT_METHODS = ["GET", "POST", "PUT", "DELETE", "PATCH", "CONNECT", "OPTIONS"];

export function ProxyFilterBar({ value, filterData, onChange, onReset }: ProxyFilterBarProps) {
	const domainOptions = filterData?.target_domains?.length ? filterData.target_domains : DEFAULT_DOMAINS;
	const methodOptions = filterData?.http_methods?.length ? filterData.http_methods : DEFAULT_METHODS;

	const hasActiveFilters =
		Boolean(value.search) ||
		value.timeRange !== "24h" ||
		value.status !== "all" ||
		value.entryChannel !== "all" ||
		value.disposition !== "all" ||
		value.targetDomain !== "all" ||
		value.httpMethod !== "all";

	return (
		<div className="flex flex-wrap items-center gap-2" data-testid="proxy-filter-bar">
			<div className="relative min-w-[210px] flex-1 sm:max-w-xs">
				<Search className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2" />
				<Input
					value={value.search}
					onChange={(e) => onChange({ search: e.target.value })}
					placeholder="Search path, domain, model, rule..."
					className="h-8 pl-8 text-xs"
					data-testid="proxy-filter-search"
				/>
			</div>

			<Select value={value.timeRange} onValueChange={(v) => onChange({ timeRange: v as TimeRangePreset })}>
				<SelectTrigger className="h-8 w-[124px] text-xs" data-testid="proxy-filter-time">
					<SelectValue />
				</SelectTrigger>
				<SelectContent>
					<SelectItem value="15m">Last 15m</SelectItem>
					<SelectItem value="1h">Last 1h</SelectItem>
					<SelectItem value="24h">Last 24h</SelectItem>
					<SelectItem value="7d">Last 7d</SelectItem>
					<SelectItem value="all">All time</SelectItem>
				</SelectContent>
			</Select>

			<Select value={value.status} onValueChange={(v) => onChange({ status: v as ProxyLogStatus | "all" })}>
				<SelectTrigger className="h-8 w-[124px] text-xs" data-testid="proxy-filter-status">
					<SelectValue placeholder="Status" />
				</SelectTrigger>
				<SelectContent>
					<SelectItem value="all">All Status</SelectItem>
					<SelectItem value="success">Success</SelectItem>
					<SelectItem value="blocked">Blocked</SelectItem>
					<SelectItem value="error">Error</SelectItem>
					<SelectItem value="cancelled">Cancelled</SelectItem>
				</SelectContent>
			</Select>

			<Select value={value.entryChannel} onValueChange={(v) => onChange({ entryChannel: v as ProxyEntryChannel | "all" })}>
				<SelectTrigger className="h-8 w-[144px] text-xs" data-testid="proxy-filter-channel">
					<SelectValue placeholder="Channel" />
				</SelectTrigger>
				<SelectContent>
					<SelectItem value="all">All Channels</SelectItem>
					<SelectItem value="inference">Inference</SelectItem>
					<SelectItem value="chat">Chat</SelectItem>
					<SelectItem value="passthrough">Passthrough</SelectItem>
					<SelectItem value="forward_proxy">Forward Proxy</SelectItem>
				</SelectContent>
			</Select>

			<Select value={value.disposition} onValueChange={(v) => onChange({ disposition: v as ProxyDisposition | "all" })}>
				<SelectTrigger className="h-8 w-[138px] text-xs" data-testid="proxy-filter-disposition">
					<SelectValue placeholder="Disposition" />
				</SelectTrigger>
				<SelectContent>
					<SelectItem value="all">All Dispositions</SelectItem>
					<SelectItem value="routed">Routed</SelectItem>
					<SelectItem value="passthrough">Passthrough</SelectItem>
					<SelectItem value="tunneled">Tunneled</SelectItem>
					<SelectItem value="blocked">Blocked</SelectItem>
					<SelectItem value="error">Error</SelectItem>
				</SelectContent>
			</Select>

			<Select value={value.targetDomain} onValueChange={(v) => onChange({ targetDomain: v })}>
				<SelectTrigger className="h-8 w-[160px] text-xs" data-testid="proxy-filter-domain">
					<SelectValue placeholder="All Domains" />
				</SelectTrigger>
				<SelectContent>
					<SelectItem value="all">All Domains</SelectItem>
					{domainOptions.map((domain) => (
						<SelectItem key={domain} value={domain} className="font-mono text-xs">
							{domain}
						</SelectItem>
					))}
				</SelectContent>
			</Select>

			<Select value={value.httpMethod} onValueChange={(v) => onChange({ httpMethod: v })}>
				<SelectTrigger className="h-8 w-[120px] text-xs" data-testid="proxy-filter-method">
					<SelectValue placeholder="All Methods" />
				</SelectTrigger>
				<SelectContent>
					<SelectItem value="all">All Methods</SelectItem>
					{methodOptions.map((method) => (
						<SelectItem key={method} value={method} className="font-mono text-xs">
							{method}
						</SelectItem>
					))}
				</SelectContent>
			</Select>

			{hasActiveFilters && (
				<Button variant="ghost" size="sm" className="h-8 px-2 text-xs" onClick={onReset} data-testid="proxy-filter-reset">
					<RotateCcw className="mr-1 h-3.5 w-3.5" />
					Reset
				</Button>
			)}
		</div>
	);
}
