import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { getErrorMessage, useGetProxySettingsQuery, useUpdateProxySettingsMutation } from "@/lib/store";
import { Info, Loader2, ShieldAlert } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { toast } from "sonner";

export function validateRetentionDays(raw: string): { valid: boolean; value?: number; error?: string } {
	const trimmed = raw.trim();
	if (!trimmed) {
		return { valid: false, error: "Retention days is required and must be an integer >= 1." };
	}
	if (!/^-?\d+$/.test(trimmed)) {
		return { valid: false, error: "Must be a valid whole number (integer >= 1)." };
	}
	const parsed = Number.parseInt(trimmed, 10);
	if (!Number.isSafeInteger(parsed) || parsed < 1) {
		return { valid: false, error: "Must be at least 1 day." };
	}
	return { valid: true, value: parsed };
}

export function computeProxySettingsFormState(
	proxyLogDaysInput: string,
	streamGenerateDaysInput: string,
	initialValues: { proxy_log_retention_days: number; proxy_stream_generate_retention_days: number },
) {
	const proxyLogValidation = validateRetentionDays(proxyLogDaysInput);
	const streamGenValidation = validateRetentionDays(streamGenerateDaysInput);
	const hasValidationErrors = !proxyLogValidation.valid || !streamGenValidation.valid;
	const isDirty =
		hasValidationErrors
			? proxyLogDaysInput.trim() !== String(initialValues.proxy_log_retention_days) ||
				streamGenerateDaysInput.trim() !== String(initialValues.proxy_stream_generate_retention_days)
			: proxyLogValidation.value !== initialValues.proxy_log_retention_days ||
				streamGenValidation.value !== initialValues.proxy_stream_generate_retention_days;
	return { proxyLogValidation, streamGenValidation, hasValidationErrors, isDirty };
}

export default function ProxySettingsPage() {
	const { data, isLoading, error } = useGetProxySettingsQuery();
	const [updateProxySettings, { isLoading: isSaving }] = useUpdateProxySettingsMutation();

	const [proxyLogDaysInput, setProxyLogDaysInput] = useState("30");
	const [streamGenerateDaysInput, setStreamGenerateDaysInput] = useState("30");
	const [initialValues, setInitialValues] = useState({
		proxy_log_retention_days: 30,
		proxy_stream_generate_retention_days: 30,
	});

	useEffect(() => {
		if (data) {
			const nextProxyDays = data.proxy_log_retention_days ?? 30;
			const nextStreamDays = data.proxy_stream_generate_retention_days ?? 30;
			setInitialValues({
				proxy_log_retention_days: nextProxyDays,
				proxy_stream_generate_retention_days: nextStreamDays,
			});
			setProxyLogDaysInput(String(nextProxyDays));
			setStreamGenerateDaysInput(String(nextStreamDays));
		}
	}, [data]);

	const { proxyLogValidation, streamGenValidation, hasValidationErrors, isDirty } = useMemo(
		() => computeProxySettingsFormState(proxyLogDaysInput, streamGenerateDaysInput, initialValues),
		[proxyLogDaysInput, streamGenerateDaysInput, initialValues],
	);

	const handleSave = async () => {
		if (!proxyLogValidation.valid || !streamGenValidation.valid) {
			return;
		}
		try {
			const updated = await updateProxySettings({
				proxy_log_retention_days: proxyLogValidation.value!,
				proxy_stream_generate_retention_days: streamGenValidation.value!,
			}).unwrap();
			const savedProxyDays = updated.proxy_log_retention_days ?? proxyLogValidation.value!;
			const savedStreamDays = updated.proxy_stream_generate_retention_days ?? streamGenValidation.value!;
			setInitialValues({
				proxy_log_retention_days: savedProxyDays,
				proxy_stream_generate_retention_days: savedStreamDays,
			});
			setProxyLogDaysInput(String(savedProxyDays));
			setStreamGenerateDaysInput(String(savedStreamDays));
			toast.success("Proxy retention settings updated.");
		} catch (err) {
			toast.error(getErrorMessage(err));
		}
	};

	return (
		<div className="mx-auto flex w-full max-w-4xl flex-col gap-6 p-6">
			<div className="flex flex-wrap items-center justify-between gap-4">
				<div>
					<h1 className="text-lg font-semibold tracking-tight">Proxy Settings</h1>
					<p className="text-muted-foreground text-sm">
						Configure automatic retention policies for Antigravity proxy logs. Cleanup runs continuously on a fixed day-based schedule.
					</p>
				</div>
				<Button
					type="button"
					data-testid="save-proxy-settings-btn"
					onClick={handleSave}
					disabled={isLoading || isSaving || hasValidationErrors || !isDirty}
				>
					{isSaving ? (
						<>
							<Loader2 className="mr-2 h-4 w-4 animate-spin" />
							Saving...
						</>
					) : (
						"Save Changes"
					)}
				</Button>
			</div>

			{Boolean(error) && (
				<Alert variant="destructive">
					<ShieldAlert className="h-4 w-4" />
					<AlertDescription>{getErrorMessage(error)}</AlertDescription>
				</Alert>
			)}

			<Alert>
				<Info className="h-4 w-4" />
				<AlertDescription>
					Proxy log retention cleanup is always active (minimum 1 day) and cannot be disabled. Standard LLM logs retain their own schedule
					under Workspace Logging Settings.
				</AlertDescription>
			</Alert>

			<Card>
				<CardHeader>
					<CardTitle className="text-base">Proxy Log Retention</CardTitle>
					<CardDescription>
						Set separate retention windows for high-volume <code className="text-xs">streamGenerate</code> endpoints and all other
						Antigravity proxy traffic.
					</CardDescription>
				</CardHeader>
				<CardContent className="space-y-4">
					<div className="flex flex-col justify-between gap-3 rounded-sm border p-4 sm:flex-row sm:items-start">
						<div className="space-y-1">
							<Label htmlFor="proxy-log-retention-days" className="text-sm font-medium">
								Proxy Log Retention Days (Non-streamGenerate)
							</Label>
							<p className="text-muted-foreground text-sm">
								Number of days to retain Antigravity proxy logs for all endpoints except{" "}
								<code className="text-xs">streamGenerate</code> (default: 30 days, minimum: 1).
							</p>
							{!proxyLogValidation.valid && (
								<p className="text-destructive text-xs font-medium" role="alert" data-testid="proxy-log-retention-error">
									{proxyLogValidation.error}
								</p>
							)}
						</div>
						<div className="flex items-center gap-2">
							<Input
								id="proxy-log-retention-days"
								data-testid="proxy-log-retention-days-input"
								type="text"
								inputMode="numeric"
								aria-invalid={!proxyLogValidation.valid}
								value={proxyLogDaysInput}
								onChange={(e) => setProxyLogDaysInput(e.target.value)}
								disabled={isLoading || isSaving}
								className="w-28 font-mono"
							/>
							<span className="text-muted-foreground text-sm">days</span>
						</div>
					</div>

					<div className="flex flex-col justify-between gap-3 rounded-sm border p-4 sm:flex-row sm:items-start">
						<div className="space-y-1">
							<Label htmlFor="proxy-stream-generate-retention-days" className="text-sm font-medium">
								Stream Generate Log Retention Days
							</Label>
							<p className="text-muted-foreground text-sm">
								Number of days to retain Antigravity proxy logs for <code className="text-xs">streamGenerate</code> endpoints
								(default: 30 days, minimum: 1).
							</p>
							{!streamGenValidation.valid && (
								<p className="text-destructive text-xs font-medium" role="alert" data-testid="proxy-stream-retention-error">
									{streamGenValidation.error}
								</p>
							)}
						</div>
						<div className="flex items-center gap-2">
							<Input
								id="proxy-stream-generate-retention-days"
								data-testid="proxy-stream-generate-retention-days-input"
								type="text"
								inputMode="numeric"
								aria-invalid={!streamGenValidation.valid}
								value={streamGenerateDaysInput}
								onChange={(e) => setStreamGenerateDaysInput(e.target.value)}
								disabled={isLoading || isSaving}
								className="w-28 font-mono"
							/>
							<span className="text-muted-foreground text-sm">days</span>
						</div>
					</div>
				</CardContent>
			</Card>
		</div>
	);
}
