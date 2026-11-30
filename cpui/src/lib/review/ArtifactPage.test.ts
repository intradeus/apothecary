import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import { prefs } from '$lib/app/prefs.svelte';
import type { SnapshotPage, SnapshotRow } from '$lib/domain';
import { aProject, aSnapshotRow } from '$test/fixtures';
import { bound, settled } from '$test/fixtures/run-components';
import { deferred } from '$test/helpers';
import ArtifactPage from './ArtifactPage.svelte';

// A reactive page, so the component sees the URL a navigation lands on (a
// hoisted mock factory can only reach the helper by a dynamic import).
vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return { page: bindable({ url: new URL('http://localhost/artifacts-library/a') }) };
});

vi.mock('$lib/api', () => ({
	api: {
		files: {
			snapshots: vi.fn(),
			snapshotUrl: (id: string, download = false) =>
				`/api/snapshots/${id}${download ? '?download=1' : ''}`
		}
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
const md = (id: string) =>
	aSnapshotRow({
		id,
		filename: `${id}.md`,
		path: `out/${id}.md`,
		mime: 'text/markdown',
		ext: 'md',
		runId: `run-${id}`
	});
const A = img('a');
const B = img('b');
const GONE = img('gone', { stored: false });
const C = img('c');
const page1 = (rows: SnapshotRow[], next = ''): SnapshotPage => ({ snapshots: rows, next });

let props: { id: string; project?: string };
/** Where the app is: the URL, and the id the route hands the page. */
const at = (path: string) => {
	page.url = new URL(path, 'http://localhost') as typeof page.url;
	if (props) props.id = page.url.pathname.split('/').pop()!;
};
const lastUrl = () => navigate.mock.calls.at(-1)?.[0];
const shown = () => screen.getByRole('img').getAttribute('src');
const missing = () => screen.queryByText('This artifact can’t be shown');

async function setup(path: string, project?: string) {
	props = bound({ id: '', ...(project ? { project } : {}) });
	at(path);
	const view = render(ArtifactPage, { props });
	await settled();
	await settled();
	return view;
}

beforeEach(() => {
	navigate.mockReset().mockImplementation(async (url) => at(String(url)));
	snapshots.mockReset().mockResolvedValue(page1([A, B, GONE, C]));
	prefs.setFileLayout('list');
	fleet.projects = [aProject({ id: 'p1', name: 'billing' })];
});

describe('ArtifactPage', () => {
	describe('viewing', () => {
		it('shows the artifact the URL names, read-only, under its name', async () => {
			await setup('/artifacts-library/b');
			expect(snapshots).toHaveBeenCalledWith({});
			expect(shown()).toBe('/api/snapshots/b');
			expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('b.png');
			expect(document.querySelector('textarea')).toBeNull();
			expect(screen.queryByText(/comment/i)).not.toBeInTheDocument();
			expect(navigate).not.toHaveBeenCalled();
		});

		it('offers the download, the run, and the way back to the filtered list', async () => {
			await setup('/artifacts-library/b?ext=png&sort=size');
			expect(snapshots).toHaveBeenCalledWith({ ext: ['png'], sort: 'size' });
			expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute(
				'href',
				'/api/snapshots/b?download=1'
			);
			expect(screen.getByRole('link', { name: 'Open its run' })).toHaveAttribute(
				'href',
				'/runs/run-b'
			);
			expect(screen.getByRole('link', { name: /Back to artifacts/ })).toHaveAttribute(
				'href',
				'/artifacts-library?ext=png&sort=size'
			);
			const crumbs = screen.getByRole('navigation', { name: /breadcrumb/i });
			expect(within(crumbs).getByRole('link', { name: 'Artifacts' })).toHaveAttribute(
				'href',
				'/artifacts-library?ext=png&sort=size'
			);
			expect(crumbs).toHaveTextContent('b.png');
		});

		it('lists through a workshop, and goes back to its tab', async () => {
			await setup('/w/p1/artifacts-library/b?project=p9&sort=size', 'p1');
			expect(snapshots).toHaveBeenCalledWith({ sort: 'size', project: 'p1' });
			expect(shown()).toBe('/api/snapshots/b');
			expect(screen.getByRole('link', { name: /Back to artifacts/ })).toHaveAttribute(
				'href',
				'/w/p1?tab=artifacts&sort=size'
			);
			const crumbs = screen.getByRole('navigation', { name: /breadcrumb/i });
			expect(within(crumbs).getByRole('link', { name: 'billing' })).toHaveAttribute(
				'href',
				'/w/p1'
			);
			await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
			expect(lastUrl()).toBe('/w/p1/artifacts-library/c?sort=size');
		});
	});

	describe('previous and next', () => {
		it('walks the listed artifacts past the gone ones, in one history entry', async () => {
			await setup('/artifacts-library/a');
			expect(screen.getByRole('button', { name: 'Previous artifact' })).toBeDisabled();
			await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
			expect(navigate).toHaveBeenLastCalledWith('/artifacts-library/b', {
				replaceState: true,
				keepFocus: true,
				noScroll: true
			});
			await settled();
			expect(shown()).toBe('/api/snapshots/b');
			await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
			expect(lastUrl()).toBe('/artifacts-library/c');
			await settled();
			expect(shown()).toBe('/api/snapshots/c');
			await userEvent.click(screen.getByRole('button', { name: 'Previous artifact' }));
			expect(lastUrl()).toBe('/artifacts-library/b');
		});

		it('loads the next page at the end of the loaded artifacts, and stops at the last', async () => {
			snapshots.mockResolvedValueOnce(page1([A, B], 'c2')).mockResolvedValueOnce(page1([C], ''));
			await setup('/artifacts-library/b?ext=png');
			await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
			await settled();
			expect(snapshots).toHaveBeenLastCalledWith({ ext: ['png'], cursor: 'c2' });
			expect(lastUrl()).toBe('/artifacts-library/c?ext=png');
			await settled();
			expect(shown()).toBe('/api/snapshots/c');
			expect(screen.getByRole('button', { name: 'Next artifact' })).toBeDisabled();
		});

		it('loads on past pages with nothing to open to the next stored artifact', async () => {
			snapshots
				.mockResolvedValueOnce(page1([A, B], 'c2'))
				.mockResolvedValueOnce(page1([GONE], 'c3'))
				.mockResolvedValueOnce(page1([], 'c4'))
				.mockResolvedValueOnce(page1([C], ''));
			await setup('/artifacts-library/b');
			await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
			await settled();
			expect(snapshots).toHaveBeenCalledTimes(4);
			expect(snapshots).toHaveBeenLastCalledWith({ cursor: 'c4' });
			expect(lastUrl()).toBe('/artifacts-library/c');
			await settled();
			expect(shown()).toBe('/api/snapshots/c');
		});

		it('stays on the last stored artifact when the list ends in gone ones', async () => {
			snapshots.mockResolvedValueOnce(page1([A, B], 'c2')).mockResolvedValueOnce(page1([GONE], ''));
			await setup('/artifacts-library/b');
			await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
			await settled();
			expect(navigate).not.toHaveBeenCalled();
			expect(shown()).toBe('/api/snapshots/b');
			expect(screen.getByRole('button', { name: 'Next artifact' })).toBeDisabled();
		});

		it('stays put when the next page fails, and tries it again', async () => {
			snapshots
				.mockResolvedValueOnce(page1([A, B], 'c2'))
				.mockRejectedValueOnce(new Error('boom'))
				.mockResolvedValueOnce(page1([C], ''));
			await setup('/artifacts-library/b');
			await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
			await settled();
			expect(navigate).not.toHaveBeenCalled();
			expect(shown()).toBe('/api/snapshots/b');
			await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
			await settled();
			expect(lastUrl()).toBe('/artifacts-library/c');
		});

		it('moves the URL when the viewer steps by itself', async () => {
			await setup('/artifacts-library/a');
			const files = screen.getByRole('navigation', { name: 'Files under review' });
			await userEvent.click(within(files).getByRole('button', { name: /b\.png/ }));
			await settled();
			expect(lastUrl()).toBe('/artifacts-library/b');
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
			await setup('/artifacts-library/t1');
			// The link moves on to t2, then the next page lands while the first
			// viewer still reads t1: a second viewer, opened on t2, ready first.
			at('/artifacts-library/t2');
			await settled();
			await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
			await settled();
			await settled();
			slow.resolve(new Response('# t1\n'));
			await settled();
			await settled();
			const files = screen.getByRole('navigation', { name: 'Files under review' });
			await userEvent.click(within(files).getByRole('button', { name: /t1\.md/ }));
			await settled();
			expect(lastUrl()).toBe('/artifacts-library/t1');
		});

		it('reads only the artifact opened, and nothing again when the next page loads', async () => {
			const rows = Array.from({ length: 50 }, (_, i) => md(`t${i}`));
			snapshots
				.mockResolvedValueOnce(page1(rows, 'c2'))
				.mockResolvedValueOnce(page1([md('t50')], ''));
			const fetched = vi
				.spyOn(globalThis, 'fetch')
				.mockImplementation(async (url) => new Response(`# ${String(url).split('/').pop()}\n`));
			await setup('/artifacts-library/t49');
			await settled();
			expect(fetched.mock.calls.map(([u]) => String(u))).toEqual(['/api/snapshots/t49']);

			await userEvent.click(screen.getByRole('button', { name: 'Next artifact' }));
			await settled();
			await settled();
			expect(lastUrl()).toBe('/artifacts-library/t50');
			expect(fetched.mock.calls.map(([u]) => String(u))).toEqual([
				'/api/snapshots/t49',
				'/api/snapshots/t50'
			]);
		});
	});

	describe('finding the artifact', () => {
		it('loads on until the artifact is listed, then shows it', async () => {
			snapshots
				.mockResolvedValueOnce(page1([A], 'c2'))
				.mockResolvedValueOnce(page1([B], 'c3'))
				.mockResolvedValueOnce(page1([C], ''));
			await setup('/artifacts-library/b');
			await settled();
			expect(snapshots).toHaveBeenCalledTimes(2);
			expect(snapshots).toHaveBeenLastCalledWith({ cursor: 'c2' });
			expect(shown()).toBe('/api/snapshots/b');
		});

		it('loads on as far as the list holds it', async () => {
			const deep = Array.from({ length: 30 }, (_, i) => img(`p${i}`));
			let n = 0;
			snapshots.mockImplementation(async () => page1([deep[n]], ++n < deep.length ? `c${n}` : ''));
			await setup('/artifacts-library/p24');
			await waitFor(() => expect(shown()).toBe('/api/snapshots/p24'));
			expect(snapshots).toHaveBeenCalledTimes(25);
		});

		it('says it can’t be shown when the list ends without it', async () => {
			snapshots.mockResolvedValueOnce(page1([A], 'c2')).mockResolvedValueOnce(page1([B], ''));
			await setup('/artifacts-library/nowhere?ext=png');
			await settled();
			expect(snapshots).toHaveBeenCalledTimes(2);
			expect(missing()).toBeInTheDocument();
			expect(screen.queryByRole('img')).not.toBeInTheDocument();
			const back = screen.getAllByRole('link', { name: /Back to artifacts/ });
			expect(back.map((l) => l.getAttribute('href'))).toEqual([
				'/artifacts-library?ext=png',
				'/artifacts-library?ext=png'
			]);
		});

		it('says a gone artifact can’t be shown', async () => {
			await setup('/artifacts-library/gone');
			expect(missing()).toBeInTheDocument();
			expect(snapshots).toHaveBeenCalledTimes(1);
		});

		it('stops looking when the id moves on', async () => {
			let n = 0;
			snapshots.mockImplementation(async () => page1([img(`p${n}`)], `c${++n}`));
			await setup('/artifacts-library/nowhere');
			at('/artifacts-library/p0');
			await settled();
			const calls = snapshots.mock.calls.length;
			for (let i = 0; i < 5; i++) await settled();
			expect(snapshots).toHaveBeenCalledTimes(calls);
			expect(shown()).toBe('/api/snapshots/p0');
		});

		it('shows a skeleton while the list loads', async () => {
			snapshots.mockReturnValue(new Promise(() => {}));
			await setup('/artifacts-library/a');
			expect(screen.getByLabelText('Loading')).toBeInTheDocument();
			expect(missing()).not.toBeInTheDocument();
		});
	});

	describe('errors', () => {
		it('shows a failed list, and retries it', async () => {
			snapshots.mockRejectedValueOnce(new Error('boom'));
			await setup('/artifacts-library/a');
			expect(screen.getByRole('alert')).toHaveTextContent('boom');
			await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
			await settled();
			expect(shown()).toBe('/api/snapshots/a');
		});

		it('shows a page that failed while looking, and looks on after a retry', async () => {
			snapshots
				.mockResolvedValueOnce(page1([A], 'c2'))
				.mockRejectedValueOnce(new Error('boom'))
				.mockResolvedValueOnce(page1([B], ''));
			await setup('/artifacts-library/b');
			await settled();
			expect(screen.getByRole('alert')).toHaveTextContent('boom');
			expect(missing()).not.toBeInTheDocument();
			await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
			await settled();
			expect(shown()).toBe('/api/snapshots/b');
		});
	});
});
