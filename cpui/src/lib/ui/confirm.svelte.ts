// Promise-based confirm dialog (DESIGN 4.9). Never use native confirm().
//
//   if (!(await confirmDialog({
//     title: 'Stop this run?',
//     body: 'The current turn is cancelled and the run becomes <b>abandoned</b>. …',
//     action: 'Stop run'
//   }))) return;
//
// The body says exactly what happens to the RUN vs the WORKSPACE. It is
// trusted markup written in our own components (bold the object names) —
// never pass user or engine text through it unescaped.
//
// A question with a choice on the side asks through confirmWithCheck: the
// dialog shows a checkbox, and the answer carries where it was left.
//
//   const { ok, checked } = await confirmWithCheck({ …, check: {
//     label: 'Also archive the run', checked: true, body: '…destroyed…' } });

export interface ConfirmCheck {
	label: string;
	/** Where the box starts. */
	checked: boolean;
	/** Trusted HTML: the body while the box is checked, when it says otherwise. */
	body?: string;
}

export interface ConfirmOptions {
	title: string;
	/** Trusted HTML (our own copy only). */
	body: string;
	/** The destructive button's label. */
	action: string;
	tone?: 'danger' | 'warn';
	cancel?: string;
	check?: ConfirmCheck;
}

/** The answer to a question with a checkbox: confirmed or not, and the box. */
export interface Confirmed {
	ok: boolean;
	checked: boolean;
}

interface Pending extends ConfirmOptions {
	resolve: (answer: Confirmed) => void;
}

class ConfirmState {
	current = $state<Pending | null>(null);

	ask(o: ConfirmOptions): Promise<Confirmed> {
		this.settle(false);
		return new Promise((resolve) => (this.current = { ...o, resolve }));
	}

	/** checked defaults to where the box started. */
	settle(ok: boolean, checked = this.current?.check?.checked ?? false) {
		this.current?.resolve({ ok, checked });
		this.current = null;
	}
}

export const confirmState = new ConfirmState();
export const confirmDialog = (o: ConfirmOptions) => confirmState.ask(o).then((a) => a.ok);
export const confirmWithCheck = (o: ConfirmOptions & { check: ConfirmCheck }) =>
	confirmState.ask(o);
