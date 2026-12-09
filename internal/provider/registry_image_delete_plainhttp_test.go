package provider

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// deleteViaPlainServer runs registryImageDeleteWith for the non-loopback name
// reg.test:5000, every connection going to a plain-HTTP server that counts the
// DELETE requests it receives. info is the daemon's GET /info answer.
func deleteViaPlainServer(t *testing.T, info map[string]any) (deletes int32, err error) {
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
	hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}}
	err = registryImageDeleteWith(context.Background(), pd, hc, "reg.test:5000/team/app:v1", "sha256:abc", "", "")
	return n.Load(), err
}

// TestRegistryImageDeletePlainHTTPListed: a registry the daemon lists as
// insecure gets the DELETE over plain HTTP after HTTPS fails.
func TestRegistryImageDeletePlainHTTPListed(t *testing.T) {
	for name, info := range map[string]map[string]any{
		"index entry": {"RegistryConfig": map[string]any{
			"IndexConfigs": map[string]any{"reg.test:5000": map[string]any{"Name": "reg.test:5000", "Secure": false}}}},
	} {
		n, err := deleteViaPlainServer(t, info)
		if err != nil || n != 1 {
			t.Errorf("%s: deletes=%d err=%v, want exactly one DELETE and no error", name, n, err)
		}
	}
}

// TestRegistryImageDeletePlainHTTPUnlisted: a registry the daemon does not list
// is never retried over plain HTTP.
func TestRegistryImageDeletePlainHTTPUnlisted(t *testing.T) {
	for name, info := range map[string]map[string]any{
		"no registry config": {},
		"other host listed": {"RegistryConfig": map[string]any{
			"IndexConfigs": map[string]any{"other.test:5000": map[string]any{"Name": "other.test:5000", "Secure": false}}}},
	} {
		n, err := deleteViaPlainServer(t, info)
		if err == nil || n != 0 {
			t.Errorf("%s: deletes=%d err=%v, want an error and no plain-HTTP DELETE", name, n, err)
		}
	}
}

// TestRegistryImageDeletePlainHTTPSecure: a host listed as secure is never retried.
func TestRegistryImageDeletePlainHTTPSecure(t *testing.T) {
	n, err := deleteViaPlainServer(t, map[string]any{"RegistryConfig": map[string]any{
		"IndexConfigs": map[string]any{"reg.test:5000": map[string]any{"Name": "reg.test:5000", "Secure": true}}}})
	if err == nil || n != 0 {
		t.Errorf("deletes=%d err=%v, want an error and no plain-HTTP DELETE", n, err)
	}
}
