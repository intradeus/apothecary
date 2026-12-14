<script lang="ts">
	import { t, th } from '$lib/i18n/index.svelte';
	// Workshop overview tab (DESIGN 7.7): live runs as on the desk, then a
	// read-only summary of the setup — repositories, commands, the
	// configuration defaults,
	// egress — each pane linking to its section of the setup form.
	import type { Configuration, ConfigurationDefault, Integration, Project, Run } from '$lib/domain';
	import { to } from '$lib/core/urls';
	import { stateTab } from '$lib/core/format';
	import { I } from '$lib/design/icons';
	import RunRow from '$lib/run/RunRow.svelte';
	import NewTicketLink from '$lib/tickets/NewTicketLink.svelte';

	let {
		project,
		integrations,
		configurations,
		defaults,
		runs
	}: {
		project: Project;
		integrations: Integration[] | null;
		configurations: Configuration[] | null;
		/** What each kind of start opens on; null while loading. */
		defaults: ConfigurationDefault[] | null;
		runs: Run[];
	} = $props();

	const live = $derived(
		runs
			.filter((r) => stateTab[r.state] === 'active')
			.sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
	);
	const finished = $derived(
		runs
			.filter((r) => stateTab[r.state] === 'finished' && !r.archivedAt)
			.sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
			.slice(0, 4)
	);

	const commands = $derived(
		Object.entries(project.commands).sort(([a], [b]) => a.localeCompare(b))
	);
	const defaultLabel = (d: ConfigurationDefault) => {
		const kind = t(`workshop.overview.kind.${d.kind}`);
		return d.type ? `${kind} · ${d.type}` : kind;
	};

	const deny = $derived(project.workspace.egressMode === 'deny');
	const domains = $derived(
		deny ? (project.workspace.deniedDomains ?? []) : (project.workspace.extraDomains ?? [])
	);
	const blocked = $derived(project.workspace.blockedDomains ?? []);
	let showAll = $state(false);
	const CAP = 18;

	const intName = (id: string) => integrations?.find((i) => i.id === id)?.name ?? '…';
	const editor = $derived(project.workspace.editor);
	const editorBits = $derived(
		[
			editor?.theme,
			editor?.fontSize ? t('workshop.overview.editorFont', { size: editor.fontSize }) : '',
			editor?.tabSize ? t('workshop.overview.editorTab', { size: editor.tabSize }) : '',
			editor?.formatOnSave ? t('workshop.overview.editorFormat') : '',
			editor?.wordWrap ? t('workshop.overview.editorWrap') : '',
			editor?.trustWorkspace ? t('workshop.overview.editorTrusted') : ''
		].filter(Boolean)
	);
	const settings = (anchor: string) => `${to.workshopSettings(project.id)}#${anchor}`;
</script>

<div class="ov">
	<div class="col">
		<section class="glass pane">
			<div class="pane-head">
				<h2>{live.length ? t('workshop.overview.brewing') : t('workshop.overview.shelf')}</h2>
				{#if live.length}<span class="count">{live.length}</span>{/if}
				<span class="spacer"></span>
				<a class="small muted" href={to.workshop(project.id, 'runs')}
					>{t('workshop.overview.allRuns')} {I.forward}</a
				>
			</div>
			{#each live as r (r.id)}<RunRow run={r} />{/each}
			{#if !live.length}
				<div class="pane-body row">
					<span class="muted small">{t('workshop.overview.runsStart')}</span>
					<NewTicketLink {project} label={t('workshop.overview.newTicket')} cls="btn-sm" />
				</div>
			{/if}
			{#if finished.length}
				<div class="pane-sub fin">{t('workshop.overview.recent')}</div>
				{#each finished as r (r.id)}<RunRow run={r} variant="finished" />{/each}
			{/if}
		</section>

		<section class="glass pane">
			<div class="pane-head">
				<h2>{t('workshop.overview.repos')}</h2>
				<span class="count">{1 + (project.repos?.length ?? 0)}</span>
				<span class="spacer"></span>
				<a class="small muted" href={settings('repository')}>{t('workshop.overview.edit')}</a>
			</div>
			<div class="pane-body col">
				<div class="repo">
					<span class="mono nm"
						>{t('workshop.overview.repoName')}
						<span class="hue-brand" title={t('workshop.overview.primary')}>{I.star}</span></span
					>
					<span class="truncate mono url" title={project.repo.url}>{project.repo.url}</span>
					<span class="mono muted">{I.branch} {project.repo.defaultBranch}</span>
				</div>
				<dl class="kv">
					<dt>{t('workshop.overview.locator')}</dt>
					<dd class="mono">{project.repo.locator || '—'}</dd>
					<dt>{t('workshop.overview.guide')}</dt>
					<dd class="mono">{project.repo.agentsMdPath || '—'}</dd>
					<dt>{t('workshop.overview.repoAccount')}</dt>
					<dd>{intName(project.repoAccountId)}</dd>
				</dl>
				{#each project.repos ?? [] as r (r.name)}
					<div class="repo">
						<span class="mono nm">{r.name}</span>
						<span class="truncate mono url" title={r.url}>{r.url}</span>
						<span class="mono muted"
							>{I.branch}
							{r.defaultBranch}{#if !r.locator}
								<span class="pill sm tint-muted">{t('workshop.overview.readOnly')}</span>{/if}</span
						>
					</div>
				{/each}
			</div>
			{#if project.repos?.length}
				<div class="pane-foot wide-only">
					<span>{@html th('workshop.overview.clonedTo')}</span>
				</div>
			{/if}
		</section>
	</div>

	<div class="col">
		<section class="glass pane">
			<div class="pane-head">
				<h2>{t('workshop.overview.commands')}</h2>
				<span class="count">{commands.length}</span>
				<span class="spacer"></span>
				<a class="small muted" href={settings('workshop')}>{t('workshop.overview.edit')}</a>
			</div>
			{#if commands.length}
				<div class="pane-body">
					<dl class="kv cmds">
						{#each commands as [k, v] (k)}
							<dt class="mono">{k}</dt>
							<dd><code class="script">{v}</code></dd>
						{/each}
					</dl>
				</div>
				<div class="pane-foot wide-only">
					<span>{@html th('workshop.overview.commandsNote')}</span>
				</div>
			{:else}
				<p class="pane-body lede">
					{@html th('workshop.overview.noCommands')}
				</p>
			{/if}
		</section>

		<section class="glass pane">
			<div class="pane-head">
				<h2>{t('workshop.overview.defaults')}</h2>
				<span class="spacer"></span>
				<a class="small muted" href={to.workshop(project.id, 'configurations')}
					>{t('workshop.overview.configurationsCount', { count: configurations?.length ?? 0 })}
					{I.forward}</a
				>
			</div>
			{#if defaults === null}
				<div class="pane-body faint small">…</div>
			{:else if defaults.length}
				<div class="pane-body">
					<dl class="kv">
						{#each defaults as d (`${d.kind}/${d.type}`)}
							<dt>{defaultLabel(d)}</dt>
							<dd class="row fl">
								<span class="tag">{d.configurationName}</span>
								{#if d.problem}<span class="pill sm tint-warning" title={d.problem}
										>{t('workshop.overview.defaultProblem')}</span
									>{/if}
							</dd>
						{/each}
					</dl>
				</div>
				<div class="pane-foot wide-only">
					<span>{t('workshop.overview.unlessPicked')}</span>
				</div>
			{:else}
				<div class="pane-body col">
					<p class="lede">
						{configurations?.length
							? t('workshop.overview.noDefaults')
							: t('workshop.overview.noConfigurations')}
					</p>
					<a class="btn btn-sm" href={to.workshop(project.id, 'configurations')}
						>{t('workshop.overview.toConfigurations')} {I.forward}</a
					>
				</div>
			{/if}
		</section>

		<section class="glass pane">
			<div class="pane-head">
				<h2>{t('workshop.overview.egress')}</h2>
				<span class="pill {deny ? 'tint-warning' : 'tint-success'}"
					>{deny ? t('workshop.overview.denylist') : t('workshop.overview.allowlist')}</span
				>
				<span class="spacer"></span>
				<a class="small muted" href={settings('workspace')}>{t('workshop.overview.edit')}</a>
			</div>
			<div class="pane-body col">
				<p class="lede wide-only">
					{deny ? t('workshop.overview.denyLede') : t('workshop.overview.allowLede')}
				</p>
				{#if domains.length}
					<div class="chips">
						{#each showAll ? domains : domains.slice(0, CAP) as d (d)}
							<span class="pill sm mono {deny ? 'tint-danger' : 'tint-muted'}">{d}</span>
						{/each}
						{#if domains.length > CAP}
							<button class="btn-ghost btn-sm" onclick={() => (showAll = !showAll)}
								>{showAll
									? t('workshop.overview.showLess')
									: t('workshop.overview.more', { count: domains.length - CAP })}</button
							>
						{/if}
					</div>
				{:else}
					<div class="faint small">
						{deny ? t('workshop.overview.nothingBlocked') : t('workshop.overview.noExtraHosts')}
					</div>
				{/if}
				{#if blocked.length}
					<div class="caption">{t('workshop.overview.forceBlocked')}</div>
					<div class="chips">
						{#each blocked as d (d)}<span class="pill sm mono tint-danger">{d}</span>{/each}
					</div>
				{/if}
			</div>
		</section>

		<section class="glass pane">
			<div class="pane-head">
				<h2>{t('workshop.overview.workspace')}</h2>
				<span class="spacer"></span>
				<a class="small muted" href={settings('workspace')}>{t('workshop.overview.edit')}</a>
			</div>
			<div class="pane-body">
				<dl class="kv">
					<dt>{t('workshop.overview.harnesses')}</dt>
					<dd>{(project.harnessIds ?? []).map(intName).join(', ') || '—'}</dd>
					<dt>{t('workshop.overview.docker')}</dt>
					<dd>
						{project.workspace.docker ? t('workshop.overview.on') : t('workshop.overview.off')}
					</dd>
					<dt>{t('workshop.overview.extensions')}</dt>
					<dd class="mono">{(project.workspace.codeServerExtensions ?? []).join(', ') || '—'}</dd>
					<dt>{t('workshop.overview.editor')}</dt>
					<dd>{editorBits.join(' · ') || t('workshop.overview.editorDefaults')}</dd>
				</dl>
			</div>
		</section>
	</div>
</div>

<style>
	.ov {
		display: grid;
		grid-template-columns: minmax(0, 1.05fr) minmax(0, 1fr);
		gap: 12px;
		align-items: start;
	}
	.ov > .col {
		gap: 12px;
		min-width: 0;
	}
	.fin {
		border-top: 1px solid var(--glass-line);
	}
	dl.kv {
		--k: 130px;
	}
	.repo {
		display: grid;
		grid-template-columns: 130px minmax(0, 1fr) auto;
		gap: 12px;
		align-items: center;
		font-size: var(--fs-label);
	}
	.nm {
		font-weight: 600;
	}
	.url {
		font-size: var(--fs-meta);
		color: var(--text-muted);
	}
	.cmds {
		--k: 120px;
		row-gap: 8px;
	}
	.cmds > dt {
		display: flex;
		align-items: center;
		gap: 6px;
		color: var(--text);
		font-weight: 600;
	}
	.script {
		display: block;
		white-space: pre-wrap;
		word-break: break-word;
		font-size: var(--fs-help);
	}
	.fl {
		gap: 8px;
		font-size: var(--fs-ui);
	}
	@media (max-width: 1180px) {
		.ov {
			grid-template-columns: minmax(0, 1fr);
		}
	}
	/* A phone: a repository is its name and branch, its URL on the line
	   under them (two columns, not three). */
	@media (max-width: 760px) {
		.repo {
			grid-template-columns: minmax(0, 1fr) auto;
			row-gap: 2px;
		}
		.url {
			grid-column: 1 / -1;
			grid-row: 2;
		}
	}
	/* A finger: a pane's corner link is a target, not a word. */
	@media (pointer: coarse) {
		.pane-head > a {
			display: inline-flex;
			align-items: center;
			min-height: var(--hit-sm);
		}
	}
</style>
