import { describe, expect, it } from 'vitest';
import { fmtAbs, fmtBytes } from '$lib/core/format';
import { sessionBlocks } from './sessionHistory';

/** A history of these records, one a line (a string is a line as written). */
const history = (...lines: (object | string)[]) =>
	lines.map((l) => (typeof l === 'string' ? l : JSON.stringify(l))).join('\n') + '\n';
const blocks = (...lines: (object | string)[]) => sessionBlocks(history(...lines));
const raws = (...lines: (object | string)[]) => blocks(...lines).map((b) => b.raw);
/** The one block a single record renders to. */
const only = (rec: object) => {
	const out = raws(rec);
	expect(out).toHaveLength(1);
	return out[0];
};

const STARTED = '2026-12-21T10:00:00Z';
const CAPTURED = '2026-12-21T10:05:00Z';

describe('sessionBlocks', () => {
	describe('the header', () => {
		it('sums the attempt up: who ran it, when, how it stopped, its outcome and cuts', () => {
			const out = blocks(
				{
					type: 'header',
					format: 1,
					stage: 'build',
					attempt: 2,
					agent: 'builder',
					harness: 'fake',
					model: '',
					started_at: STARTED,
					captured_at: CAPTURED,
					over: true,
					stop: 'completed'
				},
				{ type: 'end', outcome: 'completed', reason: '', cuts: 2 }
			);
			expect(out[0]).toEqual({
				raw: '## Session history — build, attempt 2',
				heading: 'Session history — build, attempt 2',
				startLine: 1,
				endLine: 1
			});
			expect(out[1].raw).toBe(
				[
					'- **Agent** builder · **Harness** fake',
					`- **Started** ${fmtAbs(STARTED)} · **Captured** ${fmtAbs(CAPTURED)}`,
					'- **Stopped** completed',
					'- **Outcome** completed',
					'- **2 passages were cut short (marked below)**'
				].join('\n')
			);
			expect(out[1].heading).toBe('Session history — build, attempt 2');
		});

		it('says an attempt that may go on may be replaced, and words an unknown stop as written', () => {
			const [title, summary] = raws(
				{ type: 'header', model: 'm1', started_at: 'never', stop: 'took_a_break', over: false },
				{ type: 'end', outcome: 'unfinished', reason: 'paused by a person', cuts: 0 }
			);
			expect(title).toBe('## Session history — ?, attempt 0');
			expect(summary).toBe(
				[
					'- **Model** m1',
					'- **Stopped** took a break · the attempt may go on; a later history of it replaces this one',
					'- **Outcome** unfinished · paused by a person',
					'- Nothing was cut short.'
				].join('\n')
			);
		});

		it('words every stop the engine records', () => {
			const stop = (s: string) =>
				raws({ type: 'header', stop: s, over: true })[1].replace('- **Stopped** ', '');
			expect(
				[
					'failed',
					'timeout',
					'harness_error',
					'waiting_on_human',
					'held',
					'paused',
					'aborted',
					'shutdown',
					'budget',
					'error',
					'outcome'
				].map(stop)
			).toEqual([
				'failed',
				'timed out',
				'the harness failed',
				'waiting on a person',
				'parked with the person who took over',
				'paused',
				'aborted',
				'the engine shut down',
				'over budget',
				'an error',
				'an outcome of the flow ended the run'
			]);
		});

		it('leaves the outcome out of a history with no end', () => {
			expect(raws({ type: 'header', stop: 'failed' })[1]).toBe('- **Stopped** failed');
		});
	});

	describe('turns', () => {
		it('heads each turn, and files what follows under it', () => {
			const out = blocks(
				{ type: 'header', stage: 'build', attempt: 1 },
				{ type: 'prompt', kind: 'stage', text: 'Build it.' },
				{ type: 'message', turn: 't1', text: 'One.' },
				{ type: 'message', turn: 't1', text: 'Two.' },
				{ type: 'message', turn: 't2', text: 'Three.' },
				{ type: 'message', text: 'Four.' }
			);
			expect(out.map((b) => [b.raw, b.heading, b.startLine])).toEqual([
				['## Session history — build, attempt 1', 'Session history — build, attempt 1', 1],
				['Build it.', 'Session history — build, attempt 1', 2],
				['### Turn 1', 'Turn 1', 3],
				['One.', 'Turn 1', 3],
				['Two.', 'Turn 1', 4],
				['### Turn 2', 'Turn 2', 5],
				['Three.', 'Turn 2', 5],
				['Four.', 'Turn 2', 6]
			]);
		});
	});

	describe('what the agent was told and said', () => {
		it.each([
			['stage', 'Stage prompt'],
			['answer', 'Prompt: the answers, delivered'],
			['restart', 'Prompt: the engine restarted, continue'],
			['messages', 'Prompt: messages from people'],
			['handback', 'Prompt: handed back, finish the task'],
			['later', 'Prompt']
		])('folds a %s prompt under its kind', (kind, fold) => {
			expect(blocks({ type: 'prompt', kind, text: '# Task\n\nDo it.' })[0]).toMatchObject({
				raw: '# Task\n\nDo it.',
				fold
			});
		});

		it('folds a thought, and marks an empty one', () => {
			expect(blocks({ type: 'thought', text: 'Read the plan first.' })[0]).toMatchObject({
				raw: 'Read the plan first.',
				fold: 'Thought'
			});
			expect(blocks({ type: 'thought' })[0].raw).toBe('*empty*');
			expect(blocks({ type: 'prompt', kind: 'stage', text: '  ' })[0].raw).toBe('*empty*');
		});

		it('shows a message as its markdown, and skips an empty one', () => {
			expect(only({ type: 'message', text: 'Done — see **plan.md**.' })).toBe(
				'Done — see **plan.md**.'
			);
			expect(raws({ type: 'message', text: ' ' })).toEqual([]);
		});

		it('shows a plan as a checklist, the step under way marked', () => {
			expect(
				only({
					type: 'plan',
					entries: [
						{ content: 'Read the code', status: 'completed', priority: 'high' },
						{ content: 'Write the *fix*', status: 'in_progress' },
						{ content: 'Test it', status: 'pending' },
						'not an entry'
					]
				})
			).toBe(
				[
					'**Plan**',
					'',
					'- [x] Read the code · *high priority*',
					'- [ ] Write the \\*fix\\* · *in progress*',
					'- [ ] Test it'
				].join('\n')
			);
			expect(only({ type: 'plan' })).toBe('**Plan**\n\n*no steps*');
		});
	});

	describe('tool calls', () => {
		it('shows what the call was, its locations, and its input and output fenced', () => {
			expect(
				raws({
					type: 'tool',
					id: 'c1',
					title: 'Read a.go',
					kind: 'read',
					status: 'completed',
					input: '{"path":"a.go"}',
					output: 'package a\n',
					locations: ['a.go', 'b.go']
				})
			).toEqual([
				'✓ **Read a.go** · read · completed\n\n`a.go`, `b.go`',
				'**Input**\n\n```json\n{\n  "path": "a.go"\n}\n```',
				'**Output**\n\n```\npackage a\n```'
			]);
		});

		it('marks a failed call, and names one with no title', () => {
			expect(raws({ type: 'tool', status: 'failed', input: 'ls -la' })).toEqual([
				'✕ **Tool call** · failed',
				'**Input**\n\n```\nls -la\n```'
			]);
			expect(raws({ type: 'tool', kind: 'execute', status: 'in_progress', input: '42' })).toEqual([
				'**Tool call** · execute · in progress',
				'**Input**\n\n```\n42\n```'
			]);
		});

		it('fences an output its own fences cannot close', () => {
			expect(raws({ type: 'tool', title: 'Cat', output: '````\ncode\n```' })[1]).toBe(
				'**Output**\n\n`````\n````\ncode\n```\n`````'
			);
		});

		it('folds a long input or output under its length', () => {
			const long = Array.from({ length: 40 }, (_, i) => `line ${i}`).join('\n');
			const out = blocks({ type: 'tool', title: 'Run', output: long, input: 'x'.repeat(2000) });
			expect(out[1]).toMatchObject({
				fold: 'Input · 1 line',
				raw: '```\n' + 'x'.repeat(2000) + '\n```'
			});
			expect(out[2]).toMatchObject({ fold: 'Output · 40 lines', raw: '```\n' + long + '\n```' });
		});

		it('shows an edit as a diff: what changed, between its context', () => {
			expect(
				raws({
					type: 'tool',
					title: 'Edit a.go',
					kind: 'edit',
					status: 'completed',
					diffs: [
						{ path: 'a.go', old_text: 'a\nb\n', new_text: 'a\nc\n' },
						{ path: 'n.go', old_text: '', new_text: 'x' },
						{
							path: 'm.go',
							old_text: '1\n2\n3\n4\n5\nX\n6\n7\n8\n9\n',
							new_text: '1\n2\n3\n4\n5\nY\n6\n7\n8\n9\n'
						},
						{ old_text: 'q', new_text: '' }
					]
				}).slice(1)
			).toEqual([
				'**Diff** `a.go`\n\n```diff\n--- a/a.go\n+++ b/a.go\n@@ -1,2 +1,2 @@\n a\n-b\n+c\n```',
				'**Diff** `n.go`\n\n```diff\n--- /dev/null\n+++ b/n.go\n@@ -0,0 +1,1 @@\n+x\n```',
				'**Diff** `m.go`\n\n```diff\n--- a/m.go\n+++ b/m.go\n@@ -3,7 +3,7 @@\n 3\n 4\n 5\n-X\n+Y\n 6\n 7\n 8\n```',
				'**Diff** `file`\n\n```diff\n--- a/file\n+++ b/file\n@@ -1,1 +0,0 @@\n-q\n```'
			]);
		});

		it('folds a long diff under its file', () => {
			const big = Array.from({ length: 30 }, (_, i) => `l${i}`).join('\n');
			const [, diff] = blocks({
				type: 'tool',
				diffs: [{ path: 'a.go', old_text: '', new_text: big }]
			});
			expect(diff.fold).toBe('Diff of a.go · 33 lines');
			expect(diff.raw.startsWith('```diff\n--- /dev/null\n')).toBe(true);
		});
	});

	describe('what people and the engine did', () => {
		it.each([
			[{ type: 'notice', text: 'Lost 3 events.' }, '> **Notice**\n>\n> Lost 3 events.'],
			[{ type: 'session', session_id: 'sess-1' }, '*Agent session* `sess-1`'],
			[
				{ type: 'human_message', user: 'ana', text: 'Use the *new* API.' },
				'> **ana wrote to the agent**\n>\n> Use the *new* API.'
			],
			[{ type: 'human_message', text: 'Hi' }, '> **Someone wrote to the agent**\n>\n> Hi'],
			[{ type: 'delivered', message_ids: ['m1', 'm2'] }, '*2 messages delivered to the agent*'],
			[{ type: 'delivered' }, '*0 messages delivered to the agent*'],
			[
				{ type: 'question', ping_type: 'yes_no', question: 'Ship it?', context: 'Tests pass.' },
				'> **Question for a person · yes no**\n>\n> Ship it?\n>\n> *Context*\n>\n> Tests pass.'
			],
			[{ type: 'question', question: 'Which?' }, '> **Question for a person**\n>\n> Which?'],
			[
				{
					type: 'answer',
					user: 'ana',
					answer: 'Yes.',
					feedback: 'Mind the docs.',
					content: { scope: 'all', count: 3 }
				},
				'> **Answered by ana**\n>\n> Yes.\n>\n> *Note*\n>\n> Mind the docs.\n>\n> - **scope**: all\n> - **count**: 3'
			],
			[{ type: 'answer', answer: 'No.' }, '> **Answered**\n>\n> No.'],
			[{ type: 'hold_taken', user: 'ana', start: true }, '> **ana took over · from the start**'],
			[{ type: 'hold_taken' }, '> **Someone took over**'],
			[
				{ type: 'hold_opened' },
				'> **The agent is in a person’s hands: their messages are its next turns**'
			],
			[
				{ type: 'hold_released', user: 'ana', reason: 'done', duration_ms: 90_000 },
				'> **ana handed back · after 1m 30s**\n>\n> done'
			],
			[{ type: 'hold_released', user: 'ana' }, '> **ana handed back**'],
			[{ type: 'paused', reason: 'parked' }, '> **Paused**\n>\n> parked'],
			[{ type: 'resumed', reason: 'answered' }, '> **Resumed**\n>\n> answered'],
			[{ type: 'stage_end', outcome: 'completed' }, '> **Stage completed**'],
			[
				{ type: 'stage_end', outcome: 'failed', reason: 'timeout', error: 'deadline\n' },
				'> **Stage failed**\n>\n> timeout\n>\n> ```\n> deadline\n> ```'
			],
			[{ type: 'run', event: 'run_paused', reason: 'budget' }, '> **Run paused**\n>\n> budget'],
			[{ type: 'run', event: 'run_resumed' }, '> **Run resumed**'],
			[{ type: 'run', event: 'run_abandoned' }, '> **Run abandoned**'],
			[{ type: 'run', event: 'run_moved_on' }, '> **run moved on**'],
			[{ type: 'end', outcome: 'failed', cuts: 0 }, '---\n\n*End of the session history: failed.*']
		])('shows %j as a callout', (rec, raw) => {
			expect(only(rec)).toBe(raw);
		});

		it('shows what a question asks, and its answer under the fields’ titles and the options’ labels', () => {
			const [question, answer] = raws(
				{
					type: 'question',
					ping_id: 'p1',
					ping_type: 'clarification',
					question: 'How should the API look?',
					answer_kind: 'form',
					form: {
						fields: [
							{
								id: 'shape',
								type: 'string',
								title: 'Endpoint layout',
								description: 'One way in, or one per resource',
								required: true,
								default: 'one',
								options: [
									{ id: 'one', label: 'One endpoint', detail: 'simpler to keep' },
									{ id: 'two', label: 'Two endpoints' }
								]
							},
							{
								id: 'extras',
								type: 'array',
								title: 'Also add',
								max_items: 2,
								options: [
									{ id: 'docs', label: 'API docs' },
									{ id: 'tests', label: 'Contract tests' }
								]
							},
							{ id: 'count', type: 'integer', minimum: 1 },
							{ id: 'ok', type: 'boolean' }
						]
					}
				},
				{
					type: 'answer',
					ping_id: 'p1',
					answer: 'accept',
					content: { shape: 'two', extras: ['docs', 'tests'], count: 3, other: 'x' }
				}
			);
			expect(question).toBe(
				[
					'> **Question for a person · clarification**',
					'>',
					'> How should the API look?',
					'>',
					'> - **Endpoint layout** · pick one · required · default: One endpoint',
					'>   One way in, or one per resource',
					'>   - One endpoint · *simpler to keep* `one`',
					'>   - Two endpoints `two`',
					'> - **Also add** · pick any · `max_items: 2`',
					'>   - API docs `docs`',
					'>   - Contract tests `tests`',
					'> - **count** · a number · `minimum: 1`',
					'> - **ok** · yes or no'
				].join('\n')
			);
			expect(answer).toBe(
				[
					'> **Answered**',
					'>',
					'> accept',
					'>',
					'> - **Endpoint layout**: Two endpoints',
					'> - **Also add**: API docs, Contract tests',
					'> - **count**: 3',
					'> - **other**: x'
				].join('\n')
			);
		});

		it('leaves a plain free-text question’s one field unsaid, and lists a choice question’s ids', () => {
			expect(
				only({
					type: 'question',
					question: 'Which file?',
					form: { fields: [{ id: 'answer', type: 'string', required: true }] }
				})
			).toBe('> **Question for a person**\n>\n> Which file?');
			expect(
				only({
					type: 'question',
					question: 'Stuck.',
					choices: [{ id: 'keep_going' }, { id: 'give_up' }]
				})
			).toBe(
				'> **Question for a person**\n>\n> Stuck.\n>\n> *Choices*\n>\n> - `keep_going`\n> - `give_up`'
			);
		});
	});

	describe('cuts', () => {
		it('marks a cut field with what is kept of how much, and why', () => {
			expect(
				only({
					type: 'cut',
					entry_seq: 17,
					entry: 'tool',
					field: 'diffs[0].new_text',
					kept: 2048,
					bytes: 3 * 1024 * 1024,
					reason: 'over the per-entry limit'
				})
			).toBe(
				`> **! Cut short: the tool’s diffs\\[0\\].new\\_text · ${fmtBytes(2048)} kept of ${fmtBytes(3 * 1024 * 1024)}**\n>\n> over the per-entry limit`
			);
		});

		it('says what is kept when the whole size is unknown', () => {
			expect(only({ type: 'cut', entry: 'message', field: 'text', kept: 100, bytes: 0 })).toBe(
				`> **! Cut short: the message’s text · ${fmtBytes(100)} kept**`
			);
		});

		it('marks entries dropped to fit the size limit', () => {
			expect(
				only({ type: 'cut', entry: 'entries', field: '', reason: 'the 12 oldest entries' })
			).toBe('> **! Entries dropped to fit the size limit**\n>\n> the 12 oldest entries');
		});
	});

	describe('lines it cannot read', () => {
		it('shows a malformed line as written, and renders the rest', () => {
			const out = blocks(
				{ type: 'message', text: 'Before.' },
				'{"type": "message", "text": "half',
				'[1, 2]',
				{ type: 'message', text: 'After.' }
			);
			expect(out.map((b) => [b.raw, b.startLine])).toEqual([
				['Before.', 1],
				[
					'*Line 2 could not be read; shown as written*\n\n```\n{"type": "message", "text": "half\n```',
					2
				],
				['*Line 3 could not be read; shown as written*\n\n```\n[1, 2]\n```', 3],
				['After.', 4]
			]);
		});

		it('shows a record of a type it does not know as written, and renders the rest', () => {
			const line = '{"type":"hologram","text":"```"}';
			expect(raws(line, { type: 'message', text: 'After.' })).toEqual([
				'*A “hologram” record, shown as written*\n\n````\n' + line + '\n````',
				'After.'
			]);
		});

		it('has nothing to show for an empty file', () => {
			expect(sessionBlocks('')).toEqual([]);
			expect(sessionBlocks('\n  \n')).toEqual([]);
		});
	});
});
