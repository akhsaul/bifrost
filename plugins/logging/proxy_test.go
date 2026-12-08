package logging

import (
	"testing"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildProxyLogUpdateMap_ClearsStaleErrorFieldsOnSuccess(t *testing.T) {
	successEntry := &logstore.ProxyLog{
		ID:           "proxy-1",
		Status:       logStatusSuccess,
		StatusCode:   200,
		Disposition:  "routed",
		ErrorDetails: "",
		ErrorMessage: nil,
	}
	updates := buildProxyLogUpdateMap(successEntry)
	require.NotNil(t, updates)
	assert.Equal(t, logStatusSuccess, updates["status"])
	assert.Equal(t, 200, updates["status_code"])
	ed, hasED := updates["error_details"]
	assert.True(t, hasED, "success update must explicitly clear stale error_details")
	assert.Equal(t, "", ed)
	em, hasEM := updates["error_message"]
	assert.True(t, hasEM, "success update must explicitly clear stale error_message")
	assert.Nil(t, em)

	errMsg := "Request timed out by context: context deadline exceeded"
	errEntry := &logstore.ProxyLog{
		ID:                 "proxy-2",
		Status:             logStatusError,
		StatusCode:         504,
		Disposition:        "error",
		ErrorMessage:       &errMsg,
		ErrorDetailsParsed: &schemas.BifrostError{StatusCode: schemas.Ptr(504), Error: &schemas.ErrorField{Message: errMsg}},
	}
	errUpdates := buildProxyLogUpdateMap(errEntry)
	require.NotNil(t, errUpdates)
	assert.Equal(t, logStatusError, errUpdates["status"])
	assert.Equal(t, 504, errUpdates["status_code"])
	assert.NotEmpty(t, errUpdates["error_details"])
	assert.Equal(t, errMsg, errUpdates["error_message"])
}
