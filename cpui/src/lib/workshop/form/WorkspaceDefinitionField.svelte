<script lang="ts">
	// The workshop's workspace definition: the repository's devcontainer, or
	// set up here (custom) by a YAML document. The document is edited with
	// completion and lint from its schema, and checked by the engine's own
	// reading as a person types; picking custom with nothing written starts
	// from the commented example. The editor is loaded when custom is picked.
	import { api } from '$lib/api';
	import { CUSTOM_EXAMPLE, CUSTOM_SCHEMA } from '$lib/domain';
	import RadioGroup, { type ChoiceOption } from '$lib/ui/RadioGroup.svelte';
	import ErrorCard from '$lib/ui/ErrorCard.svelte';
	import { errorMessage } from '$lib/core/errors';
	import { t, th } from '$lib/i18n/index.svelte';

	let {
		definition = $bindable(),
		custom = $bindable()
	}: {
		/** '' the repository's devcontainer, 'custom' the document. */
		definition: string;
		/** The document, as written; kept when the devcontainer is picked. */
		custom: string;
	} = $props();

	const options: ChoiceOption<string>[] = [
		{
			value: '',
			label: t('form.project.defDevcontainer'),
			detail: t('form.project.defDevcontainerDetail')
		},
		{
			value: 'custom',
			label: t('form.project.defCustom'),
			detail: t('form.project.defCustomDetail')
		}
	];

	function picked(v: string) {
		if (v === 'custom' && !custom.trim()) custom = CUSTOM_EXAMPLE;
	}
</script>

<h3>{t('form.project.definition')}</h3>
<RadioGroup
	bind:value={definition}
	{options}
	label={t('form.project.definition')}
	onchange={picked}
/>
<div class="help">{t('form.project.definitionHelp')}</div>
{#if definition === 'custom'}
	<div class="doc">
		<!-- Loaded when picked: a devcontainer workshop never pays for the editor. -->
		{#await import('$lib/flow/YamlEditor.svelte') then { default: YamlEditor }}
			<YamlEditor
				bind:value={custom}
				schema={CUSTOM_SCHEMA}
				check={api.system.checkCustomWorkspace}
				label={t('form.project.customLabel')}
			/>
		{:catch e}
			<ErrorCard cause={t('form.project.customEditorFailed')} detail={errorMessage(e)} />
		{/await}
	</div>
	<div class="help">{@html th('form.project.customHelp')}</div>
{/if}

<style>
	.doc {
		height: 360px;
		margin-top: 10px;
		border: 1px solid var(--line-strong);
		border-radius: var(--r-row);
		overflow: hidden;
	}
</style>
