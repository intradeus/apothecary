import { render, screen } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';
import { bindable } from '$test/fixtures/app.svelte';
import type { CacheFolderConfig } from '$lib/domain';
import WorkspaceCachesField from './WorkspaceCachesField.svelte';

const row = (name: string, path: string, maxSize = ''): CacheFolderConfig => ({
	name,
	path,
	maxSize
});

describe('WorkspaceCachesField', () => {
	it('explains the rows and offers the presets, with no table while empty', () => {
		render(WorkspaceCachesField, bindable({ rows: [] as CacheFolderConfig[] }));
		expect(
			screen.getByText('pnpm-store:~/.local/share/pnpm/store', { selector: 'code' })
		).toBeInTheDocument();
		expect(screen.getByRole('group', { name: 'Add a common one:' })).toBeInTheDocument();
		expect(screen.getByRole('button', { name: /pnpm/ })).toBeEnabled();
		expect(screen.queryByRole('table')).not.toBeInTheDocument();
	});

	it('adds a preset’s rows once, and greys it out', async () => {
		const props = bindable({ rows: [] as CacheFolderConfig[] });
		render(WorkspaceCachesField, props);
		const go = screen.getByRole('button', { name: /Go/ });
		expect(go).toHaveAttribute('title', 'go-mod:~/go/pkg/mod, go-build:~/.cache/go-build');
		await userEvent.click(go);
		expect(props.rows).toEqual([
			row('go-mod', '~/go/pkg/mod'),
			row('go-build', '~/.cache/go-build')
		]);
		expect(go).toBeDisabled();
		expect(screen.getByText(/a cache must leave a quarter of it free/)).toBeInTheDocument();
	});

	it('adds, edits and removes rows through the binding', async () => {
		const props = bindable({ rows: [row('npm', '~/.npm')] });
		render(WorkspaceCachesField, props);
		expect(screen.getByRole('textbox', { name: 'Path of npm' })).toHaveValue('~/.npm');
		await userEvent.click(screen.getByRole('button', { name: /Add a folder/ }));
		await userEvent.type(screen.getAllByRole('textbox', { name: 'Cache name' })[1], 'turbo');
		await userEvent.type(screen.getByRole('textbox', { name: 'Path of turbo' }), '.turbo');
		await userEvent.type(screen.getByRole('textbox', { name: 'Maximum size of turbo' }), '1GiB');
		expect(props.rows).toEqual([row('npm', '~/.npm'), row('turbo', '.turbo', '1GiB')]);
		await userEvent.click(screen.getByRole('button', { name: 'Remove npm' }));
		expect(props.rows).toEqual([row('turbo', '.turbo', '1GiB')]);
	});

	it('says beside a row what the engine would refuse', () => {
		render(
			WorkspaceCachesField,
			bindable({
				rows: [
					row('Bad', '~/.npm'),
					row('a', '~/.a'),
					row('a', '~/.b'),
					row('b', '~'),
					row('c', '~/.c', 'lots'),
					row('', '')
				]
			})
		);
		expect(screen.getByText(/A name is lowercase letters/)).toBeInTheDocument();
		expect(screen.getByText(/Named twice/)).toBeInTheDocument();
		expect(screen.getByText(/Name a folder: in the home/)).toBeInTheDocument();
		expect(screen.getByText(/Not a size/)).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Remove this folder' })).toBeInTheDocument();
		const invalid = (name: string) =>
			screen.getAllByRole('textbox', { name }).map((i) => i.getAttribute('aria-invalid'));
		expect(invalid('Cache name')).toEqual(['true', 'false', 'true', 'false', 'false', 'false']);
		expect(screen.getByRole('textbox', { name: 'Path of b' })).toHaveAttribute(
			'aria-invalid',
			'true'
		);
		expect(screen.getByRole('textbox', { name: 'Maximum size of c' })).toHaveAttribute(
			'aria-invalid',
			'true'
		);
	});
});
