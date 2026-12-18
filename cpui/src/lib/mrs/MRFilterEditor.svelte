<script lang="ts" module>
	let seq = 0;
</script>

<script lang="ts">
	// The filters of a merge requests view, as the view sheet's body: the
	// workshop and repository it reads (the page's picker and every
	// repository when unset), the state, who it is assigned to, written by
	// and waiting on, draft and approved, the target branch, labels from the
	// repository's own list, and free text. A change goes out through
	// onchange as a whole new ViewFilters; nothing is kept here.
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import { errorMessage } from '$lib/core/errors';
	import { tidy, uniqueValues, type MRFilter, type Tri, type ViewFilters } from '$lib/domain/view';
	import { t } from '$lib/i18n/index.svelte';
	import Segmented, { type SegOption } from '$lib/ui/Segmented.svelte';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';
	import TagInput from '$lib/ui/TagInput.svelte';
	import UserMatchField from '$lib/views/UserMatchField.svelte';

	let {
		filters,
		onchange,
		projectId = ''
	}: {
		filters: ViewFilters;
		onchange: (f: ViewFilters) => void;
		/** The page's workshop ('' = every one): whose repositories the label
		 *  suggestions come from while the filters name none. */
		projectId?: string;
	} = $props();

	type State = NonNullable<MRFilter['state']>;

	const uid = `mfe-${++seq}`;
	const mf = $derived<MRFilter>(filters.mrs ?? {});
	const workshop = $derived(fleet.projectById.get(filters.workshop || projectId));
	// The repositories the view reads, as MergeRequestList does: the one it
	// names ('' = the primary), or every published one when it names none
	// or one the workshop no longer has. As a value, so that an edit to
	// another filter reads nothing again.
	const scope = $derived.by(() => {
		if (!workshop) return '[]';
		if (filters.repo === 'repo') return '[""]';
		if (filters.repo && workshop.repos.some((r) => r.name === filters.repo))
			return JSON.stringify([filters.repo]);
		return JSON.stringify(['', ...workshop.repos.filter((r) => r.locator).map((r) => r.name)]);
	});
	let known = $state<string[]>([]);
	// The labels are every one the view can match: those of each repository
	// it reads, of the workshop it names. The page's workshop stands in for
	// any (a view naming none reads whichever the page picks), so its labels
	// are only suggestions; so are they when a repository's could not be read.
	let complete = $state(false);
	let loadError = $state('');
	// A later scope's labels win over an earlier one's landing late.
	let reads = 0;

	async function read(id: string, repos: string[], named: boolean) {
		const mine = ++reads;
		loadError = '';
		known = [];
		complete = false;
		if (!id) return;
		const got = await Promise.allSettled(
			repos.map((repo) => api.projects.mrLabels(id, repo || undefined))
		);
		if (mine !== reads) return;
		known = uniqueValues(got.flatMap((r) => (r.status === 'fulfilled' ? r.value : [])));
		const failed = got.find((r) => r.status === 'rejected');
		loadError = failed?.status === 'rejected' ? errorMessage(failed.reason) : '';
		complete = named && !failed;
	}

	// Read on the values alone: a new filters object (every edit, every key
	// typed in a name) with the same scope reads nothing again.
	const workshopId = $derived(workshop?.id ?? '');
	const named = $derived(!!filters.workshop);
	$effect(() => {
		void read(workshopId, JSON.parse(scope) as string[], named);
	});

	const workshops = $derived<SelectOption[]>([
		{ value: '', label: t('filters.workshop.page') },
		...fleet.projects.map((p) => ({ value: p.id, label: p.name }))
	]);
	// A repository is the workshop's checkout name: 'repo' is the primary,
	// the others are the published extras (one without a locator has no
	// merge requests).
	const repos = $derived<SelectOption[]>([
		{ value: '', label: t('filters.mr.repoAll') },
		{ value: 'repo', label: t('filters.mr.repoMain') },
		...(workshop?.repos ?? [])
			.filter((r) => r.locator)
			.map((r) => ({ value: r.name, label: r.name })),
		// One the view names that the workshop no longer has stays pickable.
		...(filters.repo &&
		filters.repo !== 'repo' &&
		!workshop?.repos.some((r) => r.name === filters.repo)
			? [{ value: filters.repo, label: filters.repo }]
			: [])
	]);
	const states: SegOption<State>[] = [
		{ value: '', label: t('filters.mr.open') },
		{ value: 'merged', label: t('filters.mr.merged') },
		{ value: 'closed', label: t('filters.mr.closed') },
		{ value: 'any', label: t('filters.mr.any') }
	];
	const drafts: SegOption<Tri>[] = [
		{ value: '', label: t('filters.either') },
		{ value: 'yes', label: t('filters.mr.draft') },
		{ value: 'no', label: t('filters.mr.ready') }
	];
	const approvals: SegOption<Tri>[] = [
		{ value: '', label: t('filters.either') },
		{ value: 'yes', label: t('filters.mr.approved') },
		{ value: 'no', label: t('filters.mr.notApproved') }
	];
	const labelSuggestions = $derived<SelectOption[]>(
		known.filter((l) => !mf.labels?.includes(l)).map((l) => ({ value: l, label: l }))
	);

	function set(patch: Partial<ViewFilters>) {
		onchange(tidy({ ...filters, ...patch }) ?? {});
	}
	function setMRs(patch: Partial<MRFilter>) {
		set({ mrs: tidy({ ...mf, ...patch }) });
	}
	const addLabel = (l: string) => setMRs({ labels: uniqueValues([...(mf.labels ?? []), l]) });
	// With every label the view can match known, a label is one of them;
	// otherwise, any.
	const knownLabel = (v: string) =>
		complete && known.length && !known.includes(v) ? t('filters.labels.unknown') : null;
</script>

<div class="fe">
	<div class="field">
		<label for="{uid}-ws">{t('filters.workshop')}</label>
		<Select
			id="{uid}-ws"
			options={workshops}
			value={filters.workshop ?? ''}
			onchange={(v) => set({ workshop: v })}
		/>
	</div>

	<div class="field">
		<label for="{uid}-repo">{t('filters.mr.repo')}</label>
		<Select
			id="{uid}-repo"
			options={repos}
			value={filters.repo ?? ''}
			onchange={(v) => set({ repo: v })}
		/>
	</div>

	<div class="field">
		<label for="{uid}-text">{t('filters.text')}</label>
		<input
			id="{uid}-text"
			type="search"
			enterkeyhint="done"
			autocomplete="off"
			value={filters.text ?? ''}
			onchange={(e) => set({ text: e.currentTarget.value.trim() })}
		/>
	</div>

	<div class="field">
		<span class="field-label">{t('filters.mr.state')}</span>
		<Segmented
			glass={false}
			label={t('filters.mr.state')}
			options={states}
			value={mf.state ?? ''}
			onchange={(v) => setMRs({ state: v })}
		/>
	</div>

	<UserMatchField
		label={t('filters.mr.assignee')}
		value={mf.assignee}
		onchange={(v) => setMRs({ assignee: v })}
	/>
	<UserMatchField
		label={t('filters.mr.author')}
		value={mf.author}
		onchange={(v) => setMRs({ author: v })}
	/>
	<div class="field">
		<UserMatchField
			label={t('filters.mr.reviewer')}
			value={mf.reviewer}
			onchange={(v) => setMRs({ reviewer: v })}
		/>
		<span class="help wide-only">{t('filters.mr.reviewerHelp')}</span>
	</div>

	<div class="field">
		<span class="field-label">{t('filters.mr.draftLabel')}</span>
		<Segmented
			glass={false}
			label={t('filters.mr.draftLabel')}
			options={drafts}
			value={mf.draft ?? ''}
			onchange={(v) => setMRs({ draft: v })}
		/>
	</div>

	<div class="field">
		<span class="field-label">{t('filters.mr.approvedLabel')}</span>
		<Segmented
			glass={false}
			label={t('filters.mr.approvedLabel')}
			options={approvals}
			value={mf.approved ?? ''}
			onchange={(v) => setMRs({ approved: v })}
		/>
	</div>

	<div class="field">
		<label for="{uid}-target">{t('filters.mr.target')}</label>
		<input
			id="{uid}-target"
			class="mono"
			autocapitalize="off"
			autocomplete="off"
			spellcheck="false"
			value={mf.target ?? ''}
			onchange={(e) => setMRs({ target: e.currentTarget.value.trim() })}
		/>
	</div>

	<div class="field">
		<span class="field-label">{t('filters.labels')}</span>
		<TagInput
			mono={false}
			words
			placeholder={t('filters.labels.type')}
			validate={knownLabel}
			bind:values={() => mf.labels ?? [], (v) => setMRs({ labels: v })}
		/>
		{#if labelSuggestions.length}
			<Select
				label={t('filters.labels.add')}
				placeholder={t('filters.labels.add')}
				options={labelSuggestions}
				searchable
				bind:value={() => undefined, (v) => v && addLabel(v)}
			/>
		{/if}
		{#if loadError}
			<span class="error">{t('filters.labels.error', { error: loadError })}</span>
		{:else}
			<span class="help wide-only">{t('filters.labels.help')}</span>
		{/if}
	</div>
</div>

<style>
	.fe {
		display: flex;
		flex-direction: column;
		gap: 14px;
	}
</style>
