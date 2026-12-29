package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kirchDev/terraform-provider-hetznerrobot/internal/client"
)

// Hetzner removes traffic warnings on 2027-01-12: every place that sets or
// reads them must carry a deprecation that names the date.
func TestTrafficWarningsDeprecated(t *testing.T) {
	ctx := context.Background()

	for name, r := range map[string]resource.Resource{
		"hetznerrobot_ip":     NewIPResource(),
		"hetznerrobot_subnet": NewSubnetResource(),
	} {
		var resp resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &resp)
		if !strings.Contains(resp.Schema.DeprecationMessage, trafficCutoff) {
			t.Errorf("%s: resource deprecation %q does not name %s", name, resp.Schema.DeprecationMessage, trafficCutoff)
		}
		if !strings.Contains(resp.Schema.MarkdownDescription, "**Deprecated:**") {
			t.Errorf("%s: description carries no deprecation callout", name)
		}
		for _, f := range trafficFields {
			if msg := resp.Schema.Attributes[f].GetDeprecationMessage(); !strings.Contains(msg, trafficCutoff) {
				t.Errorf("%s.%s: deprecation %q does not name %s", name, f, msg, trafficCutoff)
			}
		}
	}

	// The list data sources nest the fields one level down.
	for name, c := range map[string]struct {
		ds     datasource.DataSource
		nested string
	}{
		"hetznerrobot_ip":      {NewIPDataSource(), ""},
		"hetznerrobot_subnet":  {NewSubnetDataSource(), ""},
		"hetznerrobot_ips":     {NewIPsDataSource(), "ips"},
		"hetznerrobot_subnets": {NewSubnetsDataSource(), "subnets"},
	} {
		var resp datasource.SchemaResponse
		c.ds.Schema(ctx, datasource.SchemaRequest{}, &resp)
		attrs := resp.Schema.Attributes
		if c.nested != "" {
			attrs = attrs[c.nested].(dschema.ListNestedAttribute).NestedObject.Attributes
		}
		for _, f := range trafficFields {
			if msg := attrs[f].GetDeprecationMessage(); !strings.Contains(msg, trafficCutoff) {
				t.Errorf("data.%s.%s: deprecation %q does not name %s", name, f, msg, trafficCutoff)
			}
		}
	}
}

func TestTrafficWireValues(t *testing.T) {
	for _, tc := range []struct {
		body string
		want trafficSettings
	}{
		{`{}`, trafficSettings{}},
		{`{"traffic_warnings":null,"traffic_hourly":null}`, trafficSettings{}},
		{`{"traffic_warnings":false}`, trafficSettings{TrafficWarnings: types.BoolValue(false)}},
		{`{"traffic_hourly":0,"traffic_daily":"123"}`, trafficSettings{TrafficHourly: types.Int64Value(0), TrafficDaily: types.Int64Value(123)}},
	} {
		var got apiTraffic
		if err := json.Unmarshal([]byte(tc.body), &got); err != nil {
			t.Fatal(err)
		}
		var values trafficSettings
		values.fill(got)
		if values != tc.want {
			t.Errorf("%s decoded as %+v, want %+v", tc.body, values, tc.want)
		}
	}
}

// A successful GET without the four fields is the retirement signal. A failed
// GET or POST is still an error, even if a generic 404 or 405 comes back.
func TestIPTrafficAPIErrors(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, status := range []int{404, 405} {
			t.Run(fmt.Sprintf("%s%d", method, status), func(t *testing.T) {
				s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == method {
						w.WriteHeader(status)
						fmt.Fprintf(w, `{"error":{"status":%d,"code":"DISPATCH_ERROR","message":"unexpected route"}}`, status)
						return
					}
					if r.Method != http.MethodGet {
						t.Errorf("unexpected %s after failed preflight", r.Method)
					}
					fmt.Fprint(w, `{"ip":{"ip":"192.0.2.1","traffic_warnings":false}}`)
				}))
				defer s.Close()
				r := &ipResource{}
				r.client = client.New(s.URL, mockUser, mockPassword, "test")
				var plan ipModel
				plan.IP = types.StringValue("192.0.2.1")
				plan.TrafficWarnings = types.BoolValue(true)
				if err := r.apply(t.Context(), &plan, trafficSettings{}); !client.HasCode(err, "DISPATCH_ERROR") {
					t.Fatalf("expected Robot error, got %v", err)
				}
			})
		}
	}
}

func TestTrafficWriteLosesField(t *testing.T) {
	for _, kind := range []string{"ip", "subnet"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if n == 1 && r.Method == http.MethodGet {
					fmt.Fprintf(w, `{"%s":{"ip":"192.0.2.1","traffic_daily":100,"traffic_warnings":false}}`, kind)
					return
				}
				if n == 2 && (r.Method != http.MethodPost || r.FormValue("traffic_daily") != "1234") {
					t.Errorf("unexpected write: %s %v", r.Method, r.Form)
				}
				fmt.Fprintf(w, `{"%s":{"ip":"192.0.2.1","traffic_warnings":false}}`, kind)
			}))
			defer s.Close()
			c := client.New(s.URL, mockUser, mockPassword, "test")
			var err error
			if kind == "ip" {
				r := &ipResource{resourceBase{client: c}}
				var plan ipModel
				plan.IP = types.StringValue("192.0.2.1")
				plan.TrafficDaily = types.Int64Value(1234)
				err = r.apply(t.Context(), &plan, trafficSettings{})
			} else {
				r := &subnetResource{resourceBase{client: c}}
				var plan subnetModel
				plan.IP = types.StringValue("192.0.2.1")
				plan.TrafficDaily = types.Int64Value(1234)
				err = r.apply(t.Context(), &plan, trafficSettings{})
			}
			if err == nil || !strings.Contains(err.Error(), "could not confirm traffic_daily") || calls.Load() != 3 {
				t.Errorf("unconfirmed traffic change after %d calls: %v", calls.Load(), err)
			}
		})
	}
}
