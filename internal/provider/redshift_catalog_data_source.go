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
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/starburstdata/terraform-provider-galaxy/internal/client"
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/datasource_redshift_catalog"
)

var _ datasource.DataSource = (*redshift_catalogDataSource)(nil)
var _ datasource.DataSourceWithConfigure = (*redshift_catalogDataSource)(nil)

func NewRedshiftCatalogDataSource() datasource.DataSource {
	return &redshift_catalogDataSource{}
}

type redshift_catalogDataSource struct {
	client *client.GalaxyClient
}

func (d *redshift_catalogDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_redshift_catalog"
}

func (d *redshift_catalogDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = datasource_redshift_catalog.RedshiftCatalogDataSourceSchema(ctx)
}

func (d *redshift_catalogDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*client.GalaxyClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *client.GalaxyClient, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	d.client = client
}

func (d *redshift_catalogDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config datasource_redshift_catalog.RedshiftCatalogModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := config.CatalogId.ValueString()
	tflog.Debug(ctx, "Reading redshift_catalog", map[string]interface{}{"id": id})

	response, err := d.client.GetCatalog(ctx, "redshift", id)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading redshift_catalog",
			"Could not read redshift_catalog "+id+": "+err.Error(),
		)
		return
	}

	// Map response to model
	d.updateModelFromResponse(ctx, &config, response)

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func (d *redshift_catalogDataSource) updateModelFromResponse(ctx context.Context, model *datasource_redshift_catalog.RedshiftCatalogModel, response map[string]interface{}) {
	// Map response fields to model
	if catalogId, ok := response["catalogId"].(string); ok {
		model.CatalogId = types.StringValue(catalogId)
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

	if endpoint, ok := response["endpoint"].(string); ok && endpoint != "" {
		model.Endpoint = types.StringValue(endpoint)
	} else {
		model.Endpoint = types.StringNull()
	}

	if privateLinkId, ok := response["privateLinkId"].(string); ok && privateLinkId != "" {
		model.PrivateLinkId = types.StringValue(privateLinkId)
	} else {
		model.PrivateLinkId = types.StringNull()
	}

	if region, ok := response["region"].(string); ok {
		model.Region = types.StringValue(region)
	} else if model.Region.IsUnknown() {
		model.Region = types.StringNull()
	}

	if authType, ok := response["authType"].(string); ok {
		model.AuthType = types.StringValue(authType)
	} else if model.AuthType.IsUnknown() {
		model.AuthType = types.StringNull()
	}

	if username, ok := response["username"].(string); ok {
		model.Username = types.StringValue(username)
	} else if model.Username.IsUnknown() {
		model.Username = types.StringNull()
	}

	// Password is write-only - the API returns "<Value is encrypted>"
	// We don't update the password field from the API response since it's not the actual value.

	if accessKey, ok := response["accessKey"].(string); ok {
		model.AccessKey = types.StringValue(accessKey)
	} else if model.AccessKey.IsUnknown() {
		model.AccessKey = types.StringNull()
	}

	// SecretKey is write-only - the API returns "<Value is encrypted>"
	// We don't update the secret_key field from the API response since it's not the actual value.

	if roleArn, ok := response["roleArn"].(string); ok {
		model.RoleArn = types.StringValue(roleArn)
	} else if model.RoleArn.IsUnknown() {
		model.RoleArn = types.StringNull()
	}

	if sshTunnelId, ok := response["sshTunnelId"].(string); ok {
		model.SshTunnelId = types.StringValue(sshTunnelId)
	} else if model.SshTunnelId.IsUnknown() {
		model.SshTunnelId = types.StringNull()
	}

	if validate, ok := response["validate"].(bool); ok {
		model.Validate = types.BoolValue(validate)
	} else if model.Validate.IsUnknown() {
		model.Validate = types.BoolNull()
	}

	model.Tags = mapRedshiftCatalogTags(ctx, response["tags"])
}

func mapRedshiftCatalogTags(ctx context.Context, raw interface{}) types.List {
	elementType := datasource_redshift_catalog.TagsType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_redshift_catalog.TagsValue{}.AttributeTypes(ctx),
		},
	}
	attrTypes := datasource_redshift_catalog.TagsValue{}.AttributeTypes(ctx)
	tags, ok := raw.([]interface{})
	if !ok || len(tags) == 0 {
		listValue, _ := types.ListValue(elementType, []attr.Value{})
		return listValue
	}
	elements := make([]attr.Value, 0, len(tags))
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
		tagValue, diags := datasource_redshift_catalog.NewTagsValue(attrTypes, tagAttrs)
		if diags.HasError() {
			continue
		}
		elements = append(elements, tagValue)
	}
	listValue, _ := types.ListValue(elementType, elements)
	return listValue
}
