// Where an app's tile or shortcut opens (Overview › Apps, the desktop's
// icons and launcher). Its own address goes first; otherwise its port, at
// the name or address Packrat was opened by. Opened by a domain name, the
// app's reverse proxy name goes before the port (owner, 2026-12-26): the
// port may not be reachable by that name (a tunnel, or a router that
// forwards only 443).

// byDomain: a name DNS serves, not an address, a bare host name or a
// .local name (only the LAN knows those).
export function byDomain(hostname) {
	const h = hostname.toLowerCase().replace(/\.$/, '');
	return h.includes('.') && !h.includes(':') && !/^[\d.]+$/.test(h) && !h.endsWith('.local') && !h.endsWith('.localhost');
}

// nearest: of several names, the one with the most of the domain in
// common with hostname; the first of equals.
export function nearest(names, hostname) {
	const own = hostname.toLowerCase().replace(/\.$/, '').split('.').reverse();
	const shared = (n) => { const l = n.toLowerCase().split('.').reverse(); let i = 0; while (i < l.length && l[i] === own[i]) i++; return i; };
	return names.reduce((best, n) => (best === undefined || shared(n) > shared(best) ? n : best), undefined);
}

export function appUrl(a, hostname = location.hostname) {
	if (a.url) return a.url;
	if (!a.port) return '';
	if (a.proxy_names?.length && byDomain(hostname)) return `https://${nearest(a.proxy_names, hostname)}`;
	// location.hostname keeps an IPv6 address's brackets: one pair, never two (#279)
	const h = hostname.replace(/^\[|\]$/g, '');
	return `${a.scheme || 'http'}://${h.includes(':') ? `[${h}]` : h}:${a.port}`;
}
