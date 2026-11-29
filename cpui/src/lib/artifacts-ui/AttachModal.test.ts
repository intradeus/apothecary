import { fireEvent, render, screen, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { flushSync } from 'svelte';
import { describe, expect, it, vi } from 'vitest';
import type { UploadLimits } from '$lib/domain';
import { bound } from '$test/fixtures/designsystem.svelte';
import { aFile } from '$test/fixtures/run.svelte';
import AttachModal from './AttachModal.svelte';

vi.mock(
	'$lib/artifacts-ui/ArtifactsBrowser.svelte',
	() => import('$test/fixtures/ArtifactsBrowserStub.svelte')
);

const LIMITS: UploadLimits = { maxBytes: 1024, maxFiles: 3, mimeAllow: ['text/plain'] };

function setup(
	over: Partial<{ limits: UploadLimits | null; held: number; workshop: string }> = {}
) {
	const onbrowse = vi.fn();
	const onconfirm = vi.fn();
	const b = bound('open', true, { limits: LIMITS, held: 0, onbrowse, onconfirm, ...over });
	const view = render(AttachModal, b.props);
	return { ...b, ...view, onbrowse, onconfirm };
}
const dialog = () => screen.getByRole('dialog', { name: 'Attach files' });
const tab = (name: RegExp) => within(dialog()).getByRole('tab', { name });
const button = (name: string | RegExp) => within(dialog()).getByRole('button', { name });
const browser = () => screen.getByRole('region', { name: 'artifacts browser' });
const toArtifacts = () => userEvent.click(tab(/from artifacts/i));

describe('AttachModal', () => {
	it('is a large dialog that opens on the computer tab', () => {
		setup();
		expect(dialog()).toHaveClass('large');
		expect(tab(/from your computer/i)).toHaveAttribute('aria-selected', 'true');
		expect(within(dialog()).getByRole('group', { name: 'Drop files here' })).toBeInTheDocument();
		expect(within(dialog()).getByText('up to 1 KB each · text')).toBeInTheDocument();
		expect(screen.queryByRole('region', { name: 'artifacts browser' })).not.toBeInTheDocument();
	});

	it('shows the artifacts browser, picking, on the artifacts tab', async () => {
		setup();
		await toArtifacts();
		expect(browser()).toHaveAttribute('data-mode', 'pick');
		expect(within(dialog()).queryByRole('group', { name: 'Drop files here' })).toBeNull();
	});

	it('asks for the native file dialog from Browse…', async () => {
		const { onbrowse } = setup();
		await userEvent.click(button('Browse…'));
		expect(onbrowse).toHaveBeenCalledOnce();
	});

	it('takes the files offered, refusing inline what breaks the limits', () => {
		const { component } = setup();
		flushSync(() =>
			component.offer([
				aFile('a.txt'),
				aFile('big.txt', 'text/plain', 2048),
				aFile('x.zip', 'application/zip')
			])
		);
		expect(within(dialog()).getByText('a.txt')).toBeInTheDocument();
		expect(within(dialog()).getByText('over the 1 KB limit')).toBeInTheDocument();
		expect(within(dialog()).getByText('application/zip is not allowed')).toBeInTheDocument();
		expect(tab(/from your computer/i)).toHaveTextContent('1');
	});

	it('takes a drop on its zone', async () => {
		setup();
		const zone = within(dialog()).getByRole('group', { name: 'Drop files here' });
		await fireEvent.dragOver(zone);
		expect(zone).toHaveClass('over');
		await fireEvent.drop(zone, { dataTransfer: { files: [aFile('dropped.txt')] } });
		expect(zone).not.toHaveClass('over');
		expect(within(dialog()).getByText('dropped.txt')).toBeInTheDocument();
	});

	it('returns the files and the picked artifacts on Attach, and closes', async () => {
		const { component, onconfirm, current } = setup();
		const file = aFile('a.txt');
		flushSync(() => component.offer([file]));
		await toArtifacts();
		await userEvent.click(screen.getByRole('button', { name: 'pick plan.md' }));
		expect(tab(/from artifacts/i)).toHaveTextContent('1');

		await userEvent.click(button('Attach 2'));

		expect(onconfirm).toHaveBeenCalledExactlyOnceWith([
			file,
			expect.objectContaining({ snapshotId: 'snap-1', filename: 'plan.md', stageId: 'plan' })
		]);
		expect(current()).toBe(false);
	});

	it('has nothing to attach until something is chosen', () => {
		setup();
		expect(button('Attach')).toBeDisabled();
	});

	it('discards everything on Cancel', async () => {
		const { component, onconfirm, current } = setup();
		flushSync(() => component.offer([aFile('a.txt')]));
		await userEvent.click(button('Cancel'));
		expect(current()).toBe(false);
		expect(onconfirm).not.toHaveBeenCalled();
	});

	it('starts afresh when it opens again', async () => {
		const { component, props } = setup({ workshop: 'p1' });
		flushSync(() => component.offer([aFile('a.txt')]));
		await toArtifacts();
		await userEvent.click(screen.getByRole('button', { name: 'all workshops' }));

		props.open = false;
		flushSync();
		props.open = true;
		flushSync();

		expect(tab(/from your computer/i)).toHaveAttribute('aria-selected', 'true');
		expect(within(dialog()).queryByText('a.txt')).not.toBeInTheDocument();
		await toArtifacts();
		expect(browser()).toHaveAttribute('data-scope', 'p1');
	});

	it('scopes the artifacts to the workshop, never fixed, so it can be widened', async () => {
		setup({ workshop: 'p1' });
		await toArtifacts();
		expect(browser()).toHaveAttribute('data-scope', 'p1');
		expect(browser()).toHaveAttribute('data-project', '');
		await userEvent.click(screen.getByRole('button', { name: 'all workshops' }));
		expect(browser()).toHaveAttribute('data-scope', '');
	});

	it('caps the picks at the slots the held items and chosen files leave', async () => {
		const { component } = setup({ held: 1 });
		expect(within(dialog()).getByText('2 more files can be attached')).toBeInTheDocument();
		flushSync(() => component.offer([aFile('a.txt')]));
		await toArtifacts();
		expect(browser()).toHaveAttribute('data-max', '1');
		await userEvent.click(screen.getByRole('button', { name: 'pick plan.md' }));
		// Ticking does not lower the cap: the browser counts its own ticks.
		expect(browser()).toHaveAttribute('data-max', '1');
	});

	it('refuses a file past the slots, counting the picks', async () => {
		const { component } = setup({ held: 2 });
		await toArtifacts();
		await userEvent.click(screen.getByRole('button', { name: 'pick plan.md' }));
		await userEvent.click(tab(/from your computer/i));
		flushSync(() => component.offer([aFile('a.txt')]));
		expect(within(dialog()).getByText('at most 3 files')).toBeInTheDocument();
		expect(within(dialog()).getByText('0 more files can be attached')).toBeInTheDocument();
	});

	it('counts no slots and caps no picks while the limits are unknown', async () => {
		const { component } = setup({ limits: null });
		flushSync(() => component.offer([aFile('huge.zip', 'application/zip', 4096)]));
		expect(within(dialog()).getByText('huge.zip')).toBeInTheDocument();
		expect(dialog()).not.toHaveTextContent(/can be attached|each/);
		await toArtifacts();
		expect(browser()).toHaveAttribute('data-max', '');
	});

	it('names the kinds only when the allowlist names some', () => {
		setup({ limits: { ...LIMITS, mimeAllow: ['application/zip'] } });
		expect(within(dialog()).getByText('up to 1 KB each')).toBeInTheDocument();
	});

	it('removes a file it holds', async () => {
		const { component } = setup();
		flushSync(() => component.offer([aFile('a.txt')]));
		await userEvent.click(button('Remove a.txt'));
		expect(within(dialog()).queryByText('a.txt')).not.toBeInTheDocument();
	});
});
