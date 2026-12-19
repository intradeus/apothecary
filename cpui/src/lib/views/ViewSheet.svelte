<script lang="ts">
	// One view in a sheet: its name and its filters, then Save (and Delete,
	// for a view that exists). With no view it makes a new one: from
	// scratch, or, opened on All with filters set, "Save as view" keeps
	// those. The page brings its kind's editor as the `editor` snippet; it
	// gets the filters being edited and hands a new set back through
	// onchange. At the bottom of a phone, on the right elsewhere.
	import type { Snippet } from 'svelte';
	import { untrack } from 'svelte';
	import { errorMessage } from '$lib/core/errors';
	import { I } from '$lib/design/icons';
	import { filtersEmpty, type View, type ViewFilters } from '$lib/domain/view';
	import { t, th } from '$lib/i18n/index.svelte';
	import { confirmDialog } from '$lib/ui/confirm.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Sheet from '$lib/ui/Sheet.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import { viewport } from '$lib/ui/viewport.svelte';
	import type { ViewStore } from './views.svelte';

	/** The engine's limit on a view's name, in characters. */
	const NAME_MAX = 80;

	let {
		store,
		open = $bindable(false),
		view,
		filters,
		fresh = false,
		editor,
		onsaved,
		ondeleted
	}: {
		store: ViewStore;
		open: boolean;
		/** The view to edit; none = a new one. */
		view?: View;
		/** Where the editor starts: the view's filters, or All's. */
		filters: ViewFilters;
		/** A New view, whatever its filters start from (a workshop's tab
		 *  starts one on its workshop): never "Save as view". */
		fresh?: boolean;
		editor: Snippet<[{ filters: ViewFilters; onchange: (f: ViewFilters) => void }]>;
		onsaved?: (v: View) => void;
		ondeleted?: (id: string) => void;
	} = $props();

	// The form, started over each time the sheet opens: before it renders,
	// so the editor never starts from the last one's filters. Each opening
	// is a session of its own: a save or delete still pending from an
	// earlier one (the sheet closes while it waits) neither disables, nor
	// closes, nor errs into, nor navigates away from the editor open now.
	let name = $state('');
	let draft = $state.raw<ViewFilters>({});
	let tried = $state(false);
	let busy = $state(false);
	let failed = $state<{ cause: string; detail: string } | null>(null);
	let session = 0;

	$effect.pre(() => {
		if (!open) return;
		untrack(() => {
			session++;
			name = view?.name ?? '';
			draft = filters;
			tried = false;
			busy = false;
			failed = null;
		});
	});

	/** A write's outcome, for the session that made it: done, it closes
	 *  the sheet and tells the page, unless another session has opened
	 *  since; refused, it shows in the sheet while that session is still
	 *  open, and as a toast once it is not. Either way the store holds
	 *  what the engine answered. */
	async function write<T>(cause: string, run: () => Promise<T>, done: (r: T) => void) {
		const mine = session;
		busy = true;
		failed = null;
		try {
			const r = await run();
			if (mine === session) {
				open = false;
				done(r);
			}
		} catch (err) {
			if (mine === session && open) failed = { cause, detail: errorMessage(err) };
			else toast(`${cause}: ${errorMessage(err)}`, { tone: 'bad' });
		} finally {
			if (mine === session) busy = false;
		}
	}

	/** Opened on All with filters set: they are what gets saved. */
	const saveAs = $derived(!view && !fresh && !filtersEmpty(store.kind, filters));
	const title = $derived(
		view ? t('views.sheet.edit') : saveAs ? t('views.sheet.saveAs') : t('views.sheet.new')
	);
	const nameProblem = $derived(
		!name.trim()
			? t('views.nameRequired')
			: [...name.trim()].length > NAME_MAX
				? t('views.nameTooLong', { max: NAME_MAX })
				: ''
	);

	async function save(e: SubmitEvent) {
		e.preventDefault();
		tried = true;
		if (nameProblem || busy) return;
		const id = view?.id;
		const n = name.trim();
		await write(
			t('views.saveError'),
			() => (id ? store.update(id, n, draft) : store.create(n, draft)),
			(saved) => {
				toast(t('views.saved', { name: saved.name }), { tone: 'ok' });
				onsaved?.(saved);
			}
		);
	}

	async function remove({ id, name: was }: View) {
		const ok = await confirmDialog({
			title: t('views.deleteTitle'),
			body: th('views.deleteBody', { name: was }),
			action: t('views.deleteAction'),
			tone: 'danger'
		});
		if (!ok) return;
		await write(
			t('views.deleteError'),
			() => store.remove(id),
			() => {
				toast(t('views.deleted', { name: was }), { tone: 'ok' });
				ondeleted?.(id);
			}
		);
	}
</script>

<Sheet bind:open side={viewport.phone ? 'bottom' : 'right'} label={title}>
	<form class="vs island" onsubmit={save} novalidate>
		<header>
			<h2 class="truncate">{title}</h2>
			<button
				type="button"
				class="btn-icon"
				aria-label={t('views.close')}
				onclick={() => (open = false)}>{I.close}</button
			>
		</header>
		<div class="body">
			<div class="field">
				<label for="view-name">{t('views.name')}</label>
				<input
					id="view-name"
					type="text"
					bind:value={name}
					placeholder={t('views.namePlaceholder')}
					autocomplete="off"
					enterkeyhint="done"
					aria-invalid={tried && !!nameProblem}
					aria-describedby={tried && nameProblem ? 'view-name-problem' : undefined}
				/>
				{#if tried && nameProblem}<p class="error" id="view-name-problem">{nameProblem}</p>{/if}
			</div>
			{@render editor({ filters: draft, onchange: (f) => (draft = f) })}
		</div>
		<footer>
			{#if failed}<ErrorCard cause={failed.cause} detail={failed.detail} />{/if}
			<div class="form-actions">
				{#if view}
					{@const v = view}
					<button type="button" class="btn btn-danger" disabled={busy} onclick={() => remove(v)}
						>{t('views.delete')}</button
					>
				{/if}
				<button type="submit" class="btn btn-primary" disabled={busy}
					>{saveAs ? t('views.saveAs') : t('views.save')}</button
				>
			</div>
		</footer>
	</form>
</Sheet>

<style>
	.vs {
		width: min(480px, 100vw);
		height: 100%;
		display: flex;
		flex-direction: column;
	}
	header {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 16px 20px 8px;
	}
	h2 {
		flex: 1;
		min-width: 0;
		font-size: var(--fs-title);
	}
	.body {
		flex: 1;
		min-height: 0;
		overflow: auto;
		overscroll-behavior: contain;
		padding: 8px 20px;
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
	footer {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding: 12px 20px 16px;
		border-top: 1px solid var(--line);
	}
	/* A bottom sheet: the whole width, as tall as its form up to the sheet's
	 * own cap, the fields scrolling between the title and the actions. */
	@media (max-width: 760px) {
		.vs {
			width: 100%;
			height: auto;
			max-height: 85dvh;
		}
	}
</style>
