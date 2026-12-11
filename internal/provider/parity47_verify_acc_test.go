package provider

// Acceptance tests behind reference/verification/results/parity-4-7.csv: six behaviours kreuzwerker shipped between
// v4.6.0 and v4.7.0 (#1003 is covered by TestAccComposeVerifyOutOfBand). Run on the dind harness manager. Names that
// match $SwarmAccRegex need the -SwarmInit pass. Nothing here fixes the provider: each test asserts what it does today.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
)

// Row parity-4-7 (#1017): nano_cpus is applied, read back from the daemon, and changing it updates the container in
// place (same container ID, update action) instead of replacing it.
func TestAccContainerVerify47_cpusReadBack(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-v47cpu")
	cfg := func(nano int64) string {
		return fmt.Sprintf(`
resource "docker_container" "c" {
  name      = %q
  image     = "busybox:1.36"
  command   = ["sleep", "3600"]
  nano_cpus = %d
}
`, name, nano)
	}
	var first string
	nanoIs := func(want int64) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			insp, err := ctrP3Inspect(t, s, "docker_container.c")
			if err != nil {
				return err
			}
			if insp.HostConfig.NanoCPUs != want {
				return fmt.Errorf("daemon NanoCPUs = %d, want %d", insp.HostConfig.NanoCPUs, want)
			}
			return nil
		}
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{
				Config: cfg(1500000000),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("docker_container.c", "nano_cpus", "1500000000"),
					nanoIs(1500000000),
					func(s *terraform.State) (err error) { first, err = p3Attr(s, "docker_container.c", "id"); return },
				),
			},
			{ // a refresh alone changes nothing
				RefreshState: true,
				PlanOnly:     true,
			},
			{
				Config: cfg(2000000000),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("docker_container.c", plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeTestCheckFunc(
					nanoIs(2000000000),
					func(s *terraform.State) error {
						if id, _ := p3Attr(s, "docker_container.c", "id"); id != first {
							return fmt.Errorf("container replaced (%s -> %s); nano_cpus is expected to update in place", first, id)
						}
						return nil
					},
				),
			},
		},
	})
}

// Row parity-4-7 (#1011): the same duration spelled "60s" and "1m" is one value. Every duration attribute uses the
// semantic-equality string type (duration_type.go): the daemon's spelling is never shown, the configured one is kept
// ("60s" read back as "1m0s" is no diff), and a configuration edited from "60s" to "1m" plans no change. This was an
// in-place diff before; durationSpellingDiff is false now, and flipping it back would make these tests expect one.
const durationSpellingDiff = false

func TestAccContainerVerify47_durationSpelling(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-v47dur")
	cfg := func(interval, start string) string {
		return fmt.Sprintf(`
resource "docker_container" "c" {
  name    = %q
  image   = "busybox:1.36"
  command = ["sleep", "3600"]
  healthcheck {
    test         = ["CMD", "true"]
    interval     = %q
    start_period = %q
  }
}
`, name, interval, start)
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             ctrP3CheckDestroy(t),
		Steps: []resource.TestStep{
			{Config: cfg("60s", "120s")}, // the framework's empty post-apply plan proves "1m0s" read back is no diff
			{
				Config:             cfg("1m", "2m"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: durationSpellingDiff,
			},
		},
	})
}

// Row parity-4-7 (#1011), service side: same two steps on update_config.delay.
func TestAccServiceVerify47_durationSpelling(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-v47sdur")
	cfg := func(delay string) string {
		return fmt.Sprintf(`
resource "docker_service" "s" {
  name     = %q
  image    = "busybox:1.36"
  command  = ["sleep", "3600"]
  replicas = 0
  update_config {
    delay = %q
  }
  converge_config {
    timeout = "2m"
  }
}
`, name, delay)
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg("60s")},
			{
				Config:             cfg("1m"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: durationSpellingDiff,
			},
		},
	})
}

// Row parity-4-7 (#1008): a service whose spec has no endpoint spec is read (import, plan) without a crash. The test
// creates it through the Engine API with Spec.EndpointSpec nil; the daemon may fill a default in, which the check logs.
func TestAccServiceVerify47_noEndpointSpec(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	c := testAccDockerClient(t)
	ctx := context.Background()
	name := acctest.RandomWithPrefix("tfacc-v47ep")
	out, err := c.ServiceCreate(ctx, client.ServiceCreateOptions{Spec: swarm.ServiceSpec{
		Annotations: swarm.Annotations{Name: name},
		Mode:        swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: new(uint64)}},
		TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{
			Image: hAccImage("busybox:1.36"), Command: []string{"sleep", "3600"},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svcRemoveAndWait(context.Background(), c, out.ID, 2*time.Minute) })
	if got, err := c.ServiceInspect(ctx, out.ID, client.ServiceInspectOptions{}); err == nil {
		t.Logf("daemon reports Spec.EndpointSpec == nil: %v", got.Service.Spec.EndpointSpec == nil)
	}
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config:             "locals {\n  v47 = 1\n}\n",
			ResourceName:       "docker_service.g",
			ImportState:        true,
			ImportStateKind:    resource.ImportBlockWithID,
			ImportStateId:      name,
			GenerateConfig:     true,
			ExpectNonEmptyPlan: true,
		}},
	})
}

// ---------------------------------------------------------------------------
// #1025: transient inspect errors

// flakyDaemon is a reverse proxy in front of DOCKER_HOST (plain tcp only) that answers 500 to the inspect call of one
// object kind while fail is set. It points DOCKER_HOST at itself for the rest of the test.
type flakyDaemon struct {
	fail atomic.Bool
	hits atomic.Int32
}

func newFlakyDaemon(t *testing.T, inspect *regexp.Regexp) *flakyDaemon {
	t.Helper()
	real := os.Getenv("DOCKER_HOST")
	if !strings.HasPrefix(real, "tcp://") {
		t.Skipf("DOCKER_HOST %q is not plain tcp://", real)
	}
	up, err := url.Parse("http://" + strings.TrimPrefix(real, "tcp://"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"} {
		if os.Getenv(v) != "" {
			t.Skipf("%s is set; the proxy speaks plain HTTP", v)
		}
	}
	f := &flakyDaemon{}
	rp := httputil.NewSingleHostReverseProxy(up)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.fail.Load() && r.Method == http.MethodGet && inspect.MatchString(r.URL.Path) {
			f.hits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"transient daemon failure"}`))
			return
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String())
	return f
}

// verifyTransientRead runs: apply; a refresh while inspect answers 500 (must error, must keep the object in state, so
// the next plan is empty); then the object is removed behind Terraform's back and the next plan must show it gone.
func verifyTransientRead(t *testing.T, cfg string, inspect *regexp.Regexp, remove func(ctx context.Context, c *client.Client) error) {
	t.Helper()
	f := newFlakyDaemon(t, inspect)
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig:    func() { f.fail.Store(true) },
				RefreshState: true,
				ExpectError:  regexp.MustCompile(`transient daemon failure`),
			},
			{
				PreConfig: func() {
					f.fail.Store(false)
					if f.hits.Load() == 0 {
						t.Error("the proxy never saw an inspect call; the test did not exercise the read")
					}
				},
				Config:   cfg, // still in state: an empty plan, not a create
				PlanOnly: true,
			},
			{
				PreConfig: func() {
					if err := remove(context.Background(), testAccDockerClient(t)); err != nil {
						t.Fatal(err)
					}
				},
				Config:             cfg, // really gone: dropped from state, the plan creates it
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

var (
	inspectNetwork = regexp.MustCompile(`^(/v[0-9.]+)?/networks/[^/]+$`)
	inspectConfig  = regexp.MustCompile(`^(/v[0-9.]+)?/configs/[^/]+$`)
	inspectSecret  = regexp.MustCompile(`^(/v[0-9.]+)?/secrets/[^/]+$`)
	inspectPlugin  = regexp.MustCompile(`^(/v[0-9.]+)?/plugins/[^/]+/json$`)
)

// Row parity-4-7 (#1025): network.
func TestAccNetworkVerify47_transientRead(t *testing.T) {
	testAccPreCheck(t)
	name := acctest.RandomWithPrefix("tfacc-v47net")
	t.Cleanup(func() {
		_, _ = testAccDockerClient(t).NetworkRemove(context.Background(), name, client.NetworkRemoveOptions{})
	})
	verifyTransientRead(t, fmt.Sprintf("resource \"docker_network\" \"n\" {\n  name = %q\n}\n", name), inspectNetwork,
		func(ctx context.Context, c *client.Client) error {
			_, err := c.NetworkRemove(ctx, name, client.NetworkRemoveOptions{})
			return err
		})
}

// Row parity-4-7 (#1025): config.
func TestAccDockerConfigVerify47_transientRead(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-v47cfg")
	t.Cleanup(func() {
		_, _ = testAccDockerClient(t).ConfigRemove(context.Background(), name, client.ConfigRemoveOptions{})
	})
	verifyTransientRead(t, fmt.Sprintf("resource \"docker_config\" \"c\" {\n  name = %q\n  data = base64encode(\"x=1\")\n}\n", name), inspectConfig,
		func(ctx context.Context, c *client.Client) error {
			_, err := c.ConfigRemove(ctx, name, client.ConfigRemoveOptions{})
			return err
		})
}

// Row parity-4-7 (#1025): secret.
func TestAccSecretVerify47_transientRead(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-v47sec")
	t.Cleanup(func() {
		_, _ = testAccDockerClient(t).SecretRemove(context.Background(), name, client.SecretRemoveOptions{})
	})
	verifyTransientRead(t, fmt.Sprintf("resource \"docker_secret\" \"s\" {\n  name = %q\n  data = base64encode(\"pw\")\n}\n", name), inspectSecret,
		func(ctx context.Context, c *client.Client) error {
			_, err := c.SecretRemove(ctx, name, client.SecretRemoveOptions{})
			return err
		})
}

// Row parity-4-7 (#1025): plugin.
func TestAccPluginVerify47_transientRead(t *testing.T) {
	testAccPreCheck(t)
	ref := testAccPluginPreCheck(t)
	t.Cleanup(func() {
		_, _ = testAccDockerClient(t).PluginRemove(context.Background(), "tfacc-v47plugin", client.PluginRemoveOptions{Force: true})
	})
	verifyTransientRead(t, fmt.Sprintf(`
resource "docker_plugin" "p" {
  name                  = %q
  alias                 = "tfacc-v47plugin"
  grant_all_permissions = true
  enabled               = false
  force_destroy         = true
}
`, ref), inspectPlugin,
		func(ctx context.Context, c *client.Client) error {
			_, err := c.PluginRemove(ctx, "tfacc-v47plugin", client.PluginRemoveOptions{Force: true})
			return err
		})
}
