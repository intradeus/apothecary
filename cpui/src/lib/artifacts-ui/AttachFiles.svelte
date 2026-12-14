<script lang="ts" module>
	import { api } from '$lib/api';
	import type { UploadLimits as UL } from '$lib/domain';
	let limitsPromise: Promise<UL | null> | null = null;
	function limitsOnce(): Promise<UL | null> {
		if (!limitsPromise) {
			limitsPromise = api.files.limits().catch(() => null);
		}
		return limitsPromise;
	}
</script>

<script lang="ts">
	// Attachments picker (DESIGN 4.15): a drop zone plus removable chips with
	// thumbnails. The parent owns the selection (bindable): files from the
	// computer and artifacts picked from the library, sent on submit through
	// attachmentIds (./attach). Documents/images attached here reach the agent.
	//
	// A file dropped on the zone is taken at once; a click opens the large
	// dialog (AttachModal) with the computer and the artifacts library side by
	// side. The server's upload policy is mirrored client-side (fetched once):
	// a pick it would reject — too big, too many (files and artifacts count
	// alike), off the MIME allowlist — is refused INLINE with the reason,
	// instead of after a failed round trip.
	import { fmtBytes, shortId } from '$lib/core/format';
	import { isPickedArtifact, type Attachable, type UploadLimits } from '$lib/domain';
	import FileChip from '$lib/ui/FileChip.svelte';
	import { I } from '$lib/design/icons';
	import { t } from '$lib/i18n/index.svelte';
	import AttachModal from './AttachModal.svelte';
	import { checkFiles, dropTarget, kindsHint, type Refusal } from './attach';

	let {
		files = $bindable([]),
		label,
		compact = false,
		disabled = false,
		workshop
	}: {
		files?: Attachable[];
		label?: string;
		compact?: boolean;
		disabled?: boolean;
		/** Scopes the dialog's artifacts tab to start with (widened there). */
		workshop?: string;
	} = $props();

	let inputEl = $state<HTMLInputElement | null>(null);
	let modal = $state<ReturnType<typeof AttachModal> | null>(null);
	let choosing = $state(false);
	let refused = $state<Refusal[]>([]);
	let over = $state(false);

	// One fetch per session, shared by every picker instance.
	let limits = $state<UploadLimits | null>(null);
	$effect(() => {
		limitsOnce().then((l) => (limits = l));
	});

	const kinds = $derived(limits ? kindsHint(limits) : '');

	const urls = new Map<File, string>();
	function preview(f: File): string {
		let u = urls.get(f);
		if (!u) {
			u = URL.createObjectURL(f);
			urls.set(f, u);
		}
		return u;
	}

	// Disabled (its files are on their way): the selection stands as it is.
	function take(list: FileList | File[] | null | undefined) {
		if (disabled) return;
		refused = [];
		if (!list) return;
		const r = checkFiles(Array.from(list), limits, files.length);
		files = [...files, ...r.ok];
		refused = r.refused;
	}

	/** Offer files from elsewhere (a composer's paste): the same checks as a
	 *  drop or a pick. */
	export function add(list: File[] | FileList) {
		take(list);
	}

	// The dialog's Browse… opens this same input; while it is up, what is
	// chosen goes to the dialog, to be attached with the rest on its Attach.
	function onPick(e: Event) {
		const list = (e.target as HTMLInputElement).files;
		if (choosing && list) modal?.offer(list);
		else take(list);
		if (inputEl) inputEl.value = ''; // allow re-picking the same file
	}
	function confirm(items: Attachable[]) {
		refused = [];
		files = [...files, ...items];
	}
	const remove = (i: number) => (files = files.filter((_, j) => j !== i));
</script>

<div class="attach">
	<div class="zone" use:dropTarget={{ ondrop: take, onover: (o) => (over = o), disabled }}>
		<button
			type="button"
			class="btn-dashed drop"
			class:over
			class:compact
			{disabled}
			onclick={() => (choosing = true)}
		>
			<span class="clip">{I.attach}</span>
			<span>{label ?? t('attach.label')}</span>
			{#if limits && !compact}
				<span class="faint wide-only"
					>{t('attach.max', { size: fmtBytes(limits.maxBytes) })}{kinds ? ` · ${kinds}` : ''}</span
				>
			{/if}
		</button>
	</div>
	<input bind:this={inputEl} type="file" multiple hidden onchange={onPick} />
	<AttachModal
		bind:this={modal}
		bind:open={choosing}
		{limits}
		held={files.length}
		{workshop}
		onbrowse={() => inputEl?.click()}
		onconfirm={confirm}
	/>
	{#if files.length || refused.length}
		<div class="chips">
			{#each files as f, i (i)}
				{#if isPickedArtifact(f)}
					<FileChip
						name={f.filename}
						size={f.size}
						thumb={f.mime.startsWith('image/') ? api.files.snapshotUrl(f.snapshotId) : undefined}
						badge={t('attach.artifactChip', { run: shortId(f.runId), stage: f.stageId })}
						onremove={disabled ? undefined : () => remove(i)}
					/>
				{:else}
					<FileChip
						name={f.name}
						size={f.size}
						thumb={f.type.startsWith('image/') ? preview(f) : undefined}
						onremove={disabled ? undefined : () => remove(i)}
					/>
				{/if}
			{/each}
			{#each refused as r, i (i)}
				<FileChip name={r.name} state="refused" reason={r.why} />
			{/each}
		</div>
	{/if}
</div>

<style>
	.attach {
		display: flex;
		flex-direction: column;
		gap: 8px;
		min-width: 0;
	}
	/* The drop zone (DESIGN 4.15): dashed, lights up under a dragged file. */
	.drop {
		width: 100%;
		justify-content: center;
		flex-wrap: wrap;
		white-space: normal;
		padding: 12px;
		text-align: center;
	}
	.drop.compact {
		justify-content: flex-start;
		padding: 6px 10px;
	}
	.drop:hover,
	.drop.over {
		border-color: var(--brand);
		background: var(--brand-bg);
		color: var(--text);
	}
	.clip {
		font-size: var(--fs-body);
	}
	.chips {
		gap: 6px;
	}
	@media (pointer: coarse) {
		.chips {
			gap: 8px;
		}
	}
</style>
