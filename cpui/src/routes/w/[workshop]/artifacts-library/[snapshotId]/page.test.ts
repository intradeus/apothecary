import { render, screen, waitFor } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { api } from '$lib/api';
import { aSnapshotRow } from '$test/fixtures';
import { settled } from '$test/fixtures/run-components';
import Page from './+page.svelte';

// The route's params and URL as SvelteKit's page state holds them: reactive,
// so the page follows a navigation to another artifact. vi.mock is hoisted
// above the imports, so its factory loads the rune fixture itself.
vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return {
		page: bindable({
			params: { workshop: 'p1', snapshotId: 'a' } as Record<string, string>,
			url: new URL('http://localhost/w/p1/artifacts-library/a')
		})
	};
});
vi.mock('$lib/api', () => ({
	api: {
		files: { snapshots: vi.fn(), snapshotUrl: (id: string) => `/api/snapshots/${id}` }
	}
}));

const snapshots = vi.mocked(api.files.snapshots);
const img = (id: string) =>
	aSnapshotRow({ id, filename: `${id}.png`, path: `out/${id}.png`, mime: 'image/png', ext: 'png' });

/** Where the app is: the URL, and the params SvelteKit parses out of it. */
const at = (path: string) => {
	page.url = new URL(path, 'http://localhost') as typeof page.url;
	const [, , workshop, , snapshotId] = page.url.pathname.split('/');
	page.params = { workshop, snapshotId };
};
const shown = () => screen.getByRole('img').getAttribute('src');

beforeEach(() => {
	vi.mocked(goto)
		.mockReset()
		.mockImplementation(async (url) => at(String(url)));
	snapshots.mockReset().mockResolvedValue({ snapshots: [img('a'), img('b')], next: '' });
});

describe("a workshop's artifact page", () => {
	it("lists the path's workshop, never the query's, and goes back to its tab", async () => {
		at('/w/p1/artifacts-library/b?project=p9&sort=size');
		render(Page);
		await settled();
		await settled();
		expect(snapshots).toHaveBeenCalledWith({ sort: 'size', project: 'p1' });
		expect(shown()).toBe('/api/snapshots/b');
		expect(screen.getByRole('link', { name: /Back to artifacts/ })).toHaveAttribute(
			'href',
			'/w/p1?tab=artifacts&sort=size'
		);
		expect(document.title).toBe('Artifacts');
	});

	it('follows a navigation to another artifact without listing again', async () => {
		at('/w/p1/artifacts-library/a');
		render(Page);
		await settled();
		await settled();
		at('/w/p1/artifacts-library/b');
		await waitFor(() => expect(shown()).toBe('/api/snapshots/b'));
		expect(snapshots).toHaveBeenCalledTimes(1);
	});
});
