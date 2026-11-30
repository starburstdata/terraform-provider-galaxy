// Copyright (c) Starburst Data, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const liveTableSchemaIDsKey = "live_table_schema_ids"

func (r *liveTableResource) updateJSONSchema(ctx context.Context, req resource.UpdateRequest, planned tftypes.Value, resp *resource.UpdateResponse) {
	planValue, d := tftypesValueToMapPrior(ctx, req.Plan.Raw)
	resp.Diagnostics.Append(d...)
	configValue, d := tftypesValueToMap(ctx, req.Config.Raw)
	resp.Diagnostics.Append(d...)
	priorValue, d := tftypesValueToMapPrior(ctx, req.State.Raw)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan, config, prior := planValue.(map[string]interface{}), configValue.(map[string]interface{}), priorValue.(map[string]interface{})
	properties, _ := plan["typeProperties"].(map[string]interface{})
	configProperties, _ := config["typeProperties"].(map[string]interface{})
	priorProperties, _ := prior["typeProperties"].(map[string]interface{})
	columns, _ := properties["userDefinedSchema"].([]interface{})
	configColumns, _ := configProperties["userDefinedSchema"].([]interface{})
	priorColumns, _ := priorProperties["userDefinedSchema"].([]interface{})
	removeUnconfiguredJSONDefaults(columns, configColumns, priorColumns, 0)
	id, _ := prior["liveTableId"].(string)
	current, err := r.client.GetLiveTable(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Error reading live table before schema update", err.Error())
		return
	}
	observedIDs, d := req.Private.GetKey(ctx, liveTableSchemaIDsKey)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := checkObservedSchemaIDs(observedIDs, current); err != nil {
		resp.Diagnostics.AddError("Cannot update live-table schema", err.Error())
		return
	}
	payload, err := liveTableSchemaPayload(id, plan, prior, current)
	if err != nil {
		resp.Diagnostics.AddError("Cannot update live-table schema", err.Error())
		return
	}
	err = r.client.UpdateLiveTableSchema(ctx, payload)
	if err != nil {
		resp.Diagnostics.AddError("Error updating live-table schema", err.Error())
		return
	}
	refreshed, err := r.client.GetLiveTable(ctx, id)
	if err != nil {
		resp.State = req.State
		resp.Diagnostics.AddError("Live-table schema updated, but refresh failed", "The schema update succeeded. Refresh the table before another change: "+err.Error())
		return
	}
	properties, propertiesOK := refreshed["typeProperties"].(map[string]interface{})
	_, schemaOK := properties["userDefinedSchema"].([]interface{})
	complete := refreshed["liveTableId"] == id && propertiesOK && properties["typeKey"] == "ingestJsonTransformProperties" && schemaOK
	for key := range plan {
		if key != "typeProperties" && key != "id" && refreshed[key] == nil {
			complete = false
		}
	}
	if !complete {
		resp.State = req.State
		resp.Diagnostics.AddError("Live-table schema updated, but refresh failed", "The schema update succeeded, but the refreshed response did not contain the expected table ID and complete configured JSON table data. Refresh the table before another change.")
		return
	}
	err = validateNestedColumnObjects(normalizeAPIColumnChildren(properties["userDefinedSchema"].([]interface{})), true)
	var ids []byte
	if err == nil {
		ids, _, err = observedSchemaIDs(refreshed)
	}
	if err == nil {
		schema := payload["newSchema"].(map[string]interface{})
		err = checkRetainedSchemaIDs(schema["columns"].([]interface{}), properties["userDefinedSchema"].([]interface{}))
		if sort, present := schema["sortColumnName"]; err == nil && present && !reflect.DeepEqual(sort, properties["sortColumnName"]) {
			err = fmt.Errorf("the refreshed sort column differs from the update")
		}
	}
	if err != nil {
		resp.State = req.State
		resp.Diagnostics.AddError("Live-table schema updated, but refresh failed", "The schema update succeeded, but the refreshed column identities could not be validated. Refresh the table before another change: "+err.Error())
		return
	}
	nextState := req.State
	r.writeResponseToState(ctx, refreshed, planned, &nextState, &resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		if err := checkKnownPlannedValues(req.Plan.Raw, nextState.Raw); err != nil {
			resp.State = req.State
			resp.Diagnostics.AddError("Live-table schema updated, but refresh failed", "The schema update succeeded, but the refreshed state differs from the plan. Refresh the table before another change: "+err.Error())
			return
		}
	}
	if !resp.Diagnostics.HasError() && resp.Private != nil {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, liveTableSchemaIDsKey, ids)...)
	}
	if resp.Diagnostics.HasError() {
		resp.State = req.State
		return
	}
	resp.State = nextState
}

func checkKnownPlannedValues(plan, state tftypes.Value) error {
	return tftypes.Walk(plan, func(path *tftypes.AttributePath, value tftypes.Value) (bool, error) {
		if !value.IsKnown() {
			return false, nil
		}
		mapped, _, err := tftypes.WalkAttributePath(state, path)
		if err != nil {
			return false, fmt.Errorf("cannot read %s from refreshed state", path)
		}
		actual := mapped.(tftypes.Value)
		if value.IsFullyKnown() {
			if !value.Equal(actual) {
				return false, fmt.Errorf("planned value at %s differs from refreshed state", path)
			}
			return false, nil
		}
		if actual.IsNull() || !actual.IsKnown() {
			return false, fmt.Errorf("planned value at %s is missing from refreshed state", path)
		}
		switch value.Type().(type) {
		case tftypes.List, tftypes.Tuple:
			var expected, got []tftypes.Value
			if value.As(&expected) != nil || actual.As(&got) != nil || len(expected) != len(got) {
				return false, fmt.Errorf("planned collection at %s differs from refreshed state", path)
			}
		case tftypes.Map:
			var expected, got map[string]tftypes.Value
			if value.As(&expected) != nil || actual.As(&got) != nil || len(expected) != len(got) {
				return false, fmt.Errorf("planned map at %s differs from refreshed state", path)
			}
		}
		return true, nil
	})
}

func checkRetainedSchemaIDs(sent, refreshed []interface{}) error {
	if len(sent) != len(refreshed) {
		return fmt.Errorf("the refreshed schema has different column membership")
	}
	for index, value := range sent {
		column := value.(map[string]interface{})
		current, ok := refreshed[index].(map[string]interface{})
		if !ok || jsonColumnName(current) != jsonColumnName(column) {
			return fmt.Errorf("the refreshed schema has different column names or order")
		}
		if column["typeKey"] == "existingJsonIngestColumn" && !sameJSONColumnID(column["columnId"], current["columnId"]) {
			return fmt.Errorf("the identity of column %q changed during the update", jsonColumnName(column))
		}
		for _, field := range []string{"trinoType", "fieldParserConfig"} {
			if expected, present := column[field]; present && !containsJSONSettings(current[field], expected) {
				return fmt.Errorf("the refreshed %s for column %q differs from the update", field, jsonColumnName(column))
			}
		}
		if err := checkRetainedSchemaIDs(jsonColumnChildren(column), jsonColumnChildren(current)); err != nil {
			return err
		}
	}
	return nil
}

func containsJSONSettings(actual, expected interface{}) bool {
	if expectedMap, ok := expected.(map[string]interface{}); ok {
		actualMap, ok := actual.(map[string]interface{})
		if !ok {
			return false
		}
		for key, value := range expectedMap {
			if !containsJSONSettings(actualMap[key], value) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(actual, expected)
}

func removeUnconfiguredJSONDefaults(planned, configured, prior []interface{}, depth int) {
	configByName := make(map[string]map[string]interface{}, len(configured))
	for _, value := range configured {
		if column, ok := value.(map[string]interface{}); ok {
			configByName[jsonColumnName(column)] = column
		}
	}
	priorByName := make(map[string]map[string]interface{}, len(prior))
	for _, value := range prior {
		if column, ok := value.(map[string]interface{}); ok {
			priorByName[jsonColumnName(column)] = column
		}
	}
	for _, value := range planned {
		column, ok := value.(map[string]interface{})
		if !ok {
			continue
		}
		config := configByName[jsonColumnName(column)]
		if config == nil {
			continue
		}
		old := priorByName[jsonColumnName(column)]
		plannedType, _ := column["trinoType"].(map[string]interface{})
		oldType, _ := old["trinoType"].(map[string]interface{})
		typeChanged := old != nil && plannedType["typeId"] != oldType["typeId"]
		for field, parameters := range map[string]string{"trinoType": "typeParameters", "fieldParserConfig": "parseParameters"} {
			plannedField, _ := column[field].(map[string]interface{})
			configField, _ := config[field].(map[string]interface{})
			if _, present := configField[parameters]; !present && !typeChanged {
				delete(plannedField, parameters)
			}
		}
		if depth == 0 {
			plannedChildren, _ := column["nestedColumns"].([]interface{})
			configChildren, _ := config["nestedColumns"].([]interface{})
			if _, present := config["nestedColumns"]; present {
				removeUnconfiguredJSONDefaults(plannedChildren, configChildren, jsonColumnChildren(old), depth+1)
			}
		}
	}
}

type privateStateWriter interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}

func storeObservedSchemaIDs(ctx context.Context, private privateStateWriter, response map[string]interface{}) diag.Diagnostics {
	ids, _, err := observedSchemaIDs(response)
	if err != nil {
		var d diag.Diagnostics
		d.AddError("Cannot record live-table schema IDs", err.Error())
		return d
	}
	return private.SetKey(ctx, liveTableSchemaIDsKey, ids)
}

func checkObservedSchemaIDs(prior []byte, response map[string]interface{}) error {
	current, deep, err := observedSchemaIDs(response)
	if err != nil {
		return err
	}
	if len(prior) == 0 {
		if deep {
			return fmt.Errorf("the table has deeply nested columns without recorded API identities; refresh state and plan again")
		}
		return nil
	}
	if !bytes.Equal(prior, current) {
		return fmt.Errorf("the table column identities changed since planning; refresh state and plan again")
	}
	return nil
}

func observedSchemaIDs(response map[string]interface{}) ([]byte, bool, error) {
	properties, _ := response["typeProperties"].(map[string]interface{})
	if properties["typeKey"] != "ingestJsonTransformProperties" {
		return nil, false, nil
	}
	columns, ok := properties["userDefinedSchema"].([]interface{})
	if !ok {
		return nil, false, fmt.Errorf("the API response has no JSON table schema")
	}
	var project func([]interface{}, int) ([]interface{}, bool, error)
	project = func(columns []interface{}, depth int) ([]interface{}, bool, error) {
		ids := make([]interface{}, 0, len(columns))
		deep := false
		for _, value := range columns {
			column, ok := value.(map[string]interface{})
			if !ok || column["columnId"] == nil {
				return nil, false, fmt.Errorf("the API response has a JSON column without an ID")
			}
			children, hasDeep, err := project(jsonColumnChildren(column), depth+1)
			if err != nil {
				return nil, false, err
			}
			ids = append(ids, map[string]interface{}{"id": column["columnId"], "children": children})
			deep = deep || depth >= 2 || hasDeep
		}
		return ids, deep, nil
	}
	ids, deep, err := project(columns, 0)
	if err != nil {
		return nil, false, err
	}
	data, err := json.Marshal(ids)
	return data, deep, err
}

func liveTableSchemaPayload(id string, plan, prior, current map[string]interface{}) (map[string]interface{}, error) {
	token, ok := current["syncToken"].(string)
	if !ok || token == "" {
		return nil, fmt.Errorf("the API response has no syncToken; refresh the table before retrying")
	}
	properties, _ := plan["typeProperties"].(map[string]interface{})
	oldProperties, _ := prior["typeProperties"].(map[string]interface{})
	currentProperties, _ := current["typeProperties"].(map[string]interface{})
	if currentProperties["typeKey"] != "ingestJsonTransformProperties" {
		return nil, fmt.Errorf("the live table is not a JSON transform")
	}
	old, oldOK := oldProperties["userDefinedSchema"].([]interface{})
	actual, actualOK := currentProperties["userDefinedSchema"].([]interface{})
	if !oldOK || !actualOK || !reflect.DeepEqual(canonicalNestedColumns(old), canonicalNestedColumns(actual)) ||
		!sameJSONColumnIDs(old, actual, 0) || !reflect.DeepEqual(oldProperties["sortColumnName"], currentProperties["sortColumnName"]) {
		return nil, fmt.Errorf("the table schema changed since planning; refresh state and plan again")
	}
	actual = normalizeAPIColumnChildren(actual)
	desired, ok := properties["userDefinedSchema"].([]interface{})
	if !ok {
		if properties["userDefinedSchema"] != nil {
			return nil, fmt.Errorf("user_defined_schema must be a known list of JSON columns")
		}
		desired = actual
	}
	columns, err := jsonSchemaColumns(desired, actual, 0)
	if err != nil {
		return nil, err
	}
	schema := map[string]interface{}{"typeKey": "newJsonSchema", "columns": columns}
	if sort, ok := properties["sortColumnName"].(string); ok {
		if sort == "" {
			return nil, fmt.Errorf("sort_column_name must not be empty")
		}
		schema["sortColumnName"] = sort
	} else if sort, ok := currentProperties["sortColumnName"].(string); ok {
		schema["sortColumnName"] = sort
	}
	return map[string]interface{}{
		"syncToken": token, "transformLiveTableSchemaUpdateId": id, "newSchema": schema,
	}, nil
}

func normalizeAPIColumnChildren(columns []interface{}) []interface{} {
	result := make([]interface{}, 0, len(columns))
	for _, value := range columns {
		column, ok := value.(map[string]interface{})
		if !ok {
			result = append(result, value)
			continue
		}
		copy := make(map[string]interface{}, len(column))
		for key, item := range column {
			copy[key] = item
		}
		if children, present := copy["nestedColumns"]; present {
			if children == nil {
				delete(copy, "nestedColumns")
			} else if nested, ok := children.([]interface{}); ok {
				copy["nestedColumns"] = normalizeAPIColumnChildren(nested)
			}
		}
		result = append(result, copy)
	}
	return result
}

func jsonColumnName(column map[string]interface{}) string {
	name, _ := column["trinoColumnName"].(string)
	if name == "" {
		name, _ = column["name"].(string)
	}
	return name
}

func jsonColumnChildren(column map[string]interface{}) []interface{} {
	children, _ := column["nestedColumns"].([]interface{})
	return children
}

func sameJSONColumnIDs(prior, current []interface{}, depth int) bool {
	if len(prior) != len(current) {
		return false
	}
	// Deeper IDs are inside configured JSON text, not authoritative computed state attributes.
	if depth >= 2 {
		return true
	}
	for i, value := range prior {
		old, oldOK := value.(map[string]interface{})
		actual, actualOK := current[i].(map[string]interface{})
		if !oldOK || !actualOK || (old["columnId"] != nil && !sameJSONColumnID(old["columnId"], actual["columnId"])) ||
			!sameJSONColumnIDs(jsonColumnChildren(old), jsonColumnChildren(actual), depth+1) {
			return false
		}
	}
	return true
}

func sameJSONColumnID(prior, current interface{}) bool {
	id, ok := prior.(int64)
	if !ok {
		return reflect.DeepEqual(prior, current)
	}
	actual, ok := current.(float64)
	return ok && strconv.FormatInt(id, 10) == strconv.FormatFloat(actual, 'f', -1, 64)
}

func jsonSchemaExistingColumns(desired, prior []interface{}) (map[string]map[string]interface{}, error) {
	existing := make(map[string]map[string]interface{}, len(prior))
	for _, value := range prior {
		column, ok := value.(map[string]interface{})
		if !ok || jsonColumnName(column) == "" || existing[jsonColumnName(column)] != nil {
			return nil, fmt.Errorf("existing schema has invalid or duplicate column names")
		}
		existing[jsonColumnName(column)] = column
	}
	names := make(map[string]bool, len(desired))
	added := false
	for _, value := range desired {
		column, ok := value.(map[string]interface{})
		if !ok || jsonColumnName(column) == "" || names[jsonColumnName(column)] {
			return nil, fmt.Errorf("planned schema has invalid or duplicate column names")
		}
		name := jsonColumnName(column)
		names[name] = true
		added = added || existing[name] == nil
	}
	for name := range existing {
		if added && !names[name] {
			return nil, fmt.Errorf("adding and removing columns together makes rename identity ambiguous; apply additions and removals separately")
		}
	}
	return existing, nil
}

func validateJSONSchemaRenames(desired, prior []interface{}) error {
	known := make([]interface{}, 0, len(desired))
	unresolved := 0
	for _, column := range desired {
		if _, unknownList := column.(unknownJSONSchemaList); unknownList {
			return nil
		}
		if _, unknownColumn := column.(tftypes.Value); unknownColumn {
			unresolved++
		} else {
			known = append(known, column)
		}
	}
	// Unknown identities defer only this sibling list, not known descendants.
	check := desired
	if len(known) != len(desired) {
		if _, err := jsonSchemaExistingColumns(known, nil); err != nil {
			return err
		}
		check = nil
	}
	existing, err := jsonSchemaExistingColumns(check, prior)
	if err != nil {
		return err
	}
	if unresolved > 0 {
		missing := len(existing)
		added := false
		for _, value := range known {
			if existing[jsonColumnName(value.(map[string]interface{}))] != nil {
				missing--
			} else {
				added = true
			}
		}
		if added && missing > unresolved {
			return fmt.Errorf("adding and removing columns together makes rename identity ambiguous; apply additions and removals separately")
		}
	}
	for _, value := range desired {
		column, known := value.(map[string]interface{})
		if !known {
			continue
		}
		if old := existing[jsonColumnName(column)]; old != nil {
			if err := validateJSONSchemaRenames(jsonColumnChildren(column), jsonColumnChildren(old)); err != nil {
				return err
			}
		}
	}
	return nil
}

func jsonSchemaColumns(desired, prior []interface{}, depth int) ([]interface{}, error) {
	existing, err := jsonSchemaExistingColumns(desired, prior)
	if err != nil {
		return nil, err
	}
	result := make([]interface{}, 0, len(desired))
	for _, value := range desired {
		column := value.(map[string]interface{})
		updated, err := jsonSchemaColumn(column, existing[jsonColumnName(column)], true, depth)
		if err != nil {
			return nil, err
		}
		result = append(result, updated)
	}
	return result, nil
}

func jsonSchemaColumn(desired, prior map[string]interface{}, tagged bool, depth int) (map[string]interface{}, error) {
	if children, present := desired["nestedColumns"]; present {
		if _, ok := children.([]interface{}); !ok {
			return nil, fmt.Errorf("nested columns for %q must be an array", jsonColumnName(desired))
		}
	}
	columnType := desired["trinoType"]
	if columnType == nil {
		columnType = desired["type"]
	}
	if columnType == nil || desired["fieldParserConfig"] == nil {
		return nil, fmt.Errorf("JSON column %q requires a type and field parser configuration", jsonColumnName(desired))
	}
	result := map[string]interface{}{
		"trinoColumnName": jsonColumnName(desired), "trinoType": columnType, "fieldParserConfig": desired["fieldParserConfig"],
	}
	sameType := false
	if prior != nil {
		plannedType, typeOK := columnType.(map[string]interface{})
		currentType, currentTypeOK := prior["trinoType"].(map[string]interface{})
		sameType = typeOK && currentTypeOK && plannedType["typeId"] == currentType["typeId"]
		if sameType && depth < 2 {
			result["trinoType"] = jsonColumnParameters(plannedType, currentType, "typeParameters")
			plannedParser, parserOK := desired["fieldParserConfig"].(map[string]interface{})
			currentParser, currentParserOK := prior["fieldParserConfig"].(map[string]interface{})
			if parserOK && currentParserOK {
				result["fieldParserConfig"] = jsonColumnParameters(plannedParser, currentParser, "parseParameters")
			}
		}
	}
	children := make([]interface{}, 0)
	if prior != nil {
		if prior["columnId"] == nil {
			return nil, fmt.Errorf("existing column %q has no columnId; refresh before updating", jsonColumnName(prior))
		}
		result["typeKey"] = "existingJsonIngestColumn"
		result["columnId"] = prior["columnId"]
		desiredChildren := jsonColumnChildren(desired)
		if _, configured := desired["nestedColumns"]; !configured && sameType && depth < 2 {
			desiredChildren = jsonColumnChildren(prior)
		}
		var err error
		children, err = jsonSchemaColumns(desiredChildren, jsonColumnChildren(prior), depth+1)
		if err != nil {
			return nil, err
		}
	} else {
		if tagged {
			result["typeKey"] = "newJsonIngestColumnInSchemaUpdate"
		}
		for _, value := range jsonColumnChildren(desired) {
			child, ok := value.(map[string]interface{})
			if !ok || jsonColumnName(child) == "" {
				return nil, fmt.Errorf("new nested JSON column is invalid")
			}
			updated, err := jsonSchemaColumn(child, nil, false, depth+1)
			if err != nil {
				return nil, err
			}
			children = append(children, updated)
		}
	}
	result["nestedColumns"] = children
	return result, nil
}

func jsonColumnParameters(config, current map[string]interface{}, name string) map[string]interface{} {
	result := make(map[string]interface{}, len(config)+1)
	for key, value := range config {
		result[key] = value
	}
	if _, configured := config[name]; !configured && current[name] != nil {
		result[name] = current[name]
	}
	return result
}
