package proxy

import (
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/andybalholm/brotli"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
)

func buildTestProtoMessage(fn func(b []byte) []byte) []byte {
	return fn(nil)
}

func appendProtoVarint(b []byte, num protowire.Number, v uint64) []byte {
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, v)
}

func appendProtoString(b []byte, num protowire.Number, s string) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, s)
}

func appendProtoBytes(b []byte, num protowire.Number, v []byte) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, v)
}

func TestSafeTextBody_ProtobufAndNestedGzipDecode(t *testing.T) {
	// Nested message mimicking Clearcut source_extension inside LogEvent inside LogRequest
	innerExt := buildTestProtoMessage(func(b []byte) []byte {
		b = appendProtoString(b, 1, "agy-cli")
		b = appendProtoString(b, 2, "linux/amd64")
		b = appendProtoVarint(b, 3, 42)
		return b
	})
	var gzippedExt bytes.Buffer
	gz := gzip.NewWriter(&gzippedExt)
	_, err := gz.Write(innerExt)
	require.NoError(t, err)
	require.NoError(t, gz.Close())

	logEvent := buildTestProtoMessage(func(b []byte) []byte {
		b = appendProtoVarint(b, 1, 1732870000123)
		b = appendProtoBytes(b, 6, gzippedExt.Bytes())
		return b
	})
	root := buildTestProtoMessage(func(b []byte) []byte {
		b = appendProtoVarint(b, 4, 1732870000999)
		b = appendProtoString(b, 14, "ANTIGRAVITY_TELEMETRY")
		b = appendProtoBytes(b, 3, logEvent)
		return b
	})

	decoded := SafeTextBody(root)
	assert.True(t, utf8.ValidString(decoded))
	assert.NotContains(t, decoded, "\x00")
	assert.True(t, strings.HasPrefix(decoded, "<binary content omitted:"))
	assert.Contains(t, decoded, "[Protobuf Wire Fields]")
	assert.Contains(t, decoded, `14 (string): "ANTIGRAVITY_TELEMETRY"`)
	assert.Contains(t, decoded, `1 (string): "agy-cli"`)
	assert.Contains(t, decoded, `2 (string): "linux/amd64"`)
	assert.Contains(t, decoded, `[Hex / ASCII Preview`)
}

func TestSafeTextBody_OpaqueBinaryAndBrotliDecode(t *testing.T) {
	opaque := []byte{0x00, 0x01, 0xfe, 0xff, 'T', 'E', 'S', 'T', '_', 'S', 'T', 'R'}
	out := SafeTextBody(opaque)
	assert.True(t, utf8.ValidString(out))
	assert.NotContains(t, out, "\x00")
	assert.True(t, strings.HasPrefix(out, "<binary content omitted: 12 bytes>"))
	assert.Contains(t, out, "[Extracted Printable Strings]")
	assert.Contains(t, out, "TEST_STR")
	assert.Contains(t, out, "[Hex / ASCII Preview")

	// Brotli decompression check for ForwardProxy decodeBodyForLog
	var brBuf bytes.Buffer
	bw := brotli.NewWriter(&brBuf)
	_, err := bw.Write([]byte(`{"status":"ok"}`))
	require.NoError(t, err)
	require.NoError(t, bw.Close())
	assert.Equal(t, `{"status":"ok"}`, string(decodeBodyForLog("br", brBuf.Bytes())))
}
