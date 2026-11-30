# The ask-human server owns its calls and ends them at EOF

## Why

`TestServeMCPErrors` (`workspace/shim`) failed in a run with progress
frames it never asked for: a call from `TestServeMCPProgressAndCancel`
was still ticking after its test had ended. PR #56 made a handled
cancellation final (`inflight.unlessCancelled` sends progress under the
lock `cancel` closes the call's channel under, and `askHuman` stops its
ticker before it returns). That holds for one call, but three things
around it let a call outlive its server:

- **A cancellation could be lost.** The registry of open calls was
  package-wide, and `remove(id)` deleted whatever entry held the id. An
  earlier call with the same JSON-RPC id that ended late (the previous
  `-count` iteration's id 5, another test's id 3 under `-shuffle`)
  unregistered the newer call, whose `notifications/cancelled` then found
  nothing, so it kept polling and ticking. A client that reuses an id
  while the old call is still in its long-poll does the same in
  production.
- **Output and goroutines outlived the server.** `serveMCP` returned at
  EOF without waiting for its calls, and they wrote through a package-wide
  `mcpOut` that each test swapped for its own buffer: a leftover call
  wrote into the next test's.
- **A cancel did not abort the request.** `callEngine` took no context, so
  a cancelled call stayed in its long-poll for up to the client's 70 s
  timeout. No server could wait for its calls without that.

## What now

- `askServer` (`askhuman.go`) is one server: `newAskServer(offered)` holds
  its registry, and `serve(in, out)` keeps its write lock, a WaitGroup
  around every `tools/call` goroutine (ask_human and journal_read) and a
  context, local to the serve, as `gitServer.serve` already did. The
  package-wide `calls`, `mcpOut`, `stdoutMu`, `send`, `reply` and
  `replyErr` are gone; `runAskHuman` serves `os.Stdin` onto `os.Stdout`.
- At EOF the client is gone: `serve` cancels every open call through the
  registry (`cancelAll`, so `unlessCancelled` still guarantees no progress
  after that point), cancels its context and returns once every goroutine
  has finished. Nothing is written to `out` after `serve` returns. The
  client sees what it saw before (no reply for a call it left open); the
  engine sees the long-poll closed instead of the connection dropped at
  exit, and the question stays with the engine as before.
- `inflight.remove(id, done)` deletes the entry only while it still holds
  that call's own channel.
- `callEngine` takes a context. `askHuman(ctx, args, done, tick)` aborts
  its request when `done` closes or `ctx` ends; `journalRead` and its file
  fetches take the serve's context; `scanLoop` passes its own. A cancelled
  call ends at once, so exit stays prompt.

## Tests that hold it

- `TestInflightRemoveKeepsANewerCallWithTheSameID`: a finished call cannot
  unregister a newer one with its id, whose cancellation still reaches it.
- `TestServeMCPEOFEndsTheServersCalls`: with the engine holding the
  long-poll, closing the input ends the server well inside 2 s, the engine
  sees the request cancelled, the call is not answered and no frame
  follows the return.
- `TestServeMCPProgressAndCancel`, `TestServeMCPErrors`,
  `TestServeMCPFraming` and the journal_read MCP tests run on sessions
  with their own output and registry, whose cleanup waits for every call.
- `go test ./workspace/shim/... -run 'TestServeMCP' -count=200 -race`,
  with and without `-shuffle=on`.
