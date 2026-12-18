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
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/resource_snowflake_catalog"
)

var _ resource.Resource = (*snowflake_catalogResource)(nil)
var _ resource.ResourceWithConfigure = (*snowflake_catalogResource)(nil)
var _ resource.ResourceWithImportState = (*snowflake_catalogResource)(nil)

func NewSnowflakeCatalogResource() resource.Resource {
	return &snowflake_catalogResource{}
}

type snowflake_catalogResource struct {
	client *client.GalaxyClient
}

func (r *snowflake_catalogResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snowflake_catalog"
}

func (r *snowflake_catalogResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	s := resource_snowflake_catalog.SnowflakeCatalogResourceSchema(ctx)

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

	if attr, ok := s.Attributes["id"].(schema.StringAttribute); ok {
		attr.PlanModifiers = []planmodifier.String{
			stringplanmodifier.UseStateForUnknown(),
		}
		s.Attributes["id"] = attr
	}

	resp.Schema = s
}

func (r *snowflake_catalogResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *snowflake_catalogResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan resource_snowflake_catalog.SnowflakeCatalogModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// password, private_key, private_key_passphrase are WriteOnly: read from req.Config.
	var config resource_snowflake_catalog.SnowflakeCatalogModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Password = config.Password
	plan.PrivateKey = config.PrivateKey
	plan.PrivateKeyPassphrase = config.PrivateKeyPassphrase

	request := r.modelToCreateRequest(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating snowflake_catalog")
	response, err := r.client.CreateCatalog(ctx, "snowflake", request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating snowflake_catalog",
			"Could not create snowflake_catalog: "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &plan, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Created snowflake_catalog", map[string]interface{}{"id": plan.CatalogId.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *snowflake_catalogResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state resource_snowflake_catalog.SnowflakeCatalogModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Get catalog ID from state
	id := state.CatalogId.ValueString()
	if id == "" {
		resp.Diagnostics.AddError(
			"Missing ID for snowflake_catalog",
			"catalog_id is empty in state",
		)
		return
	}

	tflog.Debug(ctx, "Reading snowflake_catalog", map[string]interface{}{"id": id})
	response, err := r.client.GetCatalog(ctx, "snowflake", id)
	if err != nil {
		if client.IsNotFound(err) {
			tflog.Warn(ctx, "SnowflakeCatalog not found, removing from state", map[string]interface{}{"id": id})
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading snowflake_catalog",
			"Could not read snowflake_catalog "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &state, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *snowflake_catalogResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan resource_snowflake_catalog.SnowflakeCatalogModel
	var state resource_snowflake_catalog.SnowflakeCatalogModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// password, private_key, private_key_passphrase are WriteOnly: read from req.Config.
	var config resource_snowflake_catalog.SnowflakeCatalogModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Password = config.Password
	plan.PrivateKey = config.PrivateKey
	plan.PrivateKeyPassphrase = config.PrivateKeyPassphrase

	// Get catalog ID from state
	id := state.CatalogId.ValueString()
	if id == "" {
		resp.Diagnostics.AddError(
			"Missing ID for snowflake_catalog",
			"catalog_id is empty in state",
		)
		return
	}

	request := r.modelToUpdateRequest(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updating snowflake_catalog", map[string]interface{}{"id": id})
	response, err := r.client.UpdateCatalog(ctx, "snowflake", id, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating snowflake_catalog",
			"Could not update snowflake_catalog "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &plan, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updated snowflake_catalog", map[string]interface{}{"id": plan.CatalogId.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *snowflake_catalogResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state resource_snowflake_catalog.SnowflakeCatalogModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Get catalog ID from state
	id := state.CatalogId.ValueString()
	if id == "" {
		resp.Diagnostics.AddError(
			"Missing ID for snowflake_catalog",
			"catalog_id is empty in state",
		)
		return
	}

	tflog.Debug(ctx, "Deleting snowflake_catalog", map[string]interface{}{"id": id})
	err := r.client.DeleteCatalog(ctx, "snowflake", id)
	if err != nil {
		if !client.IsNotFound(err) {
			resp.Diagnostics.AddError(
				"Error deleting snowflake_catalog",
				"Could not delete snowflake_catalog "+id+": "+err.Error(),
			)
			return
		}
	}

	tflog.Debug(ctx, "Deleted snowflake_catalog", map[string]interface{}{"id": id})
}

func (r *snowflake_catalogResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("catalog_id"), req, resp)
}

// Helper methods
func (r *snowflake_catalogResource) modelToCreateRequest(ctx context.Context, model *resource_snowflake_catalog.SnowflakeCatalogModel, diags *diag.Diagnostics) map[string]interface{} {
	request := make(map[string]interface{})

	// Required fields - matching the working curl script exactly
	if !model.Name.IsNull() {
		request["name"] = model.Name.ValueString()
	}
	if !model.AccountIdentifier.IsNull() {
		request["accountIdentifier"] = model.AccountIdentifier.ValueString()
	}
	if !model.DatabaseName.IsNull() {
		request["databaseName"] = model.DatabaseName.ValueString()
	}
	if !model.Username.IsNull() {
		request["username"] = model.Username.ValueString()
	}
	if !model.Password.IsNull() && !model.Password.IsUnknown() && model.Password.ValueString() != "" {
		request["password"] = model.Password.ValueString()
	}
	if !model.ReadOnly.IsNull() {
		request["readOnly"] = model.ReadOnly.ValueBool()
	}

	// Only include description if provided (like curl script)
	if !model.Description.IsNull() && !model.Description.IsUnknown() && model.Description.ValueString() != "" {
		request["description"] = model.Description.ValueString()
	}

	// Optional fields per OpenAPI spec (omitted when not set by user)
	if !model.CloudKind.IsNull() && !model.CloudKind.IsUnknown() && model.CloudKind.ValueString() != "" {
		request["cloudKind"] = model.CloudKind.ValueString()
	}
	if !model.Warehouse.IsNull() && !model.Warehouse.IsUnknown() && model.Warehouse.ValueString() != "" {
		request["warehouse"] = model.Warehouse.ValueString()
	}
	if !model.Role.IsNull() && !model.Role.IsUnknown() && model.Role.ValueString() != "" {
		request["role"] = model.Role.ValueString()
	}

	// Authentication: auto-set type to "key" when private_key is provided
	privateKeySet := !model.PrivateKey.IsNull() && !model.PrivateKey.IsUnknown() && model.PrivateKey.ValueString() != ""

	if !model.AuthenticationType.IsNull() && !model.AuthenticationType.IsUnknown() && model.AuthenticationType.ValueString() != "" {
		request["authenticationType"] = model.AuthenticationType.ValueString()
	} else if privateKeySet {
		request["authenticationType"] = "key"
	}

	if privateKeySet {
		request["privateKey"] = model.PrivateKey.ValueString()
	}

	if !model.PrivateKeyPassphrase.IsNull() && !model.PrivateKeyPassphrase.IsUnknown() && model.PrivateKeyPassphrase.ValueString() != "" {
		request["privateKeyPassphrase"] = model.PrivateKeyPassphrase.ValueString()
	}

	if !model.Validate.IsNull() && !model.Validate.IsUnknown() {
		request["validate"] = model.Validate.ValueBool()
	}

	return request
}

func (r *snowflake_catalogResource) modelToUpdateRequest(ctx context.Context, model *resource_snowflake_catalog.SnowflakeCatalogModel, diags *diag.Diagnostics) map[string]interface{} {
	request := r.modelToCreateRequest(ctx, model, diags)

	return request
}

func (r *snowflake_catalogResource) updateModelFromResponse(ctx context.Context, model *resource_snowflake_catalog.SnowflakeCatalogModel, response map[string]interface{}, diags *diag.Diagnostics) {
	// Map response fields to model
	// The API returns catalogId as the primary identifier
	if catalogId, ok := response["catalogId"].(string); ok {
		model.CatalogId = types.StringValue(catalogId) // Use catalogId as the main ID
		model.Id = types.StringValue(catalogId)
	} else if id, ok := response["snowflakeCatalogId"].(string); ok {
		model.CatalogId = types.StringValue(id)
		model.Id = types.StringValue(id)
	}

	if name, ok := response["name"].(string); ok {
		model.Name = types.StringValue(name)
	}

	if description, ok := response["description"].(string); ok {
		model.Description = types.StringValue(description)
	} else {
		model.Description = types.StringNull()
	}

	if accountIdentifier, ok := response["accountIdentifier"].(string); ok {
		model.AccountIdentifier = types.StringValue(accountIdentifier)
	}

	if databaseName, ok := response["databaseName"].(string); ok {
		model.DatabaseName = types.StringValue(databaseName)
	}

	if username, ok := response["username"].(string); ok {
		model.Username = types.StringValue(username)
	}

	if readOnly, ok := response["readOnly"].(bool); ok {
		model.ReadOnly = types.BoolValue(readOnly)
	}

	if cloudKind, ok := response["cloudKind"].(string); ok {
		model.CloudKind = types.StringValue(cloudKind)
	} else {
		model.CloudKind = types.StringValue("AWS") // Default value
	}

	if role, ok := response["role"].(string); ok {
		model.Role = types.StringValue(role)
	} else {
		model.Role = types.StringNull()
	}

	if warehouse, ok := response["warehouse"].(string); ok {
		model.Warehouse = types.StringValue(warehouse)
	} else {
		model.Warehouse = types.StringNull()
	}

	// Sensitive fields not returned by API - clear if unset, preserve if user-provided
	if model.Password.IsUnknown() {
		model.Password = types.StringNull()
	}

	// Handle validate field
	if validate, ok := response["validate"].(bool); ok {
		model.Validate = types.BoolValue(validate)
	} else if model.Validate.IsUnknown() {
		model.Validate = types.BoolNull()
	}

	// Handle authentication_type field
	if authenticationType, ok := response["authenticationType"].(string); ok {
		model.AuthenticationType = types.StringValue(authenticationType)
	} else if model.AuthenticationType.IsUnknown() {
		model.AuthenticationType = types.StringNull()
	}

	if model.PrivateKey.IsUnknown() {
		model.PrivateKey = types.StringNull()
	}
	if model.PrivateKeyPassphrase.IsUnknown() {
		model.PrivateKeyPassphrase = types.StringNull()
	}

	tagsElementType := resource_snowflake_catalog.TagsType{
		ObjectType: types.ObjectType{
			AttrTypes: resource_snowflake_catalog.TagsValue{}.AttributeTypes(ctx),
		},
	}
	tagsAttrTypes := resource_snowflake_catalog.TagsValue{}.AttributeTypes(ctx)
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
			tagValue, d := resource_snowflake_catalog.NewTagsValue(tagsAttrTypes, tagAttrs)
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
