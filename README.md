# jas-agent

> A tiny, fast coding-agent harness in Go. Inline chat, a JSONL audit trail,
> and CI-friendly `jas run`.

The project is jas-agent; the command it installs is `jas`.

**Status:** v1 — `jas` (chat), `jas run`, `jas config`, `jas auth`,
`jas profile`, `jas sessions`, `jas memory`, `jas dream`; `jas farm` and
`jas attach` are experimental. See [docs/design.md](docs/design.md).

## The pitch

jas is a single static Go binary for day-to-day coding with a receipt:

- **chat** — inline pair programming in the terminal (`jas`); same tools,
  approvals and event log as `jas run`. Scrollback stays in your terminal
  (Bubble Tea `Println`); no fullscreen TUI.
- **scenarios** — a checked-in `.jas/scenario.yaml` says what the repo is and
  which rules jas enforces: a `check` that `jas run` and the farm run, paths
  `write` and `edit` must not touch, a per-file `edit_check`, and named
  project commands (see the [manual](docs/manual.md#scenarios)). It runs
  commands, so it needs project trust. Project init and study→scenario
  (`jas spec`) are proposed.
- **profiles** — named bundles of skills, `AGENTS.md` and settings under
  `~/.jas/profiles/<name>/`; pick one with `--profile` or `JAS_PROFILE`, or
  switch live in the chat with `/profile`. A profile may `extends` a parent to
  inherit its instructions, skills and settings (see the [manual](docs/manual.md#profiles)).
- **dreams** — `jas dream` reads recent sessions and the profile's memory
  store and proposes a cleanup; you review it with `jas dream diff` and
  nothing changes until `jas dream apply` (see the [manual](docs/manual.md#dreams)).
- **visible** — every step is a versioned JSONL event (audit + resume)
- **CI-ready** — `jas run --json`, stable exit codes, secrets deny/redact
- **lean** — cache-friendly prompts, parallel reads, capped and elided tool
  output
- **farm** *(experimental)* — one too-big task split into worktree parts
  behind a supervisor-run `check`; refuses most splits. Not the lead story.

OpenAI-compatible endpoints (OpenRouter, vLLM, ollama); MCP client *(planned
v2)*. The model is the brain; jas is the nervous system.

jas and pi do different jobs: pi goes deep on interactive coding product
surface; jas keeps chat and project setup on a CI-grade harness (event log,
exit codes) and a narrow farm for big, checked splits. Use whichever fits
the job — see design §14 and [docs/use-cases.md](docs/use-cases.md).

## Install

With Go 1.27+:

```sh
go install github.com/jasonli0226/jas-agent/cmd/jas@latest
```

To build from a clone:

```sh
go install ./cmd/jas            # from the repo root; or: make build  ->  ./bin/jas
make chat                       # rebuild and open the chat on the current code
make chat ARGS=--continue       # same, resuming the last session (DIR=... picks the project)
```

The binary is static (`CGO_ENABLED=0`); its size depends on the target platform, Go
version and build flags. `make build` and release builds use `-ldflags="-s -w"`
to strip symbol and debug information; plain `go install ./cmd/jas` does not.
`jas --version` (and the chat banner) shows the release tag, `git describe`
for `make build`/`make install`, or the module version Go stamps for a plain
`go install`/`go build` (a pseudo-version with the commit); `go run` shows `dev`.

Release builds for Linux (amd64, arm64), macOS (amd64, arm64) and Windows
(amd64) are attached to each `v*` tag's GitHub release, with
`checksums.txt`. The `shell` tool runs `sh -c` on Linux and macOS and
`cmd /d /s /c` on Windows; on every platform the child's whole process tree
(process group, or a job object on Windows) is killed when the call ends.

## Quick start

Run `jas` with no arguments the first time for interactive onboarding
(provider, API key read without echo, default model); it then opens the chat.
Or configure by hand. Global settings live in `~/.jas/` (`JAS_HOME`
overrides); project prefs go in `<root>/.jas/config.json` and personal
overrides in `<root>/.jas/config.local.json`:

```sh
jas auth add openrouter                            # key -> ~/.jas/auth.json (0600), no echo
jas auth add openrouter --env OPENROUTER_API_KEY   # store a reference, not the key
jas config set base_url https://openrouter.ai/api/v1
jas config set model z-ai/glm-5.3
jas config list                                    # effective values + where each came from
```

Then:

```sh
jas                                                 # inline chat in this project
jas --continue                                      # resume this project's last session
jas run "add a header comment to main.go"           # one-shot task
jas run --approve=mutating "..."                    # confirm shell + file edits
jas run --model z-ai/glm-5.3 "..."                  # one-run override
jas run --json "..."                                # event stream on stdout as JSONL
jas run --trust-project "..."                       # load AGENTS.md without asking
jas run --max-tokens 200000 --timeout 30m "..."     # hard caps for CI (exit 7)
jas run --compact "..."                             # compact long runs like the chat
jas run --wrap-up --max-turns 40 "..."              # answer at the cap instead of stopping
jas sessions                                        # other jas sessions in this repo
```

Every command, flag, key, chat command, setting, exit code and event type
is listed in the **[manual](docs/manual.md)**.

## Chat

`jas` opens an inline chat. Replies stream into the terminal's own scrollback
(no full-screen mode), above the input box and a status line showing the profile,
model, approval level, context use and token counts.

- **Enter** sends; while a reply runs, Enter **steers** it (the text reaches
  the model at its next step) and **Ctrl+Q** queues a **follow-up** for when
  it ends. **Esc** stops the run.
- **`!cmd`** runs a shell command yourself; its output goes to the agent with
  your next message. **`!!cmd`** keeps the output to yourself. Both are saved
  to the session log as soon as they finish.
- **`/`** opens the command menu; `/help` lists every command and key.
- `/model` switches models, `/resume` or `jas --continue` reopens a session,
  `/compact` frees context, `/reload` picks up edited `AGENTS.md` and skills.
- Edits and writes show a diff in the approval prompt and under the tool row.

One-line `tip:` hints teach a command the first time it would help
(`hints=false` turns them off). All keys and commands:
[manual → Chat](docs/manual.md#chat).

## Configuration

Settings are prefs in layered JSON files (runtime policy will live in
`.jas/scenario.yaml` later). `auth.json` and `trust.json` stay global-only.

```
~/.jas/config.json                    # global defaults
~/.jas/profiles/<name>/config.json    # the active profile's settings
<project>/.jas/config.json            # shared team prefs (commit)
<project>/.jas/config.local.json      # personal override (gitignore)
```

Precedence: flag > `JAS_*` env var > local > project > profile > global >
built-in default. Every plain key `k` has a `JAS_<K>` env var (the `models.*` and
`providers.*` keys have none); `JAS_API_KEY` supplies the key
(use these in CI and containers, where there is no `~/.jas/`). `jas config list`
and chat `/settings` (picker or typed) show each effective value and its source.
Project and local files live in the repository, so they apply only once the
project is trusted (the same prompt as `AGENTS.md`), and endpoints (`base_url`,
`search_base_url`, `providers.<name>.base_url`) come only from the global file,
flags or env: a cloned repo cannot point your API key at another server.

```sh
jas config set model z-ai/glm-5.3                 # → ~/.jas/config.json (default)
jas config set --project approve shell             # → <root>/.jas/config.json
jas config set --local max_turns 80                # → <root>/.jas/config.local.json
jas config set --in-profile model z-ai/glm-5.3     # → ~/.jas/profiles/<active>/config.json
jas config set base_url https://openrouter.ai/api/v1
jas config set models.my-local.context_window 32768
jas config get model                               # effective value
jas config get --project approve                   # value stored in that layer
jas config unset --local max_turns
jas config list                                    # value + source of every key
```

In chat, bare `/settings` opens a filterable picker; typed
`/settings <key> <value>` writes to **local** by default (scope with
`--local` / `--project` / `--in-profile` / `--global`). `approve`, `model`,
`hints` and `farm_bell` apply to the current session; other keys take effect
on `/new`. Add `.jas/config.local.json` to `.gitignore` so personal overrides
stay local.

Every key, its default and its env var: [manual → Settings](docs/manual.md#settings).

The chat compacts its context: once the prompt passes the window minus
`compact_reserve_tokens` (default 16384; never below half the window), older
messages are replaced by a summary, keeping about `compact_keep_tokens` (default
20000) of recent messages verbatim; on small windows that amount is capped at
half of what the threshold leaves after the system prompt and tool schemas. `compact_model` picks the summary model
(default: the session's). `/compact [focus]` compacts on demand. `jas run`
does not compact unless given `--compact`.

API keys come from `auth.json` (literal, mode 0600), a `$ENV_NAME` reference
stored there, or `JAS_API_KEY`. `jas auth list` shows names and sources,
never values.

Which providers work, and how to set each up (OpenRouter, ollama, local
servers, OpenAI, Microsoft Foundry), is in [docs/providers.md](docs/providers.md).

A local model through ollama needs no key:

```sh
jas config set provider ollama
jas config set base_url http://localhost:11434/v1
jas config set model qwen2.5-coder
```

Project instructions: `AGENTS.md` (or `CLAUDE.md`) in the project root is
loaded into the system prompt after a one-time trust prompt (answers are
stored in `~/.jas/trust.json`; `--trust-project` skips the prompt). The
content is redacted and size-capped first.

## Skills

jas loads [Agent Skills](https://agentskills.io): a directory holding a
`SKILL.md` whose frontmatter has a `name` and a `description`. Skills from
pi, Claude Code and opencode work as they are. jas scans, in order (the first
skill of a name wins):

| Scope | Directories |
|---|---|
| project | `<root>/.agents/skills/`, `<root>/.claude/skills/` |
| user | `~/.jas/profiles/<name>/skills/` (the active profile), then each parent it `extends` up to the root, then the built-in skills under `<UserCacheDir>/jas/manual/` |

Only each skill's name, description and path go in the system prompt; the
model reads the full `SKILL.md` (and any `references/` or `scripts/`) with
the `read` tool when a task matches. `/skill:<name>` runs one directly.

- **Trust.** Project skills are project-authored instructions, like
  `AGENTS.md`, and share its trust prompt; until the project is trusted they
  are ignored. Only `SKILL.md` is hashed, so review a skill's `scripts/` and
  `references/` before trusting.
- **Writes.** `write` and `edit` stay confined to the project, except that
  they may add or change skills in the active profile's `skills/` folder,
  always after a prompt.
- **Built-in.** jas installs `jas` (its own manual) and `skill-creator`
  (writes, improves and tests a skill: ask "make a skill for our release
  steps"), refreshed from the binary at every start. A same-named profile or
  project skill shadows either.

Nesting, caps, symlinks and validation rules:
[manual → Project context and skills](docs/manual.md#project-context-and-skills).

## Web tools (opt-in)

`web_fetch` and `web_search` are off by default. Turn them on with
`web_tools=true` (layered settings / `JAS_WEB_TOOLS` / `/settings`). Chat and
`jas run` then offer both tools; farm parts do not.

```sh
jas config set --local web_tools true
jas config set --local search_base_url http://localhost:8080   # optional SearXNG
```

Without `search_base_url`, search uses DuckDuckGo lite (no API key). Fetched
pages are untrusted: when `web_tools` is on and `approve` is still the
built-in default, the session approve level rises to `shell` (an explicit
`never` is kept). Tool output still goes through redaction. `git_clone` is
not shipped yet.

## Approvals and exit codes

`--approve never|shell|mutating` (or `jas config set approve`) gates tool
calls: `never` (default) asks nothing, `shell` asks before every `shell`
call, `mutating` also before `write` and `edit`. In the chat, answering
`always` grants matching calls until jas quits. With no terminal, a gated
call exits 5. `jas run` exits 0 on a final answer and non-zero for usage
errors, a full context, the turn cap, budgets and interrupts.

Rules for always grants, every exit code and the `--json` event types:
[manual → Approvals](docs/manual.md#approvals),
[Exit codes](docs/manual.md#exit-codes), [Event log](docs/manual.md#event-log).

Each session writes a small status record to
`<repo>/.jas/sessions/<id>.json` (git-excluded), so `jas sessions` lists the
other jas sessions working in the same repo, including linked worktrees.
Every run that gets past setup appends a versioned JSONL event log at
`~/.jas/sessions/<id>/events.jsonl`.

## Shell safety: this is YOLO

**The `shell` tool is not sandboxed.** Path confinement and the deny floor
apply to the file tools only. `shell` gets an allowlisted environment
(`PATH`, `HOME`, `USER`, `LANG`, `TERM`, `TMPDIR`) but can still reach
anything your user can: `cat ~/.aws/credentials`, `curl`, `python -c`. jas
does not pretend to filter command lines. Use `--approve=shell` or
`--approve=mutating` to review calls, and for isolation run jas inside
bubblewrap or Docker.

bubblewrap (read-only root, writable project, network kept for the API):

```sh
bwrap --ro-bind / / --bind "$PWD" "$PWD" --dev /dev --proc /proc \
  --unshare-all --share-net jas run "..."
```

The root is still readable, including `~/.aws` and `~/.ssh`. To hide `$HOME`,
add `--tmpfs "$HOME"` before the `--bind` (if the project is under `$HOME`,
the later bind re-exposes it) and pass the key through `JAS_API_KEY`, since
`~/.jas` will be hidden. The jas binary must live outside `$HOME` (for
example `/usr/local/bin`; `go install` puts it in `~/go/bin`, which the tmpfs
hides) or be bound in with `--ro-bind ~/go/bin/jas /usr/local/bin/jas`:

```sh
JAS_API_KEY="$OPENROUTER_API_KEY" bwrap --ro-bind / / --tmpfs "$HOME" \
  --bind "$PWD" "$PWD" --dev /dev --proc /proc --unshare-all --share-net \
  jas run --model z-ai/glm-5.3 "..."
```

Docker: mount only the project, e.g.
`docker run --rm -v "$PWD":/work -w /work -e JAS_API_KEY <image-with-jas> jas run "..."`.

## Benchmarks

`make bench` measures cold start and runs three fixed tasks against a fixture
repo; `BENCH_AGENT=pi make bench` does the same for pi. Results, jas vs pi on
the same model, are in [docs/benchmarks.md](docs/benchmarks.md).
`make perf` runs the gated cold-start test (`JAS_PERF_TESTS=1`).

## Demo

![jas chat: ask for a multi-file refactor, watch it write code and tests, run !go test, then git diff --stat](docs/demo.gif)

To re-record it, install [vhs](https://github.com/charmbracelet/vhs) (it also
needs `ttyd` and `ffmpeg`), build `bin/jas`, and run `vhs demo.tape` from the
repo root. It makes real model calls on a throwaway copy of `bench/fixture`;
the key comes from `jas auth add openrouter` (or `OPENROUTER_API_KEY`).

## Farm (experimental)

```sh
jas farm plan "migrate logging to slog"    # draft a split plan; you approve it on a TTY
jas farm run plan.yaml [--json]             # run the parts in parallel worktrees (CI path)
jas farm "migrate logging to slog"          # plan → approve → run, one terminal
jas farm status [<farm-id>]                 # parts, tokens and the check verdict (offline)
jas farm clean [<farm-id>] [--branches]      # drop the farm's worktrees (and branches)
jas farm vars [--trust-project]             # each farm variable's value and source
jas attach [<farm-id> [<part>]]             # watch and control a running farm from another terminal
```

Farm splits one big task into parts that run in parallel worktrees, then
merges them behind a `check` gate (from a committed `.jas/scenario.yaml`,
`.jas/farm.yaml`, or detected). Each part must also pass `part_check`
(defaults to `check`; `part_check: ""` in `.jas/farm.yaml` turns it off) in
its own worktree before it counts as done; a failure goes back to the worker
for one fix round, where it may answer `BLOCKED: <reason>` if the check needs
other parts' work (the merged `check` then decides). Root lockfiles are
regenerated once after the merge instead of merged, so npm/yarn/pnpm/cargo/uv
workspaces need no setup. A clean merge whose `check` fails goes to the integrator.
Worktrees live in the repo under `.jas/worktrees/<farm-id>/part-<part>`
(git-excluded, hidden from your chat's file tools); set `worktree.dir` to an
absolute path to put them elsewhere. Without `--json`, the run prints a line per part event and
worker tool call, e.g. `[core] → shell go test ./core/...`. **Experimental.**
Not yet: `farm resume`,
`researcher`/`fuzz` roles, `--spec` planning, `farm init`.
Full design:
[docs/design/2026-11-02-farm-design.md](docs/design/2026-11-02-farm-design.md).

**In the chat:** the agent may suggest a farm for big, splittable work (its
`suggest_farm` tool asks `plan this farm? [yes/no/change]`) but never starts
one itself. `/farm "<task>"` plans one from the conversation and opens a
picker (approve, edit, replan, quit). Once approved, a live row per agent sits
under the input; **Ctrl+1–9** (or Alt+1–9) shows an agent's transcript live
and **Ctrl+0** comes back; `/farm pause|resume|drop|stop` control it. Agent
approvals open wherever you are, labelled `[part]`; failures and the final
merge/keep/discard wait for the main chat. A final merge is refused, keeping
the branches, while the main checkout has uncommitted changes or the target
branch has commits the check never ran on. The farm's summary is attached to
your next message, and a running farm survives `/new` and `/resume`. Details:
[manual → Farm in the chat](docs/manual.md#farm-in-the-chat).

## Design

Full design in [docs/design.md](docs/design.md); how jas compares with pi is
§14. Real-world use in
[docs/use-cases.md](docs/use-cases.md) — interactive pair programming, one-shot
`jas run`, project init and study→scenario (v2 / proposed), CI runs, farm,
and what jas deliberately isn't. Core bets:

1. Small core, pluggable everything — 6 interfaces total (§3)
2. Inline chat and `jas run` share one harness (tools, approvals, event log)
3. JSONL event log = checkpoint/resume + audit, no extra machinery

Design-review decisions: [#1](https://github.com/jasonli0226/jas-agent/issues/1)–[#13](https://github.com/jasonli0226/jas-agent/issues/13).

## License

MIT
