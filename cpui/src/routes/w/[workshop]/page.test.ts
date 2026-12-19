import { render, screen, within } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { api } from '$lib/api';
import type { Project } from '$lib/domain';
import { aConfiguration, aSnapshotRow, PROJECT_ACTIONS } from '$test/fixtures';
import { aWorkshop, choose } from '$test/fixtures/app.svelte';
import { settled } from '$test/fixtures/run-components';
import { asPhone } from '$test/helpers';
import Page from './+page.svelte';

// The route's params and URL as SvelteKit's page state holds them: reactive,
// so the page and the library see the URL a navigation lands on. vi.mock is
// hoisted above the imports, so its factory loads the rune fixture itself.
vi.mock('$app/state', async () => {
	const { bindable } = await import('$test/fixtures/app.svelte');
	return {
		page: bindable({ params: { workshop: 'p1' }, url: new URL('http://localhost/w/p1') })
	};
});
vi.mock('$lib/api', () => ({
	api: {
		projects: { get: vi.fn(), list: vi.fn(), tickets: vi.fn() },
		views: { list: vi.fn() },
		configurations: { list: vi.fn(), defaults: vi.fn() },
		integrations: { list: vi.fn() },
		runs: { list: vi.fn() },
		files: { snapshots: vi.fn(), snapshotUrl: (id: string) => `/api/snapshots/${id}` }
	}
}));

const navigate = vi.mocked(goto);
const snapshots = vi.mocked(api.files.snapshots);

const at = (path: string) => {
	page.url = new URL(path, 'http://localhost') as typeof page.url;
};
const tabs = () =>
	within(screen.getByRole('navigation', { name: 'Workshop sections' })).getAllByRole('link');
const artifactsTab = () =>
	within(screen.getByRole('navigation', { name: 'Workshop sections' })).getByRole('link', {
		name: 'Artifacts'
	});

async function visit(path: string, project: Project = aWorkshop({ id: 'p1' })) {
	at(path);
	vi.mocked(api.projects.get).mockResolvedValue(project);
	render(Page);
	await settled();
	await settled();
}

beforeEach(() => {
	vi.resetAllMocks();
	navigate.mockImplementation(async (url) => at(String(url)));
	vi.mocked(api.projects.list).mockResolvedValue([]);
	vi.mocked(api.configurations.list).mockResolvedValue([]);
	vi.mocked(api.configurations.defaults).mockResolvedValue([]);
	vi.mocked(api.integrations.list).mockResolvedValue([]);
	vi.mocked(api.runs.list).mockResolvedValue([]);
	snapshots.mockResolvedValue({
		snapshots: [
			aSnapshotRow({
				id: 'a',
				filename: 'a.png',
				path: 'out/a.png',
				mime: 'image/png',
				ext: 'png'
			}),
			aSnapshotRow({ id: 'b', filename: 'b.png', path: 'out/b.png', mime: 'image/png', ext: 'png' })
		],
		next: ''
	});
});

describe('the workshop page', () => {
	it('orders its tabs, Configurations where Flows was', async () => {
		await visit('/w/p1');
		expect(tabs().map((a) => a.textContent?.replace(/\d+$/, '').trim())).toEqual([
			'Overview',
			'Runs',
			'Tickets',
			'Merge requests',
			'Configurations',
			'Artifacts',
			'Automations',
			'Health',
			'Members',
			'Settings'
		]);
	});

	it('lands the old ?tab=flows on Configurations, counting them, read once', async () => {
		vi.mocked(api.configurations.list).mockResolvedValue([
			aConfiguration({ id: 'c1', name: 'Fast builder' }),
			aConfiguration({ id: 'c2', name: 'Careful' })
		]);
		await visit('/w/p1?tab=flows');
		const tab = within(screen.getByRole('navigation', { name: 'Workshop sections' })).getByRole(
			'link',
			{ name: /^Configurations/ }
		);
		expect(tab).toHaveAttribute('aria-current', 'page');
		expect(tab).toHaveAttribute('href', '/w/p1?tab=configurations');
		expect(tab).toHaveTextContent('2');
		expect(screen.getByRole('heading', { name: 'Defaults' })).toBeInTheDocument();
		expect(screen.getByRole('group', { name: 'builder' })).toBeInTheDocument();
		expect(api.configurations.list).toHaveBeenCalledOnce();
		expect(api.configurations.list).toHaveBeenCalledWith('p1');
		expect(api.configurations.defaults).toHaveBeenCalledWith('p1');
	});

	it('shows a failure to read the configurations on their tab', async () => {
		vi.mocked(api.configurations.list).mockRejectedValue(new Error('store down'));
		await visit('/w/p1?tab=configurations');
		expect(screen.getByText('Couldn’t load the configurations')).toBeInTheDocument();
	});

	it('lists Artifacts after Configurations and before Automations, linked to its tab', async () => {
		await visit('/w/p1?tab=artifacts&project=p9');
		const links = tabs();
		const i = links.indexOf(artifactsTab());
		expect(links[i - 1]).toHaveTextContent(/^Configurations/);
		expect(links[i + 1]).toHaveTextContent(/^Automations/);
		expect(artifactsTab()).toHaveAttribute('href', '/w/p1?tab=artifacts');
		expect(artifactsTab()).toHaveAttribute('aria-current', 'page');
	});

	it('keeps a saved view to its own tab: the section links drop it', async () => {
		vi.mocked(api.views.list).mockResolvedValue([]);
		vi.mocked(api.projects.tickets).mockResolvedValue({ tickets: [], next: '', warnings: [] });
		await visit('/w/p1?tab=tickets&view=v1');
		const link = (name: RegExp) =>
			within(screen.getByRole('navigation', { name: 'Workshop sections' })).getByRole('link', {
				name
			});
		expect(link(/^Tickets/)).toHaveAttribute('aria-current', 'page');
		expect(link(/^Tickets/)).toHaveAttribute('href', '/w/p1?tab=tickets');
		expect(link(/^Runs/)).toHaveAttribute('href', '/w/p1?tab=runs');
		expect(link(/^Overview/)).toHaveAttribute('href', '/w/p1');
	});

	it("shows the library of the page's workshop, not of the one the URL names", async () => {
		await visit('/w/p1?tab=artifacts&project=p9');
		expect(snapshots).toHaveBeenLastCalledWith({ project: 'p1' });
	});

	it('keeps the tab in the URL through a filter, and links an artifact to its page under the workshop', async () => {
		await visit('/w/p1?tab=artifacts&project=p9');
		await choose('Sort by', 'Size');
		await settled();
		expect(navigate.mock.lastCall?.[0]).toBe('/w/p1?tab=artifacts&sort=size');
		for (const [url] of navigate.mock.calls) {
			expect(String(url)).toMatch(/^\/w\/p1\?tab=artifacts(&|$)/);
			expect(String(url)).not.toContain('project=');
		}
		expect(screen.getByRole('link', { name: 'a.png' })).toHaveAttribute(
			'href',
			'/w/p1/artifacts-library/a?sort=size'
		);
	});

	it.each(['overview', 'nope'])('mounts no library on ?tab=%s', async (tab) => {
		await visit(`/w/p1?tab=${tab}`);
		expect(artifactsTab()).not.toHaveAttribute('aria-current');
		expect(snapshots).not.toHaveBeenCalled();
	});

	it('lists Artifacts to a caller who may not change the workshop, unlike Settings', async () => {
		const reader = aWorkshop({
			id: 'p1',
			access: {
				role: 'viewer',
				actions: PROJECT_ACTIONS.filter((a) => a !== 'project:write')
			}
		});
		await visit('/w/p1?tab=artifacts', reader);
		expect(artifactsTab()).toHaveAttribute('aria-current', 'page');
		expect(tabs().map((a) => a.textContent)).not.toContain('Settings');
		expect(snapshots).toHaveBeenLastCalledWith({ project: 'p1' });
	});

	it('shows the workshop’s vial tile beside its name', async () => {
		await visit('/w/p1');
		expect(screen.getByText('Workshop', { exact: true })).toBeInTheDocument();
	});

	it('gives a phone’s header to the name, without the vial tile', async () => {
		asPhone();
		await visit('/w/p1');
		expect(screen.queryByText('Workshop', { exact: true })).not.toBeInTheDocument();
	});
});
