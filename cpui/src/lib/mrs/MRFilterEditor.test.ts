import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { fleet } from '$lib/app/fleet.svelte';
import type { ViewFilters } from '$lib/domain/view';
import { aWorkshop, bindable, choose } from '$test/fixtures/app.svelte';
import { asPhone } from '$test/helpers';
import MRFilterEditor from './MRFilterEditor.svelte';

vi.mock('$lib/api', () => ({ api: { projects: { mrLabels: vi.fn() } } }));

/** The editor on a sheet that keeps what it emits, as the view sheet does. */
function setup(filters: ViewFilters = {}, projectId = 'p1') {
	const props = bindable({
		filters,
		projectId,
		onchange: vi.fn((f: ViewFilters) => {
			props.filters = f;
		})
	});
	render(MRFilterEditor, props);
	return props;
}
const group = (name: string) => screen.getByRole('radiogroup', { name });
const pick = (groupName: string, option: string) =>
	userEvent.click(within(group(groupName)).getByRole('radio', { name: option }));

beforeEach(() => {
	vi.resetAllMocks();
	fleet.projects = [
		aWorkshop({
			id: 'p1',
			name: 'shop',
			repos: [
				{ name: 'docs', url: 'https://x/docs', locator: 'o/docs', defaultBranch: 'main' },
				{ name: 'context', url: 'https://x/ctx', defaultBranch: 'main' }
			]
		}),
		aWorkshop({ id: 'p2', name: 'docs site' })
	];
	vi.mocked(api.projects.mrLabels).mockResolvedValue(['bug', 'ready']);
});

describe('MRFilterEditor', () => {
	it("offers the workshop's published repositories, and reads the labels of the one picked", async () => {
		const props = setup();
		await waitFor(() => expect(api.projects.mrLabels).toHaveBeenCalledWith('p1', undefined));
		await userEvent.click(screen.getByRole('combobox', { name: 'Repository' }));
		expect(
			screen.getAllByRole('option').map((o) => o.textContent?.replace('✓', '').trim())
		).toEqual(['Every repository', 'The main repository', 'docs']);
		await userEvent.click(screen.getByRole('option', { name: 'docs' }));
		expect(props.filters).toEqual({ repo: 'docs' });
		await waitFor(() => expect(api.projects.mrLabels).toHaveBeenLastCalledWith('p1', 'docs'));
	});

	it('keeps a repository the view names that the workshop no longer has', async () => {
		setup({ repo: 'old' });
		await userEvent.click(screen.getByRole('combobox', { name: 'Repository' }));
		expect(screen.getByRole('option', { name: 'old' })).toBeInTheDocument();
	});

	it("reads the filters' workshop rather than the page's", async () => {
		const props = setup({}, '');
		expect(api.projects.mrLabels).not.toHaveBeenCalled();
		await choose('Workshop', 'docs site');
		expect(props.filters).toEqual({ workshop: 'p2' });
		await waitFor(() => expect(api.projects.mrLabels).toHaveBeenCalledWith('p2', undefined));
	});

	it('filters on the state; open is no filter', async () => {
		const props = setup();
		expect(within(group('State')).getByRole('radio', { name: 'Open' })).toBeChecked();
		await pick('State', 'Merged');
		expect(props.filters).toEqual({ mrs: { state: 'merged' } });
		await pick('State', 'Any');
		expect(props.filters).toEqual({ mrs: { state: 'any' } });
		await pick('State', 'Open');
		expect(props.filters).toEqual({});
	});

	it('filters on draft and approved, either being no filter', async () => {
		const props = setup();
		await pick('Draft', 'Ready');
		await pick('Approved', 'Not approved');
		expect(props.filters).toEqual({ mrs: { draft: 'no', approved: 'no' } });
		await pick('Draft', 'Either');
		expect(props.filters).toEqual({ mrs: { approved: 'no' } });
	});

	it('filters on assignee, author and reviewer, none of them unassigned', async () => {
		const props = setup();
		await pick('Assignee', 'Me');
		await pick('Author', 'Me');
		await pick('Reviewer', 'Me');
		expect(props.filters).toEqual({
			mrs: { assignee: { me: true }, author: { me: true }, reviewer: { me: true } }
		});
		expect(within(group('Reviewer')).queryByRole('radio', { name: 'Unassigned' })).toBeNull();
	});

	it('takes the target branch and free text, trimmed', async () => {
		const props = setup();
		await userEvent.type(screen.getByLabelText('Target branch'), ' main {Tab}');
		await userEvent.type(screen.getByLabelText('Search'), 'login{Tab}');
		expect(props.filters).toEqual({ text: 'login', mrs: { target: 'main' } });
	});

	it("suggests the labels of the view's repositories, and takes only those", async () => {
		const props = setup({ workshop: 'p1' });
		await userEvent.click(await screen.findByRole('combobox', { name: 'Add a label' }));
		await userEvent.click(screen.getByRole('option', { name: 'ready' }));
		expect(props.filters).toEqual({ workshop: 'p1', mrs: { labels: ['ready'] } });
		await userEvent.type(screen.getByPlaceholderText('Type a label…'), 'other{Enter}');
		expect(screen.getByText(/other: not one of the labels it lists/)).toBeInTheDocument();
	});

	it('reads the labels of every repository the view reads', async () => {
		vi.mocked(api.projects.mrLabels).mockImplementation(async (_id, repo) =>
			repo === 'docs' ? ['backend'] : ['bug']
		);
		const props = setup({ workshop: 'p1' });
		await waitFor(() => expect(api.projects.mrLabels).toHaveBeenCalledWith('p1', 'docs'));
		expect(api.projects.mrLabels).toHaveBeenCalledWith('p1', undefined);
		await userEvent.click(await screen.findByRole('combobox', { name: 'Add a label' }));
		expect(screen.getAllByRole('option').map((o) => o.textContent?.trim())).toEqual([
			'bug',
			'backend'
		]);
		await userEvent.keyboard('{Escape}');
		await userEvent.type(screen.getByPlaceholderText('Type a label…'), 'backend{Enter}');
		expect(props.filters).toEqual({ workshop: 'p1', mrs: { labels: ['backend'] } });
	});

	it("takes any label on the page's workshop, whose labels only suggest", async () => {
		const props = setup();
		expect(await screen.findByRole('combobox', { name: 'Add a label' })).toBeInTheDocument();
		await userEvent.type(screen.getByPlaceholderText('Type a label…'), 'other{Enter}');
		expect(props.filters).toEqual({ mrs: { labels: ['other'] } });
	});

	it('takes any label when the labels cannot be read, and says why', async () => {
		vi.mocked(api.projects.mrLabels).mockRejectedValue(new Error('no token'));
		const props = setup();
		expect(await screen.findByText('Couldn’t read the labels: no token')).toBeInTheDocument();
		await userEvent.type(screen.getByPlaceholderText('Type a label…'), 'urgent{Enter}');
		expect(props.filters).toEqual({ mrs: { labels: ['urgent'] } });
	});

	it("takes any label when one repository's labels cannot be read", async () => {
		vi.mocked(api.projects.mrLabels).mockImplementation(async (_id, repo) => {
			if (repo === 'docs') throw new Error('no token');
			return ['bug'];
		});
		const props = setup({ workshop: 'p1' });
		expect(await screen.findByText('Couldn’t read the labels: no token')).toBeInTheDocument();
		await userEvent.type(screen.getByPlaceholderText('Type a label…'), 'site-only{Enter}');
		expect(props.filters).toEqual({ workshop: 'p1', mrs: { labels: ['site-only'] } });
	});

	it.each([
		['listed', ['help wanted']],
		['not listed', []]
	])('keeps the spaces of a label, typed or pasted, its labels %s', async (_, listed) => {
		vi.mocked(api.projects.mrLabels).mockResolvedValue(listed);
		const props = setup({ workshop: 'p1' });
		await waitFor(() => expect(api.projects.mrLabels).toHaveBeenCalledTimes(2));
		const box = screen.getByPlaceholderText('Type a label…');
		await userEvent.type(box, 'help wanted{Enter}');
		expect(props.filters).toEqual({ workshop: 'p1', mrs: { labels: ['help wanted'] } });
		await userEvent.click(box);
		await userEvent.paste('help wanted, help wanted\n');
		expect(props.filters).toEqual({ workshop: 'p1', mrs: { labels: ['help wanted'] } });
		expect(screen.queryByText(/not one of the labels/)).not.toBeInTheDocument();
	});

	it('reads the labels again for a new scope only, not for another filter or a name typed', async () => {
		setup({ workshop: 'p1' });
		await waitFor(() => expect(api.projects.mrLabels).toHaveBeenCalledTimes(2));
		await pick('State', 'Merged');
		await pick('Draft', 'Ready');
		await pick('Approved', 'Not approved');
		await pick('Author', 'Someone');
		await userEvent.type(screen.getByLabelText('Username'), 'bob');
		expect(api.projects.mrLabels).toHaveBeenCalledTimes(2);
		await choose('Repository', 'docs');
		await waitFor(() => expect(api.projects.mrLabels).toHaveBeenCalledTimes(3));
		expect(api.projects.mrLabels).toHaveBeenLastCalledWith('p1', 'docs');
	});

	it('on a phone, every control is a target the touch rules give min-height: var(--hit)', async () => {
		asPhone();
		const { container } = render(MRFilterEditor, {
			filters: {},
			onchange: vi.fn(),
			projectId: 'p1'
		});
		await screen.findByRole('combobox', { name: 'Add a label' });
		// (pointer: coarse) in components.css raises every button, every
		// segmented strip and every text field to --hit.
		const controls = container.querySelectorAll(
			'button, input, select, textarea, a, [role="radio"]'
		);
		expect(controls.length).toBeGreaterThan(0);
		for (const c of controls) {
			if (c.matches('[role="radio"]')) expect(c.closest('.seg')).not.toBeNull();
			else expect(c.matches('button, input')).toBe(true);
		}
		for (const seg of container.querySelectorAll('[role="radiogroup"]'))
			expect(seg).toHaveClass('seg');
		// Help a field doesn't need to be filled in stays off a phone.
		for (const help of container.querySelectorAll('.help')) expect(help).toHaveClass('wide-only');
	});
});
