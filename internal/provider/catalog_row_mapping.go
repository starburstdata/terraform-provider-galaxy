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
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// setOptionalString maps a string field from an API row, or null when the row does not carry it.
func setOptionalString(attributes map[string]attr.Value, row map[string]interface{}, attribute, key string) {
	if v, ok := row[key].(string); ok {
		attributes[attribute] = types.StringValue(v)
		return
	}
	attributes[attribute] = types.StringNull()
}

// setOptionalBool maps a bool field from an API row, or null when the row does not carry it.
func setOptionalBool(attributes map[string]attr.Value, row map[string]interface{}, attribute, key string) {
	if v, ok := row[key].(bool); ok {
		attributes[attribute] = types.BoolValue(v)
		return
	}
	attributes[attribute] = types.BoolNull()
}

// fillUnreturnedAttributes sets every schema attribute the mapper did not set to a typed null, so
// a row is never discarded for a missing attribute. The attributes in writeOnly are credentials
// the API never returns and are nulled silently; any other unmapped attribute is a mapping gap and
// is logged so it is not hidden.
func fillUnreturnedAttributes(ctx context.Context, source string, attributeTypes map[string]attr.Type, attributes map[string]attr.Value, writeOnly ...string) {
	for name, attrType := range attributeTypes {
		if _, ok := attributes[name]; ok {
			continue
		}
		if !slices.Contains(writeOnly, name) {
			tflog.Warn(ctx, fmt.Sprintf("%s: attribute %q is not mapped from the API response and is set to null", source, name))
		}
		value, err := attrType.ValueFromTerraform(ctx, tftypes.NewValue(attrType.TerraformType(ctx), nil))
		if err != nil {
			tflog.Error(ctx, fmt.Sprintf("%s: could not build a null value for attribute %q: %v", source, name, err))
			continue
		}
		attributes[name] = value
	}
}
