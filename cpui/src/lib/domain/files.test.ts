import { describe, expect, it } from 'vitest';
import { isPickedArtifact, type PickedArtifact } from './files';

const pick: PickedArtifact = {
	snapshotId: 's1',
	filename: 'plan.md',
	size: 3,
	mime: 'text/markdown',
	runId: 'r1',
	stageId: 'plan',
	attempt: 1,
	name: 'plan'
};

describe('isPickedArtifact', () => {
	it('tells a picked artifact from a file', () => {
		expect(isPickedArtifact(pick)).toBe(true);
		expect(isPickedArtifact(new File(['x'], 'a.txt'))).toBe(false);
	});
});
