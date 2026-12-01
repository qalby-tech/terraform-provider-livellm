package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"

	"github.com/qalby-tech/terraform-provider-livellm/internal/client"
)

// livellm_vm — a machine: an Ubuntu terminal or desktop, a Debian or Fedora
// server, or Windows (11 or Server Core), with ports, network gating,
// placement and stop-without-destroy.
type vmResource struct {
	data *providerData
}

func NewVMResource() resource.Resource {
	return &vmResource{}
}

func (r *vmResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vm"
}

func (r *vmResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A machine — an Ubuntu terminal or desktop, a Debian or Fedora server, or Windows 11 or Windows Server. " +
			"The password is write-only and a machine, Linux or Windows, can carry SSH keys of its own; exposed ports get public HTTPS " +
			"hostnames; stopped keeps the disk while halting the machine, and stop_after has the platform do that for you.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Workload id. Changing it replaces the VM.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"desktop": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "GUI Linux Desktop instead of a terminal VM. Changing it replaces the VM.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.RequiresReplace(),
				},
			},
			"os": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString("ubuntu"),
				Description: "The system: ubuntu (24.04, default), debian (13), fedora (44) or windows. Debian and Fedora are servers only " +
					"(desktop = false); windows installs windows_edition. Changing it replaces the VM.",
				Validators: []validator.String{stringvalidator.OneOf("ubuntu", "debian", "fedora", "windows")},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"windows_edition": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "With os = \"windows\": desktop (Windows 11 Pro, the default) or server (Windows Server 2025, " +
					"Server Core: a command line and no desktop). Windows installs itself on first start, which takes 15 to 35 " +
					"minutes. Changing it replaces the VM.",
				Validators: []validator.String{stringvalidator.OneOf("desktop", "server")},
				PlanModifiers: []planmodifier.String{
					windowsEditionDefault{},
					stringplanmodifier.RequiresReplace(),
				},
			},
			"cpus": schema.Int64Attribute{
				Optional:      true,
				Computed:      true,
				Description:   "How many cores (a core is one host thread). Left out, the platform's default for the kind of machine is read back.",
				PlanModifiers: []planmodifier.Int64{keepSizeWhenUnset{}},
			},
			"memory_gi": schema.Int64Attribute{
				Optional:      true,
				Computed:      true,
				Description:   "Memory in GiB. Left out, the platform's default for the kind of machine is read back.",
				PlanModifiers: []planmodifier.Int64{keepSizeWhenUnset{}},
			},
			"disk_gi": schema.Int64Attribute{
				Optional: true,
				Computed: true,
				Description: "Root disk in GiB. Windows needs at least 64 (and gets 64 when this is left out). " +
					"Left out, the platform's default for the kind of machine is read back.",
				PlanModifiers: []planmodifier.Int64{keepSizeWhenUnset{}},
			},
			"dedicated_cores": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Description: "Whole cores of its server for this machine alone, instead of shared (the default), which may " +
					"be slower when the server is busy. On servers whose cores have 2 threads, dedicated cores come in pairs " +
					"(cpus 2, 4, 6…), and the platform refuses another count at apply. On servers whose cores run at " +
					"different clock speeds, they are all of one speed (core_speed). A dedicated core counts as 2 of the " +
					"plan's cores. Left out, the machine keeps what it has; false makes them shared. A change reaches a " +
					"running machine at its next restart.",
				PlanModifiers: []planmodifier.Bool{keepCoreChoice{}},
			},
			"core_speed": schema.Int64Attribute{
				Optional: true,
				Computed: true,
				Description: "With dedicated_cores, where the servers' cores run at different clock speeds: the clock in MHz " +
					"of the cores to get (5700 for 5.7 GHz), one of the servers' speeds (the livellm_machine_cores data source " +
					"lists them). 0 (the default): any cores of one speed. Left out, the machine keeps what it has.",
				Validators:    []validator.Int64{int64validator.AtLeast(0)},
				PlanModifiers: []planmodifier.Int64{keepCoreChoice{}},
			},
			"mixed_speeds": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Description: "With dedicated_cores: keep this many cores although no single clock speed has that many free, " +
					"so they may run at different speeds (the console's Continue with mixed speeds). Left out, the machine " +
					"keeps what it has; false asks for cores of one speed again.",
				PlanModifiers: []planmodifier.Bool{keepCoreChoice{}},
			},
			"devices": schema.ListAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Description: "The cluster's USB devices this machine has, by id: a controller or one device (the " +
					"livellm_machine_devices data source lists them). Each is passed through to the machine, which then " +
					"stays on the server that has it; a device is one machine's at a time. A change reaches a running " +
					"machine at its next restart. Left out, the machine keeps what it has; [] removes them. A GPU is " +
					"never a device: it is gpu.",
				PlanModifiers: []planmodifier.List{keepWhenLeftOut{}},
			},
			"gpu": gpuRefAttribute("machine"),
			"time_zone": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "The machine's time zone when it is made, an IANA name such as \"Europe/Moscow\". Left out: " +
					"the cluster's zone, else UTC. It is set at the first start; after that change it on the machine " +
					"itself: another value on an existing machine is refused at plan time.",
				Validators:    []validator.String{stringvalidator.RegexMatches(timezoneRe, "must be a time zone name such as Europe/Moscow or UTC")},
				PlanModifiers: []planmodifier.String{keepWhenLeftOut{}},
			},
			"port_groups": portGroupsAttribute(),
			"username": schema.StringAttribute{
				Required: true,
				Description: "The login's username, for SSH too; on Windows it is an administrator and can't be \"Administrator\". " +
					"Changing it replaces the VM (the login is baked at first boot).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"password_wo": schema.StringAttribute{
				Required:    true,
				WriteOnly:   true,
				Sensitive:   true,
				Description: "The login's password, at least 8 characters (write-only: never stored in state). Re-sent when password_wo_version changes.",
			},
			"password_wo_version": schema.Int64Attribute{
				Required:    true,
				Description: "Rotation trigger for password_wo.",
			},
			"ssh_keys": schema.ListAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Description: "SSH public keys for this machine alone, one .pub line each. They are installed for " +
					"username next to the workspace's own keys, and a change reaches a running machine within a " +
					"minute or two. Leave it out to keep whatever the machine has; the platform keeps a machine's " +
					"last key, so replace a key rather than emptying the list. On Windows they open SSH (PowerShell) for username.",
				PlanModifiers: []planmodifier.List{
					listplanmodifier.UseStateForUnknown(),
				},
			},
			"stopped": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Halt the VM without destroying it — the disk is kept and billing drops to disk-only.",
			},
			"stop_after": schema.StringAttribute{
				Optional: true,
				Description: "Have the platform stop this machine after a while, so one made for a single job doesn't " +
					"run forever: a length of time such as \"4h\", \"90m\" or \"2h30m\" (a minute to 30 days). " +
					"The clock starts when Terraform creates the machine, starts it again, or when this value " +
					"changes — not on every apply. Stopping keeps the disk. Once the platform has stopped the " +
					"machine the next apply starts it for another stop_after, unless you set stopped = true.",
			},
			"expires_at": schema.StringAttribute{
				Computed:    true,
				Description: "When the platform will stop the machine (RFC 3339). Empty when it has no stop time.",
			},
			"allow_cidrs": schema.ListAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Description: "Source addresses (CIDRs) outside the workspace allowed to reach SSH and any raw ports while public " +
					"is on: [] for none, \"0.0.0.0/0\" for anyone. Left out, the machine keeps what it has (none on a new " +
					"one); turning public on with it left out and none on the machine stores \"0.0.0.0/0\"; [] with a " +
					"turn-on, or where public may turn on at apply (not known until apply, or a state that never read it), is " +
					"refused. Who reaches the machine from inside the " +
					"workspace is reachable_from.",
			},
			"ready": schema.BoolAttribute{Computed: true, Description: "Whether the VM is up (false while stopped)."},
			"ssh":   schema.StringAttribute{Computed: true, Description: "host:port to SSH into the VM, as reported by the platform."},
			"url":   schema.StringAttribute{Computed: true, Description: "The first exposed HTTP port's public HTTPS URL."},
			"running_core_speed": schema.Int64Attribute{
				Computed: true,
				Description: "Dedicated cores only: the clock in MHz of the cores the running machine got, when they are " +
					"all of one speed. Null on shared cores (they have no clock), while it isn't running, when they run at " +
					"different speeds (running_mixed_speeds), and where the servers list no speeds.",
			},
			"running_mixed_speeds": schema.BoolAttribute{
				Computed: true,
				Description: "Dedicated cores only: true when the running machine's cores run at different clock speeds, " +
					"false when they are all of one speed (running_core_speed). Null on shared cores (they have no clock), " +
					"while it isn't running and where the servers list no speeds.",
			},
			"running_cpu_model": schema.StringAttribute{
				Computed:    true,
				Description: runningCPUModelDescription,
			},
			"endpoints": schema.ListNestedAttribute{
				Computed:    true,
				Description: "Every exposed port's public address.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{Computed: true},
						"url":  schema.StringAttribute{Computed: true},
						"addr": schema.StringAttribute{Computed: true},
						"tcp":  schema.BoolAttribute{Computed: true},
						"udp":  schema.BoolAttribute{Computed: true},
					},
				},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Delete: true}),
			"database": machineDatabaseBlock("machine"),
			"backup": schema.SingleNestedBlock{
				Description: "Scheduled backups of the machine's disk. Without the block, none are scheduled " +
					"(backups taken by hand are kept either way). A backup restores in place, with the machine stopped.",
				Attributes: map[string]schema.Attribute{
					// Both are needed whenever the block is there (ValidateConfig).
					"schedule": schema.StringAttribute{
						Optional: true,
						Description: "When to back up: @hourly, @daily, @weekly, @monthly or a 5-field cron expression (UTC). " +
							"Required inside a backup block.",
					},
					"keep": schema.Int64Attribute{
						Optional: true,
						Description: "How many scheduled backups are kept, 1..100: the newest ones. A count, unlike a " +
							"database's keep_days. Required inside a backup block.",
						Validators: []validator.Int64{int64validator.Between(1, 100)},
					},
				},
			},
			"port": schema.ListNestedBlock{
				Description: "Exposed ports. HTTP ports get a public HTTPS hostname; tcp/udp ports get a raw address.",
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{Required: true, Description: "Port name (part of the hostname for HTTP ports)."},
						"port": schema.Int64Attribute{Required: true, Description: "Listener port inside the VM."},
						"tcp":  schema.BoolAttribute{Optional: true, Description: "Expose as a raw TCP address instead of HTTPS."},
						"udp":  schema.BoolAttribute{Optional: true, Description: "Expose as a raw UDP address."},
						"internal": schema.BoolAttribute{
							Optional: true,
							Description: "No public address and no node port: the port is only an address inside the workspace, " +
								"<workspace>-<name>-internal:<port> (and, as every port of the machine, <workspace>-<name>-host:<port>), " +
								"for the resources reachable_from lets in.",
						},
					},
				},
			},
		},
	}
	withPlacement(resp.Schema.Attributes)
	withPrivateAddress(resp.Schema.Attributes)
	withPublicAddress(resp.Schema.Attributes)
	withReach(resp.Schema.Attributes, "allow_cidrs and public ports open nothing inside the workspace: they are for "+
		"addresses outside it.", false)
}

func (r *vmResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	r.data = data
}

type vmPortModel struct {
	Name     types.String `tfsdk:"name"`
	Port     types.Int64  `tfsdk:"port"`
	TCP      types.Bool   `tfsdk:"tcp"`
	UDP      types.Bool   `tfsdk:"udp"`
	Internal types.Bool   `tfsdk:"internal"`
}

type vmResourceModel struct {
	Timeouts          timeouts.Value `tfsdk:"timeouts"`
	Name              types.String   `tfsdk:"name"`
	Desktop           types.Bool     `tfsdk:"desktop"`
	OS                types.String   `tfsdk:"os"`
	WindowsEdition    types.String   `tfsdk:"windows_edition"`
	CPUs              types.Int64    `tfsdk:"cpus"`
	MemoryGi          types.Int64    `tfsdk:"memory_gi"`
	DiskGi            types.Int64    `tfsdk:"disk_gi"`
	DedicatedCores    types.Bool     `tfsdk:"dedicated_cores"`
	CoreSpeed         types.Int64    `tfsdk:"core_speed"`
	MixedSpeeds       types.Bool     `tfsdk:"mixed_speeds"`
	Devices           types.List     `tfsdk:"devices"`
	TimeZone          types.String   `tfsdk:"time_zone"`
	GPU               types.String   `tfsdk:"gpu"`
	PortGroups        types.List     `tfsdk:"port_groups"`
	Username          types.String   `tfsdk:"username"`
	PasswordWO        types.String   `tfsdk:"password_wo"`
	PasswordWOVersion types.Int64    `tfsdk:"password_wo_version"`
	SSHKeys           types.List     `tfsdk:"ssh_keys"`
	Stopped           types.Bool     `tfsdk:"stopped"`
	StopAfter         types.String   `tfsdk:"stop_after"`
	ExpiresAt         types.String   `tfsdk:"expires_at"`
	AllowCIDRs        types.List     `tfsdk:"allow_cidrs"`
	Port              types.List     `tfsdk:"port"`
	Database          types.List     `tfsdk:"database"`
	Backup            *vmBackupModel `tfsdk:"backup"`
	PlacementStrategy types.String   `tfsdk:"placement_strategy"`
	PlacementHost     types.String   `tfsdk:"placement_host"`
	PlacementRegion   types.String   `tfsdk:"placement_region"`
	ReachableFrom     types.List     `tfsdk:"reachable_from"`
	PrivateNetwork    types.Bool     `tfsdk:"private_network"`
	PrivateAddress    types.String   `tfsdk:"private_address"`
	PrivateMac        types.String   `tfsdk:"private_mac"`
	Public            types.Bool     `tfsdk:"public"`
	PublicAddress     types.String   `tfsdk:"public_address"`
	Ready             types.Bool     `tfsdk:"ready"`
	RunningCoreSpeed  types.Int64    `tfsdk:"running_core_speed"`
	RunningMixed      types.Bool     `tfsdk:"running_mixed_speeds"`
	RunningCPUModel   types.String   `tfsdk:"running_cpu_model"`
	SSH               types.String   `tfsdk:"ssh"`
	URL               types.String   `tfsdk:"url"`
	Endpoints         types.List     `tfsdk:"endpoints"`
}

// vmBackupModel is the backup block: a schedule and how many to keep.
type vmBackupModel struct {
	Schedule types.String `tfsdk:"schedule"`
	Keep     types.Int64  `tfsdk:"keep"`
}

func (r *vmResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg vmResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for _, e := range vmConfigErrors(cfg) {
		resp.Diagnostics.AddAttributeError(path.Root("backup"), e[0], e[1])
	}
	for _, e := range windowsConfigErrors(cfg) {
		resp.Diagnostics.AddAttributeError(path.Root(e[0]), e[1], e[2])
	}
	for _, e := range privateConfigErrors(cfg) {
		resp.Diagnostics.AddAttributeError(path.Root(e[0]), e[1], e[2])
	}
	for _, e := range sharedCoreErrors(cfg.DedicatedCores, cfg.MixedSpeeds, cfg.CoreSpeed) {
		resp.Diagnostics.AddAttributeError(path.Root(e[0]), e[1], e[2])
	}
	for _, e := range machineDatabaseErrors(cfg.Database, "machine") {
		resp.Diagnostics.AddAttributeError(path.Root("database"), e[0], e[1])
	}
	for _, e := range vmDeviceErrors(cfg.Devices) {
		resp.Diagnostics.AddAttributeError(path.Root("devices"), e[0], e[1])
	}
	for _, e := range portGroupErrors(ctx, cfg.PortGroups) {
		resp.Diagnostics.AddAttributeError(path.Root("port_groups"), e[0], e[1])
	}
}

// windowsMinDiskGi is the smallest disk Windows installs onto.
const windowsMinDiskGi = 64

// windowsConfigErrors are the platform's rules for a Windows machine, at plan
// time: {attribute, summary, detail}.
func windowsConfigErrors(m vmResourceModel) [][3]string {
	var errs [][3]string
	win := m.OS.ValueString() == "windows"
	if !win {
		if !m.WindowsEdition.IsNull() && !m.WindowsEdition.IsUnknown() && !m.OS.IsUnknown() {
			errs = append(errs, [3]string{"windows_edition", "windows_edition is for Windows",
				"Set os = \"windows\" to install Windows, or leave windows_edition out."})
		}
		return errs
	}
	if m.Desktop.ValueBool() {
		errs = append(errs, [3]string{"desktop", "desktop is for Ubuntu",
			"A Windows machine's desktop comes from windows_edition = \"desktop\" (the default); leave desktop out."})
	}
	if !m.DiskGi.IsNull() && !m.DiskGi.IsUnknown() && m.DiskGi.ValueInt64() < windowsMinDiskGi {
		errs = append(errs, [3]string{"disk_gi", "Disk too small for Windows",
			fmt.Sprintf("Windows needs a disk of at least %d GiB; disk_gi is %d.", windowsMinDiskGi, m.DiskGi.ValueInt64())})
	}
	if strings.EqualFold(m.Username.ValueString(), "Administrator") {
		errs = append(errs, [3]string{"username", "Username taken by Windows",
			"\"Administrator\" is Windows' own built-in account. Pick another name; it becomes an administrator."})
	}
	return errs
}

// windowsEditionDefault plans the edition the platform installs when it is
// left out: desktop on Windows, and nothing on Linux.
type windowsEditionDefault struct{}

func (windowsEditionDefault) Description(context.Context) string {
	return "desktop on Windows when left out; null otherwise"
}
func (d windowsEditionDefault) MarkdownDescription(ctx context.Context) string {
	return d.Description(ctx)
}
func (windowsEditionDefault) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.ConfigValue.IsNull() {
		return
	}
	var os types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("os"), &os)...)
	switch {
	case os.IsUnknown():
		resp.PlanValue = types.StringUnknown()
	case os.ValueString() == "windows":
		resp.PlanValue = types.StringValue("desktop")
	default:
		resp.PlanValue = types.StringNull()
	}
}

// vmConfigErrors are the platform's checks on the backup block, at plan time.
func vmConfigErrors(m vmResourceModel) [][2]string {
	b := m.Backup
	if b == nil {
		return nil
	}
	var errs [][2]string
	if b.Schedule.IsNull() || (!b.Schedule.IsUnknown() && strings.TrimSpace(b.Schedule.ValueString()) == "") {
		errs = append(errs, [2]string{"Backup schedule missing",
			"A backup block needs a schedule: @hourly, @daily, @weekly, @monthly or a 5-field cron expression."})
	} else if !b.Schedule.IsUnknown() && !validBackupSchedule(b.Schedule.ValueString()) {
		errs = append(errs, [2]string{"Backup schedule not understood",
			fmt.Sprintf("%q isn't @hourly, @daily, @weekly, @monthly or a 5-field cron expression.", b.Schedule.ValueString())})
	}
	if b.Keep.IsNull() {
		errs = append(errs, [2]string{"Backup keep missing", "A backup block needs keep: how many scheduled backups to keep, 1..100."})
	}
	return errs
}

// validBackupSchedule matches what the platform accepts: a macro or five
// cron fields.
func validBackupSchedule(s string) bool {
	switch s {
	case "@hourly", "@daily", "@weekly", "@monthly":
		return true
	}
	return len(strings.Fields(s)) == 5
}

// readVMBackup reads the machine's backup schedule back; one set or removed
// elsewhere shows as a change.
func readVMBackup(raw any) *vmBackupModel {
	b, _ := raw.(map[string]any)
	sched, _ := b["schedule"].(string)
	if sched == "" {
		return nil
	}
	m := &vmBackupModel{Schedule: types.StringValue(sched), Keep: types.Int64Null()}
	if v, ok := b["keep"].(float64); ok && v > 0 {
		m.Keep = types.Int64Value(int64(v))
	}
	return m
}

func (m vmResourceModel) workloadType() string {
	if m.OS.ValueString() == "windows" {
		return "vm-windows"
	}
	if m.Desktop.ValueBool() {
		return "vm-ubuntu-desktop"
	}
	return "vm-ubuntu"
}

// defaultWait is how long an apply waits for the machine when timeouts
// doesn't say: Windows installs itself on first start.
func (m vmResourceModel) defaultWait() time.Duration {
	if m.OS.ValueString() == "windows" {
		return 45 * time.Minute
	}
	return 15 * time.Minute
}

// vmWrite is what one write carries besides the machine's settings: the
// things the platform takes as instructions rather than keeps as state.
type vmWrite struct {
	// password is the login's new password; empty leaves the login alone.
	password string
	// stopAfter starts the stop clock ("4h"), or clears it ("off"); empty
	// leaves the stop time where it is.
	stopAfter string
	// create says this is the create body, where a machine's keys travel
	// inside credentials.
	create bool
	// devices and portGroups are the configuration's: sent only when it
	// writes them (an empty list removes them); left out, the platform keeps
	// what the machine has.
	devices, portGroups types.List
	// public is the configuration's: sent only when it writes it; left out,
	// the platform keeps what the machine has (a create: the workspace's
	// default).
	public types.Bool
}

// sends says what a write of these settings sends beside the machine's own:
// the devices and the port groups.
func (wr vmWrite) sends() (devices, groups bool) {
	return known(wr.devices), known(wr.portGroups)
}

// normalizeKey is a public key line the way the platform keeps it: single
// spaces, no padding.
func normalizeKey(line string) string { return strings.Join(strings.Fields(line), " ") }

// configuredKeys is the machine's own keys as configured, or nil when the
// configuration leaves them alone.
func configuredKeys(ctx context.Context, l types.List) []string {
	if l.IsNull() || l.IsUnknown() {
		return nil
	}
	var keys []string
	l.ElementsAs(ctx, &keys, false)
	return keys
}

// stopAfterToSend decides whether this update starts the stop clock: only when
// stop_after changed or the machine is being started again, never on an apply
// that merely touches something else — that would push the stop time back
// every time. Removing stop_after clears the stop time.
func stopAfterToSend(plan, state vmResourceModel) string {
	if plan.StopAfter.IsNull() {
		if !state.StopAfter.IsNull() {
			return "off"
		}
		return ""
	}
	if plan.Stopped.ValueBool() {
		return "" // a stopped machine has no clock to start
	}
	starting := state.Stopped.ValueBool() && !plan.Stopped.ValueBool()
	if starting || !plan.StopAfter.Equal(state.StopAfter) {
		return plan.StopAfter.ValueString()
	}
	return ""
}

// vmSpec builds the vm kind block.
func vmSpec(ctx context.Context, m vmResourceModel, wr vmWrite) map[string]any {
	spec := map[string]any{}
	// Ubuntu is the default the platform assumes; only another Linux is sent.
	// Windows is a type of its own, with its edition.
	switch os := m.OS.ValueString(); os {
	case "", "ubuntu":
	case "windows":
		edition := m.WindowsEdition.ValueString()
		if edition == "" {
			edition = "desktop"
		}
		spec["windowsEdition"] = edition
	default:
		spec["os"] = os
	}
	// A size still unknown (left out on a create) is the platform's to choose.
	if known(m.CPUs) {
		spec["cpus"] = m.CPUs.ValueInt64()
	}
	if known(m.MemoryGi) {
		spec["memory"] = fmt.Sprintf("%dGi", m.MemoryGi.ValueInt64())
	}
	if known(m.DiskGi) {
		spec["storageSize"] = fmt.Sprintf("%dGi", m.DiskGi.ValueInt64())
	}
	vmCoresSpec(m, spec)
	vmTimeZoneSpec(m, spec)
	if wr.create {
		vmPrivateSpec(m, spec)
	}
	vmDevicesSpec(wr.devices, spec)
	gpuRefSpec(m.GPU, spec)
	vmPublicSpec(wr.public, spec)
	if groups := portGroupsSpec(ctx, wr.portGroups); groups != nil {
		spec["portGroups"] = groups
	}
	keys := configuredKeys(ctx, m.SSHKeys)
	if wr.password != "" {
		creds := map[string]any{
			"username": m.Username.ValueString(),
			"password": wr.password,
		}
		if wr.create && len(keys) > 0 {
			creds["sshKeys"] = keys
		}
		spec["credentials"] = creds
	}
	// After create the keys live on the machine itself. An empty list is never
	// sent: the platform reads that as "keep what it has".
	if !wr.create && len(keys) > 0 {
		spec["sshKeys"] = keys
	}
	if wr.stopAfter != "" {
		spec["stopAfter"] = wr.stopAfter
	}
	// Unknown is a turn-on's to settle: left out, the platform opens an empty list.
	if known(m.AllowCIDRs) {
		var cidrs []string
		m.AllowCIDRs.ElementsAs(ctx, &cidrs, false)
		spec["allowCIDRs"] = cidrs
	}
	if !m.Port.IsNull() {
		var ports []vmPortModel
		m.Port.ElementsAs(ctx, &ports, false)
		out := make([]map[string]any, 0, len(ports))
		for _, p := range ports {
			e := map[string]any{"name": p.Name.ValueString(), "port": p.Port.ValueInt64()}
			if p.TCP.ValueBool() {
				e["tcp"] = true
			}
			if p.UDP.ValueBool() {
				e["udp"] = true
			}
			if p.Internal.ValueBool() {
				e["internal"] = true
			}
			out = append(out, e)
		}
		spec["ports"] = out
	}
	// Reach-only links, in the flat create body and the vm block alike, so
	// the save that stops a machine born stopped keeps them.
	if links := machineDatabaseLinks(m.Database); links != nil {
		spec["databases"] = links
	}
	if b := m.Backup; b != nil && b.Schedule.ValueString() != "" {
		spec["backup"] = map[string]any{"schedule": b.Schedule.ValueString(), "keep": b.Keep.ValueInt64()}
	}
	if pl := placementSpec(m.PlacementStrategy, m.PlacementHost, m.PlacementRegion); pl != nil {
		spec["placement"] = pl
	}
	return spec
}

func refreshVMStatus(ctx context.Context, c *client.Client, m *vmResourceModel, diags *diag.Diagnostics) {
	epType := types.ObjectType{AttrTypes: endpointAttrTypes}
	st, err := statusOf(ctx, c, m.Name.ValueString())
	m.RunningCoreSpeed, m.RunningMixed = runningCores(st)
	m.RunningCPUModel = runningCPUModel(st)
	if err != nil || st == nil {
		m.Ready = types.BoolValue(false)
		m.SSH = types.StringValue("")
		m.URL = types.StringValue("")
		m.Endpoints = types.ListValueMust(epType, []attr.Value{})
		return
	}
	m.Ready = types.BoolValue(st.Ready)
	m.SSH = types.StringValue(st.SSH)
	url := ""
	eps := make([]endpointModel, 0, len(st.Endpoints))
	for _, e := range st.Endpoints {
		if url == "" && e.URL != "" {
			url = e.URL
		}
		eps = append(eps, endpointModel{
			Name: types.StringValue(e.Name),
			URL:  types.StringValue(e.URL),
			Addr: types.StringValue(e.Addr),
			TCP:  types.BoolValue(e.TCP),
			UDP:  types.BoolValue(e.UDP),
		})
	}
	m.URL = types.StringValue(url)
	list, d := types.ListValueFrom(ctx, epType, eps)
	diags.Append(d...)
	m.Endpoints = list
}

// refreshVMSpec reads back what the platform decides: when the machine will
// stop, its keys when the configuration leaves them alone, its groups'
// offsets, its private address; it warns when the platform didn't keep the
// machine's cores, devices, groups, time zone or private address as the
// write (wr) sent them.
func refreshVMSpec(ctx context.Context, c *client.Client, m *vmResourceModel, wr vmWrite, diags *diag.Diagnostics) {
	var w *client.Workload
	if ws, err := c.Workloads(ctx); err == nil {
		w = findWorkload(ws, m.Name.ValueString())
	}
	sentDevices, sentGroups := wr.sends()
	if w == nil {
		m.ExpiresAt = types.StringValue("")
		if m.SSHKeys.IsUnknown() {
			m.SSHKeys = types.ListValueMust(types.StringType, []attr.Value{})
		}
		settleVMSizes(m, nil)
		settleVMCores(m, nil)
		settleVMDevices(m, nil, false, diags)
		settleVMPortGroups(ctx, m, nil, false, diags)
		if m.TimeZone.IsUnknown() {
			m.TimeZone = types.StringNull()
		}
		settleGPURef(&m.GPU, nil)
		settleVMPrivate(m, nil, diags)
		settleVMPublic(m, nil, false, diags)
		return
	}
	m.ExpiresAt = types.StringValue(w.ExpiresAt)
	if m.SSHKeys.IsUnknown() {
		m.SSHKeys = keyList(remoteKeys(w.VM))
	}
	settleVMSizes(m, w.VM)
	settleVMCores(m, w.VM)
	warnCoresNotKept(m.Name.ValueString(), *m, w.VM, diags)
	settleVMDevices(m, w.VM, sentDevices, diags)
	settleVMPortGroups(ctx, m, w.VM, sentGroups, diags)
	settleVMTimeZone(m, w.VM, diags)
	settleGPURef(&m.GPU, w.VM)
	settleVMPrivate(m, w.VM, diags)
	settleVMPublic(m, w.VM, known(wr.public), diags)
}

// readVMSizes fills the machine's sizes from the platform's copy: the
// default it chose for one the configuration leaves out, so the next write
// sends them back unchanged.
func readVMSizes(m *vmResourceModel, sp map[string]any) {
	m.CPUs = readCount(sp["cpus"])
	m.MemoryGi = readGi(m.MemoryGi, sp["memory"])
	m.DiskGi = readGi(m.DiskGi, sp["storageSize"])
}

// settleVMSizes resolves the sizes a write left unknown from the machine's
// settings (nil when they could not be read); planned ones stay as planned.
func settleVMSizes(m *vmResourceModel, sp map[string]any) {
	read := vmResourceModel{CPUs: types.Int64Null(), MemoryGi: types.Int64Null(), DiskGi: types.Int64Null()}
	if sp != nil {
		readVMSizes(&read, sp)
	}
	m.CPUs = settleInt64(m.CPUs, read.CPUs)
	m.MemoryGi = settleInt64(m.MemoryGi, read.MemoryGi)
	m.DiskGi = settleInt64(m.DiskGi, read.DiskGi)
}

// vmBlock is a workload's machine settings.
func vmBlock(w *client.Workload) map[string]any { return w.VM }

// remoteKeys is the machine's own keys as the platform keeps them.
func remoteKeys(vm map[string]any) []string {
	raw, _ := vm["sshKeys"].([]any)
	out := make([]string, 0, len(raw))
	for _, k := range raw {
		if s, ok := k.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func keyList(keys []string) types.List {
	vals := make([]attr.Value, 0, len(keys))
	for _, k := range keys {
		vals = append(vals, types.StringValue(k))
	}
	return types.ListValueMust(types.StringType, vals)
}

// sameKeys says whether two lists hold the same keys in the same order, however
// they are spaced.
func sameKeys(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if normalizeKey(a[i]) != normalizeKey(b[i]) {
			return false
		}
	}
	return true
}

// ModifyPlan settles the cores against dedicated_cores, refuses the changes
// the platform can't make (a time zone, a private address), and keeps expires_at quiet on an apply that
// doesn't move it.
func (r *vmResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	warnReachReplace(ctx, r.data, req, resp)
	if req.Plan.Raw.IsNull() {
		return // destroy
	}
	planVMCores(ctx, req, resp)
	if !resp.Diagnostics.HasError() {
		planVMPublic(ctx, req, resp)
	}
	if req.State.Raw.IsNull() || resp.Diagnostics.HasError() {
		return // create
	}
	var plan, state vmResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if e := timeZoneChange(plan, state); e != nil && !replacing(ctx, req) {
		resp.Diagnostics.AddAttributeError(path.Root("time_zone"), e[0], e[1])
		return
	}
	if e := privateChange(plan, state); e != nil && !replacing(ctx, req) {
		resp.Diagnostics.AddAttributeError(path.Root(e[0]), e[1], e[2])
		return
	}
	if keys := configuredKeys(ctx, plan.SSHKeys); keys != nil && len(keys) == 0 && len(state.SSHKeys.Elements()) > 0 {
		resp.Diagnostics.AddAttributeError(path.Root("ssh_keys"), "A machine's keys can't be emptied",
			"The platform keeps the last keys a machine was given, so an empty list would never take effect. "+
				"Replace the key with another one, or leave ssh_keys out to stop managing it here.")
		return
	}
	if stopAfterToSend(plan, state) == "" && plan.Stopped.Equal(state.Stopped) && !state.ExpiresAt.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("expires_at"), state.ExpiresAt)...)
	}
}

func (r *vmResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, cfg vmResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	wr := vmWrite{password: cfg.PasswordWO.ValueString(), create: true, devices: cfg.Devices, portGroups: cfg.PortGroups,
		public: cfg.Public}
	if !plan.Stopped.ValueBool() {
		wr.stopAfter = plan.StopAfter.ValueString()
	}
	body := vmSpec(ctx, plan, wr)
	body["id"] = plan.Name.ValueString()
	reach := reachOf(ctx, cfg.ReachableFrom)
	reachBody(body, reach)
	if err := r.data.Client.CreateWorkload(ctx, plan.workloadType(), body); err != nil {
		vmAPIDiag(&resp.Diagnostics, "Cannot create VM", err, plan)
		return
	}
	if plan.Stopped.ValueBool() {
		// Born stopped: create, then immediately halt (stopped lives on the
		// workload, not the create body).
		w := client.Workload{ID: plan.Name.ValueString(), Type: plan.workloadType(), Stopped: true, VM: vmSpec(ctx, plan, vmWrite{})}
		// The save replaces the machine: an allow list the create opened
		// (public on, none written) goes back as the platform holds it.
		if plan.AllowCIDRs.IsUnknown() {
			if ws, err := r.data.Client.Workloads(ctx); err == nil {
				if made := findWorkload(ws, w.ID); made != nil && made.VM != nil {
					if l, ok := made.VM["allowCIDRs"]; ok {
						w.VM["allowCIDRs"] = l
					}
				}
			}
		}
		if err := r.data.Client.UpdateWorkload(ctx, w.ID, w); err != nil {
			apiDiag(&resp.Diagnostics, "Cannot stop VM after create", err)
		}
	}
	createTimeout, td := plan.Timeouts.Create(ctx, plan.defaultWait())
	resp.Diagnostics.Append(td...)
	waitCtx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	if err := waitReady(waitCtx, r.data.Client, plan.Name.ValueString(), plan.Stopped.ValueBool()); err != nil {
		resp.Diagnostics.AddError("VM did not become ready", err.Error())
	}
	plan.PasswordWO = types.StringNull()
	refreshVMSpec(ctx, r.data.Client, &plan, wr, &resp.Diagnostics)
	refreshVMStatus(ctx, r.data.Client, &plan, &resp.Diagnostics)
	plan.ReachableFrom = settleReach(ctx, r.data.Client, plan.Name.ValueString(), plan.ReachableFrom, reach, &resp.Diagnostics)
	settleMachineDatabases(ctx, r.data.Client, plan.Name.ValueString(), "machine", plan.Database, vmBlock, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *vmResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state vmResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	ws, err := r.data.Client.Workloads(ctx)
	if err != nil {
		apiDiag(&resp.Diagnostics, "Cannot read workspace", err)
		return
	}
	w := findWorkload(ws, state.Name.ValueString())
	if w == nil || w.VM == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.Desktop = types.BoolValue(w.Type == "vm-ubuntu-desktop")
	state.WindowsEdition = types.StringNull()
	if w.Type == "vm-windows" {
		state.OS = types.StringValue("windows")
		edition, _ := w.VM["windowsEdition"].(string)
		if edition == "" {
			edition = "desktop"
		}
		state.WindowsEdition = types.StringValue(edition)
	} else if os, _ := w.VM["os"].(string); os != "" {
		state.OS = types.StringValue(os)
	} else {
		state.OS = types.StringValue("ubuntu")
	}
	state.Stopped = types.BoolValue(w.Stopped)
	state.ExpiresAt = types.StringValue(w.ExpiresAt)
	// Keep the keys as they were written unless the machine holds other ones.
	if remote := remoteKeys(w.VM); state.SSHKeys.IsNull() || !sameKeys(configuredKeys(ctx, state.SSHKeys), remote) {
		state.SSHKeys = keyList(remote)
	}
	sp := w.VM
	// The login's username is kept on the machine (never its password), so an
	// import reads it and doesn't plan a replacement.
	if u, _ := sp["username"].(string); u != "" {
		state.Username = types.StringValue(u)
	} else if creds, ok := sp["credentials"].(map[string]any); ok {
		if u, _ := creds["username"].(string); u != "" {
			state.Username = types.StringValue(u)
		}
	}
	readVMSizes(&state, sp)
	readVMCores(&state, sp)
	state.Devices = readVMDevices(sp)
	state.GPU = readGPURef(state.GPU, sp)
	state.TimeZone = refreshVMTimeZone(state.TimeZone, sp)
	refreshVMPrivate(&state, sp)
	state.PortGroups = alignPortGroups(ctx, readPortGroups(sp), state.PortGroups)
	state.AllowCIDRs = readAllowCIDRs(state.AllowCIDRs, sp)
	state.Public, state.PublicAddress = vmPublicRead(sp)
	state.Backup = readVMBackup(sp["backup"])
	state.Database = readMachineDatabases(sp)
	state.ReachableFrom = readReach(ctx, state.ReachableFrom, w.ReachableFrom)
	// A machine's placement fills in only what the platform holds, as it always has.
	strategy, host, region := readPlacement(sp)
	for _, f := range []struct{ read, state *types.String }{
		{&strategy, &state.PlacementStrategy}, {&host, &state.PlacementHost}, {&region, &state.PlacementRegion},
	} {
		if !f.read.IsNull() {
			*f.state = *f.read
		}
	}
	refreshVMStatus(ctx, r.data.Client, &state, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *vmResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, cfg, state vmResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	password := ""
	if !plan.PasswordWOVersion.Equal(state.PasswordWOVersion) {
		password = cfg.PasswordWO.ValueString()
	}
	reach := reachOf(ctx, cfg.ReachableFrom)
	wr := vmWrite{password: password, stopAfter: stopAfterToSend(plan, state), devices: cfg.Devices, portGroups: cfg.PortGroups,
		public: cfg.Public}
	w := client.Workload{
		ID:            plan.Name.ValueString(),
		Type:          plan.workloadType(),
		Stopped:       plan.Stopped.ValueBool(),
		VM:            vmSpec(ctx, plan, wr),
		ReachableFrom: reach,
	}
	if err := r.data.Client.UpdateWorkload(ctx, w.ID, w); err != nil {
		vmAPIDiag(&resp.Diagnostics, "Cannot update VM", err, plan)
		return
	}
	createTimeout, td := plan.Timeouts.Create(ctx, plan.defaultWait())
	resp.Diagnostics.Append(td...)
	waitCtx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	if err := waitReady(waitCtx, r.data.Client, w.ID, plan.Stopped.ValueBool()); err != nil {
		resp.Diagnostics.AddError("VM did not become ready after update", err.Error())
	}
	plan.PasswordWO = types.StringNull()
	refreshVMSpec(ctx, r.data.Client, &plan, wr, &resp.Diagnostics)
	refreshVMStatus(ctx, r.data.Client, &plan, &resp.Diagnostics)
	plan.ReachableFrom = settleReach(ctx, r.data.Client, w.ID, plan.ReachableFrom, reach, &resp.Diagnostics)
	settleMachineDatabases(ctx, r.data.Client, w.ID, "machine", plan.Database, vmBlock, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *vmResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state vmResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.data.Client.DeleteWorkload(ctx, state.Name.ValueString()); err != nil {
		apiDiag(&resp.Diagnostics, "Cannot delete VM", err)
		return
	}
	deleteTimeout, td := state.Timeouts.Delete(ctx, 10*time.Minute)
	resp.Diagnostics.Append(td...)
	waitCtx, cancel := context.WithTimeout(ctx, deleteTimeout)
	defer cancel()
	if err := waitGone(waitCtx, r.data.Client, state.Name.ValueString()); err != nil {
		resp.Diagnostics.AddWarning("Deletion still in progress", err.Error())
	}
}

func (r *vmResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("password_wo_version"), int64(1))...)
}
