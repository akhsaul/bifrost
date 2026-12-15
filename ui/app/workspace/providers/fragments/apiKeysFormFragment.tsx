import { ModelAccessSelector } from "@/components/modelAccess";
import { Button } from "@/components/ui/button";
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "@/components/ui/accordion";
import { FormControl, FormDescription, FormField, FormItem, FormLabel, FormMessage } from "@/components/ui/form";
import {
	DefaultAnthropicWorkloadIdentityConfig,
	DefaultVertexAWSWorkloadIdentityConfig,
	OAuthSigningAlgorithms,
	KnownProvider,
	ServiceTier,
} from "@/lib/types/config";
import { PROVIDER_SERVICE_TIERS } from "@/lib/constants/config";
import { identitySourceType } from "@/lib/types/schemas";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { SecretVarInput } from "@/components/ui/secretVarInput";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { TagInput } from "@/components/ui/tagInput";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";
import {
	useLazyGetAntigravityAuthUrlQuery,
	useExchangeAntigravityAuthCodeMutation,
	useStartClineDeviceFlowMutation,
	usePollClineDeviceAuthMutation,
	type ClineDeviceChallenge,
	useLazyGetCodexAuthUrlQuery,
	useExchangeCodexAuthCodeMutation,
	useStartZedLoginFlowMutation,
	usePollZedLoginAuthMutation,
	type ZedLoginChallenge,
	useStartCodeBuddyOAuthStateMutation,
	usePollCodeBuddyOAuthTokenMutation,
	type CodeBuddyOAuthChallenge,
	useStartTraycerDeviceFlowMutation,
	usePollTraycerDeviceAuthMutation,
	type TraycerDeviceChallenge,
	useStartKiroOAuthFlowMutation,
	usePollKiroOAuthFlowMutation,
	useExchangeKiroOAuthCodeMutation,
	type KiroOAuthChallenge,
} from "@/lib/store/apis/providersApi";
import {
	hasAntigravityOAuthRefresh,
	hasClineApiToken,
	hasClineOAuthRefresh,
	hasCodeBuddyAccessToken,
	hasCodeBuddyOAuthRefresh,
	hasCodexAccessToken,
	hasCodexOAuthRefresh,
	hasCopilotApiToken,
	hasKiroAccessToken,
	hasKiroOAuthRefresh,
	hasTraycerAccessToken,
	hasTraycerOAuthRefresh,
	hasZedCredentials,
	isRedacted,
} from "@/lib/utils/validation";
import { getErrorMessage } from "@/lib/store/apis/baseApi";
import { CheckCircle2, Info, Loader2, RefreshCw, Copy, Check, ExternalLink } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Control, UseFormReturn } from "react-hook-form";
import { toast } from "sonner";
import { Trans, useTranslation } from "react-i18next";
import { DeploymentsTable } from "./deploymentsTable";
import { GithubCopilotSignIn } from "./githubCopilotSignIn";

// Vertex authentication methods offered by the key form. The backend picks the mode from which
// fields are set; this discriminator only drives the tabs and validation.
type VertexAuthType = "service_account" | "service_account_json" | "api_key" | "aws_workload_identity";

// Select value for "no key-level service tier"; Radix Select reserves the empty string.
const NO_SERVICE_TIER = "__none__";

const BATCH_SUPPORTED_PROVIDERS = ["openai", "bedrock", "anthropic", "gemini", "azure", "vertex", "wafer"];

interface Props {
	control: Control<any>;
	providerName: string;
	// For custom providers, the underlying base provider type (e.g. "bedrock").
	// Drives which credential UI renders; falls back to providerName for native providers.
	baseProviderType?: string;
	form: UseFormReturn<any>;
}

// Batch API form field for all providers
function BatchAPIFormField({ control }: { control: Control<any>; form: UseFormReturn<any> }) {
	const { t } = useTranslation("models");
	return (
		<FormField
			control={control}
			name={`key.use_for_batch_api`}
			render={({ field }) => (
				<FormItem className="flex flex-row items-center justify-between rounded-sm border p-2">
					<div className="space-y-1.5">
						<FormLabel>{t("providers.keys.useForBatch")}</FormLabel>
						<FormDescription>{t("providers.keys.useForBatchHelp")}</FormDescription>
					</div>
					<FormControl>
						<Switch checked={field.value ?? false} onCheckedChange={field.onChange} />
					</FormControl>
				</FormItem>
			)}
		/>
	);
}

// Service tier field, shown only for providers that take a key tier, with that provider's values.
function ServiceTierFormField({ control, tiers }: { control: Control<any>; tiers: ServiceTier[] }) {
	const { t } = useTranslation("models");
	if (tiers.length === 0) {
		return null;
	}
	return (
		<FormField
			control={control}
			name={`key.service_tier`}
			render={({ field }) => (
				<FormItem>
					<FormLabel>{t("providers.keys.serviceTier")}</FormLabel>
					<FormDescription>{t("providers.keys.serviceTierHelp")}</FormDescription>
					<Select
						value={field.value ?? NO_SERVICE_TIER}
						// null, not undefined: the key update API keeps a field the payload omits.
						onValueChange={(v) => field.onChange(v === NO_SERVICE_TIER ? null : (v as ServiceTier))}
					>
						<FormControl>
							<SelectTrigger className="w-[260px]" data-testid="apikey-service-tier-select">
								<SelectValue />
							</SelectTrigger>
						</FormControl>
						<SelectContent>
							<SelectItem value={NO_SERVICE_TIER}>{t("providers.keys.serviceTierNotSet")}</SelectItem>
							{tiers.map((tier) => (
								<SelectItem key={tier} value={tier} data-testid={`apikey-service-tier-option-${tier}`}>
									{tier}
								</SelectItem>
							))}
						</SelectContent>
					</Select>
					<FormMessage />
				</FormItem>
			)}
		/>
	);
}

// AWS endpoint services Bifrost dials for Bedrock. `name` is the config field, `placeholder` the
// DNS name shape for that service - S3 differs from the rest, so each is spelled out.
const BEDROCK_VPC_ENDPOINT_SERVICES = [
	{
		name: "runtime",
		label: "Runtime", // i18n-ignore
		description: "Serves all inference.", // i18n-ignore
		placeholder: "vpce-0abc123-x1y2z3.bedrock-runtime.us-east-1.vpce.amazonaws.com",
	},
	{
		name: "control_plane",
		label: "Control Plane", // i18n-ignore
		description: "Serves model listing and batch jobs.", // i18n-ignore
		placeholder: "vpce-0abc123-x1y2z3.bedrock.us-east-1.vpce.amazonaws.com",
	},
	{
		name: "mantle",
		label: "Mantle", // i18n-ignore
		description: "Serves mantle-routed models.", // i18n-ignore
		placeholder: "vpce-0abc123-x1y2z3.bedrock-mantle.us-east-1.vpce.amazonaws.com",
	},
	{
		name: "agent_runtime",
		label: "Agent Runtime", // i18n-ignore
		description: "Serves rerank.", // i18n-ignore
		placeholder: "vpce-0abc123-x1y2z3.bedrock-agent-runtime.us-east-1.vpce.amazonaws.com",
	},
	{
		name: "s3",
		label: "S3", // i18n-ignore
		description: "Serves batch file I/O. Requires the bucket-prefixed endpoint name. A Gateway endpoint needs no value here.", // i18n-ignore
		placeholder: "bucket.vpce-0abc123-x1y2z3.s3.us-east-1.vpce.amazonaws.com",
	},
] as const;

// The one runtime host SageMaker endpoints are invoked on; an interface VPC endpoint, FIPS or
// dual-stack host can replace it.
const SAGEMAKER_VPC_ENDPOINT_SERVICES = [
	{
		name: "runtime",
		label: "Runtime", // i18n-ignore
		description: "Serves all endpoint invocations.", // i18n-ignore
		placeholder: "vpce-0abc123-x1y2z3.runtime.sagemaker.us-east-1.vpce.amazonaws.com",
	},
] as const;

// VPC endpoint host overrides for AWS PrivateLink. Collapsed by default: most deployments reach
// Bedrock over the public regional endpoints and never set these.
function VPCEndpointsFormField({
	control,
	configKey,
	services,
}: {
	control: Control<any>;
	configKey: string;
	services: ReadonlyArray<(typeof BEDROCK_VPC_ENDPOINT_SERVICES)[number] | (typeof SAGEMAKER_VPC_ENDPOINT_SERVICES)[number]>;
}) {
	const { t } = useTranslation("models");
	return (
		<Accordion type="single" collapsible className="w-full">
			<AccordionItem value="vpc-endpoints" className="rounded-sm border px-2 last:border-b">
				<AccordionTrigger className="py-2 hover:no-underline" data-testid="bedrock-vpc-endpoints-trigger">
					<span className="block space-y-1.5 pr-2">
						<span className="block text-sm leading-none font-medium">{t("providers.keys.vpcEndpointsOptional")}</span>
						<span className="text-muted-foreground block text-sm font-normal">{t("providers.keys.vpcEndpointsHelp")}</span>
					</span>
				</AccordionTrigger>
				<AccordionContent className="space-y-4 pt-2 pb-3">
					{services.map((service) => (
						<FormField
							key={service.name}
							control={control}
							name={`${configKey}.endpoints.${service.name}`}
							render={({ field }) => (
								<FormItem>
									<FormLabel>{t(`providers.keys.vpc.${service.name}.label`)}</FormLabel>
									<FormDescription>{t(`providers.keys.vpc.${service.name}.description`)}</FormDescription>
									<FormControl>
										<SecretVarInput
											data-testid={`apikey-bedrock-endpoint-${service.name}-input`}
											placeholder={service.placeholder}
											{...field}
										/>
									</FormControl>
									<FormMessage />
								</FormItem>
							)}
						/>
					))}
				</AccordionContent>
			</AccordionItem>
		</Accordion>
	);
}

export function ApiKeyFormFragment({ control, providerName, baseProviderType, form }: Props) {
	const { t } = useTranslation("models");
	// Credential UI keys off the base provider type for custom providers; the
	// model list, deployments table, and API calls still use the real providerName.
	const effectiveProvider = baseProviderType ?? providerName;
	const serviceTiers = PROVIDER_SERVICE_TIERS[effectiveProvider as KnownProvider] ?? [];
	const isBedrock = effectiveProvider === "bedrock";
	const isBedrockMantle = effectiveProvider === "bedrock_mantle";
	const isSageMaker = effectiveProvider === "sagemaker";
	const isCloudflare = effectiveProvider === "cloudflare";
	const isOpenAICompatible = effectiveProvider === "openai";
	const isVertex = effectiveProvider === "vertex";
	const isAzure = effectiveProvider === "azure";
	const isReplicate = effectiveProvider === "replicate";
	const isVLLM = effectiveProvider === "vllm";
	const isOllama = effectiveProvider === "ollama";
	const isSGL = effectiveProvider === "sgl";
	const isDeepseek = effectiveProvider === "deepseek";
	const isFireworks = effectiveProvider === "fireworks";
	const isAntigravity = effectiveProvider === "antigravity";
	const isDatabricks = effectiveProvider === "databricks";
	const isGithubCopilot = effectiveProvider === "github-copilot";
	const isCline = effectiveProvider === "cline";
	const isCodeBuddy = effectiveProvider === "codebuddy";
	const isCodex = effectiveProvider === "codex";
	const isZed = effectiveProvider === "zed";
	const isModal = effectiveProvider === "modal";
	const isTraycer = effectiveProvider === "traycer";
	const isKiro = effectiveProvider === "kiro";
	const isGeminiWeb = effectiveProvider === "gemini-web";
	// Reactive, so the App-credential labels stay truthful. Once a Copilot token is present
	// those fields genuinely are optional, and a static "(Required)" would contradict the
	// section note telling the operator they can leave them blank.
	const copilotAppSuffix = hasCopilotApiToken(form.watch("key.value")) ? "(Optional)" : "(Required)";
	// Reactive, so the OAuth labels stay truthful. Once a static Cline key is present
	// the refresh token genuinely is optional, and vice versa.
	const clineOAuthSuffix = hasClineApiToken(form.watch("key.value")) ? "(Optional)" : "(Required)";
	const clineKeySuffix = hasClineOAuthRefresh(form.watch("key.cline_key_config.refresh_token")) ? "(Optional)" : "";
	const codebuddyOAuthSuffix = hasCodeBuddyAccessToken(form.watch("key.value")) ? "(Optional)" : "(Required)";
	const codebuddyKeySuffix = hasCodeBuddyOAuthRefresh(form.watch("key.codebuddy_key_config.refresh_token")) ? "(Optional)" : "";
	const codexOAuthSuffix = hasCodexAccessToken(form.watch("key.value")) ? "(Optional)" : "(Required)";
	const codexKeySuffix = hasCodexOAuthRefresh(form.watch("key.codex_key_config.refresh_token")) ? "(Optional)" : "";
	const traycerOAuthSuffix = hasTraycerAccessToken(form.watch("key.value")) ? "(Optional)" : "(Required)";
	const traycerKeySuffix = hasTraycerOAuthRefresh(form.watch("key.traycer_key_config.refresh_token")) ? "(Optional)" : "";
	const kiroOAuthSuffix = hasKiroAccessToken(form.watch("key.value")) ? "(Optional)" : "(Required)";
	const kiroKeySuffix = hasKiroOAuthRefresh(form.watch("key.kiro_key_config.refresh_token")) ? "(Optional)" : "";
	// anthropic, and every custom provider built on the anthropic base, may federate its credential
	// through anthropic_key_config.workload_identity instead of carrying a static API key.
	const isAnthropic = effectiveProvider === "anthropic";
	const isKeylessProvider = isOllama || isSGL;
	const supportsBatchAPI = BATCH_SUPPORTED_PROVIDERS.includes(effectiveProvider);

	// Auth type state for Azure: 'api_key', 'entra_id', or 'default_credential'
	const [azureAuthType, setAzureAuthType] = useState<"api_key" | "entra_id" | "default_credential">("api_key");

	// Auth type state for Bedrock: 'iam_role', 'explicit', or 'api_key'
	const [bedrockAuthType, setBedrockAuthType] = useState<"iam_role" | "explicit" | "api_key">("iam_role");

	// Auth type state for Bedrock Mantle: 'iam_role', 'explicit', or 'api_key'
	const [bedrockMantleAuthType, setBedrockMantleAuthType] = useState<"iam_role" | "explicit" | "api_key">("iam_role");

	// Auth type state for Databricks: 'pat' (personal access token) or 'oauth_m2m' (service principal)
	const [databricksAuthType, setDatabricksAuthType] = useState<"pat" | "oauth_m2m">("pat");

	// Auth type state for openai-based keys: a static API key, or an OAuth-minted bearer
	const [openaiAuthType, setOpenaiAuthType] = useState<"api_key" | "oauth">("api_key");
	const oauthGrantType = form.watch("key.oauth_key_config.grant_type") ?? "client_credentials";

	// Auth type state for anthropic-based keys: a static API key, or Workload Identity Federation
	const [anthropicAuthType, setAnthropicAuthType] = useState<"api_key" | "workload_identity">("api_key");
	const anthropicTokenSource = form.watch("key.anthropic_key_config.workload_identity.identity_source.type") ?? "file";

	// Auth type state for Vertex: 'service_account' (ADC), 'service_account_json', 'api_key', or
	// 'aws_workload_identity' (GCP Workload Identity Federation from the workload's AWS identity)
	const [vertexAuthType, setVertexAuthType] = useState<VertexAuthType>("service_account");

	// Auth type state for Antigravity: 'oauth' or 'manual'
	const [antigravityAuthType, setAntigravityAuthType] = useState<"oauth" | "manual">("oauth");
	// Auth type state for SageMaker: 'iam_role' (default AWS credential chain), 'explicit', or 'api_key' (pre-minted token)
	const [sageMakerAuthType, setSageMakerAuthType] = useState<"iam_role" | "explicit" | "api_key">("iam_role");
	// Auth type state for Cline: 'oauth' or 'manual'
	const [clineAuthType, setClineAuthType] = useState<"oauth" | "manual">("oauth");
	// Auth type state for CodeBuddy: 'oauth' or 'manual'
	const [codebuddyAuthType, setCodebuddyAuthType] = useState<"oauth" | "manual">("oauth");
	// Auth type state for Codex: 'oauth' or 'manual'
	const [codexAuthType, setCodexAuthType] = useState<"oauth" | "manual">("oauth");
	// Auth type state for Zed: 'oauth' or 'manual'
	const [zedAuthType, setZedAuthType] = useState<"oauth" | "manual">("oauth");
	// Auth type state for Traycer: 'oauth' or 'manual'
	const [traycerAuthType, setTraycerAuthType] = useState<"oauth" | "manual">("oauth");

	// Auth type state for Kiro: 'oauth' or 'manual'
	const [kiroAuthType, setKiroAuthType] = useState<"oauth" | "manual">("oauth");
	// Pinned OAuth redirect: Google Antigravity OAuth client is registered with
	// https://antigravity.google/oauth-callback, so auth-url generation and code
	// exchange must use this URI.
	const ANTIGRAVITY_REDIRECT_URI = "https://antigravity.google/oauth-callback";
	const [manualCode, setManualCode] = useState("");
	const [manualRedirectUri, setManualRedirectUri] = useState<string>("https://antigravity.google/oauth-callback");
	const [antigravityCodeVerifier, setAntigravityCodeVerifier] = useState<string>("");
	const [antigravityOAuthState, setAntigravityOAuthState] = useState<string>("");
	const [hasCopiedLink, setHasCopiedLink] = useState(false);
	const [isCopyingUrl, setIsCopyingUrl] = useState(false);
	const [authError, setAuthError] = useState<string | null>(null);
	// True once the operator clicks Authenticate: reveals the waiting box
	// (disabled popup placeholder + copy link + paste box), Cline-style.
	const [antigravityAuthStarted, setAntigravityAuthStarted] = useState(false);
	const [getAuthUrl, { isLoading: isFetchingUrl }] = useLazyGetAntigravityAuthUrlQuery();
	const [exchangeCode, { isLoading: isExchanging }] = useExchangeAntigravityAuthCodeMutation();

	// Cline OAuth (WorkOS device flow) state. WorkOS sends no approval callback,
	// so the UI polls the poll endpoint every second until the flow resolves.
	const [startClineDeviceFlow, { isLoading: isStartingClineFlow }] = useStartClineDeviceFlowMutation();
	const [pollClineDeviceAuth] = usePollClineDeviceAuthMutation();
	const [clineChallenge, setClineChallenge] = useState<ClineDeviceChallenge | null>(null);
	const [clinePolling, setClinePolling] = useState(false);
	const [clineError, setClineError] = useState<string | null>(null);
	const [clineExpiresLeft, setClineExpiresLeft] = useState(0);
	const [clineCopied, setClineCopied] = useState<"url" | "code" | null>(null);
	const clinePollTimer = useRef<ReturnType<typeof setInterval> | null>(null);
	const clinePollActive = useRef(false);

	// Zed browser login state. The backend holds an ephemeral loopback
	// listener; the UI opens the signin tab, offers copy-URL, and polls every
	// second until the redirect lands. Remote Bifrosts cannot receive the
	// loopback redirect, so manual paste stays available below.
	const [startZedLoginFlow, { isLoading: isStartingZedFlow }] = useStartZedLoginFlowMutation();
	const [pollZedLoginAuth] = usePollZedLoginAuthMutation();
	const [zedChallenge, setZedChallenge] = useState<ZedLoginChallenge | null>(null);
	const [zedPolling, setZedPolling] = useState(false);
	const [zedError, setZedError] = useState<string | null>(null);
	const [zedExpiresLeft, setZedExpiresLeft] = useState(0);
	const [zedCopied, setZedCopied] = useState(false);
	const zedPollTimer = useRef<ReturnType<typeof setInterval> | null>(null);
	const zedPollActive = useRef(false);

	// CodeBuddy OAuth CLI flow state. Bifrost requests state + authUrl, operator approves in browser,
	// and the UI polls the poll endpoint every 2 seconds until the token is minted.
	const [startCodeBuddyOAuthState, { isLoading: isStartingCodeBuddyFlow }] = useStartCodeBuddyOAuthStateMutation();
	const [pollCodeBuddyOAuthToken] = usePollCodeBuddyOAuthTokenMutation();
	const [codebuddyChallenge, setCodebuddyChallenge] = useState<CodeBuddyOAuthChallenge | null>(null);
	const [codebuddyPolling, setCodebuddyPolling] = useState(false);
	const [codebuddyError, setCodebuddyError] = useState<string | null>(null);
	const [codebuddyExpiresLeft, setCodebuddyExpiresLeft] = useState(0);
	const [codebuddyCopied, setCodebuddyCopied] = useState(false);
	const codebuddyPollTimer = useRef<ReturnType<typeof setInterval> | null>(null);
	const codebuddyPollActive = useRef(false);

	// Traycer OAuth device flow state. Bifrost requests device code + verification URL,
	// user approves in browser, and UI polls until the token is minted.
	const [startTraycerDeviceFlow, { isLoading: isStartingTraycerFlow }] = useStartTraycerDeviceFlowMutation();
	const [pollTraycerDeviceAuth] = usePollTraycerDeviceAuthMutation();
	const [traycerChallenge, setTraycerChallenge] = useState<TraycerDeviceChallenge | null>(null);
	const [traycerPolling, setTraycerPolling] = useState(false);
	const [traycerError, setTraycerError] = useState<string | null>(null);
	const [traycerExpiresLeft, setTraycerExpiresLeft] = useState(0);
	const [traycerCopied, setTraycerCopied] = useState<"url" | "code" | null>(null);
	const traycerPollTimer = useRef<ReturnType<typeof setInterval> | null>(null);
	const traycerPollActive = useRef(false);

	// Kiro OAuth (PKCE) state. Supports both local loopback auto-callback polling
	// and manual redirect-URL paste exchange for remote deployments.
	const [startKiroOAuthFlow, { isLoading: isStartingKiroFlow }] = useStartKiroOAuthFlowMutation();
	const [pollKiroOAuthFlow] = usePollKiroOAuthFlowMutation();
	const [exchangeKiroOAuthCode, { isLoading: isExchangingKiroCode }] = useExchangeKiroOAuthCodeMutation();
	const [kiroChallenge, setKiroChallenge] = useState<KiroOAuthChallenge | null>(null);
	const [kiroPolling, setKiroPolling] = useState(false);
	const [kiroError, setKiroError] = useState<string | null>(null);
	const [kiroExpiresLeft, setKiroExpiresLeft] = useState(0);
	const [kiroCopied, setKiroCopied] = useState(false);
	const [kiroCallbackUrl, setKiroCallbackUrl] = useState("");
	const kiroPollTimer = useRef<ReturnType<typeof setInterval> | null>(null);
	const kiroPollActive = useRef(false);

	// Codex OAuth (PKCE browser-login) state. The backend only mints the
	// authorize URL + PKCE verifier — every OpenAI call runs in the
	// operator's browser (auth.openai.com is Cloudflare-gated for
	// datacenters), and the operator pastes the localhost redirect (or bare
	// code) back for Bifrost to exchange server-side. Manual paste stays
	// available below for refresh tokens obtained elsewhere.
	const [getCodexAuthUrl, { isLoading: isFetchingCodexUrl }] = useLazyGetCodexAuthUrlQuery();
	const [exchangeCodexCode, { isLoading: isExchangingCodex }] = useExchangeCodexAuthCodeMutation();
	const [codexOAuthStarted, setCodexOAuthStarted] = useState(false);
	const [codexAuthError, setCodexAuthError] = useState<string | null>(null);
	const [codexManualCode, setCodexManualCode] = useState("");
	const [codexVerifier, setCodexVerifier] = useState("");
	const [codexOAuthState, setCodexOAuthState] = useState("");
	const [hasCopiedCodexLink, setHasCopiedCodexLink] = useState(false);
	const [isCopyingCodexUrl, setIsCopyingCodexUrl] = useState(false);

	// Detect Antigravity auth type
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isSageMaker) {
			const accessKey = form.getValues("key.sagemaker_key_config.access_key");
			const secretKey = form.getValues("key.sagemaker_key_config.secret_key");
			const apiKey = form.getValues("key.value");
			const hasExplicitCreds = (accessKey?.value && accessKey.value.length > 0) || (secretKey?.value && secretKey.value.length > 0);
			const hasApiKey = apiKey?.value && apiKey.value.length > 0;
			let detected: "iam_role" | "explicit" | "api_key" = "iam_role";
			if (hasExplicitCreds) {
				detected = "explicit";
			} else if (hasApiKey) {
				detected = "api_key";
			}
			setSageMakerAuthType(detected);
			form.setValue("key.sagemaker_key_config._auth_type", detected);
		}
		if (isAntigravity) {
			const authType = form.getValues("key.antigravity_key_config._auth_type");
			if (authType) {
				setAntigravityAuthType(authType);
			} else {
				const hasManualCreds = Boolean(
					form.getValues("key.antigravity_key_config.client_id")?.value ||
					form.getValues("key.antigravity_key_config.client_secret")?.value,
				);
				if (hasManualCreds) {
					setAntigravityAuthType("manual");
					form.setValue("key.antigravity_key_config._auth_type", "manual");
				} else {
					setAntigravityAuthType("oauth");
					form.setValue("key.antigravity_key_config._auth_type", "oauth");
				}
			}
		}
	}, [isSageMaker, isAntigravity, form, form.formState.defaultValues]);

	// Detect Cline auth type
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isCline) {
			const authType = form.getValues("key.cline_key_config._auth_type");
			if (authType) {
				setClineAuthType(authType);
			} else {
				const hasManualCreds = Boolean(form.getValues("key.value")?.value || form.getValues("key.cline_key_config.client_id")?.value);
				if (hasManualCreds) {
					setClineAuthType("manual");
					form.setValue("key.cline_key_config._auth_type", "manual");
				} else {
					setClineAuthType("oauth");
					form.setValue("key.cline_key_config._auth_type", "oauth");
				}
			}
		}
	}, [isCline, form, form.formState.defaultValues]);

	// Detect CodeBuddy auth type
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isCodeBuddy) {
			const authType = form.getValues("key.codebuddy_key_config._auth_type");
			if (authType) {
				setCodebuddyAuthType(authType);
			} else {
				const hasManualCreds = Boolean(form.getValues("key.value")?.value || form.getValues("key.codebuddy_key_config.user_id")?.value);
				if (hasManualCreds) {
					setCodebuddyAuthType("manual");
					form.setValue("key.codebuddy_key_config._auth_type", "manual");
				} else {
					setCodebuddyAuthType("oauth");
					form.setValue("key.codebuddy_key_config._auth_type", "oauth");
				}
			}
		}
	}, [isCodeBuddy, form, form.formState.defaultValues]);

	// Detect Codex auth type
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isCodex) {
			const authType = form.getValues("key.codex_key_config._auth_type");
			if (authType) {
				setCodexAuthType(authType);
			} else {
				const hasManualCreds = Boolean(
					form.getValues("key.codex_key_config.client_id")?.value || form.getValues("key.codex_key_config.account_id")?.value,
				);
				if (hasManualCreds) {
					setCodexAuthType("manual");
					form.setValue("key.codex_key_config._auth_type", "manual");
				} else {
					setCodexAuthType("oauth");
					form.setValue("key.codex_key_config._auth_type", "oauth");
				}
			}
		}
	}, [isCodex, form, form.formState.defaultValues]);

	// Detect Zed auth type
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isZed) {
			const authType = form.getValues("key.zed_key_config._auth_type");
			if (authType) {
				setZedAuthType(authType);
			} else {
				const hasManualCreds = Boolean(
					form.getValues("key.zed_key_config.system_id")?.value || form.getValues("key.zed_key_config.organization_id")?.value,
				);
				if (hasManualCreds) {
					setZedAuthType("manual");
					form.setValue("key.zed_key_config._auth_type", "manual");
				} else {
					setZedAuthType("oauth");
					form.setValue("key.zed_key_config._auth_type", "oauth");
				}
			}
		}
	}, [isZed, form, form.formState.defaultValues]);

	// Detect Traycer auth type
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isTraycer) {
			const authType = form.getValues("key.traycer_key_config._auth_type");
			if (authType) {
				setTraycerAuthType(authType);
			} else {
				const hasManualCreds = Boolean(form.getValues("key.value") || form.getValues("key.traycer_key_config.access_token")?.value);
				const hasOAuth = Boolean(form.getValues("key.traycer_key_config.refresh_token")?.value);
				if (hasManualCreds && !hasOAuth) {
					setTraycerAuthType("manual");
					form.setValue("key.traycer_key_config._auth_type", "manual");
				} else {
					setTraycerAuthType("oauth");
					form.setValue("key.traycer_key_config._auth_type", "oauth");
				}
			}
		}
	}, [isTraycer, form, form.formState.defaultValues]);

	// Detect Kiro auth type
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isKiro) {
			const authType = form.getValues("key.kiro_key_config._auth_type");
			if (authType) {
				setKiroAuthType(authType);
			} else {
				const hasManualCreds = Boolean(form.getValues("key.value") || form.getValues("key.kiro_key_config.access_token")?.value);
				const hasOAuth = Boolean(form.getValues("key.kiro_key_config.refresh_token")?.value);
				if (hasManualCreds && !hasOAuth) {
					setKiroAuthType("manual");
					form.setValue("key.kiro_key_config._auth_type", "manual");
				} else {
					setKiroAuthType("oauth");
					form.setValue("key.kiro_key_config._auth_type", "oauth");
				}
			}
		}
	}, [isKiro, form, form.formState.defaultValues]);

	// Pre-populate gemini_web_key_config.cookies from legacy key.value when editing older Gemini Web keys
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isGeminiWeb) {
			const existingCookies = form.getValues("key.gemini_web_key_config.cookies");
			const legacyValue = form.getValues("key.value");
			if (!existingCookies?.value && !existingCookies?.ref && (legacyValue?.value || legacyValue?.ref)) {
				form.setValue("key.gemini_web_key_config.cookies", legacyValue, { shouldDirty: false });
			}
		}
	}, [isGeminiWeb, form, form.formState.defaultValues]);

	const handleGoogleLogin = async () => {
		setAuthError(null);
		setAntigravityAuthStarted(true);
		setIsCopyingUrl(true);
		try {
			const res = await getAuthUrl({ redirect_uri: ANTIGRAVITY_REDIRECT_URI }).unwrap();
			if (!res.auth_url) throw new Error("No authorization URL returned");

			if (res.code_verifier) {
				setAntigravityCodeVerifier(res.code_verifier);
				try {
					sessionStorage.setItem("antigravity_code_verifier", res.code_verifier);
				} catch {}
			}
			if (res.state) {
				setAntigravityOAuthState(res.state);
				try {
					sessionStorage.setItem("antigravity_oauth_state", res.state);
				} catch {}
			}

			await navigator.clipboard.writeText(res.auth_url);
			setManualRedirectUri(ANTIGRAVITY_REDIRECT_URI);
			setHasCopiedLink(true);
			setTimeout(() => setHasCopiedLink(false), 2500);
			toast.success("Google OAuth URL copied to clipboard! Open it in your local browser, then paste the redirect URL below.");
		} catch (err: unknown) {
			setAuthError(getErrorMessage(err));
			toast.error("Failed to generate Google OAuth URL");
		} finally {
			setIsCopyingUrl(false);
		}
	};

	const handleCopyGoogleLoginUrl = async () => {
		setAuthError(null);
		setIsCopyingUrl(true);
		try {
			const res = await getAuthUrl({ redirect_uri: ANTIGRAVITY_REDIRECT_URI }).unwrap();
			if (!res.auth_url) throw new Error("No authorization URL returned");

			if (res.code_verifier) {
				setAntigravityCodeVerifier(res.code_verifier);
				try {
					sessionStorage.setItem("antigravity_code_verifier", res.code_verifier);
				} catch {}
			}
			if (res.state) {
				setAntigravityOAuthState(res.state);
				try {
					sessionStorage.setItem("antigravity_oauth_state", res.state);
				} catch {}
			}

			await navigator.clipboard.writeText(res.auth_url);
			setManualRedirectUri(ANTIGRAVITY_REDIRECT_URI);
			setHasCopiedLink(true);
			setTimeout(() => setHasCopiedLink(false), 2500);
			toast.success("Google OAuth URL copied to clipboard! Open it in your local browser, then paste the redirect URL below.");
		} catch (err: unknown) {
			setAuthError(getErrorMessage(err));
			toast.error("Failed to copy Google OAuth URL");
		} finally {
			setIsCopyingUrl(false);
		}
	};

	const completeExchange = async (code: string, redirectUri?: string, stateParam?: string) => {
		setAuthError(null);
		try {
			const uri = redirectUri || ANTIGRAVITY_REDIRECT_URI;
			let verifier = antigravityCodeVerifier;
			if (!verifier && typeof window !== "undefined") {
				try {
					verifier = sessionStorage.getItem("antigravity_code_verifier") || "";
				} catch {}
			}
			let stateVal = stateParam || antigravityOAuthState;
			if (!stateVal && typeof window !== "undefined") {
				try {
					stateVal = sessionStorage.getItem("antigravity_oauth_state") || "";
				} catch {}
			}

			const res = await exchangeCode({
				code: code.trim(),
				redirect_uri: uri,
				code_verifier: verifier || undefined,
				state: stateVal || undefined,
			}).unwrap();

			form.setValue("key.antigravity_key_config.refresh_token", { value: res.refresh_token, ref: "" }, { shouldDirty: true });
			if (res.project_id) {
				form.setValue("key.antigravity_key_config.project_id", { value: res.project_id, ref: "" }, { shouldDirty: true });
			}
			form.setValue("key.value", { value: "", ref: "" }, { shouldDirty: true });
			const currentName = form.getValues("key.name");
			if (!currentName || currentName === "google-antigravity-auth" || currentName.startsWith("oauth-antigravity-")) {
				const keyName = res.email ? `oauth-antigravity-${res.email}` : "oauth-antigravity-account";
				form.setValue("key.name", keyName, { shouldDirty: true });
			}
			form.clearErrors("key.value");
			await form.trigger();
			toast.success(res.email ? `Connected as ${res.email}!` : "Antigravity Google OAuth connected successfully!");
			setManualCode("");
			setAntigravityAuthStarted(false);
			setAntigravityCodeVerifier("");
			setAntigravityOAuthState("");
			if (typeof window !== "undefined") {
				try {
					sessionStorage.removeItem("antigravity_code_verifier");
					sessionStorage.removeItem("antigravity_oauth_state");
				} catch {}
			}
		} catch (err: unknown) {
			setAuthError(getErrorMessage(err));
		}
	};

	const handleCodexLogin = async () => {
		setCodexAuthError(null);
		setCodexOAuthStarted(true);
		setIsCopyingCodexUrl(true);
		try {
			const clientId = form.getValues("key.codex_key_config.client_id")?.value?.trim() || undefined;
			const res = await getCodexAuthUrl(clientId ? { client_id: clientId } : undefined).unwrap();
			if (!res.auth_url) throw new Error("No authorization URL returned");

			if (res.code_verifier) {
				setCodexVerifier(res.code_verifier);
				try {
					sessionStorage.setItem("codex_code_verifier", res.code_verifier);
				} catch {}
			}
			if (res.state) {
				setCodexOAuthState(res.state);
				try {
					sessionStorage.setItem("codex_oauth_state", res.state);
				} catch {}
			}

			await navigator.clipboard.writeText(res.auth_url);
			setHasCopiedCodexLink(true);
			setTimeout(() => setHasCopiedCodexLink(false), 2500);
			window.open(res.auth_url, "_blank", "noopener,noreferrer");
			toast.success("Codex OAuth URL copied to clipboard! Approve in your browser, then paste the localhost redirect below.");
		} catch (err: unknown) {
			setCodexAuthError(getErrorMessage(err));
			toast.error("Failed to generate Codex OAuth URL");
		} finally {
			setIsCopyingCodexUrl(false);
		}
	};

	const handleCopyCodexLoginUrl = async () => {
		setCodexAuthError(null);
		setIsCopyingCodexUrl(true);
		try {
			const clientId = form.getValues("key.codex_key_config.client_id")?.value?.trim() || undefined;
			const res = await getCodexAuthUrl(clientId ? { client_id: clientId } : undefined).unwrap();
			if (!res.auth_url) throw new Error("No authorization URL returned");

			if (res.code_verifier) {
				setCodexVerifier(res.code_verifier);
				try {
					sessionStorage.setItem("codex_code_verifier", res.code_verifier);
				} catch {}
			}
			if (res.state) {
				setCodexOAuthState(res.state);
				try {
					sessionStorage.setItem("codex_oauth_state", res.state);
				} catch {}
			}

			await navigator.clipboard.writeText(res.auth_url);
			setHasCopiedCodexLink(true);
			setTimeout(() => setHasCopiedCodexLink(false), 2500);
			toast.success("Codex OAuth URL copied to clipboard! Approve in your browser, then paste the localhost redirect below.");
		} catch (err: unknown) {
			setCodexAuthError(getErrorMessage(err));
			toast.error("Failed to copy Codex OAuth URL");
		} finally {
			setIsCopyingCodexUrl(false);
		}
	};

	const completeCodexExchange = async (code: string, stateParam?: string) => {
		setCodexAuthError(null);
		try {
			let verifier = codexVerifier;
			if (!verifier && typeof window !== "undefined") {
				try {
					verifier = sessionStorage.getItem("codex_code_verifier") || "";
				} catch {}
			}
			let stateVal = stateParam || codexOAuthState;
			if (!stateVal && typeof window !== "undefined") {
				try {
					stateVal = sessionStorage.getItem("codex_oauth_state") || "";
				} catch {}
			}

			const clientId = form.getValues("key.codex_key_config.client_id")?.value?.trim() || undefined;
			const res = await exchangeCodexCode({
				code: code.trim(),
				code_verifier: verifier || undefined,
				state: stateVal || undefined,
				client_id: clientId,
			}).unwrap();

			form.setValue("key.codex_key_config.refresh_token", { value: res.refresh_token, ref: "" }, { shouldDirty: true });
			if (res.access_token) {
				form.setValue("key.codex_key_config.access_token", { value: res.access_token, ref: "" }, { shouldDirty: true });
			}
			if (res.account_id) {
				form.setValue("key.codex_key_config.account_id", { value: res.account_id, ref: "" }, { shouldDirty: true });
			}
			form.setValue("key.value", { value: "", ref: "" }, { shouldDirty: true });
			const currentName = form.getValues("key.name");
			if (!currentName || currentName === "codex-auth" || currentName.startsWith("oauth-codex-")) {
				const keyName = res.email ? `oauth-codex-${res.email}` : "oauth-codex-account";
				form.setValue("key.name", keyName, { shouldDirty: true });
			}
			form.clearErrors("key.value");
			await form.trigger();
			toast.success(res.email ? `Connected as ${res.email}!` : "Codex OAuth connected successfully!");
			setCodexManualCode("");
			setCodexOAuthStarted(false);
			setCodexVerifier("");
			setCodexOAuthState("");
			if (typeof window !== "undefined") {
				try {
					sessionStorage.removeItem("codex_code_verifier");
					sessionStorage.removeItem("codex_oauth_state");
				} catch {}
			}
		} catch (err: unknown) {
			setCodexAuthError(getErrorMessage(err));
		}
	};

	const stopClinePolling = () => {
		clinePollActive.current = false;
		setClinePolling(false);
		if (clinePollTimer.current) {
			clearInterval(clinePollTimer.current);
			clinePollTimer.current = null;
		}
	};

	// Stop polling if the form unmounts mid-flow.
	useEffect(() => {
		return () => {
			clinePollActive.current = false;
			if (clinePollTimer.current) clearInterval(clinePollTimer.current);
			zedPollActive.current = false;
			if (zedPollTimer.current) clearInterval(zedPollTimer.current);
			codebuddyPollActive.current = false;
			if (codebuddyPollTimer.current) clearInterval(codebuddyPollTimer.current);
			traycerPollActive.current = false;
			if (traycerPollTimer.current) clearInterval(traycerPollTimer.current);
			kiroPollActive.current = false;
			if (kiroPollTimer.current) clearInterval(kiroPollTimer.current);
		};
	}, []);

	const handleClineConnect = async () => {
		setClineError(null);
		stopClinePolling();
		try {
			const clientId = form.getValues("key.cline_key_config.client_id")?.value?.trim() || undefined;
			const challenge = await startClineDeviceFlow(clientId ? { client_id: clientId } : {}).unwrap();
			if (!challenge?.device_code || !challenge?.verification_uri_complete) {
				throw new Error("No device challenge returned");
			}
			setClineChallenge(challenge);
			setClineExpiresLeft(challenge.expires_in || 300);
			// A new tab is opened automatically; popup blockers may stop it, in
			// which case the operator uses the Open tab / Copy URL buttons below.
			window.open(challenge.verification_uri_complete, "_blank", "noopener,noreferrer");
			clinePollActive.current = true;
			setClinePolling(true);
			clinePollTimer.current = setInterval(() => {
				void pollClineOnce(challenge.device_code);
			}, 1000);
		} catch (err: any) {
			setClineError(err?.data?.error || err?.message || "Failed to start Cline device flow");
		}
	};

	const pollClineOnce = async (deviceCode: string) => {
		if (!clinePollActive.current) return;
		try {
			const res = await pollClineDeviceAuth({ device_code: deviceCode }).unwrap();
			if (!clinePollActive.current) return;
			if (res.status === "success" && res.refresh_token) {
				stopClinePolling();
				form.setValue("key.cline_key_config.refresh_token", { value: res.refresh_token, ref: "" }, { shouldDirty: true });
				const currentName = form.getValues("key.name");
				if (!currentName || currentName.startsWith("oauth-cline-")) {
					form.setValue("key.name", res.email ? `oauth-cline-${res.email}` : "oauth-cline-account", {
						shouldDirty: true,
						shouldValidate: true,
					});
				}
				setClineChallenge(null);
				toast.success(res.email ? `Cline connected as ${res.email}!` : "Cline OAuth connected successfully!");
			} else if (res.status === "expired" || res.status === "denied" || res.status === "error") {
				stopClinePolling();
				setClineError(res.message || `Device flow ${res.status}. Start over to get a new code.`);
			}
			// "pending" (and slow_down notes) keep the 1s cadence going.
			setClineExpiresLeft((s) => {
				if (s <= 1) {
					stopClinePolling();
					setClineError("The device code expired. Start over to get a new one.");
					return 0;
				}
				return s - 1;
			});
		} catch (err: any) {
			// A single failed poll (network blip, 5xx) must not kill the flow;
			// the next tick retries. Only expired/denied stop it, via the body above.
			if (!clinePollActive.current) return;
		}
	};

	const stopZedPolling = () => {
		zedPollActive.current = false;
		setZedPolling(false);
		if (zedPollTimer.current) {
			clearInterval(zedPollTimer.current);
			zedPollTimer.current = null;
		}
	};

	const handleZedConnect = async () => {
		setZedError(null);
		stopZedPolling();
		try {
			const systemId = form.getValues("key.zed_key_config.system_id")?.value?.trim() || undefined;
			const challenge = await startZedLoginFlow(systemId ? { system_id: systemId } : {}).unwrap();
			if (!challenge?.session_id || !challenge?.login_url) {
				throw new Error("No login challenge returned");
			}
			setZedChallenge(challenge);
			setZedExpiresLeft(challenge.expires_in || 300);
			// A new tab is opened automatically; popup blockers may stop it, in
			// which case the operator uses the Open tab / Copy URL buttons below.
			window.open(challenge.login_url, "_blank", "noopener,noreferrer");
			zedPollActive.current = true;
			setZedPolling(true);
			zedPollTimer.current = setInterval(() => {
				void pollZedOnce(challenge.session_id);
			}, 1000);
		} catch (err: any) {
			setZedError(err?.data?.error || err?.message || "Failed to start Zed login flow");
		}
	};

	const pollZedOnce = async (sessionId: string) => {
		if (!zedPollActive.current) return;
		try {
			const res = await pollZedLoginAuth({ session_id: sessionId }).unwrap();
			if (!zedPollActive.current) return;
			if (res.status === "success" && res.user_id && res.access_token) {
				stopZedPolling();
				form.setValue("key.zed_key_config.user_id", { value: res.user_id, ref: "" }, { shouldDirty: true, shouldValidate: true });
				form.setValue("key.zed_key_config.access_token", { value: res.access_token, ref: "" }, { shouldDirty: true, shouldValidate: true });
				// The poll already verified the login against /client/users/me,
				// so organization_id is known-good: prefill it so the key is
				// saveable as-is (the backend would resolve the same value at
				// request time, this just makes the credential explicit).
				if (res.organization_id) {
					form.setValue(
						"key.zed_key_config.organization_id",
						{ value: res.organization_id, ref: "" },
						{ shouldDirty: true, shouldValidate: true },
					);
				}
				// Key name uses the human username from /client/users/me, not
				// the numeric user_id used for the wire auth header.
				const displayName = res.username?.trim() || res.user_id;
				const currentName = form.getValues("key.name");
				if (!currentName || currentName.startsWith("oauth-zed-") || currentName.startsWith("zed-")) {
					form.setValue("key.name", `oauth-zed-${displayName}`, {
						shouldDirty: true,
						shouldValidate: true,
					});
				}
				setZedChallenge(null);
				toast.success(res.username ? `Zed connected as ${res.username}!` : "Zed connected successfully!");
			} else if (res.status === "expired" || res.status === "error") {
				stopZedPolling();
				setZedError(res.message || `Login flow ${res.status}. Start over to get a new link.`);
			}
			// "pending" keeps the 1s cadence going.
			setZedExpiresLeft((s) => {
				if (s <= 1) {
					stopZedPolling();
					setZedError("The login link expired. Start over to get a new one.");
					return 0;
				}
				return s - 1;
			});
		} catch (err: any) {
			// Expiry is terminal: surface it instead of spinning until the
			// local countdown runs out.
			if (err?.status === 410) {
				stopZedPolling();
				setZedError(err?.data?.error?.message || "The login link expired. Start over to get a new one.");
				return;
			}
			// A single failed poll (network blip, 5xx) must not kill the flow;
			// the next tick retries.
			if (!zedPollActive.current) return;
		}
	};

	const handleZedCopy = async () => {
		if (!zedChallenge) return;
		try {
			await navigator.clipboard.writeText(zedChallenge.login_url);
			setZedCopied(true);
			setTimeout(() => setZedCopied(false), 2500);
		} catch {
			toast.error("Failed to copy to clipboard");
		}
	};

	const handleClineCopy = async (kind: "url" | "code") => {
		if (!clineChallenge) return;
		try {
			await navigator.clipboard.writeText(kind === "url" ? clineChallenge.verification_uri_complete : clineChallenge.user_code);
			setClineCopied(kind);
			setTimeout(() => setClineCopied(null), 2500);
		} catch {
			toast.error("Failed to copy to clipboard");
		}
	};

	const stopCodeBuddyPolling = () => {
		codebuddyPollActive.current = false;
		setCodebuddyPolling(false);
		if (codebuddyPollTimer.current) {
			clearInterval(codebuddyPollTimer.current);
			codebuddyPollTimer.current = null;
		}
	};

	const handleCodeBuddyConnect = async () => {
		setCodebuddyError(null);
		stopCodeBuddyPolling();
		try {
			const challenge = await startCodeBuddyOAuthState().unwrap();
			if (!challenge?.state || !challenge?.auth_url) {
				throw new Error("No OAuth challenge returned");
			}
			setCodebuddyChallenge(challenge);
			setCodebuddyExpiresLeft(300);
			window.open(challenge.auth_url, "_blank", "noopener,noreferrer");
			codebuddyPollActive.current = true;
			setCodebuddyPolling(true);
			codebuddyPollTimer.current = setInterval(() => {
				void pollCodeBuddyOnce(challenge.state);
			}, 2000);
		} catch (err: any) {
			setCodebuddyError(err?.data?.error || err?.message || "Failed to start CodeBuddy OAuth flow");
		}
	};

	const pollCodeBuddyOnce = async (state: string) => {
		if (!codebuddyPollActive.current) return;
		try {
			const res = await pollCodeBuddyOAuthToken({ state }).unwrap();
			if (!codebuddyPollActive.current) return;
			if (res.status === "success" && res.refresh_token) {
				stopCodeBuddyPolling();
				form.setValue(
					"key.codebuddy_key_config.refresh_token",
					{ value: res.refresh_token, ref: "" },
					{ shouldDirty: true, shouldValidate: true },
				);
				if (res.access_token) {
					form.setValue("key.codebuddy_key_config.access_token", { value: res.access_token, ref: "" }, { shouldDirty: true });
				}
				if (res.user_id) {
					form.setValue("key.codebuddy_key_config.user_id", { value: res.user_id, ref: "" }, { shouldDirty: true });
				}
				if (res.email) {
					form.setValue("key.codebuddy_key_config.email", { value: res.email, ref: "" }, { shouldDirty: true });
				}
				form.setValue("key.value", { value: "", ref: "" }, { shouldDirty: true });
				const currentName = form.getValues("key.name");
				if (!currentName || currentName.startsWith("oauth-codebuddy-") || currentName.startsWith("codebuddy-")) {
					const displayName = res.email?.trim() || res.user_id || "account";
					form.setValue("key.name", `oauth-codebuddy-${displayName}`, {
						shouldDirty: true,
						shouldValidate: true,
					});
				}
				form.clearErrors("key.value");
				await form.trigger();
				setCodebuddyChallenge(null);
				toast.success(res.email ? `CodeBuddy connected as ${res.email}!` : "CodeBuddy OAuth connected successfully!");
			}
			setCodebuddyExpiresLeft((s) => {
				if (s <= 2) {
					stopCodeBuddyPolling();
					setCodebuddyError("The authorization request expired. Start over to get a new one.");
					return 0;
				}
				return s - 2;
			});
		} catch (err: any) {
			if (!codebuddyPollActive.current) return;
		}
	};

	const stopTraycerPolling = () => {
		traycerPollActive.current = false;
		setTraycerPolling(false);
		if (traycerPollTimer.current) {
			clearInterval(traycerPollTimer.current);
			traycerPollTimer.current = null;
		}
	};

	const handleTraycerConnect = async () => {
		setTraycerError(null);
		stopTraycerPolling();
		try {
			const challenge = await startTraycerDeviceFlow().unwrap();
			if (!challenge?.device_code || !challenge?.verification_uri_complete) {
				throw new Error("No device challenge returned");
			}
			setTraycerChallenge(challenge);
			setTraycerExpiresLeft(challenge.expires_in || 900);
			window.open(challenge.verification_uri_complete, "_blank", "noopener,noreferrer");
			traycerPollActive.current = true;
			setTraycerPolling(true);
			traycerPollTimer.current = setInterval(
				() => {
					void pollTraycerOnce(challenge.device_code);
				},
				(challenge.interval || 5) * 1000,
			);
		} catch (err: any) {
			setTraycerError(err?.data?.error || err?.message || "Failed to start Traycer device flow");
		}
	};

	const pollTraycerOnce = async (deviceCode: string) => {
		if (!traycerPollActive.current) return;
		try {
			const res = await pollTraycerDeviceAuth({ device_code: deviceCode }).unwrap();
			if (!traycerPollActive.current) return;
			const accessToken = res.access_token || (res as any).token;
			const refreshToken = res.refresh_token || (res as any).refreshToken;
			const email = res.email || (res as any).user?.email;
			const userId = res.user_id || (res as any).user?.id;

			if (res.status === "success" && (refreshToken || accessToken)) {
				stopTraycerPolling();
				if (refreshToken) {
					form.setValue(
						"key.traycer_key_config.refresh_token",
						{ value: refreshToken, ref: "" },
						{ shouldDirty: true, shouldValidate: true },
					);
				}
				if (accessToken) {
					form.setValue("key.traycer_key_config.access_token", { value: accessToken, ref: "" }, { shouldDirty: true });
					form.setValue("key.value", { value: accessToken, ref: "" }, { shouldDirty: true });
				}
				if (userId) {
					form.setValue("key.traycer_key_config.user_id", userId, { shouldDirty: true });
				}
				if (email) {
					form.setValue("key.traycer_key_config.email", email, { shouldDirty: true });
				}
				const currentName = form.getValues("key.name");
				if (!currentName || currentName.startsWith("oauth-traycer-") || currentName.startsWith("traycer-")) {
					const displayName = email?.trim() || userId || "account";
					form.setValue("key.name", `oauth-traycer-${displayName}`, {
						shouldDirty: true,
						shouldValidate: true,
					});
				}
				form.clearErrors("key.value");
				await form.trigger();
				setTraycerChallenge(null);
				toast.success(email ? `Traycer connected as ${email}!` : "Traycer OAuth connected successfully!");
			} else if (res.status === "expired" || res.status === "denied" || res.status === "error") {
				stopTraycerPolling();
				setTraycerError(res.message || `Device flow ${res.status}. Start over to get a new code.`);
			}
			setTraycerExpiresLeft((s) => {
				if (s <= 5) {
					stopTraycerPolling();
					setTraycerError("The device code expired. Start over to get a new one.");
					return 0;
				}
				return s - 5;
			});
		} catch (err: any) {
			if (!traycerPollActive.current) return;
		}
	};

	const handleTraycerCopy = async (kind: "url" | "code") => {
		if (!traycerChallenge) return;
		try {
			await navigator.clipboard.writeText(kind === "url" ? traycerChallenge.verification_uri_complete : traycerChallenge.user_code);
			setTraycerCopied(kind);
			setTimeout(() => setTraycerCopied(null), 2500);
		} catch {
			toast.error("Failed to copy to clipboard");
		}
	};

	const stopKiroPolling = () => {
		kiroPollActive.current = false;
		setKiroPolling(false);
		if (kiroPollTimer.current) {
			clearInterval(kiroPollTimer.current);
			kiroPollTimer.current = null;
		}
	};

	const applyKiroCredentials = async (res: {
		refresh_token?: string;
		access_token?: string;
		profile_arn?: string;
		user_id?: string;
		email?: string;
	}) => {
		if (res.refresh_token) {
			form.setValue(
				"key.kiro_key_config.refresh_token",
				{ value: res.refresh_token, ref: "" },
				{ shouldDirty: true, shouldValidate: true },
			);
		}
		if (res.access_token) {
			form.setValue("key.kiro_key_config.access_token", { value: res.access_token, ref: "" }, { shouldDirty: true });
			form.setValue("key.value", { value: res.access_token, ref: "" }, { shouldDirty: true });
		}
		if (res.profile_arn) {
			form.setValue("key.kiro_key_config.profile_arn", res.profile_arn, { shouldDirty: true });
		}
		if (res.user_id) {
			form.setValue("key.kiro_key_config.user_id", res.user_id, { shouldDirty: true });
		}
		if (res.email) {
			form.setValue("key.kiro_key_config.email", res.email, { shouldDirty: true });
		}
		const currentName = form.getValues("key.name");
		if (!currentName || currentName.startsWith("oauth-kiro-") || currentName.startsWith("kiro-")) {
			const displayName = res.email?.trim() || res.user_id || "account";
			form.setValue("key.name", `oauth-kiro-${displayName}`, {
				shouldDirty: true,
				shouldValidate: true,
			});
		}
		form.clearErrors("key.value");
		await form.trigger();
		setKiroChallenge(null);
		setKiroCallbackUrl("");
		toast.success(res.email ? `Kiro connected as ${res.email}!` : "Kiro OAuth connected successfully!");
	};

	const handleKiroConnect = async () => {
		setKiroError(null);
		setKiroCallbackUrl("");
		stopKiroPolling();
		try {
			const challenge = await startKiroOAuthFlow({ key_name: form.getValues("key.name") || undefined }).unwrap();
			if (!challenge?.state || !challenge?.auth_url) {
				throw new Error("No OAuth challenge returned");
			}
			setKiroChallenge(challenge);
			setKiroExpiresLeft(challenge.expires_in || 600);
			window.open(challenge.auth_url, "_blank", "noopener,noreferrer");
			kiroPollActive.current = true;
			setKiroPolling(true);
			kiroPollTimer.current = setInterval(() => {
				void pollKiroOnce(challenge.state);
			}, 2000);
		} catch (err: any) {
			setKiroError(err?.data?.error || err?.message || "Failed to start Kiro OAuth flow");
		}
	};

	const pollKiroOnce = async (state: string) => {
		if (!kiroPollActive.current) return;
		try {
			const res = await pollKiroOAuthFlow({ state, key_name: form.getValues("key.name") || undefined }).unwrap();
			if (!kiroPollActive.current) return;

			if (res.status === "success" && (res.refresh_token || res.access_token)) {
				stopKiroPolling();
				await applyKiroCredentials(res);
			} else if (res.status === "expired" || res.status === "denied" || res.status === "error") {
				stopKiroPolling();
				setKiroError(res.message || `OAuth flow ${res.status}. Start over to try again.`);
			}
			setKiroExpiresLeft((s) => {
				if (s <= 2) {
					stopKiroPolling();
					setKiroError("The OAuth session expired. Start over to get a new sign-in link.");
					return 0;
				}
				return s - 2;
			});
		} catch {
			if (!kiroPollActive.current) return;
		}
	};

	const handleKiroExchange = async () => {
		if (!kiroChallenge || !kiroCallbackUrl.trim()) return;
		setKiroError(null);
		try {
			const res = await exchangeKiroOAuthCode({
				state: kiroChallenge.state,
				callback_url: kiroCallbackUrl.trim(),
				redirect_uri: kiroChallenge.redirect_uri,
				key_name: form.getValues("key.name") || undefined,
			}).unwrap();
			if (res.status === "success" && (res.refresh_token || res.access_token)) {
				stopKiroPolling();
				await applyKiroCredentials(res);
			} else {
				setKiroError(res.message || "Failed to exchange authorization code");
			}
		} catch (err: any) {
			setKiroError(err?.data?.error || err?.message || "Failed to exchange authorization code");
		}
	};

	const handleKiroCopyUrl = async () => {
		if (!kiroChallenge) return;
		try {
			await navigator.clipboard.writeText(kiroChallenge.auth_url);
			setKiroCopied(true);
			setTimeout(() => setKiroCopied(false), 2500);
		} catch {
			toast.error("Failed to copy to clipboard");
		}
	};
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isAzure) {
			const clientId = form.getValues("key.azure_key_config.client_id");
			const clientSecret = form.getValues("key.azure_key_config.client_secret");
			const tenantId = form.getValues("key.azure_key_config.tenant_id");
			const apiKey = form.getValues("key.value");
			const hasEntraField =
				clientId?.value || clientId?.ref || clientSecret?.value || clientSecret?.ref || tenantId?.value || tenantId?.ref;
			const hasApiKey = apiKey?.value || apiKey?.ref;
			let detected: "api_key" | "entra_id" | "default_credential" = "api_key";
			if (hasEntraField) {
				detected = "entra_id";
			} else if (!hasApiKey) {
				detected = "default_credential";
			}
			setAzureAuthType(detected);
			form.setValue("key.azure_key_config._auth_type", detected);
		}
	}, [isAzure, form]);

	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isVertex) {
			const wifAudience = form.getValues("key.vertex_key_config.aws_workload_identity.audience");
			const authCredentials = form.getValues("key.vertex_key_config.auth_credentials")?.value;
			const authCredentialsEnv = form.getValues("key.vertex_key_config.auth_credentials")?.ref;
			const apiKey = form.getValues("key.value")?.value;
			const apiKeyEnv = form.getValues("key.value")?.ref;
			let detected: VertexAuthType = "service_account";
			if (wifAudience?.value || wifAudience?.ref) {
				detected = "aws_workload_identity";
			} else if (authCredentials || authCredentialsEnv) {
				detected = "service_account_json";
			} else if (apiKey || apiKeyEnv) {
				detected = "api_key";
			}
			setVertexAuthType(detected);
			form.setValue("key.vertex_key_config._auth_type", detected);
		}
	}, [isVertex, form]);

	const databricksDefaults = form.formState.defaultValues?.key?.databricks_key_config;
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isDatabricks) {
			const clientId = form.getValues("key.databricks_key_config.client_id");
			const clientSecret = form.getValues("key.databricks_key_config.client_secret");
			const hasServicePrincipal = clientId?.value || clientId?.ref || clientSecret?.value || clientSecret?.ref;
			const detected: "pat" | "oauth_m2m" = hasServicePrincipal ? "oauth_m2m" : "pat";
			setDatabricksAuthType(detected);
			form.setValue("key.databricks_key_config._auth_type", detected);
		}
		// databricksDefaults re-runs detection after the key form resets itself, which
		// happens once the key resolves - after this effect has already run once against
		// an empty form and settled on the personal access token tab.
	}, [isDatabricks, form, databricksDefaults]);

	const oauthDefaults = form.formState.defaultValues?.key?.oauth_key_config;
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isOpenAICompatible) {
			const grant = form.getValues("key.oauth_key_config.grant_type");
			const tokenURL = form.getValues("key.oauth_key_config.token_url");
			const detected: "api_key" | "oauth" = grant || tokenURL?.value || tokenURL?.ref ? "oauth" : "api_key";
			setOpenaiAuthType(detected);
			form.setValue("key.oauth_key_config._auth_type", detected);
		}
		// oauthDefaults re-runs detection after the key form resets itself once the key
		// resolves, for the same reason as databricksDefaults above.
	}, [isOpenAICompatible, form, oauthDefaults]);

	const anthropicDefaults = form.formState.defaultValues?.key?.anthropic_key_config;
	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isAnthropic) {
			const wif = form.getValues("key.anthropic_key_config.workload_identity");
			const detected: "api_key" | "workload_identity" = wif ? "workload_identity" : "api_key";
			setAnthropicAuthType(detected);
			form.setValue("key.anthropic_key_config._auth_type", detected);
			if (wif) {
				// A stored source carries only its own field; seed the other so both inputs stay controlled.
				const src = wif.identity_source;
				form.setValue("key.anthropic_key_config.workload_identity.identity_source", {
					type: identitySourceType(src),
					path: src?.path ?? { value: "", ref: "" },
					token: src?.token ?? { value: "", ref: "" },
				});
			}
		}
		// anthropicDefaults re-runs detection after the key form resets itself once the key
		// resolves, for the same reason as databricksDefaults above.
	}, [isAnthropic, form, anthropicDefaults]);

	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isBedrock) {
			const accessKey = form.getValues("key.bedrock_key_config.access_key");
			const secretKey = form.getValues("key.bedrock_key_config.secret_key");
			const apiKey = form.getValues("key.value");
			const hasExplicitCreds = accessKey?.value || accessKey?.ref || secretKey?.value || secretKey?.ref;
			const hasApiKey = apiKey?.value || apiKey?.ref;
			let detected: "iam_role" | "explicit" | "api_key" = "iam_role";
			if (hasExplicitCreds) {
				detected = "explicit";
			} else if (hasApiKey) {
				detected = "api_key";
			}
			setBedrockAuthType(detected);
			form.setValue("key.bedrock_key_config._auth_type", detected);
		}
	}, [isBedrock, form]);

	useEffect(() => {
		if (form.formState.isDirty) return;
		if (isBedrockMantle) {
			const accessKey = form.getValues("key.bedrock_mantle_key_config.access_key");
			const secretKey = form.getValues("key.bedrock_mantle_key_config.secret_key");
			const apiKey = form.getValues("key.value");
			const hasExplicitCreds = accessKey?.value || accessKey?.ref || secretKey?.value || secretKey?.ref;
			const hasApiKey = apiKey?.value || apiKey?.ref;
			let detected: "iam_role" | "explicit" | "api_key" = "iam_role";
			if (hasExplicitCreds) {
				detected = "explicit";
			} else if (hasApiKey) {
				detected = "api_key";
			}
			setBedrockMantleAuthType(detected);
			form.setValue("key.bedrock_mantle_key_config._auth_type", detected);
		}
		// form.formState.defaultValues is a dependency so detection re-runs when ProviderKeyForm
		// repopulates an existing key via form.reset(...) after mount, not only on first render.
	}, [isBedrockMantle, form, form.formState.defaultValues]);

	return (
		<div data-tab="api-keys" className="space-y-4 overflow-hidden">
			<div className="flex items-start gap-4">
				<div className="flex-1">
					<FormField
						control={control}
						name={`key.name`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.name")}</FormLabel>
								<FormControl>
									<Input placeholder={t("providers.keys.productionKeyPlaceholder")} type="text" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
				<FormField
					control={control}
					name={`key.weight`}
					render={({ field }) => (
						<FormItem>
							<div className="flex items-center gap-2">
								<FormLabel>{t("providers.weight")}</FormLabel>
								<TooltipProvider>
									<Tooltip>
										<TooltipTrigger asChild>
											<span>
												<Info className="text-muted-foreground h-3 w-3" />
											</span>
										</TooltipTrigger>
										<TooltipContent className="max-w-sm">
											<p>{t("providers.keys.weightHelp")}</p>
										</TooltipContent>
									</Tooltip>
								</TooltipProvider>
							</div>
							<FormControl>
								<Input
									placeholder="1.0"
									className="w-[260px]"
									value={field.value === undefined || field.value === null ? "" : String(field.value)}
									onChange={(e) => {
										// Keep as string during typing to allow partial input
										field.onChange(e.target.value === "" ? "" : e.target.value);
									}}
									onBlur={(e) => {
										const v = e.target.value.trim();
										if (v !== "") {
											const num = parseFloat(v);
											if (!isNaN(num)) {
												field.onChange(num);
											}
										}
										field.onBlur();
									}}
									name={field.name}
									ref={field.ref}
									type="text"
								/>
							</FormControl>
							<FormMessage />
						</FormItem>
					)}
				/>
			</div>
			{/* Hide API Key field for providers with dedicated auth tabs */}
			{!isAzure &&
				!isBedrock &&
				!isBedrockMantle &&
				!isSageMaker &&
				!isVertex &&
				!isAntigravity &&
				!isDatabricks &&
				!isOpenAICompatible &&
				!isAnthropic &&
				!isGithubCopilot &&
				!isZed &&
				!isCline &&
				!isCodex &&
				!isCodeBuddy &&
				!isTraycer &&
				!isKiro &&
				!isGeminiWeb && (
					<FormField
						control={control}
						name={`key.value`}
						render={({ field }) => (
							<FormItem className="px-0.5">
								<FormLabel>
									{t("providers.apiKey")} {isVLLM ? t("providers.optionalParen") : ""}
								</FormLabel>
								<FormControl>
									<SecretVarInput placeholder={t("providers.keys.apiKeyOrEnv")} type="text" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				)}
			<>
				<FormField
					control={control}
					name={`key.models`}
					render={({ field }) => (
						<FormItem>
							<FormControl>
								<ModelAccessSelector
									mode="allow"
									data-testid="api-keys-models-multiselect"
									provider={providerName}
									unfiltered
									value={field.value || []}
									onChange={field.onChange}
									label={
										<>
											<FormLabel>{t("providers.keys.allowedModels")}</FormLabel>
											<TooltipProvider>
												<Tooltip>
													<TooltipTrigger asChild>
														<span>
															<Info className="text-muted-foreground h-3 w-3" />
														</span>
													</TooltipTrigger>
													<TooltipContent className="max-w-sm">
														<p>{t("providers.keys.allowedModelsHelp")}</p>
													</TooltipContent>
												</Tooltip>
											</TooltipProvider>
										</>
									}
								/>
							</FormControl>
							<FormMessage />
						</FormItem>
					)}
				/>
				<FormField
					control={control}
					name={`key.blacklisted_models`}
					render={({ field }) => (
						<FormItem data-testid="apikey-blacklisted-models-field">
							<FormControl>
								<ModelAccessSelector
									mode="block"
									data-testid="api-keys-blocked-models-multiselect"
									provider={providerName}
									unfiltered
									value={field.value || []}
									onChange={field.onChange}
									label={
										<>
											<FormLabel>{t("providers.keys.blockedModels")}</FormLabel>
											<TooltipProvider>
												<Tooltip>
													<TooltipTrigger asChild>
														<span>
															<Info className="text-muted-foreground h-3 w-3" />
														</span>
													</TooltipTrigger>
													<TooltipContent className="max-w-sm">
														<p>{t("providers.keys.blockedModelsHelp")}</p>
													</TooltipContent>
												</Tooltip>
											</TooltipProvider>
										</>
									}
								/>
							</FormControl>
							<FormMessage />
						</FormItem>
					)}
				/>
				<FormField
					control={control}
					name={`key.aliases`}
					render={({ field }) => (
						<FormItem data-testid="apikey-deployments-field">
							<FormLabel>{t("providers.keys.deploymentsOptional")}</FormLabel>
							<FormDescription>
								{t("providers.keys.deploymentsHelp")}
								{isReplicate && <> {t("providers.keys.deploymentsHelpReplicate")}</>}
							</FormDescription>
							<FormControl>
								<div data-testid="apikey-deployments-table">
									<DeploymentsTable
										providerName={providerName}
										serviceTiers={serviceTiers}
										value={field.value}
										onChange={(next) => {
											form.clearErrors("key.aliases");
											field.onChange(Object.keys(next).length > 0 ? next : {});
										}}
									/>
								</div>
							</FormControl>
							<FormMessage />
						</FormItem>
					)}
				/>
			</>
			{supportsBatchAPI && !isBedrock && !isAzure && !isVertex && <BatchAPIFormField control={control} form={form} />}
			{!isAzure && !isVertex && <ServiceTierFormField control={control} tiers={serviceTiers} />}
			{isAzure && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>{t("providers.keys.authMethod")}</FormLabel>
						<Tabs
							value={azureAuthType}
							onValueChange={(v) => {
								setAzureAuthType(v as "api_key" | "entra_id" | "default_credential");
								form.setValue("key.azure_key_config._auth_type", v, { shouldDirty: true, shouldValidate: true });
								if (v === "entra_id" || v === "default_credential") {
									// Clear API key when switching away from API Key
									form.setValue("key.value", undefined, { shouldDirty: true });
								}
								if (v === "api_key" || v === "default_credential") {
									// Clear Entra ID fields when switching away from Entra ID
									form.setValue("key.azure_key_config.client_id", undefined, { shouldDirty: true });
									form.setValue("key.azure_key_config.client_secret", undefined, { shouldDirty: true });
									form.setValue("key.azure_key_config.tenant_id", undefined, { shouldDirty: true });
									form.setValue("key.azure_key_config.scopes", undefined, { shouldDirty: true });
								}
							}}
						>
							<TabsList className="flex w-full justify-start">
								<TabsTrigger data-testid="apikey-azure-default-credential-tab" value="default_credential">
									{t("providers.keys.defaultCredential")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-azure-api-key-tab" value="api_key">
									{t("providers.apiKey")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-azure-entra-id-tab" value="entra_id">
									{t("providers.keys.entraId")}
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>
					{azureAuthType === "api_key" && (
						<FormField
							control={control}
							name={`key.value`}
							render={({ field }) => (
								<FormItem>
									<FormLabel>
										{isVertex
											? t("providers.keys.apiKeyGeminiOnly")
											: isVLLM
												? `${t("providers.apiKey")} ${t("providers.optionalParen")}`
												: t("providers.apiKey")}
									</FormLabel>
									<FormControl>
										<SecretVarInput placeholder={t("providers.keys.apiKeyOrEnv")} type="text" {...field} />
									</FormControl>
									<FormMessage />
								</FormItem>
							)}
						/>
					)}
					{azureAuthType === "default_credential" && (
						<p className="text-muted-foreground text-sm">{t("providers.keys.azureDefaultHelp")}</p>
					)}

					<FormField
						control={control}
						name={`key.azure_key_config.endpoint`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.endpointRequired")}</FormLabel>
								<FormControl>
									<SecretVarInput placeholder={t("providers.keys.azureEndpointPlaceholder")} {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					{azureAuthType === "entra_id" && (
						<>
							<FormField
								control={control}
								name={`key.azure_key_config.client_id`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.clientIdRequired")}</FormLabel>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.azureClientIdPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.azure_key_config.client_secret`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.clientSecretRequired")}</FormLabel>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.azureClientSecretPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.azure_key_config.tenant_id`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.tenantIdRequired")}</FormLabel>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.azureTenantIdPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.azure_key_config.scopes`}
								render={({ field }) => (
									<FormItem>
										<div className="flex items-center gap-2">
											<FormLabel>{t("providers.keys.scopesOptional")}</FormLabel>
											<TooltipProvider>
												<Tooltip>
													<TooltipTrigger asChild>
														<span>
															<Info className="text-muted-foreground h-3 w-3" />
														</span>
													</TooltipTrigger>
													<TooltipContent>
														<p>{t("providers.keys.azureScopesHelp")}</p>
													</TooltipContent>
												</Tooltip>
											</TooltipProvider>
										</div>
										<FormControl>
											<TagInput
												data-testid="apikey-azure-scopes-input"
												placeholder={t("providers.keys.addScopePlaceholder")}
												value={field.value ?? []}
												onValueChange={field.onChange}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</>
					)}
					<FormField
						control={control}
						name="key.azure_key_config.use_speech_endpoints"
						render={({ field }) => (
							<FormItem className="flex flex-row items-center justify-between rounded-sm border p-2">
								<div className="space-y-1.5">
									<FormLabel>{t("providers.keys.azureUseSpeech")}</FormLabel>
									<FormDescription>{t("providers.keys.azureUseSpeechHelp")}</FormDescription>
								</div>
								<FormControl>
									<Switch
										data-testid="apikey-azure-use-speech-endpoints-switch"
										checked={field.value ?? false}
										onCheckedChange={field.onChange}
									/>
								</FormControl>
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.azure_key_config.use_voice_live_endpoints"
						render={({ field }) => (
							<FormItem className="flex flex-row items-center justify-between rounded-sm border p-2">
								<div className="space-y-1.5">
									<FormLabel>{t("providers.keys.azureUseVoiceLive")}</FormLabel>
									<FormDescription>{t("providers.keys.azureUseVoiceLiveHelp")}</FormDescription>
								</div>
								<FormControl>
									<Switch
										data-testid="apikey-azure-use-voice-live-endpoints-switch"
										checked={field.value ?? false}
										onCheckedChange={field.onChange}
									/>
								</FormControl>
							</FormItem>
						)}
					/>
					{supportsBatchAPI && <BatchAPIFormField control={control} form={form} />}
					<ServiceTierFormField control={control} tiers={serviceTiers} />
				</div>
			)}
			{isVertex && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>{t("providers.keys.authMethod")}</FormLabel>
						<Tabs
							value={vertexAuthType}
							onValueChange={(v) => {
								const next = v as VertexAuthType;
								setVertexAuthType(next);
								form.setValue("key.vertex_key_config._auth_type", next, { shouldDirty: true, shouldValidate: true });
								if (next !== "service_account_json") {
									// Clear auth credentials when switching away from service account JSON
									form.setValue("key.vertex_key_config.auth_credentials", undefined, { shouldDirty: true });
								}
								if (next !== "api_key") {
									// Clear the API key when switching away from API Key. The update endpoint has patch
									// semantics (an omitted field keeps its stored value), and the backend prefers a stored
									// API key over federation or ADC, so this must be an explicit empty value, not undefined.
									form.setValue("key.value", { value: "", ref: "" }, { shouldDirty: true });
								}
								if (next === "aws_workload_identity") {
									// Seed the block so its inputs are controlled from the first keystroke
									if (!form.getValues("key.vertex_key_config.aws_workload_identity")) {
										form.setValue(
											"key.vertex_key_config.aws_workload_identity",
											{ ...DefaultVertexAWSWorkloadIdentityConfig },
											{ shouldDirty: true },
										);
									}
								} else {
									// Drop the block entirely: an audience left behind would take precedence on the server
									form.setValue("key.vertex_key_config.aws_workload_identity", undefined, { shouldDirty: true });
								}
							}}
						>
							<TabsList className="flex w-full justify-start">
								<TabsTrigger data-testid="apikey-vertex-service-account-tab" value="service_account">
									{t("providers.keys.serviceAccountAttached")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-vertex-service-account-json-tab" value="service_account_json">
									{t("providers.keys.serviceAccountJson")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-vertex-aws-workload-identity-tab" value="aws_workload_identity">
									{t("providers.keys.wifTab")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-vertex-api-key-tab" value="api_key">
									{t("providers.apiKey")}
								</TabsTrigger>
							</TabsList>
						</Tabs>
						{vertexAuthType === "service_account" && (
							<p className="text-muted-foreground text-sm">{t("providers.keys.vertexAttachedHelp")}</p>
						)}
						{vertexAuthType === "aws_workload_identity" && <p className="text-muted-foreground text-sm">{t("providers.keys.wifHelp")}</p>}
					</div>

					<FormField
						control={control}
						name={`key.vertex_key_config.project_id`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.projectIdRequired")}</FormLabel>
								<FormControl>
									<SecretVarInput placeholder={t("providers.keys.vertexProjectIdPlaceholder")} {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name={`key.vertex_key_config.project_number`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.projectNumberFineTuned")}</FormLabel>
								<FormControl>
									<SecretVarInput placeholder={t("providers.keys.vertexProjectNumberPlaceholder")} {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name={`key.vertex_key_config.region`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.regionRequired")}</FormLabel>
								<FormDescription>
									<Trans t={t} i18nKey="providers.keys.vertexRegionHelp" components={{ medium: <span className="font-medium" /> }} />
								</FormDescription>
								<FormControl>
									<SecretVarInput placeholder={t("providers.keys.vertexRegionPlaceholder")} {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>

					{vertexAuthType === "service_account_json" && (
						<FormField
							control={control}
							name={`key.vertex_key_config.auth_credentials`}
							render={({ field }) => (
								<FormItem>
									<FormLabel>{t("providers.keys.authCredentialsRequired")}</FormLabel>
									<FormDescription>{t("providers.keys.authCredentialsHelp")}</FormDescription>
									<FormControl>
										<SecretVarInput
											data-testid="apikey-vertex-auth-credentials-input"
											variant="textarea"
											rows={4}
											placeholder={t("providers.keys.vertexCredsPlaceholder")}
											inputClassName="font-mono text-sm"
											{...field}
										/>
									</FormControl>
									{isRedacted(field.value?.value ?? "") && (
										<div className="text-muted-foreground mt-1 flex items-center gap-1 text-xs">
											<Info className="h-3 w-3" />
											<span>{t("providers.keys.credsStoredSecurely")}</span>
										</div>
									)}
									<FormMessage />
								</FormItem>
							)}
						/>
					)}

					{vertexAuthType === "aws_workload_identity" && (
						<>
							<FormField
								control={control}
								name={`key.vertex_key_config.aws_workload_identity.audience`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>
											{t("providers.keys.wifAudienceLabel")} {t("providers.requiredParen")}
										</FormLabel>
										<FormDescription>{t("providers.keys.wifAudienceHelp")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-vertex-aws-wif-audience-input"
												placeholder="//iam.googleapis.com/projects/123456789/locations/global/workloadIdentityPools/eks-pool/providers/aws or env.VERTEX_WIF_AUDIENCE"
												inputClassName="font-mono text-sm"
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.vertex_key_config.aws_workload_identity.service_account_email`}
								render={({ field }) => (
									<FormItem>
										<div className="flex items-center gap-2">
											<FormLabel>
												{t("providers.keys.wifServiceAccountLabel")} {t("providers.optionalParen")}
											</FormLabel>
											<TooltipProvider>
												<Tooltip>
													<TooltipTrigger asChild>
														<span>
															<Info className="text-muted-foreground h-3 w-3" />
														</span>
													</TooltipTrigger>
													<TooltipContent>
														<p>{t("providers.keys.wifServiceAccountHelp")}</p>
													</TooltipContent>
												</Tooltip>
											</TooltipProvider>
										</div>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-vertex-aws-wif-service-account-email-input"
												placeholder={t("providers.keys.wifServiceAccountPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.vertex_key_config.aws_workload_identity.token_lifetime_seconds`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>
											{t("providers.keys.wifTokenLifetimeLabel")} {t("providers.optionalParen")}
										</FormLabel>
										<FormDescription>{t("providers.keys.wifTokenLifetimeHelp")}</FormDescription>
										<FormControl>
											<Input
												data-testid="apikey-vertex-aws-wif-token-lifetime-input"
												type="number"
												min={600}
												max={43200}
												step={60}
												placeholder="3600"
												value={field.value ?? ""}
												onChange={(e) => field.onChange(e.target.value === "" ? undefined : Number(e.target.value))}
												onBlur={field.onBlur}
												name={field.name}
												ref={field.ref}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.vertex_key_config.aws_workload_identity.aws_region`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>
											{t("providers.keys.wifAwsRegionLabel")} {t("providers.optionalParen")}
										</FormLabel>
										<FormDescription>{t("providers.keys.wifAwsRegionHelp")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-vertex-aws-wif-aws-region-input"
												placeholder={t("providers.keys.wifAwsRegionPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.vertex_key_config.aws_workload_identity.aws_role_arn`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>
											{t("providers.keys.wifAwsRoleArnLabel")} {t("providers.optionalParen")}
										</FormLabel>
										<FormDescription>{t("providers.keys.wifAwsRoleArnHelp")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-vertex-aws-wif-aws-role-arn-input"
												placeholder={t("providers.keys.wifAwsRoleArnPlaceholder")}
												{...field}
											/>
										</FormControl>
										{isRedacted(field.value?.value ?? "") && (
											<div className="text-muted-foreground mt-1 flex items-center gap-1 text-xs">
												<Info className="h-3 w-3" />
												<span>{t("providers.keys.storedSecurely")}</span>
											</div>
										)}
										<FormMessage />
									</FormItem>
								)}
							/>
						</>
					)}

					{vertexAuthType === "api_key" && (
						<FormField
							control={control}
							name={`key.value`}
							render={({ field }) => (
								<FormItem>
									<FormLabel>{t("providers.keys.apiKeyGeminiOnly")}</FormLabel>
									<FormControl>
										<SecretVarInput
											data-testid="apikey-vertex-api-key-input"
											placeholder={t("providers.keys.apiKeyOrEnv")}
											type="text"
											{...field}
										/>
									</FormControl>
									<FormMessage />
								</FormItem>
							)}
						/>
					)}
					<FormField
						control={control}
						name="key.vertex_key_config.force_single_region"
						render={({ field }) => (
							<FormItem className="flex flex-row items-center justify-between rounded-sm border p-2">
								<div className="space-y-1.5">
									<FormLabel>{t("providers.keys.forceSingleRegion")}</FormLabel>
									<FormDescription>{t("providers.keys.forceSingleRegionHelp")}</FormDescription>
								</div>
								<FormControl>
									<Switch checked={field.value ?? false} onCheckedChange={field.onChange} />
								</FormControl>
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.vertex_key_config.use_session_routing"
						render={({ field }) => (
							<FormItem className="flex flex-row items-center justify-between rounded-sm border p-2">
								<div className="space-y-1.5">
									<FormLabel>{t("providers.keys.sessionRouting")}</FormLabel>
									<FormDescription>{t("providers.keys.sessionRoutingHelp")}</FormDescription>
								</div>
								<FormControl>
									<Switch
										data-testid="apikey-vertex-use-session-routing-switch"
										checked={field.value ?? false}
										onCheckedChange={field.onChange}
									/>
								</FormControl>
							</FormItem>
						)}
					/>
					{supportsBatchAPI && <BatchAPIFormField control={control} form={form} />}
					<ServiceTierFormField control={control} tiers={serviceTiers} />
				</div>
			)}
			{isReplicate && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<FormField
						control={control}
						name="key.replicate_key_config.use_deployments_endpoint"
						render={({ field }) => (
							<FormItem className="flex flex-row items-center justify-between rounded-sm border p-2">
								<div className="space-y-1.5">
									<FormLabel>{t("providers.keys.useDeploymentsEndpoint")}</FormLabel>
									<FormDescription>
										<Trans t={t} i18nKey="providers.keys.useDeploymentsEndpointHelp" components={{ strong: <strong /> }} />
									</FormDescription>
									<FormMessage />
								</div>
								<FormControl>
									<Switch checked={field.value ?? false} onCheckedChange={field.onChange} />
								</FormControl>
							</FormItem>
						)}
					/>
				</div>
			)}
			{isVLLM && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<FormField
						control={control}
						name="key.vllm_key_config.url"
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.serverUrlRequired")}</FormLabel>
								<FormDescription>{t("providers.keys.vllmUrlHelp")}</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-vllm-url" placeholder={t("providers.keys.vllmUrlPlaceholder")} {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.vllm_key_config.model_name"
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.modelNameRequired")}</FormLabel>
								<FormDescription>{t("providers.keys.vllmModelHelp")}</FormDescription>
								<FormControl>
									<Input data-testid="key-input-vllm-model-name" placeholder={t("providers.keys.vllmModelPlaceholder")} {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
			{isDatabricks && (
				<div className="space-y-4">
					<FormField
						control={control}
						name="key.databricks_key_config.workspace_url"
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.workspaceUrlRequired")}</FormLabel>
								<FormDescription>{t("providers.keys.databricksWorkspaceHelp")}</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid="key-input-databricks-workspace-url"
										placeholder={t("providers.keys.databricksWorkspacePlaceholder")}
										{...field}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.databricks_key_config.api_format"
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.inferenceSurface")}</FormLabel>
								<FormDescription>{t("providers.keys.inferenceSurfaceHelp")}</FormDescription>
								<Select value={field.value ?? "auto"} onValueChange={field.onChange}>
									<FormControl>
										<SelectTrigger data-testid="key-select-databricks-api-format">
											<SelectValue placeholder={t("providers.keys.autoPlaceholder")} />
										</SelectTrigger>
									</FormControl>
									<SelectContent>
										<SelectItem value="auto">{t("providers.keys.autoByModelName")}</SelectItem>
										<SelectItem value="model_serving">{t("providers.keys.modelServingPath")}</SelectItem>
										<SelectItem value="ai_gateway">{t("providers.keys.unityAiGatewayPath")}</SelectItem>
									</SelectContent>
								</Select>
								<FormMessage />
							</FormItem>
						)}
					/>
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>{t("providers.keys.authMethod")}</FormLabel>
						<Tabs
							value={databricksAuthType}
							onValueChange={(v) => {
								setDatabricksAuthType(v as "pat" | "oauth_m2m");
								form.setValue("key.databricks_key_config._auth_type", v, { shouldDirty: true, shouldValidate: true });
								if (v === "oauth_m2m") {
									// The token and the service principal are alternatives, never both.
									form.setValue("key.value", undefined, { shouldDirty: true });
								} else {
									form.setValue("key.databricks_key_config.client_id", undefined, { shouldDirty: true });
									form.setValue("key.databricks_key_config.client_secret", undefined, { shouldDirty: true });
									form.setValue("key.databricks_key_config.scopes", undefined, { shouldDirty: true });
								}
							}}
						>
							<TabsList className="grid w-full grid-cols-2">
								<TabsTrigger data-testid="apikey-databricks-pat-tab" value="pat">
									{t("providers.keys.personalAccessToken")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-databricks-oauth-tab" value="oauth_m2m">
									{t("providers.keys.oauthM2m")}
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>
					{databricksAuthType === "pat" && (
						<FormField
							control={control}
							name="key.value"
							render={({ field }) => (
								<FormItem>
									<FormLabel>{t("providers.keys.personalAccessToken")}</FormLabel>
									<FormDescription>{t("providers.keys.patHelp")}</FormDescription>
									<FormControl>
										<SecretVarInput
											data-testid="key-input-databricks-pat"
											placeholder={t("providers.keys.patPlaceholder")}
											type="text"
											{...field}
										/>
									</FormControl>
									<FormMessage />
								</FormItem>
							)}
						/>
					)}
					{databricksAuthType === "oauth_m2m" && (
						<>
							<p className="text-muted-foreground text-sm">{t("providers.keys.oauthM2mHelp")}</p>
							<FormField
								control={control}
								name="key.databricks_key_config.client_id"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.clientId")}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-databricks-client-id"
												placeholder={t("providers.keys.databricksClientIdPlaceholder")}
												type="text"
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.databricks_key_config.client_secret"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.clientSecret")}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-databricks-client-secret"
												placeholder={t("providers.keys.databricksClientSecretPlaceholder")}
												type="text"
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.databricks_key_config.scopes"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.scopesOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.databricksScopesHelp")}</FormDescription>
										<FormControl>
											<TagInput
												data-testid="key-input-databricks-scopes"
												placeholder={t("providers.keys.addScopePlaceholder")}
												value={field.value ?? []}
												// Scopes go out space-joined, so a pasted "a b" is two scopes, not one.
												onValueChange={(v) => field.onChange(v.flatMap((s) => s.split(/\s+/)).filter(Boolean))}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</>
					)}
					<FormField
						control={control}
						name="key.databricks_key_config.forward_gateway_tags"
						render={({ field }) => (
							<FormItem className="flex flex-row items-center justify-between rounded-sm border p-2">
								<div className="space-y-1.5">
									<FormLabel htmlFor="databricks-forward-gateway-tags-switch">{t("providers.keys.forwardGovernanceTags")}</FormLabel>
									<FormDescription>{t("providers.keys.forwardGovernanceTagsHelp")}</FormDescription>
								</div>
								<FormControl>
									<Switch id="databricks-forward-gateway-tags-switch" checked={field.value ?? false} onCheckedChange={field.onChange} />
								</FormControl>
							</FormItem>
						)}
					/>
				</div>
			)}
			{isKeylessProvider && (
				<div className="space-y-4">
					<FormField
						control={control}
						name={`key.${isOllama ? "ollama_key_config" : "sgl_key_config"}.url`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.serverUrlRequired")}</FormLabel>
								<FormDescription>
									{t("providers.keys.serverUrlHelp", {
										server: isOllama ? "Ollama" : "SGLang",
										example: isOllama ? "http://localhost:11434" : "http://localhost:30000",
										envVar: isOllama ? "env.OLLAMA_URL" : "env.SGL_URL",
									})}
								</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid={`key-input-${isOllama ? "ollama" : "sgl"}-url`}
										placeholder={isOllama ? "http://localhost:11434" : "http://localhost:30000"}
										{...field}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
			{isCloudflare && (
				<div className="space-y-4">
					<FormField
						control={control}
						name="key.cloudflare_key_config.account_id"
						render={({ field }) => (
							<FormItem>
								<FormLabel>
									{t("providers.cloudflareMigration.accountId")} {t("providers.requiredParen")}
								</FormLabel>
								<FormDescription>{t("providers.keys.cloudflareAccountIdHelp")}</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-cloudflare-account-id" placeholder="env.CLOUDFLARE_ACCOUNT_ID" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
			{isOpenAICompatible && (
				<div className="space-y-4">
					<div className="space-y-2">
						<FormLabel>{t("providers.keys.authMethod")}</FormLabel>
						<Tabs
							value={openaiAuthType}
							onValueChange={(v) => {
								const next = v as "api_key" | "oauth";
								setOpenaiAuthType(next);
								form.setValue("key.oauth_key_config._auth_type", next, { shouldDirty: true, shouldValidate: true });
								if (next === "oauth") {
									// The static key and the minted bearer are alternatives, never both.
									form.setValue("key.value", undefined, { shouldDirty: true });
									if (!form.getValues("key.oauth_key_config.grant_type")) {
										form.setValue("key.oauth_key_config.grant_type", "client_credentials", { shouldDirty: true });
									}
								}
							}}
						>
							<TabsList className="grid w-full grid-cols-2">
								<TabsTrigger data-testid="apikey-openai-api-key-tab" value="api_key">
									{t("providers.apiKey")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-openai-oauth-tab" value="oauth">
									{t("providers.keys.oauthTab")}
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>
					{openaiAuthType === "api_key" && (
						<FormField
							control={control}
							name="key.value"
							render={({ field }) => (
								<FormItem>
									<FormLabel>{t("providers.apiKey")}</FormLabel>
									<FormControl>
										<SecretVarInput
											data-testid="key-input-openai-api-key"
											placeholder={t("providers.keys.apiKeyOrEnv")}
											type="text"
											{...field}
										/>
									</FormControl>
									<FormMessage />
								</FormItem>
							)}
						/>
					)}
					{openaiAuthType === "oauth" && (
						<>
							<p className="text-muted-foreground text-sm">{t("providers.keys.oauthHelp")}</p>
							<FormField
								control={control}
								name="key.oauth_key_config.grant_type"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.oauthGrantType")}</FormLabel>
										<Select value={field.value ?? "client_credentials"} onValueChange={field.onChange}>
											<FormControl>
												<SelectTrigger className="w-full" data-testid="key-select-oauth-grant-type">
													<SelectValue placeholder={t("providers.keys.oauthGrantClientCredentialsShort")} />
												</SelectTrigger>
											</FormControl>
											<SelectContent>
												<SelectItem value="client_credentials">{t("providers.keys.oauthGrantClientCredentials")}</SelectItem>
												<SelectItem value="jwt_bearer">{t("providers.keys.oauthGrantJwtBearer")}</SelectItem>
											</SelectContent>
										</Select>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.oauth_key_config.token_url"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.oauthTokenUrl")}</FormLabel>
										<FormDescription>{t("providers.keys.oauthTokenUrlHelp")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-oauth-token-url"
												placeholder="https://idp.example.com/oauth2/token or env.IDP_TOKEN_URL"
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							{oauthGrantType === "client_credentials" && (
								<>
									<FormField
										control={control}
										name="key.oauth_key_config.client_id"
										render={({ field }) => (
											<FormItem>
												<FormLabel>{t("providers.keys.clientId")}</FormLabel>
												<FormControl>
													<SecretVarInput
														data-testid="key-input-oauth-client-id"
														placeholder={t("providers.keys.oauthClientIdPlaceholder")}
														{...field}
													/>
												</FormControl>
												<FormMessage />
											</FormItem>
										)}
									/>
									<FormField
										control={control}
										name="key.oauth_key_config.client_secret"
										render={({ field }) => (
											<FormItem>
												<FormLabel>{t("providers.keys.clientSecret")}</FormLabel>
												<FormControl>
													<SecretVarInput
														data-testid="key-input-oauth-client-secret"
														placeholder={t("providers.keys.oauthClientSecretPlaceholder")}
														{...field}
													/>
												</FormControl>
												<FormMessage />
											</FormItem>
										)}
									/>
									<FormField
										control={control}
										name="key.oauth_key_config.auth_style"
										render={({ field }) => (
											<FormItem>
												<FormLabel>{t("providers.keys.oauthCredentialPlacement")}</FormLabel>
												<FormDescription>{t("providers.keys.oauthCredentialPlacementHelp")}</FormDescription>
												<Select value={field.value ?? "header"} onValueChange={field.onChange}>
													<FormControl>
														<SelectTrigger className="w-full" data-testid="key-select-oauth-auth-style">
															<SelectValue placeholder={t("providers.keys.oauthPlacementHeaderShort")} />
														</SelectTrigger>
													</FormControl>
													<SelectContent>
														<SelectItem value="header">{t("providers.keys.oauthPlacementHeader")}</SelectItem>
														<SelectItem value="body">{t("providers.keys.oauthPlacementBody")}</SelectItem>
													</SelectContent>
												</Select>
												<FormMessage />
											</FormItem>
										)}
									/>
								</>
							)}
							{oauthGrantType === "jwt_bearer" && (
								<>
									<FormField
										control={control}
										name="key.oauth_key_config.private_key"
										render={({ field }) => (
											<FormItem>
												<FormLabel>{t("providers.keys.privateKey")}</FormLabel>
												<FormDescription>{t("providers.keys.oauthPrivateKeyHelp")}</FormDescription>
												<FormControl>
													<SecretVarInput
														data-testid="key-input-oauth-private-key"
														variant="textarea"
														rows={4}
														placeholder={t("providers.keys.oauthPrivateKeyPlaceholder")}
														{...field}
													/>
												</FormControl>
												<FormMessage />
											</FormItem>
										)}
									/>
									<FormField
										control={control}
										name="key.oauth_key_config.issuer"
										render={({ field }) => (
											<FormItem>
												<FormLabel>{t("providers.keys.oauthIssuer")}</FormLabel>
												<FormDescription>{t("providers.keys.oauthIssuerHelp")}</FormDescription>
												<FormControl>
													<Input data-testid="key-input-oauth-issuer" placeholder="client-id" {...field} value={field.value ?? ""} />
												</FormControl>
												<FormMessage />
											</FormItem>
										)}
									/>
									<FormField
										control={control}
										name="key.oauth_key_config.subject"
										render={({ field }) => (
											<FormItem>
												<FormLabel>
													{t("providers.keys.oauthSubject")} {t("providers.optionalParen")}
												</FormLabel>
												<FormDescription>{t("providers.keys.oauthSubjectHelp")}</FormDescription>
												<FormControl>
													<Input
														data-testid="key-input-oauth-subject"
														placeholder="service-account@example"
														{...field}
														value={field.value ?? ""}
													/>
												</FormControl>
												<FormMessage />
											</FormItem>
										)}
									/>
									<FormField
										control={control}
										name="key.oauth_key_config.audience"
										render={({ field }) => (
											<FormItem>
												<FormLabel>{t("providers.keys.oauthAudience")}</FormLabel>
												<FormDescription>{t("providers.keys.oauthAudienceHelp")}</FormDescription>
												<FormControl>
													<Input
														data-testid="key-input-oauth-audience"
														placeholder="https://idp.example.com/oauth2/token"
														{...field}
														value={field.value ?? ""}
													/>
												</FormControl>
												<FormMessage />
											</FormItem>
										)}
									/>
									<FormField
										control={control}
										name="key.oauth_key_config.key_id"
										render={({ field }) => (
											<FormItem>
												<FormLabel>
													{t("providers.keys.oauthKeyId")} {t("providers.optionalParen")}
												</FormLabel>
												<FormDescription>{t("providers.keys.oauthKeyIdHelp")}</FormDescription>
												<FormControl>
													<Input data-testid="key-input-oauth-key-id" placeholder="kid-1" {...field} value={field.value ?? ""} />
												</FormControl>
												<FormMessage />
											</FormItem>
										)}
									/>
									<FormField
										control={control}
										name="key.oauth_key_config.signing_algorithm"
										render={({ field }) => (
											<FormItem>
												<FormLabel>{t("providers.keys.oauthSigningAlgorithm")}</FormLabel>
												<Select value={field.value ?? "RS256"} onValueChange={field.onChange}>
													<FormControl>
														<SelectTrigger className="w-full" data-testid="key-select-oauth-signing-algorithm">
															<SelectValue placeholder="RS256" />
														</SelectTrigger>
													</FormControl>
													<SelectContent>
														{OAuthSigningAlgorithms.map((alg) => (
															<SelectItem key={alg} value={alg}>
																{alg}
															</SelectItem>
														))}
													</SelectContent>
												</Select>
												<FormMessage />
											</FormItem>
										)}
									/>
									<FormField
										control={control}
										name="key.oauth_key_config.assertion_lifetime_seconds"
										render={({ field }) => (
											<FormItem>
												<FormLabel>{t("providers.keys.oauthAssertionLifetime")}</FormLabel>
												<FormDescription>{t("providers.keys.oauthAssertionLifetimeHelp")}</FormDescription>
												<FormControl>
													<Input
														data-testid="key-input-oauth-assertion-lifetime"
														type="number"
														min={0}
														max={3600}
														placeholder="300"
														{...field}
														value={field.value ?? ""}
														onChange={(e) => field.onChange(e.target.value === "" ? undefined : Number(e.target.value))}
													/>
												</FormControl>
												<FormMessage />
											</FormItem>
										)}
									/>
								</>
							)}
							<FormField
								control={control}
								name="key.oauth_key_config.scopes"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.scopesOptional")}</FormLabel>
										<FormControl>
											<TagInput
												data-testid="key-input-oauth-scopes"
												placeholder={t("providers.keys.addScopePlaceholder")}
												value={field.value ?? []}
												onValueChange={field.onChange}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							{oauthGrantType === "client_credentials" && (
								<FormField
									control={control}
									name="key.oauth_key_config.audience"
									render={({ field }) => (
										<FormItem>
											<FormLabel>
												{t("providers.keys.oauthAudience")} {t("providers.optionalParen")}
											</FormLabel>
											<FormDescription>{t("providers.keys.oauthAudienceCcHelp")}</FormDescription>
											<FormControl>
												<Input
													data-testid="key-input-oauth-cc-audience"
													placeholder="api://my-llm-gateway"
													{...field}
													value={field.value ?? ""}
												/>
											</FormControl>
											<FormMessage />
										</FormItem>
									)}
								/>
							)}
						</>
					)}
				</div>
			)}
			{isAnthropic && (
				<div className="space-y-4">
					<div className="space-y-2">
						<FormLabel>{t("providers.keys.authMethod")}</FormLabel>
						<Tabs
							value={anthropicAuthType}
							onValueChange={(v) => {
								const next = v as "api_key" | "workload_identity";
								setAnthropicAuthType(next);
								form.setValue("key.anthropic_key_config._auth_type", next, { shouldDirty: true, shouldValidate: true });
								if (next === "workload_identity") {
									// The static key and the federated token are alternatives, never both.
									form.setValue("key.value", undefined, { shouldDirty: true });
									if (!form.getValues("key.anthropic_key_config.workload_identity")) {
										form.setValue(
											"key.anthropic_key_config.workload_identity",
											{ ...DefaultAnthropicWorkloadIdentityConfig },
											{ shouldDirty: true },
										);
									}
								}
							}}
						>
							<TabsList className="grid w-full grid-cols-2">
								<TabsTrigger data-testid="apikey-anthropic-api-key-tab" value="api_key">
									{t("providers.apiKey")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-anthropic-workload-identity-tab" value="workload_identity">
									{t("providers.keys.anthropicWifTab")}
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>
					{anthropicAuthType === "api_key" && (
						<FormField
							control={control}
							name="key.value"
							render={({ field }) => (
								<FormItem>
									<FormLabel>{t("providers.apiKey")}</FormLabel>
									<FormControl>
										<SecretVarInput
											data-testid="key-input-anthropic-api-key"
											placeholder={t("providers.keys.apiKeyOrEnv")}
											type="text"
											{...field}
										/>
									</FormControl>
									<FormMessage />
								</FormItem>
							)}
						/>
					)}
					{anthropicAuthType === "workload_identity" && (
						<>
							<p className="text-muted-foreground text-sm">{t("providers.keys.anthropicWifHelp")}</p>
							<FormField
								control={control}
								name="key.anthropic_key_config.workload_identity.federation_rule_id"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.anthropicWifFederationRuleId")}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-anthropic-wif-federation-rule-id"
												placeholder={t("providers.keys.anthropicWifFederationRuleIdPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.anthropic_key_config.workload_identity.organization_id"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.anthropicWifOrganizationId")}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-anthropic-wif-organization-id"
												placeholder={t("providers.keys.anthropicWifOrganizationIdPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.anthropic_key_config.workload_identity.service_account_id"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.anthropicWifServiceAccountId")}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-anthropic-wif-service-account-id"
												placeholder={t("providers.keys.anthropicWifServiceAccountIdPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.anthropic_key_config.workload_identity.workspace_id"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.anthropicWifWorkspaceIdOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.anthropicWifWorkspaceIdHelp")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-anthropic-wif-workspace-id"
												placeholder={t("providers.keys.anthropicWifWorkspaceIdPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.anthropic_key_config.workload_identity.identity_source.type"
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.anthropicWifTokenSource")}</FormLabel>
										<Select value={field.value ?? "file"} onValueChange={field.onChange}>
											<FormControl>
												<SelectTrigger className="w-full" data-testid="key-select-anthropic-wif-token-source">
													<SelectValue placeholder={t("providers.keys.anthropicWifTokenSourceFile")} />
												</SelectTrigger>
											</FormControl>
											<SelectContent>
												<SelectItem value="file">{t("providers.keys.anthropicWifTokenSourceFile")}</SelectItem>
												<SelectItem value="inline">{t("providers.keys.anthropicWifTokenSourceInline")}</SelectItem>
											</SelectContent>
										</Select>
										<FormMessage />
									</FormItem>
								)}
							/>
							{anthropicTokenSource === "file" && (
								<FormField
									control={control}
									name="key.anthropic_key_config.workload_identity.identity_source.path"
									render={({ field }) => (
										<FormItem>
											<FormLabel>{t("providers.keys.anthropicWifTokenFilePath")}</FormLabel>
											<FormDescription>{t("providers.keys.anthropicWifTokenFilePathHelp")}</FormDescription>
											<FormControl>
												<SecretVarInput
													data-testid="key-input-anthropic-wif-identity-token-file"
													placeholder={t("providers.keys.anthropicWifTokenFilePathPlaceholder")}
													{...field}
												/>
											</FormControl>
											<FormMessage />
										</FormItem>
									)}
								/>
							)}
							{anthropicTokenSource === "inline" && (
								<FormField
									control={control}
									name="key.anthropic_key_config.workload_identity.identity_source.token"
									render={({ field }) => (
										<FormItem>
											<FormLabel>{t("providers.keys.anthropicWifIdentityToken")}</FormLabel>
											<FormDescription>{t("providers.keys.anthropicWifIdentityTokenHelp")}</FormDescription>
											<FormControl>
												<SecretVarInput
													data-testid="key-input-anthropic-wif-identity-token"
													placeholder="env.ANTHROPIC_IDENTITY_TOKEN" // i18n-ignore: env reference
													{...field}
												/>
											</FormControl>
											<FormMessage />
										</FormItem>
									)}
								/>
							)}
						</>
					)}
				</div>
			)}
			{isGithubCopilot && (
				<div className="space-y-4">
					<Separator />
					<div className="bg-muted/50 flex items-start gap-2 rounded-md border p-3">
						<Info className="text-muted-foreground mt-0.5 h-4 w-4 shrink-0" />
						<p className="text-muted-foreground text-sm">
							Copilot accepts either credential. Fill in <strong>one</strong> of the two. <strong>GitHub App</strong> is the option for a
							shared gateway: usage bills to the organization that owns the installation and no individual Copilot seat is used. A{" "}
							<strong>Copilot API token</strong> in the field above is simpler but expires after about 30 minutes, so it suits testing
							rather than a running gateway.{" "}
							<a
								href="https://docs.github.com/en/copilot/how-tos/copilot-sdk/auth/server-to-server-tokens"
								target="_blank"
								rel="noopener noreferrer"
								className="text-primary hover:underline"
								data-testid="copilot-docs-link-server-to-server"
							>
								Set up a GitHub App for Copilot
							</a>
							{" or "}
							<a
								href="https://docs.github.com/en/copilot/how-tos/copilot-sdk/authenticate-copilot-sdk/authenticate-copilot-sdk"
								target="_blank"
								rel="noopener noreferrer"
								className="text-primary hover:underline"
								data-testid="copilot-docs-link-api-token"
							>
								get a Copilot API token
							</a>
							.
						</p>
					</div>
					<div className="space-y-1.5">
						{/* Label, not FormLabel: this heads a section rather than labelling one
						    control, so there is no FormItem id for htmlFor to point at. */}
						<Label>GitHub App Credentials</Label>
						<p className="text-muted-foreground text-sm">
							Leave these blank if you supplied a Copilot API token above. Otherwise all four are needed together. The App needs the Copilot
							Requests permission at Read &amp; write, installed on the organization that should be billed with All repositories access, and
							that organization must allow Copilot requests from GitHub App installations.
						</p>
					</div>
					<FormField
						control={control}
						name="key.value"
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.copilotTokenLabel")}</FormLabel>
								<FormDescription>
									<Trans t={t} i18nKey="providers.keys.copilotTokenDescription" components={{ code: <code />, strong: <strong /> }} />
								</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid="key-input-copilot-token"
										placeholder={t("providers.keys.copilotTokenInputPlaceholder")}
										type="text"
										{...field}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.github_copilot_key_config.app_id"
						render={({ field }) => (
							<FormItem>
								<FormLabel>App ID {copilotAppSuffix}</FormLabel>
								<FormDescription>
									The GitHub App&apos;s App ID or Client ID, from its settings page.{" "}
									<a
										href="https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/registering-a-github-app"
										target="_blank"
										rel="noopener noreferrer"
										className="text-primary hover:underline"
										data-testid="copilot-docs-link-create-app"
									>
										Create a GitHub App
									</a>
								</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-copilot-app-id" placeholder="123456 or env.COPILOT_APP_ID" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.github_copilot_key_config.installation_id"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Installation ID {copilotAppSuffix}</FormLabel>
								<FormDescription>
									The installation on the organization that should be billed.{" "}
									<a
										href="https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-an-installation-access-token-for-a-github-app"
										target="_blank"
										rel="noopener noreferrer"
										className="text-primary hover:underline"
										data-testid="copilot-docs-link-installation-id"
									>
										Find your installation ID
									</a>
								</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid="key-input-copilot-installation-id"
										placeholder="87654321 or env.COPILOT_INSTALLATION_ID"
										{...field}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.github_copilot_key_config.repository_id"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Repository ID {copilotAppSuffix}</FormLabel>
								<FormDescription>
									Any repository the installation can access. Copilot&apos;s permission check requires one in the token request even though
									the installation itself needs All repositories access, so this is not really a scoping choice.
								</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid="key-input-copilot-repository-id"
										placeholder="999000111 or env.COPILOT_REPOSITORY_ID"
										{...field}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.github_copilot_key_config.private_key"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Private Key {copilotAppSuffix}</FormLabel>
								<FormDescription>
									The App&apos;s private key in PEM form, as downloaded from GitHub. PKCS#1 and PKCS#8 both work.
								</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid="key-input-copilot-private-key"
										variant="textarea"
										rows={4}
										placeholder="-----BEGIN RSA PRIVATE KEY----- or env.COPILOT_PRIVATE_KEY"
										{...field}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.github_copilot_key_config.github_domain"
						render={({ field }) => (
							<FormItem>
								<FormLabel>GitHub Enterprise Domain (Optional)</FormLabel>
								<FormDescription>Leave blank for github.com</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-copilot-github-domain" placeholder="acme.ghe.com" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<Separator />
					<div className="space-y-1.5">
						<p className="text-muted-foreground text-sm">{t("providers.keys.copilotSignInHint")}</p>
						<GithubCopilotSignIn
							provider={providerName}
							onToken={(token) => form.setValue("key.value", { value: token, ref: "" }, { shouldDirty: true, shouldValidate: true })}
						/>
					</div>
				</div>
			)}
			{isCline && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>Authentication Method</FormLabel>
						<Tabs
							value={clineAuthType}
							onValueChange={(v) => {
								const t = v as "oauth" | "manual";
								setClineAuthType(t);
								form.setValue("key.cline_key_config._auth_type", t, { shouldDirty: true });
							}}
						>
							<TabsList className="grid w-full grid-cols-2">
								<TabsTrigger data-testid="apikey-cline-oauth-tab" value="oauth">
									Cline OAuth (Recommended)
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-cline-manual-tab" value="manual">
									Manual Key
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>

					{clineAuthType === "oauth" ? (
						<div className="bg-muted/20 space-y-3 rounded-md border p-4">
							<div className="flex items-center justify-between gap-2">
								<div>
									<div className="text-sm font-semibold">Connect with Cline (OAuth)</div>
									<p className="text-muted-foreground text-xs">
										Approve in your browser; Bifrost fills the refresh token in automatically. No manual key needed.
									</p>
								</div>
								<Button
									type="button"
									variant={clineChallenge || hasClineOAuthRefresh(form.watch("key.cline_key_config.refresh_token")) ? "outline" : "default"}
									size="sm"
									data-testid="cline-oauth-connect-btn"
									onClick={handleClineConnect}
									disabled={isStartingClineFlow || clinePolling}
								>
									{isStartingClineFlow || clinePolling ? (
										<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
									) : (
										<RefreshCw className="mr-2 h-3.5 w-3.5" />
									)}
									{clinePolling
										? "Waiting for approval…"
										: hasClineOAuthRefresh(form.watch("key.cline_key_config.refresh_token"))
											? "Reconnect"
											: "Authenticate"}
								</Button>
							</div>
							{clineError && <p className="text-destructive text-xs">{clineError}</p>}
							{clineChallenge && (
								<div className="space-y-2 rounded-md border p-3">
									<div className="flex items-center justify-between gap-2">
										<span className="text-xs font-medium">
											User code:{" "}
											<span data-testid="cline-oauth-user-code" className="font-mono text-sm">
												{clineChallenge.user_code}
											</span>
										</span>
										<span className="text-muted-foreground text-xs">expires in {clineExpiresLeft}s</span>
									</div>
									<div className="flex flex-wrap gap-2">
										<Button type="button" variant="outline" size="sm" className="text-xs" asChild>
											<a
												href={clineChallenge.verification_uri_complete}
												target="_blank"
												rel="noopener noreferrer"
												data-testid="cline-oauth-open-tab-btn"
											>
												Open approval tab
											</a>
										</Button>
										<Button
											type="button"
											variant="outline"
											size="sm"
											className="text-xs"
											data-testid="cline-oauth-copy-url-btn"
											onClick={() => void handleClineCopy("url")}
										>
											{clineCopied === "url" ? (
												<Check className="mr-2 h-3.5 w-3.5 text-green-600" />
											) : (
												<Copy className="mr-2 h-3.5 w-3.5" />
											)}
											{clineCopied === "url" ? "Copied!" : "Copy URL"}
										</Button>
										<Button
											type="button"
											variant="outline"
											size="sm"
											className="text-xs"
											data-testid="cline-oauth-copy-code-btn"
											onClick={() => void handleClineCopy("code")}
										>
											{clineCopied === "code" ? (
												<Check className="mr-2 h-3.5 w-3.5 text-green-600" />
											) : (
												<Copy className="mr-2 h-3.5 w-3.5" />
											)}
											{clineCopied === "code" ? "Copied!" : "Copy code"}
										</Button>
									</div>
									{clinePolling && <p className="text-muted-foreground text-xs">Checking approval every second…</p>}
								</div>
							)}
						</div>
					) : (
						<div className="space-y-4">
							<div className="bg-muted/50 flex items-start gap-2 rounded-md border p-3">
								<Info className="text-muted-foreground mt-0.5 h-4 w-4 shrink-0" />
								<p className="text-muted-foreground text-sm">
									Cline accepts either credential. Fill in <strong>one</strong> of the two. A <strong>static API key</strong> is simpler for
									testing, or paste an <strong>OAuth refresh token</strong> from the WorkOS device flow.
								</p>
							</div>
							<FormField
								control={control}
								name="key.value"
								render={({ field }) => (
									<FormItem>
										<FormLabel>API Key (Optional if refresh token is provided)</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-cline-api-key"
												placeholder="api-key or env.CLINE_API_KEY"
												type="text"
												{...field}
											/>
										</FormControl>
										<FormDescription>Static Cline API key for testing or direct usage.</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.cline_key_config.refresh_token"
								render={({ field }) => (
									<FormItem>
										<FormLabel>Refresh Token {clineOAuthSuffix}</FormLabel>
										<FormDescription>The OAuth refresh token from the WorkOS device flow.</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-cline-refresh-token"
												placeholder="paste-refresh-token or env.CLINE_REFRESH_TOKEN"
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</div>
					)}

					<FormField
						control={control}
						name="key.cline_key_config.client_id"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Client ID (Optional)</FormLabel>
								<FormDescription>Leave blank for the built-in Cline client.</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-cline-client-id" placeholder="client_01K3A541FN8TA3EPPHTD2325AR" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
			{isCodeBuddy && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>Authentication Method</FormLabel>
						<Tabs
							value={codebuddyAuthType}
							onValueChange={(v) => {
								const t = v as "oauth" | "manual";
								setCodebuddyAuthType(t);
								form.setValue("key.codebuddy_key_config._auth_type", t, { shouldDirty: true });
							}}
						>
							<TabsList className="grid w-full grid-cols-2">
								<TabsTrigger data-testid="apikey-codebuddy-oauth-tab" value="oauth">
									CodeBuddy OAuth (Recommended)
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-codebuddy-manual-tab" value="manual">
									Manual Key
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>

					{codebuddyAuthType === "oauth" ? (
						<div className="bg-muted/20 space-y-3 rounded-md border p-4">
							<div className="flex items-center justify-between gap-2">
								<div>
									<div className="text-sm font-semibold">Connect with CodeBuddy (OAuth)</div>
									<p className="text-muted-foreground text-xs">
										Approve in your browser; Bifrost automatically exchanges and rotates the tokens. No manual key needed.
									</p>
								</div>
								<Button
									type="button"
									variant={
										codebuddyChallenge || hasCodeBuddyOAuthRefresh(form.watch("key.codebuddy_key_config.refresh_token"))
											? "outline"
											: "default"
									}
									size="sm"
									data-testid="codebuddy-oauth-connect-btn"
									onClick={handleCodeBuddyConnect}
									disabled={isStartingCodeBuddyFlow || codebuddyPolling}
								>
									{isStartingCodeBuddyFlow || codebuddyPolling ? (
										<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
									) : (
										<RefreshCw className="mr-2 h-3.5 w-3.5" />
									)}
									{codebuddyPolling
										? "Waiting for approval…"
										: hasCodeBuddyOAuthRefresh(form.watch("key.codebuddy_key_config.refresh_token"))
											? "Reconnect"
											: "Authenticate"}
								</Button>
							</div>
							{codebuddyError && <p className="text-destructive text-xs">{codebuddyError}</p>}
							{codebuddyChallenge && (
								<div className="space-y-2 rounded-md border p-3">
									<div className="flex items-center justify-between gap-2">
										<span className="text-muted-foreground text-xs">Waiting for browser authorization...</span>
										<span className="text-muted-foreground text-xs">expires in {codebuddyExpiresLeft}s</span>
									</div>
									<div className="flex flex-wrap items-center gap-2">
										<Button
											type="button"
											variant="secondary"
											size="sm"
											className="text-xs"
											data-testid="codebuddy-oauth-open-btn"
											onClick={() => window.open(codebuddyChallenge.auth_url, "_blank", "noopener,noreferrer")}
										>
											<ExternalLink className="mr-2 h-3.5 w-3.5" />
											Open authorization page
										</Button>
										<Button
											type="button"
											variant="outline"
											size="sm"
											className="text-xs"
											data-testid="codebuddy-oauth-copy-url-btn"
											onClick={async () => {
												await navigator.clipboard.writeText(codebuddyChallenge.auth_url);
												setCodebuddyCopied(true);
												setTimeout(() => setCodebuddyCopied(false), 2000);
											}}
										>
											{codebuddyCopied ? <Check className="mr-2 h-3.5 w-3.5 text-green-600" /> : <Copy className="mr-2 h-3.5 w-3.5" />}
											{codebuddyCopied ? "Copied!" : "Copy URL"}
										</Button>
									</div>
								</div>
							)}
							<FormField
								control={control}
								name="key.codebuddy_key_config.refresh_token"
								render={({ field }) => (
									<FormItem>
										<FormLabel>OAuth Refresh Token {codebuddyOAuthSuffix}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-codebuddy-refresh-token"
												placeholder="Auto-populated by Authenticate, or paste a CodeBuddy refresh token"
												{...field}
											/>
										</FormControl>
										<FormDescription>OAuth refresh token used to mint short-lived CodeBuddy access tokens automatically.</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
						</div>
					) : (
						<div className="space-y-4">
							<div className="bg-muted/50 flex items-start gap-2 rounded-md border p-3">
								<Info className="text-muted-foreground mt-0.5 h-4 w-4 shrink-0" />
								<p className="text-muted-foreground text-sm">
									CodeBuddy accepts either credential. Fill in <strong>one</strong> of the two. A <strong>static access token</strong> or
									paste an <strong>OAuth refresh token</strong> from the CLI flow.
								</p>
							</div>
							<FormField
								control={control}
								name="key.value"
								render={({ field }) => (
									<FormItem>
										<FormLabel>Access Token (API Key) {codebuddyKeySuffix}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-codebuddy-access-token"
												placeholder="access-token or env.CODEBUDDY_ACCESS_TOKEN"
												type="text"
												{...field}
											/>
										</FormControl>
										<FormDescription>Static CodeBuddy access token / API key for direct usage.</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.codebuddy_key_config.refresh_token"
								render={({ field }) => (
									<FormItem>
										<FormLabel>OAuth Refresh Token {codebuddyOAuthSuffix}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-codebuddy-manual-refresh-token"
												placeholder="refresh-token or env.CODEBUDDY_REFRESH_TOKEN"
												{...field}
											/>
										</FormControl>
										<FormDescription>Paste an OAuth refresh token from the CLI flow.</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
						</div>
					)}

					<FormField
						control={control}
						name="key.codebuddy_key_config.user_id"
						render={({ field }) => (
							<FormItem>
								<FormLabel>User ID (Optional)</FormLabel>
								<FormDescription>Leave blank to auto-detect from the token or profile.</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-codebuddy-user-id" placeholder="e.g. 12345678" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
			{isCodex && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>Authentication Method</FormLabel>
						<Tabs
							value={codexAuthType}
							onValueChange={(v) => {
								const t = v as "oauth" | "manual";
								setCodexAuthType(t);
								form.setValue("key.codex_key_config._auth_type", t, { shouldDirty: true });
							}}
						>
							<TabsList className="grid w-full grid-cols-2">
								<TabsTrigger data-testid="apikey-codex-oauth-tab" value="oauth">
									Codex OAuth (Recommended)
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-codex-manual-tab" value="manual">
									Manual Key
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>

					{codexAuthType === "oauth" ? (
						<div className="bg-muted/20 space-y-4 rounded-md border p-4">
							{Boolean(hasCodexOAuthRefresh(form.watch("key.codex_key_config.refresh_token")) || form.watch("key.value")?.value) ? (
								<div className="flex flex-col gap-3">
									<div className="flex items-center gap-3 rounded-md border border-green-200 bg-green-50 p-3 text-green-700 dark:border-green-800/40 dark:bg-green-950/40 dark:text-green-400">
										<CheckCircle2 className="h-5 w-5 shrink-0" />
										<div className="text-sm">
											<div className="font-semibold">ChatGPT Account Connected</div>
											<div className="mt-0.5 text-xs opacity-90">
												{form.watch("key.codex_key_config.account_id")?.value ? (
													<span>
														Workspace ID:{" "}
														<span className="font-mono font-medium">{form.watch("key.codex_key_config.account_id")?.value}</span>
													</span>
												) : (
													"OAuth Refresh Token loaded and auto-refreshed"
												)}
											</div>
										</div>
									</div>
									<div className="flex items-center gap-2">
										<Button
											type="button"
											variant="outline"
											size="sm"
											className="text-xs"
											onClick={() => {
												setCodexOAuthStarted(false);
												void handleCodexLogin();
											}}
											disabled={isFetchingCodexUrl || isExchangingCodex || isCopyingCodexUrl}
										>
											{isFetchingCodexUrl || isExchangingCodex || isCopyingCodexUrl ? (
												<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
											) : (
												<RefreshCw className="mr-2 h-3.5 w-3.5" />
											)}
											Reconnect / Switch ChatGPT Account
										</Button>
										<TooltipProvider>
											<Tooltip>
												<TooltipTrigger asChild>
													<Button
														type="button"
														variant="outline"
														size="sm"
														className="text-xs"
														onClick={handleCopyCodexLoginUrl}
														disabled={isFetchingCodexUrl || isExchangingCodex || isCopyingCodexUrl}
													>
														{isCopyingCodexUrl ? (
															<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
														) : hasCopiedCodexLink ? (
															<Check className="mr-2 h-3.5 w-3.5 text-green-600 dark:text-green-400" />
														) : (
															<Copy className="mr-2 h-3.5 w-3.5" />
														)}
														{hasCopiedCodexLink ? "Copied!" : "Copy Link"}
													</Button>
												</TooltipTrigger>
												<TooltipContent className="max-w-xs">
													<p>Copy a fresh Codex OAuth URL to open in your local browser.</p>
												</TooltipContent>
											</Tooltip>
										</TooltipProvider>
									</div>
								</div>
							) : !codexOAuthStarted ? (
								<div className="space-y-3">
									<p className="text-muted-foreground text-sm">
										Sign in with your ChatGPT account. Bifrost will automatically retrieve the OAuth tokens and discover your workspace.
									</p>
									<Button
										type="button"
										variant="default"
										data-testid="codex-oauth-login-btn"
										className="flex w-full items-center justify-center gap-2"
										onClick={() => void handleCodexLogin()}
										disabled={isFetchingCodexUrl || isExchangingCodex || isCopyingCodexUrl}
									>
										{isFetchingCodexUrl || isCopyingCodexUrl ? (
											<Loader2 className="h-4 w-4 animate-spin" />
										) : (
											<RefreshCw className="h-4 w-4" />
										)}
										Authenticate
									</Button>
								</div>
							) : (
								<div className="space-y-3">
									<div className="flex items-center justify-between gap-2">
										<div>
											<div className="text-sm font-semibold">Connect with Codex (OAuth)</div>
											<p className="text-muted-foreground text-xs">
												Approve in your browser, then paste the localhost redirect URL or code below. No manual key needed.
											</p>
										</div>
										<Button type="button" variant="outline" size="sm" data-testid="codex-oauth-waiting-btn" disabled>
											<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
											Waiting for authentication…
										</Button>
									</div>
									<div className="space-y-2 rounded-md border p-3">
										<div className="flex flex-wrap gap-2">
											<Button
												type="button"
												variant="outline"
												size="sm"
												className="text-xs"
												data-testid="codex-oauth-copy-link-btn"
												onClick={() => void handleCopyCodexLoginUrl()}
												disabled={isFetchingCodexUrl || isExchangingCodex || isCopyingCodexUrl}
											>
												{isCopyingCodexUrl ? (
													<Loader2 className="h-4 w-4 animate-spin" />
												) : hasCopiedCodexLink ? (
													<Check className="h-4 w-4 text-green-600 dark:text-green-400" />
												) : (
													<Copy className="h-4 w-4" />
												)}
												{hasCopiedCodexLink ? "Copied!" : "Copy link"}
											</Button>
										</div>
										<div className="flex gap-2">
											<Input
												placeholder="ac_... or http://localhost:1455/auth/callback?code=..."
												value={codexManualCode}
												onChange={(e) => {
													const val = e.target.value.trim();
													if (val.includes("code=")) {
														try {
															const urlObj = new URL(val.startsWith("http") ? val : `http://localhost:1455/auth/callback?${val}`);
															const c = urlObj.searchParams.get("code");
															if (c) {
																setCodexManualCode(c);
																const s = urlObj.searchParams.get("state");
																if (s) {
																	setCodexOAuthState(s);
																}
																return;
															}
														} catch {}
													}
													setCodexManualCode(val);
												}}
												className="text-xs"
											/>
											<Button
												type="button"
												variant="secondary"
												size="sm"
												onClick={() => completeCodexExchange(codexManualCode, codexOAuthState)}
												disabled={!codexManualCode.trim() || isExchangingCodex}
											>
												{isExchangingCodex ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : "Exchange"}
											</Button>
										</div>
									</div>
								</div>
							)}

							{codexAuthError && <p className="text-destructive mt-2 text-xs">{codexAuthError}</p>}
						</div>
					) : (
						<div className="space-y-4">
							<div className="bg-muted/50 flex items-start gap-2 rounded-md border p-3">
								<Info className="text-muted-foreground mt-0.5 h-4 w-4 shrink-0" />
								<p className="text-muted-foreground text-sm">
									Paste your Codex OAuth tokens below. The refresh token is required; the client ID defaults to the built-in Codex CLI
									client, and the account ID defaults to auto-discovery.
								</p>
							</div>
							<FormField
								control={control}
								name="key.codex_key_config.refresh_token"
								render={({ field }) => (
									<FormItem>
										<FormLabel>Refresh Token {codexOAuthSuffix}</FormLabel>
										<FormDescription>The OAuth refresh token from the Codex PKCE flow.</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-codex-refresh-token"
												placeholder="paste-refresh-token or env.CODEX_REFRESH_TOKEN"
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</div>
					)}

					<FormField
						control={control}
						name="key.codex_key_config.client_id"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Client ID (Optional)</FormLabel>
								<FormDescription>Leave blank for the built-in Codex CLI client.</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-codex-client-id" placeholder="app_EMoamEEZ73f0CkXaXp7hrann" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.codex_key_config.account_id"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Account ID (Optional)</FormLabel>
								<FormDescription>ChatGPT workspace ID. Leave blank to auto-resolve from the account.</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-codex-account-id" placeholder="1a3b5c7d-… or env.CODEX_ACCOUNT_ID" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
			{isZed && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>Authentication Method</FormLabel>
						<Tabs
							value={zedAuthType}
							onValueChange={(v) => {
								const t = v as "oauth" | "manual";
								setZedAuthType(t);
								form.setValue("key.zed_key_config._auth_type", t, { shouldDirty: true });
							}}
						>
							<TabsList className="grid w-full grid-cols-2">
								<TabsTrigger data-testid="apikey-zed-oauth-tab" value="oauth">
									Zed OAuth (Recommended)
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-zed-manual-tab" value="manual">
									Manual Key
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>

					{zedAuthType === "oauth" ? (
						<div className="bg-muted/20 space-y-3 rounded-md border p-4">
							<div className="flex items-center justify-between gap-2">
								<div>
									<div className="text-sm font-semibold">Connect with Zed</div>
									<p className="text-muted-foreground text-xs">
										Approve in your browser; Bifrost fills the user ID and access token in automatically. No manual key needed.
									</p>
								</div>
								<Button
									type="button"
									variant={
										zedChallenge ||
										hasZedCredentials(form.watch("key.zed_key_config.user_id"), form.watch("key.zed_key_config.access_token"))
											? "outline"
											: "default"
									}
									size="sm"
									data-testid="zed-oauth-connect-btn"
									onClick={handleZedConnect}
									disabled={isStartingZedFlow || zedPolling}
								>
									{isStartingZedFlow || zedPolling ? (
										<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
									) : (
										<RefreshCw className="mr-2 h-3.5 w-3.5" />
									)}
									{zedPolling
										? "Waiting for approval…"
										: hasZedCredentials(form.watch("key.zed_key_config.user_id"), form.watch("key.zed_key_config.access_token"))
											? "Reconnect"
											: "Authenticate"}
								</Button>
							</div>
							{zedError && <p className="text-destructive text-xs">{zedError}</p>}
							{zedChallenge && (
								<div className="space-y-2 rounded-md border p-3">
									<div className="flex items-center justify-between gap-2">
										<span className="text-muted-foreground text-xs">
											Sign in with Zed, then return here — the fields below fill in automatically.
										</span>
										<span className="text-muted-foreground text-xs">expires in {zedExpiresLeft}s</span>
									</div>
									<div className="flex flex-wrap gap-2">
										<Button type="button" variant="outline" size="sm" className="text-xs" asChild>
											<a href={zedChallenge.login_url} target="_blank" rel="noopener noreferrer" data-testid="zed-oauth-open-tab-btn">
												Open login tab
											</a>
										</Button>
										<Button
											type="button"
											variant="outline"
											size="sm"
											className="text-xs"
											data-testid="zed-oauth-copy-url-btn"
											onClick={() => void handleZedCopy()}
										>
											{zedCopied ? <Check className="mr-2 h-3.5 w-3.5 text-green-600" /> : <Copy className="mr-2 h-3.5 w-3.5" />}
											{zedCopied ? "Copied!" : "Copy URL"}
										</Button>
									</div>
									{zedPolling && <p className="text-muted-foreground text-xs">Checking approval every second…</p>}
									<p className="text-muted-foreground text-xs">
										Remote Bifrost? The login tab only works on this machine — paste the user ID and access token below instead.
									</p>
								</div>
							)}
						</div>
					) : (
						<div className="space-y-4">
							<div className="bg-muted/50 flex items-start gap-2 rounded-md border p-3">
								<Info className="text-muted-foreground mt-0.5 h-4 w-4 shrink-0" />
								<p className="text-muted-foreground text-sm">
									Zed needs a <strong>user ID + access token</strong> pair. Paste the values from your Zed login below.
								</p>
							</div>
							<div className="space-y-1.5">
								<Label>Zed Credentials</Label>
								<p className="text-muted-foreground text-sm">
									Paste the values from your Zed login. The access token is the raw JSON blob (
									<span className="font-mono">
										{"{"}"version":2,…{"}"}
									</span>
									) — paste it verbatim, exactly as Zed issued it.
								</p>
							</div>
							<FormField
								control={control}
								name="key.zed_key_config.user_id"
								render={({ field }) => (
									<FormItem>
										<FormLabel>User ID (Required)</FormLabel>
										<FormDescription>The numeric Zed user id, e.g. 123456.</FormDescription>
										<FormControl>
											<SecretVarInput data-testid="key-input-zed-user-id" placeholder="123456 or env.ZED_USER_ID" {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.zed_key_config.access_token"
								render={({ field }) => (
									<FormItem>
										<FormLabel>Access Token (Required)</FormLabel>
										<FormDescription>
											The raw JSON blob from Zed login (
											<span className="font-mono">
												{"{"}"version":2,…{"}"}
											</span>
											), pasted verbatim.
										</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-zed-access-token"
												placeholder='{"version":2,"id":"client_token_…","token":"…"} or env.ZED_ACCESS_TOKEN'
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</div>
					)}

					<FormField
						control={control}
						name="key.zed_key_config.system_id"
						render={({ field }) => (
							<FormItem>
								<FormLabel>System ID (Optional)</FormLabel>
								<FormDescription>Leave blank for the well-known Zed editor default.</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-zed-system-id" placeholder="3dfad06a-5c48-4c7b-a480-7ea86b311eb9" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.zed_key_config.organization_id"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Organization ID (Optional)</FormLabel>
								<FormDescription>Leave blank to use the default_organization_id from Zed.</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-zed-organization-id" placeholder="org_***" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
			{isTraycer && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>Authentication Method</FormLabel>
						<Tabs
							value={traycerAuthType}
							onValueChange={(v) => {
								const t = v as "oauth" | "manual";
								setTraycerAuthType(t);
								form.setValue("key.traycer_key_config._auth_type", t, { shouldDirty: true });
							}}
						>
							<TabsList className="grid w-full grid-cols-2">
								<TabsTrigger data-testid="apikey-traycer-oauth-tab" value="oauth">
									Traycer OAuth (Recommended)
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-traycer-manual-tab" value="manual">
									Manual Token
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>

					{traycerAuthType === "oauth" ? (
						<div className="bg-muted/20 space-y-3 rounded-md border p-4">
							<div className="flex items-center justify-between gap-2">
								<div>
									<div className="text-sm font-semibold">Connect with Traycer (OAuth)</div>
									<p className="text-muted-foreground text-xs">
										Approve in your browser; Bifrost automatically retrieves and manages the access and refresh tokens.
									</p>
								</div>
								<Button
									type="button"
									variant={
										traycerChallenge || hasTraycerOAuthRefresh(form.watch("key.traycer_key_config.refresh_token")) ? "outline" : "default"
									}
									size="sm"
									data-testid="traycer-oauth-connect-btn"
									onClick={handleTraycerConnect}
									disabled={isStartingTraycerFlow || traycerPolling}
								>
									{isStartingTraycerFlow || traycerPolling ? (
										<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
									) : (
										<RefreshCw className="mr-2 h-3.5 w-3.5" />
									)}
									{traycerPolling
										? "Waiting for approval…"
										: hasTraycerOAuthRefresh(form.watch("key.traycer_key_config.refresh_token"))
											? "Reconnect"
											: "Authenticate"}
								</Button>
							</div>
							{traycerError && <p className="text-destructive text-xs">{traycerError}</p>}
							{traycerChallenge && (
								<div className="space-y-2 rounded-md border p-3">
									<div className="flex items-center justify-between gap-2">
										<span className="text-xs font-medium">
											User code:{" "}
											<span data-testid="traycer-oauth-user-code" className="font-mono text-sm">
												{traycerChallenge.user_code}
											</span>
										</span>
										<span className="text-muted-foreground text-xs">expires in {traycerExpiresLeft}s</span>
									</div>
									<div className="flex flex-wrap gap-2">
										<Button type="button" variant="outline" size="sm" className="text-xs" asChild>
											<a
												href={traycerChallenge.verification_uri_complete}
												target="_blank"
												rel="noopener noreferrer"
												data-testid="traycer-oauth-open-tab-btn"
											>
												Open approval tab
											</a>
										</Button>
										<Button
											type="button"
											variant="outline"
											size="sm"
											className="text-xs"
											data-testid="traycer-oauth-copy-url-btn"
											onClick={() => void handleTraycerCopy("url")}
										>
											{traycerCopied === "url" ? (
												<Check className="mr-2 h-3.5 w-3.5 text-green-600" />
											) : (
												<Copy className="mr-2 h-3.5 w-3.5" />
											)}
											{traycerCopied === "url" ? "Copied!" : "Copy URL"}
										</Button>
										<Button
											type="button"
											variant="outline"
											size="sm"
											className="text-xs"
											data-testid="traycer-oauth-copy-code-btn"
											onClick={() => void handleTraycerCopy("code")}
										>
											{traycerCopied === "code" ? (
												<Check className="mr-2 h-3.5 w-3.5 text-green-600" />
											) : (
												<Copy className="mr-2 h-3.5 w-3.5" />
											)}
											{traycerCopied === "code" ? "Copied!" : "Copy code"}
										</Button>
									</div>
									{traycerPolling && <p className="text-muted-foreground text-xs">Checking approval every 5 seconds…</p>}
								</div>
							)}
							<FormField
								control={control}
								name="key.traycer_key_config.refresh_token"
								render={({ field }) => (
									<FormItem>
										<FormLabel>OAuth Refresh Token {traycerOAuthSuffix}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-traycer-refresh-token"
												placeholder="Auto-populated by Authenticate, or paste a Traycer refresh token"
												{...field}
											/>
										</FormControl>
										<FormDescription>OAuth refresh token used to mint short-lived Traycer access tokens automatically.</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
						</div>
					) : (
						<div className="space-y-4">
							<div className="bg-muted/50 flex items-start gap-2 rounded-md border p-3">
								<Info className="text-muted-foreground mt-0.5 h-4 w-4 shrink-0" />
								<p className="text-muted-foreground text-sm">
									Traycer accepts a <strong>static Bearer access token</strong> or an <strong>OAuth refresh token</strong>. Fill in at least
									one credential.
								</p>
							</div>
							<FormField
								control={control}
								name="key.value"
								render={({ field }) => (
									<FormItem>
										<FormLabel>Access Token (API Key) {traycerKeySuffix}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-traycer-access-token"
												placeholder="Traycer Bearer access token or env.TRAYCER_API_KEY"
												type="text"
												{...field}
											/>
										</FormControl>
										<FormDescription>Static Traycer access token for direct API calls.</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.traycer_key_config.refresh_token"
								render={({ field }) => (
									<FormItem>
										<FormLabel>OAuth Refresh Token (Optional)</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-traycer-manual-refresh-token"
												placeholder="refresh-token or env.TRAYCER_REFRESH_TOKEN"
												{...field}
											/>
										</FormControl>
										<FormDescription>Optional refresh token used to renew expired access tokens.</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
						</div>
					)}

					<FormField
						control={control}
						name="key.traycer_key_config.account_context"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Account Context (Optional)</FormLabel>
								<FormDescription>Account context header sent to Traycer (defaults to PERSONAL).</FormDescription>
								<FormControl>
									<Input data-testid="key-input-traycer-account-context" placeholder="PERSONAL" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
			{isKiro && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>Authentication Method</FormLabel>
						<Tabs
							value={kiroAuthType}
							onValueChange={(v) => {
								const t = v as "oauth" | "manual";
								setKiroAuthType(t);
								form.setValue("key.kiro_key_config._auth_type", t, { shouldDirty: true });
							}}
						>
							<TabsList className="grid w-full grid-cols-2">
								<TabsTrigger data-testid="apikey-kiro-oauth-tab" value="oauth">
									Kiro OAuth (Recommended)
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-kiro-manual-tab" value="manual">
									Manual Token
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>

					{kiroAuthType === "oauth" ? (
						<div className="bg-muted/20 space-y-3 rounded-md border p-4">
							<div className="flex items-center justify-between gap-2">
								<div>
									<div className="text-sm font-semibold">Connect with Kiro (OAuth PKCE)</div>
									<p className="text-muted-foreground text-xs">
										Sign in via app.kiro.dev; Bifrost listens on the local callback or lets you paste the redirect URL below.
									</p>
								</div>
								<Button
									type="button"
									variant={kiroChallenge || hasKiroOAuthRefresh(form.watch("key.kiro_key_config.refresh_token")) ? "outline" : "default"}
									size="sm"
									data-testid="kiro-oauth-connect-btn"
									onClick={handleKiroConnect}
									disabled={isStartingKiroFlow || kiroPolling}
								>
									{isStartingKiroFlow || kiroPolling ? (
										<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
									) : (
										<RefreshCw className="mr-2 h-3.5 w-3.5" />
									)}
									{kiroPolling
										? "Waiting for sign-in…"
										: hasKiroOAuthRefresh(form.watch("key.kiro_key_config.refresh_token"))
											? "Reconnect"
											: "Authenticate"}
								</Button>
							</div>
							{kiroError && <p className="text-destructive text-xs">{kiroError}</p>}
							{kiroChallenge && (
								<div className="space-y-3 rounded-md border p-3">
									<div className="flex items-center justify-between gap-2">
										<span className="text-xs font-medium">Complete sign-in in the opened browser tab</span>
										<span className="text-muted-foreground text-xs">expires in {kiroExpiresLeft}s</span>
									</div>
									<div className="flex flex-wrap gap-2">
										<Button type="button" variant="outline" size="sm" className="text-xs" asChild>
											<a href={kiroChallenge.auth_url} target="_blank" rel="noopener noreferrer" data-testid="kiro-oauth-open-tab-btn">
												Open sign-in tab
											</a>
										</Button>
										<Button
											type="button"
											variant="outline"
											size="sm"
											className="text-xs"
											data-testid="kiro-oauth-copy-url-btn"
											onClick={() => void handleKiroCopyUrl()}
										>
											{kiroCopied ? <Check className="mr-2 h-3.5 w-3.5 text-green-600" /> : <Copy className="mr-2 h-3.5 w-3.5" />}
											{kiroCopied ? "Copied!" : "Copy URL"}
										</Button>
									</div>
									<div className="space-y-1.5">
										<FormLabel className="text-xs">Remote fallback: paste redirect URL</FormLabel>
										<div className="flex gap-2">
											<Input
												data-testid="kiro-oauth-callback-url-input"
												placeholder="http://127.0.0.1:.../oauth/callback?code=...&state=..."
												value={kiroCallbackUrl}
												onChange={(e) => setKiroCallbackUrl(e.target.value)}
												className="h-8 text-xs"
											/>
											<Button
												type="button"
												variant="secondary"
												size="sm"
												data-testid="kiro-oauth-exchange-btn"
												onClick={() => void handleKiroExchange()}
												disabled={isExchangingKiroCode || !kiroCallbackUrl.trim()}
											>
												{isExchangingKiroCode ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : "Exchange"}
											</Button>
										</div>
									</div>
									{kiroPolling && <p className="text-muted-foreground text-xs">Listening for local callback every 2 seconds…</p>}
								</div>
							)}
							<FormField
								control={control}
								name="key.kiro_key_config.refresh_token"
								render={({ field }) => (
									<FormItem>
										<FormLabel>OAuth Refresh Token {kiroOAuthSuffix}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-kiro-refresh-token"
												placeholder="Auto-populated by Authenticate, or paste a Kiro refresh token"
												{...field}
											/>
										</FormControl>
										<FormDescription>OAuth refresh token used to mint short-lived Kiro access tokens automatically.</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
						</div>
					) : (
						<div className="space-y-4">
							<div className="bg-muted/50 flex items-start gap-2 rounded-md border p-3">
								<Info className="text-muted-foreground mt-0.5 h-4 w-4 shrink-0" />
								<p className="text-muted-foreground text-sm">
									Kiro accepts a <strong>static Bearer access token</strong> or an <strong>OAuth refresh token</strong>. Fill in at least
									one credential.
								</p>
							</div>
							<FormField
								control={control}
								name="key.value"
								render={({ field }) => (
									<FormItem>
										<FormLabel>Access Token (API Key) {kiroKeySuffix}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-kiro-access-token"
												placeholder="Kiro Bearer access token or env.KIRO_ACCESS_TOKEN"
												type="text"
												{...field}
											/>
										</FormControl>
										<FormDescription>Static Kiro access token for direct API calls.</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name="key.kiro_key_config.refresh_token"
								render={({ field }) => (
									<FormItem>
										<FormLabel>OAuth Refresh Token (Optional)</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="key-input-kiro-manual-refresh-token"
												placeholder="refresh-token or env.KIRO_REFRESH_TOKEN"
												{...field}
											/>
										</FormControl>
										<FormDescription>Optional refresh token used to renew expired access tokens.</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
						</div>
					)}

					<FormField
						control={control}
						name="key.kiro_key_config.profile_arn"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Profile ARN (Optional)</FormLabel>
								<FormDescription>AWS CodeWhisperer / Kiro profile ARN returned by OAuth.</FormDescription>
								<FormControl>
									<Input data-testid="key-input-kiro-profile-arn" placeholder="arn:aws:codewhisperer:us-east-1:..." {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
			{isGeminiWeb && (
				<div className="space-y-4">
					<Separator />
					<FormField
						control={control}
						name="key.gemini_web_key_config.cookies"
						render={({ field }) => (
							<FormItem className="px-0.5">
								<FormLabel>Google Session Cookies</FormLabel>
								<FormDescription>
									Paste Google session cookies from <code>gemini.google.com</code> (raw <code>Cookie</code> header, Cookie-Editor JSON, or{" "}
									<code>gsb</code> account JSON). Must include <code>__Secure-1PSID</code> or <code>SID</code>.
								</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid="apikey-gemini-web-cookies-input"
										variant="textarea"
										rows={4}
										placeholder="__Secure-1PSID=...; __Secure-1PSIDTS=...; SID=... (or Cookie-Editor JSON / env.GEMINI_WEB_COOKIES)"
										inputClassName="font-mono text-sm"
										{...field}
									/>
								</FormControl>
								{isRedacted(field.value?.value ?? "") && (
									<div className="text-muted-foreground mt-1 flex items-center gap-1 text-xs">
										<Info className="h-3 w-3" />
										<span>{t("providers.keys.credsStoredSecurely")}</span>
									</div>
								)}
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.gemini_web_key_config.temporary"
						render={({ field }) => (
							<FormItem className="flex flex-row items-center justify-between rounded-md border p-3">
								<div className="space-y-0.5 pr-4">
									<FormLabel>Temporary Chat (Incognito)</FormLabel>
									<FormDescription>
										When enabled, chats sent through this account use Gemini Web Temporary Chat and are not saved to{" "}
										<code>gemini.google.com</code> history.
									</FormDescription>
								</div>
								<FormControl>
									<Switch
										data-testid="apikey-gemini-web-temporary-switch"
										checked={Boolean(field.value)}
										onCheckedChange={field.onChange}
									/>
								</FormControl>
							</FormItem>
						)}
					/>
				</div>
			)}
			{isModal && (
				<div className="space-y-4">
					<Separator />
					<div className="bg-muted/50 flex items-start gap-2 rounded-md border p-3">
						<Info className="text-muted-foreground mt-0.5 h-4 w-4 shrink-0" />
						<p className="text-muted-foreground text-sm">
							Each Modal key targets <strong>exactly one deployment</strong> (one model on its own host). <strong>Model</strong> is the
							identifier sent in the request body (e.g. <code>deepseek-ai/DeepSeek-V4.1-Flash</code>); <strong>Endpoint model</strong> is
							the host segment baked into the deployment name (e.g. <code>deepseek-v4-1-flash</code>) used verbatim in{" "}
							<code>&lt;username&gt;--ep-&lt;endpoint_model&gt;-server.&lt;region&gt;.modal.direct</code>. They may differ — both are stored
							as-is and never derived from each other. The same proxy credential value may be reused across keys with different names. The
							key&apos;s <strong>models</strong> list must contain exactly this model.
						</p>
					</div>
					<FormField
						control={control}
						name="key.modal_key_config.model"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Model (Required)</FormLabel>
								<FormDescription>The model identifier sent in the request body.</FormDescription>
								<FormControl>
									<Input
										data-testid="key-input-modal-model"
										placeholder="deepseek-ai/DeepSeek-V4.1-Flash"
										{...field}
										value={typeof field.value === "string" ? field.value : ""}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.modal_key_config.endpoint_model"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Endpoint Model (Required)</FormLabel>
								<FormDescription>The host segment of the deployment name, used verbatim in the endpoint URL.</FormDescription>
								<FormControl>
									<Input
										data-testid="key-input-modal-endpoint-model"
										placeholder="deepseek-v4-1-flash"
										{...field}
										value={typeof field.value === "string" ? field.value : ""}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.modal_key_config.username"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Username (Required)</FormLabel>
								<FormDescription>Modal workspace username/namespace owning the deployment.</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid="key-input-modal-username"
										placeholder="your-modal-username or env.MODAL_USERNAME"
										{...field}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name="key.modal_key_config.region"
						render={({ field }) => (
							<FormItem>
								<FormLabel>Region (Optional, defaults to us-west)</FormLabel>
								<FormDescription>Modal region of the deployment. Leave blank for us-west.</FormDescription>
								<FormControl>
									<SecretVarInput data-testid="key-input-modal-region" placeholder="us-west or env.MODAL_REGION" {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
			{(isSGL || isDeepseek || isFireworks || isVLLM) && (
				<div className="space-y-4">
					<FormField
						control={control}
						name="key.use_anthropic_endpoints"
						render={({ field }) => (
							<FormItem className="flex flex-row items-center justify-between rounded-sm border p-2">
								<div className="space-y-1.5">
									<FormLabel htmlFor="use-anthropic-endpoints-alias-override-switch">{t("providers.keys.useAnthropicEndpoints")}</FormLabel>
									<FormDescription>{t("providers.keys.useAnthropicEndpointsHelp")}</FormDescription>
								</div>
								<FormControl>
									<Switch
										id="use-anthropic-endpoints-alias-override-switch"
										checked={field.value ?? false}
										onCheckedChange={field.onChange}
									/>
								</FormControl>
							</FormItem>
						)}
					/>
				</div>
			)}
			{isBedrock && (
				<div className="space-y-4">
					<FormField
						control={control}
						name="key.use_openai_endpoints"
						render={({ field }) => (
							<FormItem className="flex flex-row items-center justify-between rounded-sm border p-2">
								<div className="space-y-1.5">
									<FormLabel htmlFor="use-openai-endpoints-switch">{t("providers.keys.useOpenaiEndpoints")}</FormLabel>
									<FormDescription>{t("providers.keys.useOpenaiEndpointsHelp")}</FormDescription>
								</div>
								<FormControl>
									<Switch
										id="use-openai-endpoints-switch"
										data-testid="key-switch-bedrock-use-openai-endpoints"
										checked={field.value ?? false}
										onCheckedChange={field.onChange}
									/>
								</FormControl>
							</FormItem>
						)}
					/>
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>{t("providers.keys.authMethod")}</FormLabel>
						<Tabs
							value={bedrockAuthType}
							onValueChange={(v) => {
								setBedrockAuthType(v as "iam_role" | "explicit" | "api_key");
								form.setValue("key.bedrock_key_config._auth_type", v, { shouldDirty: true, shouldValidate: true });
								if (v === "iam_role") {
									// Clear explicit credentials and API key when switching to IAM Role
									form.setValue("key.bedrock_key_config.access_key", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_key_config.secret_key", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_key_config.session_token", undefined, { shouldDirty: true });
									form.setValue("key.value", undefined, { shouldDirty: true });
								} else if (v === "explicit") {
									// Clear API key when switching to Explicit Credentials
									form.setValue("key.value", undefined, { shouldDirty: true });
								} else if (v === "api_key") {
									// Clear AWS credentials and assume-role fields when switching to API Key
									form.setValue("key.bedrock_key_config.access_key", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_key_config.secret_key", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_key_config.session_token", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_key_config.role_arn", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_key_config.external_id", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_key_config.session_name", undefined, { shouldDirty: true });
								}
							}}
						>
							<TabsList className="flex w-full justify-start">
								<TabsTrigger data-testid="apikey-bedrock-iam-role-tab" value="iam_role">
									{t("providers.keys.iamRoleInherited")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-bedrock-explicit-credentials-tab" value="explicit">
									{t("providers.keys.explicitCredentials")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-bedrock-api-key-tab" value="api_key">
									{t("providers.apiKey")}
								</TabsTrigger>
							</TabsList>
						</Tabs>
						{bedrockAuthType === "iam_role" && <p className="text-muted-foreground text-sm">{t("providers.keys.iamRoleHelp")}</p>}
						{bedrockAuthType === "api_key" && <p className="text-muted-foreground text-sm">{t("providers.keys.bearerApiKeyHelp")}</p>}
					</div>

					{bedrockAuthType === "explicit" && (
						<>
							<FormField
								control={control}
								name={`key.bedrock_key_config.access_key`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.accessKeyRequired")}</FormLabel>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.awsAccessKeyPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.bedrock_key_config.secret_key`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.secretKeyRequired")}</FormLabel>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.awsSecretKeyPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.bedrock_key_config.session_token`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.sessionTokenOptional")}</FormLabel>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.awsSessionTokenPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</>
					)}

					{bedrockAuthType === "api_key" && (
						<FormField
							control={control}
							name={`key.value`}
							render={({ field }) => (
								<FormItem>
									<FormLabel>{t("providers.apiKey")}</FormLabel>
									<FormControl>
										<SecretVarInput
											data-testid="apikey-bedrock-api-key-input"
											placeholder={t("providers.keys.bedrockApiKeyPlaceholder")}
											type="text"
											{...field}
										/>
									</FormControl>
									<FormMessage />
								</FormItem>
							)}
						/>
					)}

					<FormField
						control={control}
						name={`key.bedrock_key_config.region`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.regionRequired")}</FormLabel>
								<FormControl>
									<SecretVarInput placeholder={t("providers.keys.awsRegionPlaceholder")} {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					<FormField
						control={control}
						name={`key.bedrock_key_config.project_id`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.mantleProjectIdOptional")}</FormLabel>
								<FormDescription>{t("providers.keys.mantleProjectIdHelp")}</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid="apikey-bedrock-project-id-input"
										placeholder={t("providers.keys.projectIdPlaceholder")}
										{...field}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					{bedrockAuthType !== "api_key" && (
						<>
							<FormField
								control={control}
								name={`key.bedrock_key_config.role_arn`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.assumeRoleArnOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.assumeRoleHelp")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-bedrock-role-arn-input"
												placeholder={t("providers.keys.roleArnPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.bedrock_key_config.external_id`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.externalIdOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.externalIdHelp")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-bedrock-external-id-input"
												placeholder={t("providers.keys.externalIdPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.bedrock_key_config.session_name`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.sessionNameOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.sessionNameHelp")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-bedrock-session-name-input"
												placeholder={t("providers.keys.sessionNamePlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</>
					)}
					<FormField
						control={control}
						name={`key.bedrock_key_config.arn`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.arnOptional")}</FormLabel>
								<FormControl>
									<SecretVarInput placeholder={t("providers.keys.arnPlaceholder")} {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>
					{supportsBatchAPI && (
						<FormField
							control={control}
							name={`key.bedrock_key_config.batch_role_arn`}
							render={({ field }) => (
								<FormItem>
									<FormLabel>{t("providers.keys.batchRoleArnOptional")}</FormLabel>
									<FormDescription>{t("providers.keys.batchRoleArnHelp")}</FormDescription>
									<FormControl>
										<SecretVarInput
											data-testid="apikey-bedrock-batch-role-arn-input"
											placeholder={t("providers.keys.batchRoleArnPlaceholder")}
											{...field}
										/>
									</FormControl>
									<FormMessage />
								</FormItem>
							)}
						/>
					)}
					{supportsBatchAPI && <BatchAPIFormField control={control} form={form} />}
					<VPCEndpointsFormField control={control} configKey="key.bedrock_key_config" services={BEDROCK_VPC_ENDPOINT_SERVICES} />
				</div>
			)}

			{isBedrockMantle && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>{t("providers.keys.authMethod")}</FormLabel>
						<Tabs
							value={bedrockMantleAuthType}
							onValueChange={(v) => {
								setBedrockMantleAuthType(v as "iam_role" | "explicit" | "api_key");
								form.setValue("key.bedrock_mantle_key_config._auth_type", v, { shouldDirty: true, shouldValidate: true });
								if (v === "iam_role") {
									// Clear explicit credentials and API key when switching to IAM Role
									form.setValue("key.bedrock_mantle_key_config.access_key", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_mantle_key_config.secret_key", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_mantle_key_config.session_token", undefined, { shouldDirty: true });
									form.setValue("key.value", undefined, { shouldDirty: true });
								} else if (v === "explicit") {
									// Clear API key when switching to Explicit Credentials
									form.setValue("key.value", undefined, { shouldDirty: true });
								} else if (v === "api_key") {
									// Clear AWS credentials and assume-role fields when switching to API Key
									form.setValue("key.bedrock_mantle_key_config.access_key", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_mantle_key_config.secret_key", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_mantle_key_config.session_token", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_mantle_key_config.role_arn", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_mantle_key_config.external_id", undefined, { shouldDirty: true });
									form.setValue("key.bedrock_mantle_key_config.session_name", undefined, { shouldDirty: true });
								}
							}}
						>
							<TabsList className="flex w-full justify-start">
								<TabsTrigger data-testid="apikey-bedrock-mantle-iam-role-tab" value="iam_role">
									{t("providers.keys.iamRoleInherited")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-bedrock-mantle-explicit-credentials-tab" value="explicit">
									{t("providers.keys.explicitCredentials")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-bedrock-mantle-api-key-tab" value="api_key">
									{t("providers.apiKey")}
								</TabsTrigger>
							</TabsList>
						</Tabs>
						{bedrockMantleAuthType === "iam_role" && <p className="text-muted-foreground text-sm">{t("providers.keys.iamRoleHelp")}</p>}
						{bedrockMantleAuthType === "api_key" && <p className="text-muted-foreground text-sm">{t("providers.keys.mantleApiKeyHelp")}</p>}
					</div>

					{bedrockMantleAuthType === "explicit" && (
						<>
							<FormField
								control={control}
								name={`key.bedrock_mantle_key_config.access_key`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.accessKeyRequired")}</FormLabel>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.awsAccessKeyPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.bedrock_mantle_key_config.secret_key`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.secretKeyRequired")}</FormLabel>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.awsSecretKeyPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.bedrock_mantle_key_config.session_token`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.sessionTokenOptional")}</FormLabel>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.awsSessionTokenPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</>
					)}

					{bedrockMantleAuthType === "api_key" && (
						<FormField
							control={control}
							name={`key.value`}
							render={({ field }) => (
								<FormItem>
									<FormLabel>{t("providers.apiKey")}</FormLabel>
									<FormControl>
										<SecretVarInput
											data-testid="apikey-bedrock-mantle-api-key-input"
											placeholder={t("providers.keys.bedrockMantleApiKeyPlaceholder")}
											type="text"
											{...field}
										/>
									</FormControl>
									<FormMessage />
								</FormItem>
							)}
						/>
					)}

					<FormField
						control={control}
						name={`key.bedrock_mantle_key_config.region`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.regionRequired")}</FormLabel>
								<FormControl>
									<SecretVarInput placeholder={t("providers.keys.awsRegionPlaceholder")} {...field} />
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>

					<FormField
						control={control}
						name={`key.bedrock_mantle_key_config.project_id`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.projectIdOptional")}</FormLabel>
								<FormDescription>{t("providers.keys.mantleProjectHelp")}</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid="apikey-bedrock-mantle-project-id-input"
										placeholder={t("providers.keys.projectIdPlaceholder")}
										{...field}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>

					{bedrockMantleAuthType !== "api_key" && (
						<>
							<FormField
								control={control}
								name={`key.bedrock_mantle_key_config.role_arn`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.assumeRoleArnOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.assumeRoleHelp")}</FormDescription>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.roleArnPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.bedrock_mantle_key_config.external_id`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.externalIdOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.externalIdHelpPeriod")}</FormDescription>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.externalIdPlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.bedrock_mantle_key_config.session_name`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.sessionNameOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.sessionNameHelpPeriod")}</FormDescription>
										<FormControl>
											<SecretVarInput placeholder={t("providers.keys.sessionNamePlaceholder")} {...field} />
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</>
					)}
					<VPCEndpointsFormField
						control={control}
						configKey="key.bedrock_mantle_key_config"
						services={BEDROCK_VPC_ENDPOINT_SERVICES.filter((s) => s.name === "mantle")}
					/>
				</div>
			)}
			{isSageMaker && (
				<div className="space-y-4" data-testid="apikey-sagemaker-section">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>{t("providers.keys.authMethod")}</FormLabel>
						<Tabs
							value={sageMakerAuthType}
							onValueChange={(v) => {
								setSageMakerAuthType(v as "iam_role" | "explicit" | "api_key");
								form.setValue("key.sagemaker_key_config._auth_type", v, { shouldDirty: true, shouldValidate: true });
								if (v === "iam_role") {
									// Clear explicit credentials and the pre-minted token when switching to the default chain (an empty value, not undefined: updates keep omitted fields)
									form.setValue("key.sagemaker_key_config.access_key", undefined, { shouldDirty: true });
									form.setValue("key.sagemaker_key_config.secret_key", undefined, { shouldDirty: true });
									form.setValue("key.sagemaker_key_config.session_token", undefined, { shouldDirty: true });
									form.setValue("key.value", { value: "", ref: "" }, { shouldDirty: true });
								} else if (v === "explicit") {
									form.setValue("key.value", { value: "", ref: "" }, { shouldDirty: true });
								} else if (v === "api_key") {
									// A pre-minted token carries its own identity: clear AWS credentials and assume-role fields
									form.setValue("key.sagemaker_key_config.access_key", undefined, { shouldDirty: true });
									form.setValue("key.sagemaker_key_config.secret_key", undefined, { shouldDirty: true });
									form.setValue("key.sagemaker_key_config.session_token", undefined, { shouldDirty: true });
									form.setValue("key.sagemaker_key_config.role_arn", undefined, { shouldDirty: true });
									form.setValue("key.sagemaker_key_config.external_id", undefined, { shouldDirty: true });
									form.setValue("key.sagemaker_key_config.session_name", undefined, { shouldDirty: true });
								}
							}}
						>
							<TabsList className="flex w-full justify-start">
								<TabsTrigger data-testid="apikey-sagemaker-iam-role-tab" value="iam_role">
									{t("providers.keys.iamRoleInherited")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-sagemaker-explicit-credentials-tab" value="explicit">
									{t("providers.keys.explicitCredentials")}
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-sagemaker-api-key-tab" value="api_key">
									{t("providers.keys.bearerToken")}
								</TabsTrigger>
							</TabsList>
						</Tabs>
						{sageMakerAuthType === "iam_role" && (
							<p className="text-muted-foreground text-sm">{t("providers.keys.sagemakerIamRoleHelp")}</p>
						)}
						{sageMakerAuthType === "explicit" && (
							<p className="text-muted-foreground text-sm">{t("providers.keys.sagemakerExplicitHelp")}</p>
						)}
						{sageMakerAuthType === "api_key" && <p className="text-muted-foreground text-sm">{t("providers.keys.sagemakerApiKeyHelp")}</p>}
					</div>

					{sageMakerAuthType === "explicit" && (
						<>
							<FormField
								control={control}
								name={`key.sagemaker_key_config.access_key`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.accessKeyRequired")}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-sagemaker-access-key-input"
												placeholder={t("providers.keys.awsAccessKeyPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.sagemaker_key_config.secret_key`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.secretKeyRequired")}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-sagemaker-secret-key-input"
												placeholder={t("providers.keys.awsSecretKeyPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.sagemaker_key_config.session_token`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.sessionTokenOptional")}</FormLabel>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-sagemaker-session-token-input"
												placeholder={t("providers.keys.awsSessionTokenPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</>
					)}

					{sageMakerAuthType === "api_key" && (
						<FormField
							control={control}
							name={`key.value`}
							render={({ field }) => (
								<FormItem>
									<FormLabel>{t("providers.keys.bearerToken")}</FormLabel>
									<FormControl>
										<SecretVarInput
											data-testid="apikey-sagemaker-api-key-input"
											placeholder={t("providers.keys.sagemakerBearerPlaceholder")}
											type="text"
											{...field}
										/>
									</FormControl>
									<FormMessage />
								</FormItem>
							)}
						/>
					)}

					<FormField
						control={control}
						name={`key.sagemaker_key_config.region`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>{t("providers.keys.regionRequired")}</FormLabel>
								<FormDescription>{t("providers.keys.sagemakerRegionHelp")}</FormDescription>
								<FormControl>
									<SecretVarInput
										data-testid="apikey-sagemaker-region-input"
										placeholder={t("providers.keys.awsRegionPlaceholder")}
										{...field}
									/>
								</FormControl>
								<FormMessage />
							</FormItem>
						)}
					/>

					{sageMakerAuthType !== "api_key" && (
						<>
							<FormField
								control={control}
								name={`key.sagemaker_key_config.role_arn`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.assumeRoleArnOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.sagemakerAssumeRoleHelp")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-sagemaker-role-arn-input"
												placeholder={t("providers.keys.roleArnPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.sagemaker_key_config.external_id`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.externalIdOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.externalIdHelpPeriod")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-sagemaker-external-id-input"
												placeholder={t("providers.keys.externalIdPlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
							<FormField
								control={control}
								name={`key.sagemaker_key_config.session_name`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>{t("providers.keys.sessionNameOptional")}</FormLabel>
										<FormDescription>{t("providers.keys.sessionNameHelpPeriod")}</FormDescription>
										<FormControl>
											<SecretVarInput
												data-testid="apikey-sagemaker-session-name-input"
												placeholder={t("providers.keys.sessionNamePlaceholder")}
												{...field}
											/>
										</FormControl>
										<FormMessage />
									</FormItem>
								)}
							/>
						</>
					)}
					<VPCEndpointsFormField control={control} configKey="key.sagemaker_key_config" services={SAGEMAKER_VPC_ENDPOINT_SERVICES} />
				</div>
			)}

			{isAntigravity && (
				<div className="space-y-4">
					<Separator className="my-6" />
					<div className="space-y-2">
						<FormLabel>Authentication Method</FormLabel>
						<Tabs
							value={antigravityAuthType}
							onValueChange={(v) => {
								const t = v as "oauth" | "manual";
								setAntigravityAuthType(t);
								form.setValue("key.antigravity_key_config._auth_type", t, { shouldDirty: true });
							}}
						>
							<TabsList className="grid w-full grid-cols-2">
								<TabsTrigger data-testid="apikey-antigravity-oauth-tab" value="oauth">
									Google OAuth (Recommended)
								</TabsTrigger>
								<TabsTrigger data-testid="apikey-antigravity-manual-tab" value="manual">
									Manual Key / JSON
								</TabsTrigger>
							</TabsList>
						</Tabs>
					</div>

					{antigravityAuthType === "oauth" ? (
						<div className="bg-muted/20 space-y-4 rounded-md border p-4">
							{Boolean(
								hasAntigravityOAuthRefresh(form.watch("key.antigravity_key_config.refresh_token")) || form.watch("key.value")?.value,
							) ? (
								<div className="flex flex-col gap-3">
									<div className="flex items-center gap-3 rounded-md border border-green-200 bg-green-50 p-3 text-green-700 dark:border-green-800/40 dark:bg-green-950/40 dark:text-green-400">
										<CheckCircle2 className="h-5 w-5 shrink-0" />
										<div className="text-sm">
											<div className="font-semibold">Google Account Connected</div>
											<div className="mt-0.5 text-xs opacity-90">
												{form.watch("key.antigravity_key_config.project_id")?.value ? (
													<span>
														Google Cloud Project ID:{" "}
														<span className="font-mono font-medium">{form.watch("key.antigravity_key_config.project_id")?.value}</span>
													</span>
												) : (
													"OAuth Refresh Token loaded and auto-refreshed"
												)}
											</div>
										</div>
									</div>
									<div className="flex items-center gap-2">
										<Button
											type="button"
											variant="outline"
											size="sm"
											className="text-xs"
											onClick={() => {
												setAntigravityAuthStarted(false);
												void handleGoogleLogin();
											}}
											disabled={isFetchingUrl || isExchanging || isCopyingUrl}
										>
											{isFetchingUrl || isExchanging || isCopyingUrl ? (
												<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
											) : (
												<RefreshCw className="mr-2 h-3.5 w-3.5" />
											)}
											Reconnect / Switch Google Account
										</Button>
										<TooltipProvider>
											<Tooltip>
												<TooltipTrigger asChild>
													<Button
														type="button"
														variant="outline"
														size="sm"
														className="text-xs"
														onClick={handleCopyGoogleLoginUrl}
														disabled={isFetchingUrl || isExchanging || isCopyingUrl}
													>
														{isCopyingUrl ? (
															<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
														) : hasCopiedLink ? (
															<Check className="mr-2 h-3.5 w-3.5 text-green-600 dark:text-green-400" />
														) : (
															<Copy className="mr-2 h-3.5 w-3.5" />
														)}
														{hasCopiedLink ? "Copied!" : "Copy Link"}
													</Button>
												</TooltipTrigger>
												<TooltipContent className="max-w-xs">
													<p>
														Copy a fresh Google OAuth URL (redirecting to antigravity.google/oauth-callback) to open in your local browser.
													</p>
												</TooltipContent>
											</Tooltip>
										</TooltipProvider>
									</div>
								</div>
							) : !antigravityAuthStarted ? (
								<div className="space-y-3">
									<p className="text-muted-foreground text-sm">
										Sign in with your Google account. Bifrost will automatically retrieve the OAuth tokens and discover your Cloud Code
										project.
									</p>
									<Button
										type="button"
										variant="default"
										data-testid="antigravity-oauth-login-btn"
										className="flex w-full items-center justify-center gap-2"
										onClick={() => void handleGoogleLogin()}
										disabled={isFetchingUrl || isExchanging || isCopyingUrl}
									>
										{isFetchingUrl || isCopyingUrl ? (
											<Loader2 className="h-4 w-4 animate-spin" />
										) : (
											<svg className="h-4 w-4" viewBox="0 0 24 24">
												<path
													fill="#EA4335"
													d="M12 5c1.6 0 3 .6 4.1 1.7l3.1-3.1C17.3 1.8 14.8 1 12 1 7.5 1 3.7 3.6 1.9 7.3l3.7 2.9C6.5 7.4 9 5 12 5z"
												/>
												<path
													fill="#4285F4"
													d="M23.5 12.3c0-.8-.1-1.7-.2-2.3H12v4.6h6.5c-.3 1.5-1.1 2.8-2.4 3.7l3.7 2.9c2.2-2 3.7-5 3.7-8.9z"
												/>
												<path
													fill="#FBBC05"
													d="M5.6 14.8c-.2-.7-.4-1.5-.4-2.3s.2-1.6.4-2.3L1.9 7.3C.7 9.7 0 12.3 0 15s.7 5.3 1.9 7.7l3.7-2.9z"
												/>
												<path
													fill="#34A853"
													d="M12 23c3.2 0 6-1.1 8-3l-3.7-2.9c-1.1.7-2.5 1.2-4.3 1.2-3 0-5.5-2.4-6.4-5.2L1.9 16c1.8 3.7 5.6 7 10.1 7z"
												/>
											</svg>
										)}
										Authenticate
									</Button>
								</div>
							) : (
								<div className="space-y-3">
									<div className="flex items-center justify-between gap-2">
										<div>
											<div className="text-sm font-semibold">Connect with Google (OAuth)</div>
											<p className="text-muted-foreground text-xs">
												Approve in your browser, then paste the redirect URL or code below. No manual key needed.
											</p>
										</div>
										<Button type="button" variant="outline" size="sm" data-testid="antigravity-oauth-waiting-btn" disabled>
											<Loader2 className="mr-2 h-3.5 w-3.5 animate-spin" />
											Waiting for authentication…
										</Button>
									</div>
									<div className="space-y-2 rounded-md border p-3">
										<div className="flex flex-wrap gap-2">
											<TooltipProvider>
												<Tooltip>
													<TooltipTrigger asChild>
														<span className="inline-flex">
															<Button
																type="button"
																variant="outline"
																size="sm"
																className="text-xs"
																data-testid="antigravity-oauth-open-popup-btn"
																disabled
															>
																Open popup (not supported)
															</Button>
														</span>
													</TooltipTrigger>
													<TooltipContent className="max-w-xs">
														<p>
															Popup sign-in is not supported: the shared Google OAuth client uses the callback{" "}
															<span className="font-mono">https://antigravity.google/oauth-callback</span>, which the popup cannot capture.
															Use Copy link below.
														</p>
													</TooltipContent>
												</Tooltip>
											</TooltipProvider>
											<Button
												type="button"
												variant="outline"
												size="sm"
												className="text-xs"
												data-testid="antigravity-oauth-copy-link-btn"
												onClick={() => void handleCopyGoogleLoginUrl()}
												disabled={isFetchingUrl || isExchanging || isCopyingUrl}
											>
												{isCopyingUrl ? (
													<Loader2 className="h-4 w-4 animate-spin" />
												) : hasCopiedLink ? (
													<Check className="h-4 w-4 text-green-600 dark:text-green-400" />
												) : (
													<Copy className="h-4 w-4" />
												)}
												{hasCopiedLink ? "Copied!" : "Copy link"}
											</Button>
										</div>
										<div className="flex gap-2">
											<Input
												placeholder="4/0A... or https://antigravity.google/oauth-callback?code=..."
												value={manualCode}
												onChange={(e) => {
													const val = e.target.value.trim();
													if (val.includes("code=")) {
														try {
															const urlObj = new URL(val.startsWith("http") ? val : `https://antigravity.google/oauth-callback?${val}`);
															const c = urlObj.searchParams.get("code");
															if (c) {
																setManualCode(c);
																const s = urlObj.searchParams.get("state");
																if (s) {
																	setAntigravityOAuthState(s);
																}
																const detectedRedirect = urlObj.origin + (urlObj.pathname === "/" ? "" : urlObj.pathname);
																if (detectedRedirect) {
																	setManualRedirectUri(detectedRedirect);
																}
																return;
															}
														} catch {}
													}
													setManualCode(val);
												}}
												className="text-xs"
											/>
											<Button
												type="button"
												variant="secondary"
												size="sm"
												onClick={() => completeExchange(manualCode, manualRedirectUri || ANTIGRAVITY_REDIRECT_URI, antigravityOAuthState)}
												disabled={!manualCode.trim() || isExchanging}
											>
												{isExchanging ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : "Exchange"}
											</Button>
										</div>
									</div>
								</div>
							)}

							{authError && <p className="text-destructive mt-2 text-xs">{authError}</p>}
						</div>
					) : (
						<div className="space-y-4">
							<FormField
								control={control}
								name={`key.value`}
								render={({ field }) => (
									<FormItem>
										<FormLabel>Refresh Token / JSON / API Key</FormLabel>
										<FormControl>
											<SecretVarInput placeholder="Google OAuth refresh token, access token, or JSON" type="text" {...field} />
										</FormControl>
										<FormDescription>
											Paste your Google OAuth refresh_token, ya29. access token, or credentials JSON object.
										</FormDescription>
										<FormMessage />
									</FormItem>
								)}
							/>
						</div>
					)}

					<FormField
						control={control}
						name={`key.antigravity_key_config.project_id`}
						render={({ field }) => (
							<FormItem>
								<FormLabel>Google Cloud Project ID (Optional override)</FormLabel>
								<FormControl>
									<SecretVarInput placeholder="Auto-discovered or custom GCP project ID" maskNonEnvValue={false} type="text" {...field} />
								</FormControl>
								<FormDescription>Leave blank to use the project ID discovered automatically via Cloud Code assist.</FormDescription>
								<FormMessage />
							</FormItem>
						)}
					/>
				</div>
			)}
		</div>
	);
}