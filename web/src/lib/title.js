// The browser tab's title: the NAS's hostname first, so tabs on several
// Packrat systems tell apart (owner, 2026-12-08): "vault-01 | Storage".
// The short name only (owner: "No need for FQDN"): vault-01.lan is
// vault-01. Until the hostname is known: "Storage · Packrat".
export function tabTitle(host, page) {
	host = (host ?? '').split('.')[0];
	if (!host) return page && page !== 'Packrat' ? `${page} · Packrat` : 'Packrat';
	return page && page !== 'Packrat' ? `${host} | ${page}` : `${host} | Packrat`;
}
