package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

var trafficFields = []string{"traffic_warnings", "traffic_hourly", "traffic_daily", "traffic_monthly"}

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
