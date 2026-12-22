<script lang="ts">
	// Record (DESIGN §6): everything this run put on the record — each stage
	// attempt's declared outputs and log (captured on success and failure),
	// each agent attempt's session history, and the files you attached.
	// Snapshots outlive the workspace.
	import { t } from '$lib/i18n/index.svelte';
	import { api } from '$lib/api';
	import { to } from '$lib/core/urls';
	import { runRecord, toParams } from '$lib/artifacts-ui/query';
	import { fmtAbs, fmtBytes, fmtClock } from '$lib/core/format';
	import Segmented from '$lib/ui/Segmented.svelte';
	import RefChip from '$lib/ui/RefChip.svelte';
	import { attemptRef } from '$lib/domain';
	import type { Hue } from '$lib/design/hues';
	import { I } from '$lib/design/icons';
	import type { RunStore } from '../store.svelte';

	let { rs }: { rs: RunStore } = $props();

	type Kind = 'output' | 'log' | 'session' | 'attachment';
	interface Row {
		id: string;
		filename: string;
		kind: Kind;
		snapshot: boolean;
		/** The attempt that captured it (review#5). */
		ref?: string;
		label: string;
		source: string;
		href?: string;
		size: number;
		at: string;
	}

	let filter = $state<'' | Kind>('');
	// A snapshot opens on the artifact's page, listed as this view lists the
	// run's snapshots, so prev/next walk the record. Attachments are no
	// snapshots: they open the raw file.
	const record = $derived(toParams(runRecord(rs.runId)));

	const all = $derived.by<Row[]>(() => {
		const rows: Row[] = rs.snapshots.map((sn) => ({
			id: sn.id,
			filename: sn.filename,
			kind: sn.kind === 'log' || sn.kind === 'session' ? sn.kind : 'output',
			snapshot: true,
			ref: sn.stageId && sn.attempt ? attemptRef(sn.stageId, sn.attempt) : undefined,
			label:
				sn.kind === 'log'
					? t('runview.record.lbl_log')
					: sn.kind === 'session'
						? t('runview.record.lbl_session')
						: sn.kind === 'ping_file'
							? t('runview.record.lbl_ping_file')
							: (sn.name ?? t('runview.record.lbl_output')),
			source:
				sn.kind === 'ping_file'
					? t('runview.record.src_ping')
					: t('runview.record.src_stage', { stage: sn.stageId, n: sn.attempt ?? 0 }),
			href: sn.pingId ? to.ping(sn.pingId) : undefined,
			size: sn.size,
			at: sn.createdAt
		}));
		for (const a of rs.attachments)
			rows.push({
				id: a.id,
				filename: a.filename,
				kind: 'attachment',
				snapshot: false,
				label: t('runview.record.lbl_attachment'),
				source: a.pingId
					? t('runview.record.src_ping_answer')
					: a.chat === 'takeover'
						? t('runview.record.src_takeover')
						: a.chat === 'ask'
							? t('runview.record.src_ask')
							: t('runview.record.src_goal'),
				href: a.pingId ? to.ping(a.pingId) : undefined,
				size: a.size,
				at: a.createdAt
			});
		return rows.sort((a, b) => (a.at < b.at ? -1 : a.at > b.at ? 1 : 0));
	});
	const rows = $derived(filter ? all.filter((r) => r.kind === filter) : all);
	const n = (k: Kind) => all.filter((r) => r.kind === k).length;
	const hue: Record<Kind, Hue> = {
		output: 'accent',
		log: 'accent-2',
		session: 'running',
		attachment: 'brand'
	};
</script>

<div class="view">
	<div class="vbar">
		<Segmented
			glass={false}
			size="sm"
			label={t('runview.record.kind_label')}
			bind:value={filter}
			options={[
				{ value: '', label: t('runview.record.all'), count: all.length },
				{ value: 'output', label: t('runview.record.outputs'), count: n('output') },
				{ value: 'log', label: t('runview.record.logs'), count: n('log') },
				{ value: 'session', label: t('runview.record.sessions'), count: n('session') },
				{ value: 'attachment', label: t('runview.record.attachments'), count: n('attachment') }
			]}
		/>
		<span class="hint wide-only">{t('runview.record.kept')}</span>
		{#if all.length && rs.run}
			<a
				class="btn btn-sm"
				href={api.files.runZipUrl(rs.run.id)}
				download
				title={t('runview.record.downloadAllTitle')}>{I.follow} {t('runview.record.downloadAll')}</a
			>
		{/if}
	</div>
	{#if all.length === 0}
		<div class="empty-line">
			{t('runview.record.empty')}
		</div>
	{:else if rows.length === 0}
		<div class="empty-line">{t('runview.record.no_kind')}</div>
	{:else}
		<div class="rows card-in">
			<div class="r head">
				<span>{t('runview.record.col_name')}</span><span>{t('runview.record.col_kind')}</span><span
					>{t('runview.record.col_source')}</span
				><span class="rt">{t('runview.record.col_size')}</span><span class="rt"
					>{t('runview.record.col_time')}</span
				><span></span>
			</div>
			{#each rows as r (r.id)}
				{@const url = r.snapshot ? to.artifact(r.id, record) : api.files.attachmentUrl(r.id)}
				{@const dl = r.snapshot
					? api.files.snapshotUrl(r.id, true)
					: api.files.attachmentUrl(r.id, true)}
				{@const tab = r.snapshot ? {} : { target: '_blank', rel: 'noreferrer' }}
				<div class="r">
					<span class="nmc"
						>{#if r.ref}<RefChip ref={r.ref} />{/if}<a
							class="nm mono truncate text-primary"
							href={url}
							{...tab}
							title={r.filename}>{r.filename}</a
						></span
					>
					<span><span class="pill sm flat sq tint-{hue[r.kind]}">{r.label}</span></span>
					<span class="muted truncate"
						>{#if r.href}<a class="src" href={r.href}>{r.source}</a>{:else}{r.source}{/if}</span
					>
					<span class="rt mono">{fmtBytes(r.size)}</span>
					<span class="rt mono faint" title={r.at ? fmtAbs(r.at) : ''}
						>{r.at ? fmtClock(r.at) : I.none}</span
					>
					<span class="acts"
						><a class="brand" href={url} {...tab}>{t('runview.record.open')}</a><a
							class="brand"
							href={dl}
							title={t('runview.record.download', { name: r.filename })}
							aria-label={t('runview.record.download', { name: r.filename })}>{I.follow}</a
						></span
					>
				</div>
			{/each}
		</div>
	{/if}
</div>

<style>
	.rows {
		margin: 0 8px 10px;
		overflow: hidden;
		font-size: var(--fs-label);
		flex: none;
	}
	.r {
		grid-template-columns: minmax(0, 1.4fr) 92px minmax(0, 1fr) 62px 48px 64px;
		gap: 0 8px;
		padding: 5px 12px;
	}
	.r.head {
		padding-top: 8px;
		padding-bottom: 8px;
	}
	.r .mono {
		font-size: var(--fs-id);
	}
	.r .nm {
		font-size: var(--fs-meta);
	}
	.nmc {
		display: flex;
		align-items: center;
		gap: 6px;
		min-width: 0;
	}
	.src {
		color: inherit;
	}
	.src:hover {
		color: var(--text);
	}
	.rt {
		text-align: right;
	}
	.acts {
		display: flex;
		gap: 8px;
		justify-content: flex-end;
		font-weight: 500;
	}
	/* Drop columns as the window narrows (a container query on the window). */
	@container (max-width: 560px) {
		.r {
			grid-template-columns: minmax(0, 1fr) 80px 56px 54px;
		}
		.r > :nth-child(3),
		.r > :nth-child(5) {
			display: none;
		}
	}
	/* A phone: the file and what to do with it. */
	@media (max-width: 760px) {
		.r {
			grid-template-columns: minmax(0, 1fr) auto;
			gap: 0 12px;
		}
		.r > :nth-child(2),
		.r > :nth-child(3),
		.r > :nth-child(4),
		.r > :nth-child(5),
		.r.head {
			display: none;
		}
		.acts {
			gap: 16px;
		}
	}
	@media (pointer: coarse) {
		.acts > a {
			display: inline-flex;
			align-items: center;
			min-height: var(--hit-sm);
		}
	}
</style>
