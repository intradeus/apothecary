<script lang="ts">
	// Every workshop's merge requests — the other thing runs start on,
	// beside tickets — read from each repository (DESIGN 7.6): open ones on
	// All, what the active view asks for on a view. The filters and the
	// search (debounced, in place of the view's text) go to each repository
	// host as its own query; one a host could not apply is named above the
	// list. A row opens the merge request's page, where a run is started on
	// it. A repository that will not answer says so above the rest, which
	// still show. Read again every thirty seconds while the tab is visible.
	// A host may end each row with an action of its own (a workshop's Start).
	import { untrack, type Snippet } from 'svelte';
	import { errorMessage } from '$lib/core/errors';
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import { ago, fmtAbs } from '$lib/core/format';
	import { to } from '$lib/core/urls';
	import type { MergeRequestRow } from '$lib/domain';
	import {
		filtersEmpty,
		mrParams,
		type MRFilterParams,
		type Unapplied,
		type ViewFilters
	} from '$lib/domain/view';
	import { t } from '$lib/i18n/index.svelte';
	import Callout from '$lib/ui/Callout.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import StatusChip from '$lib/ui/StatusChip.svelte';
	import UnappliedNotice from '$lib/views/UnappliedNotice.svelte';
	import MrMeta from './MrMeta.svelte';

	let {
		projectId = '',
		viewFilters = {},
		query = '',
		count = $bindable(0),
		onclear,
		action
	}: {
		/** Only this workshop's, when set. */
		projectId?: string;
		/** The active view's filters; none on All (the open ones). Its repo
		 *  keeps to that repository of each workshop read. */
		viewFilters?: ViewFilters;
		/** The search box: sent to the repository host once typing pauses. */
		query?: string;
		/** How many the list shows (for the header). */
		count?: number;
		/** Clears the search and the filter, from the "no match" state. */
		onclear?: () => void;
		/** A last column of the host's on each row: that row's own action. */
		action?: Snippet<[{ projectId: string; repo: string; row: MergeRequestRow }]>;
	} = $props();

	/** The primary checkout's name; the API takes it as no repo at all. */
	const PRIMARY = 'repo';
	/** One repository read: a workshop's checkout, '' its primary. */
	type Source = { projectId: string; repo: string };
	type Item = Source & { row: MergeRequestRow };
	let items = $state<Item[] | null>(null);
	let failures = $state<(Source & { error: string })[]>([]);
	let warnings = $state<Unapplied[]>([]);
	let searched = $state('');
	// A later read wins: an earlier answer landing after it is dropped.
	let seq = 0;

	const ready = $derived(fleet.updatedAt !== null);
	const onlyRepo = $derived(viewFilters.repo === PRIMARY ? '' : (viewFilters.repo ?? null));
	const inScope = $derived(fleet.projects.filter((p) => !projectId || p.id === projectId));
	// The workshops that no longer have the repository the view names
	// (removed or renamed since it was saved): each is read as if the view
	// named none, and the notice says so; the view itself is left as saved.
	const repoGone = $derived(
		onlyRepo ? inScope.filter((p) => !p.repos.some((r) => r.name === onlyRepo)) : []
	);
	// Every published repository of each workshop in scope (one without a
	// locator has no merge requests), or the one the view names.
	const sources = $derived<Source[]>(
		inScope.flatMap((p) =>
			onlyRepo !== null && !repoGone.includes(p)
				? [{ projectId: p.id, repo: onlyRepo }]
				: [
						{ projectId: p.id, repo: '' },
						...p.repos.filter((r) => r.locator).map((r) => ({ projectId: p.id, repo: r.name }))
					]
		)
	);
	const params = $derived(mrParams({ ...viewFilters, text: searched || viewFilters.text }));
	// What is read, as a value: the same sources and query read nothing new.
	const asked = $derived(JSON.stringify([sources, params]));
	const filtered = $derived(!!searched || !filtersEmpty('merge_requests', viewFilters));

	async function load(src: Source[], p: MRFilterParams) {
		const mine = ++seq;
		const read = await Promise.allSettled(
			src.map((s) => api.projects.mergeRequestList(s.projectId, s.repo || undefined, p))
		);
		if (mine !== seq) return;
		const got: Item[] = [];
		const failed: typeof failures = [];
		const said = new Map<string, Unapplied>();
		read.forEach((r, i) => {
			if (r.status === 'fulfilled') {
				got.push(...r.value.mrs.map((row) => ({ ...src[i], row })));
				for (const w of r.value.warnings) said.set(`${w.filter}\n${w.reason}`, w);
			} else failed.push({ ...src[i], error: errorMessage(r.reason) });
		});
		items = got;
		failures = failed;
		warnings = [...said.values()];
	}
	/** Reads the list again, as it is: for a host that changed it (a run started). */
	export function reload() {
		return untrack(() => load(sources, params));
	}

	// The search goes out once typing pauses, not on every key.
	$effect(() => {
		const s = query.trim();
		if (s === searched) return;
		const timer = setTimeout(() => (searched = s), 300);
		return () => clearTimeout(timer);
	});

	// A new query shows nothing of the last one's (its rows, failures and
	// warnings) until it answers; the periodic read of the same query
	// leaves the list as it is until then.
	$effect(() => {
		void asked;
		if (!ready) return;
		items = null;
		failures = [];
		warnings = [];
		void reload();
		const timer = setInterval(() => !document.hidden && reload(), 30_000);
		return () => clearInterval(timer);
	});

	const shown = $derived(items ?? []);
	$effect(() => {
		count = shown.length;
	});
	const failureName = (f: Source) =>
		f.repo
			? t('filters.mrs.loadErrorRepo', { workshop: fleet.projectName(f.projectId), repo: f.repo })
			: t('page.mr.loadError', { workshop: fleet.projectName(f.projectId) });
</script>

{#if ready && repoGone.length}
	<Callout hue="warning">
		{t('filters.repoGone', {
			repo: onlyRepo ?? '',
			workshops: repoGone.map((p) => p.name).join(', ')
		})}
	</Callout>
{/if}
{#each failures as f (`${f.projectId}/${f.repo}`)}
	<ErrorCard cause={failureName(f)} detail={f.error} onretry={reload} />
{/each}
<UnappliedNotice {warnings} />

{#if items === null}
	<Skeleton pane lines={6} />
{:else if shown.length === 0 && filtered}
	<EmptyState compact title={t('page.mr.noMatch')} text={t('page.mr.noMatchText')}>
		{#if onclear}<button onclick={onclear}>{t('page.tickets.clearFilters')}</button>{/if}
	</EmptyState>
{:else if shown.length === 0}
	{#if !failures.length}
		<EmptyState title={t('page.mr.empty')} text={t('page.mr.emptyText')} />
	{/if}
{:else}
	<section class="pane">
		<div class="rows">
			<div class="r head" class:all={!projectId} class:act={!!action}>
				<span>{t('workshop.mrs.colMR')}</span>
				{#if !projectId}<span class="wide-only">{t('page.mr.colWorkshop')}</span>{/if}
				<span class="wide-only">{t('workshop.mrs.colBranch')}</span>
				<span>{t('workshop.mrs.colRuns')}</span>
				{#if action}<span></span>{/if}
			</div>
			{#each shown as { projectId: pid, repo, row } (`${pid}/${repo}/${row.mr.iid}`)}
				<div class="r" class:all={!projectId} class:act={!!action}>
					<span class="mr">
						<a class="linklike truncate" href={to.mergeRequest(pid, row.mr.iid, repo || undefined)}
							><span class="mono faint wide-only">!{row.mr.iid}</span> {row.mr.title}</a
						>
						<MrMeta {row} />
					</span>
					{#if !projectId}
						<a class="linklike small truncate wide-only" href={to.workshop(pid, 'mrs')}
							>{fleet.projectName(pid)}</a
						>
					{/if}
					<!-- The source gives way: the target is what a reviewer reads. -->
					<span
						class="mono small br wide-only"
						title="{repo ? `${repo}: ` : ''}{row.mr.source} → {row.mr.target}"
						><span class="truncate">{repo ? `${repo}: ` : ''}{row.mr.source}</span><span class="tgt"
							>→ {row.mr.target}</span
						></span
					>
					<span class="small last">
						{#if row.run}
							<a href={to.run(row.run.id)} class="linklike" title={fmtAbs(row.run.createdAt)}
								><StatusChip state={row.run.state} archived={row.run.archived} size="sm" /></a
							>
							<span class="faint truncate wide-only">{row.run.flow} · {ago(row.run.createdAt)}</span
							>
						{:else}
							<span class="faint">{t('workshop.mrs.noRun')}</span>
						{/if}
					</span>
					{#if action}
						<span class="acts">{@render action({ projectId: pid, repo, row })}</span>
					{/if}
				</div>
			{/each}
		</div>
	</section>
{/if}

<style>
	.br {
		display: flex;
		gap: 5px;
		min-width: 0;
	}
	.tgt {
		flex: none;
	}
	.r {
		grid-template-columns: minmax(0, 1.6fr) minmax(0, 1fr) minmax(0, 1.2fr);
	}
	.r.all {
		grid-template-columns: minmax(0, 1.6fr) minmax(0, 0.7fr) minmax(0, 1fr) minmax(0, 1.2fr);
	}
	.r.act {
		grid-template-columns: minmax(0, 1.6fr) minmax(0, 1fr) minmax(0, 1.2fr) auto;
	}
	.r.all.act {
		grid-template-columns: minmax(0, 1.6fr) minmax(0, 0.7fr) minmax(0, 1fr) minmax(0, 1.2fr) auto;
	}
	.mr {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}
	.truncate {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.last {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}
	.acts {
		display: flex;
		justify-content: flex-end;
	}
	/* A phone: the merge request and its run's state, the rest .wide-only;
	   a host's action beside both, the run's state then under the title. */
	@media (max-width: 760px) {
		.r,
		.r.all,
		.r.act,
		.r.all.act {
			grid-template-columns: minmax(0, 1fr) auto;
		}
		.r.act {
			row-gap: 4px;
		}
		/* Its columns are gone; the rows say what they are. */
		.head.act {
			display: none;
		}
		.act .mr {
			grid-column: 1;
			grid-row: 1;
		}
		.act .last {
			grid-column: 1;
			grid-row: 2;
		}
		.acts {
			grid-column: 2;
			grid-row: 1 / span 2;
			align-self: center;
		}
	}
</style>
