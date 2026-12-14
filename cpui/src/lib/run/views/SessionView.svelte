<script lang="ts">
	// Session (DESIGN §6): the transcript, auto-following the bottom; the ping
	// card docked above the composer while the run waits on you; the composer
	// while there is an agent to take over or one in your hands, a closing note
	// once the run is finished.
	//
	// Following glides (a smooth scroll that retargets as text streams in);
	// scrolling up hands control to the reader and the "Follow" pill
	// materialises; sending snaps straight back to the bottom.
	//
	// A long run (many attempts) shows only its tail: the last WINDOW items,
	// from a stage divider when one is in reach. "Show earlier" reaches back
	// another WINDOW at a time. While following, the window slides with the
	// run; once the reader scrolls up it holds still, so nothing they are
	// reading moves.
	import { t } from '$lib/i18n/index.svelte';
	import { tick } from 'svelte';
	import { buildTranscript, windowStart } from '$lib/run/transcriptItems';
	import { I } from '$lib/design/icons';
	import { materialize } from '$lib/ui/motion';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import Transcript, { type Sending } from '../Transcript.svelte';
	import PingDock from '../PingDock.svelte';
	import Composer from '../Composer.svelte';
	import type { RunStore } from '../store.svelte';
	import type { PathRef } from '$lib/core/paths';

	let {
		rs,
		visible,
		onlog,
		onphases,
		onpath
	}: {
		rs: RunStore;
		visible: boolean;
		onlog: (stage: string) => void;
		/** Open the Phases window. */
		onphases: () => void;
		/** Open a file the conversation names. */
		onpath?: (ref: PathRef) => void;
	} = $props();

	const items = $derived(buildTranscript(rs.events, rs.live));
	const WINDOW = 200;
	/** The first item shown while the window holds still (the reader is up
	 *  the page, or reached back); null while it slides with the run. */
	let held = $state<string | null>(null);
	const start = $derived.by(() => {
		const at = held === null ? -1 : items.findIndex((it) => it.key === held);
		return at >= 0 ? at : windowStart(items, items.length, WINDOW);
	});
	const shown = $derived(start > 0 ? items.slice(start) : items);
	const ping = $derived(rs.terminal ? undefined : rs.pendingPings[0]);
	const run = $derived(rs.run);
	// An agent stage in flight is what can be taken over.
	const canTakeOver = $derived(
		!!run &&
			run.state === 'running' &&
			!!rs.current &&
			Boolean(rs.current.payload.agent || rs.current.payload.harness)
	);
	// Between phases (idle, or parked at a wait point) a one-line nudge points
	// at the Phases window: what may start next lives there. Dismissed, it
	// stays away until another phase has ended.
	const phasesDone = $derived(rs.events.filter((e) => e.type === 'phase_completed').length);
	const showNudge = $derived(
		!!run && !rs.terminal && run.idle && rs.phasesNudgeDismissedAt !== phasesDone
	);

	let scroller = $state<HTMLDivElement | null>(null);
	let stick = $state(true);
	let lastTop = 0;
	let sending = $state<Sending[]>([]);

	const reduced = () => matchMedia('(prefers-reduced-motion: reduce)').matches;

	function toBottom(smooth: boolean) {
		const el = scroller;
		if (!el) return;
		el.scrollTo({ top: el.scrollHeight, behavior: smooth && !reduced() ? 'smooth' : 'instant' });
	}
	let lastHeight = 0;
	function onScroll() {
		const el = scroller;
		if (!el) return;
		// The content changed under the reader (the window slid, dropping
		// items above, and the browser kept the view in place): not a move
		// of theirs.
		const moved = el.scrollHeight === lastHeight;
		lastHeight = el.scrollHeight;
		// Near the bottom: following. Moving UP: the reader took over. (A
		// smooth follow only ever moves down, so it never unsticks itself.)
		if (el.scrollHeight - el.scrollTop - el.clientHeight < 60) {
			stick = true;
			held = null;
		} else if (moved && el.scrollTop < lastTop - 2) {
			stick = false;
			held ??= items[start]?.key ?? null;
		}
		lastTop = el.scrollTop;
	}
	/** Reach back another window, keeping what is on screen where it is. */
	function earlier() {
		const el = scroller;
		const fromBottom = el ? el.scrollHeight - el.scrollTop : 0;
		stick = false;
		held = items[windowStart(items, start, WINDOW)]?.key ?? null;
		tick().then(() => {
			if (el) el.scrollTop = lastTop = el.scrollHeight - fromBottom;
		});
	}
	function follow(smooth = true) {
		stick = true;
		tick().then(() => toBottom(smooth));
	}
	// The history (and the replay burst behind it) jumps into place; only
	// what arrives after the list went quiet glides.
	let settled = false;
	$effect(() => {
		void items.length;
		if (settled) return;
		const timer = setTimeout(() => (settled = true), 700);
		return () => clearTimeout(timer);
	});
	// Follow while the reader is at the bottom; leave them alone once they
	// scroll up to read. Re-pin (instantly) when the view comes back on screen.
	$effect(() => {
		void items.length;
		void start;
		void rs.live;
		void ping?.id;
		if (stick && scroller) tick().then(() => toBottom(settled));
	});
	$effect(() => {
		if (visible && stick) tick().then(() => toBottom(false));
	});
	// A sent bubble stays until the run echoes the message back.
	const echoes = (text: string) =>
		items.filter((it) => it.kind === 'user' && it.text === text).length;
	$effect(() => {
		const waiting = sending.filter((s) => echoes(s.text) <= (s.echoes ?? 0));
		if (waiting.length < sending.length) sending = waiting;
	});
</script>

<div class="session">
	<div class="sw">
		<div class="scroll" bind:this={scroller} onscroll={onScroll}>
			{#if items.length === 0}
				<div class="noconv">
					{#if rs.terminal}
						{t('runview.session.noconv_over')}
					{:else}
						<span class="live-dot sm pulse hue-running"></span>{t('runview.session.noconv_pending')}
					{/if}
				</div>
			{/if}
			{#if start > 0}
				<button class="linklike earlier" onclick={earlier}
					>{I.caret} {t('runview.session.earlier', { count: start })}</button
				>
			{/if}
			<Transcript
				items={shown}
				{sending}
				attachments={rs.attachments}
				over={rs.terminal}
				{onlog}
				onanswer={() => follow()}
				{onpath}
			/>
			{#if showNudge}
				<div class="nudge" transition:materialize={{ origin: 'center bottom', y: 6 }}>
					<span class="muted">{t('runview.session.betweenPhases')}</span>
					<button class="linklike brand" onclick={onphases}
						>{t('runview.session.openPhases')} {I.forward}</button
					>
					<button
						class="btn-icon btn-sm"
						title={t('runview.session.dismissNudge')}
						aria-label={t('runview.session.dismissNudge')}
						onclick={() => (rs.phasesNudgeDismissedAt = phasesDone)}>{I.close}</button
					>
				</div>
			{/if}
		</div>
		{#if !stick}
			<div class="followbar">
				<button
					class="bead follow"
					transition:materialize={{ origin: 'center bottom', y: 8 }}
					onclick={() => follow()}>{I.follow} {t('runview.session.follow')}</button
				>
			</div>
		{/if}
	</div>

	{#if ping}
		<PingDock
			{ping}
			runId={rs.runId}
			queued={rs.pendingPings.length - 1}
			busy={rs.answering}
			onanswer={(a, note, files, content) => rs.answer(ping.id, a, note, files, content)}
		/>
	{/if}
	{#if rs.run && !rs.terminal}
		<!-- Talking to the agent, taking over and handing back are run:answer. -->
		{#if rs.canAnswer && (rs.run.hold || canTakeOver)}
			<Composer
				runId={rs.runId}
				projectId={rs.run.projectId}
				composers={rs.composers}
				onsent={(text) => {
					// Sends still unechoed count too: two of the same (two
					// files-only messages, both '') each wait for their own echo.
					const ahead = sending.filter((s) => s.text === text).length;
					sending = [...sending, { text, echoes: echoes(text) + ahead }];
					follow(false);
				}}
				onfailed={(text) => (sending = sending.filter((s) => s.text !== text))}
				hold={rs.run.hold}
				releasing={rs.releasing}
				now={rs.now}
				ontakeover={(force) => rs.takeOver(force)}
				onrelease={() => rs.release()}
			/>
		{/if}
	{:else if rs.run}
		<div class="closed">
			<EmptyState
				compact
				inline
				title={t('runview.session.closed_title')}
				text={rs.hasWorkspace
					? t('runview.session.closed_text_ws')
					: t('runview.session.closed_text')}
			/>
		</div>
	{/if}
</div>

<style>
	.nudge {
		display: flex;
		align-items: center;
		gap: 10px;
		margin: 10px 0 4px;
		padding: 6px 8px 6px 12px;
		border: 1px solid var(--line);
		border-radius: var(--r-pill);
		background: var(--glass-bg);
		font-size: var(--fs-ui);
		width: fit-content;
		max-width: 100%;
	}
	.nudge .muted {
		flex: 0 1 auto;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	/* The link and the dismiss keep their size: only the sentence gives way.
	 * (A shrunk link drew its words over the sentence's.) */
	.nudge > button {
		flex: none;
		white-space: nowrap;
	}
	/* A phone: the sentence wraps rather than clips, so the nudge is a small
	 * card, not a pill. */
	@media (max-width: 760px) {
		.nudge {
			border-radius: var(--r-card);
			padding: 4px 4px 4px 12px;
		}
		.nudge .muted {
			white-space: normal;
		}
	}
	/* Under a finger the dismiss is a full target. */
	@media (pointer: coarse) {
		.nudge .btn-icon {
			min-width: var(--hit);
			min-height: var(--hit);
		}
	}
	.session {
		flex: 1;
		min-height: 0;
		display: flex;
		flex-direction: column;
		position: relative;
		container-type: inline-size;
	}
	.sw {
		flex: 1;
		min-height: 0;
		position: relative;
		display: flex;
		flex-direction: column;
	}
	.scroll {
		flex: 1;
		min-height: 0;
		overflow: auto;
		overscroll-behavior: contain;
		padding: 16px 20px;
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	.earlier {
		align-self: center;
		font-size: var(--fs-ui);
		color: var(--text-muted);
	}
	.noconv {
		color: var(--text-muted);
		font-size: var(--fs-ui);
		padding: 20px 4px;
		max-width: var(--measure-short);
	}
	.noconv .live-dot {
		margin-right: 8px;
		vertical-align: 1px;
	}
	/* Centres the pill without a transform, so its own transform is free for
	 * the materialise. */
	.followbar {
		position: absolute;
		left: 0;
		right: 0;
		bottom: 12px;
		z-index: var(--z-float);
		display: flex;
		justify-content: center;
		pointer-events: none;
	}
	/* The selected look (.bead), floating over the transcript. */
	.follow {
		pointer-events: auto;
		box-shadow:
			inset 0 0 0 1px var(--selected-line),
			var(--selected-shadow),
			var(--shadow-float);
	}
	.closed {
		flex: none;
		margin: 0 14px 14px;
	}
	@media (max-width: 760px) {
		.scroll {
			padding: 12px;
		}
	}
</style>
