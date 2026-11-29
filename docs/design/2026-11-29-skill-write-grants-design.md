# Skill write grants (design)

Status: approved by the owner, 2026-11-29. Small change.

## Intent

Users create and update skills by asking the agent in the chat. A single
skill edit is often several calls (write `SKILL.md`, fix it, add a
reference file), and today every one of them prompts: a write or edit into
the active profile's `skills/` is must-ask, and `always` allows it once and
adds no grant. The stream of prompts trains people to press `y` without
reading, which defeats the gate.

Goal: in the chat, `always` on a skill write covers later writes and edits
in that same skill folder until jas quits. A write into a different skill
still asks, so a prompt-injected agent cannot install a new skill silently.

## Goals, non-goals, anti-goals

- Goal: one `always` per skill folder per session in the chat.
- Non-goal: farm workers and planners. Their must-ask calls stay once-only
  (owner's choice: farm parts run unattended on task text, a higher
  injection risk, and skill editing happens in the chat).
- Non-goal: memory. Writes into the profile's `memory/` stay must-ask and
  once-only, with the existing write guard.
- Non-goal: a setting to turn the prompt off. No new config key.
- Anti-goal: any path by which a grant covers a skill the user did not
  approve: another skill folder, a parent profile's skills, another
  profile's folder of the same name after `/profile`, or a whole-tool
  `edit`/`write` grant covering a skill write.

## Constraints

- Approval ladder unchanged for everything else; `jas run` behaviour
  unchanged (headless must-ask still exits 5).
- The diff is already shown in the prompt (`preview` → `diffBlock` in the
  chat gate and farm prompts); no change needed there.
- Docs follow the feature, in the same commit: `docs/manual.md` Approvals
  ("`always` allows it once and adds no grant", ~line 553), Always grants
  (~562), the profile inheritance note (~696-701, parent skills stay
  once-only); `cmd/jas/manual/jas/SKILL.md` (~109-113, "with no always
  grant"), which is embedded and re-installed at every start; then
  `make manual`. The memory paragraph (~807) does not change.

## Approaches

1. **Skill grant kind in `core.Grants` (picked).** The must-ask wrapper
   carries the resolved skill folder; `Grants` gains a third key kind next
   to the tool-name and shell keys. Shows in `/allowed`, removable there,
   reset by `/resume`, kept by `/new`, with no extra bookkeeping.
2. Separate approved-folder set in `tui.Gate`. No core change, but it
   lives outside `/allowed` and the grant reset/remove paths: two grant
   systems to keep in step. Rejected.
3. Skip the must-ask wrap in `core/exec.go` for approved folders. Puts chat
   session state in core and splits the decision across layers. Rejected.

## Design

- `core/exec.go` `runMutating`: when a profile write lands in the active
  profile's own skills (`InProfileSkills`, not a `SharedSkillsOwner`
  ancestor), wrap with a must-ask variant that carries the skill folder:
  the resolved path of the first directory under the skills root. A file
  directly in `skills/` (no folder) carries none. Final-review fix: skill
  discovery searches below a directory with no `SKILL.md`, so the first
  directory counts only when it is a skill (holds `SKILL.md`, or the call
  writes it), and a deeper `SKILL.md` never carries a folder; otherwise a
  grant could cover a new nested skill.
- `core`: `MustAskSkill(t) (dir string)` returns that folder or "".
  `MustAsk` stays true for it, so every gate that ignores the new kind
  (farm broker, `jas run` Approver) behaves exactly as today.
- `core.Grants`: `AddSkill(dir, name)` and `CoversSkill(dir)`. Key
  `"skill\x00" + dir` (the resolved absolute path, so a same-named skill in
  another profile is a different key). `CoversSkill` is exact string
  equality on that resolved path: no case folding or other normalisation (a
  case mismatch on a case-insensitive filesystem only re-prompts, which is
  safe). Display is the folder with the home shortened to `~`, sanitized:
  `skill: ~/.jas/profiles/<profile>/skills/<name>`, so two same-named skills
  in different profiles list apart and `Remove` (which drops every grant
  with a matching display) removes only one. `List` and `Remove` work
  unchanged.
- `tui/gate.go`: `covered` lets a grant cover a must-ask call only via
  `CoversSkill` on its folder. `decide` on `always` for a call with a skill
  folder calls `AddSkill` and prints
  `always: skill: <folder> (write/edit in this skill until jas quits)`,
  through `core.Sanitize` and the redactor like today's grant notice;
  without a folder (or a shared ancestor write, or memory) it keeps today's
  "allowed once" notice.
- Whole-tool `edit`/`write` grants still never cover a must-ask call.

## Left to the builder

- Exact type names and where the folder is computed (policy helper vs.
  exec).
- Notice wording within the shape above.
- Tests: grant covers a second write and an edit in the same folder; a
  different folder asks; a file at the skills root asks; a shared ancestor
  write asks; memory asks; the grant survives `/new`; `/resume` clears it
  (only `tui/sessions.go` calls `Gate.Reset`); after `/profile B`, a grant
  from profile A does not cover B's same-named skill (and both list apart
  in `/allowed`); a whole-tool `write` grant does not cover a skill write;
  a farm `always` or `farm` answer on a skill call stays once-only
  (`GrantMustAsk`); `jas run` headless still exits 5.

## Review notes

jas review of this spec (2026-11-29, `openrouter/z-ai/glm-5.3`): APPROVE,
findings folded in above.

- medium: tests missed `/new`, `/profile` switch and `/resume` cases
  (`/new` and `/profile` keep grants; only `/resume` resets). Added.
- medium: display `skill: <name>` was not unique; `Grants.Remove` drops every
  grant with a matching display. Display is now the folder path.
- low: the notice carries a model-chosen folder name; sanitize it. Added.
- low: the docs line reference pointed at the memory paragraph. Corrected,
  with the full list of passages to change.
- low: state that `CoversSkill` is exact equality, so no builder adds
  normalisation. Added.
- low: pin farm once-only and the whole-tool grant case with tests. Added.

The reviewer confirmed the current-behaviour claims (`core/exec.go:239`,
`tui/gate.go:97,147`, `farm/broker.go:399,522`), that path cleaning happens
before the key is built, and that headless `jas run` still exits 5.
