package provider

// Acceptance tests behind reference/verification/results/swarm.csv. Run on the dind harness manager (-SwarmInit pass).

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/moby/moby/client"
)

// TestAccSwarmVerify_serviceDeleteWaitsForTasks: a service whose task ignores SIGTERM (PID 1 sleep, 8s grace period)
// has no task container left on the node once terraform destroy returns, so destroy waited for the task to end.
func TestAccSwarmVerify_serviceDeleteWaitsForTasks(t *testing.T) {
	testAccPreCheck(t)
	_ = swarmAccManagerAddr(t)
	name := acctest.RandomWithPrefix("tfacc-svcdel")
	cfg := fmt.Sprintf(`
resource "docker_service" "d" {
  name              = %q
  image             = "busybox:1.36"
  command           = ["sleep", "3600"]
  stop_grace_period = "8s"
  placement {
    constraints = ["node.role==manager"]
  }
  converge_config {
    timeout = "2m"
  }
}
`, name)
	var serviceID string
	taskContainers := func() (int, error) {
		res, err := testAccDockerClient(t).ContainerList(context.Background(), client.ContainerListOptions{All: true,
			Filters: client.Filters{}.Add("label", "com.docker.swarm.service.name="+name)})
		return len(res.Items), err
	}
	var started time.Time
	hAccTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if _, err := testAccDockerClient(t).ServiceInspect(context.Background(), serviceID, client.ServiceInspectOptions{}); !isNotFound(err) {
				return fmt.Errorf("service %s still exists (err=%v)", serviceID, err)
			}
			n, err := taskContainers()
			if err != nil {
				return err
			}
			if n != 0 {
				return fmt.Errorf("%d task container(s) of %s still exist right after destroy", n, name)
			}
			t.Logf("destroy returned after %s with no task container left", time.Since(started))
			return nil
		},
		Steps: []resource.TestStep{{
			Config: cfg,
			Check: resource.ComposeAggregateTestCheckFunc(
				func(s *terraform.State) error {
					var err error
					serviceID, err = p3Attr(s, "docker_service.d", "id")
					if err != nil {
						return err
					}
					for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(time.Second) {
						n, err := taskContainers()
						if err != nil {
							return err
						}
						if n > 0 {
							break
						}
						if time.Now().After(deadline) {
							return fmt.Errorf("no task container before destroy")
						}
					}
					started = time.Now()
					return nil
				},
			),
		}},
	})
}
