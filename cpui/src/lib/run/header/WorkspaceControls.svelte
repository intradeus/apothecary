<script lang="ts">
	// The WORKSPACE's controls: the Env menu's and the rebuild menu's triggers,
	// and the editor. The menus themselves are the header's: they open beside
	// these buttons, from outside the glass.
	//
	// On a phone they fold into one button beside the title, the workspace's
	// state and a menu: a row of buttons costs the page a row of its height.
	// The menu holds the run's controls past its first too (`runItems`), so
	// one button reaches them all. The Env and rebuild menus then open from it.
	import { api } from '$lib/api';
	import { errorMessage } from '$lib/core/errors';
	import { openRunEditor } from '$lib/app/editor';
	import { t } from '$lib/i18n/index.svelte';
	import { I } from '$lib/design/icons';
	import GlassGroup from '$lib/ui/GlassGroup.svelte';
	import Popover from '$lib/ui/Popover.svelte';
	import { viewport } from '$lib/ui/viewport.svelte';
	import WorkspaceStatus from '$lib/ui/WorkspaceStatus.svelte';
	import type { RunStore } from '../store.svelte';
	import type { HeaderActions, MenuEntry } from './actions.svelte';

	let {
		rs,
		actions,
		envBtn = $bindable(null),
		rebuildBtn = $bindable(null),
		envOpen = $bindable(false),
		rebuildOpen = $bindable(false),
		runItems = []
	}: {
		rs: RunStore;
		actions: HeaderActions;
		envBtn: HTMLButtonElement | null;
		rebuildBtn: HTMLButtonElement | null;
		envOpen: boolean;
		rebuildOpen: boolean;
		/** The run's controls the phone's menu holds too, after the workspace's. */
		runItems?: MenuEntry[];
	} = $props();

	const run = $derived(rs.run!);
	const canRebuild = $derived(rs.canRebuild);
	// The engine's word as well as ours: a build outlives this page, so a
	// reload or a second tab must not offer a rebuild on top of it.
	const rebuilding = $derived(actions.has('rebuild') || run.envStatus === 'rebuilding');

	const asleep = $derived(run.envStatus === 'asleep' || run.envStatus === 'waking');
	const waking = $derived(actions.has('wake') || run.envStatus === 'waking');

	// Each control's state and why, shared by the bar and the phone's menu.
	const wakeOff = $derived(!rs.canShell || waking);
	const wakeWhy = $derived(rs.canShell ? t('run.header.wakeTitle') : t('common.needsPermission'));
	const envWhy = $derived(rs.hasWorkspace ? t('run.env.links') : t('run.env.noLinks'));
	const editorOff = $derived(!rs.hasWorkspace || !rs.canShell || actions.has('editor'));
	const editorWhy = $derived(
		rs.canShell ? t('run.header.editorTitle') : t('common.needsPermission')
	);
	const rebuildOff = $derived(!canRebuild || !rs.canOperate || rebuilding);
	const rebuildWhy = $derived(
		!rs.canOperate
			? t('common.needsPermission')
			: run.envDirty
				? t(canRebuild ? 'run.rebuild.dirtyTitle' : 'run.rebuild.dirtyTitleBusy')
				: canRebuild
					? t('run.rebuild.title')
					: run.envId
						? t('run.rebuild.pauseFirst')
						: t('run.rebuild.noWorkspace')
	);

	// The phone's menu. Its button anchors the Env and rebuild menus too.
	let menuOpen = $state(false);
	const menuName = $derived(runItems.length ? t('run.header.menu') : t('ui.ws.label'));
	$effect(() => {
		if (viewport.phone) rebuildBtn = envBtn;
	});
	/** The button closes whichever of the menus it opened is open. */
	function toggleMenu() {
		if (envOpen || rebuildOpen) envOpen = rebuildOpen = false;
		else menuOpen = !menuOpen;
	}
	/** Close the phone's menu, then do what its item says. */
	const pick = (fn: () => unknown) => () => {
		menuOpen = false;
		fn();
	};

	function wake() {
		return actions.run('wake', async () => {
			rs.error = '';
			try {
				await api.runs.wake(run.id);
				return true;
			} catch (e) {
				rs.error = errorMessage(e);
				return false;
			}
		});
	}

	function openEditor() {
		return actions.run('editor', async () => {
			rs.error = '';
			try {
				await openRunEditor(run.id);
				return true;
			} catch (e) {
				rs.error = errorMessage(e);
				return false;
			}
		});
	}
</script>

{#if viewport.phone}
	<button
		bind:this={envBtn}
		class="wsbtn"
		aria-haspopup="menu"
		aria-expanded={menuOpen || envOpen || rebuildOpen}
		aria-label={menuName}
		title={menuName}
		onclick={toggleMenu}
		><WorkspaceStatus state={run.state} envId={run.envId} envStatus={run.envStatus} compact />
		{#if run.envDirty}<span class="dirty" aria-hidden="true"></span>{/if}<span
			class="glyph"
			aria-hidden="true">{I.more}</span
		></button
	>
	<Popover anchor={envBtn} bind:open={menuOpen} placement="below-end" role="menu" portal flip>
		<!-- The button shows the workspace's state as a dot: the menu says it. -->
		<div class="mhead">
			<WorkspaceStatus state={run.state} envId={run.envId} envStatus={run.envStatus} />
		</div>
		{#if asleep}
			{@render item(t('run.header.wake'), wakeOff, wakeWhy, wake)}
		{/if}
		{@render item(t('run.env.links'), !rs.hasWorkspace, envWhy, () => (envOpen = true))}
		{@render item(`${t('run.header.editor')} ${I.external}`, editorOff, editorWhy, openEditor)}
		{@render item(
			t('run.rebuild.button'),
			rebuildOff,
			rebuildWhy,
			() => (rebuildOpen = true),
			run.envDirty
		)}
		{#if runItems.length}
			<div class="menu-div" role="separator"></div>
			{#each runItems as e (e.key)}
				{@render item(e.label, e.off, e.why ?? '', e.act, false, e.danger)}
			{/each}
		{/if}
	</Popover>
{:else}
	<GlassGroup>
		{#snippet label()}
			<WorkspaceStatus state={run.state} envId={run.envId} envStatus={run.envStatus} />
		{/snippet}
		{#if asleep}
			<button disabled={wakeOff} aria-busy={waking} onclick={wake} title={wakeWhy}
				>{t('run.header.wake')}</button
			>
		{/if}
		<button
			bind:this={envBtn}
			disabled={!rs.hasWorkspace}
			title={envWhy}
			aria-expanded={envOpen}
			onclick={() => (envOpen = !envOpen)}>{t('run.env.button')} {I.menu}</button
		>
		<button
			disabled={editorOff}
			aria-busy={actions.has('editor')}
			onclick={openEditor}
			title={editorWhy}>{t('run.header.editor')} {I.external}</button
		>
		<button
			bind:this={rebuildBtn}
			disabled={rebuildOff}
			aria-busy={rebuilding}
			aria-expanded={rebuildOpen}
			title={rebuildWhy}
			onclick={() => (rebuildOpen = !rebuildOpen)}
			>{#if run.envDirty}<span class="dirty" aria-hidden="true"></span>{/if}{t(
				'run.rebuild.button'
			)}
			{I.menu}</button
		>
	</GlassGroup>
{/if}

<!-- One item of the phone's menu: a disabled one says why under its name,
     where a tooltip would have said it. -->
{#snippet item(
	label: string,
	off: boolean,
	why: string,
	act: () => unknown,
	dirty = false,
	danger = false
)}
	<button class="menu-item mi" class:danger role="menuitem" disabled={off} onclick={pick(act)}>
		<span
			>{#if dirty}<span class="dirty" aria-hidden="true"></span>{/if}{label}</span
		>
		{#if (off || dirty) && why}<span class="why">{why}</span>{/if}
	</button>
{/snippet}

<style>
	/* The devcontainer config moved on since the build: the rebuild is due. */
	.dirty {
		display: inline-block;
		width: 7px;
		height: 7px;
		margin-right: 6px;
		border-radius: 50%;
		background: var(--warning);
		box-shadow: 0 0 6px var(--warning);
		vertical-align: middle;
	}
	/* Its glyph and the workspace's dot: a square-ish target, named for a
	 * screen reader by its label. */
	.wsbtn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		gap: 6px;
		min-width: var(--hit);
		min-height: var(--hit);
		padding: 0 10px;
	}
	.glyph {
		font-size: var(--fs-body);
		line-height: 1;
	}
	.mhead {
		padding: 6px 8px 8px;
		font-size: var(--fs-help);
		min-width: 0;
	}
	.mhead :global(.ws .id) {
		overflow: hidden;
		text-overflow: ellipsis;
		min-width: 0;
	}
	.mi.danger > :first-child {
		color: var(--danger-text);
	}
	.wsbtn .dirty {
		margin-right: 0;
	}
	.mi {
		flex-direction: column;
		align-items: flex-start;
		gap: 2px;
	}
	/* The name dims, the reason under it stays readable. */
	.mi:disabled {
		opacity: 1;
		cursor: default;
		background: none;
	}
	.mi:disabled > :first-child {
		opacity: var(--o-disabled);
	}
	.why {
		font-size: var(--fs-help);
		color: var(--text-muted);
		font-weight: 400;
		white-space: normal;
	}
</style>
