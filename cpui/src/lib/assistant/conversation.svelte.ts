// One conversation with the person's assistant (docs/plans/assistant-plan.md):
// its status, its session, its messages (an answer once it is in: never
// its steps or tool calls), the requests it asks the person to confirm, and the person's side — ask,
// stop, confirm or decline, pick a model, refetch the repositories. The
// global drawer and a page's fill modal each hold one; it lives outside
// what shows it, so closing the drawer loses neither the stream nor the
// session.

import { api } from '$lib/api';
import { errorMessage } from '$lib/core/errors';
import type {
	AssistantFrame,
	AssistantKind,
	AssistantMessage,
	AssistantSession,
	AssistantStatus
} from '$lib/domain';

/** What a conversation needs of a page to fill it: a page's guard is one. */
export interface FillHook {
	/** A question of this page's is being answered: a fill is its. */
	readonly asking: boolean;
	ask(): void;
	/** The answer ended: a fill now is not this page's. */
	answered(): void;
	/** A fill arrived for the page. false: not this page's fill. */
	offer(fill: unknown): boolean;
}

/** How often typing may start the pod again: once a minute is plenty, the
 *  pod stays up for ten idle ones. */
export const WARM_EVERY_MS = 60_000;

/** When typing last asked for the pod, by the workshop it fetches ('' for
 *  none): one clock per workshop for every conversation, the drawer's and
 *  the modal's, so moving to another workshop's pages warms its
 *  repositories at once. */
const warmedAt = new Map<string, number>();

/** The person is typing a question: start their pod ahead of it, and fetch
 *  the repositories of workshop ('' for none), at most once a minute per
 *  workshop, never while the assistant is off. */
export function typing(text: string, status: AssistantStatus | null, workshop = ''): void {
	if (!text.trim() || !status?.enabled) return;
	const now = Date.now();
	if (now - (warmedAt.get(workshop) ?? -Infinity) < WARM_EVERY_MS) return;
	warmedAt.set(workshop, now);
	api.assistant.warm(workshop || undefined).catch(() => {
		// A warm is a head start, never needed: the question starts the pod.
	});
}

export class Conversation {
	readonly kind: AssistantKind;
	readonly subject: string;
	/** The workshop it reads ('' for none). */
	workshop = $state('');

	status = $state<AssistantStatus | null>(null);
	session = $state<AssistantSession | null>(null);
	messages = $state<AssistantMessage[]>([]);
	busy = $state(false);
	/** The engine's line on what it is doing (starting the pod…): the
	 *  answer itself is shown once it is in, never its steps. */
	note = $state('');
	error = $state('');
	loadError = $state('');
	fetching = $state(false);
	/** The message whose request is being decided. */
	deciding = $state<number | null>(null);
	/** A session is being opened (the first, a fresh one, another
	 *  workshop's). */
	#opening = $state(false);
	/** The session held is being read again after a gap. */
	#rereading = $state(false);
	/** A session is being opened or read again: nothing is asked or
	 *  decided until the one shown is what the record says. */
	get switching(): boolean {
		return this.#opening || this.#rereading;
	}

	#pageState: () => unknown;
	#fill: FillHook | undefined;
	#stop: (() => void) | null = null;
	/** Settles once the stream follows (or is let go): a session is opened
	 *  only after, so no frame falls between the record and the stream.
	 *  null: not following, nothing to wait for. */
	#following: Promise<void> | null = null;
	#followed: (() => void) | null = null;
	/** Bumped by every load: an older one's answer is dropped. */
	#loads = 0;
	/** Bumped by every reread and load: an older reread's answer is dropped. */
	#rereads = 0;
	/** The frames that came while a session was opened or read again:
	 *  played over the record once it is in (those of the session it is),
	 *  so a record read before them never undoes them. */
	#held: AssistantFrame[] = [];
	/** Frames were lost while a session was opened: the record it read
	 *  may be older than them, so it is read again once in. */
	#lost = false;
	/** The session's calls on their way (a question, a decision, a model):
	 *  a reread waits them out, so the record it reads already holds them. */
	#inFlight = new Set<Promise<unknown>>();
	/** The last message held when the page's question was asked: an answer
	 *  to it comes after. Moved past a fill recovered from the record. */
	#after = 0;
	/** The last fill offered for the page's question, as JSON. */
	#offered: string | null = null;

	constructor(opts: {
		kind: AssistantKind;
		subject: string;
		workshop?: string;
		/** The page as it stands, sent with each question. */
		pageState?: () => unknown;
		/** The page a fill goes to; none for a conversation that fills nothing. */
		fill?: FillHook;
	}) {
		this.kind = opts.kind;
		this.subject = opts.subject;
		this.workshop = opts.workshop ?? '';
		this.#pageState = opts.pageState ?? (() => undefined);
		this.#fill = opts.fill;
	}

	/** The page's presets and whether it reads repositories. */
	get page() {
		return this.status?.pages[this.kind];
	}

	/** The status, then the session (a new one when fresh), opened once the
	 *  stream follows. Until it is in, the conversation is switching: the
	 *  session shown so far takes no question, so none goes to a session
	 *  about to be replaced, and the frames that come are held, then played
	 *  over the record. */
	async load(opts: { fresh?: boolean } = {}): Promise<void> {
		const n = ++this.#loads;
		// A reread of the session shown so far is not this load's; what it
		// held is played over what this one opens.
		this.#rereads++;
		this.#rereading = false;
		this.#lost = false;
		this.loadError = '';
		this.error = '';
		this.#opening = true;
		try {
			const status = await api.assistant.status(this.workshop || undefined);
			if (n !== this.#loads) return;
			this.status = status;
			if (!status.enabled) return;
			await this.#following;
			if (n !== this.#loads) return;
			const open = await api.assistant.open(this.kind, this.subject, this.workshop || undefined, {
				fresh: opts.fresh
			});
			if (n !== this.#loads) return;
			this.session = open.session;
			this.messages = open.messages;
			this.busy = open.busy;
			this.#idle();
		} catch (e) {
			if (n === this.#loads) this.loadError = errorMessage(e);
		} finally {
			if (n === this.#loads) this.#opened();
		}
	}

	/** Another workshop (the person moved on): its own conversation. */
	async retarget(workshop: string): Promise<void> {
		if (workshop === this.workshop) return;
		this.workshop = workshop;
		this.#reset();
		await this.load();
	}

	/** Follow the person's stream; stop with disconnect. */
	connect(): void {
		if (this.#stop) return;
		const { promise, resolve } = Promise.withResolvers<void>();
		this.#following = promise;
		this.#followed = resolve;
		this.#stop = api.assistant.stream(
			(f) => this.onFrame(f),
			() => resolve()
		);
	}

	disconnect(): void {
		this.#stop?.();
		this.#stop = null;
		// A load waiting for the stream opens without it.
		this.#followed?.();
		this.#following = null;
		this.#followed = null;
	}

	onFrame(f: AssistantFrame): void {
		if (f.kind === 'gap') {
			// Frames were lost (or the engine restarted): the record says
			// where the session is.
			void this.reopen();
			return;
		}
		if (f.kind === 'repos') {
			if (f.workshop !== this.workshop || !this.status) return;
			// A fetch starts with "fetching" and ends with the repositories
			// or the error that kept them as they were.
			this.fetching = f.text === 'fetching';
			if (f.repos) this.status = { ...this.status, repos: f.repos };
			if (f.error) this.error = f.error;
			return;
		}
		// Which session they are for is known once it is in.
		if (this.switching) {
			this.#held.push(f);
			return;
		}
		if (!this.session || f.sessionId !== this.session.id) return;
		switch (f.kind) {
			case 'message':
				if (!this.messages.some((m) => m.seq === f.message.seq))
					this.messages = [...this.messages, f.message];
				if (f.message.role === 'assistant') {
					// An answer came: the pod started, its last failure is over.
					if (!f.message.error) this.dismissPodError();
					// Its fill's frame may be the one a gap lost.
					this.#recover();
				}
				break;
			case 'request':
				// One proposed mid-answer (no seq yet) comes with the answer.
				if (f.message.seq > 0) this.#replace(f.message);
				break;
			case 'state':
				this.busy = f.busy;
				if (!f.busy) {
					this.note = '';
					this.#fill?.answered();
				}
				break;
			case 'status':
				this.note = f.text;
				break;
			case 'fill':
				// Only an answer to this page's question fills it: not one
				// replayed, nor one asked from another tab.
				if (this.#fill?.asking) {
					this.#offered = JSON.stringify(f.fill);
					this.#fill.offer(f.fill);
				}
				break;
		}
	}

	/** The session held, read again: never another about its subject (a
	 *  fresh one, or one another tab opened since). Until it is in, nothing
	 *  is asked or decided and the session's frames are held, then played
	 *  over it: a record read before them never replaces what they said. */
	async reopen(): Promise<void> {
		if (this.#opening) {
			// The session being opened is read again once it is in.
			this.#lost = true;
			return;
		}
		const s = this.session;
		if (!s) return;
		const n = ++this.#rereads;
		// What came before this gap is in the record read after it; what an
		// earlier gap's reread held may have lost its sequel.
		this.#held = [];
		this.#rereading = true;
		try {
			while (this.#inFlight.size) await Promise.allSettled(this.#inFlight);
			if (n !== this.#rereads) return;
			const open = await api.assistant.session(s.id);
			// A later gap's reread, or another session: this answer is not its.
			if (n !== this.#rereads) return;
			this.session = open.session;
			this.messages = open.messages;
			this.busy = open.busy;
			this.#recover();
			this.#idle();
		} catch (e) {
			if (n !== this.#rereads) return;
			this.error = errorMessage(e);
		}
		this.#release();
	}

	/** Ask, with the page as it stands. false: nothing was asked. */
	async ask(text: string): Promise<boolean> {
		const q = text.trim();
		if (!q || !this.session || this.busy || this.switching) return false;
		const id = this.session.id;
		this.error = '';
		this.#after = this.messages.reduce((n, m) => Math.max(n, m.seq), 0);
		this.#offered = null;
		this.#fill?.ask();
		this.busy = true;
		try {
			const m = await this.#track(api.assistant.send(id, q, this.#pageState()));
			if (this.session?.id === id && !this.messages.some((x) => x.seq === m.seq))
				this.messages = [...this.messages, m];
			return true;
		} catch (e) {
			if (this.session?.id !== id) return false;
			this.busy = false;
			this.#fill?.answered();
			this.error = errorMessage(e);
			return false;
		}
	}

	/** The pod's last failed start, put away: a warning, never a reason the
	 *  assistant is off (the next question starts the pod again). */
	dismissPodError(): void {
		if (this.status?.pod.error)
			this.status = { ...this.status, pod: { ...this.status.pod, error: undefined } };
	}

	/** The person is typing: see typing. A page that reads repositories
	 *  warms its workshop's. */
	typing(text: string): void {
		typing(text, this.status, this.page?.repos ? this.workshop : '');
	}

	async cancel(): Promise<void> {
		if (!this.session) return;
		try {
			await api.assistant.cancel(this.session.id);
		} catch (e) {
			this.error = errorMessage(e);
		}
	}

	/** The person's answer to a request: confirmed, its acts run as them. */
	async decide(m: AssistantMessage, confirm: boolean): Promise<void> {
		if (!this.session || this.deciding !== null || this.switching) return;
		const id = this.session.id;
		this.deciding = m.seq;
		this.error = '';
		try {
			const out = await this.#track(
				confirm ? api.assistant.confirm(id, m.seq) : api.assistant.decline(id, m.seq)
			);
			if (this.session?.id === id) this.#replace(out);
		} catch (e) {
			if (this.session?.id === id) this.error = errorMessage(e);
		} finally {
			this.deciding = null;
		}
	}

	async pickModel(model: string): Promise<void> {
		if (!this.session || this.switching) return;
		const id = this.session.id;
		try {
			const s = await this.#track(api.assistant.setModel(id, model));
			if (this.session?.id === id) this.session = s;
		} catch (e) {
			if (this.session?.id === id) this.error = errorMessage(e);
		}
	}

	/** Fetch the workshop's repositories into the pod now. What comes back
	 *  after the person moved to another workshop is not that one's. */
	async refresh(): Promise<void> {
		const workshop = this.workshop;
		if (!workshop || !this.status) return;
		this.fetching = true;
		this.error = '';
		try {
			const repos = await api.assistant.refresh(workshop);
			if (workshop === this.workshop && this.status) this.status = { ...this.status, repos };
		} catch (e) {
			if (workshop === this.workshop) this.error = errorMessage(e);
		} finally {
			if (workshop === this.workshop) this.fetching = false;
		}
	}

	/** The engine sends a fill's frame before it records the answer holding
	 *  it, so a gap can lose the frame of an answer the record (or the
	 *  answer's own message frame, played after a reread) already has: the
	 *  page's question still waiting takes the answer's fill from the
	 *  messages, once — not when a frame already brought it, nor again. */
	#recover() {
		if (!this.#fill?.asking) return;
		const m = this.messages.findLast(
			(x) => x.role === 'assistant' && x.seq > this.#after && x.fill !== undefined
		);
		if (!m) return;
		this.#after = m.seq;
		const fill = JSON.stringify(m.fill);
		if (fill === this.#offered) return;
		this.#offered = fill;
		this.#fill.offer(m.fill);
	}

	/** Not answering: nothing is being written, no fill is this page's. */
	#idle() {
		if (this.busy) return;
		this.note = '';
		this.#fill?.answered();
	}

	/** The load is over: what was held is played over the session it
	 *  opened, or, when frames were lost meanwhile, that session is read
	 *  again (its reread holds what comes until then). */
	#opened() {
		this.#opening = false;
		const lost = this.#lost;
		this.#lost = false;
		if (lost && this.session) void this.reopen();
		else this.#release();
	}

	/** No longer reading the session again: what it held is played over
	 *  what is shown. */
	#release() {
		const held = this.#held;
		this.#held = [];
		this.#rereading = false;
		for (const f of held) this.onFrame(f);
	}

	/** p, waited out by a reread while it is on its way. */
	#track<T>(p: Promise<T>): Promise<T> {
		this.#inFlight.add(p);
		const done = () => void this.#inFlight.delete(p);
		p.then(done, done);
		return p;
	}

	#reset() {
		this.session = null;
		this.messages = [];
		this.busy = false;
		// A fetch of the workshop left ends there: its frames are not this one's.
		this.fetching = false;
		this.#idle();
	}

	#replace(m: AssistantMessage) {
		this.messages = this.messages.map((x) => (x.seq === m.seq ? m : x));
	}
}
