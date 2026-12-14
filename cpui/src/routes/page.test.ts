import { render, screen, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fleet } from '$lib/app/fleet.svelte';
import { session } from '$lib/app/session.svelte';
import type { Me } from '$lib/domain';
import { aPing, aProject, aRun } from '$test/fixtures';
import { asPhone } from '$test/helpers';
import Page from './+page.svelte';

vi.mock('$lib/api', () => ({ api: {} }));

const heading = () => screen.getByRole('heading', { level: 1 });
/** The page's main action, in the header beside the title. */
const newTicket = () =>
	within(heading().closest('header')!).getByRole('link', { name: /New ticket/ });

beforeEach(() => {
	vi.useFakeTimers({ now: new Date('2026-10-31T20:00:00') });
	fleet.reset();
	fleet.projects = [aProject({ id: 'p1', name: 'billing' })];
	fleet.runs = [aRun({ id: 'r1', projectId: 'p1', state: 'running' })];
	fleet.pending = [aPing({ runId: 'r1' })];
	fleet.updatedAt = 1;
	session.me = { user: { id: 'u1', handle: 'dev', name: 'Dev User', role: 'member' } } as Me;
});
afterEach(() => {
	vi.useRealTimers();
	fleet.reset();
	session.me = null;
});

describe('the desk header', () => {
	it('greets the person and says what needs them in one title', () => {
		render(Page);
		expect(heading()).toHaveTextContent(
			'Good evening, Dev User. 1 thing needs you, 1 brew on the fire.'
		);
		expect(newTicket()).toHaveAttribute('href', expect.stringContaining('/tickets/new'));
	});

	describe('on a phone', () => {
		beforeEach(asPhone);

		it('makes the greeting a line of its own and what needs you the title', () => {
			render(Page);
			expect(heading()).toHaveTextContent(/^1 thing needs you, 1 brew on the fire\.$/);
			expect(screen.getByText('Good evening, Dev User.').tagName).toBe('P');
		});

		it('keeps New ticket in the header, beside the title', () => {
			render(Page);
			expect(newTicket()).toHaveClass('page-action');
		});
	});
});
