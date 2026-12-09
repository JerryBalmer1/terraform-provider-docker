package provider

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var durationDescription = regexp.MustCompile(`(?i)\bduration\b`)

// durationAttrs walks attrs and blocks and calls fn for every string attribute that holds a Go duration: one that
// carries svcDurationValidator, or whose description says "duration".
func walkDurationAttrs(path string, attrs map[string]schema.Attribute, blocks map[string]schema.Block, fn func(path string, a schema.StringAttribute)) {
	for name, a := range attrs {
		p := path + "." + name
		switch v := a.(type) {
		case schema.StringAttribute:
			if !v.Optional && !v.Required { // computed output: never configured, nothing to compare
				continue
			}
			isDur := durationDescription.MatchString(v.MarkdownDescription)
			for _, val := range v.Validators {
				if _, ok := val.(svcDurationStringValidator); ok {
					isDur = true
				}
			}
			if isDur {
				fn(p, v)
			}
		case schema.SingleNestedAttribute:
			walkDurationAttrs(p, v.Attributes, nil, fn)
		case schema.ListNestedAttribute:
			walkDurationAttrs(p, v.NestedObject.Attributes, nil, fn)
		case schema.SetNestedAttribute:
			walkDurationAttrs(p, v.NestedObject.Attributes, nil, fn)
		case schema.MapNestedAttribute:
			walkDurationAttrs(p, v.NestedObject.Attributes, nil, fn)
		}
	}
	for name, b := range blocks {
		p := path + "." + name
		switch v := b.(type) {
		case schema.ListNestedBlock:
			walkDurationAttrs(p, v.NestedObject.Attributes, v.NestedObject.Blocks, fn)
		case schema.SetNestedBlock:
			walkDurationAttrs(p, v.NestedObject.Attributes, v.NestedObject.Blocks, fn)
		case schema.SingleNestedBlock:
			walkDurationAttrs(p, v.Attributes, v.Blocks, fn)
		}
	}
}

// TestDurationAttributesUseDurationType: every duration attribute of every resource has the semantic-equality type,
// so equal durations in different spellings plan no change (kreuzwerker #1011).
func TestDurationAttributesUseDurationType(t *testing.T) {
	ctx := context.Background()
	var bad []string
	found := 0
	for _, f := range New("test")().Resources(ctx) {
		r := f()
		var md resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "docker"}, &md)
		var sr resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &sr)
		walkDurationAttrs(md.TypeName, sr.Schema.Attributes, sr.Schema.Blocks, func(p string, a schema.StringAttribute) {
			found++
			has := false
			for _, m := range a.PlanModifiers {
				if _, ok := m.(durationPlanModifier); ok {
					has = true
				}
			}
			if _, ok := a.CustomType.(durationType); !ok || !has {
				bad = append(bad, p)
			}
		})
	}
	if found < 20 {
		t.Fatalf("walk found only %d duration attributes; the walker is broken", found)
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Fatalf("duration attributes without CustomType durationType and durationPlanModifier (durPlan()): %s", strings.Join(bad, ", "))
	}
}

func TestDurationSemanticEquals(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"60s", "1m", true}, {"1m", "1m0s", true}, {"120s", "2m", true}, {"90m", "1h30m", true},
		{"60s", "61s", false}, {"soon", "soon", false}, {"1m", "soon", false},
	} {
		got, _ := durString(c.a).StringSemanticEquals(ctx, durString(c.b))
		if got != c.want {
			t.Errorf("%q vs %q = %v, want %v", c.a, c.b, got, c.want)
		}
	}
	if eq, _ := durNull().StringSemanticEquals(ctx, durString("1m")); eq {
		t.Error("null equals a duration")
	}
	if eq, _ := durString("1m").StringSemanticEquals(ctx, durOf(types.StringUnknown())); eq {
		t.Error("unknown equals a duration")
	}
}

func TestDurationTypeRoundTrip(t *testing.T) {
	ctx := context.Background()
	var typ attr.Type = durationType{}
	if !typ.Equal(durationType{}) || typ.Equal(types.StringType) {
		t.Error("durationType equality")
	}
	v, diags := durationType{}.ValueFromString(ctx, basetypes.NewStringValue("1m"))
	if diags.HasError() || v.(durationValue).ValueString() != "1m" {
		t.Fatalf("ValueFromString: %v", diags)
	}
	tv, err := v.ToTerraformValue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	back, err := durationType{}.ValueFromTerraform(ctx, tv)
	if err != nil || !back.Equal(v) {
		t.Fatalf("round trip: %v %v", back, err)
	}
}

func TestDurationPlanModifier(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		state, plan string
		keep        bool
	}{{"60s", "1m", true}, {"1m", "60s", true}, {"1m", "2m", false}, {"1m", "soon", false}} {
		resp := &planmodifier.StringResponse{PlanValue: types.StringValue(c.plan)}
		durationPlanModifier{}.PlanModifyString(ctx, planmodifier.StringRequest{StateValue: types.StringValue(c.state), PlanValue: types.StringValue(c.plan)}, resp)
		want := c.plan
		if c.keep {
			want = c.state
		}
		if resp.PlanValue.ValueString() != want {
			t.Errorf("state %q plan %q -> %q, want %q", c.state, c.plan, resp.PlanValue.ValueString(), want)
		}
	}
}

func TestDurationRevertHelpers(t *testing.T) {
	obj := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"a": tftypes.String, "b": tftypes.String, "c": tftypes.Number}}
	mk := func(a, b string, c any) tftypes.Value {
		return tftypes.NewValue(obj, map[string]tftypes.Value{
			"a": tftypes.NewValue(tftypes.String, a), "b": tftypes.NewValue(tftypes.String, b), "c": tftypes.NewValue(tftypes.Number, c)})
	}
	state := mk("60s", "x", 1)
	if !durationSpellingDiffers(mk("1m", "x", 1), state) {
		t.Error("60s vs 1m not seen")
	}
	if durationSpellingDiffers(mk("60s", "x", 1), state) || durationSpellingDiffers(mk("2m", "x", 1), state) {
		t.Error("false spelling difference")
	}
	if !planEqualsStateModuloUnknown(mk("60s", "x", tftypes.UnknownValue), state) {
		t.Error("unknown should match")
	}
	if planEqualsStateModuloUnknown(mk("60s", "y", 1), state) {
		t.Error("changed value matched")
	}
}
