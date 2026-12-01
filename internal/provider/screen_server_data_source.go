package provider

import (
	"context"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/qalby-tech/terraform-provider-livellm/internal/client"
)

// data.livellm_screen_server — a Windows machine's screen server, which shows
// a desktop drawn on a GPU in the console. Every Windows machine made on
// LiveLLM API 0.103.7 or newer has it; this reads where it is. Installing it
// on a machine made before is the console's or the CLI's: nothing here
// installs it.
type screenServerDataSource struct {
	data *providerData
}

func NewScreenServerDataSource() datasource.DataSource {
	return &screenServerDataSource{}
}

func (d *screenServerDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_screen_server"
}

func (d *screenServerDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Windows machine's screen server: working, installing, failed or none.",
		Attributes: map[string]schema.Attribute{
			"vm": schema.StringAttribute{
				Required:    true,
				Description: "The machine's id (livellm_vm's id).",
			},
			"state": schema.StringAttribute{
				Computed: true,
				Description: "working, installing, failed (detail says why), none (a machine made before it: install " +
					"it from the console or with the CLI), unsupported (not a Windows machine); or machine-stopped and " +
					"machine-unreachable when it can't be read now (detail says why).",
			},
			"detail": schema.StringAttribute{
				Computed:    true,
				Description: "What is set up, or why it failed. Empty when there is none.",
			},
			"log": schema.ListAttribute{
				Computed:    true,
				ElementType: types.StringType,
				Description: "The last lines of the screen server program's log in the machine.",
			},
		},
	}
}

func (d *screenServerDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerDataOf(req.ProviderData, &resp.Diagnostics)
}

type screenServerModel struct {
	VM     types.String `tfsdk:"vm"`
	State  types.String `tfsdk:"state"`
	Detail types.String `tfsdk:"detail"`
	Log    types.List   `tfsdk:"log"`
}

func (d *screenServerDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m screenServerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := m.VM.ValueString()
	srv, err := d.data.Client.ScreenServer(ctx, id)
	var apiErr *client.APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.RouteMissing():
		resp.Diagnostics.AddError("Cannot read the screen server",
			"The platform has no screen server route: this needs LiveLLM API 0.103.7 or newer.")
		return
	case errors.As(err, &apiErr) && (apiErr.Status == http.StatusConflict || apiErr.Status == http.StatusGatewayTimeout):
		// A stopped machine, or one the platform can't get onto now: a
		// state, so a plan doesn't fail for it.
		state := "machine-unreachable"
		if apiErr.Code() == "machine_stopped" {
			state = "machine-stopped"
		}
		srv = &client.ScreenServer{State: state, Detail: apiErr.Message()}
	case err != nil:
		resp.Diagnostics.AddError("Cannot read the screen server of "+id, err.Error())
		return
	}
	logs := srv.Log
	if logs == nil {
		logs = []string{}
	}
	list, diags := types.ListValueFrom(ctx, types.StringType, logs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	m.State = types.StringValue(srv.State)
	m.Detail = types.StringValue(srv.Detail)
	m.Log = list
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}
