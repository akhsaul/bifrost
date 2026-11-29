package proxy

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

const (
	maxBinaryDecodeInputBytes = 64 << 10
	maxBinaryDecodeOutBytes   = 128 << 10
	maxProtobufDepth          = 10
	maxProtobufFieldsPerMsg   = 200
	maxHexDumpBytes           = 2048
)

// formatBinaryPayloadPreview returns a DB/JSON-safe UTF-8 diagnostic representation of binary bytes,
// keeping the "<binary content omitted: N bytes>" prefix while appending auto-gunzip / Protobuf wire
// decoding and a bounded hex+ASCII dump so operators can inspect payloads such as Clearcut telemetry.
func formatBinaryPayloadPreview(raw []byte) string {
	var out strings.Builder
	fmt.Fprintf(&out, "<binary content omitted: %d bytes>", len(raw))

	work := raw
	note := ""
	if len(work) >= 3 && work[0] == 0x1f && work[1] == 0x8b {
		if unzipped, ok := tryGunzipBounded(work, maxBinaryDecodeInputBytes); ok && len(unzipped) > 0 {
			work = unzipped
			note = fmt.Sprintf(" (gzip decoded -> %d bytes)", len(unzipped))
			if utf8.Valid(work) && isPrintableUTF8(work) {
				out.WriteString(note)
				out.WriteString("\n\n[Decoded Text Body]\n")
				preview := string(work)
				if len(preview) > maxBinaryDecodeOutBytes {
					preview = preview[:maxBinaryDecodeOutBytes] + "\n...[truncated]"
				}
				out.WriteString(preview)
				return sanitizeUTF8String(out.String())
			}
		}
	}

	if len(work) > maxBinaryDecodeInputBytes {
		work = work[:maxBinaryDecodeInputBytes]
	}

	if decoded, ok := tryFormatProtobufMessage(work, 0); ok {
		out.WriteString(note)
		out.WriteString("\n\n[Protobuf Wire Fields]\n")
		out.WriteString(decoded)
	} else {
		out.WriteString(note)
		if printable := extractPrintableStrings(work, 4, 64); len(printable) > 0 {
			out.WriteString("\n\n[Extracted Printable Strings]\n")
			for _, s := range printable {
				out.WriteString("- ")
				out.WriteString(s)
				out.WriteByte('\n')
			}
		}
	}

	dumpLen := len(work)
	if dumpLen > maxHexDumpBytes {
		dumpLen = maxHexDumpBytes
	}
	if dumpLen > 0 {
		out.WriteString(fmt.Sprintf("\n[Hex / ASCII Preview (first %d of %d bytes)]\n", dumpLen, len(raw)))
		out.WriteString(formatHexASCIIDump(work[:dumpLen]))
	}

	res := out.String()
	if len(res) > maxBinaryDecodeOutBytes {
		res = res[:maxBinaryDecodeOutBytes] + "\n...[truncated]"
	}
	return sanitizeUTF8String(res)
}

func tryGunzipBounded(data []byte, limit int) ([]byte, bool) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	defer gr.Close()
	decoded, err := io.ReadAll(io.LimitReader(gr, int64(limit)))
	if err != nil && len(decoded) == 0 {
		return nil, false
	}
	return decoded, len(decoded) > 0
}

func tryFormatProtobufMessage(data []byte, depth int) (string, bool) {
	if depth > maxProtobufDepth || len(data) == 0 {
		return "", false
	}
	var sb strings.Builder
	indent := strings.Repeat("  ", depth)
	rest := data
	fields := 0

	for len(rest) > 0 {
		if fields >= maxProtobufFieldsPerMsg {
			fmt.Fprintf(&sb, "%s... (truncated after %d fields)\n", indent, fields)
			return sb.String(), true
		}
		num, typ, tagLen := protowire.ConsumeTag(rest)
		if tagLen < 0 || !num.IsValid() || num > 536870911 {
			return "", false
		}
		rest = rest[tagLen:]
		fields++

		switch typ {
		case protowire.VarintType:
			v, n := protowire.ConsumeVarint(rest)
			if n < 0 {
				return "", false
			}
			rest = rest[n:]
			fmt.Fprintf(&sb, "%s%d (varint): %d\n", indent, num, v)

		case protowire.Fixed64Type:
			v, n := protowire.ConsumeFixed64(rest)
			if n < 0 {
				return "", false
			}
			rest = rest[n:]
			f := math.Float64frombits(v)
			fmt.Fprintf(&sb, "%s%d (fixed64): %d (float64=%g, hex=0x%016x)\n", indent, num, v, f, v)

		case protowire.Fixed32Type:
			v, n := protowire.ConsumeFixed32(rest)
			if n < 0 {
				return "", false
			}
			rest = rest[n:]
			f := math.Float32frombits(v)
			fmt.Fprintf(&sb, "%s%d (fixed32): %d (float32=%g, hex=0x%08x)\n", indent, num, v, f, v)

		case protowire.BytesType:
			sub, n := protowire.ConsumeBytes(rest)
			if n < 0 {
				return "", false
			}
			rest = rest[n:]

			// Unwrap gzipped embedded protobuf payloads if encountered inside bytes fields.
			subWork := sub
			gzipTag := ""
			if len(subWork) >= 3 && subWork[0] == 0x1f && subWork[1] == 0x8b {
				if unzipped, ok := tryGunzipBounded(subWork, maxBinaryDecodeInputBytes); ok && len(unzipped) > 0 {
					subWork = unzipped
					gzipTag = " [gzip]"
				}
			}

			switch {
			case len(subWork) == 0:
				fmt.Fprintf(&sb, "%s%d (bytes%s): \"\"\n", indent, num, gzipTag)
			case isPrintableUTF8(subWork):
				s := string(subWork)
				if len(s) > 2048 {
					s = s[:2048] + "...[truncated]"
				}
				fmt.Fprintf(&sb, "%s%d (string%s): %s\n", indent, num, gzipTag, strconv.Quote(s))
			default:
				if depth+1 <= maxProtobufDepth {
					if nested, ok := tryFormatProtobufMessage(subWork, depth+1); ok {
						fmt.Fprintf(&sb, "%s%d (message%s, %d bytes):\n%s", indent, num, gzipTag, len(subWork), nested)
						continue
					}
				}
				previewLen := len(subWork)
				suffix := ""
				if previewLen > 48 {
					previewLen = 48
					suffix = "..."
				}
				fmt.Fprintf(&sb, "%s%d (bytes%s, %d bytes): %s%s\n", indent, num, gzipTag, len(subWork), hex.EncodeToString(subWork[:previewLen]), suffix)
			}

		default:
			// Group/reserved wire types are rejected to avoid false positives on non-protobuf blobs.
			return "", false
		}
	}

	if fields == 0 {
		return "", false
	}
	return sb.String(), true
}

func isPrintableUTF8(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		b = b[size:]
		if r == utf8.RuneError && size == 1 {
			return false
		}
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func extractPrintableStrings(b []byte, minLen, maxCount int) []string {
	var out []string
	var cur []byte
	flush := func() {
		if len(cur) >= minLen && len(out) < maxCount {
			out = append(out, string(cur))
		}
		cur = cur[:0]
	}
	for _, c := range b {
		if c >= 0x20 && c <= 0x7e {
			cur = append(cur, c)
		} else {
			flush()
			if len(out) >= maxCount {
				break
			}
		}
	}
	flush()
	return out
}

func formatHexASCIIDump(b []byte) string {
	var sb strings.Builder
	for off := 0; off < len(b); off += 16 {
		end := off + 16
		if end > len(b) {
			end = len(b)
		}
		line := b[off:end]
		fmt.Fprintf(&sb, "%04x: ", off)
		for i := 0; i < 16; i++ {
			if i < len(line) {
				fmt.Fprintf(&sb, "%02x ", line[i])
			} else {
				sb.WriteString("   ")
			}
			if i == 7 {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(" |")
		for _, c := range line {
			if c >= 0x20 && c <= 0x7e {
				sb.WriteByte(c)
			} else {
				sb.WriteByte('.')
			}
		}
		sb.WriteString("|\n")
	}
	return sb.String()
}

func sanitizeUTF8String(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "")
}
