// The picker's artifacts tab, for a consumer's tests (with ArtifactsBrowser
// mocked by ArtifactsBrowserStub).
import { screen, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { expect } from 'vitest';

/** Opens the picker's dialog from its drop zone (`zone`: the zone's
 *  accessible name), checks the artifacts tab starts scoped to `scope` (the
 *  workshop; '' for none), picks the stub's row (`aSnapshotRow()`) and
 *  attaches it. */
export async function pickArtifact(zone: string | RegExp, scope = '') {
	await userEvent.click(screen.getByRole('button', { name: zone }));
	const dialog = await screen.findByRole('dialog', { name: 'Attach files' });
	await userEvent.click(within(dialog).getByRole('tab', { name: /from artifacts/i }));
	const browser = within(dialog).getByRole('region', { name: 'artifacts browser' });
	expect(browser).toHaveAttribute('data-scope', scope);
	await userEvent.click(within(browser).getByRole('button', { name: 'pick plan.md' }));
	await userEvent.click(within(dialog).getByRole('button', { name: 'Attach 1' }));
}
