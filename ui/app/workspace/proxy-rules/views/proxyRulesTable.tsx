/**
 * Proxy Rules Table
 * Displays all proxy rules with CRUD actions, strategy/scope/multi-target summaries, and inline enable/disable toggle
 */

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
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdownMenu";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { PIN_SHADOW_RIGHT } from "@/components/table/columnPinning";
import { ProviderIconType, RenderProviderIcon } from "@/lib/constants/icons";
import { getErrorMessage } from "@/lib/store";
import { useDeleteProxyRuleMutation, useUpdateProxyRuleMutation } from "@/lib/store/apis/proxyRulesApi";
import { ProxyRule } from "@/lib/types/proxyRules";
import { getPriorityBadgeClass, truncateCELExpression } from "@/lib/utils/routingRules";
import { Copy, Edit, MoreHorizontal, Search, Trash2 } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { formatProxyTargetLabel, matchesProxyRuleSearch, resolveProxyRuleTargets } from "../proxyRules.utils";

function ProxyRuleActionsMenu({
	rule,
	canCreate,
	canUpdate,
	canDelete,
	onEdit,
	onDuplicate,
	onDelete,
}: {
	rule: ProxyRule;
	canCreate: boolean;
	canUpdate: boolean;
	canDelete: boolean;
	onEdit: (rule: ProxyRule) => void;
	onDuplicate: (rule: ProxyRule) => void;
	onDelete: (ruleId: string) => void;
}) {
	const [isOpen, setIsOpen] = useState(false);

	return (
		<DropdownMenu open={isOpen} onOpenChange={setIsOpen}>
			<DropdownMenuTrigger asChild onClick={(e) => e.stopPropagation()}>
				<Button
					variant="ghost"
					size="icon"
					className="h-8 w-8"
					aria-label={`Actions for proxy rule ${rule.name}`}
					data-testid={`proxy-rule-actions-${rule.id}-btn`}
				>
					<MoreHorizontal className="h-4 w-4" />
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent align="end">
				<DropdownMenuItem
					className="cursor-pointer"
					disabled={!canUpdate}
					data-testid={`proxy-rule-edit-${rule.id}-btn`}
					onSelect={(e) => {
						e.preventDefault();
						onEdit(rule);
						setIsOpen(false);
					}}
				>
					<Edit className="h-4 w-4" />
					Edit
				</DropdownMenuItem>
				<DropdownMenuItem
					className="cursor-pointer"
					disabled={!canCreate}
					data-testid={`proxy-rule-duplicate-${rule.id}-btn`}
					onSelect={(e) => {
						e.preventDefault();
						onDuplicate(rule);
						setIsOpen(false);
					}}
				>
					<Copy className="h-4 w-4" />
					Duplicate
				</DropdownMenuItem>
				<DropdownMenuItem
					variant="destructive"
					className="cursor-pointer"
					disabled={!canDelete}
					data-testid={`proxy-rule-delete-${rule.id}-btn`}
					onSelect={(e) => {
						e.preventDefault();
						onDelete(rule.id);
						setIsOpen(false);
					}}
				>
					<Trash2 className="h-4 w-4" />
					Delete
				</DropdownMenuItem>
			</DropdownMenuContent>
		</DropdownMenu>
	);
}

interface ProxyRulesTableProps {
	rules: ProxyRule[] | undefined;
	isLoading: boolean;
	onEdit: (rule: ProxyRule) => void;
	onDuplicate: (rule: ProxyRule) => void;
	onRowClick?: (rule: ProxyRule) => void;
	canCreate?: boolean;
	canDelete?: boolean;
	canUpdate?: boolean;
	search: string;
	onSearchChange: (value: string) => void;
	actions?: React.ReactNode;
}

export function ProxyRulesTable({
	rules,
	isLoading,
	onEdit,
	onDuplicate,
	onRowClick,
	canCreate = false,
	canDelete = false,
	canUpdate = false,
	search,
	onSearchChange,
	actions,
}: ProxyRulesTableProps) {
	const [deleteRuleId, setDeleteRuleId] = useState<string | null>(null);
	const [deleteProxyRule, { isLoading: isDeleting }] = useDeleteProxyRuleMutation();
	const [updateProxyRule] = useUpdateProxyRuleMutation();

	const handleDelete = async () => {
		if (!canDelete || !deleteRuleId) return;

		try {
			await deleteProxyRule(deleteRuleId).unwrap();
			toast.success("Proxy rule deleted successfully");
			setDeleteRuleId(null);
		} catch (error: unknown) {
			toast.error(getErrorMessage(error));
		}
	};

	const filteredRules = (rules || []).filter((rule) => matchesProxyRuleSearch(rule, search));
	const ruleToDelete = rules?.find((r) => r.id === deleteRuleId);

	if (isLoading) {
		return (
			<div className="rounded-sm border">
				<Table>
					<TableHeader>
						<TableRow>
							<TableHead className="w-20">Priority</TableHead>
							<TableHead>Name</TableHead>
							<TableHead>Scope</TableHead>
							<TableHead>Strategy</TableHead>
							<TableHead>Targets</TableHead>
							<TableHead>Expression</TableHead>
							<TableHead className="w-24">Enabled</TableHead>
							<TableHead className="w-16 text-right">Actions</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{Array.from({ length: 3 }).map((_, index) => (
							<TableRow key={index}>
								<TableCell>
									<div className="bg-muted h-6 w-10 animate-pulse rounded" />
								</TableCell>
								<TableCell>
									<div className="bg-muted h-4 w-32 animate-pulse rounded" />
								</TableCell>
								<TableCell>
									<div className="bg-muted h-4 w-20 animate-pulse rounded" />
								</TableCell>
								<TableCell>
									<div className="bg-muted h-4 w-20 animate-pulse rounded" />
								</TableCell>
								<TableCell>
									<div className="bg-muted h-4 w-28 animate-pulse rounded" />
								</TableCell>
								<TableCell>
									<div className="bg-muted h-4 w-48 animate-pulse rounded" />
								</TableCell>
								<TableCell>
									<div className="bg-muted h-5 w-9 animate-pulse rounded" />
								</TableCell>
								<TableCell className="text-right">
									<div className="bg-muted ml-auto h-8 w-8 animate-pulse rounded" />
								</TableCell>
							</TableRow>
						))}
					</TableBody>
				</Table>
			</div>
		);
	}

	return (
		<>
			<div className="mb-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
				<div className="relative w-full max-w-sm">
					<Search className="text-muted-foreground absolute top-1/2 left-2.5 h-4 w-4 -translate-y-1/2" />
					<Input placeholder="Search proxy rules..." value={search} onChange={(e) => onSearchChange(e.target.value)} className="pl-8" />
				</div>
				{actions && <div className="flex items-center gap-2">{actions}</div>}
			</div>

			<div className="rounded-sm border">
				<Table>
					<TableHeader>
						<TableRow>
							<TableHead className="w-20">Priority</TableHead>
							<TableHead>Name</TableHead>
							<TableHead>Scope</TableHead>
							<TableHead>Strategy</TableHead>
							<TableHead>Targets</TableHead>
							<TableHead>Expression</TableHead>
							<TableHead className="w-24">Enabled</TableHead>
							<TableHead className="w-16 text-right">Actions</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{filteredRules.length === 0 ? (
							<TableRow>
								<TableCell colSpan={8} className="text-muted-foreground py-8 text-center text-sm">
									{search ? "No proxy rules match your search." : "No proxy rules configured."}
								</TableCell>
							</TableRow>
						) : (
							filteredRules.map((rule) => {
								const targets = resolveProxyRuleTargets(rule);
								const primary = targets[0];
								return (
									<TableRow
										key={rule.id}
										className="group hover:bg-muted/50 cursor-pointer"
										onClick={() => (onRowClick ? onRowClick(rule) : onEdit(rule))}
									>
										<TableCell>
											<div className={`inline-block rounded px-2.5 py-1 text-xs font-medium ${getPriorityBadgeClass()}`}>
												{rule.priority}
											</div>
										</TableCell>
										<TableCell>
											<div className="flex flex-col">
												<span className="text-sm font-medium">{rule.name}</span>
												{rule.description && <span className="text-muted-foreground line-clamp-1 text-xs">{rule.description}</span>}
											</div>
										</TableCell>
										<TableCell>
											<div className="flex flex-col gap-0.5">
												<Badge variant="outline" className="w-fit text-[11px]">
													{rule.scope || "global"}
												</Badge>
												{rule.scope_id && (
													<span className="text-muted-foreground max-w-28 truncate font-mono text-[10px]" title={rule.scope_id}>
														{rule.scope_id}
													</span>
												)}
											</div>
										</TableCell>
										<TableCell>
											<div className="flex items-center gap-1.5">
												<Badge variant="secondary" className="text-[11px]">
													{rule.strategy || "weighted"}
												</Badge>
												{rule.chain_rule && (
													<Badge variant="outline" className="text-[10px]">
														chain
													</Badge>
												)}
											</div>
										</TableCell>
										<TableCell>
											{primary ? (
												<div className="flex items-center gap-2">
													{primary.provider && (
														<RenderProviderIcon provider={primary.provider as ProviderIconType} size="sm" className="h-4 w-4 shrink-0" />
													)}
													<span className="max-w-44 truncate text-xs font-medium" title={targets.map(formatProxyTargetLabel).join(", ")}>
														{formatProxyTargetLabel(primary)}
													</span>
													{targets.length > 1 && (
														<Badge variant="secondary" className="px-1.5 py-0 text-[10px]">
															+{targets.length - 1}
														</Badge>
													)}
												</div>
											) : (
												<span className="text-muted-foreground text-xs">—</span>
											)}
										</TableCell>
										<TableCell>
											<span className="text-muted-foreground block max-w-xs truncate font-mono text-xs" title={rule.cel_expression}>
												{truncateCELExpression(rule.cel_expression)}
											</span>
										</TableCell>
										<TableCell onClick={(e) => e.stopPropagation()}>
											<Switch
												data-testid={`proxy-rule-enabled-${rule.id}-switch`}
												checked={rule.enabled ?? true}
												size="md"
												disabled={!canUpdate}
												onAsyncCheckedChange={async (checked) => {
													await updateProxyRule({
														id: rule.id,
														data: { enabled: checked },
													})
														.unwrap()
														.then(() => {
															toast.success(`Rule ${checked ? "enabled" : "disabled"} successfully`);
														})
														.catch((err) => {
															toast.error("Failed to update rule", {
																description: getErrorMessage(err),
															});
														});
												}}
											/>
										</TableCell>
										<TableCell
											className={`group-hover:bg-muted dark:bg-card dark:group-hover:bg-muted sticky right-0 z-20 bg-white text-right ${PIN_SHADOW_RIGHT}`}
											onClick={(e) => e.stopPropagation()}
										>
											<div className="flex items-center justify-end">
												<ProxyRuleActionsMenu
													rule={rule}
													canCreate={canCreate}
													canUpdate={canUpdate}
													canDelete={canDelete}
													onEdit={onEdit}
													onDuplicate={onDuplicate}
													onDelete={setDeleteRuleId}
												/>
											</div>
										</TableCell>
									</TableRow>
								);
							})
						)}
					</TableBody>
				</Table>
			</div>

			<AlertDialog open={!!deleteRuleId} onOpenChange={(open) => !open && setDeleteRuleId(null)}>
				<AlertDialogContent>
					<AlertDialogHeader>
						<AlertDialogTitle>Delete Proxy Rule</AlertDialogTitle>
						<AlertDialogDescription>
							Are you sure you want to delete &quot;{ruleToDelete?.name}&quot;? This action cannot be undone.
						</AlertDialogDescription>
					</AlertDialogHeader>
					<AlertDialogFooter>
						<AlertDialogCancel disabled={isDeleting}>Cancel</AlertDialogCancel>
						<AlertDialogAction onClick={handleDelete} disabled={isDeleting} className="bg-destructive hover:bg-destructive/90">
							{isDeleting ? "Deleting..." : "Delete"}
						</AlertDialogAction>
					</AlertDialogFooter>
				</AlertDialogContent>
			</AlertDialog>
		</>
	);
}