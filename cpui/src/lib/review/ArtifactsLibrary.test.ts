import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { api } from '$lib/api';
import type { SnapshotPage, SnapshotRow } from '$lib/domain';
import { aSnapshotRow } from '$test/fixtures';
import { choose } from '$test/fixtures/app.svelte';
import { settled } from '$test/fixtures/run-components';
import ArtifactsLibrary from './ArtifactsLibrary.svelte';

// A reactive page, so the component sees the URL a navigation lands on (a
// hoisted mock factory can only reach the helper by a dynamic import).
vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return { page: bindable({ url: new URL('http://localhost/artifacts') }) };
});

vi.mock('$lib/api', () => ({
	api: {
		files: { snapshots: vi.fn() },
		runs: { list: vi.fn(async () => []) },
		projects: { list: vi.fn(async () => []) }
	}
}));

const snapshots = vi.mocked(api.files.snapshots);
const navigate = vi.mocked(goto);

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
});

describe('ArtifactsLibrary', () => {
	it('lists the artifacts the URL filters, and leaves the URL alone', async () => {
		await setup('/artifacts-library?ext=png&sort=size');
		expect(snapshots).toHaveBeenCalledWith({ ext: ['png'], sort: 'size' });
		expect(screen.getByText('a.png')).toBeInTheDocument();
		expect(navigate).not.toHaveBeenCalled();
	});

	it('links each artifact to its own page, with the filters, and never shows a viewer', async () => {
		await setup('/artifacts-library?ext=png&sort=size');
		expect(screen.getByRole('link', { name: 'a.png' })).toHaveAttribute(
			'href',
			'/artifacts-library/a?ext=png&sort=size'
		);
		expect(screen.queryByRole('link', { name: 'gone.png' })).not.toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'Next artifact' })).not.toBeInTheDocument();
		expect(screen.queryByRole('img')).not.toBeInTheDocument();
	});

	it('takes an old ?open= link on to the artifact’s page, once', async () => {
		await setup('/artifacts-library?sort=size&open=b');
		expect(navigate).toHaveBeenCalledTimes(1);
		expect(navigate).toHaveBeenLastCalledWith('/artifacts-library/b?sort=size', {
			replaceState: true,
			keepFocus: true,
			noScroll: true
		});
	});

	it('writes a changed filter into the URL', async () => {
		await setup('/artifacts-library');
		await choose('Sort by', 'Name');
		await settled();
		expect(lastUrl()).toBe('/artifacts-library?sort=filename');
		expect(navigate).toHaveBeenLastCalledWith('/artifacts-library?sort=filename', {
			replaceState: true,
			keepFocus: true,
			noScroll: true
		});
		expect(snapshots).toHaveBeenLastCalledWith({ sort: 'filename', order: undefined });
	});

	it('follows the URL when it changes from outside', async () => {
		await setup('/artifacts-library');
		at('/artifacts-library?ext=pdf');
		await settled();
		expect(snapshots).toHaveBeenLastCalledWith({ ext: ['pdf'] });
	});

	it('filters by MIME type from the URL, and writes it back', async () => {
		await setup('/artifacts-library?mime=image%2F');
		expect(snapshots).toHaveBeenLastCalledWith({ mime: 'image/' });
		expect(screen.getByLabelText('MIME type')).toHaveValue('image/');
		await choose('Sort by', 'Name');
		await settled();
		expect(lastUrl()).toBe('/artifacts-library?mime=image%2F&sort=filename');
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
			expect(screen.getByRole('link', { name: 'a.png' })).toHaveAttribute(
				'href',
				'/w/p1/artifacts-library/a?sort=size'
			);
		});

		it('takes an old ?open= link on to the artifact’s page through the workshop', async () => {
			await setup('/w/p1?tab=artifacts&ext=png&open=b', 'p1');
			expect(navigate).toHaveBeenCalledTimes(1);
			expect(lastUrl()).toBe('/w/p1/artifacts-library/b?ext=png');
		});
	});
});
