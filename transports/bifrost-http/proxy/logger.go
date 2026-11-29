package proxy

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/valyala/fasthttp"
)

const (
	maxProxyLogBodyBytes = 1 << 20 // 1 MiB cap per captured body preview
	proxyLogQueueSize    = 4096
	proxyLogBatchSize    = 64
	proxyLogFlushEvery   = 200 * time.Millisecond
)

// ProxyLogPolicy supplies runtime logging settings checked per proxy log entry.
type ProxyLogPolicy interface {
	IsContentLoggingDisabled() bool
	GetRedactSensitiveHeaders() []string
	ShouldCaptureClientIP() bool
}

// ProxyLogBroadcaster emits newly recorded ProxyLog entries over WebSocket.
type ProxyLogBroadcaster func(operation string, entry *logstore.ProxyLog)

// ProxyLogWriter asynchronously batches and persists ProxyLog rows to LogStore
// without blocking request forwarding or tunnel I/O.
type ProxyLogWriter struct {
	store       logstore.LogStore
	policy      ProxyLogPolicy
	broadcaster ProxyLogBroadcaster
	logger      schemas.Logger

	ch      chan *logstore.ProxyLog
	flushCh chan chan struct{}
	stopCh  chan struct{}
	doneCh  chan struct{}
	once    sync.Once
}

// NewProxyLogWriter creates and starts an async batched ProxyLogWriter.
func NewProxyLogWriter(store logstore.LogStore, policy ProxyLogPolicy, broadcaster ProxyLogBroadcaster, logger schemas.Logger) *ProxyLogWriter {
	w := &ProxyLogWriter{
		store:       store,
		policy:      policy,
		broadcaster: broadcaster,
		logger:      logger,
		ch:          make(chan *logstore.ProxyLog, proxyLogQueueSize),
		flushCh:     make(chan chan struct{}),
		stopCh:      make(chan struct{}),
		doneCh:      make(chan struct{}),
	}
	go w.run()
	return w
}

// SetBroadcaster updates the WebSocket broadcaster callback (e.g. during server wiring).
func (w *ProxyLogWriter) SetBroadcaster(broadcaster ProxyLogBroadcaster) {
	if w != nil {
		w.broadcaster = broadcaster
	}
}

// Record sanitizes and enqueues a ProxyLog entry for asynchronous persistence and live broadcast.
func (w *ProxyLogWriter) Record(ctx *schemas.BifrostContext, entry *logstore.ProxyLog) {
	if w == nil || entry == nil {
		return
	}
	if entry.ID == "" {
		entry.ID = uuid.NewString()
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = entry.Timestamp
	}
	if entry.ProxyScope == "" {
		entry.ProxyScope = ProxyScopeAntigravity
	}

	w.applyPolicy(ctx, entry)
	_ = entry.SerializeFields()

	if w.store == nil {
		if w.broadcaster != nil {
			w.broadcaster("create", entry)
		}
		return
	}

	select {
	case <-w.stopCh:
		return
	default:
	}

	select {
	case w.ch <- entry:
	default:
		if w.logger != nil {
			w.logger.Warn("[ProxyLogWriter] queue full, dropping proxy log entry %s", entry.ID)
		}
	}
}

// Flush synchronously drains currently buffered entries (useful in tests).
func (w *ProxyLogWriter) Flush(ctx context.Context) {
	if w == nil || w.store == nil {
		return
	}
	ack := make(chan struct{})
	select {
	case w.flushCh <- ack:
	case <-w.doneCh:
		return
	case <-ctx.Done():
		return
	}
	select {
	case <-ack:
	case <-w.doneCh:
	case <-ctx.Done():
	}
}

// Close stops the background worker and flushes any remaining queued entries.
func (w *ProxyLogWriter) Close(ctx context.Context) {
	if w == nil {
		return
	}
	w.once.Do(func() {
		close(w.stopCh)
	})
	select {
	case <-w.doneCh:
	case <-ctx.Done():
	}
}

func (w *ProxyLogWriter) run() {
	defer close(w.doneCh)
	ticker := time.NewTicker(proxyLogFlushEvery)
	defer ticker.Stop()

	batch := make([]*logstore.ProxyLog, 0, proxyLogBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		writeCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		w.writeBatch(writeCtx, batch)
		cancel()
		batch = batch[:0]
	}

	for {
		select {
		case entry := <-w.ch:
			if entry != nil {
				batch = append(batch, entry)
				if len(batch) >= proxyLogBatchSize {
					flush()
				}
			}
		case <-ticker.C:
			flush()
		case ack := <-w.flushCh:
			for draining := true; draining; {
				select {
				case entry := <-w.ch:
					if entry != nil {
						batch = append(batch, entry)
						if len(batch) >= proxyLogBatchSize {
							flush()
						}
					}
				default:
					draining = false
				}
			}
			flush()
			close(ack)
		case <-w.stopCh:
			for {
				select {
				case entry := <-w.ch:
					if entry != nil {
						batch = append(batch, entry)
						if len(batch) >= proxyLogBatchSize {
							flush()
						}
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

func (w *ProxyLogWriter) writeBatch(ctx context.Context, batch []*logstore.ProxyLog) {
	if w.store == nil || len(batch) == 0 {
		return
	}
	if _, err := w.store.BatchCreateProxyLogsIfNotExists(ctx, batch); err != nil {
		if w.logger != nil {
			w.logger.Warn("[ProxyLogWriter] failed to persist %d proxy logs: %v", len(batch), err)
		}
		return
	}
	if w.broadcaster != nil {
		for _, entry := range batch {
			w.broadcaster("create", entry)
		}
	}
}

func (w *ProxyLogWriter) applyPolicy(ctx *schemas.BifrostContext, entry *logstore.ProxyLog) {
	var redactPatterns []string
	contentHidden := false
	captureIP := false

	if w.policy != nil {
		contentHidden = w.policy.IsContentLoggingDisabled()
		redactPatterns = w.policy.GetRedactSensitiveHeaders()
		captureIP = w.policy.ShouldCaptureClientIP()
	}

	if ctx != nil {
		if govDisable, ok := ctx.Value(schemas.BifrostContextKeyGovernanceDisableContentLogging).(bool); ok {
			contentHidden = govDisable
		} else if override, ok := ctx.Value(schemas.BifrostContextKeyDisableContentLogging).(bool); ok {
			contentHidden = override
		}
	}

	entry.ContentHidden = contentHidden

	if !captureIP {
		entry.ClientIP = nil
	}

	entry.RequestHeadersParsed = sanitizeProxyHeaders(entry.RequestHeadersParsed, redactPatterns)
	entry.OutgoingHeadersParsed = sanitizeProxyHeaders(entry.OutgoingHeadersParsed, redactPatterns)

	if contentHidden {
		entry.RequestBody = nil
		entry.ResponseBody = nil
		entry.RawQuery = ""
	} else {
		if entry.RawQuery != "" {
			entry.RawQuery = redactProxyQuery(entry.RawQuery)
		}
		if entry.RequestBody != nil {
			s := SafeTextBody([]byte(*entry.RequestBody))
			entry.RequestBody = &s
		}
		if entry.ResponseBody != nil {
			s := SafeTextBody([]byte(*entry.ResponseBody))
			entry.ResponseBody = &s
		}
	}
}

// sanitizeProxyHeaders redacts sensitive headers according to configured patterns and schemas.IsSensitiveHeader.
func sanitizeProxyHeaders(headers map[string]string, patterns []string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	out := make(map[string]string, len(headers))
	for k, v := range headers {
		lower := strings.ToLower(strings.TrimSpace(k))
		if lower == "" {
			continue
		}
		if shouldRedactProxyHeader(lower, patterns) {
			out[lower] = "[REDACTED]"
		} else {
			out[lower] = v
		}
	}
	return out
}

func shouldRedactProxyHeader(name string, patterns []string) bool {
	if schemas.IsSensitiveHeader(name) {
		return true
	}
	for _, p := range patterns {
		if schemas.MatchHeaderPattern(name, strings.ToLower(strings.TrimSpace(p))) {
			return true
		}
	}
	return false
}

func redactProxyQuery(raw string) string {
	parts := strings.Split(raw, "&")
	for i, part := range parts {
		name, _, hasValue := strings.Cut(part, "=")
		if !hasValue {
			continue
		}
		key, err := url.QueryUnescape(name)
		if err != nil {
			key = name
		}
		normalized := strings.ToLower(strings.ReplaceAll(key, "_", "-"))
		if schemas.IsSensitiveHeader(normalized) || normalized == "key" || normalized == "api-key" || normalized == "token" || normalized == "access-token" {
			parts[i] = name + "=" + url.QueryEscape("[REDACTED]")
		}
	}
	return strings.Join(parts, "&")
}

// SafeTextBody converts raw bytes to a valid, bounded UTF-8 string, omitting binary payloads.
func SafeTextBody(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	if len(body) > maxProxyLogBodyBytes {
		truncated := body[:maxProxyLogBodyBytes]
		if !utf8.Valid(truncated) {
			for len(truncated) > 0 && !utf8.Valid(truncated) {
				truncated = truncated[:len(truncated)-1]
			}
		}
		if isLikelyBinary(truncated) {
			return fmt.Sprintf("<binary content omitted: %d bytes>", len(body))
		}
		return string(truncated) + fmt.Sprintf("\n...[truncated %d bytes]", len(body)-len(truncated))
	}
	if !utf8.Valid(body) || isLikelyBinary(body) {
		return fmt.Sprintf("<binary content omitted: %d bytes>", len(body))
	}
	return string(body)
}

func isLikelyBinary(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c == 0 {
			return true
		}
	}
	return false
}

// ExtractRequestHeadersMap copies incoming fasthttp request headers into a lowercase map.
func ExtractRequestHeadersMap(ctx *fasthttp.RequestCtx) map[string]string {
	if ctx == nil {
		return nil
	}
	headers := make(map[string]string)
	ctx.Request.Header.All()(func(k, v []byte) bool {
		headers[strings.ToLower(string(k))] = string(v)
		return true
	})
	if len(headers) == 0 {
		return nil
	}
	return headers
}

// ExtractClientIP resolves the caller's IP from X-Forwarded-For, X-Real-IP, or RemoteAddr.
func ExtractClientIP(ctx *fasthttp.RequestCtx) *string {
	if ctx == nil {
		return nil
	}
	if xff := strings.TrimSpace(string(ctx.Request.Header.Peek("X-Forwarded-For"))); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if trimmed := strings.TrimSpace(first); trimmed != "" {
			return &trimmed
		}
	}
	if xri := strings.TrimSpace(string(ctx.Request.Header.Peek("X-Real-IP"))); xri != "" {
		return &xri
	}
	if ip := ctx.RemoteIP(); ip != nil {
		s := ip.String()
		return &s
	}
	return nil
}
