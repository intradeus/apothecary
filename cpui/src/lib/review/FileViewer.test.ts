import { fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { createRawSnippet, tick } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { prefs } from '$lib/app/prefs.svelte';
import { api } from '$lib/api';
import type { SnapshotRow } from '$lib/domain';
import { aComment, aPingFile, serveSnapshots } from '$test/fixtures/review';
import { text } from '$test/helpers';
import { ReviewFiles, type ShownFile } from './files.svelte';
import FileViewer from './FileViewer.svelte';

vi.mock('$lib/api', () => ({
	api: {
		pings: { payload: vi.fn() },
		files: {
			snapshotUrl: (id: string, download = false) =>
				`/api/snapshots/${id}${download ? '?download=1' : ''}`
		}
	}
}));

const PLAN = '# Plan\n\nShip it.\n\n## Risks\n\nNone.\n';
const PAGE = '<h1>Plan</h1><p>Step one.</p>';
const AT = '2026-11-01T10:00:00Z';

const aRow = (over: Partial<SnapshotRow> = {}): SnapshotRow => ({
	id: 'plan',
	runId: 'run-1',
	kind: 'output',
	stageId: 'build',
	attempt: 1,
	name: 'plan',
	type: '',
	path: 'docs/plan.md',
	filename: 'plan.md',
	ext: 'md',
	mime: 'text/markdown',
	size: 12,
	truncated: false,
	createdAt: AT,
	stored: true,
	projectId: 'w1',
	ticketId: 't1',
	ticketKey: 'T-1',
	ticketTitle: 'Ticket',
	flowName: 'flow',
	...over
});
const plan = aRow();
const shot = aRow({ id: 'shot', path: 'shot.png', mime: 'image/png' });
const page = aRow({ id: 'page', path: 'plan.html', mime: 'text/html' });

const head = createRawSnippet((f: () => ShownFile) => ({
	render: () => `<span>about ${f().path}</span>`
}));
const files = () => screen.getByRole('navigation', { name: 'Files under review' });
const shown = () => within(files()).getByRole('button', { current: true }).title;

async function mount(props: Record<string, unknown> = {}, rows = [plan, shot]) {
	serveSnapshots({ plan: PLAN, page: PAGE });
	const set = new ReviewFiles({ snapshots: rows });
	const view = render(FileViewer, { set, actions: head, ...props });
	await set.init();
	await tick();
	return { ...view, set };
}

describe('FileViewer', () => {
	beforeEach(() => {
		vi.resetAllMocks();
		prefs.setFileLayout('list');
		Element.prototype.scrollIntoView = vi.fn();
	});

	describe('read-only', () => {
		it('lists the files and shows the first, its head carrying the actions and capture time', async () => {
			await mount();
			expect(
				within(files())
					.getAllByRole('button')
					.map((b) => b.title)
			).toEqual(['docs/plan.md', 'shot.png']);
			expect(shown()).toBe('docs/plan.md');
			expect(await screen.findByText('Ship it.')).toBeInTheDocument();
			expect(screen.getByText('about docs/plan.md')).toBeInTheDocument();
			expect(screen.getByText(/^snapshot from/)).toBeInTheDocument();
		});

		it('has no comment pane, no composer and no comment button, even when given them', async () => {
			await mount({ side: text('the comments'), composer: text('the composer') });
			await screen.findByText('Ship it.');
			expect(screen.queryByRole('complementary')).not.toBeInTheDocument();
			expect(screen.queryByText('the comments')).not.toBeInTheDocument();
			expect(screen.queryByText('the composer')).not.toBeInTheDocument();
			expect(screen.queryByRole('button', { name: /Comment on this/ })).not.toBeInTheDocument();
		});

		it('shows no comments, even when given them', async () => {
			await mount({ comments: [aComment({ path: 'docs/plan.md' })] });
			expect(within(files()).getByTitle('docs/plan.md')).not.toHaveTextContent('1');
		});

		it('outlines a rendered file and jumps by it', async () => {
			await mount();
			await screen.findByText('Ship it.');
			await userEvent.click(screen.getByRole('button', { name: 'Risks' }));
			expect(Element.prototype.scrollIntoView).toHaveBeenCalled();
		});

		it('moves through the files with j and k, and by the list', async () => {
			await mount();
			await fireEvent.keyDown(document.body, { key: 'j' });
			expect(shown()).toBe('shot.png');
			expect(screen.getByText('about shot.png')).toBeInTheDocument();
			await fireEvent.keyDown(document.body, { key: 'k' });
			expect(shown()).toBe('docs/plan.md');
			await userEvent.click(within(files()).getByTitle('shot.png'));
			expect(shown()).toBe('shot.png');
		});

		it('opens a file from the picker of a narrow frame', async () => {
			await mount();
			await userEvent.click(screen.getByRole('combobox', { name: 'Files under review' }));
			await userEvent.click(screen.getByRole('option', { name: /shot\.png/ }));
			expect(shown()).toBe('shot.png');
		});

		it('never reports a selection on a page', async () => {
			const onselect = vi.fn();
			const { container } = await mount({ onselect }, [page]);
			const iframe = await waitFor(() => container.querySelector('iframe') ?? Promise.reject());
			window.dispatchEvent(
				new MessageEvent('message', {
					data: {
						apo: 'select',
						quote: 'Step one.',
						heading: 'Plan',
						anchor: { startBlock: 0, startOffset: 0, endBlock: 0, endOffset: 9 },
						rect: { left: 1, top: 2, right: 3, bottom: 4 }
					},
					source: iframe.contentWindow,
					origin: 'null'
				})
			);
			await tick();
			expect(onselect).not.toHaveBeenCalled();
		});

		it('says why when there is nothing to show', async () => {
			await mount({}, []);
			expect(screen.getByText('no files to show')).toBeInTheDocument();
		});

		it('shows the files loading', () => {
			const set = new ReviewFiles({ snapshots: [plan] });
			render(FileViewer, { set });
			expect(screen.queryByRole('navigation', { name: 'Files under review' })).toBeNull();
		});

		it('dates the head by the time given over the file’s own', async () => {
			vi.mocked(api.pings.payload).mockResolvedValue({
				files: [aPingFile({ path: 'shot.png', snapshotId: 'shot', mime: 'image/png' })]
			});
			const set = new ReviewFiles({ ping: 'p1' });
			render(FileViewer, { set, raisedAt: AT });
			await set.init();
			await tick();
			expect(screen.getByText(/^snapshot from/)).toBeInTheDocument();
		});
	});

	describe('commenting', () => {
		it('renders the side pane and the composer, and counts the comments', async () => {
			await mount({
				commenting: true,
				side: text('the comments'),
				composer: text('the composer'),
				comments: [aComment({ path: 'docs/plan.md' })]
			});
			expect(screen.getByText('the comments').closest('aside')).toBeInTheDocument();
			expect(screen.getByText('the composer')).toBeInTheDocument();
			expect(within(files()).getByTitle('docs/plan.md')).toHaveTextContent('1');
		});

		it('forwards a selection on a page', async () => {
			const onselect = vi.fn();
			const { container } = await mount({ commenting: true, onselect }, [page]);
			const iframe = await waitFor(() => container.querySelector('iframe') ?? Promise.reject());
			const sel = {
				apo: 'select',
				quote: 'Step one.',
				heading: 'Plan',
				anchor: { startBlock: 0, startOffset: 0, endBlock: 0, endOffset: 9 },
				rect: { left: 1, top: 2, right: 3, bottom: 4 }
			};
			window.dispatchEvent(
				new MessageEvent('message', { data: sel, source: iframe.contentWindow, origin: 'null' })
			);
			await tick();
			expect(onselect).toHaveBeenCalledWith(
				expect.objectContaining({ quote: 'Step one.', heading: 'Plan' })
			);
		});
	});
});
