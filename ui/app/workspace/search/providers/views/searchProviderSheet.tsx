import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { getErrorMessage } from "@/lib/store";
import {
	useCreateSearchProviderMutation,
	useResetSearchProviderUsageMutation,
	useUpdateSearchProviderMutation,
} from "@/lib/store/apis/searchApi";
import { SEARCH_SERVICE_OPTIONS, SearchKey, SearchProviderConfig, SearchServiceType } from "@/lib/types/search";
import { Link } from "@tanstack/react-router";
import { Info, Plus, RotateCcw, Trash2 } from "lucide-react";
import { useEffect, useState } from "react";
import { toast } from "sonner";

interface SearchProviderSheetProps {
	open: boolean;
	onOpenChange: (open: boolean) => void;
	editingProvider?: SearchProviderConfig | null;
}

const RESET_DURATION_OPTIONS = [
	{ value: "1m", label: "Every Minute (1m)" },
	{ value: "1h", label: "Hourly (1h)" },
	{ value: "1d", label: "Daily (1d)" },
	{ value: "1w", label: "Weekly (1w)" },
	{ value: "1M", label: "Monthly (1M)" },
	{ value: "1Y", label: "Yearly (1Y)" },
];

export function SearchProviderSheet({ open, onOpenChange, editingProvider }: SearchProviderSheetProps) {
	const isEditing = !!editingProvider;
	const isLegacyLLM = editingProvider?.type === "llm";
	const [createProvider, { isLoading: isCreating }] = useCreateSearchProviderMutation();
	const [updateProvider, { isLoading: isUpdating }] = useUpdateSearchProviderMutation();
	const [resetUsage, { isLoading: isResetting }] = useResetSearchProviderUsageMutation();
	const isLoading = isCreating || isUpdating;

	const [name, setName] = useState("");
	const [description, setDescription] = useState("");
	const [enabled, setEnabled] = useState(true);

	// Dedicated external search service state (Tavily, Exa, Brave)
	const [serviceType, setServiceType] = useState<SearchServiceType>("exa");
	const [baseUrl, setBaseUrl] = useState("");
	const [timeoutSeconds, setTimeoutSeconds] = useState("30");
	const [keys, setKeys] = useState<SearchKey[]>([{ name: "primary", value: "", weight: 1, priority: 1, enabled: true }]);

	// Governance (Budget & Rate Limit)
	const [budgetEnabled, setBudgetEnabled] = useState(false);
	const [budgetMaxLimit, setBudgetMaxLimit] = useState("");
	const [budgetResetDuration, setBudgetResetDuration] = useState("1M");
	const [costPerSearch, setCostPerSearch] = useState("");

	const [rateLimitEnabled, setRateLimitEnabled] = useState(false);
	const [requestMaxLimit, setRequestMaxLimit] = useState("");
	const [requestResetDuration, setRequestResetDuration] = useState("1M");

	useEffect(() => {
		if (!open) return;
		if (editingProvider) {
			setName(editingProvider.name);
			setDescription(editingProvider.description || "");
			setEnabled(editingProvider.enabled !== false);
			setServiceType(editingProvider.service_type || "exa");
			setBaseUrl(editingProvider.base_url || "");
			setTimeoutSeconds(
				editingProvider.timeout_seconds && editingProvider.timeout_seconds > 0 ? editingProvider.timeout_seconds.toString() : "30",
			);
			setKeys(
				editingProvider.keys && editingProvider.keys.length > 0
					? editingProvider.keys.map((k) => ({
							...k,
							priority: k.priority ?? 0,
							enabled: k.enabled !== false,
						}))
					: [{ name: "primary", value: "", weight: 1, priority: 1, enabled: true }],
			);
			if (editingProvider.budget) {
				setBudgetEnabled(true);
				setBudgetMaxLimit(editingProvider.budget.max_limit.toString());
				setBudgetResetDuration(editingProvider.budget.reset_duration || "1M");
				setCostPerSearch(editingProvider.budget.cost_per_search !== undefined ? editingProvider.budget.cost_per_search.toString() : "");
			} else {
				setBudgetEnabled(false);
				setBudgetMaxLimit("");
				setBudgetResetDuration("1M");
				setCostPerSearch("");
			}
			if (editingProvider.rate_limit) {
				setRateLimitEnabled(true);
				setRequestMaxLimit(editingProvider.rate_limit.request_max_limit.toString());
				setRequestResetDuration(editingProvider.rate_limit.request_reset_duration || "1M");
			} else {
				setRateLimitEnabled(false);
				setRequestMaxLimit("");
				setRequestResetDuration("1M");
			}
		} else {
			setName("");
			setDescription("");
			setEnabled(true);
			setServiceType("exa");
			setBaseUrl("");
			setTimeoutSeconds("30");
			setKeys([{ name: "primary", value: "", weight: 1, priority: 1, enabled: true }]);
			setBudgetEnabled(false);
			setBudgetMaxLimit("");
			setBudgetResetDuration("1M");
			setCostPerSearch("");
			setRateLimitEnabled(false);
			setRequestMaxLimit("");
			setRequestResetDuration("1M");
		}
	}, [editingProvider, open]);

	const addKeyRow = () => {
		setKeys((prev) => [...prev, { name: `key-${prev.length + 1}`, value: "", weight: 1, priority: prev.length + 1, enabled: true }]);
	};

	const removeKeyRow = (idx: number) => {
		setKeys((prev) => prev.filter((_, i) => i !== idx));
	};

	const updateKeyRow = (idx: number, patch: Partial<SearchKey>) => {
		setKeys((prev) => prev.map((k, i) => (i === idx ? { ...k, ...patch } : k)));
	};

	const handleResetUsage = async () => {
		if (!editingProvider) return;
		try {
			await resetUsage(editingProvider.name).unwrap();
			toast.success("Usage counters reset to zero");
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	};

	const handleSubmit = async (e: React.FormEvent) => {
		e.preventDefault();
		const trimmedName = name.trim();
		if (!trimmedName) {
			toast.error("Search provider name is required");
			return;
		}

		const parsedTimeout = Number.parseInt(timeoutSeconds, 10) || 30;
		if (!isLegacyLLM) {
			if (parsedTimeout < 1 || parsedTimeout > 300) {
				toast.error("Timeout must be between 1 and 300 seconds");
				return;
			}
			if (keys.length === 0) {
				toast.error("At least one API key is required for dedicated search providers");
				return;
			}
			for (const k of keys) {
				if (!k.name.trim()) {
					toast.error("Each API key must have a name");
					return;
				}
				if (!isEditing && !k.value.trim()) {
					toast.error(`API key value is required for "${k.name}"`);
					return;
				}
			}
		}

		const payload: SearchProviderConfig =
			isLegacyLLM && editingProvider
				? {
						...editingProvider,
						description: description.trim() || undefined,
						enabled,
					}
				: {
						name: trimmedName,
						description: description.trim() || undefined,
						type: "service",
						enabled,
						service_type: serviceType,
						base_url: baseUrl.trim() || undefined,
						timeout_seconds: parsedTimeout,
						keys: keys.map((k) => ({
							...k,
							name: k.name.trim(),
							weight: k.weight > 0 ? k.weight : 1,
							priority: k.priority && k.priority > 0 ? k.priority : 0,
							enabled: k.enabled !== false,
						})),
						budget: budgetEnabled
							? {
									max_limit: Number.parseFloat(budgetMaxLimit) || 0,
									reset_duration: budgetResetDuration,
									...(costPerSearch.trim() !== "" ? { cost_per_search: Number.parseFloat(costPerSearch) } : {}),
								}
							: null,
						rate_limit: rateLimitEnabled
							? {
									request_max_limit: Number.parseInt(requestMaxLimit, 10) || 0,
									request_reset_duration: requestResetDuration,
								}
							: null,
					};

		try {
			if (isEditing && editingProvider) {
				await updateProvider({ name: editingProvider.name, data: payload }).unwrap();
				toast.success("Search provider updated");
			} else {
				await createProvider(payload).unwrap();
				toast.success("Search provider created");
			}
			onOpenChange(false);
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	};

	const selectedServiceMeta = SEARCH_SERVICE_OPTIONS.find((s) => s.value === serviceType);

	return (
		<Sheet open={open} onOpenChange={onOpenChange}>
			<SheetContent className="flex w-full min-w-1/2 flex-col gap-4 overflow-x-hidden p-0 pt-4">
				<SheetHeader className="flex flex-col items-start py-4" headerClassName="mb-0 sticky -top-4 bg-card z-10 px-4 md:px-8">
					<SheetTitle>{isEditing ? "Edit Dedicated Search Provider" : "Add Dedicated Search Provider"}</SheetTitle>
					<SheetDescription>
						Configure an external search API (Tavily, Exa, Brave) with multiple API keys, per-provider timeout, budgets, and rate limits.
					</SheetDescription>
				</SheetHeader>

				<form onSubmit={handleSubmit} className="flex grow flex-col">
					<div className="flex grow flex-col gap-6 px-4 pb-6 md:px-8">
						<div className="bg-muted/40 flex items-start gap-2.5 rounded-lg border p-3 text-xs">
							<Info className="text-primary mt-0.5 h-4 w-4 shrink-0" />
							<div>
								Looking for LLM-based web search (Gemini, Perplexity, OpenAI, Anthropic)? Those are managed in{" "}
								<Link to="/workspace/providers" className="text-primary font-medium underline underline-offset-2">
									Model Providers
								</Link>{" "}
								and selected directly inside Search Routing Rules.
							</div>
						</div>

						<div className="grid grid-cols-1 gap-4 md:grid-cols-2">
							<div className="space-y-2">
								<Label htmlFor="search-provider-name">
									Name <span className="text-red-500">*</span>
								</Label>
								<Input
									id="search-provider-name"
									placeholder="e.g., exa-prod or tavily-main"
									value={name}
									onChange={(e) => setName(e.target.value)}
									disabled={isEditing}
									data-testid="search-provider-name-input"
								/>
							</div>

							{!isLegacyLLM && (
								<div className="space-y-2">
									<Label>
										Search Service <span className="text-red-500">*</span>
									</Label>
									<Select value={serviceType} onValueChange={(v) => setServiceType(v as SearchServiceType)}>
										<SelectTrigger className="w-full" data-testid="search-provider-service-type-select">
											<SelectValue />
										</SelectTrigger>
										<SelectContent>
											{SEARCH_SERVICE_OPTIONS.map((opt) => (
												<SelectItem key={opt.value} value={opt.value}>
													{opt.label}
												</SelectItem>
											))}
										</SelectContent>
									</Select>
								</div>
							)}
						</div>

						<div className="space-y-2">
							<Label htmlFor="search-provider-desc">Description</Label>
							<Textarea
								id="search-provider-desc"
								rows={2}
								placeholder="Optional description..."
								value={description}
								onChange={(e) => setDescription(e.target.value)}
							/>
						</div>

						<div className="flex items-center justify-between rounded-lg border p-4">
							<div className="space-y-0.5">
								<Label htmlFor="search-provider-enabled">Enable Search Provider</Label>
								<p className="text-muted-foreground text-sm">Allow Search Routing Rules and /v1/search to use this provider</p>
							</div>
							<Switch id="search-provider-enabled" checked={enabled} onCheckedChange={setEnabled} />
						</div>

						{!isLegacyLLM && (
							<>
								<Separator />

								<div className="space-y-4">
									<div className="grid grid-cols-1 gap-4 md:grid-cols-2">
										<div className="space-y-2">
											<Label htmlFor="search-provider-baseurl">Base URL Override (optional)</Label>
											<Input
												id="search-provider-baseurl"
												placeholder={selectedServiceMeta?.defaultBaseUrl || "https://..."}
												value={baseUrl}
												onChange={(e) => setBaseUrl(e.target.value)}
											/>
										</div>

										<div className="space-y-2">
											<Label htmlFor="search-provider-timeout">Timeout (seconds)</Label>
											<Input
												id="search-provider-timeout"
												type="number"
												min={1}
												max={300}
												step={1}
												value={timeoutSeconds}
												onChange={(e) => setTimeoutSeconds(e.target.value)}
												data-testid="search-provider-timeout-input"
											/>
											<p className="text-muted-foreground text-xs">Per-request HTTP timeout for this search API (1–300s, default 30s).</p>
										</div>
									</div>

									<div className="space-y-3">
										<div className="flex items-center justify-between">
											<div>
												<Label>
													API Keys <span className="text-red-500">*</span>
												</Label>
												<p className="text-muted-foreground text-xs">
													Configure multiple keys for priority failover or weighted rotation. Supports literal keys or{" "}
													<code>env.VAR_NAME</code>.
												</p>
											</div>
											<Button
												type="button"
												variant="outline"
												size="sm"
												onClick={addKeyRow}
												className="gap-1.5"
												data-testid="search-provider-add-key-btn"
											>
												<Plus className="h-3.5 w-3.5" />
												Add Key
											</Button>
										</div>

										<div className="space-y-2">
											<div className="text-muted-foreground grid grid-cols-12 gap-2 px-2.5 text-[11px] font-medium">
												<div className="col-span-3">Name</div>
												<div className="col-span-4">API Key / env.VAR</div>
												<div className="col-span-2">Priority</div>
												<div className="col-span-1">Weight</div>
												<div className="col-span-1 text-center">On</div>
												<div className="col-span-1" />
											</div>
											{keys.map((k, idx) => (
												<div key={k.id || idx} className="grid grid-cols-12 items-center gap-2 rounded-lg border p-2.5">
													<div className="col-span-3">
														<Input
															placeholder="Key name"
															value={k.name}
															onChange={(e) => updateKeyRow(idx, { name: e.target.value })}
															className="h-8 text-xs"
															data-testid={`search-provider-key-${idx}-name`}
														/>
													</div>
													<div className="col-span-4">
														<Input
															placeholder={isEditing ? "Unchanged or new key / env.VAR" : "API Key or env.VAR"}
															value={k.value}
															onChange={(e) => updateKeyRow(idx, { value: e.target.value })}
															className="h-8 font-mono text-xs"
															data-testid={`search-provider-key-${idx}-value`}
														/>
													</div>
													<div className="col-span-2">
														<Input
															type="number"
															min={0}
															step={1}
															placeholder="0"
															value={k.priority ?? 0}
															onChange={(e) => updateKeyRow(idx, { priority: Number.parseInt(e.target.value, 10) || 0 })}
															className="h-8 text-xs"
															title="Lower >0 tried first; 0 uses weighted selection"
															data-testid={`search-provider-key-${idx}-priority`}
														/>
													</div>
													<div className="col-span-1">
														<Input
															type="number"
															min={0.1}
															step={0.1}
															placeholder="1"
															value={k.weight}
															onChange={(e) => updateKeyRow(idx, { weight: Number.parseFloat(e.target.value) || 1 })}
															className="h-8 text-xs"
														/>
													</div>
													<div className="col-span-1 flex justify-center">
														<Switch
															checked={k.enabled !== false}
															onCheckedChange={(checked) => updateKeyRow(idx, { enabled: checked })}
															aria-label={`Enable key ${k.name}`}
														/>
													</div>
													<div className="col-span-1 flex justify-end">
														{keys.length > 1 && (
															<Button type="button" variant="ghost" size="icon" onClick={() => removeKeyRow(idx)} className="h-8 w-8">
																<Trash2 className="h-3.5 w-3.5" />
															</Button>
														)}
													</div>
												</div>
											))}
										</div>
									</div>
								</div>

								<Separator />

								{/* Governance: Budget & Rate Limit */}
								<div className="space-y-4">
									<div className="flex items-center justify-between">
										<div>
											<Label className="text-sm font-medium">Budget & Rate Limits (Auto-Fallback Trigger)</Label>
											<p className="text-muted-foreground text-xs">
												When a search provider reaches its budget or request limit, Bifrost automatically routes to the next fallback.
											</p>
										</div>
										{isEditing && (editingProvider?.budget || editingProvider?.rate_limit) && (
											<Button
												type="button"
												variant="outline"
												size="sm"
												onClick={handleResetUsage}
												disabled={isResetting}
												className="gap-1.5 text-xs"
											>
												<RotateCcw className="h-3.5 w-3.5" />
												Reset Usage
											</Button>
										)}
									</div>

									<div className="space-y-3 rounded-lg border p-3.5">
										<div className="flex items-center justify-between">
											<Label htmlFor="search-budget-switch">Enable Spend Budget (USD)</Label>
											<Switch id="search-budget-switch" checked={budgetEnabled} onCheckedChange={setBudgetEnabled} />
										</div>
										{budgetEnabled && (
											<div className="grid grid-cols-1 gap-3 pt-2 md:grid-cols-3">
												<div className="space-y-1.5">
													<Label className="text-xs">Max Spend (USD)</Label>
													<Input
														type="number"
														min={0.01}
														step={0.01}
														placeholder="10.00"
														value={budgetMaxLimit}
														onChange={(e) => setBudgetMaxLimit(e.target.value)}
														className="h-8 text-xs"
													/>
												</div>
												<div className="space-y-1.5">
													<Label className="text-xs">Reset Window</Label>
													<Select value={budgetResetDuration} onValueChange={setBudgetResetDuration}>
														<SelectTrigger className="h-8 text-xs">
															<SelectValue />
														</SelectTrigger>
														<SelectContent>
															{RESET_DURATION_OPTIONS.map((opt) => (
																<SelectItem key={opt.value} value={opt.value}>
																	{opt.label}
																</SelectItem>
															))}
														</SelectContent>
													</Select>
												</div>
												<div className="space-y-1.5">
													<Label className="text-xs">Cost per Search (USD, optional)</Label>
													<Input
														type="number"
														min={0}
														step={0.0001}
														placeholder={selectedServiceMeta ? selectedServiceMeta.defaultCost.toString() : "0.005"}
														value={costPerSearch}
														onChange={(e) => setCostPerSearch(e.target.value)}
														className="h-8 text-xs"
													/>
												</div>
											</div>
										)}
									</div>

									<div className="space-y-3 rounded-lg border p-3.5">
										<div className="flex items-center justify-between">
											<Label htmlFor="search-ratelimit-switch">Enable Request Rate Limit</Label>
											<Switch id="search-ratelimit-switch" checked={rateLimitEnabled} onCheckedChange={setRateLimitEnabled} />
										</div>
										{rateLimitEnabled && (
											<div className="grid grid-cols-1 gap-3 pt-2 md:grid-cols-2">
												<div className="space-y-1.5">
													<Label className="text-xs">Max Search Requests</Label>
													<Input
														type="number"
														min={1}
														step={1}
														placeholder="1000"
														value={requestMaxLimit}
														onChange={(e) => setRequestMaxLimit(e.target.value)}
														className="h-8 text-xs"
													/>
												</div>
												<div className="space-y-1.5">
													<Label className="text-xs">Reset Window</Label>
													<Select value={requestResetDuration} onValueChange={setRequestResetDuration}>
														<SelectTrigger className="h-8 text-xs">
															<SelectValue />
														</SelectTrigger>
														<SelectContent>
															{RESET_DURATION_OPTIONS.map((opt) => (
																<SelectItem key={opt.value} value={opt.value}>
																	{opt.label}
																</SelectItem>
															))}
														</SelectContent>
													</Select>
												</div>
											</div>
										)}
									</div>
								</div>
							</>
						)}
					</div>

					<div className="bg-card sticky bottom-0 flex justify-end gap-3 border-t px-4 py-4 md:px-8">
						<Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={isLoading}>
							Cancel
						</Button>
						<Button type="submit" disabled={isLoading} data-testid="search-provider-save-btn">
							{isEditing ? "Update Provider" : "Save Provider"}
						</Button>
					</div>
				</form>
			</SheetContent>
		</Sheet>
	);
}