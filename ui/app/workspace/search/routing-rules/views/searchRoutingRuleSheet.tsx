import { CustomerSelector } from "@/components/entitySelectors/customerSelector";
import { TeamSelector } from "@/components/entitySelectors/teamSelector";
import { VirtualKeySelector } from "@/components/entitySelectors/virtualKeySelector";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ModelSelector } from "@/components/ui/modelSelector";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { getErrorMessage } from "@/lib/store";
import { useGetAllKeysQuery } from "@/lib/store/apis/providersApi";
import {
	useCreateSearchRoutingRuleMutation,
	useGetSearchProvidersQuery,
	useUpdateSearchRoutingRuleMutation,
} from "@/lib/store/apis/searchApi";
import { ROUTING_RULE_SCOPES } from "@/lib/types/routingRules";
import {
	CreateSearchRoutingRuleRequest,
	SearchProviderConfig,
	SearchRoutingFallback,
	SearchRoutingRule,
	SearchRoutingStrategy,
	SearchRoutingTarget,
} from "@/lib/types/search";
import { validateRoutingRules } from "@/lib/utils/celConverterRouting";
import { isValidRuleGroupType, normalizeRoutingRuleGroupQuery } from "@/lib/utils/routingRuleGroupQuery";
import { Plus, Trash2, X } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from "react";
import { RuleGroupType } from "react-querybuilder";
import { toast } from "sonner";

const defaultQuery: RuleGroupType = {
	combinator: "and",
	rules: [],
};

type ConditionMode = "builder" | "cel";

function initialConditionMode(rule?: SearchRoutingRule | null): ConditionMode {
	if (!rule) {
		return "builder";
	}
	const hasQuery = isValidRuleGroupType(rule.query) && (rule.query.rules?.length ?? 0) > 0;
	if (hasQuery) {
		return "builder";
	}
	return rule.cel_expression?.trim() ? "cel" : "builder";
}

// Lazy-load CEL builder (heavy dependency tree).
const CELRuleBuilderLazy = lazy(() =>
	import("@/app/workspace/search/routing-rules/components/celBuilder/celRuleBuilder").then((mod) => ({
		default: mod.CELRuleBuilder,
	})),
);
const CELRuleBuilder = (props: React.ComponentProps<typeof CELRuleBuilderLazy>) => (
	<Suspense fallback={<div className="text-sm text-gray-500">Loading CEL builder...</div>}>
		<CELRuleBuilderLazy {...props} />
	</Suspense>
);

interface SearchRoutingRuleSheetProps {
	open: boolean;
	onOpenChange: (open: boolean) => void;
	editingRule?: SearchRoutingRule | null;
}

export function SearchRoutingRuleSheet({ open, onOpenChange, editingRule }: SearchRoutingRuleSheetProps) {
	const isEditing = !!editingRule;
	const { data: searchProvidersData } = useGetSearchProvidersQuery();
	const searchProviders = searchProvidersData?.providers ?? [];
	const { data: allBifrostKeys = [] } = useGetAllKeysQuery();

	const [createRule, { isLoading: isCreating }] = useCreateSearchRoutingRuleMutation();
	const [updateRule, { isLoading: isUpdating }] = useUpdateSearchRoutingRuleMutation();
	const isLoading = isCreating || isUpdating;

	const [name, setName] = useState("");
	const [description, setDescription] = useState("");
	const [enabled, setEnabled] = useState(true);
	const [scope, setScope] = useState<string>("global");
	const [scopeId, setScopeId] = useState<string>("");
	const [priority, setPriority] = useState<number>(0);
	const [celExpression, setCelExpression] = useState<string>("");
	const [query, setQuery] = useState<RuleGroupType>(defaultQuery);
	const [conditionMode, setConditionMode] = useState<ConditionMode>("builder");
	const [builderKey, setBuilderKey] = useState(0);
	const [celError, setCelError] = useState<string | null>(null);
	const [strategy, setStrategy] = useState<SearchRoutingStrategy>("priority");
	const [targets, setTargets] = useState<SearchRoutingTarget[]>([{ provider: "", model: "", key_id: "", weight: 1, priority: 1 }]);
	const [fallbacks, setFallbacks] = useState<SearchRoutingFallback[]>([]);

	const providerMap = useMemo(() => {
		const map = new Map<string, SearchProviderConfig>();
		for (const p of searchProviders) {
			map.set(p.name, p);
		}
		return map;
	}, [searchProviders]);

	const availableProviders = useMemo(() => {
		const names = new Set<string>(searchProviders.map((p) => p.name));
		for (const t of targets) {
			if (t.provider?.trim()) names.add(t.provider.trim());
		}
		for (const fb of fallbacks) {
			if (fb.provider?.trim()) names.add(fb.provider.trim());
		}
		return Array.from(names);
	}, [searchProviders, targets, fallbacks]);

	const availableModels = useMemo(() => {
		const models = new Set<string>();
		for (const p of searchProviders) {
			for (const m of p.models || []) {
				if (m.trim()) models.add(m.trim());
			}
		}
		return Array.from(models);
	}, [searchProviders]);

	useEffect(() => {
		if (!open) return;
		if (editingRule) {
			setName(editingRule.name);
			setDescription(editingRule.description || "");
			setEnabled(editingRule.enabled !== false);
			setScope(editingRule.scope || "global");
			setScopeId(editingRule.scope_id || "");
			setPriority(editingRule.priority ?? 0);
			setCelExpression(editingRule.cel_expression || "");
			setQuery(normalizeRoutingRuleGroupQuery(editingRule.query));
			setConditionMode(initialConditionMode(editingRule));
			setBuilderKey((prev) => prev + 1);
			setCelError(null);
			setStrategy(editingRule.strategy || "priority");
			setTargets(
				editingRule.targets && editingRule.targets.length > 0
					? editingRule.targets.map((t, idx) => ({
							provider: t.provider || "",
							model: t.model || "",
							key_id: t.key_id || "",
							weight: t.weight ?? 1,
							priority: t.priority ?? idx + 1,
						}))
					: [{ provider: "", model: "", key_id: "", weight: 1, priority: 1 }],
			);
			setFallbacks((editingRule.fallbacks || []).map((fb) => ({ ...fb })));
		} else {
			setName("");
			setDescription("");
			setEnabled(true);
			setScope("global");
			setScopeId("");
			setPriority(0);
			setCelExpression("");
			setQuery(defaultQuery);
			setConditionMode("builder");
			setBuilderKey((prev) => prev + 1);
			setCelError(null);
			setStrategy("priority");
			setTargets([{ provider: "", model: "", key_id: "", weight: 1, priority: 1 }]);
			setFallbacks([]);
		}
	}, [editingRule, open]);

	const handleQueryChange = useCallback((expression: string, newQuery: RuleGroupType) => {
		setCelExpression(expression);
		setQuery(newQuery);
		setCelError(null);
	}, []);

	const handleModeChange = useCallback((mode: ConditionMode) => {
		setConditionMode(mode);
		setCelError(null);
	}, []);

	const addTarget = () => {
		if (strategy === "priority") {
			const maxPrio = targets.reduce((max, t) => Math.max(max, t.priority || 0), 0);
			setTargets((prev) => [...prev, { provider: "", model: "", key_id: "", weight: 1, priority: maxPrio + 1 }]);
		} else {
			const remaining = Math.max(0, 1 - targets.reduce((sum, t) => sum + (t.weight || 0), 0));
			setTargets((prev) => [
				...prev,
				{ provider: "", model: "", key_id: "", weight: Number.parseFloat(remaining.toFixed(4)) || 0.5, priority: prev.length + 1 },
			]);
		}
	};

	const removeTarget = (index: number) => {
		setTargets((prev) => prev.filter((_, i) => i !== index));
	};

	const updateTarget = (index: number, patch: Partial<SearchRoutingTarget>) => {
		setTargets((prev) => prev.map((t, i) => (i === index ? { ...t, ...patch } : t)));
	};

	const addFallback = () => {
		setFallbacks((prev) => [...prev, { provider: "", model: "", key_id: "" }]);
	};

	const removeFallback = (index: number) => {
		setFallbacks((prev) => prev.filter((_, i) => i !== index));
	};

	const updateFallback = (index: number, patch: Partial<SearchRoutingFallback>) => {
		setFallbacks((prev) => prev.map((fb, i) => (i === index ? { ...fb, ...patch } : fb)));
	};

	const totalWeight = targets.reduce((sum, t) => sum + (t.weight || 0), 0);

	const handleSubmit = async (e: React.FormEvent) => {
		e.preventDefault();
		setCelError(null);
		if (!name.trim()) {
			toast.error("Rule name is required");
			return;
		}
		if (scope !== "global" && !scopeId.trim()) {
			toast.error("Scope target is required when scope is not Global");
			return;
		}
		if (targets.length === 0 || targets.some((t) => !t.provider.trim())) {
			toast.error("Every routing target must select a Search Provider");
			return;
		}
		if (strategy !== "priority" && Math.abs(totalWeight - 1) > 0.001) {
			toast.error(`Target weights must sum to 1 (current: ${totalWeight.toFixed(4)})`);
			return;
		}

		if (conditionMode === "builder") {
			const regexErrors = validateRoutingRules(query);
			if (regexErrors.length > 0) {
				toast.error(`Invalid regex pattern:\n${regexErrors.join("\n")}`);
				return;
			}
		}

		const validFallbacks = fallbacks
			.filter((fb) => fb.provider.trim().length > 0)
			.map((fb) => ({
				provider: fb.provider.trim(),
				model: fb.model?.trim() || undefined,
				key_id: fb.key_id?.trim() || undefined,
			}));

		const payload: CreateSearchRoutingRuleRequest = {
			name: name.trim(),
			description: description.trim() || undefined,
			enabled,
			cel_expression: celExpression.trim(),
			query: conditionMode === "builder" ? query : undefined,
			strategy,
			scope,
			scope_id: scope === "global" ? undefined : scopeId.trim() || undefined,
			priority,
			targets: targets.map((t, idx) => ({
				provider: t.provider.trim(),
				model: t.model?.trim() || undefined,
				key_id: t.key_id?.trim() || undefined,
				weight: strategy === "priority" ? 1 : t.weight,
				priority: strategy === "priority" ? t.priority || idx + 1 : undefined,
			})),
			fallbacks: validFallbacks,
		};

		try {
			if (isEditing && editingRule) {
				await updateRule({ id: editingRule.id, data: payload }).unwrap();
				toast.success("Search routing rule updated");
			} else {
				await createRule(payload).unwrap();
				toast.success("Search routing rule created");
			}
			onOpenChange(false);
		} catch (err) {
			const message = getErrorMessage(err);
			if (conditionMode === "cel" && /cel expression/i.test(message)) {
				setCelError(message);
				return;
			}
			toast.error(message);
		}
	};

	const getAvailableKeysForSearchProvider = (sp?: SearchProviderConfig) => {
		if (!sp) return [];
		if (sp.type === "service") {
			return (sp.keys || []).map((k) => ({ id: k.id || k.name, name: k.name }));
		}
		if (sp.type === "llm" && sp.llm_provider) {
			return allBifrostKeys.filter((k) => k.provider === sp.llm_provider).map((k) => ({ id: k.key_id, name: k.name }));
		}
		return [];
	};

	return (
		<Sheet open={open} onOpenChange={onOpenChange}>
			<SheetContent className="flex w-full min-w-1/2 flex-col gap-4 overflow-x-hidden p-0 pt-4">
				<SheetHeader className="flex flex-col items-start py-4" headerClassName="mb-0 sticky -top-4 bg-card z-10 px-4 md:px-8">
					<SheetTitle>{isEditing ? "Edit Search Routing Rule" : "Create New Search Routing Rule"}</SheetTitle>
					<SheetDescription>
						Route search requests across Tavily, Exa, Brave, and LLM Search Providers (e.g. 3.8 Flash) with automatic budget/rate-limit
						failover.
					</SheetDescription>
				</SheetHeader>

				<form onSubmit={handleSubmit} className="flex grow flex-col">
					<div className="flex grow flex-col gap-6 px-4 pb-6 md:px-8">
						{/* Rule Name */}
						<div className="space-y-3">
							<Label htmlFor="search-rule-name">
								Rule Name <span className="text-red-500">*</span>
							</Label>
							<Input
								id="search-rule-name"
								placeholder="e.g., Primary Search: Tavily → Exa → 3.8 Flash"
								value={name}
								onChange={(e) => setName(e.target.value)}
								data-testid="search-routing-rule-name-input"
							/>
						</div>

						{/* Description */}
						<div className="space-y-3">
							<Label htmlFor="search-rule-description">Description</Label>
							<Textarea
								id="search-rule-description"
								placeholder="Describe what this search routing rule does..."
								rows={2}
								value={description}
								onChange={(e) => setDescription(e.target.value)}
							/>
						</div>

						{/* Enabled Switch */}
						<div className="flex items-center justify-between rounded-lg border p-4">
							<div className="space-y-0.5">
								<Label htmlFor="search-rule-enabled">Enable Rule</Label>
								<p className="text-muted-foreground text-sm">Rule will be active and applied to matching search requests</p>
							</div>
							<Switch id="search-rule-enabled" checked={enabled} onCheckedChange={setEnabled} />
						</div>

						{/* Scope and Priority */}
						<div className="grid grid-cols-1 gap-4 md:grid-cols-2">
							<div className="space-y-3">
								<Label>Scope</Label>
								<Select
									value={scope}
									onValueChange={(val) => {
										setScope(val);
										setScopeId("");
									}}
								>
									<SelectTrigger className="w-full">
										<SelectValue />
									</SelectTrigger>
									<SelectContent>
										{ROUTING_RULE_SCOPES.map((s) => (
											<SelectItem key={s.value} value={s.value}>
												{s.label}
											</SelectItem>
										))}
									</SelectContent>
								</Select>
							</div>

							<div className="space-y-3">
								<Label htmlFor="search-rule-priority">
									Priority <span className="text-red-500">*</span>
								</Label>
								<Input
									id="search-rule-priority"
									type="number"
									min={0}
									max={1000}
									value={priority}
									onChange={(e) => setPriority(Number.parseInt(e.target.value, 10) || 0)}
								/>
								<p className="text-muted-foreground text-xs">Lower numbers = higher priority (0 is highest)</p>
							</div>
						</div>

						{scope !== "global" && (
							<div className="space-y-2">
								<Label>
									{scope === "team" ? "Team" : scope === "customer" ? "Customer" : "Virtual Key"} <span className="text-red-500">*</span>
								</Label>
								{scope === "team" && <TeamSelector value={scopeId} onChange={setScopeId} />}
								{scope === "customer" && <CustomerSelector value={scopeId} onChange={setScopeId} />}
								{scope === "virtual_key" && <VirtualKeySelector value={scopeId} onChange={setScopeId} />}
							</div>
						)}

						<Separator />

						{/* CEL Rule Builder */}
						<div className="space-y-3">
							<Label>Rule Builder</Label>
							<p className="text-muted-foreground text-sm">
								Build conditions to determine when this search rule should apply. Leave empty to apply this rule to all search requests.
							</p>
							<CELRuleBuilder
								key={builderKey}
								initialQuery={query}
								onChange={handleQueryChange}
								providers={availableProviders}
								models={availableModels}
								allowCustomModels={true}
								allowCelMode={true}
								initialMode={conditionMode}
								initialCel={editingRule?.cel_expression ?? ""}
								onModeChange={handleModeChange}
								celError={celError}
							/>
						</div>

						<Separator />

						{/* Routing Targets */}
						<div className="space-y-3">
							<div className="flex items-center justify-between">
								<div>
									<Label>Routing Targets</Label>
									<p className="text-muted-foreground mt-0.5 text-xs">
										Choose routing strategy and candidate search providers. If a target hits its budget/rate limit, Bifrost moves to the
										next target or fallback.
									</p>
								</div>
								<div className="flex items-center gap-2">
									<Select value={strategy} onValueChange={(v) => setStrategy(v as SearchRoutingStrategy)}>
										<SelectTrigger className="h-8 w-[150px] text-xs">
											<SelectValue />
										</SelectTrigger>
										<SelectContent>
											<SelectItem value="priority">Priority Order</SelectItem>
											<SelectItem value="weighted">Static Weighted</SelectItem>
											<SelectItem value="adaptive">Adaptive</SelectItem>
										</SelectContent>
									</Select>
									<Button
										type="button"
										variant="outline"
										size="sm"
										onClick={addTarget}
										className="shrink-0 gap-2"
										data-testid="search-routing-target-add"
									>
										<Plus className="h-4 w-4" />
										Add Target
									</Button>
								</div>
							</div>

							<div className="space-y-3">
								{targets.map((target, index) => {
									const selectedProv = providerMap.get(target.provider);
									const isLLM = selectedProv?.type === "llm";
									const availableKeys = getAvailableKeysForSearchProvider(selectedProv);

									return (
										<div key={index} className="space-y-3 rounded-lg border p-3" data-testid={`search-routing-target-${index}`}>
											<div className="flex items-center justify-between">
												<span className="text-muted-foreground text-sm font-medium">Target {index + 1}</span>
												<div className="flex items-center gap-2">
													<Label className="text-muted-foreground text-xs">{strategy === "priority" ? "Priority" : "Weight"}</Label>
													{strategy === "priority" ? (
														<Input
															type="number"
															min={1}
															step={1}
															value={target.priority ?? index + 1}
															onChange={(e) => updateTarget(index, { priority: Number.parseInt(e.target.value, 10) || 1 })}
															className="h-8 w-24 text-sm"
														/>
													) : (
														<Input
															type="number"
															min={0.001}
															max={1}
															step={0.05}
															value={target.weight}
															onChange={(e) => updateTarget(index, { weight: Number.parseFloat(e.target.value) || 0 })}
															className="h-8 w-24 text-sm"
														/>
													)}
													{targets.length > 1 && (
														<Button type="button" variant="ghost" size="sm" onClick={() => removeTarget(index)} className="h-8 w-8 p-0">
															<Trash2 className="h-3.5 w-3.5" />
														</Button>
													)}
												</div>
											</div>

											<div className="grid grid-cols-1 gap-3 md:grid-cols-2">
												<div className="space-y-1.5">
													<Label className="text-xs">Search Provider</Label>
													<Select
														value={target.provider}
														onValueChange={(val) => {
															const prov = providerMap.get(val);
															updateTarget(index, {
																provider: val,
																model: prov?.type === "llm" ? prov.models?.[0] || "" : "",
																key_id: "",
															});
														}}
													>
														<SelectTrigger className="h-9 text-sm" data-testid={`search-routing-target-${index}-provider-select`}>
															<SelectValue placeholder="Select search provider..." />
														</SelectTrigger>
														<SelectContent>
															{searchProviders.map((sp) => (
																<SelectItem key={sp.name} value={sp.name}>
																	{sp.name} ({sp.type === "llm" ? `LLM: ${sp.llm_provider}` : sp.service_type})
																</SelectItem>
															))}
														</SelectContent>
													</Select>
												</div>

												{isLLM && (
													<div className="space-y-1.5">
														<Label className="text-xs">Search Model</Label>
														{selectedProv?.models && selectedProv.models.length > 0 ? (
															<Select
																value={target.model || selectedProv.models[0]}
																onValueChange={(val) => updateTarget(index, { model: val })}
															>
																<SelectTrigger className="h-9 text-sm">
																	<SelectValue placeholder="Select model..." />
																</SelectTrigger>
																<SelectContent>
																	{selectedProv.models.map((m) => (
																		<SelectItem key={m} value={m}>
																			{m}
																		</SelectItem>
																	))}
																</SelectContent>
															</Select>
														) : (
															<ModelSelector
																provider={selectedProv?.llm_provider || undefined}
																value={target.model || ""}
																onChange={(val) => updateTarget(index, { model: val })}
																allowCustomModel
																unfiltered
																className="!h-9 !min-h-9"
															/>
														)}
													</div>
												)}
											</div>

											{availableKeys.length > 0 && (
												<div className="space-y-1.5">
													<Label className="text-xs">
														Pin Specific API Key <span className="text-muted-foreground">(optional; leave empty for load-balanced)</span>
													</Label>
													<div className="flex gap-1.5">
														<Select value={target.key_id || ""} onValueChange={(val) => updateTarget(index, { key_id: val })}>
															<SelectTrigger className="h-9 flex-1 text-sm">
																<SelectValue placeholder="Load-balanced across all keys (default)" />
															</SelectTrigger>
															<SelectContent>
																{availableKeys.map((k) => (
																	<SelectItem key={k.id} value={k.id}>
																		{k.name}
																	</SelectItem>
																))}
															</SelectContent>
														</Select>
														{target.key_id && (
															<Button
																type="button"
																variant="outline"
																size="sm"
																onClick={() => updateTarget(index, { key_id: "" })}
																className="h-9 w-9 p-0"
															>
																<X className="h-3.5 w-3.5" />
															</Button>
														)}
													</div>
												</div>
											)}
										</div>
									);
								})}
							</div>
						</div>

						{/* Fallbacks */}
						<div className="space-y-3">
							<div className="flex items-center justify-between">
								<div>
									<Label>Fallbacks</Label>
									<p className="text-muted-foreground mt-0.5 text-xs">
										Executed in order if primary targets fail (e.g. 429 rate limit) or exceed their Bifrost budget/rate limit.
									</p>
								</div>
								<Button
									type="button"
									variant="outline"
									size="sm"
									onClick={addFallback}
									className="gap-2"
									data-testid="search-routing-fallback-add"
								>
									<Plus className="h-4 w-4" />
									Add Fallback
								</Button>
							</div>

							<div className="space-y-2">
								{fallbacks.length === 0 ? (
									<p className="text-muted-foreground text-sm">No fallbacks configured</p>
								) : (
									fallbacks.map((fb, idx) => {
										const selectedProv = providerMap.get(fb.provider);
										const isLLM = selectedProv?.type === "llm";
										return (
											<div key={idx} className="flex items-center gap-2 rounded-lg border p-3">
												<div className="flex-1">
													<Select
														value={fb.provider}
														onValueChange={(val) => {
															const prov = providerMap.get(val);
															updateFallback(idx, {
																provider: val,
																model: prov?.type === "llm" ? prov.models?.[0] || "" : "",
																key_id: "",
															});
														}}
													>
														<SelectTrigger className="h-9 text-sm">
															<SelectValue placeholder="Select fallback search provider..." />
														</SelectTrigger>
														<SelectContent>
															{searchProviders.map((sp) => (
																<SelectItem key={sp.name} value={sp.name}>
																	{sp.name} ({sp.type === "llm" ? `LLM: ${sp.llm_provider}` : sp.service_type})
																</SelectItem>
															))}
														</SelectContent>
													</Select>
												</div>
												{isLLM && (
													<div className="flex-1">
														<Select
															value={fb.model || selectedProv?.models?.[0] || ""}
															onValueChange={(val) => updateFallback(idx, { model: val })}
														>
															<SelectTrigger className="h-9 text-sm">
																<SelectValue placeholder="Select model..." />
															</SelectTrigger>
															<SelectContent>
																{(selectedProv?.models || []).map((m) => (
																	<SelectItem key={m} value={m}>
																		{m}
																	</SelectItem>
																))}
															</SelectContent>
														</Select>
													</div>
												)}
												<Button type="button" variant="ghost" size="sm" onClick={() => removeFallback(idx)} className="h-9 px-2">
													<Trash2 className="h-4 w-4" />
												</Button>
											</div>
										);
									})
								)}
							</div>
						</div>
					</div>

					<div className="bg-card sticky bottom-0 flex justify-end gap-3 border-t px-4 py-4 md:px-8">
						<Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={isLoading}>
							Cancel
						</Button>
						<Button type="submit" disabled={isLoading} data-testid="search-routing-rule-save-btn">
							{isEditing ? "Update Rule" : "Save Rule"}
						</Button>
					</div>
				</form>
			</SheetContent>
		</Sheet>
	);
}