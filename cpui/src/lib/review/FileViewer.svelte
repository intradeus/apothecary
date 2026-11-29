<script lang="ts">
	// Files to look at, in the review workbench's frame: the list (or tree)
	// and the open file's outline on the left, the file large in the middle,
	// j/k (and ] [) stepping through them. Read-only by default — artifacts,
	// a run's outputs. With commenting (the review being written) it also
	// takes the comment side pane and the selection composer, shows the
	// comments on the file and reports selections on an HTML page.
	//
	// What may be rendered is FileView's call: an image shown, a text read
	// from its snapshot, an HTML page in its sandboxed frame, anything else
	// offered as a download.
	import type { Snippet } from 'svelte';
	import { perFile, type CommentAnchor, type DraftComment } from '$lib/review/reviewDoc';
	import type { ReviewFiles, ShownFile } from './files.svelte';
	import type { FrameSelection } from './frameBridge';
	import ReviewLayout from './ReviewLayout.svelte';
	import FileList from './FileList.svelte';
	import FileView from './FileView.svelte';
	import Outline from './Outline.svelte';
	import FileLayoutSwitch from '$lib/app/FileLayoutSwitch.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import { t } from '$lib/i18n/index.svelte';

	let {
		set,
		commenting = false,
		actions,
		side,
		composer,
		onselect,
		comments = [],
		active = null,
		pending = null,
		raisedAt,
		embedded = false,
		view = $bindable(null)
	}: {
		set: ReviewFiles;
		/** Opt-in: the side pane, the composer, the comments and the
		 *  selection hook count only when on. */
		commenting?: boolean;
		/** In the open file's head (a download, a link, prev/next…). */
		actions?: Snippet<[ShownFile]>;
		/** The comment side pane (commenting only). */
		side?: Snippet;
		/** The selection composer (commenting only). */
		composer?: Snippet;
		/** A selection on an HTML page (commenting only). */
		onselect?: (s: FrameSelection) => void;
		/** Every comment, on any file (commenting only). */
		comments?: DraftComment[];
		/** The comment to highlight. */
		active?: string | null;
		/** The selection a comment is being written on. */
		pending?: CommentAnchor | null;
		/** When the files were captured; else each file's own capture time. */
		raisedAt?: string;
		embedded?: boolean;
		/** The open file's view, to anchor selections and reveal comments. */
		view?: FileView | null;
	} = $props();

	const shown = $derived(commenting ? comments : []);
	const file = $derived(set.file);
	const doc = $derived(set.docs.get(set.current));
	const here = $derived(shown.filter((c) => c.path === set.current));
	const counts = $derived(perFile(shown));
</script>

<ReviewLayout {embedded} onstep={(d) => set.step(d)} side={commenting ? side : undefined}>
	{#snippet nav()}
		<div class="pane-head">
			<h2>{t('doc.files')}</h2>
			{#if set.files.length > 1}<span class="spacer"></span><FileLayoutSwitch />{/if}
		</div>
		{#if set.loading}
			<div class="pane-body"><Skeleton lines={3} height={10} /></div>
		{:else}
			<FileList
				files={set.files}
				current={set.current}
				{counts}
				viewed={set.viewed}
				onpick={(p) => void set.open(p)}
			/>
		{/if}
		{#if file?.kind === 'text' && doc?.rendered && !doc.error}
			<div class="pane-head sub"><h2>{t('doc.outline')}</h2></div>
			<Outline
				blocks={doc.blocks}
				headings={doc.format === 'html' ? (view?.outline() ?? []) : undefined}
				commentBlocks={view?.commentBlocks() ?? []}
				onjump={(i) => view?.jump(i)}
			/>
		{/if}
	{/snippet}

	{#snippet main()}
		{#if set.loading}
			<div class="doc-scroll"><div class="paper"><Skeleton lines={10} /></div></div>
		{:else if !file}
			<div class="doc-scroll"><div class="paper"><ErrorCard cause={set.error} /></div></div>
		{:else}
			{#key file.path}
				{#snippet head()}{@render actions?.(file)}{/snippet}
				<FileView
					bind:this={view}
					{file}
					{doc}
					comments={here}
					{active}
					pending={commenting ? pending : null}
					raisedAt={raisedAt ?? file.createdAt ?? ''}
					scrolls={set.scrolls}
					onselect={commenting ? onselect : undefined}
					actions={head}
				>
					{#snippet picker()}
						<FileList
							variant="select"
							files={set.files}
							current={set.current}
							{counts}
							viewed={set.viewed}
							onpick={(p) => void set.open(p)}
						/>
					{/snippet}
				</FileView>
			{/key}
		{/if}
	{/snippet}
</ReviewLayout>

{#if commenting}{@render composer?.()}{/if}

<style>
	.sub {
		border-top: 1px solid var(--line);
	}
</style>
