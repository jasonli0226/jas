---
name: jas-run
description: Invoke `jas run`, a one-shot coding-agent harness command, to delegate a bounded coding job from your own agent session. Use when you are an agent (Claude Code, pi, another jas, or any harness) that wants a self-contained task implemented, tested and reported by a separate agent with a stable exit code and a JSONL event log, instead of doing the work yourself or pairing interactively.
metadata:
  author: jas-agent
  version: "dev"
---

# Invoking `jas run` from another agent

You are the parent; `jas run` is the worker. Give it one bounded job,
read the exit code and the log, and keep going.

## When to invoke

Delegate to `jas run` when:

- the job is **bounded and verifiable**: "apply this fix and make
  `go test ./...` pass", "review this diff", "add flag X to command Y";
- you want a **machine-readable result**: a stable exit code and a
  JSONL event log, not prose you have to parse;
- you want the work done by a **separate agent** with its own tools,
  budget and approval ladder, so its mistakes stay contained.

Do it yourself instead when the job needs your own context, is a
conversation, or is too small to be worth a process.

## How to invoke

```
jas run --json --trust-project --wrap-up --timeout 30m "fix the flaky test in tools/shell_test.go and make go test ./tools pass"
```

- The task is the single positional argument: state the goal, the
  files, and the command that proves it done.
- `--json` streams the event log as JSONL on stdout (same events jas
  writes to `~/.jas/sessions/<id>/events.jsonl`).
- `--trust-project` loads the project's own context (`AGENTS.md`,
  project skills, project rules) without an interactive trust prompt.
  Without a terminal an untrusted project loads bare.
- `--approve <level>` sets what prompts before running (`never`
  default, `shell`, `mutating`). In a headless run a prompt cannot be
  answered, so prefer `never` and rely on the deny floor, or expect
  exit 5.
- Budgets: `--max-turns N`, `--max-tokens N`, `--timeout D` (e.g.
  `30m`). Hitting a budget stops the run with exit 7 (or 4 at the turn
  cap).
- `--wrap-up` asks for a final answer when a cap approaches — including
  holding back a time reserve before `--timeout` expires — instead of
  stopping mid-work; `--compact` summarizes old history when the context
  fills; `--no-check` skips the end-of-run project check.
- Model and config come from `~/.jas/config.json`; override with
  `--model <provider/model>`, `--profile <name>`, or `--name T` to title
  the session.

## Reading the result

The exit code is the contract:

| code | meaning |
|---|---|
| 0 | the model gave a final answer |
| 1 | provider failure after retries, unreadable config/auth/trust file, or internal error |
| 2 | usage error: bad flags, invalid setting, missing model or key, a model id the endpoint refused in the last 7 days (reason in `~/.jas/provider-rejects.json`) or that OpenRouter does not list; no session is opened |
| 3 | context full |
| 4 | turn cap (`max_turns`) hit, or stopped as stuck: the same failing call with the same error 5 times, or 6 denied calls in a row (`reason` starts `stuck:`) |
| 5 | approval needed but no terminal to ask |
| 6 | a check run by jas failed after the fix round |
| 7 | budget exceeded: `--max-tokens` / `--timeout` |
| 8 | retired (jas no longer exits 8) |
| 9 | the final reply was cut off at `max_output_tokens` |
| 130 | interrupted (Ctrl+C / SIGTERM) |

- Exit 0 does not mean the task succeeded; it means the agent answered.
  Read the answer and the log's tool activity before believing it.
- The full event log is at `~/.jas/sessions/<id>/events.jsonl` (`JAS_HOME`
  moves `~/.jas`); with `--json` the same lines are on stdout. Tool
  errors the model saw are events too; they never set the exit code.
- Run from the project root: file tools are confined to the project,
  and project context is what the task usually needs.

## When not to nest

- Do not start an **interactive** `jas` chat inside your session to
  "talk to it": that blocks on a terminal you do not have.
- Do not **recurse**: a `jas run` you start must not start another
  `jas run` (or `jas`, or any sub-jas) for the same job. One worker per
  job; you read its result.
- `jas run` has **no background task tools** and no chat commands; do
  not instruct the task to use them.

## Install

This skill ships with the jas binary. To install it where other agents
discover skills:

```
jas skill install
```

That writes this skill to `~/.agents/skills/` (the agentskills.io
location) and to `~/.claude/skills/` (Claude Code) when present, so a
Claude Code or pi session in any project loads it. `jas skill list`
shows where it is installed and whether the copy is stale;
`jas skill remove` uninstalls.
