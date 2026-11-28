/**
 * Count Token Rule Dialog (Sheet)
 * Create/Edit form for dedicated POST /v1/count_tokens routing rules
 */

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
import { getProviderLabel, CountTokensSupportedProviders, supportsCountTokens } from "@/lib/constants/logs";
import { getErrorMessage } from "@/lib/store";
import { useCreateCountTokenRuleMutation, useUpdateCountTokenRuleMutation } from "@/lib/store/apis/countTokenRulesApi";
import { useGetAllKeysQuery, useGetProvidersQuery } from "@/lib/store/apis/providersApi";
import { CountTokenRule, CreateCountTokenRuleRequest, UpdateCountTokenRuleRequest } from "@/lib/types/countTokenRules";
import { isValidRuleGroupType, normalizeRoutingRuleGroupQuery } from "@/lib/utils/routingRuleGroupQuery";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import { AlertTriangle, Code2, Sparkles, X } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from "react";
import { useForm } from "react-hook-form";
import { RuleGroupType } from "react-querybuilder";
import { toast } from "sonner";

interface CountTokenRuleDialogProps {
	open: boolean;
	onOpenChange: (open: boolean) => void;
	editingRule?: CountTokenRule | null;
	onSuccess?: () => void;
}

interface CountTokenRuleFormData {
	name: string;
	description: string;
	enabled: boolean;
	priority: number;
	cel_expression: string;
	target_provider: string;
	target_model: string;
	target_key_id: string;
}

const DEFAULT_FORM_DATA: CountTokenRuleFormData = {
	name: "",
	description: "",
	enabled: true,
	priority: 0,
	cel_expression: "",
	target_provider: "",
	target_model: "",
	target_key_id: "",
};

const defaultQuery: RuleGroupType = {
	combinator: "and",
	rules: [],
};

type ConditionMode = "builder" | "cel";

function initialConditionMode(rule?: CountTokenRule | null): ConditionMode {
	if (!rule) {
		return "builder";
	}
	const hasQuery = isValidRuleGroupType(rule.query) && ((rule.query as any).rules?.length ?? 0) > 0;
	if (hasQuery) {
		return "builder";
	}
	return rule.cel_expression?.trim() ? "cel" : "builder";
}

const CELRuleBuilderLazy = lazy(() =>
	import("@/app/workspace/count-token-rules/components/celBuilder/celRuleBuilder").then((mod) => ({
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
		label: 'Model == "supermemory-fast"',
		query: {
			combinator: "and",
			rules: [{ field: "model", operator: "=", value: "supermemory-fast" }],
		} as RuleGroupType,
		expr: 'model == "supermemory-fast"',
	},
	{
		label: 'Model contains "supermemory"',
		query: {
			combinator: "and",
			rules: [{ field: "model", operator: "contains", value: "supermemory" }],
		} as RuleGroupType,
		expr: 'model.contains("supermemory")',
	},
	{
		label: 'Provider == "" (unmapped)',
		query: {
			combinator: "and",
			rules: [{ field: "provider", operator: "null", value: "" }],
		} as RuleGroupType,
		expr: 'provider == ""',
	},
	{
		label: "Header x-client",
		query: {
			combinator: "and",
			rules: [{ field: "headers", operator: "=", value: "x-client:gomemory" }],
		} as RuleGroupType,
		expr: 'headers["x-client"] == "gomemory"',
	},
];

export function CountTokenRuleSheet({ open, onOpenChange, editingRule, onSuccess }: CountTokenRuleDialogProps) {
	const { data: providersData = [], isLoading: isProvidersLoading } = useGetProvidersQuery();
	const { data: allKeysData = [] } = useGetAllKeysQuery();
	const [createRule, { isLoading: isCreating }] = useCreateCountTokenRuleMutation();
	const [updateRule, { isLoading: isUpdating }] = useUpdateCountTokenRuleMutation();

	const [query, setQuery] = useState<RuleGroupType>(() =>
		editingRule ? normalizeRoutingRuleGroupQuery(editingRule.query) : defaultQuery,
	);
	const [conditionMode, setConditionMode] = useState<ConditionMode>(() => initialConditionMode(editingRule));
	const [builderKey, setBuilderKey] = useState(0);
	const [celError, setCelError] = useState<string | null>(null);

	const {
		register,
		handleSubmit,
		setValue,
		watch,
		reset,
		formState: { errors },
	} = useForm<CountTokenRuleFormData>({
		defaultValues: editingRule
			? {
					name: editingRule.name || "",
					description: editingRule.description || "",
					enabled: editingRule.enabled ?? true,
					priority: editingRule.priority ?? 0,
					cel_expression: editingRule.cel_expression || "",
					target_provider: editingRule.target_provider || "",
					target_model: editingRule.target_model || "",
					target_key_id: editingRule.target_key_id || "",
				}
			: DEFAULT_FORM_DATA,
	});

	const isEditing = !!editingRule;
	const isLoading = isCreating || isUpdating;
	const canCreate = useRbac(RbacResource.RoutingRules, RbacOperation.Create);
	const canUpdate = useRbac(RbacResource.RoutingRules, RbacOperation.Update);
	const hasRequiredAccess = isEditing ? canUpdate : canCreate;

	const enabled = watch("enabled");
	const targetProvider = watch("target_provider");
	const targetModel = watch("target_model");
	const targetKeyId = watch("target_key_id");

	const configuredNames = useMemo(() => new Set<string>(providersData.map((p) => p.name)), [providersData]);
	const availableProviders = useMemo(() => {
		const set = new Set<string>(configuredNames);
		if (editingRule?.target_provider) set.add(editingRule.target_provider);
		return Array.from(set);
	}, [configuredNames, editingRule]);

	const referencedProviderOptions = useMemo<ProviderSelectorOption[]>(() => {
		if (!targetProvider || configuredNames.has(targetProvider)) return [];
		return [{ value: targetProvider, label: getProviderLabel(targetProvider), iconKey: resolveProviderIconKey(targetProvider) }];
	}, [targetProvider, configuredNames]);

	const selectedTargetProvider = useMemo(
		() => providersData.find((p) => p.name === targetProvider),
		[providersData, targetProvider],
	);

	const isTargetProviderUnsupported = useMemo(() => {
		const trimmed = targetProvider?.trim();
		if (!trimmed) return false;
		if (selectedTargetProvider) {
			return !supportsCountTokens(selectedTargetProvider);
		}
		if (isProvidersLoading) return false;
		return !(CountTokensSupportedProviders as readonly string[]).includes(trimmed);
	}, [targetProvider, selectedTargetProvider, isProvidersLoading]);

	useEffect(() => {
		if (open) {
			if (editingRule) {
				reset({
					name: editingRule.name || "",
					description: editingRule.description || "",
					enabled: editingRule.enabled ?? true,
					priority: editingRule.priority ?? 0,
					cel_expression: editingRule.cel_expression || "",
					target_provider: editingRule.target_provider || "",
					target_model: editingRule.target_model || "",
					target_key_id: editingRule.target_key_id || "",
				});
				setQuery(normalizeRoutingRuleGroupQuery(editingRule.query));
				setConditionMode(initialConditionMode(editingRule));
			} else {
				reset(DEFAULT_FORM_DATA);
				setQuery(defaultQuery);
				setConditionMode("builder");
			}
			setBuilderKey((prev) => prev + 1);
			setCelError(null);
		}
	}, [open, editingRule, reset]);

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
		setConditionMode("builder");
		setQuery(preset.query);
		setValue("cel_expression", preset.expr);
		setBuilderKey((prev) => prev + 1);
		setCelError(null);
	};

	const onSubmit = async (data: CountTokenRuleFormData) => {
		setCelError(null);

		const celExpression = data.cel_expression?.trim();
		if (!celExpression) {
			const msg = "CEL expression cannot be empty";
			setCelError(msg);
			toast.error(msg);
			return;
		}

		if (!data.target_provider?.trim()) {
			toast.error("Target provider is required");
			return;
		}

		try {
			if (isEditing && editingRule) {
				const updateReq: UpdateCountTokenRuleRequest = {
					name: data.name.trim(),
					description: data.description?.trim() ?? "",
					enabled: data.enabled,
					priority: Number(data.priority) || 0,
					cel_expression: celExpression,
					query: conditionMode === "builder" ? (query as Record<string, any>) : undefined,
					clear_query: conditionMode === "cel",
					target_provider: data.target_provider.trim(),
					target_model: data.target_model?.trim() ?? "",
					target_key_id: data.target_key_id?.trim() ?? "",
				};
				await updateRule({ id: editingRule.id, data: updateReq }).unwrap();
				toast.success("Count token rule updated successfully");
			} else {
				const createReq: CreateCountTokenRuleRequest = {
					name: data.name.trim(),
					description: data.description?.trim() || undefined,
					enabled: data.enabled,
					priority: Number(data.priority) || 0,
					cel_expression: celExpression,
					query: conditionMode === "builder" ? (query as Record<string, any>) : undefined,
					target_provider: data.target_provider.trim(),
					target_model: data.target_model?.trim() || undefined,
					target_key_id: data.target_key_id?.trim() || undefined,
				};
				await createRule(createReq).unwrap();
				toast.success("Count token rule created successfully");
			}
			onOpenChange(false);
			onSuccess?.();
		} catch (err: unknown) {
			const msg = getErrorMessage(err);
			if (msg.toLowerCase().includes("cel") || msg.toLowerCase().includes("expression")) {
				setCelError(msg);
			}
			toast.error(isEditing ? "Failed to update count token rule" : "Failed to create count token rule", {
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
					<SheetTitle>{isEditing ? "Edit Count Token Rule" : "Create New Count Token Rule"}</SheetTitle>
					<SheetDescription>
						{isEditing
							? "Update count token routing rule conditions and target destination"
							: "Create a CEL-based rule to route POST /v1/count_tokens requests to a provider and optional model or key"}
					</SheetDescription>
				</SheetHeader>

				<form onSubmit={handleSubmit(onSubmit)} className="flex grow flex-col">
					<div className="flex grow flex-col gap-6 px-4 pb-6 md:px-8">
						{/* Rule Name */}
						<div className="space-y-3">
							<Label htmlFor="count-token-rule-name">
								Rule Name <span className="text-red-500">*</span>
							</Label>
							<Input
								id="count-token-rule-name"
								placeholder="e.g., Route supermemory-fast alias to Gemini"
								{...register("name", {
									required: "Rule name is required",
									maxLength: 255,
								})}
							/>
							{errors.name && <p className="text-destructive text-sm">{errors.name.message}</p>}
						</div>

						{/* Description */}
						<div className="space-y-3">
							<Label htmlFor="count-token-rule-description">Description</Label>
							<Textarea
								id="count-token-rule-description"
								placeholder="Describe what this count token rule routes..."
								rows={2}
								{...register("description")}
							/>
						</div>

						{/* Enabled Switch */}
						<div className="flex items-center justify-between rounded-lg border p-4">
							<div className="space-y-0.5">
								<Label htmlFor="count-token-rule-enabled">Enable Rule</Label>
								<p className="text-muted-foreground text-sm">
									When active, matching requests to <code>POST /v1/count_tokens</code> use this target destination
								</p>
							</div>
							<Switch id="count-token-rule-enabled" checked={enabled} onCheckedChange={(checked) => setValue("enabled", checked)} />
						</div>

						{/* Priority */}
						<div className="space-y-3">
							<Label htmlFor="count-token-rule-priority">Priority</Label>
							<Input id="count-token-rule-priority" type="number" placeholder="0" {...register("priority", { valueAsNumber: true })} />
							<p className="text-muted-foreground text-xs">
								Lower numbers are evaluated first (e.g. 0 before 10). The first matching rule routes the request.
							</p>
						</div>

						<Separator />

						{/* CEL Rule Builder */}
						<div className="space-y-3">
							<div className="flex items-center justify-between">
								<div>
									<Label className="flex items-center gap-1.5 font-semibold">
										<Code2 className="text-primary h-4 w-4" />
										Rule Conditions (CEL)
									</Label>
									<p className="text-muted-foreground mt-0.5 text-xs">
										Strictly evaluates against the incoming client <code>model</code>, <code>provider</code>, and{" "}
										<code>headers</code> on <code>POST /v1/count_tokens</code> and Turn-1 <code>total_tokens</code>{" "}
										lookups (before routing target rewrites, unless changed by an earlier <code>chain_rule</code>).
									</p>
								</div>
							</div>

							{/* Presets */}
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
								providers={availableProviders}
								onChange={handleQueryChange}
								allowCustomModels={true}
								allowCelMode={true}
								initialMode={conditionMode}
								initialCel={editingRule?.cel_expression ?? watch("cel_expression")}
								onModeChange={handleModeChange}
								celError={celError}
							/>
						</div>

						<Separator />

						{/* Target Destination Section */}
						<div className="bg-muted/10 space-y-4 rounded-lg border p-4">
							<div className="flex items-center gap-2">
								<Sparkles className="text-primary h-4 w-4" />
								<div>
									<h4 className="text-sm font-semibold">Target Destination</h4>
									<p className="text-muted-foreground text-xs">
										Specify the provider and optional model or key pin for matched <code>POST /v1/count_tokens</code> requests.
									</p>
								</div>
							</div>

							<div className="space-y-1.5">
								<Label className="text-xs">
									Target Provider <span className="text-red-500">*</span>
								</Label>
								<ProviderSelector
									value={targetProvider}
									onChange={(val: string) => {
										setValue("target_provider", val);
										setValue("target_key_id", "");
									}}
									filter={supportsCountTokens}
									extraOptions={referencedProviderOptions}
									emptyMessage="No configured providers support count_tokens"
									placeholder="Select target provider..."
									className="!h-9 !min-h-9"
									noPortal
								/>
								{isTargetProviderUnsupported && (
									<div
										role="alert"
										data-testid="count-token-target-provider-warning"
										className="flex items-start gap-2 rounded-md border border-amber-200 bg-amber-50 p-2.5 text-xs text-amber-800 dark:border-amber-800/40 dark:bg-amber-950/40 dark:text-amber-300"
									>
										<AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
										<span>
											The selected provider does not support <code>count_tokens</code>. Please choose a supported target provider before
											saving.
										</span>
									</div>
								)}
							</div>

							<div className="space-y-1.5">
								<Label className="text-xs">
									Target Model <span className="text-muted-foreground">(optional; leave empty to keep request model)</span>
								</Label>
								<div className="flex gap-1.5">
									<div className="flex-1">
										<ModelSelector
											provider={targetProvider || undefined}
											value={targetModel}
											onChange={(val: string) => setValue("target_model", val)}
											allowCustomModel
											placeholder="Use incoming model (or pick a model)..."
										/>
									</div>
									{targetModel && (
										<Button
											type="button"
											variant="outline"
											size="sm"
											onClick={() => setValue("target_model", "")}
											className="h-9 w-9 p-0"
											aria-label="Clear target model"
										>
											<X className="h-3.5 w-3.5" />
										</Button>
									)}
								</div>
							</div>

							<ProviderKeySelect
								provider={targetProvider}
								keyId={targetKeyId}
								allKeys={allKeysData}
								onChange={(keyId) => setValue("target_key_id", keyId)}
							/>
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
				Target API Key <span className="text-muted-foreground">(optional; leave unset for default selection)</span>
			</Label>
			<div className="flex gap-1.5">
				<Select value={keyId || "none"} onValueChange={(val) => onChange(val === "none" ? "" : val)}>
					<SelectTrigger className="h-9 flex-1 text-xs">
						<SelectValue placeholder="Automatic / Default Key" />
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