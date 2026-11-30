// Archiving many runs at once (the Runs list's "Archive all"): each through
// the one-run archive, a few at a time — not all at once, which would start
// every workspace's destroy together, and not one by one, which would keep the
// person waiting on each sysbox pod in turn. A run that fails is counted; it
// never stops the others.

import { errorMessage } from '$lib/core/errors';

export interface ArchiveAllResult {
	archived: string[];
	failed: { id: string; error: string }[];
}

/** Archives every run of `ids` through `archive`, at most `limit` at a time. */
export async function archiveAll(
	ids: readonly string[],
	archive: (id: string) => Promise<unknown>,
	limit = 4
): Promise<ArchiveAllResult> {
	const out: ArchiveAllResult = { archived: [], failed: [] };
	let next = 0;
	const worker = async () => {
		while (next < ids.length) {
			const id = ids[next++];
			try {
				await archive(id);
				out.archived.push(id);
			} catch (e) {
				out.failed.push({ id, error: errorMessage(e) });
			}
		}
	};
	await Promise.all(Array.from({ length: Math.min(limit, ids.length) }, worker));
	return out;
}
