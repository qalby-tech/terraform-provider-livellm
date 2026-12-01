package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/qalby-tech/terraform-provider-livellm/internal/client"
)

// public is optional and computed, kept when left out; public_address is
// computed only; allow_cidrs is optional and computed.
func TestPublicAttributes(t *testing.T) {
	ctx := context.Background()
	var resp resource.SchemaResponse
	NewVMResource().Schema(ctx, resource.SchemaRequest{}, &resp)
	if d := resp.Schema.ValidateImplementation(ctx); d.HasError() {
		t.Fatalf("schema: %v", d)
	}
	p, ok := resp.Schema.Attributes["public"].(schema.BoolAttribute)
	if !ok || !p.Optional || !p.Computed || p.Default != nil || len(p.PlanModifiers) != 1 {
		t.Fatalf("public: %+v", resp.Schema.Attributes["public"])
	}
	if _, ok := p.PlanModifiers[0].(keepKnownBool); !ok {
		t.Errorf("public: plan modifier %T", p.PlanModifiers[0])
	}
	for _, m := range p.PlanModifiers {
		var r planmodifier.BoolResponse
		m.PlanModifyBool(ctx, planmodifier.BoolRequest{}, &r)
		if r.RequiresReplace {
			t.Error("public: replaces the machine")
		}
	}
	// Remote Desktop: the API keeps a true sent to a machine that reads true
	// by default unset, so true alone never promises it.
	if !strings.Contains(p.Description, "Remote Desktop too, only when true is written at create or turned on from false") {
		t.Errorf("public: description %q", p.Description)
	}
	a, ok := resp.Schema.Attributes["public_address"].(schema.StringAttribute)
	if !ok || a.Optional || !a.Computed {
		t.Fatalf("public_address: %+v", resp.Schema.Attributes["public_address"])
	}
	l, ok := resp.Schema.Attributes["allow_cidrs"].(schema.ListAttribute)
	if !ok || !l.Optional || !l.Computed {
		t.Fatalf("allow_cidrs: %+v", resp.Schema.Attributes["allow_cidrs"])
	}
}

// Left out, public keeps what state holds and is the platform's where state
// holds none; written, it is as written.
func TestKeepKnownBool(t *testing.T) {
	ctx := context.Background()
	run := func(cfg, st types.Bool) types.Bool {
		req := planmodifier.BoolRequest{ConfigValue: cfg, StateValue: st, PlanValue: types.BoolUnknown()}
		if known(cfg) {
			req.PlanValue = cfg
		}
		resp := &planmodifier.BoolResponse{PlanValue: req.PlanValue}
		keepKnownBool{}.PlanModifyBool(ctx, req, resp)
		return resp.PlanValue
	}
	if v := run(types.BoolNull(), types.BoolNull()); !v.IsUnknown() {
		t.Errorf("create, left out: %v", v)
	}
	if v := run(types.BoolNull(), types.BoolValue(false)); !v.Equal(types.BoolValue(false)) {
		t.Errorf("left out, off: %v", v)
	}
	if v := run(types.BoolNull(), types.BoolValue(true)); !v.Equal(types.BoolValue(true)) {
		t.Errorf("left out, on: %v", v)
	}
	if v := run(types.BoolValue(false), types.BoolValue(true)); !v.Equal(types.BoolValue(false)) {
		t.Errorf("written: %v", v)
	}
}

func TestPublicTurn(t *testing.T) {
	on, off, null, unk := types.BoolValue(true), types.BoolValue(false), types.BoolNull(), types.BoolUnknown()
	for _, c := range []struct {
		name              string
		create            bool
		cfg, plan, state  types.Bool
		wantKnown, wantOn bool
	}{
		{"create, left out", true, null, unk, null, true, false},
		{"create, true", true, on, on, null, true, true},
		{"create, false", true, off, off, null, true, false},
		{"create, not known yet", true, unk, unk, null, false, false},
		{"save, false to true", false, on, on, off, true, true},
		{"save, true to false", false, off, off, on, true, false},
		{"save, left out", false, null, off, off, true, false},
		{"save, on stays", false, on, on, on, true, false},
		{"save, not known yet from off", false, unk, unk, off, false, false},
		{"save, state never read, on", false, on, on, null, false, false},
		{"save, state never read, left out", false, null, unk, null, false, false},
		{"save, state never read, off", false, off, off, null, true, false},
	} {
		got := publicTurn(c.create, c.cfg, c.plan, c.state)
		if got.IsUnknown() == c.wantKnown || (c.wantKnown && got.ValueBool() != c.wantOn) {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestPlanAllowCIDRs(t *testing.T) {
	null := types.ListNull(types.StringType)
	empty := stringList(nil)
	some := stringList([]string{"203.0.113.0/24"})
	on, off, unk := types.BoolValue(true), types.BoolValue(false), types.BoolUnknown()
	unknownL := types.ListUnknown(types.StringType)
	for _, c := range []struct {
		name       string
		create     bool
		cfg, state types.List
		turn       types.Bool
		want       types.List
		refused    bool
		cfgPublic  types.Bool // null unless set
	}{
		{"create, left out", true, null, null, off, null, false, types.BoolNull()},
		{"create, public true, left out", true, null, null, on, unknownL, false, types.BoolNull()},
		{"create, public not known, left out", true, null, null, unk, unknownL, false, unk},
		{"create, public true, written", true, some, null, on, some, false, types.BoolNull()},
		{"create, public true, empty", true, empty, null, on, empty, true, on},
		{"create, public false, empty", true, empty, null, off, empty, false, off},
		{"save, left out keeps", false, null, some, off, some, false, types.BoolNull()},
		{"save, left out keeps none", false, null, null, off, null, false, types.BoolNull()},
		{"save, turn-on, left out, none held", false, null, empty, on, unknownL, false, types.BoolNull()},
		{"save, turn-on, left out, none ever", false, null, null, on, unknownL, false, types.BoolNull()},
		{"save, turn-on, left out, held", false, null, some, on, some, false, types.BoolNull()},
		{"save, turn-on, empty", false, empty, some, on, empty, true, on},
		{"save, turn-off keeps", false, null, some, off, some, false, types.BoolNull()},
		// public written but not known until apply: [] may turn on, refused.
		{"create, public unknown, empty", true, empty, null, unk, empty, true, unk},
		{"save, public unknown, empty", false, empty, empty, unk, empty, true, unk},
		{"save, public unknown, written", false, some, some, unk, some, false, unk},
		{"save, public unknown, left out", false, null, empty, unk, unknownL, false, unk},
		// public true on a state that never read it: may be a turn-on.
		{"save, state never read, true, empty", false, empty, empty, unk, empty, true, on},
		// public left out: nothing sent, no turn-on, [] stands.
		{"save, state never read, left out, empty", false, empty, empty, unk, empty, false, types.BoolNull()},
	} {
		got, refused := planAllowCIDRs(c.create, c.cfg, c.state, c.cfgPublic, c.turn)
		if (refused != nil) != c.refused {
			t.Errorf("%s: refused %v", c.name, refused)
		}
		if !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPlanPublicAddress(t *testing.T) {
	addr := types.StringValue("203.0.113.34")
	on, off := types.BoolValue(true), types.BoolValue(false)
	if v := planPublicAddress(on, on, addr); !v.Equal(addr) {
		t.Errorf("kept: %v", v)
	}
	if v := planPublicAddress(on, on, types.StringNull()); !v.IsNull() {
		t.Errorf("shared, kept: %v", v)
	}
	for name, v := range map[string]types.String{
		"turned on":  planPublicAddress(on, off, types.StringNull()),
		"turned off": planPublicAddress(off, on, addr),
		"not known":  planPublicAddress(types.BoolUnknown(), on, addr),
		"never read": planPublicAddress(on, types.BoolNull(), types.StringNull()),
	} {
		if !v.IsUnknown() {
			t.Errorf("%s: %v", name, v)
		}
	}
}

// A turn-on places shifted groups again: their offsets are unknown, a
// mirrored group's numbers stay.
func TestReshiftPortGroups(t *testing.T) {
	ctx := context.Background()
	shifted := portGroupModel{Name: types.StringValue("web"), Mirrored: types.BoolValue(false), Count: types.Int64Null(),
		TCP: types.BoolValue(false), UDP: types.BoolValue(false), AllowCIDRs: stringList(nil), Offset: types.Int64Value(30000),
		Ports: groupPortList([]groupPortModel{{Port: types.Int64Value(8080), TCP: types.BoolValue(true), UDP: types.BoolValue(false)}})}
	mirrored := portGroupModel{Name: types.StringValue("ftp"), Mirrored: types.BoolValue(true), Count: types.Int64Value(1),
		TCP: types.BoolValue(true), UDP: types.BoolValue(false), AllowCIDRs: stringList(nil), Offset: types.Int64Value(0),
		Ports: groupPortList([]groupPortModel{{Port: types.Int64Value(31000), TCP: types.BoolValue(true), UDP: types.BoolValue(false)}})}
	var diags diag.Diagnostics
	got := reshiftPortGroups(ctx, portGroupList([]portGroupModel{shifted, mirrored}), &diags)
	var gs []portGroupModel
	got.ElementsAs(ctx, &gs, false)
	if diags.HasError() || len(gs) != 2 {
		t.Fatalf("%v %v", gs, diags)
	}
	if !gs[0].Offset.IsUnknown() || !gs[0].Ports.Equal(shifted.Ports) {
		t.Errorf("shifted: %+v", gs[0])
	}
	if !gs[1].Offset.Equal(types.Int64Value(0)) || !gs[1].Ports.Equal(mirrored.Ports) {
		t.Errorf("mirrored: %+v", gs[1])
	}
	if l := reshiftPortGroups(ctx, types.ListUnknown(portGroupType), &diags); !l.IsUnknown() {
		t.Errorf("unknown: %v", l)
	}
}

// public is sent only when the configuration writes it; publicAddress never.
func TestVMSpecPublic(t *testing.T) {
	ctx := context.Background()
	m := vmResourceModel{Name: types.StringValue("box"), Username: types.StringValue("dev"),
		Public: types.BoolValue(true), PublicAddress: types.StringValue("203.0.113.34")}
	for name, c := range map[string]struct {
		public types.Bool
		want   any
	}{
		"left out":  {types.BoolNull(), nil},
		"not known": {types.BoolUnknown(), nil},
		"true":      {types.BoolValue(true), true},
		"false":     {types.BoolValue(false), false},
	} {
		for _, create := range []bool{true, false} {
			spec := vmSpec(ctx, m, vmWrite{create: create, public: c.public})
			if spec["public"] != c.want {
				t.Errorf("%s (create %v): public %v", name, create, spec["public"])
			}
			if _, sent := spec["publicAddress"]; sent {
				t.Errorf("%s: publicAddress sent", name)
			}
		}
	}
	unknown := m
	unknown.AllowCIDRs = types.ListUnknown(types.StringType)
	if _, sent := vmSpec(ctx, unknown, vmWrite{})["allowCIDRs"]; sent {
		t.Error("an unknown allow list was sent")
	}
}

func TestVMPublicRead(t *testing.T) {
	p, a := vmPublicRead(map[string]any{"public": false})
	if !p.Equal(types.BoolValue(false)) || !a.IsNull() {
		t.Errorf("off: %v %v", p, a)
	}
	p, a = vmPublicRead(map[string]any{"public": true, "publicAddress": "203.0.113.34"})
	if !p.Equal(types.BoolValue(true)) || !a.Equal(types.StringValue("203.0.113.34")) {
		t.Errorf("own address: %v %v", p, a)
	}
	p, a = vmPublicRead(map[string]any{"cpus": float64(2)})
	if !p.Equal(types.BoolValue(true)) || !a.IsNull() {
		t.Errorf("older API: %v %v", p, a)
	}
	null := types.ListNull(types.StringType)
	if l := readAllowCIDRs(null, map[string]any{}); !l.IsNull() {
		t.Errorf("none, prior null: %v", l)
	}
	if l := readAllowCIDRs(stringList(nil), map[string]any{"allowCIDRs": []any{}}); !l.Equal(stringList(nil)) {
		t.Errorf("none, prior empty: %v", l)
	}
	if l := readAllowCIDRs(null, map[string]any{"allowCIDRs": []any{"0.0.0.0/0"}}); !l.Equal(stringList(openToAll)) {
		t.Errorf("open: %v", l)
	}
}

func TestSettleVMPublic(t *testing.T) {
	left := vmResourceModel{Name: types.StringValue("box"), Public: types.BoolUnknown(),
		PublicAddress: types.StringUnknown(), AllowCIDRs: types.ListUnknown(types.StringType)}
	var diags diag.Diagnostics
	m := left
	settleVMPublic(&m, map[string]any{"public": true, "publicAddress": "203.0.113.34", "allowCIDRs": []any{"0.0.0.0/0"}}, false, &diags)
	if !m.Public.Equal(types.BoolValue(true)) || !m.PublicAddress.Equal(types.StringValue("203.0.113.34")) ||
		!m.AllowCIDRs.Equal(stringList(openToAll)) || diags.WarningsCount() > 0 {
		t.Errorf("read back: %+v %v", m, diags)
	}
	m = left
	settleVMPublic(&m, nil, false, &diags)
	if !m.Public.IsNull() || !m.PublicAddress.IsNull() || !m.AllowCIDRs.IsNull() {
		t.Errorf("unread: %+v", m)
	}
	asked := vmResourceModel{Name: types.StringValue("box"), Public: types.BoolValue(false), PublicAddress: types.StringUnknown()}
	m = asked
	settleVMPublic(&m, map[string]any{"cpus": float64(2)}, true, &diags)
	if !m.Public.Equal(types.BoolValue(false)) || diags.WarningsCount() != 1 ||
		!strings.Contains(diags.Warnings()[0].Summary(), "not kept as written") {
		t.Errorf("older API: %+v %v", m, diags)
	}
}

// publicPlatform keeps one workspace's machines the way the API's SettlePublic
// does: public left out of a create is the default (on, absent), left out of
// a save is kept; a turn-on opens an empty allow list and places shifted
// groups again; with dedicated, a machine on holds an address of its own.
type publicPlatform struct {
	mu        sync.Mutex
	t         *testing.T
	dedicated bool
	switchOff bool
	machines  map[string]map[string]any // id -> workload
	next      int
	writes    []map[string]any
}

func (f *publicPlatform) settle(id string, vm map[string]any, stored map[string]any) (int, string) {
	if a, _ := vm["publicAddress"].(string); a != "" {
		if s, _ := stored["publicAddress"].(string); s != a {
			return 422, "public_address_given"
		}
	}
	delete(vm, "publicAddress")
	storedPublic, storedHas := stored["public"].(bool)
	public, has := vm["public"].(bool)
	if !has && stored != nil && storedHas {
		vm["public"], public, has = storedPublic, storedPublic, true
	}
	if has && !public && f.switchOff && !(storedHas && !storedPublic) {
		return 409, "public_switch_off"
	}
	on := !has || public
	storedOff := storedHas && !storedPublic
	turnedOn := on && ((stored == nil && has) || storedOff)
	if l, _ := vm["allowCIDRs"].([]any); turnedOn && len(l) == 0 {
		vm["allowCIDRs"] = []any{"0.0.0.0/0"}
	}
	if on && f.dedicated {
		addr, _ := stored["publicAddress"].(string)
		if addr == "" {
			f.next++
			addr = fmt.Sprintf("203.0.113.%d", f.next)
		}
		vm["publicAddress"] = addr
	}
	// Groups: a new or (on a turn-on) shifted one is placed at a new offset.
	was := map[string]map[string]any{}
	if gs, _ := stored["portGroups"].([]any); gs != nil {
		for _, g := range gs {
			gm := g.(map[string]any)
			was[gm["name"].(string)] = gm
		}
	}
	groups, sent := vm["portGroups"].([]any)
	if !sent && stored != nil {
		groups, _ = stored["portGroups"].([]any)
	}
	for _, g := range groups {
		gm := g.(map[string]any)
		if gm["mirrored"] == true {
			continue
		}
		old, kept := was[gm["name"].(string)]
		if kept && !turnedOn {
			gm["offset"] = old["offset"]
			continue
		}
		f.next++
		gm["offset"] = float64(30000 + 100*f.next)
	}
	if groups != nil {
		vm["portGroups"] = groups
	}
	return 0, ""
}

func (f *publicPlatform) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fail := func(status int, code string) {
		rw.WriteHeader(status)
		_ = json.NewEncoder(rw).Encode(map[string]any{"code": code, "error": code})
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/workspace":
		ws := []any{}
		for _, w := range f.machines {
			c := deepCopy(w)
			vm := c["vm"].(map[string]any)
			if _, has := vm["public"]; !has {
				vm["public"] = true
			}
			ws = append(ws, c)
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"name": "ws", "spec": map[string]any{"workloads": ws},
			"publicSwitch": !f.switchOff, "publicDefault": true})
	case r.Method == http.MethodGet && r.URL.Path == "/v1/status":
		st := []any{}
		for id, w := range f.machines {
			vm := w["vm"].(map[string]any)
			ssh := ""
			if p, has := vm["public"].(bool); !has || p {
				ssh = fmt.Sprintf("h.example:%d", 30000+len(f.writes))
			}
			st = append(st, map[string]any{"id": id, "type": w["type"], "ready": true, "ssh": ssh})
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"workloads": st})
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/workloads/"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.writes = append(f.writes, deepCopy(body))
		id := body["id"].(string)
		delete(body, "id")
		delete(body, "credentials")
		delete(body, "stopAfter")
		if code, msg := f.settle(id, body, nil); code != 0 {
			fail(code, msg)
			return
		}
		f.machines[id] = map[string]any{"id": id, "type": strings.TrimPrefix(r.URL.Path, "/v1/workloads/"), "vm": body}
		rw.WriteHeader(201)
		_, _ = rw.Write([]byte(`{}`))
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/workloads/"):
		var w map[string]any
		_ = json.NewDecoder(r.Body).Decode(&w)
		f.writes = append(f.writes, deepCopy(w))
		id := strings.TrimPrefix(r.URL.Path, "/v1/workloads/")
		stored := f.machines[id]
		vm, _ := w["vm"].(map[string]any)
		delete(vm, "credentials")
		delete(vm, "stopAfter")
		if code, msg := f.settle(id, vm, stored["vm"].(map[string]any)); code != 0 {
			fail(code, msg)
			return
		}
		delete(w, "reachableFrom")
		f.machines[id] = w
		_, _ = rw.Write([]byte(`{}`))
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		http.Error(rw, "unexpected", http.StatusTeapot)
	}
}

func deepCopy(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// tfDriver drives livellm_vm the way Terraform does over the protocol:
// plan, apply, refresh; and checks what Terraform checks after an apply
// (every value the plan knew is what the apply wrote).
type tfDriver struct {
	t      *testing.T
	ctx    context.Context
	srv    tfprotov6.ProviderServer
	typ    tftypes.Object
	sch    *tfprotov6.Schema
	plat   *publicPlatform
	state  tftypes.Value
	config tftypes.Value
}

func newTFDriver(t *testing.T, plat *publicPlatform) *tfDriver {
	t.Helper()
	ctx := context.Background()
	pollEvery = 0
	t.Cleanup(func() { pollEvery = 5e9 })
	plat.t = t
	if plat.machines == nil {
		plat.machines = map[string]map[string]any{}
	}
	hs := httptest.NewServer(plat)
	t.Cleanup(hs.Close)
	srv, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	sr, err := srv.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil || len(sr.Diagnostics) > 0 {
		t.Fatalf("schema: %v %v", err, sr.Diagnostics)
	}
	pt := sr.Provider.ValueType().(tftypes.Object)
	pcfg, _ := tfprotov6.NewDynamicValue(pt, tftypes.NewValue(pt, map[string]tftypes.Value{
		"api_key": tftypes.NewValue(tftypes.String, "llc_test"), "endpoint": tftypes.NewValue(tftypes.String, hs.URL)}))
	cr, err := srv.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &pcfg})
	if err != nil || len(cr.Diagnostics) > 0 {
		t.Fatalf("configure: %v %v", err, diagText(cr.Diagnostics))
	}
	sch := sr.ResourceSchemas["livellm_vm"]
	typ := sch.ValueType().(tftypes.Object)
	return &tfDriver{t: t, ctx: ctx, srv: srv, typ: typ, sch: sch, plat: plat, state: tftypes.NewValue(typ, nil)}
}

func diagText(ds []*tfprotov6.Diagnostic) string {
	var out []string
	for _, d := range ds {
		out = append(out, fmt.Sprintf("[%v] %s: %s", d.Severity, d.Summary, d.Detail))
	}
	return strings.Join(out, "; ")
}

func diagErrors(ds []*tfprotov6.Diagnostic) []*tfprotov6.Diagnostic {
	var out []*tfprotov6.Diagnostic
	for _, d := range ds {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d)
		}
	}
	return out
}

// configOf is a configuration: the required attributes, set, every other
// attribute null and every block empty.
func (d *tfDriver) configOf(set map[string]tftypes.Value) tftypes.Value {
	vals := map[string]tftypes.Value{}
	for name, at := range d.typ.AttributeTypes {
		vals[name] = tftypes.NewValue(at, nil)
	}
	for _, b := range d.sch.Block.BlockTypes {
		if b.Nesting == tfprotov6.SchemaNestedBlockNestingModeList {
			vals[b.TypeName] = tftypes.NewValue(d.typ.AttributeTypes[b.TypeName], []tftypes.Value{})
		}
	}
	vals["name"] = tftypes.NewValue(tftypes.String, "box")
	vals["username"] = tftypes.NewValue(tftypes.String, "dev")
	vals["password_wo"] = tftypes.NewValue(tftypes.String, "S3cure-Pass!")
	vals["password_wo_version"] = tftypes.NewValue(tftypes.Number, 1)
	for k, v := range set {
		vals[k] = v
	}
	return tftypes.NewValue(d.typ, vals)
}

// proposed is Terraform's proposed new state: what the configuration sets,
// what state holds for a computed attribute it leaves out, write-only null.
func (d *tfDriver) proposed(config tftypes.Value) tftypes.Value {
	var cfg, prior map[string]tftypes.Value
	_ = config.As(&cfg)
	if !d.state.IsNull() {
		_ = d.state.As(&prior)
	}
	out := map[string]tftypes.Value{}
	computed := map[string]bool{}
	for _, a := range d.sch.Block.Attributes {
		computed[a.Name] = a.Computed
	}
	for name, v := range cfg {
		switch {
		case name == "password_wo":
			out[name] = tftypes.NewValue(d.typ.AttributeTypes[name], nil)
		case v.IsNull() && computed[name] && prior != nil:
			out[name] = prior[name]
		case name == "port_groups" && prior != nil:
			out[name] = mergeNested(v, prior[name])
		default:
			out[name] = v
		}
	}
	return tftypes.NewValue(d.typ, out)
}

// mergeNested is a nested attribute whose attributes are all computed, as
// Terraform proposes it: what the configuration leaves out is the prior's,
// list elements matched by place.
func mergeNested(cfg, prior tftypes.Value) tftypes.Value {
	if cfg.IsNull() {
		return prior
	}
	if prior.IsNull() || !prior.IsKnown() || !cfg.IsKnown() {
		return cfg
	}
	switch typ := cfg.Type().(type) {
	case tftypes.Object:
		var c, p map[string]tftypes.Value
		_ = cfg.As(&c)
		_ = prior.As(&p)
		out := map[string]tftypes.Value{}
		for k, v := range c {
			out[k] = mergeNested(v, p[k])
		}
		return tftypes.NewValue(typ, out)
	case tftypes.List:
		if _, ok := typ.ElementType.(tftypes.Object); !ok {
			return cfg
		}
		var c, p []tftypes.Value
		_ = cfg.As(&c)
		_ = prior.As(&p)
		out := make([]tftypes.Value, len(c))
		for i, v := range c {
			out[i] = v
			if i < len(p) {
				out[i] = mergeNested(v, p[i])
			}
		}
		return tftypes.NewValue(typ, out)
	}
	return cfg
}

func (d *tfDriver) dv(v tftypes.Value) *tfprotov6.DynamicValue {
	x, err := tfprotov6.NewDynamicValue(d.typ, v)
	if err != nil {
		d.t.Fatal(err)
	}
	return &x
}

func (d *tfDriver) val(x *tfprotov6.DynamicValue) tftypes.Value {
	v, err := x.Unmarshal(d.typ)
	if err != nil {
		d.t.Fatal(err)
	}
	return v
}

// plan plans config against state: the planned state and its errors.
func (d *tfDriver) plan(config tftypes.Value) (tftypes.Value, []*tfprotov6.Diagnostic) {
	d.t.Helper()
	d.config = config
	resp, err := d.srv.PlanResourceChange(d.ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName: "livellm_vm", PriorState: d.dv(d.state), ProposedNewState: d.dv(d.proposed(config)), Config: d.dv(config),
	})
	if err != nil {
		d.t.Fatal(err)
	}
	if errs := diagErrors(resp.Diagnostics); len(errs) > 0 {
		return tftypes.Value{}, errs
	}
	if len(resp.RequiresReplace) > 0 {
		d.t.Fatalf("plan replaces: %v", resp.RequiresReplace)
	}
	return d.val(resp.PlannedState), nil
}

// apply applies planned and checks the result against it.
func (d *tfDriver) apply(planned tftypes.Value) {
	d.t.Helper()
	resp, err := d.srv.ApplyResourceChange(d.ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: "livellm_vm", PriorState: d.dv(d.state), PlannedState: d.dv(planned), Config: d.dv(d.config),
	})
	if err != nil {
		d.t.Fatal(err)
	}
	if errs := diagErrors(resp.Diagnostics); len(errs) > 0 {
		d.t.Fatalf("apply: %s", diagText(errs))
	}
	if len(resp.Diagnostics) > 0 {
		d.t.Errorf("apply warned: %s", diagText(resp.Diagnostics))
	}
	got := d.val(resp.NewState)
	d.consistent(planned, got)
	d.state = got
}

// consistent is Terraform's check after an apply: every value the plan knew
// is the one written ("Provider produced inconsistent result").
func (d *tfDriver) consistent(planned, got tftypes.Value) {
	d.t.Helper()
	_ = tftypes.Walk(planned, func(p *tftypes.AttributePath, pv tftypes.Value) (bool, error) {
		if !pv.IsKnown() {
			return false, nil
		}
		gv, _, err := tftypes.WalkAttributePath(got, p)
		g, ok := gv.(tftypes.Value)
		if err != nil || !ok {
			d.t.Errorf("inconsistent result: %s planned %v, missing after apply", p, pv)
			return false, nil
		}
		if !pv.IsFullyKnown() {
			return true, nil
		}
		if !pv.Equal(g) {
			d.t.Errorf("inconsistent result: %s planned %v, applied %v", p, pv, g)
			return false, nil
		}
		return false, nil
	})
}

// refresh reads the machine back into state.
func (d *tfDriver) refresh() {
	d.t.Helper()
	resp, err := d.srv.ReadResource(d.ctx, &tfprotov6.ReadResourceRequest{TypeName: "livellm_vm", CurrentState: d.dv(d.state)})
	if err != nil || len(diagErrors(resp.Diagnostics)) > 0 {
		d.t.Fatalf("read: %v %s", err, diagText(resp.Diagnostics))
	}
	d.state = d.val(resp.NewState)
}

// noDiff plans config again after a refresh and wants no change.
func (d *tfDriver) noDiff(config tftypes.Value) {
	d.t.Helper()
	d.refresh()
	if dd, _ := d.state.Diff(d.proposed(config)); len(dd) > 0 {
		for _, x := range dd {
			d.t.Logf("proposed differs: %s: %v -> %v", x.Path, x.Value1, x.Value2)
		}
	}
	planned, errs := d.plan(config)
	if errs != nil {
		d.t.Fatalf("plan: %s", diagText(errs))
	}
	if !planned.Equal(d.state) {
		diffs, _ := d.state.Diff(planned)
		for _, x := range diffs {
			d.t.Errorf("perpetual diff: %s: %v -> %v", x.Path, x.Value1, x.Value2)
		}
	}
}

// run plans and applies config, then wants a clean plan.
func (d *tfDriver) run(config tftypes.Value) tftypes.Value {
	d.t.Helper()
	planned, errs := d.plan(config)
	if errs != nil {
		d.t.Fatalf("plan: %s", diagText(errs))
	}
	d.apply(planned)
	d.noDiff(config)
	return planned
}

func (d *tfDriver) attr(name string) tftypes.Value {
	var m map[string]tftypes.Value
	_ = d.state.As(&m)
	return m[name]
}

func (d *tfDriver) lastWrite() map[string]any {
	d.plat.mu.Lock()
	defer d.plat.mu.Unlock()
	w := d.plat.writes[len(d.plat.writes)-1]
	if vm, ok := w["vm"].(map[string]any); ok {
		return vm
	}
	return w
}

var (
	tfBool   = func(b bool) tftypes.Value { return tftypes.NewValue(tftypes.Bool, b) }
	tfString = func(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }
	tfList   = func(ss ...string) tftypes.Value {
		vals := make([]tftypes.Value, 0, len(ss))
		for _, s := range ss {
			vals = append(vals, tfString(s))
		}
		return tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, vals)
	}
)

func wantBool(t *testing.T, name string, v tftypes.Value, want bool) {
	t.Helper()
	var b bool
	if err := v.As(&b); err != nil || v.IsNull() || b != want {
		t.Errorf("%s = %v, want %v", name, v, want)
	}
}

func wantStrings(t *testing.T, name string, v tftypes.Value, want ...string) {
	t.Helper()
	var l []tftypes.Value
	if err := v.As(&l); err != nil || v.IsNull() || len(l) != len(want) {
		t.Errorf("%s = %v, want %v", name, v, want)
		return
	}
	for i, e := range l {
		var s string
		_ = e.As(&s)
		if s != want[i] {
			t.Errorf("%s = %v, want %v", name, v, want)
		}
	}
}

// Create with public left out: not sent, the workspace's default read back.
func TestVMPublicCreateLeftOut(t *testing.T) {
	d := newTFDriver(t, &publicPlatform{})
	planned := d.run(d.configOf(nil))
	if planned.IsNull() {
		t.Fatal("no plan")
	}
	if _, sent := d.plat.writes[0]["public"]; sent {
		t.Errorf("public sent: %v", d.plat.writes[0])
	}
	wantBool(t, "public", d.attr("public"), true)
	if v := d.attr("public_address"); !v.IsNull() {
		t.Errorf("public_address = %v", v)
	}
	if v := d.attr("allow_cidrs"); !v.IsNull() {
		t.Errorf("allow_cidrs = %v", v)
	}
}

// Create with public = true and no allow list: the platform opens it, read
// back with no inconsistent result and no diff after; with an own address.
func TestVMPublicCreateTrue(t *testing.T) {
	for _, dedicated := range []bool{false, true} {
		d := newTFDriver(t, &publicPlatform{dedicated: dedicated})
		d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(true)}))
		if d.plat.writes[0]["public"] != true {
			t.Errorf("public not sent: %v", d.plat.writes[0])
		}
		wantBool(t, "public", d.attr("public"), true)
		wantStrings(t, "allow_cidrs", d.attr("allow_cidrs"), "0.0.0.0/0")
		if a := d.attr("public_address"); dedicated == a.IsNull() {
			t.Errorf("dedicated %v: public_address = %v", dedicated, a)
		}
	}
}

// Born stopped with public = true: the stop's save keeps the list the create
// opened.
func TestVMPublicCreateTrueStopped(t *testing.T) {
	d := newTFDriver(t, &publicPlatform{})
	d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(true), "stopped": tfBool(true)}))
	wantStrings(t, "allow_cidrs", d.attr("allow_cidrs"), "0.0.0.0/0")
	if l, _ := d.lastWrite()["allowCIDRs"].([]any); len(l) != 1 {
		t.Errorf("stop's save: allowCIDRs %v", d.lastWrite()["allowCIDRs"])
	}
}

func TestVMPublicCreateFalse(t *testing.T) {
	d := newTFDriver(t, &publicPlatform{dedicated: true})
	d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(false)}))
	if d.plat.writes[0]["public"] != false {
		t.Errorf("public not sent: %v", d.plat.writes[0])
	}
	wantBool(t, "public", d.attr("public"), false)
	if v := d.attr("public_address"); !v.IsNull() {
		t.Errorf("public_address = %v", v)
	}
}

// true -> false -> true, with allow_cidrs left out and a shifted port group:
// no inconsistent result and no diff after each step; left out keeps it.
func TestVMPublicTurnOffAndOn(t *testing.T) {
	for _, dedicated := range []bool{false, true} {
		d := newTFDriver(t, &publicPlatform{dedicated: dedicated})
		groupType := d.typ.AttributeTypes["port_groups"].(tftypes.List).ElementType.(tftypes.Object)
		portType := groupType.AttributeTypes["ports"].(tftypes.List).ElementType.(tftypes.Object)
		group := map[string]tftypes.Value{}
		for k, at := range groupType.AttributeTypes {
			group[k] = tftypes.NewValue(at, nil)
		}
		port := map[string]tftypes.Value{"port": tftypes.NewValue(tftypes.Number, 8080),
			"tcp": tftypes.NewValue(tftypes.Bool, nil), "udp": tftypes.NewValue(tftypes.Bool, nil)}
		group["name"] = tfString("web")
		group["ports"] = tftypes.NewValue(groupType.AttributeTypes["ports"], []tftypes.Value{tftypes.NewValue(portType, port)})
		groups := tftypes.NewValue(d.typ.AttributeTypes["port_groups"], []tftypes.Value{tftypes.NewValue(groupType, group)})

		cfg := func(public tftypes.Value) tftypes.Value {
			return d.configOf(map[string]tftypes.Value{"public": public, "port_groups": groups})
		}
		d.run(cfg(tfBool(true)))
		first := d.attr("public_address")
		d.run(cfg(tfBool(false)))
		wantBool(t, "public", d.attr("public"), false)
		wantStrings(t, "allow_cidrs", d.attr("allow_cidrs"), "0.0.0.0/0")
		if v := d.attr("public_address"); !v.IsNull() {
			t.Errorf("off: public_address = %v", v)
		}
		if d.lastWrite()["public"] != false {
			t.Errorf("off: %v", d.lastWrite())
		}
		// Left out: kept, not sent.
		d.run(cfg(tftypes.NewValue(tftypes.Bool, nil)))
		wantBool(t, "public", d.attr("public"), false)
		if _, sent := d.lastWrite()["public"]; sent {
			t.Errorf("left out: public sent: %v", d.lastWrite())
		}
		d.run(cfg(tfBool(true)))
		wantBool(t, "public", d.attr("public"), true)
		if dedicated && (d.attr("public_address").IsNull() || d.attr("public_address").Equal(first)) {
			t.Errorf("on again: public_address = %v (first %v)", d.attr("public_address"), first)
		}
		// The groups left out keep them through a turn-off and on.
		d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(false)}))
		d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(true)}))
	}
}

// Off to on with the allow list emptied before: the platform opens it.
func TestVMPublicTurnOnEmptyList(t *testing.T) {
	d := newTFDriver(t, &publicPlatform{})
	d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(false), "allow_cidrs": tfList()}))
	d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(false)}))
	d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(true)}))
	wantStrings(t, "allow_cidrs", d.attr("allow_cidrs"), "0.0.0.0/0")
	// Written, the list stays as written.
	d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(false), "allow_cidrs": tfList("203.0.113.0/24")}))
	d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(true), "allow_cidrs": tfList("203.0.113.0/24")}))
	wantStrings(t, "allow_cidrs", d.attr("allow_cidrs"), "203.0.113.0/24")
}

// allow_cidrs = [] with a turn-on is refused at plan time.
func TestVMPublicTurnOnExplicitEmptyRefused(t *testing.T) {
	d := newTFDriver(t, &publicPlatform{})
	if _, errs := d.plan(d.configOf(map[string]tftypes.Value{"public": tfBool(true), "allow_cidrs": tfList()})); len(errs) != 1 ||
		!strings.Contains(errs[0].Summary, "empty allow list") {
		t.Errorf("create: %s", diagText(errs))
	}
	d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(false)}))
	if _, errs := d.plan(d.configOf(map[string]tftypes.Value{"public": tfBool(true), "allow_cidrs": tfList()})); len(errs) != 1 {
		t.Errorf("save: %s", diagText(errs))
	}
}

// A machine made before 0.26.0 (no public in state) plans clean after a
// refresh, and import reads both.
func TestVMPublicImport(t *testing.T) {
	d := newTFDriver(t, &publicPlatform{dedicated: true})
	d.plat.machines["box"] = map[string]any{"id": "box", "type": "vm-ubuntu",
		"vm": map[string]any{"username": "dev", "cpus": float64(1), "memory": "1Gi", "storageSize": "10Gi",
			"public": true, "publicAddress": "203.0.113.9", "allowCIDRs": []any{"0.0.0.0/0"}}}
	resp, err := d.srv.ImportResourceState(d.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: "livellm_vm", ID: "box"})
	if err != nil || len(diagErrors(resp.Diagnostics)) > 0 {
		t.Fatalf("import: %v %s", err, diagText(resp.Diagnostics))
	}
	d.state = d.val(resp.ImportedResources[0].State)
	d.refresh()
	wantBool(t, "public", d.attr("public"), true)
	var addr string
	_ = d.attr("public_address").As(&addr)
	if addr != "203.0.113.9" {
		t.Errorf("public_address = %v", d.attr("public_address"))
	}
	wantStrings(t, "allow_cidrs", d.attr("allow_cidrs"), "0.0.0.0/0")
	d.noDiff(d.configOf(nil))
}

// The switch off: false refused in the API's words.
func TestVMPublicSwitchOff(t *testing.T) {
	d := newTFDriver(t, &publicPlatform{switchOff: true})
	planned, errs := d.plan(d.configOf(map[string]tftypes.Value{"public": tfBool(false)}))
	if errs != nil {
		t.Fatal(diagText(errs))
	}
	resp, _ := d.srv.ApplyResourceChange(d.ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: "livellm_vm", PriorState: d.dv(d.state), PlannedState: d.dv(planned), Config: d.dv(d.config)})
	if errs := diagErrors(resp.Diagnostics); len(errs) != 1 || errs[0].Summary != publicRefusals["public_switch_off"].summary ||
		!strings.Contains(errs[0].Detail, "public_switch_off") {
		t.Errorf("apply: %s", diagText(resp.Diagnostics))
	}
}

// ModifyPlan on a state written before public existed (refresh skipped): it
// may hide a false, so public = true is a possible turn-on and what a turn-on
// moves (an empty allow list, a shifted group's offset, the address) is
// planned unknown, never the state's known value.
func TestVMModifyPlanPublicStateNeverRead(t *testing.T) {
	ctx := context.Background()
	b := func(v bool) tftypes.Value { return tftypes.NewValue(tftypes.Bool, v) }
	shifted := portGroupModel{Name: types.StringValue("web"), Mirrored: types.BoolValue(false), Count: types.Int64Null(),
		TCP: types.BoolValue(false), UDP: types.BoolValue(false), AllowCIDRs: stringList(nil), Offset: types.Int64Value(30000),
		Ports: groupPortList([]groupPortModel{{Port: types.Int64Value(8080), TCP: types.BoolValue(true), UDP: types.BoolValue(false)}})}
	groups := portGroupList([]portGroupModel{shifted})
	for _, c := range []struct {
		name    string
		cfg     tftypes.Value
		unknown bool
	}{
		{"true", b(true), true},
		{"false", b(false), false},
	} {
		sr, cfg := vmPlanValue(t, map[string]tftypes.Value{"public": c.cfg})
		_, plan := vmPlanValue(t, map[string]tftypes.Value{"public": c.cfg})
		_, state := vmPlanValue(t, nil)
		req := resource.ModifyPlanRequest{
			Config: tfsdk.Config{Schema: sr.Schema, Raw: cfg},
			Plan:   tfsdk.Plan{Schema: sr.Schema, Raw: plan},
			State:  tfsdk.State{Schema: sr.Schema, Raw: state},
		}
		cs := tfsdk.State{Schema: sr.Schema, Raw: cfg}
		for _, d := range []diag.Diagnostics{
			cs.SetAttribute(ctx, path.Root("port_groups"), groups),
			req.Plan.SetAttribute(ctx, path.Root("port_groups"), groups),
			req.State.SetAttribute(ctx, path.Root("port_groups"), groups),
		} {
			if d.HasError() {
				t.Fatal(d)
			}
		}
		req.Config.Raw = cs.Raw
		resp := &resource.ModifyPlanResponse{Plan: req.Plan}
		(&vmResource{}).ModifyPlan(ctx, req, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("%s: %v", c.name, resp.Diagnostics)
		}
		var allow, gl types.List
		var addr types.String
		resp.Plan.GetAttribute(ctx, path.Root("allow_cidrs"), &allow)
		resp.Plan.GetAttribute(ctx, path.Root("public_address"), &addr)
		resp.Plan.GetAttribute(ctx, path.Root("port_groups"), &gl)
		var gs []portGroupModel
		gl.ElementsAs(ctx, &gs, false)
		if len(gs) != 1 {
			t.Fatalf("%s: groups %v", c.name, gl)
		}
		if allow.IsUnknown() != c.unknown || gs[0].Offset.IsUnknown() != c.unknown {
			t.Errorf("%s: allow_cidrs %v, offset %v", c.name, allow, gs[0].Offset)
		}
		if !addr.IsUnknown() {
			t.Errorf("%s: public_address %v", c.name, addr)
		}
	}
}

// allow_cidrs = [] with public known only at apply (a variable) is refused at
// plan time, as a known turn-on is: the apply could store 0.0.0.0/0 against
// the [] the configuration fixes. Written or left out, the list plans; on a
// machine already on, an unknown public is no turn-on and [] plans too.
func TestVMPublicUnknownExplicitEmptyRefused(t *testing.T) {
	unk := tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)
	d := newTFDriver(t, &publicPlatform{})
	if _, errs := d.plan(d.configOf(map[string]tftypes.Value{"public": unk, "allow_cidrs": tfList()})); len(errs) != 1 ||
		errs[0].Summary != emptyAllowSummary || !strings.Contains(errs[0].Detail, "public may turn on at apply") {
		t.Errorf("create: %s", diagText(errs))
	}
	if _, errs := d.plan(d.configOf(map[string]tftypes.Value{"public": unk, "allow_cidrs": tfList("203.0.113.0/24")})); errs != nil {
		t.Errorf("create, written: %s", diagText(errs))
	}
	if _, errs := d.plan(d.configOf(map[string]tftypes.Value{"public": unk})); errs != nil {
		t.Errorf("create, left out: %s", diagText(errs))
	}
	for _, from := range []bool{false, true} {
		d := newTFDriver(t, &publicPlatform{})
		if from {
			d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(true)}))
		}
		d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(from), "allow_cidrs": tfList()}))
		// From on, an unknown public is on or off, never a turn-on: [] plans.
		_, errs := d.plan(d.configOf(map[string]tftypes.Value{"public": unk, "allow_cidrs": tfList()}))
		if from != (errs == nil) || (!from && (len(errs) != 1 || errs[0].Summary != emptyAllowSummary)) {
			t.Errorf("save from %v: %s", from, diagText(errs))
		}
		planned, errs := d.plan(d.configOf(map[string]tftypes.Value{"public": unk}))
		if errs != nil {
			t.Fatalf("save from %v, left out: %s", from, diagText(errs))
		}
		var m map[string]tftypes.Value
		_ = planned.As(&m)
		if m["allow_cidrs"].IsKnown() == !from {
			t.Errorf("save from %v, left out: allow_cidrs planned %v", from, m["allow_cidrs"])
		}
		// The same configuration, once public is known: on refused, off
		// planned and applied.
		if _, errs := d.plan(d.configOf(map[string]tftypes.Value{"public": tfBool(true), "allow_cidrs": tfList()})); from == (len(errs) == 1) {
			t.Errorf("save from %v, known true: %s", from, diagText(errs))
		}
		d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(false), "allow_cidrs": tfList()}))
	}
}

// The platform's refusals of the switch read in its words, with what to do
// next, by code.
func TestPublicRefusals(t *testing.T) {
	for _, code := range []string{"public_switch_off", "public_address_none_left", "public_address_cap", "public_ports_taken"} {
		r, ok := publicRefusals[code]
		if !ok {
			t.Errorf("%s: no refusal", code)
			continue
		}
		body, _ := json.Marshal(map[string]any{"error": "workload box: the platform's words", "code": code})
		var diags diag.Diagnostics
		apiDiag(&diags, "Cannot update VM", &client.APIError{Status: 409, Body: string(body)})
		errs := diags.Errors()
		if len(errs) != 1 || errs[0].Summary() != r.summary ||
			!strings.Contains(errs[0].Detail(), "Cannot update VM: workload box: the platform's words\n\n"+r.next) {
			t.Errorf("%s: %v", code, errs)
		}
	}
}

// The livellm_vm and livellm_vms data sources read public and public_address
// from the workspace's settings: an own address, a shared one (null), off,
// and a platform without the switch (true).
func TestVMDataSourcesPublic(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		vm     map[string]any
		public bool
		addr   string // "" for null
	}{
		{"own address", map[string]any{"public": true, "publicAddress": "203.0.113.34"}, true, "203.0.113.34"},
		{"shared", map[string]any{"public": true}, true, ""},
		{"off", map[string]any{"public": false}, false, ""},
		{"no switch", map[string]any{"cpus": float64(1)}, true, ""},
	} {
		w := client.Workload{ID: "box", Type: "vm-ubuntu", VM: c.vm}
		cl := coresPlatform(t, w, `{"id":"box","type":"vm-ubuntu","phase":"Running","ready":true}`)
		wantAddr := types.StringNull()
		if c.addr != "" {
			wantAddr = types.StringValue(c.addr)
		}

		one := NewVMDataSource()
		one.(datasource.DataSourceWithConfigure).Configure(ctx, datasource.ConfigureRequest{ProviderData: &providerData{Client: cl}},
			&datasource.ConfigureResponse{})
		var sr datasource.SchemaResponse
		one.Schema(ctx, datasource.SchemaRequest{}, &sr)
		typ := sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
		vals := map[string]tftypes.Value{}
		for name, at := range typ.AttributeTypes {
			vals[name] = tftypes.NewValue(at, nil)
		}
		vals["id"] = tftypes.NewValue(tftypes.String, "box")
		resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema, Raw: tftypes.NewValue(typ, nil)}}
		one.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: sr.Schema, Raw: tftypes.NewValue(typ, vals)}}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("%s: livellm_vm: %v", c.name, resp.Diagnostics)
		}
		var m vmModel
		resp.State.Get(ctx, &m)
		if !m.Public.Equal(types.BoolValue(c.public)) || !m.PublicAddress.Equal(wantAddr) {
			t.Errorf("%s: livellm_vm: %v %v", c.name, m.Public, m.PublicAddress)
		}

		all := NewVMsDataSource()
		all.(datasource.DataSourceWithConfigure).Configure(ctx, datasource.ConfigureRequest{ProviderData: &providerData{Client: cl}},
			&datasource.ConfigureResponse{})
		var asr datasource.SchemaResponse
		all.Schema(ctx, datasource.SchemaRequest{}, &asr)
		aresp := datasource.ReadResponse{State: tfsdk.State{Schema: asr.Schema, Raw: tftypes.NewValue(asr.Schema.Type().TerraformType(ctx), nil)}}
		all.Read(ctx, datasource.ReadRequest{}, &aresp)
		if aresp.Diagnostics.HasError() {
			t.Fatalf("%s: livellm_vms: %v", c.name, aresp.Diagnostics)
		}
		var list vmsModel
		aresp.State.Get(ctx, &list)
		var rows []vmModel
		list.VMs.ElementsAs(ctx, &rows, false)
		if len(rows) != 1 || !rows[0].Public.Equal(types.BoolValue(c.public)) || !rows[0].PublicAddress.Equal(wantAddr) {
			t.Errorf("%s: livellm_vms: %+v", c.name, rows)
		}
	}

	// A machine the settings don't list: neither is known.
	m, d := vmModelFrom(ctx, client.WorkloadStatus{ID: "box", Type: "vm-ubuntu"}, nil)
	if d.HasError() || !m.Public.IsNull() || !m.PublicAddress.IsNull() {
		t.Errorf("unlisted: %v %v", m.Public, m.PublicAddress)
	}
}

// Terraform's apply with public known by then: it plans again with the value
// and wants every value the first plan knew. From on, [] with public unknown
// resolves to true or false and keeps []; from off, the list left out
// resolves to a turn-on and reads back 0.0.0.0/0.
func TestVMPublicUnknownResolved(t *testing.T) {
	unk := tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)
	for _, c := range []struct {
		name     string
		from, to bool
		allow    tftypes.Value // nil: left out
		want     []string
	}{
		{"on, [] to true", true, true, tfList(), nil},
		{"on, [] to false", true, false, tfList(), nil},
		{"off, left out to true", false, true, tftypes.Value{}, []string{"0.0.0.0/0"}},
		{"off, left out to false", false, false, tftypes.Value{}, nil},
	} {
		d := newTFDriver(t, &publicPlatform{})
		if c.from {
			d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(true)}))
		}
		d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(c.from), "allow_cidrs": tfList()}))
		set := func(public tftypes.Value) map[string]tftypes.Value {
			m := map[string]tftypes.Value{"public": public}
			if c.allow.Type() != nil {
				m["allow_cidrs"] = c.allow
			}
			return m
		}
		first, errs := d.plan(d.configOf(set(unk)))
		if errs != nil {
			t.Fatalf("%s: plan: %s", c.name, diagText(errs))
		}
		final, errs := d.plan(d.configOf(set(tfBool(c.to))))
		if errs != nil {
			t.Fatalf("%s: plan at apply: %s", c.name, diagText(errs))
		}
		d.consistent(first, final)
		if !final.Equal(d.state) { // Terraform applies only a change
			d.apply(final)
		}
		d.noDiff(d.configOf(set(tfBool(c.to))))
		wantBool(t, c.name+": public", d.attr("public"), c.to)
		if c.want != nil {
			wantStrings(t, c.name+": allow_cidrs", d.attr("allow_cidrs"), c.want...)
		} else {
			wantStrings(t, c.name+": allow_cidrs", d.attr("allow_cidrs"))
		}
	}
}

// allow_cidrs not known until apply that resolves to [] on a turn-on: the
// first plan can't judge it, and Terraform's plan at apply, with the value
// known, refuses it before any write.
func TestVMPublicUnknownAllowResolvedEmpty(t *testing.T) {
	unkL := tftypes.NewValue(tftypes.List{ElementType: tftypes.String}, tftypes.UnknownValue)
	unkB := tftypes.NewValue(tftypes.Bool, tftypes.UnknownValue)
	for _, c := range []struct {
		name   string
		create bool
		public tftypes.Value // at the first plan; true at apply
	}{
		{"create, true", true, tfBool(true)},
		{"create, public unknown", true, unkB},
		{"save from off, true", false, tfBool(true)},
		{"save from off, public unknown", false, unkB},
	} {
		plat := &publicPlatform{}
		d := newTFDriver(t, plat)
		if !c.create {
			d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(false), "allow_cidrs": tfList()}))
		}
		plat.mu.Lock()
		writes := len(plat.writes)
		plat.mu.Unlock()
		first, errs := d.plan(d.configOf(map[string]tftypes.Value{"public": c.public, "allow_cidrs": unkL}))
		if errs != nil {
			t.Fatalf("%s: plan: %s", c.name, diagText(errs))
		}
		var m map[string]tftypes.Value
		_ = first.As(&m)
		if m["allow_cidrs"].IsKnown() {
			t.Errorf("%s: allow_cidrs planned %v", c.name, m["allow_cidrs"])
		}
		_, errs = d.plan(d.configOf(map[string]tftypes.Value{"public": tfBool(true), "allow_cidrs": tfList()}))
		if len(errs) != 1 || errs[0].Summary != emptyAllowSummary {
			t.Errorf("%s: plan at apply: %s", c.name, diagText(errs))
		}
		plat.mu.Lock()
		if len(plat.writes) != writes {
			t.Errorf("%s: %d writes", c.name, len(plat.writes)-writes)
		}
		plat.mu.Unlock()
		// Resolved to a list, the same plan goes through.
		d.run(d.configOf(map[string]tftypes.Value{"public": tfBool(true), "allow_cidrs": tfList("203.0.113.0/24")}))
		wantStrings(t, c.name+": allow_cidrs", d.attr("allow_cidrs"), "203.0.113.0/24")
	}
}
