<script lang="ts">
	// "Archive all" on the Runs list's Finished tab: archives the runs it is
	// given — those the list shows, not yet archived, that the person may
	// operate — each through the one-run archive (archiveAll), after one
	// confirm. Nothing to archive, no button.
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import type { Run } from '$lib/domain';
	import { t, th } from '$lib/i18n/index.svelte';
	import { confirmDialog } from '$lib/ui/confirm.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import { archiveAll } from './archiveAll';

	let { runs }: { runs: Run[] } = $props();
	let busy = $state(false);

	async function archive() {
		const ids = runs.map((r) => r.id);
		const count = ids.length;
		const ok = await confirmDialog({
			title: t('page.runs.archiveAllTitle', { count }),
			body: th('page.runs.archiveAllBody', { count }),
			action: t('page.runs.archiveAllAction', { count })
		});
		if (!ok) return;
		busy = true;
		try {
			const { archived, failed } = await archiveAll(ids, api.runs.archive);
			await fleet.refresh();
			if (failed.length)
				toast(
					t('page.runs.archivedSome', {
						n: archived.length,
						total: count,
						failed: failed.length,
						error: failed[0].error
					}),
					{ tone: 'warn' }
				);
			else toast(t('page.runs.archivedAll', { count }));
		} finally {
			busy = false;
		}
	}
</script>

{#if runs.length}
	<button class="btn-danger" onclick={archive} disabled={busy} aria-busy={busy}
		>{t('page.runs.archiveAll', { count: runs.length })}</button
	>
{/if}
