// Stacks in a restic plan (Phase 18 part 3; design canvas/nas-recovery/
// AppsPlan). note() has the same sentences as Note in internal/appdata.
import { size } from './format.js';

/** Whether the plan takes a part: as chosen, else as a new plan would. */
export const picked = (choice, part) => choice.folders.includes(part.id) || (!choice.left_out.includes(part.id) && part.in);

/** The choice with a part ticked or not. */
export function pick(choice, part, on) {
	const not = (l) => l.filter((id) => id !== part.id);
	return { ...choice, folders: on ? [...not(choice.folders), part.id] : not(choice.folders), left_out: on ? not(choice.left_out) : [...not(choice.left_out), part.id] };
}

const sized = (n, partial) => (partial ? 'over ' : '') + size(n);

/** What is said beside a part: "compose folder · 2.4 GiB". */
export const about = (part) => [part.why, part.bytes == null ? '' : sized(part.bytes, part.partial)].filter(Boolean).join(' · ');

/** The size of what the plan takes of a stack ("" when nothing is known). */
export function total(parts) {
	const known = parts.filter((p) => p.bytes != null);
	if (!known.length) return '';
	const sum = known.reduce((a, p) => a + p.bytes, 0);
	return sized(sum, known.length < parts.length || known.some((p) => p.partial));
}

/** What the backup means for the stack: { text, warn }. */
export function note(stack, parts, stop) {
	const live = parts.filter((p) => p.live);
	if (!live.length) {
		if (stop) return { text: 'It’s down while the snapshot is taken, usually seconds to a minute, and then starts again. The backup itself runs with the stack up.', warn: false };
		if (stack.database) return { text: 'It keeps running. The backup reads a snapshot taken at one moment, so its database is caught as after a power cut, which the usual ones are built to recover from.', warn: false };
		return { text: 'It keeps running. The backup reads a snapshot.', warn: false };
	}
	const what = live.map((p) => p.id).join(', '), why = [...new Set(live.map((p) => p.live))].join('; ');
	if (stop) return { text: `It’s down until its files are backed up, because ${what} can’t be in a snapshot (${why}). Then it starts again, also if the backup fails.`, warn: true };
	const t = `It keeps running. ${what} can’t be in a snapshot (${why}), so it’s read while it changes`;
	return stack.database ? { text: t + ': its database may not be usable from this copy.', warn: true } : { text: t + '.', warn: false };
}

/** A plan's folders and stacks, on one line. */
export const sources = (plan) => [...plan.sources, ...(plan.stacks ?? []).map((s) => `stack ${s.name}`)].join(', ');
