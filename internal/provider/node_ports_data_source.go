package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/qalby-tech/terraform-provider-livellm/internal/client"
)

// data.livellm_node_ports — the port range a Static mirrored group's numbers
// come from, and the numbers in it this workspace holds. Numbers other
// workspaces hold are never listed: naming one is refused at apply.
type nodePortsDataSource struct {
	data *providerData
}

func NewNodePortsDataSource() datasource.DataSource {
	return &nodePortsDataSource{}
}

func (d *nodePortsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_node_ports"
}

var nodePortAttrTypes = map[string]attr.Type{
	"port":     types.Int64Type,
	"resource": types.StringType,
	"group":    types.StringType,
}

func (d *nodePortsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The port range for a machine's port groups and the numbers in it this workspace holds.",
		Attributes: map[string]schema.Attribute{
			"from": schema.Int64Attribute{Computed: true, Description: "The range's first number."},
			"to":   schema.Int64Attribute{Computed: true, Description: "The range's last number."},
			"in_use": schema.ListNestedAttribute{
				Computed:    true,
				Description: "The numbers this workspace holds.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"port":     schema.Int64Attribute{Computed: true, Description: "The number."},
					"resource": schema.StringAttribute{Computed: true, Description: "The resource that holds it; null when unknown."},
					"group":    schema.StringAttribute{Computed: true, Description: "The port group that holds it; null for none."},
				}},
			},
		},
	}
}

func (d *nodePortsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.data = providerDataOf(req.ProviderData, &resp.Diagnostics)
}

type nodePortsModel struct {
	From  types.Int64 `tfsdk:"from"`
	To    types.Int64 `tfsdk:"to"`
	InUse types.List  `tfsdk:"in_use"`
}

func (d *nodePortsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	n, err := d.data.Client.NodePorts(ctx)
	var apiErr *client.APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.RouteMissing():
		resp.Diagnostics.AddError("Cannot read the node ports",
			"The platform has no node ports route: this needs LiveLLM API 0.103.7 or newer.")
		return
	case err != nil:
		resp.Diagnostics.AddError("Cannot read the node ports", err.Error())
		return
	}
	orNull := func(s string) types.String {
		if s == "" {
			return types.StringNull()
		}
		return types.StringValue(s)
	}
	rows := make([]attr.Value, 0, len(n.InUse))
	for _, u := range n.InUse {
		rows = append(rows, types.ObjectValueMust(nodePortAttrTypes, map[string]attr.Value{
			"port":     types.Int64Value(int64(u.Port)),
			"resource": orNull(u.Resource),
			"group":    orNull(u.Group),
		}))
	}
	m := nodePortsModel{
		From:  types.Int64Value(int64(n.From)),
		To:    types.Int64Value(int64(n.To)),
		InUse: types.ListValueMust(types.ObjectType{AttrTypes: nodePortAttrTypes}, rows),
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, m)...)
}
