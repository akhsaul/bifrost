/**
 * Proxy Rule Dialog (Sheet)
 * Create/Edit form for Antigravity proxy rules with visual CEL Rule Builder
 */

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ModelSelector } from "@/components/ui/modelSelector";
import { ProviderSelector } from "@/components/ui/providerSelector";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { getErrorMessage } from "@/lib/store";
import { useGetAllKeysQuery } from "@/lib/store/apis/providersApi";
import { useCreateProxyRuleMutation, useUpdateProxyRuleMutation } from "@/lib/store/apis/proxyRulesApi";
import { CreateProxyRuleRequest, ProxyRule, UpdateProxyRuleRequest } from "@/lib/types/proxyRules";
import { isValidRuleGroupType, normalizeRoutingRuleGroupQuery } from "@/lib/utils/routingRuleGroupQuery";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import { Code2, Sparkles, X } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useState } from "react";
import { useForm } from "react-hook-form";
import { RuleGroupType } from "react-querybuilder";
import { toast } from "sonner";

interface ProxyRuleDialogProps {
	open: boolean;
	onOpenChange: (open: boolean) => void;
	editingRule?: ProxyRule | null;
	onSuccess?: () => void;
}

interface ProxyRuleFormData {
	name: string;
	description: string;
	enabled: boolean;
	priority: number;
	cel_expression: string;
	target_provider: string;
	target_model: string;
	target_key_id: string;
}

const DEFAULT_FORM_DATA: ProxyRuleFormData = {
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
	<Suspense fallback={<div className="text-sm text-muted-foreground py-2">Loading CEL builder...</div>}>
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
		label: 'Header x-agent',
		query: {
			combinator: "and",
			rules: [{ field: "headers", operator: "=", value: "x-agent:research" }],
		} as RuleGroupType,
		expr: 'headers["x-agent"] == "research"',
	},
];

export function ProxyRuleSheet({ open, onOpenChange, editingRule, onSuccess }: ProxyRuleDialogProps) {
	const { data: allKeysData = [] } = useGetAllKeysQuery();
	const [createProxyRule, { isLoading: isCreating }] = useCreateProxyRuleMutation();
	const [updateProxyRule, { isLoading: isUpdating }] = useUpdateProxyRuleMutation();

	const [query, setQuery] = useState<RuleGroupType>(defaultQuery);
	const [conditionMode, setConditionMode] = useState<ConditionMode>("builder");
	const [builderKey, setBuilderKey] = useState(0);
	const [celError, setCelError] = useState<string | null>(null);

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

	const isEditing = !!editingRule;
	const isLoading = isCreating || isUpdating;
	const canCreate = useRbac(RbacResource.RoutingRules, RbacOperation.Create);
	const canUpdate = useRbac(RbacResource.RoutingRules, RbacOperation.Update);
	const hasRequiredAccess = isEditing ? canUpdate : canCreate;

	const enabled = watch("enabled");
	const targetProvider = watch("target_provider");
	const targetModel = watch("target_model");
	const targetKeyId = watch("target_key_id");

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
		setQuery(preset.query);
		setValue("cel_expression", preset.expr);
		setBuilderKey((prev) => prev + 1);
		setCelError(null);
	};

	const onSubmit = async (data: ProxyRuleFormData) => {
		setCelError(null);

		const celExpression = data.cel_expression?.trim();
		if (!celExpression) {
			toast.error("CEL expression cannot be empty");
			return;
		}

		if (!data.target_provider?.trim()) {
			toast.error("Target provider is required");
			return;
		}

		try {
			if (isEditing && editingRule) {
				const updateReq: UpdateProxyRuleRequest = {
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
				await updateProxyRule({ id: editingRule.id, data: updateReq }).unwrap();
				toast.success("Proxy rule updated successfully");
			} else {
				const createReq: CreateProxyRuleRequest = {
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
							? "Update Antigravity proxy rule parameters and redirection target"
							: "Create a CEL-based proxy rule to redirect Antigravity chat requests to another model or provider"}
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
							<Textarea
								id="description"
								placeholder="Describe what this proxy rule does..."
								rows={2}
								{...register("description")}
							/>
						</div>

						{/* Enabled Switch */}
						<div className="flex items-center justify-between rounded-lg border p-4">
							<div className="space-y-0.5">
								<Label htmlFor="enabled">Enable Rule</Label>
								<p className="text-muted-foreground text-sm">
									When active, incoming requests on <code>/v1internal:streamGenerateContent</code> matching this rule will be proxied
								</p>
							</div>
							<Switch
								id="enabled"
								checked={enabled}
								onCheckedChange={(checked) => setValue("enabled", checked)}
							/>
						</div>

						{/* Priority */}
						<div className="space-y-3">
							<Label htmlFor="priority">Priority</Label>
							<Input
								id="priority"
								type="number"
								placeholder="0"
								{...register("priority", { valueAsNumber: true })}
							/>
							<p className="text-muted-foreground text-xs">
								Lower numbers are evaluated first (e.g. 0 before 10). The first matching rule intercepts the request.
							</p>
						</div>

						<Separator />

						{/* CEL Rule Builder */}
						<div className="space-y-3">
							<div className="flex items-center justify-between">
								<div>
									<Label className="flex items-center gap-1.5 font-semibold">
										<Code2 className="h-4 w-4 text-primary" />
										Rule Conditions (CEL)
									</Label>
									<p className="text-muted-foreground text-xs mt-0.5">
										Build visual conditions or write raw CEL expressions evaluated against incoming Antigravity requests.
									</p>
								</div>
							</div>

							{/* Presets */}
							<div className="flex flex-wrap items-center gap-1.5 pt-1">
								<span className="text-[11px] text-muted-foreground font-medium">Quick presets:</span>
								{PRESET_CHIPS.map((chip, idx) => (
									<button
										key={idx}
										type="button"
										className="inline-flex items-center text-[11px] bg-background border px-2 py-1 rounded hover:bg-muted text-muted-foreground transition-colors"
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
						<div className="space-y-4 rounded-lg border p-4 bg-muted/10">
							<div className="flex items-center gap-2">
								<Sparkles className="h-4 w-4 text-primary" />
								<div>
									<h4 className="text-sm font-semibold">Target Destination</h4>
									<p className="text-muted-foreground text-xs">
										Specify which provider and model handles intercepted requests.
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
									placeholder="Select target provider..."
									className="!h-9 !min-h-9"
									noPortal
								/>
							</div>

							<div className="space-y-1.5">
								<Label className="text-xs">Target Model</Label>
								<ModelSelector
									provider={targetProvider || undefined}
									value={targetModel}
									onChange={(val: string) => setValue("target_model", val)}
									allowCustomModel
									placeholder="e.g., gpt-5-nano"
								/>
							</div>

							{/* API Key Selection */}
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
	const availableKeys = provider
		? allKeys.filter((k) => k.provider === provider).map((k) => ({ id: k.key_id, name: k.name }))
		: [];

	return (
		<div className="space-y-1.5">
			<Label className="text-xs">
				Target API Key <span className="text-muted-foreground">(optional; leave unset for default selection)</span>
			</Label>
			<div className="flex gap-1.5">
				<Select value={keyId || "none"} onValueChange={(val) => onChange(val === "none" ? "" : val)}>
					<SelectTrigger className="h-9 text-xs flex-1">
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
