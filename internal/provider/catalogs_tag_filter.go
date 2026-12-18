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
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// catalogsTagFilterValues reads the optional `tag` list attribute from a catalogs-list config
// value and returns its entries. Null and unknown list values yield nil. An empty or null entry
// is reported as an error rather than dropped, because dropping it would silently widen the
// filter to catalogs the user did not ask for.
func catalogsTagFilterValues(ctx context.Context, tagList types.List) ([]string, diag.Diagnostics) {
	var diags diag.Diagnostics
	if tagList.IsNull() || tagList.IsUnknown() {
		return nil, diags
	}
	elements := tagList.Elements()
	if len(elements) == 0 {
		return nil, diags
	}
	tags := make([]string, 0, len(elements))
	for i, elem := range elements {
		strVal, ok := elem.(types.String)
		if !ok || strVal.IsNull() || strVal.ValueString() == "" {
			diags.AddAttributeError(
				path.Root("tag").AtListIndex(i),
				"Invalid tag filter",
				"Tag filter values must be non-empty tag names.",
			)
			continue
		}
		if strVal.IsUnknown() {
			continue
		}
		tags = append(tags, strVal.ValueString())
	}
	return tags, diags
}

// appendCatalogsTagQuery appends `tag=` query parameters to the given path for every provided
// tag value. The path may already contain a query string (e.g. `?catalogType=SNOWFLAKE`).
func appendCatalogsTagQuery(path string, tags []string) string {
	if len(tags) == 0 {
		return path
	}
	var b strings.Builder
	b.WriteString(path)
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	for i, tag := range tags {
		if i == 0 {
			b.WriteString(separator)
		} else {
			b.WriteString("&")
		}
		b.WriteString("tag=")
		b.WriteString(url.QueryEscape(tag))
	}
	return b.String()
}

// catalogsTagStateList returns the terraform `types.List` value to persist for the `tag`
// attribute. When the user supplied tags, the same list is echoed back so the Optional+Computed
// contract is satisfied; otherwise an empty list is returned.
func catalogsTagStateList(tags []string) types.List {
	elements := make([]attr.Value, 0, len(tags))
	for _, tag := range tags {
		elements = append(elements, types.StringValue(tag))
	}
	listValue, _ := types.ListValue(types.StringType, elements)
	return listValue
}
