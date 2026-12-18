<script lang="ts">
	// A page's saved views as sub-tabs: All, then the person's views in
	// their order, each a link to the page with its `?view=` (All has
	// none). The strip scrolls sideways when it runs out of room, the
	// active tab kept in sight (Tabs' keepInView); Edit (the active view) or
	// Save as view (All's filters, when the page has some), New view and
	// Manage sit at its end, outside the scroll.
	import { I } from '$lib/design/icons';
	import type { View } from '$lib/domain/view';
	import { t } from '$lib/i18n/index.svelte';
	import Tabs, { type TabItem } from '$lib/ui/Tabs.svelte';

	let {
		views,
		active,
		href,
		onnew,
		onmanage,
		onedit,
		onsaveas
	}: {
		views: View[];
		/** The `?view=` in the URL; '' = All. */
		active: string;
		/** The page's URL on a view; undefined = All. */
		href: (view?: string) => string;
		onnew: () => void;
		onmanage: () => void;
		/** Edit the active view; its button shows only on a view's tab. */
		onedit?: () => void;
		/** Save what the page filters on as a new view; its button shows
		 *  only on All, and only when the page passes it. */
		onsaveas?: () => void;
	} = $props();

	const items = $derived<TabItem<string>[]>([
		{ value: '', label: t('views.all'), href: href() },
		...views.map((v) => ({ value: v.id, label: v.name, href: href(v.id) }))
	]);
	const editable = $derived(!!onedit && views.some((v) => v.id === active));
</script>

<div class="view-tabs">
	<div class="strip">
		<Tabs {items} value={active} label={t('views.tabs')} />
	</div>
	{#if editable}
		<button type="button" class="btn-ghost" aria-label={t('views.edit')} onclick={onedit}
			>{t('views.editShort')}</button
		>
	{/if}
	{#if onsaveas && !active}
		<button type="button" class="btn-ghost" onclick={onsaveas}>{t('views.saveAs')}</button>
	{/if}
	<button
		type="button"
		class="btn-icon"
		aria-label={t('views.new')}
		title={t('views.new')}
		onclick={onnew}>{I.add}</button
	>
	{#if views.length}
		<button
			type="button"
			class="btn-icon"
			aria-label={t('views.manage')}
			title={t('views.manage')}
			onclick={onmanage}>{I.more}</button
		>
	{/if}
</div>

<style>
	.view-tabs {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}
	.strip {
		flex: 1;
		min-width: 0;
	}
</style>
