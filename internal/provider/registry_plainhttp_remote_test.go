package provider

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// plainHTTPRegistryClient returns a registry client for the non-loopback name
// reg.test:5000 whose connections all go to srv (a plain-HTTP server).
func plainHTTPRegistryClient(t *testing.T, pd *providerData, srv *httptest.Server, insecureSkipVerify bool) *p3Registry {
	t.Helper()
	r := newP3Registry(pd, "reg.test:5000", "app", insecureSkipVerify)
	tr := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
	if old, ok := r.hc.Transport.(*http.Transport); ok && old != nil {
		tr.TLSClientConfig = old.TLSClientConfig
	}
	r.hc.Transport = tr
	return r
}

// TestRegistryPlainHTTPRemoteDeclared: a registry the daemon lists in
// insecure-registries (IndexConfigs, Secure=false) is read over plain HTTP
// after HTTPS fails, with and without insecure_skip_verify.
func TestRegistryPlainHTTPRemoteDeclared(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	for _, skip := range []bool{false, true} {
		f, pd := newP3eFake(t)
		f.json("GET /info", map[string]any{"RegistryConfig": map[string]any{
			"IndexConfigs": map[string]any{"reg.test:5000": map[string]any{"Name": "reg.test:5000", "Secure": false}},
		}})
		r := plainHTTPRegistryClient(t, pd, srv, skip)
		var out map[string]any
		if _, err := r.getJSON(context.Background(), "/v2/app/manifests/v1", &out); err != nil {
			t.Fatalf("skip=%v: declared plain-HTTP registry not read: %v", skip, err)
		}
		if r.base != "http://reg.test:5000" {
			t.Errorf("skip=%v: base %q", skip, r.base)
		}
	}
}

// TestRegistryPlainHTTPRemoteDeclaredCIDR: an address inside an
// InsecureRegistryCIDRs entry counts as declared.
func TestRegistryPlainHTTPRemoteDeclaredCIDR(t *testing.T) {
	f, pd := newP3eFake(t)
	f.json("GET /info", map[string]any{"RegistryConfig": map[string]any{"InsecureRegistryCIDRs": []string{"10.1.0.0/16"}}})
	if !regDaemonDeclaresInsecure(context.Background(), pd, "10.1.2.3:5000") {
		t.Error("10.1.2.3 is inside 10.1.0.0/16")
	}
	if regDaemonDeclaresInsecure(context.Background(), pd, "10.2.2.3:5000") {
		t.Error("10.2.2.3 is outside the declared CIDR")
	}
}

// TestRegistryPlainHTTPNeverUndeclared: a registry the daemon does not list is
// never retried over plain HTTP, whatever insecure_skip_verify says: the
// plain-HTTP server sees no request that carries a manifest read.
func TestRegistryPlainHTTPNeverUndeclared(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	cases := map[string]map[string]any{
		"no registry config": {},
		"other host listed": {"RegistryConfig": map[string]any{
			"IndexConfigs": map[string]any{"other.test:5000": map[string]any{"Name": "other.test:5000", "Secure": false}}}},
		"host listed as secure": {"RegistryConfig": map[string]any{
			"IndexConfigs": map[string]any{"reg.test:5000": map[string]any{"Name": "reg.test:5000", "Secure": true}}}},
	}
	for name, info := range cases {
		for _, skip := range []bool{false, true} {
			f, pd := newP3eFake(t)
			f.json("GET /info", info)
			r := plainHTTPRegistryClient(t, pd, srv, skip)
			var out map[string]any
			if _, err := r.getJSON(context.Background(), "/v2/app/manifests/v1", &out); err == nil {
				t.Fatalf("%s skip=%v: undeclared registry was read", name, skip)
			}
			if r.base == "http://reg.test:5000" {
				t.Errorf("%s skip=%v: fell back to http", name, skip)
			}
		}
	}
	// The HTTPS attempts reach the plain server (it answers them with an HTTP
	// reply to a TLS hello), but none of them is an HTTP GET for the path.
	if n := hits.Load(); n != 0 {
		t.Errorf("plain-HTTP server saw %d well-formed HTTP requests", n)
	}
}
