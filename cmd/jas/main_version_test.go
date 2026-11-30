package main

import (
	"runtime/debug"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

func TestBuildVersion(t *testing.T) {
	stamped := func(v string) *debug.BuildInfo { return &debug.BuildInfo{Main: debug.Module{Version: v}} }
	for _, tc := range []struct {
		name, v string
		info    *debug.BuildInfo
		want    string
	}{
		{"ldflags wins", "1.3.0", stamped("v1.2.1-0.20261124154813-40e14e5a2f8c"), "1.3.0"},
		{"ldflags git describe drops v", "v1.4.0-3-gdad297f", nil, "1.4.0-3-gdad297f"},
		{"go install tag drops v", "dev", stamped("v1.2.0"), "1.2.0"},
		{"checkout pseudo-version drops v", "dev", stamped("v1.2.1-0.20261124154813-40e14e5a2f8c+dirty"), "1.2.1-0.20261124154813-40e14e5a2f8c+dirty"},
		{"bare commit kept", "dad297f", nil, "dad297f"},
		{"devel stays dev", "dev", stamped("(devel)"), "dev"},
		{"empty stays dev", "dev", stamped(""), "dev"},
		{"no build info", "dev", nil, "dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Eq(t, buildVersion(tc.v, tc.info), tc.want)
		})
	}
}
