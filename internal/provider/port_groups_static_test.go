package provider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// static is a Static mirrored group as a configuration writes it: ports and
// no count, the group's protocols.
func static(name string, tcp, udp bool, ns ...int64) portGroupModel {
	g := group(name)
	g.Mirrored = types.BoolValue(true)
	if tcp {
		g.TCP = types.BoolValue(true)
	}
	if udp {
		g.UDP = types.BoolValue(true)
	}
	ps := make([]groupPortModel, 0, len(ns))
	for _, n := range ns {
		ps = append(ps, gport(n, false))
	}
	g.Ports = groupPortList(ps)
	return g
}

// assertPlanKeepsConfig is Terraform core's rule on a plan: every value the
// configuration writes is planned as written, a list at its length and in
// its order. A plan that breaks it fails as "Provider produced invalid plan".
func assertPlanKeepsConfig(t *testing.T, cfg []portGroupModel, planned types.List) {
	t.Helper()
	got := groupsOf(t, planned)
	if len(got) != len(cfg) {
		t.Fatalf("planned %d groups, configured %d", len(got), len(cfg))
	}
	same := func(what string, c, p attr.Value) {
		if !c.IsNull() && !c.Equal(p) {
			t.Errorf("%s: configured %v, planned %v", what, c, p)
		}
	}
	for i, c := range cfg {
		p := got[i]
		n := c.Name.ValueString()
		same(n+".name", c.Name, p.Name)
		same(n+".mirrored", c.Mirrored, p.Mirrored)
		same(n+".count", c.Count, p.Count)
		same(n+".tcp", c.TCP, p.TCP)
		same(n+".udp", c.UDP, p.UDP)
		same(n+".allow_cidrs", c.AllowCIDRs, p.AllowCIDRs)
		if c.Ports.IsNull() || c.Ports.IsUnknown() {
			continue
		}
		if p.Ports.IsUnknown() {
			t.Errorf("%s.ports: configured, planned unknown", n)
			continue
		}
		cp, pp := groupPortsOf(t, c.Ports), groupPortsOf(t, p.Ports)
		if len(cp) != len(pp) {
			t.Errorf("%s.ports: configured %d, planned %d", n, len(cp), len(pp))
			continue
		}
		for j := range cp {
			same(n+".ports.port", cp[j].Port, pp[j].Port)
			same(n+".ports.tcp", cp[j].TCP, pp[j].TCP)
			same(n+".ports.udp", cp[j].UDP, pp[j].UDP)
		}
	}
}

// held is what the platform answers for these groups once saved, as Read
// keeps it (aligned to prior's order).
func held(t *testing.T, body string, prior types.List) types.List {
	t.Helper()
	var sp map[string]any
	if err := json.Unmarshal([]byte(body), &sp); err != nil {
		t.Fatal(err)
	}
	return alignPortGroups(context.Background(), readPortGroups(sp), prior)
}

func portNumbers(t *testing.T, l types.List) []int64 {
	t.Helper()
	var out []int64
	for _, p := range groupPortsOf(t, l) {
		out = append(out, p.Port.ValueInt64())
	}
	return out
}

func eqInts(a []int64, b ...int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A Static group plans known: its numbers as written, count their number,
// each port the group's protocols as the platform writes them; the same
// numbers plan no change, written in any order; another set plans the new
// count and numbers. A Dynamic group plans as before.
func TestPlanStaticPortGroups(t *testing.T) {
	ctx := context.Background()
	var diags diag.Diagnostics
	plan := func(cfg []portGroupModel, prior types.List) types.List {
		t.Helper()
		var was []portGroupModel
		if known(prior) {
			was = groupsOf(t, prior)
		}
		got := planPortGroups(ctx, cfg, was, &diags)
		if diags.HasError() {
			t.Fatal(diags)
		}
		assertPlanKeepsConfig(t, cfg, got)
		return got
	}

	// Create.
	stream := static("stream", true, true, 30050, 30051, 30052)
	created := plan([]portGroupModel{stream}, types.ListNull(portGroupType))
	g := groupsOf(t, created)[0]
	if g.Count.ValueInt64() != 3 || !g.Offset.Equal(types.Int64Value(0)) || !eqInts(portNumbers(t, g.Ports), 30050, 30051, 30052) {
		t.Fatalf("static create: %+v", g)
	}
	for _, p := range groupPortsOf(t, g.Ports) {
		if !p.TCP.ValueBool() || !p.UDP.ValueBool() {
			t.Errorf("static create port %+v", p)
		}
	}
	body := `{"portGroups":[{"name":"stream","mirrored":true,"count":3,"tcp":true,"udp":true,"ports":[
		{"port":30050,"tcp":true,"udp":true},{"port":30051,"tcp":true,"udp":true},{"port":30052,"tcp":true,"udp":true}]}]}`
	state := held(t, body, created)
	if !state.Equal(created) {
		t.Fatalf("static create: planned %v\nheld %v", created, state)
	}

	// Unchanged: no diff.
	if got := plan([]portGroupModel{stream}, state); !got.Equal(state) {
		t.Errorf("static unchanged: %v\nstate %v", got, state)
	}

	// Unsorted: kept as written. Applied, the platform's sorted answer reads
	// back in the written order, and the next plan has no diff, also with a
	// group added before it.
	unsorted := static("stream", true, true, 30052, 30050, 30051)
	got := plan([]portGroupModel{unsorted}, state)
	if !eqInts(portNumbers(t, groupsOf(t, got)[0].Ports), 30052, 30050, 30051) {
		t.Fatalf("static unsorted: %v", got)
	}
	state = held(t, body, got)
	if !state.Equal(got) {
		t.Fatalf("static unsorted read: %v\nplanned %v", state, got)
	}
	if again := plan([]portGroupModel{unsorted}, state); !again.Equal(state) {
		t.Errorf("static unsorted again: %v\nstate %v", again, state)
	}
	web := group("web")
	web.Ports = ports(gport(8080, false))
	both := plan([]portGroupModel{web, unsorted}, state)
	if s := groupsOf(t, both)[1]; !s.Ports.Equal(groupsOf(t, state)[0].Ports) || s.Count.ValueInt64() != 3 {
		t.Errorf("static after an added group: %+v", s)
	}

	// Imported (state sorted), written unsorted: planned as written, a
	// reorder only.
	sorted := held(t, body, types.ListNull(portGroupType))
	plan([]portGroupModel{unsorted}, sorted)

	// A number added.
	added := plan([]portGroupModel{static("stream", true, true, 30050, 30051, 30052, 30053)}, state)
	if g := groupsOf(t, added)[0]; g.Count.ValueInt64() != 4 || !eqInts(portNumbers(t, g.Ports), 30050, 30051, 30052, 30053) {
		t.Errorf("a number added: %+v", g)
	}
	// A number changed.
	changed := plan([]portGroupModel{static("stream", true, true, 30050, 30051, 30060)}, state)
	if g := groupsOf(t, changed)[0]; g.Count.ValueInt64() != 3 || changed.Equal(state) || !eqInts(portNumbers(t, g.Ports), 30050, 30051, 30060) {
		t.Errorf("a number changed: %+v", g)
	}
	// Protocols changed: every port follows the group.
	udpOnly := plan([]portGroupModel{static("stream", false, true, 30052, 30050, 30051)}, state)
	for _, p := range groupPortsOf(t, groupsOf(t, udpOnly)[0].Ports) {
		if p.TCP.ValueBool() || !p.UDP.ValueBool() {
			t.Errorf("udp only: %+v", p)
		}
	}
	// Neither protocol: TCP on each port.
	plain := plan([]portGroupModel{static("plain", false, false, 30070)}, types.ListNull(portGroupType))
	if p := groupPortsOf(t, groupsOf(t, plain)[0].Ports)[0]; !p.TCP.ValueBool() || p.UDP.ValueBool() {
		t.Errorf("neither: %+v", p)
	}

	// Dynamic unchanged: its numbers kept, no diff.
	ftp := group("ftp")
	ftp.Mirrored, ftp.Count = types.BoolValue(true), types.Int64Value(2)
	dyn := held(t, `{"portGroups":[{"name":"ftp","mirrored":true,"count":2,"ports":[{"port":41000,"tcp":true},{"port":41001,"tcp":true}]}]}`,
		types.ListNull(portGroupType))
	if got := plan([]portGroupModel{ftp}, dyn); !got.Equal(dyn) {
		t.Errorf("dynamic unchanged: %v\nstate %v", got, dyn)
	}
	// A Dynamic group made Static at its own numbers: no diff either.
	if got := plan([]portGroupModel{static("ftp", false, false, 41000, 41001)}, dyn); !got.Equal(dyn) {
		t.Errorf("dynamic named as static: %v\nstate %v", got, dyn)
	}
	// Static ports not known yet: count and ports after the apply.
	unk := static("u", false, false)
	unk.Ports = types.ListUnknown(groupPortType)
	if g := groupsOf(t, plan([]portGroupModel{unk}, types.ListNull(portGroupType)))[0]; !g.Count.IsUnknown() || !g.Ports.IsUnknown() {
		t.Errorf("unknown ports: %+v", g)
	}
}

// Read: the platform's sorted numbers in the order state holds them when they
// are the same numbers; another set reads as the platform holds it.
func TestAlignPortGroups(t *testing.T) {
	prior := portGroupList([]portGroupModel{static("stream", false, false, 30052, 30050)})
	body := `{"portGroups":[{"name":"stream","mirrored":true,"count":2,"ports":[{"port":30050,"tcp":true},{"port":30052,"tcp":true}]}]}`
	if got := portNumbers(t, groupsOf(t, held(t, body, prior))[0].Ports); !eqInts(got, 30052, 30050) {
		t.Errorf("same numbers: %v", got)
	}
	moved := portGroupList([]portGroupModel{static("stream", false, false, 30061, 30060)})
	if got := portNumbers(t, groupsOf(t, held(t, body, moved))[0].Ports); !eqInts(got, 30050, 30052) {
		t.Errorf("other numbers: %v", got)
	}
	if got := held(t, body, types.ListNull(portGroupType)); !got.Equal(held(t, body, types.ListUnknown(portGroupType))) {
		t.Errorf("no prior: %v", got)
	}
}

// Sent: a Static group as its ports and no count, in the order written; a
// Dynamic one as its count.
func TestPortGroupsSpecStatic(t *testing.T) {
	ctx := context.Background()
	ftp := group("ftp")
	ftp.Mirrored, ftp.Count = types.BoolValue(true), types.Int64Value(2)
	b, _ := json.Marshal(portGroupsSpec(ctx, portGroupList([]portGroupModel{static("stream", true, true, 30052, 30050), ftp})))
	want := `[{"mirrored":true,"name":"stream","ports":[{"port":30052},{"port":30050}],"tcp":true,"udp":true},` +
		`{"count":2,"mirrored":true,"name":"ftp"}]`
	if string(b) != want {
		t.Errorf("sent %s\nwant %s", b, want)
	}
}

// Refused at plan: count and ports together, per-port protocols on a mirrored
// group, a number twice, neither count nor ports. A Static group alone is fine.
func TestStaticPortGroupErrors(t *testing.T) {
	ctx := context.Background()
	if errs := portGroupErrors(ctx, portGroupList([]portGroupModel{static("stream", true, true, 30050, 30051)})); len(errs) != 0 {
		t.Errorf("static: %v", errs)
	}
	both := static("both", false, false, 30050)
	both.Count = types.Int64Value(1)
	perPort := static("pp", false, false)
	perPort.Ports = ports(gport(30060, true), gport(30061, true))
	twice := static("twice", false, false, 30070, 30070)
	neither := group("neither")
	neither.Mirrored = types.BoolValue(true)
	empty := static("empty", false, false)
	var got []string
	for _, e := range portGroupErrors(ctx, portGroupList([]portGroupModel{both, perPort, twice, neither, empty})) {
		got = append(got, e[0])
	}
	all := strings.Join(got, "|")
	for _, want := range []string{"count and ports together", "tcp and udp on a mirrored group's ports", "A port in two places",
		"A mirrored group needs count or ports", "A group needs its ports"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in %v", want, got)
		}
	}
	if n := strings.Count(all, "tcp and udp on a mirrored group's ports"); n != 1 {
		t.Errorf("per-port protocols said %d times", n)
	}
	// Not known yet (a variable under terraform validate): judged at plan.
	maybe := static("maybe", false, false, 30080)
	maybe.Count = types.Int64Unknown()
	maybeDyn := group("dyn")
	maybeDyn.Mirrored, maybeDyn.Count, maybeDyn.Ports = types.BoolValue(true), types.Int64Value(2), types.ListUnknown(groupPortType)
	if errs := portGroupErrors(ctx, portGroupList([]portGroupModel{maybe, maybeDyn})); len(errs) != 0 {
		t.Errorf("unknown count or ports: %v", errs)
	}
}

// mirrored not known at plan, ports written: count and each protocol after
// the apply, the written numbers kept.
func TestPlanPortGroupsMirroredUnknown(t *testing.T) {
	ctx := context.Background()
	var diags diag.Diagnostics
	g := static("s", false, false, 30090, 30091)
	g.Mirrored = types.BoolUnknown()
	cfg := []portGroupModel{g}
	planned := planPortGroups(ctx, cfg, nil, &diags)
	assertPlanKeepsConfig(t, cfg, planned)
	p := groupsOf(t, planned)[0]
	if !p.Count.IsUnknown() || !p.Offset.IsUnknown() || !groupPortsOf(t, p.Ports)[0].TCP.IsUnknown() {
		t.Errorf("planned %+v", p)
	}
	// Settled from a Static answer: no warning.
	var sp map[string]any
	_ = json.Unmarshal([]byte(`{"portGroups":[{"name":"s","mirrored":true,"count":2,"ports":[{"port":30090,"tcp":true},{"port":30091,"tcp":true}]}]}`), &sp)
	m := vmResourceModel{Name: types.StringValue("box"), PortGroups: planned}
	settleVMPortGroups(ctx, &m, sp, true, &diags)
	if diags.WarningsCount() != 0 || groupsOf(t, m.PortGroups)[0].Count.ValueInt64() != 2 {
		t.Errorf("settled %v %v", m.PortGroups, diags)
	}
}

// After a write: a Static group planned unsorted and answered sorted settles
// as planned, with no warning.
func TestSettleStaticPortGroup(t *testing.T) {
	ctx := context.Background()
	var diags diag.Diagnostics
	planned := planPortGroups(ctx, []portGroupModel{static("stream", false, true, 30052, 30050)}, nil, &diags)
	var sp map[string]any
	_ = json.Unmarshal([]byte(`{"portGroups":[{"name":"stream","mirrored":true,"count":2,"udp":true,
		"ports":[{"port":30050,"udp":true},{"port":30052,"udp":true}]}]}`), &sp)
	m := vmResourceModel{Name: types.StringValue("box"), PortGroups: planned}
	settleVMPortGroups(ctx, &m, sp, true, &diags)
	if !m.PortGroups.Equal(planned) || diags.WarningsCount() != 0 || diags.HasError() {
		t.Errorf("settled %v\nplanned %v\n%v", m.PortGroups, planned, diags)
	}
}
