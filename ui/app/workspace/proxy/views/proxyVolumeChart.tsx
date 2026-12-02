import { LogsVolumeChart } from "@/app/workspace/logs/views/logsVolumeChart";
import { CHART_COLORS } from "@/app/workspace/dashboard/utils/chartUtils";
import { Card } from "@/components/ui/card";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Skeleton } from "@/components/ui/skeleton";
import { getLocale } from "@/lib/i18n";
import type {
	ProxyCostHistogramResponse,
	ProxyLatencyHistogramResponse,
	ProxyLogsHistogramResponse,
} from "@/lib/types/proxyControl";
import { formatCurrencyNumber } from "@/lib/utils/numbers";
import { ChevronDown } from "lucide-react";
import { useState } from "react";
import { Bar, BarChart, CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";

type ProxyChartMode = "volume" | "cost" | "latency";

interface ProxyVolumeChartProps {
	histogram?: ProxyLogsHistogramResponse | null;
	costHistogram?: ProxyCostHistogramResponse | null;
	latencyHistogram?: ProxyLatencyHistogramResponse | null;
	loading?: boolean;
	startTime: number;
	endTime: number;
	period?: string;
	isZoomed?: boolean;
	onTimeRangeChange: (startTime: number, endTime: number) => void;
	onResetZoom?: () => void;
	isOpen: boolean;
	onOpenChange: (open: boolean) => void;
}

function formatBucketLabel(timestamp: string, bucketSizeSeconds?: number): string {
	const d = new Date(timestamp);
	const locale = getLocale();
	if ((bucketSizeSeconds ?? 0) >= 86400) {
		return d.toLocaleDateString(locale, { month: "short", day: "numeric" });
	}
	return d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit", hour12: false });
}

export function ProxyVolumeChart({
	histogram = null,
	costHistogram = null,
	latencyHistogram = null,
	loading = false,
	startTime,
	endTime,
	period,
	isZoomed,
	onTimeRangeChange,
	onResetZoom,
	isOpen,
	onOpenChange,
}: ProxyVolumeChartProps) {
	const [chartMode, setChartMode] = useState<ProxyChartMode>("volume");

	return (
		<div className="flex flex-col gap-1.5" data-testid="proxy-volume-chart-container">
			<div className="flex items-center justify-end gap-1">
				{(["volume", "cost", "latency"] as const).map((mode) => (
					<button
						key={mode}
						type="button"
						data-testid={`proxy-chart-mode-${mode}`}
						onClick={() => {
							setChartMode(mode);
							if (!isOpen) onOpenChange(true);
						}}
						className={`rounded px-2 py-0.5 text-xs font-medium capitalize transition-colors ${
							chartMode === mode
								? "bg-primary text-primary-foreground"
								: "text-muted-foreground hover:bg-muted hover:text-foreground"
						}`}
					>
						{mode}
					</button>
				))}
			</div>

			{chartMode === "volume" ? (
				<LogsVolumeChart
					data={histogram}
					loading={loading}
					startTime={startTime}
					endTime={endTime}
					period={period}
					isZoomed={isZoomed}
					onTimeRangeChange={onTimeRangeChange}
					onResetZoom={onResetZoom}
					isOpen={isOpen}
					onOpenChange={onOpenChange}
				/>
			) : (
				<Card className="rounded-sm px-2 py-2 shadow-none">
					<Collapsible open={isOpen} onOpenChange={onOpenChange}>
						<div className="flex items-center justify-between">
							<CollapsibleTrigger className="flex items-center gap-2 hover:opacity-80">
								<ChevronDown
									className={`text-muted-foreground h-4 w-4 transition-transform duration-200 ${isOpen ? "" : "-rotate-90"}`}
								/>
								<span className="text-muted-foreground text-sm font-medium">
									{chartMode === "cost" ? "Cost Over Time (USD)" : "Latency Percentiles (ms)"}
								</span>
							</CollapsibleTrigger>
						</div>
						<CollapsibleContent className="data-[state=closed]:animate-collapse-up data-[state=open]:animate-collapse-down overflow-hidden">
							<div className="mt-2 h-32 select-none">
								{loading ? (
									<Skeleton className="h-full w-full" />
								) : chartMode === "cost" ? (
									<ResponsiveContainer width="100%" height="100%" initialDimension={{ width: 1, height: 1 }}>
										<BarChart
											data={(costHistogram?.buckets ?? []).map((b) => ({
												...b,
												label: formatBucketLabel(b.timestamp, costHistogram?.bucket_size_seconds),
											}))}
											margin={{ top: 6, right: 8, left: 8, bottom: 0 }}
										>
											<CartesianGrid strokeDasharray="3 3" vertical={false} className="stroke-zinc-200 dark:stroke-zinc-700" />
											<XAxis dataKey="label" tick={{ fontSize: 11, className: "fill-zinc-500" }} tickLine={false} axisLine={false} />
											<YAxis
												tick={{ fontSize: 11, className: "fill-zinc-500" }}
												tickLine={false}
												axisLine={false}
												width={48}
												tickFormatter={(v) => formatCurrencyNumber(Number(v))}
											/>
											<Tooltip
												formatter={(value) => formatCurrencyNumber(Number(value ?? 0))}
												labelClassName="text-xs"
											/>
											<Bar dataKey="total_cost" name="Total Cost" fill={CHART_COLORS.cost} radius={[2, 2, 0, 0]} isAnimationActive={false} />
										</BarChart>
									</ResponsiveContainer>
								) : (
									<ResponsiveContainer width="100%" height="100%" initialDimension={{ width: 1, height: 1 }}>
										<LineChart
											data={(latencyHistogram?.buckets ?? []).map((b) => ({
												...b,
												label: formatBucketLabel(b.timestamp, latencyHistogram?.bucket_size_seconds),
											}))}
											margin={{ top: 6, right: 8, left: 8, bottom: 0 }}
										>
											<CartesianGrid strokeDasharray="3 3" vertical={false} className="stroke-zinc-200 dark:stroke-zinc-700" />
											<XAxis dataKey="label" tick={{ fontSize: 11, className: "fill-zinc-500" }} tickLine={false} axisLine={false} />
											<YAxis
												tick={{ fontSize: 11, className: "fill-zinc-500" }}
												tickLine={false}
												axisLine={false}
												width={44}
												tickFormatter={(v) => `${Math.round(Number(v))}ms`}
											/>
											<Tooltip
												formatter={(value) => `${Number(value ?? 0).toFixed(1)} ms`}
												labelClassName="text-xs"
											/>
											<Line
												type="monotone"
												dataKey="avg_latency"
												name="Avg"
												stroke={CHART_COLORS.promptTokens}
												strokeWidth={1.5}
												dot={false}
												isAnimationActive={false}
											/>
											<Line
												type="monotone"
												dataKey="p95_latency"
												name="p95"
												stroke={CHART_COLORS.cost}
												strokeWidth={1.5}
												dot={false}
												isAnimationActive={false}
											/>
										</LineChart>
									</ResponsiveContainer>
								)}
							</div>
						</CollapsibleContent>
					</Collapsible>
				</Card>
			)}
		</div>
	);
}
