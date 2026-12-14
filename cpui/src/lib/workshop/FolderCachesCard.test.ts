import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { FolderCache, FolderCaches } from '$lib/domain';
import { confirmState } from '$lib/ui/confirm.svelte';
import { toasts } from '$lib/ui/toast.svelte';
import { aWorkshop, confirmed } from '$test/fixtures/app.svelte';
import { aViewerProject } from '$test/fixtures';
import { asPhone } from '$test/helpers';
import FolderCachesCard from './FolderCachesCard.svelte';

vi.mock('$lib/api', () => ({
	api: { projects: { folderCaches: vi.fn(), clearFolderCache: vi.fn() } }
}));

const caches = [
	{ name: 'npm', path: '~/.npm', maxSize: '' },
	{ name: 'turbo', path: '.turbo', maxSize: '' }
];
const project = aWorkshop({ id: 'p1', workspace: { ...aWorkshop().workspace, caches } });
const kept = (c: Partial<FolderCache> = {}): FolderCache => ({
	name: 'npm',
	arch: 'amd64',
	version: 'v1',
	bytes: 2048,
	unpacked: 8192,
	files: 12,
	commit: '0123456789abcdef',
	run: '01RUNID',
	savedAt: '2026-12-01T00:00:00Z',
	usedAt: '2026-12-01T01:00:00Z',
	hits: 3,
	...c
});
const answer = (over: Partial<FolderCaches> = {}): FolderCaches => ({
	available: true,
	bytes: 2048,
	caches: [kept()],
	misses: { npm: 1, turbo: 2 },
	...over
});

beforeEach(() => {
	vi.resetAllMocks();
	confirmState.current = null;
	toasts.list = [];
});

describe('FolderCachesCard', () => {
	it('folds each folder’s size under its name on a phone, beside Clear', async () => {
		asPhone();
		vi.mocked(api.projects.folderCaches).mockResolvedValue(answer());
		render(FolderCachesCard, { project });
		const [npmName] = within((await screen.findByText('npm')).closest('tr')!).getAllByRole('cell');
		expect(within(npmName).getByText('2 KB')).toBeInTheDocument();
		const [turboName] = within(screen.getByText('turbo').closest('tr')!).getAllByRole('cell');
		expect(within(turboName).getByText('not saved yet')).toBeInTheDocument();
	});

	it('lists each named folder with what the gateway keeps of it', async () => {
		vi.mocked(api.projects.folderCaches).mockResolvedValue(answer());
		render(FolderCachesCard, { project });
		const npm = (await screen.findByText('npm')).closest('tr')!;
		expect(within(npm).getByText('~/.npm')).toBeInTheDocument();
		expect(within(npm).getByText('2 KB')).toBeInTheDocument();
		expect(within(npm).getByText(/12 files/)).toBeInTheDocument();
		expect(within(npm).getByText('01234567')).toBeInTheDocument();
		expect(within(npm).getByRole('link', { name: 'by this run' })).toHaveAttribute(
			'href',
			'/runs/01RUNID'
		);
		expect(within(npm).getByText('75% (3 of 4 runs)')).toBeInTheDocument();
		expect(within(npm).getByText(/last read/)).toBeInTheDocument();
		const turbo = screen.getByText('turbo').closest('tr')!;
		expect(within(turbo).getByText('not saved yet')).toBeInTheDocument();
		expect(within(turbo).getByText('0% (0 of 2 runs)')).toBeInTheDocument();
		expect(within(turbo).queryByRole('button')).not.toBeInTheDocument();
		expect(api.projects.folderCaches).toHaveBeenCalledWith('p1');
	});

	it('shows a cache the settings no longer name, and its architectures', async () => {
		vi.mocked(api.projects.folderCaches).mockResolvedValue(
			answer({
				misses: {},
				caches: [
					kept({ name: 'old' }),
					kept({ name: 'old', arch: 'arm64', hits: 0, usedAt: undefined })
				]
			})
		);
		render(FolderCachesCard, { project });
		const old = (await screen.findByText('old')).closest('tr')!;
		expect(within(old).getByText('no longer in the settings')).toBeInTheDocument();
		expect(within(old).getByText('amd64, arm64')).toBeInTheDocument();
		expect(screen.getAllByText('no run read it yet')).toHaveLength(2);
	});

	it('clears one cache, or all of them, once confirmed', async () => {
		vi.mocked(api.projects.folderCaches).mockResolvedValue(answer());
		vi.mocked(api.projects.clearFolderCache).mockResolvedValue(undefined);
		render(FolderCachesCard, { project });
		await userEvent.click(await screen.findByRole('button', { name: 'Clear npm' }));
		await confirmed(true);
		await waitFor(() => expect(api.projects.clearFolderCache).toHaveBeenCalledWith('p1', 'npm'));
		await waitFor(() => expect(toasts.list.at(-1)?.text).toBe('Cached folders cleared'));
		await userEvent.click(screen.getByRole('button', { name: 'Clear all' }));
		await confirmed(true);
		await waitFor(() =>
			expect(api.projects.clearFolderCache).toHaveBeenLastCalledWith('p1', undefined)
		);
		expect(api.projects.folderCaches).toHaveBeenCalledTimes(3);
	});

	it('clears nothing when the dialog is dismissed, and says when it fails', async () => {
		vi.mocked(api.projects.folderCaches).mockResolvedValue(answer());
		render(FolderCachesCard, { project });
		await userEvent.click(await screen.findByRole('button', { name: 'Clear npm' }));
		await confirmed(false);
		expect(api.projects.clearFolderCache).not.toHaveBeenCalled();
		vi.mocked(api.projects.clearFolderCache).mockRejectedValue(new Error('gateway down'));
		await userEvent.click(screen.getByRole('button', { name: 'Clear npm' }));
		await confirmed(true);
		expect(await screen.findByText('gateway down')).toBeInTheDocument();
	});

	it('says when the provisioner keeps none, or the workshop names none', async () => {
		vi.mocked(api.projects.folderCaches).mockResolvedValue(null);
		const { unmount } = render(FolderCachesCard, { project });
		expect(await screen.findByText('No cached folders here')).toBeInTheDocument();
		unmount();
		vi.mocked(api.projects.folderCaches).mockResolvedValue(
			answer({ caches: [], bytes: 0, misses: {} })
		);
		render(FolderCachesCard, { project: aWorkshop({ id: 'p2' }) });
		expect(await screen.findByText('No cached folders yet')).toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'Clear all' })).not.toBeInTheDocument();
	});

	it('says when the request fails, and retries', async () => {
		vi.mocked(api.projects.folderCaches).mockRejectedValueOnce(new Error('boom'));
		vi.mocked(api.projects.folderCaches).mockResolvedValueOnce(answer());
		render(FolderCachesCard, { project });
		expect(await screen.findByText('boom')).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: /retry/i }));
		expect(await screen.findByRole('button', { name: 'Clear npm' })).toBeInTheDocument();
	});

	it('keeps the clear buttons from a viewer', async () => {
		vi.mocked(api.projects.folderCaches).mockResolvedValue(answer());
		render(FolderCachesCard, {
			project: aViewerProject({ workspace: { ...aWorkshop().workspace, caches } })
		});
		expect(await screen.findByRole('button', { name: 'Clear npm' })).toBeDisabled();
		expect(screen.getByRole('button', { name: 'Clear all' })).toBeDisabled();
	});
});
