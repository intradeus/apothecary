import { render, screen } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import { text } from '$test/helpers';
import ReviewFoot from './ReviewFoot.svelte';

describe('ReviewFoot', () => {
	it('holds the answer under its name', () => {
		render(ReviewFoot, { label: 'Your answer', children: text('Approve') });
		expect(screen.getByRole('group', { name: 'Your answer' })).toHaveTextContent('Approve');
	});
});
