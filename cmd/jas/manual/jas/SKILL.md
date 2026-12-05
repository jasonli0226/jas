---
name: jas
description: Manual for jas, the coding-agent harness this session runs in. Use when the user asks about jas itself — CLI subcommands and flags, chat commands and keys, config keys, auth, approval levels, the deny floor, exit codes, skills, memory and dreams — or when a task needs jas configured (jas config set, jas auth add).
---

# jas manual

jas is a tiny, fast coding-agent harness in Go: an inline chat (replies
stream into the terminal's own scrollback, no full-screen mode) plus a
CI-friendly one-shot runner. This file is the stable surface. For exact
flags, keys, defaults, exit codes and event fields, read
`references/manual.md` next to this file (the full manual, also
`docs/manual.md` in a jas checkout).

## CLI

| command | what it does |
|---|---|
| `jas` | inline chat in the project root |
| `jas run "<task>"` | one-shot agent run (the CI path) |
| `jas --continue`, `jas --name <title>` | reopen, name a saved session |
| `jas sessions` | list this repo's sessions, across worktrees |
| `jas config get/set/unset/list`, `jas config init` | settings in `~/.jas/config.json` (`--in-profile`: the active profile's `config.json`) |
| `jas profile list/use/new/show` | profiles: skills, `AGENTS.md`, settings under `~/.jas/profiles/<name>/` |
| `jas auth add <provider>` | store a key in `~/.jas/auth.json` (0600) |
| `jas skill install\|remove\|list` | install the bundled `jas-run` skill (how another agent invokes `jas run`) into other agents' skill dirs |
| `jas memory [--path]` | memory report: mode, profile and project memory dirs, index size, note counts |
| `jas dream [list\|diff\|apply\|discard\|undo]` | propose a cleanup of the profile's memory from recent sessions; the live store changes only on `apply` (`undo` reverts) |

Shared flags: `--model <ref>` (`provider/model`; with OpenRouter as the
default, a provider named like a vendor such as `qwen` takes `qwen/…` refs and
jas warns, so write `openrouter/qwen/…` to stay on OpenRouter), `--provider`, `--base-url`,
`--approve <level>`, `--profile`, `--max-turns`, `--max-output-tokens`,
`--trust-project`; `jas run` adds `--json`, `--max-tokens`, `--timeout`,
`--compact`, `--wrap-up` and `--no-check`. `JAS_*` env vars override
stored config; `JAS_HOME` moves `~/.jas`.

## Chat

Keys: Enter sends (typing while a reply runs steers it), Ctrl+Q while a reply
runs queues a follow-up sent only after the run ends ok, Alt+Up pulls queued
messages back into the input (one-time `tip:` hints teach these; setting
`hints=false` hides them), Esc stops the run,
Ctrl-L clears the screen (keeps the session), Ctrl-C clears the input (on an
empty box it stops a running `!` command, else twice quits), `!cmd` runs a
shell command whose output goes to the agent with the next message (`!!cmd`
keeps it local; no approval, output redacted), Alt/Shift+Enter or Ctrl+J is a newline (native
Windows also probes Shift so Shift+Enter works when the terminal drops the
modifier), a paste over 10 lines or 1000 chars shows as one
`[paste #N +L lines]` marker (Backspace/Delete removes it whole; sent in
full), Up/Down recalls input, `/` opens the command menu (Tab completes).
While a reply runs, a dim spinner line above the input shows the run in
progress (`working…`, or `thinking…` while the model reasons).
A start banner (version, key hints, the active `[Profile]`, loaded context files and skills; a
context file the trust decision declined is marked `not loaded`; the active
profile's `AGENTS.md`, loaded before the project's, is listed first) shows
when the chat opens fresh, again on `/new`, and on `/resume` (which, like
`/new`, clears the screen and scrollback first); `--continue` does not
show it.

| command | what it does |
|---|---|
| `/help` | list commands and keys |
| `/model [name]` | switch model (bare form: picker; Ctrl+S also sets the default) |
| `/profile [name]` | switch profile (bare form: picker; Ctrl+S also sets the default profile); `/profile new <name>` creates a profile's directory (no switch) |
| `/new` | fresh conversation and clear the screen; reloads skills and context like `/reload` first (model, thinking, approval level and grants kept; reprints the start banner) |
| `/name [title]` | name this session, for `/resume` |
| `/resume` | continue a session here (grants and level reset) |
| `/compact [focus]` | summarize older messages to free context |
| `/reload` | reload `AGENTS.md` / `CLAUDE.md`, skills and project context into this session |
| `/memory` | memory mode, memory dirs, index size and note counts (same as `jas memory`) |
| `/check` | run the scenario `check` now; on failure, offer to send its output to the model |
| `/bg <prompt>`, `/bg ! <command>` | start a read-only background researcher on the prompt (its report goes to the agent), or run a shell command as a background task (no approval, like `!`) |
| `/tasks [n \| stop n]` | list background tasks, show task n's log tail or a researcher's report start, or stop it |
| `/session` | session file, tokens used, context use |
| `/thinking` | show or hide thinking |
| `/approve [level]` | `never` / `shell` / `mutating` |
| `/allowed` | list and remove always-grants |
| `/copy` | copy the last reply |
| `/settings [--global\|--in-profile\|--project\|--local] [unset] <key> [value]` | show, set or unset a setting (default local; `--in-profile`: the active profile's `config.json`) |
| `/skill:<name> [text]` | run a skill |
| `/quit` | save the session and quit |

## Config

Layers, highest first: flag > `JAS_<KEY>` env > local > project > profile >
global > default. Keys: `profile`, `provider`, `model`, `base_url`, `approve`,
`max_turns`, `max_tool_output`, `max_output_tokens`, `reasoning_effort`,
`prompt_cache` (`auto` | `on` | `off`: cache markers for Claude, or Gemini on OpenRouter), `elide_at`, `context_max_tokens`, `keep_tool_results`, `cached_token_weight`, `redact_skip_paths`,
`compact_reserve_tokens`, `compact_keep_tokens`, `compact_model`, `memory`,
`web_tools`, `search_base_url`, `hints`, `scenario_check`
(`off` | `turn`: the chat checks after a turn that changed files),
`auto_continue_tasks` (`ask` | `auto` | `never`: how a finished background
task's result reaches the agent while the chat is idle — parked `y/N`
prompt, automatic turn, or held for the next message), per-model
`models.<name>.context_window` and named endpoints
`providers.<name>.base_url`. Project (`<root>/.jas/config.json`) and local
(`config.local.json`) files apply only in a trusted project; endpoint keys
(`base_url`, `search_base_url`, `providers.<name>.base_url`) are global-only
and are never read from them.

Profiles: `--profile <name>` / `JAS_PROFILE` / the `profile` key pick
`~/.jas/profiles/<name>/` (default `default`). Its `config.json` sits between
global and project config (no endpoint keys, no `profile`), and its
`AGENTS.md` goes into the prompt before the project's. An unknown name from
the flag or env is a usage error; from config it warns and uses `default`.
`/resume` stays on the chat's active profile (the notice names the recorded
one when it differs); a profile may `extends` one parent through
`profile.yaml` (chain of at most 3; settings child-wins, skills child first;
see `jas profile show --resolved`).

## Approval and safety

- `--approve`: `never` (default) prompts nothing; `shell` prompts every shell
  call; `mutating` also prompts `write`/`edit`. A denied call returns
  `status: denied` to the model and the run continues. A gated call with no
  TTY exits 5.
- Deny floor, always on for file tools: `.env*`, `secrets/**`, `*.pem`,
  `id_rsa*`, `*.p12`, `.git-credentials`, `~/.aws/**`, `~/.ssh/**`,
  `~/.jas/**`. Openings: the active profile's `skills/` and `memory/`
  folders may be read, through symlinks too, and written with
  `write`/`edit` — always after a prompt, at every level. In the chat,
  `always` on a skill write covers that one skill folder until jas quits; a
  memory write is asked every time and refused where no one can be asked. A
  `skills/` or `memory/` linked into the jas home is ignored with a warning.
  `write`/`edit` may also write anywhere under any `~/.jas/profiles/<name>/`
  (active or not) — not just `AGENTS.md`, `profile.yaml`, `config.json`,
  `skills/**` or `memory/**` — each change behind the same prompt, so the
  agent can create and fill a profile; the floor still applies inside the
  profile directory and
  `auth.json`, `trust.json` and the sessions stay refused, as do reads of
  another profile's files and shell commands mentioning `~/.jas` paths.
  Create the directory with `jas profile new <name>` or `/profile new <name>`
  (chat) first, or let the gated `write` mkdir its way. Install a personal
  skill in `skills/`; a project-only skill goes in `.agents/skills/`.
- The `shell` tool is not sandboxed: confinement and the deny floor do not
  filter it. Secrets are redacted from tool output and logs. Review untrusted
  work with `--approve=shell`, or run jas under bubblewrap/Docker.

## Exit codes

| code | meaning |
|---|---|
| 0 | model gave a final answer |
| 1 | provider failure after retries, corrupt config/auth, internal error |
| 2 | usage error (bad flags, invalid value, missing model/key, a profile chain that does not resolve; `jas run`: a model the endpoint refused in the last 7 days or that OpenRouter does not list — see `~/.jas/provider-rejects.json`) |
| 3 | context full |
| 4 | turn cap (`max_turns`) hit, or stopped as stuck: the same failing call with the same error 5 times, or 6 denied calls in a row (`reason` starts `stuck:`) |
| 5 | approval required but no TTY to ask |
| 6 | a check run by jas failed (`jas run`'s scenario `check`, again after the fix round) |
| 7 | budget exceeded (`--max-tokens`/`--timeout`), after `budget_stop` |
| 8 | retired (was the removed farm planner's refusal); jas no longer exits 8 |
| 9 | final reply cut off at `max_output_tokens`; raise it |
| 130 | interrupted (Ctrl-C / SIGTERM) |

## Skills

A skill is a directory holding a `SKILL.md` whose frontmatter has a `name`
and `description`. Scanned, in order: project `<root>/.agents/skills` and
`<root>/.claude/skills` (behind the project trust prompt), then user: the
active profile's `~/.jas/profiles/<name>/skills`, then each parent it
`extends`, then jas's built-in skills under `<UserCacheDir>/jas/manual` (this
manual and `skill-creator`). `~/.agents/skills`, `~/.claude/skills` and `~/.config/jas/skills`
are no longer read.
Only name and description reach the system prompt; the model reads the full
`SKILL.md` when a task matches. On a name clash the first found wins.
`disable-model-invocation: true` hides a skill from the model (it stays
runnable as `/skill:<name>`). To write or fix a skill, use the built-in
`skill-creator` skill.

## Memory and dreams

Memory is a per-profile store of notes kept between sessions, under
`~/.jas/profiles/<name>/memory/`: `MEMORY.md` indexes the profile's notes,
and `projects/<key>/` holds notes for one project (`jas memory --path`
prints that dir; with `memory: off` the chat refuses writes there outright).
`jas memory` and `/memory` report the mode, dirs, index
size and note counts. `jas dream` proposes a cleaned-up store from recent
sessions; review with `jas dream diff`, then `apply` or `discard`. See the
Memory and Dreams sections of `references/manual.md` for note format,
settings and flags.
