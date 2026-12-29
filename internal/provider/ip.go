package provider

import (
	"context"
	"net/http"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kirchDev/terraform-provider-hetznerrobot/internal/client"
)

// ===================== single IP =====================

// apiIP is GET /ip/{ip}; the list (GET /ip) lacks gateway, mask and broadcast.
type apiIP struct {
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
	IP           types.String `tfsdk:"ip"`
	ServerIP     types.String `tfsdk:"server_ip"`
	ServerNumber types.Int64  `tfsdk:"server_number"`
	Locked       types.Bool   `tfsdk:"locked"`
	SeparateMAC  types.String `tfsdk:"separate_mac"`
}

func (m *ipBaseModel) fill(a apiIP) {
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
	return client.GetObject[apiIP](ctx, c, ipPath(ip), "ip", nil)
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
	if client.NotFound(err) { // MAC_NOT_FOUND, MAC_NOT_AVAILABLE or IP_NOT_FOUND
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
	if err != nil && !client.NotFound(err) && !client.HasCode(err, "MAC_NOT_FOUND") {
		resp.Diagnostics.AddError("Error removing separate MAC address", err.Error())
	}
}

func (r *ipMACResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("ip"), req, resp)
}

// ===================== data sources =====================

func ipBaseDSAttrs() map[string]dschema.Attribute {
	return map[string]dschema.Attribute{
		"ip":            dsStr("The IP address."),
		"server_ip":     dsStr("Main IP address of the server the IP belongs to."),
		"server_number": dsInt("Server the IP belongs to."),
		"locked":        dsBool("Whether the IP is locked."),
		"separate_mac":  dsStr("Separate MAC address, if one is set."),
	}
}

// NewIPDataSource reads one single IP address.
func NewIPDataSource() datasource.DataSource { return &ipDataSource{} }

type ipDataSource struct{ dataSourceBase }

func (d *ipDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ip"
}

func (d *ipDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Reads one single IPv4 address of the account. IPv6 addresses are subnets — see `hetznerrobot_subnet`.",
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
		MarkdownDescription: "Lists the single IPv4 addresses of the account, or of one server. IPv6 addresses are subnets — see `hetznerrobot_subnets`.",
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
