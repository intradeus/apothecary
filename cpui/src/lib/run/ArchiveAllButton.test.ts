import { render, screen, waitFor } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import { confirmState } from '$lib/ui/confirm.svelte';
import { toasts } from '$lib/ui/toast.svelte';
import { aRun } from '$test/fixtures';
import { confirmed } from '$test/fixtures/app.svelte';
import { deferred } from '$test/helpers';
import ArchiveAllButton from './ArchiveAllButton.svelte';

vi.mock('$lib/api', () => ({ api: { runs: { archive: vi.fn() } } }));

const runs = ['r1', 'r2', 'r3'].map((id) => aRun({ id, state: 'completed' }));
const button = () => screen.getByRole('button', { name: /Archive all/ });

beforeEach(() => {
	toasts.list = [];
	confirmState.current = null;
	vi.spyOn(fleet, 'refresh').mockResolvedValue();
	vi.mocked(api.runs.archive).mockResolvedValue(undefined as never);
});

describe('ArchiveAllButton', () => {
	it('counts the runs it would archive', () => {
		render(ArchiveAllButton, { runs });
		expect(button()).toHaveTextContent('Archive all (3)');
		expect(button()).toHaveClass('btn-danger');
	});

	it('is not there with nothing to archive', () => {
		render(ArchiveAllButton, { runs: [] });
		expect(screen.queryByRole('button')).not.toBeInTheDocument();
	});

	it('asks first, naming the count and the workspaces destroyed, and does nothing on cancel', async () => {
		render(ArchiveAllButton, { runs });
		await userEvent.click(button());
		const asked = await confirmed(false);
		expect(asked.title).toBe('Archive 3 runs?');
		expect(asked.body).toContain('<b>destroyed</b>');
		expect(asked.body).toContain('cannot be undone');
		expect(asked.action).toBe('Archive 3 runs');
		expect(api.runs.archive).not.toHaveBeenCalled();
		expect(fleet.refresh).not.toHaveBeenCalled();
		expect(toasts.list).toEqual([]);
	});

	it('archives each run, busy meanwhile, then refreshes and says so', async () => {
		const gate = deferred();
		vi.mocked(api.runs.archive).mockImplementation(() => gate.promise as never);
		render(ArchiveAllButton, { runs });
		await userEvent.click(button());
		await confirmed(true);

		await waitFor(() => expect(button()).toBeDisabled());
		expect(button()).toHaveAttribute('aria-busy', 'true');
		await userEvent.click(button());
		expect(confirmState.current).toBeNull();

		gate.resolve();
		await waitFor(() => expect(button()).toBeEnabled());
		expect(vi.mocked(api.runs.archive).mock.calls.map(([id]) => id)).toEqual(['r1', 'r2', 'r3']);
		expect(fleet.refresh).toHaveBeenCalledOnce();
		expect(toasts.list.at(-1)).toMatchObject({ text: 'Archived 3 runs', tone: 'ok' });
	});

	it('goes on past a failure and says how many failed, and the first reason', async () => {
		vi.mocked(api.runs.archive).mockImplementation(async (id) => {
			if (id === 'r2') throw new Error('run r2 is still active; abort it first');
		});
		render(ArchiveAllButton, { runs });
		await userEvent.click(button());
		await confirmed(true);

		await waitFor(() => expect(toasts.list).toHaveLength(1));
		expect(api.runs.archive).toHaveBeenCalledTimes(3);
		expect(fleet.refresh).toHaveBeenCalledOnce();
		expect(toasts.list[0]).toMatchObject({
			text: 'Archived 2 of 3 runs; 1 failed: run r2 is still active; abort it first',
			tone: 'warn'
		});
	});
});
