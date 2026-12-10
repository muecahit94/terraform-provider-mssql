// Copyright (c) 2024 muecahit94
// SPDX-License-Identifier: MIT

package provider

import (
	"context"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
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
