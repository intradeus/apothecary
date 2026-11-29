// The attachment picker's plumbing (AttachFiles, AttachModal).
//
// - attachmentIds: what a picker holds, turned into attachment ids on submit.
//   The files from the computer are uploaded, the picked artifacts become
//   attachments sharing their snapshot's bytes; each call only when it has
//   something to send. Ids come back in the order the items were picked.
// - checkFiles: the server's upload policy, mirrored so a pick it would
//   reject is refused inline, with the reason.
// - dropTarget: a drop zone that lights up under a dragged file and never lets
//   the browser open a dropped one.
import type { Action } from 'svelte/action';
import { api } from '$lib/api';
import { fmtBytes } from '$lib/core/format';
import {
	isPickedArtifact,
	type Attachable,
	type PickedArtifact,
	type SnapshotRow,
	type UploadLimits
} from '$lib/domain';
import { t } from '$lib/i18n/index.svelte';

export async function attachmentIds(list: Attachable[]): Promise<string[]> {
	const files: File[] = [];
	// The same artifact may be picked twice (a review's comment and the
	// review itself): the server makes one attachment per distinct snapshot,
	// in the order sent, and every pick of it gets that one.
	const snaps: string[] = [];
	for (const a of list) {
		if (!isPickedArtifact(a)) files.push(a);
		else if (!snaps.includes(a.snapshotId)) snaps.push(a.snapshotId);
	}
	const [up, from] = await Promise.all([
		files.length ? api.files.upload(files) : [],
		snaps.length ? api.files.fromSnapshots(snaps) : []
	]);
	let f = 0;
	return list.map((a) => (isPickedArtifact(a) ? from[snaps.indexOf(a.snapshotId)].id : up[f++].id));
}

/** A library row as the picker holds it. */
export const picked = (r: SnapshotRow): PickedArtifact => ({
	snapshotId: r.id,
	filename: r.filename,
	size: r.size,
	mime: r.mime,
	runId: r.runId,
	stageId: r.stageId,
	attempt: r.attempt,
	name: r.name
});

export interface Refusal {
	name: string;
	size: number;
	why: string;
}

function allowed(l: UploadLimits, mime: string): boolean {
	const m = mime.toLowerCase().split(';')[0].trim();
	if (!m) return true; // unknown here — let the server sniff it
	return l.mimeAllow.some((a) =>
		a.endsWith('/*') ? m.startsWith(a.slice(0, -1)) : m === a.toLowerCase()
	);
}

/** Splits `list` into what the server would take and what it would refuse,
 *  given `held` attachments (files and artifacts alike) already selected.
 *  Unknown limits take everything, leaving it to the server. */
export function checkFiles(
	list: Iterable<File>,
	limits: UploadLimits | null,
	held: number
): { ok: File[]; refused: Refusal[] } {
	const ok: File[] = [];
	const refused: Refusal[] = [];
	for (const f of list) {
		const no = (why: string) => refused.push({ name: f.name, size: f.size, why });
		if (limits && f.size > limits.maxBytes) {
			no(t('attach.overLimit', { size: fmtBytes(limits.maxBytes) }));
		} else if (limits && !allowed(limits, f.type)) {
			no(t('attach.typeNotAllowed', { type: f.type || t('attach.unknownType') }));
		} else if (limits && held + ok.length >= limits.maxFiles) {
			no(t('attach.tooMany', { count: limits.maxFiles }));
		} else {
			ok.push(f);
		}
	}
	return { ok, refused };
}

/** What the limits say about the kinds taken, for the drop zone's hint. */
export function kindsHint(limits: UploadLimits): string {
	const k = new Set<string>();
	for (const m of limits.mimeAllow) {
		if (m.startsWith('image/')) k.add(t('attach.kind.images'));
		else if (m.includes('pdf')) k.add('pdf');
		else if (m.includes('markdown')) k.add('md');
		else if (m.startsWith('text/')) k.add(t('attach.kind.text'));
	}
	return [...k].join(', ');
}

export interface DropOptions {
	/** The files dropped (none for a drop that brought none). */
	ondrop: (files: File[]) => void;
	/** Whether a drag is over the zone, for its highlight. */
	onover: (over: boolean) => void;
	/** No highlight, and the drop is still cancelled but not taken. */
	disabled?: boolean;
}

/** A drop zone on any element. Entering a child fires its dragenter before
 *  the parent's dragleave, so a depth count keeps the highlight steady over
 *  the zone's children. Dragover and drop are always cancelled: a file
 *  dropped here never opens in the browser. */
export const dropTarget: Action<HTMLElement, DropOptions> = (node, initial) => {
	let opts = initial;
	let depth = 0;
	const set = (d: number) => {
		depth = Math.max(0, d);
		opts.onover(depth > 0 && !opts.disabled);
	};
	const enter = (e: DragEvent) => {
		e.preventDefault();
		set(depth + 1);
	};
	const over = (e: DragEvent) => {
		e.preventDefault();
		if (e.dataTransfer) e.dataTransfer.dropEffect = opts.disabled ? 'none' : 'copy';
		if (!depth) set(1); // a drag that began inside, or an enter not seen
	};
	const leave = () => set(depth - 1);
	const drop = (e: DragEvent) => {
		e.preventDefault();
		set(0);
		if (!opts.disabled) opts.ondrop(Array.from(e.dataTransfer?.files ?? []));
	};
	node.addEventListener('dragenter', enter);
	node.addEventListener('dragover', over);
	node.addEventListener('dragleave', leave);
	node.addEventListener('drop', drop);
	return {
		update(next) {
			opts = next;
		},
		destroy() {
			node.removeEventListener('dragenter', enter);
			node.removeEventListener('dragover', over);
			node.removeEventListener('dragleave', leave);
			node.removeEventListener('drop', drop);
		}
	};
};
