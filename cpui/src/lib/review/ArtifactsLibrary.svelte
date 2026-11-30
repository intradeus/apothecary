<script lang="ts">
	// The artifacts library as a page: the browser, its filters and sort in
	// the URL (a link or a reload keeps them), each artifact a link to its own
	// page (ArtifactPage) that walks the same filtered list. On a workshop's
	// tab (`project`) the URL keeps that tab and never names the workshop. An
	// older link naming an artifact by ?open= goes on to its page.
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import type { SnapshotQuery } from '$lib/domain';
	import { to } from '$lib/core/urls';
	import ArtifactsBrowser from '$lib/artifacts-ui/ArtifactsBrowser.svelte';
	import { fromParams, toParams } from '$lib/artifacts-ui/query';

	let { project }: { project?: string } = $props();

	const read = (url: URL): SnapshotQuery => {
		const q = fromParams(url.searchParams);
		if (project) delete q.project;
		return q;
	};

	let query = $state<SnapshotQuery>(read(page.url));
	const params = $derived(toParams(query, project ? { omit: ['project'] } : {}));
	const listHref = (q: SnapshotQuery) => {
		const p = toParams(q, project ? { omit: ['project'] } : {});
		return project ? to.workshopArtifacts(project, p) : to.artifacts(p);
	};
	const nav = (url: string) => goto(url, { replaceState: true, keepFocus: true, noScroll: true });

	// An old link to the viewer that sat on this page: its artifact's page now.
	$effect(() => {
		const id = page.url.searchParams.get('open');
		if (!id) return;
		const p = untrack(() => toParams(read(page.url), project ? { omit: ['project'] } : {}));
		void nav(project ? to.workshopArtifact(project, id, p) : to.artifact(id, p));
	});
	// The URL follows the query (a filter changed) …
	$effect(() => {
		const url = listHref(query);
		if (url !== untrack(() => listHref(read(page.url)))) void nav(url);
	});
	// … and the query follows the URL (a link, the back button).
	$effect(() => {
		const q = read(page.url);
		if (toParams(q).toString() !== untrack(() => toParams(query).toString())) query = q;
	});
</script>

<ArtifactsBrowser
	bind:query
	{project}
	href={(r) => (project ? to.workshopArtifact(project, r.id, params) : to.artifact(r.id, params))}
/>
