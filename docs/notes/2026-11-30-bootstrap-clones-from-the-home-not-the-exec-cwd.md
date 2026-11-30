# Bootstrap clones from the home, not the exec cwd

## Why

`envport.Command.Dir` said `""` = the workspace home, and bootstrap ran its
clone steps with no `Dir`: `[ -e repo/.git ] || git clone … repo` and, per
extra repository, `mkdir -p repos && git clone … repos/<name>`. The adapter
only enters a directory when `Dir` is set (`cd "$HOME/<dir>"`); with none, the
script starts wherever the definition's exec lands. That is the checkout for
a custom workspace (`setpriv --chdir`) and the workspace folder for
`devcontainer exec`, not the home.

So on a custom workspace with extra repositories, the primary was cloned a
second time into `<checkout>/repo` (untracked, inside the agent's repo), each
extra went to `<checkout>/repos/<name>`, and the extra's branch step, which
enters `$HOME/repos/<name>`, failed: `cd: /home/dev/repos/infrastructure: No
such file or directory`. The primary's branch step passed only because
`$HOME/repo` is the link onto the checkout.

## What now

Bootstrap's home-relative clone steps start with `cd "$HOME" && `
(`inHome`). The adapter's empty-`Dir` cwd is left as it is: the service
supervisor defaults a service's directory to it and browser-mcp reads it, both
expecting the checkout. The `Command.Dir` comment now says what `""` does.

A workspace provisioned before this fix keeps its stray `repo/` and `repos/`
inside the checkout; a rerun starts clean.

## Tests

`internal/workspace/bootstrap`: `TestRunBootstrapOrderAndFiles` asserts the primary clone
starts from the home, `TestRunBootstrapExtras` that every extra's clone does.
