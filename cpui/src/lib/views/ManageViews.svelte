<script lang="ts">
	// A person's views of one kind, to tidy: rename one in place (Enter or
	// leaving the field saves it), move it up or down with buttons a
	// keyboard reaches, delete it. The order shows at once and goes back if
	// the engine refuses it (ViewStore). At the bottom of a phone, on the
	// right elsewhere.
	import { errorMessage } from '$lib/core/errors';
	import { I } from '$lib/design/icons';
	import type { View } from '$lib/domain/view';
	import { t, th } from '$lib/i18n/index.svelte';
	import { confirmDialog } from '$lib/ui/confirm.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Sheet from '$lib/ui/Sheet.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import { viewport } from '$lib/ui/viewport.svelte';
	import type { ViewStore } from './views.svelte';

	let {
		store,
		open = $bindable(false),
		ondeleted
	}: {
		store: ViewStore;
		open: boolean;
		/** A view was deleted: the page leaves it if it was on it. */
		ondeleted?: (id: string) => void;
	} = $props();

	let failed = $state<{ cause: string; detail: string } | null>(null);

	/** Runs a write, keeping why it failed under the given cause. */
	async function attempt(cause: string, write: () => Promise<unknown>): Promise<boolean> {
		failed = null;
		try {
			await write();
			return true;
		} catch (e) {
			failed = { cause, detail: errorMessage(e) };
			return false;
		}
	}

	async function rename(v: View, input: HTMLInputElement) {
		const name = input.value.trim();
		if (name === v.name) return;
		// A blank name is no name: the field goes back to the one it had.
		const ok =
			!!name && (await attempt(t('views.saveError'), () => store.update(v.id, name, v.filters)));
		if (!ok) input.value = v.name;
	}

	async function remove(v: View) {
		const sure = await confirmDialog({
			title: t('views.deleteTitle'),
			body: th('views.deleteBody', { name: v.name }),
			action: t('views.deleteAction'),
			tone: 'danger'
		});
		if (!sure || !(await attempt(t('views.deleteError'), () => store.remove(v.id)))) return;
		toast(t('views.deleted', { name: v.name }), { tone: 'ok' });
		ondeleted?.(v.id);
	}
</script>

<Sheet bind:open side={viewport.phone ? 'bottom' : 'right'} label={t('views.manage')}>
	<div class="mv island">
		<header>
			<h2 class="truncate">{t('views.manage')}</h2>
			<button
				type="button"
				class="btn-icon"
				aria-label={t('views.close')}
				onclick={() => (open = false)}>{I.close}</button
			>
		</header>
		<div class="body">
			{#if failed}<ErrorCard cause={failed.cause} detail={failed.detail} />{/if}
			{#if !store.views.length}
				<EmptyState compact title={t('views.manage.empty')} />
			{:else}
				<ol>
					{#each store.views as v, i (v.id)}
						<li>
							<input
								type="text"
								value={v.name}
								aria-label={t('views.manage.nameOf', { name: v.name })}
								autocomplete="off"
								enterkeyhint="done"
								onkeydown={(e) => e.key === 'Enter' && e.currentTarget.blur()}
								onchange={(e) => rename(v, e.currentTarget)}
							/>
							<button
								type="button"
								class="btn-icon"
								aria-label={t('views.manage.up', { name: v.name })}
								disabled={i === 0}
								onclick={() => attempt(t('views.moveError'), () => store.move(v.id, -1))}
								>{I.up}</button
							>
							<button
								type="button"
								class="btn-icon"
								aria-label={t('views.manage.down', { name: v.name })}
								disabled={i === store.views.length - 1}
								onclick={() => attempt(t('views.moveError'), () => store.move(v.id, 1))}
								>{I.down}</button
							>
							<button
								type="button"
								class="btn-icon btn-danger"
								aria-label={t('views.manage.delete', { name: v.name })}
								onclick={() => remove(v)}>{I.close}</button
							>
						</li>
					{/each}
				</ol>
			{/if}
		</div>
	</div>
</Sheet>

<style>
	.mv {
		width: min(440px, 100vw);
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
		padding: 8px 20px 20px;
		display: flex;
		flex-direction: column;
		gap: 10px;
	}
	ol {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}
	li {
		display: flex;
		align-items: center;
		gap: 8px;
	}
	input {
		flex: 1;
		min-width: 0;
	}
	/* A bottom sheet: the whole width, as tall as its list up to the sheet's
	 * own cap. */
	@media (max-width: 760px) {
		.mv {
			width: 100%;
			height: auto;
			max-height: 85dvh;
		}
	}
</style>
