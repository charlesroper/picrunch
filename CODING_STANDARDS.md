# Coding standards

Review checklist for changes in this repo. Behavioural contracts live in
`docs/agents/subcommand-conventions.md` and ADR 0001; this file holds
only the judgement calls a reviewer must check.

- **Sibling subcommands share scaffolding.** A new subcommand mirroring
  `install`/`update` must reuse (or extract) the shared construction,
  rejection and reporting helpers (`runToolSubcommand` / `toolManager`)
  in `toolmanager.go`. Cloned request/report loops are a finding: every
  later change becomes shotgun surgery.
- **Cleanup lives in the shared path.** Error-path state consistency
  (e.g. transactional version records in `commitToolFiles`) belongs in
  the shared write helper, never in one caller only — asymmetric
  cleanup lets a later tool's save persist state the failed tool never
  landed.
- **Every failure path reaches the report.** A per-output error must
  set `ok=false` and the exit code (2), never only log or be dropped;
  a new error branch in a handler needs a test that checks both.
  Non-output state writes or removals (such as the Run journal) must
  at least warn on `stderr` rather than discard errors silently.
- **Docs follow behaviour in the same diff.** A change to flags, report
  fields, statuses or exit codes updates `skills/picrunch/SKILL.md` (the
  canonical flag table), `skills/picrunch/references/` (tool matrix,
  `doctor`/`install`/`update`/`uninstall` details and Manifest semantics)
  and the conventions doc together; update
  `README.md` when its examples or narrative mention the changed
  behaviour, and `docs/using-with-an-agent.md` when a major user-facing
  Mode or capability lands. Every doc edit across these surfaces (plus
  CLI `-h`) must follow `docs/agents/writing-policy.md` (extending
  `/root/.config/agent/writing-policy.md`). When a new Mode or Manifest
  field lands, verify `skills/picrunch/SKILL.md`'s frontmatter triggers
  and step 4 Manifest verification checklist are updated alongside the
  flag table. The help-sync test covers flags, subcommands, exit codes,
  `references/*.md` links and tool names across `SKILL.md` +
  `references/*.md` — not example output or wording.
  When a subcommand's behaviour changes, grep the verb (`install`,
  `update`, `uninstall`) across `docs/`, `SKILL.md` and `README.md`
  and account for every hit in the diff — the ADR 0001/0002 contract
  sections included.
- **Assert mechanisms, not assumptions.** A test about rename, commit
  or presence behaviour must reflect the actual helper semantics
  (e.g. `atomicCommit`'s cross-device-only fallback, `lookTool`'s
  directory skip). Read the helper before asserting its failure. When a
  benchmark or test invokes a tool directly, match the input format and
  env isolation (`PATH`, `XDG_CONFIG_HOME`) of the production caller.
- **Test the owning seam.** When a ticket says a command records or
  writes X, the test must run that command and assert X. A fixture
  that seeds X proves only the reader; for example, install a
  multi-file tool and assert its version record lists the companion
  files, rather than hand-seeding `files` to test uninstall.

## CI workflows

Judgement calls for changes under `.github/workflows/` (syntax itself is
machine-checked by the actionlint step in `ci.yml`):

- **Pins single-sourced.** A version env var must drive its download URL
  (derive it, e.g. `v${VAR%.*}`); the same version written in two places
  drifts silently.
- **Published assets are immutable.** A release upload step must not
  overwrite existing assets (`--clobber` is a finding): a re-run should
  fail loudly, not mutate checksummed files already published.
- **Least-privilege tokens.** Job-level `contents: write` only where a
  step publishes, and `persist-credentials: false` on checkout when later
  steps compile upstream code.
- **Name manifests after their contents.** A checksum file listing one
  tool's assets is `<tool>-checksums.txt` until an aggregated manifest
  exists; a generic name collides when the next tool joins the workflow.
- **Hashes name relative paths.** Tree/checksum hashes are computed over
  paths relative to a fixed directory; an absolute path in `find` or
  `sha256sum` output makes the pin differ per runner.
- **Assert build-time patches landed.** A `sed` rewrite of pinned
  upstream source that matches nothing is silent; follow it with a
  `grep` presence/absence assertion naming the pattern, so drift fails
  at the patch step rather than as a downstream compile mystery.
