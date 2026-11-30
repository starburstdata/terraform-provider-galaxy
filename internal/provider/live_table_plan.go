// Copyright (c) Starburst Data, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func liveTableTypePropertiesRequiresReplace() planmodifier.Object {
	return objectplanmodifier.RequiresReplaceIf(
		func(ctx context.Context, req planmodifier.ObjectRequest, resp *objectplanmodifier.RequiresReplaceIfFuncResponse) {
			raw, err := liveTablePlanWithPriorComputed(ctx, req.Config, req.Plan, req.State)
			if err != nil {
				resp.Diagnostics.AddError("Error comparing live table plan", err.Error())
				return
			}
			value, _, err := tftypes.WalkAttributePath(raw, tftypes.NewAttributePath().WithAttributeName("type_properties"))
			if err != nil {
				resp.Diagnostics.AddError("Error comparing live table plan", err.Error())
				return
			}
			prior, err := req.StateValue.ToTerraformValue(ctx)
			if err != nil {
				resp.Diagnostics.AddError("Error comparing live table state", err.Error())
				return
			}
			planned := value.(tftypes.Value)
			if liveTableComparableValue(planned, prior, "type_properties").Equal(prior) {
				return
			}
			if liveTableSchemaUpdateOnly(raw, req.State.Raw) {
				p := tftypes.NewAttributePath().WithAttributeName("type_properties").WithAttributeName("user_defined_schema")
				effective, _, err := tftypes.WalkAttributePath(req.Plan.Raw, p)
				if err != nil {
					resp.Diagnostics.AddError("Error comparing live table plan", err.Error())
					return
				}
				state, _, err := tftypes.WalkAttributePath(req.State.Raw, p)
				if err != nil {
					resp.Diagnostics.AddError("Error comparing live table state", err.Error())
					return
				}
				config, _, err := tftypes.WalkAttributePath(req.Config.Raw, p)
				if err != nil {
					resp.Diagnostics.AddError("Error comparing live table configuration", err.Error())
					return
				}
				if err := checkReorderedJSONChildren(ctx, effective.(tftypes.Value), config.(tftypes.Value), state.(tftypes.Value)); err != nil {
					resp.Diagnostics.AddError("Cannot update live-table schema", err.Error())
					return
				}
				desired, err := jsonSchemaPlanColumns(effective.(tftypes.Value))
				if err != nil {
					resp.Diagnostics.AddError("Cannot update live-table schema", err.Error())
					return
				}
				old, err := jsonSchemaPlanColumns(state.(tftypes.Value))
				if err != nil {
					resp.Diagnostics.AddError("Cannot update live-table schema", err.Error())
					return
				}
				if err := validateJSONSchemaRenames(desired, old); err != nil {
					resp.Diagnostics.AddError("Cannot update live-table schema", err.Error())
				}
				return
			}
			configured, _, err := tftypes.WalkAttributePath(req.Config.Raw, tftypes.NewAttributePath().WithAttributeName("type_properties"))
			if err != nil {
				resp.Diagnostics.AddError("Error comparing live table configuration", err.Error())
				return
			}
			if !configured.(tftypes.Value).IsFullyKnown() {
				resp.Diagnostics.AddError(
					"Cannot determine live-table replacement",
					"Live-table configuration contains unknown values. Resolve those values before planning a change that may replace the table.",
				)
				return
			}
			resp.RequiresReplace = true
		},
		"JSON transform schemas update in place; other substantive changes require replacement.",
		"JSON transform schemas update in place; other substantive changes require replacement.",
	)
}

func checkReorderedJSONChildren(ctx context.Context, plan, config, state tftypes.Value) error {
	type indexedColumn struct {
		index int
		attrs map[string]tftypes.Value
	}
	columns := func(value tftypes.Value) map[string]indexedColumn {
		result := make(map[string]indexedColumn)
		if !value.IsKnown() || value.IsNull() {
			return result
		}
		var items []tftypes.Value
		if value.As(&items) != nil {
			return result
		}
		for index, item := range items {
			if !item.IsKnown() || item.IsNull() {
				continue
			}
			var attrs map[string]tftypes.Value
			var name string
			if item.As(&attrs) == nil && attrs["trino_column_name"].As(&name) == nil && name != "" {
				result[name] = indexedColumn{index, attrs}
			}
		}
		return result
	}
	configured, prior := columns(config), columns(state)
	for name, column := range columns(plan) {
		cfg, configOK := configured[name]
		old, oldOK := prior[name]
		if !configOK || !oldOK || old.index == column.index {
			continue
		}
		for field, parameter := range map[string]string{"trino_type": "type_parameters", "field_parser_config": "parse_parameters"} {
			attribute := func(attrs map[string]tftypes.Value) (tftypes.Value, bool) {
				value, present := attrs[field]
				if !present || !value.IsKnown() || value.IsNull() {
					return tftypes.Value{}, false
				}
				var object map[string]tftypes.Value
				if value.As(&object) != nil {
					return tftypes.Value{}, false
				}
				result, present := object[parameter]
				return result, present
			}
			plannedValue, plannedOK := attribute(column.attrs)
			priorValue, priorOK := attribute(old.attrs)
			if plannedOK && priorOK &&
				plannedValue.IsFullyKnown() && priorValue.IsFullyKnown() && !plannedValue.Equal(priorValue) {
				return fmt.Errorf("planned %s for reordered column %q does not match its prior state; apply the reorder separately from parameter changes", parameter, name)
			}
		}
		if !cfg.attrs["nested_columns"].IsNull() {
			continue
		}
		children, oldChildren := column.attrs["nested_columns"], old.attrs["nested_columns"]
		if !children.IsFullyKnown() || !oldChildren.IsFullyKnown() {
			continue
		}
		current, d := tftypesValueToMapPrior(ctx, children)
		if d.HasError() {
			return fmt.Errorf("cannot compare planned nested columns for %q", name)
		}
		previous, d := tftypesValueToMapPrior(ctx, oldChildren)
		if d.HasError() {
			return fmt.Errorf("cannot compare prior nested columns for %q", name)
		}
		normalize := func(value interface{}) interface{} {
			if items, ok := value.([]interface{}); ok && len(items) == 0 {
				return nil
			}
			return canonicalNestedColumns(value)
		}
		if !reflect.DeepEqual(normalize(current), normalize(previous)) {
			return fmt.Errorf("planned nested columns for reordered column %q do not match its prior state; configure the children explicitly or apply the reorder separately", name)
		}
	}
	return nil
}

type unknownJSONSchemaList struct{}

func jsonSchemaPlanColumns(value tftypes.Value) ([]interface{}, error) {
	if !value.IsKnown() {
		return []interface{}{unknownJSONSchemaList{}}, nil
	}
	if value.IsNull() {
		return nil, nil
	}
	if value.Type().Is(tftypes.String) {
		columns, d := decodeNestedColumnsJSONMode(value, true)
		if d.HasError() {
			return nil, fmt.Errorf("%s", d.Errors()[0].Detail())
		}
		if columns == nil {
			return nil, nil
		}
		return columns.([]interface{}), nil
	}
	var items []tftypes.Value
	if err := value.As(&items); err != nil {
		return nil, err
	}
	columns := make([]interface{}, 0, len(items))
	for _, item := range items {
		if !item.IsKnown() {
			columns = append(columns, item)
			continue
		}
		var attributes map[string]tftypes.Value
		if item.IsNull() || item.As(&attributes) != nil {
			return nil, fmt.Errorf("planned schema contains an invalid column")
		}
		name := attributes["trino_column_name"]
		if !name.IsKnown() {
			columns = append(columns, name)
			continue
		}
		var columnName string
		if name.IsNull() || name.As(&columnName) != nil || columnName == "" {
			return nil, fmt.Errorf("planned schema contains an invalid column name")
		}
		children, err := jsonSchemaPlanColumns(attributes["nested_columns"])
		if err != nil {
			return nil, err
		}
		columns = append(columns, map[string]interface{}{"trinoColumnName": columnName, "nestedColumns": children})
	}
	return columns, nil
}

func liveTablePlanWithPriorComputed(ctx context.Context, config tfsdk.Config, plan tfsdk.Plan, state tfsdk.State) (tftypes.Value, error) {
	return tftypes.Transform(plan.Raw, func(p *tftypes.AttributePath, value tftypes.Value) (tftypes.Value, error) {
		if value.IsKnown() {
			return value, nil
		}
		a, err := plan.Schema.AttributeAtTerraformPath(ctx, p)
		if err != nil || !a.IsComputed() {
			return value, nil
		}
		configured, _, err := tftypes.WalkAttributePath(config.Raw, p)
		if err != nil || !configured.(tftypes.Value).IsNull() {
			return value, nil
		}
		prior, _, err := tftypes.WalkAttributePath(state.Raw, p)
		if err != nil {
			return value, nil
		}
		return prior.(tftypes.Value), nil
	})
}

func liveTableSchemaUpdateOnly(plan, state tftypes.Value) bool {
	if plan.IsNull() || state.IsNull() {
		return false
	}
	var planned, prior map[string]tftypes.Value
	if plan.As(&planned) != nil || state.As(&prior) != nil {
		return false
	}
	var properties, oldProperties map[string]tftypes.Value
	if planned["type_properties"].As(&properties) != nil || prior["type_properties"].As(&oldProperties) != nil {
		return false
	}
	var key, oldKey string
	if properties["type_key"].As(&key) != nil || oldProperties["type_key"].As(&oldKey) != nil ||
		key != "newIngestJsonTransformProperties" || key != oldKey {
		return false
	}
	comparableProperties := make(map[string]tftypes.Value, len(properties))
	for name, value := range properties {
		comparableProperties[name] = value
	}
	for _, name := range []string{"user_defined_schema", "sort_column_name"} {
		comparableProperties[name] = oldProperties[name]
	}
	comparablePlan := make(map[string]tftypes.Value, len(planned))
	for name, value := range planned {
		comparablePlan[name] = value
	}
	comparablePlan["type_properties"] = tftypes.NewValue(planned["type_properties"].Type(), comparableProperties)
	comparable := tftypes.NewValue(plan.Type(), comparablePlan)
	return liveTableComparableValue(comparable, state, "").Equal(state)
}

func (r *liveTableResource) updateLiveTable(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	raw, err := liveTablePlanWithPriorComputed(ctx, req.Config, req.Plan, req.State)
	if err != nil {
		resp.Diagnostics.AddError("Error comparing live table plan", err.Error())
		return
	}
	if liveTableComparableValue(raw, req.State.Raw, "").Equal(req.State.Raw) {
		resp.State = tfsdk.State{Schema: req.Plan.Schema, Raw: raw}
		return
	}
	if !liveTableSchemaUpdateOnly(raw, req.State.Raw) {
		resp.Diagnostics.AddError("Update not supported", "galaxy_live_table resources cannot be updated. Delete and recreate the resource.")
		return
	}
	if !req.Config.Raw.IsFullyKnown() {
		resp.Diagnostics.AddError("Unknown live-table schema", "Resolve all configured schema values before applying a live-table update.")
		return
	}
	r.updateJSONSchema(ctx, req, raw, resp)
}
