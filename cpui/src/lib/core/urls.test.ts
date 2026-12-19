import { describe, expect, it } from 'vitest';
import { initialsOf, to, workshopVial } from './urls';

describe('to', () => {
	it.each<[string, string]>([
		[to.desk(), '/'],
		[to.inbox(), '/inbox'],
		[to.ping('p1'), '/inbox/p1'],
		[to.runs(), '/runs'],
		[to.runs({ project: 'p1' }), '/runs?project=p1'],
		[to.runs({ tab: 'finished' }), '/runs?tab=finished'],
		[to.runs({ project: 'p1', tab: 'active' }), '/runs?project=p1&tab=active'],
		[
			to.runs({ tab: 'finished', outcome: 'failed', archived: 'yes' }),
			'/runs?tab=finished&outcome=failed&archived=yes'
		],
		[to.run('r1'), '/runs/r1'],
		[to.tickets(), '/tickets'],
		[to.tickets({ project: 'p1' }), '/tickets?project=p1'],
		[to.tickets({ view: 'v1' }), '/tickets?view=v1'],
		[to.tickets({ project: 'p1', view: 'v1' }), '/tickets?project=p1&view=v1'],
		[to.newTicket(), '/tickets/new'],
		[to.newTicket({ project: 'p1' }), '/tickets/new?project=p1'],
		[to.ticket('t1'), '/tickets/t1'],
		[to.ticket('t1', { workshop: 'p1' }), '/tickets/t1?workshop=p1'],
		[to.workshopTicket('p1', 'PROJ 1'), '/w/p1/tickets/PROJ%201'],
		[to.mergeRequests(), '/merge-requests'],
		[to.mergeRequests({ project: 'p1' }), '/merge-requests?project=p1'],
		[to.mergeRequests({ view: 'v1' }), '/merge-requests?view=v1'],
		[to.mergeRequests({ project: 'p1', view: 'v1' }), '/merge-requests?project=p1&view=v1'],
		[to.mergeRequest('p1', 12), '/merge-requests/p1/12'],
		[to.mergeRequest('p1', 12, 'docs'), '/merge-requests/p1/12?repo=docs'],
		[to.workshops(), '/w'],
		[to.newWorkshop(), '/w/new'],
		[to.workshop('p1'), '/w/p1'],
		[to.workshop('p1', 'overview'), '/w/p1'],
		[to.workshop('p1', 'configurations'), '/w/p1?tab=configurations'],
		[to.workshop('p1', 'members'), '/w/p1?tab=members'],
		[to.workshopSettings('p1'), '/w/p1?tab=settings'],
		[to.workshop('p1', 'artifacts'), '/w/p1?tab=artifacts'],
		[to.workshop('p1', 'tickets', { view: 'v1' }), '/w/p1?tab=tickets&view=v1'],
		[to.workshop('p1', 'mrs', { view: 'v1' }), '/w/p1?tab=mrs&view=v1'],
		[to.workshop('p1', 'mrs', { view: undefined }), '/w/p1?tab=mrs'],
		[to.workshop('p1', 'overview', { view: 'v1' }), '/w/p1'],
		[to.artifacts(), '/artifacts-library'],
		[to.artifacts(''), '/artifacts-library'],
		[to.artifacts('?project=p1&kind=output,log'), '/artifacts-library?project=p1&kind=output,log'],
		[to.artifacts(new URLSearchParams({ q: 'a b' })), '/artifacts-library?q=a+b'],
		[to.workshopArtifacts('p1'), '/w/p1?tab=artifacts'],
		[to.workshopArtifacts('p1', 'ext=md'), '/w/p1?tab=artifacts&ext=md'],
		[
			to.workshopArtifacts('p1', new URLSearchParams({ project: 'p2', tab: 'runs', q: 'x' })),
			'/w/p1?tab=artifacts&q=x'
		],
		[to.artifact('a'), '/artifacts-library/a'],
		[to.artifact('a', ''), '/artifacts-library/a'],
		[to.artifact('a', 'ext=png'), '/artifacts-library/a?ext=png'],
		[to.artifact('a', '?run=r1&kind=output,log'), '/artifacts-library/a?run=r1&kind=output,log'],
		[to.workshopArtifact('p1', 'a'), '/w/p1/artifacts-library/a'],
		[
			to.workshopArtifact('p1', 'a', new URLSearchParams({ project: 'p2', tab: 'runs', q: 'x' })),
			'/w/p1/artifacts-library/a?q=x'
		],
		[to.flows(), '/flows'],
		[to.flow('builder'), '/flows/builder'],
		[to.workshopFlow('p1', 'builder'), '/w/p1/flows/builder'],
		[to.system(), '/system/integrations'],
		[to.system('provisioner'), '/system/provisioner'],
		[to.system('assistant'), '/system/assistant'],
		[to.limits(), '/system/provisioner#limits'],
		[to.integrations('harness'), '/system/integrations/harness'],
		[to.account(), '/system/account'],
		[to.users(), '/system/users'],
		[to.skills(), '/skills'],
		[to.newSkill(), '/skills/new'],
		[to.skill('s1'), '/skills/s1'],
		[to.newSkillset(), '/skills/sets/new'],
		[to.skillset('s1'), '/skills/sets/s1'],
		[to.warRoom(), '/war-room']
	])('builds %s', (built, url) => {
		expect(built).toBe(url);
	});

	it('leaves an empty query value out', () => {
		expect(to.runs({ project: '' })).toBe('/runs');
	});

	it('escapes a query value', () => {
		expect(to.tickets({ project: 'a b&c=d' })).toBe('/tickets?project=a+b%26c%3Dd');
	});

	it('escapes a flow’s name in its path', () => {
		expect(to.flow('my flow/2')).toBe('/flows/my%20flow%2F2');
		expect(to.workshopFlow('p1', 'my flow/2')).toBe('/w/p1/flows/my%20flow%2F2');
	});
});

describe('workshopVial', () => {
	const ids = ['a', 'b', 'c', 'dev', 'prod', '01TESTPROJ', 'another-one', ''];

	it('gives a workshop the same vial every time', () => {
		for (const id of ids) expect(workshopVial(id)).toEqual(workshopVial(id));
	});

	it('picks a theme token, never a colour', () => {
		for (const id of ids) expect(workshopVial(id).hue).toMatch(/^var\(--[a-z0-9-]+\)$/);
	});

	it('keeps the fill between 30 and 74', () => {
		for (const id of ids) {
			const { fill } = workshopVial(id);
			expect(fill).toBeGreaterThanOrEqual(30);
			expect(fill).toBeLessThan(75);
		}
	});

	it('tells workshops apart', () => {
		expect(new Set(ids.map((id) => workshopVial(id).hue)).size).toBeGreaterThan(1);
	});
});

describe('initialsOf', () => {
	it.each([
		['Lucas Roland', 'LR'],
		['lucas', 'LU'],
		['x', 'X'],
		['Ada Byron Lovelace', 'AL'],
		['  spaced   out  ', 'SO'],
		['', '?'],
		['   ', '?']
	])('reads %j as %s', (name, initials) => {
		expect(initialsOf(name)).toBe(initials);
	});
});
