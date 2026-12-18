// Copyright (c) Starburst Data, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/starburstdata/terraform-provider-galaxy/internal/provider/resource_mongodb_catalog"
)

// TestMongodbCatalogModelToUpdateRequestOmitsEmptyPassword — ENG-9975 regression test.
func TestMongodbCatalogModelToUpdateRequestOmitsEmptyPassword(t *testing.T) {
	cases := []struct {
		name  string
		input types.String
	}{
		{"null password", types.StringNull()},
		{"unknown password", types.StringUnknown()},
		{"empty-string password", types.StringValue("")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &mongodb_catalogResource{}
			model := &MongodbCatalogModelExtended{
				MongodbCatalogModel: resource_mongodb_catalog.MongodbCatalogModel{
					Name:           types.StringValue("test"),
					ReadOnly:       types.BoolValue(false),
					Username:       types.StringValue("u"),
					Password:       tc.input,
					ConnectionType: types.StringValue("direct"),
				},
				Host: types.StringValue("h:27017"),
			}
			var diags diag.Diagnostics
			request := r.modelToUpdateRequest(context.Background(), model, &diags)
			if diags.HasError() {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			if _, ok := request["password"]; ok {
				t.Errorf("expected password to be omitted from update request, got: %v", request["password"])
			}
		})
	}
}

func TestAccResourceMongoDBCatalog_Basic(t *testing.T) {
	suffix := testSuffix
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// Create and Read testing
			{
				Config: testAccMongoDBCatalogConfigBasic(suffix),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(
						"galaxy_mongodb_catalog.test",
						tfjsonpath.New("name"),
						knownvalue.StringExact(fmt.Sprintf("mongocat%s", suffix)),
					),
					statecheck.ExpectKnownValue(
						"galaxy_mongodb_catalog.test",
						tfjsonpath.New("catalog_id"),
						knownvalue.NotNull(),
					),
					statecheck.ExpectKnownValue(
						"galaxy_mongodb_catalog.test",
						tfjsonpath.New("connection_type"),
						knownvalue.StringExact("direct"),
					),
					statecheck.ExpectKnownValue(
						"galaxy_mongodb_catalog.test",
						tfjsonpath.New("read_only"),
						knownvalue.Bool(false),
					),
				},
			},
			// Import testing
			{
				ResourceName:                         "galaxy_mongodb_catalog.test",
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateIdFunc:                    importStateIdFunc("galaxy_mongodb_catalog.test", "catalog_id"),
				ImportStateVerifyIdentifierAttribute: "catalog_id",
				ImportStateVerifyIgnore: []string{
					"validate", // request-only parameter, not returned by API
				},
			},
			// Update and Read testing
			{
				Config: testAccMongoDBCatalogConfigUpdated(suffix),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(
						"galaxy_mongodb_catalog.test",
						tfjsonpath.New("description"),
						knownvalue.StringExact("Updated MongoDB catalog for acceptance testing"),
					),
				},
			},
		},
	})
}

// testAccMongoDBCatalogConfigBasic returns a basic MongoDB catalog configuration
func testAccMongoDBCatalogConfigBasic(suffix string) string {
	return fmt.Sprintf(`
resource "galaxy_mongodb_catalog" "test" {
  name            = "mongocat%[1]s"
  hosts           = "184.72.111.164:57017"
  username        = "galaxy-test"
  password        = "9bfn9v39chkmysgq"
  read_only       = false
  connection_type = "direct"
  regions         = []
  description     = "MongoDB catalog for acceptance testing"
}
`, suffix)
}

// testAccMongoDBCatalogConfigUpdated returns an updated MongoDB catalog configuration
func testAccMongoDBCatalogConfigUpdated(suffix string) string {
	return fmt.Sprintf(`
resource "galaxy_mongodb_catalog" "test" {
  name            = "mongocat%[1]s"
  hosts           = "184.72.111.164:57017"
  username        = "galaxy-test"
  password        = "9bfn9v39chkmysgq"
  read_only       = false
  connection_type = "direct"
  regions         = []
  description     = "Updated MongoDB catalog for acceptance testing"
}
`, suffix)
}

// TestAccResourceMongoDBCatalog_MinimalConfig tests creating a MongoDB catalog with only required fields
func TestAccResourceMongoDBCatalog_MinimalConfig(t *testing.T) {
	suffix := testSuffix
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccMongoDBCatalogConfigMinimal(suffix),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue(
						"galaxy_mongodb_catalog.test",
						tfjsonpath.New("name"),
						knownvalue.StringExact(fmt.Sprintf("mongomin%s", suffix)),
					),
					statecheck.ExpectKnownValue(
						"galaxy_mongodb_catalog.test",
						tfjsonpath.New("catalog_id"),
						knownvalue.NotNull(),
					),
				},
			},
			// Import testing
			{
				ResourceName:                         "galaxy_mongodb_catalog.test",
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateIdFunc:                    importStateIdFunc("galaxy_mongodb_catalog.test", "catalog_id"),
				ImportStateVerifyIdentifierAttribute: "catalog_id",
				ImportStateVerifyIgnore: []string{
					"validate", // request-only parameter, not returned by API
				},
			},
		},
	})
}

// testAccMongoDBCatalogConfigMinimal returns a minimal MongoDB catalog configuration
func testAccMongoDBCatalogConfigMinimal(suffix string) string {
	return fmt.Sprintf(`
resource "galaxy_mongodb_catalog" "test" {
  name            = "mongomin%[1]s"
  hosts           = "184.72.111.164:57017"
  username        = "galaxy-test"
  password        = "9bfn9v39chkmysgq"
  read_only       = false
  connection_type = "direct"
  regions         = []
  # No optional fields - testing that omitting them doesn't cause API errors
  # Specifically: description, cloud_kind
}
`, suffix)
}

func TestMongodbCatalogModelToCreateRequestHosts(t *testing.T) {
	cases := []struct {
		name  string
		hosts types.String
		host  types.String
	}{
		{"hosts configured", types.StringValue("h:27017"), types.StringNull()},
		{"deprecated host", types.StringNull(), types.StringValue("h:27017")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &mongodb_catalogResource{}
			model := &MongodbCatalogModelExtended{
				MongodbCatalogModel: resource_mongodb_catalog.MongodbCatalogModel{
					Name:           types.StringValue("test"),
					ReadOnly:       types.BoolValue(false),
					Username:       types.StringValue("u"),
					Password:       types.StringValue("p"),
					ConnectionType: types.StringValue("direct"),
					Hosts:          tc.hosts,
				},
				Host: tc.host,
			}
			var diags diag.Diagnostics
			request := r.modelToCreateRequest(context.Background(), model, &diags)
			if diags.HasError() {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			if request["hosts"] != "h:27017" {
				t.Errorf("expected hosts h:27017 with no database suffix, got %v", request["hosts"])
			}
		})
	}
}

func TestMongodbCatalogUpdateModelFromResponseHosts(t *testing.T) {
	r := &mongodb_catalogResource{}
	response := map[string]interface{}{"catalogId": "c1", "name": "n", "hosts": "h:27017"}

	// hosts configured: host is null in the plan and resolves from hosts
	hostsModel := &MongodbCatalogModelExtended{
		MongodbCatalogModel: resource_mongodb_catalog.MongodbCatalogModel{Hosts: types.StringValue("h:27017")},
		Host:                types.StringNull(),
	}
	var diags diag.Diagnostics
	r.updateModelFromResponse(context.Background(), hostsModel, response, &diags)
	if hostsModel.Hosts.ValueString() != "h:27017" || hostsModel.Host.ValueString() != "h:27017" {
		t.Errorf("unexpected hosts/host: %v / %v", hostsModel.Hosts, hostsModel.Host)
	}

	// a catalog stored by an older provider version as host:port/database reads back with the host only
	legacyModel := &MongodbCatalogModelExtended{Host: types.StringValue("h:27017")}
	r.updateModelFromResponse(context.Background(), legacyModel, map[string]interface{}{"catalogId": "c1", "name": "n", "hosts": "h:27017/admin"}, &diags)
	if legacyModel.Hosts.ValueString() != "h:27017/admin" || legacyModel.Host.ValueString() != "h:27017" {
		t.Errorf("unexpected hosts/host: %v / %v", legacyModel.Hosts, legacyModel.Host)
	}
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
}

func TestMongodbLegacyDatabaseSuffixWarning(t *testing.T) {
	cases := map[string]struct {
		stored  types.String
		request map[string]interface{}
		warn    bool
	}{
		"legacy suffix dropped":  {types.StringValue("h:27017/admin"), map[string]interface{}{"hosts": "h:27017"}, true},
		"no suffix stored":       {types.StringValue("h:27017"), map[string]interface{}{"hosts": "h:27017"}, false},
		"suffix resent as is":    {types.StringValue("h:27017/admin"), map[string]interface{}{"hosts": "h:27017/admin"}, false},
		"stored hosts unknown":   {types.StringUnknown(), map[string]interface{}{"hosts": "h:27017"}, false},
		"stored hosts null":      {types.StringNull(), map[string]interface{}{"hosts": "h:27017"}, false},
		"no hosts in the update": {types.StringValue("h:27017/admin"), map[string]interface{}{}, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := mongodbLegacyDatabaseSuffixWarning(tc.stored, tc.request) != ""; got != tc.warn {
				t.Errorf("warning = %v, want %v", got, tc.warn)
			}
		})
	}
}
