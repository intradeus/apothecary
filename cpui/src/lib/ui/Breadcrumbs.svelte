<script lang="ts" module>
	export interface Crumb {
		label: string;
		href?: string;
		/** Ids, keys and hashes render in mono. */
		mono?: boolean;
	}
</script>

<script lang="ts">
	import { t } from '$lib/i18n/index.svelte';
	import { I } from '$lib/design/icons';
	import { viewport } from './viewport.svelte';
	// Desk / Workshop / Ticket key / Run id (DESIGN 5.2). The last crumb is
	// the current page. A phone has no room for the trail: one link back up,
	// to the nearest crumb that links, and none on a page right under the
	// root (the tab bar is the way back there).
	let { crumbs }: { crumbs: Crumb[] } = $props();

	const up = $derived(crumbs.slice(1, -1).findLast((c) => c.href));
</script>

{#if viewport.phone}
	{#if up}
		<nav class="bc" aria-label={t('ui.breadcrumb')}>
			<a class="up" class:mono={up.mono} href={up.href}
				><span aria-hidden="true">{I.back}</span> {up.label}</a
			>
		</nav>
	{/if}
{:else}
	<nav class="bc" aria-label={t('ui.breadcrumb')}>
		{#each crumbs as c, i (i)}
			{#if i > 0}<span class="sep">/</span>{/if}
			{#if i === crumbs.length - 1}
				<span class="cur" class:mono={c.mono} aria-current="page">{c.label}</span>
			{:else if c.href}
				<a href={c.href} class:mono={c.mono}>{c.label}</a>
			{:else}
				<span class:mono={c.mono}>{c.label}</span>
			{/if}
		{/each}
	</nav>
{/if}

<style>
	.bc {
		display: flex;
		align-items: center;
		gap: 6px;
		font-size: var(--fs-label);
		color: var(--text-muted);
		white-space: nowrap;
		overflow: hidden;
		min-width: 0;
	}
	.bc > * {
		overflow: hidden;
		text-overflow: ellipsis;
		flex: none;
		max-width: 28ch;
	}
	.sep {
		color: var(--text-faint);
	}
	a:hover {
		color: var(--text);
	}
	.cur {
		color: var(--text);
	}
	.mono {
		font-size: var(--fs-help);
	}
	/* The phone's one link up: a finger-sized target, not a crumb. */
	.up {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		min-height: var(--hit);
		max-width: 100%;
		color: var(--link);
	}
</style>
