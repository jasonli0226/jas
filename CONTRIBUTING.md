# Contributing to jas

Thanks for your interest in contributing! jas is a small codebase with a
small team; this page tells you how to keep your change easy to merge.

## Getting started

```sh
git clone https://github.com/jasonli0226/jas-agent
cd jas-agent
go build ./cmd/jas
go test -race ./...
```

You need Go 1.27+. The project has no external dependencies beyond the Go
standard library tooling — `go build` should just work.

## What to work on

- **Issues labelled `good first issue`** are the best starting point.
- Bugs and small fixes are always welcome. Before a large feature, open an
  issue first so we can agree on the approach.

## Ground rules

- **Keep the test suite green.** `go test -race ./...` must pass. CI runs on
  Linux, macOS and Windows; a change is only done when it passes on all three.
- **Docs follow features.** Every user-visible change (CLI flag, chat command,
  config key, exit code) updates `docs/manual.md` and, when the overview
  changes, `README.md`. Tests (`TestManual_*`, `TestManualSkill_*`) fail when
  the manual drifts from the binary, so run them.
- **Write the failing test first** for bug fixes and features, then the code
  that makes it pass.
- **Commit messages** follow `type: description` (`feat:`, `fix:`, `docs:`,
  `test:`, `refactor:`, `chore:`), one logical change per commit.
- **No secrets in code or tests** — read them from the environment.

## Sending a pull request

1. Fork the repo and create a branch (`fix/short-description` or
   `feat/short-description`).
2. Make your change with tests.
3. Run the full check locally:

   ```sh
   go vet ./...
   go test -race ./...
   ```

4. Open a pull request against `main`. Link the issue it closes, and say what
   changed and why. If the PR changes user-visible behavior, mention whether
   the docs were updated.

## Code layout

| Path | What it is |
|---|---|
| `cmd/jas/` | entry points: CLI subcommands, the chat, embedded manual |
| `core/` | the harness loop, events, tools, approvals, redaction |
| `providers/` | OpenAI-compatible chat-completions client |
| `settings/` | layered config, profiles |
| `scenario/` | `.jas/scenario.yaml`: parse, validate, the `project` tool |
| `tui/` | the inline chat (Bubble Tea) |
| `docs/` | manual, design docs, this project's documentation |

## Questions

Open an issue for anything unclear — including which part of the codebase a
change belongs in. We would rather answer a question than review a PR built
on a wrong assumption.
