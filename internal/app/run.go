package app

import (
	"fmt"
	"syscall"

	"github.com/hay-kot/svx/internal/domain"
)

// RunPlan is what the shim needs to exec a service.
type RunPlan struct {
	Dir    string
	Argv   []string
	Env    []string
	Banner string
	// Retries is how many times to rerun the command after a non-zero
	// exit. With none, the shim execs the command in its own place.
	Retries int
	// StopSignal is the signal svx stops the service with. The shim must
	// not retry after it.
	StopSignal syscall.Signal
	// Supervise keeps the shim as the command's parent even with no
	// retries, so the window's program exits normally when the service is
	// stopped. See superviseIn.
	Supervise bool
}

// superviseIn reports whether the shim runs in an hc terminal. ktrlr
// v0.1.36 and older set keep on every terminal they show as a tab, and hc
// then treats a program that a signal ended as lost and starts a shell in
// its place, so a stopped service would come back as a live shell. Newer
// ktrlr honours the ktrlr.keep=0 label svx sets, but svx cannot tell which
// version adopted the terminal. A program that exits on its own is final
// with either, which the shim does after absorbing the stop signal.
//
// A tmux server started from an hc terminal passes HC_TERMINAL_ID on to
// its panes, so a tmux pane, which always has TMUX_PANE, keeps the exec.
func superviseIn(env map[string]string) bool {
	return env["HC_TERMINAL_ID"] != "" && env["TMUX_PANE"] == ""
}

// PaneOwned lists variables a pane sets for itself, which must win over the
// snapshot. The snapshot comes from wherever `svx up` ran, which may be
// another terminal, another tmux session or another hc terminal.
var PaneOwned = []string{"TMUX", "TMUX_PANE", "TERM", "HC_TERMINAL_ID", "HC_TERMINAL_SOCKET", "HC_SCOPE"}

// PlanRun reads the recorded stack and prepares one service's exec. pid is
// the shim's own, which the service keeps since the shim execs it.
func (a *App) PlanRun(key, service string, pid int, current map[string]string) (RunPlan, error) {
	id, err := domain.ParseKey(key)
	if err != nil {
		return RunPlan{}, usage(err)
	}
	stack, err := a.loadStack(id)
	if err != nil {
		return RunPlan{}, err
	}
	svc, ok := stack.Service(service)
	if !ok {
		return RunPlan{}, usage(fmt.Errorf("stack %s has no service %q", id, service))
	}

	banner := fmt.Sprintf("%s%s %s", domain.BannerPrefix, id, svc.Name)
	if p, ok := svc.MainPort(); ok {
		banner += fmt.Sprintf(" on %d", p)
	}
	banner += " " + domain.RunMarker(pid) + " -- " + svc.Run

	stop, err := domain.ParseSignal(svc.Stop.Signal)
	if err != nil {
		return RunPlan{}, err
	}

	return RunPlan{
		Dir:        svc.Dir,
		Argv:       []string{"/bin/sh", "-c", svc.Run},
		Env:        domain.ProcessEnv(stack.Snapshot, svc.Env, current, PaneOwned...),
		Banner:     banner,
		Retries:    svc.Retries,
		StopSignal: stop,
		Supervise:  superviseIn(current),
	}, nil
}
