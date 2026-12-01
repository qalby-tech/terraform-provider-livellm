// Package client is a thin hand-written LiveLLM Cloud API client.
//
// PLANNED: replace the request plumbing with a client generated from
// tenant-api's api/openapi.yaml (oapi-codegen) once the surface grows past a
// handful of calls — see docs/terraform-provider.md in the cluster repo. The
// wrapper (auth header, error typing, Ready-polling) stays either way and is
// the piece the future `livellm` CLI reuses.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const DefaultEndpoint = "https://api.live-llm.com"

type Client struct {
	endpoint string
	apiKey   string
	http     *http.Client

	// writes sends one change to the workspace at a time. Terraform applies
	// up to ten resources at once and they all belong to one workspace, so
	// without this they queue up behind each other on the platform and the
	// unlucky ones come back as conflicts. Only the write itself is held;
	// waiting for a resource to come up happens outside it.
	writes sync.Mutex
}

func New(endpoint, apiKey string) *Client {
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	return &Client{
		endpoint: strings.TrimRight(endpoint, "/"),
		apiKey:   apiKey,
		http:     &http.Client{Timeout: 60 * time.Second},
	}
}

// APIError is a non-2xx response, preserving the server's error body.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("livellm api %d: %s", e.Status, e.Body)
}

// Message is the platform's own wording: the "error" of a JSON answer, or the
// answer itself.
func (e *APIError) Message() string {
	var b struct {
		Error  string `json:"error"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal([]byte(e.Body), &b) == nil {
		if b.Error != "" {
			return b.Error
		}
		if b.Detail != "" {
			return b.Detail
		}
	}
	return e.Body
}

// Code is the platform's machine-readable reason ("code" of a JSON answer),
// or "".
func (e *APIError) Code() string {
	var b struct {
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(e.Body), &b) == nil {
		return b.Code
	}
	return ""
}

// Count is a whole number the answer carries beside its error and code (a
// cores refusal's "fit"), and whether it carries one.
func (e *APIError) Count(key string) (int, bool) {
	var b map[string]any
	if json.Unmarshal([]byte(e.Body), &b) != nil {
		return 0, false
	}
	f, ok := b[key].(float64)
	return int(f), ok
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	_, err := c.doStatus(ctx, method, path, in, out)
	return err
}

// doStatus is do that also answers the 2xx status the platform sent (202
// where a change is still under way).
func (c *Client) doStatus(ctx context.Context, method, path string, in, out any) (int, error) {
	var payload []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		payload = b
	}
	for try := 0; ; try++ {
		var body io.Reader
		if payload != nil {
			body = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, body)
		if err != nil {
			return 0, err
		}
		req.Header.Set("x-api-key", c.apiKey)
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := c.http.Do(req)
		if err != nil {
			return 0, err
		}
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		// Too many requests (the API's request limits, api 0.92): wait as
		// long as Retry-After says, plus jitter, and send it again.
		// Only the request limits' own 429 (rate_limited) clears by waiting:
		// a counter's is the error as it came.
		if res.StatusCode == http.StatusTooManyRequests && try < RetryTries &&
			(&APIError{Body: string(raw)}).Code() == "rate_limited" {
			if wait, ok := RetryWait(res.Header.Get("Retry-After"), try+1); ok {
				t := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					t.Stop()
					return 0, ctx.Err()
				case <-t.C:
				}
				continue
			}
		}
		if res.StatusCode < 200 || res.StatusCode > 299 {
			return res.StatusCode, &APIError{Status: res.StatusCode, Body: strings.TrimSpace(string(raw))}
		}
		if out != nil {
			return res.StatusCode, json.Unmarshal(raw, out)
		}
		return res.StatusCode, nil
	}
}

// Retrying a 429 (the API's request limits answer 429 rate_limited with
// Retry-After): at most RetryTries more sends, none waiting past
// RetryMaxWait; a longer Retry-After is passed on as the error at once.
const (
	RetryTries   = 6
	RetryMaxWait = 60 * time.Second
)

// RetryWait is how long to wait before try (1, 2, …): Retry-After's seconds
// (1 s, then doubling, when it is missing or unreadable) plus up to a
// quarter more of jitter, so Terraform's parallel applies don't come back at
// once. ok false: wait no longer.
func RetryWait(header string, try int) (time.Duration, bool) {
	d := time.Duration(1<<(try-1)) * time.Second
	if n, err := strconv.Atoi(strings.TrimSpace(header)); err == nil && n >= 0 {
		d = time.Duration(n) * time.Second
	}
	if d > RetryMaxWait {
		return 0, false
	}
	if d < 200*time.Millisecond {
		d = 200 * time.Millisecond
	}
	return d + time.Duration(rand.Int64N(int64(d/4)+1)), true
}

// Workspace is the one workspace an llc_ key belongs to (GET /v1/workspace).
type Workspace struct {
	Name  string `json:"name"`
	Plan  string `json:"plan"`
	Owner string `json:"owner"`
	// PrivateNetwork is the network its machines with a private address
	// share; nil where the platform offers none (and from an older one).
	PrivateNetwork *PrivateNetwork `json:"privateNetwork,omitempty"`
}

// PrivateNetwork is a workspace's private network: its range and its
// gateway (the network's own; no machine routes through it).
type PrivateNetwork struct {
	Range   string `json:"range"`
	Gateway string `json:"gateway"`
}

// MyWorkspace resolves the key's workspace — also the provider's auth check.
func (c *Client) MyWorkspace(ctx context.Context) (*Workspace, error) {
	var w Workspace
	if err := c.do(ctx, http.MethodGet, "/v1/workspace", nil, &w); err != nil {
		return nil, err
	}
	return &w, nil
}

// EndpointStatus is one exposed port on a workload: HTTP ports carry the
// public HTTPS URL; raw TCP/UDP ports carry the host:port to connect to,
// marked tcp or udp.
type EndpointStatus struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
	TCP  bool   `json:"tcp,omitempty"`
	UDP  bool   `json:"udp,omitempty"`
	Addr string `json:"addr,omitempty"`
}

// WorkloadStatus is the live view of one workload (GET /v1/status).
type WorkloadStatus struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Phase string `json:"phase"`
	Ready bool   `json:"ready"`
	// Updating is true while a change to it is still rolling out: ready then
	// still describes the old version, so it is not taken for the new one.
	Updating  bool             `json:"updating,omitempty"`
	Message   string           `json:"message,omitempty"`
	SSH       string           `json:"ssh,omitempty"`
	Endpoints []EndpointStatus `json:"endpoints,omitempty"`
	// ProfilesReady: a browser's profile can be saved, restored, exported and
	// imported (browsers only).
	ProfilesReady bool `json:"profilesReady,omitempty"`
	// Servers: an object storage of 3 servers, how many it runs and how many
	// are ready (absent for anything else).
	Servers *ServerCount `json:"servers,omitempty"`
	// Cores: a running resource's cores, the CPU model of the server it runs
	// on and, with dedicated cores, the clock they got (absent while it isn't
	// running, and from a platform without dedicated cores).
	Cores *CoreStatus `json:"cores,omitempty"`
}

// CoreStatus is a running resource's cores: Model, the CPU of the server it
// runs on ("Intel Core i9-14900K"), shared or dedicated; and with dedicated
// cores only, SpeedMHz when they are all of one speed, else Mixed with the
// platform's words. Shared cores have no clock: neither is set for them.
type CoreStatus struct {
	SpeedMHz int    `json:"speedMHz,omitempty"`
	Mixed    bool   `json:"mixed,omitempty"`
	Message  string `json:"message,omitempty"`
	Model    string `json:"model,omitempty"`
}

// ServerCount is an object storage cluster's servers: desired and ready.
type ServerCount struct {
	Desired int `json:"desired"`
	Ready   int `json:"ready"`
}

type TenantStatus struct {
	Workloads []WorkloadStatus `json:"workloads"`
}

// Status returns the live status of every workload in the key's workspace.
func (c *Client) Status(ctx context.Context) (*TenantStatus, error) {
	var st TenantStatus
	if err := c.do(ctx, http.MethodGet, "/v1/status", nil, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// --- Workloads --------------------------------------------------------------

// Workload is one entry of the workspace spec's workloads list. Kind blocks
// stay loose maps: each typed resource owns its own field mapping.
type Workload struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Stopped bool   `json:"stopped,omitempty"`
	// ExpiresAt is when the platform will stop this machine (RFC 3339). It is
	// read-only: a stop time is set by sending vm.stopAfter.
	ExpiresAt string         `json:"expiresAt,omitempty"`
	VM        map[string]any `json:"vm,omitempty"`
	Pod       map[string]any `json:"pod,omitempty"`
	Storage   map[string]any `json:"storage,omitempty"`
	Browser   map[string]any `json:"browser,omitempty"`
	// Controller is a Browser API's settings (type "controller").
	Controller map[string]any `json:"controller,omitempty"`
	// Desktop is a Desktop App's settings (type "desktop").
	Desktop map[string]any `json:"desktop,omitempty"`
	// ReachableFrom names the other resources of the workspace that may
	// connect to this one ("*" for all of them; empty for none). Nil is left
	// out of a write, and the platform then keeps what it holds; a platform
	// that doesn't know the setting reads back nil.
	ReachableFrom *[]string `json:"reachableFrom,omitempty"`
}

// Workloads returns the workspace spec's workloads list.
func (c *Client) Workloads(ctx context.Context) ([]Workload, error) {
	var w struct {
		Spec struct {
			Workloads []Workload `json:"workloads"`
		} `json:"spec"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/workspace", nil, &w); err != nil {
		return nil, err
	}
	return w.Spec.Workloads, nil
}

// CreateWorkload posts a new workload of the given type; body is the kind's
// flat field set (id included).
func (c *Client) CreateWorkload(ctx context.Context, wtype string, body map[string]any) error {
	c.writes.Lock()
	defer c.writes.Unlock()
	return c.do(ctx, http.MethodPost, "/v1/workloads/"+wtype, body, nil)
}

// UpdateWorkload PUTs the full desired workload (the path id wins).
func (c *Client) UpdateWorkload(ctx context.Context, id string, w Workload) error {
	c.writes.Lock()
	defer c.writes.Unlock()
	return c.do(ctx, http.MethodPut, "/v1/workloads/"+id, w, nil)
}

// DeleteWorkload deletes one workload. A delete clears away what belonged to
// the workload before the platform answers, which can take longer than the
// connection lasts: when no answer came back at all, the workspace is looked
// at, and a workload no longer in it was deleted.
func (c *Client) DeleteWorkload(ctx context.Context, id string) error {
	c.writes.Lock()
	err := c.do(ctx, http.MethodDelete, "/v1/workloads/"+id, nil, nil)
	c.writes.Unlock()
	var refused *APIError
	if err == nil || errors.As(err, &refused) || ctx.Err() != nil {
		return err
	}
	ws, lookErr := c.Workloads(ctx)
	if lookErr != nil {
		return err
	}
	for _, w := range ws {
		if w.ID == id {
			return err
		}
	}
	return nil
}

// Host is one host resources can run on (GET /v1/fleet/hosts).
type Host struct {
	ID     string `json:"id"`
	Region string `json:"region,omitempty"`
	Zone   string `json:"zone,omitempty"`
	Ready  bool   `json:"ready"`
	// Schedulable is whether the host takes new resources (a host set aside
	// is ready but takes none); nil from a platform that does not say, which
	// takes any ready host.
	Schedulable *bool `json:"schedulable,omitempty"`
}

// FleetHosts lists the hosts a placement can name, with their region.
func (c *Client) FleetHosts(ctx context.Context) ([]Host, error) {
	var out struct {
		Hosts []Host `json:"hosts"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/fleet/hosts", nil, &out); err != nil {
		return nil, err
	}
	return out.Hosts, nil
}

// CoreSpeedRoom is one of the servers' clock speeds, the CPU model of the
// servers that have it, and the most cores of it a new machine with
// dedicated cores can get on one server (whole cores: on servers whose cores
// have 2 threads, an even count).
type CoreSpeedRoom struct {
	SpeedMHz int    `json:"speedMHz"`
	Fit      int    `json:"fit"`
	Model    string `json:"model,omitempty"`
}

// MachineCores is what a new machine with dedicated cores can get (GET
// /v1/machine-cores): whether a speed can be asked for at all, each speed's
// room, fastest first (none where every server runs at one speed), and the
// most cores of one speed on one server, any speed.
type MachineCores struct {
	ShowSpeed    bool            `json:"showSpeed"`
	Speeds       []CoreSpeedRoom `json:"speeds"`
	DedicatedFit int             `json:"dedicatedFit"`
}

// MachineCores reads the cores a new machine with dedicated cores can get on
// the servers the key's workspace may run on.
func (c *Client) MachineCores(ctx context.Context) (*MachineCores, error) {
	var mc MachineCores
	if err := c.do(ctx, http.MethodGet, "/v1/machine-cores", nil, &mc); err != nil {
		return nil, err
	}
	return &mc, nil
}

// MachineDevice is one of the cluster's devices a machine of the key's
// workspace may be given (GET /v1/machine-devices): a GPU or a USB
// controller, how many the cluster has, how many no machine has, and this
// workspace's machines that have it.
type MachineDevice struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Kind  string   `json:"kind"`
	Total int      `json:"total"`
	Free  int      `json:"free"`
	Here  []string `json:"here"`
}

// MachineDevices lists the devices a machine of the key's workspace may be
// given; empty where the cluster offers none.
func (c *Client) MachineDevices(ctx context.Context) ([]MachineDevice, error) {
	var out struct {
		Devices []MachineDevice `json:"devices"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/machine-devices", nil, &out); err != nil {
		return nil, err
	}
	return out.Devices, nil
}

// --- Alert settings ---------------------------------------------------------

// AlertSetting is one kind of alert on a resource: mode usual (the
// platform's level; on, for down and gpu), level (Level, a whole percent
// from 50 to 99: cpu, memory and disk only) or off.
type AlertSetting struct {
	Mode  string `json:"mode"`
	Level int    `json:"level,omitempty"`
}

// AlertSettings is a resource's alert settings (GET
// /v1/workloads/{id}/alert-settings): the platform's usual levels, the kinds
// of alert that apply to the resource, and each kind's setting.
type AlertSettings struct {
	Usual    map[string]float64      `json:"usual"`
	Kinds    []string                `json:"kinds"`
	Settings map[string]AlertSetting `json:"settings"`
}

// AlertSettings reads a resource's alert settings.
func (c *Client) AlertSettings(ctx context.Context, id string) (*AlertSettings, error) {
	var s AlertSettings
	if err := c.do(ctx, http.MethodGet, "/v1/workloads/"+id+"/alert-settings", nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// SetAlertSettings changes the kinds named in settings (a kind left out
// keeps what it has; usual puts one back) and answers the settings as saved.
func (c *Client) SetAlertSettings(ctx context.Context, id string, settings map[string]AlertSetting) (*AlertSettings, error) {
	var s AlertSettings
	body := map[string]any{"settings": settings}
	if err := c.do(ctx, http.MethodPut, "/v1/workloads/"+id+"/alert-settings", body, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// RouteMissing says whether a 404 came from a platform that has no such
// route at all (its router's plain answer) rather than from the route itself,
// which names what it didn't find in a JSON error.
func (e *APIError) RouteMissing() bool {
	if e.Status != http.StatusNotFound {
		return false
	}
	var b map[string]any
	return json.Unmarshal([]byte(e.Body), &b) != nil
}

// GPUDriver is a machine's NVIDIA driver (GET /v1/workloads/{id}/gpu-driver):
// its state (none, off, working, restart-needed, installing, pending, failed,
// unsupported, not-installed, unknown), a detail and the end of its log.
type GPUDriver struct {
	State  string   `json:"state"`
	Detail string   `json:"detail"`
	Log    []string `json:"log"`
}

// GPUDriver reads a running machine's NVIDIA driver.
func (c *Client) GPUDriver(ctx context.Context, id string) (*GPUDriver, error) {
	var d GPUDriver
	if err := c.do(ctx, http.MethodGet, "/v1/workloads/"+id+"/gpu-driver", nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// NodePorts is the cluster's port range for port groups and the numbers in it
// this workspace holds (GET /v1/node-ports).
type NodePorts struct {
	From  int            `json:"from"`
	To    int            `json:"to"`
	InUse []NodePortUsed `json:"inUse"`
}

// NodePortUsed is one number the workspace holds: the resource and the port
// group, when known.
type NodePortUsed struct {
	Port     int    `json:"port"`
	Resource string `json:"resource"`
	Group    string `json:"group"`
}

// NodePorts reads the port range and the workspace's numbers in it.
func (c *Client) NodePorts(ctx context.Context) (*NodePorts, error) {
	var n NodePorts
	if err := c.do(ctx, http.MethodGet, "/v1/node-ports", nil, &n); err != nil {
		return nil, err
	}
	return &n, nil
}

// ScreenServer is a Windows machine's screen server (GET
// /v1/workloads/{id}/screen-server): working, installing, failed, none or
// unsupported, a detail and the end of its log.
type ScreenServer struct {
	State  string   `json:"state"`
	Detail string   `json:"detail"`
	Log    []string `json:"log"`
}

// ScreenServer reads a running machine's screen server.
func (c *Client) ScreenServer(ctx context.Context, id string) (*ScreenServer, error) {
	var s ScreenServer
	if err := c.do(ctx, http.MethodGet, "/v1/workloads/"+id+"/screen-server", nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}
