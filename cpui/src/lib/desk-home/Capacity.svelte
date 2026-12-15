<script lang="ts">
	// Capacity strip (DESIGN 7.3): concurrent runs, environments and the FIFO
	// queue, against the deployment's limits. Reads the shared fleet poll.
	// A phone gets one line that opens the limits: room is an admin's concern.
	import { t } from '$lib/i18n/index.svelte';
	import { to } from '$lib/core/urls';
	import { fleet } from '$lib/app/fleet.svelte';
	import Meter from '$lib/ui/Meter.svelte';
	import Updated from '$lib/ui/Updated.svelte';
	import { I } from '$lib/design/icons';
	import { viewport } from '$lib/ui/viewport.svelte';

	const next = $derived(
		[...fleet.queued].sort((a, b) => a.createdAt.localeCompare(b.createdAt))[0]
	);
	const of = (m: { used: number; max: number }) => `${m.used}/${m.max || '–'}`;
</script>

{#if viewport.phone}
	<a class="line glass pane" href={to.limits()}>
		<span class="truncate"
			>{t('deskhome.cap.line', {
				runs: of(fleet.capacity.runs),
				envs: of(fleet.capacity.envs),
				queued: fleet.capacity.queued
			})}{#if fleet.capacity.waitingCapacity}{' · '}{t('deskhome.cap.capacityWait', {
					count: fleet.capacity.waitingCapacity
				})}{/if}</span
		>
		{#if fleet.paused}<Updated at={fleet.updatedAt} paused />{/if}
		<span aria-hidden="true">{I.forward}</span>
	</a>
{:else}
	<section class="cap glass pane">
		<div class="card-in tile">
			<Meter
				label={t('deskhome.cap.runs')}
				value={fleet.capacity.runs.used}
				max={fleet.capacity.runs.max}
				sub={t('deskhome.cap.runsSub')}
			/>
		</div>
		<div class="card-in tile">
			<Meter
				label={t('deskhome.cap.envs')}
				value={fleet.capacity.envs.used}
				max={fleet.capacity.envs.max}
				tone="success"
				sub={t('deskhome.cap.envsSub')}
			/>
		</div>
		<div class="card-in tile q">
			<div class="row spread nowrap">
				<span>{t('deskhome.cap.queue')}</span><span class="mono text-primary"
					>{t('deskhome.cap.pending', { count: fleet.capacity.queued })}</span
				>
			</div>
			{#if fleet.capacity.waitingCapacity}
				<div class="row spread nowrap">
					<span>{t('deskhome.cap.capacityWaitLabel')}</span><span class="mono hue-warning"
						>{fleet.capacity.waitingCapacity}</span
					>
				</div>
			{/if}
			<div class="sub truncate">
				{#if next}{t('deskhome.cap.next')} <a href={to.run(next.id)}>{next.title}</a> · FIFO{:else}{t(
						'deskhome.cap.none'
					)}{/if}
			</div>
		</div>
		<div class="end">
			<a href={to.limits()}>{t('deskhome.cap.limits')} {I.forward}</a>
			<Updated at={fleet.updatedAt} paused={fleet.paused} />
		</div>
	</section>
{/if}

<style>
	.cap {
		display: grid;
		grid-template-columns: repeat(3, minmax(0, 1fr)) auto;
		gap: 6px;
		padding: 8px;
	}
	.tile {
		padding: 9px 12px 10px;
		min-width: 0;
	}
	.q {
		display: flex;
		flex-direction: column;
		gap: 4px;
		font-size: var(--fs-meta);
		color: var(--text-muted);
	}
	.q .row {
		gap: 8px;
	}
	.q .mono {
		font-size: var(--fs-meta);
	}
	.sub {
		color: var(--text-faint);
		font-size: var(--fs-help);
	}
	.end {
		display: flex;
		flex-direction: column;
		justify-content: space-between;
		align-items: flex-end;
		padding: 6px 8px;
		font-size: var(--fs-label);
		gap: 8px;
		white-space: nowrap;
	}
	.line {
		display: flex;
		align-items: center;
		gap: 10px;
		min-height: var(--hit);
		padding: 8px 14px;
		font-size: var(--fs-label);
		color: var(--text-muted);
	}
	.line > .truncate {
		flex: 1;
		min-width: 0;
	}
	.line:hover {
		text-decoration: none;
	}
</style>
