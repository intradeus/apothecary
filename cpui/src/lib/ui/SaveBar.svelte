<script lang="ts">
	import { t } from '$lib/i18n/index.svelte';
	// The sticky save bar at the foot of an editable page (settings, setup):
	// a note on the left, the unsaved indicator, Discard and Save. "Saved"
	// confirms for a few seconds after a save lands (completion feedback).
	// On a phone with extra controls, those take the first row and the
	// buttons share the second, Save the larger share.
	import type { Snippet } from 'svelte';

	let {
		dirty,
		busy = false,
		savedAt = null,
		note,
		saveLabel = 'Save',
		/** Save is the surrounding form's submit button (native validation
		 *  runs first); otherwise it calls onsave. */
		submit = false,
		onsave,
		ondiscard,
		oncancel,
		extra
	}: {
		dirty: boolean;
		busy?: boolean;
		/** ms epoch of the last successful save. */
		savedAt?: number | null;
		note?: string;
		saveLabel?: string;
		submit?: boolean;
		onsave?: () => void;
		ondiscard?: () => void;
		/** A Cancel button (leave without saving), always pressable. */
		oncancel?: () => void;
		/** Extra controls before the buttons (a "run envcheck after" toggle). */
		extra?: Snippet;
	} = $props();

	let now = $state(Date.now());
	$effect(() => {
		if (!savedAt) return;
		now = Date.now();
		const h = setTimeout(() => (now = Date.now()), 4000);
		return () => clearTimeout(h);
	});
	const justSaved = $derived(!!savedAt && !dirty && now - savedAt < 4000);
</script>

<div class="sb island" class:has-extra={!!extra}>
	{#if note}<span class="help wide-only">{note}</span>{/if}
	<span class="grow"></span>
	{#if dirty}
		<span class="unsaved">{t('ui.save.unsaved')}</span>
	{:else if justSaved}
		<span class="saved materialize">{t('ui.save.saved')}</span>
	{/if}
	<!-- display: contents but on a phone with extra controls: rows of their own. -->
	{#if extra}<span class="extra">{@render extra()}</span>{/if}
	<span class="btns">
		{#if oncancel}<button type="button" class="btn-ghost" onclick={oncancel}
				>{t('common.cancel')}</button
			>{/if}
		{#if ondiscard}<button
				type="button"
				class="btn-ghost"
				disabled={!dirty || busy}
				onclick={ondiscard}>{t('ui.save.discard')}</button
			>{/if}
		<button
			type={submit ? 'submit' : 'button'}
			class="btn-primary btn-md"
			disabled={!dirty || busy}
			aria-busy={busy}
			onclick={submit ? undefined : onsave}>{saveLabel}</button
		>
	</span>
</div>

<style>
	/* Docked to the window's bottom edge (--foot-stick): flat underneath. */
	.sb {
		position: sticky;
		bottom: var(--foot-stick);
		border-bottom-left-radius: 0;
		border-bottom-right-radius: 0;
		border-bottom: 0;
		z-index: var(--z-float);
		display: flex;
		align-items: center;
		gap: 10px;
		flex-wrap: wrap;
		/* Its trailing end keeps clear of the corner's buttons (FabCorner). */
		padding: 8px calc(10px + var(--fab-clear-x)) 8px 14px;
		border-radius: var(--r-group);
	}
	.saved {
		font-size: var(--fs-meta);
		font-weight: 600;
		color: var(--success-text);
	}
	.saved::before {
		content: '✓ ';
	}
	.extra,
	.btns {
		display: contents;
	}
	/* A phone: the extra controls (and the unsaved note) on the first row, the
	   buttons sharing the second, the primary on the right with the larger
	   share. Without extras the bar stays one row. */
	@media (max-width: 760px) {
		.has-extra > .grow {
			display: none;
		}
		.has-extra > .extra {
			order: -1;
			display: flex;
			flex: 1 1 auto;
			flex-wrap: wrap;
			align-items: center;
			gap: 10px;
			min-width: 0;
		}
		.has-extra > .unsaved,
		.has-extra > .saved {
			margin-left: auto;
		}
		.has-extra > .btns {
			display: flex;
			flex: 1 1 100%;
			gap: 8px;
		}
		.has-extra > .btns > button {
			flex: 1 1 0;
			min-width: 0;
		}
		.has-extra > .btns > .btn-primary {
			flex-grow: 2;
		}
	}
</style>
