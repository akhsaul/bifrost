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
import { ArrowUpRight, Clock, Edit, Globe, Info, KeyRound, Network, Plus, Search, Sparkles, Trash2 } from "lucide-react";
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
				Manage dedicated external search APIs (Tavily, Exa, Brave) with multiple API keys, per-provider timeouts, budgets, and rate limits
			</PageTitle>

			<div className="bg-muted/40 flex flex-wrap items-center justify-between gap-3 rounded-md border px-3.5 py-2.5 text-xs">
				<div className="flex items-start gap-2.5">
					<Info className="text-primary mt-0.5 h-4 w-4 shrink-0" />
					<div>
						<span className="font-medium">LLM-backed web search providers are managed in Model Providers.</span> OpenAI, Anthropic, Gemini,
						Perplexity, and other web-search-capable LLMs inherit their timeout, idle, connection, and key settings from{" "}
						<Link to="/workspace/providers" className="text-primary font-medium underline underline-offset-2">
							Model Providers
						</Link>{" "}
						and can be targeted directly inside Search Routing Rules.
					</div>
				</div>
				<Button variant="outline" size="sm" asChild className="h-7 gap-1 text-xs">
					<Link to="/workspace/providers">
						Open Model Providers
						<ArrowUpRight className="h-3.5 w-3.5" />
					</Link>
				</Button>
			</div>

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
							<TableHead>Service</TableHead>
							<TableHead>API Keys</TableHead>
							<TableHead>Timeout</TableHead>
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
										<p className="text-sm font-medium">No Dedicated Search Providers Configured</p>
										<p className="text-muted-foreground text-xs">
											Add an external search API (Tavily, Exa, or Brave) with one or more API keys and a custom timeout, or target your
											configured LLM providers directly in Search Routing Rules.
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
								const totalKeys = (prov.keys || []).length;
								const enabledKeys = (prov.keys || []).filter((k) => k.enabled !== false).length;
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
												<div className="flex flex-wrap items-center gap-1.5">
													<Badge variant="secondary" className="gap-1 text-xs">
														<Sparkles className="h-3 w-3" />
														Legacy LLM ({getProviderLabel(prov.llm_provider || "")})
													</Badge>
												</div>
											) : (
												<Badge variant="secondary" className="gap-1 text-xs">
													<Globe className="h-3 w-3" />
													{serviceLabel}
												</Badge>
											)}
										</TableCell>
										<TableCell>
											{prov.type === "llm" ? (
												<span className="text-muted-foreground text-xs">Managed in Model Providers</span>
											) : (
												<div className="flex items-center gap-1.5 text-xs">
													<KeyRound className="text-muted-foreground h-3.5 w-3.5" />
													<span>
														{enabledKeys}/{totalKeys} enabled
													</span>
												</div>
											)}
										</TableCell>
										<TableCell>
											{prov.type === "llm" ? (
												<span className="text-muted-foreground text-xs">Model Provider</span>
											) : (
												<div className="flex items-center gap-1 text-xs">
													<Clock className="text-muted-foreground h-3.5 w-3.5" />
													<span>{prov.timeout_seconds && prov.timeout_seconds > 0 ? prov.timeout_seconds : 30}s</span>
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
