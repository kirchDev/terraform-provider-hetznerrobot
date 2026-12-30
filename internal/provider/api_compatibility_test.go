package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kirchDev/terraform-provider-hetznerrobot/internal/client"
)

func TestServerCancellationReservation(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"reserved":true}`, true},
		{`{"reservation":true}`, true},
		{`{"reserved":false,"reservation":true}`, false},
		{`{"reserved":null,"reservation":true}`, true},
		{`{}`, false},
	} {
		var got apiCancellation
		if err := json.Unmarshal([]byte(tc.body), &got); err != nil {
			t.Fatal(err)
		}
		var model serverCancellationModel
		model.fill(got)
		if model.Reserved != types.BoolValue(tc.want) || model.ReserveLocation.ValueBool() != tc.want {
			t.Errorf("%s imported as reserved=%s, reserve_location=%s", tc.body, model.Reserved, model.ReserveLocation)
		}
	}
}

func TestStorageBoxDeprecation(t *testing.T) {
	check := func(name, msg, desc string) {
		t.Helper()
		for _, text := range []string{msg, desc} {
			for _, term := range []string{"BX10", "Hetzner Console API", "hcloud"} {
				if !strings.Contains(text, term) {
					t.Errorf("%s missing %s in %q", name, term, text)
				}
			}
		}
	}
	ctx := t.Context()
	p := New("test")()
	var resources, sources int
	for _, newResource := range p.Resources(ctx) {
		r := newResource()
		var meta resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "hetznerrobot"}, &meta)
		if strings.HasPrefix(meta.TypeName, "hetznerrobot_storagebox") {
			resources++
			var resp resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &resp)
			check(meta.TypeName, resp.Schema.DeprecationMessage, resp.Schema.MarkdownDescription)
		}
	}
	for _, newSource := range p.DataSources(ctx) {
		d := newSource()
		var meta datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "hetznerrobot"}, &meta)
		if strings.HasPrefix(meta.TypeName, "hetznerrobot_storagebox") {
			sources++
			var resp datasource.SchemaResponse
			d.Schema(ctx, datasource.SchemaRequest{}, &resp)
			check(meta.TypeName, resp.Schema.DeprecationMessage, resp.Schema.MarkdownDescription)
		}
	}
	if resources != 4 || sources != 5 {
		t.Errorf("checked %d resources and %d data sources", resources, sources)
	}
}

func TestFirewallRuleEnvelopes(t *testing.T) {
	for _, raw := range []string{"[]", "[ ]", "{}", "{  }", `{"input":[],"output":[]}`, `{"input":[{"action":"accept"}]}`} {
		var rules apiFirewallRules
		if err := json.Unmarshal([]byte(raw), &rules); err != nil {
			t.Errorf("valid rules %s: %v", raw, err)
		}
	}
	for _, raw := range []string{"null", "false", `"oops"`, `[{"action":"accept"}]`, `{"unknown":[]}`, `{"input":[{}]}`} {
		var rules apiFirewallRules
		if err := json.Unmarshal([]byte(raw), &rules); err == nil {
			t.Errorf("accepted malformed rules %s", raw)
		}
	}
}

func TestStorageBoxLinkedServerResponses(t *testing.T) {
	const one = `{"storagebox":{"id":123456,"linked_server":321}}`
	for _, tc := range []struct {
		name, body    string
		status, count int
		wantError     bool
	}{
		{"filtered example", one, 200, 1, false},
		{"array", "[" + one + "]", 200, 1, false},
		{"empty", "[]", 200, 0, false},
		{"no matching box", `{"error":{"code":"STORAGEBOX_NOT_FOUND","status":404}}`, 404, 0, false},
		{"dispatch", `{"error":{"code":"DISPATCH_ERROR","status":404}}`, 404, 0, true},
		{"malformed", `{"other":{}}`, 200, 0, true},
		{"missing id", `{"storagebox":{"linked_server":321}}`, 200, 0, true},
		{"wrong server", `{"storagebox":{"id":1,"linked_server":421}}`, 200, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/storagebox" || r.URL.Query().Get("linked_server") != "321" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.String())
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer s.Close()
			c := client.New(s.URL, mockUser, mockPassword, "test")
			got, err := listStorageBoxes(t.Context(), c, url.Values{"linked_server": {"321"}})
			if (err != nil) != tc.wantError || len(got) != tc.count || len(got) > 0 && got[0].ID != 123456 {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
}

func TestFirewallMailRuleOwnership(t *testing.T) {
	const v4 = `{"name":"Block mail ports","ip_version":"ipv4","protocol":"tcp","dst_port":"25,465","action":"discard"}`
	v6 := strings.Replace(v4, "ipv4", "ipv6", 1)
	pair := v4 + "," + v6
	const allow = `{"action":"accept"}`
	for _, tc := range []struct {
		name, output string
		drop         int
	}{
		{"locked", pair, 2},
		{"reverse order", v6 + "," + v4, 2},
		{"single", v4, 0},
		{"same family", v4 + "," + v4, 0},
		{"different name", strings.Replace(pair, "Block", "Other", 1), 0},
		{"different action", strings.Replace(pair, "discard", "accept", 1), 0},
		{"different protocol", strings.Replace(pair, "tcp", "udp", 1), 0},
		{"other ports", strings.Replace(pair, "25,465", "25", 1), 0},
		{"restricted", strings.Replace(pair, "{", `{"src_port":"80",`, 1), 0},
		{"not leading", allow + "," + pair, 0},
		{"later copies", pair + "," + pair + "," + allow, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rules apiFirewallRules
			if err := json.Unmarshal([]byte(`{"output":[`+tc.output+`]}`), &rules); err != nil {
				t.Fatal(err)
			}
			model := firewallModel{MailRuleOwner: types.StringValue("hetzner")}
			model.fill(apiFirewall{Rules: &rules})
			if !model.OutputRules.Equal(firewallRulesList(rules.Output[tc.drop:])) {
				t.Errorf("unexpected managed rules: %s", model.OutputRules)
			}
		})
	}
}
