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
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/datasource_data_quality_summary"
)

var _ datasource.DataSource = (*dataQualitySummaryDataSource)(nil)
var _ datasource.DataSourceWithConfigure = (*dataQualitySummaryDataSource)(nil)

func NewDataQualitySummaryDataSource() datasource.DataSource {
	return &dataQualitySummaryDataSource{}
}

type dataQualitySummaryDataSource struct {
	client *client.GalaxyClient
}

func (d *dataQualitySummaryDataSource) Metadata(ctx context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_data_quality_summary"
}

func (d *dataQualitySummaryDataSource) Schema(ctx context.Context, req datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = datasource_data_quality_summary.DataQualitySummaryDataSourceSchema(ctx)
}

func (d *dataQualitySummaryDataSource) Configure(ctx context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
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

func (d *dataQualitySummaryDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config datasource_data_quality_summary.DataQualitySummaryModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	catalogID := config.CatalogId.ValueString()
	tflog.Debug(ctx, "Reading data quality summary", map[string]interface{}{"catalogId": catalogID})

	response, err := d.client.GetDataQualitySummary(ctx, catalogID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading data quality summary",
			"Could not read data quality summary for catalog "+catalogID+": "+err.Error(),
		)
		return
	}

	// Map response to model
	resp.Diagnostics.Append(d.updateModelFromResponse(ctx, &config, response)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &config)...)
}

func (d *dataQualitySummaryDataSource) updateModelFromResponse(ctx context.Context, model *datasource_data_quality_summary.DataQualitySummaryModel, response map[string]interface{}) diag.Diagnostics {
	// The catalogId is already set from the configuration
	var diags diag.Diagnostics

	categoryList, d1 := buildSummaryCategoryCountsList(ctx, response["categoryCounts"])
	diags.Append(d1...)
	model.CategoryCounts = categoryList

	dailyList, d2 := buildSummaryDailySummariesList(ctx, response["dailySummaries"])
	diags.Append(d2...)
	model.DailySummaries = dailyList

	schemaList, d3 := buildSummarySchemaSummariesList(ctx, response["schemaSummaries"])
	diags.Append(d3...)
	model.SchemaSummaries = schemaList

	severityList, d4 := buildSummarySeverityCountsList(ctx, response["severityCounts"])
	diags.Append(d4...)
	model.SeverityCounts = severityList

	return diags
}

// The nested row values must be built with the generated constructors. A plain struct literal
// leaves the unexported state field at its zero value (ValueStateNull), so ToTerraformValue
// serializes the row as null regardless of the field values.
func buildSummaryCategoryCountsList(ctx context.Context, raw interface{}) (types.List, diag.Diagnostics) {
	elementType := datasource_data_quality_summary.CategoryCountsType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_data_quality_summary.CategoryCountsValue{}.AttributeTypes(ctx),
		},
	}
	items, ok := raw.([]interface{})
	if !ok {
		return types.ListNull(elementType), nil
	}

	var diags diag.Diagnostics
	attributeTypes := datasource_data_quality_summary.CategoryCountsValue{}.AttributeTypes(ctx)
	values := make([]datasource_data_quality_summary.CategoryCountsValue, 0, len(items))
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
		value, d := datasource_data_quality_summary.NewCategoryCountsValue(attributeTypes, attributes)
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

func buildSummaryDailySummariesList(ctx context.Context, raw interface{}) (types.List, diag.Diagnostics) {
	elementType := datasource_data_quality_summary.DailySummariesType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_data_quality_summary.DailySummariesValue{}.AttributeTypes(ctx),
		},
	}
	items, ok := raw.([]interface{})
	if !ok {
		return types.ListNull(elementType), nil
	}

	var diags diag.Diagnostics
	attributeTypes := datasource_data_quality_summary.DailySummariesValue{}.AttributeTypes(ctx)
	values := make([]datasource_data_quality_summary.DailySummariesValue, 0, len(items))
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
		value, d := datasource_data_quality_summary.NewDailySummariesValue(attributeTypes, attributes)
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

func buildSummarySchemaSummariesList(ctx context.Context, raw interface{}) (types.List, diag.Diagnostics) {
	elementType := datasource_data_quality_summary.SchemaSummariesType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_data_quality_summary.SchemaSummariesValue{}.AttributeTypes(ctx),
		},
	}
	items, ok := raw.([]interface{})
	if !ok {
		return types.ListNull(elementType), nil
	}

	var diags diag.Diagnostics
	attributeTypes := datasource_data_quality_summary.SchemaSummariesValue{}.AttributeTypes(ctx)
	values := make([]datasource_data_quality_summary.SchemaSummariesValue, 0, len(items))
	for _, item := range items {
		itemMap, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		attributes := map[string]attr.Value{
			"schema_id":                types.StringValue(getStringFromMap(itemMap, "schemaId")),
			"evaluated_checks":         types.Int64Value(getInt64FromMap(itemMap, "evaluatedChecks")),
			"failed_checks":            types.Int64Value(getInt64FromMap(itemMap, "failedChecks")),
			"not_yet_evaluated_checks": types.Int64Value(getInt64FromMap(itemMap, "notYetEvaluatedChecks")),
			"number_of_checks":         types.Int64Value(getInt64FromMap(itemMap, "numberOfChecks")),
			"successful_checks":        types.Int64Value(getInt64FromMap(itemMap, "successfulChecks")),
		}
		value, d := datasource_data_quality_summary.NewSchemaSummariesValue(attributeTypes, attributes)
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

func buildSummarySeverityCountsList(ctx context.Context, raw interface{}) (types.List, diag.Diagnostics) {
	elementType := datasource_data_quality_summary.SeverityCountsType{
		ObjectType: types.ObjectType{
			AttrTypes: datasource_data_quality_summary.SeverityCountsValue{}.AttributeTypes(ctx),
		},
	}
	items, ok := raw.([]interface{})
	if !ok {
		return types.ListNull(elementType), nil
	}

	var diags diag.Diagnostics
	attributeTypes := datasource_data_quality_summary.SeverityCountsValue{}.AttributeTypes(ctx)
	values := make([]datasource_data_quality_summary.SeverityCountsValue, 0, len(items))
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
		value, d := datasource_data_quality_summary.NewSeverityCountsValue(attributeTypes, attributes)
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

// Helper functions to safely extract values from maps
func getStringFromMap(m map[string]interface{}, key string) string {
	if val, ok := m[key].(string); ok {
		return val
	}
	return ""
}

func getInt64FromMap(m map[string]interface{}, key string) int64 {
	if val, ok := m[key].(float64); ok {
		return int64(val)
	}
	if val, ok := m[key].(int64); ok {
		return val
	}
	if val, ok := m[key].(int); ok {
		return int64(val)
	}
	return 0
}
