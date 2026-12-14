<script lang="ts">
	// 1 · Repository: the account, a browser of what it can see (picking one
	// fills the fields below, and the workshop's name if it has none yet), the
	// primary repository, the format its tickets' branches are named by, the
	// additional ones.
	import { errorMessage } from '$lib/core/errors';
	import { api } from '$lib/api';
	import type { ExtraRepo, Integration, Repo } from '$lib/domain';
	import { to } from '$lib/core/urls';
	import Select, { type SelectOption } from '$lib/ui/Select.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import SearchInput from '$lib/ui/SearchInput.svelte';
	import { I } from '$lib/design/icons';
	import { t, th } from '$lib/i18n/index.svelte';
	import {
		branchFormatError,
		DEFAULT_BRANCH_FORMAT,
		MAX_BRANCH_FORMAT,
		renderBranch
	} from '$lib/core/branchname';
	import FormPane from './FormPane.svelte';
	import ExtraRepos from './ExtraRepos.svelte';

	let {
		repoAccounts,
		repoAccountId = $bindable(),
		repoURL = $bindable(),
		locator = $bindable(),
		defaultBranch = $bindable(),
		agentsMD = $bindable(),
		branchFormat = $bindable(),
		name = $bindable(),
		extraRepos = $bindable(),
		shared = false
	}: {
		repoAccounts: Integration[];
		repoAccountId: string;
		repoURL: string;
		locator: string;
		defaultBranch: string;
		agentsMD: string;
		branchFormat: string;
		name: string;
		extraRepos: ExtraRepo[];
		/** The workshop is someone else's: its repository account is its
		 *  owner's, which the caller cannot see, browse or replace, so it is
		 *  kept as it is and none of the caller's own is offered. */
		shared?: boolean;
	} = $props();

	const repoAccountOptions = $derived<SelectOption[]>(
		repoAccounts.map((f) => ({ value: f.id, label: `${f.name} (${f.kind})` }))
	);

	// The branch format's help and errors show the placeholders as text: as
	// params, so the catalogue's own {…} never swallows them.
	const placeholders = {
		type: '{ticket_type}',
		number: '{ticket_number}',
		title: '{ticket_title}'
	};
	const formatError = $derived(branchFormatError(branchFormat.trim()));
	const formatErrorText = $derived(
		formatError &&
			t(`form.project.branchFormatError.${formatError.code}`, {
				...placeholders,
				max: MAX_BRANCH_FORMAT,
				name:
					formatError.code === 'unknown'
						? `{${formatError.name}}`
						: formatError.code === 'ref'
							? formatError.name
							: ''
			})
	);

	function addExtra(r?: Repo) {
		extraRepos = [
			...extraRepos,
			{
				name: r ? (r.name.split('/').pop() ?? r.name).toLowerCase() : '',
				url: r?.url ?? '',
				locator: r?.locator ?? '',
				defaultBranch: r?.defaultBranch || 'main'
			}
		];
	}

	// Repo picker.
	let repos = $state<Repo[] | null>(null);
	let repoQuery = $state('');
	let loadingRepos = $state(false);
	let repoError = $state('');

	const shownRepos = $derived(
		(repos ?? []).filter((r) => {
			const q = repoQuery.trim().toLowerCase();
			return !q || r.name.toLowerCase().includes(q) || r.url.toLowerCase().includes(q);
		})
	);

	async function loadRepos() {
		loadingRepos = true;
		repoError = '';
		repos = null;
		try {
			repos = await api.integrations.repos(repoAccountId);
		} catch (e) {
			repoError = errorMessage(e);
		} finally {
			loadingRepos = false;
		}
	}

	function pickRepo(r: Repo) {
		repoURL = r.url;
		locator = r.locator;
		if (r.defaultBranch) defaultBranch = r.defaultBranch;
		if (!name) name = r.name.split('/').pop() ?? r.name;
		repos = null;
	}
</script>

<FormPane
	id="repository"
	step={1}
	title={t('form.project.repoHead')}
	lead={t('form.project.repoSub')}
>
	<div class="grid2">
		{#if shared}
			<div class="field">
				<span class="field-label">{t('form.project.repoAccount')}</span>
				<div class="help">{t('form.project.ownersRepoAccount')}</div>
			</div>
		{:else}
			<div class="field">
				<label for="p-repo-account">{t('form.project.repoAccount')}</label>
				<div class="row nowrap">
					<Select
						id="p-repo-account"
						options={repoAccountOptions}
						bind:value={repoAccountId}
						required
					/>
					<button
						type="button"
						class="btn-sel"
						onclick={loadRepos}
						disabled={!repoAccountId || loadingRepos}
						aria-busy={loadingRepos}
						>{loadingRepos ? t('form.project.loading') : t('form.project.browse')}</button
					>
				</div>
				{#if repoAccounts.length === 0}
					<div class="error">
						{@html th('form.project.noRepoAccount', { href: to.system('integrations') })}
					</div>
				{/if}
			</div>
		{/if}
	</div>

	{#if repoError}<ErrorCard
			cause={t('form.project.listFail')}
			detail={repoError}
			onretry={loadRepos}
		/>{/if}
	{#if repos}
		<div class="browser card-in materialize">
			<div class="row nowrap bh">
				<SearchInput
					bind:value={repoQuery}
					width={480}
					placeholder={t('form.project.filterRepos', { count: repos.length })}
				/>
				<span class="spacer"></span>
				<button type="button" class="btn-ghost btn-sm" onclick={() => (repos = null)}
					>{t('form.project.close')}</button
				>
			</div>
			<div class="blist">
				{#each shownRepos as r (r.locator)}
					<div class="br">
						<span class="truncate">{r.name}</span>
						<span class="mono faint wide-only">{r.defaultBranch}</span>
						<button type="button" class="btn-sm btn-sel" onclick={() => pickRepo(r)}
							>{t('form.project.use')}</button
						>
						<button
							type="button"
							class="btn-sm"
							title={t('form.project.addExtraTitle')}
							onclick={() => addExtra(r)}>{I.add} {t('form.project.extra')}</button
						>
					</div>
				{:else}
					<div class="empty-line">
						{repos.length ? t('form.project.noMatch') : t('form.project.noneVisible')}
					</div>
				{/each}
			</div>
		</div>
	{/if}

	<div class="grid2">
		<div class="field wide">
			<label for="p-url">{t('form.project.repoUrl')}</label>
			<input
				id="p-url"
				class="mono"
				bind:value={repoURL}
				required
				placeholder="https://gitlab.com/group/project.git"
				inputmode="url"
				autocapitalize="off"
				autocomplete="off"
				spellcheck="false"
			/>
		</div>
		<div class="field">
			<label for="p-locator">{t('form.project.locator')}</label>
			<input
				id="p-locator"
				bind:value={locator}
				required
				class="mono"
				autocapitalize="off"
				autocomplete="off"
				spellcheck="false"
			/>
			<div class="help">{t('form.project.locatorHelp')}</div>
		</div>
		<div class="field">
			<label for="p-branch">{t('form.project.defaultBranch')}</label>
			<input
				id="p-branch"
				class="mono"
				bind:value={defaultBranch}
				autocapitalize="off"
				autocomplete="off"
				spellcheck="false"
			/>
			<div class="help">{t('form.project.defaultBranchHelp')}</div>
		</div>
		<div class="field">
			<label for="p-agentsmd">{t('form.project.agentGuide')}</label>
			<input
				id="p-agentsmd"
				class="mono"
				bind:value={agentsMD}
				placeholder="AGENTS.md"
				autocapitalize="off"
				autocomplete="off"
				spellcheck="false"
			/>
			<div class="help">{t('form.project.agentGuideHelp')}</div>
		</div>
		<div class="field wide">
			<label for="p-branch-format">{t('form.project.branchFormat')}</label>
			<input
				id="p-branch-format"
				class="mono"
				bind:value={branchFormat}
				placeholder={DEFAULT_BRANCH_FORMAT}
				aria-invalid={!!formatError}
				autocapitalize="off"
				autocomplete="off"
				spellcheck="false"
			/>
			<div class="help">{@html th('form.project.branchFormatHelp', placeholders)}</div>
			{#if formatErrorText}
				<div class="error">{formatErrorText}</div>
			{:else}
				<div class="help mono">
					{t('form.project.branchFormatPreview', {
						name: renderBranch(branchFormat.trim(), 'feat', 'PROJ-123', 'Add footnotes')
					})}
				</div>
			{/if}
		</div>
	</div>

	<ExtraRepos bind:rows={extraRepos} onadd={() => addExtra()} />
</FormPane>

<style>
	.browser {
		overflow: hidden;
	}
	.bh {
		padding: 8px;
		border-bottom: 1px solid var(--line);
	}
	.blist {
		max-height: 250px;
		overflow: auto;
		overscroll-behavior: contain;
	}
	.br {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto auto auto;
		gap: 10px;
		align-items: center;
		padding: 6px 10px;
		border-top: 1px solid var(--line);
		font-size: var(--fs-ui);
	}
	.br:first-child {
		border-top: 0;
	}
	.br:hover {
		background: var(--fill-1);
	}
	.br .mono {
		font-size: var(--fs-meta);
	}
	/* A phone: the repository's name over its two buttons, which share the
	   row; its default branch is left out. */
	@media (max-width: 760px) {
		.br {
			grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
			row-gap: 6px;
			padding: 8px 10px;
		}
		.br > .truncate {
			grid-column: 1 / -1;
		}
	}
</style>
