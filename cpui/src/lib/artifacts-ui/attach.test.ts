import { createEvent, fireEvent } from '@testing-library/svelte';
import type { ActionReturn } from 'svelte/action';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '$lib/api';
import type { Attachment, PickedArtifact, SnapshotRow, UploadLimits } from '$lib/domain';
import { aFile } from '$test/fixtures/run.svelte';
import {
	attachmentIds,
	checkFiles,
	dropTarget,
	kindsHint,
	picked,
	type DropOptions
} from './attach';

vi.mock('$lib/api', () => ({
	api: { files: { upload: vi.fn(), fromSnapshots: vi.fn() } }
}));

const pick = (snapshotId: string): PickedArtifact => ({
	snapshotId,
	filename: `${snapshotId}.md`,
	size: 10,
	mime: 'text/markdown',
	runId: 'r1',
	stageId: 'plan',
	attempt: 1,
	name: 'plan'
});
const attached = (id: string) => ({ id }) as Attachment;

beforeEach(() => {
	vi.mocked(api.files.upload).mockImplementation(async (files) =>
		files.map((f) => attached(`up-${f.name}`))
	);
	vi.mocked(api.files.fromSnapshots).mockImplementation(async (ids) =>
		ids.map((id) => attached(`from-${id}`))
	);
});

describe('attachmentIds', () => {
	it('uploads files only, and converts nothing', async () => {
		const a = aFile('a.txt');
		const b = aFile('b.txt');
		expect(await attachmentIds([a, b])).toEqual(['up-a.txt', 'up-b.txt']);
		expect(api.files.upload).toHaveBeenCalledExactlyOnceWith([a, b]);
		expect(api.files.fromSnapshots).not.toHaveBeenCalled();
	});

	it('converts picks only, and uploads nothing', async () => {
		expect(await attachmentIds([pick('s1'), pick('s2')])).toEqual(['from-s1', 'from-s2']);
		expect(api.files.fromSnapshots).toHaveBeenCalledExactlyOnceWith(['s1', 's2']);
		expect(api.files.upload).not.toHaveBeenCalled();
	});

	it('keeps the order things were picked in across both kinds', async () => {
		const a = aFile('a.txt');
		const b = aFile('b.txt');
		expect(await attachmentIds([pick('s1'), a, pick('s2'), b])).toEqual([
			'from-s1',
			'up-a.txt',
			'from-s2',
			'up-b.txt'
		]);
		expect(api.files.upload).toHaveBeenCalledExactlyOnceWith([a, b]);
		expect(api.files.fromSnapshots).toHaveBeenCalledExactlyOnceWith(['s1', 's2']);
	});

	it('converts an artifact picked twice once, and gives each pick its attachment', async () => {
		expect(await attachmentIds([pick('s1'), pick('s2'), pick('s1')])).toEqual([
			'from-s1',
			'from-s2',
			'from-s1'
		]);
		expect(api.files.fromSnapshots).toHaveBeenCalledExactlyOnceWith(['s1', 's2']);
	});

	it('calls nothing for nothing', async () => {
		expect(await attachmentIds([])).toEqual([]);
		expect(api.files.upload).not.toHaveBeenCalled();
		expect(api.files.fromSnapshots).not.toHaveBeenCalled();
	});
});

describe('picked', () => {
	it('holds a library row as a picked artifact', () => {
		const row = {
			id: 's1',
			runId: 'r1',
			kind: 'output',
			stageId: 'plan',
			attempt: 2,
			name: 'plan',
			type: 'markdown',
			path: 'plan.md',
			filename: 'plan.md',
			ext: 'md',
			mime: 'text/markdown',
			size: 10,
			truncated: false,
			createdAt: '2026-11-29T00:00:00Z',
			stored: true,
			projectId: 'p1',
			ticketId: 't1',
			ticketKey: 'T-1',
			ticketTitle: 'Title',
			flowName: 'default'
		} as SnapshotRow;
		expect(picked(row)).toEqual({
			snapshotId: 's1',
			filename: 'plan.md',
			size: 10,
			mime: 'text/markdown',
			runId: 'r1',
			stageId: 'plan',
			attempt: 2,
			name: 'plan'
		});
	});
});

describe('checkFiles', () => {
	const limits: UploadLimits = {
		maxBytes: 1024,
		maxFiles: 3,
		mimeAllow: ['image/*', 'text/plain']
	};
	const why = (list: File[], held = 0) => checkFiles(list, limits, held).refused.map((r) => r.why);

	it('takes what fits', () => {
		const a = aFile('a.txt');
		expect(checkFiles([a], limits, 0)).toEqual({ ok: [a], refused: [] });
	});

	it('refuses one too big, off the allowlist, or past the limit with what is held', () => {
		expect(why([aFile('big.txt', 'text/plain', 2048)])).toEqual(['over the 1 KB limit']);
		expect(why([aFile('x.zip', 'application/zip')])).toEqual(['application/zip is not allowed']);
		expect(why([aFile('x', 'text/plain'), aFile('y', 'text/plain')], 2)).toEqual([
			'at most 3 files'
		]);
	});

	it('lets an unknown type through for the server to sniff', () => {
		expect(why([aFile('x', '')])).toEqual([]);
	});

	it('takes anything while the limits are unknown', () => {
		const huge = aFile('huge.zip', 'application/zip', 4096);
		expect(checkFiles([huge], null, 99)).toEqual({ ok: [huge], refused: [] });
	});
});

describe('kindsHint', () => {
	it('names the kinds the allowlist takes, once each', () => {
		expect(
			kindsHint({
				maxBytes: 1,
				maxFiles: 1,
				mimeAllow: ['image/png', 'image/*', 'application/pdf', 'text/markdown', 'text/plain', 'x/y']
			})
		).toBe('images, pdf, md, text');
	});
});

describe('dropTarget', () => {
	let node: HTMLElement;
	let child: HTMLElement;
	let opts: DropOptions;
	let action: ActionReturn<DropOptions>;

	beforeEach(() => {
		node = document.body.appendChild(document.createElement('div'));
		child = node.appendChild(document.createElement('span'));
		opts = { ondrop: vi.fn(), onover: vi.fn() };
		action = dropTarget(node, opts) as ActionReturn<DropOptions>;
	});
	afterEach(() => {
		action.destroy?.();
		node.remove();
	});
	const lastOver = () => vi.mocked(opts.onover).mock.lastCall?.[0];

	it('lights up on a drag in, and stays lit moving over its children', () => {
		fireEvent.dragEnter(node);
		expect(lastOver()).toBe(true);
		fireEvent.dragEnter(child);
		fireEvent.dragLeave(node);
		expect(lastOver()).toBe(true);
		fireEvent.dragLeave(child);
		expect(lastOver()).toBe(false);
	});

	it('lights up on a dragover without an enter, and never counts below nothing', () => {
		fireEvent.dragOver(node);
		expect(lastOver()).toBe(true);
		fireEvent.dragLeave(node);
		fireEvent.dragLeave(node);
		expect(lastOver()).toBe(false);
		fireEvent.dragEnter(node);
		expect(lastOver()).toBe(true);
	});

	it('cancels dragover and drop so the browser never opens the file, and says copy', () => {
		const over = createEvent.dragOver(node, { dataTransfer: { dropEffect: 'none' } });
		fireEvent(node, over);
		expect(over.defaultPrevented).toBe(true);
		expect((over as DragEvent).dataTransfer!.dropEffect).toBe('copy');
		const drop = createEvent.drop(node);
		fireEvent(node, drop);
		expect(drop.defaultPrevented).toBe(true);
	});

	it('hands over the dropped files and goes out', () => {
		const a = aFile('a.txt');
		fireEvent.dragEnter(node);
		fireEvent.drop(child, { dataTransfer: { files: [a] } });
		expect(opts.ondrop).toHaveBeenCalledExactlyOnceWith([a]);
		expect(lastOver()).toBe(false);
	});

	it('hands over nothing for a drop that brought nothing', () => {
		fireEvent.drop(node);
		expect(opts.ondrop).toHaveBeenCalledExactlyOnceWith([]);
	});

	it('neither lights up nor takes the drop while disabled, but still cancels it', () => {
		action.update?.({ ...opts, disabled: true });
		const over = createEvent.dragOver(node, { dataTransfer: { dropEffect: 'copy' } });
		fireEvent(node, over);
		expect(lastOver()).toBe(false);
		expect((over as DragEvent).dataTransfer!.dropEffect).toBe('none');
		const drop = createEvent.drop(node, { dataTransfer: { files: [aFile()] } });
		fireEvent(node, drop);
		expect(drop.defaultPrevented).toBe(true);
		expect(opts.ondrop).not.toHaveBeenCalled();
	});

	it('stops listening once destroyed', () => {
		action.destroy?.();
		fireEvent.drop(node);
		expect(opts.ondrop).not.toHaveBeenCalled();
	});
});
