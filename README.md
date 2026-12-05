# svx

Runs a repo's dev services as tmux windows, or as tabs in a [ktrlr](#ktrlr-sessions) session. `svx up` adds the windows to the tmux session you're in, or to one you name with `--session`. Inside ktrlr and outside tmux, each service gets a tab in your ktrlr session. Each stack gets its own name, ports and variables, so several copies of one repo can run at once. tmux or ktrlr holds the processes, and a small state directory tells the menu bar what is running.

The design is in [SPEC.md](./SPEC.md). Where this implementation differs, the differences are listed under [Differences from the spec](#differences-from-the-spec).

## Installation

```bash
go install github.com/hay-kot/svx@latest
```

Needs tmux 3.2 or newer, or `hc` on `PATH` inside a ktrlr session. `svx doctor` checks. The macOS menu bar needs a build with cgo, which `go install` on a Mac is by default.

## Quick start

```bash
svx init        # writes svx.yaml and adds .svx/ to .gitignore (--stealth: .git/info/exclude)
svx up          # starts every autostart service in dependency order
svx             # same as svx status
svx logs web    # read a service's output
svx down
```

Try it on the demo project, which shows dependency ordering with a live progress view:

```bash
mise run demo          # db and cache start together, migrate waits for db, api waits for both
cd testdata/demo && svx up flaky   # a service that fails, and what svx shows for it
mise run demo:down
```

`testdata/sample` is a smaller project the end-to-end tests use.

## Configuration

`svx guide` prints a guide to writing `svx.yaml`, for people and coding agents. It ships in the binary, so it matches the installed version.

`svx.yaml` lives at the repo root and is found by walking up from the current directory. `svx.local.yaml` beside it is merged on top for personal overrides (deep merge, keep it gitignored). A repo without an `svx.yaml` can use one kept elsewhere, such as your dotfiles, through `projects` in the [user config](#user-config).

To use svx in a repo without committing anything, run `svx init --stealth`. It ignores `svx.yaml`, `svx.local.yaml` and `.svx/` in `.git/info/exclude`, which git never tracks, instead of `.gitignore`.

```yaml
project: shop # optional, defaults to the main checkout's directory name

settings:
  port_stride: 10 # each slot offsets every port by this much
  max_slots: 50
  logs: false # true also writes each window to .svx/<stack>/logs/<service>.log
  menubar: true # false hides this project's stacks from the menu bar
  retries: 0 # default for services: reruns after a non-zero exit
  window_name: "shop.{{ .service.name }}" # tmux window name, defaults to the service name

vars:
  db_name: "shop_{{ snake .stack.name }}"

env:
  REDIS_URL: 'redis://127.0.0.1:{{ port "redis" }}'
  DATABASE_NAME: "{{ .vars.db_name }}"

services:
  redis:
    run: "redis-server --port {{ .port }} --dir {{ .stack.dir }}"
    port: 6379

  migrate:
    run: bin/migrate
    oneshot: true # must exit 0 before dependents start
    depends: [redis]

  api:
    run: go run ./cmd/api
    dir: api
    port: 8080
    depends: [migrate]
    ready: { http: /healthz, timeout: 30s }
    links: { API: /, Docs: /docs }
    stop_timeout: 5s
    retries: 3 # rerun up to 3 times if it crashes

  web:
    run: "npm run dev -- --port {{ .port }} --strictPort"
    dir: web
    port: 5173
    ports: { hmr: 24678 }
    depends: [api]
    env:
      VITE_API_URL: '{{ url "api" }}'
    links: { App: / }

  worker:
    run: go run ./cmd/worker
    depends: [redis]
    autostart: false # only starts when named: svx up worker
```

Service keys: `run` (required), `dir`, `port` (number or `auto`), `ports`, `env`, `depends`, `ready` (one of `http`, `cmd`, `output`, `delay`, plus `timeout`), `oneshot`, `links`, `autostart`, `retries`, `stop_signal`, `stop_timeout`. Unknown keys are errors.

`retries` reruns a command in its window after a non-zero exit, one second apart, and the window prints each retry. It covers crashes after `svx up` returns too. An exit that follows `svx down` or `svx restart` is never retried. A oneshot retries until it succeeds or runs out.

`svx down` and `svx restart` stop a service the way Ctrl-C does: SIGINT to its window's process group. svx then waits up to `stop_timeout` (default 10s) until every process the service started has exited, including ones that moved to a process group of their own, and only then closes or respawns the window. Whatever is still running at the timeout gets SIGTERM, then SIGKILL two seconds later. Set `stop_signal` for a command that does not stop on SIGINT. A job that `run` puts in the background with `&` ignores SIGINT, as it would in a terminal, so it stops only at the timeout.

Without `ready`, a service with a `port` is ready when the port accepts a TCP connection, and one without is ready after staying up for a second.

### Templates

`run`, `dir`, `env` values, `vars`, `links`, `ready` values and `settings.window_name` are Go templates with `missingkey=error`, so a typo fails `svx up` instead of rendering empty.

| Expression                                                   | Value                                                                      |
| ------------------------------------------------------------ | -------------------------------------------------------------------------- |
| `.project.name`, `.project.root`                             | Project name and checkout root                                             |
| `.stack.name`, `.stack.slot`, `.stack.dir`, `.stack.session` | Stack identity and its data directory                                      |
| `.service.name`                                              | The service being rendered (not in `vars` or top-level `env`)              |
| `.port`, `.ports.<name>`                                     | This service's ports                                                       |
| `.vars.<name>`                                               | A value from `vars`                                                        |
| `port "svc"`, `port "svc" "name"`                            | Another service's port                                                     |
| `url "svc"`, `url "svc" "name"`                             | Another service's base URL, on its main or a named port                    |
| `env "NAME"`                                                 | A variable from the shell `svx up` ran in                                  |
| `secret "env:NAME"`, `secret "file:/path"`                   | A secret, resolved with [appkit/secret](https://github.com/hay-kot/appkit) |
| `snake`, `slug`, `upper`, `lower`                            | String helpers                                                             |

Every service also gets `SVX_PROJECT`, `SVX_STACK`, `SVX_SLOT`, `SVX_STACK_DIR`, `SVX_SERVICE`, `PORT`, `PORT_<NAME>`, `SVX_PORT_<SERVICE>[_<NAME>]` and `SVX_URL_<SERVICE>`. Later sources win: your shell, then injected variables, then top-level `env`, then the service's `env`.

`run` goes through `/bin/sh -c`, so `run: npm run dev -- --port $PORT` works without a template. Other tools can read these variables directly instead of through a copy in `env`. A docker compose file can publish `"${SVX_PORT_INFRA_POSTGRES:-5432}:5432"` and keep working without svx. `svx exec` gets the stack-wide variables but not `PORT` or `PORT_<NAME>`, so prefer `SVX_PORT_*` there.

Run `svx config` to see everything rendered for your stack without starting anything.

### User config

`~/.config/svx/config.yaml`:

```yaml
log_level: info
backend: auto # auto, tmux or ktrlr: where a new stack starts; SVX_BACKEND overrides it
menubar:
  enabled: true # false: `svx bar` exits at once, so the menu bar stays off
projects: # svx.yaml files for repos that have none of their own
  shop: ~/dotfiles/svx/shop.yaml # checkout directory name
  ~/code/api: ~/dotfiles/svx/api.yaml # full path
  'shop-*': svx/shop.yaml # glob, relative to this config file
  '~/work/*/web': ~/dotfiles/svx/web.yaml # a glob with a / matches the full path
```

`projects` applies only when no `svx.yaml` is found walking up. svx looks up the checkout root (the nearest directory with `.git`, else the current directory) in this order: full path, directory name, then globs, where the longest matching glob wins. The checkout root becomes the project root, so service `dir`s, `svx.local.yaml` and `.svx/` resolve against the repo as usual. Exclude `.svx/` in `.git/info/exclude` to keep it out of `git status`.

## Commands

| Command                    | What it does                                                                                            |
| -------------------------- | ------------------------------------------------------------------------------------------------------- |
| `svx up [service...]`      | Start the stack or the named services plus dependencies. Safe to repeat. `--name`, `--no-wait`, `--session` |
| `svx down`                 | Stop the stack. Safe to repeat. `--all`, `--purge`                                                      |
| `svx status`               | Services, state, ports and links. `--json`                                                              |
| `svx ls`                   | Every stack on the machine. `--json`                                                                    |
| `svx restart [service...]` | Restart in place, keeping ports, in dependency order. `--all` restarts every started service            |
| `svx logs <service>`       | Print a log, or the window's scrollback when logs are off. `-f` needs `logs: true`. `--raw`, `-n`       |
| `svx env`                  | Print the stack's variables. `--format shell\|dotenv\|json`, `--service`                                |
| `svx exec -- <cmd>`        | Run a command with the stack's environment                                                              |
| `svx config`               | Print the rendered config                                                                               |
| `svx bar`                  | Run the menu bar. `--install` starts it now and at login, `--uninstall` removes that                    |
| `svx init`                 | Write a starter `svx.yaml`. `--stealth` ignores svx's files in `.git/info/exclude`, `svx.yaml` included |
| `svx doctor`               | Check the backend (tmux or hc), state, stale stacks and the menu bar                                    |
| `svx guide`                | Print the guide to writing `svx.yaml`                                                                   |

Commands act on the current checkout's stack: the one running from it, else the one most recently started from it, else a new one named from the checkout path. `--name` (or `SVX_STACK`) picks a stack by name, which is how one checkout runs two stacks; while two run, commands need it. `--project` with `--name` targets a stack without reading any config.

Exit codes: 0 success, 1 a service failed or timed out, 2 a config or usage error.

## Windows and sessions

`svx up` adds the stack's windows to your current session, in the background, so your current window keeps focus. Outside tmux and ktrlr it needs `--session <name>`, an existing session to add the windows to, since svx never creates sessions. Scripts and launchers that don't run in a pane use this. A running stack stays in the session it started in, whichever session a later command runs from. Other commands, such as `down`, `restart` and the menu bar, work from anywhere.

svx finds its windows by the `@svx_stack` and `@svx_service` window options, not by name, so your own windows are never touched.

Each window is named after its service. Set `settings.window_name` to change that: it renders once per service with the same template values as `run`, so `"shop.{{ .service.name }}"` gives windows such as `shop.api`. The name is only for display, so `.` and `:` are fine, and `#` shows as typed rather than as a tmux format. A name that renders empty, has control characters, or repeats another service's name is a config error. `svx config` shows each service's `window`. `svx restart` keeps a window's existing name. `svx down` closes only the stack's windows and never kills a session.

## ktrlr sessions

In a shell inside a ktrlr session (`KTRLR_SESSION` is set) and not in tmux, `svx up` runs each service in its own herdr-core terminal and labels it so ktrlr shows it as a tab in that session. The stack's session is recorded as `ktrlr:<session id>`, so `status`, `logs`, `restart`, `down` and the menu bar find its terminals from any shell. To start a stack in a ktrlr session from outside it, pass `--session ktrlr:<session id>`.

svx talks to the ktrlr core through `hc connect`, one call at a time, and sets `HC_SESSION=ktrlr` when it is unset so that commands run outside ktrlr reach the same core. Each terminal carries the labels `svx.stack` and `svx.service`, which svx uses to find it, `ktrlr.space` and `ktrlr.tab`, which place it as a tab, `ktrlr.session` and `ktrlr.terminal` (the service name), which list it under the session in `ktrl session show` and the sidebar, and `ktrlr.keep=0`, which asks ktrlr not to keep the terminal once its program ends. Terminals have no parent, so services outlive the shell that ran `svx up`. Because they carry `ktrlr.session`, ending the session (`ktrl session stop`, `recycle` or `delete`) ends its services too, and `ktrl session start` does not bring them back.

Where the backends differ:

- With `backend: auto`, a tmux pane wins over a ktrlr session, so tmux running in a ktrlr tab keeps using tmux. `backend: ktrlr` (or `SVX_BACKEND=ktrlr`) only starts stacks in ktrlr sessions, `backend: tmux` only in tmux. A stack always stays where it started.
- hc cannot pipe a terminal's output to a file, so `settings.logs` is turned off for a ktrlr stack with a warning. `svx logs` reads the terminal's history and `-f` is not available.
- hc cannot rerun a command in a terminal, so `svx restart` and a repeat `up` of a dead service replace its terminal, and the tab, with a new one.
- An exited service's terminal stays on record, with its exit code and history, until `svx down` removes it. ktrlr closes its tab when the program exits.
- While ktrlr is not running, or `hc` is not on `PATH`, svx cannot ask about a ktrlr stack. `svx list` shows it as `unknown` with the reason, and it keeps its slot, so other stacks still list and start.
- ktrlr v0.1.36 and older keep every terminal they show as a tab, and hc replaces a kept program that a signal ended with a shell. Later releases skip that for terminals labeled `ktrlr.keep=0`, which svx sets on each service terminal when it starts it. svx cannot tell which ktrlr adopted a terminal, so inside an hc terminal the `_run` shim still stays the service's parent, absorbs the stop signal and exits normally, as it does when `retries` is set.

## Menu bar

The menu bar is a native macOS status item, built the same way as the [Wails v3](https://github.com/wailsapp/wails) system tray: Cocoa through cgo, with no Dock icon.

```bash
svx bar             # run it in the foreground
svx bar --install   # run it now and at every login, as a launchd agent
svx bar --uninstall
```

The icon shows how many stacks are running. Each stack is a bold row with a health dot and a summary (`5 running`, `1 failed`); hover it for Restart All Services, Stop Stack and a restart for each service. Under it, each running service with a URL shows its port and opens on click. Hold ⌥ and the same rows read "Restart <service>". Failed services show in red and restart on click. Running services with nothing to open share one "also running" line, and finished oneshots and idle services stay out of the list. Restarts follow dependency order. The menu re-reads state every two seconds and whenever it opens.

To opt out, set `menubar.enabled: false` in the user config, or `settings.menubar: false` in a project to hide just that project. The login item copies your `PATH` at install time, since launchd starts agents without your shell profile; run `svx bar --install` again after moving tmux or svx.

## State

`$XDG_STATE_HOME/svx` (default `~/.local/state/svx`, override with `SVX_STATE_DIR`) holds:

- `stacks/<project>--<stack>.json` -- the public record other tools can read. Its shape is versioned.
- `stacks/<project>--<stack>.env.json` -- rendered commands and the environment snapshot, mode 0600.
- `lock` -- taken while allocating slots.
- `menubar.lock` and `menubar.log` -- the menu bar's single-instance lock and its log when run by launchd.

tmux, or the ktrlr core for a ktrlr stack, is the source of truth for what is running. A stack is running while its session holds at least one of its tagged windows. Records that the multiplexer contradicts are marked down whenever svx reads them.

## Layout

The code follows ports and adapters:

| Package                         | Role                                                                                                                           |
| ------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| `internal/domain`               | The model: definitions, identity and naming, the dependency graph, slot and port math, validation, template rendering. No I/O. |
| `internal/app`                  | Use cases (`Up`, `Down`, `Restart`, `Status`, ...) and the port interfaces they drive. Unit tested against fakes.              |
| `internal/adapters/yamlproject` | Finds, merges and maps `svx.yaml`                                                                                              |
| `internal/adapters/statefs`     | State directory, flock, atomic writes                                                                                          |
| `internal/adapters/tmux`        | The tmux binary                                                                                                                |
| `internal/adapters/ktrlr`       | herdr-core terminals in a ktrlr session, through `hc connect`                                                                  |
| `internal/adapters/muxroute`    | Sends each call to tmux or ktrlr by its session or window id, and picks the backend for a new stack                            |
| `internal/adapters/readiness`   | HTTP, TCP, command and output readiness probes                                                                                 |
| `internal/adapters/menubar`     | The macOS menu bar app and its launchd login item                                                                              |
| `internal/adapters/system`      | Signals, port probes, files, browser, secrets                                                                                  |
| `internal/commands`             | CLI wiring and output only                                                                                                     |

## Development

```bash
mise run test          # unit tests, including tmux behaviour tests on a private socket
mise run integration   # end-to-end tests against a built binary
mise run lint
```

Tests never touch your tmux server or state: they use `tmux -L svx-test-<random> -f /dev/null`, `SVX_TMUX_SOCKET`, `SVX_TMUX_CONFIG` and `SVX_STATE_DIR`.

The ktrlr adapter's tests against a real core are opt-in, because ktrlr makes a new space for any session id it does not know, so they have to use your own session and briefly add tabs to it. From a shell inside a ktrlr session:

```bash
SVX_KTRLR_INTEGRATION=1 go test -count=1 -run Integration ./internal/adapters/ktrlr/
```

## Differences from the spec

- YAML instead of TOML: `svx.yaml` and `svx.local.yaml`.
- The proxy and HTTPS milestone is not built. `url` and links always render as `http://127.0.0.1:<port>`.
- `svx up` adds windows to the current session, or the one `--session` names, instead of creating one session per stack. Windows are found by tag, and `down` closes windows rather than killing a session.
- The menu bar is a native Cocoa status item run by `svx bar` (a launchd agent once installed), not SwiftBar. It is a long-running process, which the spec listed as a later option.
- The menu bar is opt-out in the user config, and per project with `settings.menubar`.
- Windows are named after their service by default, and `settings.window_name` can rename them. The name is display only.
- The package layout follows ports and adapters rather than the spec's package table. The responsibilities match.
- `svx up --no-wait` still starts windows in dependency order, but does not wait for readiness between them.
- A oneshot that already exited 0 counts as done on a repeat `up` and is not rerun. Use `svx restart <name>` to rerun it.
- `svx restart` re-renders the config against the recorded slot, so config edits apply without moving ports.
- `svx logs` takes `-n` to limit output to the last lines.
- `settings.logs` defaults to false. `ready.output` reads the window's tmux history instead of the log file, so it works either way.
- The public record adds `dir`, `menubar`, `service_order` and per-service `oneshot` fields. `session` is the session `up` ran from: a tmux session name, or `ktrlr:<session id>`.
- The spec only knows tmux. svx can also run a stack's services as terminals in a ktrlr session, one tab per service; see [ktrlr sessions](#ktrlr-sessions). There, `settings.logs` is not available, a restart replaces a service's terminal instead of respawning it in place, service terminals carry the `ktrlr.keep=0` label so ktrlr does not keep them, and the `_run` shim does not `exec` the service's command, which covers ktrlr v0.1.36 and older that ignore the label.
- `svx doctor` checks `hc` instead of requiring tmux when it runs in a ktrlr session.
