import {
	AlertDialog,
	AlertDialogAction,
	AlertDialogCancel,
	AlertDialogContent,
	AlertDialogDescription,
	AlertDialogFooter,
	AlertDialogHeader,
	AlertDialogTitle,
} from "@/components/ui/alertDialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
	getErrorMessage,
	useDeleteProxyBlockRuleMutation,
	useGetProxyBlockRulesQuery,
	useUpdateProxyBlockRuleMutation,
} from "@/lib/store";
import type { ProxyBlockRule } from "@/lib/types/proxyControl";
import { Pencil, Plus, ShieldBan, ShieldCheck, Trash2 } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { ProxyBlockRuleSheet } from "./proxyBlockRuleSheet";

interface ProxyBlockRulesViewProps {
	canCreate?: boolean;
	canUpdate?: boolean;
	canDelete?: boolean;
}

const ACTION_BADGES: Record<string, { label: string; className: string }> = {
	block_403: { label: "403 Forbidden", className: "border-destructive/40 bg-destructive/10 text-destructive" },
	silent_204: { label: "Silent 204", className: "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-400" },
	silent_200: { label: "Silent 200", className: "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-400" },
	refuse_tunnel: { label: "Refuse CONNECT", className: "border-purple-500/40 bg-purple-500/10 text-purple-600 dark:text-purple-400" },
};

export function ProxyBlockRulesView({ canCreate = true, canUpdate = true, canDelete = true }: ProxyBlockRulesViewProps) {
	const { data, isLoading } = useGetProxyBlockRulesQuery();
	const [updateRule] = useUpdateProxyBlockRuleMutation();
	const [deleteRule, { isLoading: isDeleting }] = useDeleteProxyBlockRuleMutation();

	const [sheetOpen, setSheetOpen] = useState(false);
	const [editingRule, setEditingRule] = useState<ProxyBlockRule | null>(null);
	const [deleteTarget, setDeleteTarget] = useState<ProxyBlockRule | null>(null);

	const rules = data?.rules ?? [];

	const handleToggleEnabled = async (rule: ProxyBlockRule, checked: boolean) => {
		try {
			await updateRule({
				id: rule.id,
				data: {
					name: rule.name,
					description: rule.description,
					enabled: checked,
					priority: rule.priority,
					target_domain: rule.target_domain,
					endpoint_path: rule.endpoint_path,
					http_method: rule.http_method,
					action: rule.action,
					response_body: rule.response_body ?? null,
				},
			}).unwrap();
			toast.success(checked ? `Enabled "${rule.name}"` : `Disabled "${rule.name}"`);
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	};

	const handleConfirmDelete = async () => {
		if (!deleteTarget) return;
		try {
			await deleteRule(deleteTarget.id).unwrap();
			toast.success(`Deleted block rule "${deleteTarget.name}"`);
			setDeleteTarget(null);
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	};

	return (
		<div className="flex min-h-0 flex-1 flex-col gap-3" data-testid="proxy-block-rules-view">
			<div className="flex flex-wrap items-center justify-between gap-2">
				<div>
					<h2 className="text-sm font-medium">Endpoint &amp; Domain Blocklist</h2>
					<p className="text-muted-foreground text-xs">
						Default-allow policy: all unmatched Antigravity proxy traffic is forwarded unless matched here.
					</p>
				</div>
				{canCreate && (
					<Button
						size="sm"
						onClick={() => {
							setEditingRule(null);
							setSheetOpen(true);
						}}
						data-testid="proxy-block-rule-create-btn"
					>
						<Plus className="mr-1.5 h-3.5 w-3.5" />
						New Block Rule
					</Button>
				)}
			</div>

			{!isLoading && rules.length === 0 ? (
				<Card className="shadow-none" data-testid="proxy-block-rules-empty">
					<CardContent className="flex flex-col items-center justify-center py-12 text-center">
						<ShieldCheck className="text-muted-foreground mb-2.5 h-9 w-9" />
						<h3 className="text-sm font-medium">Blocklist is empty (Default Allow)</h3>
						<p className="text-muted-foreground mt-1 max-w-md text-xs">
							No domains or endpoints are currently blocked. Use &ldquo;New Block Rule&rdquo; or quick-block any row from
							the Live Traffic table.
						</p>
					</CardContent>
				</Card>
			) : (
				<div className="min-h-0 flex-1 overflow-auto rounded-md border">
					<Table>
						<TableHeader>
							<TableRow>
								<TableHead className="w-[72px]">Active</TableHead>
								<TableHead className="w-[74px]">Priority</TableHead>
								<TableHead>Rule Name</TableHead>
								<TableHead>Target Domain</TableHead>
								<TableHead>Endpoint Path</TableHead>
								<TableHead className="w-[84px]">Method</TableHead>
								<TableHead className="w-[140px]">Action</TableHead>
								{(canUpdate || canDelete) && <TableHead className="w-[96px] text-right">Actions</TableHead>}
							</TableRow>
						</TableHeader>
						<TableBody>
							{rules.map((rule) => {
								const badge = ACTION_BADGES[rule.action] ?? { label: rule.action, className: "" };
								return (
									<TableRow key={rule.id} data-testid="proxy-block-rule-row">
										<TableCell>
											<Switch
												checked={rule.enabled}
												disabled={!canUpdate}
												onAsyncCheckedChange={(checked) => handleToggleEnabled(rule, checked)}
											/>
										</TableCell>
										<TableCell className="font-mono text-xs">{rule.priority}</TableCell>
										<TableCell>
											<div className="font-medium text-xs">{rule.name}</div>
											{rule.description && (
												<div className="text-muted-foreground max-w-[240px] truncate text-[11px]">{rule.description}</div>
											)}
										</TableCell>
										<TableCell className="max-w-[200px] truncate font-mono text-xs">
											{rule.target_domain || <span className="text-muted-foreground">*</span>}
										</TableCell>
										<TableCell className="max-w-[240px] truncate font-mono text-xs">
											{rule.endpoint_path || <span className="text-muted-foreground">*</span>}
										</TableCell>
										<TableCell>
											<Badge variant="outline" className="font-mono text-[11px]">
												{rule.http_method || "ANY"}
											</Badge>
										</TableCell>
										<TableCell>
											<Badge variant="outline" className={`text-[11px] ${badge.className}`}>
												<ShieldBan className="mr-1 h-3 w-3" />
												{badge.label}
											</Badge>
										</TableCell>
										{(canUpdate || canDelete) && (
											<TableCell className="text-right">
												<div className="inline-flex items-center gap-1">
													{canUpdate && (
														<Button
															variant="ghost"
															size="icon"
															className="h-7 w-7"
															onClick={() => {
																setEditingRule(rule);
																setSheetOpen(true);
															}}
															aria-label={`Edit ${rule.name}`}
														>
															<Pencil className="h-3.5 w-3.5" />
														</Button>
													)}
													{canDelete && (
														<Button
															variant="ghost"
															size="icon"
															className="text-destructive hover:text-destructive h-7 w-7"
															onClick={() => setDeleteTarget(rule)}
															aria-label={`Delete ${rule.name}`}
														>
															<Trash2 className="h-3.5 w-3.5" />
														</Button>
													)}
												</div>
											</TableCell>
										)}
									</TableRow>
								);
							})}
						</TableBody>
					</Table>
				</div>
			)}

			<ProxyBlockRuleSheet open={sheetOpen} onOpenChange={setSheetOpen} editingRule={editingRule} />

			<AlertDialog open={Boolean(deleteTarget)} onOpenChange={(open) => !open && setDeleteTarget(null)}>
				<AlertDialogContent>
					<AlertDialogHeader>
						<AlertDialogTitle>Delete Block Rule</AlertDialogTitle>
						<AlertDialogDescription>
							Are you sure you want to delete <span className="font-medium">{deleteTarget?.name}</span>? Matching
							traffic will immediately resume forwarding.
						</AlertDialogDescription>
					</AlertDialogHeader>
					<AlertDialogFooter>
						<AlertDialogCancel disabled={isDeleting}>Cancel</AlertDialogCancel>
						<AlertDialogAction onClick={handleConfirmDelete} disabled={isDeleting}>
							{isDeleting ? "Deleting..." : "Delete"}
						</AlertDialogAction>
					</AlertDialogFooter>
				</AlertDialogContent>
			</AlertDialog>
		</div>
	);
}
