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
import { getProviderLabel } from "@/lib/constants/logs";
import { getErrorMessage } from "@/lib/store";
import { useDeleteSearchProviderMutation, useGetSearchProvidersQuery, useUpdateSearchProviderMutation } from "@/lib/store/apis/searchApi";
import { SEARCH_SERVICE_OPTIONS, SearchProviderConfig } from "@/lib/types/search";
import { Link } from "@tanstack/react-router";
import { Edit, Globe, KeyRound, Network, Plus, Search, Sparkles, Trash2 } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { SearchProviderSheet } from "./searchProviderSheet";

export function SearchProvidersView() {
	const [search, setSearch] = useState("");
	const [sheetOpen, setSheetOpen] = useState(false);
	const [editingProvider, setEditingProvider] = useState<SearchProviderConfig | null>(null);
	const [deleteTarget, setDeleteTarget] = useState<string | null>(null);

	const { data, isLoading } = useGetSearchProvidersQuery(search.trim() ? { search: search.trim() } : undefined, { pollingInterval: 5000 });
	const [updateProvider] = useUpdateSearchProviderMutation();
	const [deleteProvider, { isLoading: isDeleting }] = useDeleteSearchProviderMutation();

	const providers = data?.providers ?? [];

	const handleAdd = () => {
		setEditingProvider(null);
		setSheetOpen(true);
	};

	const handleEdit = (prov: SearchProviderConfig) => {
		setEditingProvider(prov);
		setSheetOpen(true);
	};

	const handleToggleEnabled = async (prov: SearchProviderConfig, nextEnabled: boolean) => {
		try {
			await updateProvider({
				name: prov.name,
				data: { ...prov, enabled: nextEnabled },
			}).unwrap();
			toast.success(`${prov.name} ${nextEnabled ? "enabled" : "disabled"}`);
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	};

	const handleConfirmDelete = async () => {
		if (!deleteTarget) return;
		try {
			await deleteProvider(deleteTarget).unwrap();
			toast.success("Search provider deleted");
			setDeleteTarget(null);
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	};

	return (
		<div className="flex flex-col gap-4 overflow-y-auto">
			<PageTitle>
				Configure LLM-backed search models (using Bifrost provider keys) and external search APIs (Tavily, Exa, Brave) with budgets & rate
				limits
			</PageTitle>

			<div className="flex flex-wrap items-center justify-between gap-2">
				<div className="relative w-full max-w-sm">
					<Search className="text-muted-foreground absolute top-2.5 left-2.5 h-4 w-4" />
					<Input
						placeholder="Search providers..."
						value={search}
						onChange={(e) => setSearch(e.target.value)}
						className="h-9 pl-9 text-sm"
						data-testid="search-providers-search-input"
					/>
				</div>
				<div className="flex items-center gap-2">
					<Button variant="outline" size="sm" asChild className="gap-2">
						<Link to="/workspace/search/routing-rules">
							<Network className="h-4 w-4" />
							Search Routing Rules
						</Link>
					</Button>
					<Button size="sm" onClick={handleAdd} className="gap-2" data-testid="search-providers-add-btn">
						<Plus className="h-4 w-4" />
						Add Search Provider
					</Button>
				</div>
			</div>

			<div className="rounded-sm border">
				<Table>
					<TableHeader>
						<TableRow>
							<TableHead>Name</TableHead>
							<TableHead>Type</TableHead>
							<TableHead>Backend / Models</TableHead>
							<TableHead>Authentication</TableHead>
							<TableHead>Budget & Rate Limit</TableHead>
							<TableHead>Enabled</TableHead>
							<TableHead className="text-right">Actions</TableHead>
						</TableRow>
					</TableHeader>
					<TableBody>
						{isLoading ? (
							<TableRow>
								<TableCell colSpan={7} className="text-muted-foreground py-8 text-center text-sm">
									Loading search providers...
								</TableCell>
							</TableRow>
						) : providers.length === 0 ? (
							<TableRow>
								<TableCell colSpan={7} className="py-10 text-center">
									<div className="mx-auto flex max-w-md flex-col items-center gap-2">
										<Globe className="text-muted-foreground h-8 w-8" />
										<p className="text-sm font-medium">No Search Providers Configured</p>
										<p className="text-muted-foreground text-xs">
											Add an LLM Search Provider (such as Gemini 3.8 Flash or Perplexity Sonar using your existing Bifrost keys) or an
											external search API (Tavily, Exa, Brave).
										</p>
										<Button size="sm" onClick={handleAdd} className="mt-2 gap-1.5">
											<Plus className="h-4 w-4" />
											Add Search Provider
										</Button>
									</div>
								</TableCell>
							</TableRow>
						) : (
							providers.map((prov) => {
								const serviceLabel = SEARCH_SERVICE_OPTIONS.find((s) => s.value === prov.service_type)?.label || prov.service_type;
								return (
									<TableRow
										key={prov.name}
										className="cursor-pointer"
										onClick={() => handleEdit(prov)}
										data-testid={`search-provider-row-${prov.name}`}
									>
										<TableCell className="font-medium">
											<div>{prov.name}</div>
											{prov.description && <div className="text-muted-foreground text-xs">{prov.description}</div>}
										</TableCell>
										<TableCell>
											{prov.type === "llm" ? (
												<Badge variant="secondary" className="gap-1 text-xs">
													<Sparkles className="h-3 w-3" />
													LLM Search
												</Badge>
											) : (
												<Badge variant="outline" className="gap-1 text-xs">
													<Globe className="h-3 w-3" />
													Search Service
												</Badge>
											)}
										</TableCell>
										<TableCell>
											{prov.type === "llm" ? (
												<div className="flex flex-wrap items-center gap-1.5">
													<Badge variant="outline" className="text-xs font-semibold">
														{getProviderLabel(prov.llm_provider || "")}
													</Badge>
													{(prov.models || []).map((m) => (
														<Badge key={m} variant="secondary" className="font-mono text-xs">
															{m}
														</Badge>
													))}
												</div>
											) : (
												<Badge variant="secondary" className="text-xs">
													{serviceLabel}
												</Badge>
											)}
										</TableCell>
										<TableCell>
											{prov.type === "llm" ? (
												<span className="text-muted-foreground text-xs">Uses Bifrost Provider Keys</span>
											) : (
												<div className="flex items-center gap-1 text-xs">
													<KeyRound className="text-muted-foreground h-3.5 w-3.5" />
													<span>{(prov.keys || []).length} key(s)</span>
												</div>
											)}
										</TableCell>
										<TableCell>
											<div className="flex flex-col gap-1 text-xs">
												{prov.budget ? (
													<span>
														Budget: ${(prov.budget.current_usage ?? 0).toFixed(3)} / ${prov.budget.max_limit.toFixed(2)} (
														{prov.budget.reset_duration})
													</span>
												) : (
													<span className="text-muted-foreground">No spend cap</span>
												)}
												{prov.rate_limit ? (
													<span>
														Requests: {prov.rate_limit.request_current_usage ?? 0} / {prov.rate_limit.request_max_limit} (
														{prov.rate_limit.request_reset_duration})
													</span>
												) : (
													<span className="text-muted-foreground">No request limit</span>
												)}
											</div>
										</TableCell>
										<TableCell onClick={(e) => e.stopPropagation()}>
											<Switch checked={prov.enabled !== false} onCheckedChange={(checked) => handleToggleEnabled(prov, checked)} />
										</TableCell>
										<TableCell className="text-right" onClick={(e) => e.stopPropagation()}>
											<div className="flex items-center justify-end gap-1">
												<Button variant="ghost" size="icon" className="h-8 w-8" onClick={() => handleEdit(prov)}>
													<Edit className="h-4 w-4" />
												</Button>
												<Button variant="ghost" size="icon" className="text-destructive h-8 w-8" onClick={() => setDeleteTarget(prov.name)}>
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

			<SearchProviderSheet open={sheetOpen} onOpenChange={setSheetOpen} editingProvider={editingProvider} />

			<AlertDialog open={!!deleteTarget} onOpenChange={(open) => !open && setDeleteTarget(null)}>
				<AlertDialogContent>
					<AlertDialogHeader>
						<AlertDialogTitle>Delete Search Provider</AlertDialogTitle>
						<AlertDialogDescription>
							Are you sure you want to delete search provider <strong>{deleteTarget}</strong>?
						</AlertDialogDescription>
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