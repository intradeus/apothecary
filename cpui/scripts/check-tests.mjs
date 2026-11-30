#!/usr/bin/env node
// Every component and module has its tests beside it: Foo.svelte → Foo.test.ts,
// foo.ts → foo.test.ts, foo.svelte.ts → foo.svelte.test.ts. Coverage says how
// much ran; this says nothing was skipped, so a new component can't arrive
// untested.
//
// Routes too: in src/routes, a +page.svelte or +page.ts has page.test.ts
// beside it, a +layout.svelte or +layout.ts layout.test.ts, a +error.svelte
// error.test.ts (SvelteKit keeps the + prefix for its own files; one test
// covers a folder's .svelte and .ts both). The routes that had no test when
// this began are listed in UNTESTED_ROUTES, a list that only shrinks: a route
// not on it needs its test, and one on it that has gained its test, or is
// gone, fails until its entry is dropped.
//
// It also fails on two paths in src/ that differ only by case. macOS and
// Windows can't tell them apart, so the second overwrites the first or an
// import resolves to the wrong one. That includes import specifiers:
// `./foo.svelte` names both foo.svelte.ts and Foo.svelte, so a rune module
// beside its component needs its own name (noiseState.svelte.ts beside
// Noise.svelte), and so does its test.
//
// A module with only types has nothing to run, so it needs no test. Anything
// else that can't be tested usefully goes in EXEMPT, with the reason.
//
//   npm run lint:tests

import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { basename, dirname, join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = fileURLToPath(new URL('..', import.meta.url));
const SRC = join(ROOT, 'src');
const LIB = join(SRC, 'lib');
const ROUTES = join(SRC, 'routes');

/** Path from src/lib → why it has no test. */
const EXEMPT = {};

/** A route file → the test beside it. */
const ROUTE_TEST = {
	'+page.svelte': 'page.test.ts',
	'+page.ts': 'page.test.ts',
	'+layout.svelte': 'layout.test.ts',
	'+layout.ts': 'layout.test.ts',
	'+error.svelte': 'error.test.ts'
};

/** Path from src/routes → a route file still without its test. Only shrinks. */
const UNTESTED_ROUTES = [
	'+error.svelte',
	'+layout.svelte',
	'+layout.ts',
	'+page.svelte',
	'analytics/+page.svelte',
	'analytics/[id]/+page.svelte',
	'analytics/scorecards/+page.svelte',
	'artifacts-library/+page.svelte',
	'cli-login/+page.svelte',
	'g/[...rest]/+page.ts',
	'inbox/+page.svelte',
	'inbox/[pingId]/+layout.svelte',
	'inbox/[pingId]/+page.svelte',
	'merge-requests/+page.svelte',
	'merge-requests/[project]/[iid]/+page.svelte',
	'notices/+page.svelte',
	'runs/+page.svelte',
	'runs/[runId]/+page.svelte',
	'skills/+layout.svelte',
	'skills/+page.svelte',
	'skills/sets/[skillsetId]/+page.svelte',
	'system/+layout.svelte',
	'system/+page.ts',
	'system/account/+page.svelte',
	'system/channels/+page.svelte',
	'system/integrations/+page.ts',
	'system/integrations/[port]/+page.svelte',
	'system/integrations/[port]/+page.ts',
	'system/observability/+page.svelte',
	'system/providers/+page.svelte',
	'system/provisioner/+page.svelte',
	'system/users/+page.svelte',
	'tickets/+page.svelte',
	'tickets/[ticketId]/+layout.svelte',
	'tickets/new/+page.svelte',
	'w/+page.svelte',
	'w/[workshop]/+layout.svelte',
	'w/[workshop]/flows/[name]/+layout.svelte',
	'w/[workshop]/flows/[name]/+page.svelte',
	'w/[workshop]/tickets/[key]/+page.svelte',
	'w/new/+page.svelte',
	'war-room/+page.svelte'
];

function* walk(dir) {
	for (const name of readdirSync(dir)) {
		const p = join(dir, name);
		if (statSync(p).isDirectory()) {
			if (name !== 'generated' && name !== 'locales') yield* walk(p);
		} else if (/\.(ts|svelte)$/.test(p) && !p.endsWith('.test.ts') && !p.endsWith('.d.ts')) yield p;
	}
}

/** True when the file exports nothing that exists at runtime. */
const typesOnly = (text) =>
	!/^\s*export\s+(?!type\b|interface\b)/m.test(text.replace(/\/\*[\s\S]*?\*\//g, '')) ||
	/^(?:\s*(?:\/\/.*|export \* from .*|export type .*|import type .*))*\s*$/.test(text);

const missing = [];
for (const file of walk(LIB)) {
	const rel = relative(LIB, file);
	if (rel in EXEMPT) continue;
	if (file.endsWith('.ts') && typesOnly(readFileSync(file, 'utf8'))) continue;
	if (/(^|\/)index\.ts$/.test(rel) && !rel.startsWith('api/') && !rel.startsWith('i18n/')) continue; // a barrel
	const test = file.replace(/\.ts$|\.svelte$/, '.test.ts');
	if (!existsSync(test)) missing.push(relative(SRC, file));
}

/** Route files with the test each needs. */
const routes = [...walk(ROUTES)]
	.filter((file) => basename(file) in ROUTE_TEST)
	.map((file) => ({ file, test: join(dirname(file), ROUTE_TEST[basename(file)]) }));
const untested = new Set(UNTESTED_ROUTES);
const stale = [];
for (const { file, test } of routes) {
	const rel = relative(ROUTES, file);
	if (untested.delete(rel)) {
		if (existsSync(test)) stale.push(`src/routes/${rel} (it has its test now)`);
	} else if (!existsSync(test)) missing.push(relative(SRC, file));
}
for (const rel of untested) stale.push(`src/routes/${rel} (no such route)`);

/** Every file under dir, generated code and locales included. */
function* all(dir) {
	for (const name of readdirSync(dir)) {
		const p = join(dir, name);
		if (statSync(p).isDirectory()) yield* all(p);
		else yield p;
	}
}

// Names that differ only by case overwrite each other on macOS and Windows.
// A file is keyed by the specifier that imports it (`.ts`/`.js` dropped), and
// by the test it will need, so neither the files nor their tests can collide.
const seen = new Map();
const clashes = [];
/** Claims `name` for `file`; a name differing only by case is a clash. */
const claim = (name, file) => {
	const key = name.toLowerCase();
	const other = seen.get(key);
	if (other && other.name !== name) clashes.push(`src/${other.file} and src/${file} (${name})`);
	seen.set(key, { name, file });
};
for (const file of all(SRC)) {
	const rel = relative(SRC, file);
	claim(rel, rel);
	claim(rel.replace(/\.(ts|js)$/, ''), rel);
}
for (const file of walk(LIB)) {
	const rel = relative(SRC, file);
	claim(rel.replace(/\.ts$|\.svelte$/, '.test.ts'), rel);
}
for (const { file, test } of routes) claim(relative(SRC, test), relative(SRC, file));
if (clashes.length) {
	console.error(
		'Paths in src/ differ only by case; rename one (see docs/frontend-standards.md):\n  ' +
			clashes.join('\n  ')
	);
	process.exit(1);
}

if (missing.length) {
	console.error(
		`No test beside ${missing.length} file(s):\n` + missing.map((m) => `  src/${m}`).join('\n')
	);
	console.error('\nSee docs/frontend-standards.md.');
	process.exit(1);
}
if (stale.length) {
	console.error(
		`UNTESTED_ROUTES in scripts/check-tests.mjs lists ${stale.length} route file(s) it must drop:\n  ` +
			stale.join('\n  ')
	);
	process.exit(1);
}
console.log(
	`tests ok: every component, module and route has a test beside it, but the ${UNTESTED_ROUTES.length} route file(s) still listed untested`
);
