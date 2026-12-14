<script lang="ts">
	// The war room on a phone: the map's units as one column of compact
	// cards, each what it is, where, and its state; a tap opens its dossier
	// in the list's place. The map's arcs and orbits are for a larger screen.
	import type { SwarmUnit } from '$lib/domain';
	import { I } from '$lib/design/icons';
	import { t } from '$lib/i18n/index.svelte';
	import StatusChip from '$lib/ui/StatusChip.svelte';
	import { alerting } from './stats';

	let {
		units,
		nameOf,
		onselect
	}: {
		units: readonly SwarmUnit[];
		nameOf: (projectId: string) => string;
		onselect: (runId: string) => void;
	} = $props();
</script>

<ul class="units" aria-label={t('swarm.map.label')}>
	{#each units as u (u.runId)}
		<li>
			<button class="rowbtn unit" onclick={() => onselect(u.runId)}>
				<span class="top">
					<span class="title truncate">{u.title}</span>
					{#if alerting(u)}<span
							class="alert tone-{u.state === 'failed' ? 'danger' : 'attention'}"
							role="img"
							title={t('swarm.unit.alert')}
							aria-label={t('swarm.unit.alert')}>{I.warn}</span
						>{/if}
					<StatusChip state={u.state} size="sm" />
				</span>
				<span class="where truncate"
					>{nameOf(u.projectId)}{#if u.currentStage}{' · '}<span class="mono">{u.currentStage}</span
						>{/if}</span
				>
			</button>
		</li>
	{/each}
</ul>

<style>
	.units {
		display: flex;
		flex-direction: column;
		gap: 8px;
		margin: 0;
		padding: 0;
		list-style: none;
	}
	.unit {
		flex-direction: column;
		align-items: stretch;
		gap: 3px;
		padding: 10px 12px;
		border: 1px solid var(--term-line);
		border-radius: var(--r-btn);
		background: var(--term-button-bg);
		color: var(--term-text);
	}
	.top {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}
	.title {
		flex: 1;
		font-weight: 600;
	}
	.alert {
		flex: none;
		color: var(--tone);
		font-weight: 700;
	}
	.where {
		color: var(--term-muted);
		font-size: var(--fs-label);
	}
</style>
