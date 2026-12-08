// Copyright (c) Starburst Data, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"os"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/id"
)

// testSuffixEnvVar lets CI pin the suffix to a value it knows (run ID plus attempt),
// so a cancelled run can find and delete the resources it left behind.
const testSuffixEnvVar = "GALAXY_TEST_SUFFIX"

// testSuffix is a package-level suffix shared across all acceptance tests.
// By default it is timestamp-based (YYYYMMDDHHMMSS) and unique per test run. It is
// unique per resource type because each test uses a different name prefix
// (e.g. "role-", "tag-", "s3cat-").
var testSuffix = newTestSuffix()

func newTestSuffix() string {
	if v := os.Getenv(testSuffixEnvVar); v != "" {
		return v
	}
	return id.UniqueId()[10:24]
}
