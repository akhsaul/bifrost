/**
 * Proxy Rule Dialog (Sheet)
 * Create/Edit form for Antigravity proxy rules with visual CEL Rule Builder,
 * multi-target strategy selection, fallbacks, scopes, and chain-rule controls.
 */

import { CustomerSelector } from "@/components/entitySelectors/customerSelector";
import { TeamSelector } from "@/components/entitySelectors/teamSelector";
import { VirtualKeySelector } from "@/components/entitySelectors/virtualKeySelector";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ModelSelector } from "@/components/ui/modelSelector";
import { ProviderSelector, type ProviderSelectorOption } from "@/components/ui/providerSelector";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { resolveProviderIconKey } from "@/lib/constants/icons";
import { getProviderLabel } from "@/lib/constants/logs";
import { getUserPicker } from "@/lib/registries/userPicker";
import { getErrorMessage } from "@/lib/store";
import { useGetAllKeysQuery, useGetProvidersQuery } from "@/lib/store/apis/providersApi";
import { useCreateProxyRuleMutation, useGetProxyRulesQuery, useUpdateProxyRuleMutation } from "@/lib/store/apis/proxyRulesApi";
import {
	CreateProxyRuleRequest,
	DEFAULT_PROXY_TARGET,
	ProxyRule,
	ProxyRuleFormData,
	ProxyTarget,
	ProxyTargetFormData,
	UpdateProxyRuleRequest,
} from "@/lib/types/proxyRules";
import {
	DEFAULT_ROUTING_FALLBACK,
	ROUTING_RULE_SCOPES,
	RoutingFallbackFormData,
	RoutingRuleScope,
	RoutingStrategy,
	TargetModelItem,
} from "@/lib/types/routingRules";
import { isValidRuleGroupType, normalizeRoutingRuleGroupQuery } from "@/lib/utils/routingRuleGroupQuery";
import {
	denormalizeFallback,
	MAX_TTFT_TIMEOUT_MS,
	normalizeFallback,
	parseTTFTTimeoutInput,
	resolveTargetTTFTMs,
	summarizeTargetsTTFT,
} from "@/lib/utils/routingRules";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import "@enterprise/lib/registrations/userPicker";
import { ChevronDown, ChevronUp, Code2, Plus, Sparkles, Trash2, X } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { RuleGroupType } from "react-querybuilder";
import { toast } from "sonner";
import {
	computeProxyTotalWeight,
	getNextTargetPriority,
	resolveProxyRuleTargets,
	toProxyTargetFormData,
	validateProxyTargets,
} from "../proxyRules.utils";

interface ProxyRuleDialogProps {
	open: boolean;
	onOpenChange: (open: boolean) => void;
	editingRule?: ProxyRule | null;
	duplicatingRule?: ProxyRule | null;
	onSuccess?: () => void;
}

const DEFAULT_FORM_DATA: ProxyRuleFormData = {
	name: "",
	description: "",
	enabled: true,
	strategy: "weighted",
	priority: 0,
	cel_expression: "",
	fallbacks: [],
	ttft_timeout_ms: "",
	scope: RoutingRuleScope.Global,
	scope_id: "",
	chain_rule: false,
};

const defaultQuery: RuleGroupType = {
	combinator: "and",
	rules: [],
};

type ConditionMode = "builder" | "cel";

function initialConditionMode(rule?: ProxyRule | null): ConditionMode {
	if (!rule) {
		return "builder";
	}
	const hasQuery = isValidRuleGroupType(rule.query) && ((rule.query as any).rules?.length ?? 0) > 0;
	if (hasQuery) {
		return "builder";
	}
	return rule.cel_expression?.trim() ? "cel" : "builder";
}

// Lazy-load CEL builder
const CELRuleBuilderLazy = lazy(() =>
	import("@/app/workspace/proxy-rules/components/celBuilder/celRuleBuilder").then((mod) => ({
		default: mod.CELRuleBuilder,
	})),
);

const CELRuleBuilder = (props: React.ComponentProps<typeof CELRuleBuilderLazy>) => (
	<Suspense fallback={<div className="text-muted-foreground py-2 text-sm">Loading CEL builder...</div>}>
		<CELRuleBuilderLazy {...props} />
	</Suspense>
);

const PRESET_CHIPS = [
	{
		label: 'System Prompt Contains "Research"',
		query: {
			combinator: "and",
			rules: [{ field: "system_prompt", operator: "contains", value: "Research subagent" }],
		} as RuleGroupType,
		expr: 'system_prompt.contains("Research subagent")',
	},
	{
		label: 'Agent == "research"',
		query: {
			combinator: "and",
			rules: [{ field: "agent", operator: "=", value: "research" }],
		} as RuleGroupType,
		expr: 'agent == "research"',
	},
	{
		label: 'Model == "gemini-3.8-flash-low"',
		query: {
			combinator: "and",
			rules: [{ field: "model", operator: "=", value: "gemini-3.8-flash-low" }],
		} as RuleGroupType,
		expr: 'model == "gemini-3.8-flash-low"',
	},
	{
		label: "Header x-agent",
		query: {
			combinator: "and",
			rules: [{ field: "headers", operator: "=", value: "x-agent:research" }],
		} as RuleGroupType,
		expr: 'headers["x-agent"] == "research"',
	},
];

export function ProxyRuleSheet({ open, onOpenChange, editingRule, duplicatingRule, onSuccess }: ProxyRuleDialogProps) {
	const { data: rulesData } = useGetProxyRulesQuery();
	const allRules = rulesData?.rules || [];
	const { data: providersData = [] } = useGetProvidersQuery();
	const { data: allKeysData = [] } = useGetAllKeysQuery();
	const [createProxyRule, { isLoading: isCreating }] = useCreateProxyRuleMutation();
	const [updateProxyRule, { isLoading: isUpdating }] = useUpdateProxyRuleMutation();

	const [targets, setTargets] = useState<ProxyTargetFormData[]>([{ ...DEFAULT_PROXY_TARGET }]);
	const [query, setQuery] = useState<RuleGroupType>(defaultQuery);
	const [conditionMode, setConditionMode] = useState<ConditionMode>("builder");
	const [builderKey, setBuilderKey] = useState(0);
	const [celError, setCelError] = useState<string | null>(null);
	const loadedTTFTInput = useRef("");
	const [ttftEdited, setTtftEdited] = useState(false);

	const {
		register,
		handleSubmit,
		setValue,
		watch,
		reset,
		formState: { errors },
	} = useForm<ProxyRuleFormData>({
		defaultValues: DEFAULT_FORM_DATA,
	});

	const sourceRule = editingRule ?? duplicatingRule;
	const isEditing = !!editingRule;
	const isLoading = isCreating || isUpdating;
	const canCreate = useRbac(RbacResource.RoutingRules, RbacOperation.Create);
	const canUpdate = useRbac(RbacResource.RoutingRules, RbacOperation.Update);
	const hasRequiredAccess = isEditing ? canUpdate : canCreate;

	const enabled = watch("enabled");
	const chainRule = watch("chain_rule");
	const strategy = watch("strategy") || "weighted";
	const scope = watch("scope") || RoutingRuleScope.Global;
	const scopeId = watch("scope_id");
	const fallbacks = watch("fallbacks");
	const UserPicker = getUserPicker();

	const configuredNames = useMemo(() => new Set<string>(providersData.map((p) => p.name)), [providersData]);
	const referencedNames = useMemo(() => {
		const names = new Set<string>();
		for (const t of targets) {
			if (t.provider) names.add(t.provider);
		}
		for (const r of allRules) {
			for (const t of resolveProxyRuleTargets(r)) {
				if (t.provider) names.add(t.provider);
			}
			for (const fb of r.fallbacks ?? []) {
				const p = normalizeFallback(fb).provider?.trim();
				if (p) names.add(p);
			}
		}
		return names;
	}, [targets, allRules]);

	const referencedProviderOptions = useMemo<ProviderSelectorOption[]>(
		() =>
			Array.from(referencedNames)
				.filter((name) => !configuredNames.has(name))
				.map((name) => ({ value: name, label: getProviderLabel(name), iconKey: resolveProviderIconKey(name) })),
		[referencedNames, configuredNames],
	);

	const availableProviders = useMemo(
		() => Array.from(new Set<string>([...configuredNames, ...referencedNames])),
		[configuredNames, referencedNames],
	);

	useEffect(() => {
		if (open) {
			if (sourceRule) {
				const isDuplicate = !editingRule && !!duplicatingRule;
				const formTargets = toProxyTargetFormData(sourceRule);
				const ttftSummary = summarizeTargetsTTFT(sourceRule.targets);
				const initialTTFT = ttftSummary.ms ? String(ttftSummary.ms) : "";
				loadedTTFTInput.current = initialTTFT;
				setTtftEdited(false);
				let priority = sourceRule.priority ?? 0;
				if (isDuplicate) {
					const taken = new Set(allRules.map((r) => r.priority));
					priority = priority + 1;
					while (taken.has(priority)) {
						priority += 1;
					}
				}
				reset({
					name: isDuplicate && sourceRule.name ? `${sourceRule.name} (Copy)` : sourceRule.name || "",
					description: sourceRule.description || "",
					enabled: sourceRule.enabled ?? true,
					strategy: sourceRule.strategy || "weighted",
					priority,
					cel_expression: sourceRule.cel_expression || "",
					fallbacks: (sourceRule.fallbacks ?? []).map(normalizeFallback),
					ttft_timeout_ms: initialTTFT,
					scope: sourceRule.scope || RoutingRuleScope.Global,
					scope_id: sourceRule.scope_id || "",
					chain_rule: sourceRule.chain_rule ?? false,
				});
				setTargets(formTargets);
				setQuery(normalizeRoutingRuleGroupQuery(sourceRule.query));
				setConditionMode(initialConditionMode(sourceRule));
			} else {
				loadedTTFTInput.current = "";
				setTtftEdited(false);
				reset(DEFAULT_FORM_DATA);
				setTargets([{ ...DEFAULT_PROXY_TARGET }]);
				setQuery(defaultQuery);
				setConditionMode("builder");
			}
			setBuilderKey((prev) => prev + 1);
			setCelError(null);
		}
	}, [open, editingRule, duplicatingRule, sourceRule, reset]);

	const handleQueryChange = useCallback(
		(expression: string, newQuery: RuleGroupType) => {
			setValue("cel_expression", expression);
			setQuery(newQuery);
			setCelError(null);
		},
		[setValue],
	);

	const handleModeChange = useCallback((mode: ConditionMode) => {
		setConditionMode(mode);
		setCelError(null);
	}, []);

	const applyPreset = (preset: (typeof PRESET_CHIPS)[0]) => {
		setQuery(preset.query);
		setValue("cel_expression", preset.expr);
		setBuilderKey((prev) => prev + 1);
		setCelError(null);
	};

	const addTarget = () => {
		const currentStrategy = watch("strategy") || "weighted";
		setTargets((prev) => {
			const nextPriority = getNextTargetPriority(prev);
			if (currentStrategy === "priority") {
				return [
					...prev,
					{
						...DEFAULT_PROXY_TARGET,
						weight: 1,
						priority: nextPriority,
					},
				];
			}
			const remaining = 1 - computeProxyTotalWeight(prev, currentStrategy);
			return [
				...prev,
				{
					...DEFAULT_PROXY_TARGET,
					weight: Math.max(0, parseFloat(remaining.toFixed(4))),
					priority: nextPriority,
				},
			];
		});
	};

	const removeTarget = (index: number) => {
		setTargets((prev) => prev.filter((_, i) => i !== index));
	};

	const updateTarget = (index: number, field: keyof ProxyTargetFormData, value: string | number | TargetModelItem[] | undefined) => {
		setTargets((prev) => prev.map((t, i) => (i === index ? { ...t, [field]: value } : t)));
	};

	const updateTargetModels = (index: number, modelNames: string[]) => {
		setTargets((prev) =>
			prev.map((t, i) => {
				if (i !== index) return t;
				const existingMap = new Map((t.models || []).map((m) => [m.model, m.priority]));
				let nextPriority = (t.models || []).reduce((max, m) => Math.max(max, m.priority || 0), 0) + 1;
				const nextModels: TargetModelItem[] = modelNames.map((m) => {
					const existingPrio = existingMap.get(m);
					if (existingPrio !== undefined) {
						return { model: m, priority: existingPrio };
					}
					return { model: m, priority: nextPriority++ };
				});
				nextModels.sort((a, b) => a.priority - b.priority);
				return { ...t, models: nextModels, model: nextModels[0]?.model || "" };
			}),
		);
	};

	const moveModelPriority = (index: number, modelIndex: number, direction: "up" | "down") => {
		setTargets((prev) =>
			prev.map((t, i) => {
				if (i !== index || !t.models) return t;
				const arr = [...t.models];
				const swapIndex = direction === "up" ? modelIndex - 1 : modelIndex + 1;
				if (swapIndex < 0 || swapIndex >= arr.length) return t;
				const tmp = arr[modelIndex];
				arr[modelIndex] = arr[swapIndex];
				arr[swapIndex] = tmp;
				return {
					...t,
					models: arr.map((m, idx) => ({ ...m, priority: idx + 1 })),
				};
			}),
		);
	};

	const addFallback = () => {
		setValue("fallbacks", [...(fallbacks || []), { ...DEFAULT_ROUTING_FALLBACK }]);
	};

	const updateFallback = (index: number, changes: Partial<RoutingFallbackFormData>) => {
		const next = [...(fallbacks || [])];
		next[index] = { ...next[index], ...changes };
		setValue("fallbacks", next);
	};

	const removeFallback = (index: number) => {
		setValue(
			"fallbacks",
			(fallbacks || []).filter((_, i) => i !== index),
		);
	};

	const totalWeight = computeProxyTotalWeight(targets, strategy);

	const onSubmit = async (data: ProxyRuleFormData) => {
		setCelError(null);

		const celExpression = data.cel_expression?.trim();
		if (!celExpression) {
			toast.error("CEL expression cannot be empty");
			return;
		}
		if (data.scope !== "global" && !data.scope_id?.trim()) {
			toast.error("scope_id is required when scope is not global");
			return;
		}
		const currentStrategy = data.strategy || "weighted";
		const targetError = validateProxyTargets(targets, currentStrategy);
		if (targetError) {
			toast.error(targetError);
			return;
		}

		const payloadTargets: ProxyTarget[] = targets.map((t) => {
			const targetTTFT = resolveTargetTTFTMs(data.ttft_timeout_ms, loadedTTFTInput.current, t.ttft_timeout_ms, ttftEdited);
			if (currentStrategy === "group_adaptive" && t.models && t.models.length > 0) {
				return {
					provider: t.provider || undefined,
					models: t.models.map((m) => ({ model: m.model, priority: m.priority })),
					key_id: t.key_id || undefined,
					weight: t.weight,
					ttft_timeout_ms: targetTTFT,
				};
			}
			return {
				provider: t.provider || undefined,
				model: t.model || undefined,
				key_id: t.key_id || undefined,
				weight: currentStrategy === "priority" ? 1 : t.weight,
				priority: currentStrategy === "priority" ? t.priority : undefined,
				ttft_timeout_ms: targetTTFT,
			};
		});

		const validFallbacks = (data.fallbacks || []).filter((fb) => (fb.provider ?? "").trim().length > 0).map(denormalizeFallback);

		try {
			if (isEditing && editingRule) {
				const updateReq: UpdateProxyRuleRequest = {
					name: data.name.trim(),
					description: data.description?.trim() || undefined,
					enabled: data.enabled,
					strategy: currentStrategy,
					priority: Number(data.priority) || 0,
					cel_expression: celExpression,
					query: conditionMode === "builder" ? (query as Record<string, any>) : undefined,
					targets: payloadTargets,
					fallbacks: validFallbacks,
					scope: data.scope,
					scope_id: data.scope === "global" ? undefined : data.scope_id || undefined,
					chain_rule: data.chain_rule,
				};
				await updateProxyRule({ id: editingRule.id, data: updateReq }).unwrap();
				toast.success("Proxy rule updated successfully");
			} else {
				const createReq: CreateProxyRuleRequest = {
					name: data.name.trim(),
					description: data.description?.trim() || undefined,
					enabled: data.enabled,
					strategy: currentStrategy,
					priority: Number(data.priority) || 0,
					cel_expression: celExpression,
					query: conditionMode === "builder" ? (query as Record<string, any>) : undefined,
					targets: payloadTargets,
					fallbacks: validFallbacks,
					scope: data.scope,
					scope_id: data.scope === "global" ? undefined : data.scope_id || undefined,
					chain_rule: data.chain_rule,
				};
				await createProxyRule(createReq).unwrap();
				toast.success("Proxy rule created successfully");
			}
			onOpenChange(false);
			onSuccess?.();
		} catch (err: unknown) {
			const msg = getErrorMessage(err);
			if (msg.toLowerCase().includes("cel") || msg.toLowerCase().includes("expression")) {
				setCelError(msg);
			}
			toast.error(isEditing ? "Failed to update proxy rule" : "Failed to create proxy rule", {
				description: msg,
			});
		}
	};

	const handleCancel = () => {
		reset();
		setQuery(defaultQuery);
		setConditionMode("builder");
		setBuilderKey((prev) => prev + 1);
		setCelError(null);
		onOpenChange(false);
	};

	return (
		<Sheet open={open} onOpenChange={onOpenChange}>
			<SheetContent className="flex w-full min-w-1/2 flex-col gap-4 overflow-x-hidden p-0 pt-4" side="right">
				<SheetHeader className="flex flex-col items-start py-4" headerClassName="mb-0 sticky -top-4 bg-card z-10 px-4 md:px-8">
					<SheetTitle>{isEditing ? "Edit Proxy Rule" : "Create New Proxy Rule"}</SheetTitle>
					<SheetDescription>
						{isEditing
							? "Update Antigravity proxy rule parameters, targets, and fallbacks"
							: "Create a CEL-based proxy rule to govern, weight, or redirect Antigravity inference requests"}
					</SheetDescription>
				</SheetHeader>

				<form onSubmit={handleSubmit(onSubmit)} className="flex grow flex-col">
					<div className="flex grow flex-col gap-6 px-4 pb-6 md:px-8">
						{/* Rule Name */}
						<div className="space-y-3">
							<Label htmlFor="name">
								Rule Name <span className="text-red-500">*</span>
							</Label>
							<Input
								id="name"
								placeholder="e.g., Route Research Subagent to Zed Nano"
								{...register("name", {
									required: "Rule name is required",
									maxLength: 255,
								})}
							/>
							{errors.name && <p className="text-destructive text-sm">{errors.name.message}</p>}
						</div>

						{/* Description */}
						<div className="space-y-3">
							<Label htmlFor="description">Description</Label>
							<Textarea id="description" placeholder="Describe what this proxy rule does..." rows={2} {...register("description")} />
						</div>

						{/* Enabled & Chain Rule */}
						<div className="grid grid-cols-1 gap-4 md:grid-cols-2">
							<div className="flex items-center justify-between rounded-lg border p-4">
								<div className="space-y-0.5">
									<Label htmlFor="enabled">Enable Rule</Label>
									<p className="text-muted-foreground text-xs">Active on /v1internal inference endpoints</p>
								</div>
								<Switch id="enabled" checked={enabled} onCheckedChange={(checked) => setValue("enabled", checked)} />
							</div>

							<div className="flex items-center justify-between rounded-lg border p-4">
								<div className="space-y-0.5">
									<Label htmlFor="chain_rule">Chain Rule</Label>
									<p className="text-muted-foreground text-xs">Allow later rules to re-evaluate after this rule matches</p>
								</div>
								<Switch id="chain_rule" checked={chainRule} onCheckedChange={(checked) => setValue("chain_rule", checked)} />
							</div>
						</div>

						{/* Scope & Priority */}
						<div className="grid grid-cols-1 gap-4 md:grid-cols-2">
							<div className="space-y-2">
								<Label htmlFor="scope">Scope</Label>
								<Select
									value={scope}
									onValueChange={(value) => {
										setValue("scope", value);
										setValue("scope_id", "");
									}}
								>
									<SelectTrigger className="w-full">
										<SelectValue placeholder="Select scope" />
									</SelectTrigger>
									<SelectContent>
										{ROUTING_RULE_SCOPES.map((opt) => (
											<SelectItem key={opt.value} value={opt.value}>
												{opt.label}
											</SelectItem>
										))}
										{(UserPicker || scope === "user") && <SelectItem value="user">User</SelectItem>}
									</SelectContent>
								</Select>
							</div>

							<div className="space-y-2">
								<Label htmlFor="priority">Priority</Label>
								<Input id="priority" type="number" placeholder="0" {...register("priority", { valueAsNumber: true })} />
								<p className="text-muted-foreground text-xs">Lower numbers are evaluated first (0 before 10).</p>
							</div>
						</div>

						{scope !== "global" && (
							<div className="space-y-2">
								<Label>
									Scope ID <span className="text-red-500">*</span>
								</Label>
								{scope === "team" && <TeamSelector value={scopeId || ""} onChange={(value) => setValue("scope_id", value)} />}
								{scope === "customer" && <CustomerSelector value={scopeId || ""} onChange={(value) => setValue("scope_id", value)} />}
								{scope === "virtual_key" && <VirtualKeySelector value={scopeId || ""} onChange={(value) => setValue("scope_id", value)} />}
								{scope === "user" &&
									(UserPicker ? (
										<UserPicker value={scopeId || ""} onChange={(value) => setValue("scope_id", value)} />
									) : (
										<Input placeholder="Enter user ID" value={scopeId || ""} onChange={(e) => setValue("scope_id", e.target.value)} />
									))}
							</div>
						)}

						<Separator />

						{/* CEL Rule Builder */}
						<div className="space-y-3">
							<div>
								<Label className="flex items-center gap-1.5 font-semibold">
									<Code2 className="text-primary h-4 w-4" />
									Rule Conditions (CEL)
								</Label>
								<p className="text-muted-foreground mt-0.5 text-xs">
									Build visual conditions or write raw CEL expressions evaluated against incoming Antigravity requests.
								</p>
							</div>

							<div className="flex flex-wrap items-center gap-1.5 pt-1">
								<span className="text-muted-foreground text-[11px] font-medium">Quick presets:</span>
								{PRESET_CHIPS.map((chip, idx) => (
									<button
										key={idx}
										type="button"
										className="bg-background hover:bg-muted text-muted-foreground inline-flex items-center rounded border px-2 py-1 text-[11px] transition-colors"
										onClick={() => applyPreset(chip)}
									>
										{chip.label}
									</button>
								))}
							</div>

							<CELRuleBuilder
								key={builderKey}
								initialQuery={query}
								onChange={handleQueryChange}
								providers={availableProviders}
								models={[]}
								allowCustomModels={true}
								allowCelMode={true}
								initialMode={conditionMode}
								initialCel={sourceRule?.cel_expression ?? watch("cel_expression")}
								onModeChange={handleModeChange}
								celError={celError}
							/>
						</div>

						<Separator />

						{/* Targets Section */}
						<div className="space-y-3">
							<div className="flex flex-col justify-between gap-2 sm:flex-row sm:items-center">
								<div className="flex items-center gap-2">
									<Sparkles className="text-primary h-4 w-4" />
									<div>
										<h4 className="text-sm font-semibold">Routing Targets</h4>
										<p className="text-muted-foreground text-xs">Leave provider or model blank to retain the incoming Antigravity value.</p>
									</div>
								</div>
								<div className="flex items-center gap-2">
									<Select value={strategy} onValueChange={(val: RoutingStrategy) => setValue("strategy", val)}>
										<SelectTrigger className="h-8 w-[160px] text-xs">
											<SelectValue placeholder="Strategy" />
										</SelectTrigger>
										<SelectContent>
											<SelectItem value="weighted">Static Weighted</SelectItem>
											<SelectItem value="adaptive">Adaptive (EWMA)</SelectItem>
											<SelectItem value="priority">Priority Order</SelectItem>
											<SelectItem value="group_adaptive">Group Adaptive</SelectItem>
										</SelectContent>
									</Select>
									<Button type="button" variant="outline" size="sm" onClick={addTarget} className="gap-1.5">
										<Plus className="h-4 w-4" />
										Add Target
									</Button>
								</div>
							</div>

							<div className="space-y-3">
								{targets.map((target, index) => (
									<ProxyTargetRow
										key={index}
										target={target}
										index={index}
										strategy={strategy}
										referencedProviderOptions={referencedProviderOptions}
										allKeys={allKeysData}
										showRemove={targets.length > 1}
										onUpdate={updateTarget}
										onRemove={removeTarget}
										onUpdateModels={updateTargetModels}
										onMoveModelPriority={moveModelPriority}
									/>
								))}
							</div>

							{strategy !== "priority" && (
								<div
									className={`flex items-center justify-end gap-2 text-xs font-medium ${
										Math.abs(totalWeight - 1) > 0.001 ? "text-destructive" : "text-muted-foreground"
									}`}
								>
									Total weight: {totalWeight.toFixed(4)}
									{Math.abs(totalWeight - 1) > 0.001 && <span>(must equal 1.0)</span>}
								</div>
							)}
						</div>

						<Separator />

						{/* Fallbacks */}
						<div className="space-y-3">
							<div className="flex items-center justify-between">
								<div>
									<Label>Fallback Providers</Label>
									<p className="text-muted-foreground mt-0.5 text-xs">Used automatically if the primary target fails or trips a limit.</p>
								</div>
								<Button type="button" variant="outline" size="sm" onClick={addFallback} className="gap-1.5">
									<Plus className="h-4 w-4" />
									Add Fallback
								</Button>
							</div>
							<div className="space-y-2">
								{(fallbacks || []).map((fb, index) => (
									<div key={index} className="space-y-2 rounded-lg border p-3">
										<div className="flex items-center gap-2">
											<div className="flex-1">
												<ProviderSelector
													extraOptions={referencedProviderOptions}
													value={fb.provider || ""}
													onChange={(value: string) => updateFallback(index, { provider: value, model: "", key_id: "" })}
													placeholder="Select provider..."
													className="!h-9 !min-h-9"
													noPortal
												/>
											</div>
											<div className="flex-1">
												<ModelSelector
													provider={fb.provider || undefined}
													value={fb.model || ""}
													onChange={(value) => updateFallback(index, { model: value })}
													placeholder="Optional (incoming model)"
													allowCustomModel
													disabled={!fb.provider}
													className="!h-9 !min-h-9 w-full"
												/>
											</div>
											<Button type="button" variant="ghost" size="sm" onClick={() => removeFallback(index)} className="h-9 px-2">
												<Trash2 className="h-4 w-4" />
											</Button>
										</div>
										<ProviderKeySelect
											provider={fb.provider}
											keyId={fb.key_id}
											allKeys={allKeysData}
											onChange={(value) => updateFallback(index, { key_id: value })}
										/>
									</div>
								))}
							</div>
						</div>

						{/* TTFT Timeout */}
						<div className="space-y-2">
							<Label htmlFor="ttft_timeout_ms">TTFT Timeout (ms)</Label>
							<Input
								id="ttft_timeout_ms"
								type="text"
								inputMode="numeric"
								placeholder="Off (requires fallback to trigger early stream failover)"
								{...register("ttft_timeout_ms", {
									onChange: () => setTtftEdited(true),
									validate: (val) => parseTTFTTimeoutInput(val) !== null || `Must be empty or 1..${MAX_TTFT_TIMEOUT_MS} ms`,
								})}
							/>
							{errors.ttft_timeout_ms && <p className="text-destructive text-sm">{errors.ttft_timeout_ms.message}</p>}
						</div>
					</div>

					{/* Action Buttons */}
					<div className="bg-card sticky bottom-0 flex justify-end gap-3 border-t px-4 py-4 md:px-8">
						<Button type="button" variant="outline" onClick={handleCancel} disabled={isLoading}>
							Cancel
						</Button>
						<Button type="submit" disabled={isLoading || !hasRequiredAccess}>
							{isEditing ? "Update Rule" : "Save Rule"}
						</Button>
					</div>
				</form>
			</SheetContent>
		</Sheet>
	);
}

interface ProxyTargetRowProps {
	target: ProxyTargetFormData;
	index: number;
	strategy: RoutingStrategy;
	referencedProviderOptions: ProviderSelectorOption[];
	allKeys: Array<{ key_id: string; name: string; provider: string }>;
	showRemove: boolean;
	onUpdate: (index: number, field: keyof ProxyTargetFormData, value: string | number | TargetModelItem[] | undefined) => void;
	onRemove: (index: number) => void;
	onUpdateModels: (index: number, models: string[]) => void;
	onMoveModelPriority: (index: number, modelIndex: number, direction: "up" | "down") => void;
}

function ProxyTargetRow({
	target,
	index,
	strategy,
	referencedProviderOptions,
	allKeys,
	showRemove,
	onUpdate,
	onRemove,
	onUpdateModels,
	onMoveModelPriority,
}: ProxyTargetRowProps) {
	const isPriority = strategy === "priority";
	const isGroupAdaptive = strategy === "group_adaptive";

	return (
		<div className="bg-muted/10 space-y-3 rounded-lg border p-3">
			<div className="flex items-center justify-between">
				<span className="text-muted-foreground text-xs font-semibold">Target #{index + 1}</span>
				<div className="flex items-center gap-2">
					<Label className="text-muted-foreground text-xs">{isPriority ? "Priority" : "Weight"}</Label>
					{isPriority ? (
						<Input
							type="number"
							min={1}
							step={1}
							value={target.priority ?? ""}
							onChange={(e) => {
								const raw = e.target.value;
								if (raw === "") {
									onUpdate(index, "priority", undefined);
									return;
								}
								const parsed = Number.parseInt(raw, 10);
								onUpdate(index, "priority", Number.isNaN(parsed) ? undefined : parsed);
							}}
							className="h-8 w-20 text-xs"
						/>
					) : (
						<Input
							type="number"
							min={0.001}
							max={1}
							step={0.001}
							value={target.weight}
							onChange={(e) => onUpdate(index, "weight", parseFloat(e.target.value) || 0)}
							className="h-8 w-20 text-xs"
						/>
					)}
					{showRemove && (
						<Button type="button" variant="ghost" size="sm" onClick={() => onRemove(index)} className="h-8 w-8 p-0">
							<Trash2 className="h-3.5 w-3.5" />
						</Button>
					)}
				</div>
			</div>

			<div className="grid grid-cols-1 gap-3 md:grid-cols-2">
				<div className="space-y-1.5">
					<Label className="text-xs">Provider (optional)</Label>
					<div className="flex gap-1.5">
						<ProviderSelector
							extraOptions={referencedProviderOptions}
							value={target.provider || ""}
							onChange={(val: string) => {
								onUpdate(index, "provider", val);
								onUpdate(index, "model", "");
								onUpdate(index, "models", []);
								onUpdate(index, "key_id", "");
							}}
							placeholder="Incoming provider..."
							className="!h-9 !min-h-9 flex-1"
							noPortal
						/>
						{target.provider && (
							<Button
								type="button"
								variant="outline"
								size="sm"
								onClick={() => {
									onUpdate(index, "provider", "");
									onUpdate(index, "model", "");
									onUpdate(index, "models", []);
									onUpdate(index, "key_id", "");
								}}
								className="h-9 w-9 p-0"
								aria-label="Clear target provider"
							>
								<X className="h-3.5 w-3.5" />
							</Button>
						)}
					</div>
				</div>

				<div className="space-y-1.5">
					<Label className="text-xs">Target Model (optional)</Label>
					<div className="flex gap-1.5">
						<div className="flex-1">
							{isGroupAdaptive ? (
								<ModelSelector
									multiple
									provider={target.provider || undefined}
									value={target.models?.map((m) => m.model) || (target.model ? [target.model] : [])}
									onChange={(models) => onUpdateModels(index, models)}
									placeholder="Select or type models..."
									allowCustomModel
									className="!h-9 !min-h-9"
								/>
							) : (
								<ModelSelector
									provider={target.provider || undefined}
									value={target.model || ""}
									onChange={(val: string) => onUpdate(index, "model", val)}
									placeholder="Incoming model..."
									allowCustomModel
									className="!h-9 !min-h-9"
								/>
							)}
						</div>
						{(target.model || (isGroupAdaptive && target.models && target.models.length > 0)) && (
							<Button
								type="button"
								variant="outline"
								size="sm"
								onClick={() => {
									onUpdate(index, "model", "");
									onUpdate(index, "models", []);
								}}
								className="h-9 w-9 p-0"
								aria-label="Clear target model"
							>
								<X className="h-3.5 w-3.5" />
							</Button>
						)}
					</div>
				</div>
			</div>

			{isGroupAdaptive && target.models && target.models.length > 1 && (
				<div className="space-y-1 rounded border p-2">
					<span className="text-muted-foreground text-[11px] font-medium">Model Priority Order:</span>
					{target.models.map((m, mIdx) => (
						<div key={m.model} className="flex items-center justify-between text-xs">
							<span className="font-mono">
								{mIdx + 1}. {m.model}
							</span>
							<div className="flex gap-1">
								<Button
									type="button"
									variant="ghost"
									size="icon"
									className="h-6 w-6"
									disabled={mIdx === 0}
									onClick={() => onMoveModelPriority(index, mIdx, "up")}
								>
									<ChevronUp className="h-3 w-3" />
								</Button>
								<Button
									type="button"
									variant="ghost"
									size="icon"
									className="h-6 w-6"
									disabled={mIdx === (target.models?.length ?? 0) - 1}
									onClick={() => onMoveModelPriority(index, mIdx, "down")}
								>
									<ChevronDown className="h-3 w-3" />
								</Button>
							</div>
						</div>
					))}
				</div>
			)}

			<ProviderKeySelect
				provider={target.provider}
				keyId={target.key_id}
				allKeys={allKeys}
				onChange={(keyId) => onUpdate(index, "key_id", keyId)}
			/>
		</div>
	);
}

interface ProviderKeySelectProps {
	provider?: string;
	keyId?: string;
	allKeys: Array<{ key_id: string; name: string; provider: string }>;
	onChange: (keyId: string) => void;
}

function ProviderKeySelect({ provider, keyId, allKeys, onChange }: ProviderKeySelectProps) {
	const availableKeys = provider ? allKeys.filter((k) => k.provider === provider).map((k) => ({ id: k.key_id, name: k.name })) : [];

	return (
		<div className="space-y-1.5">
			<Label className="text-xs">
				Target API Key <span className="text-muted-foreground">(optional)</span>
			</Label>
			<div className="flex gap-1.5">
				<Select value={keyId || "none"} onValueChange={(val) => onChange(val === "none" ? "" : val)}>
					<SelectTrigger className="h-9 flex-1 text-xs">
						<SelectValue placeholder="Automatic / Default" />
					</SelectTrigger>
					<SelectContent>
						<SelectItem value="none">Automatic / Default Key</SelectItem>
						{availableKeys.map((k) => (
							<SelectItem key={k.id} value={k.id}>
								{k.name} ({k.id.slice(0, 8)}...)
							</SelectItem>
						))}
					</SelectContent>
				</Select>
				{keyId && (
					<Button
						type="button"
						variant="outline"
						size="sm"
						onClick={() => onChange("")}
						className="h-9 w-9 p-0"
						aria-label="Clear selected API key"
					>
						<X className="h-3.5 w-3.5" />
					</Button>
				)}
			</div>
		</div>
	);
}