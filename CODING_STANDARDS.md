# Coding standards

Review checklist for changes in this repo. Behavioural contracts live in
`docs/agents/subcommand-conventions.md` and ADR 0001; this file holds
only the judgement calls a reviewer must check.

- **Sibling subcommands share scaffolding.** A new subcommand mirroring
  `install`/`update` must reuse (or extract) the shared construction,
  rejection and reporting helpers in `main.go`. Cloned request/report
  loops are a finding: every later change becomes shotgun surgery.
- **Cleanup lives in the shared path.** Error-path state restore (e.g.
  version records in `writeToolFiles`) belongs in the shared write
  helper, never in one caller only — asymmetric cleanup lets a later
  tool's save persist state the failed tool never landed.
- **Assert mechanisms, not assumptions.** A test about rename, commit
  or presence behaviour must reflect the actual helper semantics
  (e.g. `atomicCommit`'s remove-and-retry fallback, `lookTool`'s
  directory skip). Read the helper before asserting its failure.
