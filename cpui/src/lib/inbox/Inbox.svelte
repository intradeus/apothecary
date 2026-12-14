<script lang="ts">
	// The inbox (DESIGN 7.5): a list of runs waiting on you (one card per run,
	// its newest pending ping first — answering it reveals the next-earlier
	// one), the selected ping at full size beside it, and the answered history.
	// Above them, the runs in your hands: an agent session held (a take-over,
	// or a stage that starts held) waits on its holder the way a ping does.
	//
	// Pending pings come from the shared fleet poll; the answered history is
	// fetched here. Selection mirrors ?ping= (shallow, no navigation) so a
	// selected ping is a deep link.
	//
	// On a phone the list and the ping take turns (frontend-standards,
	// "Mobile"): the list first, a picked ping alone with a way back. A pick
	// there is its own history entry, so the phone's Back returns to the list.
	import { errorMessage } from '$lib/core/errors';
	import { onMount } from 'svelte';
	import { t } from '$lib/i18n/index.svelte';
	import { flip } from 'svelte/animate';
	import { goto, pushState, replaceState } from '$app/navigation';
	import { to } from '$lib/core/urls';
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import { ago, age, fmtAbs, fmtCost, shortId } from '$lib/core/format';
	import { answerMeta, answerSummary, pingHeadline, repeatsTitle } from '$lib/core/ping';
	import { attemptRef, type FormContent, type Ping } from '$lib/domain';
	import PingCard from '$lib/pings/PingCard.svelte';
	import PageHeader from '$lib/ui/PageHeader.svelte';
	import Segmented from '$lib/ui/Segmented.svelte';
	import PingPill, { pingMeta } from '$lib/ui/PingPill.svelte';
	import RefChip from '$lib/ui/RefChip.svelte';
	import StatusChip from '$lib/ui/StatusChip.svelte';
	import StageFlask from '$lib/ui/StageFlask.svelte';
	import WorkspaceStatus from '$lib/ui/WorkspaceStatus.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import { toast } from '$lib/ui/toast.svelte';
	import { I } from '$lib/design/icons';
	import type { Hue } from '$lib/design/hues';
	import { indicator, ms, slide, spring } from '$lib/ui/motion';
	import WorkshopName from '$lib/app/WorkshopName.svelte';
	import MrLink from '$lib/run/MrLink.svelte';
	import { runFacts, stageStatus } from '$lib/run/runfacts.svelte';
	import { viewport } from '$lib/ui/viewport.svelte';

	let {
		initial = '',
		initialTab = 'pending'
	}: { initial?: string; initialTab?: 'pending' | 'answered' } = $props();

	// svelte-ignore state_referenced_locally
	let tab = $state<'pending' | 'answered'>(initialTab);
	let typeFilter = $state('');
	// svelte-ignore state_referenced_locally
	let selected = $state(initial);
	let busy = $state<Record<string, boolean>>({});
	// A phone shows the ping alone once one is open (a deep link opens it).
	// svelte-ignore state_referenced_locally
	let open = $state(!!initial);
	/** The open ping is a history entry of its own, over the list's. */
	let pushed = false;
	let error = $state('');

	let answered = $state<Ping[]>([]);
	let answeredLoaded = $state(false);
	let answeredErr = $state('');

	async function loadAnswered() {
		try {
			answered = await api.pings.list('answered');
			answeredErr = '';
		} catch (e) {
			answeredErr = errorMessage(e);
		} finally {
			answeredLoaded = true;
		}
	}

	onMount(() => {
		const timer = setInterval(() => {
			if (tab === 'answered' && !document.hidden) void loadAnswered();
		}, 8000);
		return () => clearInterval(timer);
	});
	$effect(() => {
		if (tab === 'answered') void loadAnswered();
	});

	// One group per run: its pending pings newest first (the one to answer is
	// [0]); groups in the order their shown ping was raised, newest first.
	const groups = $derived.by(() => {
		const byRun = new Map<string, Ping[]>();
		for (const p of fleet.pending) byRun.set(p.runId, [...(byRun.get(p.runId) ?? []), p]);
		return [...byRun.values()]
			.map((g) => [...g].sort((a, b) => b.raisedAt.localeCompare(a.raisedAt)))
			.sort((a, b) => b[0].raisedAt.localeCompare(a[0].raisedAt));
	});
	const types = $derived.by(() => {
		const m = new Map<string, number>();
		for (const g of groups) m.set(g[0].type, (m.get(g[0].type) ?? 0) + 1);
		return [...m.entries()];
	});
	const shownGroups = $derived(
		typeFilter ? groups.filter((g) => g[0].type === typeFilter) : groups
	);
	const typeOptions = $derived([
		{ value: '', label: t('inbox.filterAll'), count: groups.length },
		...types.map(([ty, n]) => ({
			value: ty,
			label: pingMeta(ty).label,
			count: n,
			dot: pingMeta(ty).hue as Hue
		}))
	]);

	// The selected ping: an explicit pick if it is still pending, else the
	// first card. A ping that was just answered falls through to its run's
	// next-earlier one, which now heads the same group.
	// When a run's last ping is answered its card leaves; the one that slid
	// into its place (the next card down) is selected, not the top of the list.
	let lastRun = $state('');
	let lastIdx = $state(0);
	const current = $derived.by(() => {
		const all = groups.flat();
		const exact = all.find((p) => p.id === selected);
		if (exact) {
			// A queued (older) ping was linked: show its run's head instead —
			// the newest is the one to answer first.
			return groups.find((g) => g[0].runId === exact.runId)?.[0] ?? exact;
		}
		const sameRun = groups.find((g) => g[0].runId === lastRun);
		return (
			sameRun?.[0] ??
			shownGroups[Math.min(lastIdx, shownGroups.length - 1)]?.[0] ??
			shownGroups[0]?.[0] ??
			null
		);
	});
	const currentGroup = $derived(current ? (groups.find((g) => g[0].id === current.id) ?? []) : []);
	$effect(() => {
		if (!current) return;
		lastRun = current.runId;
		const i = shownGroups.findIndex((g) => g[0].runId === current.runId);
		if (i >= 0) lastIdx = i;
	});

	function pick(p: Ping) {
		selected = p.id;
		lastRun = p.runId;
		const phone = viewport.phone;
		open = true;
		try {
			if (phone) pushState(`${to.inbox()}?ping=${p.id}`, {});
			else replaceState(`${to.inbox()}?ping=${p.id}`, {});
			pushed = phone;
		} catch {
			/* router not ready — the selection still holds */
		}
	}

	/** A phone's way back from the ping to the list. */
	function back() {
		open = false;
		if (pushed) {
			pushed = false;
			history.back();
			return;
		}
		try {
			replaceState(to.inbox(), {});
		} catch {
			/* router not ready — the list still shows */
		}
	}
	// The phone's own Back (or Forward) moves between the list and a ping.
	function onpopstate() {
		const id = new URLSearchParams(location.search).get('ping');
		open = !!id;
		pushed = open;
		if (id) selected = id;
	}
	const alone = $derived(viewport.phone && open && tab === 'pending' && !!current);

	async function answer(
		p: Ping,
		ans: string,
		note?: string,
		artifactIds?: string[],
		content?: FormContent
	) {
		busy[p.id] = true;
		error = '';
		try {
			await api.pings.answer(p.id, {
				answer: ans,
				feedback: note?.trim() || undefined,
				attachmentIds: artifactIds,
				content
			});
			// The deep link named the ping just answered: point it at the inbox.
			if (location.pathname.endsWith(p.id) || location.search.includes(p.id)) {
				try {
					replaceState(to.inbox(), {});
				} catch {
					/* router not ready */
				}
			}
			await fleet.refresh();
			const runId = p.runId;
			// On a phone, a run with nothing left to ask goes back to the list.
			if (viewport.phone && !groups.some((g) => g[0].runId === runId)) back();
			toast(t('inbox.answerSent'), {
				action: { label: t('inbox.openRunAction'), run: () => void goto(to.run(runId)) }
			});
		} catch (e) {
			error = errorMessage(e);
		} finally {
			busy[p.id] = false;
		}
	}

	const run = $derived(current ? fleet.runById.get(current.runId) : undefined);
	const facts = $derived(run ? runFacts(run) : undefined);
	const move = { duration: ms('--dur-spring', 450), easing: spring };
	const summary = $derived(
		[
			fleet.pending.length
				? t('inbox.pendingSummary', { count: fleet.pending.length, runs: groups.length })
				: '',
			fleet.held.length ? t('inbox.heldSummary', { count: fleet.held.length }) : ''
		]
			.filter(Boolean)
			.join(' · ') || t('inbox.nothingPending')
	);
</script>

<svelte:window {onpopstate} />

<PageHeader
	crumbs={[{ label: t('nav.desk'), href: to.desk() }, { label: t('inbox.crumb') }]}
	title={t('inbox.title')}
	accent={t('inbox.accent')}
>
	{#snippet meta()}
		<span class="wide-only">{summary}</span>
	{/snippet}
</PageHeader>

<div class="page glass">
	{#if !alone}<div class="filters">
			<Segmented
				bind:value={tab}
				label={t('inbox.crumb')}
				options={[
					{ value: 'pending', label: t('inbox.tab.pending'), count: fleet.inboxCount },
					{
						value: 'answered',
						label: t('inbox.tab.answered'),
						count: answeredLoaded ? answered.length : undefined
					}
				]}
			/>
			{#if tab === 'pending' && types.length > 1}
				<Segmented bind:value={typeFilter} options={typeOptions} label={t('inbox.filterLabel')} />
			{/if}
		</div>{/if}

	{#if tab === 'pending'}
		{#if fleet.held.length && !alone}
			<section class="held glass pane" aria-labelledby="inbox-held">
				<div class="caption" id="inbox-held">{t('inbox.held.title')}</div>
				<div class="help wide-only">{t('inbox.held.help')}</div>
				{#each fleet.held as r (r.id)}
					<a class="hrow rowbtn" href={to.run(r.id)}>
						<span class="mono st wide-only">{r.hold!.stageId}</span>
						<span class="rt truncate">{r.title}</span>
						{#if r.ticketKey}<span class="tag wide-only">{r.ticketKey}</span>{/if}
						<span class="spacer"></span>
						<span class="mono muted age" title={fmtAbs(r.hold!.since)}
							>{t('inbox.held.since', { ago: ago(r.hold!.since) })}</span
						>
						<span class="go">{t('inbox.openRun')} {I.forward}</span>
					</a>
				{/each}
			</section>
		{/if}
		<div class="ib">
			{#if !fleet.updatedAt && fleet.error}
				<div class="full glass pane">
					<ErrorCard
						cause={t('inbox.loadErr')}
						detail={fleet.error}
						onretry={() => fleet.refresh()}
					/>
				</div>
			{:else if !fleet.updatedAt}
				<Skeleton pane lines={5} />
				<Skeleton pane lines={4} />
			{:else if groups.length === 0}
				{#if !fleet.held.length}
					<!-- No pane around it: the empty state is its own frame. -->
					<div class="full">
						<EmptyState title={t('inbox.empty.title')} text={t('inbox.empty.text')}>
							<a class="btn" href={to.runs()}>{t('inbox.openRuns')}</a>
						</EmptyState>
					</div>
				{/if}
			{:else}
				{#if !alone}<aside class="list glass pane">
						<div class="scroll" use:indicator>
							{#each shownGroups as g, i (g[0].runId)}
								{@const p = g[0]}
								{@const r = fleet.runById.get(p.runId)}
								{@const q = pingHeadline(p.question)}
								<button
									class="rowbtn card"
									class:on={current?.id === p.id}
									aria-current={current?.id === p.id ? 'true' : undefined}
									onclick={() => {
										lastIdx = i;
										pick(p);
									}}
									animate:flip={move}
									out:slide={{ from: 'left' }}
								>
									<span class="l1">
										<PingPill type={p.type} />
										{#if p.stageId}<span class="mono muted st truncate wide-only">{p.stageId}</span
											>{/if}
										{#if p.ref}<span class="wide-only"><RefChip ref={p.ref} plain /></span>{/if}
										<span class="spacer"></span>
										<span class="mono muted age" title={fmtAbs(p.raisedAt)}>{age(p.raisedAt)}</span>
									</span>
									<span class="q truncate">{q}</span>
									<!-- A phone leaves the run's title out when the question
									     already says it (the rest of the line is wide-only). -->
									<span class="l3" class:wide-only={repeatsTitle(q, r?.title)}>
										<span class="rt truncate">{r?.title ?? shortId(p.runId)}</span>
										{#if r?.ticketKey}<span class="tag wide-only">{r.ticketKey}</span>{/if}
										{#if r?.projectId}<span class="wsn wide-only"
												><WorkshopName projectId={r.projectId} /></span
											>{/if}
									</span>
									{#if g.length > 1}
										<span class="queued">{t('inbox.queued', { count: g.length - 1 })}</span>
									{/if}
								</button>
							{:else}
								<div class="empty-line">
									{t('inbox.noneOfType', { type: pingMeta(typeFilter).label.toLowerCase() })}
								</div>
							{/each}
						</div>
					</aside>{/if}

				{#if !viewport.phone || alone}<section class="detail glass pane">
						{#if current}
							{#if alone}
								<button class="btn-ghost back" onclick={back}
									>{I.back} {t('inbox.backToList')}</button
								>
							{/if}
							{#if run}
								<div class="strip glass">
									<StatusChip state={run.state} archived={!!run.archivedAt} size="sm" />
									{#if run.currentStage}
										<span class="stg">
											<StageFlask status={stageStatus(run.state)} size="sm" />
											<span class="mono">{run.currentStage}</span>
											{#if facts?.attempt}<span class="wide-only"
													><span class="faint">{t('inbox.attempt', { n: facts.attempt })}</span
													><RefChip ref={attemptRef(run.currentStage, facts.attempt)} /></span
												>{/if}
										</span>
									{/if}
									{#if facts?.cost}<span class="mono muted wide-only">{fmtCost(facts.cost)}</span
										>{/if}
									<span class="wsx wide-only"
										><WorkspaceStatus
											state={run.state}
											envId={run.envId}
											envStatus={run.envStatus}
										/></span
									>
									<span class="spacer"></span>
									{#if run.mrs.length || run.mrUrl}<span class="wide-only"><MrLink {run} /></span
										>{/if}
									<a class="btn btn-sm" href={to.run(run.id)}>{t('inbox.openRun')} {I.forward}</a>
								</div>
							{/if}
							{#if error}<ErrorCard cause={t('inbox.answerFailed')} detail={error} />{/if}
							{#key current.id}
								<PingCard
									ping={current}
									busy={busy[current.id] ?? false}
									onanswer={(a, n, ids, content) => answer(current, a, n, ids, content)}
									runTitle={run?.title}
									ticketKey={run?.ticketKey}
								/>
							{/key}
							{#if currentGroup.length > 1}
								<div class="note later">
									<div class="caption">{t('inbox.queuedBehind')}</div>
									{#each currentGroup.slice(1) as q (q.id)}
										<div class="lr">
											<PingPill type={q.type} />
											<span class="truncate">{pingHeadline(q.question)}</span>
											<span class="mono faint wide-only" title={fmtAbs(q.raisedAt)}
												>{ago(q.raisedAt)}</span
											>
										</div>
									{/each}
								</div>
							{/if}
						{/if}
					</section>{/if}
			{/if}
		</div>
	{:else}
		{#if answeredErr && !answered.length}
			<ErrorCard cause={t('inbox.histErr')} detail={answeredErr} onretry={loadAnswered} />
		{:else if !answeredLoaded}
			<Skeleton pane lines={6} />
		{:else if answered.length === 0}
			<EmptyState compact title={t('inbox.hist.emptyTitle')} text={t('inbox.hist.emptyText')} />
		{:else}
			<div class="pane">
				<div class="rows">
					<div class="r head ah">
						<span class="wide-only">{t('inbox.col.type')}</span><span
							>{t('inbox.col.question')}</span
						><span class="hide-sm">{t('inbox.col.run')}</span><span class="hide-sm"
							>{t('inbox.col.answer')}</span
						><span class="num">{t('inbox.col.answered')}</span>
					</div>
					{#each answered as p (p.id)}
						{@const v = answerMeta(p)}
						<div class="r ah">
							<span class="wide-only"><PingPill type={p.type} /></span>
							<a class="q truncate stretch" href={to.ping(p.id)}>{pingHeadline(p.question)}</a>
							<span class="truncate muted hide-sm"
								>{fleet.runById.get(p.runId)?.title ?? shortId(p.runId)}{#if p.stageId}<span
										class="mono faint">{' · '}{p.stageId}</span
									>{/if}{#if p.ref}{' '}<span class="over-stretch"><RefChip ref={p.ref} /></span
									>{/if}</span
							>
							<span class="ans truncate hide-sm"
								><span class="hue-{v.hue}">{v.glyph} {p.answer ? answerSummary(p) : '—'}</span
								>{#if p.feedback}<span class="faint">{' · '}{p.feedback}</span>{/if}</span
							>
							<span class="mono muted num" title={p.answeredAt ? fmtAbs(p.answeredAt) : ''}
								>{p.answeredAt ? ago(p.answeredAt) : ''}</span
							>
						</div>
					{/each}
				</div>
			</div>
		{/if}
	{/if}
</div>

<style>
	.ib {
		flex: 1;
		min-height: 0;
		display: grid;
		grid-template-columns: var(--list-w) minmax(0, 1fr);
		grid-template-rows: minmax(0, 1fr);
		gap: var(--shell-gap);
	}
	.held {
		display: flex;
		flex-direction: column;
		gap: 4px;
		padding: var(--shell-gap);
		margin-bottom: var(--shell-gap);
		flex: none;
	}
	.hrow {
		display: flex;
		align-items: center;
		gap: 10px;
		min-width: 0;
		padding: 8px 12px;
		border-radius: var(--r-card);
		font-size: var(--fs-ui);
		color: var(--text);
		text-decoration: none;
	}
	.hrow .go {
		flex: none;
		font-size: var(--fs-help);
		color: var(--text-muted);
	}
	.full {
		grid-column: 1 / -1;
		grid-row: 1 / -1;
		display: flex;
		flex-direction: column;
		padding: var(--shell-gap);
	}
	.list {
		display: flex;
		flex-direction: column;
		min-height: 0;
	}
	.scroll {
		flex: 1;
		min-height: 0;
		overflow: auto;
		overscroll-behavior: contain;
		display: flex;
		flex-direction: column;
		gap: 2px;
		padding: 6px;
	}
	.scroll > :global(.ind) {
		border-radius: var(--r-card);
	}
	.scroll > .card {
		flex-direction: column;
		align-items: stretch;
		gap: 5px;
		padding: 10px 12px 11px;
		border-radius: var(--r-card);
	}
	.l1,
	.l3 {
		display: flex;
		align-items: center;
		gap: 8px;
		min-width: 0;
	}
	.st {
		font-size: var(--fs-meta);
	}
	.age {
		font-size: var(--fs-id);
		flex: none;
	}
	.q {
		font-weight: 500;
		font-size: var(--fs-ui);
		color: var(--text);
	}
	.l3 {
		font-size: var(--fs-help);
		color: var(--text-muted);
	}
	.rt {
		flex: 0 1 auto;
		color: var(--text);
		opacity: 0.85;
	}
	.wsn {
		display: flex;
		min-width: 0;
		flex: 0 1 auto;
	}
	.queued {
		font-size: var(--fs-help);
		color: var(--attention-text);
	}
	.detail {
		min-height: 0;
		overflow: auto;
		overscroll-behavior: contain;
		display: flex;
		flex-direction: column;
		gap: 10px;
		padding: var(--shell-gap);
	}
	/* A phone's way back from the ping to the list. */
	.back {
		align-self: flex-start;
		flex: none;
	}
	.strip {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 7px 8px 7px 12px;
		border-radius: var(--r-card);
		font-size: var(--fs-label);
		flex: none;
	}
	.wsx {
		flex: 0 1 auto;
		min-width: 0;
		overflow: hidden;
		white-space: nowrap;
		display: flex;
	}
	.stg {
		flex: none;
		display: inline-flex;
		align-items: center;
		gap: 6px;
	}
	.stg .mono {
		font-size: var(--fs-help);
	}
	.strip > .btn {
		flex: none;
	}
	.later {
		display: flex;
		flex-direction: column;
		gap: 6px;
		flex: none;
	}
	.lr {
		display: grid;
		grid-template-columns: auto minmax(0, 1fr) auto;
		gap: 10px;
		align-items: center;
	}
	.lr .mono {
		font-size: var(--fs-id);
	}
	.ah {
		grid-template-columns: 120px minmax(0, 2fr) minmax(0, 1.2fr) minmax(0, 1fr) 80px;
		font-size: var(--fs-ui);
	}
	.ah .q:hover {
		text-decoration: none;
	}
	.ans {
		font-weight: 600;
	}
	.ans .faint {
		font-weight: 400;
	}
	.num {
		font-size: var(--fs-meta);
	}
	@media (max-width: 1000px) {
		.ib {
			grid-template-columns: minmax(0, 1fr);
			grid-template-rows: auto 1fr;
			overflow: auto;
		}
		.list {
			max-height: 45dvh;
		}
		.strip {
			flex-wrap: wrap;
		}
		.detail {
			overflow: visible;
		}
		.ah {
			grid-template-columns: 110px minmax(0, 1fr) 70px;
		}
		.ah .hide-sm {
			display: none;
		}
	}
	/* A phone: the list or the ping, each the whole height (one at a time). */
	@media (max-width: 760px) {
		.ib {
			grid-template-rows: minmax(0, 1fr);
			overflow: visible;
		}
		.list {
			max-height: none;
		}
		.detail {
			overflow: auto;
		}
		.ah {
			grid-template-columns: minmax(0, 1fr) auto;
		}
		/* The question wraps to two lines rather than cutting its useful end. */
		.q {
			display: -webkit-box;
			-webkit-box-orient: vertical;
			-webkit-line-clamp: 2;
			line-clamp: 2;
			white-space: normal;
			overflow-wrap: anywhere;
		}
	}
</style>
