// Spinning idle disks down (Phase 22): the words, the same on the pool's
// card and the disk's page.

const LONG = { 0: 'Never', 60: 'After 1 hour', 120: 'After 2 hours' };

/** A time as a choice: "Never", "After 20 min", "After 1 hour". */
export const choice = (min) => LONG[min] ?? `After ${min} min`;

/** A time as a setting: "After 20 min idle". */
export const setting = (min) => (min ? `${choice(min)} idle` : 'Never');

/** A time as a length: "20 minutes", "1 hour". */
export const LENGTHS = (min) => (min % 60 ? `${min} minutes` : min === 60 ? '1 hour' : `${min / 60} hours`);

/** Why a pool made of these disks can't be spun down ('': it can, or it isn't known yet). */
export function whyNot(view, names) {
	if (!view || !names.length) return '';
	if (view.other) return `${view.other.name} already spins disks down here. Turn it off first: ${view.other.fix}`;
	const ds = view.disks.filter((d) => names.includes(d.name));
	if (!ds.length || ds.some((d) => d.can)) return '';
	return `Not available: ${ds[0].name} can’t be spun down: ${ds[0].reason}.`;
}

/** "woken 11 times in the last 24 hours". */
export const woken = (n) => `${n === 1 ? 'once' : `${n} times`} in the last 24 hours`;

/** The --after value pkr takes. */
export const flag = (min) => (min ? (min % 60 ? `${min}m` : `${min / 60}h`) : 'never');

/** "14:22" today, "Dec 27, 14:22" before. */
export function clock(t, now = new Date()) {
	const d = new Date(t);
	const hm = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
	return d.toDateString() === now.toDateString() ? hm : `${d.toLocaleDateString([], { month: 'short', day: 'numeric' })}, ${hm}`;
}

/** "just now", "24 min ago", "3 h ago", "2 days ago". */
export function since(t, now = Date.now()) {
	const m = Math.floor((now - new Date(t)) / 60000);
	if (m < 1) return 'just now';
	if (m < 60) return `${m} min ago`;
	if (m < 48 * 60) return `${Math.floor(m / 60)} h ago`;
	return `${Math.floor(m / 1440)} days ago`;
}

/** A pool's row: "After 20 min idle · 5 of 6 asleep". */
export function poolLine(p) {
	if (!p.can) return `Not available: ${p.reason}.`;
	const out = [setting(p.after_minutes)];
	if (p.after_minutes || p.asleep) out.push(`${p.asleep} of ${p.disks.length} asleep`);
	if (p.wakes) out.push(`woken ${woken(p.wakes)}`);
	if (p.cannot?.length) out.push(`${p.cannot.join(', ')} can't be spun down`);
	return out.join(' · ');
}

/** The names of the disks asleep now. */
export const asleepNames = (view) => (view?.disks ?? []).filter((d) => d.power === 'asleep').map((d) => d.name);

/** The button on a disk's page. */
export const nowLabel = (d) => (d.together?.length > 1 ? `Spin down ${d.pool} (${d.together.length} disks)` : 'Spin down now');

/** What to know before choosing a time. syncAt: when the pool syncs daily. */
export function expect(p, syncAt = '') {
	const first = `The first access after a sleep waits while the disk${p.together ? 's start' : ' starts'}, often 10 seconds or more.`;
	if (p.together)
		return [
			'Good for a pool that’s used now and then, such as a backup pool.',
			'A pool with containers, databases or logs on it is written all day and rarely sleeps. The restarts would only wear its disks.',
			first
		];
	return [first, 'Opening a folder can wake every data disk, because each may hold part of it.', syncAt ? `The sync at ${syncAt} wakes them all.` : 'Every sync wakes them all.'];
}
