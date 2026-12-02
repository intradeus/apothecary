# A file too long for a prompt is passed by reference

## Why

A planner wrote its plan as an HTML page of some 155 kB (run
01M8T6XB9NT6AK4KHD1R5WKZPN, whose read of it failed first:
`2026-12-02-a-read-cut-short-is-not-the-file.md`). Had the read worked, the
builder would not have had the plan either. A prompt held the **last 16 KiB**
of a file input (`shell.Tail`), with nothing saying it was a part: the end of
the page, under a header naming the plan, to an agent told to implement "the
approved plan provided in your prompt".

A tail suits a log, not a document. A Markdown plan of 20 kB lost its goal
and its first steps the same way.

## What now

A file input is in the prompt whole or not at all (`fileShown`,
`internal/engine/prompt.go`):

- one of **16 KiB or less** is shown, as before;
- a longer one is passed by reference. Its section keeps its header, which
  names the path, and says: `Not shown here: it is 151.0 KB, and a file is
  shown only when all of it fits in 16.0 KB. It is at <path>: read it there,
  as much of it as your work needs. Nothing of it is here.`
- one the workspace would not hand over as the prompt was built is passed by
  reference too. It read `(file missing)`, for a file the input check had
  found a moment before; that now means only a file that is not there.

The file is in the agent's workspace, at the path the prompt always named,
and the engine has checked it is there before the stage starts. The agent
reads it with its own tools, and again later in a long session, once its
context no longer holds the first read.

The sentence orders nothing about how much to read. A `file` port is a plan
in one flow and a test log in another, and "read all of it first" is right
for the plan and wrong for 5 MB of log. The agent's own prompt says what the
file is for.

A manual stage's brief renders its inputs the same way, so the sentence says
"here", not "this prompt": a person reads it too.

What promised the content was in the prompt no longer does:

- the builder's "everything you need is already in your prompt", beside
  "never write to /apothecary/run", now says reading an input the prompt
  names there is expected;
- "the approved plan provided in your prompt" is "the approved plan your
  prompt names" (`builder.yaml`, `hands-on.yaml`, the example flow);
- the flow editor's prompt preview says a file adds "the file's path, and
  its content when all of it fits in 16 KiB".

`internal/flow/testdata/v5.yaml` keeps the old sentences: it is the parser's
fixture, and no agent reads it.

`docs/flow-language.md` §4 (Agent contracts) states the rule.

## Options not taken

- **Always by reference.** One rule, but a tool turn for every short input,
  and a short plan, a verdict or a thread file is best where the agent cannot
  skip it. The dev stub reads the thread files a prompt shows.
- **A switch on the port.** New grammar and an editor control for what the
  size already decides. It can come later, for a short file that should
  never be shown.
- **A larger limit.** Some file is over any limit. What was wrong was the
  part, not the number.
- **The head, or the head and the tail.** Still a part, and still read as
  the file.
- **Two files**, a page for the gate and Markdown for the builder. What the
  person approved and what the builder ran could then differ.

## Not done

- The engine still reads the whole file to learn its size, and once more to
  check it is there: a file of hundreds of megabytes wired as an input is
  carried to the engine for one sentence.
- The prompt does not record which version of a referenced file the agent
  read: a snapshot of it at the stage's start would.
- A file that is not text is still shown when it is short.
- 16 KiB is the limit the tail had, kept so that what fitted still shows. It
  was never measured against the plans runs write.

## Tests

`internal/engine`: `TestAFileTooLongForAPromptIsPassedByReference` (a file at
the limit is shown whole; one byte over, and a 150 kB page, leave no part of
themselves in the prompt and name the path),
`TestAnInputThePromptCouldNotReadIsPassedByReference`. `cpui`:
`AgentEditor.test.ts` (the preview's line). `task flows:check` for the
reworded flows.
