import { Card, CardContent } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import type { ProxyLogStats } from "@/lib/types/proxyControl";
import { Activity, AlertTriangle, CheckCircle2, Clock, ShieldBan } from "lucide-react";

interface ProxyMetricStripProps {
	stats?: ProxyLogStats;
	loading?: boolean;
}

export function ProxyMetricStrip({ stats, loading }: ProxyMetricStripProps) {
	const total = stats?.total_requests ?? 0;
	const allowed = (stats?.routed_count ?? 0) + (stats?.passthrough_count ?? 0) + (stats?.tunneled_count ?? 0);
	const blocked = stats?.blocked_count ?? 0;
	const errors = stats?.error_count ?? 0;
	const avgLatency = stats?.average_latency ?? 0;

	const tiles = [
		{
			label: "Total Traffic",
			value: total.toLocaleString(),
			subtext: `${stats?.routed_count ?? 0} routed · ${stats?.passthrough_count ?? 0} passthrough · ${stats?.tunneled_count ?? 0} tunneled`,
			icon: Activity,
			tone: "text-foreground",
			testId: "proxy-stat-total",
		},
		{
			label: "Allowed / Routed",
			value: allowed.toLocaleString(),
			subtext: `${stats?.success_count ?? 0} succeeded`,
			icon: CheckCircle2,
			tone: "text-emerald-600 dark:text-emerald-400",
			testId: "proxy-stat-allowed",
		},
		{
			label: "Blocked",
			value: blocked.toLocaleString(),
			subtext: total > 0 ? `${((blocked / total) * 100).toFixed(1)}% of traffic` : "Default-allow active",
			icon: ShieldBan,
			tone: "text-amber-600 dark:text-amber-400",
			testId: "proxy-stat-blocked",
		},
		{
			label: "Errors",
			value: errors.toLocaleString(),
			subtext: total > 0 ? `${((errors / total) * 100).toFixed(1)}% error rate` : "No errors",
			icon: AlertTriangle,
			tone: "text-destructive",
			testId: "proxy-stat-errors",
		},
		{
			label: "Avg Latency",
			value: `${avgLatency.toFixed(1)} ms`,
			subtext: `${formatBytes(stats?.total_bytes ?? 0)} transferred`,
			icon: Clock,
			tone: "text-foreground",
			testId: "proxy-stat-latency",
		},
	];

	return (
		<div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5" data-testid="proxy-metric-strip">
			{tiles.map((tile) => {
				const Icon = tile.icon;
				return (
					<Card key={tile.testId} className="shadow-none" data-testid={tile.testId}>
						<CardContent className="p-3.5">
							<div className="flex items-center justify-between gap-2">
								<span className="text-muted-foreground text-xs font-medium">{tile.label}</span>
								<Icon className="text-muted-foreground h-3.5 w-3.5 shrink-0" />
							</div>
							{loading ? (
								<Skeleton className="mt-2 h-6 w-20" />
							) : (
								<div className={`mt-1.5 text-xl font-semibold tabular-nums ${tile.tone}`}>{tile.value}</div>
							)}
							<div className="text-muted-foreground mt-1 truncate text-[11px]">{tile.subtext}</div>
						</CardContent>
					</Card>
				);
			})}
		</div>
	);
}

function formatBytes(bytes: number): string {
	if (!bytes || bytes <= 0) return "0 B";
	if (bytes < 1024) return `${bytes} B`;
	if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
	if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
	return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}
