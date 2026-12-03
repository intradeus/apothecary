import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { Configuration, ConfigurationDefault, Project } from '$lib/domain';
import { aConfiguration, aDefault, aViewerProject } from '$test/fixtures';
import { aWorkshop, choose } from '$test/fixtures/app.svelte';
import { deferred } from '$test/helpers';
import ConfigurationDefaults from './ConfigurationDefaults.svelte';

vi.mock('$lib/api', () => ({
	api: { configurations: { setDefault: vi.fn(), removeDefault: vi.fn() } }
}));

const careful = aConfiguration({ id: 'c1', name: 'Careful', flowName: 'builder' });
const fast = aConfiguration({ id: 'c2', name: 'Fast', flowName: 'builder' });
const reviewer = aConfiguration({
	id: 'c3',
	name: 'One-time reviewer',
	flowName: 'reviewer',
	operatesOn: 'merge_request'
});
const all = [careful, fast, reviewer];

function setup(
	defaults: ConfigurationDefault[] = [],
	configurations: Configuration[] = all,
	project: Project = aWorkshop({ id: 'p1' })
) {
	const onchanged = vi.fn();
	render(ConfigurationDefaults, { project, configurations, defaults, onchanged });
	return { onchanged };
}
const picker = (name: string | RegExp) => screen.getByRole('combobox', { name });
const optionNames = async (name: string | RegExp) => {
	await userEvent.click(picker(name));
	const names = (await screen.findAllByRole('option')).map((o) => o.textContent?.trim());
	await userEvent.keyboard('{Escape}');
	return names;
};

beforeEach(() => {
	vi.resetAllMocks();
	vi.mocked(api.configurations.setDefault).mockResolvedValue(aDefault());
	vi.mocked(api.configurations.removeDefault).mockResolvedValue(undefined);
});

describe('ConfigurationDefaults', () => {
	it('has a line per kind, and says none is set yet', () => {
		setup();
		expect(picker('Any ticket')).toBeInTheDocument();
		expect(picker('Merge requests')).toBeInTheDocument();
		expect(picker('Runs on nothing')).toBeInTheDocument();
		expect(screen.getByText(/No defaults yet/)).toBeInTheDocument();
		expect(screen.getAllByText('not set')).toHaveLength(3);
	});

	it('offers each line only the configurations whose flow starts on its kind', async () => {
		setup();
		expect(await optionNames('Any ticket')).toEqual([
			expect.stringContaining('Careful'),
			expect.stringContaining('Fast')
		]);
		expect(await optionNames('Merge requests')).toEqual([
			expect.stringContaining('One-time reviewer')
		]);
	});

	it('says no configuration fits, and cannot be picked, where none does', () => {
		setup();
		expect(picker('Runs on nothing')).toBeDisabled();
		expect(picker('Runs on nothing')).toHaveTextContent('— no configuration fits —');
	});

	it('sets a default, then reads them again', async () => {
		const { onchanged } = setup();
		await choose('Any ticket', /Careful/);
		expect(api.configurations.setDefault).toHaveBeenCalledWith('p1', 'ticket', '', 'c1');
		await waitFor(() => expect(onchanged).toHaveBeenCalledOnce());
	});

	it('shows the default with its flow, and removes it with none', async () => {
		const { onchanged } = setup([
			aDefault({ configurationId: 'c1', configurationName: 'Careful' })
		]);
		expect(picker('Any ticket')).toHaveTextContent('Careful');
		expect(screen.queryByText(/No defaults yet/)).not.toBeInTheDocument();
		expect(screen.getByText('builder')).toBeInTheDocument();

		await choose('Any ticket', '— none —');
		expect(api.configurations.removeDefault).toHaveBeenCalledWith('p1', 'ticket', '');
		await waitFor(() => expect(onchanged).toHaveBeenCalled());
	});

	it("shows a default's problem, keeping the configuration that no longer fits", () => {
		setup([
			aDefault({
				kind: 'merge_request',
				configurationId: 'c1',
				configurationName: 'Careful',
				problem: 'its flow starts on a ticket now'
			})
		]);
		expect(picker('Merge requests')).toHaveTextContent('Careful');
		expect(screen.getByText('Skipped: its flow starts on a ticket now')).toBeInTheDocument();
	});

	it('shows a refusal by its line', async () => {
		vi.mocked(api.configurations.setDefault).mockRejectedValue(new Error('flow starts on nothing'));
		const { onchanged } = setup();
		await choose('Any ticket', /Fast/);
		expect(await screen.findByRole('alert')).toHaveTextContent('flow starts on nothing');
		expect(onchanged).not.toHaveBeenCalled();
	});

	it('holds a line while its change is on its way', async () => {
		const held = deferred<ConfigurationDefault>();
		vi.mocked(api.configurations.setDefault).mockReturnValue(held.promise);
		setup();
		await choose('Any ticket', /Fast/);
		expect(picker('Any ticket')).toBeDisabled();
		held.resolve(aDefault());
		await waitFor(() => expect(picker('Any ticket')).toBeEnabled());
	});

	describe('a type of ticket given its own', () => {
		it('lists a line per type that has one, in the types’ order', () => {
			setup([
				aDefault({ type: 'hotfix', configurationId: 'c2', configurationName: 'Fast' }),
				aDefault({ type: 'fix', configurationId: 'c2', configurationName: 'Fast' })
			]);
			const lines = screen.getAllByRole('combobox').map((c) => c.getAttribute('aria-label'));
			expect(lines.slice(0, 3)).toEqual(['Any ticket', 'Fixes (fix)', 'Hotfixes (hotfix)']);
		});

		it('adds a type, which then takes a ticket configuration', async () => {
			setup();
			await choose('Add a type', 'Fixes (fix)');
			expect(picker('Fixes (fix)')).toHaveTextContent('— none —');
			await choose('Fixes (fix)', /Fast/);
			expect(api.configurations.setDefault).toHaveBeenCalledWith('p1', 'ticket', 'fix', 'c2');
		});

		it('no longer offers a type that has its line', async () => {
			setup([aDefault({ type: 'fix', configurationId: 'c2', configurationName: 'Fast' })]);
			expect(await optionNames('Add a type')).not.toContain('Fixes (fix)');
		});

		it('removes a type’s default', async () => {
			const { onchanged } = setup([
				aDefault({ type: 'fix', configurationId: 'c2', configurationName: 'Fast' })
			]);
			await userEvent.click(screen.getByRole('button', { name: 'Remove Fixes (fix)' }));
			expect(api.configurations.removeDefault).toHaveBeenCalledWith('p1', 'ticket', 'fix');
			await waitFor(() => expect(onchanged).toHaveBeenCalled());
		});

		it('drops a type added and not set, asking nothing', async () => {
			setup();
			await choose('Add a type', 'Docs (docs)');
			await userEvent.click(screen.getByRole('button', { name: 'Remove Docs (docs)' }));
			expect(screen.queryByRole('combobox', { name: 'Docs (docs)' })).not.toBeInTheDocument();
			expect(api.configurations.removeDefault).not.toHaveBeenCalled();
		});
	});

	it('is read-only without project:author', () => {
		setup(
			[aDefault({ type: 'fix', configurationId: 'c2', configurationName: 'Fast' })],
			all,
			aViewerProject({ id: 'p1' })
		);
		expect(picker('Any ticket')).toBeDisabled();
		expect(screen.getByRole('button', { name: 'Remove Fixes (fix)' })).toBeDisabled();
		expect(screen.queryByRole('combobox', { name: 'Add a type' })).not.toBeInTheDocument();
		expect(within(document.body).getAllByTitle(/does not allow this/).length).toBeGreaterThan(0);
	});
});
