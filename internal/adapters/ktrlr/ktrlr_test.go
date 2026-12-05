package ktrlr

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hay-kot/svx/internal/app"
)

type call struct {
	method string
	params any
}

// fakeCaller records calls and answers each method with a canned JSON
// result or error.
type fakeCaller struct {
	calls   []call
	results map[string]string
	errs    map[string]error
	// queued errors are returned, one per call, before errs and results.
	queued map[string][]error
}

func newFakeCaller() *fakeCaller {
	return &fakeCaller{results: map[string]string{}, errs: map[string]error{}, queued: map[string][]error{}}
}

func (f *fakeCaller) Call(_ context.Context, method string, params, result any) error {
	f.calls = append(f.calls, call{method: method, params: params})
	if q := f.queued[method]; len(q) > 0 {
		f.queued[method] = q[1:]
		return q[0]
	}
	if err := f.errs[method]; err != nil {
		return err
	}
	if result == nil {
		return nil
	}
	body, ok := f.results[method]
	if !ok {
		body = "{}"
	}
	return json.Unmarshal([]byte(body), result)
}

func (f *fakeCaller) methods() []string {
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = c.method
	}
	return out
}

const (
	testStack   = "shop--a"
	runMethod   = "terminal.run"
	testSession = "ktrlr:s"
	testSpace   = "s-dd1"
)

func newTestClient(rpc Caller, env map[string]string) *Client {
	return &Client{RPC: rpc, Bin: "hc", Getenv: func(k string) string { return env[k] }}
}

func TestCurrentSession(t *testing.T) {
	tests := []struct {
		env    string
		want   string
		inside bool
	}{
		{env: "m-6rq/s-dd1", want: "ktrlr:s-dd1", inside: true},
		{env: testSpace, want: "ktrlr:s-dd1", inside: true},
		{env: "", want: "", inside: false},
	}
	for _, tt := range tests {
		c := newTestClient(newFakeCaller(), map[string]string{"KTRLR_SESSION": tt.env})
		got, inside, err := c.CurrentSession(t.Context())
		if err != nil || got != tt.want || inside != tt.inside {
			t.Errorf("CurrentSession(%q) = %q, %v, %v", tt.env, got, inside, err)
		}
	}
}

func TestStartWindowLabelsTheTerminalAsASessionTab(t *testing.T) {
	rpc := newFakeCaller()
	rpc.results[runMethod] = `{"address":"t5m","pid":42,"state":"live"}`
	c := newTestClient(rpc, nil)

	id, err := c.StartWindow(t.Context(), app.WindowSpec{
		Session: "ktrlr:s-dd1",
		Stack:   testStack,
		Service: "web",
		Name:    "shop.web",
		Dir:     "/src/shop",
		Command: []string{"/bin/svx", "_run", testStack, "web"},
		Env:     map[string]string{"SVX_STATE_DIR": "/state"},
		LogFile: "/state/web.log",
	})
	if err != nil {
		t.Fatalf("StartWindow: %v", err)
	}
	if id != "ktrlr:t5m" {
		t.Fatalf("id = %q", id)
	}
	want := runParams{
		Argv: []string{"/bin/svx", "_run", testStack, "web"},
		Cwd:  "/src/shop",
		Env:  map[string]string{"SVX_STATE_DIR": "/state"},
		Name: "shop--a.shop.web",
		Labels: map[string]string{
			"svx.stack":      testStack,
			"svx.service":    "web",
			"ktrlr.session":  testSpace,
			"ktrlr.terminal": "web",
			"ktrlr.space":    testSpace,
			"ktrlr.tab":      "s-dd1:svx.shop--a.web",
			"ktrlr.seen":     "0",
			"ktrlr.keep":     "0",
		},
		NoParent: true,
		NoNotify: true,
	}
	if len(rpc.calls) != 1 || rpc.calls[0].method != runMethod || !reflect.DeepEqual(rpc.calls[0].params, want) {
		t.Fatalf("calls = %+v", rpc.calls)
	}
}

func TestStartWindowNamesTheTerminalAfterStackAndService(t *testing.T) {
	rpc := newFakeCaller()
	rpc.results[runMethod] = `{"address":"t1"}`
	c := newTestClient(rpc, nil)
	if _, err := c.StartWindow(t.Context(), app.WindowSpec{Session: testSession, Stack: "p--s", Service: "api"}); err != nil {
		t.Fatal(err)
	}
	if got, ok := rpc.calls[0].params.(runParams); !ok || got.Name != "p--s.api" {
		t.Fatalf("params = %+v", rpc.calls[0].params)
	}
}

func TestStartWindowRejectsATmuxSession(t *testing.T) {
	c := newTestClient(newFakeCaller(), nil)
	if _, err := c.StartWindow(t.Context(), app.WindowSpec{Session: "work", Service: "web"}); err == nil {
		t.Fatal("StartWindow in a tmux session succeeded")
	}
}

func TestWindowsMapsTerminalRecords(t *testing.T) {
	rpc := newFakeCaller()
	rpc.results["terminal.list"] = `{"terminals":[
		{"address":"t1","state":"live","pid":101,"exit_code":null,"labels":{"svx.stack":"shop--a","svx.service":"web"}},
		{"address":"t2","state":"finished","pid":102,"exit_code":3,"labels":{"svx.stack":"shop--a","svx.service":"api"}},
		{"address":"t3","state":"finished","pid":103,"exit_code":null,"signal":15,"labels":{"svx.stack":"shop--a","svx.service":"worker"}},
		{"address":"t4","state":"live","pid":104,"labels":{"svx.stack":"shop--a"}}
	]}`
	c := newTestClient(rpc, nil)

	got, err := c.Windows(t.Context(), "ktrlr:s-dd1", testStack)
	if err != nil {
		t.Fatalf("Windows: %v", err)
	}
	want := []app.Window{
		{ID: "ktrlr:t1", Name: "web", PanePID: 101, Dead: false, ExitCode: 0},
		{ID: "ktrlr:t2", Name: "api", PanePID: 102, Dead: true, ExitCode: 3},
		{ID: "ktrlr:t3", Name: "worker", PanePID: 103, Dead: true, ExitCode: 143},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Windows = %+v", got)
	}
	wantParams := listParams{All: true, Labels: map[string]string{"svx.stack": testStack, "ktrlr.space": testSpace}}
	if !reflect.DeepEqual(rpc.calls[0].params, wantParams) {
		t.Fatalf("params = %+v", rpc.calls[0].params)
	}
}

func TestHasSessionLooksForLiveTerminalsInTheSpace(t *testing.T) {
	rpc := newFakeCaller()
	rpc.results["terminal.list"] = `{"terminals":[{"address":"t1","state":"live"}]}`
	c := newTestClient(rpc, nil)
	ok, err := c.HasSession(t.Context(), "ktrlr:s-dd1")
	if err != nil || !ok {
		t.Fatalf("HasSession = %v, %v", ok, err)
	}
	if want := (listParams{All: false, Labels: map[string]string{"ktrlr.space": testSpace}}); !reflect.DeepEqual(rpc.calls[0].params, want) {
		t.Fatalf("params = %+v", rpc.calls[0].params)
	}

	rpc.results["terminal.list"] = `{"terminals":[]}`
	if ok, _ := c.HasSession(t.Context(), "ktrlr:s-gone"); ok {
		t.Fatal("HasSession found an empty session")
	}
}

func TestKillWindowKillsThenRemoves(t *testing.T) {
	rpc := newFakeCaller()
	c := newTestClient(rpc, nil)
	if err := c.KillWindow(t.Context(), "ktrlr:t7"); err != nil {
		t.Fatalf("KillWindow: %v", err)
	}
	if got := rpc.methods(); !slices.Equal(got, []string{"terminal.kill", "terminal.rm"}) {
		t.Fatalf("methods = %v", got)
	}
	if got := rpc.calls[1].params; got != (terminalParams{Terminal: "t7"}) {
		t.Fatalf("params = %+v", got)
	}
}

func TestKillWindowIgnoresAMissingTerminal(t *testing.T) {
	rpc := newFakeCaller()
	rpc.errs["terminal.kill"] = &RPCError{Method: "terminal.kill", Kind: "not_found", Message: "no terminal"}
	rpc.errs["terminal.rm"] = &RPCError{Method: "terminal.rm", Kind: "not_found", Message: "no terminal"}
	if err := newTestClient(rpc, nil).KillWindow(t.Context(), "ktrlr:t7"); err != nil {
		t.Fatalf("KillWindow: %v", err)
	}
}

func TestKillWindowReportsOtherErrors(t *testing.T) {
	rpc := newFakeCaller()
	rpc.errs["terminal.rm"] = &RPCError{Method: "terminal.rm", Kind: "live", Message: "t7 is still running"}
	if err := newTestClient(rpc, nil).KillWindow(t.Context(), "ktrlr:t7"); err == nil {
		t.Fatal("KillWindow hid an error")
	}
}

func TestRespawnWindowReplacesTheTerminal(t *testing.T) {
	rpc := newFakeCaller()
	rpc.results[runMethod] = `{"address":"t9"}`
	c := newTestClient(rpc, nil)
	err := c.RespawnWindow(t.Context(), app.WindowSpec{Session: testSession, Stack: "p--s", Service: "web", Window: "ktrlr:t7"})
	if err != nil {
		t.Fatalf("RespawnWindow: %v", err)
	}
	if got := rpc.methods(); !slices.Equal(got, []string{"terminal.kill", "terminal.rm", runMethod}) {
		t.Fatalf("methods = %v", got)
	}
}

func TestCaptureTakesTheTailWithoutBlankLines(t *testing.T) {
	rpc := newFakeCaller()
	rpc.results["terminal.read"] = `{"complete":true,"how":"history","text":"one\n\ntwo   \nthree\n\n\n"}`
	c := newTestClient(rpc, nil)

	got, err := c.Capture(t.Context(), "ktrlr:t1", 2)
	if err != nil || got != "two\nthree" {
		t.Fatalf("Capture = %q, %v", got, err)
	}
	if want := (readParams{Terminal: "t1", Lines: 2}); rpc.calls[0].params != want {
		t.Fatalf("params = %+v", rpc.calls[0].params)
	}

	got, _ = c.Capture(t.Context(), "ktrlr:t1", 0)
	if got != "one\ntwo\nthree" {
		t.Fatalf("Capture all = %q", got)
	}
	if want := (readParams{Terminal: "t1", Lines: captureAll}); rpc.calls[1].params != want {
		t.Fatalf("params = %+v", rpc.calls[1].params)
	}
}

func TestOwns(t *testing.T) {
	for s, want := range map[string]bool{"ktrlr:s-1": true, "ktrlr:t5": true, "work": false, "@3": false, "": false} {
		if Owns(s) != want {
			t.Errorf("Owns(%q) = %v", s, !want)
		}
	}
}

func TestDecodeResponseSkipsHelloAndNotifications(t *testing.T) {
	out := `{"id":1,"jsonrpc":"2.0","result":{"core":{}}}
{"jsonrpc":"2.0","method":"note","params":{}}
{"id":2,"jsonrpc":"2.0","result":{"address":"t5"}}
`
	var term terminal
	if err := decodeResponse(strings.NewReader(out), "terminal.get", &term); err != nil {
		t.Fatalf("decodeResponse: %v", err)
	}
	if term.Address != "t5" {
		t.Fatalf("address = %q", term.Address)
	}
}

func TestDecodeResponseReturnsRPCErrors(t *testing.T) {
	out := `{"id":1,"jsonrpc":"2.0","result":{}}
{"error":{"code":-32000,"data":{"hint":"see hc ls --all","kind":"not_found"},"message":"no terminal \"t5\""},"id":2,"jsonrpc":"2.0"}
`
	err := decodeResponse(strings.NewReader(out), "terminal.get", nil)
	if !notFound(err) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), `hc terminal.get: no terminal "t5"`) {
		t.Fatalf("message = %v", err)
	}
}

func TestDecodeResponseWithoutAnswer(t *testing.T) {
	if err := decodeResponse(strings.NewReader(`{"id":1,"result":{}}`+"\n"), "terminal.get", nil); err == nil {
		t.Fatal("decodeResponse accepted output with no response")
	}
}

func TestCoreEnv(t *testing.T) {
	tests := []struct {
		in   []string
		want string
	}{
		{in: []string{"PATH=/bin"}, want: "HC_SESSION=ktrlr"},
		{in: []string{"KTRLR_HC_SESSION=dev"}, want: "HC_SESSION=dev"},
		{in: []string{"HC_SESSION=other", "KTRLR_HC_SESSION=dev"}, want: "HC_SESSION=other"},
	}
	for _, tt := range tests {
		got := coreEnv(slices.Clone(tt.in))
		var session []string
		for _, kv := range got {
			if strings.HasPrefix(kv, "HC_SESSION=") {
				session = append(session, kv)
			}
		}
		if !slices.Equal(session, []string{tt.want}) {
			t.Errorf("coreEnv(%v) HC_SESSION = %v", tt.in, session)
		}
	}
}

func TestTerminalNameFitsHCRules(t *testing.T) {
	tests := []struct {
		spec app.WindowSpec
		want string
	}{
		{spec: app.WindowSpec{Stack: "shop--a", Service: "web"}, want: "shop--a.web"},
		{spec: app.WindowSpec{Stack: "shop--a", Service: "web", Name: "Shop: Web #1"}, want: "shop--a.shop--web--1"},
		{spec: app.WindowSpec{Stack: "_x--a", Service: "db"}, want: "x--a.db"},
		{spec: app.WindowSpec{Stack: "a-very-long-project--feature-branch", Service: "web"}, want: "a-very-long-project--feature-bra"},
	}
	for _, tt := range tests {
		if got := terminalName(tt.spec); got != tt.want {
			t.Errorf("terminalName(%+v) = %q, want %q", tt.spec, got, tt.want)
		}
	}
}

func TestStartWindowRetriesWithoutANameHCRefuses(t *testing.T) {
	for _, refusal := range []*RPCError{
		{Method: runMethod, Kind: "name_taken", Message: `a live terminal is already named "x"`},
		{Method: runMethod, Kind: "invalid_params", Message: `bad name "t7": use 1-32 of a-z 0-9 - _ .`},
	} {
		rpc := newFakeCaller()
		rpc.queued[runMethod] = []error{refusal}
		rpc.results[runMethod] = `{"address":"t8"}`
		c := newTestClient(rpc, nil)

		id, err := c.StartWindow(t.Context(), app.WindowSpec{Session: testSession, Stack: "p--s", Service: "web"})
		if err != nil || id != "ktrlr:t8" {
			t.Fatalf("%s: StartWindow = %q, %v", refusal.Kind, id, err)
		}
		if len(rpc.calls) != 2 {
			t.Fatalf("%s: calls = %d, want a retry", refusal.Kind, len(rpc.calls))
		}
		if retry, _ := rpc.calls[1].params.(runParams); retry.Name != "" {
			t.Errorf("%s: retry name = %q, want none", refusal.Kind, retry.Name)
		}
	}
}

func TestStartWindowDoesNotRetryOtherErrors(t *testing.T) {
	rpc := newFakeCaller()
	rpc.errs[runMethod] = &RPCError{Method: runMethod, Kind: "invalid_params", Message: "bad cwd"}
	c := newTestClient(rpc, nil)
	if _, err := c.StartWindow(t.Context(), app.WindowSpec{Session: testSession, Stack: "p--s", Service: "web"}); err == nil {
		t.Fatal("StartWindow hid an error")
	}
	if len(rpc.calls) != 1 {
		t.Fatalf("calls = %d, want no retry", len(rpc.calls))
	}
}

func TestStartWindowOptsOutOfKtrlrKeep(t *testing.T) {
	rpc := newFakeCaller()
	rpc.results[runMethod] = `{"address":"t1"}`
	c := newTestClient(rpc, nil)
	if _, err := c.StartWindow(t.Context(), app.WindowSpec{Session: testSession, Stack: "p--s", Service: "web"}); err != nil {
		t.Fatal(err)
	}
	params, ok := rpc.calls[0].params.(runParams)
	if !ok || params.Labels["ktrlr.keep"] != "0" {
		t.Fatalf("labels = %v, want ktrlr.keep=0 at create time", params.Labels)
	}
}
