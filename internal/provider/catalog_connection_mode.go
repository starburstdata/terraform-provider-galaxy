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

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
)

// replaceOnConnectionModeSwitch forces replacement when an attribute of an exactly-one-of pair
// (endpoint or private_link_id) moves between set and unset. Galaxy applies catalog updates as a
// patch onto the stored catalog, so an omitted attribute keeps its old value and the patched
// catalog would end up with both set and be rejected.
func replaceOnConnectionModeSwitch() planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = req.StateValue.IsNull() != req.PlanValue.IsNull()
		},
		"Switching between endpoint and private_link_id requires replacing the catalog.",
		"Switching between `endpoint` and `private_link_id` requires replacing the catalog.",
	)
}
