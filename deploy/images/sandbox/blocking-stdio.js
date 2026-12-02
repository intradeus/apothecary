// Loaded into the devcontainer CLI before it starts (the `devcontainer`
// wrapper): stdout and stderr write synchronously.
//
// The CLI ends `exec` with process.exit() as soon as the remote command
// exits. Node writes to a pipe asynchronously, and what it has not handed
// to the pipe by then is dropped. A reader slower than the command — the
// engine's `kubectl exec`, across the API server — lost the end of the
// output: a file the engine read came back cut short, a command's log
// without its last lines. A blocking write returns once the pipe has taken
// it, so nothing is left to drop.
for (const stream of [process.stdout, process.stderr]) {
	// A file has no handle and is written synchronously already.
	if (stream._handle && typeof stream._handle.setBlocking === 'function') {
		stream._handle.setBlocking(true);
	}
}
