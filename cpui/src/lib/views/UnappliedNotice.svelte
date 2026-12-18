<script lang="ts">
	// The filters the tracker or the repository host could not apply, each
	// with the integration's reason: the list shows without them. A phone
	// shows this too: a warning is never left out.
	import { I } from '$lib/design/icons';
	import type { Unapplied } from '$lib/domain/view';
	import { t, type MessageKey } from '$lib/i18n/index.svelte';
	import Callout from '$lib/ui/Callout.svelte';

	let { warnings }: { warnings: Unapplied[] } = $props();

	// The API's filter names (repoport.Filter*), as the editors label them.
	const NAMES: Record<string, MessageKey> = {
		assignee: 'views.filter.assignee',
		author: 'views.filter.author',
		reviewer: 'views.filter.reviewer',
		project: 'views.filter.project',
		status: 'views.filter.status',
		type: 'views.filter.type',
		label: 'views.filter.label',
		done: 'views.filter.done',
		state: 'views.filter.state',
		draft: 'views.filter.draft',
		approved: 'views.filter.approved',
		target: 'views.filter.target',
		q: 'views.filter.q'
	};
</script>

{#if warnings.length}
	<Callout hue="warning" glyph={I.warn}>
		<p>{t('views.unapplied.title')}</p>
		<ul>
			{#each warnings as w, i (i)}
				<!-- A filter this UI does not know yet shows as the engine named it. -->
				<li>
					{t('views.unapplied.item', {
						filter: NAMES[w.filter] ? t(NAMES[w.filter]) : w.filter,
						reason: w.reason
					})}
				</li>
			{/each}
		</ul>
	</Callout>
{/if}

<style>
	p {
		margin: 0;
	}
	ul {
		margin: 2px 0 0;
		padding-left: 18px;
	}
</style>
