// Formatting helpers shared by all pages.

/** Bytes in IEC units (TiB, GiB), like pkr. */
export function bytes(n) {
	if (!n || n <= 0) return '–';
	const u = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
	let i = 0;
	while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
	return `${n >= 100 || i === 0 ? n.toFixed(0) : n.toFixed(1)} ${u[i]}`;
}

/** bytes() for amounts that can be nothing: 0 B. */
export function size(n) { return n > 0 ? bytes(n) : '0 B'; }

/** Bits per second as Mb/s (or Gb/s above 1000 Mb/s). */
export function rate(bps) {
	const mb = (bps ?? 0) / 1e6;
	if (mb >= 1000) return `${(mb / 1000).toFixed(2)} Gb/s`;
	return `${mb >= 10 ? mb.toFixed(0) : mb.toFixed(1)} Mb/s`;
}

/** Just the number part of rate() in Mb/s, for compact tiles. */
export function mbps(bps) {
	const mb = (bps ?? 0) / 1e6;
	return mb >= 10 ? mb.toFixed(0) : mb.toFixed(1);
}

export function pct(used, size) {
	return size > 0 ? Math.round((used / size) * 100) : 0;
}

export function uptime(secs) {
	const d = Math.floor(secs / 86400), h = Math.floor((secs % 86400) / 3600), m = Math.floor((secs % 3600) / 60);
	return d > 0 ? `${d}d ${h}h` : `${h}h ${m}m`;
}

export function years(hours) {
	return hours == null ? '–' : `${(hours / 8766).toFixed(1)} years`;
}

/** Pill class for a pool health word. */
export function healthClass(h) {
	return { healthy: 'ok', degraded: 'warn', warning: 'warn', failed: 'err' }[h] ?? 'idle';
}

/** Short label and class for a disk's SMART state. */
export function smartState(s) {
	if (!s) return { label: 'Unknown', cls: 'idle' };
	// asleep: its health is what it said when it was last awake
	if (s.standby) return { watch: { label: 'Asleep · watch', cls: 'warn' }, failing: { label: 'Asleep · failing', cls: 'err' } }[s.health] ?? { label: 'Asleep', cls: 'idle' };
	if (s.error) return { label: 'Unknown', cls: 'idle' };
	if (!s.available) return { label: 'No SMART', cls: 'idle' };
	return { ok: { label: 'OK', cls: 'ok' }, watch: { label: 'Watch', cls: 'warn' }, failing: { label: 'Failing', cls: 'err' } }[s.health] ?? { label: 'Unknown', cls: 'idle' };
}

export function cap(s) {
	return s ? s[0].toUpperCase() + s.slice(1) : s;
}

export function engineLabel(e) {
	return { zfs: 'ZFS', mdadm: 'mdadm', snapraid: 'SnapRAID + mergerfs', mergerfs: 'mergerfs', btrfs: 'Btrfs' }[e] ?? e;
}

/**
 * Splits one line of release notes (Markdown) into pieces to render:
 * **bold**, [text](https://…) links, `code` and plain text. Only http(s)
 * links become links; anything else stays as written. No HTML is made,
 * so nothing in the notes can inject markup.
 */
export function inlineMarkdown(line) {
	const out = [];
	const re = /\*\*(.+?)\*\*|\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)|`([^`]+)`/g;
	let last = 0, m;
	while ((m = re.exec(line))) {
		if (m.index > last) out.push({ t: 'text', text: line.slice(last, m.index) });
		if (m[1] !== undefined) out.push({ t: 'b', text: m[1] });
		else if (m[2] !== undefined) out.push({ t: 'a', text: m[2], href: m[3] });
		else out.push({ t: 'code', text: m[4] });
		last = re.lastIndex;
	}
	if (last < line.length) out.push({ t: 'text', text: line.slice(last) });
	return out;
}

/** A when(t) for the NAS's time zone (owner 2026-12-09: times are shown in
 * the zone schedules run in): "Today 14:05", "Yesterday …", "Tomorrow …",
 * else "Wed 9 Dec 14:05". */
export function whenIn(tz) {
	const fmt = (d, o) => { try { return new Intl.DateTimeFormat(undefined, { timeZone: tz || 'UTC', ...o }).format(d); } catch { return new Intl.DateTimeFormat(undefined, { timeZone: 'UTC', ...o }).format(d); } };
	const day = (d) => fmt(d, { year: 'numeric', month: '2-digit', day: '2-digit' });
	return (t) => {
		if (!t) return '—';
		const d = new Date(t), now = new Date();
		const label = day(d) === day(now) ? 'Today' : day(d) === day(new Date(now - 864e5)) ? 'Yesterday' : day(d) === day(new Date(+now + 864e5)) ? 'Tomorrow' : fmt(d, { weekday: 'short', day: 'numeric', month: 'short' });
		return `${label} ${fmt(d, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })}`;
	};
}

/** A Btrfs filesystem, or an mdadm array holding one (inventory.Pool.Btrfs):
 * it has subvolumes, snapshots and a scrub. */
export const hasBtrfs = (p) => p?.engine === 'btrfs' || (p?.engine === 'mdadm' && p.imported && p.filesystem?.type === 'btrfs');

/** A running mdadm array with a filesystem Packrat can mount that isn't
 * mounted (inventory.Pool.NotMounted). */
export const notMounted = (p) => p.engine === 'mdadm' && p.imported && !p.mountpoint && ['ext4', 'xfs', 'btrfs'].includes(p.filesystem?.type);
