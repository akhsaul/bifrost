package gemini

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/transport"
)

const maxMediaDownloadBytes = 64 << 20

// mediaURL accepts only upstream media origins. Validate each hop before
// constructing headers; redirects in either headers or bodies are untrusted.
func mediaURL(raw string, base *url.URL) (*url.URL, bool) {
	if strings.TrimSpace(raw) == "" || len(raw) > 8192 {
		return nil, false
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, false
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "https" || u.User != nil || u.Opaque != "" || (u.Port() != "" && u.Port() != "443") {
		return nil, false
	}
	host := strings.ToLower(u.Hostname())
	if host != "gemini.google.com" &&
		host != "usercontent.google.com" && !strings.HasSuffix(host, ".usercontent.google.com") &&
		host != "googleusercontent.com" && !strings.HasSuffix(host, ".googleusercontent.com") &&
		host != "googlevideo.com" && !strings.HasSuffix(host, ".googlevideo.com") {
		return nil, false
	}
	u.Fragment = ""
	return u, true
}

// cookieHeaderForMediaHost strips host-only cookies (such as gemini.google.com's
// OSID/__Secure-OSID and accounts.google.com's LSID/__Host-*) when sending
// requests to other *.google.com media hosts like work.fife.usercontent.google.com,
// which reject foreign host-only cookies with an unauthenticated redirect/403.
func cookieHeaderForMediaHost(raw, host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if raw == "" || host == "gemini.google.com" {
		return raw
	}
	parts := strings.Split(raw, ";")
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		name, _, ok := strings.Cut(p, "=")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		switch name {
		case "OSID", "__Secure-OSID", "LSID", "ACCOUNT_CHOOSER":
			continue
		}
		if strings.HasPrefix(name, "__Host-") {
			continue
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, "; ")
}

// DownloadMedia fetches generated media without forwarding account cookies
// outside their Google origin. A fallback URL follows the same rules.
func (ac *AccountClient) DownloadMedia(ctx context.Context, rawURL, fallbackURL string) ([]byte, string, error) {
	var lastErr error
	var sess *transport.Session
	for i, raw := range [...]string{rawURL, fallbackURL} {
		if raw == "" || (i == 1 && raw == rawURL) {
			continue
		}
		u, ok := mediaURL(raw, nil)
		if !ok {
			lastErr = fmt.Errorf("media URL is not an allowed HTTPS URL")
			continue
		}
		if sess == nil {
			var err error
			sess, err = ac.acquireSession(ctx)
			if err != nil {
				return nil, "", err
			}
		}
		for hop := range 10 {
			authenticated := strings.HasSuffix(strings.ToLower(u.Hostname()), ".google.com")
			var startGen uint64
			headers := map[string]string{"referer": Origin + "/"}
			if authenticated {
				ac.mu.RLock()
				ck := cookieHeaderForMediaHost(ac.cookieHeader, u.Hostname())
				startGen = ac.cookieGen.Load()
				ac.mu.RUnlock()
				if ck != "" {
					headers["cookie"] = ck
				}
			}
			res, err := sess.Client.Do(ctx, transport.RequestOptions{
				Method: "GET", URL: u.String(), Kind: transport.ReqKindNavigate, Headers: headers,
				Timeout: 60 * time.Second, MaxBodyBytes: maxMediaDownloadBytes,
			})
			if err != nil {
				if ctx.Err() != nil {
					return nil, "", err
				}
				lastErr = err
				break
			}
			if authenticated {
				ac.absorbAndPersistCookiesWithGen(res.SetCookies, startGen, true)
			}
			var location string
			switch res.Status {
			case 301, 302, 303, 307, 308:
				location = strings.TrimSpace(res.Headers["location"])
			case 200:
				ct := res.Headers["content-type"]
				if strings.HasPrefix(strings.ToLower(ct), "text/plain") {
					location = strings.TrimSpace(res.Body)
				} else if res.Body != "" {
					if ct == "" {
						ct = "application/octet-stream"
					}
					return []byte(res.Body), ct, nil
				}
			}
			if location == "" {
				lastErr = fmt.Errorf("media download failed on %s (HTTP %d, auth=%v, ct=%q)", u.Hostname(), res.Status, authenticated, res.Headers["content-type"])
				break
			}
			next, allowed := mediaURL(location, u)
			if !allowed {
				nextHost := ""
				if parsed, pErr := url.Parse(location); pErr == nil {
					nextHost = parsed.Hostname()
				}
				lastErr = fmt.Errorf("media redirect is not an allowed HTTPS URL (from %s to %q, HTTP %d)", u.Hostname(), nextHost, res.Status)
				break
			}
			if next.String() == u.String() || hop == 9 {
				lastErr = fmt.Errorf("media redirect limit exceeded")
				break
			}
			u = next
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("media URL is required")
	}
	return nil, "", lastErr
}
