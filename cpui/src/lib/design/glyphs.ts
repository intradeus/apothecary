// The interface's icons as SVG (DESIGN 2.6): one 24×24 grid, one 2px stroke,
// so every icon in a row is the same size and weight — a Unicode glyph drawn
// by whatever font has it was not. Drawn by Glyph ($lib/ui/Glyph.svelte),
// which takes its colour from the text around it.
//
// The drawings are Lucide's (lucide-static 1.79.0), copied in rather than
// depended on, the ones the interface uses only:
//
// ISC License
//
// Copyright (c) 2026 Lucide Icons and Contributors
//
// Permission to use, copy, modify, and/or distribute this software for any
// purpose with or without fee is hereby granted, provided that the above
// copyright notice and this permission notice appear in all copies.
//
// THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
// WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
// MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
// ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
// WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN
// ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF
// OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.

/** One shape of an icon: its SVG element and that element's attributes. */
export type GlyphShape = readonly [tag: string, attrs: Readonly<Record<string, string>>];

/** Each icon's shapes, inside a 24×24 stroked SVG (the Lucide name above it). */
export const GLYPHS = {
	// layout-dashboard
	desk: [
		['rect', { width: '7', height: '9', x: '3', y: '3', rx: '1' }],
		['rect', { width: '7', height: '5', x: '14', y: '3', rx: '1' }],
		['rect', { width: '7', height: '9', x: '14', y: '12', rx: '1' }],
		['rect', { width: '7', height: '5', x: '3', y: '16', rx: '1' }]
	],
	// inbox
	inbox: [
		['polyline', { points: '22 12 16 12 14 15 10 15 8 12 2 12' }],
		[
			'path',
			{
				d: 'M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z'
			}
		]
	],
	// bell
	notices: [
		['path', { d: 'M10.268 21a2 2 0 0 0 3.464 0' }],
		[
			'path',
			{
				d: 'M3.262 15.326A1 1 0 0 0 4 17h16a1 1 0 0 0 .74-1.673C19.41 13.956 18 12.499 18 8A6 6 0 0 0 6 8c0 4.499-1.411 5.956-2.738 7.326'
			}
		]
	],
	// circle-play
	runs: [
		[
			'path',
			{
				d: 'M9 9.003a1 1 0 0 1 1.517-.859l4.997 2.997a1 1 0 0 1 0 1.718l-4.997 2.997A1 1 0 0 1 9 14.996z'
			}
		],
		['circle', { cx: '12', cy: '12', r: '10' }]
	],
	// radar
	warRoom: [
		['path', { d: 'M19.07 4.93A10 10 0 0 0 6.99 3.34' }],
		['path', { d: 'M4 6h.01' }],
		['path', { d: 'M2.29 9.62A10 10 0 1 0 21.31 8.35' }],
		['path', { d: 'M16.24 7.76A6 6 0 1 0 8.23 16.67' }],
		['path', { d: 'M12 18h.01' }],
		['path', { d: 'M17.99 11.66A6 6 0 0 1 15.77 16.67' }],
		['circle', { cx: '12', cy: '12', r: '2' }],
		['path', { d: 'm13.41 10.59 5.66-5.66' }]
	],
	// package
	artifacts: [
		[
			'path',
			{
				d: 'M11 21.73a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73z'
			}
		],
		['path', { d: 'M12 22V12' }],
		['polyline', { points: '3.29 7 12 12 20.71 7' }],
		['path', { d: 'm7.5 4.27 9 5.15' }]
	],
	// ticket
	tickets: [
		[
			'path',
			{
				d: 'M2 9a3 3 0 0 1 0 6v2a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-2a3 3 0 0 1 0-6V7a2 2 0 0 0-2-2H4a2 2 0 0 0-2 2Z'
			}
		],
		['path', { d: 'M13 5v2' }],
		['path', { d: 'M13 17v2' }],
		['path', { d: 'M13 11v2' }]
	],
	// git-pull-request
	mergeRequests: [
		['circle', { cx: '18', cy: '18', r: '3' }],
		['circle', { cx: '6', cy: '6', r: '3' }],
		['path', { d: 'M13 6h3a2 2 0 0 1 2 2v7' }],
		['line', { x1: '6', x2: '6', y1: '9', y2: '21' }]
	],
	// book-open
	skills: [
		['path', { d: 'M12 5v16' }],
		[
			'path',
			{
				d: 'M20.001 19A2 2 0 0022 17V5a2 2 0 00-1.999-2L16 3.002A5 5 0 0012 5a5 5 0 00-4-2H4a2 2 0 00-2 2v12a2 2 0 001.999 2H8a5 5 0 014 2 5 5 0 014-2z'
			}
		]
	],
	// workflow
	flows: [
		['rect', { width: '8', height: '8', x: '3', y: '3', rx: '2' }],
		['path', { d: 'M7 11v4a2 2 0 0 0 2 2h4' }],
		['rect', { width: '8', height: '8', x: '13', y: '13', rx: '2' }]
	],
	// chart-column
	analytics: [
		['path', { d: 'M3 3v16a2 2 0 0 0 2 2h16' }],
		['path', { d: 'M18 17V9' }],
		['path', { d: 'M13 17V5' }],
		['path', { d: 'M8 17v-3' }]
	],
	// settings
	system: [
		[
			'path',
			{
				d: 'M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915'
			}
		],
		['circle', { cx: '12', cy: '12', r: '3' }]
	],
	// search
	search: [
		['path', { d: 'm21 21-4.34-4.34' }],
		['circle', { cx: '11', cy: '11', r: '8' }]
	],
	// menu
	more: [
		['path', { d: 'M4 5h16' }],
		['path', { d: 'M4 12h16' }],
		['path', { d: 'M4 19h16' }]
	],
	// panel-left-open
	expand: [
		['rect', { width: '18', height: '18', x: '3', y: '3', rx: '2' }],
		['path', { d: 'M9 3v18' }],
		['path', { d: 'm14 9 3 3-3 3' }]
	],
	// panel-left-close
	collapse: [
		['rect', { width: '18', height: '18', x: '3', y: '3', rx: '2' }],
		['path', { d: 'M9 3v18' }],
		['path', { d: 'm16 15-3-3 3-3' }]
	],
	// plus
	add: [
		['path', { d: 'M5 12h14' }],
		['path', { d: 'M12 5v14' }]
	],
	// sparkles
	assistant: [
		[
			'path',
			{
				d: 'M11.017 2.814a1 1 0 0 1 1.966 0l1.051 5.558a2 2 0 0 0 1.594 1.594l5.558 1.051a1 1 0 0 1 0 1.966l-5.558 1.051a2 2 0 0 0-1.594 1.594l-1.051 5.558a1 1 0 0 1-1.966 0l-1.051-5.558a2 2 0 0 0-1.594-1.594l-5.558-1.051a1 1 0 0 1 0-1.966l5.558-1.051a2 2 0 0 0 1.594-1.594z'
			}
		],
		['path', { d: 'M20 2v4' }],
		['path', { d: 'M22 4h-4' }],
		['circle', { cx: '4', cy: '20', r: '2' }]
	],
	// key-round
	providers: [
		[
			'path',
			{
				d: 'M2.586 17.414A2 2 0 0 0 2 18.828V21a1 1 0 0 0 1 1h3a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h1a1 1 0 0 0 1-1v-1a1 1 0 0 1 1-1h.172a2 2 0 0 0 1.414-.586l.814-.814a6.5 6.5 0 1 0-4-4z'
			}
		],
		['circle', { cx: '16.5', cy: '7.5', r: '.5', fill: 'currentColor' }]
	],
	// plug
	integrations: [
		['path', { d: 'M12 22v-5' }],
		['path', { d: 'M15 8V2' }],
		['path', { d: 'M17 8a1 1 0 0 1 1 1v4a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V9a1 1 0 0 1 1-1z' }],
		['path', { d: 'M9 8V2' }]
	],
	// message-square
	channels: [
		[
			'path',
			{
				d: 'M22 17a2 2 0 0 1-2 2H6.828a2 2 0 0 0-1.414.586l-2.202 2.202A.71.71 0 0 1 2 21.286V5a2 2 0 0 1 2-2h16a2 2 0 0 1 2 2z'
			}
		]
	],
	// circle-user-round
	account: [
		['path', { d: 'M17.925 20.056a6 6 0 0 0-11.851.001' }],
		['circle', { cx: '12', cy: '11', r: '4' }],
		['circle', { cx: '12', cy: '12', r: '10' }]
	],
	// users
	users: [
		['path', { d: 'M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2' }],
		['path', { d: 'M16 3.128a4 4 0 0 1 0 7.744' }],
		['path', { d: 'M22 21v-2a4 4 0 0 0-3-3.87' }],
		['circle', { cx: '9', cy: '7', r: '4' }]
	],
	// activity
	observability: [
		[
			'path',
			{
				d: 'M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2'
			}
		]
	],
	// server
	provisioner: [
		['rect', { width: '20', height: '8', x: '2', y: '2', rx: '2', ry: '2' }],
		['rect', { width: '20', height: '8', x: '2', y: '14', rx: '2', ry: '2' }],
		['line', { x1: '6', x2: '6.01', y1: '6', y2: '6' }],
		['line', { x1: '6', x2: '6.01', y1: '18', y2: '18' }]
	],
	// copy
	copy: [
		['rect', { width: '14', height: '14', x: '8', y: '8', rx: '2', ry: '2' }],
		['path', { d: 'M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2' }]
	],
	// arrow-up-to-line
	top: [
		['path', { d: 'M5 3h14' }],
		['path', { d: 'm18 13-6-6-6 6' }],
		['path', { d: 'M12 7v14' }]
	],
	// arrow-down-to-line
	bottom: [
		['path', { d: 'M12 17V3' }],
		['path', { d: 'm6 11 6 6 6-6' }],
		['path', { d: 'M19 21H5' }]
	],
	// rotate-cw
	retry: [
		['path', { d: 'M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8' }],
		['path', { d: 'M21 3v5h-5' }]
	],
	// git-branch
	branch: [
		['path', { d: 'M15 6a9 9 0 0 0-9 9V3' }],
		['circle', { cx: '18', cy: '6', r: '3' }],
		['circle', { cx: '6', cy: '18', r: '3' }]
	],
	// log-out
	signOut: [
		['path', { d: 'm16 17 5-5-5-5' }],
		['path', { d: 'M21 12H9' }],
		['path', { d: 'M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4' }]
	]
} as const satisfies Record<string, readonly GlyphShape[]>;

export type GlyphName = keyof typeof GLYPHS;
