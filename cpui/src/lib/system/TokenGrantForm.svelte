<script lang="ts" module>
	/** The kinds of action the catalogue names; another kind is headed by its
	 *  own word. */
	const KINDS = [
		'instance',
		'account',
		'project',
		'run',
		'ticket',
		'integration',
		'credential',
		'channel',
		'skill',
		'flow',
		'analytics',
		'notice',
		'settings',
		'assistant'
	] as const;
	type Kind = (typeof KINDS)[number];
	const known = (k: string): k is Kind => (KINDS as readonly string[]).includes(k);

	type Mode = 'full' | 'mcp' | 'limited';
	const HELP = {
		full: 'page.account.accessFullHelp',
		mcp: 'page.account.accessMcpHelp',
		limited: 'page.account.accessLimitedHelp'
	} as const satisfies Record<Mode, string>;
</script>

<script lang="ts">
	// Mints a personal token: its name, and what it may do. Full access is
	// the account itself; a limited token holds only the actions ticked
	// (what the engine says a token may hold, never account:manage), in the
	// workshops ticked (none = every one). An MCP client's token holds what
	// its purpose needs (reading; filing tickets; running them; authoring
	// flows, skills and dashboards), as the engine marks it.
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import { errorMessage } from '$lib/core/errors';
	import { I } from '$lib/design/icons';
	import {
		MCP_PURPOSES,
		type McpPurpose,
		type Permission,
		type Token,
		type TokenGrant
	} from '$lib/domain';
	import { t } from '$lib/i18n/index.svelte';
	import Checkbox from '$lib/ui/Checkbox.svelte';
	import CheckboxGroup from '$lib/ui/CheckboxGroup.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import Segmented from '$lib/ui/Segmented.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';

	let {
		oncreated
	}: {
		/** The new token and its secret, shown once; mcp when it was minted
		 *  for an MCP client. */
		oncreated: (minted: { token: Token; secret: string; mcp: boolean }) => void | Promise<void>;
	} = $props();

	let name = $state('');
	let mode = $state<Mode>('full');
	let actions = $state<string[]>([]);
	let projectIds = $state<string[]>([]);
	let busy = $state(false);
	let error = $state('');

	/** What a token may hold, by kind in the catalogue's order; null until
	 *  read. */
	let groups = $state<{ kind: string; list: Permission[] }[] | null>(null);
	/** What an MCP client's token is for, and each purpose's actions as the
	 *  engine marks them; null until read. */
	let purpose = $state<McpPurpose>('read');
	let byPurpose = $state<Record<string, string[]> | null>(null);
	const mcpActions = $derived(byPurpose ? (byPurpose[purpose] ?? []) : null);
	let permsError = $state('');

	const workshops = $derived(fleet.projects.map((p) => ({ value: p.id, label: p.name })));
	/** Flows are the person's library, used by every workshop: a token limited
	 *  to some workshops cannot hold flow:write (the engine refuses the mint). */
	const FLOW_WRITE = 'flow:write';
	const limitedTo = $derived(projectIds.length > 0);
	const asked = $derived(mode === 'mcp' ? (mcpActions ?? []) : actions);
	const held = $derived(limitedTo ? asked.filter((a) => a !== FLOW_WRITE) : asked);
	const dropsFlowWrite = $derived(limitedTo && asked.includes(FLOW_WRITE));
	const grant = $derived<TokenGrant>(
		mode === 'full'
			? { full: true }
			: { full: false, actions: [...held], projectIds: [...projectIds] }
	);
	const valid = $derived(mode === 'full' || held.length > 0);

	async function loadPerms() {
		permsError = '';
		try {
			const by = new Map<string, Permission[]>();
			const tools: Record<string, string[]> = {};
			for (const p of await api.auth.permissions()) {
				if (!p.grantable || p.action === 'account:manage') continue;
				by.set(p.kind, [...(by.get(p.kind) ?? []), p]);
				for (const u of p.purposes) tools[u] = [...(tools[u] ?? []), p.action];
			}
			groups = [...by].map(([kind, list]) => ({ kind, list }));
			byPurpose = tools;
		} catch (err) {
			permsError = errorMessage(err);
		}
	}

	function choose(m: Mode) {
		if (m !== 'full' && !groups) void loadPerms();
	}

	function tick(action: string, on: boolean) {
		actions = on ? [...actions, action] : actions.filter((a) => a !== action);
	}

	async function mint(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		error = '';
		try {
			const minted = await api.auth.createToken(name.trim(), grant);
			const mcp = mode === 'mcp';
			name = '';
			mode = 'full';
			purpose = 'read';
			actions = [];
			projectIds = [];
			await oncreated({ ...minted, mcp });
		} catch (err) {
			error = errorMessage(err);
		} finally {
			busy = false;
		}
	}
</script>

{#snippet workshopPicker()}
	{#if workshops.length}
		<fieldset class="field">
			<legend>{t('page.account.workshops')}</legend>
			<CheckboxGroup row options={workshops} bind:value={projectIds} />
			<div class="help">{t('page.account.workshopsHelp')}</div>
			{#if dropsFlowWrite}<div class="help hue-warning">{t('page.account.noFlowWrite')}</div>{/if}
		</fieldset>
	{/if}
{/snippet}

<form class="col" onsubmit={mint}>
	<div class="field">
		<label for="ac-token">{t('page.account.tokenName')}</label>
		<input
			id="ac-token"
			bind:value={name}
			required
			placeholder={t('page.account.tokenNamePlaceholder')}
		/>
	</div>
	<div class="field">
		<span class="field-label">{t('page.account.access')}</span>
		<Segmented
			size="sm"
			glass={false}
			label={t('page.account.access')}
			bind:value={mode}
			onchange={choose}
			options={[
				{ value: 'full', label: t('page.account.accessFull') },
				{ value: 'mcp', label: t('page.account.accessMcp') },
				{ value: 'limited', label: t('page.account.accessLimited') }
			]}
		/>
		<div class="help">{t(HELP[mode])}</div>
	</div>
	{#if mode === 'mcp'}
		{#if permsError}
			<ErrorCard
				cause={t('page.account.permissionsFailed')}
				detail={permsError}
				onretry={loadPerms}
			/>
		{:else if !mcpActions}
			<Skeleton lines={1} />
		{:else}
			<div class="field">
				<span class="field-label">{t('page.account.purpose')}</span>
				<Segmented
					size="sm"
					glass={false}
					label={t('page.account.purpose')}
					bind:value={purpose}
					options={MCP_PURPOSES.map((p) => ({ value: p, label: t(`page.account.purpose.${p}`) }))}
				/>
				<div class="help">{t(`page.account.purposeHelp.${purpose}`)}</div>
				<div class="help mono">{held.join(' · ')}</div>
			</div>
			{@render workshopPicker()}
		{/if}
	{:else if mode === 'limited'}
		{#if permsError}
			<ErrorCard
				cause={t('page.account.permissionsFailed')}
				detail={permsError}
				onretry={loadPerms}
			/>
		{:else if !groups}
			<Skeleton lines={3} />
		{:else}
			<div class="kinds">
				{#each groups as g (g.kind)}
					<fieldset class="field">
						<legend>{known(g.kind) ? t(`page.account.kind.${g.kind}`) : g.kind}</legend>
						<div class="choices">
							{#each g.list as p (p.action)}
								<Checkbox
									label={p.action}
									detail={p.doc}
									disabled={limitedTo && p.action === FLOW_WRITE}
									checked={actions.includes(p.action)}
									onchange={(on) => tick(p.action, on)}
								/>
							{/each}
						</div>
					</fieldset>
				{/each}
			</div>
			{#if !actions.length}<div class="help">{t('page.account.actionsHelp')}</div>{/if}
			{@render workshopPicker()}
		{/if}
	{/if}
	{#if error}<div class="error">{error}</div>{/if}
	<div class="form-actions">
		<button class="btn-primary" type="submit" disabled={busy || !valid} aria-busy={busy}
			>{`${I.add} ${t('page.account.mint')}`}</button
		>
	</div>
</form>

<style>
	.kinds {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(min(260px, 100%), 1fr));
		gap: 14px 20px;
	}
</style>
