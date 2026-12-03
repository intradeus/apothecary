# An edge's max may read an int parameter

## Why

A long run hits the builder's review budget: five rejected rounds, then the
impasse, and the person keeps going round after round. The ticket asked to
edit a running run's parameters; a run's values are resolved once and
recorded on `run_created`, and the run loop holds the bound flow, so editing
them mid-run needs a new event, a fold in the run's state, a re-resolve at
the next attempt, and rules for a harness changed under a resumed session.
The owner chose the simpler route: large budgets in a configuration of their
own. The cost, turn and stage-turn budgets were already parameters; an edge
link's `max` was the one budget a configuration could not set.

## What now

- **Grammar.** An edge link's `max` — on `on_fail`, `on_reject`,
  `on_timeout`, at any depth of a `then:` chain — is an int or an int
  `$parameter` (`DocEdge.Max` is a `DocInt`, as a watcher's `on.max`). The
  parser reads it through `lookupInt` at a site named `<kind>.max`, one
  `.then` per fallback depth (`on_reject.max`, `on_timeout.then.max`), and
  checks the bound value as it checks a literal: at least 1, `-1` only with
  a person on the link and nothing after it. Its errors name the parameter,
  the cross-stage `-1` rule included (`edgeMaxVia`). Because parameters
  resolve by re-parsing the pinned document, a configuration or a run that
  binds 0 is refused where the value is given; the engine still reads a
  plain `Edge.Max`. `max` on a link to `end`, `done`, `abort`, `debug` or
  `impasse` is refused before any lookup, as before. The flow JSON schema,
  the OpenAPI spec and the generated client take a number or a `$name`.
- **The builder.** The review's rejections read `review_rounds` (an int,
  default **6**: the owner asked for six, the literal was five) —
  `on_reject: { to: build, max: $review_rounds, then: impasse }`. This
  corrects `2026-11-16-the-impasse-a-person-decides-after-rejections.md`,
  which set it to five. The builder's other links stay literal: a parameter
  for each would add some twenty rows to every configuration, and a custom
  flow may bind any of them. Runs already created keep their pinned version
  and its five.
- **The editor.** A link's limit is a text field on the int parameters'
  suggestions: digits are the number, a `$name` the reference, anything else
  is ignored; ∞ works on either. The parameters panel counts a link's read
  (`stage.on_reject.max`) and a rename follows it.

## Tests

`TestEdgeMaxParam` (`internal/flow/parse_test.go`: every kind and a `then`
link bound, recorded refs, Resolve, each refusal naming the parameter, max
on a terminal); `TestImpasseLeaf` (a parameterised chain into the impasse,
bound); `TestSequenceEdgeMaxReadsAParameter` (inside a sequence and spliced
by `fail`); `TestDefaultFlowPhilosophy` (`review_rounds` declared, six
rounds, twelve when bound); `RoutesSection.test.ts`, `params.test.ts`,
`edges.test.ts`, `flowdoc.test.ts` (cpui); `task flows:check` (the builder
round-trips through the editor with its `$review_rounds`).
