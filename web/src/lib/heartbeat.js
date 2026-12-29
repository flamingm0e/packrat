// Notifications › Heartbeat (Phase 23, part 3): what its row and panel say.

export const ANSWERED = (b) => `answered ${b.status} in ${b.ms} ms`;

/** How it does: 'off', 'new' (no call yet), 'ok', 'failing' or 'stalled'. */
export function beatState(h) {
	if (!h?.on) return 'off';
	if (h.stalled) return 'stalled';
	if (!h.last) return 'new';
	return h.last.ok ? 'ok' : 'failing';
}

/** The list's row: its second line and its state. hm writes a time as 14:30. */
export function beatRow(h, hm) {
	switch (beatState(h)) {
		case 'off': return { line: 'Off', st: ['Off', 'idle'] };
		case 'new': return { line: 'First call within a minute', st: ['On', 'ok'] };
		case 'ok': return { line: `Last call ${hm(h.last.at)} · answered`, st: ['On', 'ok'] };
		case 'failing': return { line: `No answer since ${hm(h.failing ?? h.last.at)}`, st: ['No answer', 'warn'] };
		default: return { line: 'No calls: the alert check doesn’t finish', st: ['No calls', 'warn'] };
	}
}
