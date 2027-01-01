// The desktop (owner, 2026-12-14).
// Each app opens existing screens in a window. Since the rail desktop
// (owner, 2026-12-17; design: canvas/desktop-rail) there are six apps, and
// an app with several screens lists them as sections in its window's side
// list: { id, label, href } (group: a heading before it; native: drawn by
// the desktop, not a screen in a frame; open: another app's window).
const D = {
	storage: 'M4 6c0-1.7 3.6-3 8-3s8 1.3 8 3-3.6 3-8 3-8-1.3-8-3zm0 0v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3',
	shares: 'M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z',
	files: 'M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9zM14 3v6h6M8 13h8M8 17h5',
	docker: 'M21 8l-9-5-9 5v8l9 5 9-5zM3 8l9 5 9-5M12 13v8',
	backups: 'M3 12a9 9 0 1 0 3-6.7M3 4v5h5M12 7v5l3 2',
	sync: 'M4 12a8 8 0 0 1 14-5.3M20 4v5h-5M20 12a8 8 0 0 1-14 5.3M4 20v-5h5',
	monitor: 'M3 12h4l3 8 4-16 3 8h4',
	jobs: 'M8 6h13M8 12h13M8 18h13M3.5 6h.01M3.5 12h.01M3.5 18h.01',
	users: 'M16 20v-1a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v1M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM22 20v-1a4 4 0 0 0-3-3.9M16 3.1a4 4 0 0 1 0 7.8',
	network: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM3 12h18M12 3c2.5 2.5 3.8 5.5 3.8 9s-1.3 6.5-3.8 9c-2.5-2.5-3.8-5.5-3.8-9S9.5 5.5 12 3z',
	notifications: 'M6 8a6 6 0 1 1 12 0c0 7 3 9 3 9H3s3-2 3-9M10.3 21a1.9 1.9 0 0 0 3.4 0',
	control: 'M4 21v-7M4 10V3M12 21v-9M12 8V3M20 21v-5M20 12V3M1 14h6M9 8h6M17 16h6',
	system: 'M4 5h16v6H4zM4 13h16v6H4zM8 8h.01M8 16h.01',
	overview: 'M3 13h8V3H3zM13 21h8V11h-8zM3 21h8v-6H3zM13 9h8V3h-8z',
	desktop: 'M3 5h18v11H3zM8 21h8M12 16v5',
	web: 'M10 14a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-1 1M14 10a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l1-1',
	disk: 'M4 14h16v6H4zM4 14l3-10h10l3 10M8 17h.01M12 17h4',
	wrench: 'M14.7 6.3a4 4 0 0 0 5 5L11 20a2.1 2.1 0 0 1-3-3z',
	cloud: 'M7 18a4 4 0 0 1-.5-8A6 6 0 0 1 18 9.5 4.3 4.3 0 0 1 17.5 18z',
	adopt: 'M12 3v12M7 10l5 5 5-5M4 21h16',
	grid: 'M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h6v6h-6z'
};
export const apps = [
	{ id: 'files', label: 'Files', href: '/files', w: 1040, h: 680, d: D.files },
	{ id: 'storage', label: 'Storage', href: '/storage', w: 1120, h: 720, d: D.storage, sections: [
		{ id: 'pools', label: 'Pools', href: '/storage', d: D.storage },
		{ id: 'disks', label: 'Disks', href: '/storage/disks', d: D.disk },
		{ id: 'maintenance', label: 'Maintenance', href: '/storage/maintenance', d: D.wrench },
		{ id: 'remotes', label: 'Remotes', href: '/storage/remotes', d: D.cloud },
		{ id: 'import', label: 'Import or adopt', href: '/storage/import', d: D.adopt }
	] },
	{ id: 'backups', label: 'Backups', href: '/backups', w: 1100, h: 680, d: D.backups, sections: [
		{ id: 'backups', label: 'Backups', href: '/backups', d: D.backups },
		{ id: 'sync', label: 'Sync jobs', href: '/sync', d: D.sync }
	] },
	{ id: 'docker', label: 'Docker', href: '/docker', w: 1040, h: 680, d: D.docker },
	{ id: 'control', label: 'Control panel', w: 1100, h: 700, d: D.control, sections: [
		{ id: 'home', label: 'All settings', native: true, d: D.grid },
		{ id: 'system', label: 'System', href: '/system', group: 'General', d: D.system, about: 'Updates, time, certificates, appearance' },
		{ id: 'systems', label: 'Linked systems', href: '/system?show=systems', d: D.web, about: 'Other Packrat systems, opened from here' },
		{ id: 'desktop', label: 'Desktop', open: 'desktop', d: D.desktop, about: 'Wallpaper, icons, widgets, the rail' },
		{ id: 'users', label: 'Users', href: '/users', group: 'Access', d: D.users, about: 'Admins, share users and sign-in' },
		{ id: 'shares', label: 'Shares', href: '/shares', d: D.shares, about: 'Folders over SMB, NFS and more, and who opens them' },
		{ id: 'network', label: 'Network', href: '/network', d: D.network, about: 'Interfaces, firewall, remote access' },
		{ id: 'notifications', label: 'Notifications', href: '/notifications', group: 'Alerts', d: D.notifications, about: 'Open alerts and where they are sent' }
	] },
	{ id: 'monitor', label: 'Monitor', href: '/monitor', w: 1100, h: 700, d: D.monitor, sections: [
		{ id: 'monitor', label: 'System monitor', href: '/monitor', d: D.monitor },
		{ id: 'jobs', label: 'Jobs', href: '/jobs', d: D.jobs },
		{ id: 'overview', label: 'Overview', href: '/', d: D.overview }
	] },
	// The apps of the first desktop, each now a section of one above: a
	// saved window or pin, a widget's title and a linked system's alert
	// still open the right screen.
	{ id: 'shares', label: 'Shares', href: '/shares', alias: ['control', 'shares'], d: D.shares },
	{ id: 'users', label: 'Users', href: '/users', alias: ['control', 'users'], d: D.users },
	{ id: 'network', label: 'Network', href: '/network', alias: ['control', 'network'], d: D.network },
	{ id: 'notifications', label: 'Notifications', href: '/notifications', alias: ['control', 'notifications'], d: D.notifications },
	{ id: 'system', label: 'System', href: '/system', alias: ['control', 'system'], d: D.system },
	{ id: 'sync', label: 'Sync jobs', href: '/sync', alias: ['backups', 'sync'], d: D.sync },
	{ id: 'jobs', label: 'Jobs', href: '/jobs', alias: ['monitor', 'jobs'], d: D.jobs },
	{ id: 'overview', label: 'Overview', href: '/', alias: ['monitor', 'overview'], d: D.overview },
	// a desktop window of its own, not a screen in a frame
	{ id: 'desktop', label: 'Desktop settings', w: 760, h: 620, native: true, d: D.desktop },
	// a shortcut opened in a window: its page in a frame (if it allows one)
	{ id: 'web', label: 'Web pages', w: 1040, h: 680, web: true, d: D.web }
];
export const app = (id) => apps.find((a) => a.id === id);
// The app a name stands for today: itself, or the app an old one became.
export const appOf = (id) => { const a = app(id); return a?.alias ? app(a.alias[0]) : a; };
// The section of an app that a page belongs to: the one whose address it
// is, else the longest one it sits under (/storage/disks/sda: Disks).
const bare = (h) => h.split(/[?#]/)[0];
// How well a page's path fits an address: exactly, or under it (longer
// addresses fit better); -1 for not at all.
function fit(href, path) {
	const h = bare(href), p = bare(path);
	return path === href || (href.includes('?') && path.startsWith(href + '&')) ? 1e4 : href.includes('?') ? -1 : p === h ? h.length : h !== '/' && p.startsWith(h + '/') ? h.length - 0.5 : -1;
}
export function sectionOf(a, path) {
	if (!a?.sections || !path) return null;
	let best = null, score = -1;
	for (const s of a.sections) {
		if (!s.href) continue;
		const n = fit(s.href, path);
		if (n > score) { best = s; score = n; }
	}
	return best;
}
// The app a page belongs to (/storage?show=other: Storage), or null for a
// page no app shows (/login). A link in one app's window to another app's
// page opens that app's window (2026-12-21).
export function appOfPath(path) {
	if (!path) return null;
	let best = null, score = -1;
	for (const a of apps) {
		if (a.alias || a.web) continue;
		for (const h of a.sections ? a.sections.map((s) => s.href).filter(Boolean) : a.href ? [a.href] : []) {
			const n = fit(h, path);
			if (n > score) { best = a; score = n; }
		}
	}
	return best;
}
// A desktop saved by the first desktop: its windows and pins name the old
// apps; pins that became sections fold into their app, once.
export function migrate(p) {
	const now = (id) => appOf(id)?.id ?? id;
	const pinned = [...new Set((p.pinned ?? []).map(now))];
	const windows = (p.windows ?? []).map((w) => {
		const a = app(w.app);
		return a?.alias ? { ...w, app: a.alias[0], sec: a.alias[1], path: w.path ?? a.href } : w;
	}).filter((w, i, all) => w.app === 'web' || all.findIndex((x) => x.app === w.app && (x.sys ?? '') === (w.sys ?? '')) === i);
	return { ...p, pinned, windows, home: p.home === 'dash' ? 'both' : p.home };
}

// Settings for each user (owner, 2026-12-14): the NAS you sign in to holds
// your desktop (GET/POST /api/v1/me/desktop), and admins set a default for
// people who haven't made their own. This browser keeps a copy, so the page
// starts with it while the NAS answers, and the open windows, which stay in
// each browser.
const KEY = 'packrat-desktop';
const LAST = 'packrat-desktop-user';
// The preview's builds kept desktops in the browser only: such a desktop is
// copied to the NAS once, unless the NAS has one already.
const SYNCED = 'packrat-desktop-synced';
// Share users (owner, 2026-12-14) get a desktop too: Files, their shares
// and shortcuts of their own; none of the admin apps.
export const USER_APPS = ['files', 'desktop', 'web'];
export const defaults = (role = 'admin') => ({
	// home: icons (a clean desktop) | both (with the widget column);
	// dash, the first desktop's dashboard alone, now reads as both
	home: role === 'user' ? 'icons' : 'both',
	deskApps: true,
	deskCuts: true,
	iconSize: 'm',
	arrange: 'grid',
	iconOrder: [],
	iconHidden: [],
	iconPos: {},
	wallpaper: 'theme',
	showEnclosure: false, enclosureSize: 96, enclosureOpacity: 88,
	// your own picture (wallpaper 'photo'): how it fits, and how much the
	// theme's background dims it so icons and labels stay readable
	wallFit: 'fill',
	wallDim: 20,
	dock: 'bottom',
	autohide: false,
	magnify: true,
	pinned: role === 'user' ? ['files'] : ['files', 'storage', 'backups', 'docker', 'control', 'monitor'],
	// shortcuts of your own (share users): { id, name, url }
	myCuts: [],
	// the dashboard: a 12-column grid (owner, 2026-12-15), x/y the
	// column and row, w/h the size in columns and rows
	widgets: [
		{ id: 'w1', type: 'health', x: 0, y: 0, w: 12, h: 2 },
		{ id: 'w2', type: 'cpu', x: 0, y: 2, w: 3, h: 2 },
		{ id: 'w3', type: 'memory', x: 3, y: 2, w: 3, h: 2 },
		{ id: 'w4', type: 'network', x: 6, y: 2, w: 3, h: 2 },
		{ id: 'w5', type: 'hottest', x: 9, y: 2, w: 3, h: 2 },
		{ id: 'w6', type: 'pools', x: 0, y: 4, w: 6, h: 3 },
		{ id: 'w7', type: 'alerts', x: 6, y: 4, w: 6, h: 3 },
		{ id: 'w8', type: 'jobs', x: 0, y: 7, w: 6, h: 3 },
		{ id: 'w9', type: 'containers', x: 6, y: 7, w: 6, h: 3 }
	],
	windows: [],
	// the size this person gave each app's window (owner, 2026-12-22):
	// { app, or a shortcut's address: { w, h } }. Kept in this browser,
	// like the windows
	sizes: {},
	// where signing in opens (owner, 2026-12-21): classic (Overview; a
	// share user's Files) or desktop
	start: 'classic'
});
// The user this browser last showed a desktop for: the page starts with
// their settings and switches if someone else is signed in.
export function lastUser() {
	try { return JSON.parse(localStorage.getItem(LAST) ?? 'null') ?? { user: '', role: 'admin' }; } catch { return { user: '', role: 'admin' }; }
}
// Kept per role and name: an admin and a share user can have the same
// name, and must never see each other's desktop (#331).
const keyOf = (user, role) => `${KEY}:${role}:${user}`;
// Earlier builds kept it by name alone (and the first ones, one for the
// browser): such a copy is used only when this browser's last desktop was
// the same person's, so its owner is known.
function legacy(user, role) {
	const last = lastUser();
	if (last.user !== user || last.role !== role) return null;
	return localStorage.getItem(`${KEY}:${user}`) ?? (role === 'admin' ? localStorage.getItem(KEY) : null);
}
const local = (user, role) => {
	try {
		const v = JSON.parse(localStorage.getItem(keyOf(user, role)) ?? legacy(user, role) ?? 'null');
		return v && typeof v === 'object' ? v : null;
	} catch { return null; }
};
export function load(user, role = 'admin') {
	return migrate({ ...defaults(role), ...(local(user, role) ?? {}) });
}
export function save(v, user, role) {
	if (!user) return;
	try {
		localStorage.setItem(keyOf(user, role), JSON.stringify(v));
		localStorage.removeItem(`${KEY}:${user}`); // the name-only copy, now kept by role
		localStorage.setItem(LAST, JSON.stringify({ user, role }));
	} catch { /* private mode */ }
}
// A desktop from the preview that never reached the NAS.
export function unsynced(user, role) {
	try { if (localStorage.getItem(`${SYNCED}:${role}:${user}`)) return false; } catch { return false; }
	return local(user, role) !== null;
}
export function markSynced(user, role) {
	try { localStorage.setItem(`${SYNCED}:${role}:${user}`, '1'); } catch { /* private mode */ }
}

// The NAS's form (config.Desktop, api/openapi.yaml): everything but the
// windows and their sizes.
export function toNas(p) {
	const int = (n, lo, hi) => Math.min(hi, Math.max(lo, Math.round(Number(n) || 0)));
	return {
		home: p.home, show_apps: !!p.deskApps, show_shortcuts: !!p.deskCuts,
		icon_size: p.iconSize, arrange: p.arrange,
		icon_order: p.iconOrder ?? [], icon_hidden: p.iconHidden ?? [],
		icon_pos: Object.fromEntries(Object.entries(p.iconPos ?? {}).map(([k, v]) => [k, { x: int(v?.x, 0, 20000), y: int(v?.y, 0, 20000) }])),
		...(p.showEnclosure ? { enclosure: { size: int(p.enclosureSize, 45, 100), opacity: int(p.enclosureOpacity, 25, 100) } } : {}),
		wallpaper: p.wallpaper, wallpaper_fit: p.wallFit, wallpaper_dim: int(p.wallDim, 0, 80),
		dock: p.dock, dock_autohide: !!p.autohide, dock_magnify: !!p.magnify,
		pinned: p.pinned ?? [],
		shortcuts: (p.myCuts ?? []).map(({ id, name, url }) => ({ id, name, url })),
		widgets: placeWidgets(p.widgets ?? []).map(({ id, type, x, y, w, h, title, text }) => ({ id, type, x, y, w, h, ...(title ? { title } : {}), ...(type === 'note' && text ? { text } : {}) })),
		...(p.start === 'desktop' ? { start: 'desktop' } : {})
	};
}
export function fromNas(d) {
	return {
		home: d.home, deskApps: d.show_apps, deskCuts: d.show_shortcuts,
		iconSize: d.icon_size, arrange: d.arrange,
		iconOrder: d.icon_order ?? [], iconHidden: d.icon_hidden ?? [], iconPos: d.icon_pos ?? {},
		showEnclosure: !!d.enclosure, enclosureSize: d.enclosure?.size ?? 96, enclosureOpacity: d.enclosure?.opacity ?? 88,
		wallpaper: d.wallpaper, wallFit: d.wallpaper_fit, wallDim: d.wallpaper_dim,
		dock: d.dock, autohide: d.dock_autohide, magnify: d.dock_magnify,
		pinned: d.pinned ?? [], myCuts: d.shortcuts ?? [], widgets: placeWidgets(d.widgets ?? []),
		start: d.start === 'desktop' ? 'desktop' : 'classic'
	};
}

// The widgets one can add (the dashboard's catalog), with the size each
// starts at (columns × rows). New: added with the grid (owner, 2026-12-15).
export const TYPES = {
	health: { label: 'Health', about: 'Pools and disks to look at', w: 12, h: 2, app: 'storage' },
	cpu: { label: 'CPU', about: 'Use now and load', w: 3, h: 2, app: 'monitor' },
	memory: { label: 'Memory', about: 'Apps, ZFS ARC and cache', w: 3, h: 2, app: 'monitor' },
	network: { label: 'Network', about: 'Throughput over the last minutes', w: 3, h: 2, app: 'network' },
	hottest: { label: 'Hottest disk', about: 'The warmest drive now', w: 3, h: 2, app: 'storage' },
	pools: { label: 'Pools', about: 'Health and space of each pool', w: 6, h: 3, app: 'storage' },
	temps: { label: 'Disk temperatures', about: 'Every drive with a reading', w: 6, h: 3, app: 'storage' },
	alerts: { label: 'Open alerts', about: 'What needs attention', w: 6, h: 3, app: 'notifications' },
	jobs: { label: 'Jobs', about: 'Running now and coming up', w: 6, h: 3, app: 'jobs' },
	containers: { label: 'Containers', about: 'Docker stacks and what runs', w: 6, h: 3, app: 'docker' },
	system: { label: 'This system', about: 'Name, version and uptime', w: 4, h: 2, app: 'system' },
	maintenance: { label: 'Maintenance', about: 'Scrubs, checks and syncs: last and next', w: 6, h: 3, app: 'storage', isNew: true },
	backups: { label: 'Backups', about: 'Restic plans and replications', w: 6, h: 3, app: 'backups', isNew: true },
	syncs: { label: 'Sync jobs', about: 'Each sync’s last result', w: 4, h: 3, app: 'sync', isNew: true },
	shares: { label: 'Shares', about: 'Each share and how it’s served', w: 4, h: 3, app: 'shares', isNew: true },
	remote: { label: 'Remote access', about: 'Tailscale, ZeroTier, NetBird and WireGuard', w: 4, h: 3, app: 'network', isNew: true },
	certs: { label: 'Certificates', about: 'Reverse proxy names and expiry', w: 4, h: 3, app: 'network', isNew: true },
	clients: { label: 'Network clients', about: 'Who’s connected to shares now', w: 4, h: 3, app: 'shares', isNew: true },
	updates: { label: 'Updates', about: 'Packrat and system updates waiting', w: 3, h: 2, app: 'system', isNew: true },
	linked: { label: 'Linked systems', about: 'Every system and its health', w: 6, h: 2, app: 'system', isNew: true },
	clock: { label: 'Clock', about: 'The time and date here', w: 3, h: 2, isNew: true },
	note: { label: 'Note', about: 'A note of your own', w: 4, h: 3, isNew: true }
};

// The grid: 12 columns, rows of 72 px, 12 px apart.
export const COLS = 12, ROW = 72, GAP = 12;

// Widgets saved before the grid had a width (span) and an order: give them
// places as they looked, left to right, a new row when one is full (the
// same as packratd's PlaceWidgets).
export function placeWidgets(list) {
	if (!list.some((w) => !w.w)) return list;
	let x = 0, y = Math.max(0, ...list.filter((w) => w.w).map((w) => w.y + w.h)), rowH = 0;
	return list.map((w) => {
		if (w.w) return w;
		const span = Math.min(COLS, Math.max(2, w.span || TYPES[w.type]?.w || 4));
		if (x + span > COLS) { x = 0; y += rowH; rowH = 0; }
		const h = span >= 6 ? 3 : 2;
		const { span: _, ...rest } = w;
		const placed = { ...rest, x, y, w: span, h };
		x += span; rowH = Math.max(rowH, h);
		return placed;
	});
}

// The first place, top to bottom and left to right, where a widget of
// this size fits without moving any other (a new one from the catalog).
export function firstFit(list, w, h) {
	for (let y = 0; ; y++) {
		for (let x = 0; x + w <= COLS; x++) {
			const n = { x, y, w, h };
			if (!list.some((o) => hits(o, n))) return { x, y };
		}
	}
}

const hits = (a, b) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
// Gravity: the fixed widget (being dragged) stays put; every other one, top
// to bottom, goes as high as it can without overlapping. Nothing overlaps
// and gaps close.
export function settle(list, fixedId) {
	const fixed = list.find((w) => w.id === fixedId);
	const placed = fixed ? [fixed] : [];
	for (const w of list.filter((x) => x.id !== fixedId).sort((a, b) => a.y - b.y || a.x - b.x)) {
		const n = { ...w, y: 0 };
		while (placed.some((p) => hits(p, n))) n.y++;
		placed.push(n);
	}
	return list.map((w) => placed.find((p) => p.id === w.id));
}


// The desktop's widget column, two lanes wide (owner, 2026-12-17): a
// widget is in the left lane or, with x in the right half of the grid,
// the right one; y gives the order within a lane. A desktop with nothing
// on the right yet (the first column, or the dashboard's full-width
// widgets) is dealt out left, right, left; one placeLanes laid out, every
// widget half width on the left, was put there and stays.
export const laneOf = (w) => (w.x >= COLS / 2 ? 1 : 0);
const byPlace = (list) => [...list].sort((a, b) => a.y - b.y || a.x - b.x);
export function lanesOf(list) {
	const o = byPlace(list), split = o.some((w) => laneOf(w) === 1) || o.every((w) => w.x === 0 && w.w === COLS / 2);
	const lanes = [[], []];
	o.forEach((w, i) => lanes[split ? laneOf(w) : i % 2].push(w));
	return lanes;
}
// The lanes as places on the grid: half width each, one under the other.
export function placeLanes(lanes) {
	return lanes.flatMap((lane, side) => {
		let y = 0;
		return lane.map((w) => { const n = { ...w, x: side * (COLS / 2), y, w: COLS / 2 }; y += w.h; return n; });
	});
}
// A widget moved to place at in a lane (counted without it).
export function moveToLane(list, id, lane, at) {
	const lanes = lanesOf(list), w = list.find((x) => x.id === id);
	if (!w) return list;
	const next = lanes.map((l) => l.filter((x) => x.id !== id));
	next[lane].splice(at, 0, w);
	return placeLanes(next);
}
// The same where both lanes show as one list (a narrow screen): the places
// stay, and the widgets between trade them, so both lanes stay in use.
export function moveInList(list, id, at) {
	const o = byPlace(list), places = o.map(({ x, y }) => ({ x, y })), i = o.findIndex((w) => w.id === id);
	if (i < 0) return list;
	o.splice(at, 0, ...o.splice(i, 1));
	return o.map((w, k) => ({ ...w, ...places[k] }));
}
// Where a widget dragged to top would go among the others in a lane, given
// their heights: the place whose own top is nearest.
export function slotAt(top, heights, gap) {
	let at = 0, y = 0, best = Math.abs(top);
	heights.forEach((h, i) => {
		y += h + gap;
		if (Math.abs(top - y) < best) { best = Math.abs(top - y); at = i + 1; }
	});
	return at;
}

export const MAX_WIDGETS = 60;
export const fitsDashboard = (list) => list.length <= MAX_WIDGETS && list.every((w) => w.h >= 1 && w.h <= 24 && w.y >= 0 && w.y <= 1000);

export const clamp = (v, lo, hi) => Math.max(lo, Math.min(hi, v));
export function shape(o, mode, dc, dr) {
	let { x, y, w, h } = o;
	if (mode === 'move') return { x: clamp(o.x + dc, 0, COLS - o.w), y: Math.max(0, o.y + dr), w, h };
	if (mode.includes('e')) w = clamp(o.w + dc, 2, COLS - o.x);
	if (mode.includes('w')) { x = clamp(o.x + dc, 0, o.x + o.w - 2); w = o.w + o.x - x; }
	if (mode.includes('s')) h = clamp(o.h + dr, 1, 24);
	if (mode.includes('n')) { y = clamp(o.y + dr, Math.max(0, o.y + o.h - 24), o.y + o.h - 1); h = o.h + o.y - y; }
	return { x, y, w, h };
}

export function maintenanceState(j) {
	if (j.state === 'waiting') return 'waiting';
	if (j.state === 'running') return j.progress >= 0 ? `running · ${Math.round(j.progress)}%` : 'running';
	if (j.state === 'canceled' || j.state === 'skipped') return j.state;
	if (j.state === 'failed' || j.outcome === 'error') return 'failed';
	return j.outcome === 'ok' ? 'ok' : j.outcome === 'warn' ? 'warning' : 'idle';
}
