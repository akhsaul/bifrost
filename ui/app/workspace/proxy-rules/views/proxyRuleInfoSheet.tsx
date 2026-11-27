/**
 * Proxy Rule Info Sheet
 * Slide-over drawer displaying detailed information about a selected proxy rule
 */

import { SheetNavigationButtons } from "@/components/sheetNavigationButtons";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DottedSeparator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useSheetNavigation } from "@/hooks/useSheetNavigation";
import { mergedProxyFields } from "@/lib/config/celFieldsProxy";
import { getOperatorLabel } from "@/lib/config/celOperatorsRouting";
import { ProviderIconType, RenderProviderIcon } from "@/lib/constants/icons";
import { getProviderLabel } from "@/lib/constants/logs";
import { ProxyRule } from "@/lib/types/proxyRules";
import { isValidRuleGroupType } from "@/lib/utils/routingRuleGroupQuery";
import { normalizeFallback } from "@/lib/utils/routingRules";
import { formatDistanceToNow } from "date-fns";
import { Check, Clock, Copy, Edit, Key, Sparkles } from "lucide-react";
import { useState } from "react";
import { RuleGroupType, RuleType } from "react-querybuilder";
import { toast } from "sonner";
import { resolveProxyRuleTargets } from "../proxyRules.utils";

interface Props {
	rule: ProxyRule | null;
	open: boolean;
	onOpenChange: (open: boolean) => void;
	onEdit?: (rule: ProxyRule) => void;
	onNavigate?: (direction: "prev" | "next") => void;
	hasPrev?: boolean;
	hasNext?: boolean;
}

export function getProxyFieldLabel(fieldName: string): string {
	const field = mergedProxyFields.find((f) => f.name === fieldName);
	return field?.label ?? fieldName;
}

function CopyButton({ value, label, testId }: { value: string; label?: string; testId: string }) {
	const [copied, setCopied] = useState(false);

	const handleCopy = async () => {
		try {
			await navigator.clipboard.writeText(value);
			setCopied(true);
			setTimeout(() => setCopied(false), 1500);
		} catch {
			toast.error("Failed to copy to clipboard");
		}
	};

	return (
		<Tooltip>
			<TooltipTrigger asChild>
				<Button
					type="button"
					variant="ghost"
					size="icon"
					className="h-6 w-6 shrink-0"
					onClick={handleCopy}
					aria-label={copied ? `${label ?? "value"} copied` : `Copy ${label ?? "value"}`}
					data-testid={testId}
				>
					{copied ? <Check className="h-3.5 w-3.5 text-green-500" /> : <Copy className="h-3.5 w-3.5" />}
				</Button>
			</TooltipTrigger>
			<TooltipContent>{copied ? "Copied!" : `Copy ${label ?? "value"}`}</TooltipContent>
		</Tooltip>
	);
}

function ConditionRow({ rule }: { rule: RuleType }) {
	const { field, operator, value } = rule;
	const fieldLabel = getProxyFieldLabel(field);
	const opLabel = getOperatorLabel(operator);
	const isExistence = operator === "null" || operator === "notNull";
	const isKeyVal = field === "headers" || field === "body" || field === "params";

	let displayValue = typeof value === "string" ? value : String(value ?? "");
	let keyName: string | undefined;

	if (isKeyVal && typeof value === "string" && value.includes(":")) {
		keyName = value.slice(0, value.indexOf(":"));
		displayValue = value.slice(value.indexOf(":") + 1);
	}

	return (
		<div className="flex items-start gap-1.5 px-3 py-2 text-xs">
			<div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5">
				<Badge variant="outline" className="shrink-0 font-medium">
					{isKeyVal && keyName ? (
						<span className="flex items-center gap-1">
							<span className="text-muted-foreground font-normal">{field === "body" ? "body" : field === "headers" ? "header" : "param"}</span>
							<span className="font-mono">{keyName}</span>
						</span>
					) : (
						fieldLabel
					)}
				</Badge>
				<span className="text-muted-foreground shrink-0">{opLabel}</span>
				{!isExistence && displayValue && (
					<code className="bg-muted text-foreground rounded px-1.5 py-0.5 font-mono break-all">{displayValue}</code>
				)}
			</div>
		</div>
	);
}

function CombinatorPill({ combinator }: { combinator: string }) {
	return (
		<div className="flex items-center gap-1.5 px-3">
			<div className="bg-border h-px flex-1" />
			<span className="text-muted-foreground text-[10px] font-semibold uppercase">{combinator}</span>
			<div className="bg-border h-px flex-1" />
		</div>
	);
}

function ConditionGroup({ group, depth = 0 }: { group: RuleGroupType; depth?: number }) {
	const rules = group.rules ?? [];
	if (rules.length === 0) return null;

	const content = rules.map((rule, i) => (
		<div key={i}>
			{i > 0 && <CombinatorPill combinator={group.combinator} />}
			{"combinator" in rule ? <ConditionGroup group={rule as RuleGroupType} depth={depth + 1} /> : <ConditionRow rule={rule as RuleType} />}
		</div>
	));

	if (depth === 0) return <div className="rounded-md border py-1">{content}</div>;

	return (
		<div className="border-foreground/25 relative mx-3 my-1 rounded border border-dashed py-1">
			<span className="bg-background text-muted-foreground absolute -top-2 right-2 rounded px-1 text-[10px] font-medium">Group</span>
			{content}
		</div>
	);
}

export function ProxyRuleInfoSheet({ rule, open, onOpenChange, onEdit, onNavigate, hasPrev = false, hasNext = false }: Props) {
	const hasQuery = isValidRuleGroupType(rule?.query) && ((rule?.query as any).rules?.length ?? 0) > 0;
	const hasCel = !!rule?.cel_expression?.trim();
	const targets = rule ? resolveProxyRuleTargets(rule) : [];
	const strategy = rule?.strategy || "weighted";

	const { prev: prevKeys, next: nextKeys } = useSheetNavigation({
		enabled: open,
		hasPrev,
		hasNext,
		onNavigate: (direction) => onNavigate?.(direction),
	});

	return (
		<Sheet open={open} onOpenChange={onOpenChange}>
			<SheetContent className="flex w-full flex-col overflow-x-hidden p-4 sm:max-w-2xl md:p-8" data-testid="proxy-rule-info">
				{rule && (
					<>
						<SheetHeader className="flex flex-row items-start justify-between gap-1 p-0">
							<div className="flex flex-col items-start gap-1">
								<div className="flex w-full flex-wrap items-center gap-2">
									<SheetTitle className="text-base">{rule.name}</SheetTitle>
									<Badge variant={rule.enabled ? "default" : "secondary"}>{rule.enabled ? "Enabled" : "Disabled"}</Badge>
									{rule.chain_rule && <Badge variant="outline">Chain Rule</Badge>}
								</div>
								{rule.description && <SheetDescription className="mt-0.5 text-sm">{rule.description}</SheetDescription>}
							</div>
							<div className="flex items-center gap-2">
								{onEdit && (
									<Button
										variant="outline"
										size="sm"
										className="h-8 gap-1.5"
										onClick={() => {
											onOpenChange(false);
											onEdit(rule);
										}}
									>
										<Edit className="h-3.5 w-3.5" />
										Edit
									</Button>
								)}
								<SheetNavigationButtons
									hasPrev={hasPrev}
									hasNext={hasNext}
									onNavigate={(dir) => onNavigate?.(dir)}
									prevKeys={prevKeys}
									nextKeys={nextKeys}
									entityLabel="proxy rule"
								/>
							</div>
						</SheetHeader>

						<div className="-mx-4 space-y-6 overflow-y-auto px-4 pb-8 md:-mx-8 md:px-8">
							{/* Overview */}
							<div className="space-y-3">
								<h3 className="text-sm font-semibold">Overview</h3>
								<div className="grid gap-3">
									<div className="grid grid-cols-1 items-center gap-4 md:grid-cols-3">
										<span className="text-muted-foreground text-sm">Priority</span>
										<div className="col-span-2">
											<span className="bg-primary text-primary-foreground inline-block rounded px-2.5 py-0.5 text-xs font-medium">
												{rule.priority}
											</span>
										</div>
									</div>
									<div className="grid grid-cols-1 items-center gap-4 md:grid-cols-3">
										<span className="text-muted-foreground text-sm">Scope</span>
										<div className="col-span-2 flex items-center gap-2">
											<Badge variant="outline">{rule.scope || "global"}</Badge>
											{rule.scope_id && <code className="bg-muted rounded px-2 py-0.5 font-mono text-xs">{rule.scope_id}</code>}
										</div>
									</div>
									<div className="grid grid-cols-1 items-center gap-4 md:grid-cols-3">
										<span className="text-muted-foreground text-sm">Strategy</span>
										<div className="col-span-2">
											<Badge variant="secondary">{strategy}</Badge>
										</div>
									</div>
									<div className="grid grid-cols-1 items-center gap-4 md:grid-cols-3">
										<span className="text-muted-foreground text-sm">Endpoints</span>
										<div className="col-span-2 flex flex-wrap gap-1.5">
											<code className="bg-muted rounded px-2 py-0.5 font-mono text-xs">/v1internal:generateContent</code>
											<code className="bg-muted rounded px-2 py-0.5 font-mono text-xs">/v1internal:streamGenerateContent</code>
										</div>
									</div>
								</div>
							</div>

							<DottedSeparator />

							{/* Target Destinations */}
							<div className="space-y-3">
								<h3 className="flex items-center gap-1.5 text-sm font-semibold">
									<Sparkles className="text-primary h-4 w-4" />
									Target Destinations ({targets.length})
								</h3>
								<div className="space-y-2">
									{targets.map((target, idx) => (
										<div key={target.id || idx} className="space-y-2 rounded-lg border p-3">
											<div className="flex items-center justify-between gap-2">
												<div className="flex items-center gap-2.5">
													{target.provider && (
														<RenderProviderIcon provider={target.provider as ProviderIconType} size="sm" className="h-5 w-5 shrink-0" />
													)}
													<div className="flex flex-col">
														<span className="text-sm font-medium">
															{target.provider ? getProviderLabel(target.provider) : "Incoming Provider"}
														</span>
														{target.model && <span className="text-muted-foreground font-mono text-xs">{target.model}</span>}
													</div>
												</div>
												<div className="flex flex-wrap items-center gap-1.5">
													{strategy === "priority" && target.priority != null && (
														<Badge variant="outline" className="text-xs">
															Priority {target.priority}
														</Badge>
													)}
													{strategy !== "priority" && (
														<Badge variant="secondary" className="font-mono text-xs">
															Weight {(target.weight ?? 1).toFixed(2)}
														</Badge>
													)}
													{target.reasoning_effort && (
														<Badge variant="outline" className="text-xs">
															Effort: {target.reasoning_effort}
														</Badge>
													)}
													{target.ttft_timeout_ms && target.ttft_timeout_ms > 0 && (
														<Badge variant="outline" className="gap-1 text-xs">
															<Clock className="h-3 w-3" />
															{target.ttft_timeout_ms}ms TTFT
														</Badge>
													)}
												</div>
											</div>
											{target.key_id && (
												<div className="text-muted-foreground flex items-center gap-1.5 border-t pt-1.5 text-xs">
													<Key className="h-3 w-3 shrink-0" />
													<span>Pinned Key:</span>
													<code className="text-foreground font-mono font-semibold">{target.key_id}</code>
												</div>
											)}
										</div>
									))}
								</div>
							</div>

							{rule.fallbacks && rule.fallbacks.length > 0 && (
								<>
									<DottedSeparator />
									<div className="space-y-3">
										<h3 className="text-sm font-semibold">Fallback Chain</h3>
										<div className="flex flex-wrap gap-2">
											{rule.fallbacks.map((fb, idx) => {
												const normalized = normalizeFallback(fb);
												return (
													<Badge key={idx} variant="outline" className="font-mono text-xs">
														{normalized.provider}/{normalized.model || "(incoming)"}
														{normalized.key_id ? ` [${normalized.key_id}]` : ""}
													</Badge>
												);
											})}
										</div>
									</div>
								</>
							)}

							<DottedSeparator />

							{/* Conditions */}
							<div className="space-y-3">
								<h3 className="text-sm font-semibold">Conditions</h3>
								{hasQuery ? (
									<ConditionGroup group={rule.query as RuleGroupType} />
								) : hasCel ? (
									<p className="text-muted-foreground text-sm">Defined as a CEL expression below</p>
								) : (
									<p className="text-muted-foreground text-sm">Matches all requests</p>
								)}

								{/* CEL Expression */}
								<div className="space-y-1.5">
									<div className="flex items-center justify-between">
										<span className="text-sm font-semibold">CEL Expression</span>
										<CopyButton value={rule.cel_expression} label="expression" testId="proxy-rule-copy-expression-btn" />
									</div>
									<code className="bg-muted/50 block w-full rounded-md border px-3 py-2 font-mono text-xs break-all">
										{rule.cel_expression || <span className="text-muted-foreground italic">true</span>}
									</code>
								</div>
							</div>

							{/* Timestamps */}
							{(rule.created_at || rule.updated_at) && (
								<>
									<DottedSeparator />
									<div className="text-muted-foreground flex flex-wrap gap-4 text-xs">
										{rule.created_at && <span>Created {formatDistanceToNow(new Date(rule.created_at), { addSuffix: true })}</span>}
										{rule.updated_at && rule.updated_at !== rule.created_at && (
											<span>Updated {formatDistanceToNow(new Date(rule.updated_at), { addSuffix: true })}</span>
										)}
									</div>
								</>
							)}
						</div>
					</>
				)}
			</SheetContent>
		</Sheet>
	);
}
