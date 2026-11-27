/**
 * Count Token Rules Table
 * Displays all count token routing rules with CRUD actions and inline enable/disable toggle
 */

import { PIN_SHADOW_RIGHT } from "@/components/table/columnPinning";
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
import { ProviderIconType, RenderProviderIcon } from "@/lib/constants/icons";
import { getProviderLabel } from "@/lib/constants/logs";
import { getErrorMessage } from "@/lib/store";
import { useDeleteCountTokenRuleMutation, useUpdateCountTokenRuleMutation } from "@/lib/store/apis/countTokenRulesApi";
import { CountTokenRule } from "@/lib/types/countTokenRules";
import { getPriorityBadgeClass, truncateCELExpression } from "@/lib/utils/routingRules";
import { Edit, Key, MoreHorizontal, Search, Trash2 } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";

function CountTokenRuleActionsMenu({
	rule,
	canUpdate,
	canDelete,
	onEdit,
	onDelete,
}: {
	rule: CountTokenRule;
	canUpdate: boolean;
	canDelete: boolean;
	onEdit: (rule: CountTokenRule) => void;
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
					aria-label={`Actions for count token rule ${rule.name}`}
					data-testid={`count-token-rule-actions-${rule.id}-btn`}
				>
					<MoreHorizontal className="h-4 w-4" />
				</Button>
			</DropdownMenuTrigger>
			<DropdownMenuContent align="end">
				<DropdownMenuItem
					className="cursor-pointer"
					disabled={!canUpdate}
					data-testid={`count-token-rule-edit-${rule.id}-btn`}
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
					variant="destructive"
					className="cursor-pointer"
					disabled={!canDelete}
					data-testid={`count-token-rule-delete-${rule.id}-btn`}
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

interface CountTokenRulesTableProps {
	rules: CountTokenRule[] | undefined;
	isLoading: boolean;
	onEdit: (rule: CountTokenRule) => void;
	onRowClick?: (rule: CountTokenRule) => void;
	canDelete?: boolean;
	canUpdate?: boolean;
	search: string;
	onSearchChange: (value: string) => void;
	actions?: React.ReactNode;
}

export function CountTokenRulesTable({
	rules,
	isLoading,
	onEdit,
	onRowClick,
	canDelete = false,
	canUpdate = false,
	search,
	onSearchChange,
	actions,
}: CountTokenRulesTableProps) {
	const [deleteRuleId, setDeleteRuleId] = useState<string | null>(null);
	const [deleteRule, { isLoading: isDeleting }] = useDeleteCountTokenRuleMutation();
	const [updateRule] = useUpdateCountTokenRuleMutation();

	const handleDelete = async () => {
		if (!canDelete || !deleteRuleId) return;

		try {
			await deleteRule(deleteRuleId).unwrap();
			toast.success("Count token rule deleted successfully");
			setDeleteRuleId(null);
		} catch (error: unknown) {
			toast.error(getErrorMessage(error));
		}
	};

	const filteredRules = (rules || []).filter((rule) => {
		if (!search.trim()) return true;
		const s = search.toLowerCase();
		return (
			rule.name.toLowerCase().includes(s) ||
			(rule.description && rule.description.toLowerCase().includes(s)) ||
			rule.target_provider.toLowerCase().includes(s) ||
			(rule.target_model && rule.target_model.toLowerCase().includes(s)) ||
			rule.cel_expression.toLowerCase().includes(s)
		);
	});

	const ruleToDelete = rules?.find((r) => r.id === deleteRuleId);

	if (isLoading) {
		return (
			<div className="rounded-sm border">
				<Table>
					<TableHeader>
						<TableRow>
							<TableHead className="w-20">Priority</TableHead>
							<TableHead>Name</TableHead>
							<TableHead>Target Destination</TableHead>
							<TableHead>Condition (CEL)</TableHead>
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
					<Input
						placeholder="Search count token rules..."
						value={search}
						onChange={(e) => onSearchChange(e.target.value)}
						className="pl-8"
						data-testid="count-token-rules-search-input"
					/>
				</div>
				{actions && <div className="flex items-center gap-2">{actions}</div>}
			</div>

			<div className="rounded-sm border">
				<Table>
					<TableHeader>
						<TableRow>
							<TableHead className="w-20">Priority</TableHead>
							<TableHead>Name</TableHead>
							<TableHead>Target Destination</TableHead>
							<TableHead>Condition (CEL)</TableHead>
							<TableHead className="w-24">Enabled</TableHead>
							<TableHead className="w-16 text-right">Actions</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{filteredRules.length === 0 ? (
							<TableRow>
								<TableCell colSpan={6} className="text-muted-foreground py-8 text-center text-sm">
									{search ? "No count token rules match your search." : "No count token rules configured."}
								</TableCell>
							</TableRow>
						) : (
							filteredRules.map((rule) => (
								<TableRow
									key={rule.id}
									className="group hover:bg-muted/50 cursor-pointer"
									onClick={() => (onRowClick ? onRowClick(rule) : onEdit(rule))}
									data-testid={`count-token-rule-row-${rule.id}`}
								>
									<TableCell>
										<div className={`inline-block rounded px-2.5 py-1 text-xs font-medium ${getPriorityBadgeClass()}`}>{rule.priority}</div>
									</TableCell>
									<TableCell>
										<div className="flex flex-col">
											<span className="text-sm font-medium">{rule.name}</span>
											{rule.description && <span className="text-muted-foreground line-clamp-1 text-xs">{rule.description}</span>}
										</div>
									</TableCell>
									<TableCell>
										<div className="flex flex-wrap items-center gap-2">
											<RenderProviderIcon provider={rule.target_provider as ProviderIconType} size="sm" className="h-4 w-4 shrink-0" />
											<span className="text-sm font-medium">{getProviderLabel(rule.target_provider)}</span>
											{rule.target_model && (
												<Badge variant="secondary" className="font-mono text-xs">
													{rule.target_model}
												</Badge>
											)}
											{rule.target_key_id && (
												<Badge variant="outline" className="gap-1 font-mono text-[10px]">
													<Key className="h-2.5 w-2.5" />
													{rule.target_key_id.slice(0, 8)}
												</Badge>
											)}
										</div>
									</TableCell>
									<TableCell>
										<span className="text-muted-foreground block max-w-xs truncate font-mono text-xs" title={rule.cel_expression}>
											{truncateCELExpression(rule.cel_expression)}
										</span>
									</TableCell>
									<TableCell onClick={(e) => e.stopPropagation()}>
										<Switch
											data-testid={`count-token-rule-enabled-${rule.id}-switch`}
											checked={rule.enabled ?? true}
											size="md"
											disabled={!canUpdate}
											onAsyncCheckedChange={async (checked) => {
												await updateRule({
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
											<CountTokenRuleActionsMenu
												rule={rule}
												canUpdate={canUpdate}
												canDelete={canDelete}
												onEdit={onEdit}
												onDelete={setDeleteRuleId}
											/>
										</div>
									</TableCell>
								</TableRow>
							))
						)}
					</TableBody>
				</Table>
			</div>

			<AlertDialog open={!!deleteRuleId} onOpenChange={(open) => !open && setDeleteRuleId(null)}>
				<AlertDialogContent>
					<AlertDialogHeader>
						<AlertDialogTitle>Delete Count Token Rule</AlertDialogTitle>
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