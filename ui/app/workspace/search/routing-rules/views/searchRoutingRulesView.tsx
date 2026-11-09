import PageTitle from "@/components/pageTitle";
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
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { useDebouncedValue } from "@/hooks/useDebounce";
import { getErrorMessage } from "@/lib/store";
import {
	useDeleteSearchRoutingRuleMutation,
	useGetSearchRoutingRulesQuery,
	useUpdateSearchRoutingRuleMutation,
} from "@/lib/store/apis/searchApi";
import { SearchRoutingRule } from "@/lib/types/search";
import { getScopeLabel } from "@/lib/utils/labels";
import { getPriorityBadgeClass, truncateCELExpression } from "@/lib/utils/routingRules";
import { Link } from "@tanstack/react-router";
import { ArrowRight, Edit, Globe, Network, Plus, Search, Trash2 } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { SearchRoutingRuleSheet } from "./searchRoutingRuleSheet";

export function SearchRoutingRulesView() {
	const [search, setSearch] = useState("");
	const debouncedSearch = useDebouncedValue(search, 300);
	const [sheetOpen, setSheetOpen] = useState(false);
	const [editingRule, setEditingRule] = useState<SearchRoutingRule | null>(null);
	const [deleteTarget, setDeleteTarget] = useState<string | null>(null);

	const { data, isLoading } = useGetSearchRoutingRulesQuery(
		{ limit: 50, offset: 0, search: debouncedSearch || undefined },
		{ pollingInterval: 5000 },
	);
	const [updateRule] = useUpdateSearchRoutingRuleMutation();
	const [deleteRule, { isLoading: isDeleting }] = useDeleteSearchRoutingRuleMutation();

	const rules = data?.rules ?? [];

	const handleCreate = () => {
		setEditingRule(null);
		setSheetOpen(true);
	};

	const handleEdit = (rule: SearchRoutingRule) => {
		setEditingRule(rule);
		setSheetOpen(true);
	};

	const handleToggleEnabled = async (rule: SearchRoutingRule, nextEnabled: boolean) => {
		try {
			await updateRule({
				id: rule.id,
				data: { enabled: nextEnabled },
			}).unwrap();
			toast.success(`Rule "${rule.name}" ${nextEnabled ? "enabled" : "disabled"}`);
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	};

	const handleConfirmDelete = async () => {
		if (!deleteTarget) return;
		try {
			await deleteRule(deleteTarget).unwrap();
			toast.success("Search routing rule deleted");
			setDeleteTarget(null);
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	};

	return (
		<div className="flex flex-col gap-4 overflow-y-auto">
			<PageTitle>
				Manage search routing rules and fallback chains across Tavily, Exa, Brave, and LLM Search Providers (e.g. 3.8 Flash)
			</PageTitle>

			<div className="flex flex-wrap items-center justify-between gap-2">
				<div className="relative w-full max-w-sm">
					<Search className="text-muted-foreground absolute top-2.5 left-2.5 h-4 w-4" />
					<Input
						placeholder="Search routing rules..."
						value={search}
						onChange={(e) => setSearch(e.target.value)}
						className="h-9 pl-9 text-sm"
						data-testid="search-routing-rules-search-input"
					/>
				</div>
				<div className="flex items-center gap-2">
					<Button variant="outline" size="sm" asChild className="gap-2">
						<Link to="/workspace/search/providers">
							<Globe className="h-4 w-4" />
							Search Providers
						</Link>
					</Button>
					<Button size="sm" onClick={handleCreate} className="gap-2" data-testid="search-routing-rules-create-btn">
						<Plus className="h-4 w-4" />
						Create Rule
					</Button>
				</div>
			</div>

			<div className="rounded-sm border">
				<Table>
					<TableHeader>
						<TableRow>
							<TableHead>Priority</TableHead>
							<TableHead>Rule Name</TableHead>
							<TableHead>Scope</TableHead>
							<TableHead>Condition (CEL)</TableHead>
							<TableHead>Targets & Fallback Chain</TableHead>
							<TableHead>Enabled</TableHead>
							<TableHead className="text-right">Actions</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{isLoading ? (
							<TableRow>
								<TableCell colSpan={7} className="text-muted-foreground py-8 text-center text-sm">
									Loading search routing rules...
								</TableCell>
							</TableRow>
						) : rules.length === 0 ? (
							<TableRow>
								<TableCell colSpan={7} className="py-10 text-center">
									<div className="mx-auto flex max-w-md flex-col items-center gap-2">
										<Network className="text-muted-foreground h-8 w-8" />
										<p className="text-sm font-medium">No Search Routing Rules Configured</p>
										<p className="text-muted-foreground text-xs">
											Create a routing rule to prioritize your search services (e.g. Tavily → Exa → Gemini 3.8 Flash) so requests
											automatically fail over when rate-limited or out of budget without restarting any client or agent.
										</p>
										<Button size="sm" onClick={handleCreate} className="mt-2 gap-1.5">
											<Plus className="h-4 w-4" />
											Create Search Routing Rule
										</Button>
									</div>
								</TableCell>
							</TableRow>
						) : (
							rules.map((rule) => (
								<TableRow
									key={rule.id}
									className="cursor-pointer"
									onClick={() => handleEdit(rule)}
									data-testid={`search-routing-rule-row-${rule.id}`}
								>
									<TableCell>
										<Badge variant="outline" className={getPriorityBadgeClass()}>
											{rule.priority}
										</Badge>
									</TableCell>
									<TableCell className="font-medium">
										<div>{rule.name}</div>
										{rule.description && <div className="text-muted-foreground text-xs">{rule.description}</div>}
									</TableCell>
									<TableCell>
										<Badge variant="secondary" className="text-xs">
											{getScopeLabel(rule.scope)}
										</Badge>
									</TableCell>
									<TableCell>
										{rule.cel_expression?.trim() ? (
											<code className="bg-muted rounded px-1.5 py-0.5 font-mono text-xs">{truncateCELExpression(rule.cel_expression)}</code>
										) : (
											<span className="text-muted-foreground text-xs">All search requests</span>
										)}
									</TableCell>
									<TableCell>
										<div className="flex flex-wrap items-center gap-1.5">
											{(rule.targets || []).map((t, i) => (
												<Badge key={`t-${i}`} variant="secondary" className="font-mono text-xs">
													{t.provider}
													{t.model ? `/${t.model}` : ""}
												</Badge>
											))}
											{(rule.fallbacks || []).length > 0 && (
												<>
													<ArrowRight className="text-muted-foreground h-3.5 w-3.5" />
													{(rule.fallbacks || []).map((fb, i) => (
														<Badge key={`fb-${i}`} variant="outline" className="font-mono text-xs">
															{fb.provider}
															{fb.model ? `/${fb.model}` : ""}
														</Badge>
													))}
												</>
											)}
										</div>
									</TableCell>
									<TableCell onClick={(e) => e.stopPropagation()}>
										<Switch checked={rule.enabled !== false} onCheckedChange={(checked) => handleToggleEnabled(rule, checked)} />
									</TableCell>
									<TableCell className="text-right" onClick={(e) => e.stopPropagation()}>
										<div className="flex items-center justify-end gap-1">
											<Button variant="ghost" size="icon" className="h-8 w-8" onClick={() => handleEdit(rule)}>
												<Edit className="h-4 w-4" />
											</Button>
											<Button variant="ghost" size="icon" className="text-destructive h-8 w-8" onClick={() => setDeleteTarget(rule.id)}>
												<Trash2 className="h-4 w-4" />
											</Button>
										</div>
									</TableCell>
								</TableRow>
							))
						)}
					</TableBody>
				</Table>
			</div>

			<SearchRoutingRuleSheet open={sheetOpen} onOpenChange={setSheetOpen} editingRule={editingRule} />

			<AlertDialog open={!!deleteTarget} onOpenChange={(open) => !open && setDeleteTarget(null)}>
				<AlertDialogContent>
					<AlertDialogHeader>
						<AlertDialogTitle>Delete Search Routing Rule</AlertDialogTitle>
						<AlertDialogDescription>Are you sure you want to delete this search routing rule?</AlertDialogDescription>
					</AlertDialogHeader>
					<AlertDialogFooter>
						<AlertDialogCancel disabled={isDeleting}>Cancel</AlertDialogCancel>
						<AlertDialogAction onClick={handleConfirmDelete} disabled={isDeleting}>
							Delete
						</AlertDialogAction>
					</AlertDialogFooter>
				</AlertDialogContent>
			</AlertDialog>
		</div>
	);
}