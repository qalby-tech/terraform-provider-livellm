package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/qalby-tech/terraform-provider-livellm/internal/client"
)

// fakeAPI is a platform answering one GET path with status and body; any
// other request fails the test (a data source never writes).
func fakeAPI(t *testing.T, path string, status int, body string) *providerData {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != path {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &providerData{Client: client.New(srv.URL, "llc_test")}
}

// readDataSource reads d with cfg (attribute → value; the rest null).
func readDataSource(t *testing.T, d datasource.DataSource, pd *providerData, cfg map[string]tftypes.Value) (datasource.ReadResponse, tfsdk.State) {
	t.Helper()
	ctx := context.Background()
	d.(datasource.DataSourceWithConfigure).Configure(ctx, datasource.ConfigureRequest{ProviderData: pd}, &datasource.ConfigureResponse{})
	var sr datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &sr)
	ty := sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
	vals := map[string]tftypes.Value{}
	for name, at := range ty.AttributeTypes {
		vals[name] = tftypes.NewValue(at, nil)
		if v, ok := cfg[name]; ok {
			vals[name] = v
		}
	}
	resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(ty, nil)}}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(ty, vals)}}, &resp)
	return resp, resp.State
}

func readScreenServer(t *testing.T, status int, body string) (datasource.ReadResponse, screenServerModel) {
	t.Helper()
	resp, st := readDataSource(t, NewScreenServerDataSource(), fakeAPI(t, "/v1/workloads/box/screen-server", status, body),
		map[string]tftypes.Value{"vm": tftypes.NewValue(tftypes.String, "box")})
	var m screenServerModel
	if !resp.Diagnostics.HasError() {
		st.Get(context.Background(), &m)
	}
	return resp, m
}

func TestScreenServerRead(t *testing.T) {
	_, m := readScreenServer(t, 200, `{"state":"working","detail":"virtual monitor on the GPU","log":["a","b"]}`)
	var logs []string
	m.Log.ElementsAs(context.Background(), &logs, false)
	if m.State != types.StringValue("working") || m.Detail.ValueString() != "virtual monitor on the GPU" || len(logs) != 2 {
		t.Fatalf("read %+v", m)
	}
	_, m = readScreenServer(t, 200, `{"state":"none"}`)
	if m.State.ValueString() != "none" || m.Detail.ValueString() != "" || m.Log.IsNull() {
		t.Fatalf("none: %+v", m)
	}
}

// A stopped or unreachable machine is a state, never a failed plan; an API
// without the route says which version it needs.
func TestScreenServerRefusals(t *testing.T) {
	_, m := readScreenServer(t, 409, `{"error":"box is stopped","code":"machine_stopped"}`)
	if m.State.ValueString() != "machine-stopped" || m.Detail.ValueString() != "box is stopped" {
		t.Fatalf("409: %+v", m)
	}
	_, m = readScreenServer(t, 409, `{"error":"restart it once","code":"machine_unreachable"}`)
	if m.State.ValueString() != "machine-unreachable" {
		t.Fatalf("409 unreachable: %+v", m)
	}
	_, m = readScreenServer(t, 504, `{"error":"box doesn't answer","code":"machine_unreachable"}`)
	if m.State.ValueString() != "machine-unreachable" {
		t.Fatalf("504: %+v", m)
	}
	resp, _ := readScreenServer(t, 404, "404 page not found\n")
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "0.103.7") {
		t.Fatalf("route missing: %v", resp.Diagnostics)
	}
	resp, _ = readScreenServer(t, 502, `{"error":"box didn't answer"}`)
	if !resp.Diagnostics.HasError() {
		t.Fatal("502 should fail")
	}
}
