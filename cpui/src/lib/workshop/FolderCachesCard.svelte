<script lang="ts">
	// The workshop's cached folders, as its gateway keeps them: each one's
	// size, the run and commit that last saved it, and how often a run found
	// it. A cache that does not pay (rarely hit, large) is worth dropping in
	// the settings; one that went stale is cleared here, and the next clean
	// run saves it afresh.
	import { onMount } from 'svelte';
	import { api } from '$lib/api';
	import { errorMessage } from '$lib/core/errors';
	import { ago, fmtAbs, fmtBytes } from '$lib/core/format';
	import { to } from '$lib/core/urls';
	import {
		hitRate,
		projectCan,
		summarizeCaches,
		type CacheSummary,
		type FolderCaches,
		type Project
	} from '$lib/domain';
	import { t, th } from '$lib/i18n/index.svelte';
	import { confirmDialog } from '$lib/ui/confirm.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import { viewport } from '$lib/ui/viewport.svelte';

	let { project }: { project: Project } = $props();

	const canWrite = $derived(projectCan(project, 'project:write'));
	const deny = $derived(canWrite ? undefined : t('common.needsPermission'));

	/** null: this provisioner keeps no cached folders. */
	let kept = $state<FolderCaches | null>(null);
	let loaded = $state(false);
	let error = $state('');
	/** The cache being cleared ('' all of them), or null. */
	let clearing = $state<string | null>(null);

	const rows = $derived(project.workspace.caches ?? []);
	const caches = $derived<CacheSummary[]>(summarizeCaches(rows, kept));

	async function load() {
		try {
			kept = await api.projects.folderCaches(project.id);
			error = '';
		} catch (e) {
			error = errorMessage(e);
		}
		loaded = true;
	}

	async function clear(name: string) {
		const ok = await confirmDialog({
			title: name
				? t('workshop.health.folderConfirmOne', { name })
				: t('workshop.health.folderConfirmAll'),
			body: th('workshop.health.folderConfirmBody'),
			action: t('workshop.health.confirmAction')
		});
		if (!ok) return;
		clearing = name;
		error = '';
		try {
			await api.projects.clearFolderCache(project.id, name || undefined);
			await load();
			toast(t('workshop.health.folderCleared'));
		} catch (e) {
			error = errorMessage(e);
		} finally {
			clearing = null;
		}
	}

	function rate(s: CacheSummary): string {
		const r = hitRate(s);
		return r === null
			? t('workshop.health.folderNoReads')
			: t('workshop.health.folderRate', {
					rate: Math.round(r * 100),
					hits: s.hits,
					reads: s.hits + s.misses
				});
	}

	onMount(() => {
		void load();
	});
</script>

<section class="glass pane wide">
	<div class="pane-head">
		<h2>{t('workshop.health.folders')}</h2>
		{#if kept?.available && kept.bytes}<span class="pill tint-success">{fmtBytes(kept.bytes)}</span
			>{/if}
		<span class="spacer"></span>
		{#if kept?.caches.length}
			<button
				class="btn-danger btn-sm"
				onclick={() => clear('')}
				aria-busy={clearing === ''}
				disabled={!canWrite || clearing !== null}
				title={deny}>{t('workshop.health.folderClearAll')}</button
			>
		{/if}
	</div>
	<div class="pane-body col">
		<p class="lede wide-only">{@html th('workshop.health.foldersLede')}</p>
		{#if error}<ErrorCard
				cause={t('workshop.health.foldersFailed')}
				detail={error}
				onretry={load}
			/>{/if}
		{#if !loaded}
			<Skeleton lines={2} />
		{:else if loaded && kept === null && !error}
			<EmptyState
				inline
				title={t('workshop.health.noFoldersTitle')}
				text={t('workshop.health.noFoldersText')}
			/>
		{:else if !caches.length}
			<EmptyState
				inline
				title={t('workshop.health.foldersNoneTitle')}
				text={t('workshop.health.foldersNoneText')}
			/>
		{:else}
			<table class="fc">
				<thead>
					<tr>
						<th>{t('workshop.health.folderName')}</th>
						<th class="wide-only">{t('workshop.health.folderSize')}</th>
						<th class="wide-only">{t('workshop.health.folderSaved')}</th>
						<th class="wide-only">{t('workshop.health.folderHits')}</th>
						<th><span class="sr-only">{t('workshop.health.folderActions')}</span></th>
					</tr>
				</thead>
				<tbody>
					{#each caches as c (c.name)}
						<tr>
							<td>
								<div class="mono">{c.name}</div>
								<div class="mono faint small">
									{c.path || t('workshop.health.folderNoLongerNamed')}
								</div>
								<!-- A phone has two columns: the folder (and its size) and Clear. -->
								{#if viewport.phone}
									<div class="small">
										{#if c.saved}<span class="mono">{fmtBytes(c.bytes)}</span>{:else}<span
												class="faint">{t('workshop.health.folderNotSaved')}</span
											>{/if}
									</div>
								{/if}
							</td>
							<td class="wide-only">
								{#if c.saved}
									<div class="mono">{fmtBytes(c.bytes)}</div>
									<div class="faint small">
										{t('workshop.health.folderUnpacked', {
											size: fmtBytes(c.unpacked),
											files: c.files
										})}
									</div>
								{:else}
									<span class="faint">{t('workshop.health.folderNotSaved')}</span>
								{/if}
							</td>
							<td class="wide-only">
								{#if c.saved && c.savedAt}
									<div title={fmtAbs(c.savedAt)}>{ago(c.savedAt)}</div>
									<div class="faint small">
										{#if c.commit}<span class="mono">{c.commit.slice(0, 8)}</span>{/if}
										{#if c.run}<a href={to.run(c.run)}>{t('workshop.health.folderRun')}</a>{/if}
										{#if c.arches.length > 1}<span>{c.arches.join(', ')}</span>{/if}
									</div>
								{:else}
									<span class="faint">—</span>
								{/if}
							</td>
							<td class="wide-only">
								<div>{rate(c)}</div>
								{#if c.usedAt}<div class="faint small" title={fmtAbs(c.usedAt)}>
										{t('workshop.health.folderUsed', { ago: ago(c.usedAt) })}
									</div>{/if}
							</td>
							<td class="act">
								{#if c.saved}
									<button
										class="btn-sm"
										onclick={() => clear(c.name)}
										aria-busy={clearing === c.name}
										disabled={!canWrite || clearing !== null}
										title={deny}
										aria-label={t('workshop.health.folderClear', { name: c.name })}
										>{t('workshop.health.clear')}</button
									>
								{/if}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		{/if}
	</div>
</section>

<style>
	.fc {
		width: 100%;
	}
	.fc th {
		text-align: left;
		font-size: var(--fs-help);
		color: var(--text-muted);
		font-weight: 500;
	}
	.fc td {
		vertical-align: top;
	}
	.fc td.act {
		text-align: right;
		width: 1%;
	}
</style>
