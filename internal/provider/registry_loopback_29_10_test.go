package provider

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

// Engine 29.10 omits 127.0.0.0/8 from InsecureRegistryCIDRs once
// insecure-registries is configured explicitly. The provider follows GET /info
// only, so a loopback registry is read over plain HTTP exactly when the daemon
// lists it.

// loopbackPlain starts a plain-HTTP server on 127.0.0.1 and counts the
// requests that arrive as well-formed HTTP.
func loopbackPlain(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func readLoopback(t *testing.T, info map[string]any, srv *httptest.Server) (*p3Registry, error) {
	t.Helper()
	f, pd := newP3eFake(t)
	if info != nil {
		f.json("GET /info", info)
	} else {
		f.on("GET /info", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	}
	r := newP3Registry(pd, srv.Listener.Addr().String(), "app", false)
	var out map[string]any
	_, err := r.getJSON(context.Background(), "/v2/app/manifests/v1", &out)
	return r, err
}

func TestRegistryLoopbackRefusedWithoutDaemonListing(t *testing.T) {
	// 29.10 with insecure-registries configured: no loopback entry anywhere.
	info29 := map[string]any{"RegistryConfig": map[string]any{
		"IndexConfigs":          map[string]any{"other.example:5000": map[string]any{"Name": "other.example:5000", "Secure": false}},
		"InsecureRegistryCIDRs": []string{"10.0.0.0/8"},
	}}
	for name, info := range map[string]map[string]any{"29.10 explicit list": info29, "no registry config": {}, "info fails": nil} {
		srv, n := loopbackPlain(t)
		r, err := readLoopback(t, info, srv)
		if err == nil || r.base == "http://"+srv.Listener.Addr().String() {
			t.Errorf("%s: loopback registry was read over plain HTTP (err=%v)", name, err)
		}
		if n.Load() != 0 {
			t.Errorf("%s: plain-HTTP server saw %d requests", name, n.Load())
		}
	}
}

func TestRegistryLoopbackAllowedWhenDaemonListsIt(t *testing.T) {
	for name, mk := range map[string]func(host string) map[string]any{
		"loopback CIDR": func(string) map[string]any {
			return map[string]any{"RegistryConfig": map[string]any{"InsecureRegistryCIDRs": []string{"127.0.0.0/8"}}}
		},
		"by name": func(h string) map[string]any {
			return map[string]any{"RegistryConfig": map[string]any{"IndexConfigs": map[string]any{h: map[string]any{"Name": h, "Secure": false}}}}
		},
	} {
		srv, n := loopbackPlain(t)
		r, err := readLoopback(t, mk(srv.Listener.Addr().String()), srv)
		if err != nil || n.Load() == 0 || r.base != "http://"+srv.Listener.Addr().String() {
			t.Errorf("%s: err=%v hits=%d base=%q, want a plain-HTTP read", name, err, n.Load(), r.base)
		}
	}
}

func TestRegDaemonDeclaresInsecureResolvesNames(t *testing.T) {
	old := regLookupHost
	t.Cleanup(func() { regLookupHost = old })
	regLookupHost = func(_ context.Context, h string) ([]netip.Addr, error) {
		switch h {
		case "reg.internal":
			return []netip.Addr{netip.MustParseAddr("10.1.2.3")}, nil
		case "localhost":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: h}
	}
	f, pd := newP3eFake(t)
	f.json("GET /info", map[string]any{"RegistryConfig": map[string]any{"InsecureRegistryCIDRs": []string{"10.1.0.0/16"}}})
	ctx := context.Background()
	for host, want := range map[string]bool{
		"reg.internal:5000": true,  // name resolving into the CIDR
		"10.1.9.9:5000":     true,  // literal IP in the CIDR
		"localhost:5000":    false, // resolves to loopback, which the daemon does not list
		"127.0.0.1:5000":    false,
		"unknown.test:5000": false, // lookup failure: not insecure
	} {
		if got := regDaemonDeclaresInsecure(ctx, pd, host); got != want {
			t.Errorf("%s: got %v want %v", host, got, want)
		}
	}
}

// deleteLoopback runs the manifest DELETE against a plain-HTTP server on
// 127.0.0.1 with the given /info answer.
func deleteLoopback(t *testing.T, info map[string]any) (int32, error) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			n.Add(1)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	f, pd := newP3eFake(t)
	f.json("GET /info", info)
	hc := &http.Client{Timeout: 10 * time.Second}
	err := registryImageDeleteWith(context.Background(), pd, hc, srv.Listener.Addr().String()+"/team/app:v1", "sha256:abc", "", "")
	return n.Load(), err
}

func TestRegistryImageDeleteLoopbackFollowsDaemon(t *testing.T) {
	n, err := deleteLoopback(t, map[string]any{"RegistryConfig": map[string]any{
		"IndexConfigs": map[string]any{"other.example:5000": map[string]any{"Name": "other.example:5000", "Secure": false}}}})
	if err == nil || n != 0 {
		t.Errorf("unlisted loopback: deletes=%d err=%v, want an error and no DELETE", n, err)
	}
	n, err = deleteLoopback(t, map[string]any{"RegistryConfig": map[string]any{"InsecureRegistryCIDRs": []string{"127.0.0.0/8"}}})
	if err != nil || n != 1 {
		t.Errorf("listed loopback: deletes=%d err=%v, want one DELETE", n, err)
	}
}
