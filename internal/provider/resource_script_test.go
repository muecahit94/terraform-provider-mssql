// Copyright (c) 2024 muecahit94
// SPDX-License-Identifier: MIT

package provider

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestScriptResourceSchema(t *testing.T) {
	ctx := context.Background()
	resp := &fwresource.SchemaResponse{}
	NewScriptResource().Schema(ctx, fwresource.SchemaRequest{}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("Schema() returned errors: %v", resp.Diagnostics.Errors())
	}
	if diags := resp.Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Errorf("ValidateImplementation() returned errors: %v", diags.Errors())
	}
	state := resp.Schema.Attributes["state"]
	if !state.IsOptional() || !state.IsComputed() {
		t.Error("state must be optional and computed")
	}
}

func TestScriptValidateConfig(t *testing.T) {
	ctx := context.Background()
	schemaResp := &fwresource.SchemaResponse{}
	r := NewScriptResource()
	r.Schema(ctx, fwresource.SchemaRequest{}, schemaResp)
	objType := schemaResp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	mapType := tftypes.Map{ElementType: tftypes.String}
	someState := tftypes.NewValue(mapType, map[string]tftypes.Value{"a": tftypes.NewValue(tftypes.String, "1")})

	tests := []struct {
		name       string
		state      tftypes.Value
		readScript tftypes.Value
		wantError  bool
	}{
		{"state without read_script", someState, tftypes.NewValue(tftypes.String, nil), true},
		{"state with empty read_script", someState, tftypes.NewValue(tftypes.String, ""), true},
		{"state with read_script", someState, tftypes.NewValue(tftypes.String, "SELECT 1 AS a"), false},
		{"unknown state without read_script", tftypes.NewValue(mapType, tftypes.UnknownValue), tftypes.NewValue(tftypes.String, nil), false},
		{"state with unknown read_script", someState, tftypes.NewValue(tftypes.String, tftypes.UnknownValue), false},
		{"neither", tftypes.NewValue(mapType, nil), tftypes.NewValue(tftypes.String, nil), false},
	}
	for _, tt := range tests {
		values := map[string]tftypes.Value{}
		for n, typ := range objType.AttributeTypes {
			values[n] = tftypes.NewValue(typ, nil)
		}
		values["state"] = tt.state
		values["read_script"] = tt.readScript
		req := fwresource.ValidateConfigRequest{Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: tftypes.NewValue(objType, values)}}
		resp := &fwresource.ValidateConfigResponse{}
		r.(fwresource.ResourceWithValidateConfig).ValidateConfig(ctx, req, resp)
		if resp.Diagnostics.HasError() != tt.wantError {
			t.Errorf("%s: error = %v, wantError %v", tt.name, resp.Diagnostics.Errors(), tt.wantError)
		}
	}
}

func TestUpdateScriptSet(t *testing.T) {
	tests := []struct {
		name string
		v    types.String
		want bool
	}{
		{"null", types.StringNull(), false},
		{"empty", types.StringValue(""), false},
		{"unknown", types.StringUnknown(), true},
		{"value", types.StringValue("x"), true},
	}
	for _, tt := range tests {
		if got := updateScriptSet(tt.v); got != tt.want {
			t.Errorf("%s: updateScriptSet() = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestStateMismatch(t *testing.T) {
	ctx := context.Background()
	expected := func(m map[string]string) types.Map {
		v, _ := types.MapValueFrom(ctx, types.StringType, m)
		return v
	}
	tests := []struct {
		name     string
		expected types.Map
		actual   map[string]string
		want     bool
	}{
		{"equal", expected(map[string]string{"a": "1"}), map[string]string{"a": "1"}, false},
		{"different value", expected(map[string]string{"a": "1"}), map[string]string{"a": "2"}, true},
		{"no row", expected(map[string]string{"a": "1"}), map[string]string{}, true},
		{"extra column", expected(map[string]string{"a": "1"}), map[string]string{"a": "1", "b": "2"}, true},
		{"both empty", expected(map[string]string{}), map[string]string{}, false},
	}
	for _, tt := range tests {
		if got := stateMismatch(ctx, tt.expected, tt.actual); got != tt.want {
			t.Errorf("%s: stateMismatch() = %v, want %v", tt.name, got, tt.want)
		}
	}
	if s := formatStateMap(map[string]string{"b": "2", "a": "1"}); !strings.HasPrefix(s, `{a="1"`) {
		t.Errorf("formatStateMap() = %s, want sorted keys", s)
	}
}

// scriptValues builds a full object value for the script schema; unset attributes are null.
func scriptValues(t *testing.T, objType tftypes.Object, overrides map[string]tftypes.Value) tftypes.Value {
	t.Helper()
	values := map[string]tftypes.Value{}
	for n, typ := range objType.AttributeTypes {
		values[n] = tftypes.NewValue(typ, nil)
	}
	for n, v := range overrides {
		values[n] = v
	}
	return tftypes.NewValue(objType, values)
}

func strVal(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

func mapVal(m map[string]string) tftypes.Value {
	vals := map[string]tftypes.Value{}
	for k, v := range m {
		vals[k] = strVal(v)
	}
	return tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, vals)
}

func TestScriptPlanModifiersRequiresReplace(t *testing.T) {
	ctx := context.Background()
	schemaResp := &fwresource.SchemaResponse{}
	NewScriptResource().Schema(ctx, fwresource.SchemaRequest{}, schemaResp)
	sch := schemaResp.Schema
	objType := sch.Type().TerraformType(ctx).(tftypes.Object)
	nullObj := tftypes.NewValue(objType, nil)
	unknownMap := tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, tftypes.UnknownValue)

	base := func(extra map[string]tftypes.Value) map[string]tftypes.Value {
		m := map[string]tftypes.Value{
			"id":            strVal("abc"),
			"create_script": strVal("CREATE"),
			"read_script":   strVal("SELECT 1 AS a"),
			"delete_script": strVal("DROP"),
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	withUpdate := func(m map[string]tftypes.Value) map[string]tftypes.Value {
		m["update_script"] = strVal("ALTER")
		return m
	}

	stateMod := sch.Attributes["state"].(schema.MapAttribute).PlanModifiers[0]
	createMod := sch.Attributes["create_script"].(schema.StringAttribute).PlanModifiers[0]

	// runState invokes the real state plan modifier.
	runState := func(prior, plan, config tftypes.Value) bool {
		req := planmodifier.MapRequest{
			Path:   path.Root("state"),
			Plan:   tfsdk.Plan{Schema: sch, Raw: plan},
			State:  tfsdk.State{Schema: sch, Raw: prior},
			Config: tfsdk.Config{Schema: sch, Raw: config},
		}
		var planned types.Map
		req.Plan.GetAttribute(ctx, path.Root("state"), &planned)
		req.PlanValue = planned
		var cfg types.Map
		req.Config.GetAttribute(ctx, path.Root("state"), &cfg)
		req.ConfigValue = cfg
		var st types.Map
		req.State.GetAttribute(ctx, path.Root("state"), &st)
		req.StateValue = st
		resp := &planmodifier.MapResponse{PlanValue: planned}
		stateMod.PlanModifyMap(ctx, req, resp)
		return resp.RequiresReplace
	}
	runCreate := func(prior, plan, config tftypes.Value) bool {
		req := planmodifier.StringRequest{
			Path:   path.Root("create_script"),
			Plan:   tfsdk.Plan{Schema: sch, Raw: plan},
			State:  tfsdk.State{Schema: sch, Raw: prior},
			Config: tfsdk.Config{Schema: sch, Raw: config},
		}
		var planned, cfg, st types.String
		req.Plan.GetAttribute(ctx, path.Root("create_script"), &planned)
		req.Config.GetAttribute(ctx, path.Root("create_script"), &cfg)
		req.State.GetAttribute(ctx, path.Root("create_script"), &st)
		req.PlanValue, req.ConfigValue, req.StateValue = planned, cfg, st
		resp := &planmodifier.StringResponse{PlanValue: planned}
		createMod.PlanModifyString(ctx, req, resp)
		return resp.RequiresReplace
	}

	priorState := scriptValues(t, objType, base(map[string]tftypes.Value{"state": mapVal(map[string]string{"a": "0"})}))

	t.Run("state not configured, plan unknown", func(t *testing.T) {
		plan := scriptValues(t, objType, base(map[string]tftypes.Value{"state": unknownMap}))
		config := scriptValues(t, objType, base(nil))
		if runState(priorState, plan, config) {
			t.Error("RequiresReplace = true, want false")
		}
	})
	t.Run("resource creation", func(t *testing.T) {
		plan := scriptValues(t, objType, base(map[string]tftypes.Value{"state": mapVal(map[string]string{"a": "1"})}))
		if runState(nullObj, plan, plan) {
			t.Error("RequiresReplace = true, want false")
		}
	})
	t.Run("state set, no update_script, differs from prior", func(t *testing.T) {
		plan := scriptValues(t, objType, base(map[string]tftypes.Value{"state": mapVal(map[string]string{"a": "1"})}))
		if !runState(priorState, plan, plan) {
			t.Error("RequiresReplace = false, want true")
		}
	})
	t.Run("state set, update_script set", func(t *testing.T) {
		plan := scriptValues(t, objType, withUpdate(base(map[string]tftypes.Value{"state": mapVal(map[string]string{"a": "1"})})))
		if runState(priorState, plan, plan) {
			t.Error("RequiresReplace = true, want false")
		}
	})

	changed := func(withUpd bool) tftypes.Value {
		m := base(map[string]tftypes.Value{"create_script": strVal("CREATE v2")})
		if withUpd {
			m = withUpdate(m)
		}
		return scriptValues(t, objType, m)
	}
	t.Run("create_script changed, update_script set", func(t *testing.T) {
		plan := changed(true)
		if runCreate(priorState, plan, plan) {
			t.Error("RequiresReplace = true, want false")
		}
	})
	t.Run("create_script changed, no update_script", func(t *testing.T) {
		plan := changed(false)
		if !runCreate(priorState, plan, plan) {
			t.Error("RequiresReplace = false, want true")
		}
	})
}

func TestScriptApplyReadResult(t *testing.T) {
	ctx := context.Background()
	reads := 0
	r := &ScriptResource{}
	r.executeScript = func(ctx context.Context, db, script string) (map[string]string, error) {
		reads++
		return map[string]string{"a": "1"}, nil
	}
	want := func(m map[string]string) types.Map {
		v, _ := types.MapValueFrom(ctx, types.StringType, m)
		return v
	}

	t.Run("match", func(t *testing.T) {
		data := &ScriptResourceModel{ReadScript: types.StringValue("SELECT"), State: want(map[string]string{"a": "1"})}
		var diags diag.Diagnostics
		if !r.applyReadResult(ctx, data, "update_script", &diags) || diags.HasError() {
			t.Fatalf("unexpected failure: %v", diags)
		}
	})
	t.Run("mismatch saves actual result and errors", func(t *testing.T) {
		data := &ScriptResourceModel{ReadScript: types.StringValue("SELECT"), State: want(map[string]string{"a": "2"})}
		var diags diag.Diagnostics
		if !r.applyReadResult(ctx, data, "update_script", &diags) {
			t.Fatal("applyReadResult returned false, want true (state determined)")
		}
		if !diags.HasError() {
			t.Fatal("want error diagnostic on mismatch")
		}
		got := map[string]string{}
		data.State.ElementsAs(ctx, &got, false)
		if got["a"] != "1" || len(got) != 1 {
			t.Errorf("state = %v, want actual result {a=1}", got)
		}
	})
	t.Run("computed state follows result", func(t *testing.T) {
		data := &ScriptResourceModel{ReadScript: types.StringValue("SELECT"), State: types.MapUnknown(types.StringType)}
		var diags diag.Diagnostics
		r.applyReadResult(ctx, data, "create_script", &diags)
		if diags.HasError() || data.State.IsUnknown() || data.State.IsNull() {
			t.Errorf("state = %v, diags = %v", data.State, diags)
		}
	})
	t.Run("read failure", func(t *testing.T) {
		failing := &ScriptResource{executeScript: func(context.Context, string, string) (map[string]string, error) {
			return nil, errors.New("boom")
		}}
		data := &ScriptResourceModel{ReadScript: types.StringValue("SELECT"), State: types.MapUnknown(types.StringType)}
		var diags diag.Diagnostics
		if failing.applyReadResult(ctx, data, "create_script", &diags) || !diags.HasError() {
			t.Error("want false and error diagnostic")
		}
	})
	t.Run("no read_script", func(t *testing.T) {
		before := reads
		data := &ScriptResourceModel{ReadScript: types.StringNull(), State: types.MapUnknown(types.StringType)}
		var diags diag.Diagnostics
		if !r.applyReadResult(ctx, data, "create_script", &diags) || diags.HasError() {
			t.Fatalf("unexpected failure: %v", diags)
		}
		if reads != before {
			t.Error("read_script executed although unset")
		}
		if !data.State.IsNull() {
			t.Errorf("state = %v, want null", data.State)
		}
	})
}
