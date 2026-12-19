import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { createRawSnippet } from 'svelte';
import { describe, expect, it, vi } from 'vitest';
import ViewGate from './ViewGate.svelte';

const children = createRawSnippet(() => ({ render: () => '<p>the list</p>' }));
const props = (over: Partial<{ pending: boolean; failed: boolean; onretry: () => void }> = {}) => ({
	pending: false,
	failed: false,
	error: 'down',
	onretry: vi.fn(),
	children,
	...over
});

describe('ViewGate', () => {
	it('lists nothing while the views are read', () => {
		const { container } = render(ViewGate, props({ pending: true }));
		expect(screen.queryByText('the list')).not.toBeInTheDocument();
		expect(screen.queryByRole('alert')).not.toBeInTheDocument();
		expect(container.querySelector('.pane')).toBeInTheDocument();
	});

	it('says the view could not be read, with a retry, and lists nothing in its place', async () => {
		const onretry = vi.fn();
		render(ViewGate, props({ failed: true, onretry }));
		expect(screen.getByRole('alert')).toHaveTextContent('Couldn’t read the view this link opens');
		expect(screen.getByText('down')).toBeInTheDocument();
		expect(screen.queryByText('the list')).not.toBeInTheDocument();
		await userEvent.click(screen.getByRole('button', { name: /Retry/ }));
		expect(onretry).toHaveBeenCalledOnce();
	});

	it('lists otherwise', () => {
		render(ViewGate, props());
		expect(screen.getByText('the list')).toBeInTheDocument();
		expect(screen.queryByRole('alert')).not.toBeInTheDocument();
	});
});
