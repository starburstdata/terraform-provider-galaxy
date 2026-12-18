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

// clusterMatchesSweepSuffix reports whether a cluster name belongs to the run
// identified by suffix. Every acceptance test puts the suffix at the end of the name.
func clusterMatchesSweepSuffix(name, suffix string) bool {
	return len(suffix) >= minSweepSuffixLen && strings.HasSuffix(name, suffix)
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
