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
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/resource_mysql_catalog"
)

var _ resource.Resource = (*mysql_catalogResource)(nil)
var _ resource.ResourceWithConfigure = (*mysql_catalogResource)(nil)
var _ resource.ResourceWithImportState = (*mysql_catalogResource)(nil)

func NewMysqlCatalogResource() resource.Resource {
	return &mysql_catalogResource{}
}

type mysql_catalogResource struct {
	client *client.GalaxyClient
}

// No need for extended model - use base model directly

func (r *mysql_catalogResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_mysql_catalog"
}

func (r *mysql_catalogResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	s := resource_mysql_catalog.MysqlCatalogResourceSchema(ctx)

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

func (r *mysql_catalogResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *mysql_catalogResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan resource_mysql_catalog.MysqlCatalogModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Initialize unknown values to null for optional fields
	if plan.PrivateLinkId.IsUnknown() {
		plan.PrivateLinkId = types.StringNull()
	}
	if plan.SshTunnelId.IsUnknown() {
		plan.SshTunnelId = types.StringNull()
	}

	// password is WriteOnly: read from req.Config.
	var config resource_mysql_catalog.MysqlCatalogModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Password = config.Password

	if plan.Password.IsNull() || plan.Password.IsUnknown() || plan.Password.ValueString() == "" {
		resp.Diagnostics.AddError(
			"Missing required field",
			"password cannot be empty for MySQL catalog",
		)
		return
	}

	request := r.modelToCreateRequest(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating mysql_catalog")
	response, err := r.client.CreateCatalog(ctx, "mysql", request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating mysql_catalog",
			"Could not create mysql_catalog: "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &plan, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Created mysql_catalog", map[string]interface{}{"id": plan.CatalogId.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *mysql_catalogResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state resource_mysql_catalog.MysqlCatalogModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.CatalogId.ValueString()
	tflog.Debug(ctx, "Reading mysql_catalog", map[string]interface{}{"id": id})
	response, err := r.client.GetCatalog(ctx, "mysql", id)
	if err != nil {
		if client.IsNotFound(err) {
			tflog.Warn(ctx, "MysqlCatalog not found, removing from state", map[string]interface{}{"id": id})
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading mysql_catalog",
			"Could not read mysql_catalog "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &state, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *mysql_catalogResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan resource_mysql_catalog.MysqlCatalogModel
	var state resource_mysql_catalog.MysqlCatalogModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// password is WriteOnly: read from req.Config.
	var config resource_mysql_catalog.MysqlCatalogModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Password = config.Password

	id := state.CatalogId.ValueString()
	request := r.modelToUpdateRequest(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updating mysql_catalog", map[string]interface{}{"id": id})
	response, err := r.client.UpdateCatalog(ctx, "mysql", id, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating mysql_catalog",
			"Could not update mysql_catalog "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &plan, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updated mysql_catalog", map[string]interface{}{"id": plan.CatalogId.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *mysql_catalogResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state resource_mysql_catalog.MysqlCatalogModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.CatalogId.ValueString()
	tflog.Debug(ctx, "Deleting mysql_catalog", map[string]interface{}{"id": id})
	err := r.client.DeleteCatalog(ctx, "mysql", id)
	if err != nil {
		if !client.IsNotFound(err) {
			resp.Diagnostics.AddError(
				"Error deleting mysql_catalog",
				"Could not delete mysql_catalog "+id+": "+err.Error(),
			)
			return
		}
	}

	tflog.Debug(ctx, "Deleted mysql_catalog", map[string]interface{}{"id": id})
}

func (r *mysql_catalogResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("catalog_id"), req, resp)
}

// Helper methods
func (r *mysql_catalogResource) modelToCreateRequest(ctx context.Context, model *resource_mysql_catalog.MysqlCatalogModel, diags *diag.Diagnostics) map[string]interface{} {
	request := make(map[string]interface{})

	// Required fields
	request["name"] = model.Name.ValueString()
	request["readOnly"] = model.ReadOnly.ValueBool()
	request["username"] = model.Username.ValueString()

	// password is write-only and not returned by the API. After import, state
	// holds it as null; omit from the request when empty so the server preserves
	// the existing credential on PATCH. Create-required validation is enforced
	// in Create(). ENG-9975.
	if !model.Password.IsNull() && !model.Password.IsUnknown() && model.Password.ValueString() != "" {
		request["password"] = model.Password.ValueString()
	}

	// Determine connection type from provided fields
	hasHost := model.Host.ValueString() != ""
	hasPrivateLinkId := model.PrivateLinkId.ValueString() != ""
	hasSshTunnelId := model.SshTunnelId.ValueString() != ""

	if model.ConnectionType.ValueString() != "" {
		request["connectionType"] = model.ConnectionType.ValueString()
	} else if hasPrivateLinkId {
		request["connectionType"] = "privateLink"
	} else if hasSshTunnelId {
		request["connectionType"] = "sshTunnel"
	} else {
		request["connectionType"] = "direct"
	}

	connType := request["connectionType"].(string)
	switch connType {
	case "direct":
		if !hasHost {
			diags.AddError("Missing required field", "host is required when connection_type is direct for mysql_catalog")
			return request
		}
		request["host"] = model.Host.ValueString()
	case "sshTunnel":
		if !hasHost {
			diags.AddError("Missing required field", "host is required when connection_type is sshTunnel for mysql_catalog")
			return request
		}
		if !hasSshTunnelId {
			diags.AddError("Missing required field", "ssh_tunnel_id is required when connection_type is sshTunnel for mysql_catalog")
			return request
		}
		request["host"] = model.Host.ValueString()
		request["sshTunnelId"] = model.SshTunnelId.ValueString()
	case "privateLink":
		if !hasPrivateLinkId {
			diags.AddError("Missing required field", "private_link_id is required when connection_type is privateLink for mysql_catalog")
			return request
		}
		request["privateLinkId"] = model.PrivateLinkId.ValueString()
	default:
		diags.AddError("Invalid connection_type", fmt.Sprintf("connection_type must be one of: direct, sshTunnel, privateLink. Got: %s", connType))
		return request
	}

	if !model.Port.IsNull() && !model.Port.IsUnknown() {
		request["port"] = model.Port.ValueInt64()
	} else {
		request["port"] = 3306 // Default MySQL port
	}

	if model.Description.ValueString() != "" {
		request["description"] = model.Description.ValueString()
	}

	if model.CloudKind.ValueString() != "" {
		request["cloudKind"] = model.CloudKind.ValueString()
	}

	if !model.Validate.IsNull() && !model.Validate.IsUnknown() {
		request["validate"] = model.Validate.ValueBool()
	}

	return request
}

func (r *mysql_catalogResource) modelToUpdateRequest(ctx context.Context, model *resource_mysql_catalog.MysqlCatalogModel, diags *diag.Diagnostics) map[string]interface{} {
	request := r.modelToCreateRequest(ctx, model, diags)

	return request
}

func (r *mysql_catalogResource) updateModelFromResponse(ctx context.Context, model *resource_mysql_catalog.MysqlCatalogModel, response map[string]interface{}, diags *diag.Diagnostics) {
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

	if cloudKind, ok := response["cloudKind"].(string); ok {
		model.CloudKind = types.StringValue(cloudKind)
	} else if model.CloudKind.IsUnknown() {
		model.CloudKind = types.StringNull()
	}

	if connectionType, ok := response["connectionType"].(string); ok {
		model.ConnectionType = types.StringValue(connectionType)
	}

	if port, ok := response["port"].(float64); ok {
		model.Port = types.Int64Value(int64(port))
	}

	if username, ok := response["username"].(string); ok {
		model.Username = types.StringValue(username)
	}

	// Password is write-only, keep existing value
	// model.Password stays as-is

	if host, ok := response["host"].(string); ok && host != "" {
		model.Host = types.StringValue(host)
	} else if model.Host.IsUnknown() {
		model.Host = types.StringNull()
	}

	if privateLinkId, ok := response["privateLinkId"].(string); ok && privateLinkId != "" {
		model.PrivateLinkId = types.StringValue(privateLinkId)
	} else if model.PrivateLinkId.IsUnknown() {
		model.PrivateLinkId = types.StringNull()
	}

	if sshTunnelId, ok := response["sshTunnelId"].(string); ok && sshTunnelId != "" {
		model.SshTunnelId = types.StringValue(sshTunnelId)
	} else if model.SshTunnelId.IsUnknown() {
		model.SshTunnelId = types.StringNull()
	}

	// MySQL catalogs don't use separate database field

	// Handle validate field
	if validate, ok := response["validate"].(bool); ok {
		model.Validate = types.BoolValue(validate)
	} else if model.Validate.IsUnknown() {
		model.Validate = types.BoolNull()
	}

	tagsElementType := resource_mysql_catalog.TagsType{
		ObjectType: types.ObjectType{
			AttrTypes: resource_mysql_catalog.TagsValue{}.AttributeTypes(ctx),
		},
	}
	tagsAttrTypes := resource_mysql_catalog.TagsValue{}.AttributeTypes(ctx)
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
			tagValue, d := resource_mysql_catalog.NewTagsValue(tagsAttrTypes, tagAttrs)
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
