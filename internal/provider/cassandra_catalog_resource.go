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

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/starburstdata/terraform-provider-galaxy/internal/client"
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/resource_cassandra_catalog"
)

var _ resource.Resource = (*cassandra_catalogResource)(nil)
var _ resource.ResourceWithConfigure = (*cassandra_catalogResource)(nil)
var _ resource.ResourceWithImportState = (*cassandra_catalogResource)(nil)

func NewCassandraCatalogResource() resource.Resource {
	return &cassandra_catalogResource{}
}

type cassandra_catalogResource struct {
	client *client.GalaxyClient
}

// Use the generated model directly
type CassandraCatalogModel = resource_cassandra_catalog.CassandraCatalogModel

func (r *cassandra_catalogResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cassandra_catalog"
}

func (r *cassandra_catalogResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	s := resource_cassandra_catalog.CassandraCatalogResourceSchema(ctx)

	// Fix: validate is a request-only parameter, not returned by API.
	// Setting Computed=false ensures it's sent with update requests.
	if attr, ok := s.Attributes["validate"].(schema.BoolAttribute); ok {
		attr.Computed = false
		s.Attributes["validate"] = attr
	}

	// catalog_id is assigned at creation and never changes. Without UseStateForUnknown, any update
	// to the catalog causes Terraform to mark catalog_id as "known after apply", which propagates to
	// downstream resources referencing it (e.g. galaxy_role_privilege_grant.entity_id) and forces
	// unnecessary destroy/recreate cycles.
	if attr, ok := s.Attributes["catalog_id"].(schema.StringAttribute); ok {
		attr.PlanModifiers = []planmodifier.String{
			stringplanmodifier.UseStateForUnknown(),
		}
		s.Attributes["catalog_id"] = attr
	}

	resp.Schema = s
}

func (r *cassandra_catalogResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*client.GalaxyClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *client.GalaxyClient, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	r.client = client
}

func (r *cassandra_catalogResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan CassandraCatalogModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// password and token are WriteOnly: read from req.Config.
	var config CassandraCatalogModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Password = config.Password
	plan.Token = config.Token

	request := r.modelToCreateRequest(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating cassandra_catalog")
	response, err := r.client.CreateCatalog(ctx, "cassandra", request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating cassandra_catalog",
			"Could not create cassandra_catalog: "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &plan, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Created cassandra_catalog", map[string]interface{}{"id": plan.CatalogId.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *cassandra_catalogResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state CassandraCatalogModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.CatalogId.ValueString()
	tflog.Debug(ctx, "Reading cassandra_catalog", map[string]interface{}{"id": id})
	response, err := r.client.GetCatalog(ctx, "cassandra", id)
	if err != nil {
		if client.IsNotFound(err) {
			tflog.Warn(ctx, "CassandraCatalog not found, removing from state", map[string]interface{}{"id": id})
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading cassandra_catalog",
			"Could not read cassandra_catalog "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &state, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *cassandra_catalogResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan CassandraCatalogModel
	var state CassandraCatalogModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// password and token are WriteOnly: read from req.Config.
	var config CassandraCatalogModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Password = config.Password
	plan.Token = config.Token

	id := state.CatalogId.ValueString()
	request := r.modelToUpdateRequest(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updating cassandra_catalog", map[string]interface{}{"id": id})
	response, err := r.client.UpdateCatalog(ctx, "cassandra", id, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating cassandra_catalog",
			"Could not update cassandra_catalog "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &plan, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updated cassandra_catalog", map[string]interface{}{"id": plan.CatalogId.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *cassandra_catalogResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state CassandraCatalogModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.CatalogId.ValueString()
	tflog.Debug(ctx, "Deleting cassandra_catalog", map[string]interface{}{"id": id})
	err := r.client.DeleteCatalog(ctx, "cassandra", id)
	if err != nil {
		if !client.IsNotFound(err) {
			resp.Diagnostics.AddError(
				"Error deleting cassandra_catalog",
				"Could not delete cassandra_catalog "+id+": "+err.Error(),
			)
			return
		}
	}

	tflog.Debug(ctx, "Deleted cassandra_catalog", map[string]interface{}{"id": id})
}

func (r *cassandra_catalogResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("catalog_id"), req, resp)
}

// Helper methods
func (r *cassandra_catalogResource) modelToCreateRequest(ctx context.Context, model *CassandraCatalogModel, diags *diag.Diagnostics) map[string]interface{} {
	request := make(map[string]interface{})

	// Required fields
	request["name"] = model.Name.ValueString()
	request["readOnly"] = model.ReadOnly.ValueBool()
	request["deploymentType"] = model.DeploymentType.ValueString()

	// Optional authentication fields
	if !model.Username.IsNull() && !model.Username.IsUnknown() && model.Username.ValueString() != "" {
		request["username"] = model.Username.ValueString()
	}
	if !model.Password.IsNull() && !model.Password.IsUnknown() && model.Password.ValueString() != "" {
		request["password"] = model.Password.ValueString()
	}

	// Connection details
	if !model.ContactPoints.IsNull() && !model.ContactPoints.IsUnknown() && model.ContactPoints.ValueString() != "" {
		request["contactPoints"] = model.ContactPoints.ValueString()
	}
	if !model.LocalDatacenter.IsNull() && !model.LocalDatacenter.IsUnknown() && model.LocalDatacenter.ValueString() != "" {
		request["localDatacenter"] = model.LocalDatacenter.ValueString()
	}

	// Optional fields
	if !model.Port.IsNull() && !model.Port.IsUnknown() {
		request["port"] = model.Port.ValueInt64()
	}

	if !model.Description.IsNull() && !model.Description.IsUnknown() && model.Description.ValueString() != "" {
		request["description"] = model.Description.ValueString()
	}

	if !model.CloudKind.IsNull() && !model.CloudKind.IsUnknown() && model.CloudKind.ValueString() != "" {
		request["cloudKind"] = model.CloudKind.ValueString()
	}

	if !model.DatabaseId.IsNull() && !model.DatabaseId.IsUnknown() && model.DatabaseId.ValueString() != "" {
		request["databaseId"] = model.DatabaseId.ValueString()
	}

	if !model.Region.IsNull() && !model.Region.IsUnknown() && model.Region.ValueString() != "" {
		request["region"] = model.Region.ValueString()
	}

	if !model.SshTunnelId.IsNull() && !model.SshTunnelId.IsUnknown() && model.SshTunnelId.ValueString() != "" {
		request["sshTunnelId"] = model.SshTunnelId.ValueString()
	}

	if !model.Token.IsNull() && !model.Token.IsUnknown() && model.Token.ValueString() != "" {
		request["token"] = model.Token.ValueString()
	}

	if !model.Validate.IsNull() && !model.Validate.IsUnknown() {
		request["validate"] = model.Validate.ValueBool()
	}

	if !model.TlsEnabled.IsNull() && !model.TlsEnabled.IsUnknown() {
		request["tlsEnabled"] = model.TlsEnabled.ValueBool()
	}

	return request
}

func (r *cassandra_catalogResource) modelToUpdateRequest(ctx context.Context, model *CassandraCatalogModel, diags *diag.Diagnostics) map[string]interface{} {
	request := r.modelToCreateRequest(ctx, model, diags)

	return request
}

func (r *cassandra_catalogResource) updateModelFromResponse(ctx context.Context, model *CassandraCatalogModel, response map[string]interface{}, diags *diag.Diagnostics) {
	// Map response fields to model
	if catalogId, ok := response["catalogId"].(string); ok {
		model.CatalogId = types.StringValue(catalogId)
		model.Id = types.StringValue(catalogId)
	}

	if name, ok := response["name"].(string); ok {
		model.Name = types.StringValue(name)
	}

	if description, ok := response["description"].(string); ok {
		model.Description = types.StringValue(description)
	} else if model.Description.IsUnknown() {
		model.Description = types.StringNull()
	}

	if readOnly, ok := response["readOnly"].(bool); ok {
		model.ReadOnly = types.BoolValue(readOnly)
	}

	if deploymentType, ok := response["deploymentType"].(string); ok {
		model.DeploymentType = types.StringValue(deploymentType)
	}

	if contactPoints, ok := response["contactPoints"].(string); ok {
		model.ContactPoints = types.StringValue(contactPoints)
	}

	if localDatacenter, ok := response["localDatacenter"].(string); ok {
		model.LocalDatacenter = types.StringValue(localDatacenter)
	}

	if port, ok := response["port"].(float64); ok {
		model.Port = types.Int64Value(int64(port))
	}

	if username, ok := response["username"].(string); ok {
		model.Username = types.StringValue(username)
	}

	// Password is write-only from the API perspective - the API returns "<Value is encrypted>"
	// We don't update the password field from the API response since it's not the actual value.
	// The password field should remain as whatever value was originally planned/configured.

	if cloudKind, ok := response["cloudKind"].(string); ok {
		model.CloudKind = types.StringValue(cloudKind)
	} else if model.CloudKind.IsUnknown() {
		model.CloudKind = types.StringNull()
	}

	if databaseId, ok := response["databaseId"].(string); ok {
		model.DatabaseId = types.StringValue(databaseId)
	} else if model.DatabaseId.IsUnknown() {
		model.DatabaseId = types.StringNull()
	}

	if region, ok := response["region"].(string); ok {
		model.Region = types.StringValue(region)
	} else if model.Region.IsUnknown() {
		model.Region = types.StringNull()
	}

	if sshTunnelId, ok := response["sshTunnelId"].(string); ok {
		model.SshTunnelId = types.StringValue(sshTunnelId)
	} else if model.SshTunnelId.IsUnknown() {
		model.SshTunnelId = types.StringNull()
	}

	// Token is write-only from the API perspective - the API returns "<Value is encrypted>"
	// We don't update the token field from the API response since it's not the actual value.
	// The token field should remain as whatever value was originally planned/configured.

	// Handle validate field
	if validate, ok := response["validate"].(bool); ok {
		model.Validate = types.BoolValue(validate)
	} else if model.Validate.IsUnknown() {
		model.Validate = types.BoolNull()
	}

	if tlsEnabled, ok := response["tlsEnabled"].(bool); ok {
		model.TlsEnabled = types.BoolValue(tlsEnabled)
	} else if model.TlsEnabled.IsUnknown() {
		model.TlsEnabled = types.BoolNull()
	}

	tagsElementType := resource_cassandra_catalog.TagsType{
		ObjectType: types.ObjectType{
			AttrTypes: resource_cassandra_catalog.TagsValue{}.AttributeTypes(ctx),
		},
	}
	tagsAttrTypes := resource_cassandra_catalog.TagsValue{}.AttributeTypes(ctx)
	if tags, ok := response["tags"].([]interface{}); ok && len(tags) > 0 {
		tagElements := make([]attr.Value, 0, len(tags))
		for _, tagRaw := range tags {
			tagMap, ok := tagRaw.(map[string]interface{})
			if !ok {
				continue
			}
			tagAttrs := map[string]attr.Value{
				"name":   types.StringNull(),
				"tag_id": types.StringNull(),
			}
			if v, ok := tagMap["name"].(string); ok {
				tagAttrs["name"] = types.StringValue(v)
			}
			if v, ok := tagMap["tagId"].(string); ok {
				tagAttrs["tag_id"] = types.StringValue(v)
			}
			tagValue, d := resource_cassandra_catalog.NewTagsValue(tagsAttrTypes, tagAttrs)
			diags.Append(d...)
			if !d.HasError() {
				tagElements = append(tagElements, tagValue)
			}
		}
		listValue, d := types.ListValue(tagsElementType, tagElements)
		diags.Append(d...)
		model.Tags = listValue
	} else {
		listValue, d := types.ListValue(tagsElementType, []attr.Value{})
		diags.Append(d...)
		model.Tags = listValue
	}
}
