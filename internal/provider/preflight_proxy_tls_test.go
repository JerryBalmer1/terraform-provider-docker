package provider

import (
	"context"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// connectProxy is a minimal HTTP CONNECT proxy; seen counts the tunnels it relayed.
func connectProxy(t *testing.T, seen *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
			return
		}
		up, err := net.Dial("tcp", r.Host)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		seen.Add(1)
		conn, brw, _ := w.(http.Hijacker).Hijack()
		_, _ = conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go func() { _, _ = io.Copy(up, brw); up.Close() }()
		go func() { _, _ = io.Copy(conn, up); conn.Close() }()
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestDaemonProxyTLSDiagnostic: a certificate failure on a TLS daemon reached
// through an HTTP proxy carries the provider's TLS diagnostic, names the proxy
// host and never the proxy's credentials; a verifying handshake still works.
func TestDaemonProxyTLSDiagnostic(t *testing.T) {
	daemon := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("OK")) }))
	t.Cleanup(daemon.Close)
	var seen atomic.Int32
	proxy := connectProxy(t, &seen)
	pu, _ := url.Parse(proxy.URL)
	pu.User = url.UserPassword("proxyuser", "proxy-s3cret")

	old := daemonProxyFunc
	daemonProxyFunc = func(*http.Request) (*url.URL, error) { return pu, nil }
	t.Cleanup(func() { daemonProxyFunc = old })

	ep := endpointConfig{Host: "tcp://" + daemon.Listener.Addr().String(), HostSource: hostSourceArgument, CA: "x"}
	get := func(roots *x509.CertPool) (string, error) {
		cfg := daemon.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		cfg.RootCAs = roots
		cfg.ServerName = ""
		tr := &http.Transport{Proxy: func(*http.Request) (*url.URL, error) { return pu, nil }, TLSClientConfig: daemonProxyTLSConfig(ep, cfg)}
		defer tr.CloseIdleConnections()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+daemon.Listener.Addr().String()+"/", nil)
		resp, err := (&http.Client{Transport: tr}).Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b), nil
	}

	good := x509.NewCertPool()
	good.AddCert(daemon.Certificate())
	if body, err := get(good); err != nil || body != "OK" {
		t.Fatalf("verifying through the proxy: %q, %v", body, err)
	}
	if seen.Load() == 0 {
		t.Fatal("the request did not go through the proxy")
	}

	_, err := get(x509.NewCertPool()) // trusts nothing
	if err == nil {
		t.Fatal("a handshake with an untrusted certificate succeeded through the proxy")
	}
	msg := err.Error()
	for _, want := range []string{"TLS failure talking to the Docker daemon", "unknown authority", "HTTP proxy " + pu.Host} {
		if !strings.Contains(msg, want) {
			t.Errorf("error lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "proxy-s3cret") || strings.Contains(msg, "proxyuser") {
		t.Errorf("error leaks the proxy credentials:\n%s", msg)
	}
}

// Without a proxy the text does not mention one.
func TestDaemonFailureTextNoProxy(t *testing.T) {
	old := daemonProxyFunc
	daemonProxyFunc = func(*http.Request) (*url.URL, error) { return nil, nil }
	t.Cleanup(func() { daemonProxyFunc = old })
	_, det := daemonFailureText(endpointConfig{Host: "tcp://h:2376"}, x509.UnknownAuthorityError{})
	if strings.Contains(det, "proxy") {
		t.Errorf("no proxy in play, but the diagnostic says: %s", det)
	}
}
