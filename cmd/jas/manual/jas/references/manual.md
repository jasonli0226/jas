# jas manual

The complete reference: every command, flag, key, chat command, setting,
exit code and event type. The [README](../README.md) is the overview; this
page is where to look things up. Inside the chat, `/help` lists commands and
keys, and you can ask jas itself ("how do I queue a follow-up?") — it ships
this knowledge as its built-in `jas` skill.

A test (`cmd/jas/docs_manual_test.go`) fails when a flag, setting, chat
command, exit code or event type is missing here, so the page cannot drift
from the binary.

Contents: [Commands](#commands) · [Chat](#chat) · [Settings](#settings) ·
[Providers and models](#providers-and-models) ·
[Approvals](#approvals) · [Tools](#tools) ·
[Project context and skills](#project-context-and-skills) ·
[Profiles](#profiles) · [Memory](#memory) · [Dreams](#dreams) · [Exit codes](#exit-codes) · [Event log](#event-log) ·
[Removed](#removed) · [Files](#files)

## Commands

| command | does |
|---|---|
| `jas` | inline chat in this project (needs a terminal); first run onboards |
| `jas run "task"` | one-shot task, no terminal needed (CI, scripts) |
| `jas config set\|get\|unset\|list\|init` | settings |
| `jas profile list\|use\|new\|show` | named bundles of skills, instructions and settings |
| `jas auth add\|list\|rm\|rotate` | API keys |
| `jas skill install\|remove\|list` | install the bundled `jas-run` skill where other agents find it |
| `jas sessions [--prune]` | other jas sessions working in this repo |
| `jas memory [--path]` | memory dirs, index size and note counts; `--path` prints the project memory dir |
| `jas dream [flags]` | consolidate the profile's memory into a reviewed proposal ([Dreams](#dreams)) |
| `jas dream list\|diff\|apply\|discard\|undo` | review, apply, drop or revert a dream ([Dreams](#dreams)) |
| `jas --version` | print the version: the release tag; `git describe` for `make build`; the Go-stamped module version for a plain `go build`/`go install`; `dev` when there is none (e.g. `go run`) |

### Settings flags (chat, `jas run`)

Each overrides its setting's env var and stored config for one run.

| flag | setting |
|---|---|
| `--profile NAME` | `profile` |
| `--provider P` | `provider` |
| `--model M` | `model` (plain or `provider/model`) |
| `--base-url U` | `base_url` |
| `--approve L` | `approve`: `never` \| `shell` \| `mutating` |
| `--max-turns N` | `max_turns` |
| `--max-output-tokens N` | `max_output_tokens` |

There is deliberately no `--api-key` flag: argv leaks through shell history
and `ps`. Use `jas auth add` or `JAS_API_KEY`.

### `jas` (chat)

`jas [--continue] [--name T] [--trust-project] [settings flags]`

| flag | does |
|---|---|
| `--continue` | resume this project's newest session |
| `--name T` | title for the session (as `/name`) |
| `--trust-project` | load `AGENTS.md` / `CLAUDE.md`, project skills, `.jas/scenario.yaml` and project settings without asking |

### `jas run`

`jas run [flags] "task"`

| flag | does |
|---|---|
| `--json` | stream the event log as JSONL on stdout ([Event log](#event-log)) |
| `--name T` | title for the session |
| `--trust-project` | load project context without asking (no TTY: untrusted unless given) |
| `--max-tokens N` | stop with exit 7 before a request that would cross N total tokens (cached prompt tokens count at `cached_token_weight`) |
| `--timeout D` | stop with exit 7 after wall-clock duration D (e.g. `30m`) |
| `--compact` | summarize older history when the context fills, as the chat does |
| `--wrap-up` | at the turn cap (`max_turns`) or `--max-tokens`, send one last request with tools off asking for the final answer, instead of stopping without one; an answer exits 0. Tool calls in that reply are not run, and the run exits 4 or 7 at the cap as it would have. The token wrap-up starts early, when the room left after the next request would drop below one output cap (`max_output_tokens`, or 32000 when none is set), so the answer gets a full output cap; it needs room for 1000 output tokens, else exit 7 as usual. With `--timeout`, the run also sends the wrap-up once the time left drops below its time reserve (10% of `--timeout`, at least 30s), so the deadline cuts off the answer itself, not work the answer depends on; a wrap-up reply that overruns is still cut off, exiting 7 (reason `timeout`). A token wrap-up reply cut off at its output cap exits 7 (reason `tokens`), not 9 |
| `--no-check` | skip the end-of-run `check` from a trusted `.jas/scenario.yaml`. Without it, a run that changed files (a `write` or `edit`, or in a git repo a changed `git status`) runs `check` after the final answer; a failure goes back to the model for one fix round in the same session (within the turns, tokens and time left), with `jas: check failed: <cmd> (exit N); one fix round` on stderr, and a second failure exits 6 |

`jas run` prints diffs only on a terminal.

`jas run` has no background task tools (`task_shell` and the rest are chat only).

### `jas config`

```
jas config set   [--global|--in-profile|--project|--local] <key> <value>
jas config get   [--global|--in-profile|--project|--local] <key>
jas config unset [--global|--in-profile|--project|--local] <key>
jas config list
jas config init
```

`set` and `unset` write global by default. `get` without a scope prints the
effective value; with a scope, the value stored in that layer. `--in-profile`
writes `~/.jas/profiles/<active>/config.json`, where the active profile is the
one `JAS_PROFILE` or the `profile` key names; `JAS_PROFILE=ds jas config set
--in-profile model x` therefore targets the non-active profile `ds` (`config`
is a subcommand, so there is no `--profile` flag here). A profile file refuses
`provider`, `base_url`, `search_base_url`, `profile` and `providers.*`. `list` shows
every effective value and its source. Endpoint keys are global-only and
project/local settings need trust: [Settings](#settings). `init` asks for provider, base URL
(custom only) and model, and writes the global file. Keys:
[Settings](#settings).

### `jas profile`

```
jas profile list [--json]
jas profile use <name>
jas profile new <name> [--extends <parent>]
jas profile show [name] [--resolved]
```

`list` prints one line per profile, the active one marked `*`
(`* ds  4 skills`); a profile with a parent ends `(extends p)`, and one whose
`profile.yaml` does not parse `(bad profile.yaml)`. `--json` prints
`[{"name":"ds","active":true,"skills":4}]`, with `"extends":"p"` or
`"error":"<message>"` added when they apply. `list` never resolves a chain, so
one broken profile does not fail it. `use` sets `profile` in the global config
(an unknown name is a usage error).
`new` creates the empty `~/.jas/profiles/<name>/` (names: a-z, 0-9 and `-`,
at most 64 characters); with `--extends <parent>` it also writes a
`profile.yaml` of `extends: <parent>` (mode 0600), and the parent must exist
(`default` always does). `show` prints a profile's path, its `extends` and
`replace_agents` when `profile.yaml` sets them, the settings in its
`config.json`, whether it has an `AGENTS.md`, and its own skills; with no name
it shows the active one. `show --resolved` instead resolves the parent chain
(a chain that does not resolve is a usage error, exit 2) and prints the chain,
each merged setting (`models.<id>.context_window` included) and the profile it
comes from, the exact instructions
text the prompt gets, the effective skills with their profile, and the skills
a profile excludes. Details: [Profiles](#profiles).

### `jas auth`

```
jas auth add <provider> [--env NAME]   # store a key (read without echo), or a reference to $NAME
jas auth list                          # names and sources, never values
jas auth rm <provider>
jas auth rotate <provider>             # replace a stored key
```

| flag | does |
|---|---|
| `--env NAME` | store a reference to the env var `NAME` instead of the key |

Keys live in `~/.jas/auth.json` (mode 0600). With `JAS_NO_PLAINTEXT_KEYS=1`,
jas refuses to store a literal key; only `--env` references are accepted.

### `jas skill`

Installs, removes and reports the bundled `jas-run` skill: the invocation
contract that teaches another agent (Claude Code, pi, any Agent Skills
client) how to call `jas run` for a bounded job and read its exit code and
event log.

```
jas skill install [--user|--project] [--agent NAME[,NAME...]]
jas skill remove  [--user|--project] [--agent NAME[,NAME...]]
jas skill list
```

| flag | does |
|---|---|
| `--user` | target your home skill dirs (the default) |
| `--project` | target this project's skill dirs, at the repo root |
| `--agent NAME` | comma list narrowing the targets: `agents` (the `~/.agents/skills` / `.agents/skills` location, created on install) or `claude-code` (`~/.claude/skills` / `.claude/skills`, written only when `.claude` already exists, so jas never invents a Claude Code setup). Without the flag, an interactive `install` asks with a numbered list (Enter keeps both); a pipe or CI installs both without asking |

`install` writes `jas-run/SKILL.md` into each target, replacing a differing
copy and leaving an identical one untouched; `remove` deletes only the
`jas-run` directory (a target without it is a note, not an error); `list`
prints each target with `installed (current)`, `installed (stale)` or
`not installed`, comparing the copy with the embedded one. Both scopes may
be given; `--project` also writes `.claude/skills` only when `.claude`
exists at the root.

### `jas sessions`

Lists the live jas sessions in this repo, linked worktrees included: title,
branch, files touched, last heartbeat.

| flag | does |
|---|---|
| `--prune` | delete stale session records |

### `jas memory`

Prints the memory report for this project: mode, the profile and project
memory dirs, index size against the cap and note counts. When the memory dir
is ignored (see [Memory](#memory)) the report ends with
`profile memory ignored: <reason>`, and when a dream is waiting for review
with `dream <id> pending: jas dream diff` (see [Dreams](#dreams)). It reads the same settings a session
would, counting the project as trusted only when you already trusted it.

| flag | does |
|---|---|
| `--path` | print only the project memory dir (even with memory off) |

## Chat

The chat prints into your terminal's scrollback (no full-screen mode).
Under the input, a status line shows the active profile, model, approval level, context use,
token counts and the number of queued messages. While a reply runs, a dim
spinner line above the input reads `working…`, or `thinking…` while the model
reasons. Edits and writes show a diff in the approval prompt and under the
tool row.

### Keys

| key | does |
|---|---|
| Enter | send; while a reply runs, **steer** it: the text reaches the model at its next step |
| Ctrl+Q | while a reply runs, queue a **follow-up**: sent as the next message once the run ends ok (several go together); if the run stops early it comes back into the input. Idle, same as Enter |
| Alt+Up | pull every queued steer and follow-up back into the input to edit |
| Alt+Enter, Shift+Enter, Ctrl+J | newline |
| Esc | stop the run (queued text comes back into the input); also closes an expanded tool output or a menu |
| Up / Down | recall earlier input (from the first or last line of the input) |
| Ctrl+L | clear the screen and reprint the banner; the session and the terminal scrollback are kept |
| Ctrl+O | expand or collapse the latest tool output (Up/Down scroll it) |
| Ctrl+C | clear the input; on an empty input, stop a running `!` command; otherwise twice quits |
| `/` | open the command menu (Up/Down move, Tab or Enter complete, Esc hide) |

In a picker: type to filter, Up/Down move, Enter choose, Esc cancel. In the
`/model` picker, Ctrl+S also stores the choice as the default model for new
sessions (global config); in the `/profile` picker it stores the default
profile (`profile` in the global config) and switches to it.

On native Windows, Shift+Enter works even when the terminal collapses it to
Enter (jas probes the physical Shift key; not under WSL or SSH).

A paste of more than 10 lines or 1000 characters goes into the input as one
marker, `[paste #N +L lines]` (or `[paste #N C chars]`), so the cursor and the
rest of your message stay easy to edit. Backspace or Delete next to a marker
removes the whole paste. The marker turns back into the pasted text when you
send (also as a steer, follow-up, `/` command or prompt answer), and Up
recalls it as the marker. Smaller pastes go in as they are. The message shown
in the transcript is the full text the model gets.

### Commands

| command | does |
|---|---|
| `/help` | list commands and keys |
| `/new` | start a fresh conversation and clear the screen and the terminal scrollback (where the terminal supports it); model, thinking, approval level and always grants are kept. It first reloads `AGENTS.md` / `CLAUDE.md`, skills, project context and memory like `/reload` (same trust asks), so the new session and its banner list skills added since; if that reload fails, the session starts on the context already loaded |
| `/model [name]` | switch model; bare `/model` opens a picker. A model on another provider is refused: `/new` first |
| `/name [title]` | name the session (shown in `/resume` and the status line); bare `/name` shows it |
| `/resume` | continue a recent session in this project: clears the screen and the terminal scrollback like `/new`, then reprints the banner and the session's transcript; always grants and level reset |
| `/compact [focus]` | summarize older messages to free context; `focus` steers the summary |
| `/reload` | reload `AGENTS.md` / `CLAUDE.md`, skills and project context into this session (same trust rules) |
| `/profile [name]` | switch profile (skills, `AGENTS.md`, settings) in this session; bare `/profile` opens a picker marking the active one. Live settings (`approve`, `model`, `hints`, `scenario_check`) apply now; other changed keys take effect on `/new`. Switching to the active profile just reloads. A switch prints a new `[Profile]` row |
| `/profile new <name>` | create the named profile's directory under `~/.jas/profiles/<name>/` (0700) and print the path; no switch happens. Fill its `AGENTS.md` / `profile.yaml` / `config.json` / skills with the agent's `write` (each change prompts; see [Tools](#tools)). `jas profile new <name> [--extends <parent>]` is the CLI form |
| `/settings` | settings picker; closed-set keys get a value picker |
| `/settings <key> [value]` | show or set a setting (writes **local** unless `--global` / `--in-profile` / `--project` / `--local`; **global** in an untrusted project, where project and local writes are refused). `--in-profile` writes the chat's active profile's `config.json` (refused for `provider`, `base_url`, `search_base_url`, `profile` and `providers.*`). `approve`, `model`, `hints` and `scenario_check` apply to the current session; other keys take effect on `/new` |
| `/settings unset <key>` | remove a setting from local (or `--global` / `--in-profile` / `--project`; global by default in an untrusted project) |
| `/memory` | show the memory mode, the profile and project memory dirs, index size against the cap and note counts; says why when the dir is ignored. See [Memory](#memory) |
| `/check` | run the scenario `check` (`check:` in a trusted `.jas/scenario.yaml`) now and print a one-line verdict: `check passed: <cmd> (<time>)` or `check failed: <cmd> (exit N)`; a failure asks `send the output to the model? [y/N]`, and `y` sends the output tail as the next message, worded as `jas run`'s fix round (Ctrl-O shows the tail). Without a check it prints `no check: add check: to .jas/scenario.yaml`. Logs `check_ran` with `round` 1 |
| `/bg <prompt>` | start a background researcher on the prompt (`by: owner`): a read-only agent whose report goes to the agent when it ends. Chat only; works while a reply runs. See [Background tasks](#background-tasks) |
| `/bg ! <command>` | start a shell command as a background task (`by: owner`, no approval, no deny floor, like `!`). Bare `/bg` hints both forms; `/bg !!` is refused (a task's result always goes to the agent). Chat only; works while a reply runs. See [Background tasks](#background-tasks) |
| `/tasks [n \| stop n]` | list background tasks (one line each, as `task_status`, or `no background tasks`); `/tasks <n>` prints the tail of task n's log (redacted, capped like a `!` preview), or the first 40 lines of a researcher's report laid out like a reply (a longer one ends with a note naming its file, `tasks/<n>.md`); `/tasks stop <n>` stops it |
| `/session` | session file, tokens used, context use |
| `/thinking` | show or hide the model's thinking |
| `/approve [level]` | show or set the approval level: `never` \| `shell` \| `mutating` |
| `/allowed` | list and remove always grants |
| `/copy` | copy the last reply to the clipboard |
| `/skill:<name> [text]` | run a skill with optional text |
| `/quit` | save the session and quit |

`/new`, `/model`, `/name`, `/resume`, `/compact`, `/reload`, `/profile` and
`/check` wait until no reply is running; `/new`, `/resume`, `/reload`,
`/profile`, `/settings`, `/skill:<name>` and `/check` also wait
while a reload or profile switch is in progress, and `/new`, `/resume`,
`/reload` and `/profile` wait for a running check.

### Shell commands

Start a line with `!` to run it yourself in the project root, through the
platform shell (`sh -c`, or `cmd` on Windows) with your own environment:

| input | does |
|---|---|
| `!cmd` / `! cmd` | run `cmd` and show its output; the output goes to the agent in front of your **next** message (`` Ran `cmd` `` and the output in a code block) |
| `!!cmd` | run `cmd` and show its output; it never reaches the agent |

A `!` command never starts a reply, needs no approval and skips the deny
floor: you typed it. It runs even while a reply runs, one at a time; Ctrl+C
on an empty input stops it. Its output is redacted before it is shown or
sent; the agent's copy is capped at 32 KiB. Several `!` commands before one
message all go with it, in order (`(command output attached)` marks the
message).

Every finished `!` and `!!` command is written to the session log at once
(`shell_ran`, redacted), so quitting before your next message loses nothing.
`!!` entries are marked local and never reach the agent, `/resume` included.
`!` output the agent has not seen yet stays with its session: `/new` leaves it
behind, and `/resume` attaches it to that session's next message. `/new` and
`/resume` wait while a `!` command runs.

### Background tasks

`/bg ! <command>` and the agent's `task_shell` run a shell command in the
background in the project root (chat only; `jas run` has none). At most 4 run
at a time (a fifth is refused with an error line); a task times out after 30
minutes by default. Each task's output goes to
`~/.jas/sessions/<id>/tasks/<n>.log`; `/tasks` lists tasks and `/tasks <n>`
shows a log's tail, redacted. The transcript prints `▸ shell#1 started: <cmd>`
(`(you)` for yours) and, when it ends, `✓ done`, `✗ exit N`, `■ stopped` or
`✗ timed out`, plus `(task #1 result sent to the agent)` when the result
reaches the agent. The status line counts running tasks (`· 2 tasks`).

A shell command that pipes (`cmd1 | cmd2`) reports the last pipeline
command's exit status, so an earlier failure can be masked; when such a
command still exits 0, the result carries an advisory line suggesting
`set -o pipefail` (a plain text scan — a pipe inside quotes may hint too).

A finished task's result (state, exit code, output tail) goes to the agent
once: after the next tool results in the current turn, or else in front of
your next message. When it finishes while the chat is idle, the
`auto_continue_tasks` setting decides what happens first: `ask` (the
default) parks a `tasks #1 finished — send results to the agent? [y/N]`
prompt that opens once you pause typing with an empty input (`y` starts a
turn on the results, `n` or Esc keeps them held but re-arms the offer, any
other text is a plain message the results ride in front of);
`auto` starts that turn without asking, after the same pause; `never` holds
them silently. A plain message you send resolves a parked prompt: the
results ride it. Every result the agent receives is marked as untrusted
data, so a hostile shell output or researcher report cannot steer the
model on its own.

**Researchers.** `/bg <prompt>` and the agent's `task_research` start a
background researcher: an agent on the chat's provider and model, with
`read`, `ls`, `grep`, `shell` and (with `web_tools=true`) `web_fetch` and
`web_search` only, the chat's file confinement, deny floor and redaction,
and no `write`, `edit`, memory writes or task tools. It is told not to change
files, but its `shell` calls can, so they are gated at your approval level as
usual. It has its own budget of 200k tokens (cached prompt tokens count at
`cached_token_weight`, as for `jas run --max-tokens`) and `max_turns` turns; the request
that would cross either asks for its final answer with tools off (wrap-up).
Researchers count toward the 4 running tasks. Its events go to
`~/.jas/sessions/<id>/tasks/<n>.events.jsonl` (not to the transcript) and its
report to `tasks/<n>.md`; the report, redacted, is the result that goes to the
agent. The transcript prints `▸ research#2 started: <first line>` and the end
line as for shell tasks.

A researcher's approval prompt reads `[research#2] approve shell: …`. The main
agent's prompts always go first: a researcher's prompt opens only when no
reply runs, no other prompt is open, the input box is empty and no key was
pressed for 1.5 seconds (so it never takes the box while you type), and the
oldest waiting prompt opens first. While it waits, the task
shows `waiting` in `/tasks` and the status line (`· 2 tasks (1 waiting)`).
Answers work as for the main agent (`y`, `n`, `a`/`always`, with always
grants shared with it), except that free text denies the call and steers
**that researcher**, not the main agent. The one command it takes is
`/tasks stop <n>`; stopping that researcher withdraws its prompt.

Lifecycle: with tasks running, `/quit`, `/new`, `/resume`
and `/profile` ask before stopping them; Ctrl-C twice stops them and quits.
Closing the session stops them. A resume knows the session's earlier tasks:
`/resume` reprints their `▸ started` and end lines (a task that was running
when the chat closed shows as `■ stopped`), and `/tasks <n>` still reads
their logs, which live on in the session's `tasks/` folder.

### Hints

When a command would help, the chat shows a one-line `tip:` in place of the
status line until your next key press. Each tip shows at most once per chat;
`/settings hints false` turns them off at once (`jas config set hints false`
from the next start).

| when | tip |
|---|---|
| you press Enter while a reply runs | Ctrl+Q queues for after the run instead of steering |
| your message has a link and `web_tools` is off | `/settings web_tools true` |
| queued text comes back into the input | Enter sends it, Ctrl+C clears it |
| a run hits the turn cap | `/settings max_turns 100` |
| context passes 80% | `/compact` |
| the first approval prompt | what `y`, `a`/`always` and free text do |
| three tool calls denied in a row | type why instead of `n` |
| a shell/grep/ls output is cut on screen | Ctrl+O expands it |
| the model's context window is a guess | `/settings models.<id>.context_window <n>` |
| a fresh chat in a project with earlier sessions | `/resume` or `jas --continue` |

### Approval prompts

`approve <tool>: <call>? [y/N/always]`, or `[y/N]` when the call can't get
an [always grant](#always-grants) (a researcher's prompt starts with
`[research#N]`):

| answer | does |
|---|---|
| `y` | allow this call once |
| Enter or `n` | deny |
| `a` or `always` | offered as `[y/N/always]`: allow matching calls until jas quits ([always grants](#always-grants)). Typed at a `[y/N]` prompt, it allows this call once and says so |
| any other text | deny, and pass the text to the model as steering |
| a `/command` | not an answer: the prompt stays open (run the command after) |
| Esc | deny and stop the run |

## Settings

Precedence, highest first: flag > `JAS_<KEY>` env var > local > project >
profile > global > built-in default.

| layer | file |
|---|---|
| global | `~/.jas/config.json` |
| profile (active profile) | `~/.jas/profiles/<name>/config.json` |
| project (shared, commit it) | `<root>/.jas/config.json` |
| local (personal, gitignore it) | `<root>/.jas/config.local.json` |

Project and local files sit in the repository, so a clone can ship either.
They join the project trust prompt (with `AGENTS.md`, project skills and
`.jas/scenario.yaml`) and are ignored until the project is trusted: declined,
not asked yet, or no terminal without `--trust-project` (headless runs skip
them with `skipping untrusted .jas/config.json`). A trusted project's files
apply, including `approve`, `redact_skip_paths` and `provider`; a content
change asks again, except a change jas itself writes with `jas config set` or
`/settings` while the project's trust is remembered (`always`). `/reload` can
change the trust decision, but settings follow it only at the next start.

Endpoints are global-only: `base_url`, `search_base_url` and
`providers.<name>.base_url` are read only from `~/.jas/config.json`, flags and
env, never from a project or local file (warned and ignored even when
trusted), so a repository cannot send your API key or searches elsewhere.
`jas config set --project` / `--local` refuses them; `unset` still removes one.
`jas config get` / `list` show what a trusted session uses; `get --project`
or `--local` shows the file as written.

| key | default | values / notes |
|---|---|---|
| `profile` | `default` | active profile: `~/.jas/profiles/<name>/`; see [Profiles](#profiles) |
| `provider` | (custom) | `openrouter` \| `ollama` \| `custom`: the default provider |
| `model` | — | model id, plain or `provider/model` |
| `base_url` | provider preset | endpoint of the default provider |
| `approve` | `never` | `never` \| `shell` \| `mutating` |
| `max_turns` | 50 | model requests per user message before exit 4 |
| `max_tool_output` | 32768 | bytes of tool output kept per call. Shell output is normalized first: ANSI escapes are stripped, `\r`-overwritten progress lines collapse to their final state, and runs of identical lines collapse to one line plus `[repeated N more times]`; output with none of these patterns is unchanged |
| `elide_at` | 0.6 | fraction of the effective window (see `context_max_tokens`) at which old tool results are elided |
| `context_max_tokens` | 256000 | the window elision and compaction measure against when the model's own window is bigger, so a 1M-token model still elides (from about 154k) and compacts (from about 240k); `0` uses the model's window. Windows at or under the cap are unaffected, and the context-full stop (exit 3) always uses the model's window. Each elision pass changes the prompt from the first elided result on, which costs that part of the provider's prompt cache; under the cap a pass waits for 25% of it to accumulate, so this happens at most once per ~64k tokens of growth |
| `cached_token_weight` | 0.1 | share of a cached prompt token (as the provider reports `cached_tokens`) charged against `--max-tokens` and a background researcher's budget, above 0 and at most 1; 1 charges in full. Requests still reserve the full prompt first, so no cap is crossed |
| `keep_tool_results` | 6 | most recent tool results never elided |
| `redact_skip_paths` | — | comma-separated paths whose content is not redacted |
| `compact_reserve_tokens` | 16384 | compact when the prompt passes the effective window (see `context_max_tokens`) minus this (never below half of it) |
| `compact_keep_tokens` | 20000 | recent tokens kept verbatim when compacting |
| `compact_model` | session's model | model that writes the summary |
| `max_output_tokens` | 16000 | sent as `max_tokens` on every request; 0 omits it |
| `reasoning_effort` | _(unset)_ | caps a reasoning model's thinking: `off`, `low`, `medium`, or `high`; unset sends nothing and the model decides (e.g. glm burns tens of thousands of hidden thinking tokens per request unless capped). OpenRouter endpoints get `reasoning`/`effort`, others the standard `reasoning_effort` field; `off` is sent as `none`. A model may refuse a value with HTTP 400 (glm-5.3 on OpenRouter rejects `off`; use `low`): jas warns, sends that request again without an effort and leaves that value off for that model for the rest of the session and, from `~/.jas/provider-rejects.json`, for the next 7 days (other values are still sent) ([Provider refusals](#provider-refusals)); per-provider notes in `docs/providers.md` |
| `prompt_cache` | auto | sends `cache_control` markers (on the system prompt and the last two messages) so models that cache only on request reuse the prompt prefix: `auto` marks Claude models (`anthropic/` or `claude` in the id) on any endpoint and Gemini models on OpenRouter; `on` marks every model, `off` none. Other models' requests are unchanged; per-provider notes in `docs/providers.md` |
| `web_tools` | false | offer `web_fetch` + `web_search`; when on and `approve` is still the default, the level rises to `shell` |
| `search_base_url` | — | SearXNG root for `web_search`; otherwise DuckDuckGo lite |
| `hints` | true | one-time chat tips ([Hints](#hints)); `false` turns them off |
| `scenario_check` | off | `off` \| `turn`: in the chat, `turn` runs the scenario `check` after a turn that ended ok and changed files (the agent's own `write` or `edit`; your edits and `shell` calls do not count) and sends a failure to the model as the next message, once per turn of yours: a failure after that fix turn is only offered (`send the output to the model? [y/N]`), never sent again. Off by default: a full suite after every turn slows pair programming; `/check` runs it on demand. Applies from the next turn end. `jas run` checks either way |
| `auto_continue_tasks` | `ask` | `ask` \| `auto` \| `never`: what the chat does when a background task finishes while it is idle. `ask` parks a `tasks #n finished — send results to the agent? [y/N]` prompt that opens once you pause typing with an empty input; `y` starts a turn on the results, anything else holds them for your next message. `auto` sends them and starts the turn without asking, after the same pause. `never` holds them silently (current behavior): they ride your next message. Live: applies at once. The chat only — `jas run` has no background tasks, and an invalid value fails config validation for every command |
| `memory` | on | `on` \| `read` \| `off`: profile memory under `~/.jas/profiles/<name>/memory/` ([Memory](#memory)): the index goes in the system prompt, notes are readable, writes are asked every time; headless runs read only. `read` refuses writes; `off` removes it — and in the chat, where the home
lift could otherwise be approved into, `off` also refuses writes into the
profile's `memory/` outright. `JAS_MEMORY` is the base above profile and global; project and local values can only narrow it (project `off` hides project index from the prompt and makes the store read-only; its notes stay readable on request) and apply only once the project is trusted. Not live: takes effect on `/reload`, `/new`, `/resume`, a profile switch or the next session |
| `models.<name>.context_window` | catalog, else 128000 | context window for a model the catalog does not know |
| `providers.<name>.base_url` | — | a named provider, addressed as `<name>/<model>` |

Every key `k` in the table above also has the env var `JAS_<K>` (e.g.
`JAS_MODEL`); the `models.*` and `providers.*` keys have none. Other
environment variables:

| variable | does |
|---|---|
| `JAS_API_KEY` | API key for this run (CI, containers) |
| `JAS_HOME` | move `~/.jas` |
| `JAS_NO_PLAINTEXT_KEYS=1` | refuse to store literal keys in `auth.json` |

## Providers and models

A model ref is `model` or `provider/model`. The text before the first `/`
picks the provider when it names one (a preset — `openrouter`, `ollama` — or
a `providers.<name>` entry); otherwise the whole ref is a model id on the
default provider, so OpenRouter ids like `z-ai/glm-5.3` work as they are.
`openrouter/z-ai/glm-5.3` is the explicit form.

Avoid naming a provider after an OpenRouter vendor (`qwen`, `deepseek`, …):
with OpenRouter as the default, `qwen/qwen3-coder` would then go to
`providers.qwen`. jas warns on stderr when that happens.

The API key for a provider comes from its `auth.json` entry (literal key or
`$ENV` reference), else `JAS_API_KEY`. Setup per provider (OpenRouter,
ollama, vLLM and other local servers, OpenAI, Microsoft Foundry):
[providers.md](providers.md).

## Approvals

| level | prompts before |
|---|---|
| `never` (default) | nothing |
| `shell` | every `shell` call |
| `mutating` | every `shell`, `write` and `edit` call |

A denied call returns `status: denied` to the model and the run continues.
With no terminal, a gated call cannot be answered: jas logs
`approval: unavailable` and exits 5.

A `write` or `edit` into the active profile's `skills/` folder always
prompts, at every level and whatever other grants you hold: every later
session in every project loads those skills. In the chat, `always` on a call
into one skill folder (`skills/<name>/...`) allows later writes and edits in
that folder until jas quits, listed in `/allowed` as
`skill: ~/.jas/profiles/<profile>/skills/<name>`; a different skill still
prompts. The folder must be a skill: it holds `SKILL.md`, or the call writes
it. A folder without one, and any `SKILL.md` nested deeper (discovery would
load it as another skill), get no grant. A file directly in `skills/` and a parent profile's skills get no grant:
`always` there allows it once.
With no terminal it exits 5 like any gated call.

A `write` or `edit` into the profile's `memory/` folder prompts the same way,
at every level and whatever grants you hold. Unlike skills, a memory write
that cannot be asked (a headless run) is refused
before any prompt as a tool error, so memory never causes exit 5
([Memory](#memory)).

### Always grants

Grants last until jas quits: they survive `/new` but not `/resume` or
`--continue`, and are never saved. An `edit` or `write` grant covers the
whole tool, except writes into the profile's skills and memory. A skill grant
covers writes and edits in one folder of the active profile's own skills,
matched by its resolved path (so the same-named skill of another profile
after `/profile` still prompts). A shell grant covers commands with the same first two words
(`go test`, `git commit`), any arguments. No shell grant is offered for
commands with `;`, `&`, `|`, `$(`, a backtick, `>`, `<`, a newline or a
leading `VAR=`; one-word commands; programs given by path; a second word
that is a flag or path; shells, interpreters, wrappers (`env`, `sudo`,
`xargs`, `timeout`, …), `find` and `rm`. Must-ask calls (profile memory,
a parent profile's shared skills, a scenario project tool with
`approve: always`) get none either; a write into one of the active
profile's own skill folders gets a skill grant. Prompts for calls with no
grant show `[y/N]`; `always` typed there allows the call once.

**The `shell` tool is not sandboxed.** See
[Shell safety](../README.md#shell-safety-this-is-yolo) for bubblewrap and
Docker recipes.

## Tools

| tool | does | gated at |
|---|---|---|
| `read` | read a file (also skill directories, hidden skills included), each line prefixed with its number and a tab (`cat -n` style); `offset` and `limit` pick a line range. A repeat of a read of the same file and range whose output is unchanged, while that earlier result is still in the history (not compacted or elided), returns a one-line note (`unchanged since your read of <path> N turns ago (same range)`) instead; the next identical read returns the content | — |
| `ls` | list a directory | — |
| `grep` | search file contents (`path:line:text`, at most 200 matches); `context` N (at most 10) adds N lines around each match as `path-line-text`, with `--` between separate groups | — |
| `write` | create or overwrite a file (atomic) | `mutating` |
| `edit` | replace text in a file (atomic) | `mutating` |
| `shell` | run a command (`sh -c`; `cmd` on Windows), allowlisted env | `shell` |
| `web_fetch`, `web_search` | fetch a page / search the web (only with `web_tools=true`) | — |
| `project` | run a named command from the scenario's `tools` (only with scenario tools; see [Scenarios](#scenarios)) | `shell`; `approve: always` asks every time |
| `task_shell` | start a command in the background (chat only): it returns at once with the task id; at most 4 run at a time, each with its own log (`~/.jas/sessions/<id>/tasks/<n>.log`). A finished task's result (state, exit code, output tail) goes to the agent once: after the next tool results in the current turn, or else at the start of your next message. Closing the session stops tasks still running | `shell` (shares `shell`'s grants) |
| `task_status` | list background tasks, or show one (chat only) | — |
| `task_output` | read a background task's log so far (chat only) | — |
| `task_stop` | stop a running background task (chat only) | `mutating` |
| `task_research` | start a background researcher on a question (chat only): it returns at once with the task id; the researcher's report goes to the agent when it ends. Researchers count toward the 4 running tasks; see [Background tasks](#background-tasks) | — (the researcher's own `shell` calls are gated as usual) |

File tools are confined to the project and a deny floor (secrets, `~/.jas`,
session files); the openings in `~/.jas` are the active profile's `skills/`
and `memory/` folders, which `read`, `ls` and `grep` may open and `write` and
`edit` may change (always with a prompt, see [Approvals](#approvals); memory
has extra rules, see [Memory](#memory)). `write` and `edit` may also write
anywhere under `~/.jas/profiles/<name>/` of *any* profile — not just its
`AGENTS.md`, `profile.yaml`, `config.json`, `skills/**` and `memory/**` —
active or not, so the agent can create and fill a profile — again always
behind a prompt; the floor
still applies inside (`.env`, `secrets/`, keys stay refused), `auth.json`,
`trust.json` and the session files are never open, and reads of another
profile's files stay denied. To create the profile directory use
`/profile new <name>` (chat) or `jas profile new <name>` (CLI); shell
commands mentioning `~/.jas` paths are refused as before. That is how the
agent installs a personal skill; a project-only skill goes in
`.agents/skills/` as before. Read-only calls in a row run in parallel; each mutating call
waits for the ones before it. Output is redacted (keys, tokens) before the
model or the log sees it.

A policy refusal — a path outside the project, a path under the deny floor,
or a shell or project-tool command that matches a deny pattern — is logged
with `tool_result` status `denied` and reaches the model as
`denied by policy: <what>; this is not a syntax problem — do not retry with
another spelling or tool`. The system prompt says the same once. The shell
deny patterns are best-effort, not a security boundary: they catch the
common ways to print secrets, not every one.

### Loop stop

In the chat and `jas run`, each of your messages (each `jas run` prompt) is
watched for two loops that burn tokens without progress:

- **Repeats:** the same failing tool call with the same error. Errors are
  compared with digit runs ignored (timings, counts); the same call with a
  different error is progress, and successful results never count (polling
  a background task or re-checking status while waiting is fine). The same
  failure after an edit still repeats. The third repeat of a call gets a
  note; the fifth ends the message.
- **Denials:** denied calls in a row — policy refusals (see above) or a
  "no" at the approval prompt; any other result resets the run. The third
  gets a note; the sixth ends the message.

The note is appended to that tool-results message (event `loop_note`) and
asks the agent to change approach or stop and report. A stop always comes
after a note in an earlier request. With `--wrap-up`, the stop is one last
request with tools off asking for the final answer and what blocked it
(`wrap_up` reason `stuck`); either way the message ends with status
`turn_cap`, exit 4, and a reason starting `stuck:`, e.g.
`stuck: 6 denied calls in a row`. Counters start fresh with each message,
and a steering message typed while the agent works clears a pending stop.
`jas dream` and background researchers do not use it.

## Scenarios

`.jas/scenario.yaml` in the project root says what the repo is and which
rules jas enforces there. `AGENTS.md` instructs the model; the scenario is
enforced by jas. Commit it. Every key is optional:

```yaml
types: [web, server]            # web server cli library ml infra other
stacks: [typescript, postgres]  # free text, for the prompt
check: npm test                 # the verdict command
edit_check:                     # fast per-file check after a write or edit
  - {glob: "**/*.ts", run: "npx tsc --noEmit {file}"}
protect:                        # write and edit refuse these paths
  - prisma/migrations/**          # a directory needs dir/**
generated:                      # files a tool writes (lockfiles)
  - {path: package-lock.json, regenerate: npm install --package-lock-only}
tools:                          # named commands, run through the project tool
  build: {run: npm run build, description: build the app}
  migrate: {run: npx prisma migrate dev, approve: always, timeout: 30m}
```

`tools.<name>` takes `run`, `description`, `approve` (only `always`) and
`timeout` (default 10 minutes). Names match `[a-z0-9_-]+`. In `edit_check`,
`{file}` in `run` is the edited path, shell-quoted by jas (write `{file}`, not
`"{file}"`); each command stops after 30 seconds.
Globs and paths are relative to the repo root and read in clean form
(`./dist/**` is `dist/**`, `dist/` is `dist`). A glob matches files, not
directories: `dist` protects only a file named `dist`; write `dist/**` for
everything under it.

**Validation.** Unknown keys, an unknown type, an empty `run`, a bad glob, a
bad tool name, an empty or repeated `protect` glob or `generated` path, and
one outside the repo root (absolute or `..`) are errors that name the file and key. The chat prints a
notice and runs without the scenario. `jas run` exits 2, so a
headless run never drops rules the repo asked for.

**Trust.** The scenario runs commands, so it is part of the project trust
prompt ([Project context and skills](#project-context-and-skills)); the
prompt lists the commands it runs: `check`, `edit_check` runs, `generated`
`regenerate` commands (a refused write on a generated path names its command) and tool runs. Untrusted, it is ignored with a notice.
`session_started.scenario` in the [event log](event-log.md) says which
scenario a session used.

**Enforcement.**

- `protect` and `generated` paths: `write` and `edit` are refused with a tool
  error naming the rule (for a generated file, the `regenerate` command).
  Matching ignores case on macOS and Windows, as their filesystems do.
  Only those two tools are covered. `shell` and `project` can still change
  the files; they are governed by approvals, not by `protect`. Logs
  `protect_denied`.
- `edit_check`: after a `write` or `edit` lands, each matching command runs.
  If one fails, the file is restored (a new file is removed) and the output
  comes back as the tool error, so the model fixes its edit. These commands
  do not prompt. Logs `edit_check_ran`.
- `check`: `jas run` runs it after the final answer when the run changed
  files, sends a failure back for one fix round and exits 6 if it fails
  again (`--no-check` skips it). The chat has `/check` and the
  `scenario_check` setting. See [`jas run`](#jas-run) and
  [Chat commands](#commands).

**The `project` tool.** With `tools` set, the model gets one tool,
`project`, taking a tool name; the scenario's tool names and descriptions
are in its description. A call counts as `shell` for approvals and grants
(grant key `project <name>`; `/reload` or a profile switch drops the grant of a tool whose `run` changed or that is gone). `approve: always` asks every time at every
approval level and no grant covers it. In a run that cannot ask (`jas run` with no
terminal) such a tool is refused with a tool error the model sees,
not exit 5. Output is redacted like `shell`'s.

## Project context and skills

`AGENTS.md` (or `CLAUDE.md`) in the project root goes into the system
prompt after a one-time trust prompt (stored in `~/.jas/trust.json`; a
content change asks again). `--trust-project` skips the prompt. The same
prompt covers project skills (listed by name),
`.jas/scenario.yaml` (listed with the commands it runs, at most 5) and the
project and local settings files ([Settings](#settings)). An untrusted
scenario is ignored with `skipping untrusted .jas/scenario.yaml`; a trusted
one adds its one-line summary (repo types and stacks, protected paths,
check) to the system prompt after the project instructions, its protect
and generated paths to what `write` and `edit` refuse, its `edit_check`
commands after each matching write, and its named tools as the `project`
tool. `/reload` re-reads it. For a skill only
its `SKILL.md` is hashed; files under its `scripts/` or `references/` are
read on demand and can change without a new prompt. Trust an older jas recorded carries over when
the project has only `AGENTS.md` / `CLAUDE.md`; with project skills,
`.jas/scenario.yaml` or settings files it is asked once more.

User skills are read only from the active profile's `skills/` folder. A jas that
finds none there but some in `~/.agents/skills`, `~/.claude/skills` or
`<config dir>/jas/skills` prints a one-time notice naming them and the new
folder (remembered in `.skills-notice` in the profile directory).

Skills are [Agent Skills](https://agentskills.io) folders with a `SKILL.md`.
Scanned in this order; on a name clash the first wins:

| scope | directories |
|---|---|
| project (needs trust) | `<root>/.agents/skills/`, `<root>/.claude/skills/` |
| user | `~/.jas/profiles/<name>/skills/` (the active profile), then each parent it `extends` up to the root ([Profiles](#profiles)), then the built-in manual under `<UserCacheDir>/jas/manual/` (`~/.cache/jas/manual/` on Linux) |

Skills may sit in nested folders: a folder holding a `SKILL.md` is a skill and
is not searched further; hidden folders and `node_modules` are skipped, and
the search stops 5 levels down. On a name clash a warning names both; the
same folder reached twice (e.g. through a symlink) loads once, silently.
Validation is lenient: a bad name warns, a missing description or broken
frontmatter skips the skill.

Only names and descriptions go in the prompt (capped at 64 KB, project
skills kept before user skills); the model reads a full `SKILL.md` when a
task matches. Home paths in the prompt, here and in the memory index
headings, are written `~/…`: the file tools expand them, as they do `~\…` on
Windows, and the prompt tells the model to pass `~/` paths through as
written. Skills past the cap are not listed, with a warning naming them.
Project skills are looked for at the project root (the git top level) only.
`/skill:<name>` runs one directly; in the chat, a read of a `SKILL.md` shows
as a `◆ skill <name>` row. `disable-model-invocation: true` hides a skill
from the model (it stays runnable as `/skill:<name>`).

jas reinstalls its built-in skills under `<UserCacheDir>/jas/manual/` at
every start: `jas` (this manual) and `skill-creator` (how to write, improve
and test a skill: where it goes, the frontmatter rules above, and a
`jas run --json` trigger check). A same-named profile or project skill
overrides either.

A project skill symlinked outside the project is skipped; a user skill
symlinked outside the jas home loads with a warning, since read-only tools can
then open that directory.

## Profiles

A profile is a named bundle under `~/.jas/profiles/<name>/`: a `config.json`
(settings), an `AGENTS.md` (instructions) and a `skills/` folder. Use one per
context (work, data science, a client) and switch without touching the
project. The profile `default` always exists (created when missing; a
read-only jas home runs on an empty one). Manage them with
[`jas profile`](#jas-profile) and `jas config --in-profile`.

**Choosing.** `--profile` > `JAS_PROFILE` > `profile` in local config >
project config > global config > `default`. A project's `profile` counts only
once the project is trusted. An unknown name from the flag or env is a usage
error (exit 2) naming the profiles there are; from a config file it warns
(`profile "ds" (from …) not found; using default`) and runs on `default`;
when `default` extends a parent the warning names the chain, root first
(`using default (extends p → q)`).

**Settings.** The profile's `config.json` is one layer: flag > env > local >
project > **profile** > global > defaults ([Settings](#settings)). A profile
cannot set `provider`, `base_url`, `search_base_url`, `profile` or
`providers.*`; those keys are dropped with a warning, so endpoints stay in
`~/.jas/config.json` and a profile cannot choose itself.

**Instructions.** The profile's `AGENTS.md` needs no trust and goes into the
prompt before the project's file, so on a conflict the project's later text
wins; a missing file adds nothing.

**Skills.** User skills come only from the active profile's `skills/` plus
the built-in manual ([Project context and skills](#project-context-and-skills)).
The one-time notice about old skill folders is described there. Read-only
tools may open files under that `skills/` folder, and `write` and `edit` may
change them (after a prompt; a missing `skills/` is created), although the
rest of the jas home stays denied. The rest of the floor still applies inside
it: a skill's `.env` or `secrets/` stays denied, and so does a write through
a link out of `skills/`. The `shell` filter keeps the whole jas home denied. Symlinks work: a symlinked `$HOME`, `~/.jas` or profile
folder changes nothing, and `skills/` itself may link to a folder outside the
jas home (a dotfiles checkout; it loads with the outside-the-home warning). A
`skills/` that links to the jas home, its `profiles/` folder, another
profile's skills or a folder holding the jas home is ignored with a warning
(`profile skills … ignored: …`), so `auth.json`, `trust.json`, configs and
other profiles stay unreadable and unwritable. A link inside a skill that points into the
jas home stays denied.

**Inheritance.** A profile may extend one parent: `profile.yaml` in its folder
takes `extends: <parent>`, `replace_agents: true` and `exclude: [<skill>, …]`
(unknown keys are an error). The chain runs root first and holds at most 3
profiles. `extends: default` works without a `default/` folder. A missing
parent, a loop or a longer chain is an error (exit 2). The chain is read at
start, `/profile` and `/reload`; a chain that no longer resolves fails and the
chat keeps its current profile. Settings in the chain's `config.json` files are
read at start and on `/profile <name>` (even for the active profile), not on
`/reload` or `/new`. `jas profile new --extends`, `list` and
`show --resolved` are under [`jas profile`](#jas-profile).

- Instructions: each profile's `AGENTS.md` goes in, root first, then the
  project's. Each file is capped at 64 KB on its own, so a chain of three
  can carry up to 192 KB. `replace_agents: true` drops the parents'
  `AGENTS.md` text; it affects instructions only.
- Skills: project, then the profile, its parent, … the root, then the built-in
  manual; the first skill of a name wins. `exclude` is cumulative along the
  chain and hides a skill from the catalog only; it is not a security
  boundary and does not hide the skill's files. A `skills/` symlinked into another
  profile is still ignored; to share skills, use `extends`. A `write` or
  `edit` into a parent's skills is always asked, and the prompt names the
  owner (`in profile base's skills, shared with every profile that extends it`);
  `always` there allows it once and adds no skill grant.
- Settings: the child wins key by key; `models.<id>` merges per model id. A
  child cannot remove an inherited key; set the default explicitly.
  `jas config set|unset --in-profile` and `/settings --in-profile` act on the
  active profile's own file, as do scoped reads. When a parent also sets the
  key they add `(overrides profile base)` on set or
  `(now inherited from profile base)` on unset.
- Memory is never inherited; the `memory` mode setting is.
- `/reload` re-reads the chain's `AGENTS.md` and skills, not settings.
  `/new` does not re-read config files either. Settings changed on disk (a
  parent's `config.json`, or a new `extends` whose parent sets some) apply on
  `/profile <name>` or the next start. When `/reload` finds the chain's names
  changed, it says so with a notice.

**In the chat.** `/profile [name]` (bare: a picker marking the active one)
switches in place: the conversation is kept, the profile's `AGENTS.md` and
skills reload, live settings (`approve`, `model`, `hints`, `scenario_check`) apply
now and other changed keys wait for `/new`. The switch sticks for the chat
(not saved); Ctrl+S in the picker also stores it as the default. `/resume`
reopens a session on the chat's active profile, not the recorded one, and says
so (`session was on profile "ds"; continuing on "default"`) when they differ.
`/profile new <name>` creates a profile's directory without switching; fill
its files with the agent's `write`, which prompts (see [Tools](#tools)).

**Creating a profile.** `jas profile new <name> [--extends <parent>]` (or
`/profile new <name>` in the chat) creates `~/.jas/profiles/<name>/` (mode
0700) and, with `--extends`, a `profile.yaml` naming the parent. Then write
its `AGENTS.md` (instructions), `config.json` (settings) or `profile.yaml`
by hand — or ask the agent in the chat: `write` and `edit` reach those files
under any `~/.jas/profiles/<name>/`, each change behind an approval prompt
(`auth.json`, `trust.json` and the session files stay refused).

## Memory

Memory is a small store of notes the agent keeps for you between sessions:
corrections, working preferences, why a choice was made, where things live.
It is for what a later session cannot rediscover from the repo; project
state already in the tree is not memory. Nothing is stored in the repo.

**Layout.** One store per profile, under `~/.jas/profiles/<name>/memory/`:

```text
memory/
  MEMORY.md            index of the profile's notes
  <name>.md            notes that apply everywhere
  projects/<key>/
    MEMORY.md          index of this project's notes
    <name>.md          notes about this project only
```

`<key>` names the project root (the main checkout: worktrees of one
repository share a key). Every byte outside `A-Z a-z 0-9 . _` is
percent-encoded as `%XX` (uppercase hex), then `%2F` becomes `-`, so
`/home/me/app` is `-home-me-app`. A key over 200 bytes keeps its first 180
bytes, then `~` and the first 16 hex digits of the SHA-256 of the full path.
`jas memory --path` prints the project dir.

**Notes.** A note is a `.md` file directly in either dir, with frontmatter:

```markdown
---
name: prefers-table-tests
description: one line, up to 200 characters, saying when this note matters
type: feedback
---
Use table-driven tests; see [[test-layout]].
```

`name` is kebab-case and equals the file name without `.md`. `type` is
`user` (who you are), `feedback` (corrections and confirmed ways of working),
`project` (ongoing work, decisions) or `reference` (where things live).
Other frontmatter keys are allowed. `[[other-note]]` links to a note in the
same dir; the agent follows links on demand with `read`.

**Index.** Each `MEMORY.md` is a list, one line per note:
`- [Title](file.md) — one-line hook`. Both indexes go into the system prompt
at session start (profile first, then project), redacted, capped together at
200 lines or 25 KB, whichever comes first. The project's index always keeps at
least 50 lines or 6 KB, so a long profile index cannot push it out. A cut index ends with
`(memory index truncated at N lines; prune it)`. Notes are not injected: the
agent reads them with `read`, and the index tells it which ones exist. The
files are listed in the session's `context_files`.

**Setting.** `memory` is `on` (default), `read` or `off`.

| value | does |
|---|---|
| `on` | index in the prompt; the agent may read and, after you approve, write notes |
| `read` | index and notes readable; every write is refused |
| `off` | no memory section, no memory access |

Layering: `JAS_MEMORY` is the base, above the profile and global files. Project
and local values (`<root>/.jas/config.json`, `config.local.json`) can only
narrow it: `read` makes the session read-only, and `off` hides the project's
index from the prompt and makes the whole store read-only for that project.
The project's notes stay readable: the agent can still `read` them if you ask,
it just isn't told they exist. They never
turn a base `off` or `read` back on. Project settings apply only when the
project is trusted ([Settings](#settings)). The setting is not live: it
applies on `/reload`, `/new`, `/resume`, a profile switch and the next
session, not mid-turn. `--memory` is not a flag; use `jas config set memory …`
or `JAS_MEMORY`.

**Writes.** The agent changes memory with `write` and `edit`. In a chat it
offers a note in the turn you correct it, state a preference, confirm a
decision or say where something lives outside the repo, and drops it if you
decline. Every memory
write asks you, at every `approve` level and whatever grants you hold; `always`
allows that one write and adds no grant. Before the prompt, jas refuses (a tool
error the agent sees; the turn goes on) a write that:

- happens in a headless `jas run`, or with
  `memory` set to `read`: memory is read-only there and never exits 5
- is outside the two dirs' top level, or is not a `.md` file
- is a whole-file `write` over an existing `MEMORY.md` (use `edit` to add or
  remove a line)
- is a note with missing or invalid frontmatter (`name`, `description`,
  `type`)
- contains a secret (the same redaction as tool output)

There are no deletes: to retract a note the agent rewrites it or removes its
index line. Remove files yourself with your shell.

**Guards.** The profile `memory/` folder is lifted past the jas home floor
with the same guards as the profile `skills/` ([Profiles](#profiles)): symlinks
work, but a `memory/` that resolves to, inside or above the jas home,
`~/.jas`, or the profile's skills dir is ignored, so `auth.json` and configs stay
unreadable and unwritable. An ignored dir gives a warning at start and a
reason in `/memory` and `jas memory` (`profile memory … ignored: …`); the
session runs without memory, as it does when `memory/` is a file. A `MEMORY.md`
that links out of its dir is not loaded, with a warning. The `shell` filter
keeps the whole jas home denied.

**Commands.** `/memory` in the chat and `jas memory [--path]` show the mode, both
dirs, index size against the cap and note counts. When the profile has a
pending dream, the report ends with `dream <id> pending: jas dream diff`
(see [Dreams](#dreams)).

## Dreams

`jas dream` reads your recent sessions and the profile's memory store and
proposes a cleaned-up store: lint fixes, merged duplicates, corrections and
new notes, each cited to the session events behind it. It never changes the
live `memory/`; you review the proposal and apply it.

`jas dream [--since D] [--sessions N] [--max-tokens N] [--timeout D] [--json] [--profile NAME]`

| flag | default | does |
|---|---|---|
| `--since D` | the watermark | read sessions since D: a duration back from now (`36h`, `7d`), a date (`2026-11-01`, local midnight) or an RFC 3339 time |
| `--sessions N` | 50 | read at most the N most recently written sessions |
| `--max-tokens N` | 400000 | stop the model pass with exit 7 before a request that would cross N total tokens (cached prompt tokens count at `cached_token_weight`) |
| `--timeout D` | `20m` | stop the model pass with exit 7 after wall-clock duration D |
| `--json` | off | print nothing until the run ends, then one JSON object: `dream.json` plus `report` (its path) and `lint_open`; no apply question |
| `--profile NAME` | the active profile | dream for that profile's store |

**How it runs.** jas copies `memory/` into a temporary workspace (removed when
the run ends), lints it, and picks the window: event logs of this profile
(logs without a profile count as `default`) written after the watermark,
newest first, skipping other dreams' sessions. It writes a cited evidence
digest (capped at 200 KB, each quoted string trimmed to 2 KB) and runs one
model session, logged like any other with a `dream` object on
`session_started`. That session's tools are `read`, `ls` and `grep` over the
workspace (the copied store, the digest and copies of the window's logs),
`write` and `edit` inside the copied store only, `remove_note` and
`report_change`. There is no shell, no web, no approval prompt and no access
to the repo or the live store. Inside the copy every memory write rule holds
(top-level `.md` notes or `projects/<key>/`, valid frontmatter, no secrets)
except that `MEMORY.md` may be rewritten whole. jas then lints again,
checks every change against the model's `report_change` calls and every
citation against the logs, and writes the report.

**Memory setting.** `memory: off` in the global or profile config (or
`JAS_MEMORY=off`) makes `jas dream` fail with exit 1; `read` does not block
it. Project settings do not apply: a dream covers the whole profile store. A
`memory/` the store's guards ignore ([Memory](#memory)) gets no dream.

**Output.** The run prints a summary (notes changed, added and removed, lint
fixed and open, promotion candidates, the report's warnings and its path).
On a terminal it then asks `apply? [y/N/d=diff]`: `d` prints the diff and
asks again, `y` shows the diff stat and applies (asking once more when the
report has warnings). Off a terminal it stops after writing the proposal.

**Reviewing a dream.** Subcommands work on the active profile (or
`--profile NAME`) and take an optional `<id>`; an invalid id is a usage
error (exit 2).

| command | does |
|---|---|
| `jas dream list [--json]` | one row per dream: id, state, counts. `--json` prints an array of `dream.json` objects, each with `stale` |
| `jas dream diff [id]` | a `pending` dream: a warning first if memory changed since it started, then the diff live to proposed, then the report. An `applied` dream: the diff of the store it replaced (`before/`) to the live store. Any other state: exit 1 |
| `jas dream apply [id] [--yes]` | shows the diff stat and the warnings (unexplained changes, a large removal, unsupported changes with their reasons), asks `apply? [y/N]`, swaps the proposal in and logs `dream_applied`. `--yes` skips the question; off a terminal it is required (exit 2 without it) |
| `jas dream discard [id]` | drops a pending proposal, keeps its report, moves the watermark and logs `dream_discarded` |
| `jas dream undo [id]` | puts back the store an applied dream replaced and logs `dream_undone`; exit 1 when that store was pruned or the live store changed since the apply |

Default ids: `diff`, `apply` and `discard` use the newest `pending` dream;
`undo` uses the newest `applied` one. With none, the command exits 1 with
"no pending dream" (or "no applied dream"). Stale is decided at apply time
and shown in `list`: `list` shows a pending dream whose live store differs from the one it
started from as `pending (stale)` without saving anything, `diff` prints a
warning line first, and `apply` then refuses (exit 1) and records the dream
as `stale`. The subcommands call no model, so they need no API key and work
with `memory: off`; only the run needs both.
The events go to the dream's own session log.

**Exit codes.** `0` proposal written (or the subcommand done); `1` failure (including memory off);
`2` usage (including `apply` off a terminal without `--yes`); `130` interrupted, and no proposal is written (Ctrl+C at the
apply question also exits 130 and leaves the dream pending). When the model
pass is stopped early, the proposal it has so far is still written and
marked `partial`, and the exit code says why: `7` the `--max-tokens` or
`--timeout` cap, `4` the turn cap (`max_turns`), `3` the context is full.

**Storage.** Dreams live beside the store, never inside it:

```text
~/.jas/profiles/<name>/dreams/
  state.json        watermark: end time of the last applied or discarded dream
  <id>/
    dream.json      id, profile, state, started_at, ended_at, session_id,
                    window (since, until, sessions), base and proposed
                    (path -> sha256), counts, partial, and the
                    warnings apply shows (unexplained paths, unsupported
                    changes, large removal)
    report.md       the report you read
    evidence.md     the evidence digest the model saw
    proposed/       the full proposed store
    before/         after apply: the store it replaced (for undo)
```

An id is `<UTC timestamp>-<4 hex>`. A dream's state is `pending`,
`applied`, `discarded`, `stale` or `undone`. Each run keeps the newest 10
dreams that are not pending and deletes older ones. Nothing is written under
`dreams/` until the model pass ends, so a failed or interrupted run leaves
no `<id>/`.

**Watermark.** With no `--since`, the window starts at the watermark, or 30
days ago when there is none. Applying or discarding a dream moves the
watermark to that dream's `ended_at`; undo does not move it back, so a
discarded or undone window is not re-dreamed; use `--since` to revisit it.
`--since` and `--sessions` change only which logs this dream reads.

## Exit codes

| code | meaning |
|---|---|
| 0 | the model gave a final answer |
| 1 | provider failure after retries, unreadable config/auth/trust file, or internal error |
| 2 | usage error: bad flags, invalid setting, missing model or key, a profile chain that does not resolve (missing parent, loop, more than 3), an invalid `.jas/scenario.yaml` (`jas run`; the chat shows a notice and runs without it), a model id the endpoint refused in the last 7 days or that OpenRouter does not list (`jas run`, before the session opens; [Provider refusals](#provider-refusals)) |
| 3 | context full (`jas dream` still writes its partial proposal) |
| 4 | turn cap (`max_turns`) hit (`jas dream` still writes its partial proposal), or stopped as stuck by the [loop stop](#loop-stop) (`reason` starts `stuck:`) |
| 5 | approval needed but no terminal to ask |
| 6 | a check run by jas failed: `jas run`'s scenario `check` failed again after the fix round |
| 7 | budget exceeded: `--max-tokens` / `--timeout` (`reason`: `tokens` or `timeout`; token caps count cached prompt tokens at `cached_token_weight`); `jas dream` still writes its partial proposal |
| 8 | retired: the removed farm planner's refusal ([Removed](#removed)); jas no longer exits 8 |
| 9 | the final reply was cut off at `max_output_tokens` (finish reason `length`); the cut-off text is still printed. Raise `max_output_tokens` (`jas dream` still writes its partial proposal) |
| 130 | interrupted (Ctrl+C / SIGTERM) |

Tool errors are results the model sees; they never set the exit code.

### Provider refusals

When an endpoint refuses a model id (`… is not a valid model ID`,
`model_not_found`) or a `reasoning_effort` value with HTTP 400, jas records
the refusal, with the provider's message, in `~/.jas/provider-rejects.json`,
keyed by base URL, model (and effort). Entries expire after 7 days; delete one
to retry sooner.

- A refused model id fails that run with exit 1, with a warning naming the
  rejects file. The next `jas run` with the
  same model on the same endpoint exits 2 before it opens a session, naming
  the remembered reason.
- A refused effort does not fail the run: jas warns and sends the request
  again once without an effort, then leaves that value off for that model
  for the rest of the process (other values are still sent). Later runs
  and chat sessions on that endpoint drop the same value up front (`jas run`
  warns).
- On OpenRouter, `jas run` also checks the model id before the session
  opens: an id in the built-in catalog passes; any other is looked up in
  OpenRouter's model list (`GET /models`, cached for 24 hours in
  `~/.jas/cache/openrouter-models.json`). An id not on the list exits 2. When
  the list cannot be fetched, jas warns and runs.

## Event log

Every session appends a versioned JSONL log at
`~/.jas/sessions/<id>/events.jsonl`; `jas run --json` streams the same
events to stdout. Each line has `v`, `id`, `parent_id`, `seq`, `ts` and
`type`. Adding a type or field is backward compatible; renaming or removing
one bumps `v`.

| type | payload |
|---|---|
| `session_started` | profile, model, provider, base_url, approve, root, context files (the profile `AGENTS.md` first when present; memory indexes included), skills, context window; optional title, memory, dream (`id`, `window_sessions`: the session `jas dream` runs), scenario (`path`, `hash`, `types`, `stacks`: a trusted `.jas/scenario.yaml`), `profile_hash`, `profile_chain` |
| `session_resumed` | as `session_started`, on each reopen (with `profile_hash`, `profile_chain`) |
| `user_message` | content; `steer: true` for steering text |
| `turn_started` | — |
| `assistant_message` | text, content, final, finish_reason |
| `usage` | prompt_tokens, completion_tokens, cached_tokens |
| `tool_started` | tool, call_id, args, mutating |
| `approval` | call_id, tool, decision (`granted` \| `denied` \| `unavailable`); only when someone was asked, not for calls the approve level or a standing grant lets through |
| `tool_result` | call_id, tool, status (`ok` \| `error` \| `denied` \| `cancelled` \| `interrupted` \| `not_run`), output; optional diff, unchanged (a repeated `read` answered with a note) |
| `loop_note` | kind (`repeat` \| `denied`), count, text: the note added to a tool-results message when the agent makes the same failing call with the same error 3 times, or gets 3 denials in a row; see [Loop stop](#loop-stop) |
| `elided` | count, tokens_before, tokens_after |
| `turn_ended` | status, exit_code, reason, turns, prompt_tokens, completion_tokens, prompt_tokens_last |
| `model_changed` | model, provider, base_url |
| `session_titled` | title |
| `compaction` | summary, first_kept_id, tokens_before, tokens_after, usage |
| `context_reloaded` | bytes, plus the reloaded context files and skills (`/reload`); `profile_hash`, `profile_chain`; scenario as on `session_started` |
| `profile_changed` | from, to, the reloaded context files and skills, settings deferred to `/new` (a profile switch in the chat); `profile_hash`, `profile_chain` |
| `dream_proposed` | `jas dream` wrote a proposal: dream_id, counts, partial, report |
| `dream_applied` | `jas dream apply` changed memory: dream_id, counts |
| `dream_discarded` | `jas dream discard` dropped a proposal: dream_id |
| `dream_undone` | `jas dream undo` restored memory: dream_id |
| `injected` | text added to a tool-results message: finished background task results in the chat (tasks: their ids); older builds' farm wrote it too |
| `shell_ran` | your `!` / `!!` command finished: command, output, exit code, error, cancelled, truncated, local (`!!`) |
| `task_started` | a background task began (chat only, never in `jas run`): task_id, kind (`shell` \| `research`), label (the command or the prompt's first line, redacted), by (`agent` \| `owner`), log (log or report file path) |
| `task_finished` | a background task ended (chat only, never in `jas run`): task_id, kind (`shell` \| `research`), state (`done` \| `failed` \| `stopped` \| `timed_out`), exit_code (always present, `null` when the task ended without one), stop_reason (`stopped-by-user` \| `timeout` \| `session-ended`, only when there is no exit code), outcome (`done` \| `failed` \| `unconfirmed` — whether the task reached a confirmed result), duration_ms, reason (why a researcher failed, e.g. `tokens`), in_tokens and out_tokens (a researcher's token use), result (the text handed to the agent) |
| `task_delivered` | a finished task's result reached the agent (chat only, never in `jas run`): task_id, via (`inject` \| `message`) |
| `budget_stop` | reason (`tokens` \| `timeout`); for tokens: pool, limit, used (cached prompt tokens at `cached_token_weight`; raw counts are on `usage`), want |
| `wrap_up` | reason (`timeout` \| `turn_cap` \| `tokens` \| `stuck`), max_tokens: `--wrap-up` asked for the final answer at the turn cap, before the token cap leaves less than one output cap, once `--timeout` leaves less than its time reserve, or when the loop stop ends the message (exit 4); a cut-off `tokens` reply ends at the token cap (exit 7) |
| `check_ran` | cmd, dir, exit_code, duration_ms, timed_out, output tail; round (1, or 2 after the fix round) on `jas run`'s scenario check and 1 on the chat's (`/check`, `scenario_check: turn`) |
| `protect_denied` | call_id, tool, path, rule (a write or edit refused on a scenario-protected path, before the gate) |
| `edit_check_ran` | path, cmd, exit_code, duration_ms, rolled_back, output tail (a scenario edit_check after a write or edit; a failure rolls the file back) |
| `session_ended` | status, exit_code, turns, prompt_tokens, completion_tokens; reason on non-zero exits |

Field-level detail, reader rules and the resume rules: [event-log.md](event-log.md).

## Removed

The farm (`jas farm`, the chat's `/farm`, the `suggest_farm` tool) and
`jas attach` were removed (#290): jas is the chat and `jas run`. Exit code 8
(planner refused) is retired; 6 and 7 keep their `jas run` meanings.

- `farm_bell` in a config file is ignored; `jas config unset farm_bell`
  removes it.
- `.jas/farm.yaml` and `~/.jas/farm.yaml` are ignored and no longer part of
  the project trust prompt. A project trusted while it had a
  `.jas/farm.yaml` is asked once more; a headless `jas run` skips its
  context until then, so CI there needs `--trust-project` (or one trusted
  run from a terminal).
- Leftover farm worktrees under `.jas/worktrees/` stay hidden from the file
  tools. They are plain git worktrees: remove them with `git worktree remove <path>`, or delete the folder and run
  `git worktree prune`. `~/.jas/farms/` and `~/.jas/run/` can be deleted.

## Files

| path | holds |
|---|---|
| `~/.jas/config.json` | global settings |
| `~/.jas/auth.json` | API keys (0600) |
| `~/.jas/trust.json` | project trust decisions |
| `~/.jas/sessions/<id>/events.jsonl` | session event logs |
| `~/.jas/provider-rejects.json` | model ids and reasoning efforts endpoints refused, kept 7 days ([Provider refusals](#provider-refusals)) |
| `~/.jas/cache/openrouter-models.json` | OpenRouter's model list, refreshed after 24 hours |
| `~/.jas/sessions/<id>/tasks/<n>.log` | a background task's output, bounded at 10 MB (the tail is kept) |
| `~/.jas/sessions/<id>/tasks/<n>.events.jsonl` | a background researcher's own event log (same format as the session's) |
| `~/.jas/sessions/<id>/tasks/<n>.md` | a background researcher's report (redacted) |
| `<root>/.jas/config.json`, `config.local.json` | project / local settings |
| `<root>/.jas/sessions/<id>.json` | live session records (`jas sessions`) |
| `~/.jas/profiles/<name>/config.json` | a profile's settings (between global and project) |
| `~/.jas/profiles/<name>/AGENTS.md` | a profile's instructions |
| `~/.jas/profiles/<name>/profile.yaml` | a profile's `extends`, `replace_agents` and `exclude` ([Profiles](#profiles)) |
| `~/.jas/profiles/<name>/skills/` | the active profile's skills |
| `~/.jas/profiles/<name>/memory/` | the profile's memory: `MEMORY.md`, notes, `projects/<key>/` ([Memory](#memory)) |
| `~/.jas/profiles/<name>/dreams/` | `jas dream` proposals, reports and the watermark ([Dreams](#dreams)) |
| `<UserCacheDir>/jas/manual/` | the built-in `jas` (this manual) and `skill-creator` skills, reinstalled at every start |
