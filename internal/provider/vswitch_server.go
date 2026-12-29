package provider

import (
	"context"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kirchDev/terraform-provider-hetznerrobot/internal/client"
)

var (
	_ resource.Resource                = (*vswitchServerResource)(nil)
	_ resource.ResourceWithImportState = (*vswitchServerResource)(nil)
)

// NewVSwitchServerResource manages one membership on a shared vSwitch.
func NewVSwitchServerResource() resource.Resource { return &vswitchServerResource{} }

type vswitchServerResource struct{ resourceBase }

type vswitchServerModel struct {
	VSwitchID     types.Int64  `tfsdk:"vswitch_id"`
	ServerNumber  types.Int64  `tfsdk:"server_number"`
	ServerIP      types.String `tfsdk:"server_ip"`
	ServerIPv6Net types.String `tfsdk:"server_ipv6_net"`
	Status        types.String `tfsdk:"status"`
}

func (m *vswitchServerModel) fill(s apiVSwitchServer) {
	m.ServerIP = flexStr(s.ServerIP)
	m.ServerIPv6Net = flexStr(s.ServerIPv6Net)
	m.Status = types.StringValue(s.Status)
}

func (r *vswitchServerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vswitch_server"
}

func (r *vswitchServerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	id := reqIntNew("Numeric vSwitch id.")
	n := reqIntNew("Number of the dedicated server to attach.")
	id.Validators = []validator.Int64{int64validator.AtLeast(1)}
	n.Validators = []validator.Int64{int64validator.AtLeast(1)}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Attaches one dedicated server to a vSwitch. Destroy detaches only this server. " +
			"The provider waits for the server to join or leave." + vswitchMembershipNote +
			"\n\nIf Robot accepts a join but readiness cannot be confirmed, the provider saves the membership keys " +
			"and warns with the cause. Check Robot and refresh again before relying on the connection. " +
			"To block dependent actions until then, use a lifecycle postcondition with `self.status == \"ready\"`. " +
			"If the vSwitch exists but the join is still missing, reconciliation stops to avoid repeating the request. " +
			"Only forget that binding after confirming the server did not join. " +
			"If Robot confirms the vSwitch no longer exists, the membership leaves state. " +
			"A confirmed `failed` join during creation is an error.",
		Attributes: map[string]schema.Attribute{
			"vswitch_id":      id,
			"server_number":   n,
			"server_ip":       computedStr("Main IPv4 address of the server."),
			"server_ipv6_net": computedStr("Main IPv6 network of the server."),
			"status":          computedStr("Last reported membership status (`ready`, `in process` or `failed`). Null until the first observation."),
		},
	}
}

func (m vswitchServerModel) lookup(ctx context.Context, c *client.Client, attaching bool) (*apiVSwitchServer, error) {
	id := m.VSwitchID.ValueInt64()
	v, err := readVSwitch(ctx, c, id)
	if err != nil {
		return nil, err
	}
	if v.Cancelled && attaching {
		return nil, fmt.Errorf("vSwitch %d is cancelled", id)
	}
	return v.members[m.ServerNumber.ValueInt64()], nil
}

// Only an accepted join with an unconfirmed outcome sets this marker. An
// import can also have a null status, but must not claim an absent member.
const pendingJoin = "vswitch_join_pending"

func (m vswitchServerModel) existing(ctx context.Context, c *client.Client, pending bool) (*apiVSwitchServer, error) {
	s, err := m.lookup(ctx, c, false)
	// A missing vSwitch rules out even a pending join. An empty server
	// list on an existing vSwitch can still be a stale pre-join response.
	if vswitchNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if pending && s == nil {
		return nil, fmt.Errorf("server %d is still missing from vSwitch %d after Robot accepted the join. "+
			"Check the membership in Robot and refresh again. Only forget the resource without destroying it if you have confirmed the join did not take effect",
			m.ServerNumber.ValueInt64(), m.VSwitchID.ValueInt64())
	}
	return s, nil
}

func vswitchNotFound(err error) bool {
	return client.NotFound(err, "NOT_FOUND")
}

// The first GET after POST or DELETE can still show the previous membership.
// Only this server is managed, so another member's status is immaterial.
func (m *vswitchServerModel) wait(ctx context.Context, c *client.Client, attach bool) error {
	action := "leave"
	if attach {
		action = "join"
	}
	what := fmt.Sprintf("server %d to %s vSwitch %d", m.ServerNumber.ValueInt64(), action, m.VSwitchID.ValueInt64())
	return waitFor(ctx, vswitchTimeout, what, func() (bool, error) {
		s, err := m.lookup(ctx, c, attach)
		if !attach && vswitchNotFound(err) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if s == nil {
			return !attach, nil
		}
		if attach && s.Status != "" {
			m.fill(*s)
		}
		switch s.Status {
		case "in process":
			return false, nil
		case "ready":
			return attach, nil
		case "failed":
			if !attach {
				// The DELETE may still be removing a failed join.
				return false, nil
			}
			return false, fmt.Errorf("server %d failed to join vSwitch %d", m.ServerNumber.ValueInt64(), m.VSwitchID.ValueInt64())
		default:
			return false, fmt.Errorf("unexpected vSwitch membership status %q", s.Status)
		}
	})
}

func (m vswitchServerModel) send(ctx context.Context, c *client.Client, method string) error {
	return vswitchSend(ctx, c, method, vswitchPath(m.VSwitchID.ValueInt64())+"/server",
		vswitchServerForm([]int64{m.ServerNumber.ValueInt64()}))
}

func (r *vswitchServerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan vswitchServerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	unlock, err := r.client.LockVSwitch(ctx, plan.VSwitchID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Error waiting to update vSwitch", err.Error())
		return
	}
	defer unlock()
	r.client.SetVSwitchDetached(plan.VSwitchID.ValueInt64(), plan.ServerNumber.ValueInt64(), false)
	current, err := plan.lookup(ctx, r.client, true)
	if err != nil {
		resp.Diagnostics.AddError("Error reading vSwitch membership", err.Error())
		return
	}
	if current != nil {
		resp.Diagnostics.AddError("Server already attached to vSwitch", fmt.Sprintf(
			"Omit servers on hetznerrobot_vswitch and import the existing membership as %d/%d.",
			plan.VSwitchID.ValueInt64(), plan.ServerNumber.ValueInt64()))
		return
	}
	if err := plan.send(ctx, r.client, http.MethodPost); err != nil {
		resp.Diagnostics.AddError("Error attaching server to vSwitch", err.Error())
		return
	}
	// Only report values actually seen after the POST. A failed GET must
	// not taint a successful join and trigger a detach on the next apply.
	joined := vswitchServerModel{VSwitchID: plan.VSwitchID, ServerNumber: plan.ServerNumber}
	err = joined.wait(ctx, r.client, true)
	resp.Diagnostics.Append(resp.State.Set(ctx, &joined)...)
	if err == nil {
		return
	}
	if joined.Status.ValueString() == "failed" {
		resp.Diagnostics.AddError("Server failed to join vSwitch", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.Private.SetKey(ctx, pendingJoin, []byte("true"))...)
	resp.Diagnostics.AddWarning("Cannot confirm vSwitch membership", fmt.Sprintf(
		"Robot accepted the join of server %d to vSwitch %d, but the provider could not confirm readiness: %s. "+
			"Check the membership in Robot and refresh before relying on this connection or retrying the join.",
		joined.ServerNumber.ValueInt64(), joined.VSwitchID.ValueInt64(), err))
}

func (r *vswitchServerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vswitchServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pending, diags := req.Private.GetKey(ctx, pendingJoin)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	s, err := state.existing(ctx, r.client, pending != nil)
	if err == nil && s == nil {
		if pending != nil {
			resp.Diagnostics.Append(resp.Private.SetKey(ctx, pendingJoin, nil)...)
		}
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading vSwitch membership", err.Error())
		return
	}
	switch s.Status {
	case "ready", "failed":
		if pending != nil {
			resp.Diagnostics.Append(resp.Private.SetKey(ctx, pendingJoin, nil)...)
		}
		if s.Status == "failed" {
			resp.Diagnostics.AddWarning("Server failed to join vSwitch", "Check the membership in Robot before explicitly replacing it to retry.")
		}
	case "in process":
		if pending != nil {
			resp.Diagnostics.AddWarning("vSwitch membership still pending", "Refresh again before relying on this connection.")
		}
	default:
		resp.Diagnostics.AddError("Error reading vSwitch membership", fmt.Sprintf("Unexpected membership status %q.", s.Status))
		return
	}
	state.fill(*s)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never called because both parts of the key force replacement.
func (r *vswitchServerResource) Update(context.Context, resource.UpdateRequest, *resource.UpdateResponse) {
}

func (r *vswitchServerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vswitchServerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	unlock, err := r.client.LockVSwitch(ctx, state.VSwitchID.ValueInt64())
	if err != nil {
		resp.Diagnostics.AddError("Error waiting to update vSwitch", err.Error())
		return
	}
	defer unlock()
	id, number := state.VSwitchID.ValueInt64(), state.ServerNumber.ValueInt64()
	r.client.SetVSwitchDetached(id, number, false)
	pending, diags := req.Private.GetKey(ctx, pendingJoin)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	s, err := state.existing(ctx, r.client, pending != nil)
	if err == nil && s == nil {
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Error reading vSwitch membership", err.Error())
		return
	}
	if err := state.send(ctx, r.client, http.MethodDelete); err != nil {
		if !vswitchNotFound(err) {
			resp.Diagnostics.AddError("Error detaching server from vSwitch", err.Error())
		}
		return
	}
	if err := state.wait(ctx, r.client, false); err != nil {
		resp.Diagnostics.AddError("Error waiting for server to leave vSwitch", err.Error())
		return
	}
	r.client.SetVSwitchDetached(id, number, true)
}

func (r *vswitchServerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitImportID(req.ID, "vswitch_id", "server_number")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", err.Error())
		return
	}
	id, err := parseInt64(parts[0], "vswitch_id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", err.Error())
		return
	}
	server, err := parseInt64(parts[1], "server_number")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import id", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("vswitch_id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("server_number"), server)...)
}
