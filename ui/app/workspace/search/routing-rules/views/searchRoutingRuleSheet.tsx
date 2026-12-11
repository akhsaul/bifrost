import { CustomerSelector } from "@/components/entitySelectors/customerSelector";
import { TeamSelector } from "@/components/entitySelectors/teamSelector";
import { VirtualKeySelector } from "@/components/entitySelectors/virtualKeySelector";
import { Badge } from "@/components/ui/badge";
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
	useCreateSearchRoutingRuleMutation,
	useGetSearchLLMTargetsQuery,
	useGetSearchProvidersQuery,
	useUpdateSearchRoutingRuleMutation,
	useValidateSearchCELMutation,
} from "@/lib/store/apis/searchApi";
import { ROUTING_RULE_SCOPES } from "@/lib/types/routingRules";
import {
	CreateSearchRoutingRuleRequest,
	SearchLLMTargetProvider,
	SearchProviderConfig,
	SearchRoutingFallback,
	SearchRoutingRule,
	SearchRoutingStrategy,
	SearchRoutingTarget,
	SearchTargetType,
} from "@/lib/types/search";
import { validateRoutingRules } from "@/lib/utils/celConverterRouting";
import { isValidRuleGroupType, normalizeRoutingRuleGroupQuery } from "@/lib/utils/routingRuleGroupQuery";
import { AlertTriangle, Plus, Trash2, X } from "lucide-react";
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

function inferTargetType(
	explicitType: SearchTargetType | undefined,
	providerName: string,
	modelName: string | undefined,
	dedicatedMap: Map<string, SearchProviderConfig>,
	llmMap: Map<string, SearchLLMTargetProvider>,
): SearchTargetType {
	if (explicitType === "service" || explicitType === "llm") {
		return explicitType;
	}
	const sp = dedicatedMap.get(providerName);
	if (sp) {
		return sp.type === "llm" ? "llm" : "service";
	}
	if (modelName?.trim() || llmMap.has(providerName)) {
		return "llm";
	}
	return "service";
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
	const allSearchProviders = searchProvidersData?.providers ?? [];
	const dedicatedProviders = useMemo(() => allSearchProviders.filter((p) => p.type !== "llm"), [allSearchProviders]);

	const { data: llmTargetsData } = useGetSearchLLMTargetsQuery();
	const llmTargets = llmTargetsData?.providers ?? [];

	const [createRule, { isLoading: isCreating }] = useCreateSearchRoutingRuleMutation();
	const [updateRule, { isLoading: isUpdating }] = useUpdateSearchRoutingRuleMutation();
	const [validateSearchCEL, { isLoading: isValidatingCEL }] = useValidateSearchCELMutation();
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
	const [celValid, setCelValid] = useState<boolean>(false);
	const [strategy, setStrategy] = useState<SearchRoutingStrategy>("priority");
	const [targets, setTargets] = useState<SearchRoutingTarget[]>([
		{ target_type: "service", provider: "", model: "", key_id: "", weight: 1, priority: 1 },
	]);
	const [fallbacks, setFallbacks] = useState<SearchRoutingFallback[]>([]);

	const dedicatedMap = useMemo(() => {
		const map = new Map<string, SearchProviderConfig>();
		for (const p of allSearchProviders) {
			map.set(p.name, p);
		}
		return map;
	}, [allSearchProviders]);

	const llmTargetMap = useMemo(() => {
		const map = new Map<string, SearchLLMTargetProvider>();
		for (const p of llmTargets) {
			map.set(p.provider, p);
		}
		return map;
	}, [llmTargets]);

	const availableConditionProviders = useMemo(() => {
		const names = new Set<string>();
		for (const p of dedicatedProviders) names.add(p.name);
		for (const p of llmTargets) names.add(p.provider);
		return Array.from(names);
	}, [dedicatedProviders, llmTargets]);

	const availableConditionModels = useMemo(() => {
		const models = new Set<string>();
		for (const p of llmTargets) {
			for (const m of p.models || []) {
				if (m.trim()) models.add(m.trim());
			}
		}
		return Array.from(models);
	}, [llmTargets]);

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
			setCelValid(false);
			setStrategy(editingRule.strategy || "priority");
			setTargets(
				editingRule.targets && editingRule.targets.length > 0
					? editingRule.targets.map((t, idx) => ({
							target_type: inferTargetType(t.target_type, t.provider, t.model, dedicatedMap, llmTargetMap),
							provider: t.provider || "",
							model: t.model || "",
							key_id: t.key_id || "",
							weight: t.weight ?? 1,
							priority: t.priority ?? idx + 1,
						}))
					: [{ target_type: "service", provider: "", model: "", key_id: "", weight: 1, priority: 1 }],
			);
			setFallbacks(
				(editingRule.fallbacks || []).map((fb) => ({
					target_type: inferTargetType(fb.target_type, fb.provider, fb.model, dedicatedMap, llmTargetMap),
					provider: fb.provider || "",
					model: fb.model || "",
					key_id: fb.key_id || "",
				})),
			);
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
			setCelValid(false);
			setStrategy("priority");
			setTargets([{ target_type: "service", provider: "", model: "", key_id: "", weight: 1, priority: 1 }]);
			setFallbacks([]);
		}
	}, [editingRule, open]);

	const handleQueryChange = useCallback((expression: string, newQuery: RuleGroupType) => {
		setCelExpression(expression);
		setQuery(newQuery);
		setCelError(null);
		setCelValid(false);
	}, []);

	const handleModeChange = useCallback((mode: ConditionMode) => {
		setConditionMode(mode);
		setCelError(null);
	}, []);

	const handleValidateCEL = async (): Promise<boolean> => {
		const trimmed = celExpression.trim();
		if (!trimmed) {
			setCelError(null);
			setCelValid(true);
			return true;
		}
		try {
			const res = await validateSearchCEL({ cel_expression: trimmed }).unwrap();
			if (!res.valid) {
				setCelValid(false);
				setCelError(res.error || "Invalid CEL expression");
				return false;
			}
			setCelError(null);
			setCelValid(true);
			return true;
		} catch (err) {
			const msg = getErrorMessage(err);
			setCelValid(false);
			setCelError(msg);
			return false;
		}
	};

	const addTarget = () => {
		if (strategy === "priority") {
			const maxPrio = targets.reduce((max, t) => Math.max(max, t.priority || 0), 0);
			setTargets((prev) => [...prev, { target_type: "service", provider: "", model: "", key_id: "", weight: 1, priority: maxPrio + 1 }]);
		} else {
			const remaining = Math.max(0, 1 - targets.reduce((sum, t) => sum + (t.weight || 0), 0));
			setTargets((prev) => [
				...prev,
				{
					target_type: "service",
					provider: "",
					model: "",
					key_id: "",
					weight: Number.parseFloat(remaining.toFixed(4)) || 0.5,
					priority: prev.length + 1,
				},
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
		setFallbacks((prev) => [...prev, { target_type: "service", provider: "", model: "", key_id: "" }]);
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
			toast.error("Every routing target must select a provider");
			return;
		}
		for (let i = 0; i < targets.length; i++) {
			const t = targets[i];
			const tt = t.target_type || "service";
			if (tt === "llm" && !t.model?.trim()) {
				toast.error(`Target ${i + 1}: select a web-search-capable model for LLM target ${t.provider}`);
				return;
			}
		}
		for (let i = 0; i < fallbacks.length; i++) {
			const fb = fallbacks[i];
			if (!fb.provider.trim()) continue;
			if ((fb.target_type || "service") === "llm" && !fb.model?.trim()) {
				toast.error(`Fallback ${i + 1}: select a web-search-capable model for LLM fallback ${fb.provider}`);
				return;
			}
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

		// Validate CEL expression against backend cel-go compiler before saving.
		const celOk = await handleValidateCEL();
		if (!celOk) {
			toast.error("Fix the CEL expression error before saving");
			return;
		}

		const validFallbacks: SearchRoutingFallback[] = fallbacks
			.filter((fb) => fb.provider.trim().length > 0)
			.map((fb) => ({
				target_type: fb.target_type || "service",
				provider: fb.provider.trim(),
				model: (fb.target_type || "service") === "llm" ? fb.model?.trim() || undefined : undefined,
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
			targets: targets.map((t, idx) => {
				const tt = t.target_type || "service";
				return {
					target_type: tt,
					provider: t.provider.trim(),
					model: tt === "llm" ? t.model?.trim() || undefined : undefined,
					key_id: t.key_id?.trim() || undefined,
					weight: strategy === "priority" ? 1 : t.weight,
					priority: strategy === "priority" ? t.priority || idx + 1 : undefined,
				};
			}),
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
			if (/cel/i.test(message)) {
				setCelError(message);
			}
			toast.error(message);
		}
	};

	const renderTargetWarning = (targetType: SearchTargetType, providerName: string, modelName?: string) => {
		if (!providerName.trim()) return null;
		if (targetType === "service") {
			const sp = dedicatedMap.get(providerName);
			if (!sp) {
				return (
					<div className="flex items-center gap-1.5 text-xs text-amber-600 dark:text-amber-400">
						<AlertTriangle className="h-3.5 w-3.5 shrink-0" />
						<span>Dedicated search provider &ldquo;{providerName}&rdquo; was not found in /workspace/search/providers.</span>
					</div>
				);
			}
			if (sp.enabled === false) {
				return (
					<div className="flex items-center gap-1.5 text-xs text-amber-600 dark:text-amber-400">
						<AlertTriangle className="h-3.5 w-3.5 shrink-0" />
						<span>Dedicated search provider &ldquo;{providerName}&rdquo; is currently disabled and will be skipped.</span>
					</div>
				);
			}
			const enabledKeys = (sp.keys || []).filter((k) => k.enabled !== false);
			if (sp.type === "service" && enabledKeys.length === 0) {
				return (
					<div className="flex items-center gap-1.5 text-xs text-amber-600 dark:text-amber-400">
						<AlertTriangle className="h-3.5 w-3.5 shrink-0" />
						<span>Dedicated search provider &ldquo;{providerName}&rdquo; has no enabled API keys.</span>
					</div>
				);
			}
		} else {
			const llmProv = llmTargetMap.get(providerName);
			if (!llmProv) {
				return (
					<div className="flex items-center gap-1.5 text-xs text-amber-600 dark:text-amber-400">
						<AlertTriangle className="h-3.5 w-3.5 shrink-0" />
						<span>LLM provider &ldquo;{providerName}&rdquo; has no web-search-capable models configured in /workspace/providers.</span>
					</div>
				);
			}
			if (modelName && !llmProv.models.includes(modelName)) {
				return (
					<div className="flex items-center gap-1.5 text-xs text-amber-600 dark:text-amber-400">
						<AlertTriangle className="h-3.5 w-3.5 shrink-0" />
						<span>
							Model &ldquo;{modelName}&rdquo; is not listed as web-search-capable on {providerName}.
						</span>
					</div>
				);
			}
		}
		return null;
	};

	const getKeysForTarget = (targetType: SearchTargetType, providerName: string) => {
		if (!providerName.trim()) return [];
		if (targetType === "service") {
			const sp = dedicatedMap.get(providerName);
			return (sp?.keys || []).filter((k) => k.enabled !== false).map((k) => ({ id: k.id || k.name, name: k.name }));
		}
		const llmProv = llmTargetMap.get(providerName);
		return (llmProv?.keys || []).map((k) => ({ id: k.id, name: k.name }));
	};

	return (
		<Sheet open={open} onOpenChange={onOpenChange}>
			<SheetContent className="flex w-full min-w-1/2 flex-col gap-4 overflow-x-hidden p-0 pt-4">
				<SheetHeader className="flex flex-col items-start py-4" headerClassName="mb-0 sticky -top-4 bg-card z-10 px-4 md:px-8">
					<SheetTitle>{isEditing ? "Edit Search Routing Rule" : "Create New Search Routing Rule"}</SheetTitle>
					<SheetDescription>
						Intercept web search requests matching this rule and route them to Dedicated Search Providers (Exa, Tavily, Brave) or
						web-search-capable LLM Model Providers. Unmatched requests bypass search completely.
					</SheetDescription>
				</SheetHeader>

				<form onSubmit={handleSubmit} className="flex grow flex-col">
					<div className="flex grow flex-col gap-6 px-4 pb-6 md:px-8">
						<div className="space-y-3">
							<Label htmlFor="search-rule-name">
								Rule Name <span className="text-red-500">*</span>
							</Label>
							<Input
								id="search-rule-name"
								placeholder="e.g., Route Gemini Flash Search to Exa"
								value={name}
								onChange={(e) => setName(e.target.value)}
								data-testid="search-routing-rule-name-input"
							/>
						</div>

						<div className="space-y-3">
							<Label htmlFor="search-rule-description">Description</Label>
							<Textarea
								id="search-rule-description"
								placeholder="Describe when and why this search routing rule applies..."
								rows={2}
								value={description}
								onChange={(e) => setDescription(e.target.value)}
							/>
						</div>

						<div className="flex items-center justify-between rounded-lg border p-4">
							<div className="space-y-0.5">
								<Label htmlFor="search-rule-enabled">Enable Rule</Label>
								<p className="text-muted-foreground text-sm">Only enabled rules intercept matching web search requests</p>
							</div>
							<Switch id="search-rule-enabled" checked={enabled} onCheckedChange={setEnabled} />
						</div>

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
								<p className="text-muted-foreground text-xs">Lower numbers = evaluated first (0 is highest)</p>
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
							<Label>Matching Condition (CEL)</Label>
							<p className="text-muted-foreground text-sm">
								Match incoming web search requests using Visual Builder or Raw CEL. Leave empty to match all web search requests in scope.
							</p>
							<CELRuleBuilder
								key={builderKey}
								initialQuery={query}
								onChange={handleQueryChange}
								providers={availableConditionProviders}
								models={availableConditionModels}
								allowCustomModels={true}
								allowCelMode={true}
								initialMode={conditionMode}
								initialCel={editingRule?.cel_expression ?? celExpression}
								onModeChange={handleModeChange}
								celError={celError}
								celValid={celValid}
								isValidating={isValidatingCEL}
								onValidateCel={handleValidateCEL}
							/>
						</div>

						<Separator />

						{/* Routing Targets */}
						<div className="space-y-3">
							<div className="flex items-center justify-between">
								<div>
									<Label>Routing Targets</Label>
									<p className="text-muted-foreground mt-0.5 text-xs">
										Route matched web search requests to Dedicated Search Providers or web-search-capable LLM Model Providers.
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
									const targetType: SearchTargetType = target.target_type || "service";
									const selectedLLM = targetType === "llm" ? llmTargetMap.get(target.provider) : undefined;
									const availableKeys = getKeysForTarget(targetType, target.provider);

									return (
										<div key={index} className="space-y-3 rounded-lg border p-3" data-testid={`search-routing-target-${index}`}>
											<div className="flex items-center justify-between">
												<div className="flex items-center gap-2">
													<span className="text-muted-foreground text-sm font-medium">Target {index + 1}</span>
													<Badge variant="outline" className="text-[10px]">
														{targetType === "llm" ? "LLM Model Provider" : "Dedicated Search"}
													</Badge>
												</div>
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

											<div className="grid grid-cols-1 gap-3 md:grid-cols-3">
												<div className="space-y-1.5">
													<Label className="text-xs">Target Type</Label>
													<Select
														value={targetType}
														onValueChange={(val) => {
															const nextType = val as SearchTargetType;
															updateTarget(index, {
																target_type: nextType,
																provider: "",
																model: "",
																key_id: "",
															});
														}}
													>
														<SelectTrigger className="h-9 text-sm" data-testid={`search-routing-target-${index}-type-select`}>
															<SelectValue />
														</SelectTrigger>
														<SelectContent>
															<SelectItem value="service">Dedicated Search Provider</SelectItem>
															<SelectItem value="llm">LLM Model Provider</SelectItem>
														</SelectContent>
													</Select>
												</div>

												<div className="space-y-1.5">
													<Label className="text-xs">{targetType === "llm" ? "Model Provider" : "Search Provider"}</Label>
													{targetType === "service" ? (
														<Select
															value={target.provider}
															onValueChange={(val) =>
																updateTarget(index, {
																	provider: val,
																	model: "",
																	key_id: "",
																})
															}
														>
															<SelectTrigger className="h-9 text-sm" data-testid={`search-routing-target-${index}-provider-select`}>
																<SelectValue placeholder="Select dedicated search..." />
															</SelectTrigger>
															<SelectContent>
																{dedicatedProviders.map((sp) => (
																	<SelectItem key={sp.name} value={sp.name}>
																		{sp.name} ({sp.service_type})
																	</SelectItem>
																))}
															</SelectContent>
														</Select>
													) : (
														<Select
															value={target.provider}
															onValueChange={(val) => {
																const llm = llmTargetMap.get(val);
																updateTarget(index, {
																	provider: val,
																	model: llm?.models?.[0] || "",
																	key_id: "",
																});
															}}
														>
															<SelectTrigger className="h-9 text-sm" data-testid={`search-routing-target-${index}-provider-select`}>
																<SelectValue placeholder="Select LLM provider..." />
															</SelectTrigger>
															<SelectContent>
																{llmTargets.map((lp) => (
																	<SelectItem key={lp.provider} value={lp.provider}>
																		{lp.provider} ({lp.models.length} search model{lp.models.length === 1 ? "" : "s"})
																	</SelectItem>
																))}
															</SelectContent>
														</Select>
													)}
												</div>

												{targetType === "llm" && (
													<div className="space-y-1.5">
														<Label className="text-xs">Web-Search Model</Label>
														<Select
															value={target.model || ""}
															onValueChange={(val) => updateTarget(index, { model: val })}
															disabled={!selectedLLM || selectedLLM.models.length === 0}
														>
															<SelectTrigger className="h-9 text-sm" data-testid={`search-routing-target-${index}-model-select`}>
																<SelectValue placeholder="Select search-capable model..." />
															</SelectTrigger>
															<SelectContent>
																{(selectedLLM?.models || []).map((m) => (
																	<SelectItem key={m} value={m}>
																		{m}
																	</SelectItem>
																))}
															</SelectContent>
														</Select>
													</div>
												)}
											</div>

											{renderTargetWarning(targetType, target.provider, target.model)}

											{availableKeys.length > 0 && (
												<div className="space-y-1.5">
													<Label className="text-xs">
														Pin Specific API Key <span className="text-muted-foreground">(optional; leave empty for load-balanced)</span>
													</Label>
													<div className="flex gap-1.5">
														<Select value={target.key_id || ""} onValueChange={(val) => updateTarget(index, { key_id: val })}>
															<SelectTrigger className="h-9 flex-1 text-sm">
																<SelectValue placeholder="Load-balanced across all enabled keys (default)" />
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
										Executed in order if primary targets fail, time out, or exceed their budget/rate limit.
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
										const fbType: SearchTargetType = fb.target_type || "service";
										const selectedLLM = fbType === "llm" ? llmTargetMap.get(fb.provider) : undefined;
										return (
											<div key={idx} className="space-y-2 rounded-lg border p-3">
												<div className="flex items-center gap-2">
													<div className="w-44">
														<Select
															value={fbType}
															onValueChange={(val) =>
																updateFallback(idx, {
																	target_type: val as SearchTargetType,
																	provider: "",
																	model: "",
																	key_id: "",
																})
															}
														>
															<SelectTrigger className="h-9 text-sm">
																<SelectValue />
															</SelectTrigger>
															<SelectContent>
																<SelectItem value="service">Dedicated Search</SelectItem>
																<SelectItem value="llm">LLM Provider</SelectItem>
															</SelectContent>
														</Select>
													</div>
													<div className="flex-1">
														{fbType === "service" ? (
															<Select
																value={fb.provider}
																onValueChange={(val) =>
																	updateFallback(idx, {
																		provider: val,
																		model: "",
																		key_id: "",
																	})
																}
															>
																<SelectTrigger className="h-9 text-sm">
																	<SelectValue placeholder="Select fallback search provider..." />
																</SelectTrigger>
																<SelectContent>
																	{dedicatedProviders.map((sp) => (
																		<SelectItem key={sp.name} value={sp.name}>
																			{sp.name} ({sp.service_type})
																		</SelectItem>
																	))}
																</SelectContent>
															</Select>
														) : (
															<Select
																value={fb.provider}
																onValueChange={(val) => {
																	const llm = llmTargetMap.get(val);
																	updateFallback(idx, {
																		provider: val,
																		model: llm?.models?.[0] || "",
																		key_id: "",
																	});
																}}
															>
																<SelectTrigger className="h-9 text-sm">
																	<SelectValue placeholder="Select fallback LLM provider..." />
																</SelectTrigger>
																<SelectContent>
																	{llmTargets.map((lp) => (
																		<SelectItem key={lp.provider} value={lp.provider}>
																			{lp.provider}
																		</SelectItem>
																	))}
																</SelectContent>
															</Select>
														)}
													</div>
													{fbType === "llm" && (
														<div className="flex-1">
															<Select
																value={fb.model || ""}
																onValueChange={(val) => updateFallback(idx, { model: val })}
																disabled={!selectedLLM || selectedLLM.models.length === 0}
															>
																<SelectTrigger className="h-9 text-sm">
																	<SelectValue placeholder="Select search-capable model..." />
																</SelectTrigger>
																<SelectContent>
																	{(selectedLLM?.models || []).map((m) => (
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
												{renderTargetWarning(fbType, fb.provider, fb.model)}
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