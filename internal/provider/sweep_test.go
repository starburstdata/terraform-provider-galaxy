// Copyright (c) Starburst Data, Inc.
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/starburstdata/terraform-provider-galaxy/internal/client"
)

// sweepSuffixEnvVar names the test suffix whose clusters should be deleted.
const sweepSuffixEnvVar = "GALAXY_SWEEP_SUFFIX"

// minSweepSuffixLen guards against a short suffix matching clusters from other runs.
const minSweepSuffixLen = 8

// clusterMatchesSweepSuffix reports whether a cluster name belongs to the run identified by
// suffix. Every acceptance test puts the all-digit suffix at the end of the name, and every
// producing config puts a non-digit character (a letter or a dash) immediately before it. Rejecting
// matches where the preceding character is also a digit prevents an 8+ digit suffix from
// accidentally consuming the tail of a longer suffix left by another run (e.g. a run with suffix
// "12345678" must not sweep cluster "basic-cluster-912345678" from a run with suffix "912345678").
func clusterMatchesSweepSuffix(name, suffix string) bool {
	if len(suffix) < minSweepSuffixLen || !strings.HasSuffix(name, suffix) {
		return false
	}
	boundary := len(name) - len(suffix)
	if boundary == 0 {
		return false
	}
	prev := name[boundary-1]
	return prev < '0' || prev > '9'
}

func TestClusterMatchesSweepSuffix(t *testing.T) {
	cases := []struct {
		name, suffix string
		want         bool
	}{
		{"basic-cluster-4677031023101", "4677031023101", true},
		{"dqchk4677031023101", "4677031023101", true},
		{"basic-cluster-4677031023102", "4677031023101", false},
		{"production", "4677031023101", false},
		{"cluster-1", "1", false},
		{"anything", "", false},
		// Regression for ENG-35168: with suffix "12345678" a cluster from a different run named
		// "basic-cluster-912345678" must not match. The '9' before the suffix is a digit, so this
		// is not a producer-boundary match.
		{"basic-cluster-912345678", "12345678", false},
		// A cluster with the exact suffix that another run left behind is still swept.
		{"basic-cluster-12345678", "12345678", true},
		// The whole name is just the suffix: no boundary character, do not sweep.
		{"12345678", "12345678", false},
	}
	for _, tc := range cases {
		if got := clusterMatchesSweepSuffix(tc.name, tc.suffix); got != tc.want {
			t.Errorf("clusterMatchesSweepSuffix(%q, %q) = %v, want %v", tc.name, tc.suffix, got, tc.want)
		}
	}
}

// TestSweepClusters deletes clusters left behind by an interrupted acceptance test run.
// It only runs when GALAXY_SWEEP_SUFFIX is set, which CI does after a cancelled run:
// a killed test process cannot destroy its own resources, and clusters cost money.
func TestSweepClusters(t *testing.T) {
	suffix := os.Getenv(sweepSuffixEnvVar)
	if suffix == "" {
		t.Skipf("%s not set", sweepSuffixEnvVar)
	}
	if len(suffix) < minSweepSuffixLen {
		t.Fatalf("%s must be at least %d characters, got %q", sweepSuffixEnvVar, minSweepSuffixLen, suffix)
	}
	testAccPreCheck(t)

	ctx := context.Background()
	c := client.NewGalaxyClient(os.Getenv("GALAXY_DOMAIN"), os.Getenv("GALAXY_CLIENT_ID"), os.Getenv("GALAXY_CLIENT_SECRET"), "test")

	clusters, err := c.ListClusters(ctx)
	if err != nil {
		t.Fatalf("listing clusters: %v", err)
	}

	for _, cluster := range clusters {
		name, _ := cluster["name"].(string)
		clusterID, _ := cluster["clusterId"].(string)
		if clusterID == "" || !clusterMatchesSweepSuffix(name, suffix) {
			continue
		}
		if err := c.DeleteCluster(ctx, clusterID); err != nil {
			t.Errorf("deleting cluster %s (%s): %v", name, clusterID, err)
			continue
		}
		t.Logf("deleted cluster %s (%s)", name, clusterID)
	}
}
