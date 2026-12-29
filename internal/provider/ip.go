package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kirchDev/terraform-provider-hetznerrobot/internal/client"
)

// --- traffic warnings, shared by single IPs and subnets ---

// trafficSettings are the four writable fields of an IP and of a subnet.
type trafficSettings struct {
	TrafficWarnings types.Bool  `tfsdk:"traffic_warnings"`
	TrafficHourly   types.Int64 `tfsdk:"traffic_hourly"`
	TrafficDaily    types.Int64 `tfsdk:"traffic_daily"`
	TrafficMonthly  types.Int64 `tfsdk:"traffic_monthly"`
}

type apiTraffic struct {
	TrafficWarnings *bool          `json:"traffic_warnings"`
	TrafficHourly   client.FlexInt `json:"traffic_hourly"`
	TrafficDaily    client.FlexInt `json:"traffic_daily"`
	TrafficMonthly  client.FlexInt `json:"traffic_monthly"`
}

func (t *trafficSettings) fill(a apiTraffic) {
	t.TrafficWarnings = types.BoolPointerValue(a.TrafficWarnings)
	t.TrafficHourly = flexInt(a.TrafficHourly)
	t.TrafficDaily = flexInt(a.TrafficDaily)
	t.TrafficMonthly = flexInt(a.TrafficMonthly)
}

// A partial response still contains real values, including false and zero.
// Read has no access to configuration. Clearing a missing, previously managed
// field would plan a write to a retired setting on every refresh. A fresh
// import and a data source have no history and leave the field null.
func retainTrafficValue[T attr.Value](field string, value *T, prior T, kept *[]string) {
	if (*value).IsNull() && !prior.IsNull() && !prior.IsUnknown() {
		*value = prior
		*kept = append(*kept, field)
	}
}

func (t *trafficSettings) retainHistory(prior trafficSettings, diags *diag.Diagnostics) {
	var kept []string
	retainTrafficValue("traffic_warnings", &t.TrafficWarnings, prior.TrafficWarnings, &kept)
	retainTrafficValue("traffic_hourly", &t.TrafficHourly, prior.TrafficHourly, &kept)
	retainTrafficValue("traffic_daily", &t.TrafficDaily, prior.TrafficDaily, &kept)
	retainTrafficValue("traffic_monthly", &t.TrafficMonthly, prior.TrafficMonthly, &kept)
	if len(kept) != 0 {
		diags.AddWarning("Traffic warnings are no longer reported",
			"Robot omitted "+strings.Join(kept, ", ")+". The retained values are historical. "+
				"Switch to the corresponding data source and remove the resource block. This only forgets the address.")
	}
}

func (t trafficSettings) form() url.Values {
	f := url.Values{}
	formBool(f, "traffic_warnings", t.TrafficWarnings)
	formInt(f, "traffic_hourly", t.TrafficHourly)
	formInt(f, "traffic_daily", t.TrafficDaily)
	formInt(f, "traffic_monthly", t.TrafficMonthly)
	return f
}

func (a apiTraffic) reported() url.Values {
	var current trafficSettings
	current.fill(a)
	return current.form()
}

// Send the still-supported settings together. An unchanged historical value
// may survive in the plan via UseStateForUnknown but must never be posted.
// Reject a new or changed unsupported setting before making any change.
func (t trafficSettings) formFor(a apiTraffic, prior trafficSettings) (url.Values, error) {
	form, live, old := t.form(), a.reported(), prior.form()
	changed := false
	for _, field := range trafficFields {
		if !form.Has(field) {
			continue
		}
		if live.Has(field) {
			changed = changed || form.Get(field) != live.Get(field)
			continue
		}
		if !old.Has(field) || form.Get(field) != old.Get(field) {
			return nil, fmt.Errorf("this address no longer reports traffic warnings for %s. Remove the setting and read the address with the corresponding data source", field)
		}
		form.Del(field)
	}
	if !changed {
		return nil, nil
	}
	return form, nil
}

// The endpoint may change between preflight and read-back. Do not silently
// claim that an unconfirmed write succeeded or return an inconsistent state.
func (a apiTraffic) checkApplied(sent url.Values) error {
	live := a.reported()
	for _, field := range trafficFields {
		if sent.Has(field) && (!live.Has(field) || live.Get(field) != sent.Get(field)) {
			return fmt.Errorf("could not confirm %s after applying traffic warnings. Check the current values in Robot and remove settings it no longer reports", field)
		}
	}
	return nil
}

var trafficFields = []string{"traffic_warnings", "traffic_hourly", "traffic_daily", "traffic_monthly"}

// Hetzner removes traffic limits and warnings from the Robot webservice on
// 2027-01-12: POST /ip/{ip} and POST /subnet/{net-ip} go away, and the four
// fields disappear from every IP and subnet response. Until then they keep
// working; the messages below warn whoever still sets or reads them.
const (
	trafficCutoff = "2027-01-12"

	trafficDeprecation = "Hetzner removes traffic warnings from the Robot webservice on " + trafficCutoff +
		". Remove this argument from the configuration; it will be removed in the next breaking release."
	trafficDSDeprecation = "Hetzner removes traffic warnings from the Robot webservice on " + trafficCutoff +
		". The attribute is null when Robot omits it and will be removed in the next breaking release."
	trafficDSNote = "\n\n~> Hetzner removes traffic warnings on " + trafficCutoff +
		". Each deprecated `traffic_*` attribute is `null` when omitted by Robot."
)

// trafficDeprecationNote is the callout a schema description carries for the
// shutdown, so the rendered docs show it as well as plan and apply.
func trafficDeprecationNote(what string) string {
	return "\n\n~> **Deprecated:** Hetzner removes traffic warnings from the Robot webservice on " + trafficCutoff +
		". Pin an exact version until the resource has left state. Before the cutoff, `= 0.2.0` supports " +
		"migration while Robot still returns all four fields. Once any field is missing or the cutoff arrives, " +
		"remove all four `traffic_*` arguments and references. Before refreshing or applying, pin the exact " +
		"published version of this transition release. It preserves missing values in existing state with " +
		"a warning and rejects new or changed values for missing fields before writing. It cannot recover " +
		"values that v0.2.0 already replaced with `false` or `null`. " + what
}

func trafficAttrs() map[string]schema.Attribute {
	warnings := optBool("Whether Robot sends traffic warnings.")
	hourly := optInt("Hourly traffic limit in MB that triggers a warning.")
	daily := optInt("Daily traffic limit in MB that triggers a warning.")
	monthly := optInt("Monthly traffic limit in GB that triggers a warning.")
	warnings.DeprecationMessage = trafficDeprecation
	hourly.DeprecationMessage = trafficDeprecation
	daily.DeprecationMessage = trafficDeprecation
	monthly.DeprecationMessage = trafficDeprecation
	return map[string]schema.Attribute{
		"traffic_warnings": warnings,
		"traffic_hourly":   hourly,
		"traffic_daily":    daily,
		"traffic_monthly":  monthly,
	}
}

func trafficDSAttrs() map[string]dschema.Attribute {
	warnings := dsBool("Whether Robot sends traffic warnings.")
	hourly := dsInt("Hourly traffic limit in MB.")
	daily := dsInt("Daily traffic limit in MB.")
	monthly := dsInt("Monthly traffic limit in GB.")
	warnings.DeprecationMessage = trafficDSDeprecation
	hourly.DeprecationMessage = trafficDSDeprecation
	daily.DeprecationMessage = trafficDSDeprecation
	monthly.DeprecationMessage = trafficDSDeprecation
	return map[string]dschema.Attribute{
		"traffic_warnings": warnings,
		"traffic_hourly":   hourly,
		"traffic_daily":    daily,
		"traffic_monthly":  monthly,
	}
}

func mergeAttrs[T any](maps ...map[string]T) map[string]T {
	out := map[string]T{}
	for _, m := range maps {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// ===================== single IP =====================

var (
	_ resource.Resource                = (*ipResource)(nil)
	_ resource.ResourceWithImportState = (*ipResource)(nil)
)

// NewIPResource adopts a single IP address and manages its traffic warnings.
func NewIPResource() resource.Resource { return &ipResource{} }

type ipResource struct{ resourceBase }

// apiIP is GET /ip/{ip}; the list (GET /ip) lacks gateway, mask and broadcast.
type apiIP struct {
	apiTraffic
	IP           string            `json:"ip"`
	Gateway      client.FlexString `json:"gateway"`
	Mask         client.FlexInt    `json:"mask"`
	Broadcast    client.FlexString `json:"broadcast"`
	ServerIP     client.FlexString `json:"server_ip"`
	ServerNumber client.FlexInt    `json:"server_number"`
	Locked       bool              `json:"locked"`
	SeparateMAC  client.FlexString `json:"separate_mac"`
}

// ipBaseModel holds what both the single read and the list deliver.
type ipBaseModel struct {
	trafficSettings
	IP           types.String `tfsdk:"ip"`
	ServerIP     types.String `tfsdk:"server_ip"`
	ServerNumber types.Int64  `tfsdk:"server_number"`
	Locked       types.Bool   `tfsdk:"locked"`
	SeparateMAC  types.String `tfsdk:"separate_mac"`
}

func (m *ipBaseModel) fill(a apiIP) {
	m.trafficSettings.fill(a.apiTraffic)
	m.IP = types.StringValue(a.IP)
	m.ServerIP = flexStr(a.ServerIP)
	m.ServerNumber = flexInt(a.ServerNumber)
	m.Locked = types.BoolValue(a.Locked)
	m.SeparateMAC = flexStr(a.SeparateMAC)
}

type ipModel struct {
	ipBaseModel
	Gateway   types.String `tfsdk:"gateway"`
	Mask      types.Int64  `tfsdk:"mask"`
	Broadcast types.String `tfsdk:"broadcast"`
}

func (m *ipModel) fill(a apiIP) {
	m.ipBaseModel.fill(a)
	m.Gateway = flexStr(a.Gateway)
	m.Mask = flexInt(a.Mask)
	m.Broadcast = flexStr(a.Broadcast)
}

func ipPath(ip string) string { return "/ip/" + escape(ip) }

func readIP(ctx context.Context, c *client.Client, ip string) (apiIP, error) {
	got, err := client.GetObject[apiIP](ctx, c, ipPath(ip), "ip", nil)
	if err == nil && got.IP == "" {
		return got, fmt.Errorf("missing IP address in the Robot response for %q", ip)
	}
	return got, err
}

func (r *ipResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ip"
}

func (r *ipResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A single IPv4 address of a server, adopted to manage its traffic warnings. IPs cannot be " +
			"created here (order one with `hetznerrobot_server_addon_order`). Destroying the resource only forgets the IP; " +
			"cancel it with `hetznerrobot_ip_cancellation`. A server's IPv6 addresses are a /64 subnet: manage their " +
			"traffic warnings with `hetznerrobot_subnet`." +
			trafficDeprecationNote("The next breaking release drops this resource. Read the IP with the "+
				"`hetznerrobot_ip` data source, remove the resource block, review the plan and apply before "+
				"upgrading. Removing the resource only forgets the IP."),
		DeprecationMessage: "Hetzner removes traffic warnings, the only setting of this resource, from the Robot webservice on " +
			trafficCutoff + ". Use the hetznerrobot_ip data source instead, and remove the resource block before upgrading to the " +
			"release that drops it — removing it only forgets the IP.",
		Attributes: mergeAttrs(trafficAttrs(), map[string]schema.Attribute{
			"ip":            reqStrNew("The IP address."),
			"gateway":       stableStr("Gateway."),
			"mask":          stableInt("Prefix length of the network the IP sits in."),
			"broadcast":     stableStr("Broadcast address."),
			"server_ip":     stableStr("Main IP address of the server the IP belongs to."),
			"server_number": stableInt("Server the IP belongs to."),
			"locked":        computedBool("Whether the IP is locked."),
			"separate_mac":  computedStr("Separate MAC address, if one is set (see `hetznerrobot_ip_mac`)."),
		}),
	}
}

func (r *ipResource) apply(ctx context.Context, plan *ipModel, prior trafficSettings) error {
	ip := plan.IP.ValueString()
	got, err := readIP(ctx, r.client, ip)
	if err != nil {
		return err
	}
	form, err := plan.formFor(got.apiTraffic, prior)
	if err != nil {
		return err
	}
	if len(form) > 0 {
		if _, err := client.SendObject[apiIP](ctx, r.client, http.MethodPost, ipPath(ip), "ip", form); err != nil {
			return err
		}
		got, err = readIP(ctx, r.client, ip)
		if err != nil {
			return err
		}
		if err := got.checkApplied(form); err != nil {
			return err
		}
	}
	plan.fill(got)
	return nil
}

func (r *ipResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan ipModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.apply(ctx, &plan, trafficSettings{}); err != nil {
		resp.Diagnostics.AddError("Error updating IP traffic warnings", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *ipResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state ipModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := readIP(ctx, r.client, state.IP.ValueString())
	if client.NotFound(err, "IP_NOT_FOUND") {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading IP", err.Error())
		return
	}
	prior := state.trafficSettings
	state.fill(got)
	state.retainHistory(prior, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *ipResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state ipModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.apply(ctx, &plan, state.trafficSettings); err != nil {
		resp.Diagnostics.AddError("Error updating IP traffic warnings", err.Error())
		return
	}
	plan.retainHistory(state.trafficSettings, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete only forgets the IP; cancelling it is hetznerrobot_ip_cancellation.
func (r *ipResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (r *ipResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("ip"), req, resp)
}

// ===================== separate MAC of a single IP =====================

var (
	_ resource.Resource                = (*ipMACResource)(nil)
	_ resource.ResourceWithImportState = (*ipMACResource)(nil)
)

// NewIPMACResource generates a separate MAC address for a single IP.
func NewIPMACResource() resource.Resource { return &ipMACResource{} }

type ipMACResource struct{ resourceBase }

type apiIPMAC struct {
	IP  string            `json:"ip"`
	MAC client.FlexString `json:"mac"`
}

type ipMACModel struct {
	IP  types.String `tfsdk:"ip"`
	MAC types.String `tfsdk:"mac"`
}

func ipMACPath(ip string) string { return ipPath(ip) + "/mac" }

func (r *ipMACResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ip_mac"
}

func (r *ipMACResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A separate MAC address for a single additional IP — needed to bridge it to a virtual machine. " +
			"Robot generates the address; destroying the resource removes it again. Limited to 10 changes per hour.",
		Attributes: map[string]schema.Attribute{
			"ip":  reqStrNew("The IP address."),
			"mac": stableStr("The generated MAC address."),
		},
	}
}

func (r *ipMACResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan ipMACModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := client.SendObject[apiIPMAC](ctx, r.client, http.MethodPut, ipMACPath(plan.IP.ValueString()), "mac", url.Values{})
	if err != nil {
		resp.Diagnostics.AddError("Error generating separate MAC address", err.Error())
		return
	}
	plan.MAC = flexStr(got.MAC)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *ipMACResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state ipMACModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := client.GetObject[apiIPMAC](ctx, r.client, ipMACPath(state.IP.ValueString()), "mac", nil)
	if client.NotFound(err, "IP_NOT_FOUND", "MAC_NOT_FOUND", "MAC_NOT_AVAILABLE") { // MAC_NOT_FOUND, MAC_NOT_AVAILABLE or IP_NOT_FOUND
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading separate MAC address", err.Error())
		return
	}
	if !got.MAC.Valid {
		resp.State.RemoveResource(ctx)
		return
	}
	state.MAC = flexStr(got.MAC)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never called: the only argument forces replacement.
func (r *ipMACResource) Update(context.Context, resource.UpdateRequest, *resource.UpdateResponse) {}

func (r *ipMACResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state ipMACModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Send(ctx, http.MethodDelete, ipMACPath(state.IP.ValueString()), nil, nil)
	if err != nil && !client.NotFound(err, "IP_NOT_FOUND", "MAC_NOT_AVAILABLE") && !client.Conflict(err, "MAC_NOT_FOUND") {
		resp.Diagnostics.AddError("Error removing separate MAC address", err.Error())
	}
}

func (r *ipMACResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("ip"), req, resp)
}

// ===================== data sources =====================

func ipBaseDSAttrs() map[string]dschema.Attribute {
	return mergeAttrs(trafficDSAttrs(), map[string]dschema.Attribute{
		"ip":            dsStr("The IP address."),
		"server_ip":     dsStr("Main IP address of the server the IP belongs to."),
		"server_number": dsInt("Server the IP belongs to."),
		"locked":        dsBool("Whether the IP is locked."),
		"separate_mac":  dsStr("Separate MAC address, if one is set."),
	})
}

// NewIPDataSource reads one single IP address.
func NewIPDataSource() datasource.DataSource { return &ipDataSource{} }

type ipDataSource struct{ dataSourceBase }

func (d *ipDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ip"
}

func (d *ipDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Reads one single IPv4 address of the account. IPv6 addresses are subnets — see `hetznerrobot_subnet`." + trafficDSNote,
		Attributes: with(ipBaseDSAttrs(), map[string]dschema.Attribute{
			"ip":        dsRequiredStr("The IP address."),
			"gateway":   dsStr("Gateway."),
			"mask":      dsInt("Prefix length of the network the IP sits in."),
			"broadcast": dsStr("Broadcast address."),
		}),
	}
}

func (d *ipDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg ipModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := readIP(ctx, d.client, cfg.IP.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading IP", err.Error())
		return
	}
	cfg.fill(got)
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}

// NewIPsDataSource lists the single IP addresses of the account or a server.
func NewIPsDataSource() datasource.DataSource { return &ipsDataSource{} }

type ipsDataSource struct{ dataSourceBase }

type ipsModel struct {
	ServerIP types.String  `tfsdk:"server_ip"`
	IPs      []ipBaseModel `tfsdk:"ips"`
}

func (d *ipsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ips"
}

func (d *ipsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Lists the single IPv4 addresses of the account, or of one server. IPv6 addresses are subnets — see `hetznerrobot_subnets`." + trafficDSNote,
		Attributes: map[string]dschema.Attribute{
			"server_ip": dsOptionalStr("Main IP address of a server; only its IPs are listed."),
			"ips":       dsList("The IP addresses.", ipBaseDSAttrs()),
		},
	}
}

func (d *ipsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg ipsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	query := url.Values{}
	formStr(query, "server_ip", cfg.ServerIP)
	list, err := client.GetList[apiIP](ctx, d.client, "/ip", "ip", query)
	if err != nil {
		resp.Diagnostics.AddError("Error listing IPs", err.Error())
		return
	}
	cfg.IPs = make([]ipBaseModel, len(list))
	for i, a := range list {
		cfg.IPs[i].fill(a)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}

// NewIPMACDataSource reads the separate MAC and whether Robot can assign one.
func NewIPMACDataSource() datasource.DataSource { return &ipMACDataSource{} }

type ipMACDataSource struct{ dataSourceBase }

type ipMACDSModel struct {
	ipMACModel
	Available types.Bool `tfsdk:"available"`
}

func (d *ipMACDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ip_mac"
}

func (d *ipMACDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Checks whether a single IP supports a separate MAC address and reads the current assignment. " +
			"The IP must exist. This lookup never generates a MAC address.",
		Attributes: map[string]dschema.Attribute{
			"ip":        dsRequiredStr("The IP address."),
			"available": dsBool("Whether this IP supports a separate MAC, including when one is already assigned."),
			"mac":       dsStr("The separate MAC address, or `null` if none is assigned or supported."),
		},
	}
}

func (d *ipMACDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg ipMACDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := client.GetObject[apiIPMAC](ctx, d.client, ipMACPath(cfg.IP.ValueString()), "mac", nil)
	if err != nil && !client.NotFound(err, "MAC_NOT_FOUND", "MAC_NOT_AVAILABLE") {
		resp.Diagnostics.AddError("Error reading separate MAC address", err.Error())
		return
	}
	cfg.Available = types.BoolValue(!client.HasCode(err, "MAC_NOT_AVAILABLE"))
	cfg.MAC = flexStr(got.MAC)
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}
