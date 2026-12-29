package provider

import (
	"fmt"
	"strings"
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
