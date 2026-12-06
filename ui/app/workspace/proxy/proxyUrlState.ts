import { parseAsBoolean, parseAsInteger, parseAsString } from "nuqs";

export const DEFAULT_PROXY_PAGE_SIZE = 10;
export const DEFAULT_PROXY_PERIOD = "1h";

/**
 * URL state of the Proxy Logs page, mirroring the Logs page: pagination, period, polling
 * and the open log live in the query string so a view can be shared and survives a reload.
 * pageSizeFallback is the stored page-size preference, used when the URL has no limit.
 */
export const proxyUrlStateParsers = (pageSizeFallback?: number) => ({
	limit: parseAsInteger.withDefault(pageSizeFallback || DEFAULT_PROXY_PAGE_SIZE),
	offset: parseAsInteger.withDefault(0),
	sort_by: parseAsString.withDefault("timestamp"),
	order: parseAsString.withDefault("desc"),
	polling: parseAsBoolean.withDefault(true).withOptions({ clearOnDefault: false }),
	period: parseAsString.withDefault(DEFAULT_PROXY_PERIOD).withOptions({ clearOnDefault: false }),
	selected_log: parseAsString.withDefault(""),
});
