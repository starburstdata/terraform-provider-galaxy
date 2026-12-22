// Copyright Starburst Data, Inc. All rights reserved.
//
// The source code is the proprietary and confidential information of Starburst Data, Inc. and
// may be used only for reference purposes in connection with the Terraform Registry. All rights,
// title, interest and ownership of the code and any derivatives, updates, upgrades, enhancements
// and modifications thereof remain with Starburst Data, Inc. You are not permitted to distribute,
// disclose, sell, lease, transfer, assign, modify, create derivative works of, or sublicense the
// code, or use the code to create or develop any products or services.

package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/starburstdata/terraform-provider-galaxy/internal/client"
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/resource_schema_registry"
)

var _ resource.Resource = (*schemaRegistryResource)(nil)
var _ resource.ResourceWithConfigure = (*schemaRegistryResource)(nil)
var _ resource.ResourceWithImportState = (*schemaRegistryResource)(nil)

func NewSchemaRegistryResource() resource.Resource {
	return &schemaRegistryResource{}
}

type schemaRegistryResource struct {
	client *client.GalaxyClient
}

func (r *schemaRegistryResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_schema_registry"
}

func (r *schemaRegistryResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	s := resource_schema_registry.SchemaRegistryResourceSchema(ctx)

	if attr, ok := s.Attributes["schema_registry_id"].(schema.StringAttribute); ok {
		attr.PlanModifiers = []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
		s.Attributes["schema_registry_id"] = attr
	}
	if attr, ok := s.Attributes["id"].(schema.StringAttribute); ok {
		attr.PlanModifiers = []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
		s.Attributes["id"] = attr
	}
	if attr, ok := s.Attributes["url"].(schema.StringAttribute); ok {
		attr.PlanModifiers = append(attr.PlanModifiers, stringplanmodifier.RequiresReplace())
		s.Attributes["url"] = attr
	}
	// secret_key is never returned by the API; mark it Sensitive so it is not logged.
	if attr, ok := s.Attributes["secret_key"].(schema.StringAttribute); ok {
		attr.Sensitive = true
		s.Attributes["secret_key"] = attr
	}

	resp.Schema = s
}

func (r *schemaRegistryResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.GalaxyClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *client.GalaxyClient, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}
	r.client = c
}

func (r *schemaRegistryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan resource_schema_registry.SchemaRegistryModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	request := r.modelToCreateRequest(&plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating schema_registry")
	response, err := r.client.CreateSchemaRegistry(ctx, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating schema_registry",
			"Could not create schema_registry: "+err.Error(),
		)
		return
	}

	r.unknownToNull(&plan)
	r.updateModelFromResponse(&plan, response)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *schemaRegistryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state resource_schema_registry.SchemaRegistryModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.SchemaRegistryId.ValueString()
	response, err := r.client.GetSchemaRegistry(ctx, id)
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading schema_registry",
			"Could not read schema_registry "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(&state, response)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *schemaRegistryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan resource_schema_registry.SchemaRegistryModel
	var state resource_schema_registry.SchemaRegistryModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.SchemaRegistryId.ValueString()
	request := r.modelToUpdateRequest(&plan, &state)

	response, err := r.client.UpdateSchemaRegistry(ctx, id, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating schema_registry",
			"Could not update schema_registry "+id+": "+err.Error(),
		)
		return
	}

	plan.SchemaRegistryId = state.SchemaRegistryId
	plan.Id = state.Id
	r.unknownToNull(&plan)
	r.updateModelFromResponse(&plan, response)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *schemaRegistryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state resource_schema_registry.SchemaRegistryModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.SchemaRegistryId.ValueString()
	if err := r.client.DeleteSchemaRegistry(ctx, id); err != nil {
		if !client.IsNotFound(err) {
			resp.Diagnostics.AddError(
				"Error deleting schema_registry",
				"Could not delete schema_registry "+id+": "+err.Error(),
			)
			return
		}
	}
}

func (r *schemaRegistryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("schema_registry_id"), req, resp)
}

func (r *schemaRegistryResource) modelToCreateRequest(model *resource_schema_registry.SchemaRegistryModel, diags *diag.Diagnostics) map[string]interface{} {
	request := make(map[string]interface{})

	if !model.Name.IsNull() && !model.Name.IsUnknown() && model.Name.ValueString() != "" {
		request["name"] = model.Name.ValueString()
	}
	if !model.Description.IsNull() && !model.Description.IsUnknown() && model.Description.ValueString() != "" {
		request["description"] = model.Description.ValueString()
	}
	if !model.Url.IsNull() && !model.Url.IsUnknown() && model.Url.ValueString() != "" {
		request["url"] = model.Url.ValueString()
	}
	if !model.AccessKey.IsNull() && !model.AccessKey.IsUnknown() && model.AccessKey.ValueString() != "" {
		request["accessKey"] = model.AccessKey.ValueString()
	}
	if !model.SecretKey.IsNull() && !model.SecretKey.IsUnknown() && model.SecretKey.ValueString() != "" {
		request["secretKey"] = model.SecretKey.ValueString()
	}

	return request
}

func (r *schemaRegistryResource) modelToUpdateRequest(plan, state *resource_schema_registry.SchemaRegistryModel) map[string]interface{} {
	request := make(map[string]interface{})

	// SchemaRegistryUpdatePatch supports: name, description, accessKey, secretKey.
	// URL is not in the patch schema and cannot be updated.
	if !plan.Name.IsNull() && !plan.Name.IsUnknown() && plan.Name.ValueString() != "" &&
		plan.Name.ValueString() != state.Name.ValueString() {
		request["name"] = plan.Name.ValueString()
	}
	if !plan.Description.IsNull() && !plan.Description.IsUnknown() &&
		plan.Description.ValueString() != state.Description.ValueString() {
		request["description"] = plan.Description.ValueString()
	}
	// Access/secret keys: only send when either changed. The API requires both when rotating the access key.
	accessChanged := !plan.AccessKey.IsNull() && !plan.AccessKey.IsUnknown() &&
		plan.AccessKey.ValueString() != state.AccessKey.ValueString()
	secretChanged := !plan.SecretKey.IsNull() && !plan.SecretKey.IsUnknown() &&
		plan.SecretKey.ValueString() != state.SecretKey.ValueString()
	if accessChanged || secretChanged {
		if !plan.AccessKey.IsNull() && !plan.AccessKey.IsUnknown() && plan.AccessKey.ValueString() != "" {
			request["accessKey"] = plan.AccessKey.ValueString()
		}
		if !plan.SecretKey.IsNull() && !plan.SecretKey.IsUnknown() && plan.SecretKey.ValueString() != "" {
			request["secretKey"] = plan.SecretKey.ValueString()
		}
	}

	return request
}

func (r *schemaRegistryResource) unknownToNull(model *resource_schema_registry.SchemaRegistryModel) {
	if model.Description.IsUnknown() {
		model.Description = types.StringNull()
	}
}

func (r *schemaRegistryResource) updateModelFromResponse(model *resource_schema_registry.SchemaRegistryModel, response map[string]interface{}) {
	if id, ok := response["schemaRegistryId"].(string); ok {
		model.SchemaRegistryId = types.StringValue(id)
		model.Id = types.StringValue(id)
	}
	if name, ok := response["name"].(string); ok {
		model.Name = types.StringValue(name)
	}
	if description, ok := response["description"].(string); ok {
		model.Description = types.StringValue(description)
	} else if model.Description.IsUnknown() {
		model.Description = types.StringNull()
	}
	if url, ok := response["url"].(string); ok {
		model.Url = types.StringValue(url)
	}
	if accessKey, ok := response["accessKey"].(string); ok {
		model.AccessKey = types.StringValue(accessKey)
	}
	// secret_key is never returned by the API; preserve the user's plan value.
}
