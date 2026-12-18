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
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/datasource_catalogs"
)

var _ datasource.DataSource = (*catalogsDataSource)(nil)
var _ datasource.DataSourceWithConfigure = (*catalogsDataSource)(nil)

func NewCatalogsDataSource() datasource.DataSource {
	return &catalogsDataSource{}
}

type catalogsDataSource struct {
	client *client.GalaxyClient
}

func (d *catalogsDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_catalogs"
}

func (d *catalogsDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = datasource_catalogs.CatalogsDataSourceSchema(ctx)
}

func (d *catalogsDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *catalogsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config datasource_catalogs.CatalogsModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Reading catalogs with automatic pagination")

	tagFilters, tagDiags := catalogsTagFilterValues(ctx, config.Tag)
	resp.Diagnostics.Append(tagDiags...)
	if resp.Diagnostics.HasError() {
		return
	}
	path := appendCatalogsTagQuery("/public/api/v1/catalog", tagFilters)

	// Use automatic pagination to get ALL catalogs across all pages
	allCatalogs, err := d.client.GetAllPaginatedResults(ctx, path)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading catalogs",
			"Could not read catalogs: "+err.Error(),
		)
		return
	}

	// Convert []interface{} to []map[string]interface{} for mapping
	var catalogMaps []map[string]interface{}
	for _, catalogInterface := range allCatalogs {
		if catalogMap, ok := catalogInterface.(map[string]interface{}); ok {
			catalogMaps = append(catalogMaps, catalogMap)
		}
	}

	// Map API response to model
	if len(catalogMaps) > 0 {
		catalogs, err := d.mapCatalogsResult(ctx, catalogMaps)
		if err != nil {
			resp.Diagnostics.AddError(
				"Error mapping catalogs response",
				"Could not map catalogs response: "+err.Error(),
			)
			return
		}
		config.Result = catalogs
	} else {
		elementType := datasource_catalogs.ResultType{
			ObjectType: types.ObjectType{
				AttrTypes: datasource_catalogs.ResultValue{}.AttributeTypes(ctx),
			},
		}
		emptyList, _ := types.ListValueFrom(ctx, elementType, []datasource_catalogs.ResultValue{})
		config.Result = emptyList
	}

	config.Tag = catalogsTagStateList(tagFilters)

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func (d *catalogsDataSource) mapCatalogsResult(ctx context.Context, result []map[string]interface{}) (types.List, error) {
	catalogs := make([]datasource_catalogs.ResultValue, 0)

	for _, catalogMap := range result {
		catalog := d.mapSingleCatalog(ctx, catalogMap)
		catalogs = append(catalogs, catalog)
	}

	elementType := datasource_catalogs.ResultType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_catalogs.ResultValue{}.AttributeTypes(ctx),
		},
	}

	listValue, diags := types.ListValueFrom(ctx, elementType, catalogs)
	if diags.HasError() {
		return types.ListNull(elementType), fmt.Errorf("failed to create list value: %v", diags)
	}
	return listValue, nil
}

func (d *catalogsDataSource) mapSingleCatalog(ctx context.Context, catalogMap map[string]interface{}) datasource_catalogs.ResultValue {
	attributeTypes := datasource_catalogs.ResultValue{}.AttributeTypes(ctx)
	attributes := map[string]attr.Value{}

	// Map catalog ID
	if catalogId, ok := catalogMap["catalogId"].(string); ok {
		attributes["catalog_id"] = types.StringValue(catalogId)
	} else {
		attributes["catalog_id"] = types.StringNull()
	}

	// Map catalog name
	if catalogName, ok := catalogMap["catalogName"].(string); ok {
		attributes["catalog_name"] = types.StringValue(catalogName)
	} else if catalogName, ok := catalogMap["name"].(string); ok {
		attributes["catalog_name"] = types.StringValue(catalogName)
	} else {
		attributes["catalog_name"] = types.StringNull()
	}

	if catalogType, ok := catalogMap["catalogType"].(string); ok {
		attributes["catalog_type"] = types.StringValue(catalogType)
	} else {
		attributes["catalog_type"] = types.StringNull()
	}

	attributes["tags"] = mapCatalogsTags(ctx, catalogMap["tags"])

	// Create the ResultValue using the constructor
	catalog, diags := datasource_catalogs.NewResultValue(attributeTypes, attributes)
	if diags.HasError() {
		tflog.Error(ctx, fmt.Sprintf("Error creating catalog ResultValue: %v", diags))
		return datasource_catalogs.NewResultValueNull()
	}

	return catalog
}

func mapCatalogsTags(ctx context.Context, raw interface{}) types.List {
	elementType := datasource_catalogs.TagsType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_catalogs.TagsValue{}.AttributeTypes(ctx),
		},
	}
	attrTypes := datasource_catalogs.TagsValue{}.AttributeTypes(ctx)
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
		tagValue, d := datasource_catalogs.NewTagsValue(attrTypes, tagAttrs)
		if d.HasError() {
			continue
		}
		elements = append(elements, tagValue)
	}
	listValue, _ := types.ListValue(elementType, elements)
	return listValue
}
