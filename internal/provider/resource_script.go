// Copyright (c) 2024 muecahit94
// SPDX-License-Identifier: MIT

package provider

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/muecahit94/terraform-provider-mssql/internal/mssql"
)

var (
	_ resource.Resource                   = &ScriptResource{}
	_ resource.ResourceWithValidateConfig = &ScriptResource{}
)

func NewScriptResource() resource.Resource {
	return &ScriptResource{}
}

type ScriptResource struct {
	client *mssql.Client
	// executeScript overrides the client's ExecuteScript (used by unit tests).
	executeScript func(ctx context.Context, databaseName, script string) (map[string]string, error)
}

func (r *ScriptResource) runReadScript(ctx context.Context, databaseName, script string) (map[string]string, error) {
	if r.executeScript != nil {
		return r.executeScript(ctx, databaseName, script)
	}
	return r.client.ExecuteScript(ctx, databaseName, script)
}

type ScriptResourceModel struct {
	ID           types.String `tfsdk:"id"`
	DatabaseName types.String `tfsdk:"database_name"`
	CreateScript types.String `tfsdk:"create_script"`
	ReadScript   types.String `tfsdk:"read_script"`
	UpdateScript types.String `tfsdk:"update_script"`
	DeleteScript types.String `tfsdk:"delete_script"`
	State        types.Map    `tfsdk:"state"`
}

func (r *ScriptResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_script"
}

func (r *ScriptResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Executes custom SQL scripts for create, read, update, and delete operations.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"database_name": schema.StringAttribute{
				Description: "The database to execute scripts in. Empty for server-level scripts.",
				Optional:    true,
			},
			"create_script": schema.StringAttribute{
				Description: "SQL script to execute on resource creation. Changing it forces the resource to be replaced (delete_script, then create_script) unless `update_script` is set, in which case `update_script` is run in place.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(
						func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
							resp.RequiresReplace = requiresReplaceWithoutUpdateScript(ctx, req.Plan)
						},
						"Requires replacement when `update_script` is not set.",
						"Requires replacement when `update_script` is not set.",
					),
				},
			},
			"read_script": schema.StringAttribute{
				Description: "SQL script to execute on resource read. Should return a single row. The result is stored in `state`.",
				Optional:    true,
			},
			"update_script": schema.StringAttribute{
				Description: "SQL script to execute on resource update. When set, a change to `create_script` or a mismatch between `state` and the result of `read_script` is fixed in place by running this script instead of replacing the resource.",
				Optional:    true,
			},
			"delete_script": schema.StringAttribute{
				Description: "SQL script to execute on resource deletion.",
				Required:    true,
			},
			"state": schema.MapAttribute{
				Description: "The result of `read_script` (first row, column name to value). When set, it is the desired result: if `read_script` returns something different (including no row, which is an empty map), an update is planned that runs `update_script`; without `update_script` the resource is replaced. When not set, it is computed and informational only. Requires `read_script`.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.RequiresReplaceIf(
						func(ctx context.Context, req planmodifier.MapRequest, resp *mapplanmodifier.RequiresReplaceIfFuncResponse) {
							// Only configured state can drift; computed state follows the read result.
							resp.RequiresReplace = !req.ConfigValue.IsNull() && requiresReplaceWithoutUpdateScript(ctx, req.Plan)
						},
						"Requires replacement when `state` differs and `update_script` is not set.",
						"Requires replacement when `state` differs and `update_script` is not set.",
					),
				},
			},
		},
	}
}

func (r *ScriptResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var state types.Map
	var readScript types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("state"), &state)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("read_script"), &readScript)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.IsNull() || state.IsUnknown() || readScript.IsUnknown() {
		return
	}
	if readScript.IsNull() || readScript.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(path.Root("state"), "Missing read_script",
			"`state` is compared against the result of `read_script`, so `read_script` must be set when `state` is configured.")
	}
}

// updateScriptSet reports whether update_script counts as set in a plan.
// An unknown value is treated as set so replacement is not forced on a value
// that is only known at apply time.
func updateScriptSet(v types.String) bool {
	if v.IsUnknown() {
		return true
	}
	return !v.IsNull() && v.ValueString() != ""
}

// requiresReplaceWithoutUpdateScript reports whether a change must replace the
// resource because the plan has no update_script to apply it in place.
func requiresReplaceWithoutUpdateScript(ctx context.Context, plan tfsdk.Plan) bool {
	var update types.String
	if diags := plan.GetAttribute(ctx, path.Root("update_script"), &update); diags.HasError() {
		return true
	}
	return !updateScriptSet(update)
}

// stateMismatch reports whether the configured (expected) state differs from
// the actual read_script result.
func stateMismatch(ctx context.Context, expected types.Map, actual map[string]string) bool {
	want := map[string]string{}
	if diags := expected.ElementsAs(ctx, &want, false); diags.HasError() {
		return true
	}
	if len(want) != len(actual) {
		return true
	}
	for k, v := range want {
		if got, ok := actual[k]; !ok || got != v {
			return true
		}
	}
	return false
}

func formatStateMap(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%q", k, m[k]))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// applyReadResult runs read_script (when set) and stores the result in data.State.
// When state was configured and the result differs, it adds an error diagnostic
// (after still storing the actual result so the object stays tracked). It
// returns false only when data.State could not be determined (read failed).
func (r *ScriptResource) applyReadResult(ctx context.Context, data *ScriptResourceModel, afterScript string, diags *diag.Diagnostics) bool {
	if data.ReadScript.IsNull() || data.ReadScript.ValueString() == "" {
		if data.State.IsUnknown() {
			data.State = types.MapNull(types.StringType)
		}
		return true
	}
	actual, err := r.runReadScript(ctx, data.DatabaseName.ValueString(), data.ReadScript.ValueString())
	if err != nil {
		diags.AddError("Failed to execute read script", err.Error())
		return false
	}
	expected := data.State
	stateMap, d := types.MapValueFrom(ctx, types.StringType, actual)
	diags.Append(d...)
	data.State = stateMap
	if !expected.IsNull() && !expected.IsUnknown() && stateMismatch(ctx, expected, actual) {
		var want map[string]string
		_ = expected.ElementsAs(ctx, &want, false)
		diags.AddError("read_script result does not match the configured state",
			fmt.Sprintf("%s ran but read_script returned %s instead of the configured state %s. %s should bring the object to the desired state.",
				afterScript, formatStateMap(actual), formatStateMap(want), afterScript))
	}
	return true
}

func (r *ScriptResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*mssql.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Resource Configure Type", fmt.Sprintf("Expected *mssql.Client, got: %T.", req.ProviderData))
		return
	}
	r.client = client
}

func (r *ScriptResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ScriptResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.ExecuteScriptNoResult(ctx, data.DatabaseName.ValueString(), data.CreateScript.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to execute create script", err.Error())
		return
	}

	data.ID = types.StringValue(mssql.GenerateScriptID(data.CreateScript.ValueString(), data.DatabaseName.ValueString()))

	if !r.applyReadResult(ctx, &data, "create_script", &resp.Diagnostics) {
		return
	}
	// Save state even on mismatch so the object is tracked (and tainted by the error).
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ScriptResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ScriptResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !data.ReadScript.IsNull() && data.ReadScript.ValueString() != "" {
		state, err := r.client.ExecuteScript(ctx, data.DatabaseName.ValueString(), data.ReadScript.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Failed to execute read script", err.Error())
			return
		}
		stateMap, diags := types.MapValueFrom(ctx, types.StringType, state)
		resp.Diagnostics.Append(diags...)
		data.State = stateMap
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ScriptResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data ScriptResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !data.UpdateScript.IsNull() && data.UpdateScript.ValueString() != "" {
		err := r.client.ExecuteScriptNoResult(ctx, data.DatabaseName.ValueString(), data.UpdateScript.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Failed to execute update script", err.Error())
			return
		}
	}

	if !r.applyReadResult(ctx, &data, "update_script", &resp.Diagnostics) {
		return
	}
	// On mismatch the error is already added; keep the actual state so the next plan shows the drift.
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ScriptResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data ScriptResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.ExecuteScriptNoResult(ctx, data.DatabaseName.ValueString(), data.DeleteScript.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Failed to execute delete script", err.Error())
		return
	}
}
