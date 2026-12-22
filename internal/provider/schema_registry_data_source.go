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

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/starburstdata/terraform-provider-galaxy/internal/client"
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/datasource_schema_registry"
)

var _ datasource.DataSource = (*schemaRegistryDataSource)(nil)
var _ datasource.DataSourceWithConfigure = (*schemaRegistryDataSource)(nil)

func NewSchemaRegistryDataSource() datasource.DataSource {
	return &schemaRegistryDataSource{}
}

type schemaRegistryDataSource struct {
	client *client.GalaxyClient
}

func (d *schemaRegistryDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_schema_registry"
}

func (d *schemaRegistryDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = datasource_schema_registry.SchemaRegistryDataSourceSchema(ctx)
}

func (d *schemaRegistryDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.GalaxyClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *client.GalaxyClient, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}
	d.client = c
}

func (d *schemaRegistryDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config datasource_schema_registry.SchemaRegistryModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := config.SchemaRegistryId.ValueString()
	response, err := d.client.GetSchemaRegistry(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading schema_registry",
			"Could not read schema_registry "+id+": "+err.Error(),
		)
		return
	}

	if v, ok := response["schemaRegistryId"].(string); ok {
		config.SchemaRegistryId = types.StringValue(v)
	}
	if v, ok := response["name"].(string); ok {
		config.Name = types.StringValue(v)
	} else {
		config.Name = types.StringNull()
	}
	if v, ok := response["description"].(string); ok {
		config.Description = types.StringValue(v)
	} else {
		config.Description = types.StringNull()
	}
	if v, ok := response["url"].(string); ok {
		config.Url = types.StringValue(v)
	} else {
		config.Url = types.StringNull()
	}
	if v, ok := response["accessKey"].(string); ok {
		config.AccessKey = types.StringValue(v)
	} else {
		config.AccessKey = types.StringNull()
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}
