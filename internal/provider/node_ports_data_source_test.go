package provider

import (
	"context"
	"strings"
	"testing"
)

func TestNodePortsRead(t *testing.T) {
	ctx := context.Background()
	resp, st := readDataSource(t, NewNodePortsDataSource(), fakeAPI(t, "/v1/node-ports", 200,
		`{"from":30000,"to":32767,"inUse":[{"port":30001,"resource":"gpu-box","group":"stream"},{"port":30500,"resource":"web"},{"port":30600}]}`), nil)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var m nodePortsModel
	st.Get(ctx, &m)
	type row struct {
		Port     int64   `tfsdk:"port"`
		Resource *string `tfsdk:"resource"`
		Group    *string `tfsdk:"group"`
	}
	var rows []row
	if d := m.InUse.ElementsAs(ctx, &rows, false); d.HasError() {
		t.Fatal(d)
	}
	if m.From.ValueInt64() != 30000 || m.To.ValueInt64() != 32767 || len(rows) != 3 {
		t.Fatalf("read %+v %+v", m, rows)
	}
	if rows[0].Port != 30001 || *rows[0].Resource != "gpu-box" || *rows[0].Group != "stream" ||
		*rows[1].Resource != "web" || rows[1].Group != nil || rows[2].Resource != nil {
		t.Errorf("rows %+v", rows)
	}
	resp, _ = readDataSource(t, NewNodePortsDataSource(), fakeAPI(t, "/v1/node-ports", 200, `{"from":30000,"to":32767,"inUse":[]}`), nil)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	resp, _ = readDataSource(t, NewNodePortsDataSource(), fakeAPI(t, "/v1/node-ports", 404, "404 page not found\n"), nil)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "0.103.7") {
		t.Fatalf("route missing: %v", resp.Diagnostics)
	}
	resp, _ = readDataSource(t, NewNodePortsDataSource(), fakeAPI(t, "/v1/node-ports", 503, `{"error":"Ports can't be read right now."}`), nil)
	if !resp.Diagnostics.HasError() {
		t.Fatal("503 should fail")
	}
}
