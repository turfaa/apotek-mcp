package fakebackend

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Every fixture follows its backend's spec (NFR-7).
func TestFixturesFollowSpecs(t *testing.T) {
	sp, err := Specs()
	if err != nil {
		t.Fatal(err)
	}
	for backend, fixtures := range map[string]map[string]string{"vmedis": Vmedis, "hris": HRIS} {
		spec := sp[backend]
		ops := map[string]Operation{}
		for _, op := range spec.Operations() {
			ops[op.String()] = op
		}
		for key, body := range fixtures {
			op, ok := ops[key]
			if !ok {
				t.Errorf("%s: fixture for %s, which isn't in the spec", backend, key)
				continue
			}
			for _, e := range spec.CheckResponse(op, http.StatusOK, []byte(body)) {
				t.Errorf("%s: %s", backend, e)
			}
		}
		for key := range ResponseHeaders {
			b, opKey, _ := strings.Cut(key, " ")
			if b != backend {
				continue
			}
			for h := range ResponseHeaders[key] {
				if !containsFold(spec.ResponseHeaders(ops[opKey], 200), h) {
					t.Errorf("%s: %s answers header %s, which the spec doesn't declare", backend, opKey, h)
				}
			}
		}
	}
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// The checker catches what it is for: a field the spec doesn't have, a
// wrong type, a missing required field, an undeclared parameter, and the
// most literal path wins.
func TestCheckerCatchesMistakes(t *testing.T) {
	sp, err := Specs()
	if err != nil {
		t.Fatal(err)
	}
	v, h := sp["vmedis"], sp["hris"]
	op, _, ok := v.Match("GET", "/api/v1/drugs")
	if !ok {
		t.Fatal("GET /api/v1/drugs not found")
	}
	for name, body := range map[string]string{
		"unknown field":  `{"drugs":[],"total":0,"page":1,"pageSize":50,"extra":1}`,
		"wrong type":     `{"drugs":[{"vmedisCode":"A","stocks":[3]}],"total":0,"page":1,"pageSize":50}`,
		"nested unknown": `{"drugs":[{"vmedisCode":"A","stock":"3"}],"total":0,"page":1,"pageSize":50}`,
	} {
		if errs := v.CheckResponse(op, 200, []byte(body)); len(errs) == 0 {
			t.Errorf("%s: not caught", name)
		}
	}
	op, _, _ = v.Match("GET", "/api/v1/procurements/purchase-orders")
	if errs := v.CheckResponse(op, 200, []byte(`{"purchaseOrders":[],"total":0,"page":1}`)); len(errs) == 0 {
		t.Error("missing required pageSize: not caught")
	}
	if errs := v.CheckRequest(op, nil, url.Values{"supplier": {"1"}}, nil); len(errs) == 0 {
		t.Error("undeclared query parameter: not caught")
	}
	if errs := v.CheckRequest(op, nil, url.Values{"status": {"open"}}, nil); len(errs) == 0 {
		t.Error("value outside the enum: not caught")
	}
	op, _, _ = h.Match("GET", "/api/v1/employees")
	for name, body := range map[string]string{
		"hris missing required": `[{"id":1,"shiftFee":"1","showInAttendances":true,"isActive":true,"createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-02T03:04:05Z"}]`,
		"hris unknown field":    `[{"id":1,"name":"A","salary":"1","shiftFee":"1","showInAttendances":true,"isActive":true,"createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-02T03:04:05Z"}]`,
		"hris bad date-time":    `[{"id":1,"name":"A","shiftFee":"1","showInAttendances":true,"isActive":true,"createdAt":"yesterday","updatedAt":"2026-01-02T03:04:05Z"}]`,
		"hris null not allowed": `[{"id":1,"name":null,"shiftFee":"1","showInAttendances":true,"isActive":true,"createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-02T03:04:05Z"}]`,
	} {
		if errs := h.CheckResponse(op, 200, []byte(body)); len(errs) == 0 {
			t.Errorf("%s: not caught", name)
		}
	}
	if errs := h.CheckResponse(op, 200, []byte(`[{"id":1,"name":"A","shiftFee":"1","showInAttendances":true,"isActive":true,"vmedisSalesmanName":null,"createdAt":"2026-01-02T03:04:05Z","updatedAt":"2026-01-02T03:04:05Z"}]`)); len(errs) > 0 {
		t.Errorf("a nullable field set to null was refused: %v", errs)
	}
	if op, _, _ := h.Match("GET", "/api/v1/salary/snapshots/7"); op.Path != "/api/v1/salary/snapshots/{id}" {
		t.Errorf("/salary/snapshots/7 matched %s", op.Path)
	}
	if op, _, _ := h.Match("GET", "/api/v1/attendances/quotas/audit-logs"); op.Path != "/api/v1/attendances/quotas/audit-logs" {
		t.Errorf("audit-logs matched %s", op.Path)
	}
	op, vars, _ := h.Match("GET", "/api/v1/ed-sales/candidates")
	if errs := h.CheckRequest(op, vars, url.Values{"from": {"2026-12-01"}, "until": {"2026-12-01"}}, http.Header{}); len(errs) == 0 {
		t.Error("missing required X-Email: not caught")
	}
}

// Generated answers must pass the same checks as fixtures.
func TestExamplesFollowSpecs(t *testing.T) {
	specs, err := Specs()
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range specs {
		for _, op := range spec.Operations() {
			status, media, body := spec.Success(op)
			if media != "application/json" {
				continue
			}
			for _, e := range spec.CheckResponse(op, status, body) {
				t.Errorf("%s: %s", spec.Name, e)
			}
		}
	}
}
