package logstore

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHybridProxyLogs_OffloadHydrateMergeAndDelete(t *testing.T) {
	ctx := context.Background()
	hybrid, inner, objStore := newTestHybrid(t)
	defer hybrid.Close(ctx)

	now := time.Now().UTC().Truncate(time.Second)
	longReq := strings.Repeat("req-body-", 400)   // > 2048 runes
	longResp := strings.Repeat("resp-body-", 400) // > 2048 runes
	reqHeaders := `{"Authorization":"[REDACTED]","X-Test":"1"}`
	cost := 0.55

	root := &ProxyLog{
		ID:           "proxy-hybrid-1",
		Timestamp:    now,
		ProxyScope:   "antigravity",
		EntryChannel: "inference",
		EndpointPath: "/v1internal:streamGenerateContent",
		ObjectType:   string(schemas.ChatCompletionStreamRequest),
		HTTPMethod:   "POST",
		TargetDomain: "daily-cloudcode-pa.googleapis.com",
		Disposition:  "routed",
		Status:       "success",
		StatusCode:   200,
		Provider:     "google",
		Model:        "gemini-2.5-pro",
		RequestHeaders: &reqHeaders,
		RequestBody:    &longReq,
		ResponseBody:   &longResp,
		RawRequest:     `{"raw":"req-big"}`,
		ContentSummary: "hello world",
		PromptTokens:   20,
		CompletionTokens: 30,
		TotalTokens:    50,
		Cost:           &cost,
		TokenUsageParsed: &schemas.BifrostLLMUsage{
			PromptTokens:     20,
			CompletionTokens: 30,
			TotalTokens:      50,
			PromptTokensDetails: &schemas.ChatPromptTokensDetails{
				CachedReadTokens:  4,
				CachedWriteTokens: 7,
			},
		},
	}

	hiddenBody := "secret-prompt"
	hidden := &ProxyLog{
		ID:            "proxy-hybrid-hidden",
		Timestamp:     now.Add(time.Second),
		ProxyScope:    "antigravity",
		EntryChannel:  "inference",
		EndpointPath:  "/v1internal:streamGenerateContent",
		HTTPMethod:    "POST",
		TargetDomain:  "daily-cloudcode-pa.googleapis.com",
		Disposition:   "routed",
		Status:        "success",
		StatusCode:    200,
		Provider:      "google",
		Model:         "gemini-2.5-pro",
		RequestBody:   &hiddenBody,
		ContentHidden: true,
	}

	inserted, err := hybrid.BatchCreateProxyLogsIfNotExists(ctx, []*ProxyLog{root, hidden})
	require.NoError(t, err)
	assert.Len(t, inserted, 2)

	// Wait for async uploads and has_object=true commit.
	waitForUploads(t, func() bool {
		r1, e1 := inner.FindProxyLog(ctx, root.ID)
		r2, e2 := inner.FindProxyLog(ctx, hidden.ID)
		return e1 == nil && r1.HasObject && e2 == nil && r2.HasObject
	})

	// DB row holds 2048-rune preview only and blank raw_request / request_headers.
	rawDBRow, err := inner.FindProxyLog(ctx, root.ID)
	require.NoError(t, err)
	assert.Empty(t, rawDBRow.RawRequest)
	assert.Nil(t, rawDBRow.RequestHeaders)
	require.NotNil(t, rawDBRow.RequestBody)
	assert.LessOrEqual(t, len([]rune(*rawDBRow.RequestBody)), maxProxyBodyPreviewRunes)

	// Hidden row has zero body previews in DB and is NOT hydrated on read.
	rawHiddenRow, err := inner.FindProxyLog(ctx, hidden.ID)
	require.NoError(t, err)
	assert.Nil(t, rawHiddenRow.RequestBody)
	hydratedHidden, err := hybrid.FindProxyLog(ctx, hidden.ID)
	require.NoError(t, err)
	assert.Nil(t, hydratedHidden.RequestBody)

	// Non-hidden row hydrates full body + headers + raw_request on FindProxyLog & GetProxyLogTrace.
	hydrated, err := hybrid.FindProxyLog(ctx, root.ID)
	require.NoError(t, err)
	require.NotNil(t, hydrated.RequestBody)
	assert.Equal(t, longReq, *hydrated.RequestBody)
	require.NotNil(t, hydrated.ResponseBody)
	assert.Equal(t, longResp, *hydrated.ResponseBody)
	assert.Equal(t, `{"raw":"req-big"}`, hydrated.RawRequest)
	assert.Equal(t, "[REDACTED]", hydrated.RequestHeadersParsed["Authorization"])

	traceRes, err := hybrid.GetProxyLogTrace(ctx, root.ID)
	require.NoError(t, err)
	require.NotNil(t, traceRes)
	require.NotNil(t, traceRes.Root.ResponseBody)
	assert.Equal(t, longResp, *traceRes.Root.ResponseBody)

	// Pre-strip cached_write_tokens must still have been written to llm_stat_records.
	rdbInner := inner.(*RDBLogStore)
	var statRec LLMStatRecord
	require.NoError(t, rdbInner.db.WithContext(ctx).Where("source = ? AND id = ?", DashboardSourceProxy, root.ID).First(&statRec).Error)
	assert.Equal(t, 7, statRec.CachedWriteTokens)

	// UpdateProxyLog with payload merges into object storage without losing RequestBody.
	errDetailsJSON := `{"error":{"type":"api_error","message":"updated"}}`
	require.NoError(t, hybrid.UpdateProxyLog(ctx, root.ID, map[string]any{
		"raw_response":  `{"raw":"resp-merged"}`,
		"error_details": errDetailsJSON,
		"status":        "error",
	}))
	waitForUploads(t, func() bool {
		got, err := hybrid.FindProxyLog(ctx, root.ID)
		return err == nil && got.RawResponse == `{"raw":"resp-merged"}`
	})
	merged, err := hybrid.FindProxyLog(ctx, root.ID)
	require.NoError(t, err)
	require.NotNil(t, merged.RequestBody)
	assert.Equal(t, longReq, *merged.RequestBody, "merge upload must preserve earlier request_body")
	assert.Equal(t, "error", merged.Status)

	// DeleteProxyLogs cleans up the object store entry while keeping permanent stats intact.
	objKey := hybrid.proxyLogKey(root.Timestamp, root.ID)
	_, err = objStore.Get(ctx, objKey)
	require.NoError(t, err)

	require.NoError(t, hybrid.DeleteProxyLogs(ctx, []string{root.ID}))
	_, err = hybrid.FindProxyLog(ctx, root.ID)
	require.ErrorIs(t, err, ErrNotFound)
	_, err = objStore.Get(ctx, objKey)
	assert.Error(t, err, "object storage entry should be deleted by DeleteProxyLogs")

	statsAfterDelete, err := hybrid.GetStats(ctx, SearchFilters{Source: DashboardSourceProxy})
	require.NoError(t, err)
	assert.Equal(t, int64(2), statsAfterDelete.TotalRequests, "llm_stat_records must survive DeleteProxyLogs")
}
