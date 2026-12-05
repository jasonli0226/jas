# Event log contract (v1)

**Status:** published 2026-11-12. Track A.1 in [design §5](design.md#5-v2-roadmap).
**Version:** `v: 1`, the version jas writes today. This document describes the
current format; it does not change it.

The session event log is jas's receipt: the audit trail, the input to resume,
the stream `jas run --json` prints, and the future RPC event stream. RPC
clients and `jas dream` read it. This file is the contract
they read against. If the code and this file disagree, it is a bug in one of
them; fix it in the same change.

## Scope

In scope:

- `~/.jas/sessions/<id>/events.jsonl`, one file per session.
- The `jas run --json` stdout stream, which carries the same bytes as the file.

Out of scope (separate formats, not covered by this version):

- Session-awareness records in `<project>/.jas/sessions/`.
- The RPC command set. Only its event half is this log.
- Screen-only data the TUI receives (for example an `edit`'s full diff).

## File

- Path: `~/.jas/sessions/<id>/events.jsonl`. `<id>` is
  `<UTC YYYYMMDDTHHMMSS>-<6 hex>`, for example `20261112T091500-a1b2c3`.
- Modes: directory `0700`, file `0600`.
- Encoding: UTF-8 JSON Lines. One event per line, each line ends with `\n`.
- One writer: an open session holds an exclusive lock on the file. A second
  jas process that tries to open it fails (`session is open in another jas
  process`). Readers do not need the lock.
- A file is append-only. Events are never rewritten or removed.
- One file can span many opens: `session_started` once, then a
  `session_resumed` for each reopen.

## Event header

Every line is one JSON object. These six fields come first, in this order,
on every event:

| field | type | meaning |
|---|---|---|
| `v` | int | schema version of this event (`1`) |
| `id` | string | unique within the file; today `e` + zero-padded `seq` (`e000042`). Treat it as opaque |
| `parent_id` | string or `null` | `id` of the event written just before this one; `null` only on the file's first event |
| `seq` | int | starts at `1` and strictly increases across reopens; a failed write can leave a gap (below) |
| `ts` | string | write time, RFC 3339 in UTC with up to nine fractional digits, trailing zeros dropped (`2026-11-12T09:15:00.1234Z`, `2026-11-12T09:15:00Z`); parsers must not assume a fixed width |
| `type` | string | one of the types below |

The payload fields follow at the top level of the same object, not nested.
A header field always wins over a payload field with the same name. Readers
must not depend on the order of payload fields.

`parent_id` is a linear chain today. The planned session tree (§5) will
branch it; a reader that follows `parent_id` instead of file order will keep
working.

**Failed writes.** When a write fails, its `seq` is not reused: the failed
write may have landed whole except for its newline, and reusing the number
would then give two events the same `id`. The next event starts on a new line
with the next `seq`, and its `parent_id` is the last event that was written
successfully. So `seq` can skip a number, and `parent_id` stays correct.

**Reopening.** jas refuses to append to a non-empty file that holds no
complete event, rather than start again at `seq` 1 with a `null`
`parent_id` mid-file.

## Compatibility rules

These rules are the contract. Everything else in this file can grow.

**Backward compatible (no version change):**

- Adding an event type.
- Adding an optional field to any event.
- Adding a value to an enum (`status`, `decision`, `reason`, …).

**Breaking (bumps `v`):**

- Removing or renaming an event type or a field.
- Changing a field's JSON type or meaning.
- Making an optional field required, or a required one optional.
- Changing the resume rules below.
- Making file order stop being a valid replay order. Branching through
  `parent_id` (the session tree) is additive as long as file order still
  replays correctly.

**Readers must:**

1. Ignore event types they do not know.
2. Ignore fields they do not know.
3. Treat an enum value they do not know as opaque, not as an error.
4. Check `v` on every line, and never misread an event whose `v` is newer
   than the reader supports. jas's own replay refuses the whole file. A tool
   that tails a file may instead stop at that line and keep what it read
   before it. A file can mix versions: an older session reopened by a newer
   jas gets newer events appended.
5. Skip a line that does not parse as a JSON object with a `type`, and keep
   going. A crash can leave a partial last line, and a failed write can leave
   a torn one mid-file. Report skipped lines; do not fail the whole file.
   Blank lines are not events and are skipped silently.
6. Accept lines up to 16 MiB. A longer line may be skipped as unreadable.
7. Expect a file with no `session_ended`: that means jas crashed or was
   killed.

**Writers must:**

1. Write `v` on every event.
2. Start each event on its own line, even after a torn write.
3. Never log a secret value. Every string in a payload goes through redaction
   before it is written (design §9), and the old content of an overwritten
   file is never logged.

## Shared shapes

**Content block** (`content` in `user_message` and `assistant_message`):

| field | type | when |
|---|---|---|
| `type` | string | always: `text`, `tool_use`, `tool_result` |
| `text` | string | text blocks; result text |
| `tool_use_id` | string | `tool_use`, `tool_result` |
| `name` | string | `tool_use` |
| `input` | object | `tool_use` with valid JSON arguments |
| `input_raw` | string | `tool_use` whose arguments were not valid JSON, kept verbatim instead of `input` |
| `is_error` | bool | `tool_result`, when true |

Empty fields are omitted.

**Context file:** `{path, loaded, sha256}`. **Skill:** `{name, scope, location}`.

**Diff** (optional `diff` on `tool_result`): `{path, hunks, truncated}`.
`hunks` is a list of hunks; each hunk is a list of lines
`{k, o, n, t, s}`: `k` is `" "`, `"-"` or `"+"`; `o` and `n` are 1-based old
and new line numbers (omitted when not set); `t` is the redacted line text;
`s` is a list of `[start, end)` rune ranges of changed words. A `write` over
an existing file logs added lines only. An `edit` logs no diff.

## Event types

"Required" fields are always present. "Optional" fields may be missing.

### Session lifecycle

**`session_started`** — once per file, first event.

- Required: `model`, `profile`, `provider`, `base_url`, `approve`, `root`,
  `context_files` (list of context file), `skills` (list of skill),
  `context_window` (int), `window_known` (bool), `web_tools`.
- Optional: `title` (`jas run --name`), `record_path`, `memory`, `dream`
  and `scenario` (below), `profile_hash` and `profile_chain` (below).
- Logs from before profiles shipped lack `profile`. Readers treat it as
  missing, not as an error.
- Logs from the removed farm (before #290) may carry `farm_id`, `role`,
  `part_id`, `base_sha`, `plan_sha256` and `project_context`. Readers ignore
  them.

*Profile* (optional, on `session_started`, `session_resumed`,
`context_reloaded` and `profile_changed`): `profile_hash` is `sha256:<hex>`
of the active profile's resolved content: instructions, settings and each
skill's `SKILL.md` (content only, no paths or keys). `profile_chain` lists the profile
names, root first, and is present only when the profile has a parent. After
`/reload` the hash reflects the settings the session loaded, since settings
are not re-read on `/reload`; they apply on `/profile <name>` or the next start. Readers that do not know these fields ignore them. `jas
dream` logs `profile_chain` but no `profile_hash`.

*Memory* (optional `memory` object, on `session_started` and
`session_resumed` when the session has memory; absent when memory is off):

| field | type | meaning |
|---|---|---|
| `profile_dir` | string | the profile's memory dir |
| `project_dir` | string | the project's memory dir; `""` when project memory is hidden |
| `index_bytes` | int | bytes of both `MEMORY.md` indexes that went into the prompt |
| `truncated` | bool | an index was cut to the cap |

The `MEMORY.md` files that were loaded also appear in `context_files`.
Readers that do not know `memory` ignore it.

*Dream* (optional `dream` object on `session_started`; present only in the
session `jas dream` runs to build a proposal):

| field | type | meaning |
|---|---|---|
| `id` | string | the dream's id |
| `window_sessions` | int | how many sessions the dream reads |

Readers that do not know `dream` ignore it.

*Scenario* (optional `scenario` object on `session_started` and
`context_reloaded`; present only when a trusted, valid
`.jas/scenario.yaml` is loaded):

| field | type | meaning |
|---|---|---|
| `path` | string | the scenario file's absolute path |
| `hash` | string | hex SHA-256 of the file's bytes |
| `types` | list of string | the file's `types` (`[]` when unset) |
| `stacks` | list of string | the file's `stacks` (`[]` when unset) |

Readers that do not know `scenario` ignore it.

**`session_resumed`** — once per reopen, after replay. Same fields as
`session_started`.

**`session_ended`** — once each time the session closes; missing after a
crash.

- Required: `status`, `exit_code`, `turns`, `prompt_tokens`,
  `completion_tokens`. Totals cover this open only, not earlier ones.
- Optional: `reason` on a non-zero exit.

**`session_titled`** — `title` (one line, at most 80 runes; `""` clears it).
The latest wins over `session_started.title`.

**`model_changed`** — `model` (bare id); optional `provider`, `base_url`.
Never carries a key.

**`profile_changed`** — `from`, `to`, `context_files`, `skills`, `deferred`
(settings keys that wait for `/new`); optional `profile_hash`,
`profile_chain`. Chat only.

**`context_reloaded`** — `bytes` (system prompt size), plus `context_files`
and `skills` after `/reload` or a profile switch; optional `profile_hash`,
`profile_chain`, `scenario` (as on `session_started`).

### Turns

**`turn_started`** — no payload. Starts each user message, including a steer
delivered after the final answer.

**`user_message`** — `content` (list of content block); optional
`steer: true` for steering text.

**`assistant_message`** — `text`, `content` (list of content block), `final`
(bool; true on the answer); optional `finish_reason`, the provider's reason
the reply ended (`stop`, `tool_calls`, `length`, …), when it sent one. A
reply with no tool calls that ends on `length` was cut off at
`max_output_tokens`: it has `final: false`, and the turn ends `output_cap`.

**`usage`** — `prompt_tokens`, `completion_tokens`, `cached_tokens`. After
each provider response.

**`turn_ended`** — `status`, `exit_code`, `reason`, `turns` (model requests
in this user message), `prompt_tokens`, `completion_tokens`,
`prompt_tokens_last`.

`prompt_tokens` and `completion_tokens` are **sums over the turn's model
requests** (a turn with tool calls makes several), not one request's
numbers. `prompt_tokens_last` is the last request that returned usage —
the turn's real context cost at its end; `0` when no request did. To ask
"what did this turn cost", read `prompt_tokens_last`; to ask "how much
work did this turn do in total", read the sums. `session_ended`'s tokens
are session-wide sums.

`status` values (both `turn_ended` and `session_ended`): `ok`,
`context_full`, `turn_cap`, `approval_needed`, `interrupted`, `failed`,
`budget_exceeded`, `output_cap`. `exit_code` follows the
[manual's exit codes](manual.md#exit-codes).

### Tools

**`tool_started`** — `tool`, `call_id`, `args` (object), `mutating` (bool).
Written before the call runs, after any `approval`. A denied or cancelled call
has a `tool_result` and no `tool_started`.

**`approval`** — `call_id`, `tool`, `decision` (`granted`, `denied`,
`unavailable`). Only when someone was asked, or no one could be. Calls let
through by the approve level or a standing grant log no `approval`.

**`tool_result`** — `call_id`, `tool`, `status`, `output`; optional `diff`,
`unchanged` (true: a repeated `read` whose output was replaced by a note,
which `output` holds).
`status`: `ok`, `error`, `denied`, `cancelled`, `interrupted`, `not_run`. The
last two are written only on resume (below).

### Context management

**`elided`** — `count`, `tokens_before`, `tokens_after`. Old tool results were
replaced with stubs.

**`compaction`** — `summary`, `first_kept_id` (the `id` of the first event
kept after the summary), `tokens_before`, `tokens_after`, `usage`
(`{prompt_tokens, completion_tokens}`). Chat only.

**`injected`** — `text` added to a tool-results message, with optional
extra fields. The chat writes it for finished background task results,
with `tasks` (their ids); each delivered task also gets a `task_delivered`
with `via: "inject"`. The removed farm wrote it for board deliveries, with
`board_seqs`; jas still replays those from older logs.

**`loop_note`** — the loop stop's note (`text`) added to a tool-results
message, with `kind` (`repeat`: the same failing call with the same error;
`denied`: denied calls in a row, policy refusals or the user's "no") and
`count`. Replay appends `text` to
that message, in log order with `injected`. The chat and `jas run` write
it; see the manual's Loop stop.

### Owner and run controls

**`shell_ran`** — the owner's `!` or `!!` command finished. `command`,
`output`, `exit_code`; optional `error` (could not run), `cancelled`,
`truncated`, `local` (`!!`: never sent to the model). Chat only.

**`task_started`** — a background task began. `task_id`, `kind` (`shell` or
`research`), `label` (the command or the research prompt's first line,
redacted), `by` (`agent` or `owner`), `log` (the shell log, or the
researcher's report file). Chat only, never in `jas run`. The field is `task_id`, not `id`, which is the
event header's.

**`task_finished`** — a background task ended. `task_id`, `kind` (`shell`
or `research`), `state` (`done`, `failed`, `stopped` or `timed_out`),
`exit_code` (always present; `null` when the task ended without one —
stopped or timed out), `stop_reason` (`stopped-by-user`, `timeout` or
`session-ended`; only when there is no exit code), `outcome` (`done`,
`failed` or `unconfirmed` — whether the task reached a confirmed result;
state carries success/failure), `duration_ms`, `result` (the text handed
to the agent); optional `reason` (why a researcher failed: its session's
free-text stop reason, e.g. `tokens`), `in_tokens` and `out_tokens` (a researcher's prompt and
completion tokens). Chat only. A researcher's own events are in
`tasks/<n>.events.jsonl` next to the session's file, in this same format;
they never appear in the session's log.

**`task_delivered`** — a finished task's result reached the agent. `task_id`,
`via` (`inject` or `message`). Chat only.

**`budget_stop`** — `reason` (`tokens` or `timeout`). For `tokens`, also
`pool`, `limit`, `used`, `want`.

**`wrap_up`** — `reason` (`turn_cap` or `tokens`), `max_tokens`. Only with
`jas run --wrap-up`: a last request was sent with `tool_choice: none` and a
note asking for the final answer. For `turn_cap` it is the last allowed
turn. For `tokens` it is the request after which the room left under the
token cap would drop below one output cap (`max_output_tokens`, or 32000
without one), or a request the cap refused. `max_tokens` is its output cap:
the usual one, lowered to the room left under the token cap when that is
less. The note is in that request only, not in the history, so replay
ignores this event. An answer ends the turn `ok` with reason
`wrapped up at the turn cap` or `wrapped up at the token cap`; tool calls in
the reply are not run (`tool_result` status `not_run`) and the turn ends at
the cap as it would have. A `tokens` reply cut off at its output cap
(`finish_reason: length`) also ends at the token cap: `budget_stop` reason
`tokens`, turn `budget_exceeded`, exit 7.

**`check_ran`** — `cmd`, `dir`, `exit_code`, `duration_ms`, `timed_out`,
`output` (redacted tail). `jas run`'s end-of-run scenario check adds
`round`: 1, or 2 for the check after the fix round. The chat's scenario
check (`/check`, or `scenario_check: turn` after a turn) logs `round` 1.

**`protect_denied`** — `call_id`, `tool`, `path` (root-relative), `rule` (the
protecting glob). A `write` or `edit` hit a scenario-protected path and was
refused before the approval gate; its `tool_result` has status `denied`.

**`edit_check_ran`** — `path` (root-relative), `cmd` (with `{file}`
substituted), `exit_code`, `duration_ms`, `rolled_back`, `output` (redacted
tail). A scenario `edit_check` ran after a `write` or `edit` landed, between
that call's `tool_started` and `tool_result`. `rolled_back` is true when it
failed: jas restored the file's previous content (or removed a file the call
created), and the `tool_result` has status `error` with the check's output.

### Dreams

`jas dream` proposes memory changes, and the owner applies or drops them.
These events are additive; v1 stays. Each carries the dream's id in
`dream_id` (`<UTC timestamp>-<4 hex>`); the envelope `id` stays the event id.

They go in the dream's own session log, the one whose `session_started` has
the `dream` object. `dream_proposed` is written at the end of the run.
`dream_applied`, `dream_discarded` and `dream_undone` are written later, when
the owner acts: the log is reopened, as a log may span many opens.

`counts` is `{changed, added, removed, lint_fixed, lint_open, promote}`, all
ints: notes changed, added and removed, lint findings fixed and left open,
and notes the dream suggests promoting to the profile.

**`dream_proposed`** — a proposal was written. `dream_id`, `counts`, `partial`
(bool: the dream stopped at a cap and the proposal is incomplete), `report`
(path of `report.md`).

**`dream_applied`** — `jas dream apply` changed memory. `dream_id`, `counts`.

**`dream_discarded`** — `jas dream discard` dropped a proposal. `dream_id`.

**`dream_undone`** — `jas dream undo` restored memory from before an apply.
`dream_id`.

## Ordering and durability

Within one user message, the order is:

```
turn_started
user_message
( elided?  usage?  assistant_message
  ( approval?  tool_started?  tool_result )*
  injected? )*
turn_ended
```

`dream_proposed` ends a dream's own log, and `dream_applied`,
`dream_discarded` and `dream_undone` follow when the owner acts.

`budget_stop`, `compaction`, `model_changed`, `session_titled`,
`context_reloaded`, `profile_changed`, `shell_ran`, `task_started`,
`task_finished`, `task_delivered`, `check_ran`,
`protect_denied` and `edit_check_ran` can appear
between or inside turns.

fsync points:

- `session_started` / `session_resumed`: fsynced.
- A mutating call's `tool_started`: fsynced **before** the call runs.
- After each turn's tool results, and at `turn_ended` and `session_ended`.

Other events are written but may not be on disk yet when jas crashes. A
reader tailing a live file can see them before they are fsynced.

## Resume rules

These are part of the contract. Replay and any other consumer that rebuilds a
conversation must follow them.

1. A `tool_started` with no matching `tool_result` is **never** run again. It
   is answered with `interrupted` and the text "interrupted: jas stopped while
   this call was running; it may have partly run. Inspect the current state
   before retrying."
2. A `tool_use` block with no `tool_started` never ran. It is answered with
   `not_run` and the text "not run: jas stopped before this call started; it
   had no effect."
3. On reopen, jas appends those `tool_result` events right after
   `session_resumed`, so a later replay finds real results and does not make
   them up again.
4. Model, provider, and base URL come from the latest `session_started`,
   `session_resumed`, or `model_changed` that carries each one. Profile comes
   from the latest `session_started`/`session_resumed` `profile` or
   `profile_changed` `to`. Title comes from the latest `session_titled`, else
   `session_started.title`.
5. A `compaction` replaces every message before `first_kept_id` with its
   `summary`.
6. `!` (not `!!`) `shell_ran` events after the last `user_message` are
   pending: the next message carries them to the model.
   Likewise a `task_finished` with no `task_delivered` for its `task_id` is
   pending, and the highest `task_id` seen is kept so ids are not reused.
   Task events never change the history; replay lists them (file order, each
   payload whole) for the resume reprint, and appends a `task_finished`
   `stopped` for a `task_started` with no `task_finished`, since the chat's
   close killed that job.
7. Two user messages in a row with no model answer between them merge into
   one.

This is at-most-once for tool calls, not atomicity. A crash during a shell
command can leave it half done; the result text says so.

## Keeping this file honest

- `core/eventlog_contract_test.go` fails when a `core.Ev*` constant has no
  `**`type`**` entry under "Event types", or an entry names a type that no
  longer exists.
- `core/testdata/eventlog/v1.jsonl` is a v1 log holding every event type.
  The same test file checks its header chain and that `Replay` reads it with
  no notices and the expected state. Change the fixture only for an additive
  change; anything else is a version bump.
- [design §3](design.md#event-log--resume) points here for field lists. The
  [manual](manual.md#event-log) keeps its short user-facing table.
