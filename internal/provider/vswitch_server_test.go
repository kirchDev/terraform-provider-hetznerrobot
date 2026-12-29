package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/kirchDev/terraform-provider-hetznerrobot/internal/client"
)

func TestVSwitchServerWait(t *testing.T) {
	const empty = `{"id":12,"server":[]}`
	const pending = `{"id":12,"server":[{"server_number":321,"status":"in process"}]}`
	const ready = `{"id":12,"server":[{"server_number":"321","status":"ready"}]}`
	const failed = `{"id":12,"server":[{"server_number":321,"status":"failed"}]}`
	prev := pollInterval
	pollInterval = time.Millisecond
	t.Cleanup(func() { pollInterval = prev })
	for _, tc := range []struct {
		name      string
		attach    bool
		responses []string
		wantError string
	}{
		{"join", true, []string{empty, pending, ready}, ""},
		{"leave", false, []string{ready, pending, empty}, ""},
		{"leave failed member", false, []string{failed, pending, empty}, ""},
		{"failed", true, []string{pending, failed}, "failed to join"},
		{"cancelled", true, []string{`{"id":12,"cancelled":true,"server":[]}`}, "cancelled"},
		{"missing array", false, []string{`{"id":12}`}, "incomplete"},
		{"missing server number", false, []string{`{"id":12,"server":[{}]}`}, "omitted a server number"},
		{"invalid suffix after hit", true, []string{`{"id":12,"server":[{"server_number":321,"status":"ready"},{}]}`}, "omitted a server number"},
		{"duplicate", true, []string{`{"id":12,"server":[{"server_number":321},{"server_number":"321"}]}`}, "duplicate"},
		{"other vSwitch", false, []string{`{"id":42,"server":[]}`}, "incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				index := int(reads.Add(1)) - 1
				if index >= len(tc.responses) || r.Method != "GET" || r.URL.Path != "/vswitch/12" {
					t.Errorf("unexpected read %s %s at %d", r.Method, r.URL.Path, index)
					w.WriteHeader(400)
					return
				}
				fmt.Fprint(w, tc.responses[index])
			}))
			defer srv.Close()
			c := client.New(srv.URL, mockUser, mockPassword, "test")
			m := vswitchServerModel{VSwitchID: types.Int64Value(12), ServerNumber: types.Int64Value(321)}
			err := m.wait(t.Context(), c, tc.attach)
			if (tc.wantError == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("wait returned %v, want %q", err, tc.wantError)
			}
			if int(reads.Load()) != len(tc.responses) {
				t.Errorf("got %d reads, want %d", reads.Load(), len(tc.responses))
			}
		})
	}
}

func TestVSwitchServerInvalidImport(t *testing.T) {
	for _, id := range []string{"", "321", "/321", "4321/", "0/321", "-1/321", "4321/0", "abc/321", "12/321/42"} {
		var resp resource.ImportStateResponse
		NewVSwitchServerResource().(resource.ResourceWithImportState).ImportState(t.Context(), resource.ImportStateRequest{ID: id}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Errorf("accepted invalid import %q", id)
		}
	}
}

func TestVSwitchSetWait(t *testing.T) {
	prev := pollInterval
	pollInterval = time.Millisecond
	t.Cleanup(func() { pollInterval = prev })
	// The first read after a DELETE still includes a failed member. The
	// first read after a POST still omits the member to be added.
	responses := []string{
		`{"id":12,"server":[{"server_number":321,"status":"failed"}]}`,
		`{"id":12,"server":[]}`,
		`{"id":12,"server":[]}`,
		`{"id":12,"server":[{"server_number":421,"status":"ready"}]}`,
	}
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if i >= len(responses) || r.Method != "GET" || r.URL.Path != "/vswitch/12" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		fmt.Fprint(w, responses[i])
	}))
	defer api.Close()
	c := client.New(api.URL, mockUser, mockPassword, "test")
	for _, want := range [][]int64{nil, {421}} {
		v, err := vswitchWaitReady(t.Context(), c, 12, want)
		if err != nil || len(v.Server) != len(want) || (len(want) > 0 && v.Server[0].ServerNumber.Value != want[0]) {
			t.Fatalf("waiting for %v got %+v, %v", want, v.Server, err)
		}
	}
	if calls.Load() != 4 {
		t.Errorf("got %d reads", calls.Load())
	}
}

func TestVSwitchUpdatePreflight(t *testing.T) {
	newMockRobot(t)
	for _, tc := range []struct{ name, response, cause string }{
		{"missing array", `{"id":12}`, "incomplete"},
		{"invalid member", `{"id":12,"server":[{"server_number":0}]}`, "invalid"},
		{"cancelled", `{"id":12,"server":[],"cancelled":true}`, "cancelled"},
		{"other id", `{"id":13,"server":[]}`, "incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) != 1 || r.Method != "GET" || r.URL.Path != "/vswitch/12" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				fmt.Fprint(w, tc.response)
			}))
			defer api.Close()
			t.Setenv("HETZNER_ROBOT_ENDPOINT", api.URL)
			plan := &tfprotov6.DynamicValue{JSON: []byte(`{"id":12,"name":"renamed","vlan":4000,"servers":[321]}`)}
			resp, err := mockProtocol(t).ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
				TypeName: "hetznerrobot_vswitch", Config: plan, PlannedState: plan,
				PriorState: &tfprotov6.DynamicValue{JSON: []byte(`{"id":12,"name":"old","vlan":4000,"servers":[421]}`)},
			})
			if err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || !hasDiagnostic(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, tc.cause) {
				t.Errorf("expected preflight error containing %q, got %+v", tc.cause, resp.Diagnostics)
			}
		})
	}
}

// Apply a saved rename with a known prior set, planned set and live set.
// A conflict must stop the rename as well as all membership writes.
func TestVSwitchSavedPlanMembership(t *testing.T) {
	for _, tc := range []struct {
		name, prior, plan string
		live              []int64
		conflict          bool
		membershipWrite   string
	}{
		{"external join", "[321]", "[321]", []int64{321, 421}, true, ""},
		{"external detach", "[321,421]", "[321,421]", []int64{321}, true, ""},
		{"clear with new member", "[321]", "[]", []int64{321, 421}, true, ""},
		{"replace with unrelated join", "[321]", "[421]", []int64{321, 521}, true, ""},
		{"planned join and external detach", "[321]", "[321,421]", []int64{421}, true, ""},
		{"target already reached", "[321]", "[421]", []int64{421}, false, ""},
		{"detach already done", "[321]", "[421]", nil, false, "POST"},
		{"join already done", "[321]", "[421]", []int64{321, 421}, false, "DELETE"},
		{"explicit clear", "[321,421]", "[]", []int64{321}, false, "DELETE"},
		{"unmanaged", "[321]", "null", []int64{421}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMockRobot(t)
			servers := []map[string]any{}
			for _, number := range tc.live {
				servers = append(servers, map[string]any{"server_number": number, "status": "ready"})
			}
			m.put("vswitch", "12", map[string]any{"id": int64(12), "name": "old", "vlan": int64(4000), "server": servers})
			value := func(name, set string) *tfprotov6.DynamicValue {
				return &tfprotov6.DynamicValue{JSON: fmt.Appendf(nil, `{"id":12,"name":%q,"vlan":4000,"servers":%s}`, name, set)}
			}
			plan := value("renamed", tc.plan)
			resp, err := mockProtocol(t).ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
				TypeName: "hetznerrobot_vswitch", Config: plan, PlannedState: plan, PriorState: value("old", tc.prior),
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.conflict {
				if !hasDiagnostic(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "new plan") {
					t.Errorf("expected a conflict requiring a new plan, got %+v", resp.Diagnostics)
				}
				if len(m.requests) != 1 || m.requests[0] != "GET /vswitch/12" {
					t.Errorf("expected a read without writes, got %v", m.requests)
				}
				return
			}
			checkDiagnostics(t, resp.Diagnostics)
			var writes []string
			for _, req := range m.requests {
				if strings.HasSuffix(req, "/server") {
					writes = append(writes, strings.Fields(req)[0])
				}
			}
			if strings.Join(writes, ",") != tc.membershipWrite {
				t.Errorf("expected membership write %q, got %v", tc.membershipWrite, m.requests)
			}
		})
	}
}

// Only a confirmed detach by the same client can account for a missing
// member during a handover. Never carry that exception into a later plan.
func TestVSwitchHandoverScope(t *testing.T) {
	const parent = "hetznerrobot_vswitch"
	const member = "hetznerrobot_vswitch_server"
	const prior = `{"id":12,"name":"old","vlan":4000,"servers":[321]}`
	const plan = `{"id":12,"name":"renamed","vlan":4000,"servers":[321]}`
	const key = `{"vswitch_id":12,"server_number":321}`
	for _, scenario := range []string{
		"already absent", "other client", "after refresh", "after rejoin", "after conflict",
		"confirmed once", "other vSwitch", "second delete", "unconfirmed detach",
	} {
		t.Run(scenario, func(t *testing.T) {
			m := newMockRobot(t)
			set := func(numbers ...int64) {
				m.mu.Lock()
				defer m.mu.Unlock()
				servers := []map[string]any{}
				for _, n := range numbers {
					servers = append(servers, map[string]any{"server_number": n, "status": "ready"})
				}
				m.put("vswitch", "12", map[string]any{"id": int64(12), "name": "old", "vlan": int64(4000), "server": servers})
			}
			if scenario == "unconfirmed detach" {
				// Let Robot detach the server, then fail only the confirmation read.
				var failed atomic.Bool
				api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet && m.count("DELETE /vswitch/12/server") == 1 && !failed.Swap(true) {
						status, body := mockErr(403, "RATE_LIMIT_EXCEEDED", "limit")
						writeJSON(w, status, body)
						return
					}
					m.ServeHTTP(w, r)
				}))
				defer api.Close()
				t.Setenv("HETZNER_ROBOT_ENDPOINT", api.URL)
			}
			srv := mockProtocol(t)
			apply := func(kind, before, after string) []*tfprotov6.Diagnostic {
				t.Helper()
				next := &tfprotov6.DynamicValue{JSON: []byte(after)}
				resp, err := srv.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
					TypeName: kind, Config: next, PlannedState: next, PriorState: &tfprotov6.DynamicValue{JSON: []byte(before)},
				})
				if err != nil {
					t.Fatal(err)
				}
				return resp.Diagnostics
			}
			expectConflict := func(id, before, after string) {
				t.Helper()
				start := len(m.requests)
				if !hasDiagnostic(apply(parent, before, after), tfprotov6.DiagnosticSeverityError, "new plan") {
					t.Errorf("expected a conflict on vSwitch %s", id)
				}
				if got := m.requests[start:]; len(got) != 1 || got[0] != "GET /vswitch/"+id {
					t.Errorf("unexpected requests on conflict: %v", got)
				}
			}
			set(321)
			if scenario == "already absent" {
				set()
			}
			diags := apply(member, key, "null")
			if scenario == "unconfirmed detach" {
				if !hasDiagnostic(diags, tfprotov6.DiagnosticSeverityError, "RATE_LIMIT_EXCEEDED") {
					t.Fatalf("expected a failed confirmation, got %+v", diags)
				}
			} else {
				checkDiagnostics(t, diags)
			}
			switch scenario {
			case "confirmed once", "other vSwitch":
				if scenario == "other vSwitch" {
					// The same server on another switch cannot use or consume the handover.
					m.mu.Lock()
					m.put("vswitch", "13", map[string]any{"id": int64(13), "name": "old", "vlan": int64(4001), "server": []map[string]any{}})
					m.mu.Unlock()
					expectConflict("13", `{"id":13,"name":"old","vlan":4001,"servers":[321]}`,
						`{"id":13,"name":"renamed","vlan":4001,"servers":[321]}`)
				}
				checkDiagnostics(t, apply(parent, prior, plan))
				m.mu.Lock()
				v, _ := m.get("vswitch", "12")
				servers := v["server"].([]map[string]any)
				restored := v["name"] == "renamed" && len(servers) == 1 && servers[0]["server_number"] == int64(321)
				m.mu.Unlock()
				if !restored || m.count("DELETE /vswitch/12/server") != 1 || m.count("POST /vswitch/12/server") != 1 {
					t.Fatalf("expected a rename and one reattachment of server 321, got %v", m.requests)
				}
				set() // A subsequent external removal must conflict.
			case "second delete":
				// Finding the server already absent invalidates the previous detach.
				checkDiagnostics(t, apply(member, key, "null"))
			case "other client":
				srv = mockProtocol(t)
			case "after refresh":
				checkDiagnostics(t, readRawState(t, srv, parent, prior).Diagnostics)
			case "after rejoin":
				checkDiagnostics(t, apply(member, "null", key))
				set()
			case "after conflict":
				set(421)
				expectConflict("12", prior, plan)
				set()
			}
			expectConflict("12", prior, plan)
		})
	}
}

func TestVSwitchServerJoinOutcome(t *testing.T) {
	newMockRobot(t)
	const kind = "hetznerrobot_vswitch_server"
	const empty = `{"id":12,"server":[]}`
	const limited = `{"error":{"status":403,"code":"RATE_LIMIT_EXCEEDED","message":"limit"}}`
	for _, tc := range []struct {
		name, status string
		rejected     bool
	}{
		{name: "rejected POST", rejected: true},
		{name: "read failed"},
		{name: "read failed after pending", status: "in process"},
		{name: "join failed", status: "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			type reply struct {
				method string
				code   int
				body   string
			}
			steps := []reply{{"GET", 200, empty}}
			if tc.rejected {
				steps = append(steps, reply{"POST", 403, limited})
			} else {
				steps = append(steps, reply{"POST", 200, ""})
				if tc.status != "" {
					steps = append(steps, reply{"GET", 200, fmt.Sprintf(`{"id":12,"server":[{"server_number":321,"status":%q}]}`, tc.status)})
				}
				if tc.status != "failed" {
					steps = append(steps, reply{"GET", 403, limited}, reply{"GET", 200, empty}, reply{"GET", 200, empty},
						reply{"GET", 200, `{"id":12,"server":[{"server_number":321,"status":"ready"}]}`}, reply{"GET", 200, empty})
				}
			}
			var calls atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := int(calls.Add(1)) - 1
				path := "/vswitch/12"
				if r.Method == "POST" {
					path += "/server"
				}
				if i >= len(steps) || steps[i].method != r.Method || path != r.URL.Path {
					t.Errorf("unexpected request %d: %s %s", i, r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				w.WriteHeader(steps[i].code)
				fmt.Fprint(w, steps[i].body)
			}))
			defer api.Close()
			defer func() {
				if int(calls.Load()) != len(steps) {
					t.Errorf("got %d requests, want %d", calls.Load(), len(steps))
				}
			}()
			t.Setenv("HETZNER_ROBOT_ENDPOINT", api.URL)
			srv := mockProtocol(t)
			plan := &tfprotov6.DynamicValue{JSON: []byte(`{"vswitch_id":12,"server_number":321}`)}
			resp, err := srv.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
				TypeName: kind, Config: plan, PlannedState: plan, PriorState: &tfprotov6.DynamicValue{JSON: []byte("null")},
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.rejected {
				if !hasDiagnostic(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "RATE_LIMIT_EXCEEDED") || len(resp.Private) != 0 {
					t.Errorf("rejected POST should fail: %+v", resp.Diagnostics)
				}
				return
			}
			schema, err := srv.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
			if err != nil {
				t.Fatal(err)
			}
			typ := schema.ResourceSchemas[kind].ValueType()
			state, err := resp.NewState.Unmarshal(typ)
			if err != nil {
				t.Fatal(err)
			}
			var attrs map[string]tftypes.Value
			if err := state.As(&attrs); err != nil {
				t.Fatal(err)
			}
			if !attrs["server_number"].Equal(tftypes.NewValue(tftypes.Number, 321)) ||
				!attrs["vswitch_id"].Equal(tftypes.NewValue(tftypes.Number, 12)) ||
				!attrs["server_ip"].IsNull() || !attrs["server_ipv6_net"].IsNull() ||
				(tc.status == "" && !attrs["status"].IsNull()) || (tc.status != "" && !attrs["status"].Equal(tftypes.NewValue(tftypes.String, tc.status))) {
				t.Fatalf("unexpected state %v", attrs)
			}
			if tc.status == "failed" {
				if !hasDiagnostic(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, "failed to join") {
					t.Errorf("no error for confirmed failure: %+v", resp.Diagnostics)
				}
				return
			}
			checkDiagnostics(t, resp.Diagnostics)
			if !hasDiagnostic(resp.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "RATE_LIMIT_EXCEEDED") || len(resp.Private) == 0 {
				t.Fatalf("unconfirmed join needs a warning and private marker: %+v", resp)
			}
			read := func(state *tfprotov6.DynamicValue, private []byte) *tfprotov6.ReadResourceResponse {
				t.Helper()
				r, err := srv.ReadResource(t.Context(), &tfprotov6.ReadResourceRequest{TypeName: kind, CurrentState: state, Private: private})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			stale := read(resp.NewState, resp.Private)
			if !hasDiagnostic(stale.Diagnostics, tfprotov6.DiagnosticSeverityError, "still missing") {
				t.Errorf("unconfirmed join should not be forgotten: %+v", stale.Diagnostics)
			}
			// Even destroy without a prior refresh must not silently forget the
			// pending attachment while Robot still shows the pre-join set.
			absent := &tfprotov6.DynamicValue{JSON: []byte("null")}
			destroy, err := srv.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
				TypeName: kind, Config: absent, PlannedState: absent, PriorState: resp.NewState, PlannedPrivate: resp.Private,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !hasDiagnostic(destroy.Diagnostics, tfprotov6.DiagnosticSeverityError, "still missing") {
				t.Errorf("pending join was lost during destroy: %+v", destroy.Diagnostics)
			}
			ready := read(resp.NewState, resp.Private)
			checkDiagnostics(t, ready.Diagnostics)
			if len(ready.Private) != 0 {
				t.Errorf("pending flag survived confirmation")
			}
			gone := read(ready.NewState, ready.Private)
			checkDiagnostics(t, gone.Diagnostics)
			deleted, err := gone.NewState.Unmarshal(typ)
			if err != nil || !deleted.IsNull() {
				t.Errorf("missing confirmed member should leave state: %v %v", deleted, err)
			}
		})
	}
}

// A pending join can be absent while the membership list catches up. Only
// a missing parent proves that no attachment can still be in progress.
func TestVSwitchServerPendingParent(t *testing.T) {
	newMockRobot(t)
	const kind = "hetznerrobot_vswitch_server"
	const empty = `{"id":12,"server":[]}`
	const limited = `{"error":{"status":403,"code":"RATE_LIMIT_EXCEEDED"}}`
	const missing = `{"error":{"status":404,"code":"NOT_FOUND"}}`
	for _, tc := range []struct {
		name      string
		code      int
		body      string
		wantError string
	}{
		{"missing parent", 404, missing, ""},
		{"missing member", 200, empty, "still missing"},
		{"missing array", 200, `{"id":12}`, "incomplete"},
		{"cancelled without members", 200, `{"id":12,"cancelled":true}`, "incomplete"},
		{"wrong parent", 200, `{"id":13,"server":[]}`, "incomplete"},
		{"rate limit", 403, limited, "RATE_LIMIT_EXCEEDED"},
		{"wrong status", 403, missing, "403"},
		{"unknown route", 404, `{"error":{"status":404,"code":"DISPATCH_ERROR"}}`, "DISPATCH_ERROR"},
		{"uncoded error", 404, `{}`, "404"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := calls.Add(1)
				if i == 2 && r.Method == "POST" && r.URL.Path == "/vswitch/12/server" {
					return
				}
				if r.Method != "GET" || r.URL.Path != "/vswitch/12" {
					t.Errorf("unexpected request %d: %s %s", i, r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				switch i {
				case 1:
					fmt.Fprint(w, empty)
				case 3:
					w.WriteHeader(403)
					fmt.Fprint(w, limited)
				case 4, 5:
					w.WriteHeader(tc.code)
					fmt.Fprint(w, tc.body)
				default:
					t.Errorf("unexpected read %d", i)
					w.WriteHeader(400)
				}
			}))
			defer api.Close()
			t.Setenv("HETZNER_ROBOT_ENDPOINT", api.URL)
			srv := mockProtocol(t)
			plan := &tfprotov6.DynamicValue{JSON: []byte(`{"vswitch_id":12,"server_number":321}`)}
			absent := &tfprotov6.DynamicValue{JSON: []byte("null")}
			created, err := srv.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
				TypeName: kind, Config: plan, PlannedState: plan, PriorState: absent,
			})
			if err != nil {
				t.Fatal(err)
			}
			checkDiagnostics(t, created.Diagnostics)
			if len(created.Private) == 0 || !hasDiagnostic(created.Diagnostics, tfprotov6.DiagnosticSeverityWarning, "RATE_LIMIT_EXCEEDED") {
				t.Fatalf("expected a pending join: %+v", created.Diagnostics)
			}
			read, err := srv.ReadResource(t.Context(), &tfprotov6.ReadResourceRequest{
				TypeName: kind, CurrentState: created.NewState, Private: created.Private,
			})
			if err != nil {
				t.Fatal(err)
			}
			// Destroy from the original pending state, without a prior refresh.
			deleted, err := srv.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
				TypeName: kind, Config: absent, PlannedState: absent, PriorState: created.NewState, PlannedPrivate: created.Private,
			})
			if err != nil {
				t.Fatal(err)
			}
			removed := tc.wantError == ""
			checkVSwitchState(t, srv, kind, read.NewState, read.Diagnostics, tc.wantError, removed)
			checkVSwitchState(t, srv, kind, deleted.NewState, deleted.Diagnostics, tc.wantError, removed)
			if (len(read.Private) == 0) != removed || (len(deleted.Private) == 0) != removed {
				t.Error("pending marker must survive until the parent is confirmed missing")
			}
			if n := calls.Load(); n != 5 {
				t.Errorf("got %d requests, want 5", n)
			}
		})
	}
}

func TestVSwitchRefreshWithoutServers(t *testing.T) {
	newMockRobot(t)
	for _, tc := range []struct {
		name, body, wantError string
		removed               bool
	}{
		{"cancelled", `{"id":12,"cancelled":true}`, "", true},
		{"cancelled with array", `{"id":12,"cancelled":true,"server":[]}`, "", true},
		{"wrong id", `{"id":13,"cancelled":true}`, "incomplete", false},
		{"missing id", `{"cancelled":true}`, "incomplete", false},
		{"active", `{"id":12,"cancelled":false}`, "incomplete", false},
		{"null", `{"id":12,"cancelled":false,"server":null}`, "incomplete", false},
		{"unknown", `{"id":12}`, "incomplete", false},
		{"active empty", `{"id":12,"cancelled":false,"server":[]}`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/vswitch/12" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				fmt.Fprint(w, tc.body)
			}))
			defer api.Close()
			t.Setenv("HETZNER_ROBOT_ENDPOINT", api.URL)
			srv := mockProtocol(t)
			const kind = "hetznerrobot_vswitch"
			read := readRawState(t, srv, kind, `{"id":12,"name":"x","vlan":4000,"servers":[321],"cancellation_date":"now"}`)
			checkVSwitchState(t, srv, kind, read.NewState, read.Diagnostics, tc.wantError, tc.removed)
		})
	}
}

func checkVSwitchState(t *testing.T, srv tfprotov6.ProviderServer, kind string, raw *tfprotov6.DynamicValue, diags []*tfprotov6.Diagnostic, wantError string, removed bool) {
	t.Helper()
	if wantError == "" {
		checkDiagnostics(t, diags)
	} else if !hasDiagnostic(diags, tfprotov6.DiagnosticSeverityError, wantError) {
		t.Errorf("missing error %q: %+v", wantError, diags)
	}
	schema, err := srv.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	state, err := raw.Unmarshal(schema.ResourceSchemas[kind].ValueType())
	if err != nil || state.IsNull() != removed {
		t.Errorf("expected removed=%v, got %v, %v", removed, state, err)
	}
}
