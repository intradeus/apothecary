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
			params: { snapshotId: 'a' } as Record<string, string>,
			url: new URL('http://localhost/artifacts-library/a')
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

/** Where the app is: the URL, and the id SvelteKit parses out of it. */
const at = (path: string) => {
	page.url = new URL(path, 'http://localhost') as typeof page.url;
	page.params = { snapshotId: page.url.pathname.split('/').pop()! };
};
const shown = () => screen.getByRole('img').getAttribute('src');

beforeEach(() => {
	vi.mocked(goto)
		.mockReset()
		.mockImplementation(async (url) => at(String(url)));
	snapshots.mockReset().mockResolvedValue({ snapshots: [img('a'), img('b')], next: '' });
});

describe('the artifact page', () => {
	it('shows the artifact its path names, in the list its query names, under the title', async () => {
		at('/artifacts-library/b?ext=png');
		render(Page);
		await settled();
		await settled();
		expect(snapshots).toHaveBeenCalledWith({ ext: ['png'] });
		expect(shown()).toBe('/api/snapshots/b');
		expect(document.title).toBe('Artifacts');
	});

	it('follows a navigation to another artifact without listing again', async () => {
		at('/artifacts-library/a');
		render(Page);
		await settled();
		await settled();
		expect(shown()).toBe('/api/snapshots/a');
		at('/artifacts-library/b');
		await waitFor(() => expect(shown()).toBe('/api/snapshots/b'));
		expect(snapshots).toHaveBeenCalledTimes(1);
	});
});
