import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { getErrorMessage, useCreateProxyBlockRuleMutation, useUpdateProxyBlockRuleMutation } from "@/lib/store";
import type { ProxyBlockAction, ProxyBlockRule } from "@/lib/types/proxyControl";
import { useEffect, useState } from "react";
import { toast } from "sonner";

interface ProxyBlockRuleSheetProps {
	open: boolean;
	onOpenChange: (open: boolean) => void;
	editingRule?: ProxyBlockRule | null;
	preset?: {
		name?: string;
		target_domain?: string;
		endpoint_path?: string;
		http_method?: string;
		action?: ProxyBlockAction;
	} | null;
}

const ACTION_OPTIONS: { value: ProxyBlockAction; label: string; hint: string }[] = [
	{ value: "block_403", label: "Block (403 Forbidden)", hint: "Return HTTP 403 Permission Denied" },
	{ value: "silent_204", label: "Silent Drop (204 No Content)", hint: "Accept and return empty HTTP 204 immediately" },
	{ value: "silent_200", label: "Silent Drop (200 OK JSON)", hint: "Accept and return HTTP 200 with optional JSON payload" },
	{ value: "refuse_tunnel", label: "Refuse Tunnel (CONNECT 403)", hint: "Reject HTTPS CONNECT tunnel before upstream dial" },
];

const METHOD_OPTIONS = ["", "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "CONNECT"];

export function ProxyBlockRuleSheet({ open, onOpenChange, editingRule, preset }: ProxyBlockRuleSheetProps) {
	const [name, setName] = useState("");
	const [description, setDescription] = useState("");
	const [targetDomain, setTargetDomain] = useState("");
	const [endpointPath, setEndpointPath] = useState("");
	const [httpMethod, setHttpMethod] = useState("");
	const [priority, setPriority] = useState("100");
	const [action, setAction] = useState<ProxyBlockAction>("block_403");
	const [responseBody, setResponseBody] = useState("");
	const [enabled, setEnabled] = useState(true);
	const [formError, setFormError] = useState<string | null>(null);

	const [createRule, { isLoading: creating }] = useCreateProxyBlockRuleMutation();
	const [updateRule, { isLoading: updating }] = useUpdateProxyBlockRuleMutation();
	const isSaving = creating || updating;

	useEffect(() => {
		if (!open) return;
		setFormError(null);
		if (editingRule) {
			setName(editingRule.name);
			setDescription(editingRule.description ?? "");
			setTargetDomain(editingRule.target_domain ?? "");
			setEndpointPath(editingRule.endpoint_path ?? "");
			setHttpMethod(editingRule.http_method ?? "");
			setPriority(String(editingRule.priority ?? 100));
			setAction(editingRule.action ?? "block_403");
			setResponseBody(editingRule.response_body ?? "");
			setEnabled(editingRule.enabled ?? true);
		} else {
			setName(preset?.name ?? "");
			setDescription("");
			setTargetDomain(preset?.target_domain ?? "");
			setEndpointPath(preset?.endpoint_path ?? "");
			setHttpMethod(preset?.http_method ?? "");
			setPriority("100");
			setAction(preset?.action ?? "block_403");
			setResponseBody("");
			setEnabled(true);
		}
	}, [open, editingRule, preset]);

	const handleSubmit = async (e: React.FormEvent) => {
		e.preventDefault();
		setFormError(null);

		const trimmedName = name.trim();
		const trimmedDomain = targetDomain.trim();
		const trimmedPath = endpointPath.trim();
		if (!trimmedName) {
			setFormError("Rule name is required.");
			return;
		}
		if (!trimmedDomain && !trimmedPath) {
			setFormError("Provide at least one of Target Domain or Endpoint Path.");
			return;
		}
		if (trimmedPath.includes("?")) {
			setFormError("Endpoint path must not contain a query string ('?').");
			return;
		}
		const parsedPriority = Number.parseInt(priority, 10);
		if (Number.isNaN(parsedPriority) || parsedPriority < 0) {
			setFormError("Priority must be an integer >= 0.");
			return;
		}

		const payload = {
			name: trimmedName,
			description: description.trim() || undefined,
			enabled,
			priority: parsedPriority,
			target_domain: trimmedDomain,
			endpoint_path: trimmedPath,
			http_method: httpMethod,
			action,
			response_body: responseBody.trim() ? responseBody.trim() : null,
		};

		try {
			if (editingRule) {
				await updateRule({ id: editingRule.id, data: payload }).unwrap();
				toast.success("Block rule updated");
			} else {
				await createRule(payload).unwrap();
				toast.success("Block rule created");
			}
			onOpenChange(false);
		} catch (err) {
			const msg = getErrorMessage(err);
			setFormError(msg);
			toast.error(msg);
		}
	};

	const showResponseBody = action === "block_403" || action === "silent_200";

	return (
		<Sheet open={open} onOpenChange={onOpenChange}>
			<SheetContent className="flex flex-col gap-0 p-6 sm:max-w-lg" data-testid="proxy-block-rule-sheet">
				<SheetHeader>
					<div className="flex flex-col gap-1">
						<SheetTitle>{editingRule ? "Edit Block Rule" : "New Block Rule"}</SheetTitle>
						<SheetDescription>
							Rules match before proxy routing, passthrough forwarding, or CONNECT tunnel dialing.
						</SheetDescription>
					</div>
				</SheetHeader>

				<form onSubmit={handleSubmit} className="mt-2 flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto pr-1">
					{formError && (
						<div className="border-destructive/40 bg-destructive/10 text-destructive rounded-md border px-3 py-2 text-xs">
							{formError}
						</div>
					)}

					<div className="flex items-center justify-between rounded-md border px-3 py-2">
						<div>
							<Label htmlFor="block-rule-enabled" className="text-xs font-medium">
								Rule Enabled
							</Label>
							<p className="text-muted-foreground text-[11px]">Takes effect immediately via hot-reload</p>
						</div>
						<Switch id="block-rule-enabled" checked={enabled} onCheckedChange={setEnabled} />
					</div>

					<div className="space-y-1.5">
						<Label htmlFor="block-rule-name" className="text-xs">
							Name *
						</Label>
						<Input
							id="block-rule-name"
							value={name}
							onChange={(e) => setName(e.target.value)}
							placeholder="e.g. Silence Play Telemetry"
							required
						/>
					</div>

					<div className="space-y-1.5">
						<Label htmlFor="block-rule-domain" className="text-xs">
							Target Domain
						</Label>
						<Input
							id="block-rule-domain"
							value={targetDomain}
							onChange={(e) => setTargetDomain(e.target.value)}
							placeholder="play.googleapis.com or *.googleapis.com (empty = any)"
							className="font-mono text-xs"
						/>
					</div>

					<div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
						<div className="space-y-1.5 sm:col-span-2">
							<Label htmlFor="block-rule-path" className="text-xs">
								Endpoint Path
							</Label>
							<Input
								id="block-rule-path"
								value={endpointPath}
								onChange={(e) => setEndpointPath(e.target.value)}
								placeholder="/v1internal:* or /log (empty = any)"
								className="font-mono text-xs"
							/>
						</div>
						<div className="space-y-1.5">
							<Label htmlFor="block-rule-method" className="text-xs">
								HTTP Method
							</Label>
							<Select value={httpMethod || "ANY"} onValueChange={(v) => setHttpMethod(v === "ANY" ? "" : v)}>
								<SelectTrigger id="block-rule-method" className="font-mono text-xs">
									<SelectValue />
								</SelectTrigger>
								<SelectContent>
									{METHOD_OPTIONS.map((m) => (
										<SelectItem key={m || "ANY"} value={m || "ANY"} className="font-mono text-xs">
											{m || "Any Method"}
										</SelectItem>
									))}
								</SelectContent>
							</Select>
						</div>
					</div>

					<div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
						<div className="space-y-1.5 sm:col-span-2">
							<Label htmlFor="block-rule-action" className="text-xs">
								Block Action *
							</Label>
							<Select value={action} onValueChange={(v) => setAction(v as ProxyBlockAction)}>
								<SelectTrigger id="block-rule-action" className="text-xs">
									<SelectValue />
								</SelectTrigger>
								<SelectContent>
									{ACTION_OPTIONS.map((opt) => (
										<SelectItem key={opt.value} value={opt.value} className="text-xs">
											{opt.label}
										</SelectItem>
									))}
								</SelectContent>
							</Select>
							<p className="text-muted-foreground text-[11px]">
								{ACTION_OPTIONS.find((opt) => opt.value === action)?.hint}
							</p>
						</div>
						<div className="space-y-1.5">
							<Label htmlFor="block-rule-priority" className="text-xs">
								Priority
							</Label>
							<Input
								id="block-rule-priority"
								type="number"
								min={0}
								value={priority}
								onChange={(e) => setPriority(e.target.value)}
								className="font-mono text-xs"
							/>
						</div>
					</div>

					{showResponseBody && (
						<div className="space-y-1.5">
							<Label htmlFor="block-rule-body" className="text-xs">
								Custom Response Body (Optional JSON)
							</Label>
							<Textarea
								id="block-rule-body"
								value={responseBody}
								onChange={(e) => setResponseBody(e.target.value)}
								placeholder={action === "silent_200" ? "{}" : '{"error":{"code":403,"message":"blocked by proxy block rule"}}'}
								rows={3}
								className="font-mono text-xs"
							/>
						</div>
					)}

					<div className="space-y-1.5">
						<Label htmlFor="block-rule-description" className="text-xs">
							Description (Optional)
						</Label>
						<Textarea
							id="block-rule-description"
							value={description}
							onChange={(e) => setDescription(e.target.value)}
							placeholder="Notes on why this endpoint or domain is blocked..."
							rows={2}
							className="text-xs"
						/>
					</div>

					<SheetFooter className="mt-auto flex-row justify-end gap-2 px-0 pt-2 pb-0">
						<Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={isSaving}>
							Cancel
						</Button>
						<Button type="submit" disabled={isSaving} data-testid="proxy-block-rule-save-btn">
							{isSaving ? "Saving..." : editingRule ? "Save Changes" : "Create Block Rule"}
						</Button>
					</SheetFooter>
				</form>
			</SheetContent>
		</Sheet>
	);
}
