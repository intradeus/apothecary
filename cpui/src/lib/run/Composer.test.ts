import { createEvent, fireEvent, render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { tick } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import { session } from '$lib/app/session.svelte';
import type { Me } from '$lib/domain';
import { aHold, settled } from '$test/fixtures/run-components';
import { aFile } from '$test/fixtures/run.svelte';
import { deferred } from '$test/helpers';
import { pickArtifact } from '$test/fixtures/artifacts';
import { makeAnnotation } from './annotation';
import { ComposerRegistry } from './composerTarget.svelte';
import Composer from './Composer.svelte';

vi.mock('$lib/api', () => ({
	api: {
		runs: { sendMessage: vi.fn() },
		files: { upload: vi.fn(), fromSnapshots: vi.fn(), limits: vi.fn(), snapshotUrl: vi.fn() }
	}
}));
vi.mock(
	'$lib/artifacts-ui/ArtifactsBrowser.svelte',
	() => import('$test/fixtures/ArtifactsBrowserStub.svelte')
);

const LIMITS = { maxBytes: 1024, maxFiles: 8, mimeAllow: ['image/*', 'text/plain'] };
const shot = () => aFile('shot.png', 'image/png');
function paste(...files: File[]) {
	const e = createEvent.paste(box(), { clipboardData: { files } });
	fireEvent(box(), e);
	return e;
}

const box = () => screen.getByRole('textbox', { name: 'Message the agent' });
const stopNow = () => screen.queryByRole('checkbox', { name: 'Stop the agent now' });
const sendBtn = () => screen.getByRole('button', { name: 'Send' });
const base = () => ({ runId: 'r1', composers: new ComposerRegistry() });

function held(over: Partial<Parameters<typeof render<typeof Composer>>[1]> = {}) {
	const onsent = vi.fn();
	const onfailed = vi.fn();
	render(Composer, { ...base(), onsent, onfailed, hold: aHold(), ...over });
	return { onsent, onfailed };
}

describe('Composer', () => {
	beforeEach(() => {
		vi.resetAllMocks();
		vi.mocked(api.runs.sendMessage).mockResolvedValue(undefined as never);
		vi.mocked(api.files.limits).mockResolvedValue(LIMITS);
		vi.mocked(api.files.upload).mockResolvedValue([{ id: 'att-1' }] as never);
		URL.createObjectURL = vi.fn(() => 'blob:preview'); // jsdom has none
	});

	describe('before a take-over', () => {
		it('is only the Take over button, stopping the agent by default', () => {
			render(Composer, { ...base(), onsent: vi.fn() });

			expect(screen.getByText('Take over to talk to the agent')).toBeInTheDocument();
			expect(screen.getByRole('button', { name: 'Take over' })).toBeEnabled();
			expect(stopNow()).toBeChecked();
			expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
			expect(screen.queryByRole('button', { name: 'Send' })).not.toBeInTheDocument();
			expect(screen.queryByRole('button', { name: 'Release' })).not.toBeInTheDocument();
		});

		it('holds the button and the box while the take-over is on its way', async () => {
			const taking = deferred<boolean>();
			const ontakeover = vi.fn(() => taking.promise);
			render(Composer, { ...base(), onsent: vi.fn(), ontakeover });
			const btn = screen.getByRole('button', { name: 'Take over' });

			await userEvent.click(btn);
			expect(ontakeover).toHaveBeenCalledExactlyOnceWith(true);
			expect(btn).toBeDisabled();
			expect(btn).toHaveAttribute('aria-busy', 'true');
			expect(stopNow()).toBeDisabled();

			taking.resolve(false);
			await vi.waitFor(() => expect(btn).toBeEnabled());
			expect(stopNow()).toBeEnabled();
		});

		it('takes over passively with the box unchecked', async () => {
			const ontakeover = vi.fn(async () => true);
			render(Composer, { ...base(), onsent: vi.fn(), ontakeover });

			await userEvent.click(stopNow()!);
			expect(stopNow()).not.toBeChecked();
			await userEvent.click(screen.getByRole('button', { name: 'Take over' }));
			expect(ontakeover).toHaveBeenCalledExactlyOnceWith(false);
		});

		it('stops the agent again on the next take-over, after a passive one is released', async () => {
			const ontakeover = vi.fn(async () => true);
			const { rerender } = render(Composer, { ...base(), onsent: vi.fn(), ontakeover });
			await userEvent.click(stopNow()!);
			await userEvent.click(screen.getByRole('button', { name: 'Take over' }));
			expect(ontakeover).toHaveBeenLastCalledWith(false);

			await rerender({ hold: aHold() });
			await rerender({ hold: undefined });
			expect(stopNow()).toBeChecked();
			await userEvent.click(screen.getByRole('button', { name: 'Take over' }));
			expect(ontakeover).toHaveBeenLastCalledWith(true);
		});

		it('offers the button again when a take-over is refused', async () => {
			const ontakeover = vi.fn(async () => false);
			render(Composer, { ...base(), onsent: vi.fn(), ontakeover });
			const btn = screen.getByRole('button', { name: 'Take over' });

			await userEvent.click(btn);
			await vi.waitFor(() => expect(btn).toBeEnabled());
			expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
		});
	});

	describe('while held', () => {
		it('names the hold, its clock and its messages', () => {
			const since = '2026-10-31T12:00:00Z';
			held({
				hold: aHold({ since, messages: 2 }),
				now: new Date(since).getTime() + 252_000
			});

			expect(screen.getByText('In your hands · 4:12')).toBeInTheDocument();
			expect(screen.getByText('· 2 messages')).toBeInTheDocument();
			expect(box()).toHaveAttribute(
				'placeholder',
				'The agent is in your hands. Say what to change…'
			);
			expect(screen.queryByRole('button', { name: 'Take over' })).not.toBeInTheDocument();
			expect(stopNow()).not.toBeInTheDocument();
		});

		it('counts no messages until there is one, then one in the singular', async () => {
			const { rerender } = render(Composer, {
				...base(),
				onsent: vi.fn(),
				hold: aHold({ messages: 0 })
			});
			expect(screen.queryByText(/message$|messages$/)).not.toBeInTheDocument();

			await rerender({ hold: aHold({ messages: 1 }) });
			expect(screen.getByText('· 1 message')).toBeInTheDocument();
		});

		it('ticks the clock from the page', async () => {
			const since = '2026-10-31T12:00:00Z';
			const start = new Date(since).getTime();
			const { rerender } = render(Composer, {
				...base(),
				onsent: vi.fn(),
				hold: aHold({ since }),
				now: start + 9_000
			});
			expect(screen.getByText('In your hands · 0:09')).toBeInTheDocument();

			await rerender({ now: start + 3_725_000 });
			expect(screen.getByText('In your hands · 1:02:05')).toBeInTheDocument();
		});

		it('releases, and holds the button while that is on its way', async () => {
			const going = deferred<boolean>();
			const onrelease = vi.fn(() => going.promise);
			held({ onrelease });
			const btn = screen.getByRole('button', { name: 'Release' });

			await userEvent.click(btn);
			expect(onrelease).toHaveBeenCalledOnce();
			expect(btn).toBeDisabled();
			expect(btn).toHaveAttribute('aria-busy', 'true');

			going.resolve(true);
			await vi.waitFor(() => expect(btn).toBeEnabled());
		});

		it('reads "Handing back…" until the engine records the release', async () => {
			const onrelease = vi.fn(async () => true);
			held({ onrelease, releasing: true });
			const btn = screen.getByRole('button', { name: 'Handing back…' });

			expect(btn).toBeDisabled();
			expect(btn).toHaveAttribute('aria-busy', 'true');
			await userEvent.click(btn);
			expect(onrelease).not.toHaveBeenCalled();
		});

		it('still takes messages while the release is on record', () => {
			held({ releasing: true });
			expect(box()).toBeEnabled();
		});
	});

	describe('sending', () => {
		it('has nothing to send while the box is empty or blank', async () => {
			held();
			expect(sendBtn()).toBeDisabled();

			await userEvent.type(box(), '   ');
			expect(sendBtn()).toBeDisabled();

			await userEvent.type(box(), '{Enter}');
			expect(api.runs.sendMessage).not.toHaveBeenCalled();
		});

		it('sends the trimmed text on Enter and clears the box at once', async () => {
			const leaving = deferred<void>();
			vi.mocked(api.runs.sendMessage).mockReturnValue(leaving.promise as never);
			const { onsent } = held();

			await userEvent.type(box(), '  use the middleware  {Enter}');

			expect(onsent).toHaveBeenCalledExactlyOnceWith('use the middleware');
			expect(api.runs.sendMessage).toHaveBeenCalledExactlyOnceWith('r1', 'use the middleware', []);
			expect(box()).toHaveValue('');
			leaving.resolve();
		});

		it('sends with the button too', async () => {
			const { onsent } = held();

			await userEvent.type(box(), 'go on');
			await userEvent.click(sendBtn());

			expect(onsent).toHaveBeenCalledExactlyOnceWith('go on');
			expect(api.runs.sendMessage).toHaveBeenCalledExactlyOnceWith('r1', 'go on', []);
		});

		it('makes a newline of Shift+Enter', async () => {
			const { onsent } = held();

			await userEvent.type(box(), 'one{Shift>}{Enter}{/Shift}two');

			expect(box()).toHaveValue('one\ntwo');
			expect(onsent).not.toHaveBeenCalled();
		});

		// Enter confirms a candidate while an IME is composing (CJK input).
		it('leaves an Enter that confirms an IME composition alone', async () => {
			const { onsent } = held();
			await userEvent.type(box(), 'こんにちは');

			await fireEvent.keyDown(box(), { key: 'Enter', isComposing: true });

			expect(onsent).not.toHaveBeenCalled();
		});

		it('sends one message at a time', async () => {
			const leaving = deferred<void>();
			vi.mocked(api.runs.sendMessage).mockReturnValue(leaving.promise as never);
			const { onsent } = held();

			await userEvent.type(box(), 'first{Enter}');
			await userEvent.type(box(), 'second{Enter}');

			expect(onsent).toHaveBeenCalledOnce();
			expect(api.runs.sendMessage).toHaveBeenCalledOnce();
			expect(box()).toHaveValue('second');
			expect(sendBtn()).toBeDisabled();
			expect(sendBtn()).toHaveAttribute('aria-busy', 'true');

			leaving.resolve();
			await vi.waitFor(() => expect(sendBtn()).toBeEnabled());
		});

		it('gives a refused message back with the reason', async () => {
			vi.mocked(api.runs.sendMessage).mockRejectedValue(new Error('the hold has ended'));
			const { onfailed } = held();

			await userEvent.type(box(), 'go on{Enter}');

			await vi.waitFor(() => expect(box()).toHaveValue('go on'));
			expect(screen.getByText('the hold has ended')).toBeInTheDocument();
			expect(onfailed).toHaveBeenCalledExactlyOnceWith('go on');
			expect(sendBtn()).toBeEnabled();
		});

		it('keeps what was typed since when a message is refused', async () => {
			const leaving = deferred<void>();
			vi.mocked(api.runs.sendMessage).mockReturnValue(leaving.promise as never);
			const { onfailed } = held();

			await userEvent.type(box(), 'first{Enter}');
			await userEvent.type(box(), 'second');
			leaving.reject(new Error('nope'));

			await vi.waitFor(() => expect(onfailed).toHaveBeenCalledWith('first'));
			expect(box()).toHaveValue('second');
		});

		it('survives a refusal without an onfailed', async () => {
			vi.mocked(api.runs.sendMessage).mockRejectedValue(new Error('nope'));
			render(Composer, { ...base(), onsent: vi.fn(), hold: aHold() });

			await userEvent.type(box(), 'go on{Enter}');

			await vi.waitFor(() => expect(box()).toHaveValue('go on'));
		});

		it('clears the reason on the next try', async () => {
			vi.mocked(api.runs.sendMessage).mockRejectedValueOnce(new Error('nope'));
			held();
			await userEvent.type(box(), 'go on{Enter}');
			await screen.findByText('nope');

			await userEvent.type(box(), '{Enter}');

			await vi.waitFor(() => expect(screen.queryByText('nope')).not.toBeInTheDocument());
			expect(api.runs.sendMessage).toHaveBeenCalledTimes(2);
		});

		it('clears the reason when the hold is released', async () => {
			vi.mocked(api.runs.sendMessage).mockRejectedValueOnce(new Error('nope'));
			held({ onrelease: vi.fn(async () => true) });
			await userEvent.type(box(), 'go on{Enter}');
			await screen.findByText('nope');

			await userEvent.click(screen.getByRole('button', { name: 'Release' }));

			await vi.waitFor(() => expect(screen.queryByText('nope')).not.toBeInTheDocument());
		});
	});

	describe('files', () => {
		it('takes a pasted image as a chip, not as text', async () => {
			held();
			await settled();
			const e = paste(shot());
			expect(e.defaultPrevented).toBe(true);
			expect(await screen.findByText('shot.png')).toBeInTheDocument();
			expect(box()).toHaveValue('');
		});

		it('leaves a paste without files to the browser', async () => {
			held();
			await settled();
			expect(paste().defaultPrevented).toBe(false);
		});

		it('uploads first, then sends the ids with the text', async () => {
			const { onsent } = held();
			await settled();
			paste(shot());
			await userEvent.type(box(), 'see this{Enter}');
			await vi.waitFor(() =>
				expect(api.runs.sendMessage).toHaveBeenCalledExactlyOnceWith('r1', 'see this', ['att-1'])
			);
			expect(api.files.upload).toHaveBeenCalledExactlyOnceWith([expect.any(File)]);
			expect(onsent).toHaveBeenCalledExactlyOnceWith('see this');
			expect(screen.queryByText('shot.png')).not.toBeInTheDocument();
		});

		it('sends files alone', async () => {
			const { onsent } = held();
			await settled();
			paste(shot());
			await vi.waitFor(() => expect(sendBtn()).toBeEnabled());
			await userEvent.click(sendBtn());
			await vi.waitFor(() =>
				expect(api.runs.sendMessage).toHaveBeenCalledExactlyOnceWith('r1', '', ['att-1'])
			);
			expect(onsent).toHaveBeenCalledExactlyOnceWith('');
		});

		it('sends a picked artifact beside the pasted files, scoped to the run’s workshop', async () => {
			vi.mocked(api.files.fromSnapshots).mockResolvedValue([{ id: 'from-snap' }] as never);
			held({ projectId: 'p1' });
			await settled();
			paste(shot());
			await pickArtifact(/attach$/i, 'p1');
			await vi.waitFor(() => expect(sendBtn()).toBeEnabled());
			await userEvent.click(sendBtn());
			await vi.waitFor(() =>
				expect(api.runs.sendMessage).toHaveBeenCalledExactlyOnceWith('r1', '', [
					'att-1',
					'from-snap'
				])
			);
			expect(api.files.fromSnapshots).toHaveBeenCalledExactlyOnceWith(['snap-1']);
		});

		it('refuses an oversized paste, which never goes up', async () => {
			held();
			await settled();
			paste(aFile('big.png', 'image/png', 2048));
			expect(await screen.findByText('over the 1 KB limit')).toBeInTheDocument();
			expect(sendBtn()).toBeDisabled();
			await userEvent.type(box(), '{Enter}');
			expect(api.files.upload).not.toHaveBeenCalled();
		});

		it('sends nothing when the upload fails, keeping draft and files', async () => {
			vi.mocked(api.files.upload).mockRejectedValue(new Error('too big for the server'));
			const { onsent } = held();
			await settled();
			paste(shot());
			await userEvent.type(box(), 'see this{Enter}');
			expect(await screen.findByText('too big for the server')).toBeInTheDocument();
			expect(api.runs.sendMessage).not.toHaveBeenCalled();
			expect(onsent).not.toHaveBeenCalled();
			expect(box()).toHaveValue('see this');
			expect(screen.getByText('shot.png')).toBeInTheDocument();
			expect(sendBtn()).toBeEnabled();
		});

		it('holds the words and files as sent while they go up', async () => {
			const up = deferred<never>();
			vi.mocked(api.files.upload).mockReturnValue(up.promise);
			const { onsent } = held();
			await settled();
			paste(shot());
			await userEvent.type(box(), 'see this{Enter}');
			await vi.waitFor(() => expect(box()).toHaveAttribute('readonly'));

			await userEvent.type(box(), ' and more');
			paste(aFile('later.png', 'image/png'));
			expect(box()).toHaveValue('see this');
			expect(screen.queryByText('later.png')).not.toBeInTheDocument();
			expect(screen.queryByRole('button', { name: 'Remove shot.png' })).not.toBeInTheDocument();
			expect(screen.getByRole('button', { name: /Attach$/ })).toBeDisabled();

			up.resolve([{ id: 'att-1' }] as never);
			await vi.waitFor(() =>
				expect(api.runs.sendMessage).toHaveBeenCalledExactlyOnceWith('r1', 'see this', ['att-1'])
			);
			expect(onsent).toHaveBeenCalledExactlyOnceWith('see this');
			expect(box()).not.toHaveAttribute('readonly');
			await userEvent.type(box(), 'next');
			expect(box()).toHaveValue('next');
			expect(screen.getByRole('button', { name: /Attach$/ })).toBeEnabled();
		});
	});

	describe('annotations', () => {
		const ME = 'u1';
		const chips = () => screen.queryByRole('group', { name: 'Lines to send' });
		const comments = () =>
			screen.getAllByRole<HTMLInputElement>('textbox', { name: /^Comment on/ }).map((e) => e.value);
		const QUOTED = '`run.go:3-4`\n\n```go\na\nb\n```';

		beforeEach(() => {
			session.me = { user: { id: ME, handle: 'me', name: 'Me', role: 'member' } } as Me;
		});
		afterEach(() => {
			session.me = null;
		});

		/** Held by the signed-in user, unless `over` says otherwise. */
		function mine(over: Partial<Parameters<typeof render<typeof Composer>>[1]> = {}) {
			const props = { ...base(), onsent: vi.fn(), onfailed: vi.fn(), hold: aHold({ userId: ME }) };
			const view = render(Composer, { ...props, ...over });
			return { ...view, ...props };
		}
		async function land(composers: ComposerRegistry, comment = 'Why?') {
			composers.active!.add(
				makeAnnotation({ repo: '', path: 'run.go' }, 3, 4, 'a\nb', comment, [])
			);
			await tick();
		}

		it('takes a chip while held by you, editable, and sends it ahead of the words', async () => {
			const { composers, onsent } = mine();
			expect(composers.active?.kind).toBe('hold');
			await land(composers);
			expect(chips()).toBeInTheDocument();

			const comment = screen.getByRole('textbox', { name: 'Comment on run.go:3-4' });
			await userEvent.clear(comment);
			await userEvent.type(comment, 'Drop these');
			await userEvent.type(box(), 'then go on{Enter}');

			const text = `${QUOTED}\n\nDrop these\n\nthen go on`;
			expect(api.runs.sendMessage).toHaveBeenCalledExactlyOnceWith('r1', text, []);
			expect(onsent).toHaveBeenCalledExactlyOnceWith(text);
			expect(chips()).not.toBeInTheDocument();
		});

		it('sends chips alone', async () => {
			const { composers } = mine();
			expect(sendBtn()).toBeDisabled();
			await land(composers, '');

			await userEvent.click(sendBtn());
			expect(api.runs.sendMessage).toHaveBeenCalledExactlyOnceWith('r1', QUOTED, []);
		});

		it('drops a removed chip', async () => {
			const { composers } = mine();
			await land(composers);
			await userEvent.click(screen.getByRole('button', { name: 'Remove run.go:3-4' }));

			expect(chips()).not.toBeInTheDocument();
			expect(sendBtn()).toBeDisabled();
		});

		it('gives the chips back with the words when refused, ahead of any landed since', async () => {
			const leaving = deferred<void>();
			vi.mocked(api.runs.sendMessage).mockReturnValue(leaving.promise as never);
			const { composers, onfailed } = mine();
			await land(composers, 'first');
			await userEvent.type(box(), 'go on{Enter}');
			expect(chips()).not.toBeInTheDocument();
			await land(composers, 'second');

			leaving.reject(new Error('the hold has ended'));

			await vi.waitFor(() => expect(box()).toHaveValue('go on'));
			expect(comments()).toEqual(['first', 'second']);
			expect(onfailed).toHaveBeenCalledExactlyOnceWith(`${QUOTED}\n\nfirst\n\ngo on`);
			expect(screen.getByText('the hold has ended')).toBeInTheDocument();
		});

		it('keeps the chips when the files cannot go up', async () => {
			vi.mocked(api.files.upload).mockRejectedValue(new Error('too big for the server'));
			const { composers } = mine();
			await settled();
			await land(composers);
			paste(shot());
			await userEvent.click(sendBtn());

			expect(await screen.findByText('too big for the server')).toBeInTheDocument();
			expect(api.runs.sendMessage).not.toHaveBeenCalled();
			expect(comments()).toEqual(['Why?']);
		});

		it('is no target while held by someone else, before a hold, or on a hold with no user', () => {
			for (const hold of [aHold({ userId: 'u2' }), undefined, aHold()]) {
				const { composers, unmount } = mine({ hold });
				expect(composers.active).toBeNull();
				unmount();
			}
		});

		it('is no target while signed out', () => {
			session.me = null;
			expect(mine().composers.active).toBeNull();
		});

		it('stops being the target on release and on unmount', async () => {
			const { composers, rerender, unmount } = mine();
			await rerender({ hold: undefined });
			expect(composers.active).toBeNull();

			await rerender({ hold: aHold({ userId: ME }) });
			expect(composers.active?.kind).toBe('hold');
			unmount();
			expect(composers.active).toBeNull();
		});
	});

	it('grows with the text, up to its cap', async () => {
		const height = vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(90);
		held();
		await userEvent.type(box(), 'a');
		expect(box()).toHaveStyle({ height: '90px' });

		height.mockReturnValue(900);
		await userEvent.type(box(), 'b');
		expect(box()).toHaveStyle({ height: '220px' });
	});
});
