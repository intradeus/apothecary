<script lang="ts">
	// The attachment picker's large dialog (DESIGN 4.15): files from the
	// computer (a drop zone and Browse…, checked against the upload policy as
	// they come) or artifacts from the library, scoped to the current workshop
	// to start with and widened from the browser's filters. Nothing reaches the
	// picker until Attach; Cancel, Esc or the scrim discard the lot. It never
	// touches the URL.
	//
	// The native file input is the picker's (AttachFiles): Browse… asks for
	// it through `onbrowse`, and the picker hands what was chosen to `offer`.
	import { untrack } from 'svelte';
	import { fmtBytes } from '$lib/core/format';
	import type { Attachable, SnapshotQuery, SnapshotRow, UploadLimits } from '$lib/domain';
	import { I } from '$lib/design/icons';
	import { t } from '$lib/i18n/index.svelte';
	import FileChip from '$lib/ui/FileChip.svelte';
	import Modal from '$lib/ui/Modal.svelte';
	import Tabs from '$lib/ui/Tabs.svelte';
	import ArtifactsBrowser from './ArtifactsBrowser.svelte';
	import { checkFiles, dropTarget, kindsHint, picked, type Refusal } from './attach';

	type Tab = 'computer' | 'artifacts';

	let {
		open = $bindable(false),
		limits,
		held,
		workshop,
		onbrowse,
		onconfirm
	}: {
		open: boolean;
		/** The upload policy; null while unknown (everything is taken). */
		limits: UploadLimits | null;
		/** How many attachments the picker holds already: they count too. */
		held: number;
		/** The workshop the artifacts tab starts scoped to. */
		workshop?: string;
		/** Open the native file dialog; its files come back through offer(). */
		onbrowse: () => void;
		/** What was chosen, files first, then the artifacts. */
		onconfirm: (items: Attachable[]) => void;
	} = $props();

	let tab = $state<Tab>('computer');
	let files = $state<File[]>([]);
	let refused = $state<Refusal[]>([]);
	let rows = $state<SnapshotRow[]>([]);
	let query = $state<SnapshotQuery>({});
	let over = $state(false);

	// A fresh start on every opening: nothing chosen, the workshop scope back.
	$effect.pre(() => {
		if (!open) return;
		untrack(() => {
			tab = 'computer';
			files = [];
			refused = [];
			rows = [];
			query = workshop ? { project: workshop } : {};
		});
	});

	const chosen = $derived(files.length + rows.length);
	const left = $derived(limits ? Math.max(0, limits.maxFiles - held - chosen) : undefined);
	// The browser's own cap counts its ticks; the files chosen here take slots.
	const maxPick = $derived(limits ? Math.max(0, limits.maxFiles - held - files.length) : undefined);
	const kinds = $derived(limits ? kindsHint(limits) : '');
	const tabs = $derived([
		{
			value: 'computer' as const,
			label: t('attach.tab.computer'),
			count: files.length || undefined
		},
		{
			value: 'artifacts' as const,
			label: t('attach.tab.artifacts'),
			count: rows.length || undefined
		}
	]);

	/** Files from the native dialog or a drop: the same checks as the picker's. */
	export function offer(list: File[] | FileList) {
		const r = checkFiles(Array.from(list), limits, held + chosen);
		files = [...files, ...r.ok];
		refused = r.refused;
	}

	function confirm() {
		onconfirm([...files, ...rows.map(picked)]);
		open = false;
	}
</script>

<Modal bind:open title={t('attach.title')} icon={I.attach} size="large">
	<div class="attach-modal">
		<Tabs items={tabs} bind:value={tab} label={t('attach.from')} />
		{#if tab === 'computer'}
			<div class="computer" role="tabpanel" aria-label={t('attach.tab.computer')}>
				<div
					class="drop"
					class:over
					role="group"
					aria-label={t('attach.dropHere')}
					use:dropTarget={{ ondrop: offer, onover: (o) => (over = o) }}
				>
					<span class="clip">{I.attach}</span>
					<span>{t('attach.dropHere')}</span>
					<button type="button" onclick={onbrowse}>{t('attach.browse')}</button>
					{#if limits}
						<span class="faint"
							>{t('attach.maxEach', { size: fmtBytes(limits.maxBytes) })}{kinds
								? ` · ${kinds}`
								: ''}</span
						>
					{/if}
				</div>
				{#if left !== undefined}
					<p class="help">{t('attach.left', { count: left })}</p>
				{/if}
				{#if files.length || refused.length}
					<div class="chips">
						{#each files as f, i (i)}
							<FileChip
								name={f.name}
								size={f.size}
								onremove={() => (files = files.filter((_, j) => j !== i))}
							/>
						{/each}
						{#each refused as r, i (i)}
							<FileChip name={r.name} state="refused" reason={r.why} />
						{/each}
					</div>
				{/if}
			</div>
		{:else}
			<div class="artifacts" role="tabpanel" aria-label={t('attach.tab.artifacts')}>
				<ArtifactsBrowser mode="pick" bind:query bind:picked={rows} {maxPick} />
			</div>
		{/if}
	</div>
	{#snippet footer()}
		<button type="button" onclick={() => (open = false)}>{t('attach.cancel')}</button>
		<button type="button" class="btn-primary" disabled={!chosen} onclick={confirm}
			>{chosen ? t('attach.confirmCount', { count: chosen }) : t('attach.confirm')}</button
		>
	{/snippet}
</Modal>

<style>
	.attach-modal {
		display: flex;
		flex-direction: column;
		gap: 14px;
		min-height: 100%;
	}
	.computer {
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	/* The drop zone (DESIGN 4.15): dashed, lights up under a dragged file. */
	.drop {
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: 10px;
		min-height: 220px;
		padding: 24px;
		border: 1px dashed var(--line-strong);
		border-radius: var(--r-card);
		color: var(--text-muted);
		text-align: center;
	}
	.drop.over {
		border-color: var(--brand);
		background: var(--brand-bg);
		color: var(--text);
	}
	.clip {
		font-size: var(--fs-title);
	}
	.chips {
		gap: 6px;
	}
	.artifacts {
		min-width: 0;
	}
	@media (pointer: coarse) {
		.chips {
			gap: 8px;
		}
	}
	/* A phone drops nothing: the zone is the Browse button's frame. */
	@media (max-width: 760px) {
		.drop {
			min-height: 0;
			padding: 16px;
		}
	}
</style>
