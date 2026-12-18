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
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/resource_s3_catalog"
)

var _ resource.Resource = (*s3_catalogResource)(nil)
var _ resource.ResourceWithConfigure = (*s3_catalogResource)(nil)
var _ resource.ResourceWithModifyPlan = (*s3_catalogResource)(nil)
var _ resource.ResourceWithImportState = (*s3_catalogResource)(nil)

func NewS3CatalogResource() resource.Resource {
	return &s3_catalogResource{}
}

type s3_catalogResource struct {
	client *client.GalaxyClient
}

func (r *s3_catalogResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_s3_catalog"
}

func (r *s3_catalogResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	s := resource_s3_catalog.S3CatalogResourceSchema(ctx)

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

func (r *s3_catalogResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *s3_catalogResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan resource_s3_catalog.S3CatalogModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Initialize optional computed fields to null if not provided in config (before API call)
	if plan.AccessKey.IsUnknown() {
		plan.AccessKey = types.StringNull()
	}
	if plan.SecretKey.IsUnknown() {
		plan.SecretKey = types.StringNull()
	}
	if plan.GlueAccessKey.IsUnknown() {
		plan.GlueAccessKey = types.StringNull()
	}
	if plan.GlueRoleArn.IsUnknown() {
		plan.GlueRoleArn = types.StringNull()
	}
	if plan.GlueSecretKey.IsUnknown() {
		plan.GlueSecretKey = types.StringNull()
	}
	if plan.MetadataMaxStalenessSeconds.IsUnknown() {
		plan.MetadataMaxStalenessSeconds = types.Int64Null()
	}

	request := r.modelToCreateRequest(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Creating s3_catalog")
	response, err := r.client.CreateCatalog(ctx, "s3", request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating s3_catalog",
			"Could not create s3_catalog: "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &plan, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Created s3_catalog", map[string]interface{}{"id": plan.CatalogId.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *s3_catalogResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state resource_s3_catalog.S3CatalogModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.CatalogId.ValueString()
	tflog.Debug(ctx, "Reading s3_catalog", map[string]interface{}{"id": id})
	response, err := r.client.GetCatalog(ctx, "s3", id)
	if err != nil {
		if client.IsNotFound(err) {
			tflog.Warn(ctx, "S3Catalog not found, removing from state", map[string]interface{}{"id": id})
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Error reading s3_catalog",
			"Could not read s3_catalog "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &state, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *s3_catalogResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan resource_s3_catalog.S3CatalogModel
	var state resource_s3_catalog.S3CatalogModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.CatalogId.ValueString()
	request := r.modelToUpdateRequest(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updating s3_catalog", map[string]interface{}{"id": id})
	response, err := r.client.UpdateCatalog(ctx, "s3", id, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error updating s3_catalog",
			"Could not update s3_catalog "+id+": "+err.Error(),
		)
		return
	}

	r.updateModelFromResponse(ctx, &plan, response, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Updated s3_catalog", map[string]interface{}{"id": plan.CatalogId.ValueString()})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *s3_catalogResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state resource_s3_catalog.S3CatalogModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.CatalogId.ValueString()
	tflog.Debug(ctx, "Deleting s3_catalog", map[string]interface{}{"id": id})
	err := r.client.DeleteCatalog(ctx, "s3", id)
	if err != nil {
		if !client.IsNotFound(err) {
			resp.Diagnostics.AddError(
				"Error deleting s3_catalog",
				"Could not delete s3_catalog "+id+": "+err.Error(),
			)
			return
		}
	}

	tflog.Debug(ctx, "Deleted s3_catalog", map[string]interface{}{"id": id})
}

func (r *s3_catalogResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// Import using catalog_id
	resource.ImportStatePassthroughID(ctx, path.Root("catalog_id"), req, resp)
}

// ModifyPlan ensures mutually exclusive credentials are enforced at plan time.
// If role_arn is set we forcibly null out access_key and secret_key so they are
// not sent in update requests even if they remain in prior state.
func (r *s3_catalogResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// If plan is null (destroy) exit
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan resource_s3_catalog.S3CatalogModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Handle regular S3 authentication mutual exclusivity
	if !plan.RoleArn.IsNull() && plan.RoleArn.ValueString() != "" {
		// Always null keys if roleArn set
		if !plan.AccessKey.IsNull() || !plan.SecretKey.IsNull() {
			tflog.Debug(ctx, "Nulling access_key/secret_key because role_arn is set")
		}
		plan.AccessKey = types.StringNull()
		plan.SecretKey = types.StringNull()
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
	}
}

// Helper methods
func (r *s3_catalogResource) modelToCreateRequest(ctx context.Context, model *resource_s3_catalog.S3CatalogModel, diags *diag.Diagnostics) map[string]interface{} {
	request := make(map[string]interface{})

	// Required fields
	request["name"] = model.Name.ValueString()
	request["metastoreType"] = model.MetastoreType.ValueString()
	request["readOnly"] = model.ReadOnly.ValueBool()

	// Get metastore type for field mapping
	metastoreType := model.MetastoreType.ValueString()

	// Optional fields
	if !model.Description.IsNull() && !model.Description.IsUnknown() && model.Description.ValueString() != "" {
		request["description"] = model.Description.ValueString()
	}

	// Handle metastore type specific fields
	if metastoreType == "galaxy" || metastoreType == "glue" {
		// Fields for galaxy and glue metastores
		if !model.DefaultBucket.IsNull() && !model.DefaultBucket.IsUnknown() && model.DefaultBucket.ValueString() != "" {
			request["defaultBucket"] = model.DefaultBucket.ValueString()
		}
		if !model.DefaultDataLocation.IsNull() && !model.DefaultDataLocation.IsUnknown() && model.DefaultDataLocation.ValueString() != "" {
			request["defaultDataLocation"] = model.DefaultDataLocation.ValueString()
		}
	}

	// Region and glue-specific auth fields for glue metastores per OpenAPI spec
	if metastoreType == "glue" {
		if !model.Region.IsNull() && !model.Region.IsUnknown() && model.Region.ValueString() != "" {
			request["region"] = model.Region.ValueString()
		}
		if !model.GlueAccessKey.IsNull() && !model.GlueAccessKey.IsUnknown() && model.GlueAccessKey.ValueString() != "" {
			request["glueAccessKey"] = model.GlueAccessKey.ValueString()
		}
		if !model.GlueSecretKey.IsNull() && !model.GlueSecretKey.IsUnknown() && model.GlueSecretKey.ValueString() != "" {
			request["glueSecretKey"] = model.GlueSecretKey.ValueString()
		}
		if !model.GlueRoleArn.IsNull() && !model.GlueRoleArn.IsUnknown() && model.GlueRoleArn.ValueString() != "" {
			request["glueRoleArn"] = model.GlueRoleArn.ValueString()
		}
	}

	// Fields for hive metastores
	if metastoreType == "hive" {
		if !model.HiveMetastoreHost.IsNull() && !model.HiveMetastoreHost.IsUnknown() && model.HiveMetastoreHost.ValueString() != "" {
			request["hiveMetastoreHost"] = model.HiveMetastoreHost.ValueString()
		}
		if !model.HiveMetastorePort.IsNull() && !model.HiveMetastorePort.IsUnknown() {
			request["hiveMetastorePort"] = model.HiveMetastorePort.ValueInt64()
		}
		if !model.SshTunnelId.IsNull() && !model.SshTunnelId.IsUnknown() && model.SshTunnelId.ValueString() != "" {
			request["sshTunnelId"] = model.SshTunnelId.ValueString()
		}

	}

	// Authentication handling - use base fields for all metastore types
	roleArnSet := !model.RoleArn.IsNull() && !model.RoleArn.IsUnknown() && model.RoleArn.ValueString() != ""
	if roleArnSet {
		// Warn user if they attempted to set both
		if !model.AccessKey.IsNull() || !model.SecretKey.IsNull() {
			diags.AddWarning(
				"Ignoring access_key and/or secret_key",
				"role_arn is set so access_key and secret_key are ignored. Remove them from configuration to silence this warning.",
			)
		}
		request["roleArn"] = model.RoleArn.ValueString()
		// Guarantee keys are not included
		delete(request, "accessKey")
		delete(request, "secretKey")
	} else {
		if !model.AccessKey.IsNull() && !model.AccessKey.IsUnknown() && model.AccessKey.ValueString() != "" {
			request["accessKey"] = model.AccessKey.ValueString()
		}
		if !model.SecretKey.IsNull() && !model.SecretKey.IsUnknown() && model.SecretKey.ValueString() != "" {
			request["secretKey"] = model.SecretKey.ValueString()
		}
	}

	if !model.DefaultTableFormat.IsNull() && !model.DefaultTableFormat.IsUnknown() && model.DefaultTableFormat.ValueString() != "" {
		request["defaultTableFormat"] = model.DefaultTableFormat.ValueString()
	}
	if !model.ExternalTableCreationEnabled.IsNull() && !model.ExternalTableCreationEnabled.IsUnknown() {
		request["externalTableCreationEnabled"] = model.ExternalTableCreationEnabled.ValueBool()
	}
	if !model.ExternalTableWritesEnabled.IsNull() && !model.ExternalTableWritesEnabled.IsUnknown() {
		request["externalTableWritesEnabled"] = model.ExternalTableWritesEnabled.ValueBool()
	}

	if !model.Validate.IsNull() && !model.Validate.IsUnknown() {
		request["validate"] = model.Validate.ValueBool()
	}
	if !model.MetadataMaxStalenessSeconds.IsNull() && !model.MetadataMaxStalenessSeconds.IsUnknown() {
		request["metadataMaxStalenessSeconds"] = model.MetadataMaxStalenessSeconds.ValueInt64()
	}

	return request
}

func (r *s3_catalogResource) modelToUpdateRequest(ctx context.Context, model *resource_s3_catalog.S3CatalogModel, diags *diag.Diagnostics) map[string]interface{} {
	request := r.modelToCreateRequest(ctx, model, diags)

	// Safety: if both roleArn and any key fields somehow present, drop keys
	if _, hasRole := request["roleArn"]; hasRole {
		// Omit accessKey/secretKey entirely when roleArn is used.
		delete(request, "accessKey")
		delete(request, "secretKey")
	}

	return request
}

func (r *s3_catalogResource) updateModelFromResponse(ctx context.Context, model *resource_s3_catalog.S3CatalogModel, response map[string]interface{}, diags *diag.Diagnostics) {
	// Map response fields to model
	// Use catalogId as the ID for s3_catalog
	if catalogId, ok := response["catalogId"].(string); ok {
		model.CatalogId = types.StringValue(catalogId)
		model.Id = types.StringValue(catalogId)
	}
	if name, ok := response["name"].(string); ok {
		model.Name = types.StringValue(name)
	}
	if description, ok := response["description"].(string); ok {
		model.Description = types.StringValue(description)
	} else {
		model.Description = types.StringNull()
	}

	// Get metastore type for field handling
	metastoreType := ""
	if mt, ok := response["metastoreType"].(string); ok {
		metastoreType = mt
		model.MetastoreType = types.StringValue(mt)
	}

	if readOnly, ok := response["readOnly"].(bool); ok {
		model.ReadOnly = types.BoolValue(readOnly)
	}

	// Handle discriminator fields based on metastore type
	if defaultBucket, ok := response["defaultBucket"].(string); ok {
		model.DefaultBucket = types.StringValue(defaultBucket)
	} else {
		model.DefaultBucket = types.StringNull()
	}
	if defaultDataLocation, ok := response["defaultDataLocation"].(string); ok {
		model.DefaultDataLocation = types.StringValue(defaultDataLocation)
	} else {
		model.DefaultDataLocation = types.StringNull()
	}

	// Glue-specific fields
	if metastoreType == "glue" {
		if region, ok := response["region"].(string); ok {
			model.Region = types.StringValue(region)
		} else {
			model.Region = types.StringNull()
		}
	} else {
		// Null out glue-specific fields for non-glue metastores
		model.Region = types.StringNull()
	}

	// Hive-specific fields
	if metastoreType == "hive" {
		if hiveMetastoreHost, ok := response["hiveMetastoreHost"].(string); ok {
			model.HiveMetastoreHost = types.StringValue(hiveMetastoreHost)
		} else {
			model.HiveMetastoreHost = types.StringNull()
		}
		if hiveMetastorePort, ok := response["hiveMetastorePort"].(float64); ok {
			model.HiveMetastorePort = types.Int64Value(int64(hiveMetastorePort))
		} else {
			model.HiveMetastorePort = types.Int64Null()
		}
		if sshTunnelId, ok := response["sshTunnelId"].(string); ok {
			model.SshTunnelId = types.StringValue(sshTunnelId)
		} else {
			model.SshTunnelId = types.StringNull()
		}
	} else {
		// Null out hive-specific fields for non-hive metastores
		model.HiveMetastoreHost = types.StringNull()
		model.HiveMetastorePort = types.Int64Null()
		model.SshTunnelId = types.StringNull()
	}

	// Handle authentication fields for all metastore types
	if accessKey, ok := response["accessKey"].(string); ok && accessKey != "" {
		model.AccessKey = types.StringValue(accessKey)
	} else {
		model.AccessKey = types.StringNull()
	}

	if secretKey, ok := response["secretKey"].(string); ok && secretKey != "" && secretKey != "<Value is encrypted>" {
		model.SecretKey = types.StringValue(secretKey)
	}

	if roleArn, ok := response["roleArn"].(string); ok {
		model.RoleArn = types.StringValue(roleArn)
		// Clear keys in state if roleArn now governs auth
		model.AccessKey = types.StringNull()
		model.SecretKey = types.StringNull()
	} else {
		model.RoleArn = types.StringNull()
	}

	if defaultTableFormat, ok := response["defaultTableFormat"].(string); ok {
		model.DefaultTableFormat = types.StringValue(defaultTableFormat)
	}
	if externalTableCreationEnabled, ok := response["externalTableCreationEnabled"].(bool); ok {
		model.ExternalTableCreationEnabled = types.BoolValue(externalTableCreationEnabled)
	}
	if externalTableWritesEnabled, ok := response["externalTableWritesEnabled"].(bool); ok {
		model.ExternalTableWritesEnabled = types.BoolValue(externalTableWritesEnabled)
	}

	// Handle glue-specific authentication fields - these should be null for most cases
	// as they represent separate authentication for the Glue service itself (not commonly used)
	if glueAccessKey, ok := response["glueAccessKey"].(string); ok && glueAccessKey != "" {
		model.GlueAccessKey = types.StringValue(glueAccessKey)
	} else {
		model.GlueAccessKey = types.StringNull()
	}

	if glueRoleArn, ok := response["glueRoleArn"].(string); ok && glueRoleArn != "" {
		model.GlueRoleArn = types.StringValue(glueRoleArn)
	} else {
		model.GlueRoleArn = types.StringNull()
	}

	if glueSecretKey, ok := response["glueSecretKey"].(string); ok && glueSecretKey != "" && glueSecretKey != "<Value is encrypted>" {
		model.GlueSecretKey = types.StringValue(glueSecretKey)
	} else {
		model.GlueSecretKey = types.StringNull()
	}

	// Handle validate field
	if validate, ok := response["validate"].(bool); ok {
		model.Validate = types.BoolValue(validate)
	} else if model.Validate.IsUnknown() {
		model.Validate = types.BoolNull()
	}

	if v, ok := response["metadataMaxStalenessSeconds"].(float64); ok {
		model.MetadataMaxStalenessSeconds = types.Int64Value(int64(v))
	} else if model.MetadataMaxStalenessSeconds.IsUnknown() {
		model.MetadataMaxStalenessSeconds = types.Int64Null()
	}

	tagsElementType := resource_s3_catalog.TagsType{
		ObjectType: types.ObjectType{
			AttrTypes: resource_s3_catalog.TagsValue{}.AttributeTypes(ctx),
		},
	}
	tagsAttrTypes := resource_s3_catalog.TagsValue{}.AttributeTypes(ctx)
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
			tagValue, d := resource_s3_catalog.NewTagsValue(tagsAttrTypes, tagAttrs)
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
