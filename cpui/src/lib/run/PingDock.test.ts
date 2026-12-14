import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { aRun } from '$test/fixtures';
import { asPhone } from '$test/helpers';
import { aRaise } from '$test/fixtures/run-views';
import { pingsOf } from './derive';
import PingDock from './PingDock.svelte';

vi.mock('$lib/api', () => ({ api: { files: { limits: vi.fn(async () => null) } } }));

const ping = (id: string, question = `Question ${id}?`) =>
	pingsOf([aRaise(1, id, { question })], aRun())[0];

const props = (over = {}) => ({
	ping: ping('p1'),
	runId: 'r1',
	queued: 0,
	busy: false,
	onanswer: vi.fn(),
	...over
});

describe('PingDock', () => {
	it('shows the ping and hands its answer up', async () => {
		const onanswer = vi.fn();
		render(PingDock, props({ onanswer }));
		expect(screen.getByText('Question p1?')).toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: 'Approve' }));
		expect(onanswer).toHaveBeenCalledWith('approve', '', undefined, undefined);
	});

	it('says nothing of a queue when nothing waits', () => {
		render(PingDock, props());
		expect(screen.queryByText(/answer this first/i)).not.toBeInTheDocument();
	});

	it.each([
		[1, 'Answer this first — 1 earlier ping queued'],
		[3, 'Answer this first — 3 earlier pings queued']
	])('says when %i wait behind it', (queued, text) => {
		render(PingDock, props({ queued }));
		expect(screen.getByText(text)).toBeInTheDocument();
	});

	it('holds the card while busy', () => {
		render(PingDock, props({ busy: true }));
		expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled();
	});

	// An answer reveals the next ping in the same dock: a half-written reason
	// must not carry over and be sent as the answer to a different question.
	it('starts the next ping with a clean card', async () => {
		const { rerender } = render(PingDock, props());
		await userEvent.click(screen.getByRole('button', { name: 'Request changes…' }));
		await userEvent.type(screen.getByRole('textbox'), 'About the first one');

		await rerender({ ping: ping('p2') });

		expect(screen.getByText('Question p2?')).toBeInTheDocument();
		expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: 'Request changes…' }));
		expect(screen.getByRole('textbox')).toHaveValue('');
	});

	describe('on a phone', () => {
		it('docks as one bar: the question and Answer, which opens the card', async () => {
			asPhone();
			render(PingDock, props({ ping: ping('p1', '## Ship it?\n\nThe details') }));
			expect(screen.getByText('Ship it?')).toBeInTheDocument();
			expect(screen.queryByRole('button', { name: 'Approve' })).not.toBeInTheDocument();

			await userEvent.click(screen.getByRole('button', { name: 'Answer' }));
			expect(screen.getByRole('button', { name: 'Approve' })).toBeInTheDocument();

			await userEvent.click(screen.getByRole('button', { name: 'Hide' }));
			expect(screen.queryByRole('button', { name: 'Approve' })).not.toBeInTheDocument();
		});

		it('counts what queues behind it, and folds the next ping', async () => {
			asPhone();
			const { rerender } = render(PingDock, props({ queued: 2 }));
			expect(screen.getByText('+2')).toBeInTheDocument();
			await userEvent.click(screen.getByRole('button', { name: 'Answer' }));
			expect(screen.getByText('Answer this first — 2 earlier pings queued')).toBeInTheDocument();

			await rerender({ ping: ping('p2'), queued: 0 });
			expect(screen.getByRole('button', { name: 'Answer' })).toBeInTheDocument();
			expect(screen.queryByText('+2')).not.toBeInTheDocument();
		});
	});
});
