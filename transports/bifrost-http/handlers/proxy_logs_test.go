package handlers

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/proxy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

func TestProxyLogsHandler_SearchFilterDataDetailAndDelete(t *testing.T) {
	ctx := context.Background()
	store, err := logstore.NewLogStore(ctx, &logstore.Config{
		Enabled: true,
		Type:    logstore.LogStoreTypeSQLite,
		Config:  &logstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "logs.db")},
	}, bifrost.NewDefaultLogger(schemas.LogLevelError))
	require.NoError(t, err)
	defer store.Close(ctx)

	now := time.Now().UTC()
	reqHeaders, err := sonic.MarshalString(map[string]string{"Authorization": "[REDACTED]", "User-Agent": "agy/1.0"})
	require.NoError(t, err)
	outHeaders, err := sonic.MarshalString(map[string]string{"Content-Type": "application/json"})
	require.NoError(t, err)
	reqBody := `{"prompt":"hello"}`
	respBody := `{"text":"world"}`
	linked := "llm-req-42"
	blockID := "br-1"
	blockName := "Silence Play"
	blockAction := "silent_204"
	lat1 := 14.2
	lat2 := 1.1

	_, err = store.BatchCreateProxyLogsIfNotExists(ctx, []*logstore.ProxyLog{
		{
			ID:              "plog-1",
			Timestamp:       now.Add(-2 * time.Minute),
			ProxyScope:      "antigravity",
			EntryChannel:    "inference",
			HTTPMethod:      "POST",
			TargetDomain:    "daily-cloudcode-pa.googleapis.com",
			EndpointPath:    "/v1internal:generateContent",
			Disposition:     "routed",
			Status:          "success",
			StatusCode:      200,
			Latency:         &lat1,
			BytesIn:         120,
			BytesOut:        450,
			LinkedLogID:     &linked,
			RequestHeaders:  &reqHeaders,
			OutgoingHeaders: &outHeaders,
			RequestBody:     &reqBody,
			ResponseBody:    &respBody,
			ContentHidden:   false,
		},
		{
			ID:            "plog-2",
			Timestamp:     now.Add(-1 * time.Minute),
			ProxyScope:    "antigravity",
			EntryChannel:  "forward_proxy",
			HTTPMethod:    "CONNECT",
			TargetDomain:  "play.googleapis.com:443",
			EndpointPath:  "",
			Disposition:   "blocked",
			Status:        "blocked",
			StatusCode:    403,
			Latency:       &lat2,
			BlockRuleID:   &blockID,
			BlockRuleName: &blockName,
			BlockAction:   &blockAction,
			RequestBody:   &reqBody,
			ResponseBody:  &respBody,
			ContentHidden: true,
		},
	})
	require.NoError(t, err)

	handler := NewProxyLogsHandler(&lib.Config{LogsStore: store})

	t.Run("GET /api/proxy/logs filters by entry_channels and status", func(t *testing.T) {
		var rc fasthttp.RequestCtx
		rc.Request.Header.SetMethod(fasthttp.MethodGet)
		rc.Request.SetRequestURI("/api/proxy/logs?entry_channels=forward_proxy&status=blocked")
		handler.listLogs(&rc)
		require.Equal(t, fasthttp.StatusOK, rc.Response.StatusCode())

		var res struct {
			Logs    []logstore.ProxyLog  `json:"logs"`
			Stats   logstore.ProxyLogStats `json:"stats"`
			HasLogs bool                 `json:"has_logs"`
		}
		require.NoError(t, sonic.Unmarshal(rc.Response.Body(), &res))
		assert.True(t, res.HasLogs)
		require.Len(t, res.Logs, 1)
		assert.Equal(t, "plog-2", res.Logs[0].ID)
		assert.Equal(t, int64(1), res.Stats.BlockedCount)
	})

	t.Run("GET /api/proxy/logs with skip_stats=true returns total_count without full stats aggregation", func(t *testing.T) {
		var rc fasthttp.RequestCtx
		rc.Request.Header.SetMethod(fasthttp.MethodGet)
		rc.Request.SetRequestURI("/api/proxy/logs?entry_channels=forward_proxy&status=blocked&skip_stats=true")
		handler.listLogs(&rc)
		require.Equal(t, fasthttp.StatusOK, rc.Response.StatusCode())

		var res struct {
			Logs       []logstore.ProxyLog        `json:"logs"`
			Pagination logstore.PaginationOptions `json:"pagination"`
			Stats      logstore.ProxyLogStats     `json:"stats"`
			HasLogs    bool                       `json:"has_logs"`
		}
		require.NoError(t, sonic.Unmarshal(rc.Response.Body(), &res))
		assert.True(t, res.HasLogs)
		require.Len(t, res.Logs, 1)
		assert.Equal(t, "plog-2", res.Logs[0].ID)
		assert.Equal(t, int64(1), res.Pagination.TotalCount)
		assert.Equal(t, int64(1), res.Stats.TotalRequests)
		assert.Equal(t, int64(0), res.Stats.BlockedCount)
	})

	t.Run("GET /api/proxy/logs/filterdata returns distinct domains and channels", func(t *testing.T) {
		var rc fasthttp.RequestCtx
		rc.Request.Header.SetMethod(fasthttp.MethodGet)
		rc.Request.SetRequestURI("/api/proxy/logs/filterdata")
		handler.getFilterData(&rc)
		require.Equal(t, fasthttp.StatusOK, rc.Response.StatusCode())

		var fd logstore.ProxyLogFilterData
		require.NoError(t, sonic.Unmarshal(rc.Response.Body(), &fd))
		assert.Contains(t, fd.TargetDomains, "daily-cloudcode-pa.googleapis.com")
		assert.Contains(t, fd.TargetDomains, "play.googleapis.com:443")
		assert.Contains(t, fd.HTTPMethods, "CONNECT")
		assert.Contains(t, fd.EntryChannels, "inference")
	})

	t.Run("GET /api/proxy/logs/filterdata enforces allowlist, ?q=, and omitempty JSON", func(t *testing.T) {
		var rc fasthttp.RequestCtx
		rc.Request.Header.SetMethod(fasthttp.MethodGet)
		rc.Request.SetRequestURI("/api/proxy/logs/filterdata?dimensions=target_domains,bogus_dim,target_domains&q=daily")
		handler.getFilterData(&rc)
		require.Equal(t, fasthttp.StatusOK, rc.Response.StatusCode())

		var raw map[string]any
		require.NoError(t, sonic.Unmarshal(rc.Response.Body(), &raw))
		assert.Equal(t, []any{"daily-cloudcode-pa.googleapis.com"}, raw["target_domains"])
		assert.NotContains(t, raw, "http_methods")
		assert.NotContains(t, raw, "entry_channels")
		assert.NotContains(t, raw, "bogus_dim")
	})

	t.Run("GET /api/proxy/logs/{id} deserializes headers and honors content_hidden", func(t *testing.T) {
		var rc1 fasthttp.RequestCtx
		rc1.SetUserValue("log_id", "plog-1")
		handler.getLog(&rc1)
		require.Equal(t, fasthttp.StatusOK, rc1.Response.StatusCode())

		var d1 logstore.ProxyLog
		require.NoError(t, sonic.Unmarshal(rc1.Response.Body(), &d1))
		assert.Equal(t, "[REDACTED]", d1.RequestHeadersParsed["Authorization"])
		assert.Equal(t, "application/json", d1.OutgoingHeadersParsed["Content-Type"])
		require.NotNil(t, d1.RequestBody)
		assert.Equal(t, reqBody, *d1.RequestBody)
		require.NotNil(t, d1.LinkedLogID)
		assert.Equal(t, "llm-req-42", *d1.LinkedLogID)

		var rc2 fasthttp.RequestCtx
		rc2.SetUserValue("log_id", "plog-2")
		handler.getLog(&rc2)
		require.Equal(t, fasthttp.StatusOK, rc2.Response.StatusCode())

		var d2 logstore.ProxyLog
		require.NoError(t, sonic.Unmarshal(rc2.Response.Body(), &d2))
		assert.True(t, d2.ContentHidden)
		assert.Nil(t, d2.RequestBody)
		assert.Nil(t, d2.ResponseBody)
	})

	t.Run("DELETE /api/proxy/logs removes logs by id", func(t *testing.T) {
		var rc fasthttp.RequestCtx
		rc.Request.Header.SetMethod(fasthttp.MethodDelete)
		rc.Request.SetBodyString(`{"ids":["plog-2"]}`)
		handler.deleteLogs(&rc)
		require.Equal(t, fasthttp.StatusOK, rc.Response.StatusCode())

		var rcGet fasthttp.RequestCtx
		rcGet.SetUserValue("log_id", "plog-2")
		handler.getLog(&rcGet)
		assert.Equal(t, fasthttp.StatusNotFound, rcGet.Response.StatusCode())
	})

	t.Run("GET /api/proxy/ca-info and /api/proxy/ca.crt expose ProxyCA", func(t *testing.T) {
		ca, err := proxy.LoadOrCreateProxyCA(t.TempDir())
		require.NoError(t, err)
		fp := proxy.NewForwardProxy(nil, nil, nil)
		fp.SetCA(ca)
		handler.SetForwardProxy(fp)

		var infoCtx fasthttp.RequestCtx
		handler.getCAInfo(&infoCtx)
		require.Equal(t, fasthttp.StatusOK, infoCtx.Response.StatusCode())
		assert.Contains(t, string(infoCtx.Response.Body()), `"enabled":true`)
		assert.Contains(t, string(infoCtx.Response.Body()), `proxy-ca.crt`)

		var certCtx fasthttp.RequestCtx
		handler.getCACert(&certCtx)
		require.Equal(t, fasthttp.StatusOK, certCtx.Response.StatusCode())
		assert.Contains(t, string(certCtx.Response.Body()), "BEGIN CERTIFICATE")
	})
}

func TestProxyLogsHandler_ParityAnalyticsAndSettings(t *testing.T) {
	ctx := context.Background()
	store, err := logstore.NewLogStore(ctx, &logstore.Config{
		Enabled: true,
		Type:    logstore.LogStoreTypeSQLite,
		Config:  &logstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "logs-parity.db")},
	}, bifrost.NewDefaultLogger(schemas.LogLevelError))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close(ctx) })

	now := time.Now().UTC().Truncate(time.Second)
	parentID := "parity-root-1"
	childID := "parity-child-1"
	costA := 0.12
	costB := 0.30
	latA := 95.0
	latB := 220.0
	_, err = store.BatchCreateProxyLogsIfNotExists(ctx, []*logstore.ProxyLog{
		{
			ID:           parentID,
			Timestamp:    now.Add(-48 * time.Hour),
			CreatedAt:    now.Add(-48 * time.Hour),
			ProxyScope:   "antigravity",
			EntryChannel: "inference",
			HTTPMethod:   "POST",
			TargetDomain: "daily-cloudcode-pa.googleapis.com",
			EndpointPath: "/v1internal:generateContent",
			Disposition:  "routed",
			Status:       "success",
			StatusCode:   200,
			Provider:     "anthropic",
			Model:        "claude-sonnet-4-5",
			ObjectType:   "responses",
			Latency:      &latA,
			TotalTokens:  120,
			Cost:         &costA,
		},
		{
			ID:              childID,
			ParentRequestID: &parentID,
			FallbackIndex:   1,
			Timestamp:       now.Add(-5 * time.Minute),
			CreatedAt:       now.Add(-5 * time.Minute),
			ProxyScope:      "antigravity",
			EntryChannel:    "inference",
			HTTPMethod:      "POST",
			TargetDomain:    "daily-cloudcode-pa.googleapis.com",
			EndpointPath:    "/v1internal:streamGenerateContent",
			Disposition:     "routed",
			Status:          "success",
			StatusCode:      200,
			Provider:        "openai",
			Model:           "gpt-4o",
			ObjectType:      "responses_stream",
			Latency:         &latB,
			TotalTokens:     250,
			Cost:            &costB,
		},
	})
	require.NoError(t, err)

	cfgStore, err := configstore.NewConfigStore(ctx, &configstore.Config{
		Enabled: true,
		Type:    configstore.ConfigStoreTypeSQLite,
		Config:  &configstore.SQLiteConfig{Path: filepath.Join(t.TempDir(), "config-parity.db")},
	}, bifrost.NewDefaultLogger(schemas.LogLevelError))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cfgStore.Close(ctx) })

	cfg := &lib.Config{
		ConfigStore:  cfgStore,
		LogsStore:    store,
		ClientConfig: &configstore.ClientConfig{InitialPoolSize: schemas.DefaultInitialPoolSize, LogRetentionDays: 365},
	}
	handler := NewProxyLogsHandler(cfg)

	var gotNonStream, gotStreamGen int
	handler.SetRetentionUpdater(func(_ context.Context, nonStreamDays, streamGenDays int) error {
		gotNonStream = nonStreamDays
		gotStreamGen = streamGenDays
		return nil
	})

	t.Run("request_id bypasses narrow period filter", func(t *testing.T) {
		var rc fasthttp.RequestCtx
		rc.Request.Header.SetMethod(fasthttp.MethodGet)
		rc.Request.SetRequestURI("/api/proxy/logs?period=1h&request_id=" + parentID)
		handler.listLogs(&rc)
		require.Equal(t, fasthttp.StatusOK, rc.Response.StatusCode())

		var res struct {
			Logs []logstore.ProxyLog `json:"logs"`
		}
		require.NoError(t, sonic.Unmarshal(rc.Response.Body(), &res))
		require.Len(t, res.Logs, 1)
		assert.Equal(t, parentID, res.Logs[0].ID)
	})

	t.Run("sort_by=tokens|cost validation and histogram endpoints", func(t *testing.T) {
		var badSort fasthttp.RequestCtx
		badSort.Request.SetRequestURI("/api/proxy/logs?sort_by=invalid")
		handler.listLogs(&badSort)
		assert.Equal(t, fasthttp.StatusBadRequest, badSort.Response.StatusCode())

		for _, ep := range []func(*fasthttp.RequestCtx){
			handler.getHistogram,
			handler.getTokenHistogram,
			handler.getCostHistogram,
			handler.getLatencyHistogram,
		} {
			var hctx fasthttp.RequestCtx
			hctx.Request.SetRequestURI("/api/proxy/logs/histogram?period=7d")
			ep(&hctx)
			require.Equal(t, fasthttp.StatusOK, hctx.Response.StatusCode())
		}
	})

	t.Run("GET /api/proxy/logs/{log_id}/trace returns trace", func(t *testing.T) {
		var rc fasthttp.RequestCtx
		rc.SetUserValue("log_id", childID)
		handler.getLogTrace(&rc)
		require.Equal(t, fasthttp.StatusOK, rc.Response.StatusCode())

		var tr logstore.ProxyLogTraceResult
		require.NoError(t, sonic.Unmarshal(rc.Response.Body(), &tr))
		require.NotNil(t, tr.Root)
		assert.Equal(t, parentID, tr.Root.ID)
	})

	t.Run("GET/PUT /api/proxy/settings defaults to 30, validates >=1 integer, persists and updates cleaner", func(t *testing.T) {
		var gctx fasthttp.RequestCtx
		handler.getSettings(&gctx)
		require.Equal(t, fasthttp.StatusOK, gctx.Response.StatusCode())
		var settings ProxyRetentionSettings
		require.NoError(t, sonic.Unmarshal(gctx.Response.Body(), &settings))
		assert.Equal(t, 30, settings.ProxyLogRetentionDays)
		assert.Equal(t, 30, settings.ProxyStreamGenerateRetentionDays)

		for _, invalidBody := range []string{
			`{"proxy_log_retention_days":0,"proxy_stream_generate_retention_days":30}`,
			`{"proxy_log_retention_days":14,"proxy_stream_generate_retention_days":-1}`,
			`{"proxy_log_retention_days":14}`,
			`{"proxy_log_retention_days":"14","proxy_stream_generate_retention_days":7}`,
			`{"proxy_log_retention_days":14.5,"proxy_stream_generate_retention_days":7}`,
		} {
			var pctx fasthttp.RequestCtx
			pctx.Request.Header.SetMethod(fasthttp.MethodPut)
			pctx.Request.SetBodyString(invalidBody)
			handler.updateSettings(&pctx)
			assert.Equal(t, fasthttp.StatusBadRequest, pctx.Response.StatusCode(), invalidBody)
		}

		var okCtx fasthttp.RequestCtx
		okCtx.Request.Header.SetMethod(fasthttp.MethodPut)
		okCtx.Request.SetBodyString(`{"proxy_log_retention_days":14,"proxy_stream_generate_retention_days":7}`)
		handler.updateSettings(&okCtx)
		require.Equal(t, fasthttp.StatusOK, okCtx.Response.StatusCode(), string(okCtx.Response.Body()))
		assert.Equal(t, 14, gotNonStream)
		assert.Equal(t, 7, gotStreamGen)

		persisted, err := cfgStore.GetClientConfig(ctx)
		require.NoError(t, err)
		assert.Equal(t, 14, persisted.ProxyLogRetentionDays)
		assert.Equal(t, 7, persisted.ProxyStreamGenerateRetentionDays)
	})
}
