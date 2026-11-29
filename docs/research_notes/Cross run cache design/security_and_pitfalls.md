# Cross-run caches in CI and build systems: security failures and operational pitfalls

Scope: (a) real cache-poisoning attacks and the mitigations platforms adopted; (b) measured performance and reliability pitfalls of archive-style caches. Framed for a design where agents run untrusted code, all runs of one project share one cache, and projects/users must be isolated. Research date 2026-11-29.

## How GitHub Actions cache poisoning works (Adnan Khan, 2024; Cacheract)

### Takeaway
On GitHub Actions the cache boundary was the branch and nothing else. Any code running in a default-branch workflow, whether or not it used caching, could write entries that privileged workflows on that branch would later restore. Restores extracted archives blindly, overwriting any file the runner user could write, so a poisoned entry became code execution in the consuming job.

### Cited Findings
- Cache key and version are set entirely client-side. The server validates nothing beyond the branch boundary, which is the only boundary it enforces. — [Khan, "The Monsters in Your Build Cache" (2024-05-06)](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)
- Restore does not check that the archive's contents match the configured `path`s. "Tar will overwrite files by default when extracting," so a poisoned entry can overwrite `package.json`, goreleaser configs, Makefiles and so on. — [Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)
- Cacheract notes that the restore `tar` command uses `-P` (does not strip leading `/`), so a poisoned archive can overwrite any file the runner user can modify. It rewrites the `post` step in an action's `action.yml` (e.g. `actions/checkout`) to point at attacker code, so it runs in the post-checkout step of every job that restores the entry, with output suppressed. — [Khan, "Cacheract" (2024-12-21)](https://adnanthekhan.com/2024/12/21/cacheract-the-monster-in-your-build-cache/)
- Cacheract re-poisons itself. With `actions: write` it deletes and replaces entries on `main`. It predicts feature-branch keys (e.g. from Dependabot PRs that change lockfiles), statically analyses workflows to guess consumer keys (only `actions/setup-node` supported), and its replacements fire on every cache hit, self-hosted runners included. — [Khan, Cacheract](https://adnanthekhan.com/2024/12/21/cacheract-the-monster-in-your-build-cache/)
- "Cache blasting": fill the repo cache past its limit so LRU evicts legitimate entries, then write poisoned entries under the expected keys. Restore keys widen the attack: on a miss, the most recently created entry matching the prefix is used. — [Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)
- Every job received `ACTIONS_RUNTIME_TOKEN` and the cache URL whether or not it used caching ("all or nothing"). The token was valid for 6 hours and not invalidated when the run ended. GitHub closed that report as "informative", not a significant risk. — [Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)
- In November 2024 GitHub added a restriction that "blocks saving cache entries after the conclusion of a workflow job." Poisoning now has to happen during the job. Khan's 2025-01-23 update says the core technique still works. — [Khan, Cacheract](https://adnanthekhan.com/2024/12/21/cacheract-the-monster-in-your-build-cache/); [Khan 2024 (update note)](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)
- Bug-bounty cases in the 2024 post:
  - angular/components: $1,000
  - mdn/content: $3,000 (tampering with developer.mozilla.org)
  - hyperledger/besu: $2,000 (Docker secret disclosure)
  - google/temporian: pivot to a write-scoped `GITHUB_TOKEN`
  - chainguard-dev/terraform-provider-cosign: pivot to a release workflow with OIDC access to a signing key

  On angular/angular (2024-03-09), the PoC overwrote `package.json` and broke CI. Poisoned entries "can persist for months." — [Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)
- Khan's rule: "Never run untrusted code within the context of the main branch" if any workflow uses caching. Caching in release or provenance-sensitive builds cannot meet SLSA L3. — [Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)
- On Pwn Requests: the 2024 post focuses on `pull_request_target` running fork code in the default-branch context. Later incidents used `${{ github.head_ref }}` injection and AI prompt injection (see next section). — [Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/); [Khan, Angular dev-infra](https://adnanthekhan.com/posts/angular-compromise-through-dev-infra/)

### Inferences
- The attack needs only "untrusted code ran once with write access to a cache namespace that a trusted consumer later reads." In an agent sandbox every run executes untrusted code (agent output, dependencies, repo scripts). A project-wide shared read-write cache is therefore the vulnerable configuration by default, not an edge case.
- Without size quotas that protect trusted entries, eviction is an attack primitive: an untrusted writer that can fill the cache can force a miss on a legitimate key and then win the race to write it.
- Extraction must be confined: no absolute paths, no `..`, no symlink or hardlink escapes, and only the declared roots. Restored contents must not be able to overwrite tool definitions such as actions, hooks or toolchains.

### Gaps
- No primary GitHub document gives the current lifetime or scope of `ACTIONS_RUNTIME_TOKEN` (the 6-hour figure is from 2024).

## Real incidents where poisoned caches were used

### Takeaway
At least four confirmed or strongly evidenced real-world cases used Actions cache poisoning as the pivot from low-privilege code execution to release credentials: Ultralytics (Dec 2024), Angular dev-infra (Dec 2025, researcher), Cline (Jan–Feb 2026, a different actor reused the PoC), and TanStack (May 2026). tj-actions/changed-files (Mar 2025) was not a cache attack.

### Cited Findings
- **Ultralytics (PyPI, December 2024)**
  - Affected versions: 8.3.41, 8.3.42, 8.3.45, 8.3.46, all removed. The first round was published through the project's own Trusted Publishing workflow. Investigation found the attack "targeted the GitHub Actions cache" used in the build phase. The second round used a leftover long-lived PyPI API token.
  - PyPI's recommendations: avoid `pull_request_target` and "shared caches during the build and release process"; audit workflows (zizmor).
  - Source: [PyPI blog, 2024-12-11](https://blog.pypi.org/posts/2024-12-11-ultralytics-attack-analysis/)
  - Socket reports the payload was "a copy of the proof of concept" from Khan's cache-poisoning post. Khan says the exploited injection point was introduced in ultralytics/actions@c1365ce, 10 days after an earlier advisory. — [Socket](https://socket.dev/blog/ultralytics-pypi-package-compromised-through-github-actions-cache-poisoning); [Snyk](https://snyk.io/blog/ultralytics-ai-pwn-request-supply-chain-attack/)
  - Cacheract's post says the backdoor persisted after the maintainers released a new version, showing how hard poisoned caches are to remove. — [Khan, Cacheract](https://adnanthekhan.com/2024/12/21/cacheract-the-monster-in-your-build-cache/)
  - Uncertainty: PyPI's text does not name the workflow or the injection vector. Secondary sources differ on the initial injection details.
- **Angular dev-infra (researcher, December 2025)**
  - 2025-12-10: a workflow used `${{ github.head_ref }}` in `run:` (branch-name injection).
  - The injection deployed Cacheract, which flushed the cache and poisoned the Node cache used by the reusable `checkout-and-setup-node` action (`actions/setup-node` with caching).
  - A scheduled `ng-renovate` job restored it and leaked the angular-robot PAT (`repo` + `workflow` scopes).
  - Reported 2025-12-11, disabled 2025-12-12, fixed 2025-12-21. Google paid $31,337 on 2026-01-28.
  - Khan called GitHub's Nov 2025 eviction change "a gift" because it made flushing possible within a single run.
  - Source: [Khan, Angular dev-infra](https://adnanthekhan.com/posts/angular-compromise-through-dev-infra/)
- **Cline ("Clinejection", 2026)**
  - Cline's issue-triage workflow ran `claude-code-action` with `allowed_non_write_users: "*"` and Bash/Write/Edit tools. The issue title was interpolated into the prompt.
  - A prompt injection made the agent `npm install` from an attacker commit with a `preinstall` script. That deployed Cacheract, which filled the cache past 10 GB and poisoned the `node_modules` keys (`hashFiles('package-lock.json')`) of `publish-nightly.yml` and `npm-nightly.yaml`.
  - When the nightly publish restored them, `VSCE_PAT`, `OVSX_PAT` and `NPM_RELEASE_TOKEN` were stolen. Nightly and production tokens had equivalent power.
  - Timeline: reported 2026-01-01, published 2026-02-09. Indicators of compromise in nightly runs 2026-01-31 to 02-03. A different actor used the PoC, and on 2026-02-17 published an unauthorized Cline CLI 2.3.0 to npm (postinstall installed `openclaw`) using a token missed in the Feb 9 rotation. Advisory GHSA-9ppg-jx86-fqw7.
  - Fix: removed the AI workflows and removed `actions/cache` from publish workflows.
  - Source: [Khan, Clinejection](https://adnanthekhan.com/posts/clinejection)
- **TanStack (npm, 2026-05-11)**
  - 84 malicious versions across 42 `@tanstack/*` packages, published 19:20–19:26 UTC.
  - Chain: `pull_request_target` pwn request → a malicious pnpm store written to the shared Actions cache across the fork/base boundary → restored by the release workflow on main → OIDC token pulled from runner memory for npm trusted publishing.
  - Detected in about 20 minutes. Cache purged.
  - Sources: [InfoQ](https://infoq.com/news/2026/05/tanstack-supply-chain-attack); [Snyk](https://snyk.io/blog/tanstack-npm-packages-compromised); [Socket (84 versions / 42 packages)](https://socket.dev/blog/github-actions-cache-mode)
  - Uncertainty: I reached TanStack's postmortem only through a [mirror](https://raw.githubusercontent.com/QianJinGuo/wiki/main/raw/articles/postmortem-tanstack-npm-supply-chain-compromise-tanstack-blog.md), and sources disagree on exact times.
- **tj-actions/changed-files (CVE-2025-30066, March 2025): not cache poisoning.** The attacker rewrote existing version tags to point at malicious code using a PAT, likely stolen through the compromised reviewdog/action-setup (CVE-2025-30154). — [CISA](https://www.cisa.gov/news-events/alerts/2025/03/18/supply-chain-compromise-third-party-github-action-cve-2025-30066); [Unit 42](https://unit42.paloaltonetworks.com/github-actions-supply-chain-attack/); [Wiz](https://www.wiz.io/blog/github-action-tj-actions-changed-files-supply-chain-attack-cve-2025-30066)
- Provenance does not catch poisoning: SLSA provenance and Sigstore signatures still pass when a build restored a tampered entry. Ultralytics round 1 carried valid PyPI attestations. — [Socket](https://socket.dev/blog/github-actions-cache-mode); [PyPI blog](https://blog.pypi.org/posts/2024-12-11-ultralytics-attack-analysis/)

### Inferences
- Cline is the closest analogue to an AI-agent sandbox: an agent with shell tools, driven by untrusted text, wrote a cache that a credential-holding job restored. The agent did not need cache privileges of its own, only code execution in the shared scope.
- Every incident's pivot was a privileged consumer (nightly/release/renovate job holding secrets or OIDC) restoring an entry written by a less-trusted producer. Breaking either side breaks the chain: untrusted producers cannot write where trusted consumers read, or privileged runs do not restore.
- Where the poisoned content lived:
  - `node_modules`: Angular, Cline
  - pnpm store: TanStack
  - action definitions overwritten via tar `-P`: Cacheract

  All are executable, or are inputs to install scripts.

### Gaps
- I did not read TanStack's own postmortem first-hand.
- tj-actions' upstream origin (a SpotBugs `pull_request_target` chain is sometimes cited) was not verified here.

## GitHub platform changes since 2024

### Takeaway
GitHub moved from "every job gets read-write cache" to least-privilege tokens. Saves after job end were blocked (Nov 2024). Untrusted default-branch triggers got read-only tokens (Jun 2026). Explicit `cache-mode: read|write|write-only|none` arrived (Sep 2026). Meanwhile, the Nov 2025 eviction change (immediate eviction past the size limit) made single-run cache flushing easier.

### Cited Findings
- **Eviction cadence:** under the old policy, entries were evicted every 24 hours. Enforcement of hourly eviction moved from mid-October to November 2025. — [GitHub changelog 2025-09-29](https://github.blog/changelog/2025-09-29-new-date-for-enforcement-of-cache-eviction-policy/)
- **Paid cache above 10 GB (2025-11-20):** repos may exceed 10 GB pay-as-you-go. A configurable cache size eviction limit (default 10 GB) and retention limit (default 7 days) were added. — [GitHub changelog 2025-11-20](https://github.blog/changelog/2025-11-20-github-actions-cache-size-can-now-exceed-10-gb-per-repository/)
  - Khan describes entries above 10 GB as now evicted "immediately" rather than in a ~24h batch. — [Khan, Clinejection](https://adnanthekhan.com/posts/clinejection); [Khan, Angular](https://adnanthekhan.com/posts/angular-compromise-through-dev-infra/)
  - Minor conflict: GitHub's text says "hourly", Khan says "immediately".
- **Current docs on limits:** 10 GB default, raisable up to 10 TB. Entries unused for 7 days are removed. Oldest-accessed entries are deleted first. Rate limits are 200 uploads/min and 1,500 downloads/min per repo, with `Retry-After` on excess. — [GitHub docs, dependency caching](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **Read-only cache for untrusted triggers (2026-06-26):**
  - Applies to events non-collaborators can trigger: `pull_request_target`, `issue_comment`, and `workflow_run` cascades from forks. They now get read-only cache tokens when running in the shared default-branch scope.
  - Writes are refused with a warning, and the job continues. Restores are unaffected.
  - Read-write triggers: `push`, `schedule`, `workflow_dispatch`, `repository_dispatch`, `delete`, `registry_package`, `page_build`, and any non-default-branch scope (`pull_request`, `release`).
  - Suggested workaround: a `push`-triggered workflow does the saves.
  - Source: [GitHub changelog 2026-06-26](https://github.blog/changelog/2026-06-26-read-only-actions-cache-for-untrusted-triggers/)
- **`cache-mode` (2026-09-10, GA on all plans):**
  - Values: `read` (restore only), `write` (restore + save), `write-only` (save, no restore), `none`.
  - Job-level settings override workflow-level. The cache service enforces the mode, so it is not an honor-system client flag.
  - Reusable workflows cannot exceed their caller's mode.
  - Declaring write on a low-trust event raises a warning annotation.
  - Source: [GitHub changelog 2026-09-10](https://github.blog/changelog/2026-09-10-control-github-actions-cache-access-with-cache-mode/)
  - The design was opened in May 2026 ([community discussion 194493](https://github.com/orgs/community/discussions/194493)). Khan pushed for `write-only` so a trusted branch can populate a cache without ever restoring one. Socket notes `none` suits "AI agent workflows that process untrusted issue or PR text." — [Socket](https://socket.dev/blog/github-actions-cache-mode)
- `ACTIONS_CACHE_MODE` is exposed only to JavaScript and Docker actions, not `run` steps. A skipped restore counts as a miss. A blocked save does not fail the step. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- Limits of `cache-mode`: it does not cover untrusted checkouts, package lifecycle scripts, or OIDC tokens minted inside the runner. — [Socket](https://socket.dev/blog/github-actions-cache-mode)
- `actions/setup-node` docs:
  - Publishing examples set `package-manager-cache: false` to cut poisoning risk: "a poisoned cache may expose credentials (including OIDC tokens) to attacker-controlled code."
  - Private-package installs use `npm ci --ignore-scripts` so install scripts can't read `NODE_AUTH_TOKEN`.
  - Automatic caching is on by default when `package.json` declares npm via `packageManager`.
  - Source: [setup-node advanced usage](https://github.com/actions/setup-node/blob/main/docs/advanced-usage.md)

### Inferences
- GitHub's final model, which maps directly onto agent sandboxes:
  - The cache service, not the client, enforces access.
  - The default mode follows the trust of the trigger.
  - `write-only` exists for "trusted warmer" jobs.
  - `none` exists for untrusted-text agents.
  - Mode is inherited and can only narrow.
- Growing a quota to 10 TB does not stop flushing: whoever can write can fill the cache to the limit. Quotas need to be per trust class, or trusted entries need pinning against eviction.

### Gaps
- No GitHub statement on whether cache-mode or read-only tokens also apply to self-hosted runners' local caches. Cacheract notes replacements still fire there.

## Branch scoping as a security control

### Takeaway
GitHub lets a run restore caches from its own branch, the default branch, and (for PRs) the base branch, but never from sibling or child branches or other tags. PR-created caches live under `refs/pull/N/merge`. This stops lateral contamination between feature branches and stops an untrusted PR from writing caches others consume. It does not protect the default branch from untrusted code that runs in the default-branch context.

### Cited Findings
- A run can restore from its own branch or the default branch. A PR run can also use its base branch, including in forks. Runs can't restore from child or sibling branches, or from a different tag. PR caches are scoped to `refs/pull/.../merge`, and only re-runs of that PR can restore them. Rationale: "Access restrictions provide cache isolation and security by creating a logical boundary between different branches or tags." — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- Lookup order: `key` then `restore-keys` in the current branch, then the same on the default branch. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- Don't cache secrets: anyone with read access can open a PR and read cache contents, and forks can read base-branch caches. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- Why the default branch is the weak point: `pull_request_target`, `issue_comment`, `schedule` and similar triggers run in the default-branch scope. Any untrusted code they execute (via injection, AI agents or dependencies) writes into the most-trusted namespace. — [Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/); [GitHub changelog 2026-06-26](https://github.blog/changelog/2026-06-26-read-only-actions-cache-for-untrusted-triggers/)

### Inferences
- The scoping rule is "read down the trust chain, write only to your own scope." A child reads a parent, a parent never reads a child, and siblings are isolated. For agent runs:
  - A run's writes go to a run-local or branch-local scope.
  - Promotion to the project-wide namespace is done only by a trusted producer, e.g. a job that builds from the base branch's lockfile without agent-authored code.
- Scoping by ref fails when the trust of the code that runs is decoupled from the ref, which is exactly the situation with agents: the ref is trusted, the executed code is not. Scope must key on the trust of the executed code, not only the branch name.

### Gaps
- GitHub publishes no rationale beyond "isolation and security."

## GitLab cache security

### Takeaway
GitLab separates caches for protected and unprotected refs by default by appending `-protected` / `-non_protected` to keys, chosen by the protection of the ref and the user's role. `cache:unprotect: true` deliberately removes that separation. Fallback keys, clear-cache semantics and a shared `cache.zip` per key carry their own risks.

### Cited Findings
- Protection suffixes depend on ref protection and role: protected `main` → `main-protected`. Unprotected `feature` → `feature-non_protected` for Developers but `feature-protected` for Maintainers. Tag pipelines use the tag's protection. `CACHE_FALLBACK_KEY` gets no suffix. GitLab calls separation "a security feature" and advises disabling it only if "all users with Developer role are highly trusted." — [GitLab docs, caching](https://docs.gitlab.com/ci/caching/)
- `cache:unprotect` (default `false`): "When set to `true`, users without access to protected branches can read and write to cache keys used by protected branches." — [GitLab CI YAML reference](https://docs.gitlab.com/ci/yaml/)
- `cache:policy` values: `pull-push` (default), `pull` (download only), `push` (upload only). `cache:when` values: `on_success` (default), `on_failure`, `always`. — [GitLab CI YAML reference](https://docs.gitlab.com/ci/yaml/)
- Up to five `fallback_keys` per cache, then `CACHE_FALLBACK_KEY`. Clearing the cache increments an internal `cache-<index>`, and old caches are not deleted. GitLab warns that clearing can make unpinned deps resolve to newer, unreviewed releases. — [GitLab docs, caching](https://docs.gitlab.com/ci/caching/)
- Jobs with the same key but different paths overwrite each other's `cache.zip` / S3 object. "Caching is an optimization, but it isn't guaranteed to always work." There are no documented atomicity or locking guarantees. — [GitLab docs, caching](https://docs.gitlab.com/ci/caching/)
- `cache:untracked: true` caches all untracked files, including those ignored by `.gitignore`. GitLab warns it "can create unexpectedly large caches." — [GitLab CI YAML reference](https://docs.gitlab.com/ci/yaml/)

### Inferences
- The role-dependent suffix is notable: a Maintainer's pipeline on an unprotected branch writes into the *protected* namespace. Trust is attributed to the actor, not the code. For agents, where the actor's trust says nothing about the code an agent executes, that would be the wrong axis.
- GitLab's `pull`/`push` policies are the same idea as GitHub's `read`/`write-only`, reached earlier and for performance, not security.

### Gaps
- I found no GitLab primary text on fork-MR cache behavior. Fork MR pipelines normally run in the fork project, so they use the fork's cache, but this was not verified. Note also that "Run pipelines in the parent project for fork MRs" changes that.

## Build-system remote caches: CREEP, signing, Bazel, Gradle, Go

### Takeaway
Content-addressed remote caches keyed on input hashes are poisoned "by construction": an untrusted build with the same inputs writes a malicious output under the correct key, and integrity checks pass. Signing (Turborepo HMAC) proves only that a key-holder wrote the entry, not that it was built honestly. The real control everywhere is restricting who can write.

### Cited Findings
- **CVE-2025-36852 "CREEP" (disclosed June 2025 by Nx):** a race in "first-to-cache-wins" bucket-based remote caches (S3/GCS/Azure). A PR build and a main build with identical inputs hash to the same slot. Whichever finishes first wins. The main build then gets a hit and promotes the PR's output. CVSS v4 9.4. Nx Cloud is not affected; DIY bucket caches likely are. — [NVD](https://nvd.nist.gov/vuln/detail/CVE-2025-36852); [Nx blog](https://nx.dev/blog/creep-vulnerability-build-cache-security); [Nx advisory](https://nx.app/files/cve-2025-06/)
- Nx's framing: "Same inputs. Same hash. Poisoned output." Poisoning happens "before any transit or storage security measures take effect," so encryption, access control on transport, and TLS don't help. Mitigation: isolate untrusted and trusted namespaces, don't implicitly trust cached artifacts, and record which branch or build produced an artifact. — [Nx advisory](https://nx.app/files/cve-2025-06/)
- Common mitigation guidance: PRs read but never write, or separate buckets per trust level. — [Nx blog](https://nx.dev/blog/creep-vulnerability-build-cache-security); [Rapid7 entry](https://www.rapid7.com/db/vulnerabilities/cve-2025-36852/)
- **Turborepo** signs artifacts with HMAC-SHA256 (`remoteCache.signature: true`, key in `TURBO_REMOTE_CACHE_SIGNATURE_KEY`). "Any artifacts that fail to verify will be ignored and treated as a cache miss." Logs are cached as artifacts, so whatever a build prints is cached too. — [Turborepo docs](https://turborepo.dev/docs/core-concepts/remote-caching)
- **Bazel:** a malicious CAS blob is mostly harmless unless action-cache metadata points to it, so action-cache write access is the critical privilege. Advice: restrict AC uploads to trusted writers (e.g. the remote-execution system), and give executors no external network access. — [christianfscott, "Action caches are more secure when they're readonly"](https://christianfscott-dot-com.pages.dev/bazel-readonly-action-cache); [bazel-discuss thread](https://groups.google.com/g/bazel-discuss/c/0005BAB_mlI)
  - A secondhand summary claims client flags like `--noremote_upload_local_results` can be bypassed, so server or network ACLs are required. — [engineered.at (summary)](https://engineered.at/articles/trusting-builds-with-bazel-remote-execution). Unverified against the original.
- **Gradle:** remote push is disabled by default. Common practice is CI-only push (developers pull). Stricter guidance: push from one canonical CI job on a trusted branch. — [Gradle "Securing the build tool"](https://docs.gradle.org/userguide/securing_build_tool.html); [Safeguard (practitioner blog)](https://www.safeguard.sh/resources/blog/gradle-remote-build-cache-who-should-push)
- **Go build cache:** a vendor blog claims the go command does not verify cache-entry integrity and trusts the filesystem, so anyone who can write `$GOCACHE` can overwrite compiled outputs. It suggests `GOCACHE=off` for high-assurance releases. — [Safeguard, Go build cache poisoning](https://safeguard.sh/resources/blog/go-build-cache-poisoning-risks). Unverified against Go docs.

### Inferences
- HMAC signing with a key every runner holds is worthless when the untrusted runner holds the key. Signing helps only if the signing key lives with the trusted writer, or with the cache service attesting "written by trusted run X."
- Since integrity checks cannot detect by-construction poisoning, record provenance per entry (writer run, trust class, ref, commit) and let consumers filter by it.

### Gaps
- No primary Go documentation on cache trust was found.
- No independent confirmation of which other products CREEP affects (Turborepo self-hosted, Gradle, Bazel) beyond Nx's general statement.

## Mitigations used in practice

### Takeaway
The mitigations that recur across GitHub, GitLab, Nx, Bazel, Gradle, PyPI and incident postmortems:

1. Untrusted runs get read-only (or no) cache.
2. Only trusted producers write shared entries; write-only warmers are acceptable.
3. Release or credential-holding builds never restore caches.
4. Namespaces are separate per trust level.
5. Keys are immutable and exact (lockfile hash).
6. Extraction is confined.
7. Provenance is recorded.

Signing and checksums are secondary.

### Cited Findings
- Read-only for untrusted runs: GitHub's 2026 defaults and `cache-mode: read`; GitLab `policy: pull`; Nx "PRs can read from cache but never write"; Bazel read-only action cache for clients. — [GitHub changelog 2026-06-26](https://github.blog/changelog/2026-06-26-read-only-actions-cache-for-untrusted-triggers/); [GitLab YAML](https://docs.gitlab.com/ci/yaml/); [Nx blog](https://nx.dev/blog/creep-vulnerability-build-cache-security); [christianfscott](https://christianfscott-dot-com.pages.dev/bazel-readonly-action-cache)
- Write-only trusted warmers: GitHub `cache-mode: write-only`; GitLab `policy: push`. — [GitHub changelog 2026-09-10](https://github.blog/changelog/2026-09-10-control-github-actions-cache-access-with-cache-mode/); [GitLab YAML](https://docs.gitlab.com/ci/yaml/)
- No cache in release builds:
  - Khan: "For release builds, integrity is more important than saving a few minutes of build time."
  - Cline removed `actions/cache` from publish workflows.
  - setup-node publishing examples set `package-manager-cache: false`.
  - PyPI advises against shared caches during build and release.
  - Sources: [Khan, Clinejection](https://adnanthekhan.com/posts/clinejection); [setup-node](https://github.com/actions/setup-node/blob/main/docs/advanced-usage.md); [PyPI](https://blog.pypi.org/posts/2024-12-11-ultralytics-attack-analysis/)
- Separate credentials and namespaces for non-production publishing (e.g. a dedicated `@cline/nightly` package), so a poisoned nightly cannot reach production tokens. — [Khan, Clinejection](https://adnanthekhan.com/posts/clinejection)
- Separate trust namespaces: GitLab protected/non_protected suffixes; Nx separate buckets. — [GitLab caching](https://docs.gitlab.com/ci/caching/); [Nx advisory](https://nx.app/files/cve-2025-06/)
- Immutable keys: "You cannot change the contents of an existing cache." Key on OS + arch + lockfile hash. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching); [setup-node](https://github.com/actions/setup-node/blob/main/docs/advanced-usage.md)
  - Immutability cuts both ways. A first-writer-wins immutable key is what CREEP exploits, and Cacheract predicts keys (from Dependabot PRs) so it can be first. — [Nx advisory](https://nx.app/files/cve-2025-06/); [Khan, Cacheract](https://adnanthekhan.com/2024/12/21/cacheract-the-monster-in-your-build-cache/)
- Confine extraction to the configured paths. Khan proposed this as GitHub's fix and acknowledged it may be breaking. — [Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)
- Signing: Turborepo HMAC verify-or-miss. — [Turborepo docs](https://turborepo.dev/docs/core-concepts/remote-caching)
- Suppress install scripts where credentials are present (`npm ci --ignore-scripts`). — [setup-node](https://github.com/actions/setup-node/blob/main/docs/advanced-usage.md)
- Detection and forensics:
  - Cacheract's indicator of compromise: a post-checkout step failing without output. — [Khan, Clinejection](https://adnanthekhan.com/posts/clinejection)
  - Gradle: `org.gradle.caching.debug=true` and cache-server write logs. — [Safeguard](https://safeguard.sh/resources/blog/gradle-build-cache-security-hardening)
  - Static analysis of workflows (zizmor). — [PyPI](https://blog.pypi.org/posts/2024-12-11-ultralytics-attack-analysis/)
  - CodeQL query for cache poisoning: [CodeQL](https://codeql.github.com/codeql-query-help/actions/actions-cache-poisoning-code-injection)
- Incident response: purge all entries. Poisoned entries "can persist for months." Re-release alone did not remove the Ultralytics backdoor. — [Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/); [Khan, Cacheract](https://adnanthekhan.com/2024/12/21/cacheract-the-monster-in-your-build-cache/)

### Inferences
Candidate safeguards for an agent-sandbox cache (one cache per project, untrusted agent code). These are my synthesis, not sourced practice:

- **Enforcement point.** Enforce mode at the cache service from the run's identity and trust class, never via an env var or flag inside the sandbox. GitHub notes `ACTIONS_CACHE_MODE` is not even visible to `run` steps.
- **Trust classes.** Untrusted agent runs restore from a trusted namespace and write only to a quarantine or branch-scoped namespace. Optionally, promote into the shared namespace by a trusted rebuild from the lockfile with scripts disabled.
- **Credentials.** Any run that holds publish or deploy credentials or repository write tokens either does not restore, or restores only trusted-namespace entries.
- **Eviction.** Quotas are per namespace, so an untrusted writer cannot evict trusted entries (defeats cache blasting).
- **Provenance.** Store writer run id, trust class, commit and lockfile hash with every entry. Expose purge-by-writer for incident response.
- **Tenant isolation.** Scope storage keys and credentials by project. No cross-project key can be expressed, so a guessed key cannot address another tenant.

### Gaps
- No public data on how often signed caches (Turborepo) caught real attacks.
- No published guidance specific to AI-agent sandboxes beyond Socket's note on `cache-mode: none` and Khan's Clinejection advice.

## Executables and scripts in caches: persistence across runs

### Takeaway
Caches that hold executable content (`node_modules` with `.bin` and lifecycle-script outputs, package-manager stores, action definitions, compiled objects) turn one compromise into persistent code execution in every later run that restores them. Self-propagating payloads re-poison new keys.

### Cited Findings
- Cacheract persists by overwriting an action's `action.yml` `post:` entry through tar `-P` extraction. It runs on every job that hits the entry and writes new poisoned entries for predicted keys. — [Khan, Cacheract](https://adnanthekhan.com/2024/12/21/cacheract-the-monster-in-your-build-cache/)
- `node_modules` caches carried the payload into the Cline nightly publish and the Angular renovate job. — [Khan, Clinejection](https://adnanthekhan.com/posts/clinejection); [Khan, Angular](https://adnanthekhan.com/posts/angular-compromise-through-dev-infra/)
- A malicious pnpm store was restored into TanStack's release workflow. — [InfoQ](https://infoq.com/news/2026/05/tanstack-supply-chain-attack)
- Overwritten `package.json` broke Angular CI. Overwritten build configs (goreleaser, Makefile) are named as targets. — [Khan 2024](https://adnanthekhan.com/2024/05/06/the-monsters-in-your-build-cache-github-actions-cache-poisoning/)
- Go `$GOCACHE` holds compiled outputs that are reportedly trusted without verification. — [Safeguard (unverified)](https://safeguard.sh/resources/blog/go-build-cache-poisoning-risks)
- Turborepo caches logs as artifacts, so secrets printed to stdout become cached content. — [Turborepo docs](https://turborepo.dev/docs/core-concepts/remote-caching)

### Inferences
- In a persistent workspace, git hooks (`.git/hooks`), `.envrc`, editor or tool config, and `node_modules/.bin` shims are the same class of risk. Their contents run implicitly on the next command. I found no incident specifically about cached git hooks; this is inference.
- Prefer caching download stores whose contents are verified against lockfile integrity hashes (npm `~/.npm` cacache, pnpm store) over materialized trees (`node_modules`, built outputs). The package manager re-checks integrity when it links from the store.
  - Caveat: TanStack shows a store cache was still exploitable. Store integrity checks protect only packages whose hashes are pinned in a lockfile the attacker didn't control, and do not cover the store's index or metadata. I did not verify how TanStack's payload bypassed pnpm's checks.

### Gaps
- No source quantifies pnpm or npm store integrity verification as a poisoning defense, or explains how the TanStack payload survived it.

## Performance: restoring large caches vs reinstalling; throughput, small files, compression

### Takeaway
Archive caches are bounded by network throughput (GitHub default around 100–160 MB/s on a 4-vCPU runner, much less on 2 vCPU) and by per-file archive or extract cost. For `node_modules`-style trees with tens of thousands of small files, several practitioners measured restoring the cache as slower than reinstalling from a package-manager cache. The consensus recommendation is to cache the download store, not `node_modules`.

### Cited Findings
- RunsOn benchmark (4 GB random file; save, delete, restore; medians of 2–7 runs; 102 runners, 11 providers). Throughputs below are derived from step times by me.
  - GitHub default `actions/cache` on 4-vCPU x64: restore 33 s (~121 MB/s), save 25 s (~160 MB/s).
  - 2 vCPU: restore 58 s (~69 MB/s).
  - 8 vCPU: restore 28 s (~143 MB/s).
  - Fastest third-party: RunsOn tmpfs, restore 5 s (~800 MB/s). Blacksmith, restore 10 s (~400 MB/s).
  - Source: [RunsOn benchmark](https://runs-on.com/benchmarks/github-actions-cache-performance/)
- Vendor claims: GitHub cache 100–150 MB/s, hosted runners ~1 Gbps NIC. Depot >1 GB/s with 4 upload / 8 download parallel streams (default 2). "The cache API itself can be flaky." — [Depot](https://depot.dev/blog/github-actions-cache)
  - Blacksmith: >400 MB/s vs ≤100 MB/s. — [Blacksmith](https://www.blacksmith.sh/blog/cache)
  - WarpBuild chart: 200 vs 50 MB/s. — [WarpBuild](https://warpbuild.com/products/ci/cache)
  - These are vendor numbers with inconsistent baselines.
- Restore vs reinstall:
  - Atlassian Pipelines user: `npm ci` alone ≈30 s; `npm ci` + caching deps ≈60 s; `npm install` + cache ≈20 s. — [Atlassian community](https://community.developer.atlassian.com/t/caching-and-installing-node-dependencies-in-pipeline/35659)
  - A Stack Overflow answer reports a 30–50% faster pipeline after *not* caching `node_modules`. — [SO mirror](https://kiwix.lema.org/stackoverflow.com_en_all_2023-11/questions/68729612/npm-and-ci-cache-vs-node-modules)
  - GitLab issues "Caching is very slow for Node.JS projects" and "Not caching node_modules is much faster than caching it" (no numbers in the issue bodies). — [gitlab-runner#1797](https://gitlab.com/gitlab-org/gitlab-runner/-/issues/1797); [gitlab-ce#46471](https://gitlab.com/gitlab-org/gitlab-ce/issues/46471)
- `npm ci` deletes any existing `node_modules`, so restoring `node_modules` and then running `npm ci` wastes the restore. actions/cache docs historically said caching `node_modules` is not recommended (breaks across Node versions, incompatible with `npm ci`). — [Matt Pocock, dev.to](https://dev.to/mattpocockuk/how-to-cache-nodemodules-in-github-actions-with-yarn-24eh)
- setup-node caches the global package cache, "not `node_modules`," which makes it reusable across Node versions. — [setup-node](https://github.com/actions/setup-node/blob/main/docs/advanced-usage.md)
- Anecdotal pnpm vs yarn on cached GitHub Actions: pnpm ±50 s (244 MB store cache) vs yarn 4 node-modules linker ±75 s (190 MB install cache). — [belgattitude gist](https://gist.github.com/belgattitude/0ecd26155b47e7be1be6163ecfbb0f0b)
- **Small files and compression (GitLab):**
  - fastzip with 100,000 small files on 4 cores: ~3x faster archiving, ~2x faster extraction. — [Qiita](https://qiita.com/ynott/items/0a0183994b5723124c23)
  - omnibus-gitlab: `CACHE_COMPRESSION_LEVEL=fastest` cut cache time from ~2m08s to ~1m38s, while the cache grew from 12.0 to 12.7 GB. — [omnibus-gitlab MR 8705](https://gitlab.com/gitlab-org/omnibus-gitlab/-/merge_requests/8705/commits)
  - gitlab-shell chose "fastest" (effectively no compression) because dependency downloads are already compressed. — [gitlab-shell MR 805](https://gitlab.com/gitlab-org/gitlab-shell/-/merge_requests/805)
  - Compression levels only apply with fastzip. — [gitlab-runner MR 2684](https://gitlab.com/gitlab-org/gitlab-runner/-/merge_requests/2684)
  - GitLab says shared runners (1 core, slow disks) are often the real bottleneck. — [gitlab-runner#1797](https://gitlab.com/gitlab-org/gitlab-runner/-/issues/1797)
  - A zipzstd format was added to the runner later. — [gitlab-runner MR 6892](https://gitlab.com/gitlab-org/gitlab-runner/-/merge_requests/6892)
  - fastzip bug: invalid datestamps in 14.8.1. — [gitlab-runner#28928](https://gitlab.com/gitlab-org/gitlab-runner/-/work_items/28928)
- **actions/cache uses zstd on Linux and macOS but gzip on Windows** because of bsdtar/libarchive issues and a bsdtar + zstd large-file bug. GNU tar + zstd on Windows shipped in 3.2.1 and was reverted in 3.2.2 (symlink issues), so the workaround is to put GNU tar on PATH. — [actions/cache tips & workarounds (mirror)](https://gitea.psi.ch/actions/cache/src/tag/v3.2.2/tips-and-workarounds.md); [billogram workarounds](https://github.com/billogram/github-actions-cache/blob/main/workarounds.md)

### Inferences
- At ~120 MB/s, a 1 GB archive costs ~8 s of transfer plus decompression and extraction. Extraction of a `node_modules` with 50k–200k files is often the larger cost on slow disks. Caching the compact, already-compressed store and letting the package manager hardlink or reflink from it (pnpm) avoids both.
- In an agent sandbox with local or near-local storage, a persistent volume or snapshot (no tar round-trip) beats a networked archive by an order of magnitude (cf. RunsOn tmpfs vs GitHub). The security controls above still apply to whatever that volume holds.
- Compression of already-compressed tarballs buys little. Prefer the fastest level or no compression.

### Gaps
- I found no controlled, reproducible public benchmark of `node_modules` cache vs `npm ci` with file counts.
- No source gave direct tar + zstd extraction throughput per file count. Everything above is end-to-end step time.

## Cache bloat, staleness, key strategy, hit-rate measurement

### Takeaway
Prefix `restore-keys` create rolling caches that are never compacted and grow with every dependency change. Exact lockfile-hash keys avoid bloat at the cost of a cold install on each lockfile change. Stale hits come from inputs missing from the key (env vars, untracked files, OS or arch), producing "works locally, fails in CI" or "FULL TURBO" on the wrong output.

### Cited Findings
- **Gleb Bahmutov's measurements:**
  - `~/.npm` was 84 KB for `debug`. After swapping to `morgan` with a carried-over cache it was 384 KB, holding both. An exact-key `morgan`-only cache was 288 KB.
  - His local `~/.npm` had reached 8.4 GB.
  - "Every new dependency only grows the cache." Prefix restore keys like `Linux-` still matched old caches after renaming.
  - Fix: exact key only, no `restore-keys`, bump a version prefix to discard the bloated cache.
  - Source: [Bahmutov](http://glebbahmutov.com/blog/do-not-let-npm-cache-snowball/)
- With multiple partial matches, `actions/cache` restores the most recently created one. `cache-hit` is `true` only on an exact match. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- The cache version includes `path` and compression tool. Cross-OS restores need `enableCrossOsArchive`. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- **Turborepo staleness:**
  - In loose env mode, a run with a different value of an undeclared env var shows "FULL TURBO" with the wrong output.
  - Strict mode (now the default) filters env to the declared `env`/`globalEnv`, making failures "much more likely" but not guaranteed.
  - Turborepo does not load `.env` files itself.
  - Run summaries diff why a hit or miss occurred.
  - Source: [Turborepo env docs](https://turborepo.dev/docs/crafting-your-repository/using-environment-variables)
  - A third-party report says gitignored `.env` edits can produce hits with old values. — [computingforgeeks](https://computingforgeeks.com/turborepo-cache-misses-environment-variables/) (unverified)
- GitLab: clearing the cache can make unpinned deps resolve to newer releases. Caches restore before artifacts, so overlapping paths get overwritten. — [GitLab caching](https://docs.gitlab.com/ci/caching/)
- `cache:key:files` (up to 10 files) hashes lockfiles. If no file exists the key is `default`, a silent shared key. — [GitLab YAML](https://docs.gitlab.com/ci/yaml/)
- Cache-hit observability: `actions/cache` reports `cache-hit` only for exact matches. A skipped restore under `cache-mode` counts as a miss. Blocked saves only warn. Hit rate must therefore be measured explicitly, not inferred from job success. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)

### Inferences
- Rolling caches also widen the poisoning surface: a broad prefix restore lets an attacker-written entry under any matching key be picked up as "most recent."
- Track exact-hit, partial-hit and miss rates separately, plus restore bytes and seconds against cold-install seconds per key. A partial-hit cache that grows forever can look "warm" while getting slower.

### Gaps
- I found no published industry benchmark of hit-rate measurement practice (e.g. Uber or Shopify figures). The suggested Uber/Shopify engineering-blog sources were not located within budget.

## Concurrency: two jobs saving the same key, torn writes, partial uploads, atomic commit

### Takeaway
GitHub's cache uses a reserve → upload → commit flow with immutable keys: the first reserver wins, concurrent savers get "Unable to reserve cache … another job may be creating this cache," and a save that dies between reserve and commit can block the key. GitLab gives no atomicity guarantee, and same-key jobs overwrite each other's archive. CREEP shows first-writer-wins is itself a security race.

### Cited Findings
- GitHub: "You cannot change the contents of an existing cache." There is no documented concurrent-save semantics. — [GitHub docs](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching)
- "Unable to reserve cache with key … another job may be creating this cache" is often not a true race but "a known issue when something breaks between reserving the cache and the final upload in the post cache step." It also appears when the key already exists. — [shivammathur/cache-extensions#22](https://github.com/shivammathur/cache-extensions/issues/22); [setup-python#826](https://github.com/actions/setup-python/issues/826)
- Once a key is written badly, actions/cache won't overwrite it, so the key stays unusable while the record exists. The fix is a version prefix. The error is silent: restore just reports not found and the workflow succeeds. — [Qiita write-up](https://qiita.com/HAZI/items/93c736bd55eef270421c)
- GitLab: same key, different paths → overwrite of one `cache.zip` / S3 object. No locking. Concurrent Docker executors use unique volume names, so local caches aren't shared. — [GitLab caching](https://docs.gitlab.com/ci/caching/)
- Downloads are segmented (fixed ~1 GB segments) and parallel streams are configurable. Depot found 4 upload / 8 download streams optimal. — [billogram workarounds](https://github.com/billogram/github-actions-cache/blob/main/workarounds.md); [Depot](https://depot.dev/blog/github-actions-cache)
- First-to-cache-wins between untrusted and trusted builds is the CREEP vulnerability. — [Nx advisory](https://nx.app/files/cve-2025-06/)
- RunsOn's benchmark restores immediately after save to test read-after-write consistency; providers without it would fail. — [RunsOn](https://runs-on.com/benchmarks/github-actions-cache-performance/)

### Inferences
- A robust commit protocol: upload to a unique temp object, verify size and digest, then atomically publish a small manifest (key → digest, writer, trust class) with compare-and-swap.
  - Reservations expire, so a crashed writer cannot block a key forever.
  - Readers resolve only committed manifests, which rules out torn reads.
- Decide explicitly what happens when two writers race the same key. Options: first-wins, but only within one trust class; trusted-overrides-untrusted; or content-addressed so identical bytes dedupe and differing bytes are flagged.

### Gaps
- No primary GitHub documentation of the v2 cache service's reserve/commit semantics or reservation timeout was found. The Depot reverse-engineering post did not cover it.
