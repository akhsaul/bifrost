import { describe, expect, it } from "vitest";
import { DefaultNetworkConfig } from "@/lib/constants/config";
import { ProviderFormSchema } from "./providerForm";

describe("ProviderFormSchema codebuddy credentials", () => {
	const literal = (value: string) => ({ value, ref: "" });
	const envRef = (ref: string) => ({ value: "", ref, type: "env" as const });

	const oauthConfig = (overrides: Record<string, unknown> = {}) => ({
		refresh_token: literal("cb-refresh-token"),
		user_id: literal("user-123"),
		...overrides,
	});

	const form = (keyOverrides: Record<string, unknown>) => ({
		selectedProvider: "codebuddy",
		isDirty: true,
		networkConfig: DefaultNetworkConfig,
		keys: [{ id: "k1", name: "codebuddy", value: "", models: ["*"], weight: 1, ...keyOverrides }],
	});

	const parse = (keyOverrides: Record<string, unknown>) => ProviderFormSchema.safeParse(form(keyOverrides));

	it("keeps codebuddy_key_config through parsing", () => {
		const parsed = parse({ codebuddy_key_config: oauthConfig() });

		expect(parsed.success, parsed.success ? "" : JSON.stringify(parsed.error.issues)).toBe(true);
		if (!parsed.success) return;

		const key = parsed.data.keys[0];
		expect(key.codebuddy_key_config, "credentials were stripped, so the key would save with no auth").toBeDefined();
		expect(key.codebuddy_key_config?.refresh_token?.value).toBe("cb-refresh-token");
		expect(key.codebuddy_key_config?.user_id?.value).toBe("user-123");
	});

	it("accepts a static CodeBuddy access token with no oauth config", () => {
		expect(parse({ value: "codebuddy-token" }).success).toBe(true);
	});

	it("rejects a key with neither a static token nor oauth credentials", () => {
		expect(parse({}).success, "a key with no credential at all must not save").toBe(false);
	});

	it("rejects an oauth config without a refresh token", () => {
		expect(
			parse({ codebuddy_key_config: { user_id: literal("user-123") } }).success,
			"user_id alone without refresh token is not a complete credential",
		).toBe(false);
	});

	it("accepts an env-referenced refresh token", () => {
		const parsed = parse({ codebuddy_key_config: { refresh_token: envRef("CODEBUDDY_REFRESH_TOKEN") } });
		expect(parsed.success, parsed.success ? "" : JSON.stringify(parsed.error.issues)).toBe(true);
	});
});
