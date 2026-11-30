import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import { confirmState } from '$lib/ui/confirm.svelte';
import { aProject, aRun, aViewerProject } from '$test/fixtures';
import { confirmed } from '$test/fixtures/app.svelte';
import Page from './+page.svelte';

// The route's URL as SvelteKit's page state holds it. vi.mock is hoisted above
// the imports, so its factory loads the rune fixture itself.
vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return { page: bindable({ params: {}, url: new URL('http://localhost/runs') }) };
});
vi.mock('$lib/api', () => ({ api: { runs: { archive: vi.fn() } } }));

const ARCHIVED = '2026-10-31T12:00:00Z';
// p1 and p3 are the person's to operate; p2 only to look at.
const runs = [
	aRun({ id: 'done', projectId: 'p1', state: 'completed', title: 'Ship the cart' }),
	aRun({ id: 'broke', projectId: 'p1', state: 'failed', title: 'Fix the login' }),
	aRun({ id: 'filed', projectId: 'p1', state: 'completed', archivedAt: ARCHIVED }),
	aRun({ id: 'going', projectId: 'p1', state: 'running' }),
	aRun({ id: 'theirs', projectId: 'p2', state: 'completed' }),
	aRun({ id: 'other', projectId: 'p3', state: 'abandoned', title: 'Tidy the docs' })
];
const archiveAll = () => screen.queryByRole('button', { name: /Archive all/ });

function visit(query: string) {
	page.url.search = query;
	render(Page);
}

beforeEach(() => {
	fleet.projects = [
		aProject({ id: 'p1', name: 'shop' }),
		aViewerProject({ id: 'p2', name: 'theirs' }),
		aProject({ id: 'p3', name: 'docs' })
	];
	fleet.runs = runs;
	fleet.updatedAt = 1;
	confirmState.current = null;
	vi.spyOn(fleet, 'refresh').mockResolvedValue();
	vi.mocked(api.runs.archive).mockResolvedValue(undefined as never);
});
afterEach(() => {
	fleet.projects = [];
	fleet.runs = [];
	fleet.updatedAt = null;
});

describe('the runs page: Archive all', () => {
	it('is not on the Active tab', () => {
		visit('');
		expect(archiveAll()).not.toBeInTheDocument();
	});

	it('counts the finished runs shown that are not archived and may be operated', () => {
		visit('?tab=finished');
		expect(archiveAll()).toHaveTextContent('Archive all (3)');
	});

	it('archives exactly those, once confirmed', async () => {
		visit('?tab=finished');
		await userEvent.click(archiveAll()!);
		await confirmed(true);
		await vi.waitFor(() => expect(fleet.refresh).toHaveBeenCalledOnce());
		expect(
			vi
				.mocked(api.runs.archive)
				.mock.calls.map(([id]) => id)
				.sort()
		).toEqual(['broke', 'done', 'other']);
	});

	it.each([
		['the workshop filter', '?tab=finished&project=p1', 2],
		['the outcome filter', '?tab=finished&outcome=failed', 1],
		['only unarchived shown', '?tab=finished&archived=no', 3]
	])('leaves out what %s hides', (_, query, count) => {
		visit(query);
		expect(archiveAll()).toHaveTextContent(`Archive all (${count})`);
	});

	it('leaves out what the search hides', async () => {
		visit('?tab=finished');
		await userEvent.type(screen.getByRole('searchbox'), 'login');
		expect(archiveAll()).toHaveTextContent('Archive all (1)');
	});

	it('is not there when every run shown is archived', () => {
		visit('?tab=finished&archived=yes');
		expect(archiveAll()).not.toBeInTheDocument();
	});
});
