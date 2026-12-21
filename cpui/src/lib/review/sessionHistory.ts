// The doc page's view of an agent attempt's session history (a `session`
// snapshot: JSON Lines, a header, the attempt's entries in log order, an
// end). Each record becomes DocBlocks — markdown rendered the doc page's
// way — carrying its line of the file: a summary from the header, a heading
// per turn, the agent's messages as markdown, prompts and thoughts folded,
// each tool call with its input, output and diffs fenced (folded when long),
// plans as checklists, what people and the engine did as callouts, and a
// marker wherever the engine had to cut something short. A line that does
// not parse, or whose type this view does not know, is shown as written, and
// the rest of the history still renders.
import { fmtAbs, fmtBytes, fmtDuration, hasTime } from '$lib/core/format';
import { I } from '$lib/design/icons';
import { t, type AnyKey } from '$lib/i18n/index.svelte';
import type { DocBlock } from '$lib/review/reviewDoc';

type Rec = Record<string, unknown>;
/** A block before its place in the file is known. */
interface Piece {
	raw: string;
	fold?: string;
}

/** Past either, a tool's input, output or diff starts folded. */
const LONG_LINES = 16;
const LONG_CHARS = 1600;

const str = (v: unknown) => (typeof v === 'string' ? v : v == null ? '' : String(v));
const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : 0);
const isRec = (v: unknown): v is Rec => typeof v === 'object' && v !== null && !Array.isArray(v);
const recs = (v: unknown): Rec[] => (Array.isArray(v) ? v.filter(isRec) : []);
const lineCount = (s: string) => s.replace(/\n$/, '').split('\n').length;
const isLong = (s: string) => s.length > LONG_CHARS || lineCount(s) > LONG_LINES;

/** A fence its text cannot close: longer than any run of backticks inside. */
function fenced(text: string, lang = ''): string {
	const runs = text.match(/`{3,}/g) ?? [];
	const fence = '`'.repeat(Math.max(3, ...runs.map((r) => r.length + 1)));
	return `${fence}${lang}\n${text.replace(/\n$/, '')}\n${fence}`;
}

/** Text inside a sentence: one line, no markdown of its own. */
const plain = (s: string) =>
	s
		.replace(/\s+/g, ' ')
		.trim()
		.replace(/[\\`*_[\]<>|~#]/g, '\\$&');

/** A code span its text cannot close. */
const code = (s: string) => {
	const fence = '`'.repeat(Math.max(0, ...(s.match(/`+/g) ?? []).map((r) => r.length)) + 1);
	const pad = s.startsWith('`') || s.endsWith('`') ? ' ' : '';
	return fence + pad + s + pad + fence;
};

/** A callout: a quoted block led by its label in bold. */
const callout = (label: string, body = '') =>
	(body.trim() ? `**${label}**\n\n${body.trimEnd()}` : `**${label}**`)
		.split('\n')
		.map((l) => (l ? `> ${l}` : '>'))
		.join('\n');

/** A label and, when there is one, what follows it on the same line. */
const joined = (...parts: string[]) => parts.filter(Boolean).join(' · ');

/** A word from the engine (a status, a kind) as a person reads it. */
const word = (s: string) => plain(s.replace(/_/g, ' '));

function lookup(map: Record<string, AnyKey>, v: string): string {
	return v in map ? t(map[v]) : word(v);
}

const STOPS: Record<string, AnyKey> = {
	completed: 'doc.session.stop.completed',
	failed: 'doc.session.stop.failed',
	timeout: 'doc.session.stop.timeout',
	harness_error: 'doc.session.stop.harness_error',
	waiting_on_human: 'doc.session.stop.waiting_on_human',
	held: 'doc.session.stop.held',
	paused: 'doc.session.stop.paused',
	aborted: 'doc.session.stop.aborted',
	shutdown: 'doc.session.stop.shutdown',
	budget: 'doc.session.stop.budget',
	error: 'doc.session.stop.error',
	outcome: 'doc.session.stop.outcome'
};
const OUTCOMES: Record<string, AnyKey> = {
	completed: 'doc.session.outcome.completed',
	failed: 'doc.session.outcome.failed',
	unfinished: 'doc.session.outcome.unfinished'
};
const PROMPTS: Record<string, AnyKey> = {
	stage: 'doc.session.prompt.stage',
	answer: 'doc.session.prompt.answer',
	restart: 'doc.session.prompt.restart',
	messages: 'doc.session.prompt.messages',
	handback: 'doc.session.prompt.handback'
};
const RUN_EVENTS: Record<string, AnyKey> = {
	run_paused: 'doc.session.run.run_paused',
	run_resumed: 'doc.session.run.run_resumed',
	run_abandoned: 'doc.session.run.run_abandoned'
};

/** A time as a person reads it; '' for none. */
const when = (v: unknown) => (typeof v === 'string' && hasTime(v) ? fmtAbs(v) : '');

/** The record a line holds, or null when it holds none. */
function parse(line: string): Rec | null {
	try {
		const v = JSON.parse(line) as unknown;
		return isRec(v) && typeof v.type === 'string' ? v : null;
	} catch {
		return null;
	}
}

/** The blocks of a session history; none for an empty file. */
export function sessionBlocks(src: string): DocBlock[] {
	const lines = src
		.split('\n')
		.map((text, i) => ({ text, line: i + 1, rec: parse(text) }))
		.filter((l) => l.text.trim());
	const end = lines.find((l) => l.rec?.type === 'end')?.rec ?? null;
	const out: DocBlock[] = [];
	// Each question's fields, by ping: what its answer's ids stand for.
	const forms = new Map<string, Rec[]>();
	let heading = '';
	let turn = '';
	let turns = 0;
	const push = (p: Piece, line: number) =>
		out.push({
			raw: p.raw,
			heading,
			startLine: line,
			endLine: line,
			...(p.fold ? { fold: p.fold } : {})
		});
	for (const { text, line, rec } of lines) {
		if (!rec) {
			push({ raw: asWritten(text, t('doc.session.unreadable', { line })) }, line);
			continue;
		}
		if (rec.type === 'header') {
			heading = t('doc.session.title', {
				stage: str(rec.stage) || '?',
				attempt: num(rec.attempt)
			});
			push({ raw: `## ${heading}` }, line);
			const sum = summary(rec, end);
			if (sum) push({ raw: sum }, line);
			continue;
		}
		const tn = str(rec.turn);
		if (tn && tn !== turn) {
			turn = tn;
			heading = t('doc.session.turn', { n: ++turns });
			push({ raw: `### ${heading}` }, line);
		}
		if (rec.type === 'question' && isRec(rec.form))
			forms.set(str(rec.ping_id), recs(rec.form.fields));
		const pieces = render(rec, forms.get(str(rec.ping_id)) ?? []);
		if (!pieces)
			push({ raw: asWritten(text, t('doc.session.unknown', { type: str(rec.type) })) }, line);
		else for (const p of pieces) push(p, line);
	}
	return out;
}

/** A line shown exactly as it was written, under why. */
const asWritten = (text: string, why: string) => `*${plain(why)}*\n\n${fenced(text)}`;

/** The header's summary, with the end's outcome and cut count when the file
 *  has its end. */
function summary(h: Rec, end: Rec | null): string {
	const items = [
		joined(
			...(
				[
					['doc.session.agent', h.agent],
					['doc.session.harness', h.harness],
					['doc.session.model', h.model]
				] as const
			)
				.filter(([, v]) => str(v))
				.map(([k, v]) => `**${t(k)}** ${plain(str(v))}`)
		),
		joined(
			when(h.started_at) && `**${t('doc.session.started')}** ${when(h.started_at)}`,
			when(h.captured_at) && `**${t('doc.session.captured')}** ${when(h.captured_at)}`
		),
		joined(
			str(h.stop) && `**${t('doc.session.stopped')}** ${lookup(STOPS, str(h.stop))}`,
			h.over === false ? t('doc.session.notOver') : ''
		)
	];
	if (end) {
		items.push(
			joined(
				`**${t('doc.session.outcome')}** ${lookup(OUTCOMES, str(end.outcome))}`,
				plain(str(end.reason))
			),
			num(end.cuts)
				? `**${t('doc.session.cuts', { count: num(end.cuts) })}**`
				: t('doc.session.noCuts')
		);
	}
	return items
		.filter(Boolean)
		.map((i) => `- ${i}`)
		.join('\n');
}

/** A record's pieces; null when its type is not known here. `fields` are
 *  the fields of the question an answer answers. */
function render(r: Rec, fields: Rec[]): Piece[] | null {
	switch (r.type) {
		case 'prompt':
			return [
				{
					raw: str(r.text).trim() || `*${t('doc.session.emptyText')}*`,
					fold: PROMPTS[str(r.kind)] ? t(PROMPTS[str(r.kind)]) : t('doc.session.prompt')
				}
			];
		case 'thought':
			return [
				{
					raw: str(r.text).trim() || `*${t('doc.session.emptyText')}*`,
					fold: t('doc.session.thought')
				}
			];
		case 'message':
			return str(r.text).trim() ? [{ raw: str(r.text) }] : [];
		case 'tool':
			return tool(r);
		case 'plan':
			return [{ raw: plan(r) }];
		case 'notice':
			return [{ raw: callout(t('doc.session.notice'), str(r.text)) }];
		case 'session':
			return [{ raw: `*${t('doc.session.session')}* ${code(str(r.session_id))}` }];
		case 'human_message':
			return [
				{
					raw: callout(
						t('doc.session.humanMessage', { user: plain(str(r.user)) || t('doc.session.someone') }),
						str(r.text)
					)
				}
			];
		case 'delivered':
			return [
				{
					raw: `*${t('doc.session.delivered', { count: Array.isArray(r.message_ids) ? r.message_ids.length : 0 })}*`
				}
			];
		case 'question':
			return [
				{
					raw: callout(
						joined(t('doc.session.question'), word(str(r.ping_type))),
						[
							str(r.question),
							str(r.context) && `*${t('doc.session.context')}*\n\n${str(r.context)}`,
							form(recs(isRec(r.form) ? r.form.fields : null)),
							choices(r.choices)
						]
							.filter(Boolean)
							.join('\n\n')
					)
				}
			];
		case 'answer':
			return [{ raw: answer(r, fields) }];
		case 'hold_taken':
			return [
				{
					raw: callout(
						joined(
							t('doc.session.holdTaken', { user: plain(str(r.user)) || t('doc.session.someone') }),
							r.start === true ? t('doc.session.fromTheStart') : ''
						)
					)
				}
			];
		case 'hold_opened':
			return [{ raw: callout(t('doc.session.holdOpened')) }];
		case 'hold_released':
			return [
				{
					raw: callout(
						joined(
							t('doc.session.holdReleased', {
								user: plain(str(r.user)) || t('doc.session.someone')
							}),
							num(r.duration_ms)
								? t('doc.session.after', { d: fmtDuration(num(r.duration_ms)) })
								: ''
						),
						str(r.reason)
					)
				}
			];
		case 'paused':
			return [{ raw: callout(t('doc.session.paused'), str(r.reason)) }];
		case 'resumed':
			return [{ raw: callout(t('doc.session.resumed'), str(r.reason)) }];
		case 'stage_end':
			return [
				{
					raw: callout(
						r.outcome === 'completed'
							? t('doc.session.stageCompleted')
							: t('doc.session.stageFailed'),
						[str(r.reason), str(r.error) && fenced(str(r.error))].filter(Boolean).join('\n\n')
					)
				}
			];
		case 'run':
			return [{ raw: callout(lookup(RUN_EVENTS, str(r.event)), str(r.reason)) }];
		case 'cut':
			return [{ raw: cut(r) }];
		case 'end':
			return [
				{
					raw: `---\n\n*${t('doc.session.end', { outcome: lookup(OUTCOMES, str(r.outcome)) })}*`
				}
			];
		default:
			return null;
	}
}

/** A tool call: what it was and how it went, then its input, output and
 *  diffs, each fenced and folded when long. */
function tool(r: Rec): Piece[] {
	const status = str(r.status);
	const mark = status === 'completed' ? `${I.ok} ` : status === 'failed' ? `${I.bad} ` : '';
	const title = plain(str(r.title)) || t('doc.session.tool');
	const locs = (Array.isArray(r.locations) ? r.locations : []).map(str).filter(Boolean);
	const head = [
		joined(`${mark}**${title}**`, word(str(r.kind)), word(status)),
		locs.map(code).join(', ')
	]
		.filter(Boolean)
		.join('\n\n');
	const out: Piece[] = [{ raw: head }];
	const input = pretty(str(r.input));
	if (input.text.trim()) {
		const label = t('doc.session.input');
		out.push(section(label, `**${label}**`, fenced(input.text, input.lang), input.text));
	}
	const output = str(r.output);
	if (output.trim()) {
		const label = t('doc.session.output');
		out.push(section(label, `**${label}**`, fenced(output), output));
	}
	for (const d of recs(r.diffs)) {
		const path = str(d.path) || t('doc.session.file');
		const diff = unified(path, str(d.old_text), str(d.new_text));
		out.push(
			section(
				t('doc.session.diffOf', { path }),
				`**${t('doc.session.diff')}** ${code(path)}`,
				fenced(diff, 'diff'),
				diff
			)
		);
	}
	return out;
}

/** A listing under its head; when long, folded under `fold` (and its
 *  length) instead. */
function section(fold: string, head: string, listing: string, text: string): Piece {
	return isLong(text)
		? { raw: listing, fold: t('doc.session.lines', { label: fold, count: lineCount(text) }) }
		: { raw: `${head}\n\n${listing}` };
}

/** JSON indented to be read; anything else as it came. */
function pretty(s: string): { text: string; lang: string } {
	try {
		const v = JSON.parse(s) as unknown;
		if (typeof v === 'object' && v !== null)
			return { text: JSON.stringify(v, null, 2), lang: 'json' };
	} catch {
		/* not JSON: shown as written */
	}
	return { text: s, lang: '' };
}

/** Old and new text as one hunk: what both share at either end is context
 *  (three lines of it), the rest removed then added. */
function unified(path: string, before: string, after: string): string {
	const split = (s: string) => (s ? s.replace(/\n$/, '').split('\n') : []);
	const o = split(before);
	const n = split(after);
	let p = 0;
	while (p < o.length && p < n.length && o[p] === n[p]) p++;
	let s = 0;
	while (s < o.length - p && s < n.length - p && o[o.length - 1 - s] === n[n.length - 1 - s]) s++;
	const from = Math.max(0, p - 3);
	const tail = Math.min(s, 3);
	const oEnd = o.length - s;
	const nEnd = n.length - s;
	const oLen = oEnd + tail - from;
	const nLen = nEnd + tail - from;
	const at = (len: number) => `${len ? from + 1 : from},${len}`;
	return [
		`--- ${before ? `a/${path}` : '/dev/null'}`,
		`+++ b/${path}`,
		`@@ -${at(oLen)} +${at(nLen)} @@`,
		...o.slice(from, p).map((l) => ` ${l}`),
		...o.slice(p, oEnd).map((l) => `-${l}`),
		...n.slice(p, nEnd).map((l) => `+${l}`),
		...o.slice(oEnd, oEnd + tail).map((l) => ` ${l}`)
	].join('\n');
}

/** A plan as a checklist: done ticked, the step under way marked. */
function plan(r: Rec): string {
	const items = recs(r.entries).map((e) => {
		const done = e.status === 'completed';
		const status = e.status === 'in_progress' ? ` · *${t('doc.session.inProgress')}*` : '';
		const prio = str(e.priority)
			? ` · *${t('doc.session.priority', { p: word(str(e.priority)) })}*`
			: '';
		return `- [${done ? 'x' : ' '}] ${plain(str(e.content))}${status}${prio}`;
	});
	return [
		`**${t('doc.session.plan')}**`,
		items.join('\n') || `*${t('doc.session.emptyPlan')}*`
	].join('\n\n');
}

/** What a question asks: each field with its kind, its description, its
 *  options and what bounds it; '' for a single plain free-text answer. */
function form(fields: Rec[]): string {
	const [first] = fields;
	if (
		!first ||
		(fields.length === 1 &&
			!str(first.title) &&
			!str(first.description) &&
			!recs(first.options).length &&
			str(first.type) === 'string')
	)
		return '';
	return fields
		.map((f) => {
			const opts = recs(f.options);
			const kind =
				f.type === 'array'
					? 'doc.session.field.any'
					: opts.length
						? 'doc.session.field.one'
						: f.type === 'boolean'
							? 'doc.session.field.boolean'
							: f.type === 'number' || f.type === 'integer'
								? 'doc.session.field.number'
								: 'doc.session.field.text';
			const bounds = BOUNDS.filter((k) => f[k] != null && f[k] !== '').map((k) =>
				code(`${k}: ${str(f[k])}`)
			);
			const head = joined(
				`**${plain(str(f.title) || str(f.id))}**`,
				t(kind),
				f.required === true ? t('doc.session.required') : '',
				f.default != null ? t('doc.session.default', { value: valueOf(f.default, opts) }) : '',
				...bounds
			);
			return [
				`- ${head}`,
				str(f.description) && `  ${plain(str(f.description))}`,
				...opts.map(
					(o) =>
						`  - ${joined(plain(str(o.label) || str(o.id)), str(o.detail) && `*${plain(str(o.detail))}*`)} ${code(str(o.id))}`
				)
			]
				.filter(Boolean)
				.join('\n');
		})
		.join('\n');
}

/** A field's bounds, as the history names them. */
const BOUNDS = [
	'format',
	'pattern',
	'min_length',
	'max_length',
	'minimum',
	'maximum',
	'min_items',
	'max_items'
] as const;

/** What a choice question may be answered, by id. */
function choices(v: unknown): string {
	const cs = recs(v);
	if (!cs.length) return '';
	return [`*${t('doc.session.choices')}*`, cs.map((c) => `- ${code(str(c.id))}`).join('\n')].join(
		'\n\n'
	);
}

/** A form's value as a person reads it: an option's label for its id. */
function valueOf(v: unknown, opts: Rec[]): string {
	const label = (id: unknown) => {
		const o = opts.find((o) => o.id === id);
		return o ? str(o.label) || str(o.id) : typeof id === 'string' ? id : JSON.stringify(id);
	};
	return plain(Array.isArray(v) ? v.map(label).join(', ') : label(v));
}

/** A person's answer: its text, their note, and a form's values, each under
 *  its field's title, an option under its label. */
function answer(r: Rec, fields: Rec[]): string {
	const user = plain(str(r.user));
	const label = user ? t('doc.session.answeredBy', { user }) : t('doc.session.answered');
	const content = isRec(r.content)
		? Object.entries(r.content)
				.map(([k, v]) => {
					const f = fields.find((f) => f.id === k);
					return `- **${plain(f ? str(f.title) || k : k)}**: ${valueOf(v, f ? recs(f.options) : [])}`;
				})
				.join('\n')
		: '';
	return callout(
		label,
		[
			str(r.answer),
			str(r.feedback) && `*${t('doc.session.feedback')}*\n\n${str(r.feedback)}`,
			content
		]
			.filter(Boolean)
			.join('\n\n')
	);
}

/** Where the engine had to cut something short: what, how much of it is
 *  kept, and why. */
function cut(r: Rec): string {
	const label =
		r.entry === 'entries' || !str(r.field)
			? t('doc.session.cutEntries')
			: t('doc.session.cutField', { field: plain(str(r.field)), entry: word(str(r.entry)) });
	const sizes = num(r.bytes)
		? t('doc.session.kept', { kept: fmtBytes(num(r.kept)), bytes: fmtBytes(num(r.bytes)) })
		: num(r.kept)
			? t('doc.session.keptOnly', { kept: fmtBytes(num(r.kept)) })
			: '';
	return callout(`${I.warn} ${joined(label, sizes)}`, str(r.reason));
}
