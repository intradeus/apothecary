import { render, screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import type { Run } from '$lib/domain';
import { aRun, aTicket } from '$test/fixtures';
import { aHold } from '$test/fixtures/run-components';
import { AT, anEvent, aViewStore, NOW } from '$test/fixtures/run-views';
import RunTitle from './RunTitle.svelte';

vi.mock('$lib/api', () => ({ api: {} }));
vi.mock('$lib/app/fleet.svelte', () => ({
	fleet: { projectById: new Map([['known', { name: 'From the fleet' }]]) }
}));

const setup = (over: Partial<Run> = {}, store: Parameters<typeof aViewStore>[1] = {}) => {
	const rs = aViewStore(aRun(over), store);
	render(RunTitle, { rs });
	return rs;
};
const link = (name: string | RegExp) => screen.getByRole('link', { name });
const noLink = (name: string | RegExp) => screen.queryByRole('link', { name });

describe('RunTitle', () => {
	it('titles the page with the whole run title, on hover too', () => {
		setup({ title: 'Add idempotency keys' });
		const h1 = screen.getByRole('heading', { level: 1 });
		expect(h1).toHaveTextContent('Add idempotency keys');
		expect(h1).toHaveAttribute('title', 'Add idempotency keys');
	});

	it('keeps a one-word title whole', () => {
		setup({ title: 'Fix' });
		expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(/^Fix$/);
	});

	it('says a provisioning run waits for capacity, with the scheduler’s word a desk’s extra', () => {
		const message = '0/3 nodes are available: 3 Insufficient cpu.';
		setup({ state: 'provisioning', capacityWait: { message, since: AT } });
		expect(screen.getByText('Waiting for capacity')).toHaveClass('tint-warning');
		const why = screen.getByText(message);
		expect(why).toHaveClass('hue-warning', 'wide-only');
		expect(why).toHaveAttribute('title', expect.stringContaining(message));
	});

	it('shows no capacity word for a provisioning run with room', () => {
		setup({ state: 'provisioning' });
		expect(screen.getByText('Provisioning')).toBeInTheDocument();
		expect(screen.queryByText(/Waiting for capacity/)).not.toBeInTheDocument();
	});

	describe('the breadcrumb', () => {
		it('starts at the desk and ends at the short id, unlinked', () => {
			setup({ id: '01TESTRUN0000000000000ABCD' });
			expect(link('Desk')).toHaveAttribute('href', '/');
			expect(screen.getByText('r_abcd')).toHaveAttribute('aria-current', 'page');
		});

		it('names the workshop from the fleet, and links it', () => {
			setup({ projectId: 'known' });
			expect(link('From the fleet')).toHaveAttribute('href', expect.stringContaining('known'));
		});

		it("falls back to the store's copy until the fleet has landed", () => {
			setup({ projectId: 'unknown' }, { projectName: 'From the store' });
			expect(link('From the store')).toBeInTheDocument();
		});

		it('falls back to a word when neither knows', () => {
			setup({ projectId: 'unknown' });
			expect(link('workshop')).toBeInTheDocument();
		});

		it('skips the workshop for a run outside one', () => {
			setup({ projectId: undefined });
			expect(screen.getAllByRole('link')).toHaveLength(1);
		});
	});

	describe('the links beside it', () => {
		it('links the ticket by a generic name until its key is known', () => {
			setup({ ticketId: 't1', projectId: 'p1' });
			expect(link(/^ticket/)).toHaveAttribute('href', '/tickets/t1?workshop=p1');
		});

		it('names the ticket by the key the run carries', () => {
			setup({ ticketId: 't1', ticketKey: 'ABC-9' });
			expect(link(/^ABC-9/)).toBeInTheDocument();
		});

		it('names the ticket by its tracker key, with its title on hover, in the run’s workshop', () => {
			const rs = aViewStore(aRun({ ticketId: 't1', projectId: 'p1' }));
			rs.ticket = {
				ticket: aTicket({ title: 'The title', sourceKey: 'ABC-12' }),
				key: 'ABC-12',
				workshops: [{ id: 'p1', name: 'billing' }]
			};
			render(RunTitle, { rs });
			expect(link(/^ABC-12/)).toHaveAttribute('title', 'The title');
			expect(link(/^ABC-12/)).toHaveAttribute('href', '/w/p1/tickets/ABC-12');
		});

		it('has no ticket link without a ticket', () => {
			setup();
			expect(noLink(/^ticket/)).not.toBeInTheDocument();
		});

		it('links the merge request a ticketless run was started on', () => {
			setup({ projectId: 'p1', adopted: { repo: 'repo', iid: 7, url: 'u', title: 'Add keys' } });
			expect(link('!7')).toHaveAttribute('href', '/merge-requests/p1/7');
			expect(link('!7')).toHaveAttribute('title', 'Add keys');
		});

		it('names an extra repository in the merge request link', () => {
			setup({ projectId: 'p1', adopted: { repo: 'docs', iid: 7, url: 'u' } });
			expect(link('!7')).toHaveAttribute('href', '/merge-requests/p1/7?repo=docs');
		});

		it('links the ticket, not the merge request, of a ticket’s run on one', () => {
			setup({ ticketId: 't1', adopted: { repo: 'repo', iid: 7, url: 'u' } });
			expect(screen.queryByRole('link', { name: '!7' })).not.toBeInTheDocument();
		});

		it('opens the tracker issue in a new tab', () => {
			setup({ ticketUrl: 'https://tracker.test/1' });
			const issue = link(/tracker issue/);
			expect(issue).toHaveAttribute('href', 'https://tracker.test/1');
			expect(issue).toHaveAttribute('target', '_blank');
		});

		it('has no tracker link without an issue', () => {
			setup();
			expect(screen.queryByText(/tracker issue/)).not.toBeInTheDocument();
		});
	});

	describe('the status line', () => {
		const ended = (seq: number, type = 'run_completed') => ({
			...anEvent(seq, type),
			ts: new Date(NOW + seq * 60_000).toISOString()
		});

		it('counts how long the run has brewed, live', () => {
			setup({ createdAt: AT }, { now: NOW + 125_000 });
			expect(screen.getByText('2:05')).toBeInTheDocument();
		});

		it('stops the clock at the last word of a finished run', () => {
			setup(
				{ createdAt: AT, state: 'completed' },
				{ now: NOW + 9_999_000, events: [ended(1), ended(3, 'run_failed')] }
			);
			expect(screen.getByText('3:00')).toBeInTheDocument();
		});

		it('stops it at the last update for a run that never said one', () => {
			const updatedAt = new Date(NOW + 60_000).toISOString();
			setup({ createdAt: AT, updatedAt, state: 'abandoned' }, { now: NOW + 9_999_000 });
			expect(screen.getByText('1:00')).toBeInTheDocument();
		});

		it('says what the run has spent', () => {
			const spend = anEvent(1, 'stage_completed', { usage: { cost_usd: 0.75 }, turns_used: 5 });
			setup({}, { events: [spend] });
			expect(screen.getByText(/\$0\.750 · 5 turns/)).toBeInTheDocument();
		});

		it('says turn, singular, for one', () => {
			const spend = anEvent(1, 'stage_completed', { turns_used: 1 });
			setup({}, { events: [spend] });
			expect(screen.getByText(/1 turn$/)).toBeInTheDocument();
		});

		it('adds the lore to a failed run only', () => {
			setup({ state: 'failed' });
			expect(screen.getByText(/spoiled/i)).toBeInTheDocument();
		});
	});

	describe('a take-over', () => {
		it('says the run is in your hands, and for how long', () => {
			setup({ hold: aHold({ since: AT }) }, { now: NOW + 65_000 });
			expect(screen.getByText(/in your hands/i)).toBeInTheDocument();
			expect(screen.getByText('1:05', { selector: '.pill .tick' })).toBeInTheDocument();
		});

		it('drops the pill once the run is over', () => {
			setup({ hold: aHold(), state: 'failed' });
			expect(screen.queryByText(/in your hands/i)).not.toBeInTheDocument();
		});

		it('shows nothing with no take-over', () => {
			setup();
			expect(screen.queryByText(/in your hands/i)).not.toBeInTheDocument();
		});
	});

	describe('skillsets', () => {
		it('lists each with its version', () => {
			setup({
				skillsets: [
					{ id: 's1', name: 'Reviewing', seq: 3 },
					{ id: 's2', name: 'Testing', seq: 1 }
				] as Run['skillsets']
			});
			expect(screen.getByText('Reviewing')).toHaveTextContent('Reviewing v3');
			expect(screen.getByText('Testing')).toHaveTextContent('Testing v1');
		});

		it('shows nothing with none', () => {
			setup({ skillsets: [] });
			expect(screen.queryByTitle('Skillsets installed in this run')).not.toBeInTheDocument();
		});
	});
});
