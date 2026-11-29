import { createEvent, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { flushSync } from 'svelte';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { Attachable, PickedArtifact, UploadLimits } from '$lib/domain';
import { bound, settled } from '$test/fixtures/run-components';
import { aFile } from '$test/fixtures/run.svelte';
import AttachFiles from './AttachFiles.svelte';

// The picker reads the limits once a session, into module state. Every test
// sees this one object, so each states what it needs by writing to it.
const limits = vi.hoisted(() => ({
	maxBytes: 1024,
	maxFiles: 3,
	mimeAllow: [] as string[]
}));

vi.mock('$lib/api', () => ({
	api: {
		files: {
			limits: vi.fn(async () => limits),
			snapshotUrl: (id: string) => `/api/snapshots/${id}`
		}
	}
}));
vi.mock(
	'$lib/artifacts-ui/ArtifactsBrowser.svelte',
	() => import('$test/fixtures/ArtifactsBrowserStub.svelte')
);

const DEFAULTS: UploadLimits = {
	maxBytes: 1024,
	maxFiles: 3,
	mimeAllow: ['image/*', 'application/pdf', 'text/markdown', 'text/plain']
};

async function setup(initial: Attachable[] = [], over = {}) {
	const props = bound({ files: initial, ...over });
	const view = render(AttachFiles, { props });
	await settled();
	const input = view.container.querySelector('input[type="file"]') as HTMLInputElement;
	return { props, input, ...view };
}

const zone = () => screen.getByRole('button', { name: /drop files or browse/i });
const drop = (...files: File[]) => fireEvent.drop(zone(), { dataTransfer: { files } });
const dropEvent = (...files: File[]) => createEvent.drop(zone(), { dataTransfer: { files } });
const pick = (input: HTMLInputElement, ...files: File[]) =>
	userEvent.upload(input, files, { applyAccept: false });
const anArtifact = (over: Partial<PickedArtifact> = {}): PickedArtifact => ({
	snapshotId: 's9',
	filename: 'report.md',
	size: 512,
	mime: 'text/markdown',
	runId: '01RUNABCD',
	stageId: 'review',
	attempt: 1,
	name: 'report',
	...over
});
const dialog = () => screen.getByRole('dialog', { name: 'Attach files' });
const dialogGone = () =>
	waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

beforeEach(() => {
	Object.assign(limits, DEFAULTS, { mimeAllow: [...DEFAULTS.mimeAllow] });
	URL.createObjectURL = vi.fn(() => 'blob:preview'); // jsdom has none
});

describe('AttachFiles', () => {
	describe('the drop zone', () => {
		it('says what it takes', async () => {
			await setup();
			expect(zone()).toHaveTextContent('· max 1 KB · images, pdf, md, text');
		});

		it('leaves a compact one to the point', async () => {
			await setup([], { compact: true });
			expect(zone()).not.toHaveTextContent('max');
		});

		it('takes its label from the caller', async () => {
			await setup([], { label: 'Attach to your answer' });
			expect(screen.getByRole('button', { name: /attach to your answer/i })).toBeInTheDocument();
		});

		it('opens the attach dialog on a click, not the file dialog', async () => {
			const { input } = await setup();
			const click = vi.spyOn(input, 'click');
			await userEvent.click(zone());
			expect(dialog()).toBeInTheDocument();
			expect(click).not.toHaveBeenCalled();
		});

		it('lets the browser drop by cancelling the default', async () => {
			await setup();
			const e = dropEvent(aFile());
			fireEvent(zone(), e);
			expect(e.defaultPrevented).toBe(true);
		});

		it('lights up under a dragged file, and goes out when it leaves', async () => {
			await setup();
			await fireEvent.dragOver(zone());
			expect(zone()).toHaveClass('over');
			await fireEvent.dragLeave(zone());
			expect(zone()).not.toHaveClass('over');
		});

		it('goes out on a drop', async () => {
			await setup();
			await fireEvent.dragOver(zone());
			await drop(aFile());
			expect(zone()).not.toHaveClass('over');
		});

		it.each([
			['a normal one', {}],
			['a compact one', { compact: true }]
		])('takes a desktop drop on %s, lit while the file is over it', async (_, over) => {
			const { props } = await setup([], over);
			const file = aFile('a.txt');
			await fireEvent.dragEnter(zone());
			expect(zone()).toHaveClass('over');
			await fireEvent.drop(zone(), { dataTransfer: { files: [file] } });
			expect(props.files).toEqual([file]);
			expect(zone()).not.toHaveClass('over');
		});

		// The drag crosses from the zone onto its own label and glyph.
		it('stays lit while the drag moves over its children', async () => {
			await setup();
			const label = within(zone()).getByText(/drop files or browse/i);
			await fireEvent.dragEnter(zone());
			await fireEvent.dragEnter(label);
			await fireEvent.dragLeave(zone());
			expect(zone()).toHaveClass('over');
			await fireEvent.dragLeave(label);
			expect(zone()).not.toHaveClass('over');
		});

		it('does not light up while disabled', async () => {
			await setup([], { disabled: true });
			await fireEvent.dragEnter(zone());
			expect(zone()).not.toHaveClass('over');
		});
	});

	describe('taking files', () => {
		it('adds what is picked', async () => {
			const { input, props } = await setup();
			const file = aFile('a.txt');
			await pick(input, file);
			expect(props.files).toEqual([file]);
			expect(screen.getByText('a.txt')).toBeInTheDocument();
		});

		it('adds what is dropped', async () => {
			const { props } = await setup();
			const file = aFile('a.txt');
			await drop(file);
			expect(props.files).toEqual([file]);
		});

		it('adds to what is there', async () => {
			const first = aFile('a.txt');
			const { input, props } = await setup([first]);
			const second = aFile('b.txt');
			await pick(input, second);
			expect(props.files).toEqual([first, second]);
		});

		it('clears the input so the same file can be picked again', async () => {
			const { input } = await setup();
			await pick(input, aFile());
			expect(input.value).toBe('');
		});

		it('removes a chip', async () => {
			const a = aFile('a.txt');
			const b = aFile('b.txt');
			const { props } = await setup([a, b]);
			await userEvent.click(screen.getByRole('button', { name: 'Remove a.txt' }));
			expect(props.files).toEqual([b]);
			expect(screen.queryByText('a.txt')).not.toBeInTheDocument();
		});

		it('thumbnails an image from the picked file', async () => {
			const image = aFile('a.png', 'image/png');
			const { container } = await setup([image]);
			expect(URL.createObjectURL).toHaveBeenCalledWith(image);
			expect(container.querySelector('img')).toHaveAttribute('src', 'blob:preview');
		});

		it('gives a document no thumbnail', async () => {
			const { container } = await setup([aFile('a.txt')]);
			expect(container.querySelector('img')).toBeNull();
		});
	});

	describe('adding from elsewhere', () => {
		it('takes what add() offers, as a drop would', async () => {
			const { component, props } = await setup();
			const file = aFile('shot.png', 'image/png');
			flushSync(() => component.add([file]));
			expect(props.files).toEqual([file]);
		});

		it('holds its own selection when the parent binds none', async () => {
			const { component } = render(AttachFiles, {});
			await settled();
			flushSync(() => component.add([aFile('own.txt')]));
			expect(screen.getByText('own.txt')).toBeInTheDocument();
		});

		it('refuses through add() what a drop refuses', async () => {
			limits.maxFiles = 8;
			const eight = Array.from({ length: 8 }, (_, i) => aFile(`f${i}.txt`));
			const { component, props } = await setup(eight);
			flushSync(() =>
				component.add([
					aFile('big.txt', 'text/plain', 2048),
					aFile('x.zip', 'application/zip'),
					aFile('ninth.txt')
				])
			);
			expect(props.files).toEqual(eight);
			expect(screen.getByText('over the 1 KB limit')).toBeInTheDocument();
			expect(screen.getByText('application/zip is not allowed')).toBeInTheDocument();
			expect(screen.getByText('ninth.txt')).toBeInTheDocument();
		});

		it('holds its selection as it is while disabled', async () => {
			const first = aFile('a.txt');
			const { component, props } = await setup([first], { disabled: true });
			flushSync(() => component.add([aFile('b.txt'), aFile('big.txt', 'text/plain', 2048)]));
			await drop(aFile('c.txt'));
			expect(props.files).toEqual([first]);
			expect(screen.queryByText('over the 1 KB limit')).not.toBeInTheDocument();
			expect(zone()).toBeDisabled();
			expect(screen.queryByRole('button', { name: 'Remove a.txt' })).not.toBeInTheDocument();
		});
	});

	describe('the attach dialog', () => {
		const open = async () => {
			await userEvent.click(zone());
			return dialog();
		};
		const tab = (name: RegExp) => within(dialog()).getByRole('tab', { name });
		const browser = () => screen.getByRole('region', { name: 'artifacts browser' });

		it('opens the native file dialog from Browse…', async () => {
			const { input } = await setup();
			const click = vi.spyOn(input, 'click');
			await open();
			await userEvent.click(within(dialog()).getByRole('button', { name: 'Browse…' }));
			expect(click).toHaveBeenCalledOnce();
		});

		it('holds what is browsed until Attach, then adds it to the selection', async () => {
			const { input, props } = await setup();
			await open();
			const file = aFile('a.txt');
			await pick(input, file);
			expect(within(dialog()).getByText('a.txt')).toBeInTheDocument();
			expect(props.files).toEqual([]);

			await userEvent.click(within(dialog()).getByRole('button', { name: 'Attach 1' }));

			expect(props.files).toEqual([file]);
			await dialogGone();
		});

		it('takes what is dropped on its own zone, refusing inline what breaks the limits', async () => {
			await setup();
			await open();
			const good = aFile('good.txt');
			const drop = within(dialog()).getByRole('group', { name: 'Drop files here' });
			await fireEvent.dragEnter(drop);
			expect(drop).toHaveClass('over');
			await fireEvent.drop(drop, {
				dataTransfer: { files: [good, aFile('big.txt', 'text/plain', 2048)] }
			});
			expect(drop).not.toHaveClass('over');
			expect(within(dialog()).getByText('good.txt')).toBeInTheDocument();
			expect(within(dialog()).getByText('over the 1 KB limit')).toBeInTheDocument();
		});

		it('discards everything chosen on Cancel, and starts afresh next time', async () => {
			const { input, props } = await setup();
			await open();
			await pick(input, aFile('a.txt'));
			await userEvent.click(tab(/from artifacts/i));
			await userEvent.click(screen.getByRole('button', { name: 'pick plan.md' }));

			await userEvent.click(within(dialog()).getByRole('button', { name: 'Cancel' }));
			await dialogGone();
			expect(props.files).toEqual([]);

			await open();
			expect(tab(/from your computer/i)).toHaveAttribute('aria-selected', 'true');
			expect(within(dialog()).queryByText('a.txt')).not.toBeInTheDocument();
			expect(within(dialog()).getByRole('button', { name: 'Attach' })).toBeDisabled();
		});

		it('attaches a picked artifact as one, shown with its run and stage', async () => {
			const { props } = await setup();
			await open();
			await userEvent.click(tab(/from artifacts/i));
			expect(browser()).toHaveAttribute('data-mode', 'pick');
			await userEvent.click(screen.getByRole('button', { name: 'pick plan.md' }));
			await userEvent.click(within(dialog()).getByRole('button', { name: 'Attach 1' }));

			expect(props.files).toEqual([
				{
					snapshotId: 'snap-1',
					filename: 'plan.md',
					size: 2048,
					mime: 'text/markdown',
					runId: '01RUN0001',
					stageId: 'plan',
					attempt: 1,
					name: 'plan'
				}
			]);
			await dialogGone();
			expect(screen.getByText('plan.md')).toBeInTheDocument();
			expect(screen.getByText('r_0001 · plan')).toBeInTheDocument();
		});

		it('starts the artifacts scoped to the workshop, a scope that can be widened', async () => {
			await setup([], { workshop: 'p1' });
			await open();
			await userEvent.click(tab(/from artifacts/i));
			expect(browser()).toHaveAttribute('data-scope', 'p1');
			expect(browser()).toHaveAttribute('data-project', '');

			await userEvent.click(screen.getByRole('button', { name: 'all workshops' }));

			expect(browser()).toHaveAttribute('data-scope', '');
		});

		it('scopes nothing without a workshop', async () => {
			await setup();
			await open();
			await userEvent.click(tab(/from artifacts/i));
			expect(browser()).toHaveAttribute('data-scope', '');
		});

		it('caps the picks at the slots left, counting what is held and browsed', async () => {
			const { input } = await setup([anArtifact()]);
			await open();
			expect(within(dialog()).getByText('2 more files can be attached')).toBeInTheDocument();
			await pick(input, aFile('a.txt'));
			expect(within(dialog()).getByText('1 more file can be attached')).toBeInTheDocument();
			await userEvent.click(tab(/from artifacts/i));
			expect(browser()).toHaveAttribute('data-max', '1');
		});

		it('refuses a browsed file past the slots the picks took', async () => {
			limits.maxFiles = 2;
			const { input } = await setup([aFile('held.txt')]);
			await open();
			await userEvent.click(tab(/from artifacts/i));
			await userEvent.click(screen.getByRole('button', { name: 'pick plan.md' }));
			await userEvent.click(tab(/from your computer/i));
			await pick(input, aFile('third.txt'));
			expect(within(dialog()).getByText('at most 2 files')).toBeInTheDocument();
			expect(within(dialog()).getByText('0 more files can be attached')).toBeInTheDocument();
		});

		it('says what each file may be', async () => {
			await setup();
			await open();
			expect(
				within(dialog()).getByText(/up to 1 KB each · images, pdf, md, text/)
			).toBeInTheDocument();
		});

		it('forgets the refusals it showed once the dialog attaches', async () => {
			const { input } = await setup();
			await pick(input, aFile('bad.zip', 'application/zip'));
			await open();
			await pick(input, aFile('ok.txt'));
			await userEvent.click(within(dialog()).getByRole('button', { name: 'Attach 1' }));
			await dialogGone();
			expect(screen.queryByText('bad.zip')).not.toBeInTheDocument();
		});

		it('removes a file it holds before attaching', async () => {
			const { input } = await setup();
			await open();
			await pick(input, aFile('a.txt'));
			await userEvent.click(within(dialog()).getByRole('button', { name: 'Remove a.txt' }));
			expect(within(dialog()).queryByText('a.txt')).not.toBeInTheDocument();
		});
	});

	describe('picked artifacts', () => {
		it('show as chips with their run and stage, and can be removed', async () => {
			const file = aFile('a.txt');
			const { props } = await setup([anArtifact(), file]);
			expect(screen.getByText('report.md')).toBeInTheDocument();
			expect(screen.getByText('r_abcd · review')).toBeInTheDocument();

			await userEvent.click(screen.getByRole('button', { name: 'Remove report.md' }));

			expect(props.files).toEqual([file]);
		});

		it('thumbnail an image from the stored artifact', async () => {
			const { container } = await setup([anArtifact({ mime: 'image/png' })]);
			expect(container.querySelector('img')).toHaveAttribute('src', '/api/snapshots/s9');
		});

		it('give a document no thumbnail', async () => {
			const { container } = await setup([anArtifact()]);
			expect(container.querySelector('img')).toBeNull();
		});

		it('cannot be removed while disabled', async () => {
			await setup([anArtifact()], { disabled: true });
			expect(screen.queryByRole('button', { name: 'Remove report.md' })).not.toBeInTheDocument();
		});

		it('count toward the file limit with the files', async () => {
			limits.maxFiles = 2;
			const { input, props } = await setup([anArtifact()]);
			await pick(input, aFile('a.txt'), aFile('b.txt'));
			expect(props.files.map((f) => f.name)).toEqual(['report', 'a.txt']);
			expect(screen.getByText('at most 2 files')).toBeInTheDocument();
		});
	});

	describe('refusing a file', () => {
		it('refuses one over the size limit, with the limit', async () => {
			const { input, props } = await setup();
			await pick(input, aFile('big.txt', 'text/plain', 2048));
			expect(props.files).toEqual([]);
			expect(screen.getByText('big.txt')).toBeInTheDocument();
			expect(screen.getByText('over the 1 KB limit')).toBeInTheDocument();
		});

		it('takes a file of exactly the limit', async () => {
			const { input, props } = await setup();
			await pick(input, aFile('fits.txt', 'text/plain', 1024));
			expect(props.files).toHaveLength(1);
		});

		it('refuses a type off the allowlist, naming it', async () => {
			const { input, props } = await setup();
			await pick(input, aFile('x.zip', 'application/zip'));
			expect(props.files).toEqual([]);
			expect(screen.getByText('application/zip is not allowed')).toBeInTheDocument();
		});

		it.each([
			['a wildcard', 'image/webp'],
			['an exact match', 'application/pdf'],
			['a parameter on the type', 'text/plain; charset=utf-8']
		])('takes %s', async (_, type) => {
			const { input, props } = await setup();
			await pick(input, aFile('ok', type));
			expect(props.files).toHaveLength(1);
		});

		it('lets an unknown type through for the server to sniff', async () => {
			const { input, props } = await setup();
			await pick(input, aFile('mystery', ''));
			expect(props.files).toHaveLength(1);
		});

		it('takes up to the file limit, counting what is there, and refuses the rest', async () => {
			limits.maxFiles = 2;
			const { input, props } = await setup([aFile('a.txt')]);
			const second = aFile('b.txt');
			await pick(input, second, aFile('c.txt'));
			expect(props.files.map((f) => f.name)).toEqual(['a.txt', 'b.txt']);
			expect(screen.getByText('at most 2 files')).toBeInTheDocument();
		});

		it('says file, singular, for a limit of one', async () => {
			limits.maxFiles = 1;
			const { input } = await setup([aFile('a.txt')]);
			await pick(input, aFile('b.txt'));
			expect(screen.getByText('at most 1 file')).toBeInTheDocument();
		});

		it('keeps the good files of a mixed pick', async () => {
			const { input, props } = await setup();
			await pick(input, aFile('good.txt'), aFile('bad.zip', 'application/zip'));
			expect(props.files.map((f) => f.name)).toEqual(['good.txt']);
			expect(screen.getByText('bad.zip')).toBeInTheDocument();
		});

		it('offers no way to remove a refused file', async () => {
			const { input } = await setup();
			await pick(input, aFile('bad.zip', 'application/zip'));
			expect(screen.queryByRole('button', { name: /remove/i })).not.toBeInTheDocument();
		});

		it('forgets the refusals on a drop that brings nothing', async () => {
			const { input } = await setup();
			await pick(input, aFile('bad.zip', 'application/zip'));
			await fireEvent.drop(zone());
			expect(screen.queryByText('bad.zip')).not.toBeInTheDocument();
		});

		it('forgets the refusals on the next pick', async () => {
			const { input } = await setup();
			await pick(input, aFile('bad.zip', 'application/zip'));
			await pick(input, aFile('good.txt'));
			expect(screen.queryByText('bad.zip')).not.toBeInTheDocument();
		});

		// Two same-named files dropped from different folders.
		it('lists two refused files with the same name', async () => {
			await setup();
			const twins = [aFile('dup.zip', 'application/zip'), aFile('dup.zip', 'application/zip')];
			zone().dispatchEvent(dropEvent(...twins));
			flushSync(); // the throw lands here, in the test, not as an unhandled error
			expect(screen.getAllByText('dup.zip')).toHaveLength(2);
		});
	});

	it('reads the limits once, for every picker', async () => {
		await setup();
		await setup();
		expect(vi.mocked(api.files.limits).mock.calls.length).toBeLessThanOrEqual(1);
	});

	// The first test in the file to mount would see this, so a module reload
	// gives this test a picker whose limits have not been read.
	it('takes anything while the limits are unknown, leaving it to the server', async () => {
		vi.resetModules();
		const fresh = await import('$lib/api');
		vi.mocked(fresh.api.files.limits).mockResolvedValue(null as never);
		const testing = await import('@testing-library/svelte');
		const { default: Picker } = await import('./AttachFiles.svelte');
		const { bound: freshBound } = await import('$test/fixtures/run-components');

		const props = freshBound({ files: [] as File[] });
		const view = testing.render(Picker, { props });
		await settled();
		const input = view.container.querySelector('input[type="file"]') as HTMLInputElement;

		await pick(input, aFile('huge.zip', 'application/zip', 4096));

		expect(props.files).toHaveLength(1);
		expect(testing.screen.getByRole('button', { name: /drop files/i })).not.toHaveTextContent(
			'max'
		);
		view.unmount();
	});
});
