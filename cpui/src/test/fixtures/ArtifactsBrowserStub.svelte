<script lang="ts">
	// ArtifactsBrowser without the library, for the picker's tests: shows the
	// scope and the cap it was given, picks the one row `aSnapshotRow()` (as
	// "pick plan.md"), and widens the scope as its workshop filter would.
	//   vi.mock('$lib/artifacts-ui/ArtifactsBrowser.svelte', () =>
	//     import('$test/fixtures/ArtifactsBrowserStub.svelte'));
	import type { SnapshotQuery, SnapshotRow } from '$lib/domain';
	import { aSnapshotRow } from '$test/fixtures';

	let {
		query = $bindable({}),
		project,
		mode = 'browse',
		picked = $bindable([]),
		maxPick
	}: {
		query?: SnapshotQuery;
		project?: string;
		mode?: 'browse' | 'pick';
		picked?: SnapshotRow[];
		maxPick?: number;
	} = $props();
</script>

<section
	aria-label="artifacts browser"
	data-mode={mode}
	data-scope={query.project ?? ''}
	data-project={project ?? ''}
	data-max={maxPick ?? ''}
>
	<button onclick={() => (picked = [...picked, aSnapshotRow()])}>pick plan.md</button>
	<button onclick={() => (query = { ...query, project: undefined })}>all workshops</button>
	<output aria-label="picked">{picked.length}</output>
</section>
