package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// data.livellm_vm — one VM's live state: readiness, its SSH address and the
// real URL of every exposed port, straight from the platform. This is the
// supported way to reference a VM's addresses in outputs and other resources
// — never string-build hostnames from naming conventions.
type vmDataSource struct {
	data *providerData
}

func NewVMDataSource() datasource.DataSource {
	return &vmDataSource{}
}

func (d *vmDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vm"
}

var endpointAttrTypes = map[string]attr.Type{
	"name": types.StringType,
	"url":  types.StringType,
	"addr": types.StringType,
	"tcp":  types.BoolType,
	"udp":  types.BoolType,
}

func (d *vmDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Live state of one VM in the workspace: readiness, SSH address and the URL of every exposed port.",
		Attributes: map[string]schema.Attribute{
			"id":    schema.StringAttribute{Required: true, Description: "The VM's workload id."},
			"type":  schema.StringAttribute{Computed: true, Description: "Workload type (vm-ubuntu, vm-ubuntu-desktop, vm-windows)."},
			"ready": schema.BoolAttribute{Computed: true, Description: "Whether the VM is up and reachable."},
			"phase": schema.StringAttribute{Computed: true, Description: "Lifecycle phase (Pending, Running, …)."},
			"ssh":   schema.StringAttribute{Computed: true, Description: "host:port to SSH into the VM. Empty until assigned."},
			"url":   schema.StringAttribute{Computed: true, Description: "The first exposed HTTP port's public HTTPS URL. Empty when no HTTP port is exposed."},
			"running_core_speed": schema.Int64Attribute{
				Computed: true,
				Description: "Dedicated cores only: the clock in MHz of the cores the running VM got, when they are all of " +
					"one speed. Null on shared cores (they have no clock), while it isn't running, when they run at " +
					"different speeds, and where the servers list no speeds.",
			},
			"running_mixed_speeds": schema.BoolAttribute{
				Computed: true,
				Description: "Dedicated cores only: true when the running VM's cores run at different clock speeds, false " +
					"when they are all of one speed. Null on shared cores, while it isn't running and where the servers " +
					"list no speeds.",
			},
			"running_cpu_model": schema.StringAttribute{Computed: true, Description: runningCPUModelDescription},
			"private_network":   schema.BoolAttribute{Computed: true, Description: privateNetworkReadDescription},
			"private_address":   schema.StringAttribute{Computed: true, Description: privateAddressReadDescription},
			"private_mac":       schema.StringAttribute{Computed: true, Description: privateMacReadDescription},
			"public":            schema.BoolAttribute{Computed: true, Description: publicReadDescription},
			"public_address":    schema.StringAttribute{Computed: true, Description: publicAddressReadDescription},
			"endpoints": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Every exposed port. HTTP ports carry url; raw TCP/UDP ports carry addr (host:port) instead.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{Computed: true, Description: "Port name."},
						"url":  schema.StringAttribute{Computed: true, Description: "Public HTTPS URL (HTTP ports)."},
						"addr": schema.StringAttribute{Computed: true, Description: "host:port (raw TCP/UDP ports)."},
						"tcp":  schema.BoolAttribute{Computed: true, Description: "True for a raw TCP port (addr is host:port)."},
						"udp":  schema.BoolAttribute{Computed: true, Description: "True for a raw UDP port (addr is host:port)."},
					},
				},
			},
		},
	}
}

func (d *vmDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	d.data = data
}

type vmModel struct {
	ID               types.String `tfsdk:"id"`
	Type             types.String `tfsdk:"type"`
	Ready            types.Bool   `tfsdk:"ready"`
	Phase            types.String `tfsdk:"phase"`
	SSH              types.String `tfsdk:"ssh"`
	URL              types.String `tfsdk:"url"`
	RunningCoreSpeed types.Int64  `tfsdk:"running_core_speed"`
	RunningMixed     types.Bool   `tfsdk:"running_mixed_speeds"`
	RunningCPUModel  types.String `tfsdk:"running_cpu_model"`
	PrivateNetwork   types.Bool   `tfsdk:"private_network"`
	PrivateAddress   types.String `tfsdk:"private_address"`
	PrivateMac       types.String `tfsdk:"private_mac"`
	Public           types.Bool   `tfsdk:"public"`
	PublicAddress    types.String `tfsdk:"public_address"`
	Endpoints        types.List   `tfsdk:"endpoints"`
}

// What the data sources say about a machine's private address.
const (
	privateNetworkReadDescription = "Whether the VM has a private address: a fixed address of its own on a second " +
		"network card, in a network only the workspace's machines share."
	privateAddressReadDescription = "The VM's private address, such as 172.16.0.12. Null on a VM without one."
	privateMacReadDescription     = "The MAC of the VM's private card, for Windows and setups by hand. Null on a VM without a private address."
)

// What the data sources say about a machine's public address.
const (
	publicReadDescription = "Whether the VM has a public address: SSH, its tcp/udp ports and its port groups answer " +
		"from outside, for its allow list. True on a platform without the public switch (API below 0.97)."
	publicAddressReadDescription = "The VM's own public address, where the cluster gives each machine one. Null on a " +
		"shared address (the host in ssh) and while public is false."
)

type endpointModel struct {
	Name types.String `tfsdk:"name"`
	URL  types.String `tfsdk:"url"`
	Addr types.String `tfsdk:"addr"`
	TCP  types.Bool   `tfsdk:"tcp"`
	UDP  types.Bool   `tfsdk:"udp"`
}

func (d *vmDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg vmModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	st, err := d.data.Client.Status(ctx)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read workspace status", err.Error())
		return
	}
	settings, err := machineSettings(ctx, d.data.Client)
	if err != nil {
		resp.Diagnostics.AddError("Cannot read workspace", err.Error())
		return
	}
	id := cfg.ID.ValueString()
	for _, w := range st.Workloads {
		if w.ID != id {
			continue
		}
		if !strings.HasPrefix(w.Type, "vm-") {
			resp.Diagnostics.AddError(
				"Not a VM",
				fmt.Sprintf("workload %q is type %q — data.livellm_vm reads VMs only", id, w.Type),
			)
			return
		}
		state, diags := vmModelFrom(ctx, w, settings[w.ID])
		resp.Diagnostics.Append(diags.Errors()...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
		return
	}
	resp.Diagnostics.AddError(
		"VM not found",
		fmt.Sprintf("no workload %q in this workspace — data.livellm_vms lists what exists", id),
	)
}
