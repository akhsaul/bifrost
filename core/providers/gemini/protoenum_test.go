package gemini

import (
	"testing"

	"github.com/bytedance/sonic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiProtoEnumUnmarshalJSON(t *testing.T) {
	t.Run("Schema Type accepts proto integer and string values", func(t *testing.T) {
		tests := []struct {
			raw  string
			want Type
		}{
			{raw: `{"type":0}`, want: TypeUnspecified},
			{raw: `{"type":1}`, want: TypeString},
			{raw: `{"type":2}`, want: TypeNumber},
			{raw: `{"type":3,"description":"Byte offset into the line range."}`, want: TypeInteger},
			{raw: `{"type":4}`, want: TypeBoolean},
			{raw: `{"type":5}`, want: TypeArray},
			{raw: `{"type":6}`, want: TypeObject},
			{raw: `{"type":7}`, want: TypeNULL},
			{raw: `{"type":"INTEGER"}`, want: TypeInteger},
			{raw: `{"type":"integer"}`, want: Type("integer")},
			{raw: `{"type":null}`, want: Type("")},
		}

		for _, tc := range tests {
			var s Schema
			require.NoError(t, sonic.Unmarshal([]byte(tc.raw), &s), tc.raw)
			assert.Equal(t, tc.want, s.Type, tc.raw)
		}
	})

	t.Run("Schema Type rejects out-of-range or invalid values", func(t *testing.T) {
		for _, raw := range []string{`{"type":99}`, `{"type":-1}`, `{"type":true}`, `{"type":3.5}`} {
			var s Schema
			err := sonic.Unmarshal([]byte(raw), &s)
			require.Error(t, err, raw)
		}
	})

	t.Run("FunctionCallingConfigMode Behavior Modality Outcome accept proto integers", func(t *testing.T) {
		var fcc FunctionCallingConfig
		require.NoError(t, sonic.Unmarshal([]byte(`{"mode":2,"allowedFunctionNames":["read_file"]}`), &fcc))
		assert.Equal(t, FunctionCallingConfigModeAny, fcc.Mode)

		var fd FunctionDeclaration
		require.NoError(t, sonic.Unmarshal([]byte(`{"name":"read_file","behavior":2}`), &fd))
		assert.Equal(t, BehaviorNonBlocking, fd.Behavior)

		var gc GenerationConfig
		require.NoError(t, sonic.Unmarshal([]byte(`{"responseModalities":[1,2]}`), &gc))
		assert.Equal(t, []Modality{ModalityText, ModalityImage}, gc.ResponseModalities)

		var cer CodeExecutionResult
		require.NoError(t, sonic.Unmarshal([]byte(`{"outcome":1,"output":"ok"}`), &cer))
		assert.Equal(t, OutcomeOK, cer.Outcome)
	})
}

func BenchmarkGeminiTypeUnmarshalJSON(b *testing.B) {
	b.Run("string-enum", func(b *testing.B) {
		data := []byte(`"INTEGER"`)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var t Type
			if err := t.UnmarshalJSON(data); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("int-enum", func(b *testing.B) {
		data := []byte(`3`)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var t Type
			if err := t.UnmarshalJSON(data); err != nil {
				b.Fatal(err)
			}
		}
	})
}
