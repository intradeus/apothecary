<script lang="ts">
	// The editor's header: the flow's name @hash and facts, then Graph | Agents |
	// YAML, Validate, Versions, Clone, Delete… / Reset, Save. Validate's popover
	// hangs off its button.
	//
	// A phone: the name, then Save (its glyph) and one More menu top right
	// holding the rest; Graph | Agents | YAML gets a row of its own, full width.
	import { tick } from 'svelte';
	import { fleet } from '$lib/app/fleet.svelte';
	import { ago, fmtAbs, hasTime } from '$lib/core/format';
	import { to } from '$lib/core/urls';
	import { I } from '$lib/design/icons';
	import type { FlowEditor } from '$lib/flow/flowEditor.svelte';
	import ValidationPopover from '$lib/flow/ValidationPopover.svelte';
	import { t } from '$lib/i18n/index.svelte';
	import GlassGroup from '$lib/ui/GlassGroup.svelte';
	import PageHeader from '$lib/ui/PageHeader.svelte';
	import Popover from '$lib/ui/Popover.svelte';
	import Segmented from '$lib/ui/Segmented.svelte';
	import { viewport } from '$lib/ui/viewport.svelte';

	let { ed }: { ed: FlowEditor } = $props();

	const flow = $derived(ed.flow);
	const doc = $derived(ed.doc);
	const validation = $derived(ed.validation);
	/** Clone, delete and save write one's library; read through a workshop
	 *  the flow is its owner's, and read-only. */
	const canWrite = $derived(ed.canWrite);
	const deny = $derived(
		canWrite ? undefined : ed.workshop ? t('page.flow.ownersOnly') : t('common.needsPermission')
	);
	// The library's flows sit under Flows; one read through a workshop under
	// that workshop's Configurations.
	const crumbs = $derived(
		ed.workshop
			? [
					{ label: t('nav.desk'), href: to.desk() },
					{ label: fleet.projectName(ed.workshop), href: to.workshop(ed.workshop) },
					{
						label: t('page.flow.configurations'),
						href: to.workshop(ed.workshop, 'configurations')
					},
					{ label: ed.name, mono: true }
				]
			: [
					{ label: t('nav.desk'), href: to.desk() },
					{ label: t('nav.flows'), href: to.flows() },
					{ label: ed.name, mono: true }
				]
	);

	let validateBtn = $state<HTMLButtonElement | null>(null);

	// A phone's More menu: keyboard as the ARIA menu button (ActionMenu).
	const phone = $derived(viewport.phone);
	const menuId = $props.id();
	let moreBtn = $state<HTMLButtonElement | null>(null);
	let moreOpen = $state(false);
	const items = () =>
		Array.from(
			document.getElementById(menuId)?.querySelectorAll<HTMLElement>('[role="menuitem"]') ?? []
		);
	async function toggleMore(e: MouseEvent) {
		moreOpen = !moreOpen;
		// detail 0: the keyboard's click. A press leaves the focus where it is.
		if (!moreOpen || e.detail !== 0) return;
		await tick();
		items()[0]?.focus();
	}
	function pick(run: () => void) {
		moreOpen = false;
		moreBtn?.focus();
		run();
	}
	function menuKeys(e: KeyboardEvent) {
		if (e.key === 'Tab') {
			moreOpen = false;
			return moreBtn?.focus();
		}
		const all = items();
		const i = all.indexOf(e.currentTarget as HTMLElement);
		const n = new Map([
			['ArrowDown', i + 1],
			['ArrowUp', i - 1],
			['Home', 0],
			['End', all.length - 1]
		]).get(e.key);
		if (n === undefined) return;
		e.preventDefault();
		all[(n + all.length) % all.length].focus();
	}
	const saveLabel = $derived(
		ed.busy ? t('page.flow.saving') : flow?.builtin ? t('page.flow.saveAsCopy') : t('common.save')
	);
	const saveTitle = $derived(deny ?? (flow?.builtin ? t('page.flow.saveCopyTitle') : '⌘S'));
</script>

{#snippet switcher()}
	<Segmented
		options={[
			{ value: 'graph', label: t('page.flow.graph') },
			{ value: 'agents', label: t('page.flow.agents') },
			{ value: 'yaml', label: 'YAML' }
		]}
		value={ed.tab}
		onchange={(v) => ed.switchTab(v)}
	/>
{/snippet}

<PageHeader {crumbs}>
	<div class="trow">
		<h1 class="mono fname">{flow?.name ?? ed.name}</h1>
		{#if flow}<span class="tag hash wide-only" title={t('page.flow.hashTitle')}
				>@{flow.hash.slice(0, 8)}</span
			>{/if}
		{#if flow?.builtin}<span class="pill tint-muted">{t('page.flow.builtin')}</span>{/if}
		{#if flow?.shadowsBuiltin}<span class="pill tint-muted">{t('page.flow.shadows')}</span>{/if}
		{#if phone && ed.dirty}<span class="pill tint-attention">{t('page.flow.unsaved')}</span>{/if}
	</div>
	<div class="meta">
		{#if doc?.description}<span class="truncate desc">{doc.description}</span>{/if}
		{#if doc}<span>{t('page.flow.stages', { count: ed.stageCount })}</span>{/if}
		{#if flow?.updatedAt && hasTime(flow.updatedAt)}<span title={fmtAbs(flow.updatedAt)}
				>{t('page.flow.savedAgo', { ago: ago(flow.updatedAt) })}</span
			>{/if}
	</div>
	{#snippet actions()}
		{#if flow && phone}
			<button
				class="btn-primary page-action"
				onclick={ed.save}
				disabled={!canWrite || ed.busy || !ed.dirty}
				aria-busy={ed.busy}
				title={saveTitle}
				><span aria-hidden="true">{I.ok}</span>
				<span class="page-action-label">{saveLabel}</span></button
			>
			<button
				bind:this={moreBtn}
				class="more"
				aria-label={t('page.flow.moreActions')}
				aria-haspopup="menu"
				aria-expanded={moreOpen}
				onclick={toggleMore}><span aria-hidden="true">{I.more}</span></button
			>
		{:else if flow}
			<div class="vc">{@render switcher()}</div>
			<GlassGroup>
				{#snippet label()}
					{#if ed.dirty}
						<span class="unsaved">{t('page.flow.unsaved')}</span>
					{:else}
						<span class="wide-only">{t('page.flow.formula')}</span>
					{/if}
				{/snippet}
				<button
					bind:this={validateBtn}
					class="btn-sm"
					class:btn-danger={validation && !validation.ok}
					aria-busy={ed.validating}
					onclick={ed.validate}
					>{t('page.flow.validate')}{#if validation?.warnings?.length}<span
							class="pill sm mono tint-attention">{validation.warnings.length}</span
						>{/if}</button
				>
				<button
					class="btn-sm"
					class:btn-sel={ed.showVersions}
					aria-pressed={ed.showVersions}
					onclick={() => (ed.showVersions = !ed.showVersions)}
					>{t('page.flow.versions')}
					<span class="mono faint wide-only">{ed.versions.length}</span></button
				>
				<!-- A copy is an extra on a phone: the header keeps to what acts
				     on this flow (a built-in still saves as a copy). -->
				<button
					class="btn-sm wide-only"
					onclick={() => (ed.cloning = true)}
					disabled={!canWrite || ed.busy}
					title={deny}>{t('page.flow.clone')}</button
				>
				{#if flow.shadowsBuiltin}
					<button class="btn-sm btn-danger" disabled={!canWrite} title={deny} onclick={ed.remove}
						>{t('page.flow.resetAction')}…</button
					>
				{:else if !flow.builtin}
					<button class="btn-sm btn-danger" disabled={!canWrite} title={deny} onclick={ed.remove}
						>{t('page.ticket.delete')}</button
					>
				{/if}
				<button
					class="btn-sm btn-primary"
					onclick={ed.save}
					disabled={!canWrite || ed.busy || !ed.dirty}
					aria-busy={ed.busy}
					title={saveTitle}>{saveLabel}</button
				>
			</GlassGroup>
		{/if}
	{/snippet}
</PageHeader>

<!-- A phone: the views get a strip of their own under the header, full width
     (as a workshop's tabs do), rather than squeezing beside the actions. -->
{#if flow && phone}
	<div class="views glass bleed">{@render switcher()}</div>
	<Popover
		anchor={moreBtn}
		bind:open={moreOpen}
		id={menuId}
		placement="below-end"
		role="menu"
		portal
		flip
	>
		<button
			class="menu-item"
			class:bad={validation && !validation.ok}
			role="menuitem"
			aria-busy={ed.validating}
			onkeydown={menuKeys}
			onclick={() => pick(ed.validate)}
			>{t('page.flow.validate')}{#if validation?.warnings?.length}<span
					class="pill sm mono tint-attention">{validation.warnings.length}</span
				>{/if}</button
		>
		<button
			class="menu-item"
			class:on={ed.showVersions}
			role="menuitem"
			onkeydown={menuKeys}
			onclick={() => pick(() => (ed.showVersions = !ed.showVersions))}
			>{t('page.flow.versions')} <span class="mono faint">{ed.versions.length}</span></button
		>
		<button
			class="menu-item"
			role="menuitem"
			disabled={!canWrite || ed.busy}
			title={deny}
			onkeydown={menuKeys}
			onclick={() => pick(() => (ed.cloning = true))}>{t('page.flow.clone')}</button
		>
		{#if flow.shadowsBuiltin || !flow.builtin}
			<div class="menu-div"></div>
			<button
				class="menu-item bad"
				role="menuitem"
				disabled={!canWrite}
				title={deny}
				onkeydown={menuKeys}
				onclick={() => pick(ed.remove)}
				>{flow.shadowsBuiltin ? `${t('page.flow.resetAction')}…` : t('page.ticket.delete')}</button
			>
		{/if}
	</Popover>
{/if}

<!-- On a phone Validate is in the More menu, which closes: its result hangs
     off the menu's button. -->
<ValidationPopover
	anchor={phone ? moreBtn : validateBtn}
	{validation}
	bind:open={ed.validateOpen}
/>

<style>
	.trow {
		display: flex;
		align-items: center;
		gap: 10px;
		flex-wrap: wrap;
	}
	.fname {
		font-family: var(--font-code);
		font-size: var(--fs-mark);
		font-weight: 600;
		letter-spacing: var(--tr-heading);
	}
	.hash {
		font-size: var(--fs-help);
		color: var(--text-muted);
	}
	.meta {
		display: flex;
		gap: 4px 14px;
		flex-wrap: wrap;
		font-size: var(--fs-label);
		color: var(--text-muted);
		min-width: 0;
	}
	.desc {
		max-width: 60ch;
	}
	.vc {
		display: flex;
		align-items: center;
	}
	/* The view switcher on a phone: a strip of its own, its options sharing it. */
	.views {
		flex: none;
		margin: var(--shell-gap) var(--shell-gap) 0;
		padding: 8px 12px;
		border-radius: var(--r-btn);
	}
	.views > :global(.seg) {
		display: flex;
		width: 100%;
		box-sizing: border-box;
	}
	.views > :global(.seg > button) {
		flex: 1 1 0;
		justify-content: center;
	}
	.more {
		min-width: var(--hit);
		min-height: var(--hit);
		padding: 0 12px;
		font-size: var(--fs-title);
	}
	.menu-item.bad {
		color: var(--danger-text);
	}
	/* A phone: the name and what to do; the facts are for a larger screen. */
	@media (max-width: 760px) {
		.meta {
			display: none;
		}
	}
</style>
