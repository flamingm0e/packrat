// System › Logs (Phase 23): the filters, kept in the page's address, and
// what they are for the API and for pkr.

export const LEVELS = [['error', 'Errors'], ['warning', 'Warnings and errors'], ['all', 'Everything']];
export const TIMES = [['start', 'Since the last start'], ['before', 'Before the last start'], ['1h', 'Last hour'], ['24h', 'Last 24 hours'], ['range', 'From, to…']];

/** The filters in an address; what isn't there, or isn't one, is the default. */
export function fromURL(sp) {
	const one = (k, list, def) => (list.some(([v]) => v === sp.get(k)) ? sp.get(k) : def);
	return {
		level: one('level', LEVELS, 'warning'), service: sp.get('service') ?? '', time: one('time', TIMES, 'start'),
		since: sp.get('since') ?? '', until: sp.get('until') ?? '', search: sp.get('search') ?? '', line: sp.get('line') ?? ''
	};
}

/** The address's search part for the filters: the defaults left out. */
export function toURL(f) {
	const q = new URLSearchParams();
	if (f.level !== 'warning') q.set('level', f.level);
	if (f.service) q.set('service', f.service);
	if (f.time !== 'start') q.set('time', f.time);
	if (f.time === 'range') for (const k of ['since', 'until']) if (f[k]) q.set(k, f[k]);
	if (f.search) q.set('search', f.search);
	if (f.line) q.set('line', f.line);
	const s = q.toString();
	return s ? '?' + s : '';
}

const AGO = { '1h': 36e5, '24h': 864e5 };

/** What the API is asked for these filters, now being Date.now(). */
export function toQuery(f, now) {
	const q = { level: f.level };
	if (f.service) q.service = f.service;
	if (f.search.trim()) q.search = f.search.trim();
	if (f.time === 'before') q.boot = '-1';
	else if (f.time !== 'start') {
		q.boot = 'all';
		if (AGO[f.time]) q.since = new Date(now - AGO[f.time]).toISOString();
		else for (const k of ['since', 'until']) if (f[k]) q[k] = f[k];
	}
	return q;
}

const quoted = (s) => (/^[\w.@:/-]+$/.test(s) && !s.startsWith('-') ? s : `'${s.replaceAll("'", `'\\''`)}'`);

/** The same from a terminal. */
export function toCommand(f, follow = false) {
	const c = ['pkr logs'];
	if (f.service === 'kernel') c.push('--kernel');
	else if (f.service) c.push('--service ' + quoted(f.service));
	if (f.level !== 'all') c.push('--level ' + f.level);
	if (f.time === 'before' && !follow) c.push('--boot -1');
	else if (AGO[f.time]) c.push('--since ' + f.time);
	else if (f.time === 'range') {
		if (f.since) c.push('--since ' + quoted(f.since));
		if (f.until && !follow) c.push('--until ' + quoted(f.until));
		if (!f.since && !f.until) c.push('--boot all');
	}
	if (f.search.trim()) c.push('--search=' + quoted(f.search.trim()));
	if (follow) c.push('--follow');
	return c.join(' ');
}

/** The lines of page that aren't in lines yet: pages meet at a moment, and
 * the lines of that moment come twice. */
export function fresh(lines, page) {
	const have = new Set(lines.map((l) => l.id));
	return page.filter((l) => !have.has(l.id));
}

/** The address showing everything written in the minute around a line. */
export function around(l) {
	const t = Date.parse(l.time), at = (ms) => new Date(ms).toISOString();
	return '/system/logs' + toURL({ level: 'all', service: '', time: 'range', since: at(t - 6e4), until: at(t + 6e4), search: '', line: l.id });
}
