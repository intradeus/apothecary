import { describe, expect, it } from 'vitest';
import {
	filterSummary,
	filtersEmpty,
	mrParams,
	parseUserParam,
	ticketParams,
	tidy,
	uniqueValues,
	userParam,
	type Translate
} from './view';

/** A translation that shows the key and its params, so a test reads which
 *  message was picked and with what. */
const t: Translate = (key, params) => (params ? `${key}(${Object.values(params).join('|')})` : key);

describe('uniqueValues', () => {
	it('keeps each value once, first seen first, without blanks', () => {
		expect(uniqueValues(['b', 'a', '', 'b', 'c'])).toEqual(['b', 'a', 'c']);
		expect(uniqueValues([])).toEqual([]);
	});
});

describe('tidy', () => {
	it('drops the unset fields and keeps the rest, false included', () => {
		expect(tidy({ a: '', b: [], c: undefined, d: 'x', e: ['y'], f: false })).toEqual({
			d: 'x',
			e: ['y'],
			f: false
		});
	});

	it('is undefined when nothing is set', () => {
		expect(tidy({ a: '', b: [] })).toBeUndefined();
		expect(tidy({})).toBeUndefined();
	});
});

describe('userParam / parseUserParam', () => {
	it('spells me and nobody as the API does, a name as itself', () => {
		expect(userParam({ me: true })).toBe('@me');
		expect(userParam({ none: true })).toBe('@none');
		expect(userParam({ name: ' ada ' })).toBe('ada');
	});

	it('is undefined for anyone: nothing set, or a blank name', () => {
		expect(userParam()).toBeUndefined();
		expect(userParam({})).toBeUndefined();
		expect(userParam({ name: '  ' })).toBeUndefined();
	});

	it('prefers me over a name left behind', () => {
		expect(userParam({ me: true, name: 'ada' })).toBe('@me');
	});

	it('parses back what userParam writes', () => {
		expect(parseUserParam('@me')).toEqual({ me: true });
		expect(parseUserParam('@none')).toEqual({ none: true });
		expect(parseUserParam(' ada ')).toEqual({ name: 'ada' });
		expect(parseUserParam(' ')).toBeUndefined();
	});
});

describe('ticketParams', () => {
	it('sends done always: a view’s blank done is any, not the API’s open', () => {
		expect(ticketParams({})).toEqual({ done: 'any' });
		expect(ticketParams({ done: 'open' })).toEqual({ done: 'open' });
		expect(ticketParams({ done: 'done' })).toEqual({ done: 'done' });
	});

	it('maps every filter to its param, lists trimmed and blanks dropped', () => {
		expect(
			ticketParams({
				text: ' login ',
				done: 'open',
				workshop: 'w1',
				repo: 'ignored',
				tickets: {
					assignee: { me: true },
					project: ' ABC ',
					statuses: ['To Do', ' ', 'In Progress '],
					types: ['Bug'],
					labels: ['ui', '']
				}
			})
		).toEqual({
			done: 'open',
			q: 'login',
			assignee: '@me',
			project: 'ABC',
			status: ['To Do', 'In Progress'],
			type: ['Bug'],
			label: ['ui']
		});
	});

	it('leaves out an empty list and a blank text', () => {
		expect(ticketParams({ text: '  ', tickets: { statuses: [' '], labels: [] } })).toEqual({
			done: 'any'
		});
	});
});

describe('mrParams', () => {
	it('is empty for the zero filter: open merge requests', () => {
		expect(mrParams({})).toEqual({});
		expect(mrParams({ mrs: { state: '', draft: '', approved: '' } })).toEqual({});
	});

	it('maps every filter to its param', () => {
		expect(
			mrParams({
				text: 'retry',
				repo: 'docs',
				mrs: {
					state: 'merged',
					assignee: { me: true },
					author: { name: 'ada' },
					reviewer: { me: true },
					draft: 'no',
					approved: 'yes',
					target: ' main ',
					labels: ['bug', ' ']
				}
			})
		).toEqual({
			state: 'merged',
			assignee: '@me',
			author: 'ada',
			reviewer: '@me',
			draft: 'no',
			approved: 'yes',
			target: 'main',
			label: ['bug'],
			q: 'retry'
		});
	});
});

describe('filtersEmpty', () => {
	it('is empty with nothing set, and with only the other kind’s fields', () => {
		expect(filtersEmpty('tickets', {})).toBe(true);
		expect(filtersEmpty('merge_requests', {})).toBe(true);
		expect(filtersEmpty('tickets', { repo: 'docs', mrs: { draft: 'yes' } })).toBe(true);
		expect(filtersEmpty('merge_requests', { done: 'open', tickets: { project: 'ABC' } })).toBe(
			true
		);
	});

	it('counts blanks as unset', () => {
		expect(filtersEmpty('tickets', { text: ' ', tickets: { assignee: { name: ' ' } } })).toBe(true);
		expect(filtersEmpty('merge_requests', { repo: ' ', mrs: { state: '' } })).toBe(true);
	});

	it('counts the workshop and the text, either kind', () => {
		expect(filtersEmpty('tickets', { workshop: 'w1' })).toBe(false);
		expect(filtersEmpty('merge_requests', { text: 'x' })).toBe(false);
	});

	it('counts each kind’s own filters', () => {
		expect(filtersEmpty('tickets', { done: 'open' })).toBe(false);
		expect(filtersEmpty('tickets', { tickets: { labels: ['ui'] } })).toBe(false);
		expect(filtersEmpty('merge_requests', { repo: 'docs' })).toBe(false);
		expect(filtersEmpty('merge_requests', { mrs: { approved: 'no' } })).toBe(false);
	});
});

describe('filterSummary', () => {
	it('says nothing for no filter', () => {
		expect(filterSummary('tickets', {}, t)).toEqual([]);
		expect(filterSummary('merge_requests', {}, t)).toEqual([]);
	});

	it('summarises a tickets view in the editor’s order, the text last', () => {
		expect(
			filterSummary(
				'tickets',
				{
					text: 'login',
					done: 'open',
					tickets: {
						assignee: { me: true },
						project: 'ABC',
						statuses: ['To Do', 'Doing'],
						types: ['Bug'],
						labels: ['ui']
					}
				},
				t
			)
		).toEqual([
			'views.chip.open',
			'views.chip.assigneeMe',
			'views.chip.project(ABC)',
			'views.chip.statuses(To Do, Doing)',
			'views.chip.types(Bug)',
			'views.chip.labels(ui)',
			'views.chip.text(login)'
		]);
	});

	it('names an unassigned and a named assignee, and done', () => {
		expect(
			filterSummary('tickets', { done: 'done', tickets: { assignee: { none: true } } }, t)
		).toEqual(['views.chip.done', 'views.chip.assigneeNone']);
		expect(filterSummary('tickets', { tickets: { assignee: { name: 'ada' } } }, t)).toEqual([
			'views.chip.assignee(ada)'
		]);
	});

	it('summarises a merge requests view', () => {
		expect(
			filterSummary(
				'merge_requests',
				{
					repo: 'docs',
					text: 'retry',
					mrs: {
						state: 'merged',
						assignee: { name: 'ada' },
						author: { me: true },
						reviewer: { name: 'bob' },
						draft: 'yes',
						approved: 'no',
						target: 'main',
						labels: ['bug']
					}
				},
				t
			)
		).toEqual([
			'views.chip.repo(docs)',
			'views.chip.merged',
			'views.chip.assignee(ada)',
			'views.chip.authorMe',
			'views.chip.reviewer(bob)',
			'views.chip.draft',
			'views.chip.notApproved',
			'views.chip.target(main)',
			'views.chip.labels(bug)',
			'views.chip.text(retry)'
		]);
	});

	it('says closed, any state, not draft, approved, a named author and me as reviewer', () => {
		expect(
			filterSummary(
				'merge_requests',
				{ mrs: { state: 'closed', draft: 'no', approved: 'yes', author: { name: 'ada' } } },
				t
			)
		).toEqual([
			'views.chip.closed',
			'views.chip.author(ada)',
			'views.chip.notDraft',
			'views.chip.approved'
		]);
		expect(
			filterSummary('merge_requests', { mrs: { state: 'any', reviewer: { me: true } } }, t)
		).toEqual(['views.chip.anyState', 'views.chip.reviewerMe']);
	});

	it('has no unassigned on a merge request: the engine refuses it', () => {
		expect(filterSummary('merge_requests', { mrs: { author: { none: true } } }, t)).toEqual([]);
	});
});
