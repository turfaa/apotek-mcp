package server_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/turfaa/apotek-mcp/internal/config"
	"github.com/turfaa/apotek-mcp/internal/server"
)

// plantedParam is a parameter value that must never reach the activity
// log (FR-17).
const plantedParam = "PLANTEDPARAM-nilai-contoh"

const vmedisURL = "https://vmedis.example"

func explorerOn(c *config.Config) {
	c.WriteTools, c.ApprovalTools = true, true
	c.ExplorerTools, c.ExplorerWriteTools = true, true
	c.VmedisURL = vmedisURL
	// Vmedis answers can hold payroll data: the tools need it switched on.
	c.PayrollTools = true
}

// connectWithExplorer connects Claude Code asking for apotek.explore, with
// "Sertakan Riset Vmedis" ticked or not.
func (e *env) connectWithExplorer(access string, explorer bool) string {
	e.t.Helper()
	p := newPKCE()
	id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p, scope: "apotek.read apotek.write apotek.explore offline_access"}))
	status, got := e.internalDo("GET", "/internal/v1/connect/"+id, adminEmail, nil)
	if status != http.StatusOK || got["explorerOffered"] != true {
		e.t.Fatalf("connect request: %d %v, want Riset Vmedis offered", status, got)
	}
	status, out := e.internalDo("POST", "/internal/v1/connect/"+id, adminEmail, map[string]any{"decision": "approve", "access": access, "explorer": explorer})
	if status != http.StatusOK {
		e.t.Fatalf("approve: %d %v", status, out)
	}
	cb := e.followBack(out["redirectTo"].(string))
	status, tok := e.exchange(claudeCode, claudeCodeCB, cb.Query().Get("code"), p)
	if status != http.StatusOK || strings.Contains(fmt.Sprint(tok["scope"]), "apotek.explore") != explorer {
		e.t.Fatalf("token: %d %v", status, tok)
	}
	return tok["access_token"].(string)
}

func (e *env) call(token, name string, args map[string]any) (string, bool) {
	e.t.Helper()
	return toolText(e.t, e.mcp(token, "tools/call", map[string]any{"name": name, "arguments": args}))
}

// loggedInputs is every tool call's logged inputs and message.
func (e *env) loggedInputs() string {
	e.t.Helper()
	rows, err := e.pool.Query(context.Background(), `SELECT inputs::text || ' ' || message FROM tool_calls`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var all []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		all = append(all, s)
	}
	return strings.Join(all, "\n")
}

var explorerNames = []string{"explore_vmedis", "call_vmedis", "request_vmedis_call"}

// rule2 are the endpoints that always need approval, with a warning
// (FR-15).
var rule2 = []string{"backend-custom/customapiredis", "backend-custom/customjson", "redisvmedis/identitasapotek", "log-user/create-baru", "penjualan-obat-v3/renew-token"}

// Riset Vmedis: the reads reach the proxy's explorer, and no parameter
// value reaches the log.
func TestExplorer(t *testing.T) {
	e := setupWith(t, explorerOn)
	token := e.connectWithExplorer("read", true)

	listed := e.listTools(token)
	for _, name := range []string{"explore_vmedis", "call_vmedis"} {
		if !slices.Contains(listed, name) {
			t.Errorf("%s not listed", name)
		}
	}
	// Read only: no request tool.
	if slices.Contains(listed, "request_vmedis_call") {
		t.Error("request_vmedis_call listed on a read-only connection")
	}

	for _, args := range []map[string]any{{}, {"query": "retur"}, {"page": "/jurnal-v2"}, {"page": "/jurnal-v2", "refresh": true}, {"endpoint": "jurnal/create"}} {
		text, isErr := e.call(token, "explore_vmedis", args)
		if isErr {
			t.Errorf("explore_vmedis %v: %s", args, text)
		}
	}
	text, isErr := e.call(token, "call_vmedis", map[string]any{"endpoint": "jurnal/list", "params": map[string]any{"tanggal1": "2026-12-01", "q": plantedParam, "filter": map[string]any{"x": plantedParam}}, "maxRows": 5})
	if isErr || !strings.Contains(text, `"rowsReceived":2`) || !strings.Contains(text, "data[].keterangan") {
		t.Fatalf("call_vmedis: %s", text)
	}

	// The read's body reached the proxy as given, with no identity.
	var sent map[string]any
	called := map[string]bool{}
	for _, r := range e.fake.Requests() {
		called[r.Backend+" "+r.Operation] = true
		if r.Operation == "POST /api/v1/vmedis/explorer/read" {
			_ = json.Unmarshal(r.Body, &sent)
		}
	}
	if p, _ := sent["params"].(map[string]any); p["q"] != plantedParam || sent["maxRows"] != float64(5) {
		t.Errorf("read sent %v", sent)
	}
	for tool, eps := range server.ToolEndpoints() {
		if tool == "call_vmedis" || tool == "explore_vmedis" {
			for _, ep := range eps {
				if !called[ep] {
					t.Errorf("%s: %s was never called", tool, ep)
				}
			}
		}
	}

	// Only the parameters' names are logged.
	logged := e.loggedInputs()
	if strings.Contains(logged, plantedParam) {
		t.Errorf("a parameter's value was logged: %s", logged)
	}
	if !strings.Contains(logged, "filter.x") {
		t.Errorf("the parameters' names weren't logged: %s", logged)
	}
}

// call_vmedis refuses, before reaching the proxy, parameters the server
// sets (at any depth), invalid names and the special endpoints.
func TestExplorerRefusals(t *testing.T) {
	e := setupWith(t, explorerOn)
	token := e.connectWithExplorer("read_write", true)

	reads := func() int {
		n := 0
		for _, r := range e.fake.Requests() {
			if r.Operation == "POST /api/v1/vmedis/explorer/read" {
				n++
			}
		}
		return n
	}
	cases := map[string]map[string]any{
		"a":                {"endpoint": "jurnal/list", "params": map[string]any{"a": "x"}},
		"login_a":          {"endpoint": "jurnal/list", "params": map[string]any{"login_a": "x"}},
		"reg":              {"endpoint": "jurnal/list", "params": map[string]any{"REG": "x"}},
		"uid":              {"endpoint": "jurnal/list", "params": map[string]any{"uid": 1}},
		"login_uid":        {"endpoint": "jurnal/list", "params": map[string]any{"login_uid": 1}},
		"nested":           {"endpoint": "jurnal/list", "params": map[string]any{"filter": map[string]any{"a": "x"}}},
		"nested in a list": {"endpoint": "jurnal/list", "params": map[string]any{"rows": []any{map[string]any{"x": 1}, map[string]any{"deep": map[string]any{"uid": 1}}}}},
		// Names PHP reads as an identity parameter.
		"a[]":           {"endpoint": "jurnal/list", "params": map[string]any{"a[]": "x"}},
		"login.a":       {"endpoint": "jurnal/list", "params": map[string]any{"login.a": "x"}},
		"uid[0]":        {"endpoint": "jurnal/list", "params": map[string]any{"filter": map[string]any{"uid[0]": 1}}},
		"invalid name":  {"endpoint": "jurnal/list/x"},
		"too many rows": {"endpoint": "jurnal/list", "maxRows": 201},
	}
	for _, name := range rule2 {
		cases["rule 2 "+name] = map[string]any{"endpoint": name}
	}
	for name, args := range cases {
		e.forgetCalls()
		before := reads()
		text, isErr := e.call(token, "call_vmedis", args)
		if !isErr {
			t.Errorf("%s: not refused: %s", name, text)
		}
		if strings.HasPrefix(name, "rule 2") && !strings.Contains(text, "request_vmedis_call") {
			t.Errorf("%s: %s", name, text)
		}
		if reads() != before {
			t.Errorf("%s reached the proxy", name)
		}
		// request_vmedis_call refuses the same parameters.
		if _, ok := args["params"]; ok {
			if text, isErr := e.call(token, "request_vmedis_call", map[string]any{"endpoint": "jurnal/create", "params": args["params"]}); !isErr {
				t.Errorf("request_vmedis_call %s: not refused: %s", name, text)
			}
		}
	}

	// The proxy's refusal (an endpoint that needs approval) is shown.
	e.forgetCalls()
	e.fake.Fail("vmedis", "POST /api/v1/vmedis/explorer/read", http.StatusForbidden, `{"error":"jurnal/create needs an admin's approval"}`)
	if text, isErr := e.call(token, "call_vmedis", map[string]any{"endpoint": "jurnal/create", "params": map[string]any{"q": plantedParam}}); !isErr || !strings.Contains(text, "needs an admin's approval") {
		t.Errorf("proxy refusal: %v %s", isErr, text)
	}
	if logged := e.loggedInputs(); strings.Contains(logged, plantedParam) || strings.Contains(logged, "needs an admin") {
		t.Errorf("a refused call's value or message was logged: %s", logged)
	}
}

// What a connection sees of Riset Vmedis: nothing without the permission or
// while switched off; existing connections don't gain it.
func TestExplorerVisibility(t *testing.T) {
	// Switched on, a connection without apotek.explore sees none.
	e := setupWith(t, explorerOn)
	token := e.connectWithExplorer("read_write", false)
	for _, name := range explorerNames {
		if slices.Contains(e.listTools(token), name) {
			t.Errorf("%s listed without apotek.explore", name)
		}
	}
	// Not offered unless asked for, and granting it anyway is refused.
	p := newPKCE()
	id := e.requestID(e.authorize(authorizeOpts{clientID: claudeCode, redirectURI: claudeCodeCB, pkce: p}))
	if status, got := e.internalDo("GET", "/internal/v1/connect/"+id, adminEmail, nil); status != http.StatusOK || got["explorerOffered"] != false {
		t.Errorf("connect request: %d %v, want Riset Vmedis not offered", status, got)
	}
	if status, out := e.internalDo("POST", "/internal/v1/connect/"+id, adminEmail, map[string]any{"decision": "approve", "access": "read", "explorer": true}); status != http.StatusBadRequest {
		t.Errorf("explorer not asked for but granted: %d %v", status, out)
	}
	// A refresh can't add it.
	cb := e.approve(id, "read")
	_, tok := e.exchange(claudeCode, claudeCodeCB, cb.Query().Get("code"), p)
	status, out := e.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {claudeCode}, "refresh_token": {tok["refresh_token"].(string)},
		"resource": {e.mcpURL}, "scope": {"apotek.read apotek.explore"}})
	if status == http.StatusOK {
		t.Errorf("refresh added apotek.explore: %v", out)
	}

	// Switched off: a connection with it sees none.
	for _, sc := range []struct {
		name      string
		configure func(*config.Config)
		want      []string
	}{
		{"explorer off", func(c *config.Config) { explorerOn(c); c.ExplorerTools = false }, nil},
		{"explorer writes off", func(c *config.Config) { explorerOn(c); c.ExplorerWriteTools = false }, []string{"explore_vmedis", "call_vmedis"}},
		{"approvals off", func(c *config.Config) { explorerOn(c); c.ApprovalTools = false }, []string{"explore_vmedis", "call_vmedis"}},
		{"all on", explorerOn, explorerNames},
	} {
		e := setupWith(t, sc.configure)
		listed := e.listTools(e.connectWithExplorer("read_write", true))
		for _, name := range explorerNames {
			if slices.Contains(listed, name) != slices.Contains(sc.want, name) {
				t.Errorf("%s: %s listed %v", sc.name, name, slices.Contains(listed, name))
			}
		}
	}
}

// request_vmedis_call never calls vmedis itself: the approval page shows the
// call, its page and warnings; approved, it runs once with the approval's
// ID as its idempotency key, and its outcome links to the page.
func TestExplorerApprovals(t *testing.T) {
	e := setupWith(t, explorerOn)
	e.fake.AllowWrites()
	e.fake.Set("vmedis", "POST /api/v1/vmedis/explorer/approved-calls", `{"status":"succeeded","response":{"jrlid":9,"pesan":"Data berhasil disimpan"}}`)
	token := e.connectWithExplorer("read_write", true)

	approvedCalls := func() []map[string]any {
		var out []map[string]any
		for _, r := range e.fake.Requests() {
			if r.Operation == "POST /api/v1/vmedis/explorer/approved-calls" {
				var body map[string]any
				_ = json.Unmarshal(r.Body, &body)
				body["key"] = r.Header.Get("Idempotency-Key")
				out = append(out, body)
			}
		}
		return out
	}

	args := map[string]any{"endpoint": "jurnal/create", "params": map[string]any{"keterangan": plantedParam, "nominal": 1}, "page": "/jurnal-v2"}
	id := e.requestApproval(token, "request_vmedis_call", args)
	if n := len(approvedCalls()); n != 0 {
		t.Fatalf("asking ran the call %d times", n)
	}
	status, got := e.internalDo("GET", "/internal/v1/approvals/"+id, adminEmail, nil)
	details := fmt.Sprint(got["details"])
	if status != http.StatusOK || got["canDecide"] != true {
		t.Fatalf("approval page: %d %v", status, got)
	}
	for _, want := range []string{"jurnal/create", "/jurnal-v2", "Parameter keterangan", plantedParam, "Parameter nominal", "POS yang sedang dipakai", "vmedis_v2.uid"} {
		if !strings.Contains(details, want) {
			t.Errorf("approval page lacks %q: %s", want, details)
		}
	}
	if strings.Contains(details, "menghapus") {
		t.Errorf("a create is warned about as a deletion: %s", details)
	}

	// Approved: sent once, with the approval's ID.
	status, got = e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil)
	a := got["approval"].(map[string]any)
	if status != http.StatusOK || a["status"] != "succeeded" || a["outcomeLink"] != vmedisURL+"/jurnal-v2" {
		t.Fatalf("approve: %d %v", status, got)
	}
	calls := approvedCalls()
	if len(calls) != 1 || calls[0]["key"] != id || calls[0]["endpoint"] != "jurnal/create" || calls[0]["params"].(map[string]any)["keterangan"] != plantedParam {
		t.Fatalf("approved calls: %v", calls)
	}
	if text, _ := e.call(token, "get_approval_status", map[string]any{"id": id}); !strings.Contains(text, `"status":"succeeded"`) || !strings.Contains(text, "response") {
		t.Errorf("get_approval_status: %s", text)
	}

	// A deletion is warned about more strongly.
	e.fake.Set("vmedis", "GET /api/v1/vmedis/explorer/endpoint", `{"endpoint":"jurnal/delete","class":"needs_approval","reason":"rule 3: reviewed","usedByProxy":true,"pages":["/jurnal-v2"]}`)
	id = e.requestApproval(token, "request_vmedis_call", map[string]any{"endpoint": "jurnal/delete", "params": map[string]any{"jrlid": 7}, "page": "/jurnal-v2"})
	if _, got := e.internalDo("GET", "/internal/v1/approvals/"+id, adminEmail, nil); !strings.Contains(fmt.Sprint(got["details"]), "menghapus") {
		t.Errorf("deletion not warned about: %v", got["details"])
	}

	// Numbers are shown and sent exactly as the assistant gave them, and a
	// key that could read as nesting is quoted on the approval page.
	exact := e.requestApproval(token, "request_vmedis_call", map[string]any{"endpoint": "jurnal/delete", "page": "/jurnal-v2",
		"params": map[string]any{"jrlid": json.Number("9007199254740993"), "filter.id": 5, "filter": map[string]any{"id": 6}}})
	_, got = e.internalDo("GET", "/internal/v1/approvals/"+exact, adminEmail, nil)
	details = fmt.Sprint(got["details"])
	for _, want := range []string{"9007199254740993", `Parameter ["filter.id"]`, "Parameter filter.id"} {
		if !strings.Contains(details, want) {
			t.Errorf("approval page lacks %q: %s", want, details)
		}
	}
	e.internalDo("POST", "/internal/v1/approvals/"+exact+"/approve", adminEmail, nil)
	if reqs := e.fake.Requests(); !strings.Contains(string(reqs[len(reqs)-1].Body), `"jrlid":9007199254740993`) {
		t.Errorf("sent: %s", reqs[len(reqs)-1].Body)
	}

	// Vmedis refuses: the admin sees why, the log doesn't (it may repeat a
	// parameter).
	e.fake.Fail("vmedis", "POST /api/v1/vmedis/explorer/approved-calls", http.StatusUnprocessableEntity, `{"status":"failed","error":"Nilai `+plantedParam+` tidak valid"}`)
	refused := e.requestApproval(token, "request_vmedis_call", map[string]any{"endpoint": "jurnal/delete", "params": map[string]any{"jrlid": 8}})
	_, got = e.internalDo("POST", "/internal/v1/approvals/"+refused+"/approve", adminEmail, nil)
	if a := got["approval"].(map[string]any); a["status"] != "failed" || !strings.Contains(fmt.Sprint(a["outcome"]), plantedParam) {
		t.Errorf("refused: %v", got)
	}
	if logged := e.loggedInputs(); strings.Contains(logged, plantedParam) {
		t.Errorf("vmedis' refusal reached the log: %s", logged)
	}

	// Vmedis doesn't confirm: perlu dicek, check in Vmedis, with the link and
	// why, which the log doesn't get; never sent again.
	e.fake.Fail("vmedis", "POST /api/v1/vmedis/explorer/approved-calls", http.StatusGatewayTimeout, `{"status":"unknown","error":"HTTP 500: halaman tidak ditemukan `+plantedParam+`"}`)
	before := len(approvedCalls())
	status, got = e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil)
	a = got["approval"].(map[string]any)
	if status != http.StatusOK || a["status"] != "unknown" || !strings.Contains(fmt.Sprint(a["outcome"]), "Check in Vmedis") ||
		!strings.Contains(fmt.Sprint(a["outcome"]), "halaman tidak ditemukan") || a["outcomeLink"] != vmedisURL+"/jurnal-v2" {
		t.Errorf("unknown outcome: %d %v", status, got)
	}
	if n := len(approvedCalls()) - before; n != 1 {
		t.Errorf("sent %d times", n)
	}

	// The log keeps the parameters' names only, decisions included.
	if logged := e.loggedInputs(); strings.Contains(logged, plantedParam) || !strings.Contains(logged, "keterangan") {
		t.Errorf("activity log: %s", logged)
	}

	// Rule 2: always with the proxy's warning, whatever its name.
	e.forgetCalls()
	for _, name := range rule2 {
		e.fake.Set("vmedis", "GET /api/v1/vmedis/explorer/endpoint", `{"endpoint":"`+name+`","class":"needs_approval","reason":"rule 2: special","warning":"PERINGATAN-KHUSUS `+name+`","usedByProxy":false,"pages":[]}`)
		id := e.requestApproval(token, "request_vmedis_call", map[string]any{"endpoint": name})
		if _, got := e.internalDo("GET", "/internal/v1/approvals/"+id, adminEmail, nil); !strings.Contains(fmt.Sprint(got["details"]), "PERINGATAN-KHUSUS "+name) {
			t.Errorf("%s: warning not shown: %v", name, got["details"])
		}
	}

	// The class changed before approval: refused, nothing sent.
	e.fake.Set("vmedis", "GET /api/v1/vmedis/explorer/endpoint", `{"endpoint":"x/index","class":"needs_approval","reason":"rule 4: unknown","usedByProxy":false,"pages":[]}`)
	id = e.requestApproval(token, "request_vmedis_call", map[string]any{"endpoint": "x/index"})
	e.fake.Set("vmedis", "GET /api/v1/vmedis/explorer/endpoint", `{"endpoint":"x/index","class":"read","reason":"rule 6: reads","usedByProxy":false,"pages":["/x-v2"]}`)
	before = len(approvedCalls())
	status, got = e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil)
	if a := got["approval"].(map[string]any); status != http.StatusOK || a["status"] != "failed" || len(approvedCalls()) != before {
		t.Errorf("approved after the class changed: %d %v", status, got)
	}

}

// With explorer_write_tools switched off, even a pending request can't be
// approved.
func TestExplorerApprovalsSwitchedOff(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { explorerOn(c); c.ExplorerWriteTools = false })
	e.fake.AllowWrites()
	_, connID := e.connectWith("read_write", false)
	id := rand.Text()
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO approvals (id, connection_id, client_id, admin_email, admin_name, tool, inputs, summary, fingerprint, status, created_at, expires_at)
		VALUES ($4, $1, $2, $3, 'Admin', 'request_vmedis_call', '{"endpoint":"jurnal/create"}', '{}', 'x', 'pending', now(), now() + interval '15 minutes')`, connID, claudeCode, adminEmail, id); err != nil {
		t.Fatal(err)
	}
	before := len(e.fake.Writes())
	if status, _ := e.internalDo("POST", "/internal/v1/approvals/"+id+"/approve", adminEmail, nil); status != http.StatusConflict {
		t.Errorf("Riset Vmedis approval ran with explorer_write_tools off: %d", status)
	}
	if len(e.fake.Writes()) != before {
		t.Error("sent a call")
	}
}

// Vmedis answers can hold salaries, journals and bank accounts: with payroll
// data switched off, the Riset Vmedis tools are hidden and can't be called.
func TestExplorerNeedsPayrollData(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { explorerOn(c); c.PayrollTools = false })
	token := e.connectWithExplorer("read_write", true)
	r := e.mcp(token, "tools/list", map[string]any{})
	if r.status != http.StatusOK {
		t.Fatalf("tools/list: %d", r.status)
	}
	listed := fmt.Sprint(r.body)
	for _, name := range explorerNames {
		if strings.Contains(listed, name) {
			t.Errorf("%s is listed", name)
		}
		r := e.mcp(token, "tools/call", map[string]any{"name": name, "arguments": map[string]any{"endpoint": "jurnal/list"}})
		if !strings.Contains(fmt.Sprint(r.body), "unknown tool") {
			t.Errorf("%s: %v", name, r.body)
		}
	}
	for _, req := range e.fake.Requests() {
		if strings.Contains(req.Operation, "/explorer/") {
			t.Errorf("reached the proxy: %s", req.Operation)
		}
	}
}
