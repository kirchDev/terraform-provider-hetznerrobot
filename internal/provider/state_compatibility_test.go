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

func hasDiagnostic(diags []*tfprotov6.Diagnostic, severity tfprotov6.DiagnosticSeverity, text string) bool {
	for _, d := range diags {
		if d.Severity == severity && strings.Contains(d.Detail, text) {
			return true
		}
	}
	return false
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
