import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { fleet } from '$lib/app/fleet.svelte';
import { goto } from '$app/navigation';
import { api } from '$lib/api';
import { confirmDialog, confirmWithCheck } from '$lib/ui/confirm.svelte';
import { toast } from '$lib/ui/toast.svelte';
import type { RunEvent } from '$lib/domain';
import type { RunStore } from '$lib/run/store.svelte';
import { aProject, aRun, aRunStore, aViewerProject } from '$test/fixtures';
import { asPhone, deferred } from '$test/helpers';
import { HeaderActions, type HeaderAct } from './actions.svelte';
import RunControls from './RunControls.svelte';

vi.mock('$lib/api', () => ({
	api: { runs: { pause: vi.fn(), play: vi.fn(), retry: vi.fn(), abort: vi.fn(), archive: vi.fn() } }
}));
vi.mock('$lib/ui/confirm.svelte', () => ({ confirmDialog: vi.fn(), confirmWithCheck: vi.fn() }));
vi.mock('$lib/ui/toast.svelte', () => ({ toast: vi.fn() }));

const ARCHIVED = '2026-10-31T12:00:00Z';

afterEach(() => {
	fleet.projects = [];
});

function setup(state: Parameters<typeof aRun>[0], over: Partial<RunStore> = {}) {
	const rs = aRunStore(aRun(state), over);
	const actions = new HeaderActions();
	const act: HeaderAct = (which, fn) => actions.run(which, () => rs.act(fn));
	const onretried = vi.fn();
	const { rerender } = render(RunControls, { rs, actions, act, onrerun: vi.fn(), onretried });
	return { rs, actions, onretried, rerender };
}

describe('RunControls', () => {
	it('pauses a live run', async () => {
		setup({ state: 'running' });
		await userEvent.click(screen.getByRole('button', { name: /pause/i }));
		expect(api.runs.pause).toHaveBeenCalledOnce();
	});

	it('plays a paused run', async () => {
		setup({ state: 'paused' });
		await userEvent.click(screen.getByRole('button', { name: /play|resume/i }));
		expect(api.runs.play).toHaveBeenCalledOnce();
	});

	it('offers to continue a run its budget paused, saying what tripped', async () => {
		setup({
			state: 'paused',
			pause: { reason: 'budget', note: 'budget exceeded: 12 turns > max 10' }
		});
		const play = screen.getByRole('button', { name: /continue past budget/i });
		expect(play).toHaveAttribute(
			'title',
			expect.stringContaining('budget exceeded: 12 turns > max 10')
		);
		await userEvent.click(play);
		expect(api.runs.play).toHaveBeenCalledOnce();
	});

	it('retries provisioning when the workspace never came up', () => {
		setup({ state: 'failed', provisionFailed: true, currentStage: 'build' });
		expect(screen.getByRole('button', { name: /retry provisioning/i })).toHaveAttribute(
			'title',
			expect.stringContaining('provision it again')
		);
	});

	it('holds the run buttons while any header action runs', async () => {
		const { actions } = setup({ state: 'running' });
		const build = deferred<boolean>();
		const running = actions.run('rebuild', () => build.promise);

		await vi.waitFor(() => expect(screen.getByRole('button', { name: /pause/i })).toBeDisabled());

		build.resolve(true);
		await running;
		await vi.waitFor(() => expect(screen.getByRole('button', { name: /pause/i })).toBeEnabled());
	});

	it('tells the page a retry went through, and only then', async () => {
		const { onretried, rs } = setup({ state: 'failed' });
		vi.mocked(api.runs.retry).mockRejectedValueOnce(new Error('nope'));
		await userEvent.click(screen.getByRole('button', { name: /retry/i }));
		expect(rs.act).toHaveBeenCalledOnce();
		expect(onretried).not.toHaveBeenCalled();

		vi.mocked(api.runs.retry).mockResolvedValueOnce(undefined as never);
		await userEvent.click(screen.getByRole('button', { name: /retry/i }));
		expect(onretried).toHaveBeenCalledOnce();
	});
});

// Stop and archive are destructive: each asks first, and the question names
// the workspace that is kept (stop) or destroyed (archive) when there is one.
// Stop offers to archive too, checked from the start: its body then says the
// workspace is destroyed instead.
describe('RunControls: stop', () => {
	const asked = () => vi.mocked(confirmWithCheck).mock.calls[0][0];

	it('asks with the archive checked, naming the workspace either way', async () => {
		vi.mocked(confirmWithCheck).mockResolvedValue({ ok: false, checked: true });
		setup({ state: 'running', envId: 'env-1' });
		await userEvent.click(screen.getByRole('button', { name: /abort/i }));
		const { body, check } = asked();
		expect(check).toMatchObject({
			label: 'Also archive the run and destroy its workspace',
			checked: true
		});
		expect(body).toContain('stays up');
		expect(body).toContain('env-1');
		expect(check.body).toContain('env-1');
		expect(check.body).toContain('destroyed');
		expect(check.body).toContain('archived');
	});

	// The engine answers an active run's abort before its loop has ended, let
	// alone archived it: the toast waits for the run to show archived.
	it('aborts and archives when the box stays checked, and says so once the run is archived', async () => {
		fleet.projects = [aProject({ id: 'p1' })];
		vi.mocked(confirmWithCheck).mockResolvedValue({ ok: true, checked: true });
		const run = { envId: 'env-1', ticketId: 'tk-1', projectId: 'p1' };
		const over = { ticketHref: '/w/p1/tickets/K-1' };
		const { rerender } = setup({ ...run, state: 'running' }, over);
		await userEvent.click(screen.getByRole('button', { name: /abort/i }));
		expect(api.runs.abort).toHaveBeenCalledExactlyOnceWith(expect.any(String), { archive: true });
		expect(toast).not.toHaveBeenCalled();

		await rerender({ rs: aRunStore(aRun({ ...run, state: 'abandoned' }), over) });
		expect(toast).not.toHaveBeenCalled();

		await rerender({
			rs: aRunStore(aRun({ ...run, state: 'abandoned', archivedAt: ARCHIVED }), over)
		});
		expect(toast).toHaveBeenCalledOnce();
		const [text, opts] = vi.mocked(toast).mock.calls[0];
		expect(text).toMatch(/archived/);
		opts!.action!.run();
		expect(goto).toHaveBeenCalledWith('/w/p1/tickets/K-1');
	});

	it('only aborts when the box is unchecked', async () => {
		vi.mocked(confirmWithCheck).mockResolvedValue({ ok: true, checked: false });
		setup({ state: 'running', envId: 'env-1' });
		await userEvent.click(screen.getByRole('button', { name: /abort/i }));
		expect(api.runs.abort).toHaveBeenCalledExactlyOnceWith(expect.any(String), { archive: false });
		expect(toast).not.toHaveBeenCalled();
	});

	it('says no archive when the engine refused the abort', async () => {
		vi.mocked(confirmWithCheck).mockResolvedValue({ ok: true, checked: true });
		vi.mocked(api.runs.abort).mockRejectedValueOnce(new Error('nope'));
		setup({ state: 'running' });
		await userEvent.click(screen.getByRole('button', { name: /abort/i }));
		expect(toast).not.toHaveBeenCalled();
	});

	// A run being provisioned may hold a workspace whose id is not on it yet:
	// neither body may promise there is none.
	it('says what becomes of any workspace a provisioning run has, and does nothing when the person backs out', async () => {
		vi.mocked(confirmWithCheck).mockResolvedValue({ ok: false, checked: true });
		setup({ state: 'provisioning' });
		await userEvent.click(screen.getByRole('button', { name: /abort/i }));
		expect(asked().body).toContain('Any workspace it has stays up');
		expect(asked().check.body).toContain('Any workspace it has is <b>destroyed</b>');
		expect(asked().check.body).not.toContain('no workspace');
		expect(api.runs.abort).not.toHaveBeenCalled();
	});
});

describe('RunControls: archive', () => {
	it('asks, naming the workspace it destroys, then archives and offers the ticket', async () => {
		fleet.projects = [aProject({ id: 'p1' })];
		vi.mocked(confirmDialog).mockResolvedValue(true);
		vi.mocked(api.runs.archive).mockResolvedValue(undefined as never);
		setup(
			{ state: 'completed', envId: 'env-1', ticketId: 'tk-1', projectId: 'p1' },
			{ ticketHref: '/w/p1/tickets/K-1' }
		);
		await userEvent.click(screen.getByRole('button', { name: /archive/i }));
		expect(vi.mocked(confirmDialog).mock.calls[0][0].body).toContain('env-1');
		expect(api.runs.archive).toHaveBeenCalledOnce();

		const [, opts] = vi.mocked(toast).mock.calls[0];
		opts!.action!.run();
		expect(goto).toHaveBeenCalledWith('/w/p1/tickets/K-1');
	});

	it('offers no ticket when the run has none, and no toast when the engine refused', async () => {
		vi.mocked(confirmDialog).mockResolvedValue(true);
		vi.mocked(api.runs.archive).mockRejectedValueOnce(new Error('nope'));
		setup({ state: 'failed' });
		await userEvent.click(screen.getByRole('button', { name: /archive/i }));
		expect(toast).not.toHaveBeenCalled();

		vi.mocked(api.runs.archive).mockResolvedValueOnce(undefined as never);
		await userEvent.click(screen.getByRole('button', { name: /archive/i }));
		expect(vi.mocked(toast).mock.calls[0][1]).toEqual({ action: undefined });
	});

	it('is not offered once the run is archived', () => {
		setup({ state: 'completed', archivedAt: ARCHIVED });
		expect(screen.queryByRole('button', { name: /archive/i })).not.toBeInTheDocument();
		expect(screen.queryByRole('button', { name: /destroy workspace/i })).not.toBeInTheDocument();
	});

	it('offers no retry on an archived failed run, only a rerun', () => {
		setup({ state: 'failed', archivedAt: ARCHIVED });
		expect(screen.queryByRole('button', { name: /retry/i })).not.toBeInTheDocument();
		expect(screen.getByRole('button', { name: /new run from this/i })).toBeInTheDocument();
	});
});

// An archived run whose destroy failed still has its workspace: destroying it
// again is the retry, with no second question (the archive asked), and why
// the last attempt failed is on the button.
describe('RunControls: destroy a stranded workspace', () => {
	it('retries the destroy and says it went', async () => {
		vi.mocked(api.runs.archive).mockResolvedValueOnce(undefined as never);
		setup({
			state: 'failed',
			archivedAt: ARCHIVED,
			envId: 'env-1',
			envDestroyError: 'delete pod: exit -1'
		});
		expect(screen.queryByRole('button', { name: /^archive$/i })).not.toBeInTheDocument();
		const destroy = screen.getByRole('button', { name: /destroy workspace/i });
		expect(destroy).toHaveAttribute('title', expect.stringContaining('env-1'));
		expect(destroy).toHaveAttribute('title', expect.stringContaining('delete pod: exit -1'));
		await userEvent.click(destroy);
		expect(confirmDialog).not.toHaveBeenCalled();
		expect(api.runs.archive).toHaveBeenCalledOnce();
		expect(vi.mocked(toast).mock.calls[0][0]).toContain('env-1');
	});

	it('says nothing went when the engine refused, and names no reason it has not got', async () => {
		vi.mocked(api.runs.archive).mockRejectedValueOnce(new Error('still stuck'));
		setup({ state: 'completed', archivedAt: ARCHIVED, envId: 'env-1' });
		const destroy = screen.getByRole('button', { name: /destroy workspace/i });
		expect(destroy.getAttribute('title')).not.toContain(' — ');
		await userEvent.click(destroy);
		expect(toast).not.toHaveBeenCalled();
	});
});

// With no current stage, a retry names the stage the log says failed.
describe('RunControls: retry stage', () => {
	it('reads the failed stage off the log', () => {
		const failed = { type: 'stage_failed', payload: { stage_id: 'build' } } as unknown as RunEvent;
		const rs = aRunStore(aRun({ state: 'failed' }), { events: [failed] });
		const actions = new HeaderActions();
		const act: HeaderAct = (which, fn) => actions.run(which, () => rs.act(fn));
		render(RunControls, { rs, actions, act, onrerun: vi.fn(), onretried: vi.fn() });
		expect(screen.getByRole('button', { name: /retry/i })).toHaveTextContent(/build/);
	});
});

// A workshop shared as viewer: every lifecycle button stays, disabled, saying why.
describe('RunControls: a viewer', () => {
	it.each([
		[{ state: 'running' as const }, [/pause/i, /abort/i]],
		[{ state: 'paused' as const }, [/play|resume/i, /abort/i]],
		[{ state: 'failed' as const }, [/retry/i, /new run from this/i, /^archive/i]],
		[{ state: 'failed' as const, archivedAt: ARCHIVED, envId: 'env-1' }, [/destroy workspace/i]]
	])('cannot operate a run of %o', (state, names) => {
		fleet.projects = [aViewerProject({ id: 'p1' })];
		setup({ ...state, projectId: 'p1' });
		for (const name of names) {
			const b = screen.getByRole('button', { name });
			expect(b).toBeDisabled();
			expect(b).toHaveAttribute('title', 'Your role in this workshop does not allow this');
		}
	});
});

// A phone: the first control is its glyph beside the title, named by its
// label; the rest leave for the header's menu.
describe('RunControls: on a phone', () => {
	it.each([
		[{ state: 'running' as const }, 'Pause'],
		[{ state: 'paused' as const }, 'Play'],
		[{ state: 'failed' as const, provisionFailed: true }, 'Retry provisioning']
	])('shows only the glyph of a run of %o', (state, label) => {
		asPhone();
		setup(state);
		const b = screen.getByRole('button');
		expect(b).toHaveAccessibleName(label);
		expect(b).toHaveAttribute('title', label);
		expect(b).toHaveTextContent(/^[\s↻]*$/);
		expect(screen.queryByText('Run')).not.toBeInTheDocument();
	});

	it('shows nothing for a run with no control to lead with', () => {
		asPhone();
		setup({ state: 'completed' });
		expect(screen.queryByRole('button')).not.toBeInTheDocument();
	});

	it('still plays a paused run', async () => {
		asPhone();
		setup({ state: 'paused' });
		await userEvent.click(screen.getByRole('button', { name: 'Play' }));
		expect(api.runs.play).toHaveBeenCalledOnce();
	});
});
