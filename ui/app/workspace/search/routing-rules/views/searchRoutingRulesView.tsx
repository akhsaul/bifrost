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
	useGetSearchProvidersQuery,
	useGetSearchRoutingRulesQuery,
	useUpdateSearchRoutingRuleMutation,
} from "@/lib/store/apis/searchApi";
import { SearchProviderConfig, SearchRoutingRule } from "@/lib/types/search";
import { getScopeLabel } from "@/lib/utils/labels";
import { getPriorityBadgeClass, truncateCELExpression } from "@/lib/utils/routingRules";
import { Link } from "@tanstack/react-router";
import { AlertTriangle, ArrowRight, Edit, Globe, Network, Plus, Search, Trash2 } from "lucide-react";
import { useMemo, useState } from "react";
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
	const { data: providersData } = useGetSearchProvidersQuery();
	const [updateRule] = useUpdateSearchRoutingRuleMutation();
	const [deleteRule, { isLoading: isDeleting }] = useDeleteSearchRoutingRuleMutation();

	const providerMap = useMemo(() => {
		const map = new Map<string, SearchProviderConfig>();
		for (const p of providersData?.providers ?? []) {
			map.set(p.name, p);
		}
		return map;
	}, [providersData]);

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

	const hasDisabledOrMissingTarget = (rule: SearchRoutingRule): boolean => {
		for (const t of rule.targets || []) {
			const isLLM = t.target_type === "llm" || (!!t.model && !providerMap.has(t.provider));
			if (!isLLM) {
				const sp = providerMap.get(t.provider);
				if (!sp || sp.enabled === false) {
					return true;
				}
			}
		}
		return false;
	};

	return (
		<div className="flex flex-col gap-4 overflow-y-auto">
			<PageTitle>
				Rule-driven web search routing across Dedicated Search Providers (Exa, Tavily, Brave) and LLM Model Providers. Requests pass through
				untouched unless an enabled rule matches.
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
											Without an enabled Search Routing Rule, web search requests pass through to their original provider or proxy
											untouched. Create a rule to intercept and route matching web search requests.
										</p>
										<Button size="sm" onClick={handleCreate} className="mt-2 gap-1.5">
											<Plus className="h-4 w-4" />
											Create Search Routing Rule
										</Button>
									</div>
								</TableCell>
							</TableRow>
						) : (
							rules.map((rule) => {
								const targetWarning = hasDisabledOrMissingTarget(rule);
								return (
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
											<div className="flex items-center gap-1.5">
												<span>{rule.name}</span>
												{targetWarning && (
													<span title="One or more target providers are disabled or missing">
														<AlertTriangle className="h-3.5 w-3.5 text-amber-500" />
													</span>
												)}
											</div>
											{rule.description && <div className="text-muted-foreground text-xs">{rule.description}</div>}
										</TableCell>
										<TableCell>
											<Badge variant="secondary" className="text-xs">
												{getScopeLabel(rule.scope)}
											</Badge>
										</TableCell>
										<TableCell>
											{rule.cel_expression?.trim() ? (
												<code className="bg-muted rounded px-1.5 py-0.5 font-mono text-xs">
													{truncateCELExpression(rule.cel_expression)}
												</code>
											) : (
												<span className="text-muted-foreground text-xs">All search requests</span>
											)}
										</TableCell>
										<TableCell>
											<div className="flex flex-wrap items-center gap-1.5">
												{(rule.targets || []).map((t, i) => {
													const isLLM = t.target_type === "llm" || !!t.model;
													return (
														<Badge key={`t-${i}`} variant="secondary" className="gap-1 font-mono text-xs">
															<span className="text-muted-foreground text-[10px]">{isLLM ? "LLM" : "SVC"}</span>
															{t.provider}
															{t.model ? `/${t.model}` : ""}
														</Badge>
													);
												})}
												{(rule.fallbacks || []).length > 0 && (
													<>
														<ArrowRight className="text-muted-foreground h-3.5 w-3.5" />
														{(rule.fallbacks || []).map((fb, i) => {
															const isLLM = fb.target_type === "llm" || !!fb.model;
															return (
																<Badge key={`fb-${i}`} variant="outline" className="gap-1 font-mono text-xs">
																	<span className="text-muted-foreground text-[10px]">{isLLM ? "LLM" : "SVC"}</span>
																	{fb.provider}
																	{fb.model ? `/${fb.model}` : ""}
																</Badge>
															);
														})}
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
								);
							})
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