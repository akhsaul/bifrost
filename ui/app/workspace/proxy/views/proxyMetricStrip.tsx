import {
	averaged,
	formatCount,
	muted,
	negative,
	positive,
	RatioBar,
	Sparkline,
	StackedBar,
	toneClass,
	warning,
} from "@/app/workspace/logs/views/metricStrip";
import {
	buildSparkPoints,
	formatMs,
	metricsState,
	type SeriesPoint,
	weightedP95,
	windowTrend,
} from "@/app/workspace/logs/views/metricStrip.utils";
import { MetricSegment, MetricStripCard, MetricTooltipBody, MetricTooltipRow, MetricTrailing, MetricUnit } from "@/components/metricStrip";
import type {
	ProxyCostHistogramResponse,
	ProxyLatencyHistogramResponse,
	ProxyLogsHistogramResponse,
	ProxyLogStats,
	ProxyTokenHistogramResponse,
} from "@/lib/types/proxyControl";
import { COMPACT_NUMBER_FORMAT, formatCurrencyNumber } from "@/lib/utils/numbers";
import NumberFlow from "@number-flow/react";
import { useMemo } from "react";

interface ProxyMetricStripProps {
	stats?: ProxyLogStats;
	histogram?: ProxyLogsHistogramResponse;
	tokenHistogram?: ProxyTokenHistogramResponse;
	costHistogram?: ProxyCostHistogramResponse;
	latencyHistogram?: ProxyLatencyHistogramResponse;
	loading?: boolean;
	error?: unknown;
}

const FOOTER_NUMBER_FORMAT = { ...COMPACT_NUMBER_FORMAT, maximumFractionDigits: 1 } as const;

export function ProxyMetricStrip({
	stats,
	histogram,
	tokenHistogram,
	costHistogram,
	latencyHistogram,
	loading,
	error,
}: ProxyMetricStripProps) {
	const state = metricsState(stats ? { total_requests: stats.total_requests } : undefined, loading ?? false, error);

	const buckets = useMemo(() => histogram?.buckets ?? [], [histogram]);
	const requestPoints = useMemo(
		() => buildSparkPoints(buckets.map<SeriesPoint>((b) => ({ timestamp: b.timestamp, value: b.count }))),
		[buckets],
	);
	const errorPoints = useMemo(
		() => buildSparkPoints(buckets.map<SeriesPoint>((b) => ({ timestamp: b.timestamp, value: b.error + (b.cancelled ?? 0) }))),
		[buckets],
	);
	const costPoints = useMemo(
		() => buildSparkPoints((costHistogram?.buckets ?? []).map<SeriesPoint>((b) => ({ timestamp: b.timestamp, value: b.total_cost }))),
		[costHistogram],
	);
	const latencyPoints = useMemo(
		() => buildSparkPoints((latencyHistogram?.buckets ?? []).map<SeriesPoint>((b) => ({ timestamp: b.timestamp, value: b.avg_latency }))),
		[latencyHistogram],
	);
	const latencyP95Points = useMemo(
		() => buildSparkPoints((latencyHistogram?.buckets ?? []).map<SeriesPoint>((b) => ({ timestamp: b.timestamp, value: b.p95_latency }))),
		[latencyHistogram],
	);
	const p95Latency = useMemo(() => weightedP95(latencyHistogram?.buckets ?? []), [latencyHistogram]);
	const averageLatency = stats?.average_latency ?? 0;

	const totalRequests = stats?.total_requests ?? 0;
	const successCount = stats?.success_count ?? 0;
	const blockedCount = stats?.blocked_count ?? 0;
	const errorCount = stats?.error_count ?? 0;
	const allowedCount = (stats?.routed_count ?? 0) + (stats?.passthrough_count ?? 0) + (stats?.tunneled_count ?? 0);
	const successRate = totalRequests > 0 ? (successCount / totalRequests) * 100 : 0;

	const promptTokens = stats?.prompt_tokens ?? 0;
	const completionTokens = stats?.completion_tokens ?? 0;
	const totalTokens = stats?.total_tokens ?? promptTokens + completionTokens;
	const tokenSplitSum = promptTokens + completionTokens;

	const totalCost = stats?.total_cost ?? 0;
	const costPerRequest = totalRequests > 0 ? totalCost / totalRequests : 0;

	const requestsSignal = useMemo(() => windowTrend(requestPoints.map((p) => p.value)), [requestPoints]);

	return (
		<div className="@container/metric-strip shrink-0" data-testid="proxy-metric-strip">
			<MetricStripCard className="grid-cols-2 @4xl/metric-strip:grid-cols-5" loading={loading} testId="proxy-metric-strip-card">
				<MetricSegment
					state={state}
					title="Total Traffic"
					testId="proxy-stat-total"
					footer={
						<>
							<Sparkline
								points={requestPoints}
								bucketSizeSeconds={histogram?.bucket_size_seconds}
								className={toneClass[requestsSignal.tone]}
								rows={(point, index) => (
									<>
										<MetricTooltipRow name="Requests">{averaged(point, formatCount(point.value))}</MetricTooltipRow>
										{errorPoints[index] && errorPoints[index].value > 0 && (
											<MetricTooltipRow name="Failed" className={negative}>
												{averaged(point, formatCount(errorPoints[index].value))}
											</MetricTooltipRow>
										)}
										<MetricTooltipRow name="Routed">{formatCount(stats?.routed_count ?? 0)}</MetricTooltipRow>
										<MetricTooltipRow name="Passthrough">{formatCount(stats?.passthrough_count ?? 0)}</MetricTooltipRow>
										<MetricTooltipRow name="Tunneled">{formatCount(stats?.tunneled_count ?? 0)}</MetricTooltipRow>
									</>
								)}
							/>
							<MetricTrailing className={muted}>
								<span data-testid="proxy-stat-allowed">{formatCount(allowedCount)}</span>
								{" Allowed / Routed"}
							</MetricTrailing>
						</>
					}
				>
					<NumberFlow value={totalRequests} format={COMPACT_NUMBER_FORMAT} />
				</MetricSegment>

				<MetricSegment
					state={state}
					title="Success Rate"
					testId="proxy-stat-success"
					footer={
						<>
							<RatioBar
								percent={successRate}
								tooltip={
									<MetricTooltipBody heading="Traffic Outcomes">
										<MetricTooltipRow name="Succeeded" className={positive}>
											{formatCount(successCount)}
										</MetricTooltipRow>
										<MetricTooltipRow name="Blocked">{formatCount(blockedCount)}</MetricTooltipRow>
										<MetricTooltipRow name="Errors" className={negative}>
											{formatCount(errorCount)}
										</MetricTooltipRow>
										<MetricTooltipRow name="Transferred">{formatBytes(stats?.total_bytes ?? 0)}</MetricTooltipRow>
									</MetricTooltipBody>
								}
							/>
							<MetricTrailing className={muted}>
								<span data-testid="proxy-stat-blocked">{formatCount(blockedCount)}</span> Blocked ·{" "}
								<span data-testid="proxy-stat-errors" className={errorCount > 0 ? negative : undefined}>
									{formatCount(errorCount)}
								</span>{" "}
								Errors
							</MetricTrailing>
						</>
					}
				>
					<NumberFlow value={successRate} format={{ minimumFractionDigits: 2, maximumFractionDigits: 2 }} />
					<MetricUnit>%</MetricUnit>
				</MetricSegment>

				<MetricSegment
					state={state}
					title="Avg Latency"
					testId="proxy-stat-latency"
					footer={
						<>
							<Sparkline
								points={latencyPoints}
								bucketSizeSeconds={latencyHistogram?.bucket_size_seconds}
								className={warning}
								rows={(point, index) => (
									<>
										<MetricTooltipRow name="Average">{averaged(point, formatMs(point.value))}</MetricTooltipRow>
										{latencyP95Points[index] && (
											<MetricTooltipRow name="p95">{averaged(point, formatMs(latencyP95Points[index].value))}</MetricTooltipRow>
										)}
									</>
								)}
							/>
							{p95Latency !== undefined && (
								<MetricTrailing testId="proxy-metric-trailing-latency" className={muted}>
									{`~${Math.round(p95Latency)} ms p95`}
								</MetricTrailing>
							)}
						</>
					}
				>
					<span>{`${averageLatency.toFixed(1)} ms`}</span>
				</MetricSegment>

				<MetricSegment
					state={state}
					title="Total Tokens"
					testId="proxy-stat-tokens"
					footer={
						<>
							<StackedBar
								first={promptTokens}
								second={completionTokens}
								tooltip={
									<MetricTooltipBody heading="Token Split">
										<MetricTooltipRow name="Input" className="text-chart-token-input">
											{`${formatCount(promptTokens)}${tokenSplitSum > 0 ? ` (${((promptTokens / tokenSplitSum) * 100).toFixed(1)}%)` : ""}`}
										</MetricTooltipRow>
										<MetricTooltipRow name="Output" className="text-chart-token-output">
											{`${formatCount(completionTokens)}${tokenSplitSum > 0 ? ` (${((completionTokens / tokenSplitSum) * 100).toFixed(1)}%)` : ""}`}
										</MetricTooltipRow>
										<MetricTooltipRow name="Buckets">
											{formatCount(tokenHistogram?.buckets?.length ?? 0)}
										</MetricTooltipRow>
									</MetricTooltipBody>
								}
							/>
							<MetricTrailing className={muted}>
								<NumberFlow value={promptTokens} format={FOOTER_NUMBER_FORMAT} />
								{"/"}
								<NumberFlow value={completionTokens} format={FOOTER_NUMBER_FORMAT} />
							</MetricTrailing>
						</>
					}
				>
					<NumberFlow value={totalTokens} format={COMPACT_NUMBER_FORMAT} />
				</MetricSegment>

				<MetricSegment
					state={state}
					title="Total Cost"
					testId="proxy-stat-cost"
					footer={
						<>
							<Sparkline
								points={costPoints}
								bucketSizeSeconds={costHistogram?.bucket_size_seconds}
								className={muted}
								rows={(point) => (
									<MetricTooltipRow name="Cost">{averaged(point, formatCurrencyNumber(point.value))}</MetricTooltipRow>
								)}
							/>
							<MetricTrailing className={muted}>
								{costPerRequest > 0 ? `${formatCurrencyNumber(costPerRequest)}/req` : formatBytes(stats?.total_bytes ?? 0)}
							</MetricTrailing>
						</>
					}
				>
					<NumberFlow value={totalCost} format={{ ...COMPACT_NUMBER_FORMAT, style: "currency", currency: "USD" }} />
				</MetricSegment>
			</MetricStripCard>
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
