import { beforeEach, describe, expect, it, vi } from 'vitest';
import { prefs } from '$lib/app/prefs.svelte';
import { api } from '$lib/api';
import { aPingFile, serveSnapshots } from '$test/fixtures/review';
import { aSnapshot } from '$test/fixtures/run-views';
import type { SnapshotRow } from '$lib/domain';
import { deferred } from '$test/helpers';
import { ReviewFiles, type DocCache } from './files.svelte';

vi.mock('$lib/api', () => ({
	api: {
		pings: { payload: vi.fn() },
		runs: { files: vi.fn() },
		files: { snapshotUrl: (id: string) => `/api/snapshots/${id}` }
	}
}));

const plan = aPingFile({ path: 'plan.md', snapshotId: 'plan' });
const notes = aPingFile({ path: 'notes.md', snapshotId: 'notes' });
const shot = aPingFile({ path: 'shot.png', snapshotId: 'shot', mime: 'image/png' });
const payload = (...files: ReturnType<typeof aPingFile>[]) =>
	vi.mocked(api.pings.payload).mockResolvedValue({ files });
const aRow = (over: Partial<SnapshotRow> = {}): SnapshotRow => ({
	id: 'r1',
	runId: 'run-1',
	kind: 'output',
	stageId: 'build',
	attempt: 1,
	name: 'plan',
	type: '',
	path: 'artifacts/plan.md',
	filename: 'plan.md',
	ext: 'md',
	mime: 'text/markdown',
	size: 12,
	truncated: false,
	createdAt: '2026-11-01T10:00:00Z',
	stored: true,
	projectId: 'w1',
	ticketId: 't1',
	ticketKey: 'T-1',
	ticketTitle: 'Ticket',
	flowName: 'flow',
	...over
});

describe('ReviewFiles', () => {
	beforeEach(() => {
		vi.resetAllMocks();
		prefs.setFileLayout('list');
	});

	it('starts out loading, with nothing open', () => {
		const set = new ReviewFiles({ ping: 'p1' });
		expect(set.loading).toBe(true);
		expect(set.file).toBeUndefined();
		expect(set.primary).toBe('');
	});

	it('lists the ping’s files with what each one is, and its link', async () => {
		vi.mocked(api.pings.payload).mockResolvedValue({
			files: [plan, shot],
			link: 'https://mr.test/1'
		});
		serveSnapshots({ plan: '# Plan\n' });
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();

		expect(api.pings.payload).toHaveBeenCalledWith('p1');
		expect(set.loading).toBe(false);
		expect(set.error).toBe('');
		expect(set.link).toBe('https://mr.test/1');
		expect(set.paths).toEqual(['plan.md', 'shot.png']);
		expect(set.primary).toBe('plan.md');
		expect(set.files.map((f) => f.kind)).toEqual(['text', 'image']);
	});

	it('opens the first file, read and marked viewed, the rest left unviewed', async () => {
		payload(plan, notes);
		serveSnapshots({ plan: '# Plan\n', notes: 'n\n' });
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();

		expect(set.current).toBe('plan.md');
		expect(set.file?.path).toBe('plan.md');
		expect(set.docs.get('plan.md')?.blocks[0].heading).toBe('Plan');
		expect([...set.viewed]).toEqual(['plan.md']);
	});

	it('reads the rest in the background, each file once', async () => {
		payload(plan, notes);
		const fetched = serveSnapshots({ plan: 'p\n', notes: 'n\n' });
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();
		await vi.waitFor(() => expect(set.docs.has('notes.md')).toBe(true));
		await set.open('notes.md');
		await set.open('plan.md');

		expect(fetched.mock.calls.map(([url]) => url)).toEqual([
			'/api/snapshots/plan',
			'/api/snapshots/notes'
		]);
	});

	it('shares one read between two callers while it is in flight', async () => {
		payload(plan);
		const body = deferred<string>();
		const fetched = serveSnapshots({ plan: body.promise });
		const set = new ReviewFiles({ ping: 'p1' });
		const init = set.init();
		await vi.waitFor(() => expect(set.current).toBe('plan.md'));

		const again = set.read('plan.md');
		body.resolve('p\n');
		await Promise.all([init, again]);

		expect(fetched).toHaveBeenCalledOnce();
	});

	it('says so when the ping shows no files, and reads nothing', async () => {
		payload();
		const fetched = serveSnapshots({});
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();

		expect(set.error).toBe('this ping has no attached files');
		expect(set.loading).toBe(false);
		expect(set.current).toBe('');
		expect(fetched).not.toHaveBeenCalled();
	});

	it('carries a failed list as the error', async () => {
		vi.mocked(api.pings.payload).mockRejectedValue(new Error('engine down'));
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();

		expect(set.error).toBe('engine down');
		expect(set.loading).toBe(false);
		expect(set.files).toEqual([]);
	});

	it.each([
		['a refused read, with its status', 404, 'document unavailable (404)'],
		['a read that never landed', new Error('offline'), 'offline']
	])('holds %s as that file’s error', async (_, served, want) => {
		payload(plan);
		serveSnapshots({ plan: served });
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();

		expect(set.docs.get('plan.md')).toEqual({ blocks: [], error: want });
		expect(set.error).toBe('');
	});

	it('does not read a failed file again', async () => {
		payload(plan);
		const fetched = serveSnapshots({ plan: 500 });
		const set = new ReviewFiles({ ping: 'p1' });
		await set.init();

		await set.read('plan.md');

		expect(fetched).toHaveBeenCalledOnce();
	});

	it('turns a text file whose head holds a NUL into a download', async () => {
		payload(plan);
		const fetched = serveSnapshots({ plan: new Uint8Array([72, 0, 73]) });
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();
		await set.read('plan.md');

		expect(set.file?.kind).toBe('other');
		expect(set.docs.has('plan.md')).toBe(false);
		expect(fetched).toHaveBeenCalledOnce();
	});

	it('splits a read file by its own type, not as markdown', async () => {
		const cfg = aPingFile({ path: 'cfg.yaml', snapshotId: 'cfg', mime: 'text/yaml' });
		payload(cfg);
		serveSnapshots({ cfg: 'a: 1\n\nb: 2\n' });
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();

		expect(set.docs.get('cfg.yaml')?.blocks.map((b) => b.startLine)).toEqual([1, 3]);
	});

	it.each([
		['by its view', 'verdict: APPROVE\n', true, '## Approved'],
		[
			'as written when it is not its type',
			'verdict: MAYBE\n',
			false,
			'```yaml\nverdict: MAYBE\n```'
		]
	])('reads a structured file %s', async (_, body, rendered, first) => {
		const v = aPingFile({ path: 'artifacts/verdict.yaml', snapshotId: 'v', type: 'verdict' });
		payload(v);
		serveSnapshots({ v: body });
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();

		const doc = set.docs.get('artifacts/verdict.yaml');
		expect(doc?.rendered).toBe(rendered);
		expect(doc?.blocks[0].raw).toBe(first);
	});

	it.each([
		['by its name', aPingFile({ path: 'artifacts/plan.html', snapshotId: 'h', mime: 'text/html' })],
		[
			'by its type',
			aPingFile({ path: 'report', snapshotId: 'h', mime: 'text/html; charset=utf-8' })
		]
	])('reads an HTML page %s as its source, to be framed', async (_, f) => {
		payload(f);
		serveSnapshots({ h: '<h1>Plan</h1>' });
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();

		expect(set.docs.get(f.path)).toEqual({
			blocks: [],
			rendered: true,
			format: 'html',
			src: '<h1>Plan</h1>'
		});
	});

	it.each([
		['an image', shot],
		['a file the capture missed', aPingFile({ captured: false })],
		['a file with no snapshot', aPingFile({ snapshotId: undefined })],
		['a binary type', aPingFile({ path: 'a.zip', mime: 'application/zip' })]
	])('never fetches %s', async (_, file) => {
		payload(file);
		const fetched = serveSnapshots({});
		const set = new ReviewFiles({ ping: 'p1' });

		await set.init();

		expect(set.current).toBe(file.path);
		expect(fetched).not.toHaveBeenCalled();
	});

	it('reads nothing for a path it does not show', async () => {
		payload();
		const fetched = serveSnapshots({});
		const set = new ReviewFiles({ ping: 'p1' });
		await set.init();

		await set.read('stray.md');

		expect(fetched).not.toHaveBeenCalled();
	});

	describe('step', () => {
		const three = async (at: string) => {
			payload(
				aPingFile({ path: 'a.png', mime: 'image/png' }),
				aPingFile({ path: 'b.png', mime: 'image/png' }),
				aPingFile({ path: 'c.png', mime: 'image/png' })
			);
			const set = new ReviewFiles({ ping: 'p1' });
			await set.init();
			await set.open(at);
			set.viewed.clear();
			return set;
		};

		it.each([
			['forward', 'a.png', 1, 'b.png'],
			['back', 'b.png', -1, 'a.png'],
			['several along', 'a.png', 2, 'c.png'],
			['stopping at the end', 'c.png', 1, 'c.png'],
			['stopping at the start', 'a.png', -1, 'a.png'],
			['past the end in one go', 'b.png', 9, 'c.png']
		])('moves %s', async (_, at, d, want) => {
			const set = await three(at);
			set.step(d);
			expect(set.current).toBe(want);
		});

		it('marks the file it lands on viewed', async () => {
			const set = await three('a.png');
			set.step(1);
			expect(set.viewed.has('b.png')).toBe(true);
		});

		it('does not count staying put as a view', async () => {
			const set = await three('c.png');
			set.step(1);
			expect(set.viewed.size).toBe(0);
		});

		it('does nothing with no files', async () => {
			payload();
			const set = new ReviewFiles({ ping: 'p1' });
			await set.init();
			set.step(1);
			expect(set.current).toBe('');
		});

		describe('as a tree', () => {
			const nested = async () => {
				payload(
					aPingFile({ path: 'z.png', mime: 'image/png' }),
					aPingFile({ path: 'docs/b.png', mime: 'image/png' }),
					aPingFile({ path: 'docs/a.png', mime: 'image/png' })
				);
				const set = new ReviewFiles({ ping: 'p1' });
				await set.init();
				return set;
			};
			beforeEach(() => prefs.setFileLayout('tree'));

			it('still opens on the gate’s first file', async () => {
				expect((await nested()).current).toBe('z.png');
			});

			it('moves along the files as the tree shows them', async () => {
				const set = await nested();
				set.step(-1);
				expect(set.current).toBe('docs/b.png');
				set.step(-1);
				expect(set.current).toBe('docs/a.png');
				set.step(-1);
				expect(set.current).toBe('docs/a.png');
			});
		});
	});

	describe('from artifacts', () => {
		it('shows each row at its path, typed, captured while stored, never asking a ping', async () => {
			const fetched = serveSnapshots({ r1: '# Plan\n' });
			const set = new ReviewFiles({
				snapshots: [
					aRow(),
					aRow({ id: 'r2', path: '', filename: 'v.yaml', type: 'verdict', mime: 'text/yaml' }),
					aRow({ id: 'r3', path: 'gone.md', stored: false })
				]
			});

			await set.init();

			expect(api.pings.payload).not.toHaveBeenCalled();
			expect(set.link).toBeUndefined();
			expect(set.files).toEqual([
				{
					path: 'artifacts/plan.md',
					captured: true,
					snapshotId: 'r1',
					mime: 'text/markdown',
					size: 12,
					kind: 'text',
					createdAt: '2026-11-01T10:00:00Z',
					snapshotKind: 'output'
				},
				expect.objectContaining({ path: 'v.yaml', type: 'verdict', snapshotId: 'r2' }),
				expect.objectContaining({ path: 'gone.md', captured: false })
			]);
			expect(set.current).toBe('artifacts/plan.md');
			expect(set.docs.get('artifacts/plan.md')?.blocks[0].heading).toBe('Plan');
			expect(fetched.mock.calls[0][0]).toBe('/api/snapshots/r1');
		});

		it('reads a session history as its view, rendered, and a JSON Lines output as written', async () => {
			serveSnapshots({
				s1: '{"type":"header","stage":"build","attempt":2}\n{"type":"message","text":"All done."}\n',
				s2: '{"type":"message","text":"All done."}\n'
			});
			const set = new ReviewFiles({
				snapshots: [
					aRow({
						id: 's1',
						kind: 'session',
						path: '',
						name: '',
						filename: 'build.session.jsonl',
						mime: 'application/x-ndjson'
					}),
					aRow({ id: 's2', path: 'out.jsonl', filename: 'out.jsonl', mime: 'application/x-ndjson' })
				]
			});

			await set.init();
			await set.open('out.jsonl');

			const session = set.docs.get('build.session.jsonl')!;
			expect(set.files[0]).toMatchObject({ kind: 'text', snapshotKind: 'session' });
			expect(session.rendered).toBe(true);
			expect(session.blocks[0].raw).toBe('## Session history — build, attempt 2');
			expect(session.blocks.map((b) => b.raw)).toContain('All done.');
			const output = set.docs.get('out.jsonl')!;
			expect(output.rendered).toBe(false);
			expect(output.blocks[0].raw).toBe('```jsonl\n{"type":"message","text":"All done."}\n```');
		});

		it('tells a path shown twice apart by its snapshot', async () => {
			const set = new ReviewFiles({
				snapshots: [aRow({ mime: 'image/png' }), aRow({ id: 'r2', mime: 'image/png' })]
			});

			await set.init();

			expect(set.paths).toEqual(['artifacts/plan.md', 'r2/artifacts/plan.md']);
			expect(set.pathOf('r2')).toBe('r2/artifacts/plan.md');
			expect(set.pathOf('nope')).toBe('');
		});

		it.each([
			['the snapshot it names', 'r2', 'b.png'],
			['the first file when that one is not shown', 'nope', 'a.png']
		])('opens on %s', async (_, open, want) => {
			const set = new ReviewFiles({
				snapshots: [
					aRow({ path: 'a.png', mime: 'image/png' }),
					aRow({ id: 'r2', path: 'b.png', mime: 'image/png' })
				],
				open
			});

			await set.init();

			expect(set.current).toBe(want);
		});

		it('says so when there are none', async () => {
			const set = new ReviewFiles({ snapshots: [] });
			await set.init();
			expect(set.error).toBe('no files to show');
		});

		const many = Array.from({ length: 50 }, (_, i) =>
			aRow({ id: `r${i}`, path: `out/${i}.md`, filename: `${i}.md` })
		);
		const bodies = Object.fromEntries(many.map((r) => [r.id, `# ${r.id}\n`]));

		it('reads only the file it opens, then each one as it is opened', async () => {
			const fetched = serveSnapshots(bodies);
			const set = new ReviewFiles({ snapshots: many, open: 'r7' });

			await set.init();
			expect(fetched.mock.calls.map(([u]) => String(u))).toEqual(['/api/snapshots/r7']);

			await set.open('out/8.md');
			await set.open('out/7.md');
			expect(fetched.mock.calls.map(([u]) => String(u))).toEqual([
				'/api/snapshots/r7',
				'/api/snapshots/r8'
			]);
		});

		it('reads nothing again through a store sharing its cache', async () => {
			const fetched = serveSnapshots(bodies);
			const docs: DocCache = new Map();
			const before = new ReviewFiles({ snapshots: many.slice(0, 10), open: 'r3' }, docs);
			await before.init();

			// The next page loaded: a store over more rows, same cache.
			const after = new ReviewFiles({ snapshots: many, open: 'r3' }, docs);
			await after.init();

			expect(after.docs.get('out/3.md')?.blocks[0].heading).toBe('r3');
			expect(fetched.mock.calls.map(([u]) => String(u))).toEqual(['/api/snapshots/r3']);
		});

		it('remembers a binary artifact through the cache, read once', async () => {
			const fetched = serveSnapshots({ r1: new Uint8Array([72, 0, 73]) });
			const docs: DocCache = new Map();
			await new ReviewFiles({ snapshots: [aRow()] }, docs).init();

			const again = new ReviewFiles({ snapshots: [aRow()] }, docs);
			await again.init();

			expect(again.file?.kind).toBe('other');
			expect(fetched).toHaveBeenCalledOnce();
		});

		it('tries a failed read again in the next store sharing its cache', async () => {
			const fetched = serveSnapshots({ r1: 500 });
			const docs: DocCache = new Map();
			const failed = new ReviewFiles({ snapshots: [aRow()] }, docs);
			await failed.init();
			expect(failed.docs.get('artifacts/plan.md')?.error).toBe('document unavailable (500)');

			fetched.mockResolvedValue(new Response('# Plan\n'));
			const again = new ReviewFiles({ snapshots: [aRow()] }, docs);
			await again.init();

			expect(again.docs.get('artifacts/plan.md')?.blocks[0].heading).toBe('Plan');
			expect(fetched).toHaveBeenCalledTimes(2);
		});
	});

	describe('from a run', () => {
		it('shows its outputs only, each read from its snapshot as it is opened', async () => {
			vi.mocked(api.runs.files).mockResolvedValue({
				attachments: [],
				snapshots: [
					aSnapshot({ id: 's1', path: 'out/plan.md', type: 'file' }),
					aSnapshot({ id: 's2', kind: 'log', filename: 'build.log' }),
					aSnapshot({ id: 's3', filename: 'notes.md' })
				]
			});
			const fetched = serveSnapshots({ s1: 'p\n', s3: 'n\n' });
			const set = new ReviewFiles({ run: 'run-1' });

			await set.init();

			expect(api.runs.files).toHaveBeenCalledWith('run-1');
			expect(set.paths).toEqual(['out/plan.md', 'notes.md']);
			expect(set.files[0]).toMatchObject({ captured: true, snapshotId: 's1', type: 'file' });
			expect(set.current).toBe('out/plan.md');
			expect(set.docs.has('notes.md')).toBe(false);
			await set.open('notes.md');
			expect(set.docs.has('notes.md')).toBe(true);
			expect(fetched).toHaveBeenCalledTimes(2);
		});

		it('carries a failed list as the error', async () => {
			vi.mocked(api.runs.files).mockRejectedValue(new Error('gone'));
			const set = new ReviewFiles({ run: 'run-1' });
			await set.init();
			expect(set.error).toBe('gone');
		});
	});
});
