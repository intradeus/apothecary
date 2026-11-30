<script lang="ts">
	// The RUN's lifecycle: play, pause and stop while it lives; retry, rerun
	// and archive once it has ended — and, on an archived run whose workspace
	// a failed destroy left behind, destroying it again. An archived run is not
	// retried (the engine refuses); a rerun starts a new one.
	import { goto } from '$app/navigation';
	import { api } from '$lib/api';
	import { t, th } from '$lib/i18n/index.svelte';
	import { shortId } from '$lib/core/format';
	import { I } from '$lib/design/icons';
	import { toast } from '$lib/ui/toast.svelte';
	import GlassGroup from '$lib/ui/GlassGroup.svelte';
	import { confirmDialog, confirmWithCheck } from '$lib/ui/confirm.svelte';
	import TransportIcon from '$lib/ui/TransportIcon.svelte';
	import type { RunStore } from '../store.svelte';
	import type { HeaderAct, HeaderActions } from './actions.svelte';

	let {
		rs,
		actions,
		act,
		onrerun,
		onretried
	}: {
		rs: RunStore;
		actions: HeaderActions;
		act: HeaderAct;
		onrerun: () => void;
		onretried: () => void;
	} = $props();

	const run = $derived(rs.run!);
	const sid = $derived(shortId(run.id));
	const active = $derived(!rs.terminal);
	// Every button here changes the run: held while another action is in
	// flight, or for good when the caller's workshop role cannot operate it.
	const locked = $derived(actions.any || !rs.canOperate);
	const denied = $derived(rs.canOperate ? undefined : t('common.needsPermission'));

	// The stage a retry re-enters: where the run stopped.
	const retryStage = $derived(
		run.currentStage ??
			(rs.events.findLast((e) => e.type === 'stage_failed')?.payload.stage_id as string | undefined)
	);

	// An abort that asked for the archive is answered before the archive: an
	// active run's loop archives it only once it has ended, and an engine
	// restarting in between leaves it unarchived. So the archive's toast
	// waits for the archive to show on the run.
	let archiving = $state(false);
	$effect(() => {
		if (archiving && run.archivedAt) {
			archiving = false;
			archived();
		}
	});

	// A live run may hold a workspace before it publishes its id (one being
	// provisioned): without the id, the dialog says what becomes of any.
	async function stop() {
		const kept = t('run.stop.kept');
		const { ok, checked } = await confirmWithCheck({
			title: t('run.stop.title', { id: sid }),
			body: `${th('run.stop.lead')}<br><br>${
				run.envId ? th('run.stop.envUp', { env: run.envId }) : t('run.stop.envKeptUnknown')
			} ${kept}`,
			action: t('run.stop.action'),
			check: {
				label: t('run.stop.alsoArchive'),
				checked: true,
				body: `${th('run.stop.leadArchive')}<br><br>${
					run.envId
						? th('run.archive.envDestroyed', { env: run.envId })
						: th('run.stop.envDestroyedUnknown')
				} ${kept}`
			}
		});
		if (ok && (await act('stop', () => api.runs.abort(run.id, { archive: checked }))) && checked)
			archiving = true;
	}

	async function archive() {
		const ok = await confirmDialog({
			title: t('run.archive.title', { id: sid }),
			body: `${th('run.archive.lead')}<br><br>${
				run.envId ? th('run.archive.envDestroyed', { env: run.envId }) : t('run.archive.noEnv')
			}`,
			action: t('run.archive.action')
		});
		if (ok && (await act('archive', () => api.runs.archive(run.id)))) archived();
	}

	/** The run is archived (by Archive, or by an abort that asked for it). */
	function archived() {
		toast(t('run.archive.done', { id: sid }), {
			action: run.ticketId
				? { label: t('run.archive.openTicket'), run: () => goto(rs.ticketHref) }
				: undefined
		});
	}

	// Archiving an archived run that still has a workspace is the destroy's
	// retry; a failure comes back as the act's error.
	async function destroyWorkspace() {
		const env = run.envId!;
		if (await act('archive', () => api.runs.archive(run.id)))
			toast(t('run.destroyWorkspace.done', { env }));
	}

	async function retry() {
		// Same run, same workspace: the page re-subscribes once it continues.
		if (await act('retry', () => api.runs.retry(run.id))) onretried();
	}
</script>

<GlassGroup label={t('run.header.groupRun')}>
	{#if active}
		{#if run.state === 'paused'}
			<button
				class="btn-primary"
				disabled={locked}
				aria-busy={actions.has('play')}
				onclick={() => act('play', () => api.runs.play(run.id))}
				title={denied ??
					(run.pause?.reason === 'budget'
						? t('run.header.playBudgetTitle', { why: run.pause.note ?? '' })
						: t('run.header.playTitle'))}
				><TransportIcon kind="play" />
				{run.pause?.reason === 'budget' ? t('run.header.playBudget') : t('run.header.play')}</button
			>
		{:else if run.state !== 'pending'}
			<button
				disabled={locked}
				aria-busy={actions.has('pause')}
				onclick={() => act('pause', () => api.runs.pause(run.id))}
				title={denied ?? t('run.header.pauseTitle')}
				><TransportIcon kind="pause" /> {t('run.header.pause')}</button
			>
		{/if}
		<button
			class="btn-danger"
			disabled={locked}
			aria-busy={actions.has('stop')}
			title={denied}
			onclick={stop}><TransportIcon kind="stop" /> {t('run.header.stop')}</button
		>
	{:else}
		{#if !run.archivedAt && (run.state === 'failed' || run.state === 'abandoned')}
			<button
				class="btn-primary"
				disabled={locked}
				aria-busy={actions.has('retry')}
				onclick={retry}
				title={denied ??
					(run.provisionFailed
						? t('run.header.retryProvisionTitle')
						: t('run.header.retryTitle', {
								stage: retryStage ?? t('run.header.theFailedStage')
							}))}
				>{I.retry}
				{run.provisionFailed
					? t('run.header.retryProvision')
					: retryStage
						? t('run.header.retryStage', { stage: retryStage })
						: t('run.header.retry')}</button
			>
		{/if}
		<button disabled={locked} onclick={() => onrerun()} title={denied ?? t('run.header.rerunTitle')}
			>{t('run.header.rerun')}</button
		>
		{#if !run.archivedAt}
			<button
				class="btn-danger"
				disabled={locked}
				aria-busy={actions.has('archive')}
				title={denied}
				onclick={archive}>{t('run.header.archive')}</button
			>
		{:else if run.envId}
			<button
				class="btn-danger"
				disabled={locked}
				aria-busy={actions.has('archive')}
				title={denied ??
					`${t('run.header.destroyWorkspaceTitle', { env: run.envId })}${
						run.envDestroyError ? ` — ${run.envDestroyError}` : ''
					}`}
				onclick={destroyWorkspace}>{t('run.header.destroyWorkspace')}</button
			>
		{/if}
	{/if}
</GlassGroup>
