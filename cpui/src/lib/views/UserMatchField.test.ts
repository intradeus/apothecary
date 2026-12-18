import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import UserMatchField from './UserMatchField.svelte';

const radio = (name: string) => screen.getByRole('radio', { name });

describe('UserMatchField', () => {
	it('reads anyone, me, a name and nobody from its value', () => {
		const { rerender } = render(UserMatchField, { label: 'Assignee', allowNone: true });
		expect(radio('Anyone')).toBeChecked();
		expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
		rerender({ value: { me: true } });
		expect(radio('Me')).toBeChecked();
		rerender({ value: { none: true } });
		expect(radio('Unassigned')).toBeChecked();
		rerender({ value: { name: 'ada' } });
		expect(radio('Someone')).toBeChecked();
		expect(screen.getByRole('textbox', { name: 'Username' })).toHaveValue('ada');
	});

	it('offers unassigned only where it is allowed', () => {
		render(UserMatchField, { label: 'Author' });
		expect(screen.getByRole('radiogroup', { name: 'Author' })).toBeInTheDocument();
		expect(screen.queryByRole('radio', { name: 'Unassigned' })).not.toBeInTheDocument();
	});

	it('says what was picked', async () => {
		const onchange = vi.fn();
		render(UserMatchField, { label: 'Assignee', allowNone: true, onchange });
		await userEvent.click(radio('Me'));
		expect(onchange).toHaveBeenLastCalledWith({ me: true });
		await userEvent.click(radio('Unassigned'));
		expect(onchange).toHaveBeenLastCalledWith({ none: true });
		await userEvent.click(radio('Anyone'));
		expect(onchange).toHaveBeenLastCalledWith(undefined);
	});

	it('takes a username once Someone is picked', async () => {
		const onchange = vi.fn();
		render(UserMatchField, { label: 'Reviewer', onchange });
		await userEvent.click(radio('Someone'));
		expect(onchange).toHaveBeenLastCalledWith({ name: '' });
		await userEvent.type(screen.getByRole('textbox', { name: 'Username' }), 'bob');
		expect(onchange).toHaveBeenLastCalledWith({ name: 'bob' });
		expect(radio('Someone')).toBeChecked();
	});
});
