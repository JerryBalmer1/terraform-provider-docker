package provider

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// TestVerifyTerraform_importEveryResource: capability row "terraform import for every
// resource". Every registered resource must implement ResourceWithImportState. Acceptance
// coverage of each import is the ImportState steps in the TestAcc* functions.
func TestVerifyTerraform_importEveryResource(t *testing.T) {
	ctx := context.Background()
	var without []string
	for _, f := range New("test")().Resources(ctx) {
		r := f()
		var md resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "docker"}, &md)
		if _, ok := r.(resource.ResourceWithImportState); !ok {
			without = append(without, md.TypeName)
		}
	}
	sort.Strings(without)
	if len(without) > 0 {
		t.Fatalf("resources without ImportState: %s", strings.Join(without, ", "))
	}
}
