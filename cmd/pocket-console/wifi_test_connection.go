package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

// Test a fixed public HTTPS endpoint with the socket bound to the device's
// reported Wi-Fi address. This does not change radios, routes or DNS settings.
func (m *consoleAdministration) testWiFiConnection(ctx context.Context) (string, error) {
	w, e := m.api.WiFiStatus(ctx)
	if e != nil || w == nil || !w.Enabled || !w.IsConnected {
		return "", errors.New("Wi-Fi is not connected")
	}
	ip := net.ParseIP(w.Address())
	if ip == nil || ip.To4() == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() {
		return "", errors.New("The Wi-Fi service did not report a usable IPv4 address")
	}
	dialer := &net.Dialer{Timeout: 8 * time.Second, LocalAddr: &net.TCPAddr{IP: ip}}
	transport := &http.Transport{Proxy: nil, DialContext: dialer.DialContext, TLSHandshakeTimeout: 8 * time.Second}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, _ := http.NewRequestWithContext(ctx, http.MethodHead, "https://dev.tiiny.ai/", nil)
	response, e := client.Do(request)
	if e != nil {
		return "", errors.New("The Wi-Fi-bound HTTPS connection failed. Local Wi-Fi may still work; check internet access and DNS")
	}
	response.Body.Close()
	return "A TLS-verified HTTPS connection to Tiiny's developer site succeeded using the current Wi-Fi address.", nil
}
