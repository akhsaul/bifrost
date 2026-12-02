import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import ProxySettingsPage, { computeProxySettingsFormState, validateRetentionDays } from "./page";

const { mockUseGetProxySettingsQuery, mockUpdateProxySettings } = vi.hoisted(() => ({
	mockUseGetProxySettingsQuery: vi.fn(),
	mockUpdateProxySettings: vi.fn(),
}));

vi.mock("@/lib/store", () => ({
	getErrorMessage: (err: unknown) => (err instanceof Error ? err.message : "Failed to save settings"),
	useGetProxySettingsQuery: () => mockUseGetProxySettingsQuery(),
	useUpdateProxySettingsMutation: () => [mockUpdateProxySettings, { isLoading: false }],
}));

vi.mock("sonner", () => ({
	toast: {
		success: vi.fn(),
		error: vi.fn(),
	},
}));

describe("ProxySettingsPage", () => {
	beforeEach(() => {
		vi.clearAllMocks();
		mockUseGetProxySettingsQuery.mockReturnValue({
			data: {
				proxy_log_retention_days: 30,
				proxy_stream_generate_retention_days: 30,
			},
			isLoading: false,
			error: undefined,
		});
		mockUpdateProxySettings.mockReturnValue({
			unwrap: async () => ({
				proxy_log_retention_days: 14,
				proxy_stream_generate_retention_days: 7,
			}),
		});
	});

	it("renders default 30-day values for both retention inputs without any disable toggle", () => {
		const html = renderToStaticMarkup(<ProxySettingsPage />);

		expect(html).toContain('data-testid="proxy-log-retention-days-input"');
		expect(html).toContain('data-testid="proxy-stream-generate-retention-days-input"');
		expect(html).toContain('value="30"');
		expect(html).toContain("always active");
		expect(html).not.toContain('role="switch"');
		expect(html).not.toContain('type="checkbox"');
		expect(html).toContain('data-testid="save-proxy-settings-btn"');
		expect(html).toContain("disabled");
	});

	it.each(["0", "-1", "abc", "", "   ", "12.5"])(
		"rejects invalid retention input %j",
		(invalidVal) => {
			const res = validateRetentionDays(invalidVal);
			expect(res.valid).toBe(false);
			expect(res.error).toBeTruthy();

			const stateA = computeProxySettingsFormState(invalidVal, "30", {
				proxy_log_retention_days: 30,
				proxy_stream_generate_retention_days: 30,
			});
			expect(stateA.hasValidationErrors).toBe(true);
			expect(stateA.proxyLogValidation.valid).toBe(false);
			expect(stateA.streamGenValidation.valid).toBe(true);

			const stateB = computeProxySettingsFormState("30", invalidVal, {
				proxy_log_retention_days: 30,
				proxy_stream_generate_retention_days: 30,
			});
			expect(stateB.hasValidationErrors).toBe(true);
			expect(stateB.proxyLogValidation.valid).toBe(true);
			expect(stateB.streamGenValidation.valid).toBe(false);
		},
	);

	it("marks form clean when unchanged and dirty+valid when modified to valid integers >= 1", () => {
		const initial = { proxy_log_retention_days: 30, proxy_stream_generate_retention_days: 30 };

		const clean = computeProxySettingsFormState("30", "30", initial);
		expect(clean.hasValidationErrors).toBe(false);
		expect(clean.isDirty).toBe(false);

		const dirty = computeProxySettingsFormState("14", "7", initial);
		expect(dirty.hasValidationErrors).toBe(false);
		expect(dirty.isDirty).toBe(true);
		expect(dirty.proxyLogValidation.value).toBe(14);
		expect(dirty.streamGenValidation.value).toBe(7);

		const minAllowed = validateRetentionDays("1");
		expect(minAllowed).toEqual({ valid: true, value: 1 });
	});
});
