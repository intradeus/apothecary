# A flow says whether its runs use the caches

Phase 5 of `docs/plans/cross-run-caches-plan.md`, the owner's decision 8.

## Why

Some flows should share nothing with the project's other runs: one holding
more authority than an ordinary run, or one that must prove a cold setup.
The owner wanted that switch in the flow language, as a bool a workshop can
bind and a run can override, with the editor able to write it.

## What now

- **The grammar**: a top-level `cache:` takes `true`, `false` or a bool
  `$parameter` (`DocBool`, read by `lookupBool` like `start_held`). Absent is
  `true`. A wrong type is refused at parse, naming the parameter
  (`Flow.Cache`; `docs/flow-language.md` §1 *Cache*, and a row in "Where a
  parameter is read").
- **The built-in flows** declare
  `enable_cache: { type: bool, default: true }` and write
  `cache: $enable_cache`. A workshop binds it, and a run overrides it, like
  any parameter.
- **The engine** hands the bound value to the provisioner
  (`EnvSpec.CachesOff`, from the run's flow on a provision, and on a rebuild
  from the flow the rebuild loads). Off, the adapter:
  - restores and saves no cached folder and makes no link;
  - builds the devcontainer with neither `--cache-from` nor `--cache-to` and
    pushes nothing;
  - opens no write window;
  - says so in the provisioning log
    (`→ caches: off for this run (its flow says cache: false)`).
- **The switch never adds trust.** On, a run still saves only through a
  write window the engine grants a clean run.
- **The editor**: the flow's panel has a *Caches* select (on, the default,
  written as nothing; off; or a bool parameter), and keeps listing a value
  that is none of those. `docToYaml` writes `cache` only when it is not the
  default. The parameter helpers count `cache` as a read (`paramRefs`) and
  follow a rename.

## Wakes

A run woken from sleep provisions from the same switch: `runEnvSpec` takes
the run's flow, and both wakes (a person's, `WakeEnv`, and a stage's,
`wakeInLoop`) hand it theirs, as a rebuild does. A wake never restores or
saves folders (only a run's first provision does), but one that rebuilds
the image would otherwise have read the build cache.

## Tests

- `internal/flow`: `TestCacheSwitch` (absent, literals, a parameter's
  default and its binding, the read recorded, the refusals).
- `internal/engine`: a reviewer run's spec carries the default branch with
  the caches on; the same flow with `cache: false` provisions with them off,
  and wakes with them off by either wake (`TestAWakeKeepsTheFlowsCacheOff`).
- `internal/adapters/workspace`: `TestAFlowWithoutCachesUsesNone`.
- `cpui`: the flow panel's select (`FlowSection.test.ts`), `docToYaml`'s
  default left out, `paramRefs` and `renameParam`.
- `task flows:check`: every built-in and reference flow binds clean and
  comes back from the editor as it went in.
