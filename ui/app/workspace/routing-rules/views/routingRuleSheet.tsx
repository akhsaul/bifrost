/**
 * Routing Rule Dialog (Sheet)
 * Create/Edit form for routing rules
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
import { useCreateRoutingRuleMutation, useGetRoutingRulesQuery, useUpdateRoutingRuleMutation } from "@/lib/store/apis/routingRulesApi";
import {
	CreateRoutingRuleRequest,
	DEFAULT_ROUTING_FALLBACK,
	DEFAULT_ROUTING_RULE_FORM_DATA,
	DEFAULT_ROUTING_TARGET,
	ROUTING_RULE_SCOPES,
	RoutingFallbackFormData,
	RoutingRule,
	RoutingRuleFormData,
	RoutingStrategy,
	RoutingTarget,
	RoutingTargetFormData,
	TargetModelItem,
} from "@/lib/types/routingRules";
import {
	denormalizeFallback,
	MAX_TTFT_TIMEOUT_MS,
	normalizeFallback,
	parseTTFTTimeoutInput,
	resolveTargetTTFTMs,
	summarizeTargetsTTFT,
	summarizeTTFTDisplay,
} from "@/lib/utils/routingRules";
import { validateRateLimitAndBudgetRules, validateRoutingRules } from "@/lib/utils/celConverterRouting";
import { isValidRuleGroupType, normalizeRoutingRuleGroupQuery } from "@/lib/utils/routingRuleGroupQuery";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import { ChevronDown, ChevronUp, Plus, Trash2, X } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useForm } from "react-hook-form";
import type { ParseKeys, TFunction } from "i18next";
import { Trans, useTranslation } from "react-i18next";
import { RuleGroupType } from "react-querybuilder";
import { toast } from "sonner";
// Side-effect import: registers the enterprise user picker (no-op in OSS builds).
import "@enterprise/lib/registrations/userPicker";

interface RoutingRuleDialogProps {
	open: boolean;
	onOpenChange: (open: boolean) => void;
	editingRule?: RoutingRule | null;
	duplicatingRule?: RoutingRule | null;
	onSuccess?: () => void;
}

const defaultQuery: RuleGroupType = {
	combinator: "and",
	rules: [],
};

type ConditionMode = "builder" | "cel";

/**
 * Decides which conditions editor a rule opens in. Rules authored outside the visual
 * builder (e.g. via the API) have a CEL expression but no usable `query`; those open in
 * CEL mode so the expression stays visible and editable instead of being silently cleared.
 */
function initialConditionMode(rule?: RoutingRule | null): ConditionMode {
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
	import("@/app/workspace/routing-rules/components/celBuilder/celRuleBuilder").then((mod) => ({
		default: mod.CELRuleBuilder,
	})),
);
const CELRuleBuilder = (props: React.ComponentProps<typeof CELRuleBuilderLazy>) => {
	const { t } = useTranslation("models");
	return (
		<Suspense fallback={<div className="text-sm text-gray-500">{t("routing.loadingCelBuilder")}</div>}>
			<CELRuleBuilderLazy {...props} />
		</Suspense>
	);
};

function scopeNoun(scope: string, t: TFunction<"models">) {
	if (scope === "team") return t("routing.team");
	if (scope === "customer") return t("routing.customer");
	if (scope === "user") return t("routing.user");
	return t("routing.scopeVirtualKey");
}

const SCOPE_OPTION_KEYS: Partial<Record<string, ParseKeys<"models">>> = {
	global: "routing.scopeGlobal",
	team: "routing.scopeTeam",
	customer: "routing.scopeCustomer",
	virtual_key: "routing.scopeVirtualKey",
};

export function RoutingRuleSheet({ open, onOpenChange, editingRule, duplicatingRule, onSuccess }: RoutingRuleDialogProps) {
	const { t } = useTranslation("models");
	const { t: tc } = useTranslation("common");
	const { data: rulesData } = useGetRoutingRulesQuery();
	const rules = rulesData?.rules || [];
	const { data: providersData = [] } = useGetProvidersQuery();
	const { data: allKeysData = [] } = useGetAllKeysQuery();
	const [createRoutingRule, { isLoading: isCreating }] = useCreateRoutingRuleMutation();
	const [updateRoutingRule, { isLoading: isUpdating }] = useUpdateRoutingRuleMutation();

	// State for targets and query (managed outside react-hook-form for complex nested structures)
	const [targets, setTargets] = useState<RoutingTargetFormData[]>([{ ...DEFAULT_ROUTING_TARGET }]);
	const [query, setQuery] = useState<RuleGroupType>(defaultQuery);
	const [conditionMode, setConditionMode] = useState<ConditionMode>("builder");
	const [builderKey, setBuilderKey] = useState(0);
	// Server-side CEL compile error, surfaced inline under the CEL editor instead of a toast.
	const [celError, setCelError] = useState<string | null>(null);

	const {
		register,
		handleSubmit,
		setValue,
		watch,
		reset,
		formState: { errors },
	} = useForm<RoutingRuleFormData>({
		defaultValues: DEFAULT_ROUTING_RULE_FORM_DATA,
	});

	// The TTFT input text as loaded from the rule; lets submit tell "untouched" from "edited".
	const loadedTTFTInput = useRef("");
	const [ttftEdited, setTtftEdited] = useState(false); // set once the user types in the field

	const sourceRule = editingRule ?? duplicatingRule;
	const isEditing = !!editingRule;
	const isLoading = isCreating || isUpdating;
	const canCreate = useRbac(RbacResource.RoutingRules, RbacOperation.Create);
	const canUpdate = useRbac(RbacResource.RoutingRules, RbacOperation.Update);
	const hasRequiredAccess = isEditing ? canUpdate : canCreate;
	const enabled = watch("enabled");
	const chainRule = watch("chain_rule");
	const scope = watch("scope");
	const scopeId = watch("scope_id");

	// Registered by the downstream build at module load; undefined in builds
	// without a user directory, which hides the "User" scope option.
	const UserPicker = getUserPicker();
	const fallbacks = watch("fallbacks");
	const ttftTimeoutInput = watch("ttft_timeout_ms");
	const ttftDisplay = summarizeTTFTDisplay(sourceRule?.targets, ttftTimeoutInput, ttftEdited);
	const hasCompleteFallback = (fallbacks || []).some((fb) => (fb.provider ?? "").trim().length > 0);

	// The selector lists the configured providers on its own. These are the extras: a
	// provider the current targets, another rule's targets, or a fallback still names after
	// it was deleted, so an existing rule keeps rendering what it actually points at.
	const configuredNames = useMemo(() => new Set<string>(providersData.map((p) => p.name)), [providersData]);
	const referencedNames = useMemo(
		() =>
			new Set<string>([
				...(targets.map((t) => t.provider).filter(Boolean) as string[]),
				...(rules.flatMap((r) => r.targets?.map((t) => t.provider).filter(Boolean) ?? []) as string[]),
				...rules.flatMap((r) => (r.fallbacks ?? []).map((f) => normalizeFallback(f).provider?.trim()).filter(Boolean) as string[]),
			]),
		[targets, rules],
	);
	const referencedProviderOptions = useMemo<ProviderSelectorOption[]>(
		() =>
			Array.from(referencedNames)
				.filter((name) => !configuredNames.has(name))
				.map((name) => ({ value: name, label: getProviderLabel(name), iconKey: resolveProviderIconKey(name) })),
		[referencedNames, configuredNames],
	);

	// The CEL builder still needs the flat union: it offers providers as literal values in an
	// expression, where one a rule already names has to stay offerable.
	const availableProviders = useMemo(
		() => Array.from(new Set<string>([...configuredNames, ...referencedNames])),
		[configuredNames, referencedNames],
	);

	// Initialize form data when editing or duplicating rule changes
	useEffect(() => {
		if (sourceRule) {
			const isDuplicate = !editingRule && !!duplicatingRule;
			setValue("id", isDuplicate ? "" : sourceRule.id);
			setValue("name", isDuplicate && sourceRule.name ? `${sourceRule.name} (Copy)` : sourceRule.name);
			setValue("description", sourceRule.description);
			setValue("cel_expression", sourceRule.cel_expression);
			setValue("strategy", sourceRule.strategy ?? "weighted");
			setValue("fallbacks", (sourceRule.fallbacks || []).map(normalizeFallback));
			loadedTTFTInput.current = summarizeTargetsTTFT(sourceRule.targets).ms?.toString() ?? "";
			setTtftEdited(false);
			setValue("ttft_timeout_ms", loadedTTFTInput.current);
			setValue("scope", sourceRule.scope);
			setValue("scope_id", sourceRule.scope_id || "");
			setValue("priority", isDuplicate ? sourceRule.priority + 1 : sourceRule.priority);
			setValue("enabled", sourceRule.enabled);
			setValue("chain_rule", sourceRule.chain_rule ?? false);
			if (sourceRule.targets && sourceRule.targets.length > 0) {
				if (sourceRule.strategy === "group_adaptive") {
					const cardMap = new Map<string, RoutingTargetFormData>();
					for (const t of sourceRule.targets) {
						const key = `${t.provider || ""}|${t.key_id || ""}`;
						const prio = t.priority ?? 1;
						const existing = cardMap.get(key);
						if (existing) {
							if (t.model) {
								const updated = [...(existing.models || []), { model: t.model, priority: prio }];
								updated.sort((a, b) => a.priority - b.priority);
								existing.models = updated;
							}
						} else {
							cardMap.set(key, {
								...DEFAULT_ROUTING_TARGET,
								provider: t.provider || "",
								model: t.model || "",
								models: t.model ? [{ model: t.model, priority: prio }] : [],
								key_id: t.key_id || "",
								weight: t.weight,
								priority: prio,
								ttft_timeout_ms: t.ttft_timeout_ms || undefined,
							});
						}
					}
					setTargets(Array.from(cardMap.values()));
				} else {
					setTargets(
						sourceRule.targets.map((t, idx) => ({
							...DEFAULT_ROUTING_TARGET,
							provider: t.provider || "",
							model: t.model || "",
							models: t.model ? [{ model: t.model, priority: t.priority ?? idx + 1 }] : [],
							key_id: t.key_id || "",
							weight: t.weight,
							priority: t.priority ?? idx + 1,
							ttft_timeout_ms: t.ttft_timeout_ms || undefined,
						})),
					);
				}
			} else {
				setTargets([{ ...DEFAULT_ROUTING_TARGET }]);
			}
			// Only react-querybuilder-shaped queries are valid; config may store other JSON under `query`.
			setQuery(normalizeRoutingRuleGroupQuery(sourceRule.query));
			setConditionMode(initialConditionMode(sourceRule));
			setBuilderKey((prev) => prev + 1);
			setCelError(null);
		} else {
			loadedTTFTInput.current = "";
			setTtftEdited(false);
			reset();
			setTargets([{ ...DEFAULT_ROUTING_TARGET }]);
			setQuery(defaultQuery);
			setConditionMode("builder");
			setBuilderKey((prev) => prev + 1);
			setCelError(null);
		}
	}, [editingRule, duplicatingRule, sourceRule, open, setValue, reset]);

	const handleQueryChange = useCallback(
		(expression: string, newQuery: RuleGroupType) => {
			setValue("cel_expression", expression);
			setQuery(newQuery);
			// Editing the expression clears a stale server-side CEL error.
			setCelError(null);
		},
		[setValue],
	);

	const handleModeChange = useCallback((mode: ConditionMode) => {
		setConditionMode(mode);
		setCelError(null);
	}, []);

	const addTarget = () => {
		const currentStrategy = watch("strategy") || "weighted";
		setTargets((prev) => {
			const maxPriority = prev.reduce((max, t) => Math.max(max, Number.isInteger(t.priority) ? (t.priority ?? 0) : 0), 0);
			if (currentStrategy === "priority") {
				return [...prev, { ...DEFAULT_ROUTING_TARGET, weight: 1, priority: maxPriority + 1 }];
			}
			const remaining = 1 - prev.reduce((sum, t) => sum + (t.weight || 0), 0);
			return [
				...prev,
				{
					...DEFAULT_ROUTING_TARGET,
					weight: Math.max(0, parseFloat(remaining.toFixed(4))),
					priority: maxPriority + 1,
				},
			];
		});
	};

	const removeTarget = (index: number) => {
		setTargets((prev) => prev.filter((_, i) => i !== index));
	};

	const updateTarget = (index: number, field: keyof RoutingTargetFormData, value: string | number | TargetModelItem[] | undefined) => {
		setTargets((prev) => prev.map((t, i) => (i === index ? { ...t, [field]: value } : t)));
	};

	const updateTargetModels = (index: number, models: string[]) => {
		setTargets((prev) =>
			prev.map((t, i) => {
				if (i !== index) return t;
				const existing = t.models || [];
				let nextPriority = existing.reduce((max, m) => Math.max(max, m.priority || 0), 0) + 1;
				const next: TargetModelItem[] = models.map((m) => {
					const found = existing.find((e) => e.model === m);
					return found ? found : { model: m, priority: nextPriority++ };
				});
				next.sort((a, b) => a.priority - b.priority);
				return { ...t, models: next, model: next[0]?.model || "" };
			}),
		);
	};

	const moveModelPriority = (index: number, modelIndex: number, direction: "up" | "down") => {
		setTargets((prev) =>
			prev.map((t, i) => {
				if (i !== index || !t.models) return t;
				const sorted = [...t.models].sort((a, b) => a.priority - b.priority);
				const swapIdx = direction === "up" ? modelIndex - 1 : modelIndex + 1;
				if (swapIdx < 0 || swapIdx >= sorted.length) return t;
				[sorted[modelIndex], sorted[swapIdx]] = [sorted[swapIdx], sorted[modelIndex]];
				const reindexed = sorted.map((m, idx) => ({ ...m, priority: idx + 1 }));
				return { ...t, models: reindexed, model: reindexed[0]?.model || t.model };
			}),
		);
	};

	const setModelPriority = (index: number, model: string, priority: number) => {
		setTargets((prev) =>
			prev.map((t, i) => {
				if (i !== index || !t.models) return t;
				const updated = t.models.map((m) => (m.model === model ? { ...m, priority } : m));
				if (updated.every((m) => m.priority >= 1)) {
					updated.sort((a, b) => a.priority - b.priority);
				}
				return { ...t, models: updated };
			}),
		);
	};

	const updateFallback = (index: number, changes: Partial<RoutingFallbackFormData>) => {
		setValue(
			"fallbacks",
			(fallbacks || []).map((fb, i) => (i === index ? { ...fb, ...changes } : fb)),
		);
	};

	const removeFallback = (index: number) => {
		setValue(
			"fallbacks",
			(fallbacks || []).filter((_, i) => i !== index),
		);
	};

	const watchedStrategy = watch("strategy") || "weighted";
	const totalWeight = (() => {
		if (watchedStrategy !== "group_adaptive") {
			return targets.reduce((sum, t) => sum + (t.weight || 0), 0);
		}
		const seenCards = new Set<string>();
		let total = 0;
		for (const target of targets) {
			const cardKey = `${(target.provider || "").trim().toLowerCase()}|${(target.key_id || "").trim()}`;
			if (!seenCards.has(cardKey)) {
				seenCards.add(cardKey);
				total += target.weight || 0;
			}
		}
		return total;
	})();

	const onSubmit = (data: RoutingRuleFormData) => {
		setCelError(null);

		// Validate scope_id is required when scope is not global
		if (data.scope !== "global" && !data.scope_id?.trim()) {
			toast.error(t("routing.scopeRequired", { scope: scopeNoun(data.scope, t) }));
			return;
		}

		// Validate targets — semantics depend on strategy: priority uses unique integer
		// priority ranks (lower number = higher precedence, >= 1), weighted/adaptive use
		// weights that sum to 1, group_adaptive sums distinct card weights to 1 with unique
		// model priorities per card.
		if (targets.length === 0) {
			toast.error(t("routing.atLeastOneTarget"));
			return;
		}
		const currentStrategy = data.strategy || "weighted";
		const seenPriorities = new Set<number>();
		const seenIdentities = new Set<string>();
		const seenGroupModelPriorities = new Map<string, Set<number>>();

		if (currentStrategy === "priority") {
			for (const target of targets) {
				if (target.priority == null || !Number.isInteger(target.priority) || target.priority < 1) {
					toast.error("Each target priority must be an integer ≥ 1 (lower number = higher priority)");
					return;
				}
				if (seenPriorities.has(target.priority)) {
					toast.error(`Duplicate target priority ${target.priority}. Each target must have a unique priority.`);
					return;
				}
				seenPriorities.add(target.priority);
			}
		} else {
			for (const target of targets) {
				if (target.weight <= 0) {
					toast.error(t("routing.targetWeightGtZero"));
					return;
				}
			}
			// group_adaptive: weight is per provider card, so sum distinct card weights
			const effectiveTotal = totalWeight;
			if (Math.abs(effectiveTotal - 1) > 0.001) {
				toast.error(t("routing.weightsMustSum", { total: effectiveTotal.toFixed(4) }));
				return;
			}
		}

		for (const target of targets) {
			const provider = (target.provider || "").trim().toLowerCase();
			const keyID = (target.key_id || "").trim();
			const cardKey = `${provider}|${keyID}`;

			if (currentStrategy === "group_adaptive" && target.models && target.models.length > 0) {
				let cardPrios = seenGroupModelPriorities.get(cardKey);
				if (!cardPrios) {
					cardPrios = new Set<number>();
					seenGroupModelPriorities.set(cardKey, cardPrios);
				}
				for (const item of target.models) {
					if (!Number.isInteger(item.priority) || item.priority < 1) {
						toast.error("Each model priority must be an integer ≥ 1");
						return;
					}
					if (cardPrios.has(item.priority)) {
						toast.error(`Duplicate model priority ${item.priority} for provider "${target.provider || "(incoming)"}"`);
						return;
					}
					cardPrios.add(item.priority);
					const identity = `${provider}|${(item.model || "").trim().toLowerCase()}|${keyID}`;
					if (seenIdentities.has(identity)) {
						toast.error(`Duplicate target entry for provider "${target.provider || "(incoming)"}", model "${item.model || "(incoming)"}"`);
						return;
					}
					seenIdentities.add(identity);
				}
			} else {
				const identity = `${provider}|${(target.model || "").trim().toLowerCase()}|${keyID}`;
				if (seenIdentities.has(identity)) {
					toast.error(`Duplicate target entry for provider "${target.provider || "(incoming)"}", model "${target.model || "(incoming)"}"`);
					return;
				}
				seenIdentities.add(identity);
			}
		}

		// Builder-only validation: these inspect the visual query, which does not exist in
		// raw-CEL mode. In CEL mode the expression is validated server-side on save instead.
		if (conditionMode === "builder") {
			// Validate regex patterns in routing rules
			const regexErrors = validateRoutingRules(query);
			if (regexErrors.length > 0) {
				toast.error(t("routing.invalidRegex", { errors: regexErrors.join("\n") }));
				return;
			}

			// Validate rate limit and budget rules
			const rateLimitErrors = validateRateLimitAndBudgetRules(query);
			if (rateLimitErrors.length > 0) {
				toast.error(t("routing.invalidRuleConfig", { errors: rateLimitErrors.join("\n") }));
				return;
			}
		}

		// Filter out incomplete fallbacks (empty provider)
		const validFallbacks = (data.fallbacks || []).filter((fb) => (fb.provider ?? "").trim().length > 0).map(denormalizeFallback);

		const payload: CreateRoutingRuleRequest = {
			name: data.name,
			description: data.description,
			cel_expression: data.cel_expression,
			strategy: data.strategy || "weighted",
			targets: targets.flatMap(({ provider, model, models, key_id, weight, priority, ttft_timeout_ms }): RoutingTarget[] => {
				const targetTTFT = resolveTargetTTFTMs(data.ttft_timeout_ms, loadedTTFTInput.current, ttft_timeout_ms, ttftEdited);
				if (currentStrategy === "group_adaptive" && models && models.length > 0) {
					return [
						{
							provider: provider || undefined,
							key_id: key_id || undefined,
							weight: weight,
							models: models.map((m) => ({ model: m.model, priority: m.priority })),
							ttft_timeout_ms: targetTTFT,
						},
					];
				}
				return [
					{
						provider: provider || undefined,
						model: model || undefined,
						key_id: key_id || undefined,
						weight: currentStrategy === "priority" ? 1 : weight,
						priority: currentStrategy === "priority" ? priority : undefined,
						ttft_timeout_ms: targetTTFT,
					},
				];
			}),
			fallbacks: validFallbacks,
			scope: data.scope,
			scope_id: data.scope === "global" ? undefined : data.scope_id || undefined,
			priority: data.priority,
			enabled: data.enabled,
			chain_rule: data.chain_rule,
			query: query,
		};

		const submitPromise =
			isEditing && editingRule
				? updateRoutingRule({
						id: editingRule.id,
						data: payload,
					}).unwrap()
				: createRoutingRule(payload).unwrap();

		submitPromise
			.then(() => {
				toast.success(isEditing ? t("routing.updatedSuccess") : t("routing.createdSuccess"));
				reset();
				setTargets([{ ...DEFAULT_ROUTING_TARGET }]);
				setQuery(defaultQuery);
				setConditionMode("builder");
				setBuilderKey((prev) => prev + 1);
				setCelError(null);
				onOpenChange(false);
				onSuccess?.();
			})
			.catch((error: any) => {
				const message = getErrorMessage(error);
				// A malformed CEL expression is a field-level problem — show it beneath the CEL
				// editor rather than in a toast (which turns a syntax error into a jarring popup).
				if (conditionMode === "cel" && /cel expression/i.test(message)) {
					setCelError(message);
					return;
				}
				toast.error(message);
			});
	};

	const handleCancel = () => {
		reset();
		setTargets([{ ...DEFAULT_ROUTING_TARGET }]);
		setQuery(defaultQuery);
		setConditionMode("builder");
		setBuilderKey((prev) => prev + 1);
		setCelError(null);
		onOpenChange(false);
	};

	return (
		<Sheet open={open} onOpenChange={onOpenChange}>
			<SheetContent className="flex w-full min-w-1/2 flex-col gap-4 overflow-x-hidden p-0 pt-4">
				<SheetHeader className="flex flex-col items-start py-4" headerClassName="mb-0 sticky -top-4 bg-card z-10 px-4 md:px-8">
					<SheetTitle>{isEditing ? t("routing.editTitle") : t("routing.createTitle")}</SheetTitle>
					<SheetDescription>{isEditing ? t("routing.editDescription") : t("routing.createDescription")}</SheetDescription>
				</SheetHeader>

				<form onSubmit={handleSubmit(onSubmit)} className="flex grow flex-col">
					<div className="flex grow flex-col gap-6 px-4 pb-6 md:px-8">
						{/* Rule Name */}
						<div className="space-y-3">
							<Label htmlFor="name">
								{t("routing.ruleName")} <span className="text-red-500">*</span>
							</Label>
							<Input
								id="name"
								placeholder={t("routing.ruleNamePlaceholder")}
								{...register("name", {
									required: t("routing.ruleNameRequired"),
									maxLength: 255,
								})}
							/>
							{errors.name && <p className="text-destructive text-sm">{errors.name.message}</p>}
						</div>

						{/* Description */}
						<div className="space-y-3">
							<Label htmlFor="description">{t("virtualKeys.description")}</Label>
							<Textarea id="description" placeholder={t("routing.descriptionPlaceholder")} rows={2} {...register("description")} />
						</div>

						{/* Enabled Switch */}
						<div className="flex items-center justify-between rounded-lg border p-4">
							<div className="space-y-0.5">
								<Label htmlFor="enabled">{t("routing.enableRule")}</Label>
								<p className="text-muted-foreground text-sm">{t("routing.enableRuleHelp")}</p>
							</div>
							<Switch id="enabled" checked={enabled} onCheckedChange={(checked) => setValue("enabled", checked)} />
						</div>

						{/* Chain Rule Switch */}
						<div className="flex items-center justify-between rounded-lg border p-4">
							<div className="space-y-0.5">
								<Label htmlFor="chain_rule">{t("routing.chainRule")}</Label>
								<p className="text-muted-foreground text-sm">{t("routing.chainRuleHelp")}</p>
							</div>
							<Switch
								id="chain_rule"
								checked={chainRule}
								onCheckedChange={(checked) => setValue("chain_rule", checked)}
								data-testid="routing-rule-chain-rule-switch"
							/>
						</div>

						{/* Scope and Priority - Side by Side */}
						<div className="grid grid-cols-1 gap-4 md:grid-cols-2">
							<div className="space-y-3">
								<Label htmlFor="scope">{t("routing.scope")}</Label>
								<Select
									value={scope}
									onValueChange={(value) => {
										setValue("scope", value as any);
										// Clear scope_id when scope changes
										setValue("scope_id", "");
									}}
								>
									<SelectTrigger className="w-full">
										<SelectValue placeholder={t("routing.selectScope")} />
									</SelectTrigger>
									<SelectContent>
										{ROUTING_RULE_SCOPES.map((scopeOption) => {
											const labelKey = SCOPE_OPTION_KEYS[scopeOption.value];
											return (
												<SelectItem key={scopeOption.value} value={scopeOption.value}>
													{labelKey ? t(labelKey) : scopeOption.label}
												</SelectItem>
											);
										})}
										{(UserPicker || scope === "user") && <SelectItem value="user">{t("routing.user")}</SelectItem>}
									</SelectContent>
								</Select>
							</div>

							<div className="space-y-3">
								<Label htmlFor="priority">
									{t("routing.priority")} <span className="text-red-500">*</span>
								</Label>
								<Input
									id="priority"
									type="number"
									min={0}
									max={1000}
									{...register("priority", {
										required: t("routing.priorityRequired"),
										min: { value: 0, message: t("routing.priorityMin") },
										max: { value: 1000, message: t("routing.priorityMax") },
										valueAsNumber: true,
									})}
								/>
								<p className="text-muted-foreground text-xs">{t("routing.priorityHelp")}</p>
								{errors.priority && <p className="text-destructive text-sm">{errors.priority.message}</p>}
							</div>
						</div>

						{scope !== "global" && (
							<div className="space-y-2">
								<Label htmlFor="scope_id">
									{scopeNoun(scope, t)} <span className="text-red-500">*</span>
								</Label>
								{/* A rule stores only its scope_id, so there is no name to seed
								    these with — each selector resolves its own selection. */}
								{scope === "team" && <TeamSelector value={scopeId || ""} onChange={(value) => setValue("scope_id", value)} />}
								{scope === "customer" && <CustomerSelector value={scopeId || ""} onChange={(value) => setValue("scope_id", value)} />}
								{scope === "virtual_key" && <VirtualKeySelector value={scopeId || ""} onChange={(value) => setValue("scope_id", value)} />}
								{scope === "user" &&
									(UserPicker ? (
										<UserPicker value={scopeId || ""} onChange={(value) => setValue("scope_id", value)} />
									) : (
										// No user directory in this build: keep a plain input so
										// existing user-scoped rules remain editable.
										<Input
											id="scope_id"
											data-testid="routing-rule-scope-user-input"
											placeholder={t("routing.governanceUserId")}
											value={scopeId || ""}
											onChange={(e) => setValue("scope_id", e.target.value)}
										/>
									))}
								{/* Teams, customers and virtual keys are all searched lazily inside their
								    selectors, each of which surfaces its own empty state. */}
								{errors.scope_id && <p className="text-destructive text-sm">{errors.scope_id.message}</p>}
							</div>
						)}

						<Separator />

						{/* CEL Rule Builder */}
						<div className="space-y-3">
							<Label>{t("routing.ruleBuilder")}</Label>
							<p className="text-muted-foreground text-sm">{t("routing.ruleBuilderHelp")}</p>
							<CELRuleBuilder
								key={builderKey}
								initialQuery={query}
								onChange={handleQueryChange}
								providers={availableProviders}
								models={[]}
								allowCustomModels={true}
								allowCelMode={true}
								initialMode={conditionMode}
								initialCel={sourceRule?.cel_expression ?? ""}
								onModeChange={handleModeChange}
								celError={celError}
							/>
						</div>

						{/* Note about Token/Request Limits and Budget Configuration */}
						<p className="text-muted-foreground text-xs">
							<Trans i18nKey="routing.governanceNote" ns="models" components={{ strong: <strong /> }} />
						</p>

						<Separator />

						{/* Routing Targets */}
						<div className="space-y-3">
							<div className="flex items-center justify-between">
								<div>
									<Label>{t("routing.routingTargets")}</Label>
									<p className="text-muted-foreground mt-0.5 text-xs">
										Choose routing strategy and candidate targets. Leave provider or model empty to use the incoming request value.
									</p>
								</div>
								<div className="flex items-center gap-2">
									<Select value={watch("strategy") || "weighted"} onValueChange={(val: RoutingStrategy) => setValue("strategy", val)}>
										<SelectTrigger className="h-8 w-[140px] text-xs">
											<SelectValue placeholder="Strategy" />
										</SelectTrigger>
										<SelectContent>
											<SelectItem value="weighted">Static Weighted</SelectItem>
											<SelectItem value="adaptive">Adaptive (EWMA)</SelectItem>
											<SelectItem value="priority">Priority Order</SelectItem>
											<SelectItem value="group_adaptive">Group Adaptive (Provider EWMA)</SelectItem>
										</SelectContent>
									</Select>
									<Button
										type="button"
										variant="outline"
										size="sm"
										onClick={addTarget}
										className="shrink-0 gap-2"
										data-testid="routing-rule-target-add"
									>
										<Plus className="h-4 w-4" />
										{t("routing.addTarget")}
									</Button>
								</div>
							</div>

							<div className="space-y-3">
								{targets.map((target, index) => (
									<TargetRow
										key={index}
										target={target}
										index={index}
										strategy={watch("strategy") || "weighted"}
										referencedProviderOptions={referencedProviderOptions}
										allKeys={allKeysData}
										showRemove={targets.length > 1}
										onUpdate={updateTarget}
										onRemove={removeTarget}
										onUpdateModels={updateTargetModels}
										onMoveModelPriority={moveModelPriority}
										onSetModelPriority={setModelPriority}
									/>
								))}
							</div>

							{/* Weight sum indicator / priority hint — semantics depend on strategy */}
							{watch("strategy") === "priority" ? (
								<div className="text-muted-foreground flex items-center justify-end gap-2 text-xs font-medium">
									Priority: lower number = higher precedence (1 is highest)
								</div>
							) : watch("strategy") === "group_adaptive" ? (
								<div className="space-y-1">
									<p className="text-muted-foreground text-xs">
										Group Adaptive selects the optimal provider via provider-level EWMA, then rotates models within the chosen provider by
										priority (1 → 2 → 1).
									</p>
									<div
										className={`flex items-center justify-end gap-2 text-xs font-medium ${Math.abs(totalWeight - 1) > 0.001 ? "text-destructive" : "text-muted-foreground"}`}
									>
										Total provider weight: {totalWeight.toFixed(4)}
										{Math.abs(totalWeight - 1) > 0.001 && <span className="text-destructive">{t("routing.mustEqualOne")}</span>}
									</div>
								</div>
							) : (
								<div
									className={`flex items-center justify-end gap-2 text-xs font-medium ${Math.abs(totalWeight - 1) > 0.001 ? "text-destructive" : "text-muted-foreground"}`}
								>
									{t("routing.totalWeight", { total: totalWeight.toFixed(4) })}
									{Math.abs(totalWeight - 1) > 0.001 && <span className="text-destructive">{t("routing.mustEqualOne")}</span>}
								</div>
							)}
						</div>

						{/* Fallbacks */}
						<div className="space-y-3">
							<div className="flex items-center justify-between">
								<div>
									<Label>{t("routing.fallbacks")}</Label>{" "}
									<p className="text-muted-foreground mt-0.5 text-xs">{t("routing.fallbacksHelp")}</p>
								</div>
								<Button
									type="button"
									variant="outline"
									size="sm"
									onClick={() => setValue("fallbacks", [...(fallbacks || []), { ...DEFAULT_ROUTING_FALLBACK }])}
									className="gap-2"
								>
									<Plus className="h-4 w-4" />
									{t("routing.addFallback")}
								</Button>
							</div>
							<div className="space-y-2">
								{(fallbacks || []).length === 0 ? (
									<p className="text-muted-foreground text-sm">{t("routing.noFallbacks")}</p>
								) : (
									(fallbacks || []).map((fallback, index) => (
										<FallbackRow
											key={index}
											fallback={fallback}
											index={index}
											referencedProviderOptions={referencedProviderOptions}
											allKeys={allKeysData}
											onUpdate={updateFallback}
											onRemove={removeFallback}
										/>
									))
								)}
							</div>
							<p className="text-muted-foreground text-xs">{t("routing.fallbacksOrder")}</p>
						</div>

						{/* TTFT cutoff */}
						<div className="space-y-3">
							<Label htmlFor="ttft_timeout_ms">{t("routing.ttftCutoffMs")}</Label>
							<Input
								id="ttft_timeout_ms"
								type="text"
								inputMode="numeric"
								placeholder={ttftDisplay.mixed ? t("routing.ttftMixed") : t("routing.off")}
								aria-invalid={errors.ttft_timeout_ms ? true : undefined}
								aria-describedby={errors.ttft_timeout_ms ? "ttft_timeout_ms-error" : undefined}
								data-testid="routing-rule-ttft-timeout-input"
								{...register("ttft_timeout_ms", {
									onChange: () => {
										setTtftEdited(true);
									},
									validate: (value) => parseTTFTTimeoutInput(value) !== null || t("routing.ttftInvalid", { max: MAX_TTFT_TIMEOUT_MS }),
								})}
							/>
							<p className="text-muted-foreground text-xs">{t("routing.ttftHelp")}</p>
							{errors.ttft_timeout_ms && (
								<p id="ttft_timeout_ms-error" className="text-destructive text-sm" data-testid="routing-rule-ttft-timeout-error">
									{errors.ttft_timeout_ms.message}
								</p>
							)}
							{!errors.ttft_timeout_ms && ttftDisplay.active && !hasCompleteFallback && (
								<p className="text-sm text-amber-600 dark:text-amber-500" data-testid="routing-rule-ttft-timeout-no-fallback-warning">
									{t("routing.ttftNoFallbackWarning")}
								</p>
							)}
						</div>
					</div>
					{/* Action Buttons */}
					<div className="bg-card sticky bottom-0 flex justify-end gap-3 border-t px-4 py-4 md:px-8">
						<Button type="button" variant="outline" onClick={handleCancel} disabled={isLoading}>
							{tc("cancel")}
						</Button>
						<Button type="submit" disabled={isLoading || !hasRequiredAccess}>
							{isEditing ? t("routing.updateRule") : t("routing.saveRule")}
						</Button>
					</div>
				</form>
			</SheetContent>
		</Sheet>
	);
}

interface ProviderKeySelectProps {
	idPrefix: string;
	clearLabel: string;
	provider?: string;
	keyId?: string;
	allKeys: Array<{ key_id: string; name: string; provider: string }>;
	onChange: (keyId: string) => void;
}

/** Renders nothing until a provider is chosen, since keys are scoped to one. */
function ProviderKeySelect({ idPrefix, clearLabel, provider, keyId, allKeys, onChange }: ProviderKeySelectProps) {
	const { t } = useTranslation("models");
	const availableKeys = provider ? allKeys.filter((k) => k.provider === provider).map((k) => ({ id: k.key_id, name: k.name })) : [];
	if (!provider || (availableKeys.length === 0 && !keyId)) {
		return null;
	}

	return (
		<div className="space-y-1.5">
			<Label id={`${idPrefix}-apikey-label`} className="text-xs">
				<Trans i18nKey="routing.apiKeyOptional" ns="models" components={{ muted: <span className="text-muted-foreground" /> }} />
			</Label>
			<div className="flex gap-1.5">
				<Select value={keyId || ""} onValueChange={onChange}>
					<SelectTrigger
						id={`${idPrefix}-apikey-select`}
						aria-labelledby={`${idPrefix}-apikey-label`}
						className="h-9 flex-1 text-sm"
						data-testid={`${idPrefix}-apikey-select`}
					>
						<SelectValue placeholder={t("routing.selectKeyOptional")} />
					</SelectTrigger>
					<SelectContent>
						{availableKeys.map((key) => (
							<SelectItem key={key.id} value={key.id}>
								{key.name}
							</SelectItem>
						))}
						{keyId && !availableKeys.some((k) => k.id === keyId) && (
							<SelectItem key={`pinned-${keyId}`} value={keyId}>
								{t("routing.pinnedKey", { id: keyId })}
							</SelectItem>
						)}
					</SelectContent>
				</Select>
				{keyId && (
					<Button
						type="button"
						variant="outline"
						size="sm"
						onClick={() => onChange("")}
						className="h-9 w-9 p-0"
						aria-label={clearLabel}
						data-testid={`${idPrefix}-apikey-clear`}
					>
						<X className="h-3.5 w-3.5" />
					</Button>
				)}
			</div>
		</div>
	);
}

interface FallbackRowProps {
	fallback: RoutingFallbackFormData;
	index: number;
	referencedProviderOptions: ProviderSelectorOption[];
	allKeys: Array<{ key_id: string; name: string; provider: string }>;
	onUpdate: (index: number, changes: Partial<RoutingFallbackFormData>) => void;
	onRemove: (index: number) => void;
}

function FallbackRow({ fallback, index, referencedProviderOptions, allKeys, onUpdate, onRemove }: FallbackRowProps) {
	const { t } = useTranslation("models");
	const provider = fallback.provider || "";

	return (
		<div className="space-y-2 rounded-lg border p-3" data-testid={`routing-fallback-${index}`}>
			<div className="flex items-center gap-2">
				<div className="flex-1">
					<ProviderSelector
						extraOptions={referencedProviderOptions}
						value={provider}
						// A key belongs to one provider, so switching providers invalidates the pin.
						onChange={(value: string) => onUpdate(index, { provider: value, model: "", key_id: "" })}
						placeholder={t("routing.selectProvider")}
						className="!h-9 !min-h-9"
						data-testid={`routing-fallback-${index}-provider-select`}
						noPortal
					/>
				</div>
				<div className="flex-1" data-testid={`routing-fallback-${index}-model-select`}>
					<ModelSelector
						provider={provider || undefined}
						value={fallback.model || ""}
						onChange={(value) => onUpdate(index, { model: value })}
						placeholder={t("routing.incomingOptional")}
						allowCustomModel
						unfiltered={true}
						disabled={!provider}
						className="!h-9 !min-h-9 w-full"
					/>
				</div>
				<Button
					type="button"
					variant="ghost"
					size="sm"
					onClick={() => onRemove(index)}
					className="h-9 px-2"
					aria-label={t("routing.removeFallback", { n: index + 1 })}
					data-testid={`routing-fallback-${index}-remove-button`}
				>
					<Trash2 className="h-4 w-4" />
				</Button>
			</div>

			<ProviderKeySelect
				idPrefix={`routing-fallback-${index}`}
				clearLabel={t("routing.clearFallbackApiKey", { n: index + 1 })}
				provider={provider}
				keyId={fallback.key_id}
				allKeys={allKeys}
				onChange={(value) => onUpdate(index, { key_id: value })}
			/>
		</div>
	);
}

interface TargetRowProps {
	target: RoutingTargetFormData;
	index: number;
	strategy: RoutingStrategy;
	referencedProviderOptions: ProviderSelectorOption[];
	allKeys: Array<{ key_id: string; name: string; provider: string }>;
	showRemove: boolean;
	onUpdate: (index: number, field: keyof RoutingTargetFormData, value: string | number | TargetModelItem[] | undefined) => void;
	onRemove: (index: number) => void;
	onUpdateModels?: (index: number, models: string[]) => void;
	onMoveModelPriority?: (index: number, modelIndex: number, direction: "up" | "down") => void;
	onSetModelPriority?: (index: number, model: string, priority: number) => void;
}

function TargetRow({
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
	onSetModelPriority,
}: TargetRowProps) {
	const { t } = useTranslation("models");
	const availableKeys = target.provider
		? allKeys.filter((k) => k.provider === target.provider).map((k) => ({ id: k.key_id, name: k.name }))
		: [];
	// Priority strategy has a dedicated priority rank input (bound to target.priority);
	// weighted/adaptive/group_adaptive show the probability weight input (bound to target.weight).
	const isPriority = strategy === "priority";
	const isGroupAdaptive = strategy === "group_adaptive";
	return (
		<div className="space-y-3 rounded-lg border p-3" data-testid={`routing-target-${index}`}>
			<div className="flex items-center justify-between">
				<span className="text-muted-foreground text-sm font-medium">{t("routing.targetN", { n: index + 1 })}</span>
				<div className="flex items-center gap-2">
					<div className="flex items-center gap-1.5">
						<Label htmlFor={`routing-target-${index}-weight-input`} className="text-muted-foreground shrink-0 text-xs">
							{isPriority ? "Priority" : t("providers.weight")}
						</Label>
						{isPriority ? (
							<Input
								id={`routing-target-${index}-weight-input`}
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
								className="h-8 w-24 text-sm"
								data-testid={`routing-target-${index}-priority-input`}
							/>
						) : (
							<Input
								id={`routing-target-${index}-weight-input`}
								type="number"
								min={0.001}
								max={1}
								step={0.001}
								value={target.weight}
								onChange={(e) => onUpdate(index, "weight", parseFloat(e.target.value) || 0)}
								className="h-8 w-24 text-sm"
								data-testid={`routing-target-${index}-weight-input`}
							/>
						)}
					</div>
					{showRemove && (
						<Button
							type="button"
							variant="ghost"
							size="sm"
							onClick={() => onRemove(index)}
							className="h-8 w-8 p-0"
							aria-label={t("routing.removeTarget", { n: index + 1 })}
							data-testid={`routing-target-${index}-remove-button`}
						>
							<Trash2 className="h-3.5 w-3.5" />
						</Button>
					)}
				</div>
			</div>

			<div className="grid grid-cols-1 gap-3 md:grid-cols-2">
				<div className="space-y-1.5">
					<Label id={`routing-target-${index}-provider-label`} className="text-xs">
						{t("modelCatalog.provider")}
					</Label>
					<div className="flex gap-1.5">
						<ProviderSelector
							extraOptions={referencedProviderOptions}
							value={target.provider || ""}
							onChange={(value: string) => {
								onUpdate(index, "provider", value);
								onUpdate(index, "model", "");
								onUpdate(index, "models", []);
								onUpdate(index, "key_id", "");
							}}
							placeholder={t("routing.incomingOptional")}
							className="!h-9 !min-h-9 flex-1 text-sm"
							data-testid={`routing-target-${index}-provider-select`}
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
								aria-label={t("routing.clearProvider", { n: index + 1 })}
								data-testid={`routing-target-${index}-provider-clear`}
							>
								<X className="h-3.5 w-3.5" />
							</Button>
						)}
					</div>
				</div>

				<div className="space-y-1.5">
					<Label id={`routing-target-${index}-model-label`} className="text-xs">
						{t("modelCatalog.model")} {isGroupAdaptive && <span className="text-muted-foreground font-normal">(1 or more)</span>}
					</Label>
					<div className="flex gap-1.5">
						<div className="flex-1" data-testid={`routing-target-${index}-model-select`}>
							{isGroupAdaptive ? (
								<ModelSelector
									multiple
									provider={target.provider || undefined}
									value={target.models?.map((m) => m.model) || (target.model ? [target.model] : [])}
									onChange={(models) => onUpdateModels?.(index, models)}
									placeholder={t("routing.incomingOptional")}
									allowCustomModel
									className="!h-9 !min-h-9"
									inputId={`routing-target-${index}-model-input`}
									ariaLabelledBy={`routing-target-${index}-model-label`}
								/>
							) : (
								<ModelSelector
									provider={target.provider || undefined}
									value={target.model}
									onChange={(value) => onUpdate(index, "model", value)}
									placeholder={t("routing.incomingOptional")}
									allowCustomModel
									className="!h-9 !min-h-9"
									inputId={`routing-target-${index}-model-input`}
									ariaLabelledBy={`routing-target-${index}-model-label`}
								/>
							)}
						</div>
						{((isGroupAdaptive && target.models && target.models.length > 0) || (!isGroupAdaptive && target.model)) && (
							<Button
								type="button"
								variant="outline"
								size="sm"
								onClick={() => {
									onUpdate(index, "model", "");
									onUpdate(index, "models", []);
								}}
								className="h-9 w-9 p-0"
								aria-label={t("routing.clearModel", { n: index + 1 })}
								data-testid={`routing-target-${index}-model-clear`}
							>
								<X className="h-3.5 w-3.5" />
							</Button>
						)}
					</div>
				</div>
			</div>

			{/* Group Adaptive: Model Priority Rotation List */}
			{isGroupAdaptive && target.models && target.models.length > 1 && (
				<div className="bg-muted/40 space-y-1.5 rounded-md border p-2.5 text-xs">
					<div className="text-muted-foreground flex items-center justify-between font-medium">
						<span>Model Priority Rotation (1 → 2 → 1)</span>
						<span className="text-[10px]">Lower number = higher precedence</span>
					</div>
					<div className="space-y-1">
						{target.models.map((item, mIdx) => (
							<div key={item.model} className="bg-background flex items-center justify-between gap-2 rounded border px-2.5 py-1.5">
								<span className="font-mono text-xs font-semibold">{item.model}</span>
								<div className="flex items-center gap-1.5">
									<Label className="text-muted-foreground text-[10px]">Priority:</Label>
									<Input
										type="number"
										min={1}
										value={item.priority > 0 ? item.priority : ""}
										onChange={(e) => {
											const raw = e.target.value;
											if (raw === "") {
												onSetModelPriority?.(index, item.model, 0);
												return;
											}
											const parsed = Number.parseInt(raw, 10);
											if (!Number.isNaN(parsed)) {
												onSetModelPriority?.(index, item.model, parsed);
											}
										}}
										className="h-6 w-14 text-center text-xs"
									/>
									<Button
										type="button"
										variant="ghost"
										size="sm"
										className="h-6 w-6 p-0"
										onClick={() => onMoveModelPriority?.(index, mIdx, "up")}
										disabled={mIdx === 0}
									>
										<ChevronUp className="h-3 w-3" />
									</Button>
									<Button
										type="button"
										variant="ghost"
										size="sm"
										className="h-6 w-6 p-0"
										onClick={() => onMoveModelPriority?.(index, mIdx, "down")}
										disabled={mIdx === target.models!.length - 1}
									>
										<ChevronDown className="h-3 w-3" />
									</Button>
								</div>
							</div>
						))}
					</div>
				</div>
			)}

			<ProviderKeySelect
				idPrefix={`routing-target-${index}`}
				clearLabel={t("routing.clearApiKey", { n: index + 1 })}
				provider={target.provider}
				keyId={target.key_id}
				allKeys={allKeys}
				onChange={(value) => onUpdate(index, "key_id", value)}
			/>
		</div>
	);
}