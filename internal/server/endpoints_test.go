package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/turfaa/apotek-mcp/internal/approval"
	"github.com/turfaa/apotek-mcp/internal/config"
	"github.com/turfaa/apotek-mcp/internal/fakebackend"
)

// Every backend operation is either used by a tool or excluded with a
// reason (NFR-5), every tool named exists, every tool uses something, and
// only write tools use anything but GET.
func TestEndpointCoverage(t *testing.T) {
	sp, err := fakebackend.Specs()
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]bool{}
	writes := map[string]bool{}
	for _, tool := range Tools(config.Config{}, approval.NewTools(nil, "")) {
		tools[tool.Name] = false
		writes[tool.Name] = tool.Write
	}
	// Reads apotek-mcp's own database.
	tools["get_approval_status"] = true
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
			for _, name := range strings.Split(use, ",") {
				name = strings.TrimSpace(name)
				// The one exception: call_vmedis POSTs to the explorer's
				// read endpoint, which runs only what the proxy classes
				// as reads (vmedis.Explorer can POST nowhere else).
				readPost := key == "vmedis POST "+fakebackend.ExplorerRead && name == "call_vmedis"
				if op.Method != "GET" && !writes[name] && !readPost {
					t.Errorf("%s: read tools may only GET, but %s uses it", key, name)
				}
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
