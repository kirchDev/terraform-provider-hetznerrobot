package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kirchDev/terraform-provider-hetznerrobot/internal/client"
)

var (
	_ resource.Resource                = (*vswitchResource)(nil)
	_ resource.ResourceWithImportState = (*vswitchResource)(nil)
)

// vswitchTimeout bounds the wait for servers to join or leave a vSwitch.
const vswitchTimeout = 10 * time.Minute

const vswitchMembershipNote = "\n\n~> Use either an explicit `servers` set on `hetznerrobot_vswitch` " +
	"or individual `hetznerrobot_vswitch_server` resources. An empty set detaches every server. " +
	"Do not mix the two, even with `ignore_changes = [servers]`. This can keep the full set in the plan " +
	"even when you omit `servers`.\n\n" +
	"Switch owners in two steps to avoid an interruption. Separate provider configurations, including aliases, " +
	"use different clients and share neither locks nor detach confirmations. Switching in one apply can cause " +
	"a conflict or leave a server disconnected until a second apply, even if the first succeeds.\n\n" +
	"**To individual memberships** — omit `servers` and apply. Then add one resource per existing attachment " +
	"and import each as `<vswitch_id>/<server_number>` before applying again.\n\n" +
	"**Back to a complete set** — keep `servers` omitted and replace the membership resources with `removed` " +
	"blocks using `lifecycle { destroy = false }`. Check the plan for forget operations only and apply. " +
	"Once the individual bindings have left state, remove those blocks and set `servers` to the full list. " +
	"Review the plan before applying.\n\n" +
	"Robot limits [vSwitch detail reads](https://robot.hetzner.com/doc/webservice/en.html#get-vswitch-vswitch-id) " +
	"to 500 per hour and attachment and detachment requests to 100 each per hour. Each individual membership " +
	"reads the entire vSwitch on refresh. Preflight checks and polling add more requests. " +
	"Prefer a single `servers` set for larger groups when one configuration owns every attachment."

// NewVSwitchResource manages a vSwitch and the servers attached to it.
func NewVSwitchResource() resource.Resource { return &vswitchResource{} }

type vswitchResource struct{ resourceBase }

// apiVSwitch is a vSwitch as the webservice answers it — a bare object, no
// envelope. The list GET /vswitch carries id, name, vlan and cancelled only.
type apiVSwitch struct {
	ID           int64                    `json:"id"`
	Name         string                   `json:"name"`
	VLAN         client.FlexInt           `json:"vlan"`
	Cancelled    bool                     `json:"cancelled"`
	Server       []apiVSwitchServer       `json:"server"`
	Subnet       []apiVSwitchSubnet       `json:"subnet"`
	CloudNetwork []apiVSwitchCloudNetwork `json:"cloud_network"`

	// Built only from a validated detail response, never from the summary list.
	members map[int64]*apiVSwitchServer
}

type apiVSwitchServer struct {
	ServerIP      client.FlexString `json:"server_ip"`
	ServerIPv6Net client.FlexString `json:"server_ipv6_net"`
	ServerNumber  client.FlexInt    `json:"server_number"`
	Status        string            `json:"status"`
}

type apiVSwitchSubnet struct {
	IP      string            `json:"ip"`
	Mask    client.FlexInt    `json:"mask"`
	Gateway client.FlexString `json:"gateway"`
}

type apiVSwitchCloudNetwork struct {
	ID      client.FlexInt    `json:"id"`
	IP      string            `json:"ip"`
	Mask    client.FlexInt    `json:"mask"`
	Gateway client.FlexString `json:"gateway"`
}

var (
	vswitchServerType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"server_number": types.Int64Type, "server_ip": types.StringType,
		"server_ipv6_net": types.StringType, "status": types.StringType,
	}}
	vswitchSubnetType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"ip": types.StringType, "mask": types.Int64Type, "gateway": types.StringType,
	}}
	vswitchCloudNetworkType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"id": types.Int64Type, "ip": types.StringType, "mask": types.Int64Type, "gateway": types.StringType,
	}}
)

type vswitchModel struct {
	ID               types.Int64  `tfsdk:"id"`
	Name             types.String `tfsdk:"name"`
	VLAN             types.Int64  `tfsdk:"vlan"`
	Servers          types.Set    `tfsdk:"servers"`
	CancellationDate types.String `tfsdk:"cancellation_date"`
	Cancelled        types.Bool   `tfsdk:"cancelled"`
	ServerDetails    types.List   `tfsdk:"server_details"`
	Subnets          types.List   `tfsdk:"subnets"`
	CloudNetworks    types.List   `tfsdk:"cloud_networks"`
}

// vswitchDSModel is the data source's view: the resource without the
// destroy-time cancellation date.
type vswitchDSModel struct {
	ID            types.Int64  `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	VLAN          types.Int64  `tfsdk:"vlan"`
	Servers       types.Set    `tfsdk:"servers"`
	Cancelled     types.Bool   `tfsdk:"cancelled"`
	ServerDetails types.List   `tfsdk:"server_details"`
	Subnets       types.List   `tfsdk:"subnets"`
	CloudNetworks types.List   `tfsdk:"cloud_networks"`
}

func (m *vswitchModel) fill(v apiVSwitch) {
	var ds vswitchDSModel
	ds.fill(v)
	m.ID, m.Name, m.VLAN, m.Servers = ds.ID, ds.Name, ds.VLAN, ds.Servers
	m.Cancelled, m.ServerDetails, m.Subnets, m.CloudNetworks = ds.Cancelled, ds.ServerDetails, ds.Subnets, ds.CloudNetworks
}

func (m *vswitchDSModel) fill(v apiVSwitch) {
	m.ID = types.Int64Value(v.ID)
	m.Name = types.StringValue(v.Name)
	m.VLAN = flexInt(v.VLAN)
	m.Cancelled = types.BoolValue(v.Cancelled)

	numbers := make([]attr.Value, 0, len(v.Server))
	servers := make([]attr.Value, 0, len(v.Server))
	for _, s := range v.Server {
		numbers = append(numbers, flexInt(s.ServerNumber))
		servers = append(servers, types.ObjectValueMust(vswitchServerType.AttrTypes, map[string]attr.Value{
			"server_number": flexInt(s.ServerNumber), "server_ip": flexStr(s.ServerIP),
			"server_ipv6_net": flexStr(s.ServerIPv6Net), "status": types.StringValue(s.Status),
		}))
	}
	m.Servers = types.SetValueMust(types.Int64Type, numbers)
	m.ServerDetails = types.ListValueMust(vswitchServerType, servers)

	subnets := make([]attr.Value, 0, len(v.Subnet))
	for _, s := range v.Subnet {
		subnets = append(subnets, types.ObjectValueMust(vswitchSubnetType.AttrTypes, map[string]attr.Value{
			"ip": types.StringValue(s.IP), "mask": flexInt(s.Mask), "gateway": flexStr(s.Gateway),
		}))
	}
	m.Subnets = types.ListValueMust(vswitchSubnetType, subnets)

	clouds := make([]attr.Value, 0, len(v.CloudNetwork))
	for _, c := range v.CloudNetwork {
		clouds = append(clouds, types.ObjectValueMust(vswitchCloudNetworkType.AttrTypes, map[string]attr.Value{
			"id": flexInt(c.ID), "ip": types.StringValue(c.IP), "mask": flexInt(c.Mask), "gateway": flexStr(c.Gateway),
		}))
	}
	m.CloudNetworks = types.ListValueMust(vswitchCloudNetworkType, clouds)
}

func vswitchPath(id int64) string { return fmt.Sprintf("/vswitch/%d", id) }

func readVSwitch(ctx context.Context, c *client.Client, id int64) (apiVSwitch, error) {
	return readVSwitchDetail(ctx, c, id, false)
}

func readVSwitchDetail(ctx context.Context, c *client.Client, id int64, parentRefresh bool) (apiVSwitch, error) {
	v, err := client.GetObject[apiVSwitch](ctx, c, vswitchPath(id), "vswitch", nil)
	if err != nil {
		return apiVSwitch{}, err
	}
	// Only the parent resource can act on cancellation alone. Membership
	// lookups still need the array, even if cancellation was scheduled.
	if parentRefresh && v.Cancelled && id > 0 && v.ID == id && v.Server == nil {
		return v, nil
	}
	// A missing or malformed array must never be treated as an empty set.
	if id < 1 || v.ID != id || v.Server == nil {
		return apiVSwitch{}, fmt.Errorf("incomplete membership data for vSwitch %d", id)
	}
	v.members = make(map[int64]*apiVSwitchServer, len(v.Server))
	for i, server := range v.Server {
		n := server.ServerNumber
		if !n.Valid || n.Value < 1 {
			return apiVSwitch{}, fmt.Errorf("response omitted a server number or returned an invalid one on vSwitch %d", id)
		}
		if v.members[n.Value] != nil {
			return apiVSwitch{}, fmt.Errorf("duplicate server number %d on vSwitch %d", n.Value, id)
		}
		v.members[n.Value] = &v.Server[i]
	}
	return v, nil
}

// vswitchSend issues a write and repeats it while Robot is still applying the
// previous change (409 VSWITCH_IN_PROCESS).
func vswitchSend(ctx context.Context, c *client.Client, method, path string, form url.Values) error {
	return waitFor(ctx, vswitchTimeout, "the vSwitch to finish its previous change", func() (bool, error) {
		err := c.Send(ctx, method, path, form, nil)
		if client.Conflict(err, "VSWITCH_IN_PROCESS") {
			return false, nil
		}
		return true, err
	})
}

func (m vswitchModel) managesServers() bool {
	return !m.Servers.IsUnknown() && !m.Servers.IsNull()
}

func (m vswitchModel) readAfterWrite(ctx context.Context, c *client.Client, id int64, numbers []int64) (apiVSwitch, error) {
	if !m.managesServers() {
		// Independently managed members can change or fail at any time.
		return readVSwitch(ctx, c, id)
	}
	return vswitchWaitReady(ctx, c, id, numbers)
}

// A stale GET after an accepted write can show all servers as ready but
// still omit a new member or include a detached one. Wait for the set too.
func vswitchWaitReady(ctx context.Context, c *client.Client, id int64, want []int64) (apiVSwitch, error) {
	var v apiVSwitch
	err := waitFor(ctx, vswitchTimeout, "the vSwitch servers to become ready", func() (bool, error) {
		var err error
		if v, err = readVSwitch(ctx, c, id); err != nil {
			return false, err
		}
		if v.Cancelled {
			return false, fmt.Errorf("vSwitch %d is cancelled", id)
		}
		ready := len(v.members) == len(want)
		for _, n := range want {
			s := v.members[n]
			if s == nil || s.Status == "in process" {
				ready = false
				continue
			}
			switch s.Status {
			case "ready":
			case "failed":
				return false, fmt.Errorf("server %d failed to join vSwitch %d", n, id)
			default:
				return false, fmt.Errorf("unexpected vSwitch membership status %q", s.Status)
			}
		}
		return ready, nil
	})
	return v, err
}

// vswitchServerForm renders server[]=… for a list of server numbers.
func vswitchServerForm(numbers []int64) url.Values {
	form := url.Values{}
	for _, n := range numbers {
		form.Add("server[]", strconv.FormatInt(n, 10))
	}
	return form
}

func vswitchSetNumbers(ctx context.Context, s types.Set, diags *diag.Diagnostics) []int64 {
	if s.IsNull() || s.IsUnknown() {
		return nil
	}
	var out []int64
	diags.Append(s.ElementsAs(ctx, &out, false)...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (r *vswitchResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vswitch"
}

func vswitchComputedAttrs() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"cancelled": computedBool("Whether the vSwitch is cancelled."),
		"server_details": schema.ListNestedAttribute{
			MarkdownDescription: "The attached servers with their vSwitch status (`ready`, `in process`, `failed`).",
			Computed:            true,
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"server_number":   computedInt("Server number."),
				"server_ip":       computedStr("Main IPv4 address of the server."),
				"server_ipv6_net": computedStr("Main IPv6 net of the server."),
				"status":          computedStr("Status of the server in this vSwitch."),
			}},
		},
		"subnets": schema.ListNestedAttribute{
			MarkdownDescription: "Subnets routed into the vSwitch.",
			Computed:            true,
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"ip":      computedStr("Network address."),
				"mask":    computedInt("Prefix length."),
				"gateway": computedStr("Gateway."),
			}},
		},
		"cloud_networks": schema.ListNestedAttribute{
			MarkdownDescription: "Hetzner Cloud networks coupled to the vSwitch.",
			Computed:            true,
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"id":      computedInt("Cloud network id."),
				"ip":      computedStr("Network address."),
				"mask":    computedInt("Prefix length."),
				"gateway": computedStr("Gateway."),
			}},
		},
	}
}

func (r *vswitchResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{
		"id":   stableInt("Numeric vSwitch id."),
		"name": reqStr("Name of the vSwitch."),
		"vlan": schema.Int64Attribute{
			MarkdownDescription: "VLAN id (4000–4091), unique among the account's vSwitches. Changes in place.",
			Required:            true,
			Validators:          []validator.Int64{int64validator.Between(4000, 4091)},
		},
		"servers": schema.SetAttribute{
			MarkdownDescription: "Server numbers to attach to the vSwitch. Omit `servers` to leave memberships unmanaged " +
				"or to manage them with `hetznerrobot_vswitch_server`. An empty set (`[]`) detaches every server. " +
				"To switch back, first forget individual bindings without destroying them in a separate apply. " +
				"During a direct apply or when applying a saved plan, conflicting membership changes stop " +
				"the vSwitch update before it writes to Robot. " +
				"Review a new plan before retrying. The provider waits for the full set to be `ready`.",
			Optional:    true,
			Computed:    true,
			ElementType: types.Int64Type,
			// Leave an omitted set unknown on update. Independently managed
			// memberships can change between planning and this read-back.
		},
		"cancellation_date": schema.StringAttribute{
			MarkdownDescription: "Used on destroy only: the date (`yyyy-MM-dd`) the vSwitch is cancelled to, or `now` (the default).",
			Optional:            true,
			Computed:            true,
			Default:             stringdefault.StaticString("now"),
			Validators: []validator.String{stringvalidator.RegexMatches(
				regexp.MustCompile(`^(now|\d{4}-\d{2}-\d{2})$`), "must be `now` or a date in the form yyyy-MM-dd")},
		},
	}
	for k, v := range vswitchComputedAttrs() {
		attrs[k] = v
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A vSwitch — a layer-2 network between dedicated servers (and optionally Hetzner Cloud networks). " +
			"Destroying it cancels the vSwitch, by default immediately. A cancelled vSwitch disappears from state." + vswitchMembershipNote,
		Attributes: attrs,
	}
}

func (r *vswitchResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan vswitchModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	numbers := vswitchSetNumbers(ctx, plan.Servers, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	form := url.Values{"name": {plan.Name.ValueString()}, "vlan": {strconv.FormatInt(plan.VLAN.ValueInt64(), 10)}}
	created, err := client.SendObject[apiVSwitch](ctx, r.client, http.MethodPost, "/vswitch", "vswitch", form)
	if err != nil {
		resp.Diagnostics.AddError("Error creating vSwitch", err.Error())
		return
	}
	id := created.ID
	if id < 1 {
		resp.Diagnostics.AddError("Missing vSwitch ID", "Robot accepted creation but did not return a valid ID. Check the vSwitch in Robot before retrying.")
		return
	}
	// Saved before the servers join, so a failure there leaves a tainted
	// vSwitch in state instead of an orphan.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("cancellation_date"), plan.CancellationDate)...)

	if len(numbers) > 0 {
		if err := vswitchSend(ctx, r.client, http.MethodPost, vswitchPath(id)+"/server", vswitchServerForm(numbers)); err != nil {
			resp.Diagnostics.AddError("Error attaching servers to vSwitch", err.Error())
			return
		}
	}
	got, err := plan.readAfterWrite(ctx, r.client, id, numbers)
	if err != nil {
		resp.Diagnostics.AddError("Error reading created vSwitch", err.Error())
		return
	}
	plan.fill(got)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vswitchResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vswitchModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.client.TakeVSwitchDetaches(state.ID.ValueInt64())
	got, err := readVSwitchDetail(ctx, r.client, state.ID.ValueInt64(), true)
	if client.NotFound(err, "NOT_FOUND") {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading vSwitch", err.Error())
		return
	}
	if got.Cancelled {
		resp.State.RemoveResource(ctx)
		return
	}
	state.fill(got)
	if state.CancellationDate.IsNull() {
		state.CancellationDate = types.StringValue("now")
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *vswitchResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state vswitchModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueInt64()
	unlock, err := r.client.LockVSwitch(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Error waiting to update vSwitch", err.Error())
		return
	}
	defer unlock()
	// A membership resource can detach its server earlier in this apply.
	// Only that confirmed removal can justify restoring an unchanged member.
	detached := r.client.TakeVSwitchDetaches(id)
	var numbers, keep, add, remove []int64
	if plan.managesServers() {
		// A separate membership can have been detached since refresh. Read
		// the complete set under the same lock as the writes, before renaming.
		current, err := readVSwitch(ctx, r.client, id)
		if err != nil {
			resp.Diagnostics.AddError("Error reading vSwitch before update", err.Error())
			return
		}
		if current.Cancelled {
			resp.Diagnostics.AddError("Cannot update cancelled vSwitch", fmt.Sprintf("vSwitch %d is cancelled.", id))
			return
		}
		numbers = vswitchSetNumbers(ctx, plan.Servers, &resp.Diagnostics)
		prior := vswitchSetNumbers(ctx, state.Servers, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		// Only finish changes from the prior set to the planned set. A fresh
		// read may show some of those changes already completed.
		conflict := func(number int64, action string) {
			resp.Diagnostics.AddError("vSwitch membership changed since planning", fmt.Sprintf(
				"The plan did not include %s server %d on vSwitch %d. Review the current membership and create a new plan.", action, number, id))
		}
		want := make(map[int64]bool, len(numbers))
		for _, n := range numbers {
			want[n] = true
			if current.members[n] == nil {
				if _, attached := slices.BinarySearch(prior, n); attached && !detached[n] {
					conflict(n, "reattaching")
					return
				}
				add = append(add, n)
			} else {
				keep = append(keep, n)
			}
		}
		for n := range current.members {
			if !want[n] {
				remove = append(remove, n)
			}
		}
		slices.Sort(remove)
		for _, n := range remove {
			if _, attached := slices.BinarySearch(prior, n); !attached {
				conflict(n, "detaching")
				return
			}
		}
	}

	if !plan.Name.Equal(state.Name) || !plan.VLAN.Equal(state.VLAN) {
		form := url.Values{"name": {plan.Name.ValueString()}, "vlan": {strconv.FormatInt(plan.VLAN.ValueInt64(), 10)}}
		if err := vswitchSend(ctx, r.client, http.MethodPost, vswitchPath(id), form); err != nil {
			resp.Diagnostics.AddError("Error updating vSwitch", err.Error())
			return
		}
	}

	if len(remove) > 0 {
		if err := vswitchSend(ctx, r.client, http.MethodDelete, vswitchPath(id)+"/server", vswitchServerForm(remove)); err != nil {
			resp.Diagnostics.AddError("Error detaching servers from vSwitch", err.Error())
			return
		}
		// If there is no second write, the final read below confirms removal.
		if len(add) > 0 {
			if _, err := vswitchWaitReady(ctx, r.client, id, keep); err != nil {
				resp.Diagnostics.AddError("Error detaching servers from vSwitch", err.Error())
				return
			}
		}
	}
	if len(add) > 0 {
		if err := vswitchSend(ctx, r.client, http.MethodPost, vswitchPath(id)+"/server", vswitchServerForm(add)); err != nil {
			resp.Diagnostics.AddError("Error attaching servers to vSwitch", err.Error())
			return
		}
	}
	got, err := plan.readAfterWrite(ctx, r.client, id, numbers)
	if err != nil {
		resp.Diagnostics.AddError("Error reading updated vSwitch", err.Error())
		return
	}
	plan.fill(got)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *vswitchResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vswitchModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	unlock, err := r.client.LockVSwitch(ctx, state.ID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Error waiting to update vSwitch", err.Error())
		return
	}
	defer unlock()
	date := "now"
	if !state.CancellationDate.IsNull() && !state.CancellationDate.IsUnknown() {
		date = state.CancellationDate.ValueString()
	}
	err = vswitchSend(ctx, r.client, http.MethodDelete, vswitchPath(state.ID.ValueInt64()), url.Values{"cancellation_date": {date}})
	// 409 CONFLICT: already cancelled — gone either way.
	if err != nil && !client.NotFound(err, "NOT_FOUND") && !client.Conflict(err, "CONFLICT") {
		resp.Diagnostics.AddError("Error cancelling vSwitch", err.Error())
	}
}

func (r *vswitchResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id, err := parseInt64(req.ID, "vSwitch id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("cancellation_date"), "now")...)
}

// --- data sources ---

func vswitchDSAttrs() map[string]dschema.Attribute {
	return map[string]dschema.Attribute{
		"id":        dsInt("Numeric vSwitch id."),
		"name":      dsStr("Name of the vSwitch."),
		"vlan":      dsInt("VLAN id."),
		"cancelled": dsBool("Whether the vSwitch is cancelled."),
		"servers": dschema.SetAttribute{
			MarkdownDescription: "Numbers of the attached servers.",
			Computed:            true,
			ElementType:         types.Int64Type,
		},
		"server_details": dsList("The attached servers with their vSwitch status.", map[string]dschema.Attribute{
			"server_number":   dsInt("Server number."),
			"server_ip":       dsStr("Main IPv4 address of the server."),
			"server_ipv6_net": dsStr("Main IPv6 net of the server."),
			"status":          dsStr("Status of the server in this vSwitch."),
		}),
		"subnets": dsList("Subnets routed into the vSwitch.", map[string]dschema.Attribute{
			"ip":      dsStr("Network address."),
			"mask":    dsInt("Prefix length."),
			"gateway": dsStr("Gateway."),
		}),
		"cloud_networks": dsList("Hetzner Cloud networks coupled to the vSwitch.", map[string]dschema.Attribute{
			"id":      dsInt("Cloud network id."),
			"ip":      dsStr("Network address."),
			"mask":    dsInt("Prefix length."),
			"gateway": dsStr("Gateway."),
		}),
	}
}

// NewVSwitchDataSource reads one vSwitch.
func NewVSwitchDataSource() datasource.DataSource { return &vswitchDataSource{} }

type vswitchDataSource struct{ dataSourceBase }

func (d *vswitchDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vswitch"
}

func (d *vswitchDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Reads one vSwitch with its servers, subnets and cloud networks.",
		Attributes: with(vswitchDSAttrs(), map[string]dschema.Attribute{
			"id": dsRequiredInt("Numeric vSwitch id."),
		}),
	}
}

func (d *vswitchDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg vswitchDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := readVSwitch(ctx, d.client, cfg.ID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Error reading vSwitch", err.Error())
		return
	}
	cfg.fill(got)
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}

// NewVSwitchesDataSource lists the account's vSwitches.
func NewVSwitchesDataSource() datasource.DataSource { return &vswitchesDataSource{} }

type vswitchesDataSource struct{ dataSourceBase }

type vswitchSummaryModel struct {
	ID        types.Int64  `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	VLAN      types.Int64  `tfsdk:"vlan"`
	Cancelled types.Bool   `tfsdk:"cancelled"`
}

type vswitchesModel struct {
	VSwitches []vswitchSummaryModel `tfsdk:"vswitches"`
}

func (d *vswitchesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vswitches"
}

func (d *vswitchesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = dschema.Schema{
		MarkdownDescription: "Lists the account's vSwitches, cancelled ones included. Read a single one with " +
			"`hetznerrobot_vswitch` for its servers and subnets.",
		Attributes: map[string]dschema.Attribute{
			"vswitches": dsList("The vSwitches.", map[string]dschema.Attribute{
				"id":        dsInt("Numeric vSwitch id."),
				"name":      dsStr("Name of the vSwitch."),
				"vlan":      dsInt("VLAN id."),
				"cancelled": dsBool("Whether the vSwitch is cancelled."),
			}),
		},
	}
}

func (d *vswitchesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	var list []apiVSwitch
	err := d.client.Get(ctx, "/vswitch", nil, &list)
	if err != nil && !client.NotFound(err, "NOT_FOUND") {
		resp.Diagnostics.AddError("Error listing vSwitches", err.Error())
		return
	}
	out := vswitchesModel{VSwitches: make([]vswitchSummaryModel, len(list))}
	for i, v := range list {
		out.VSwitches[i] = vswitchSummaryModel{
			ID: types.Int64Value(v.ID), Name: types.StringValue(v.Name),
			VLAN: flexInt(v.VLAN), Cancelled: types.BoolValue(v.Cancelled),
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &out)...)
}
