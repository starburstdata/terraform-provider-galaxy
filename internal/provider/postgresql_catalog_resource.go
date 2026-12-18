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
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/resource_postgresql_catalog"
)

var _ resource.Resource = (*postgresql_catalogResource)(nil)
var _ resource.ResourceWithConfigure = (*postgresql_catalogResource)(nil)
var _ resource.ResourceWithImportState = (*postgresql_catalogResource)(nil)

func NewPostgresqlCatalogResource() resource.Resource {
	return &postgresql_catalogResource{}
}

type postgresql_catalogResource struct {
	client *client.GalaxyClient
}

// PostgreSQL uses the base model as it already has all required fields

func (r *postgresql_catalogResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_postgresql_catalog"
}

func (r *postgresql_catalogResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	// PostgreSQL already has endpoint and database_name in the generated schema
	s := resource_postgresql_catalog.PostgresqlCatalogResourceSchema(ctx)

	// Document cross-field constraint: at least one of endpoint or private_link_id is required
	if attr, ok := s.Attributes["endpoint"].(schema.StringAttribute); ok {
		attr.Description = "PostgreSQL database endpoint. At least one of endpoint or private_link_id must be specified."
		attr.MarkdownDescription = attr.Description
		s.Attributes["endpoint"] = attr
	}
	if attr, ok := s.Attributes["private_link_id"].(schema.StringAttribute); ok {
		attr.Description = "PrivateLink identifier. At least one of endpoint or private_link_id must be specified."
		attr.MarkdownDescription = attr.Description
		s.Attributes["private_link_id"] = attr
	}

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

func (r *postgresql_catalogResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *postgresql_catalogResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan resource_postgresql_catalog.PostgresqlCatalogModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// password is WriteOnly: read from req.Config.
	var config resource_postgresql_catalog.PostgresqlCatalogModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Password = config.Password

	if plan.Password.IsNull() || plan.Password.IsUnknown() || plan.Password.ValueString() == "" {
		resp.Diagnostics.AddError(
			"Missing required field",
			"password cannot be empty for PostgreSQL catalog",
		)
		return
	}

	request := r.modelToCreateRequest(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating postgresql_catalog")
	response, err := r.client.CreateCatalog(ctx, "postgresql", request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating postgresql_catalog",
			"Could not create postgresql_catalog: "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &plan, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Created postgresql_catalog", map[string]interface{}{"id": plan.CatalogId.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *postgresql_catalogResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state resource_postgresql_catalog.PostgresqlCatalogModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.CatalogId.ValueString()
	tflog.Debug(ctx, "Reading postgresql_catalog", map[string]interface{}{"id": id})
	response, err := r.client.GetCatalog(ctx, "postgresql", id)
	if err != nil {
		if client.IsNotFound(err) {
			tflog.Warn(ctx, "PostgresqlCatalog not found, removing from state", map[string]interface{}{"id": id})
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading postgresql_catalog",
			"Could not read postgresql_catalog "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &state, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *postgresql_catalogResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan resource_postgresql_catalog.PostgresqlCatalogModel
	var state resource_postgresql_catalog.PostgresqlCatalogModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// password is WriteOnly: read from req.Config so credential rotation is honored.
	var config resource_postgresql_catalog.PostgresqlCatalogModel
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

	tflog.Debug(ctx, "Updating postgresql_catalog", map[string]interface{}{"id": id})
	response, err := r.client.UpdateCatalog(ctx, "postgresql", id, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating postgresql_catalog",
			"Could not update postgresql_catalog "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &plan, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updated postgresql_catalog", map[string]interface{}{"id": plan.CatalogId.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *postgresql_catalogResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state resource_postgresql_catalog.PostgresqlCatalogModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.CatalogId.ValueString()
	tflog.Debug(ctx, "Deleting postgresql_catalog", map[string]interface{}{"id": id})
	err := r.client.DeleteCatalog(ctx, "postgresql", id)
	if err != nil {
		if !client.IsNotFound(err) {
			resp.Diagnostics.AddError(
				"Error deleting postgresql_catalog",
				"Could not delete postgresql_catalog "+id+": "+err.Error(),
			)
			return
		}
	}

	tflog.Debug(ctx, "Deleted postgresql_catalog", map[string]interface{}{"id": id})
}

func (r *postgresql_catalogResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("catalog_id"), req, resp)
}

// Helper methods
func (r *postgresql_catalogResource) modelToCreateRequest(ctx context.Context, model *resource_postgresql_catalog.PostgresqlCatalogModel, diags *diag.Diagnostics) map[string]interface{} {
	request := make(map[string]interface{})

	// Required fields
	request["name"] = model.Name.ValueString()
	request["readOnly"] = model.ReadOnly.ValueBool()
	request["username"] = model.Username.ValueString()
	request["databaseName"] = model.DatabaseName.ValueString()

	// password is write-only and not returned by the API. Omit on empty so PATCH
	// after import preserves the existing credential. Create enforces required. ENG-9975.
	if !model.Password.IsNull() && !model.Password.IsUnknown() && model.Password.ValueString() != "" {
		request["password"] = model.Password.ValueString()
	}

	// Validate that at least one of endpoint or privateLinkId is provided
	hasEndpoint := model.Endpoint.ValueString() != ""
	hasPrivateLinkId := model.PrivateLinkId.ValueString() != ""
	hasSshTunnelId := model.SshTunnelId.ValueString() != ""
	if !hasEndpoint && !hasPrivateLinkId {
		diags.AddError(
			"Missing required field",
			"Either endpoint or private_link_id must be specified for postgresql_catalog",
		)
		return request
	}
	if hasPrivateLinkId && hasSshTunnelId {
		diags.AddError(
			"Invalid configuration",
			"ssh_tunnel_id and private_link_id are mutually exclusive for postgresql_catalog",
		)
		return request
	}

	// Optional fields - endpoint is now optional (can use privateLinkId instead)
	if hasEndpoint {
		request["endpoint"] = model.Endpoint.ValueString()
	}

	if !model.Port.IsNull() && !model.Port.IsUnknown() {
		request["port"] = model.Port.ValueInt64()
	} else {
		request["port"] = 5432 // Default PostgreSQL port
	}

	if model.Description.ValueString() != "" {
		request["description"] = model.Description.ValueString()
	}

	if model.CloudKind.ValueString() != "" {
		request["cloudKind"] = model.CloudKind.ValueString()
	}

	if hasSshTunnelId {
		request["sshTunnelId"] = model.SshTunnelId.ValueString()
	}

	if hasPrivateLinkId {
		request["privateLinkId"] = model.PrivateLinkId.ValueString()
	}

	if !model.TlsEnabled.IsNull() && !model.TlsEnabled.IsUnknown() {
		request["tlsEnabled"] = model.TlsEnabled.ValueBool()
	}

	if !model.Validate.IsNull() && !model.Validate.IsUnknown() {
		request["validate"] = model.Validate.ValueBool()
	}

	return request
}

func (r *postgresql_catalogResource) modelToUpdateRequest(ctx context.Context, model *resource_postgresql_catalog.PostgresqlCatalogModel, diags *diag.Diagnostics) map[string]interface{} {
	request := r.modelToCreateRequest(ctx, model, diags)

	return request
}

func (r *postgresql_catalogResource) updateModelFromResponse(ctx context.Context, model *resource_postgresql_catalog.PostgresqlCatalogModel, response map[string]interface{}, diags *diag.Diagnostics) {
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

	if endpoint, ok := response["endpoint"].(string); ok {
		model.Endpoint = types.StringValue(endpoint)
	} else if model.Endpoint.IsUnknown() {
		model.Endpoint = types.StringNull()
	}

	if databaseName, ok := response["databaseName"].(string); ok {
		model.DatabaseName = types.StringValue(databaseName)
	}

	if port, ok := response["port"].(float64); ok {
		model.Port = types.Int64Value(int64(port))
	}

	if username, ok := response["username"].(string); ok {
		model.Username = types.StringValue(username)
	}

	// Password is write-only, keep existing value

	// Handle computed fields
	if cloudKind, ok := response["cloudKind"].(string); ok {
		model.CloudKind = types.StringValue(cloudKind)
	} else if model.CloudKind.IsUnknown() {
		model.CloudKind = types.StringNull()
	}

	if sshTunnelId, ok := response["sshTunnelId"].(string); ok {
		model.SshTunnelId = types.StringValue(sshTunnelId)
	} else if model.SshTunnelId.IsUnknown() {
		model.SshTunnelId = types.StringNull()
	}

	if privateLinkId, ok := response["privateLinkId"].(string); ok {
		model.PrivateLinkId = types.StringValue(privateLinkId)
	} else if model.PrivateLinkId.IsUnknown() {
		model.PrivateLinkId = types.StringNull()
	}

	if tlsEnabled, ok := response["tlsEnabled"].(bool); ok {
		model.TlsEnabled = types.BoolValue(tlsEnabled)
	} else if model.TlsEnabled.IsUnknown() {
		model.TlsEnabled = types.BoolNull()
	}

	// Handle validate field
	if validate, ok := response["validate"].(bool); ok {
		model.Validate = types.BoolValue(validate)
	} else if model.Validate.IsUnknown() {
		model.Validate = types.BoolNull()
	}

	tagsElementType := resource_postgresql_catalog.TagsType{
		ObjectType: types.ObjectType{
			AttrTypes: resource_postgresql_catalog.TagsValue{}.AttributeTypes(ctx),
		},
	}
	tagsAttrTypes := resource_postgresql_catalog.TagsValue{}.AttributeTypes(ctx)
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
			tagValue, d := resource_postgresql_catalog.NewTagsValue(tagsAttrTypes, tagAttrs)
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
