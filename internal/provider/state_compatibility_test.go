package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Use protocol v6 to refresh the actual schema-v0 JSON, before new attributes
// have been added to the state. The provider talks only to the local mock.
func mockProtocol(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	srv, err := testAccProtoV6ProviderFactories()["hetznerrobot"]()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{
		Config: &tfprotov6.DynamicValue{JSON: []byte("{}")},
	})
	if err != nil {
		t.Fatal(err)
	}
	checkDiagnostics(t, resp.Diagnostics)
	return srv
}

func checkDiagnostics(t *testing.T, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("%s: %s", d.Summary, d.Detail)
		}
	}
}

func refreshLegacyState(t *testing.T, srv tfprotov6.ProviderServer, kind, raw string) (map[string]tftypes.Value, []*tfprotov6.Diagnostic) {
	t.Helper()
	schema, err := srv.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	checkDiagnostics(t, schema.Diagnostics)
	resp := readRawState(t, srv, kind, raw)
	checkDiagnostics(t, resp.Diagnostics)
	state, err := resp.NewState.Unmarshal(schema.ResourceSchemas[kind].ValueType())
	if err != nil {
		t.Fatal(err)
	}
	var attrs map[string]tftypes.Value
	if err := state.As(&attrs); err != nil {
		t.Fatal(err)
	}
	return attrs, resp.Diagnostics
}

func TestRDNSLegacyState(t *testing.T) {
	m := newMockRobot(t)
	srv := mockProtocol(t)
	for _, tc := range []struct {
		extra string
		want  bool
	}{{"", true}, {`,"allow_overwrite":false`, false}} {
		state, _ := refreshLegacyState(t, srv, "hetznerrobot_rdns", fmt.Sprintf(`{"ip":"123.123.123.123","ptr":"server1.example.com"%s}`, tc.extra))
		if !state["allow_overwrite"].Equal(tftypes.NewValue(tftypes.Bool, tc.want)) ||
			!state["ptr"].Equal(tftypes.NewValue(tftypes.String, "server1.example.com")) ||
			!state["ip"].Equal(tftypes.NewValue(tftypes.String, fxServer1IP)) {
			t.Errorf("unexpected refreshed rDNS state: %v", state)
		}
	}
	if len(m.requests) != 2 || m.count("GET /rdns/") != 2 {
		t.Errorf("unexpected requests: %v", m.requests)
	}
}

func TestTrafficLegacyState(t *testing.T) {
	m := newMockRobot(t)
	srv := mockProtocol(t)
	for kind, ip := range map[string]string{"ip": fxServer1IP, "subnet": fxSubnetV4} {
		e, _ := m.get(kind, ip)
		for _, k := range trafficFields {
			delete(e, k)
		}
		state, diags := refreshLegacyState(t, srv, "hetznerrobot_"+kind, fmt.Sprintf(`{"ip":%q,"traffic_warnings":true,"traffic_hourly":0,"traffic_daily":1234,"traffic_monthly":42}`, ip))
		if !state["traffic_warnings"].Equal(tftypes.NewValue(tftypes.Bool, true)) ||
			!state["traffic_hourly"].Equal(tftypes.NewValue(tftypes.Number, 0)) ||
			!state["traffic_daily"].Equal(tftypes.NewValue(tftypes.Number, 1234)) ||
			!state["traffic_monthly"].Equal(tftypes.NewValue(tftypes.Number, 42)) {
			t.Errorf("lost %s traffic values: %v", kind, state)
		}
		warned := false
		for _, d := range diags {
			if d.Severity == tfprotov6.DiagnosticSeverityWarning && strings.Contains(d.Detail, "historical") {
				warned = true
			}
		}
		if !warned {
			t.Errorf("%s refresh did not flag historical values", kind)
		}
	}
	if m.count("POST ") != 0 {
		t.Errorf("unexpected requests: %v", m.requests)
	}
}

func TestOrderImportRejectsMissingIdentity(t *testing.T) {
	m := newMockRobot(t)
	srv := mockProtocol(t)
	for _, tc := range []struct {
		kind, returnedID, product string
		server                    any
	}{
		{"server", "B-other", "EX44", nil},
		{"server", "B-mock", "", nil},
		{"server_market", "B-mock", "bad", nil},
		{"server_market", "B-mock", "0", nil},
		{"server_addon", "B-mock", "additional_ipv4", nil},
		{"server_addon", "B-mock", "", int64(321)},
	} {
		m.put("order_tx", "B-mock", map[string]any{
			"id": tc.returnedID, "_kind": tc.kind, "_polls": 0, "status": "ready",
			"server_number": tc.server, "product": map[string]any{"id": tc.product},
		})
		resp, err := srv.ImportResourceState(t.Context(), &tfprotov6.ImportResourceStateRequest{
			TypeName: "hetznerrobot_" + tc.kind + "_order", ID: "B-mock",
		})
		if err != nil {
			t.Fatal(err)
		}
		rejected := false
		for _, d := range resp.Diagnostics {
			if d.Severity == tfprotov6.DiagnosticSeverityError && strings.HasPrefix(d.Summary, "Cannot import server") {
				rejected = true
			}
		}
		if !rejected || len(resp.ImportedResources) != 0 {
			t.Errorf("incomplete order %+v was not rejected cleanly: %+v", tc, resp)
		}
	}
	if m.count("POST ") != 0 {
		t.Errorf("unexpected requests: %v", m.requests)
	}
}

func readRawState(t *testing.T, srv tfprotov6.ProviderServer, kind, raw string) *tfprotov6.ReadResourceResponse {
	t.Helper()
	upgrade, err := srv.UpgradeResourceState(t.Context(), &tfprotov6.UpgradeResourceStateRequest{
		TypeName: kind, Version: 0, RawState: &tfprotov6.RawState{JSON: []byte(raw)},
	})
	if err != nil {
		t.Fatal(err)
	}
	checkDiagnostics(t, upgrade.Diagnostics)
	resp, err := srv.ReadResource(t.Context(), &tfprotov6.ReadResourceRequest{TypeName: kind, CurrentState: upgrade.UpgradedState})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// A missing Robot route, a migrated standalone box or an inaccessible parent
// is not proof that the managed object was deleted. A known inclusive BX10
// and a successful empty child list provide unambiguous counterexamples.
func TestStorageBoxMissingState(t *testing.T) {
	newMockRobot(t)
	for _, code := range []string{"DISPATCH_ERROR", "NOT_FOUND", "STORAGEBOX_NOT_FOUND", "empty"} {
		t.Run(code, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected write: %s", r.Method)
				}
				if code == "empty" {
					fmt.Fprint(w, "[]")
					return
				}
				w.WriteHeader(404)
				fmt.Fprintf(w, `{"error":{"status":404,"code":%q,"message":"missing"}}`, code)
			}))
			defer api.Close()
			t.Setenv("HETZNER_ROBOT_ENDPOINT", api.URL)
			srv := mockProtocol(t)
			schema, err := srv.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				kind, state     string
				list, inclusive bool
			}{
				{"storagebox", `{"id":123456,"product":"BX11"}`, false, false},
				{"storagebox", `{"id":123456,"product":"BX10"}`, false, true},
				{"storagebox_snapshot", `{"storagebox_id":123456,"name":"snapshot1"}`, true, false},
				{"storagebox_snapshot_plan", `{"storagebox_id":123456,"status":"enabled"}`, false, false},
				{"storagebox_subaccount", `{"storagebox_id":123456,"username":"u12345-sub1"}`, true, false},
			} {
				if code == "empty" && !tc.list {
					continue
				}
				kind := "hetznerrobot_" + tc.kind
				resp := readRawState(t, srv, kind, tc.state)
				if code == "empty" || (tc.inclusive && code == "STORAGEBOX_NOT_FOUND") {
					checkDiagnostics(t, resp.Diagnostics)
					state, err := resp.NewState.Unmarshal(schema.ResourceSchemas[kind].ValueType())
					if err != nil || !state.IsNull() {
						t.Errorf("%s should leave state: %v %v", kind, state, err)
					}
					continue
				}
				found := false
				for _, d := range resp.Diagnostics {
					if d.Severity == tfprotov6.DiagnosticSeverityError && strings.Contains(d.Detail, code) &&
						(code != "STORAGEBOX_NOT_FOUND" || strings.Contains(d.Detail, "Console")) {
						found = true
					}
				}
				if !found {
					t.Errorf("%s expected a diagnostic preserving %s for %s", kind, tc.state, code)
				}
			}
		})
	}
}

func hasDiagnostic(diags []*tfprotov6.Diagnostic, severity tfprotov6.DiagnosticSeverity, text string) bool {
	for _, d := range diags {
		if d.Severity == severity && strings.Contains(d.Detail, text) {
			return true
		}
	}
	return false
}

// These are the same child lists used by managed resources. A false empty
// result could also destroy resources that use a data source in for_each.
func TestStorageBoxChildLists(t *testing.T) {
	newMockRobot(t)
	for _, tc := range []struct {
		name, body, cause string
		status            int
	}{
		{"empty", "[]", "", 200},
		{"null", "null", "array", 200},
		{"missing key", "[{}]", "missing", 200},
		{"duplicate key", `[{"name":"same","username":"same"},{"name":"same","username":"same"}]`, "duplicate", 200},
		{"generic", "", "NOT_FOUND", 404},
		{"missing parent", "", "STORAGEBOX_NOT_FOUND", 404},
		{"missing route", "", "DISPATCH_ERROR", 404},
		{"wrong method", "", "NOT_FOUND", 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || (r.URL.Path != "/storagebox/123456/snapshot" && r.URL.Path != "/storagebox/123456/subaccount") {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				if tc.status != 200 {
					status, body := mockErr(tc.status, tc.cause, "missing")
					writeJSON(w, status, body)
					return
				}
				fmt.Fprint(w, tc.body)
			}))
			defer api.Close()
			t.Setenv("HETZNER_ROBOT_ENDPOINT", api.URL)
			srv := mockProtocol(t)
			schema, err := srv.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
			if err != nil {
				t.Fatal(err)
			}
			for _, child := range []struct{ list, kind, id string }{
				{"snapshots", "snapshot", "name"},
				{"subaccounts", "subaccount", "username"},
			} {
				kind := "hetznerrobot_storagebox_" + child.list
				resp, err := srv.ReadDataSource(t.Context(), &tfprotov6.ReadDataSourceRequest{
					TypeName: kind, Config: &tfprotov6.DynamicValue{JSON: []byte(`{"storagebox_id":123456}`)},
				})
				if err != nil {
					t.Fatal(err)
				}
				if tc.cause != "" {
					if !hasDiagnostic(resp.Diagnostics, tfprotov6.DiagnosticSeverityError, tc.cause) {
						t.Errorf("%s lost %q: %+v", kind, tc.cause, resp.Diagnostics)
					}
					resource := readRawState(t, srv, "hetznerrobot_storagebox_"+child.kind, fmt.Sprintf(`{"storagebox_id":123456,%q:"existing"}`, child.id))
					if !hasDiagnostic(resource.Diagnostics, tfprotov6.DiagnosticSeverityError, tc.cause) {
						t.Errorf("missing resource diagnostic %q for %s", tc.cause, child.kind)
					}
					continue
				}
				checkDiagnostics(t, resp.Diagnostics)
				state, err := resp.State.Unmarshal(schema.DataSourceSchemas[kind].ValueType())
				if err != nil {
					t.Fatal(err)
				}
				var attrs map[string]tftypes.Value
				if err := state.As(&attrs); err != nil {
					t.Fatal(err)
				}
				var rows []tftypes.Value
				if attrs[child.list].IsNull() || attrs[child.list].As(&rows) != nil || len(rows) != 0 {
					t.Errorf("%s expected an empty list in %v", kind, state)
				}
			}
		})
	}
}

// Both cancellation endpoints document IP_NOT_FOUND. For a different code
// seen on subnet detail reads, only that detail endpoint can confirm absence.
func TestAddressCancellationMissing(t *testing.T) {
	newMockRobot(t)
	for _, tc := range []struct {
		kind, code, detail string
		status             int
		gone               bool
	}{
		{"ip", "IP_NOT_FOUND", "", 404, true},
		{"subnet", "IP_NOT_FOUND", "", 404, true},
		{"subnet", "SUBNET_NOT_FOUND", "SUBNET_NOT_FOUND", 404, true},
		{"subnet", "SUBNET_NOT_FOUND", "present", 404, false},
		{"subnet", "SUBNET_NOT_FOUND", "DISPATCH_ERROR", 404, false},
		{"ip", "SUBNET_NOT_FOUND", "", 404, false},
		{"subnet", "NOT_FOUND", "", 404, false},
		{"subnet", "DISPATCH_ERROR", "", 404, false},
		{"subnet", "SUBNET_NOT_FOUND", "", 405, false},
		{"ip", "IP_NOT_FOUND", "", 405, false},
	} {
		t.Run(fmt.Sprintf("%s/%d/%s/%s", tc.kind, tc.status, tc.code, tc.detail), func(t *testing.T) {
			var reads, deletes, checks atomic.Int32
			path := "/" + tc.kind + "/192.0.2.0"
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == path+"/cancellation" && (r.Method == "GET" || r.Method == "DELETE") {
					if r.Method == "GET" {
						reads.Add(1)
					} else {
						deletes.Add(1)
					}
					status, body := mockErr(tc.status, tc.code, "not found")
					writeJSON(w, status, body)
					return
				}
				if tc.detail == "" || r.URL.Path != path || r.Method != "GET" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(400)
					return
				}
				checks.Add(1)
				if tc.detail == "present" {
					fmt.Fprint(w, `{"subnet":{"ip":"192.0.2.0","mask":29}}`)
					return
				}
				status, body := mockErr(404, tc.detail, "not found")
				writeJSON(w, status, body)
			}))
			defer api.Close()
			t.Setenv("HETZNER_ROBOT_ENDPOINT", api.URL)
			srv := mockProtocol(t)
			kind := "hetznerrobot_" + tc.kind + "_cancellation"
			const raw = `{"ip":"192.0.2.0","cancellation_date":"now","cancelled":true}`
			read := readRawState(t, srv, kind, raw)
			absent := &tfprotov6.DynamicValue{JSON: []byte("null")}
			del, err := srv.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
				TypeName: kind, Config: absent, PriorState: &tfprotov6.DynamicValue{JSON: []byte(raw)}, PlannedState: absent,
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, diags := range [][]*tfprotov6.Diagnostic{read.Diagnostics, del.Diagnostics} {
				if tc.gone {
					checkDiagnostics(t, diags)
				} else if !hasDiagnostic(diags, tfprotov6.DiagnosticSeverityError, tc.code) ||
					tc.detail == "DISPATCH_ERROR" && !hasDiagnostic(diags, tfprotov6.DiagnosticSeverityError, tc.detail) {
					t.Errorf("lost API error for %s: %+v", tc.code, diags)
				}
			}
			if tc.gone {
				schema, err := srv.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
				if err != nil {
					t.Fatal(err)
				}
				state, err := read.NewState.Unmarshal(schema.ResourceSchemas[kind].ValueType())
				if err != nil || state.IsNull() {
					t.Errorf("completed cancellation must remain in state: %v %v", state, err)
				}
			}
			var wantChecks int32
			if tc.detail != "" {
				wantChecks = 2
			}
			if reads.Load() != 1 || deletes.Load() != 1 || checks.Load() != wantChecks {
				t.Errorf("got %d reads, %d deletes and %d detail checks, want 1, 1, %d", reads.Load(), deletes.Load(), checks.Load(), wantChecks)
			}
		})
	}
}
