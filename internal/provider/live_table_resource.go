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
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/starburstdata/terraform-provider-galaxy/internal/client"
	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/resource_live_table"
)

var _ resource.Resource = (*liveTableResource)(nil)
var _ resource.ResourceWithConfigure = (*liveTableResource)(nil)
var _ resource.ResourceWithImportState = (*liveTableResource)(nil)

func NewLiveTableResource() resource.Resource {
	return &liveTableResource{}
}

type liveTableResource struct {
	client *client.GalaxyClient
}

func (r *liveTableResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_live_table"
}

func (r *liveTableResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	s := resource_live_table.LiveTableResourceSchema(ctx)
	s.MarkdownDescription = "Manages a live table. JSON-transform column and sort changes update the schema in place; existing column names retain their IDs. Ambiguous column renames fail planning; apply additions and removals separately. Apply column reorders and parameter changes separately. Configured nested-column JSON controls its parser/type parameters and children; omitted values inside that JSON are not inherited from the remote schema. JSON-transform nested columns require `trinoColumnName`, `trinoType.typeId`, and `fieldParserConfig.pointer`. Blank nested JSON is invalid; use Terraform null to omit it or the JSON string `[]` to remove children. Other substantive changes require replacement, including retention changes. Equivalent nested-column JSON formatting and empty arrays do not replace the table."

	if attr, ok := s.Attributes["live_table_id"].(schema.StringAttribute); ok {
		attr.PlanModifiers = []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
		s.Attributes["live_table_id"] = attr
	}

	// The public API has no general update endpoint, so substantive configuration changes require replacement.
	// Optional+Computed attributes use RequiresReplaceIfConfigured so a server-assigned value never triggers one.
	for _, name := range []string{"failure_mode", "schema_name", "table_name"} {
		if attr, ok := s.Attributes[name].(schema.StringAttribute); ok {
			attr.PlanModifiers = append(attr.PlanModifiers, stringplanmodifier.RequiresReplace())
			s.Attributes[name] = attr
		}
	}
	for _, name := range []string{"catalog_id", "description", "galaxy_rest_catalog_id"} {
		if attr, ok := s.Attributes[name].(schema.StringAttribute); ok {
			attr.PlanModifiers = append(attr.PlanModifiers, stringplanmodifier.RequiresReplaceIfConfigured())
			s.Attributes[name] = attr
		}
	}
	if attr, ok := s.Attributes["data_retention_days"].(schema.Int64Attribute); ok {
		attr.Computed = false
		attr.PlanModifiers = append(attr.PlanModifiers, int64planmodifier.RequiresReplace())
		s.Attributes["data_retention_days"] = attr
	}
	if attr, ok := s.Attributes["snapshot_retention_days"].(schema.Int64Attribute); ok {
		attr.PlanModifiers = append(attr.PlanModifiers, int64planmodifier.RequiresReplaceIfConfigured())
		s.Attributes["snapshot_retention_days"] = attr
	}
	if attr, ok := s.Attributes["type_properties"].(schema.SingleNestedAttribute); ok {
		for _, name := range []string{"columns", "user_defined_schema"} {
			columns := attr.Attributes[name].(schema.ListNestedAttribute)
			nested := columns.NestedObject.Attributes["nested_columns"].(schema.ListNestedAttribute)
			recursive := nested.NestedObject.Attributes["nested_columns"].(schema.StringAttribute)
			recursive.Validators = append(recursive.Validators, nestedColumnsJSONValidator{jsonSchema: name == "user_defined_schema"})
			nested.NestedObject.Attributes["nested_columns"] = recursive
			columns.NestedObject.Attributes["nested_columns"] = nested
			attr.Attributes[name] = columns
		}
		// Framework object types preserve unknown columns without generated model conversion.
		attr.CustomType = nil
		columns := attr.Attributes["user_defined_schema"].(schema.ListNestedAttribute)
		columns.NestedObject.CustomType = nil
		nested := columns.NestedObject.Attributes["nested_columns"].(schema.ListNestedAttribute)
		nested.NestedObject.CustomType = nil
		columns.NestedObject.Attributes["nested_columns"] = nested
		attr.Attributes["user_defined_schema"] = columns
		sort := attr.Attributes["sort_column_name"].(schema.StringAttribute)
		sort.Validators = append(sort.Validators, stringvalidator.LengthAtLeast(1))
		attr.Attributes["sort_column_name"] = sort
		attr.PlanModifiers = append(attr.PlanModifiers, liveTableTypePropertiesRequiresReplace())
		s.Attributes["type_properties"] = attr
	}

	resp.Schema = s
}

type nestedColumnsJSONValidator struct {
	jsonSchema bool
}

func (nestedColumnsJSONValidator) Description(context.Context) string {
	return "Nested columns must be a JSON array."
}

func (nestedColumnsJSONValidator) MarkdownDescription(ctx context.Context) string {
	return nestedColumnsJSONValidator{}.Description(ctx)
}

func (v nestedColumnsJSONValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	columns, d := decodeNestedColumnsJSON(tftypes.NewValue(tftypes.String, req.ConfigValue.ValueString()))
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() || columns == nil {
		return
	}
	for _, value := range columns.([]interface{}) {
		column := value.(map[string]interface{})
		var err error
		if v.jsonSchema {
			err = validateJSONIngestColumn(column)
		} else {
			err = validateFilterJSONColumn(column)
		}
		if err != nil {
			resp.Diagnostics.AddError("Invalid nested_columns", err.Error())
			return
		}
	}
}

func validateJSONIngestColumn(column map[string]interface{}) error {
	columnType, typeOK := column["trinoType"].(map[string]interface{})
	parser, parserOK := column["fieldParserConfig"].(map[string]interface{})
	if !typeOK || !parserOK {
		return fmt.Errorf("JSON column %q requires a type and field parser configuration", jsonColumnName(column))
	}
	name, nameOK := column["trinoColumnName"].(string)
	_, typeIDOK := columnType["typeId"].(string)
	_, pointerOK := parser["pointer"].(string)
	if !nameOK || name == "" || !typeIDOK || !pointerOK {
		return fmt.Errorf("JSON nested columns require trinoColumnName, typeId, and parser pointer")
	}
	for _, value := range jsonColumnChildren(column) {
		if err := validateJSONIngestColumn(value.(map[string]interface{})); err != nil {
			return err
		}
	}
	return nil
}

func validateFilterJSONColumn(column map[string]interface{}) error {
	name, nameOK := column["name"].(string)
	columnType, typeOK := column["type"].(map[string]interface{})
	_, typeIDOK := columnType["typeId"].(string)
	if !nameOK || !typeOK || !typeIDOK {
		return fmt.Errorf("filter/project nested columns require name, type, and typeId")
	}
	for _, value := range jsonColumnChildren(column) {
		if err := validateFilterJSONColumn(value.(map[string]interface{})); err != nil {
			return fmt.Errorf("nested column %q: %w", name, err)
		}
	}
	return nil
}

func (r *liveTableResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.GalaxyClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *client.GalaxyClient, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}
	r.client = c
}

func (r *liveTableResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	// Convert the full tftypes-shaped plan into a camelCase map compatible with the Galaxy API.
	rawMap, diags := tftypesValueToMap(ctx, req.Plan.Raw)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	request, ok := rawMap.(map[string]interface{})
	if !ok {
		resp.Diagnostics.AddError("Internal error", "plan did not decode to an object")
		return
	}

	// Strip computed-only fields the API doesn't accept on create
	for _, k := range []string{
		"catalogName", "cloudRegionId", "errorNotificationCount", "id",
		"liveTableId", "liveTableState", "stopMessage", "stopType",
		"warnNotificationCount",
	} {
		delete(request, k)
	}

	tflog.Debug(ctx, "Creating live_table")
	response, err := r.client.CreateLiveTable(ctx, request)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error creating live_table",
			"Could not create live_table: "+err.Error(),
		)
		return
	}

	id, _ := response["liveTableId"].(string)
	if id == "" {
		resp.Diagnostics.AddError(
			"Error creating live_table",
			"The API response did not include a liveTableId.",
		)
		return
	}

	// Record the ID before the follow-up GET so a GET failure leaves the created table tracked (tainted) in state.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("live_table_id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	if resp.Diagnostics.HasError() {
		return
	}

	getResp, err := r.client.GetLiveTable(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError(
			"Error reading live_table after create",
			"Could not read live_table "+id+": "+err.Error(),
		)
		return
	}

	var retention types.Int64
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("data_retention_days"), &retention)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if retention.IsNull() && getResp["dataRetentionDays"] != nil {
		resp.Diagnostics.AddError(
			"Unexpected live-table retention",
			"The API returned data retention for a live table created without data_retention_days. The table ID was saved for recovery; check its retention before retrying.",
		)
		return
	}

	r.writeResponseToState(ctx, getResp, req.Plan.Raw, &resp.State, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() && resp.Private != nil {
		resp.Diagnostics.Append(storeObservedSchemaIDs(ctx, resp.Private, getResp)...)
	}
}

func (r *liveTableResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var id types.String

	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("live_table_id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}

	response, err := r.client.GetLiveTable(ctx, id.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Error reading live_table",
			"Could not read live_table "+id.ValueString()+": "+err.Error(),
		)
		return
	}

	r.writeResponseToState(ctx, response, req.State.Raw, &resp.State, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() && resp.Private != nil {
		resp.Diagnostics.Append(storeObservedSchemaIDs(ctx, resp.Private, response)...)
	}
}

// JSON transform schemas use the public schema endpoint; equivalent JSON changes only update state.
func (r *liveTableResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.updateLiveTable(ctx, req, resp)
}

func (r *liveTableResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var id types.String

	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("live_table_id"), &id)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.DeleteLiveTable(ctx, id.ValueString()); err != nil {
		if !client.IsNotFound(err) {
			resp.Diagnostics.AddError(
				"Error deleting live_table",
				"Could not delete live_table "+id.ValueString()+": "+err.Error(),
			)
			return
		}
	}
}

func (r *liveTableResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("live_table_id"), req, resp)
}

// writeResponseToState takes a Galaxy API response (camelCase JSON) and writes it into state attribute-by-attribute.
// prior is the plan or state being refreshed; configured recursive nested_columns JSON strings are kept from it.
func (r *liveTableResource) writeResponseToState(ctx context.Context, response map[string]interface{}, prior tftypes.Value, state *tfsdk.State, diags *diag.Diagnostics) {
	var schemaResponse resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResponse)
	s := schemaResponse.Schema
	if id, ok := response["liveTableId"].(string); ok {
		response["id"] = id
	}

	for attrName, attrSchema := range s.Attributes {
		attrFwType := attrSchema.GetType()
		attrType := attrFwType.TerraformType(ctx)
		key := snakeToCamel(attrName)
		if attrName == "id" {
			key = "id"
		}
		raw, has := response[key]
		if !has {
			raw = nil
		}
		if attrName == "type_properties" {
			raw = liveTableCreateTypeProperties(raw)
		}
		tfval, convDiags := mapToTftypesValue(ctx, raw, attrType)
		diags.Append(convDiags...)
		if diags.HasError() {
			return
		}
		if priorAttr, _, err := tftypes.WalkAttributePath(prior, tftypes.NewAttributePath().WithAttributeName(attrName)); err == nil {
			if pv, ok := priorAttr.(tftypes.Value); ok {
				tfval = keepPriorNestedColumnsJSON(tfval, pv, attrName)
			}
		}
		attrVal, err := attrFwType.ValueFromTerraform(ctx, tfval)
		if err != nil {
			diags.AddError("conversion error", fmt.Sprintf("%s: %v", attrName, err))
			return
		}
		diags.Append(state.SetAttribute(ctx, path.Root(attrName), attrVal)...)
		if diags.HasError() {
			return
		}
	}
}

func liveTableCreateTypeProperties(raw interface{}) interface{} {
	properties, ok := raw.(map[string]interface{})
	if !ok {
		return raw
	}
	discriminator, _ := properties["typeKey"].(string)
	createType := map[string]string{
		"kafkaIngestProperties":                       "newKafkaIngestProperties",
		"fileIngestProperties":                        "newFileIngestProperties",
		"ingestJsonTransformProperties":               "newIngestJsonTransformProperties",
		"ingestSchemaRegistryAvroTransformProperties": "newIngestSchemaRegistryAvroTransformProperties",
		"filterAndProjectTransformProperties":         "newFilterAndProjectTransformProperties",
	}[discriminator]
	if createType == "" {
		return raw
	}
	result := make(map[string]interface{}, len(properties))
	for key, value := range properties {
		result[key] = value
	}
	result["typeKey"] = createType
	return result
}

// tftypesValueToMap walks a tftypes.Value and returns its Go representation, converting snake_case attribute keys to camelCase.
func tftypesValueToMap(ctx context.Context, v tftypes.Value) (interface{}, diag.Diagnostics) {
	return tftypesValueToMapMode(ctx, v, false)
}

func tftypesValueToMapPrior(ctx context.Context, v tftypes.Value) (interface{}, diag.Diagnostics) {
	return tftypesValueToMapMode(ctx, v, true)
}

func tftypesValueToMapMode(ctx context.Context, v tftypes.Value, allowAPINull bool) (interface{}, diag.Diagnostics) {
	var diags diag.Diagnostics
	if v.IsNull() || !v.IsKnown() {
		return nil, diags
	}
	ty := v.Type()
	switch {
	case ty.Is(tftypes.String):
		var s string
		if err := v.As(&s); err != nil {
			diags.AddError("decode string", err.Error())
			return nil, diags
		}
		return s, diags
	case ty.Is(tftypes.Bool):
		var b bool
		if err := v.As(&b); err != nil {
			diags.AddError("decode bool", err.Error())
			return nil, diags
		}
		return b, diags
	case ty.Is(tftypes.Number):
		var n *big.Float
		if err := v.As(&n); err != nil {
			diags.AddError("decode number", err.Error())
			return nil, diags
		}
		if n == nil {
			return nil, diags
		}
		if n.IsInt() {
			i, _ := n.Int64()
			return i, diags
		}
		f, _ := n.Float64()
		return f, diags
	}

	if ty.Is(tftypes.List{}) || ty.Is(tftypes.Set{}) || ty.Is(tftypes.Tuple{}) {
		var items []tftypes.Value
		if err := v.As(&items); err != nil {
			diags.AddError("decode list", err.Error())
			return nil, diags
		}
		out := make([]interface{}, 0, len(items))
		for _, item := range items {
			x, d := tftypesValueToMapMode(ctx, item, allowAPINull)
			diags.Append(d...)
			out = append(out, x)
		}
		return out, diags
	}

	// Object or Map
	if ty.Is(tftypes.Map{}) {
		var items map[string]tftypes.Value
		if err := v.As(&items); err != nil {
			diags.AddError("decode map", err.Error())
			return nil, diags
		}
		out := make(map[string]interface{}, len(items))
		for k, item := range items {
			x, d := tftypesValueToMapMode(ctx, item, allowAPINull)
			diags.Append(d...)
			out[k] = x
		}
		return out, diags
	}

	// Object
	var items map[string]tftypes.Value
	if err := v.As(&items); err != nil {
		diags.AddError("decode object", err.Error())
		return nil, diags
	}
	out := make(map[string]interface{}, len(items))
	for k, item := range items {
		if k == recursiveNestedColumnsAttr && item.Type().Is(tftypes.String) && item.IsKnown() && !item.IsNull() {
			x, d := decodeNestedColumnsJSONMode(item, allowAPINull)
			diags.Append(d...)
			if x != nil {
				out[snakeToCamel(k)] = x
			}
			continue
		}
		x, d := tftypesValueToMapMode(ctx, item, allowAPINull)
		diags.Append(d...)
		if x == nil {
			continue
		}
		out[snakeToCamel(k)] = x
	}
	return out, diags
}

// recursiveNestedColumnsAttr is the attribute the generator encodes as a JSON string where the live table column schema recurses.
const recursiveNestedColumnsAttr = "nested_columns"

// decodeNestedColumnsJSON turns a recursive nested_columns JSON string into the array the API expects.
func decodeNestedColumnsJSON(v tftypes.Value) (interface{}, diag.Diagnostics) {
	return decodeNestedColumnsJSONMode(v, false)
}

func decodeNestedColumnsJSONMode(v tftypes.Value, allowAPINull bool) (interface{}, diag.Diagnostics) {
	var diags diag.Diagnostics
	var s string
	if err := v.As(&s); err != nil {
		diags.AddError("decode nested_columns", err.Error())
		return nil, diags
	}
	if strings.TrimSpace(s) == "" {
		if !allowAPINull {
			diags.AddError("Invalid nested_columns", "nested_columns must be a JSON array of column objects, not a blank string.")
		}
		return nil, diags
	}
	var arr []interface{}
	if err := json.Unmarshal([]byte(s), &arr); err != nil {
		diags.AddError("Invalid nested_columns", "nested_columns must be a JSON array of column objects: "+err.Error())
		return nil, diags
	}
	if arr == nil {
		diags.AddError("Invalid nested_columns", "nested_columns must be a JSON array of column objects, not null.")
		return nil, diags
	}
	if err := validateNestedColumnObjects(arr, allowAPINull); err != nil {
		diags.AddError("Invalid nested_columns", err.Error())
		return nil, diags
	}
	return arr, diags
}

func validateNestedColumnObjects(columns []interface{}, allowAPINull bool) error {
	for _, item := range columns {
		column, ok := item.(map[string]interface{})
		if !ok {
			return fmt.Errorf("nested_columns must contain only column objects.")
		}
		if children, present := column["nestedColumns"]; present {
			if children == nil && allowAPINull {
				delete(column, "nestedColumns")
				continue
			}
			nested, ok := children.([]interface{})
			if !ok {
				return fmt.Errorf("nestedColumns must be an array of column objects, not null or a scalar.")
			}
			if err := validateNestedColumnObjects(nested, allowAPINull); err != nil {
				return err
			}
		}
	}
	return nil
}

// keepPriorNestedColumnsJSON keeps the configured JSON string for recursive nested_columns attributes when the API value is
// semantically equal to it. The API response adds computed fields such as columnId, so re-encoding it would differ from
// config and force a replacement on every plan; a real difference keeps the API value so drift is planned.
func keepPriorNestedColumnsJSON(v, prior tftypes.Value, name string) tftypes.Value {
	return normalizeNestedColumnsJSON(v, prior, name, false)
}

func liveTableComparableValue(v, prior tftypes.Value, name string) tftypes.Value {
	return normalizeNestedColumnsJSON(v, prior, name, true)
}

func normalizeNestedColumnsJSON(v, prior tftypes.Value, name string, compare bool) tftypes.Value {
	if !prior.IsKnown() || !v.IsKnown() || !v.Type().Equal(prior.Type()) {
		return v
	}
	ty := v.Type()
	if compare && name == recursiveNestedColumnsAttr && ty.Is(tftypes.String) && prior.IsNull() && emptyNestedColumnsJSON(v) {
		return prior
	}
	if prior.IsNull() {
		return v
	}
	if ty.Is(tftypes.String) {
		if name != recursiveNestedColumnsAttr {
			return v
		}
		var got, want string
		if prior.As(&want) != nil {
			return v
		}
		if v.IsNull() {
			if emptyNestedColumnsJSON(prior) {
				return prior
			}
			return v
		}
		if v.As(&got) != nil {
			return v
		}
		if nestedColumnsJSONEquivalent(want, got) {
			return prior
		}
		return v
	}
	if v.IsNull() {
		return v
	}
	if ty.Is(tftypes.List{}) || ty.Is(tftypes.Set{}) || ty.Is(tftypes.Tuple{}) {
		var items, priorItems []tftypes.Value
		if v.As(&items) != nil || prior.As(&priorItems) != nil || len(items) != len(priorItems) {
			return v
		}
		out := make([]tftypes.Value, len(items))
		for i := range items {
			out[i] = normalizeNestedColumnsJSON(items[i], priorItems[i], "", compare)
		}
		return tftypes.NewValue(ty, out)
	}
	if ty.Is(tftypes.Object{}) {
		var attrs, priorAttrs map[string]tftypes.Value
		if v.As(&attrs) != nil || prior.As(&priorAttrs) != nil {
			return v
		}
		out := make(map[string]tftypes.Value, len(attrs))
		for k, a := range attrs {
			out[k] = a
			if p, ok := priorAttrs[k]; ok {
				out[k] = normalizeNestedColumnsJSON(a, p, k, compare)
			}
		}
		return tftypes.NewValue(ty, out)
	}
	return v
}

func emptyNestedColumnsJSON(v tftypes.Value) bool {
	if v.IsNull() || !v.IsKnown() {
		return false
	}
	var text string
	var columns []interface{}
	return v.As(&text) == nil && json.Unmarshal([]byte(text), &columns) == nil && columns != nil && len(columns) == 0
}

// nestedColumnsJSONEquivalent compares normalized JSON, ignoring only response-only column metadata.
func nestedColumnsJSONEquivalent(configured, api string) bool {
	var c, a interface{}
	if json.Unmarshal([]byte(configured), &c) != nil || json.Unmarshal([]byte(api), &a) != nil {
		return false
	}
	return reflect.DeepEqual(canonicalNestedColumns(c), canonicalNestedColumns(a))
}

func canonicalNestedColumns(v interface{}) interface{} {
	return canonicalNestedColumnValue(v, true)
}

func canonicalNestedColumnValue(v interface{}, column bool) interface{} {
	switch x := v.(type) {
	case []interface{}:
		out := make([]interface{}, len(x))
		for i, item := range x {
			out[i] = canonicalNestedColumnValue(item, column)
		}
		return out
	case map[string]interface{}:
		out := make(map[string]interface{}, len(x))
		for k, item := range x {
			if column {
				switch k {
				case "columnId":
					continue
				case "expression":
					// Expressions are response-only for nested transform columns, not parser settings.
					if _, parser := x["fieldParserConfig"]; !parser {
						continue
					}
				case "trinoColumnName":
					if _, ok := x["name"]; !ok {
						k = "name"
					}
				case "trinoType":
					if _, ok := x["type"]; !ok {
						k = "type"
					}
				}
				if k == "nestedColumns" {
					if item == nil {
						continue
					}
					if children, ok := item.([]interface{}); ok && len(children) == 0 {
						continue
					}
				}
			}
			if !column && (k == "parseParameters" || k == "typeParameters") {
				if item == nil {
					continue
				}
				if parameters, ok := item.(map[string]interface{}); ok && len(parameters) == 0 {
					continue
				}
			}
			out[k] = canonicalNestedColumnValue(item, column && k == "nestedColumns")
		}
		return out
	}
	return v
}

// mapToTftypesValue is the inverse of tftypesValueToMap: given a camelCase Galaxy API response and a target tftypes.Type (derived
// from the resource schema), produce a tftypes.Value shaped to that type. Missing keys yield null values of the expected type.
func mapToTftypesValue(ctx context.Context, m interface{}, ty tftypes.Type) (tftypes.Value, diag.Diagnostics) {
	var diags diag.Diagnostics

	if m == nil {
		return tftypes.NewValue(ty, nil), diags
	}

	switch {
	case ty.Is(tftypes.String):
		switch x := m.(type) {
		case string:
			return tftypes.NewValue(ty, x), diags
		case []interface{}, map[string]interface{}:
			// Recursive schema levels are generated as JSON strings; encode the API's array or object back to JSON.
			b, err := json.Marshal(x)
			if err != nil {
				diags.AddError("encode JSON string", err.Error())
				return tftypes.NewValue(ty, nil), diags
			}
			return tftypes.NewValue(ty, string(b)), diags
		}
		return tftypes.NewValue(ty, nil), diags
	case ty.Is(tftypes.Bool):
		if b, ok := m.(bool); ok {
			return tftypes.NewValue(ty, b), diags
		}
		return tftypes.NewValue(ty, nil), diags
	case ty.Is(tftypes.Number):
		switch n := m.(type) {
		case float64:
			return tftypes.NewValue(ty, big.NewFloat(n)), diags
		case int64:
			return tftypes.NewValue(ty, big.NewFloat(float64(n))), diags
		case int:
			return tftypes.NewValue(ty, big.NewFloat(float64(n))), diags
		case json.Number:
			f, err := n.Float64()
			if err != nil {
				diags.AddError("decode json.Number", err.Error())
				return tftypes.NewValue(ty, nil), diags
			}
			return tftypes.NewValue(ty, big.NewFloat(f)), diags
		}
		return tftypes.NewValue(ty, nil), diags
	}

	if lt, ok := ty.(tftypes.List); ok {
		arr, ok := m.([]interface{})
		if !ok {
			return tftypes.NewValue(ty, nil), diags
		}
		elems := make([]tftypes.Value, 0, len(arr))
		for _, item := range arr {
			v, d := mapToTftypesValue(ctx, item, lt.ElementType)
			diags.Append(d...)
			elems = append(elems, v)
		}
		return tftypes.NewValue(ty, elems), diags
	}
	if lt, ok := ty.(tftypes.Set); ok {
		arr, ok := m.([]interface{})
		if !ok {
			return tftypes.NewValue(ty, nil), diags
		}
		elems := make([]tftypes.Value, 0, len(arr))
		for _, item := range arr {
			v, d := mapToTftypesValue(ctx, item, lt.ElementType)
			diags.Append(d...)
			elems = append(elems, v)
		}
		return tftypes.NewValue(ty, elems), diags
	}
	if mt, ok := ty.(tftypes.Map); ok {
		obj, ok := m.(map[string]interface{})
		if !ok {
			return tftypes.NewValue(ty, nil), diags
		}
		elems := make(map[string]tftypes.Value, len(obj))
		for k, item := range obj {
			v, d := mapToTftypesValue(ctx, item, mt.ElementType)
			diags.Append(d...)
			elems[k] = v
		}
		return tftypes.NewValue(ty, elems), diags
	}
	if ot, ok := ty.(tftypes.Object); ok {
		obj, _ := m.(map[string]interface{})
		attrs := make(map[string]tftypes.Value, len(ot.AttributeTypes))
		for attrName, attrType := range ot.AttributeTypes {
			var value interface{}
			if obj != nil {
				// Try camelCase key first; "id" maps to "id"
				if attrName == "id" {
					value = obj["id"]
					if value == nil {
						value = obj["liveTableId"]
					}
				} else {
					var present bool
					value, present = obj[snakeToCamel(attrName)]
					_, hasName := ot.AttributeTypes["name"]
					_, hasType := ot.AttributeTypes["type"]
					if !present && hasName && hasType {
						switch attrName {
						case "name":
							value = obj["trinoColumnName"]
						case "type":
							value = obj["trinoType"]
						}
					}
				}
			}
			v, d := mapToTftypesValue(ctx, value, attrType)
			diags.Append(d...)
			attrs[attrName] = v
		}
		return tftypes.NewValue(ty, attrs), diags
	}
	if tt, ok := ty.(tftypes.Tuple); ok {
		arr, _ := m.([]interface{})
		elems := make([]tftypes.Value, 0, len(tt.ElementTypes))
		for i, et := range tt.ElementTypes {
			var item interface{}
			if i < len(arr) {
				item = arr[i]
			}
			v, d := mapToTftypesValue(ctx, item, et)
			diags.Append(d...)
			elems = append(elems, v)
		}
		return tftypes.NewValue(ty, elems), diags
	}
	return tftypes.NewValue(ty, nil), diags
}

func snakeToCamel(s string) string {
	parts := strings.Split(s, "_")
	if len(parts) == 1 {
		return s
	}
	var b strings.Builder
	b.WriteString(parts[0])
	for _, p := range parts[1:] {
		if p == "" {
			continue
		}
		rs := []rune(p)
		rs[0] = unicode.ToUpper(rs[0])
		b.WriteString(string(rs))
	}
	return b.String()
}
