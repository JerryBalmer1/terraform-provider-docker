package provider

import (
	"context"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The unset rule for docker_container. Engines (Podman above all) fill in
// values the configuration never set: healthcheck.timeout, tmpfs, ulimits,
// uts_mode, hostname, working_dir, pid_mode, stop_signal, env entries such as
// HOME and HOSTNAME, annotations. Reporting them makes Terraform fail with
// "inconsistent result after apply", so one rule covers every attribute instead
// of a patch per field:
//
//   - an Optional, non-Computed attribute (or block) that is null in the prior
//     value (the plan after create/update, the state on refresh) stays null
//     whatever the engine reports;
//   - for a map, list or set attribute that is set, entries the prior value does
//     not hold are dropped, and the same applies one level down inside a
//     single nested block such as healthcheck;
//   - an import (no prior image) reports what inspect shows, minus image
//     defaults, as before;
//   - Computed and Required attributes are not touched.
//
// The rule runs once, over the schema, after containerFromInspect has mapped
// the inspect output (ctrApplyUnsetRule).

// ctrUnsetRuleDisabled switches the rule off; only tests set it, to compare a
// Docker-shaped read with and without the rule.
var ctrUnsetRuleDisabled bool

var (
	ctrUnsetSchemaOnce sync.Once
	ctrUnsetSchema     schema.Schema
)

func ctrContainerSchema() schema.Schema {
	ctrUnsetSchemaOnce.Do(func() {
		var resp resource.SchemaResponse
		(&containerResource{}).Schema(context.Background(), resource.SchemaRequest{}, &resp)
		ctrUnsetSchema = resp.Schema
	})
	return ctrUnsetSchema
}

// ctrOrderedLists are list attributes whose order is their meaning, so a
// membership filter would hide real changes. They only get the null rule.
var ctrOrderedLists = map[string]bool{"command": true, "entrypoint": true, "test": true}

// ctrApplyUnsetRule returns out with the unset rule applied against prior. On
// any conversion problem it returns out unchanged.
func ctrApplyUnsetRule(ctx context.Context, prior, out containerResourceModel) containerResourceModel {
	sch := ctrContainerSchema()
	ps := tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)}
	os := tfsdk.State{Schema: sch, Raw: tftypes.NewValue(sch.Type().TerraformType(ctx), nil)}
	if d := ps.Set(ctx, &prior); d.HasError() {
		return out
	}
	if d := os.Set(ctx, &out); d.HasError() {
		return out
	}
	newRaw, ok := ctrUnsetObject(ps.Raw, os.Raw, sch.Attributes, sch.Blocks, true)
	if !ok {
		return out
	}
	os.Raw = newRaw
	var res containerResourceModel
	if d := os.Get(ctx, &res); d.HasError() {
		return out
	}
	return res
}

// ctrUnsetObject applies the rule to the attributes and blocks of one object.
func ctrUnsetObject(prior, out tftypes.Value, attrs map[string]schema.Attribute, blocks map[string]schema.Block, top bool) (tftypes.Value, bool) {
	var pm, om map[string]tftypes.Value
	if prior.As(&pm) != nil || out.As(&om) != nil {
		return out, false
	}
	res := make(map[string]tftypes.Value, len(om))
	for k, v := range om {
		res[k] = v
		p, has := pm[k]
		if !has {
			continue
		}
		if a, isAttr := attrs[k]; isAttr {
			if a.IsComputed() || a.IsRequired() || !a.IsOptional() {
				continue
			}
			res[k] = ctrUnsetValue(k, p, v, a)
			continue
		}
		if b, isBlock := blocks[k]; isBlock {
			res[k] = ctrUnsetBlock(p, v, b)
		}
	}
	return tftypes.NewValue(out.Type(), res), true
}

func ctrNullOf(v tftypes.Value) tftypes.Value { return tftypes.NewValue(v.Type(), nil) }

// ctrUnsetValue applies the rule to one Optional, non-Computed attribute.
func ctrUnsetValue(name string, prior, out tftypes.Value, a schema.Attribute) tftypes.Value {
	if !prior.IsKnown() || !out.IsKnown() || out.IsNull() {
		return out
	}
	if prior.IsNull() {
		return ctrNullOf(out)
	}
	if na, ok := a.(schema.SingleNestedAttribute); ok {
		if r, ok := ctrUnsetObject(prior, out, na.Attributes, nil, false); ok {
			return r
		}
		return out
	}
	return ctrFilterEntries(name, prior, out)
}

// ctrUnsetBlock applies the rule to a block: an absent block stays absent, a
// present single nested block is walked.
func ctrUnsetBlock(prior, out tftypes.Value, b schema.Block) tftypes.Value {
	if !prior.IsKnown() || !out.IsKnown() {
		return out
	}
	switch bb := b.(type) {
	case schema.SingleNestedBlock:
		if prior.IsNull() {
			return ctrNullOf(out)
		}
		if out.IsNull() {
			return out
		}
		if r, ok := ctrUnsetObject(prior, out, bb.Attributes, bb.Blocks, false); ok {
			return r
		}
	case schema.ListNestedBlock, schema.SetNestedBlock:
		var pe []tftypes.Value
		if prior.IsNull() {
			return prior
		}
		if prior.As(&pe) == nil && len(pe) == 0 {
			return prior
		}
	}
	return out
}

// ctrFilterEntries drops map entries and primitive list / set elements of out
// that prior does not hold.
func ctrFilterEntries(name string, prior, out tftypes.Value) tftypes.Value {
	switch {
	case out.Type().Is(tftypes.Map{}):
		var pm, om map[string]tftypes.Value
		if prior.As(&pm) != nil || out.As(&om) != nil {
			return out
		}
		res := make(map[string]tftypes.Value, len(om))
		for k, v := range om {
			if _, ok := pm[k]; ok {
				res[k] = v
			}
		}
		return tftypes.NewValue(out.Type(), res)
	case out.Type().Is(tftypes.List{}) || out.Type().Is(tftypes.Set{}):
		if ctrOrderedLists[name] {
			return out
		}
		var pe, oe []tftypes.Value
		if prior.As(&pe) != nil || out.As(&oe) != nil {
			return out
		}
		res := make([]tftypes.Value, 0, len(oe))
		for _, v := range oe {
			if !v.Type().Is(tftypes.String) && !v.Type().Is(tftypes.Number) && !v.Type().Is(tftypes.Bool) {
				return out
			}
			for _, p := range pe {
				if p.Equal(v) {
					res = append(res, v)
					break
				}
			}
		}
		if len(res) == len(oe) {
			return out
		}
		return tftypes.NewValue(out.Type(), res)
	}
	return out
}
