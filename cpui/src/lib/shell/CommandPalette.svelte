<script lang="ts">
	// ⌘K: jump to a run, ticket, merge request, workshop or page, or do
	// something — start a new run among them. It
	// materialises from the top centre over a fading scrim and leaves the same
	// way; the keyboard-selected row carries a sliding bead. The filter runs on
	// every keystroke (no debounce): typing never waits for the list. Tickets
	// are the exception: they live in a tracker, so a typed search asks the
	// current workshop's source (the first workshop off a workshop's pages),
	// once the typing pauses.
	//
	// On a phone it hangs from the top edge, full width, with a close button
	// (no Escape key) and no keyboard hints; the field waits for a tap, so the
	// keyboard doesn't cover the list before anything is typed.
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { api } from '$lib/api';
	import { fleet } from '$lib/app/fleet.svelte';
	import { session } from '$lib/app/session.svelte';
	import { prefs } from '$lib/app/prefs.svelte';
	import { t } from '$lib/i18n/index.svelte';
	import { to } from '$lib/core/urls';
	import { shortId, stateLabel, stateTab } from '$lib/core/format';
	import type { TicketRow } from '$lib/domain';
	import { isInternal } from '$lib/tickets/tracker';
	import NewRunDialog from '$lib/run/NewRunDialog.svelte';
	import { assistant } from '$lib/assistant/assistant.svelte';
	import { NAV } from '$lib/app/nav';
	import { trap } from '$lib/ui/trap';
	import { indicator, materialize, scrim } from '$lib/ui/motion';
	import Vial from '$lib/ui/Vial.svelte';
	import Glyph from '$lib/ui/Glyph.svelte';
	import type { GlyphName } from '$lib/design/glyphs';
	import { I } from '$lib/design/icons';
	import { viewport } from '$lib/ui/viewport.svelte';

	/** How many tickets a search shows, and how long typing pauses before one. */
	const TICKETS_SHOWN = 20;
	const SEARCH_PAUSE_MS = 250;

	let { open = $bindable(false) }: { open: boolean } = $props();

	type Group = 'go' | 'do' | 'workshops' | 'runs' | 'tickets' | 'mrs';
	const GROUP_LABEL: Record<Group, () => string> = {
		go: () => t('shell.palette.goTo'),
		do: () => t('shell.palette.do'),
		workshops: () => t('shell.palette.workshops'),
		runs: () => t('shell.palette.runs'),
		tickets: () => t('shell.palette.tickets'),
		mrs: () => t('shell.palette.mrs')
	};
	const groupLabel = (g: Group) => GROUP_LABEL[g]();

	interface Item {
		group: Group;
		label: string;
		sub?: string;
		/** The sub is a keyboard shortcut: no use under a finger. */
		keys?: boolean;
		/** Its SVG icon ($lib/design/glyphs); none for a workshop row. */
		glyph?: GlyphName;
		/** A workshop row shows its vial instead of a glyph. */
		vial?: string;
		run: () => void;
	}

	let query = $state('');
	let sel = $state(0);
	let input = $state<HTMLInputElement | null>(null);
	let dialog = $state<HTMLElement | null>(null);
	/** The searched workshop's tickets matching the query, as its source answers. */
	let tickets = $state<{ projectId: string; rows: TicketRow[] }>({ projectId: '', rows: [] });
	const ticketsFrom = $derived(page.params.workshop ?? fleet.projects[0]?.id ?? '');
	/** "New ticket" is offered only when that workshop's source is the
	 *  internal tracker. */
	const writesHere = $derived(isInternal(fleet.projectById.get(ticketsFrom)?.ticketSource));
	/** Every workshop's open merge requests, read from their repositories —
	 *  only once a search is typed, once per opening: they show only in
	 *  search results, and each workshop is a call to its repository host. */
	let mrs = $state<{ projectId: string; iid: number; title: string; author: string }[]>([]);
	let mrsRead = false;
	/** The New run dialog, opened from "New run". */
	let newRun = $state(false);

	$effect(() => {
		if (!open) return;
		query = '';
		sel = 0;
		mrsRead = false;
		tickets = { projectId: '', rows: [] };
	});

	// One search per pause in typing, its answer dropped once the query moved on.
	$effect(() => {
		const q = query.trim();
		const from = ticketsFrom;
		if (!open || !q || !from) return;
		let live = true;
		const timer = setTimeout(() => {
			api.projects
				.tickets(from, { q, limit: TICKETS_SHOWN })
				.then((p) => live && (tickets = { projectId: from, rows: p.tickets }))
				.catch(() => {});
		}, SEARCH_PAUSE_MS);
		return () => {
			live = false;
			clearTimeout(timer);
		};
	});

	$effect(() => {
		if (!open || !query.trim() || mrsRead) return;
		mrsRead = true;
		const ids = fleet.projects.map((p) => p.id);
		void Promise.allSettled(ids.map((id) => api.projects.mergeRequests(id))).then((read) => {
			mrs = read.flatMap((r, i) =>
				r.status === 'fulfilled'
					? r.value.map((row) => ({
							projectId: ids[i],
							iid: row.mr.iid,
							title: row.mr.title,
							author: row.mr.author
						}))
					: []
			);
		});
	});

	const go = (href: string) => () => {
		open = false;
		void goto(href);
	};
	const act = (fn: () => void) => () => {
		open = false;
		fn();
	};

	const items = $derived.by<Item[]>(() => {
		const out: Item[] = [
			...NAV.filter((n) => n.id !== 'system').map((n) => ({
				group: 'go' as const,
				label: n.label,
				glyph: n.icon,
				sub:
					n.id === 'inbox'
						? t('shell.palette.pending', { count: fleet.inboxCount })
						: n.chord
							? `G ${n.chord.toUpperCase()}`
							: undefined,
				keys: n.id !== 'inbox' && !!n.chord,
				run: go(n.href())
			})),
			{
				group: 'go' as const,
				label: t('shell.palette.integrations'),
				glyph: 'integrations' as GlyphName,
				run: go(to.system('integrations'))
			},
			{
				group: 'go' as const,
				label: t('shell.palette.channels'),
				glyph: 'channels' as GlyphName,
				run: go(to.system('channels'))
			},
			{
				group: 'go' as const,
				label: t('shell.palette.provisioner'),
				glyph: 'provisioner' as GlyphName,
				run: go(to.system('provisioner'))
			},
			{
				group: 'do' as const,
				label: t('shell.palette.newRun'),
				glyph: 'add' as GlyphName,
				run: act(() => (newRun = true))
			},
			{
				group: 'do' as const,
				label: t('assistant.button'),
				glyph: 'assistant' as GlyphName,
				run: act(() => assistant.show())
			},
			...(writesHere
				? [
						{
							group: 'do' as const,
							label: t('shell.palette.newTicket'),
							glyph: 'add' as GlyphName,
							run: go(to.newTicket({ project: ticketsFrom }))
						}
					]
				: []),
			// A guest creates no workshop.
			...(session.guest
				? []
				: [
						{
							group: 'do' as const,
							label: t('shell.palette.newWorkshop'),
							glyph: 'add' as GlyphName,
							run: go(to.newWorkshop())
						}
					]),
			// A phone's sidebar is the drawer: nothing to collapse.
			...(viewport.phone
				? []
				: [
						{
							group: 'do' as const,
							label: prefs.collapsed ? t('shell.sidebar.expand') : t('shell.sidebar.collapse'),
							sub: '⌘\\',
							keys: true,
							glyph: (prefs.collapsed ? 'expand' : 'collapse') as GlyphName,
							run: act(() => prefs.toggleCollapsed())
						}
					])
		];
		for (const p of fleet.projects)
			out.push({
				group: 'workshops' as const,
				label: p.name,
				sub: p.repo.url,
				vial: p.id,
				run: go(to.workshop(p.id))
			});
		const runs = [...fleet.runs]
			.filter((r) => !r.archivedAt)
			.sort((a, b) =>
				stateTab[a.state] !== stateTab[b.state]
					? stateTab[a.state] === 'active'
						? -1
						: 1
					: b.updatedAt.localeCompare(a.updatedAt)
			)
			.slice(0, 60);
		for (const r of runs)
			out.push({
				group: 'runs' as const,
				label: r.title,
				sub: `${shortId(r.id)} · ${stateLabel[r.state]}`,
				glyph: 'runs' as GlyphName,
				run: go(to.run(r.id))
			});
		for (const tk of tickets.rows)
			out.push({
				group: 'tickets' as const,
				label: tk.title,
				sub: `${tk.key} · ${fleet.projectName(tickets.projectId)}`,
				glyph: 'tickets' as GlyphName,
				run: go(to.workshopTicket(tickets.projectId, tk.key))
			});
		for (const mr of mrs.slice(0, 80))
			out.push({
				group: 'mrs' as const,
				label: `!${mr.iid} ${mr.title}`,
				sub: `${mr.author} · ${fleet.projectName(mr.projectId)}`,
				glyph: 'mergeRequests' as GlyphName,
				run: go(to.mergeRequest(mr.projectId, mr.iid))
			});
		return out;
	});

	const shown = $derived.by(() => {
		const q = query.trim().toLowerCase();
		if (!q)
			return items
				.filter((i) => i.group === 'go' || i.group === 'do' || i.group === 'runs')
				.slice(0, 24);
		const words = q.split(/\s+/);
		return items
			.filter((i) => {
				const hay = `${i.label} ${i.sub ?? ''} ${groupLabel(i.group)}`.toLowerCase();
				return words.every((w) => hay.includes(w));
			})
			.slice(0, 40);
	});

	// A new query starts at the top; a poll that reshapes the list (runs,
	// pings) keeps the keyboard where it was, clamped to what is left.
	$effect(() => {
		void query;
		sel = 0;
	});
	$effect(() => {
		if (sel > shown.length - 1) sel = Math.max(0, shown.length - 1);
	});

	// The mouse picks a row only when it moves: the list scrolling under a
	// still pointer (the arrow keys reaching the bottom) fires mouseenter on
	// whatever row arrives under it, and the selection jumped up to it.
	let pointer = { x: -1, y: -1 };
	function hover(e: PointerEvent, i: number) {
		if (e.screenX === pointer.x && e.screenY === pointer.y) return;
		pointer = { x: e.screenX, y: e.screenY };
		sel = i;
	}

	function key(e: KeyboardEvent) {
		if (e.key === 'ArrowDown') {
			e.preventDefault();
			sel = Math.min(shown.length - 1, sel + 1);
			document.getElementById(`cp-${sel}`)?.scrollIntoView({ block: 'nearest' });
		} else if (e.key === 'ArrowUp') {
			e.preventDefault();
			sel = Math.max(0, sel - 1);
			document.getElementById(`cp-${sel}`)?.scrollIntoView({ block: 'nearest' });
		} else if (e.key === 'Enter') {
			e.preventDefault();
			shown[sel]?.run();
		}
	}
</script>

<NewRunDialog bind:open={newRun} />

{#if open}
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<div
		class="scrim cp-scrim"
		transition:scrim
		onpointerdown={(e) => e.target === e.currentTarget && (open = false)}
	></div>
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<div class="cp-wrap" onpointerdown={(e) => e.target === e.currentTarget && (open = false)}>
		<div
			bind:this={dialog}
			class="cp island"
			role="dialog"
			aria-modal="true"
			aria-label={t('shell.palette.aria')}
			tabindex="-1"
			transition:materialize={{ origin: 'top center', y: -10 }}
			use:trap={{
				onescape: () => (open = false),
				// Opened by a tap on Search: the keyboard rising is what was asked for.
				initial: () => input
			}}
		>
			<div class="qrow">
				<span class="palette-glass" aria-hidden="true"><Glyph name="search" /></span>
				<input
					class="bare q"
					bind:this={input}
					bind:value={query}
					onkeydown={key}
					inputmode="search"
					enterkeyhint="go"
					autocomplete="off"
					autocapitalize="off"
					spellcheck="false"
					placeholder={t('shell.palette.placeholder')}
					aria-label={t('shell.palette.search')}
				/>
				<span class="kbd keys">esc</span>
				{#if viewport.phone}
					<button
						class="btn-icon"
						aria-label={t('shell.palette.close')}
						onclick={() => (open = false)}>{I.close}</button
					>
				{/if}
			</div>
			<div class="list" role="listbox" use:indicator>
				{#each shown as it, i (it.group + it.label + i)}
					{#if i === 0 || shown[i - 1].group !== it.group}
						<div class="gh">{groupLabel(it.group)}</div>
					{/if}
					<button
						id="cp-{i}"
						class="menu-item"
						class:on={i === sel}
						role="option"
						aria-selected={i === sel}
						onpointermove={(e) => hover(e, i)}
						onclick={it.run}
					>
						<span class="g"
							>{#if it.vial}<Vial projectId={it.vial} />{:else if it.glyph}<Glyph
									name={it.glyph}
									size="16px"
								/>{/if}</span
						>
						<span class="truncate grow">{it.label}</span>
						{#if it.sub}<span class="sub truncate" class:keys={it.keys}>{it.sub}</span>{/if}
					</button>
				{:else}
					<div class="empty-line none">{t('shell.palette.none', { query })}</div>
				{/each}
			</div>
		</div>
	</div>
{/if}

<style>
	.cp-scrim {
		z-index: var(--z-palette);
	}
	.cp-wrap {
		position: fixed;
		inset: 0;
		z-index: var(--z-palette);
		display: flex;
		justify-content: center;
		align-items: flex-start;
		padding: 12dvh 16px 16px;
	}
	.cp {
		width: min(620px, 100%);
		border-radius: var(--r-float);
		display: flex;
		flex-direction: column;
		max-height: 64dvh;
		overflow: hidden;
	}
	.qrow {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 10px 14px;
		border-bottom: 1px solid var(--line);
	}
	.palette-glass {
		color: var(--text-muted);
		font-size: var(--fs-title);
	}
	.q {
		font-size: var(--fs-aside);
		padding: 4px 0;
	}
	/* The palette's one field is plainly focused; no ring around it. */
	.q:focus-visible {
		outline: none;
	}
	.list {
		overflow: auto;
		overscroll-behavior: contain;
		padding: 6px;
		display: flex;
		flex-direction: column;
		gap: 1px;
	}
	.list > :global(.ind) {
		border-radius: var(--r-row);
	}
	.gh {
		font-size: var(--fs-meta);
		color: var(--text-faint);
		padding: 8px 10px 4px;
	}
	.menu-item {
		font-size: var(--fs-body);
		flex: none;
	}
	/* The bead marks the selection; hover only moves it (onmouseenter). */
	.menu-item:hover {
		background: transparent;
	}
	.sub {
		max-width: 40%;
	}
	.none {
		align-self: center;
		text-align: center;
		padding: 18px;
	}
	.cp:focus-visible {
		outline: none;
	}
	/* No keyboard: no shortcuts to show. */
	@media (hover: none), (pointer: coarse) {
		.keys {
			display: none;
		}
	}
	/* A phone: from the top edge, full width, typing at 16px. */
	@media (max-width: 760px) {
		.cp-wrap {
			padding: calc(var(--safe-top) + 8px) calc(var(--safe-right) + 8px) 8px
				calc(var(--safe-left) + 8px);
		}
		.cp {
			width: 100%;
			max-height: calc(100dvh - var(--safe-top) - var(--tabbar-h));
		}
		.qrow {
			padding: 6px 6px 6px 14px;
		}
		.q {
			font-size: var(--fs-input);
		}
		.menu-item {
			padding-block: 10px;
		}
		.gh {
			padding: 10px 10px 4px;
		}
	}
</style>
