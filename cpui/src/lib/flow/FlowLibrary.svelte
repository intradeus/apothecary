<script lang="ts">
	// The flow library: one's own flows and the built-ins, each with what its
	// runs start on and the workshops whose configurations name it. New flow
	// starts from the skeleton; a built-in or a flow is copied under a name.
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api } from '$lib/api';
	import { session } from '$lib/app/session.svelte';
	import { errorMessage } from '$lib/core/errors';
	import { to } from '$lib/core/urls';
	import { I } from '$lib/design/icons';
	import type { Flow } from '$lib/domain';
	import CopyFlow from '$lib/flow/CopyFlow.svelte';
	import NameFlowDialog from '$lib/flow/NameFlowDialog.svelte';
	import { flowSkeleton } from '$lib/flow/skeleton';
	import { t } from '$lib/i18n/index.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import HeaderAction from '$lib/ui/HeaderAction.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import { toast } from '$lib/ui/toast.svelte';

	let flows = $state<Flow[]>([]);
	let loaded = $state(false);
	let error = $state('');
	let creating = $state(false);
	let copying = $state<Flow | null>(null);

	// One's library is written by any account but a guest's.
	const canWrite = $derived(!!session.user && !session.guest);
	const deny = $derived(canWrite ? undefined : t('common.needsPermission'));
	/** The names a new flow or a copy cannot take: one's own flows. */
	const own = $derived(flows.filter((f) => !f.builtin).map((f) => f.name));

	const refresh = async () => {
		try {
			flows = await api.flows.list();
			loaded = true;
			error = '';
		} catch (e) {
			error = errorMessage(e);
		}
	};
	onMount(refresh);

	async function create(name: string) {
		await api.flows.create(name, flowSkeleton(name));
		creating = false;
		toast(t('flows.created', { name }));
		await goto(to.flow(name));
	}
</script>

<HeaderAction>
	<button
		class="btn-primary btn-lg page-action"
		disabled={!canWrite}
		title={deny}
		onclick={() => (creating = true)}
		>{I.add} <span class="page-action-label">{t('flows.new')}</span></button
	>
</HeaderAction>

{#if error && !loaded}
	<ErrorCard cause={t('flows.loadError')} detail={error} onretry={refresh} />
{:else if !loaded}
	<Skeleton pane lines={4} />
{:else if !flows.length}
	<EmptyState compact title={t('flows.empty')} text={t('flows.emptySub')} />
{:else}
	<div class="pane rows">
		<div class="r head fl">
			<span>{t('flows.colFlow')}</span><span class="wide-only">{t('flows.colKind')}</span><span
				class="wide-only">{t('flows.colConfigured')}</span
			><span></span>
		</div>
		{#each flows as f (f.name)}
			<div class="r fl">
				<span class="main">
					<a class="name mono truncate" href={to.flow(f.name)}>{f.name}</a>
					{#if f.builtin}<span class="pill sm tint-muted">{t('page.flow.builtin')}</span>{/if}
					{#if f.shadowsBuiltin}<span class="pill sm tint-muted">{t('page.flow.shadows')}</span
						>{/if}
				</span>
				<span class="faint wide-only"
					>{f.operatesOn ? t(`flow.graph.operatesOn.${f.operatesOn}`) : '—'}</span
				>
				<span class="where wide-only">
					{#each f.configuredIn as c, i (c.projectId)}{#if i},
						{/if}<a
							href={to.workshop(c.projectId, 'configurations')}
							title={c.configurations.join(', ')}>{c.projectName} ({c.configurations.length})</a
						>{:else}<span class="faint">{t('flows.nowhere')}</span>{/each}
				</span>
				<span class="acts">
					<!-- A copy is an extra on a phone: the row keeps to Open. -->
					<button
						class="btn-sm wide-only"
						disabled={!canWrite}
						title={deny}
						onclick={() => (copying = f)}>{t('flows.copy')}</button
					>
					<a class="btn btn-sm" href={to.flow(f.name)}>{t('flows.open')}</a>
				</span>
			</div>
		{/each}
	</div>
{/if}

{#if creating}
	<NameFlowDialog
		title={t('flows.newTitle')}
		action={t('flows.createAction')}
		taken={flows.map((f) => f.name)}
		onsubmit={create}
		onclose={() => (creating = false)}
	>
		<p>{t('flows.newHelp')}</p>
	</NameFlowDialog>
{/if}

{#if copying}
	<CopyFlow
		flow={copying}
		taken={own}
		onclose={() => (copying = null)}
		oncopied={async (name) => {
			copying = null;
			toast(t('flows.copied', { name }));
			await goto(to.flow(name));
		}}
	/>
{/if}

<style>
	.fl {
		grid-template-columns: minmax(0, 1fr) 140px minmax(0, 1fr) auto;
		font-size: var(--fs-label);
		align-items: center;
	}
	.main {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}
	.name {
		min-width: 0;
		color: var(--text);
		font-weight: 600;
	}
	.where {
		min-width: 0;
	}
	.acts {
		display: flex;
		gap: 6px;
	}
	/* A phone: the flow (its name, built-in or not) and Open. */
	@media (max-width: 760px) {
		.fl {
			grid-template-columns: minmax(0, 1fr) auto;
		}
	}
</style>
