package provider

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// TestVerifyTerraform_importEveryResource: capability row "terraform import for every
// resource". Every registered resource must implement ResourceWithImportState, except the
// ones in importMissing, which are the known gap. Acceptance coverage of each import is the
// ImportState steps in the TestAcc* functions. Passing here records the gap; when a type
// gains import, remove it from importMissing, and when the list is empty re-record the
// row terraform.terraform-import-for-every-resource as pass.
func TestVerifyTerraform_importEveryResource(t *testing.T) {
	ctx := context.Background()
	importMissing := map[string]string{
		"docker_tag": "missing feature: docker_tag has no ImportState (no import id format for a tag alias)",
	}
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
	var want []string
	for k := range importMissing {
		want = append(want, k)
	}
	sort.Strings(want)
	if strings.Join(without, ",") != strings.Join(want, ",") {
		t.Fatalf("resources without ImportState = %v, known gap = %v: update importMissing and re-record "+
			"verification row terraform.terraform-import-for-every-resource", without, want)
	}
}
