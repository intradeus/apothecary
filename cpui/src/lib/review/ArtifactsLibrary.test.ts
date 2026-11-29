import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { api } from '$lib/api';
import { prefs } from '$lib/app/prefs.svelte';
import type { SnapshotPage, SnapshotRow } from '$lib/domain';
import { aSnapshotRow } from '$test/fixtures';
import { choose } from '$test/fixtures/app.svelte';
import { settled } from '$test/fixtures/run-components';
import { deferred } from '$test/helpers';
import ArtifactsLibrary from './ArtifactsLibrary.svelte';

// A reactive page, so the component sees the URL a navigation lands on (a
// hoisted mock factory can only reach the helper by a dynamic import).
vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return { page: bindable({ url: new URL('http://localhost/artifacts') }) };
});

vi.mock('$lib/api', () => ({
	api: {
		files: {
			snapshots: vi.fn(),
			snapshotUrl: (id: string, download = false) =>
				`/api/snapshots/${id}${download ? '?download=1' : ''}`
		},
		runs: { list: vi.fn(async () => []) },
		projects: { list: vi.fn(async () => []) }
	}
}));

const snapshots = vi.mocked(api.files.snapshots);
const navigate = vi.mocked(goto);

// Images: the viewer shows them without reading their bytes.
const img = (id: string, over: Partial<SnapshotRow> = {}) =>
	aSnapshotRow({
		id,
		filename: `${id}.png`,
		path: `out/${id}.png`,
		mime: 'image/png',
		ext: 'png',
		runId: `run-${id}`,
		...over
	});
const A = img('a');
const B = img('b');
const GONE = img('gone', { stored: false });
const C = img('c');
const page1 = (rows: SnapshotRow[], next = ''): SnapshotPage => ({ snapshots: rows, next });

const at = (path: string) => {
	page.url = new URL(path, 'http://localhost') as typeof page.url;
};
const lastUrl = () => navigate.mock.calls.at(-1)?.[0];
const viewer = () => screen.queryByRole('button', { name: 'Close the viewer' });

async function setup(path = '/artifacts-library', project?: string) {
	at(path);
	const view = render(ArtifactsLibrary, project ? { project } : {});
	await settled();
	await settled();
	return view;
}

beforeEach(() => {
	navigate.mockReset().mockImplementation(async (url) => at(String(url)));
	snapshots.mockReset().mockResolvedValue(page1([A, B, GONE, C]));
	prefs.setFileLayout('list');
});

describe('ArtifactsLibrary', () => {
	it('lists the artifacts the URL filters, with no viewer until one is opened', async () => {
		await setup('/artifacts-library?ext=png&sort=size');
		expect(snapshots).toHaveBeenCalledWith({ ext: ['png'], sort: 'size' });
		expect(viewer()).not.toBeInTheDocument();
		expect(navigate).not.toHaveBeenCalled();
	});

	it('opens the viewer on the artifact ?open= names, read-only', async () => {
		await setup('/artifacts-library?open=b');
		expect(viewer()).toBeInTheDocument();
		expect(screen.getByRole('img')).toHaveAttribute('src', '/api/snapshots/b');
		expect(document.querySelector('textarea')).toBeNull();
		expect(screen.queryByText(/comment/i)).not.toBeInTheDocument();
	});

	it('offers the download and the run', async () => {
		await setup('/artifacts-library?open=b');
		expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute(
			'href',
			'/api/snapshots/b?download=1'
		);
		expect(screen.getByRole('link', { name: 'Open its run' })).toHaveAttribute(
			'href',
			'/runs/run-b'
		);
	});

	it('opens a row into the URL, and closes it again', async () => {
		await setup();
		await userEvent.click(screen.getByRole('button', { name: 'a.png' }));
		expect(lastUrl()).toBe('/artifacts-library?open=a');
		expect(navigate).toHaveBeenLastCalledWith('/artifacts-library?open=a', {
			replaceState: true,
			keepFocus: true,
			noScroll: true
		});
		await settled();
		expect(viewer()).toBeInTheDocument();
		await userEvent.click(viewer()!);
		expect(lastUrl()).toBe('/artifacts-library');
		await settled();
		expect(viewer()).not.toBeInTheDocument();
	});

	it('never opens a gone artifact', async () => {
		await setup('/artifacts-library?open=gone');
		expect(viewer()).not.toBeInTheDocument();
	});

	it('walks the listed artifacts, past the gone ones', async () => {
		await setup('/artifacts-library?open=a');
		const prev = screen.getByRole('button', { name: 'Previous artifact' });
		expect(prev).toBeDisabled();
		await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
		expect(lastUrl()).toBe('/artifacts-library?open=b');
		await settled();
		expect(screen.getByRole('img')).toHaveAttribute('src', '/api/snapshots/b');
		await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
		expect(lastUrl()).toBe('/artifacts-library?open=c');
		await settled();
		expect(screen.getByRole('img')).toHaveAttribute('src', '/api/snapshots/c');
		await userEvent.click(screen.getByRole('button', { name: 'Previous artifact' }));
		expect(lastUrl()).toBe('/artifacts-library?open=b');
	});

	it('loads the next page at the end of the loaded artifacts', async () => {
		snapshots.mockResolvedValueOnce(page1([A, B], 'c2')).mockResolvedValueOnce(page1([C], ''));
		await setup('/artifacts-library?open=b');
		await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
		await settled();
		expect(snapshots).toHaveBeenLastCalledWith({ cursor: 'c2' });
		expect(lastUrl()).toBe('/artifacts-library?open=c');
		await settled();
		expect(screen.getByRole('img')).toHaveAttribute('src', '/api/snapshots/c');
		// The last of the last page: nothing more to load, so next stops.
		await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
		await settled();
		expect(lastUrl()).toBe('/artifacts-library?open=c');
		expect(screen.getByRole('button', { name: 'Next artifact' })).toBeDisabled();
	});

	it('loads on until the artifact ?open= names is listed, then opens it', async () => {
		snapshots
			.mockResolvedValueOnce(page1([A], 'c2'))
			.mockResolvedValueOnce(page1([B], 'c3'))
			.mockResolvedValueOnce(page1([C], ''));
		await setup('/artifacts-library?open=b');
		await settled();
		expect(snapshots).toHaveBeenCalledTimes(2);
		expect(snapshots).toHaveBeenLastCalledWith({ cursor: 'c2' });
		expect(viewer()).toBeInTheDocument();
		expect(screen.getByRole('img')).toHaveAttribute('src', '/api/snapshots/b');
	});

	it('stops looking for an artifact that is nowhere when the list ends', async () => {
		snapshots.mockResolvedValueOnce(page1([A], 'c2')).mockResolvedValueOnce(page1([B], ''));
		await setup('/artifacts-library?open=nowhere');
		await settled();
		expect(snapshots).toHaveBeenCalledTimes(2);
		expect(viewer()).not.toBeInTheDocument();
	});

	it('loads on as far as the list holds the artifact ?open= names', async () => {
		const deep = Array.from({ length: 30 }, (_, i) => img(`p${i}`));
		let n = 0;
		snapshots.mockImplementation(async () => page1([deep[n]], ++n < deep.length ? `c${n}` : ''));
		await setup('/artifacts-library?open=p24');
		await waitFor(() =>
			expect(screen.getByRole('img')).toHaveAttribute('src', '/api/snapshots/p24')
		);
		expect(snapshots).toHaveBeenCalledTimes(25);
	});

	it('stops looking when the link moves on', async () => {
		let n = 0;
		snapshots.mockImplementation(async () => page1([img(`p${n}`)], `c${++n}`));
		await setup('/artifacts-library?open=nowhere');
		at('/artifacts-library');
		await settled();
		const calls = snapshots.mock.calls.length;
		for (let i = 0; i < 5; i++) await settled();
		expect(snapshots).toHaveBeenCalledTimes(calls);
	});

	it('looks again through a list a filter loads anew', async () => {
		snapshots
			.mockResolvedValueOnce(page1([A], ''))
			.mockResolvedValueOnce(page1([B], 'c2'))
			.mockResolvedValueOnce(page1([C], ''));
		await setup('/artifacts-library?open=c');
		expect(viewer()).not.toBeInTheDocument();
		await choose('Sort by', 'Name');
		await waitFor(() => expect(screen.getByRole('img')).toHaveAttribute('src', '/api/snapshots/c'));
		expect(snapshots).toHaveBeenLastCalledWith({ sort: 'filename', cursor: 'c2' });
	});

	it('moves the URL when the viewer steps by itself', async () => {
		await setup('/artifacts-library?open=a');
		const files = screen.getByRole('navigation', { name: 'Files under review' });
		await userEvent.click(within(files).getByRole('button', { name: /b\.png/ }));
		await settled();
		expect(lastUrl()).toBe('/artifacts-library?open=b');
	});

	const md = (id: string) =>
		aSnapshotRow({
			id,
			filename: `${id}.md`,
			path: `out/${id}.md`,
			mime: 'text/markdown',
			ext: 'md',
			runId: `run-${id}`
		});

	it('keeps the URL in step when an older viewer finishes loading after a newer one', async () => {
		snapshots
			.mockResolvedValueOnce(page1([md('t1'), md('t2')], 'c2'))
			.mockResolvedValueOnce(page1([md('t3')], ''));
		// The first viewer's first read hangs; every later read answers at once.
		const slow = deferred<Response>();
		let reads = 0;
		vi.spyOn(globalThis, 'fetch').mockImplementation(async (url) =>
			reads++ === 0 ? slow.promise : new Response(`# ${String(url).split('/').pop()}\n`)
		);
		await setup('/artifacts-library?open=t1');
		// The link moves on to t2, then the next page lands while the first
		// viewer still reads t1: a second viewer, opened on t2, ready first.
		at('/artifacts-library?open=t2');
		await settled();
		await userEvent.click(screen.getByRole('button', { name: 'Load more' }));
		await settled();
		await settled();
		slow.resolve(new Response('# t1\n'));
		await settled();
		await settled();
		const files = screen.getByRole('navigation', { name: 'Files under review' });
		await userEvent.click(within(files).getByRole('button', { name: /t3\.md/ }));
		await settled();
		expect(lastUrl()).toBe('/artifacts-library?open=t3');
	});

	it('reads only the artifact opened, and nothing again when the next page loads', async () => {
		const rows = Array.from({ length: 50 }, (_, i) => md(`t${i}`));
		snapshots
			.mockResolvedValueOnce(page1(rows, 'c2'))
			.mockResolvedValueOnce(page1([md('t50')], ''));
		const fetched = vi
			.spyOn(globalThis, 'fetch')
			.mockImplementation(async (url) => new Response(`# ${String(url).split('/').pop()}\n`));
		await setup('/artifacts-library?open=t1');
		await settled();
		expect(fetched.mock.calls.map(([u]) => String(u))).toEqual(['/api/snapshots/t1']);

		await userEvent.click(screen.getByRole('button', { name: 'Load more' }));
		await settled();
		await settled();
		expect(screen.getByRole('heading', { name: 't1' })).toBeInTheDocument();
		expect(fetched.mock.calls.map(([u]) => String(u))).toEqual(['/api/snapshots/t1']);
	});

	it('writes a changed filter into the URL, keeping the open artifact', async () => {
		await setup('/artifacts-library?open=a');
		await choose('Sort by', 'Name');
		await settled();
		expect(lastUrl()).toBe('/artifacts-library?sort=filename&open=a');
		expect(snapshots).toHaveBeenLastCalledWith({ sort: 'filename', order: undefined });
	});

	it('follows the URL when it changes from outside', async () => {
		await setup('/artifacts-library');
		at('/artifacts-library?ext=pdf');
		await settled();
		expect(snapshots).toHaveBeenLastCalledWith({ ext: ['pdf'] });
	});

	it('filters by MIME type from the URL, and writes it back', async () => {
		await setup('/artifacts-library?mime=image%2F&open=a');
		expect(snapshots).toHaveBeenLastCalledWith({ mime: 'image/' });
		expect(screen.getByLabelText('MIME type')).toHaveValue('image/');
		await choose('Sort by', 'Name');
		await settled();
		expect(lastUrl()).toBe('/artifacts-library?mime=image%2F&sort=filename&open=a');
	});

	it('keeps every type a link names, through an edit and back into the URL', async () => {
		await setup('/artifacts-library?type=verdict,unknown');
		expect(snapshots).toHaveBeenLastCalledWith({ type: ['verdict', 'unknown'] });
		const field = screen.getByRole('button', { name: /^Type:/ });
		expect(field).toHaveTextContent('Type: verdict, unknown');
		await userEvent.click(field);
		await userEvent.click(screen.getByRole('checkbox', { name: 'file' }));
		await settled();
		expect(lastUrl()).toBe('/artifacts-library?type=file,verdict,unknown');
		expect(snapshots).toHaveBeenLastCalledWith({ type: ['file', 'verdict', 'unknown'] });
	});

	it('keeps a time range a link names, and writes it back', async () => {
		await setup('/artifacts-library?from=2026-11-01T08%3A30%3A00%2B02%3A00&to=2026-11-29');
		expect(snapshots).toHaveBeenLastCalledWith({
			from: '2026-11-01T08:30:00+02:00',
			to: '2026-11-29'
		});
		expect(screen.getByLabelText('From')).toHaveAttribute('type', 'datetime-local');
		await choose('Sort by', 'Name');
		await settled();
		expect(lastUrl()).toBe(
			'/artifacts-library?from=2026-11-01T08%3A30%3A00%2B02%3A00&to=2026-11-29&sort=filename'
		);
	});

	describe('on a workshop tab', () => {
		it('keeps the tab, sends the workshop, and never writes it into the URL', async () => {
			await setup('/w/p1?tab=artifacts&project=p9', 'p1');
			expect(snapshots).toHaveBeenLastCalledWith({ project: 'p1' });
			await choose('Sort by', 'Size');
			await settled();
			expect(lastUrl()).toBe('/w/p1?tab=artifacts&sort=size');
			await userEvent.click(screen.getByRole('button', { name: 'a.png' }));
			expect(lastUrl()).toBe('/w/p1?tab=artifacts&sort=size&open=a');
		});
	});
});
