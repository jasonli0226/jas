# Changelog

All notable changes to this project are documented in this file. The format is based on [Keep a Changelog](https://keepachangelog.com).

## [2.0.0] — 2026-12-03
### Changed
- (BREAKING) `jas attach` and the farm are removed; jas is now two doors: interactive chat and `jas run`.
### Added
- Scenarios: `.jas/scenario.yaml` rules are enforced in every session.
- Background tasks in the chat: run shell commands and researchers without blocking; results are delivered to the agent when idle.
- `/profile new` and must-ask confirmation for profile writes.
- Bundled `jas run` skill and a skill installer for other agents.
### Fixed
- `reasoning_effort` now applies to compaction summary requests.
- `/resume` repaints the frame and knows pre-resume background tasks.
- Read numbers lines; grep shows context; read-only calls batch together.
- The `memory` setting inherits from parent profiles; retired config keys are marked; several low-severity review findings.
