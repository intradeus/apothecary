<script lang="ts">
	// The workshop's cached folders: rows `name:path`, like a named Docker
	// volume, each with a maximum size. Each run restores them before its
	// setup; a clean run saves them after it. A preset fills rows the person
	// then confirms by saving; nothing is ever picked for them.
	import {
		CACHE_PRESETS,
		cacheFolderIssues,
		presetAdded,
		withPreset,
		type CacheFolderConfig,
		type CachePreset
	} from '$lib/domain';
	import { I } from '$lib/design/icons';
	import { t, th } from '$lib/i18n/index.svelte';

	let { rows = $bindable() }: { rows: CacheFolderConfig[] } = $props();

	const issues = $derived(cacheFolderIssues(rows));

	function add() {
		rows = [...rows, { name: '', path: '', maxSize: '' }];
	}
	function remove(i: number) {
		rows = rows.filter((_, j) => j !== i);
	}
	function addPreset(p: CachePreset) {
		rows = withPreset(rows, p);
	}
</script>

<div class="row">
	<h3>{t('form.project.caches')}</h3>
	<span class="count">{rows.length}</span>
	<span class="spacer"></span>
	<button type="button" class="btn-sm" onclick={add}>{I.add} {t('form.project.cachesAdd')}</button>
</div>
<div class="help">{@html th('form.project.cachesHelp')}</div>
<div class="presets" role="group" aria-label={t('form.project.cachesPresets')}>
	<span class="help">{t('form.project.cachesPresets')}</span>
	{#each CACHE_PRESETS as p (p.id)}
		<button
			type="button"
			class="btn-sm"
			disabled={presetAdded(rows, p)}
			title={p.rows.map((r) => `${r.name}:${r.path}`).join(', ')}
			onclick={() => addPreset(p)}>{I.add} {p.label}</button
		>
	{/each}
</div>
{#if rows.length}
	<table class="cf form-dense">
		<tbody>
			{#each rows as r, i (i)}
				{@const label = r.name.trim() || t('form.project.cacheUnnamed')}
				<tr>
					<td
						><input
							class="mono"
							bind:value={r.name}
							placeholder="pnpm-store"
							aria-label={t('form.project.cacheName')}
							aria-invalid={issues[i] === 'name' || issues[i] === 'duplicate'}
							spellcheck="false"
							autocomplete="off"
							autocapitalize="off"
						/></td
					>
					<td class="sep" aria-hidden="true">:</td>
					<td
						><input
							class="mono"
							bind:value={r.path}
							placeholder="~/.local/share/pnpm/store"
							aria-label={t('form.project.cachePath', { name: label })}
							aria-invalid={issues[i] === 'path'}
							spellcheck="false"
							autocomplete="off"
							autocapitalize="off"
						/></td
					>
					<td class="size"
						><input
							class="mono"
							bind:value={r.maxSize}
							placeholder="4GiB"
							aria-label={t('form.project.cacheMaxSize', { name: label })}
							aria-invalid={issues[i] === 'size'}
							spellcheck="false"
							autocomplete="off"
							autocapitalize="off"
						/></td
					>
					<td
						><button
							type="button"
							class="btn-icon"
							onclick={() => remove(i)}
							aria-label={t('form.project.cacheRemove', { name: label })}>{I.close}</button
						></td
					>
				</tr>
				{#if issues[i]}
					<tr class="issue">
						<td colspan="5"
							><div class="error small">{t(`form.project.cacheIssue.${issues[i]}`)}</div></td
						>
					</tr>
				{/if}
			{/each}
		</tbody>
	</table>
	<div class="help">{t('form.project.cachesSpace')}</div>
{/if}

<style>
	.presets {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 4px 6px;
		margin: 4px 0;
	}
	.cf td {
		padding: 3px 3px;
		border-top: 0;
	}
	.cf td:first-child {
		width: 26%;
	}
	.cf td.sep {
		width: 8px;
		color: var(--text-muted);
	}
	.cf td.size {
		width: 16%;
	}
	.cf td:last-child {
		width: 28px;
	}
	.cf tr.issue td {
		padding-top: 0;
	}
	@media (pointer: coarse) {
		.presets {
			gap: 8px;
		}
	}
	/* A phone: the name, its size and the remove button, the path under
	   them; the colon between name and path goes. */
	@media (max-width: 760px) {
		.cf,
		.cf tbody {
			display: block;
		}
		.cf tr {
			display: grid;
			grid-template-columns: minmax(0, 1fr) minmax(0, 32%) auto;
			align-items: center;
		}
		.cf tr:not(.issue) + tr:not(.issue) {
			margin-top: 6px;
		}
		.cf td {
			width: auto;
		}
		.cf td.sep {
			display: none;
		}
		.cf td:first-child {
			grid-column: 1;
			grid-row: 1;
			width: auto;
		}
		.cf td.size {
			grid-column: 2;
			grid-row: 1;
			width: auto;
		}
		.cf td:last-child {
			grid-column: 3;
			grid-row: 1;
			width: auto;
		}
		.cf td:nth-child(3) {
			grid-column: 1 / -1;
			grid-row: 2;
		}
		.cf tr.issue td {
			grid-column: 1 / -1;
			grid-row: auto;
		}
	}
</style>
