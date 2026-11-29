import { fireEvent, render, screen, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { tick } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import type { Run, SnapshotPage, SnapshotQuery, SnapshotRow } from '$lib/domain';
import { aProject, aRun, aSnapshotRow } from '$test/fixtures';
import { choose } from '$test/fixtures/app.svelte';
import { bound, settled } from '$test/fixtures/run-components';
import { deferred } from '$test/helpers';
import ArtifactsBrowser from './ArtifactsBrowser.svelte';
import { fromLocalInput, toLocalInput } from './query';

vi.mock('$lib/api', () => ({
	api: {
		files: { snapshots: vi.fn() },
		runs: { list: vi.fn() },
		projects: { list: vi.fn() }
	}
}));

const snapshots = vi.mocked(api.files.snapshots);
const runsList = vi.mocked(api.runs.list);
const projectsList = vi.mocked(api.projects.list);

const page = (rows: SnapshotRow[], next = ''): SnapshotPage => ({ snapshots: rows, next });
const lastQuery = () => snapshots.mock.calls.at(-1)![0];
const optionLabels = async () =>
	(await screen.findAllByRole('option')).map((o) => o.textContent!.replace('✓', '').trim());

type Props = {
	query?: SnapshotQuery;
	project?: string;
	mode?: 'browse' | 'pick';
	picked?: SnapshotRow[];
	maxPick?: number;
	onopen?: (row: SnapshotRow, rows: SnapshotRow[]) => void;
	rows?: SnapshotRow[];
};

async function setup(over: Props = {}) {
	const props = bound<Props>({ query: {}, picked: [], rows: [], ...over });
	const view = render(ArtifactsBrowser, { props });
	await settled();
	return { props, ...view };
}

beforeEach(() => {
	snapshots.mockReset().mockResolvedValue(page([aSnapshotRow()]));
	runsList.mockReset().mockResolvedValue([
		aRun({
			id: 'r1',
			title: 'Fix the bug',
			ticketId: 't9',
			ticketKey: 'PROJ-9',
			flowName: 'build'
		}),
		aRun({ id: 'r2', title: '', ticketId: 't9', flowName: 'review' }),
		aRun({ id: 'r3', title: 'Loose', ticketId: 't8', ticketKey: '', flowName: '' })
	]);
	projectsList.mockReset().mockResolvedValue([aProject({ id: 'p1', name: 'billing' })]);
	fleet.projects = [aProject({ id: 'p1', name: 'billing' })];
});

afterEach(() => {
	vi.useRealTimers();
});

describe('ArtifactsBrowser', () => {
	describe('the table', () => {
		it('lists each artifact under its columns', async () => {
			await setup();
			const headers = screen.getAllByRole('columnheader').map((h) => h.textContent);
			expect(headers).toEqual([
				'File',
				'Type',
				'Output',
				'Stage',
				'Run',
				'Ticket',
				'Workshop',
				'Size',
				'Date'
			]);
			const row = screen.getAllByRole('row')[1];
			const cells = within(row).getAllByRole('cell');
			expect(cells[0]).toHaveTextContent('plan.md');
			expect(cells[1]).toHaveTextContent('md');
			expect(cells[1]).toHaveTextContent('file');
			expect(cells[2]).toHaveTextContent('plan');
			expect(cells[3]).toHaveTextContent('plan#1');
			expect(within(cells[4]).getByRole('link')).toHaveAttribute('href', '/runs/01RUN0001');
			expect(cells[5]).toHaveTextContent('PROJ-1');
			expect(cells[6]).toHaveTextContent('billing');
			expect(cells[7]).toHaveTextContent('2 KB');
			expect(snapshots).toHaveBeenCalledWith({});
		});

		it('says unknown for a row without a type, names a ticket without a key by its title, and a stage without an attempt bare', async () => {
			snapshots.mockResolvedValue(
				page([
					aSnapshotRow({ type: '', ext: '', ticketKey: '', ticketTitle: 'Write it', attempt: 0 })
				])
			);
			await setup();
			const cells = within(screen.getAllByRole('row')[1]).getAllByRole('cell');
			expect(cells[1]).toHaveTextContent('unknown');
			expect(cells[3]).toHaveTextContent(/^plan$/);
			expect(cells[5]).toHaveTextContent('Write it');
		});

		it('opens a row with the rows loaded', async () => {
			const onopen = vi.fn();
			const rows = [aSnapshotRow(), aSnapshotRow({ id: 'snap-2', filename: 'b.md' })];
			snapshots.mockResolvedValue(page(rows));
			const { props } = await setup({ onopen });
			expect(props.rows).toEqual(rows);
			await userEvent.click(screen.getByRole('button', { name: 'b.md' }));
			expect(onopen).toHaveBeenCalledWith(rows[1], rows);
		});

		it('shows a gone row as gone, and never opens it', async () => {
			const onopen = vi.fn();
			snapshots.mockResolvedValue(page([aSnapshotRow({ stored: false })]));
			await setup({ onopen });
			expect(screen.getByText('gone')).toBeInTheDocument();
			expect(screen.queryByRole('button', { name: 'plan.md' })).not.toBeInTheDocument();
			expect(screen.getAllByRole('row')[1]).toHaveClass('gone');
		});

		it('offers no open without an onopen', async () => {
			await setup();
			expect(screen.queryByRole('button', { name: 'plan.md' })).not.toBeInTheDocument();
			expect(screen.getByText('plan.md')).toBeInTheDocument();
		});
	});

	describe('the states', () => {
		it('shows a skeleton while the first page loads', async () => {
			const d = deferred<SnapshotPage>();
			snapshots.mockReturnValue(d.promise);
			await setup();
			expect(screen.getByLabelText('Loading')).toBeInTheDocument();
			d.resolve(page([aSnapshotRow()]));
			await settled();
			expect(screen.queryByLabelText('Loading')).not.toBeInTheDocument();
			expect(screen.getByText('plan.md')).toBeInTheDocument();
		});

		it('shows a failure, and retries', async () => {
			snapshots.mockRejectedValueOnce(new Error('boom'));
			await setup();
			expect(screen.getByRole('alert')).toHaveTextContent('Could not load the artifacts');
			await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
			await settled();
			expect(snapshots).toHaveBeenCalledTimes(2);
			expect(screen.getByText('plan.md')).toBeInTheDocument();
		});

		it('says when there is nothing yet', async () => {
			snapshots.mockResolvedValue(page([]));
			await setup();
			expect(screen.getByText('No artifacts yet')).toBeInTheDocument();
			expect(screen.queryByRole('button', { name: 'Clear filters' })).not.toBeInTheDocument();
		});

		it('says when nothing matches, and clears the filters but keeps the sort', async () => {
			snapshots.mockResolvedValue(page([]));
			const { props } = await setup({ query: { q: 'x', ext: ['md'], sort: 'size' } });
			expect(screen.getByText('No artifacts match these filters.')).toBeInTheDocument();
			await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
			expect(props.query).toEqual({ sort: 'size', order: undefined });
		});

		it('lists everything with no props at all', async () => {
			render(ArtifactsBrowser, {});
			await settled();
			expect(snapshots).toHaveBeenCalledWith({});
			expect(screen.getByText('plan.md')).toBeInTheDocument();
		});

		it('drops a page that lands after the filters changed', async () => {
			const old = deferred<SnapshotPage>();
			snapshots.mockReturnValueOnce(old.promise);
			const { props } = await setup();
			props.query = { q: 'new' };
			await settled();
			old.resolve(page([aSnapshotRow({ id: 'stale', filename: 'stale.md' })]));
			await settled();
			expect(screen.queryByText('stale.md')).not.toBeInTheDocument();
			expect(screen.getByText('plan.md')).toBeInTheDocument();
		});

		it('drops a failure that lands after the filters changed', async () => {
			const old = deferred<SnapshotPage>();
			snapshots.mockReturnValueOnce(old.promise);
			const { props } = await setup();
			props.query = { q: 'new' };
			await settled();
			old.reject(new Error('late'));
			await settled();
			expect(screen.queryByRole('alert')).not.toBeInTheDocument();
		});
	});

	describe('the filters', () => {
		it('filters by workshop, scoping the run choices and clearing run and ticket', async () => {
			const { props } = await setup({ query: { run: 'r1', ticket: 't9' } });
			expect(runsList).toHaveBeenLastCalledWith(undefined);
			await choose('Workshop', 'billing');
			await settled();
			expect(props.query).toEqual({ project: 'p1', run: undefined, ticket: undefined });
			expect(lastQuery()).toEqual({ project: 'p1', run: undefined, ticket: undefined });
			expect(runsList).toHaveBeenLastCalledWith({ project: 'p1' });
			await choose('Workshop', 'All workshops');
			expect(props.query?.project).toBeUndefined();
		});

		it('filters by run', async () => {
			const { props } = await setup();
			await choose('Run', /Fix the bug/);
			expect(props.query).toEqual({ run: 'r1' });
			await settled();
			expect(lastQuery()).toEqual({ run: 'r1' });
			await choose('Run', /Any run/);
			expect(props.query).toEqual({ run: undefined });
		});

		it('names an untitled run by its short id', async () => {
			await setup();
			await userEvent.click(screen.getByRole('combobox', { name: 'Run' }));
			expect(await screen.findAllByRole('option', { name: /r_r2/ })).not.toHaveLength(0);
		});

		it('filters by ticket, one choice per ticket, by key or title', async () => {
			const { props } = await setup();
			await userEvent.click(screen.getByRole('combobox', { name: 'Ticket' }));
			expect(await optionLabels()).toEqual(['Any ticket', 'PROJ-9', 'Loose']);
			await userEvent.click(screen.getByRole('option', { name: 'PROJ-9' }));
			expect(props.query).toEqual({ ticket: 't9' });
			await choose('Ticket', 'Any ticket');
			expect(props.query).toEqual({ ticket: undefined });
		});

		it('filters by flow, once per flow name', async () => {
			const { props } = await setup();
			await userEvent.click(screen.getByRole('combobox', { name: 'Flow' }));
			expect(await optionLabels()).toEqual(['Any flow', 'build', 'review']);
			await userEvent.click(screen.getByRole('option', { name: 'review' }));
			expect(props.query).toEqual({ flow: 'review' });
			await settled();
			expect(lastQuery()).toEqual({ flow: 'review' });
			await choose('Flow', 'Any flow');
			expect(props.query).toEqual({ flow: undefined });
		});

		const typeField = () => screen.getByRole('button', { name: /^Type:/ });

		it('filters by any number of types, unknown included', async () => {
			const { props } = await setup();
			expect(typeField()).toHaveTextContent('Type: Any type');
			await userEvent.click(typeField());
			await userEvent.click(screen.getByRole('checkbox', { name: 'verdict' }));
			expect(props.query).toEqual({ type: ['verdict'] });
			await userEvent.click(screen.getByRole('checkbox', { name: 'unknown' }));
			expect(props.query).toEqual({ type: ['verdict', 'unknown'] });
			await settled();
			expect(lastQuery()).toEqual({ type: ['verdict', 'unknown'] });
			expect(typeField()).toHaveTextContent('Type: verdict, unknown');
			await userEvent.click(screen.getByRole('checkbox', { name: 'verdict' }));
			expect(props.query).toEqual({ type: ['unknown'] });
			await userEvent.click(screen.getByRole('button', { name: 'Any type' }));
			expect(props.query).toEqual({ type: undefined });
		});

		it('shows every type the query names, and keeps the others on an edit', async () => {
			const { props } = await setup({ query: { type: ['verdict', 'unknown', 'odd_type'] } });
			expect(typeField()).toHaveTextContent('Type: verdict, unknown, odd_type');
			await userEvent.click(typeField());
			expect(screen.getByRole('checkbox', { name: 'verdict' })).toBeChecked();
			expect(screen.getByRole('checkbox', { name: 'unknown' })).toBeChecked();
			expect(screen.getByRole('checkbox', { name: 'odd_type' })).toBeChecked();
			await userEvent.click(screen.getByRole('checkbox', { name: 'file' }));
			expect(props.query).toEqual({ type: ['file', 'verdict', 'unknown', 'odd_type'] });
		});

		it('shows a value the choices lack as itself', async () => {
			await setup({ query: { run: 'r404', flow: 'gone-flow' } });
			expect(screen.getByRole('combobox', { name: 'Run' })).toHaveTextContent('r404');
			expect(screen.getByRole('combobox', { name: 'Flow' })).toHaveTextContent('gone-flow');
		});

		it('filters by kind, outputs by default, never none', async () => {
			const { props } = await setup();
			const outputs = screen.getByRole('checkbox', { name: 'Outputs' });
			expect(outputs).toBeChecked();
			expect(outputs).toBeDisabled();
			await userEvent.click(screen.getByRole('checkbox', { name: 'Logs' }));
			expect(props.query).toEqual({ kind: ['output', 'log'] });
			await settled();
			expect(lastQuery()).toEqual({ kind: ['output', 'log'] });
			expect(outputs).toBeEnabled();
			await userEvent.click(outputs);
			expect(props.query).toEqual({ kind: ['log'] });
			expect(screen.getByRole('checkbox', { name: 'Logs' })).toBeDisabled();
			await userEvent.click(screen.getByRole('checkbox', { name: 'Ping files' }));
			expect(props.query).toEqual({ kind: ['log', 'ping_file'] });
		});

		it('filters by date range', async () => {
			const { props } = await setup();
			await fireEvent.change(screen.getByLabelText('From'), { target: { value: '2026-11-01' } });
			await fireEvent.change(screen.getByLabelText('To'), { target: { value: '2026-11-29' } });
			expect(props.query).toEqual({ from: '2026-11-01', to: '2026-11-29' });
			await settled();
			expect(lastQuery()).toEqual({ from: '2026-11-01', to: '2026-11-29' });
			await fireEvent.change(screen.getByLabelText('From'), { target: { value: '' } });
			expect(props.query?.from).toBeUndefined();
		});

		it('shows a time bound as a time, and edits it as one', async () => {
			const time = '2026-11-01T08:30:15Z';
			const { props } = await setup({ query: { from: time, to: '2026-11-29' } });
			const from = screen.getByLabelText('From');
			expect(from).toHaveAttribute('type', 'datetime-local');
			// The field holds the same instant, in local time.
			expect(fromLocalInput((from as HTMLInputElement).value)).toBe(time);
			expect(screen.getByLabelText('To')).toHaveAttribute('type', 'date');
			expect(lastQuery()).toEqual({ from: time, to: '2026-11-29' });

			const later = toLocalInput('2026-11-02T09:00:00Z');
			await fireEvent.change(from, { target: { value: later } });
			expect(props.query?.from).toBe('2026-11-02T09:00:00Z');
			await fireEvent.change(screen.getByLabelText('From'), { target: { value: '' } });
			expect(props.query?.from).toBeUndefined();
			await tick();
			expect(screen.getByLabelText('From')).toHaveAttribute('type', 'date');
		});

		it('applies typed filters once typing settles', async () => {
			vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
			const { props } = await setup();
			await fireEvent.input(screen.getByRole('searchbox', { name: 'Search artifacts' }), {
				target: { value: 'read' }
			});
			await fireEvent.input(screen.getByRole('searchbox', { name: 'Search artifacts' }), {
				target: { value: 'readme ' }
			});
			await fireEvent.input(screen.getByLabelText('Stage'), { target: { value: ' review' } });
			await fireEvent.input(screen.getByLabelText('Extensions'), {
				target: { value: '.MD, pdf' }
			});
			expect(props.query).toEqual({});
			vi.advanceTimersByTime(300);
			await settled();
			expect(props.query).toEqual({ q: 'readme', stage: 'review', ext: ['md', 'pdf'] });
			expect(lastQuery()).toEqual({ q: 'readme', stage: 'review', ext: ['md', 'pdf'] });
			expect(snapshots).toHaveBeenCalledTimes(2);
			// What was typed stays as typed while the query holds it clean.
			expect(screen.getByRole('searchbox', { name: 'Search artifacts' })).toHaveValue('readme ');

			await fireEvent.input(screen.getByRole('searchbox', { name: 'Search artifacts' }), {
				target: { value: ' ' }
			});
			await fireEvent.input(screen.getByLabelText('Stage'), { target: { value: '' } });
			await fireEvent.input(screen.getByLabelText('Extensions'), { target: { value: ', ' } });
			vi.advanceTimersByTime(300);
			await settled();
			expect(props.query).toEqual({ q: undefined, stage: undefined, ext: undefined });
		});

		it('filters by MIME type prefix once typing settles, and follows the query', async () => {
			vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
			const { props } = await setup();
			const mime = screen.getByLabelText('MIME type');
			await fireEvent.input(mime, { target: { value: ' image/ ' } });
			vi.advanceTimersByTime(300);
			await settled();
			expect(props.query).toEqual({ mime: 'image/' });
			expect(lastQuery()).toEqual({ mime: 'image/' });
			expect(mime).toHaveValue(' image/ ');

			props.query = { mime: 'text/' };
			await settled();
			expect(mime).toHaveValue('text/');
			expect(lastQuery()).toEqual({ mime: 'text/' });

			await fireEvent.input(mime, { target: { value: '' } });
			vi.advanceTimersByTime(300);
			await settled();
			expect(props.query).toEqual({ mime: undefined });
		});

		it('follows a query changed from outside', async () => {
			const { props } = await setup({ query: { q: 'one', stage: 'plan', ext: ['md'] } });
			expect(screen.getByRole('searchbox', { name: 'Search artifacts' })).toHaveValue('one');
			expect(screen.getByLabelText('Stage')).toHaveValue('plan');
			expect(screen.getByLabelText('Extensions')).toHaveValue('md');
			props.query = { q: 'two', stage: 'build', ext: ['pdf', 'png'] };
			await settled();
			expect(screen.getByRole('searchbox', { name: 'Search artifacts' })).toHaveValue('two');
			expect(screen.getByLabelText('Stage')).toHaveValue('build');
			expect(screen.getByLabelText('Extensions')).toHaveValue('pdf, png');
			expect(lastQuery()).toEqual({ q: 'two', stage: 'build', ext: ['pdf', 'png'] });
			props.query = {};
			await settled();
			expect(screen.getByRole('searchbox', { name: 'Search artifacts' })).toHaveValue('');
			expect(screen.getByLabelText('Extensions')).toHaveValue('');
		});

		it('drops typing not yet applied when the query changes from outside', async () => {
			vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
			const { props } = await setup();
			await fireEvent.input(screen.getByRole('searchbox', { name: 'Search artifacts' }), {
				target: { value: 'stale' }
			});
			await fireEvent.input(screen.getByLabelText('Stage'), { target: { value: 'old' } });
			await fireEvent.input(screen.getByLabelText('Extensions'), { target: { value: 'md' } });
			props.query = { run: 'r1' };
			await settled();
			vi.advanceTimersByTime(300);
			await settled();
			expect(props.query).toEqual({ run: 'r1' });
			expect(lastQuery()).toEqual({ run: 'r1' });
			expect(screen.getByRole('searchbox', { name: 'Search artifacts' })).toHaveValue('');
			expect(screen.getByLabelText('Stage')).toHaveValue('');
		});

		it('drops typing not yet applied when the filters are cleared', async () => {
			vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
			snapshots.mockResolvedValue(page([]));
			const { props } = await setup({ query: { q: 'x', sort: 'size' } });
			await fireEvent.input(screen.getByLabelText('Stage'), { target: { value: 'old' } });
			await fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
			await settled();
			vi.advanceTimersByTime(300);
			await settled();
			expect(props.query).toEqual({ sort: 'size', order: undefined });
		});

		it('keeps the choices empty when the runs or workshops fail to load', async () => {
			runsList.mockRejectedValue(new Error('down'));
			projectsList.mockRejectedValue(new Error('down'));
			await setup();
			await userEvent.click(screen.getByRole('combobox', { name: 'Run' }));
			expect(await optionLabels()).toEqual(['Any run']);
			await userEvent.keyboard('{Escape}');
			await userEvent.click(screen.getByRole('combobox', { name: 'Workshop' }));
			expect(await optionLabels()).toContain('All workshops');
		});

		it('ignores runs that land for a workshop no longer in scope', async () => {
			const old = deferred<Run[]>();
			runsList.mockReturnValueOnce(old.promise);
			const { props } = await setup();
			props.query = { project: 'p1' };
			await settled();
			old.resolve([aRun({ id: 'stale', title: 'Stale run' })]);
			await settled();
			await userEvent.click(screen.getByRole('combobox', { name: 'Run' }));
			await screen.findAllByRole('option');
			expect(screen.queryByRole('option', { name: /Stale run/ })).not.toBeInTheDocument();
		});

		it('ignores a run failure for a workshop no longer in scope', async () => {
			const old = deferred<Run[]>();
			runsList.mockReturnValueOnce(old.promise);
			const { props } = await setup();
			props.query = { project: 'p1' };
			await settled();
			old.reject(new Error('late'));
			await settled();
			await userEvent.click(screen.getByRole('combobox', { name: 'Run' }));
			expect(await screen.findByRole('option', { name: /Fix the bug/ })).toBeInTheDocument();
		});
	});

	describe('a fixed workshop', () => {
		it('hides the workshop filter and column, and always sends it', async () => {
			await setup({ project: 'p7', query: { q: 'x' } });
			expect(screen.queryByRole('combobox', { name: 'Workshop' })).not.toBeInTheDocument();
			expect(screen.queryByRole('columnheader', { name: 'Workshop' })).not.toBeInTheDocument();
			expect(lastQuery()).toEqual({ q: 'x', project: 'p7' });
			expect(runsList).toHaveBeenCalledWith({ project: 'p7' });
			expect(projectsList).not.toHaveBeenCalled();
		});
	});

	describe('the sort', () => {
		it('sorts by a column in its default direction, then flips it', async () => {
			const { props } = await setup();
			expect(screen.getByRole('combobox', { name: 'Sort by' })).toHaveTextContent('Date');
			expect(screen.getByRole('button', { name: 'Descending' })).toBeInTheDocument();
			await choose('Sort by', 'Name');
			expect(props.query).toEqual({ sort: 'filename', order: undefined });
			expect(screen.getByRole('button', { name: 'Ascending' })).toBeInTheDocument();
			await userEvent.click(screen.getByRole('button', { name: 'Ascending' }));
			expect(props.query).toEqual({ sort: 'filename', order: 'desc' });
			await settled();
			expect(lastQuery()).toEqual({ sort: 'filename', order: 'desc' });
			await userEvent.click(screen.getByRole('button', { name: 'Descending' }));
			expect(props.query).toEqual({ sort: 'filename', order: 'asc' });
		});
	});

	describe('paging', () => {
		it('appends the next page with the cursor, until the last', async () => {
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'snap-2', filename: 'two.md' })], ''));
			const { props } = await setup({ query: { q: 'x' } });
			await userEvent.click(screen.getByRole('button', { name: 'Load more' }));
			await settled();
			expect(lastQuery()).toEqual({ q: 'x', cursor: 'c2' });
			expect(screen.getByText('plan.md')).toBeInTheDocument();
			expect(screen.getByText('two.md')).toBeInTheDocument();
			expect(props.rows?.map((r) => r.id)).toEqual(['snap-1', 'snap-2']);
			expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument();
		});

		it('loads more on request, once at a time, and says when there is no more', async () => {
			const more = deferred<SnapshotPage>();
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockReturnValueOnce(more.promise);
			const { component } = await setup();
			const a = component.loadMore();
			const b = component.loadMore();
			await tick();
			expect(screen.getByRole('button', { name: 'Load more' })).toBeDisabled();
			more.resolve(page([aSnapshotRow({ id: 'snap-2' })], ''));
			expect(await a).toBe(true);
			expect(await b).toBe(true);
			expect(snapshots).toHaveBeenCalledTimes(2);
			expect(await component.loadMore()).toBe(false);
		});

		it('says nothing more while the first page loads', async () => {
			snapshots.mockReturnValue(new Promise(() => {}));
			const { component } = await setup();
			expect(await component.loadMore()).toBe(false);
		});

		it('shows a failed page, and retries it', async () => {
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockRejectedValueOnce(new Error('boom'))
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'snap-2', filename: 'two.md' })], ''));
			const { component } = await setup();
			expect(await component.loadMore()).toBe(false);
			await settled();
			expect(screen.getByRole('alert')).toHaveTextContent('boom');
			await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
			await settled();
			expect(screen.queryByRole('alert')).not.toBeInTheDocument();
			expect(screen.getByText('two.md')).toBeInTheDocument();
		});

		it('drops a page, or its failure, that lands after the filters changed', async () => {
			const late = deferred<SnapshotPage>();
			const lateFail = deferred<SnapshotPage>();
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockReturnValueOnce(late.promise)
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c3'))
				.mockReturnValueOnce(lateFail.promise);
			const { component, props } = await setup();
			const a = component.loadMore();
			props.query = { q: 'other' };
			await settled();
			late.resolve(page([aSnapshotRow({ id: 'stale', filename: 'stale.md' })], ''));
			expect(await a).toBe(false);
			expect(screen.queryByText('stale.md')).not.toBeInTheDocument();

			const b = component.loadMore();
			props.query = { q: 'third' };
			await settled();
			lateFail.reject(new Error('late'));
			expect(await b).toBe(false);
			await settled();
			expect(screen.queryByRole('alert')).not.toBeInTheDocument();
		});

		it('fetches its own next page while an older list’s page is still in flight', async () => {
			const stale = deferred<SnapshotPage>();
			const fresh = deferred<SnapshotPage>();
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockReturnValueOnce(stale.promise)
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'new-1' })], 'n2'))
				.mockReturnValueOnce(fresh.promise);
			const { component, props } = await setup();
			const a = component.loadMore();
			props.query = { q: 'other' };
			await settled();
			const b = component.loadMore();
			expect(b).not.toBe(a);
			expect(lastQuery()).toEqual({ q: 'other', cursor: 'n2' });

			// The older page lands first: dropped, and this list's still loads.
			stale.resolve(page([aSnapshotRow({ id: 'stale', filename: 'stale.md' })], ''));
			expect(await a).toBe(false);
			await settled();
			expect(screen.getByRole('button', { name: 'Load more' })).toBeDisabled();

			fresh.resolve(page([aSnapshotRow({ id: 'new-2', filename: 'new2.md' })], ''));
			expect(await b).toBe(true);
			await settled();
			expect(props.rows?.map((r) => r.id)).toEqual(['new-1', 'new-2']);
			expect(screen.getByText('new2.md')).toBeInTheDocument();
			expect(screen.queryByText('stale.md')).not.toBeInTheDocument();
		});

		it('drops an older list’s page that lands after this list’s', async () => {
			const stale = deferred<SnapshotPage>();
			snapshots
				.mockResolvedValueOnce(page([aSnapshotRow()], 'c2'))
				.mockReturnValueOnce(stale.promise)
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'new-1' })], 'n2'))
				.mockResolvedValueOnce(page([aSnapshotRow({ id: 'new-2' })], 'n3'));
			const { component, props } = await setup();
			const a = component.loadMore();
			props.query = { q: 'other' };
			await settled();
			expect(await component.loadMore()).toBe(true);
			stale.resolve(page([aSnapshotRow({ id: 'stale' })], ''));
			expect(await a).toBe(false);
			await settled();
			expect(props.rows?.map((r) => r.id)).toEqual(['new-1', 'new-2']);
			expect(screen.getByRole('button', { name: 'Load more' })).toBeEnabled();
		});
	});

	describe('pick mode', () => {
		it('ticks rows into the selection and back out', async () => {
			const rows = [aSnapshotRow(), aSnapshotRow({ id: 'snap-2', filename: 'two.md' })];
			snapshots.mockResolvedValue(page(rows));
			const onopen = vi.fn();
			const { props } = await setup({ mode: 'pick', onopen });
			expect(screen.queryByRole('button', { name: 'plan.md' })).not.toBeInTheDocument();
			await userEvent.click(screen.getByRole('checkbox', { name: 'two.md' }));
			await userEvent.click(screen.getByRole('checkbox', { name: 'plan.md' }));
			expect(props.picked?.map((p) => p.id)).toEqual(['snap-2', 'snap-1']);
			await userEvent.click(screen.getByRole('checkbox', { name: 'two.md' }));
			expect(props.picked?.map((p) => p.id)).toEqual(['snap-1']);
			expect(onopen).not.toHaveBeenCalled();
		});

		it('stops at maxPick, still letting a ticked row go', async () => {
			snapshots.mockResolvedValue(
				page([aSnapshotRow(), aSnapshotRow({ id: 'snap-2', filename: 'two.md' })])
			);
			await setup({ mode: 'pick', maxPick: 1 });
			await userEvent.click(screen.getByRole('checkbox', { name: 'plan.md' }));
			expect(screen.getByRole('checkbox', { name: 'two.md' })).toBeDisabled();
			expect(screen.getByRole('checkbox', { name: 'plan.md' })).toBeEnabled();
		});

		it('never picks a gone row', async () => {
			snapshots.mockResolvedValue(page([aSnapshotRow({ stored: false })]));
			await setup({ mode: 'pick' });
			expect(screen.getByRole('checkbox', { name: 'plan.md' })).toBeDisabled();
		});

		it('keeps the workshop filter, preset by the query, so a scope can widen', async () => {
			const { props } = await setup({ mode: 'pick', query: { project: 'p1' } });
			expect(screen.getByRole('combobox', { name: 'Workshop' })).toHaveTextContent('billing');
			await choose('Workshop', 'All workshops');
			expect(props.query?.project).toBeUndefined();
		});
	});
});
