// How a run names the configuration it was started on, everywhere it is
// shown (the header, the runs list, the flow view's hint): its name as it
// was, and whether the start changed it or copied it from another run.
import type { RunConfiguration } from '$lib/domain';
import { t } from '$lib/i18n/index.svelte';

export function configurationLabel(c: RunConfiguration | undefined): string {
	if (!c) return '';
	const marks = [
		c.customized ? t('run.config.customized') : '',
		c.rerun ? t('run.config.rerun') : ''
	].filter(Boolean);
	return [c.name, ...marks].join(' · ');
}
