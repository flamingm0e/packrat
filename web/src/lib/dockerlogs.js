// Docker › Container logs (owner, 2026-12-30): what's picked and the
// filters, kept in the page's address, and how a line is shown.

export const LEVELS = [['all', 'Everything'], ['warning', 'Warnings and errors'], ['error', 'Errors']];
export const TIMES = [['latest', 'Latest lines'], ['1h', 'Last hour'], ['24h', 'Last 24 hours'], ['start', 'Since it started'], ['range', 'From, to…']];

/** What an address asks for; what isn't there, or isn't one, is the default. */
export function fromURL(sp) {
	const one = (k, list) => (list.some(([v]) => v === sp.get(k)) ? sp.get(k) : list[0][0]);
	return {
		of: [...new Set(sp.getAll('of').filter(Boolean))], level: one('level', LEVELS), time: one('time', TIMES),
		since: sp.get('since') ?? '', until: sp.get('until') ?? '', search: sp.get('search') ?? '', line: sp.get('line') ?? ''
	};
}

/** The address of the page for these: the defaults left out. */
export function logsHref(f) {
	const q = new URLSearchParams();
	for (const o of f.of ?? []) q.append('of', o);
	if (f.level && f.level !== 'all') q.set('level', f.level);
	if (f.time && f.time !== 'latest') q.set('time', f.time);
	if (f.time === 'range') for (const k of ['since', 'until']) if (f[k]) q.set(k, f[k]);
	if (f.search) q.set('search', f.search);
	if (f.line) q.set('line', f.line);
	const s = q.toString();
	return '/docker/logs' + (s ? '?' + s : '');
}

const AGO = { '1h': 36e5, '24h': 864e5 };

/** What the API is asked for these filters, now being Date.now(). */
export function toQuery(f, now) {
	const q = { of: f.of };
	if (f.level !== 'all') q.level = f.level;
	if (f.search.trim()) q.search = f.search.trim();
	if (AGO[f.time]) q.since = new Date(now - AGO[f.time]).toISOString();
	else if (f.time === 'start') q.since = 'start';
	else if (f.time === 'range') for (const k of ['since', 'until']) if (f[k]) q[k] = f[k];
	return q;
}

// Keep the original boundary when only the NAS knows it (a local date
// or each container's own start). Never widen an absolute time range.
// newer spares the NAS a read back to that boundary each time.
export function liveQuery(f, now, cutoff) {
	const q = toQuery(f, now);
	if (!q.since || (q.since.endsWith('Z') && Date.parse(q.since) < cutoff)) q.since = new Date(cutoff).toISOString();
	return { ...q, newer: new Date(cutoff).toISOString(), tail: 1000 };
}

const quoted = (s) => (/^[\w.@:/-]+$/.test(s) && !s.startsWith('-') ? s : `'${s.replaceAll("'", `'\\''`)}'`);

/** The same from a terminal. */
export function toCommand(f, follow = false) {
	const c = ['pkr stack logs'], cut = f.of.map((o) => o.split('/'));
	if (cut.length === 1) c.push(cut[0].join(' '));
	else if (cut.length && cut.every(([s, n]) => n && s === cut[0][0])) c.push(cut[0][0], ...cut.map(([, n]) => n));
	else c.push(...cut.map(([s, n]) => s + '/' + (n ?? '')));
	if (f.level !== 'all') c.push('--level ' + f.level);
	if (AGO[f.time] || f.time === 'start') c.push('--since ' + f.time);
	else if (f.time === 'range') {
		if (f.since) c.push('--since ' + quoted(f.since));
		if (f.until && !follow) c.push('--until ' + quoted(f.until));
	}
	if (f.search.trim()) c.push('--search=' + quoted(f.search.trim()));
	if (follow) c.push('--follow');
	return c.join(' ');
}

/** A container's name in the viewer, after its stack's. A linked system from
 * before the viewer sends none: its own name then. */
export const logName = (c) => c.log_name || c.name;
const nameOf = (s, c) => s.name + '/' + logName(c);

/** The containers picked, as stack/name, in the list's order. */
export function picked(of, stacks) {
	return stacks.flatMap((s) => s.containers.map((c) => [s, c]).filter(([, c]) => of.includes(s.name) || of.includes(s.name + '/') || of.includes(nameOf(s, c)) || of.includes(s.name + '/' + c.service)).map(([, c]) => nameOf(s, c)));
}

/** What to keep in the address for these containers: a stack with all of
 * its containers is the stack, so one it gets later is in it too. */
export function shorten(names, stacks) {
	return stacks.flatMap((s) => {
		const all = s.containers.map((c) => nameOf(s, c)), on = all.filter((n) => names.includes(n));
		return on.length === all.length && all.length > 1 ? [s.name] : on;
	});
}

/** Lines with others added: each once, in time order. */
export function merge(lines, add) {
	const have = new Set(lines.map((l) => l.id)), more = add.filter((l) => !have.has(l.id) && have.add(l.id));
	if (!more.length) return lines;
	const at = (l) => Date.parse(l.time);
	// (Date knows milliseconds; within one, the text of the time tells)
	return [...lines, ...more].sort((a, b) => at(a) - at(b) || nanos(a.time) - nanos(b.time));
}
const nanos = (t) => Number((/\.(\d+)/.exec(t)?.[1] ?? '').padEnd(9, '0').slice(0, 9));

/** The newest most lines, and the containers that lost lines by it. */
export function trim(lines, most) {
	if (lines.length <= most) return { lines, lost: [] };
	return { lines: lines.slice(-most), lost: [...new Set(lines.slice(0, -most).map((l) => l.of))] };
}

/** Where a container's loaded lines begin while older ones exist: the
 * lines above don't have them. By the line's ID. The first line has none:
 * Show older is right above it. */
export function gaps(lines, more) {
	const g = {}, seen = new Set();
	lines.forEach((l, i) => {
		if (seen.has(l.of)) return;
		seen.add(l.of);
		if (i > 0 && more[l.of]) g[l.id] = l.of;
	});
	return g;
}

/** Each container's oldest loaded line, for asking what's before it. */
export function oldest(lines, of) {
	return of.map((o) => lines.find((l) => l.of === o)?.id).filter(Boolean);
}

// The color codes of a terminal (SGR) as this page's colors: the 16 named
// ones are tokens; the others are the program's own.
function color256(n) {
	if (n < 16) return `var(--ansi-${n})`;
	if (n > 231) return `rgb(${Array(3).fill(8 + (n - 232) * 10).join(',')})`;
	const v = (x) => (x ? 55 + x * 40 : 0);
	n -= 16;
	return `rgb(${v(Math.floor(n / 36))},${v(Math.floor(n / 6) % 6)},${v(n % 6)})`;
}

/** Text with color codes as pieces: { t, color, bold }. */
export function pieces(s) {
	const out = [];
	let color = '', bold = false, from = 0;
	const push = (t) => t && out.push({ t, color, bold });
	// eslint-disable-next-line no-control-regex
	for (const m of s.matchAll(/\x1b\[([\d;]*)m/g)) {
		push(s.slice(from, m.index));
		from = m.index + m[0].length;
		const c = m[1].split(';').map(Number);
		for (let i = 0; i < c.length; i++) {
			const n = c[i];
			if (n === 0) { color = ''; bold = false; }
			else if (n === 1) bold = true;
			else if (n === 22) bold = false;
			else if (n >= 30 && n <= 37) color = color256(n - 30);
			else if (n >= 90 && n <= 97) color = color256(n - 82);
			else if (n === 39) color = '';
			else if (n === 38 || n === 48) {
				const byte = (x) => Math.min(255, x || 0);
				if (c[i + 1] === 5) { if (n === 38) color = color256(byte(c[i + 2])); i += 2; }
				else if (c[i + 1] === 2) { if (n === 38) color = `rgb(${byte(c[i + 2])},${byte(c[i + 3])},${byte(c[i + 4])})`; i += 4; }
			}
		}
	}
	push(s.slice(from));
	return out;
}

const SKIP = new Set(['msg', 'message', '@m', '@mt', 'time', 'timestamp', 'ts', '@t', 'date', 'level', 'lvl', 'severity', '@l', 'loglevel', 'levelname', 'pid', 'hostname', 'v']);

/** What a line's row shows: its pieces; of a JSON line its message, then
 * its other fields. */
export function rowOf(l) {
	if (!l.fields) return pieces(l.color ?? l.text);
	const rest = l.fields.filter((f) => !SKIP.has(f.name) && f.value !== '' && f.value !== l.message).map((f) => `${f.name}=${f.value}`).join(' ');
	const cut = rest.length > 300 ? rest.slice(0, 300) + ' …' : rest;
	if (!l.message && !cut) return [{ t: l.text }];
	return [...(l.message ? [{ t: l.message }] : []), ...(cut ? [{ t: (l.message ? '  ' : '') + cut, mu: true }] : [])];
}

/** Pieces with the text looked for marked (hit). */
export function mark(ps, text) {
	const q = text.trim().toLowerCase();
	if (!q) return ps;
	return ps.flatMap((p) => {
		const out = [], low = p.t.toLowerCase();
		// (a letter whose small form is longer would shift the marks)
		if (low.length !== p.t.length) return [p];
		let from = 0;
		for (let i; (i = low.indexOf(q, from)) >= 0; from = i + q.length) {
			if (i > from) out.push({ ...p, t: p.t.slice(from, i) });
			out.push({ ...p, t: p.t.slice(i, i + q.length), hit: true });
		}
		if (from < p.t.length) out.push({ ...p, t: p.t.slice(from) });
		return out;
	});
}

/** A line's time, short: the clock, with the day in front when it isn't today's. */
export function when(time, tz, now = Date.now()) {
	if (!time) return '';
	const f = (t, o) => {
		try { return new Intl.DateTimeFormat(undefined, { timeZone: tz || undefined, ...o }).format(t); }
		catch { return new Intl.DateTimeFormat(undefined, { timeZone: 'UTC', ...o }).format(t); }
	};
	const t = new Date(time), day = { month: 'short', day: 'numeric' }, full = { year: 'numeric', ...day };
	return (f(t, full) === f(now, full) ? '' : f(t, day) + ' ') + f(t, { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' });
}

/** The filters showing everything the same containers wrote in the minute around a line. */
export function around(f, l) {
	const t = Date.parse(l.time), at = (ms) => new Date(ms).toISOString();
	return { of: f.of, level: 'all', time: 'range', since: at(t - 6e4), until: at(t + 6e4), search: '', line: l.id };
}
