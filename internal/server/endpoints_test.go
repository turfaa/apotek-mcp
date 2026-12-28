package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/turfaa/apotek-mcp/internal/config"
	"github.com/turfaa/apotek-mcp/internal/fakebackend"
)

// Every backend operation is either used by a tool or excluded with a
// reason (NFR-5), every tool named exists, every tool uses something, and
// only GETs are used by tools.
func TestEndpointCoverage(t *testing.T) {
	sp, err := fakebackend.Specs()
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]bool{}
	for _, tool := range Tools(config.Config{}) {
		tools[tool.Name] = false
	}
	inSpec := map[string]bool{}
	for backend, spec := range sp {
		for _, op := range spec.Operations() {
			key := backend + " " + op.String()
			inSpec[key] = true
			use, ok := Endpoints[key]
			if !ok {
				t.Errorf("%s is neither used by a tool nor excluded in Endpoints", key)
				continue
			}
			if reason, excluded := strings.CutPrefix(use, "excluded: "); excluded {
				if strings.TrimSpace(reason) == "" {
					t.Errorf("%s is excluded without a reason", key)
				}
				continue
			}
			if op.Method != "GET" {
				t.Errorf("%s: read tools may only GET, but %q uses it", key, use)
			}
			for _, name := range strings.Split(use, ",") {
				name = strings.TrimSpace(name)
				if _, ok := tools[name]; !ok {
					t.Errorf("%s: no tool %q", key, name)
				}
				tools[name] = true
			}
		}
	}
	for key := range Endpoints {
		if !inSpec[key] {
			t.Errorf("Endpoints lists %s, which is no longer in the spec", key)
		}
	}
	for name, used := range tools {
		if !used {
			t.Errorf("tool %s uses no endpoint listed in Endpoints", name)
		}
	}
}

// ToolEndpoints are the endpoints Endpoints says a tool uses.
func ToolEndpoints() map[string][]string {
	out := map[string][]string{}
	for key, use := range Endpoints {
		if strings.HasPrefix(use, "excluded: ") {
			continue
		}
		for _, name := range strings.Split(use, ",") {
			name = strings.TrimSpace(name)
			out[name] = append(out[name], key)
		}
	}
	for _, v := range out {
		slices.Sort(v)
	}
	return out
}
