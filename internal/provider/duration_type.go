package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Duration attributes are strings in Terraform ("60s", "1m", "1m0s") and one value to the daemon. The custom string
// type below carries framework semantic equality, so a configuration edited from "60s" to "1m" plans no change and the
// state keeps the spelling the user wrote (kreuzwerker #1011). Every attribute that holds a Go duration uses
// durationType; TestDurationAttributesUseDurationType walks the schemas and fails on one that does not.

// durationType is the schema type of a Go-duration string attribute.
type durationType struct {
	basetypes.StringType
}

var (
	_ basetypes.StringTypable = durationType{}
	_ attr.Type               = durationType{}
)

func (t durationType) Equal(o attr.Type) bool {
	other, ok := o.(durationType)
	if !ok {
		return false
	}
	return t.StringType.Equal(other.StringType)
}

func (t durationType) String() string { return "durationType" }

func (t durationType) ValueType(context.Context) attr.Value { return durationValue{} }

func (t durationType) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return durationValue{StringValue: in}, nil
}

func (t durationType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	attrValue, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	s, ok := attrValue.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", attrValue)
	}
	return durationValue{StringValue: s}, nil
}

// durationValue is a Go-duration string; embedding StringValue keeps ValueString, IsNull and IsUnknown.
type durationValue struct {
	basetypes.StringValue
}

var (
	_ basetypes.StringValuable                   = durationValue{}
	_ basetypes.StringValuableWithSemanticEquals = durationValue{}
)

func (v durationValue) Type(context.Context) attr.Type { return durationType{} }

func (v durationValue) Equal(o attr.Value) bool {
	other, ok := o.(durationValue)
	if !ok {
		return false
	}
	return v.StringValue.Equal(other.StringValue)
}

func (v durationValue) ToStringValue(context.Context) (basetypes.StringValue, diag.Diagnostics) {
	return v.StringValue, nil
}

// StringSemanticEquals reports whether both values parse to the same duration.
func (v durationValue) StringSemanticEquals(_ context.Context, o basetypes.StringValuable) (bool, diag.Diagnostics) {
	other, ok := o.(durationValue)
	if !ok {
		return false, nil
	}
	if v.IsNull() || v.IsUnknown() || other.IsNull() || other.IsUnknown() {
		return false, nil
	}
	a, err := time.ParseDuration(v.ValueString())
	if err != nil {
		return false, nil
	}
	b, err := time.ParseDuration(other.ValueString())
	if err != nil {
		return false, nil
	}
	return a == b, nil
}

// durNull and durString build durationValues.
func durNull() durationValue { return durationValue{StringValue: basetypes.NewStringNull()} }
func durString(s string) durationValue {
	return durationValue{StringValue: basetypes.NewStringValue(s)}
}

// durOf converts a plain string value to a durationValue.
func durOf(s basetypes.StringValue) durationValue { return durationValue{StringValue: s} }

// durationPlanModifier plans the prior state's value when the configuration holds the same duration in another
// spelling, so "60s" -> "1m" is no diff (and, for attributes that force replacement, no replacement). Terraform
// core accepts a planned value equal to the prior state. Framework semantic equality alone does not do this: it
// compares provider responses with the plan, not the configuration with the state.
type durationPlanModifier struct{}

func (durationPlanModifier) Description(context.Context) string {
	return "Keeps the prior spelling when the configured duration is equal."
}

func (m durationPlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (durationPlanModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	if eq, _ := durOf(req.PlanValue).StringSemanticEquals(ctx, durOf(req.StateValue)); eq {
		resp.PlanValue = req.StateValue
	}
}

// durPlan is the plan modifier list of a duration attribute of a resource.
func durPlan() []planmodifier.String { return []planmodifier.String{durationPlanModifier{}} }

// durationRevertSpellingOnlyPlan is deferred at the top of ModifyPlan of every resource with duration attributes.
// The framework marks the computed attributes unknown as soon as the configuration differs from the state, before any
// attribute plan modifier runs, so a spelling-only edit ("60s" -> "1m") that durationPlanModifier already planned as
// the prior value would still show an in-place update. When the configuration differs from the state in the spelling
// of a duration and nothing else (the final plan equals the state, unknown values aside), the plan is the state.
func durationRevertSpellingOnlyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if resp.Diagnostics.HasError() || req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || !req.State.Raw.IsFullyKnown() {
		return
	}
	if !durationSpellingDiffers(req.Config.Raw, req.State.Raw) || !planEqualsStateModuloUnknown(resp.Plan.Raw, req.State.Raw) {
		return
	}
	resp.Plan.Raw = req.State.Raw
	resp.RequiresReplace = nil
}

// durationSpellingDiffers reports whether config and state hold, at the same path, two strings that are the same
// duration spelled differently.
func durationSpellingDiffers(config, state tftypes.Value) bool {
	if !config.IsKnown() || config.IsNull() || state.IsNull() || !state.IsKnown() {
		return false
	}
	switch {
	case config.Type().Is(tftypes.String):
		var c, s string
		if config.As(&c) != nil || state.As(&s) != nil || c == s {
			return false
		}
		cd, err1 := time.ParseDuration(c)
		sd, err2 := time.ParseDuration(s)
		return err1 == nil && err2 == nil && cd == sd
	case config.Type().Is(tftypes.Object{}):
		var cm, sm map[string]tftypes.Value
		if config.As(&cm) != nil || state.As(&sm) != nil {
			return false
		}
		for k, cv := range cm {
			if sv, ok := sm[k]; ok && durationSpellingDiffers(cv, sv) {
				return true
			}
		}
	case config.Type().Is(tftypes.List{}) || config.Type().Is(tftypes.Tuple{}):
		var cl, sl []tftypes.Value
		if config.As(&cl) != nil || state.As(&sl) != nil {
			return false
		}
		for i := 0; i < len(cl) && i < len(sl); i++ {
			if durationSpellingDiffers(cl[i], sl[i]) {
				return true
			}
		}
	}
	return false
}

// planEqualsStateModuloUnknown reports whether plan equals state where plan is known; an unknown plan value matches
// anything.
func planEqualsStateModuloUnknown(plan, state tftypes.Value) bool {
	if !plan.IsKnown() {
		return true
	}
	if plan.IsNull() || state.IsNull() {
		return plan.IsNull() && state.IsNull()
	}
	switch {
	case plan.Type().Is(tftypes.Object{}):
		var pm, sm map[string]tftypes.Value
		if plan.As(&pm) != nil || state.As(&sm) != nil || len(pm) != len(sm) {
			return false
		}
		for k, pv := range pm {
			sv, ok := sm[k]
			if !ok || !planEqualsStateModuloUnknown(pv, sv) {
				return false
			}
		}
		return true
	case plan.Type().Is(tftypes.Map{}):
		var pm, sm map[string]tftypes.Value
		if plan.As(&pm) != nil || state.As(&sm) != nil || len(pm) != len(sm) {
			return false
		}
		for k, pv := range pm {
			sv, ok := sm[k]
			if !ok || !planEqualsStateModuloUnknown(pv, sv) {
				return false
			}
		}
		return true
	case plan.Type().Is(tftypes.List{}) || plan.Type().Is(tftypes.Tuple{}):
		var pl, sl []tftypes.Value
		if plan.As(&pl) != nil || state.As(&sl) != nil || len(pl) != len(sl) {
			return false
		}
		for i := range pl {
			if !planEqualsStateModuloUnknown(pl[i], sl[i]) {
				return false
			}
		}
		return true
	case plan.Type().Is(tftypes.Set{}):
		var pl, sl []tftypes.Value
		if plan.As(&pl) != nil || state.As(&sl) != nil || len(pl) != len(sl) {
			return false
		}
		for _, p := range pl {
			found := false
			for _, s := range sl {
				if planEqualsStateModuloUnknown(p, s) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	return plan.Equal(state)
}
