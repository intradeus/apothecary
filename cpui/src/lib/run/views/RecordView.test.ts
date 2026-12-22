import { render, screen, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { fmtClock } from '$lib/core/format';
import { to } from '$lib/core/urls';
import { AT, anAttachment, aSnapshot, aViewStore } from '$test/fixtures/run-views';
import RecordView from './RecordView.svelte';

vi.mock('$lib/api', () => ({
	api: {
		files: {
			snapshotUrl: (id: string, dl = false) => `/snap/${id}${dl ? '?download' : ''}`,
			attachmentUrl: (id: string, dl = false) => `/att/${id}${dl ? '?download' : ''}`,
			runZipUrl: (id: string) => `/zip/${id}`
		}
	}
}));

const kind = (name: RegExp) => screen.getByRole('radio', { name });
const fileLink = (name: string) => screen.getByRole('link', { name });
/** The table row a file sits on. */
const rowOf = (name: string) => within(fileLink(name).closest<HTMLElement>('.r')!);

function show(over: Parameters<typeof aViewStore>[1] = {}) {
	render(RecordView, { rs: aViewStore(undefined, over) });
}

describe('RecordView', () => {
	describe('states', () => {
		it('says the record is empty, and what lands on it', () => {
			show();
			expect(screen.getByText(/^Nothing on the record yet\./)).toBeInTheDocument();
			expect(screen.queryByText('Name')).not.toBeInTheDocument();
		});

		it('offers no download of an empty record', () => {
			show();
			expect(screen.queryByRole('link', { name: /Download all/ })).not.toBeInTheDocument();
		});

		it('downloads the whole record as one zip, whatever the filter shows', async () => {
			const rs = aViewStore(undefined, { snapshots: [aSnapshot()], attachments: [anAttachment()] });
			render(RecordView, { rs });
			const all = screen.getByRole('link', { name: /Download all/ });
			expect(all).toHaveAttribute('href', `/zip/${rs.run!.id}`);
			expect(all).toHaveAttribute('download');
			await userEvent.click(kind(/Logs/));
			expect(screen.getByRole('link', { name: /Download all/ })).toBe(all);
		});

		it('promises the record outlives the workspace', () => {
			show();
			expect(screen.getByText('Kept after the workspace is destroyed')).toBeInTheDocument();
		});

		it('tells an empty filter from an empty record', async () => {
			show({ snapshots: [aSnapshot()] });
			await userEvent.click(kind(/^Attachments/));
			expect(screen.getByText('No files of that kind.')).toBeInTheDocument();
		});
	});

	describe('rows', () => {
		it('merges snapshots and attachments, oldest first', () => {
			show({
				snapshots: [
					aSnapshot({ id: 's2', filename: 'late.md', createdAt: '2026-10-31T12:00:03Z' }),
					aSnapshot({ id: 's1', filename: 'early.md', createdAt: '2026-10-31T12:00:01Z' })
				],
				attachments: [anAttachment({ filename: 'middle.pdf', createdAt: '2026-10-31T12:00:02Z' })]
			});
			const names = screen
				.getAllByRole('link', { name: /^\S+\.(md|pdf)$/ })
				.map((a) => a.textContent);
			expect(names).toEqual(['early.md', 'middle.pdf', 'late.md']);
		});

		it('names an output by its role, and its stage attempt', () => {
			show({ snapshots: [aSnapshot({ name: 'plan', stageId: 'build', attempt: 2 })] });
			expect(rowOf('plan.md').getByText('plan')).toBeInTheDocument();
			expect(rowOf('plan.md').getByText('build · attempt 2')).toBeInTheDocument();
		});

		it('puts the attempt’s reference before the file it captured', () => {
			show({ snapshots: [aSnapshot({ stageId: 'review', attempt: 5 })] });
			const ref = rowOf('plan.md').getByRole('button', { name: 'Copy reference review#5' });
			expect(ref).toHaveTextContent('review#5');
			expect(ref.compareDocumentPosition(fileLink('plan.md'))).toBe(
				Node.DOCUMENT_POSITION_FOLLOWING
			);
		});

		it('names no attempt for a snapshot without one, nor for an attachment', () => {
			show({ snapshots: [aSnapshot({ attempt: undefined })], attachments: [anAttachment()] });
			expect(screen.queryByRole('button', { name: /^Copy reference/ })).not.toBeInTheDocument();
		});

		it('calls an unnamed output an output', () => {
			show({ snapshots: [aSnapshot({ name: undefined })] });
			expect(rowOf('plan.md').getByText('output')).toBeInTheDocument();
		});

		it('labels a log as a log', () => {
			show({ snapshots: [aSnapshot({ kind: 'log', filename: 'build.log' })] });
			expect(rowOf('build.log').getByText('log')).toBeInTheDocument();
		});

		it('labels a session history, tints it apart, and puts its attempt’s reference first', () => {
			show({
				snapshots: [
					aSnapshot({
						kind: 'session',
						name: undefined,
						path: undefined,
						filename: 'build.session.jsonl',
						stageId: 'build',
						attempt: 3
					})
				]
			});
			const row = rowOf('build.session.jsonl');
			expect(row.getByText('Session history')).toHaveClass('tint-running');
			expect(row.getByText('build · attempt 3')).toBeInTheDocument();
			expect(row.getByRole('button', { name: 'Copy reference build#3' })).toBeInTheDocument();
		});

		it('links a file a ping showed back to that ping', () => {
			show({ snapshots: [aSnapshot({ kind: 'ping_file', pingId: 'p1' })] });
			expect(rowOf('plan.md').getByText('ping file')).toBeInTheDocument();
			expect(rowOf('plan.md').getByRole('link', { name: 'shown in a ping' })).toHaveAttribute(
				'href',
				to.ping('p1')
			);
		});

		it('leaves a source without a ping unlinked', () => {
			show({ snapshots: [aSnapshot()] });
			expect(screen.queryByRole('link', { name: 'build · attempt 2' })).not.toBeInTheDocument();
		});

		it('says an attachment came with the goal', () => {
			show({ attachments: [anAttachment()] });
			expect(rowOf('brief.pdf').getByText('attachment')).toBeInTheDocument();
			expect(rowOf('brief.pdf').getByText('run goal')).toBeInTheDocument();
		});

		it.each([
			['takeover', 'take-over message'],
			['ask', 'Ask question']
		] as const)('says a %s chat file came in on that chat', (chat, label) => {
			show({ attachments: [anAttachment({ chat })] });
			expect(rowOf('brief.pdf').getByText(label)).toBeInTheDocument();
		});

		it('links an attachment that came with an answer to its ping', () => {
			show({ attachments: [anAttachment({ pingId: 'p1' })] });
			expect(rowOf('brief.pdf').getByRole('link', { name: 'ping answer' })).toHaveAttribute(
				'href',
				to.ping('p1')
			);
		});

		it('states size and time', () => {
			show({ snapshots: [aSnapshot({ size: 2048 })] });
			expect(rowOf('plan.md').getByText('2 KB')).toBeInTheDocument();
			expect(rowOf('plan.md').getByText(fmtClock(AT))).toBeInTheDocument();
		});

		it('shows a dash for a time it does not have', () => {
			show({ snapshots: [aSnapshot({ createdAt: '' })] });
			expect(rowOf('plan.md').getByText('–')).toBeInTheDocument();
		});

		it.each([
			['output', () => aSnapshot(), 'tint-accent'],
			['log', () => aSnapshot({ kind: 'log' }), 'tint-accent-2']
		])('tints a %s chip by its kind', (_, snapshot, tint) => {
			show({ snapshots: [snapshot()] });
			expect(rowOf('plan.md').getByText(/^(plan|log)$/)).toHaveClass(tint);
		});

		it('tints an attachment chip by its kind', () => {
			show({ attachments: [anAttachment()] });
			expect(rowOf('brief.pdf').getByText('attachment')).toHaveClass('tint-brand');
		});
	});

	describe('getting at a file', () => {
		it('opens a snapshot on its artifact page, walking the run’s record, and downloads it', () => {
			show({ snapshots: [aSnapshot({ id: 's1' })] });

			const page =
				'/artifacts-library/s1?run=01TESTRUN0000000000000ABCD&kind=output,log,ping_file,session&order=asc';
			expect(fileLink('plan.md')).toHaveAttribute('href', page);
			expect(fileLink('plan.md')).not.toHaveAttribute('target');
			const open = screen.getByRole('link', { name: 'Open' });
			expect(open).toHaveAttribute('href', page);
			expect(open).not.toHaveAttribute('target');
			expect(screen.getByRole('link', { name: 'Download plan.md' })).toHaveAttribute(
				'href',
				'/snap/s1?download'
			);
		});

		it('opens a session history on its artifact page and downloads it', () => {
			show({
				snapshots: [aSnapshot({ id: 's7', kind: 'session', filename: 'build.session.jsonl' })]
			});
			const page =
				'/artifacts-library/s7?run=01TESTRUN0000000000000ABCD&kind=output,log,ping_file,session&order=asc';
			expect(fileLink('build.session.jsonl')).toHaveAttribute('href', page);
			expect(screen.getByRole('link', { name: 'Open' })).toHaveAttribute('href', page);
			expect(screen.getByRole('link', { name: 'Download build.session.jsonl' })).toHaveAttribute(
				'href',
				'/snap/s7?download'
			);
		});

		it('opens an attachment raw, in a new tab, and downloads it from the attachment store', () => {
			show({ attachments: [anAttachment({ id: 'a1' })] });

			expect(fileLink('brief.pdf')).toHaveAttribute('href', '/att/a1');
			expect(fileLink('brief.pdf')).toHaveAttribute('target', '_blank');
			expect(screen.getByRole('link', { name: 'Open' })).toHaveAttribute('target', '_blank');
			expect(screen.getByRole('link', { name: 'Download brief.pdf' })).toHaveAttribute(
				'href',
				'/att/a1?download'
			);
		});
	});

	describe('the kind filter', () => {
		const everything = {
			snapshots: [
				aSnapshot({ id: 's1', filename: 'plan.md' }),
				aSnapshot({ id: 's2', kind: 'ping_file' as const, filename: 'shown.md' }),
				aSnapshot({ id: 's3', kind: 'log' as const, filename: 'build.log' }),
				aSnapshot({ id: 's4', kind: 'session' as const, filename: 'build.session.jsonl' })
			],
			attachments: [anAttachment({ filename: 'brief.pdf' })]
		};
		const shown = () =>
			screen.getAllByRole('link', { name: /^\S+\.(md|log|pdf|jsonl)$/ }).map((a) => a.textContent);

		it('counts each kind, a ping’s file as an output', () => {
			show(everything);
			expect(kind(/^All/)).toHaveTextContent('All5');
			expect(kind(/^Outputs/)).toHaveTextContent('Outputs2');
			expect(kind(/^Logs/)).toHaveTextContent('Logs1');
			expect(kind(/^Sessions/)).toHaveTextContent('Sessions1');
			expect(kind(/^Attachments/)).toHaveTextContent('Attachments1');
		});

		it.each([
			[/^Outputs/, ['plan.md', 'shown.md']],
			[/^Logs/, ['build.log']],
			[/^Sessions/, ['build.session.jsonl']],
			[/^Attachments/, ['brief.pdf']]
		])('shows the %s alone', async (name, files) => {
			show(everything);
			await userEvent.click(kind(name));
			expect(shown()).toEqual(files);
		});

		it('comes back to all', async () => {
			show(everything);
			await userEvent.click(kind(/^Logs/));
			await userEvent.click(kind(/^All/));
			expect(shown()).toHaveLength(5);
		});

		it('follows a file landing while the view is open', async () => {
			const rs = aViewStore(undefined, { snapshots: [aSnapshot()] });
			render(RecordView, { rs });

			rs.snapshots = [...rs.snapshots, aSnapshot({ id: 's9', filename: 'new.md' })];

			expect(await screen.findByRole('link', { name: 'new.md' })).toBeInTheDocument();
			expect(kind(/^All/)).toHaveTextContent('All2');
		});
	});
});
