package bootgateway

import (
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

// NewInferenceProxy exposes only the private gateway's bearer-authenticated
// inference surface. Console cookies never authorize application API calls.
func NewInferenceProxy(origin string) (http.Handler, error) {
	u, e := url.Parse(origin)
	if e != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || net.ParseIP(u.Hostname()) == nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		return nil, errors.New("inference upstream must be a loopback HTTP origin")
	}
	return &httputil.ReverseProxy{Transport: &http.Transport{Proxy: nil, ResponseHeaderTimeout: 10 * time.Minute}, FlushInterval: -1, ErrorLog: log.New(io.Discard, "", 0), Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(u)
		p.Out.Host = u.Host
		p.Out.Header.Del("Cookie")
		p.Out.Header.Del("Forwarded")
		p.Out.Header.Del("X-Forwarded-For")
		p.Out.Header.Del("X-Forwarded-Host")
		p.Out.Header.Del("X-Forwarded-Proto")
		if p.In.Header.Get("Origin") != "" {
			p.Out.Header.Set("Origin", u.String())
		}
	}, ErrorHandler: func(w http.ResponseWriter, r *http.Request, _ error) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(503)
		w.Write([]byte(`{"error":{"type":"device_unavailable","message":"The device inference gateway is unavailable. Unlock the device and check its services."}}`))
	}}, nil
}
