package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/valyala/fasthttp"
)

const (
	antigravityProxyPrefix = "/antigravity/proxy"
	defaultDialTimeout     = 15 * time.Second
	defaultHTTPProxyTimeout = 60 * time.Second
)

var (
	methodConnectBytes          = []byte(fasthttp.MethodConnect)
	httpSchemePrefixBytes       = []byte("http://")
	httpsSchemePrefixBytes      = []byte("https://")
	antigravityProxyPrefixBytes = []byte(antigravityProxyPrefix)
)

// ForwardProxy handles HTTP_PROXY / HTTPS_PROXY (CONNECT tunnels + absolute-form HTTP)
// and explicit /antigravity/proxy requests with strict credential isolation, BlockEngine
// enforcement, and 100% ProxyLog capture.
type ForwardProxy struct {
	blockEngine *BlockEngine
	logWriter   *ProxyLogWriter
	logger      schemas.Logger
	httpClient  *http.Client

	mu          sync.RWMutex
	selfAddrs   map[string]struct{}
	selfPorts   map[string]struct{}
}

// NewForwardProxy constructs a ForwardProxy handler.
func NewForwardProxy(blockEngine *BlockEngine, logWriter *ProxyLogWriter, logger schemas.Logger, listenAddrs ...string) *ForwardProxy {
	fp := &ForwardProxy{
		blockEngine: blockEngine,
		logWriter:   logWriter,
		logger:      logger,
		httpClient: &http.Client{
			Timeout: defaultHTTPProxyTimeout,
			Transport: &http.Transport{
				Proxy:                 nil, // Never loop via env HTTP_PROXY/HTTPS_PROXY
				DialContext:           (&net.Dialer{Timeout: defaultDialTimeout, KeepAlive: 30 * time.Second}).DialContext,
				MaxIdleConns:          100,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ExpectContinueTimeout: 1 * time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		selfAddrs: make(map[string]struct{}),
		selfPorts: make(map[string]struct{}),
	}
	fp.SetListenAddrs(listenAddrs...)
	return fp
}

// SetListenAddrs records the gateway's listening host:port pairs for self-dial loop prevention.
func (fp *ForwardProxy) SetListenAddrs(addrs ...string) {
	if fp == nil {
		return
	}
	fp.mu.Lock()
	defer fp.mu.Unlock()
	for _, addr := range addrs {
		addr = strings.TrimSpace(strings.ToLower(addr))
		if addr == "" {
			continue
		}
		fp.selfAddrs[addr] = struct{}{}
		if _, port, err := net.SplitHostPort(addr); err == nil && port != "" {
			fp.selfPorts[port] = struct{}{}
		}
	}
}

// ShouldHandle returns true if ctx is a CONNECT tunnel, an absolute-form HTTP/HTTPS proxy request,
// or an explicit /antigravity/proxy request. Regular /v1/* and /api/* requests return false in ~3ns
// with zero heap allocations.
func (fp *ForwardProxy) ShouldHandle(ctx *fasthttp.RequestCtx) bool {
	if fp == nil || ctx == nil {
		return false
	}
	if bytes.Equal(ctx.Method(), methodConnectBytes) {
		return true
	}
	rawURI := ctx.Request.Header.RequestURI()
	if bytes.HasPrefix(rawURI, httpSchemePrefixBytes) || bytes.HasPrefix(rawURI, httpsSchemePrefixBytes) {
		return true
	}
	path := ctx.Path()
	if bytes.HasPrefix(path, antigravityProxyPrefixBytes) {
		if len(path) == len(antigravityProxyPrefixBytes) || path[len(antigravityProxyPrefixBytes)] == '/' {
			return true
		}
	}
	return false
}

// Handle serves a matched forward-proxy request or CONNECT tunnel.
func (fp *ForwardProxy) Handle(ctx *fasthttp.RequestCtx) {
	if bytes.Equal(ctx.Method(), methodConnectBytes) {
		fp.handleConnect(ctx)
		return
	}
	fp.handleHTTP(ctx)
}

func (fp *ForwardProxy) isSelfDial(target string) bool {
	host, port, err := net.SplitHostPort(strings.ToLower(strings.TrimSpace(target)))
	if err != nil {
		return false
	}
	fp.mu.RLock()
	defer fp.mu.RUnlock()
	if _, ok := fp.selfAddrs[net.JoinHostPort(host, port)]; ok {
		return true
	}
	if _, portMatches := fp.selfPorts[port]; portMatches {
		if host == "localhost" || host == "0.0.0.0" || host == "::" {
			return true
		}
		if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
			return true
		}
	}
	return false
}

func (fp *ForwardProxy) handleConnect(ctx *fasthttp.RequestCtx) {
	start := time.Now().UTC()
	target := strings.TrimSpace(string(ctx.Request.Header.RequestURI()))
	if target == "" {
		target = strings.TrimSpace(string(ctx.Host()))
	}
	if target != "" && !strings.Contains(target, ":") {
		target += ":443"
	}

	reqHeaders := ExtractRequestHeadersMap(ctx)
	ua := optionalHeaderStr(ctx, "User-Agent")
	clientIP := ExtractClientIP(ctx)

	if target == "" {
		fp.writeErrorAndLog(ctx, start, "CONNECT", "", "", "", fasthttp.StatusBadRequest, "missing CONNECT target host:port", reqHeaders, ua, clientIP)
		return
	}

	if _, _, err := net.SplitHostPort(target); err != nil {
		fp.writeErrorAndLog(ctx, start, "CONNECT", target, "", "", fasthttp.StatusBadRequest, fmt.Sprintf("invalid CONNECT target %q: %v", target, err), reqHeaders, ua, clientIP)
		return
	}

	if fp.isSelfDial(target) {
		fp.writeErrorAndLog(ctx, start, "CONNECT", target, "", "", fasthttp.StatusBadRequest, "self-dial to Bifrost listener is forbidden", reqHeaders, ua, clientIP)
		return
	}

	if fp.blockEngine != nil {
		if match := fp.blockEngine.Match(target, "", fasthttp.MethodConnect); match != nil {
			ctx.SetStatusCode(fasthttp.StatusForbidden)
			ctx.SetContentType("application/json")
			ctx.SetBodyString(`{"error":{"code":403,"message":"blocked by proxy block rule","status":"PERMISSION_DENIED"}}`)
			ctx.SetConnectionClose()
			latency := float64(time.Since(start).Microseconds()) / 1000.0
			fp.recordLog(&logstore.ProxyLog{
				ID:                   uuid.NewString(),
				Timestamp:            start,
				ProxyScope:           ProxyScopeAntigravity,
				EntryChannel:         EntryChannelForwardProxy,
				HTTPMethod:           fasthttp.MethodConnect,
				TargetDomain:         target,
				EndpointPath:         "",
				Disposition:          DispositionBlocked,
				Status:               LogStatusBlocked,
				StatusCode:           fasthttp.StatusForbidden,
				Latency:              &latency,
				BlockRuleID:          &match.RuleID,
				BlockRuleName:        &match.RuleName,
				BlockAction:          &match.Action,
				UserAgent:            ua,
				ClientIP:             clientIP,
				RequestHeadersParsed: reqHeaders,
				ErrorMessage:         schemas.Ptr("CONNECT tunnel blocked by proxy block rule: " + match.RuleName),
			})
			return
		}
	}

	upstreamConn, err := net.DialTimeout("tcp", target, defaultDialTimeout)
	if err != nil {
		fp.writeErrorAndLog(ctx, start, fasthttp.MethodConnect, target, "", "", fasthttp.StatusBadGateway, fmt.Sprintf("upstream dial failed: %v", err), reqHeaders, ua, clientIP)
		return
	}

	ctx.HijackSetNoResponse(true)
	ctx.Hijack(func(clientConn net.Conn) {
		defer clientConn.Close()
		defer upstreamConn.Close()

		if _, writeErr := io.WriteString(clientConn, "HTTP/1.1 200 Connection Established\r\n\r\n"); writeErr != nil {
			latency := float64(time.Since(start).Microseconds()) / 1000.0
			fp.recordLog(&logstore.ProxyLog{
				ID:                   uuid.NewString(),
				Timestamp:            start,
				ProxyScope:           ProxyScopeAntigravity,
				EntryChannel:         EntryChannelForwardProxy,
				HTTPMethod:           fasthttp.MethodConnect,
				TargetDomain:         target,
				Disposition:          DispositionError,
				Status:               LogStatusError,
				StatusCode:           fasthttp.StatusBadGateway,
				Latency:              &latency,
				UserAgent:            ua,
				ClientIP:             clientIP,
				RequestHeadersParsed: reqHeaders,
				ErrorMessage:         schemas.Ptr(fmt.Sprintf("failed to write 200 Connection Established: %v", writeErr)),
			})
			return
		}

		var bytesIn, bytesOut atomic.Int64
		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			n, _ := io.Copy(upstreamConn, clientConn)
			bytesIn.Store(n)
			if tc, ok := upstreamConn.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
		}()

		go func() {
			defer wg.Done()
			n, _ := io.Copy(clientConn, upstreamConn)
			bytesOut.Store(n)
			if tc, ok := clientConn.(*net.TCPConn); ok {
				_ = tc.CloseWrite()
			}
		}()

		wg.Wait()
		latency := float64(time.Since(start).Microseconds()) / 1000.0
		fp.recordLog(&logstore.ProxyLog{
			ID:                   uuid.NewString(),
			Timestamp:            start,
			ProxyScope:           ProxyScopeAntigravity,
			EntryChannel:         EntryChannelForwardProxy,
			HTTPMethod:           fasthttp.MethodConnect,
			TargetDomain:         target,
			EndpointPath:         "",
			Disposition:          DispositionTunneled,
			Status:               LogStatusSuccess,
			StatusCode:           fasthttp.StatusOK,
			Latency:              &latency,
			BytesIn:              bytesIn.Load(),
			BytesOut:             bytesOut.Load(),
			UserAgent:            ua,
			ClientIP:             clientIP,
			RequestHeadersParsed: reqHeaders,
		})
	})
}

func (fp *ForwardProxy) handleHTTP(ctx *fasthttp.RequestCtx) {
	start := time.Now().UTC()
	method := string(ctx.Method())
	reqHeaders := ExtractRequestHeadersMap(ctx)
	ua := optionalHeaderStr(ctx, "User-Agent")
	clientIP := ExtractClientIP(ctx)

	targetURL, err := resolveForwardProxyTargetURL(ctx)
	if err != nil {
		fp.writeErrorAndLog(ctx, start, method, "", string(ctx.Path()), string(ctx.URI().QueryString()), fasthttp.StatusBadRequest, err.Error(), reqHeaders, ua, clientIP)
		return
	}

	targetDomain := targetURL.Host
	endpointPath := targetURL.Path
	if endpointPath == "" {
		endpointPath = "/"
	}
	rawQuery := targetURL.RawQuery

	hostPort := targetURL.Host
	if !strings.Contains(hostPort, ":") {
		if strings.EqualFold(targetURL.Scheme, "https") {
			hostPort += ":443"
		} else {
			hostPort += ":80"
		}
	}
	if fp.isSelfDial(hostPort) {
		fp.writeErrorAndLog(ctx, start, method, targetDomain, endpointPath, rawQuery, fasthttp.StatusBadRequest, "self-dial to Bifrost listener is forbidden", reqHeaders, ua, clientIP)
		return
	}

	reqBody := append([]byte(nil), ctx.Request.Body()...)

	if fp.blockEngine != nil {
		if match := fp.blockEngine.Match(targetDomain, endpointPath, method); match != nil {
			statusCode := writeBlockHTTPResponse(ctx, match)
			latency := float64(time.Since(start).Microseconds()) / 1000.0
			fp.recordLog(&logstore.ProxyLog{
				ID:                   uuid.NewString(),
				Timestamp:            start,
				ProxyScope:           ProxyScopeAntigravity,
				EntryChannel:         EntryChannelForwardProxy,
				HTTPMethod:           method,
				TargetDomain:         targetDomain,
				EndpointPath:         endpointPath,
				RawQuery:             rawQuery,
				Disposition:          DispositionBlocked,
				Status:               LogStatusBlocked,
				StatusCode:           statusCode,
				Latency:              &latency,
				BytesIn:              int64(len(reqBody)),
				BytesOut:             int64(len(ctx.Response.Body())),
				BlockRuleID:          &match.RuleID,
				BlockRuleName:        &match.RuleName,
				BlockAction:          &match.Action,
				UserAgent:            ua,
				ClientIP:             clientIP,
				RequestHeadersParsed: reqHeaders,
				RequestBody:          optionalTextPtr(reqBody),
				ResponseBody:         optionalTextPtr(ctx.Response.Body()),
				ErrorMessage:         schemas.Ptr("blocked by proxy block rule: " + match.RuleName),
			})
			return
		}
	}

	var bodyReader io.Reader
	if len(reqBody) > 0 {
		bodyReader = bytes.NewReader(reqBody)
	}
	reqCtx := context.Background()
	if ctx.Conn() != nil {
		reqCtx = ctx
	}
	outReq, err := http.NewRequestWithContext(reqCtx, method, targetURL.String(), bodyReader)
	if err != nil {
		fp.writeErrorAndLog(ctx, start, method, targetDomain, endpointPath, rawQuery, fasthttp.StatusBadRequest, fmt.Sprintf("failed to build upstream request: %v", err), reqHeaders, ua, clientIP)
		return
	}

	// Strict credential isolation: strip Proxy-Authorization, Proxy-Connection, hop-by-hop, and x-bf-* headers.
	outgoingHeaders := make(map[string]string)
	ctx.Request.Header.All()(func(k, v []byte) bool {
		keyStr := string(k)
		lower := strings.ToLower(strings.TrimSpace(keyStr))
		if shouldStripForwardProxyHeader(lower) {
			return true
		}
		if lower == "host" {
			return true
		}
		valStr := string(v)
		outReq.Header.Add(keyStr, valStr)
		outgoingHeaders[lower] = valStr
		return true
	})
	outReq.Host = targetURL.Host
	outgoingHeaders["host"] = targetURL.Host

	resp, err := fp.httpClient.Do(outReq)
	if err != nil {
		latency := float64(time.Since(start).Microseconds()) / 1000.0
		ctx.SetStatusCode(fasthttp.StatusBadGateway)
		ctx.SetContentType("application/json")
		errBody := fmt.Sprintf(`{"error":{"code":502,"message":%q}}`, err.Error())
		ctx.SetBodyString(errBody)
		fp.recordLog(&logstore.ProxyLog{
			ID:                    uuid.NewString(),
			Timestamp:             start,
			ProxyScope:            ProxyScopeAntigravity,
			EntryChannel:          EntryChannelForwardProxy,
			HTTPMethod:            method,
			TargetDomain:          targetDomain,
			EndpointPath:          endpointPath,
			RawQuery:              rawQuery,
			Disposition:           DispositionError,
			Status:                LogStatusError,
			StatusCode:            fasthttp.StatusBadGateway,
			Latency:               &latency,
			BytesIn:               int64(len(reqBody)),
			BytesOut:              int64(len(errBody)),
			UserAgent:             ua,
			ClientIP:              clientIP,
			RequestHeadersParsed:  reqHeaders,
			OutgoingHeadersParsed: outgoingHeaders,
			RequestBody:           optionalTextPtr(reqBody),
			ResponseBody:          &errBody,
			ErrorMessage:          schemas.Ptr(err.Error()),
		})
		return
	}
	defer resp.Body.Close()

	respBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		latency := float64(time.Since(start).Microseconds()) / 1000.0
		ctx.SetStatusCode(fasthttp.StatusBadGateway)
		ctx.SetBodyString(readErr.Error())
		fp.recordLog(&logstore.ProxyLog{
			ID:                    uuid.NewString(),
			Timestamp:             start,
			ProxyScope:            ProxyScopeAntigravity,
			EntryChannel:          EntryChannelForwardProxy,
			HTTPMethod:            method,
			TargetDomain:          targetDomain,
			EndpointPath:          endpointPath,
			RawQuery:              rawQuery,
			Disposition:           DispositionError,
			Status:                LogStatusError,
			StatusCode:            fasthttp.StatusBadGateway,
			Latency:               &latency,
			BytesIn:               int64(len(reqBody)),
			UserAgent:             ua,
			ClientIP:              clientIP,
			RequestHeadersParsed:  reqHeaders,
			OutgoingHeadersParsed: outgoingHeaders,
			RequestBody:           optionalTextPtr(reqBody),
			ErrorMessage:          schemas.Ptr(readErr.Error()),
		})
		return
	}

	ctx.SetStatusCode(resp.StatusCode)
	for k, vals := range resp.Header {
		lower := strings.ToLower(k)
		switch lower {
		case "connection", "transfer-encoding", "keep-alive", "proxy-authenticate", "proxy-connection", "content-length":
			continue
		default:
			for _, v := range vals {
				ctx.Response.Header.Add(k, v)
			}
		}
	}
	ctx.Response.SetBodyRaw(respBody)

	latency := float64(time.Since(start).Microseconds()) / 1000.0
	status := LogStatusSuccess
	disposition := DispositionPassthrough
	var errMsg *string
	if resp.StatusCode >= 400 {
		status = LogStatusError
		disposition = DispositionError
		msg := fmt.Sprintf("upstream returned HTTP %d", resp.StatusCode)
		errMsg = &msg
	}

	fp.recordLog(&logstore.ProxyLog{
		ID:                    uuid.NewString(),
		Timestamp:             start,
		ProxyScope:            ProxyScopeAntigravity,
		EntryChannel:          EntryChannelForwardProxy,
		HTTPMethod:            method,
		TargetDomain:          targetDomain,
		EndpointPath:          endpointPath,
		RawQuery:              rawQuery,
		Disposition:           disposition,
		Status:                status,
		StatusCode:            resp.StatusCode,
		Latency:               &latency,
		BytesIn:               int64(len(reqBody)),
		BytesOut:              int64(len(respBody)),
		UserAgent:             ua,
		ClientIP:              clientIP,
		RequestHeadersParsed:  reqHeaders,
		OutgoingHeadersParsed: outgoingHeaders,
		RequestBody:           optionalTextPtr(reqBody),
		ResponseBody:          optionalTextPtr(respBody),
		ErrorMessage:          errMsg,
	})
}

func (fp *ForwardProxy) writeErrorAndLog(
	ctx *fasthttp.RequestCtx,
	start time.Time,
	method, targetDomain, endpointPath, rawQuery string,
	statusCode int,
	msg string,
	reqHeaders map[string]string,
	ua, clientIP *string,
) {
	ctx.SetStatusCode(statusCode)
	ctx.SetContentType("application/json")
	body := fmt.Sprintf(`{"error":{"code":%d,"message":%q}}`, statusCode, msg)
	ctx.SetBodyString(body)
	latency := float64(time.Since(start).Microseconds()) / 1000.0
	fp.recordLog(&logstore.ProxyLog{
		ID:                   uuid.NewString(),
		Timestamp:            start,
		ProxyScope:           ProxyScopeAntigravity,
		EntryChannel:         EntryChannelForwardProxy,
		HTTPMethod:           method,
		TargetDomain:         targetDomain,
		EndpointPath:         endpointPath,
		RawQuery:             rawQuery,
		Disposition:          DispositionError,
		Status:               LogStatusError,
		StatusCode:           statusCode,
		Latency:              &latency,
		BytesIn:              int64(len(ctx.Request.Body())),
		BytesOut:             int64(len(body)),
		UserAgent:            ua,
		ClientIP:             clientIP,
		RequestHeadersParsed: reqHeaders,
		ResponseBody:         &body,
		ErrorMessage:         &msg,
	})
}

func (fp *ForwardProxy) recordLog(entry *logstore.ProxyLog) {
	if fp != nil && fp.logWriter != nil && entry != nil {
		fp.logWriter.Record(nil, entry)
	}
}

func resolveForwardProxyTargetURL(ctx *fasthttp.RequestCtx) (*url.URL, error) {
	rawURI := strings.TrimSpace(string(ctx.Request.Header.RequestURI()))
	if strings.HasPrefix(rawURI, "http://") || strings.HasPrefix(rawURI, "https://") {
		parsed, err := url.Parse(rawURI)
		if err != nil || parsed.Host == "" {
			return nil, fmt.Errorf("invalid forward-proxy target URL %q", rawURI)
		}
		return parsed, nil
	}

	if xTarget := strings.TrimSpace(string(ctx.Request.Header.Peek("X-Target-URL"))); xTarget != "" {
		parsed, err := url.Parse(xTarget)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, fmt.Errorf("invalid X-Target-URL %q", xTarget)
		}
		return parsed, nil
	}

	if qURL := strings.TrimSpace(string(ctx.URI().QueryArgs().Peek("url"))); qURL != "" {
		parsed, err := url.Parse(qURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, fmt.Errorf("invalid url query parameter %q", qURL)
		}
		return parsed, nil
	}

	path := string(ctx.Path())
	if rest, ok := strings.CutPrefix(path, antigravityProxyPrefix+"/"); ok && rest != "" {
		scheme, remainder, hasSlash := strings.Cut(rest, "/")
		if (scheme == "http" || scheme == "https") && hasSlash && remainder != "" {
			host, targetPath, hasPath := strings.Cut(remainder, "/")
			if host == "" {
				return nil, fmt.Errorf("missing target host in /antigravity/proxy path")
			}
			full := scheme + "://" + host + "/" + targetPath
			if !hasPath {
				full = scheme + "://" + host + "/"
			}
			if rawQ := string(ctx.URI().QueryString()); rawQ != "" {
				full += "?" + rawQ
			}
			parsed, err := url.Parse(full)
			if err != nil || parsed.Host == "" {
				return nil, fmt.Errorf("invalid target path %q", path)
			}
			return parsed, nil
		}
	}

	return nil, fmt.Errorf("missing target URL for /antigravity/proxy request (use absolute http:// URI, /antigravity/proxy/{scheme}/{host}/{path}, X-Target-URL, or ?url=)")
}

func shouldStripForwardProxyHeader(lower string) bool {
	if strings.HasPrefix(lower, "x-bf-") {
		return true
	}
	switch lower {
	case "proxy-authorization", "proxy-authenticate", "proxy-connection",
		"connection", "transfer-encoding", "keep-alive", "te", "trailer", "upgrade", "content-length":
		return true
	}
	return false
}

func writeBlockHTTPResponse(ctx *fasthttp.RequestCtx, match *BlockMatch) int {
	if match == nil {
		ctx.SetStatusCode(fasthttp.StatusForbidden)
		return fasthttp.StatusForbidden
	}
	switch match.Action {
	case BlockActionSilent204:
		ctx.SetStatusCode(fasthttp.StatusNoContent)
		ctx.SetBody(nil)
		return fasthttp.StatusNoContent
	case BlockActionSilent200:
		ctx.SetStatusCode(fasthttp.StatusOK)
		ctx.SetContentType("application/json")
		body := match.ResponseBody
		if body == "" {
			body = "{}"
		}
		ctx.SetBodyString(body)
		return fasthttp.StatusOK
	default:
		ctx.SetStatusCode(fasthttp.StatusForbidden)
		ctx.SetContentType("application/json")
		body := match.ResponseBody
		if body == "" {
			body = `{"error":{"code":403,"message":"blocked by proxy block rule","status":"PERMISSION_DENIED"}}`
		}
		ctx.SetBodyString(body)
		return fasthttp.StatusForbidden
	}
}

func optionalHeaderStr(ctx *fasthttp.RequestCtx, name string) *string {
	if val := strings.TrimSpace(string(ctx.Request.Header.Peek(name))); val != "" {
		return &val
	}
	return nil
}

func optionalTextPtr(b []byte) *string {
	if len(b) == 0 {
		return nil
	}
	s := string(b)
	return &s
}

// ParsePortFromAddr extracts a numeric port string if present in host:port.
func ParsePortFromAddr(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	if _, numErr := strconv.Atoi(port); numErr != nil {
		return ""
	}
	return port
}
