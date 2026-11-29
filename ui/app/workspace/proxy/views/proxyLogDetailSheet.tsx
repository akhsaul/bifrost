import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { useGetProxyLogQuery } from "@/lib/store";
import type { ProxyLog } from "@/lib/types/proxyControl";
import { Link } from "@tanstack/react-router";
import { ArrowUpRight, Copy, EyeOff, Globe, ShieldBan } from "lucide-react";
import { toast } from "sonner";

interface ProxyLogDetailSheetProps {
	log: ProxyLog | null;
	onOpenChange: (open: boolean) => void;
	onBlockEndpoint?: (log: ProxyLog) => void;
	onBlockDomain?: (log: ProxyLog) => void;
	canBlock?: boolean;
}

function formatBytes(bytes: number): string {
	if (!bytes) return "0 B";
	if (bytes < 1024) return `${bytes} B`;
	if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
	return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}

function tryPrettyJSON(raw?: string): string {
	if (!raw) return "";
	try {
		return JSON.stringify(JSON.parse(raw), null, 2);
	} catch {
		return raw;
	}
}

function HeadersSection({ title, headers }: { title: string; headers?: Record<string, string> }) {
	const entries = headers ? Object.entries(headers) : [];
	return (
		<div className="space-y-1.5">
			<h4 className="text-muted-foreground text-[11px] font-medium tracking-wider uppercase">{title}</h4>
			{entries.length === 0 ? (
				<div className="text-muted-foreground rounded-md border px-3 py-2 text-xs">No headers captured.</div>
			) : (
				<div className="bg-muted/30 max-h-48 overflow-auto rounded-md border p-2.5 font-mono text-[11px]">
					{entries.map(([k, v]) => (
						<div key={k} className="grid grid-cols-[minmax(120px,auto)_1fr] gap-x-3 py-0.5 break-all">
							<span className="text-muted-foreground font-medium">{k}:</span>
							<span>{v}</span>
						</div>
					))}
				</div>
			)}
		</div>
	);
}

function BodySection({ title, raw }: { title: string; raw?: string }) {
	const isDecodedBinary = Boolean(raw?.startsWith("<binary content omitted:"));
	const isProtobuf = Boolean(raw?.includes("[Protobuf Wire Fields]"));
	const formatted = raw ? tryPrettyJSON(raw) : "(empty body)";

	return (
		<div className="space-y-1.5">
			<div className="flex items-center justify-between gap-2">
				<div className="flex items-center gap-2">
					<h4 className="text-muted-foreground text-[11px] font-medium tracking-wider uppercase">{title}</h4>
					{isDecodedBinary && (
						<Badge variant="outline" className="text-[10px]">
							{isProtobuf ? "Decoded Protobuf + Hex" : "Binary Hex Preview"}
						</Badge>
					)}
				</div>
				{raw && (
					<Button
						type="button"
						variant="ghost"
						size="sm"
						className="h-6 px-2 text-[11px]"
						onClick={() => {
							void navigator.clipboard?.writeText(formatted);
							toast.success(`Copied ${title}`);
						}}
					>
						<Copy className="mr-1 h-3 w-3" />
						Copy
					</Button>
				)}
			</div>
			<pre className="bg-muted/30 max-h-80 overflow-auto rounded-md border p-3 font-mono text-[11px] whitespace-pre-wrap break-all">
				{formatted}
			</pre>
		</div>
	);
}

export function ProxyLogDetailSheet({ log, onOpenChange, onBlockEndpoint, onBlockDomain, canBlock }: ProxyLogDetailSheetProps) {
	const { data: fullLog } = useGetProxyLogQuery(log?.id ?? "", { skip: !log?.id });
	const detail = fullLog ?? log;

	return (
		<Sheet open={Boolean(log)} onOpenChange={onOpenChange}>
			<SheetContent expandable className="flex flex-col gap-0 p-6 sm:max-w-2xl" data-testid="proxy-log-detail-sheet">
				<SheetHeader>
					<div className="flex flex-col gap-1">
						<SheetTitle className="flex flex-wrap items-center gap-2 font-mono text-sm">
							<Badge variant="outline" className="font-mono text-xs">
								{detail?.http_method}
							</Badge>
							<span className="break-all">{detail?.target_domain || "—"}</span>
							<span className="text-muted-foreground break-all">{detail?.endpoint_path || "/"}</span>
						</SheetTitle>
						<SheetDescription className="text-xs">
							{detail ? `${new Date(detail.timestamp).toLocaleString()} • Channel: ${detail.entry_channel}` : ""}
						</SheetDescription>
					</div>
				</SheetHeader>

				{detail && (
					<div className="mt-2 flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto pr-1">
						<div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
							<div className="rounded-md border p-2.5">
								<div className="text-muted-foreground text-[11px]">Disposition</div>
								<div className="mt-0.5 text-xs font-medium capitalize">{detail.disposition}</div>
							</div>
							<div className="rounded-md border p-2.5">
								<div className="text-muted-foreground text-[11px]">HTTP Status</div>
								<div className="mt-0.5 font-mono text-xs font-medium">
									{detail.status_code || detail.status}
								</div>
							</div>
							<div className="rounded-md border p-2.5">
								<div className="text-muted-foreground text-[11px]">Latency</div>
								<div className="mt-0.5 font-mono text-xs font-medium">
									{detail.latency !== undefined ? `${detail.latency.toFixed(1)} ms` : "—"}
								</div>
							</div>
							<div className="rounded-md border p-2.5">
								<div className="text-muted-foreground text-[11px]">Traffic (In / Out)</div>
								<div className="mt-0.5 font-mono text-xs font-medium">
									{formatBytes(detail.bytes_in)} / {formatBytes(detail.bytes_out)}
								</div>
							</div>
						</div>

						{(detail.block_rule_name || detail.matched_rule_name || detail.provider || detail.model || detail.linked_log_id) && (
							<div className="bg-muted/20 space-y-2 rounded-md border p-3 text-xs">
								<div className="text-muted-foreground text-[11px] font-medium tracking-wider uppercase">
									Attribution &amp; Routing
								</div>
								<div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
									{detail.block_rule_name && (
										<div>
											<span className="text-muted-foreground">Block Rule: </span>
											<span className="font-medium text-amber-600 dark:text-amber-400">
												{detail.block_rule_name}
											</span>
											{detail.block_action && (
												<Badge variant="outline" className="ml-1.5 text-[10px]">
													{detail.block_action}
												</Badge>
											)}
										</div>
									)}
									{detail.matched_rule_name && (
										<div>
											<span className="text-muted-foreground">Proxy Rule: </span>
											<span className="font-medium">{detail.matched_rule_name}</span>
										</div>
									)}
									{(detail.provider || detail.model) && (
										<div>
											<span className="text-muted-foreground">Resolved Target: </span>
											<span className="font-mono">
												{[detail.provider, detail.model].filter(Boolean).join("/")}
											</span>
										</div>
									)}
									{detail.virtual_key_name && (
										<div>
											<span className="text-muted-foreground">Virtual Key: </span>
											<span className="font-medium">{detail.virtual_key_name}</span>
										</div>
									)}
								</div>
								{detail.linked_log_id && (
									<div className="pt-1">
										<Link
											to="/workspace/logs"
											search={{ content_search: detail.linked_log_id } as Record<string, string>}
											className="text-primary inline-flex items-center gap-1 text-xs hover:underline"
										>
											View correlated LLM Log ({detail.linked_log_id})
											<ArrowUpRight className="h-3.5 w-3.5" />
										</Link>
									</div>
								)}
							</div>
						)}

						{canBlock && (detail.endpoint_path || detail.target_domain) && (
							<div className="flex flex-wrap items-center gap-2">
								{detail.endpoint_path && onBlockEndpoint && (
									<Button
										variant="outline"
										size="sm"
										onClick={() => onBlockEndpoint(detail)}
										data-testid="proxy-detail-block-endpoint"
									>
										<ShieldBan className="mr-1.5 h-3.5 w-3.5" />
										Block Endpoint
									</Button>
								)}
								{detail.target_domain && onBlockDomain && (
									<Button
										variant="outline"
										size="sm"
										onClick={() => onBlockDomain(detail)}
										data-testid="proxy-detail-block-domain"
									>
										<Globe className="mr-1.5 h-3.5 w-3.5" />
										Block Domain
									</Button>
								)}
							</div>
						)}

						{detail.error_message && (
							<Alert variant="destructive">
								<AlertDescription className="font-mono text-xs break-all">{detail.error_message}</AlertDescription>
							</Alert>
						)}

						<HeadersSection title="Incoming Headers (Redacted)" headers={detail.request_headers} />
						<HeadersSection title="Outgoing / Upstream Headers (Redacted)" headers={detail.outgoing_headers} />

						{detail.content_hidden ? (
							<div
								className="text-muted-foreground flex items-center gap-2 rounded-md border border-dashed p-3 text-xs"
								data-testid="proxy-log-content-hidden"
							>
								<EyeOff className="h-4 w-4 shrink-0" />
								<span>Request and response bodies are hidden because DisableContentLogging is enabled.</span>
							</div>
						) : (
							<>
								<BodySection title="Request Body" raw={detail.request_body} />
								<BodySection title="Response Body" raw={detail.response_body} />
							</>
						)}
					</div>
				)}
			</SheetContent>
		</Sheet>
	);
}
