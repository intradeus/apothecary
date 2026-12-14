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
	import { viewport } from '$lib/ui/viewport.svelte';
	import type { HeaderAct, HeaderActions, MenuEntry } from './actions.svelte';

	let {
		rs,
		actions,
		act,
		onrerun,
		onretried,
		items = $bindable([])
	}: {
		rs: RunStore;
		actions: HeaderActions;
		act: HeaderAct;
		onrerun: () => void;
		onretried: () => void;
		/** Out: on a phone, the controls past the first, for the header's menu. */
		items?: MenuEntry[];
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

	// The one control that moves the run on (play, pause or retry), and the
	// rest. On a phone the first is its glyph alone beside the title, the rest
	// entries of the header's menu (`items`, which the header hands on).
	type Primary = {
		kind: 'play' | 'pause' | 'retry';
		label: string;
		title: string;
		busy: boolean;
		go: () => unknown;
	};
	const primary = $derived.by((): Primary | null => {
		if (active) {
			if (run.state === 'paused') {
				const budget = run.pause?.reason === 'budget';
				return {
					kind: 'play',
					label: budget ? t('run.header.playBudget') : t('run.header.play'),
					title: budget
						? t('run.header.playBudgetTitle', { why: run.pause?.note ?? '' })
						: t('run.header.playTitle'),
					busy: actions.has('play'),
					go: () => act('play', () => api.runs.play(run.id))
				};
			}
			if (run.state === 'pending') return null;
			return {
				kind: 'pause',
				label: t('run.header.pause'),
				title: t('run.header.pauseTitle'),
				busy: actions.has('pause'),
				go: () => act('pause', () => api.runs.pause(run.id))
			};
		}
		if (run.archivedAt || (run.state !== 'failed' && run.state !== 'abandoned')) return null;
		return {
			kind: 'retry',
			label: run.provisionFailed
				? t('run.header.retryProvision')
				: retryStage
					? t('run.header.retryStage', { stage: retryStage })
					: t('run.header.retry'),
			title: run.provisionFailed
				? t('run.header.retryProvisionTitle')
				: t('run.header.retryTitle', { stage: retryStage ?? t('run.header.theFailedStage') }),
			busy: actions.has('retry'),
			go: retry
		};
	});

	type Secondary = {
		key: 'stop' | 'rerun' | 'archive' | 'destroy';
		label: string;
		title?: string;
		busy?: boolean;
		danger?: boolean;
		go: () => unknown;
	};
	const secondary = $derived.by((): Secondary[] => {
		if (active)
			return [
				{
					key: 'stop',
					label: t('run.header.stop'),
					busy: actions.has('stop'),
					danger: true,
					go: stop
				}
			];
		const rest: Secondary[] = [
			{ key: 'rerun', label: t('run.header.rerun'), title: t('run.header.rerunTitle'), go: onrerun }
		];
		if (!run.archivedAt)
			rest.push({
				key: 'archive',
				label: t('run.header.archive'),
				busy: actions.has('archive'),
				danger: true,
				go: archive
			});
		else if (run.envId)
			rest.push({
				key: 'destroy',
				label: t('run.header.destroyWorkspace'),
				title: `${t('run.header.destroyWorkspaceTitle', { env: run.envId })}${
					run.envDestroyError ? ` — ${run.envDestroyError}` : ''
				}`,
				busy: actions.has('archive'),
				danger: true,
				go: destroyWorkspace
			});
		return rest;
	});

	// The header's menu, on a phone only: elsewhere every control is a button.
	$effect(() => {
		items = viewport.phone
			? secondary.map((s) => ({
					key: s.key,
					label: s.label,
					off: locked,
					why: denied,
					act: s.go,
					danger: s.danger
				}))
			: [];
	});
</script>

{#if viewport.phone}
	{#if primary}
		<button
			class="ctl"
			class:btn-primary={primary.kind !== 'pause'}
			disabled={locked}
			aria-busy={primary.busy}
			aria-label={primary.label}
			title={denied ?? primary.label}
			onclick={primary.go}
			>{#if primary.kind === 'retry'}{I.retry}{:else}<TransportIcon
					kind={primary.kind}
				/>{/if}</button
		>
	{/if}
{:else}
	<GlassGroup label={t('run.header.groupRun')}>
		{#if primary}
			<button
				class:btn-primary={primary.kind !== 'pause'}
				disabled={locked}
				aria-busy={primary.busy}
				onclick={primary.go}
				title={denied ?? primary.title}
				>{#if primary.kind === 'retry'}{I.retry}{:else}<TransportIcon kind={primary.kind} />{/if}
				{primary.label}</button
			>
		{/if}
		{#each secondary as s (s.key)}
			<button
				class:btn-danger={s.danger}
				disabled={locked}
				aria-busy={s.busy}
				title={denied ?? s.title}
				onclick={s.go}
				>{#if s.key === 'stop'}<TransportIcon kind="stop" />{/if}
				{s.label}</button
			>
		{/each}
	</GlassGroup>
{/if}

<style>
	/* The glyph alone: a square target, the label its name. */
	.ctl {
		min-width: var(--hit);
		min-height: var(--hit);
		padding: 0;
		display: inline-flex;
		align-items: center;
		justify-content: center;
	}
</style>
