import { LogDetailView } from "@/app/workspace/logs/sheets/logDetailView";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useGetProxyLogQuery, useGetProxyLogTraceQuery } from "@/lib/store";
import type { LogEntry } from "@/lib/types/logs";
import type { ProxyLog } from "@/lib/types/proxyControl";
import { Loader2, ShieldBan, Trash2 } from "lucide-react";
import { useMemo } from "react";

interface ProxyLogDetailSheetProps {
	log: ProxyLog | null;
	open: boolean;
	onOpenChange: (open: boolean) => void;
	onQuickBlock?: (log: ProxyLog) => void;
	onDelete?: (log: ProxyLog) => void;
	onFilterByParentRequestId?: (parentRequestId: string) => void;
	onOpenLog?: (logId: string) => void;
}

export function proxyLogToLogEntry(log: ProxyLog): LogEntry {
	const objectType =
		log.object_type || (log.entry_channel === "passthrough" ? (log.stream ? "passthrough_stream" : "passthrough") : "chat.completion");
	const totalTokens = log.total_tokens ?? log.token_usage?.total_tokens ?? 0;
	const promptTokens = log.prompt_tokens ?? log.token_usage?.prompt_tokens ?? 0;
	const completionTokens = log.completion_tokens ?? log.token_usage?.completion_tokens ?? 0;
	const cachedReadTokens = log.cached_read_tokens ?? log.token_usage?.prompt_tokens_details?.cached_read_tokens ?? 0;

	return {
		id: log.id,
		object: objectType,
		is_passthrough: log.is_passthrough ?? log.entry_channel === "passthrough",
		parent_request_id: log.parent_request_id,
		timestamp: log.timestamp,
		created_at: log.created_at,
		provider: log.provider ?? "",
		model: log.model ?? "",
		alias: log.alias,
		served_model: log.served_model,
		number_of_retries: log.number_of_retries ?? 0,
		fallback_index: log.fallback_index ?? 0,
		selected_key_id: log.selected_key_id,
		selected_key: log.selected_key as LogEntry["selected_key"],
		virtual_key_id: log.virtual_key_id,
		virtual_key: log.virtual_key,
		routing_rule_id: log.routing_rule_id,
		routing_rule: log.routing_rule,
		model_router_id: log.model_router_id,
		model_router_name: log.model_router_name,
		routing_engines_used: log.routing_engines_used,
		complexity_tier: log.complexity_tier,
		complexity_mechanism: log.complexity_mechanism,
		app: log.app,
		user_agent: log.user_agent,
		client_ip: log.client_ip,
		plugin_logs: log.plugin_logs,
		input_history: log.input_history ?? [],
		responses_input_history: log.responses_input_history ?? [],
		output_message: log.output_message,
		responses_output: log.responses_output,
		content_summary: log.content_summary,
		params: log.params,
		tools: log.tools,
		tool_calls: log.tool_calls,
		tool_call_names: log.tool_call_names,
		latency: log.latency,
		upstream_latency: log.upstream_latency,
		overhead_latency: log.overhead_latency,
		token_usage:
			log.token_usage ??
			(totalTokens > 0 || promptTokens > 0 || completionTokens > 0
				? {
						prompt_tokens: promptTokens,
						completion_tokens: completionTokens,
						total_tokens: totalTokens,
						...(cachedReadTokens > 0
							? { prompt_tokens_details: { cached_read_tokens: cachedReadTokens, cached_write_tokens: 0 } }
							: {}),
					}
				: undefined),
		cost: log.cost,
		cost_breakdown:
			log.cost_breakdown ??
			(log.cost !== undefined
				? {
						total_cost: log.cost,
						input_cost: log.input_cost ?? 0,
						output_cost: log.output_cost ?? 0,
						additional_cost: log.additional_cost ?? 0,
					}
				: undefined),
		cache_debug: log.cache_debug,
		guardrail_debug: log.guardrail_debug,
		routing_metadata: log.routing_metadata,
		status: log.status === "blocked" ? "error" : log.status,
		stop_reason: log.stop_reason,
		error_details:
			log.error_details ??
			(log.error_message
				? {
						is_bifrost_error: false,
						status_code: log.status_code,
						error: { message: log.error_message },
					}
				: undefined),
		stream: log.stream,
		raw_request: log.raw_request,
		raw_response: log.raw_response,
		passthrough_request_body: log.request_body,
		passthrough_response_body: log.response_body,
		content_hidden: log.content_hidden,
		is_large_payload_request: log.is_large_payload_request,
		is_large_payload_response: log.is_large_payload_response,
		metadata: log.metadata,
	};
}

function HeadersCard({ title, headers }: { title: string; headers?: Record<string, string> }) {
	const entries = Object.entries(headers ?? {});
	return (
		<Card className="shadow-none">
			<CardHeader className="pb-2">
				<CardTitle className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">{title}</CardTitle>
			</CardHeader>
			<CardContent>
				{entries.length === 0 ? (
					<p className="text-muted-foreground text-xs">No headers captured.</p>
				) : (
					<div className="space-y-1 font-mono text-xs">
						{entries.map(([k, v]) => (
							<div key={k} className="grid grid-cols-[minmax(110px,auto)_1fr] gap-2 border-b border-border/40 py-1 last:border-b-0">
								<span className="text-muted-foreground font-medium">{k}:</span>
								<span className="break-all">{v}</span>
							</div>
						))}
					</div>
				)}
			</CardContent>
		</Card>
	);
}

export function ProxyLogDetailSheet({
	log,
	open,
	onOpenChange,
	onQuickBlock,
	onDelete,
	onFilterByParentRequestId,
	onOpenLog,
}: ProxyLogDetailSheetProps) {
	const { data: fullLog, isLoading } = useGetProxyLogQuery(log?.id ?? "", {
		skip: !open || !log?.id,
	});
	const { data: traceData } = useGetProxyLogTraceQuery(log?.id ?? "", {
		skip: !open || !log?.id,
	});

	const displayLog = fullLog && fullLog.id === log?.id ? fullLog : log;

	const fallbackChain = useMemo(() => {
		const rawAttempts = Array.isArray(traceData?.attempts) ? traceData.attempts : [];
		if (rawAttempts.length > 1) {
			return rawAttempts.map(proxyLogToLogEntry);
		}
		return [];
	}, [traceData]);

	if (!log || !displayLog) return null;

	const logEntry = proxyLogToLogEntry(displayLog);

	return (
		<Sheet open={open} onOpenChange={onOpenChange}>
			<SheetContent
				className="border-secondary flex w-full flex-col gap-3 overflow-y-auto border p-4 sm:max-w-[65%] 2xl:max-w-[50%]"
				data-testid="proxy-log-detail-sheet"
			>
				<SheetHeader className="space-y-2 border-b pb-3">
					<div className="flex flex-wrap items-center justify-between gap-2 pr-6">
						<div className="flex flex-wrap items-center gap-2">
							<Badge variant="outline" className="font-mono text-xs">
								{displayLog.http_method}
							</Badge>
							<Badge variant={displayLog.status === "success" ? "secondary" : "destructive"} className="capitalize">
								{displayLog.status}
							</Badge>
							<Badge variant="outline" className="capitalize">
								{displayLog.disposition}
							</Badge>
							<Badge variant="outline" className="capitalize">
								{displayLog.entry_channel.replace("_", " ")}
							</Badge>
							{displayLog.status_code > 0 && (
								<span className="text-muted-foreground font-mono text-xs">{displayLog.status_code}</span>
							)}
						</div>
						<div className="flex items-center gap-2">
							{onQuickBlock && (
								<Button
									size="sm"
									variant="outline"
									onClick={() => onQuickBlock(displayLog)}
									data-testid="proxy-detail-quick-block-btn"
								>
									<ShieldBan className="mr-1.5 h-3.5 w-3.5" />
									Quick Block
								</Button>
							)}
							{onDelete && (
								<Button
									size="sm"
									variant="outline"
									className="text-destructive hover:text-destructive"
									onClick={() => onDelete(displayLog)}
									data-testid="proxy-detail-delete-btn"
								>
									<Trash2 className="mr-1.5 h-3.5 w-3.5" />
									Delete
								</Button>
							)}
						</div>
					</div>
					<SheetTitle className="font-mono text-sm break-all">
						{displayLog.target_domain}
						{displayLog.endpoint_path}
					</SheetTitle>
					<SheetDescription className="font-mono text-xs">ID: {displayLog.id}</SheetDescription>
				</SheetHeader>

				{isLoading && !fullLog ? (
					<div className="flex items-center justify-center py-12">
						<Loader2 className="text-muted-foreground h-5 w-5 animate-spin" />
					</div>
				) : (
					<Tabs defaultValue="llm" className="flex flex-1 flex-col gap-3">
						<TabsList className="w-fit">
							<TabsTrigger value="llm" data-testid="proxy-detail-tab-llm">
								LLM &amp; Payload
							</TabsTrigger>
							<TabsTrigger value="network" data-testid="proxy-detail-tab-network">
								Network &amp; Policy
							</TabsTrigger>
						</TabsList>

						<TabsContent value="llm" className="mt-0 flex-1 space-y-4">
							<LogDetailView
								log={logEntry}
								variant="embedded"
								fallbackChainOverride={fallbackChain}
								onFilterByParentRequestId={onFilterByParentRequestId}
								onOpenLog={onOpenLog}
							/>
						</TabsContent>

						<TabsContent value="network" className="mt-0 space-y-4">
							<Card className="shadow-none">
								<CardHeader className="pb-2">
									<CardTitle className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
										Proxy Metadata
									</CardTitle>
								</CardHeader>
								<CardContent className="grid grid-cols-1 gap-3 text-xs sm:grid-cols-2">
									<div>
										<span className="text-muted-foreground block">Target Domain</span>
										<span className="font-mono break-all">{displayLog.target_domain || "-"}</span>
									</div>
									<div>
										<span className="text-muted-foreground block">Endpoint Path</span>
										<span className="font-mono break-all">{displayLog.endpoint_path || "-"}</span>
									</div>
									<div>
										<span className="text-muted-foreground block">Raw Query</span>
										<span className="font-mono break-all">{displayLog.raw_query || "-"}</span>
									</div>
									<div>
										<span className="text-muted-foreground block">Bytes In / Out</span>
										<span className="font-mono">
											{displayLog.bytes_in} B / {displayLog.bytes_out} B
										</span>
									</div>
									<div>
										<span className="text-muted-foreground block">Matched Rule</span>
										<span>{displayLog.matched_rule_name || displayLog.matched_rule_id || "-"}</span>
									</div>
									<div>
										<span className="text-muted-foreground block">Block Rule / Action</span>
										<span>
											{displayLog.block_rule_name || displayLog.block_rule_id || "-"}{" "}
											{displayLog.block_action ? `(${displayLog.block_action})` : ""}
										</span>
									</div>
									<div>
										<span className="text-muted-foreground block">Client IP</span>
										<span className="font-mono">{displayLog.client_ip || "-"}</span>
									</div>
									<div>
										<span className="text-muted-foreground block">User Agent</span>
										<span className="font-mono break-all">{displayLog.user_agent || "-"}</span>
									</div>
								</CardContent>
							</Card>

							<HeadersCard title="Incoming Request Headers" headers={displayLog.request_headers} />
							<HeadersCard title="Outgoing Upstream Headers" headers={displayLog.outgoing_headers} />

							{(displayLog.request_body || displayLog.response_body) && (
								<Card className="shadow-none">
									<CardHeader className="pb-2">
										<CardTitle className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
											Captured Proxy Bodies
										</CardTitle>
									</CardHeader>
									<CardContent className="space-y-3 text-xs">
										{displayLog.request_body && (
											<div>
												<div className="text-muted-foreground mb-1 font-medium">Request Body</div>
												<pre className="bg-muted max-h-60 overflow-auto rounded p-2 font-mono text-[11px] whitespace-pre-wrap">
													{displayLog.request_body}
												</pre>
											</div>
										)}
										{displayLog.response_body && (
											<div>
												<div className="text-muted-foreground mb-1 font-medium">Response Body</div>
												<pre className="bg-muted max-h-60 overflow-auto rounded p-2 font-mono text-[11px] whitespace-pre-wrap">
													{displayLog.response_body}
												</pre>
											</div>
										)}
									</CardContent>
								</Card>
							)}
						</TabsContent>
					</Tabs>
				)}
			</SheetContent>
		</Sheet>
	);
}
