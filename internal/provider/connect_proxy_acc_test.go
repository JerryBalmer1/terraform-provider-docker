package provider

// Verification lane "connect", row connect.works-behind-https-proxy: the provider reaching a TLS Engine through a real
// forward proxy (squid, compose service `proxy`, TF_ACC_HTTPS_PROXY) with HTTPS_PROXY set.
//
// The Engine is the harness's tlsnode, named tcp://tlsnode:2376 (TF_ACC_TLS_HOST_BEHIND_PROXY): that name resolves only
// inside the harness network, where the proxy lives, so the request can only get there through the proxy. Go reads the
// proxy environment once per process, so the client half runs in a child process of this test binary with HTTPS_PROXY
// set (TestAccConnectVerify_httpsProxyChild); the parent checks squid's access log for the CONNECT.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/moby/moby/client"
)

const connectProxyChildEnv = "TPD_CONNECT_PROXY_CHILD"

func TestAccConnectVerify_httpsProxy(t *testing.T) {
	testAccPreCheck(t)
	if os.Getenv(connectProxyChildEnv) == "1" {
		t.Skip("the child process runs TestAccConnectVerify_httpsProxyChild")
	}
	proxy := os.Getenv("TF_ACC_HTTPS_PROXY")
	if proxy == "" || os.Getenv("TF_ACC_TLS_HOST_BEHIND_PROXY") == "" {
		t.Skip("TF_ACC_HTTPS_PROXY / TF_ACC_TLS_HOST_BEHIND_PROXY not set (test/harness proxy service); skipping")
	}
	p3RequireCompose(t)
	_ = p3TLSEndpoint(t)
	since := time.Now().Add(-2 * time.Second).UTC().Format(time.RFC3339)

	cmd := exec.Command(os.Args[0], "-test.run=^TestAccConnectVerify_httpsProxyChild$", "-test.v", "-test.count=1", "-test.timeout=20m")
	cmd.Env = append(os.Environ(), connectProxyChildEnv+"=1", "HTTPS_PROXY="+proxy, "https_proxy="+proxy,
		"NO_PROXY=127.0.0.1,localhost,::1", "no_proxy=127.0.0.1,localhost,::1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "--- PASS: TestAccConnectVerify_httpsProxyChild") {
		t.Fatalf("the child did not run its test (skipped?):\n%s", out)
	}

	// The proxy saw the tunnel: squid logs "CONNECT tlsnode:2376" with TCP_TUNNEL/200 for every connection it relayed.
	// Squid writes its access log in the background, so the line can trail the child's exit: poll for up to 15 s.
	tunnel := regexp.MustCompile(`TCP_TUNNEL/200 .*CONNECT tlsnode:2376`)
	var logs string
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(time.Second) {
		var err error
		if logs, err = connectProxyLogs(since); err != nil {
			t.Fatal(err)
		}
		if tunnel.MatchString(logs) || time.Now().After(deadline) {
			break
		}
	}
	if !tunnel.MatchString(logs) {
		t.Fatalf("no CONNECT tlsnode:2376 tunnel in the proxy's access log since %s:\n%s", since, logs)
	}
}

// connectProxyLogs returns what the proxy service logged since t (compose against the HOST daemon, like p3Compose).
func connectProxyLogs(since string) (string, error) {
	cmd := exec.Command("docker", "compose", "-f", filepath.FromSlash(os.Getenv("TF_ACC_HARNESS_COMPOSE")), "logs", "--no-log-prefix", "--since", since, "proxy")
	for _, kv := range os.Environ() {
		switch strings.ToUpper(strings.SplitN(kv, "=", 2)[0]) {
		case "DOCKER_HOST", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH", "DOCKER_CONTEXT":
			continue
		}
		cmd.Env = append(cmd.Env, kv)
	}
	b, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker compose logs proxy: %v: %s", err, b)
	}
	return string(b), nil
}

// connectOtherCA writes a self-signed CA certificate that signed nothing the harness uses, and returns its path.
func connectOtherCA(t *testing.T) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "not the harness CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "other-ca.pem")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestAccConnectVerify_httpsProxyChild runs with HTTPS_PROXY in its environment (started by the test above).
func TestAccConnectVerify_httpsProxyChild(t *testing.T) {
	if os.Getenv(connectProxyChildEnv) != "1" {
		t.Skip("started by TestAccConnectVerify_httpsProxy")
	}
	testAccPreCheck(t)
	behind := os.Getenv("TF_ACC_TLS_HOST_BEHIND_PROXY")
	ep := p3TLSEndpoint(t) // the same daemon by its published loopback address (no proxy for loopback)
	provider := func(ca string) string {
		return fmt.Sprintf(`
provider "docker" {
  host = %q
  tls {
    ca   = %q
    cert = %q
    key  = %q
  }
}
`, behind, p3HCLPath(ca), p3HCLPath(ep.Cert), p3HCLPath(ep.Key))
	}

	// 1. Create and destroy a volume on the TLS daemon through the proxy.
	name := acctest.RandomWithPrefix("tfacc-proxy")
	vol := fmt.Sprintf("\nresource \"docker_volume\" \"v\" {\n  name = %q\n}\n", name)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             tlsP3VolumeCheck(t, ep, name, false),
		Steps: []resource.TestStep{{
			Config: provider(ep.CA) + vol,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("docker_volume.v", "id", name),
				tlsP3VolumeCheck(t, ep, name, true),
			),
		}},
	})

	// 2. A TLS failure behind the proxy: the daemon's certificate is not signed by the configured CA.
	other := connectOtherCA(t)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:      provider(other) + vol,
			ExpectError: regexp.MustCompile(`(?is)x509: certificate signed by unknown authority`),
		}},
	})

	// 3. The TLS diagnostic through the proxy. With a proxy, http.Transport runs the handshake itself after CONNECT and
	// never calls DialTLSContext; daemonProxyTLSConfig moves certificate verification into VerifyConnection so the
	// operation's error carries the same diagnostic as without a proxy (the loopback address bypasses it), and the
	// proxied one names the proxy host.
	const diagnostic = "TLS failure talking to the Docker daemon"
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	proxied := endpointConfig{Host: behind, CA: other, Cert: ep.Cert, Key: ep.Key}
	direct := endpointConfig{Host: ep.Host, CA: other, Cert: ep.Cert, Key: ep.Key}
	opErr := func(e endpointConfig) (string, *client.Client) {
		c, err := newDockerClient(e)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_, err = c.VolumeList(ctx, client.VolumeListOptions{})
		if err == nil {
			t.Fatalf("%s: a volume list with the wrong CA succeeded", e.Host)
		}
		return err.Error(), c
	}
	if msg, _ := opErr(direct); !strings.Contains(msg, diagnostic) || !strings.Contains(msg, "unknown authority") || strings.Contains(msg, "HTTP proxy") {
		t.Errorf("direct (no proxy): the operation error should carry the TLS diagnostic and no proxy mention:\n%s", msg)
	}
	msg, c := opErr(proxied)
	if !strings.Contains(msg, diagnostic) || !strings.Contains(msg, "unknown authority") {
		t.Errorf("behind the proxy: the operation error should carry the TLS diagnostic and the x509 cause, got:\n%s", msg)
	}
	if pu, err := url.Parse(os.Getenv("HTTPS_PROXY")); err != nil || !strings.Contains(msg, "HTTP proxy "+pu.Host) {
		t.Errorf("behind the proxy: the diagnostic should name the proxy host %q:\n%s", os.Getenv("HTTPS_PROXY"), msg)
	}
	var diags diag.Diagnostics
	checkDockerDaemon(ctx, c, proxied, DefaultMinAPIVersion, &diags)
	found := false
	for _, w := range diags.Warnings() {
		if w.Summary() == diagnostic {
			found = true
		}
	}
	if !found {
		t.Errorf("the Configure preflight should classify the proxied TLS failure (%q); diagnostics: %v", diagnostic, diags)
	}
}
