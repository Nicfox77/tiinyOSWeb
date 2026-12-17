package bootgateway

import (
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

func privateBrowserCookie(name string) bool {
	return strings.HasPrefix(name, "pc-") || strings.HasPrefix(name, "maintenance-pc-") || strings.HasPrefix(name, "pa-")
}

// NewAppProxy forwards to the device's existing Open WebUI. WebUI retains its
// own accounts and sessions; Pocket Console credentials are never forwarded.
func NewAppProxy(backend string, allowed func(string) bool) (http.Handler, error) {
	return newAppProxy(backend, allowed, func(name string) bool { return !privateBrowserCookie(name) }, "Open WebUI")
}

// NewAudioProxy isolates the standalone audio app's cookies from console,
// maintenance and Open WebUI credentials on the same hostname.
func NewAudioProxy(backend string, allowed func(string) bool) (http.Handler, error) {
	return newAppProxy(backend, allowed, func(name string) bool { return strings.HasPrefix(name, "pa-") }, "Pocket Audio")
}

func newAppProxy(backend string, allowed func(string) bool, cookieAllowed func(string) bool, name string) (http.Handler, error) {
	u, err := url.Parse(backend)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || net.ParseIP(u.Hostname()) == nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		return nil, errors.New("app backend must be a loopback HTTP origin")
	}
	proxy := &httputil.ReverseProxy{Transport: &http.Transport{Proxy: nil, ResponseHeaderTimeout: 120 * time.Second}, Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(u)
		p.Out.Host = p.In.Host
		p.SetXForwarded()
		p.Out.Header.Del("Forwarded")
		p.Out.Header.Del("Cookie")
		for _, c := range p.In.Cookies() {
			if cookieAllowed(c.Name) {
				p.Out.AddCookie(c)
			}
		}
	}, ModifyResponse: func(res *http.Response) error {
		cookies := res.Cookies()
		res.Header.Del("Set-Cookie")
		for _, c := range cookies {
			if cookieAllowed(c.Name) {
				res.Header.Add("Set-Cookie", c.String())
			}
		}
		return nil
	}, ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Retry-After", "10")
		w.WriteHeader(503)
		_, _ = w.Write([]byte(`<!doctype html><title>` + name + ` is starting</title><h1>` + name + ` is unavailable</h1><p>Unlock your device and let the app start, then refresh this page.</p>`))
	}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed(r.Host) {
			http.Error(w, "unrecognized host", 403)
			return
		}
		proxy.ServeHTTP(w, r)
	}), nil
}
