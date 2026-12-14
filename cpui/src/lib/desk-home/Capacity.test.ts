import { render, screen } from '@testing-library/svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fleet } from '$lib/app/fleet.svelte';
import type { Limits } from '$lib/domain';
import { aRun } from '$test/fixtures';
import { asPhone } from '$test/helpers';
import Capacity from './Capacity.svelte';

vi.mock('$lib/api', () => ({ api: {} }));

beforeEach(() => {
	fleet.reset();
	fleet.limits = { maxConcurrentRuns: 4, maxEnvironments: 6 } as Limits;
	fleet.paused = false;
});

describe('Capacity', () => {
	it('meters runs and environments against the caps', () => {
		fleet.runs = [aRun({ id: 'a', envId: 'e1' }), aRun({ id: 'b', state: 'paused', envId: 'e2' })];
		render(Capacity);
		expect(screen.getByText('1/4')).toBeInTheDocument();
		expect(screen.getByText('2/6')).toBeInTheDocument();
	});

	it('says the queue is empty', () => {
		render(Capacity);
		expect(screen.getByText('0 pending')).toBeInTheDocument();
		expect(screen.getByText('nothing waiting for a slot')).toBeInTheDocument();
	});

	it('names the oldest queued run as next', () => {
		fleet.runs = [
			aRun({ id: 'b', state: 'pending', title: 'Later', createdAt: '2026-10-02T00:00:00Z' }),
			aRun({ id: 'a', state: 'pending', title: 'First', createdAt: '2026-10-01T00:00:00Z' })
		];
		render(Capacity);
		expect(screen.getByText('2 pending')).toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'First' })).toHaveAttribute('href', '/runs/a');
		expect(screen.queryByRole('link', { name: 'Later' })).not.toBeInTheDocument();
	});

	it('counts runs waiting for capacity apart from the queue and the slots', () => {
		const capacityWait = { message: 'no room', since: '2026-10-01T00:00:00Z' };
		fleet.runs = [
			aRun({ id: 'a', state: 'provisioning', capacityWait }),
			aRun({ id: 'b', state: 'provisioning', capacityWait }),
			aRun({ id: 'q', state: 'pending' })
		];
		render(Capacity);
		expect(screen.getByText('0/4')).toBeInTheDocument();
		expect(screen.getByText('1 pending')).toBeInTheDocument();
		expect(screen.getByText('Waiting for capacity').nextElementSibling).toHaveTextContent('2');
	});

	it('shows no capacity row while nothing waits for it', () => {
		render(Capacity);
		expect(screen.queryByText('Waiting for capacity')).not.toBeInTheDocument();
	});

	it('links to the limits', () => {
		render(Capacity);
		expect(screen.getByRole('link', { name: /Limits/ })).toHaveAttribute(
			'href',
			'/system/provisioner#limits'
		);
	});

	it('says the numbers are paused while the tab was away', () => {
		fleet.paused = true;
		render(Capacity);
		expect(screen.getAllByText('paused').length).toBeGreaterThan(0);
	});

	it('is one line to the limits on a phone', () => {
		asPhone();
		fleet.runs = [
			aRun({ id: 'a', envId: 'e1' }),
			aRun({ id: 'q', state: 'pending', title: 'Waiting' })
		];
		render(Capacity);
		expect(
			screen.getByRole('link', { name: 'Runs 1/4 · Environments 1/6 · 1 queued' })
		).toHaveAttribute('href', '/system/provisioner#limits');
		expect(screen.queryByRole('meter')).not.toBeInTheDocument();
		expect(screen.queryByText('paused')).not.toBeInTheDocument();
	});

	it('adds the runs waiting for capacity to the phone line', () => {
		asPhone();
		fleet.runs = [
			aRun({
				id: 'a',
				state: 'provisioning',
				capacityWait: { message: 'no room', since: '2026-10-01T00:00:00Z' }
			})
		];
		render(Capacity);
		expect(
			screen.getByRole('link', {
				name: 'Runs 0/4 · Environments 0/6 · 0 queued · 1 waiting for capacity'
			})
		).toBeInTheDocument();
	});

	it('still says paused on a phone, and a missing cap as a dash', () => {
		asPhone();
		fleet.limits = null;
		fleet.paused = true;
		render(Capacity);
		expect(screen.getByRole('link', { name: /Runs 0\/– · Environments 0\/–/ })).toBeInTheDocument();
		expect(screen.getAllByText('paused').length).toBeGreaterThan(0);
	});
});
