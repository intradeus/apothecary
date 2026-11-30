# Check-tests ratchets the routes

## Why

`check-tests` (`cpui/scripts/check-tests.mjs`) walked `src/lib` only, so
nothing under `src/routes` needed a test, and the workshop page's new
Artifacts tab arrived with none of its own. Four route tests existed
already, by hand. Of the 47 route files, 42 had no test once the workshop
page got one: requiring a test of every route at once would have meant
writing 42 tests in one change. The task's owner chose a ratchet (the run's
plan stage, decision 1).

## What now

- `check-tests` also walks `src/routes`. A `+page.svelte` or `+page.ts`
  needs `page.test.ts` beside it, a `+layout.svelte` or `+layout.ts`
  `layout.test.ts`, a `+error.svelte` `error.test.ts`. The names follow
  the four route tests that existed: SvelteKit keeps the `+` prefix for its
  own files. A folder with both a `.svelte` and a `.ts` (`+layout` at the
  root, `system/integrations/[port]`) shares one test.
- `UNTESTED_ROUTES` lists the 42 route files with no test, generated from
  the tree. It only shrinks: a route not on it needs its test, and the
  check fails on an entry whose route has gained its test or no longer
  exists, until the entry is dropped. A route renamed on another branch
  fails the merge the same way; drop or rename its entry.
- The case-clash check claims the route tests' names too.
- Coverage stays on `src/lib` (`cpui/vite.config.ts`). Route tests already
  run under `src/**/*.test.ts`. Counting `src/routes` would put dozens of
  untested pages under the 99% line floor.
- `docs/frontend-standards.md` (Tests, and the `lint:tests` row) says so.

## Tests that hold it

- `npm run lint:tests` passes on the tree. Probed by hand with throwaway
  edits: it fails on a new route without a test, on a route whose test is
  removed, on a listed route that gains a test, and on a listed route that
  is gone.
- `cpui/src/routes/w/[workshop]/page.test.ts`: the Artifacts tab is listed
  after Flows and before Automations, to callers without `project:write`
  too, linked to `?tab=artifacts` and current there. It shows the library
  of the page's workshop, not the `project` the URL names, and every URL it
  writes keeps `tab=artifacts` and never names the workshop. Another tab
  mounts no library.
