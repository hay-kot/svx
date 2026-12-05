// Package ktrlr implements app.Multiplexer with herdr-core terminals in a
// ktrlr session, driven through hc's JSON-RPC API. Each service runs in its
// own terminal, which ktrlr shows as a tab in the session because of the
// labels svx sets on it.
//
// Sessions and window ids from this package carry the "ktrlr:" prefix, so a
// router can tell them from tmux ones: a session is "ktrlr:<session id>",
// a window "ktrlr:<terminal address>".
package ktrlr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/hay-kot/svx/internal/app"
)

// Prefix marks sessions and window ids that belong to this backend.
const Prefix = "ktrlr:"

// Owns reports whether a session or window id belongs to this backend.
func Owns(s string) bool { return strings.HasPrefix(s, Prefix) }

// Labels svx sets on its terminals. The svx ones find a stack's terminals;
// the ktrlr ones make the app adopt the terminal as a tab. ktrlr.session
// and ktrlr.terminal make the ktrl daemon list the terminal under its
// session; ktrlr.role is left out because its values (agent, shell) do not
// describe a service.
//
// ktrlr.keep=0 stops ktrlr from setting keep when it adopts the terminal,
// so a service that a signal ends stays finished instead of turning into
// a shell. ktrlr v0.1.36 and older ignore it, which is why the _run shim
// still supervises in hc terminals (app.RunPlan.Supervise).
const (
	labelStack    = "svx.stack"
	labelService  = "svx.service"
	labelSession  = "ktrlr.session"
	labelTerminal = "ktrlr.terminal"
	labelSpace    = "ktrlr.space"
	labelTab      = "ktrlr.tab"
	labelSeen     = "ktrlr.seen"
	labelKeep     = "ktrlr.keep"
)

// captureAll is how many history lines Capture asks for when it wants all
// of them. hc reads the screen plus this many lines above it.
const captureAll = 100000

// Client drives hc. The zero value is not usable: build it with FromEnv.
type Client struct {
	RPC Caller
	// Bin is the hc binary, for Version.
	Bin string
	// Getenv reads the environment.
	Getenv func(string) string
}

var _ app.Multiplexer = (*Client)(nil)

// FromEnv builds a client that runs hc from PATH.
func FromEnv() *Client {
	return &Client{RPC: Exec{Bin: "hc"}, Bin: "hc", Getenv: os.Getenv}
}

func (c *Client) bin() string {
	if c.Bin == "" {
		return "hc"
	}
	return c.Bin
}

// Version returns `hc --version` output, such as "hc 0.1.23".
func (c *Client) Version(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, c.bin(), "--version").Output() //nolint:gosec // the configured hc binary
	if err != nil {
		return "", fmt.Errorf("running hc --version: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// CurrentSession returns the ktrlr session svx runs in, from KTRLR_SESSION,
// which ktrlr sets as "<machine>/<session id>" in a session's terminals.
func (c *Client) CurrentSession(context.Context) (string, bool, error) {
	sid := sessionID(c.Getenv("KTRLR_SESSION"))
	if sid == "" {
		return "", false, nil
	}
	return Prefix + sid, true, nil
}

func sessionID(env string) string {
	if _, sid, ok := strings.CutLast(env, "/"); ok {
		return sid
	}
	return env
}

// HasSession reports whether any live terminal is placed in the session.
func (c *Client) HasSession(ctx context.Context, session string) (bool, error) {
	sid, err := space(session)
	if err != nil {
		return false, err
	}
	var res listResult
	if err := c.RPC.Call(ctx, "terminal.list", listParams{All: false, Labels: map[string]string{labelSpace: sid}}, &res); err != nil {
		return false, err
	}
	return len(res.Terminals) > 0, nil
}

func space(session string) (string, error) {
	sid, ok := strings.CutPrefix(session, Prefix)
	if !ok || sid == "" {
		return "", fmt.Errorf("%q is not a ktrlr session, want %s<session id>", session, Prefix)
	}
	return sid, nil
}

func address(window string) (string, error) {
	addr, ok := strings.CutPrefix(window, Prefix)
	if !ok || addr == "" {
		return "", fmt.Errorf("%q is not a ktrlr terminal", window)
	}
	return addr, nil
}

type runParams struct {
	Argv     []string          `json:"argv"`
	Cwd      string            `json:"cwd,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Name     string            `json:"name,omitempty"`
	Labels   map[string]string `json:"labels"`
	NoParent bool              `json:"no_parent"`
	NoNotify bool              `json:"no_notify"`
}

type terminal struct {
	Address  string            `json:"address"`
	State    string            `json:"state"`
	PID      int               `json:"pid"`
	ExitCode *int              `json:"exit_code"`
	Signal   *int              `json:"signal"`
	Labels   map[string]string `json:"labels"`
}

type listParams struct {
	All    bool              `json:"all"`
	Labels map[string]string `json:"labels"`
}

type listResult struct {
	Terminals []terminal `json:"terminals"`
}

type terminalParams struct {
	Terminal string `json:"terminal"`
}

type readParams struct {
	Terminal string `json:"terminal"`
	Lines    int    `json:"lines"`
}

type readResult struct {
	Text string `json:"text"`
}

// StartWindow starts a labeled terminal and returns its id. It has no
// parent, so the service outlives the shell `svx up` ran from. Labels are
// set in the same call that starts the program, and a finished terminal
// keeps its record, so there is no setup window for a fast exit to slip
// through as there is with tmux. LogFile is ignored: hc cannot pipe a
// terminal's output to a file, which is why Logs reports false.
func (c *Client) StartWindow(ctx context.Context, spec app.WindowSpec) (string, error) {
	sid, err := space(spec.Session)
	if err != nil {
		return "", err
	}
	params := runParams{
		Argv: spec.Command,
		Cwd:  spec.Dir,
		Env:  spec.Env,
		Name: terminalName(spec),
		Labels: map[string]string{
			labelStack:    spec.Stack,
			labelService:  spec.Service,
			labelSession:  sid,
			labelTerminal: spec.Service,
			labelSpace:    sid,
			labelTab:      tabID(sid, spec.Stack, spec.Service),
			labelSeen:     "0",
			labelKeep:     "0",
		},
		NoParent: true,
		NoNotify: true,
	}
	var t terminal
	err = c.RPC.Call(ctx, "terminal.run", params, &t)
	if err != nil && params.Name != "" && badName(err) {
		params.Name = ""
		err = c.RPC.Call(ctx, "terminal.run", params, &t)
	}
	if err != nil {
		return "", fmt.Errorf("starting %s in %s: %w", spec.Service, spec.Session, err)
	}
	return Prefix + t.Address, nil
}

// maxNameLen is the longest terminal name hc accepts.
const maxNameLen = 32

// terminalName is the hc name for a service's terminal, which is what its
// tab shows. hc names are unique among live terminals across the whole
// core and limited to 1-32 of a-z 0-9 - _ ., so the window name is
// prefixed with the stack and folded into that alphabet. svx finds its
// terminals by label, never by name, so a name is display only.
func terminalName(spec app.WindowSpec) string {
	name := spec.Name
	if name == "" {
		name = spec.Service
	}
	var b strings.Builder
	for _, r := range strings.ToLower(spec.Stack + "." + name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.TrimLeft(b.String(), "-_.")
	if len(out) > maxNameLen {
		out = out[:maxNameLen]
	}
	return out
}

// badName reports hc refusing a terminal name: taken by another live
// terminal, cut to a clash by maxNameLen, or not a valid name. StartWindow
// then starts the terminal without one rather than fail the service.
func badName(err error) bool {
	re, ok := errors.AsType[*RPCError](err)
	return ok && (re.Kind == "name_taken" || (re.Kind == "invalid_params" && strings.Contains(re.Message, "bad name")))
}

// tabID names the ktrlr tab a service's terminal goes in. ktrlr splits a
// terminal into a tab that already has this id, so it includes the stack:
// two stacks in one session must not share tabs.
func tabID(sid, stack, service string) string {
	return sid + ":svx." + stack + "." + service
}

// RespawnWindow replaces a service's terminal. hc cannot rerun a command
// in an existing terminal, so the old one is ended and removed and a new
// one starts with a new id.
func (c *Client) RespawnWindow(ctx context.Context, spec app.WindowSpec) error {
	if err := c.KillWindow(ctx, spec.Window); err != nil {
		return fmt.Errorf("respawning %s in %s: %w", spec.Service, spec.Session, err)
	}
	if _, err := c.StartWindow(ctx, spec); err != nil {
		return fmt.Errorf("respawning %s in %s: %w", spec.Service, spec.Session, err)
	}
	return nil
}

// Windows lists the terminals of stack placed in session, finished ones
// included, named by their service.
func (c *Client) Windows(ctx context.Context, session, stack string) ([]app.Window, error) {
	sid, err := space(session)
	if err != nil {
		return nil, err
	}
	var res listResult
	if err := c.RPC.Call(ctx, "terminal.list", listParams{All: true, Labels: map[string]string{labelStack: stack, labelSpace: sid}}, &res); err != nil {
		return nil, err
	}
	return toWindows(res.Terminals), nil
}

func toWindows(terms []terminal) []app.Window {
	var windows []app.Window
	for _, t := range terms {
		service := t.Labels[labelService]
		if service == "" {
			continue
		}
		windows = append(windows, app.Window{
			ID:       Prefix + t.Address,
			Name:     service,
			PanePID:  t.PID,
			Dead:     t.State == "finished",
			ExitCode: exitCode(t),
		})
	}
	return windows
}

// exitCode follows the shell's convention for a program a signal ended,
// which is what tmux reports too.
func exitCode(t terminal) int {
	switch {
	case t.ExitCode != nil:
		return *t.ExitCode
	case t.Signal != nil:
		return 128 + *t.Signal
	}
	return 0
}

// KillWindow ends a terminal and removes its record. One that is already
// gone is not an error.
func (c *Client) KillWindow(ctx context.Context, window string) error {
	addr, err := address(window)
	if err != nil {
		return err
	}
	for _, method := range []string{"terminal.kill", "terminal.rm"} {
		if err := c.RPC.Call(ctx, method, terminalParams{Terminal: addr}, nil); err != nil && !notFound(err) {
			return err
		}
	}
	return nil
}

// Capture returns the last lines of a terminal's screen and history, or all
// of it when lines is 0, without blank lines. It works on a finished
// terminal too.
func (c *Client) Capture(ctx context.Context, window string, lines int) (string, error) {
	addr, err := address(window)
	if err != nil {
		return "", err
	}
	want := captureAll
	if lines > 0 {
		want = lines
	}
	var res readResult
	if err := c.RPC.Call(ctx, "terminal.read", readParams{Terminal: addr, Lines: want}, &res); err != nil {
		return "", err
	}
	return tail(res.Text, lines), nil
}

func tail(text string, lines int) string {
	var kept []string
	for l := range strings.SplitSeq(text, "\n") {
		if l = strings.TrimRight(l, " "); l != "" {
			kept = append(kept, l)
		}
	}
	if lines > 0 && len(kept) > lines {
		kept = kept[len(kept)-lines:]
	}
	return strings.Join(kept, "\n")
}

// PaneReady is always true: StartWindow has no setup step after the
// program starts.
func (c *Client) PaneReady(context.Context, string) (bool, error) { return true, nil }

// Logs is false: hc has no way to pipe a terminal's output to a file.
func (c *Client) Logs(string) bool { return false }
