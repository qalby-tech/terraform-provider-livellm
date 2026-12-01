package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// A machine's public address (vm.public, API 0.97): whether SSH, its tcp/udp
// ports and its port groups answer from outside, for allow_cidrs. public is
// sent only when the configuration writes it: left out of a create the
// workspace's default applies, left out of a save the machine keeps what it
// has. public_address is the platform's: the machine's own address where the
// cluster gives each one, null on a shared address and while off.
//
// What a turn-on (off to on, or a create with public = true) changes besides:
// an empty allow list is stored as 0.0.0.0/0, and a shifted port group is
// placed again (a new offset). Both are planned unknown then, so the apply
// reads them back. ssh, url and endpoints carry no plan modifier and are
// unknown on any change already.

// The refusal of allow_cidrs = [] on a plan that turns, or may turn, public on.
const (
	emptyAllowSummary = "An empty allow list opens to anyone"
	emptyAllowNext    = "Write [\"0.0.0.0/0\"], name the addresses to let in, or leave allow_cidrs out."
)

// openToAll is the allow list the platform stores on a turn-on with none.
var openToAll = []string{"0.0.0.0/0"}

// keepKnownBool plans a bool the configuration leaves out as what the
// resource has, and unknown when state holds none (a create, or a state
// written before the attribute existed): the platform's value is read back.
type keepKnownBool struct{}

func (keepKnownBool) Description(context.Context) string {
	return "Keeps the resource's current value when the configuration leaves it out; the platform's when there is none."
}

func (m keepKnownBool) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (keepKnownBool) PlanModifyBool(_ context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if req.ConfigValue.IsNull() && known(req.StateValue) {
		resp.PlanValue = req.StateValue
	}
}

// withPublicAddress adds public and public_address to a machine's attributes.
func withPublicAddress(attrs map[string]schema.Attribute) {
	attrs["public"] = schema.BoolAttribute{
		Optional: true,
		Computed: true,
		Description: "Public address: SSH, the tcp/udp ports and the port groups answer from outside, for allow_cidrs. " +
			"On a desktop, Remote Desktop too, only when true is written at create or turned on from false; true on a " +
			"machine that reads true by default changes nothing. Left out of a create: the workspace's default. Left out " +
			"later: the machine keeps what it has. false is refused where the workspace has no public switch " +
			"(public_switch_off). Turning it on gives shifted port groups new offsets; with allow_cidrs left out " +
			"and none on the machine it opens to 0.0.0.0/0. Changed in place.",
		PlanModifiers: []planmodifier.Bool{keepKnownBool{}},
	}
	attrs["public_address"] = schema.StringAttribute{
		Computed: true,
		Description: "The machine's own public address, where the cluster gives each machine one. Null on a shared " +
			"address (the host in ssh) and while public is false.",
	}
}

// publicTurn says whether a plan turns the machine's public address on:
// on (true), not (false), or not known until apply (unknown). A create turns
// it on only when the configuration writes true; a save when state holds
// false and the plan doesn't. A state that holds no public (written before
// the attribute, refresh skipped) may hide a false: a plan that may be on is
// then not known until apply.
func publicTurn(create bool, cfgPublic, planPublic, statePublic types.Bool) types.Bool {
	if create {
		if cfgPublic.IsUnknown() {
			return types.BoolUnknown()
		}
		return types.BoolValue(cfgPublic.ValueBool())
	}
	if known(planPublic) && !planPublic.ValueBool() {
		return types.BoolValue(false)
	}
	if !known(statePublic) {
		return types.BoolUnknown()
	}
	if statePublic.ValueBool() {
		return types.BoolValue(false)
	}
	if planPublic.IsUnknown() {
		return types.BoolUnknown()
	}
	return types.BoolValue(planPublic.ValueBool())
}

// planAllowCIDRs is allow_cidrs planned: as written; left out, what the
// machine has (null on a create), unknown when a turn-on may open an empty
// list. err is set for an explicit [] on a turn-on, which the platform stores
// as 0.0.0.0/0, and for one on a plan whose public is written (or not known
// yet) and may turn on at apply: the configuration fixes the list at [], so
// a turn-on would read back another value than the one planned.
// A list not known until the first plan is judged by Terraform's plan at
// apply, which runs this again with it known, before any write.
func planAllowCIDRs(create bool, cfg, state types.List, cfgPublic, turn types.Bool) (types.List, *[2]string) {
	if !cfg.IsNull() {
		if known(cfg) && len(cfg.Elements()) == 0 {
			if turn.ValueBool() {
				return cfg, &[2]string{emptyAllowSummary,
					"Turning public on with allow_cidrs = [] stores [\"0.0.0.0/0\"]. " + emptyAllowNext}
			}
			if turn.IsUnknown() && !cfgPublic.IsNull() {
				return cfg, &[2]string{emptyAllowSummary,
					"allow_cidrs = [] where public may turn on at apply (public not known until apply, or a " +
						"state that never read it): turning it on stores [\"0.0.0.0/0\"]. " + emptyAllowNext}
			}
		}
		return cfg, nil
	}
	have := state
	if create {
		have = types.ListNull(types.StringType)
	}
	if (turn.IsUnknown() || turn.ValueBool()) && (!known(have) || len(have.Elements()) == 0) {
		return types.ListUnknown(types.StringType), nil
	}
	return have, nil
}

// planPublicAddress is public_address planned on a save: what the machine
// has while public stays as it is, unknown when it changes or was never read.
func planPublicAddress(planPublic, statePublic types.Bool, stateAddr types.String) types.String {
	if known(planPublic) && known(statePublic) && planPublic.Equal(statePublic) {
		return stateAddr
	}
	return types.StringUnknown()
}

// reshiftPortGroups is the planned groups with each shifted group's offset
// unknown: a turn-on places them again.
func reshiftPortGroups(ctx context.Context, l types.List, diags *diag.Diagnostics) types.List {
	if !known(l) {
		return l
	}
	var gs []portGroupModel
	diags.Append(l.ElementsAs(ctx, &gs, false)...)
	if diags.HasError() {
		return l
	}
	changed := false
	for i, g := range gs {
		if known(g.Mirrored) && !g.Mirrored.ValueBool() && !g.Offset.IsUnknown() {
			gs[i].Offset = types.Int64Unknown()
			changed = true
		}
	}
	if !changed {
		return l
	}
	return portGroupList(gs)
}

// planVMPublic settles what the public switch moves in the plan: allow_cidrs,
// public_address and the shifted groups' offsets.
func planVMPublic(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	create := req.State.Raw.IsNull()
	var cfgPublic, planPublic, statePublic types.Bool
	var cfgAllow, stateAllow, groups types.List
	var stateAddr types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("public"), &cfgPublic)...)
	resp.Diagnostics.Append(resp.Plan.GetAttribute(ctx, path.Root("public"), &planPublic)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("allow_cidrs"), &cfgAllow)...)
	resp.Diagnostics.Append(resp.Plan.GetAttribute(ctx, path.Root("port_groups"), &groups)...)
	statePublic, stateAllow, stateAddr = types.BoolNull(), types.ListNull(types.StringType), types.StringNull()
	if !create {
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("public"), &statePublic)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("allow_cidrs"), &stateAllow)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("public_address"), &stateAddr)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	turn := publicTurn(create, cfgPublic, planPublic, statePublic)
	allow, refused := planAllowCIDRs(create, cfgAllow, stateAllow, cfgPublic, turn)
	if refused != nil && (create || !replacing(ctx, req)) {
		resp.Diagnostics.AddAttributeError(path.Root("allow_cidrs"), refused[0], refused[1])
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("allow_cidrs"), allow)...)
	if create {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("public_address"),
		planPublicAddress(planPublic, statePublic, stateAddr))...)
	if turn.IsUnknown() || turn.ValueBool() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("port_groups"),
			reshiftPortGroups(ctx, groups, &resp.Diagnostics))...)
	}
}

// vmPublicSpec writes the configuration's public, only when it writes it.
func vmPublicSpec(public types.Bool, spec map[string]any) {
	if known(public) {
		spec["public"] = public.ValueBool()
	}
}

// vmPublicRead is a machine's public switch and address as the platform
// answers them. An API without the switch (below 0.97) answers neither:
// every machine there is public, with no address of its own.
func vmPublicRead(sp map[string]any) (types.Bool, types.String) {
	public := types.BoolValue(true)
	if b, ok := sp["public"].(bool); ok {
		public = types.BoolValue(b)
	}
	addr := types.StringNull()
	if s, _ := sp["publicAddress"].(string); s != "" {
		addr = types.StringValue(s)
	}
	return public, addr
}

// readAllowCIDRs is the machine's allow list as the platform holds it, in
// the shape prior has: an empty list the platform omits stays null when
// prior is null.
func readAllowCIDRs(prior types.List, sp map[string]any) types.List {
	raw, ok := sp["allowCIDRs"].([]any)
	if !ok || len(raw) == 0 {
		if prior.IsNull() {
			return prior
		}
		return types.ListValueMust(types.StringType, []attr.Value{})
	}
	vals := make([]attr.Value, 0, len(raw))
	for _, c := range raw {
		if s, ok := c.(string); ok {
			vals = append(vals, types.StringValue(s))
		}
	}
	return types.ListValueMust(types.StringType, vals)
}

// settleVMPublic resolves what a write left unknown from the platform's copy
// (nil when it could not be read), and warns when the platform didn't keep a
// public the write sent: an API older than 0.97 has no switch.
func settleVMPublic(m *vmResourceModel, sp map[string]any, sent bool, diags *diag.Diagnostics) {
	if sp == nil {
		if m.Public.IsUnknown() {
			m.Public = types.BoolNull()
		}
		if m.PublicAddress.IsUnknown() {
			m.PublicAddress = types.StringNull()
		}
		if m.AllowCIDRs.IsUnknown() {
			m.AllowCIDRs = types.ListNull(types.StringType)
		}
		return
	}
	public, addr := vmPublicRead(sp)
	if m.Public.IsUnknown() {
		m.Public = public
	} else if sent && known(m.Public) && !m.Public.Equal(public) {
		diags.AddWarning("Public not kept as written",
			fmt.Sprintf("%q reads public = %t. An API older than 0.97 has no public switch: the next plan shows the difference.",
				m.Name.ValueString(), public.ValueBool()))
	}
	if m.PublicAddress.IsUnknown() {
		m.PublicAddress = addr
	}
	if m.AllowCIDRs.IsUnknown() {
		m.AllowCIDRs = readAllowCIDRs(types.ListNull(types.StringType), sp)
	}
}

// publicRefusals are the platform's refusals of the public switch (409), by
// its code: what the diagnostic is called and what to do next.
var publicRefusals = map[string]struct{ summary, next string }{
	"public_switch_off": {"Public can't be turned off here",
		"The workspace has no public switch: every machine is public. Leave public out or set public = true, then " +
			"apply again."},
	"public_address_none_left": {"No public address left",
		"Every public address is in use and nothing was changed. Keep public = false and apply again later."},
	"public_address_cap": {"Public address limit reached",
		"The account holds every public address it may. Set public = false on another machine first, or keep this " +
			"one off."},
	"public_ports_taken": {"Port group's ports taken",
		"A mirrored port group's numbers were taken while public was off. Give it other ports, or set mirrored = " +
			"false, then apply again."},
}
