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
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/starburstdata/terraform-provider-galaxy/internal/client"
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/datasource_data_quality_summaries"
)

var _ datasource.DataSource = (*dataQualitySummariesDataSource)(nil)
var _ datasource.DataSourceWithConfigure = (*dataQualitySummariesDataSource)(nil)

func NewDataQualitySummariesDataSource() datasource.DataSource {
	return &dataQualitySummariesDataSource{}
}

type dataQualitySummariesDataSource struct {
	client *client.GalaxyClient
}

func (d *dataQualitySummariesDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_data_quality_summaries"
}

func (d *dataQualitySummariesDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = datasource_data_quality_summaries.DataQualitySummariesDataSourceSchema(ctx)
}

func (d *dataQualitySummariesDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *dataQualitySummariesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config datasource_data_quality_summaries.DataQualitySummariesModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tflog.Debug(ctx, "Reading data quality summaries")

	response, err := d.client.ListDataQualitySummaries(ctx)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading data quality summaries",
			"Could not read data quality summaries: "+err.Error(),
		)
		return
	}

	resp.Diagnostics.Append(d.updateModelFromResponse(ctx, &config, response)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func (d *dataQualitySummariesDataSource) updateModelFromResponse(ctx context.Context, model *datasource_data_quality_summaries.DataQualitySummariesModel, response map[string]interface{}) diag.Diagnostics {
	var diags diag.Diagnostics

	catalogList, d1 := buildCatalogSummariesList(ctx, response["catalogSummaries"])
	diags.Append(d1...)
	model.CatalogSummaries = catalogList

	categoryList, d2 := buildCategoryCountsList(ctx, response["categoryCounts"])
	diags.Append(d2...)
	model.CategoryCounts = categoryList

	dailyList, d3 := buildDailySummariesList(ctx, response["dailySummaries"])
	diags.Append(d3...)
	model.DailySummaries = dailyList

	severityList, d4 := buildSeverityCountsList(ctx, response["severityCounts"])
	diags.Append(d4...)
	model.SeverityCounts = severityList

	return diags
}

func buildCatalogSummariesList(ctx context.Context, raw interface{}) (types.List, diag.Diagnostics) {
	elementType := datasource_data_quality_summaries.CatalogSummariesType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_data_quality_summaries.CatalogSummariesValue{}.AttributeTypes(ctx),
		},
	}
	items, ok := raw.([]interface{})
	if !ok {
		return types.ListNull(elementType), nil
	}

	var diags diag.Diagnostics
	attributeTypes := datasource_data_quality_summaries.CatalogSummariesValue{}.AttributeTypes(ctx)
	values := make([]datasource_data_quality_summaries.CatalogSummariesValue, 0, len(items))
	for _, item := range items {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		attributes := map[string]attr.Value{
			"catalog_id":               types.StringValue(getStringFromMap(itemMap, "catalogId")),
			"catalog_name":             types.StringValue(getStringFromMap(itemMap, "catalogName")),
			"catalog_type":             dataQualityCatalogType(itemMap),
			"evaluated_checks":         types.Int64Value(getInt64FromMap(itemMap, "evaluatedChecks")),
			"failed_checks":            types.Int64Value(getInt64FromMap(itemMap, "failedChecks")),
			"not_yet_evaluated_checks": types.Int64Value(getInt64FromMap(itemMap, "notYetEvaluatedChecks")),
			"number_of_checks":         types.Int64Value(getInt64FromMap(itemMap, "numberOfChecks")),
			"successful_checks":        types.Int64Value(getInt64FromMap(itemMap, "successfulChecks")),
			"tags":                     mapDataQualitySummariesTags(ctx, itemMap["tags"]),
		}
		value, d := datasource_data_quality_summaries.NewCatalogSummariesValue(attributeTypes, attributes)
		diags.Append(d...)
		if d.HasError() {
			continue
		}
		values = append(values, value)
	}

	listValue, d := types.ListValueFrom(ctx, elementType, values)
	diags.Append(d...)
	if d.HasError() {
		return types.ListNull(elementType), diags
	}
	return listValue, diags
}

func buildCategoryCountsList(ctx context.Context, raw interface{}) (types.List, diag.Diagnostics) {
	elementType := datasource_data_quality_summaries.CategoryCountsType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_data_quality_summaries.CategoryCountsValue{}.AttributeTypes(ctx),
		},
	}
	items, ok := raw.([]interface{})
	if !ok {
		return types.ListNull(elementType), nil
	}

	var diags diag.Diagnostics
	attributeTypes := datasource_data_quality_summaries.CategoryCountsValue{}.AttributeTypes(ctx)
	values := make([]datasource_data_quality_summaries.CategoryCountsValue, 0, len(items))
	for _, item := range items {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		attributes := map[string]attr.Value{
			"category":               types.StringValue(getStringFromMap(itemMap, "category")),
			"failed_evaluations":     types.Int64Value(getInt64FromMap(itemMap, "failedEvaluations")),
			"successful_evaluations": types.Int64Value(getInt64FromMap(itemMap, "successfulEvaluations")),
			"total_evaluations":      types.Int64Value(getInt64FromMap(itemMap, "totalEvaluations")),
		}
		value, d := datasource_data_quality_summaries.NewCategoryCountsValue(attributeTypes, attributes)
		diags.Append(d...)
		if d.HasError() {
			continue
		}
		values = append(values, value)
	}

	listValue, d := types.ListValueFrom(ctx, elementType, values)
	diags.Append(d...)
	if d.HasError() {
		return types.ListNull(elementType), diags
	}
	return listValue, diags
}

func buildDailySummariesList(ctx context.Context, raw interface{}) (types.List, diag.Diagnostics) {
	elementType := datasource_data_quality_summaries.DailySummariesType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_data_quality_summaries.DailySummariesValue{}.AttributeTypes(ctx),
		},
	}
	items, ok := raw.([]interface{})
	if !ok {
		return types.ListNull(elementType), nil
	}

	var diags diag.Diagnostics
	attributeTypes := datasource_data_quality_summaries.DailySummariesValue{}.AttributeTypes(ctx)
	values := make([]datasource_data_quality_summaries.DailySummariesValue, 0, len(items))
	for _, item := range items {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		attributes := map[string]attr.Value{
			"day":                    types.StringValue(getStringFromMap(itemMap, "day")),
			"failed_evaluations":     types.Int64Value(getInt64FromMap(itemMap, "failedEvaluations")),
			"successful_evaluations": types.Int64Value(getInt64FromMap(itemMap, "successfulEvaluations")),
			"total_evaluations":      types.Int64Value(getInt64FromMap(itemMap, "totalEvaluations")),
		}
		value, d := datasource_data_quality_summaries.NewDailySummariesValue(attributeTypes, attributes)
		diags.Append(d...)
		if d.HasError() {
			continue
		}
		values = append(values, value)
	}

	listValue, d := types.ListValueFrom(ctx, elementType, values)
	diags.Append(d...)
	if d.HasError() {
		return types.ListNull(elementType), diags
	}
	return listValue, diags
}

func buildSeverityCountsList(ctx context.Context, raw interface{}) (types.List, diag.Diagnostics) {
	elementType := datasource_data_quality_summaries.SeverityCountsType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_data_quality_summaries.SeverityCountsValue{}.AttributeTypes(ctx),
		},
	}
	items, ok := raw.([]interface{})
	if !ok {
		return types.ListNull(elementType), nil
	}

	var diags diag.Diagnostics
	attributeTypes := datasource_data_quality_summaries.SeverityCountsValue{}.AttributeTypes(ctx)
	values := make([]datasource_data_quality_summaries.SeverityCountsValue, 0, len(items))
	for _, item := range items {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		attributes := map[string]attr.Value{
			"severity":               types.StringValue(getStringFromMap(itemMap, "severity")),
			"failed_evaluations":     types.Int64Value(getInt64FromMap(itemMap, "failedEvaluations")),
			"successful_evaluations": types.Int64Value(getInt64FromMap(itemMap, "successfulEvaluations")),
			"total_evaluations":      types.Int64Value(getInt64FromMap(itemMap, "totalEvaluations")),
		}
		value, d := datasource_data_quality_summaries.NewSeverityCountsValue(attributeTypes, attributes)
		diags.Append(d...)
		if d.HasError() {
			continue
		}
		values = append(values, value)
	}

	listValue, d := types.ListValueFrom(ctx, elementType, values)
	diags.Append(d...)
	if d.HasError() {
		return types.ListNull(elementType), diags
	}
	return listValue, diags
}

func mapDataQualitySummariesTags(ctx context.Context, raw interface{}) types.List {
	elementType := datasource_data_quality_summaries.TagsType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_data_quality_summaries.TagsValue{}.AttributeTypes(ctx),
		},
	}
	attrTypes := datasource_data_quality_summaries.TagsValue{}.AttributeTypes(ctx)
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
		tagValue, d := datasource_data_quality_summaries.NewTagsValue(attrTypes, tagAttrs)
		if d.HasError() {
			continue
		}
		elements = append(elements, tagValue)
	}
	listValue, _ := types.ListValue(elementType, elements)
	return listValue
}

// dataQualityCatalogType returns null when the rollup has no catalogType, which the API omits for
// catalogs without a type-specific endpoint.
func dataQualityCatalogType(itemMap map[string]interface{}) types.String {
	if v, ok := itemMap["catalogType"].(string); ok {
		return types.StringValue(v)
	}
	return types.StringNull()
}
