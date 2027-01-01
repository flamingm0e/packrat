<script>
	// The desktop (owner, 2026-12-14), rebuilt around a rail (owner,
	// 2026-12-17): one floating
	// rail on the left (launcher, show desktop, pinned and open apps, live
	// meters, systems, widgets, alerts, search, account), a clean desktop of
	// icons, a widget column on the right, and floating windows with the
	// existing screens in them, each app's screens in its window's side list.
	// The NAS holds each person's desktop; the open windows stay in each
	// browser.
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.js';
	import { appUrl } from '#lib/appurl.js';
	import Mark from '#lib/Mark.svelte';
	import { themes, currentTheme, setTheme, swatch } from '#lib/theme.js';
	import Dashboard from '#lib/desktop/Dashboard.svelte';
	import Enclosure from '#lib/desktop/Enclosure.svelte';
	import Icons from '#lib/desktop/Icons.svelte';
	import ShortcutDialog from '#lib/desktop/ShortcutDialog.svelte';
	import AlertsPanel from '#lib/desktop/AlertsPanel.svelte';
	import MyShortcutDialog from '#lib/desktop/MyShortcutDialog.svelte';
	import { getPicture, savePicture, removePicture, legacyPicture, dropLegacyPicture, prepare } from '#lib/desktop/wallpaper.js';
	import { apps, app, sectionOf, appOfPath, migrate, load, save, defaults, lastUser, USER_APPS, toNas, fromNas, unsynced, markSynced } from '#lib/desktop/apps.js';
	import { pop, toRail } from '#lib/desktop/motion.js';
	import ShutdownDialog from '#lib/ShutdownDialog.svelte';
	import { poll, visiblePoll } from '#lib/poll.js';
	import { railReads } from '#lib/desktop/reads.js';
	import { mbps, pct } from '#lib/format.js';

	// Each user's own settings. The page starts with this browser's copy of
	// the last user's, then takes the NAS's once it knows who is signed in.
	let who = $state(lastUser());
	let prefs = $state(load(who.user, who.role));
	$effect(() => save($state.snapshot(prefs), who.user, who.role));

	// The NAS's copy (owner, 2026-12-14). source: own, default (an admin's
	// default desktop) or none (the built-in one). Changes are sent a moment
	// after the last one; the windows aren't sent (toNas leaves them out).
	let source = $state(''), synced = $state(false), syncErr = $state(''), loadedFor = '';
	let sent = '', sendT = 0;
	async function fromNAS() {
		const { user, role } = who;
		loadedFor = `${role}:${user}`;
		synced = false;
		// before anything waits: this browser's copy of a preview desktop
		// that never reached the NAS
		const preview = unsynced(user, role);
		try {
			const v = await api.myDesktop();
			if (`${who.role}:${who.user}` !== loadedFor) return;
			if (v.source !== 'own' && preview) {
				await api.saveMyDesktop(toNas(prefs));
				const pic = await legacyPicture(user);
				if (pic) { await api.uploadMyWallpaper(await prepare(pic)).catch(() => {}); await dropLegacyPicture(user); }
				source = 'own';
			} else {
				prefs = migrate({ ...defaults(role), ...(v.desktop ? fromNas(v.desktop) : {}), windows: prefs.windows, sizes: prefs.sizes });
				source = v.source;
			}
			markSynced(user, role);
			sent = JSON.stringify(toNas(prefs));
			synced = true;
			syncErr = '';
			if (role !== 'user') loadDefault();
			showPic(await getPicture());
		} catch (e) { syncErr = `Couldn't load your desktop from the NAS (${e.message}); changes stay in this browser.`; }
	}
	// true once the NAS has what's on screen
	async function sendNow() {
		clearTimeout(sendT);
		const body = JSON.stringify(toNas(prefs));
		if (!synced) return false;
		if (body === sent) return true;
		try { await api.saveMyDesktop(JSON.parse(body)); sent = body; source = 'own'; syncErr = ''; return true; } catch (e) { syncErr = `Couldn't save your desktop on the NAS: ${e.message}`; return false; }
	}
	$effect(() => {
		const body = JSON.stringify(toNas(prefs));
		if (!synced || body === sent) return;
		clearTimeout(sendT);
		sendT = setTimeout(sendNow, 700);
	});
	// leaving the page with a change not yet sent
	function flush() {
		const body = JSON.stringify(toNas(prefs));
		if (!synced || body === sent) return;
		fetch('/api/v1/me/desktop', { method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json', 'X-Packrat': '1' }, body });
	}

	let auth = $state(null), alerts = $state(0), now = $state(new Date());
	// Linked systems: their windows carry their color; a window's frame is
	// named packrat-system:NAME:ACCESS, so its pages call that system
	// through this NAS (api.js).
	let links = $state([]), linksLoaded = $state(false);
	const linkOf = (name) => links.find((l) => l.name === name);
	const colorOf = (sys) => (sys ? linkOf(sys)?.color ?? 2 : 1);
	const frameName = (w) => (w.sys ? `packrat-system:${w.sys}:${linkOf(w.sys)?.access ?? 'watch'}` : undefined);
	const SYS_APPS = ['files', 'storage', 'backups', 'docker', 'control', 'monitor'];
	const linkedAlerts = $derived(links.filter((l) => l.state === 'ok').reduce((n, l) => n + (l.alerts ?? 0), 0));
	const notAnswering = $derived(links.filter((l) => l.state !== 'ok' && l.state !== 'unknown').length);
	// Try again: ask every linked system now, not at the next 30-second
	// check (#339)
	async function checkLinks() {
		const x = await api.systems(true).catch(() => null);
		if (x) links = x.links ?? [];
	}
	function seen(t) {
		if (!t) return 'not yet';
		const m = Math.round((Date.now() - new Date(t)) / 60000);
		return m < 1 ? 'just now' : m < 60 ? `${m} min ago` : `${Math.round(m / 60)} h ago`;
	}
	async function refresh(signal) {
		try {
			auth = await api.authState(signal);
			if (auth.user && (auth.user !== who.user || auth.role !== who.role)) {
				who = { user: auth.user, role: auth.role };
				prefs = load(who.user, who.role);
			}
			if (auth.user && loadedFor !== `${who.role}:${who.user}`) fromNAS();
			// share users have no alerts to see (Notifications is for admins)
			if (auth.role !== 'user') alerts = ((await api.notifications(signal).catch(() => null))?.open ?? []).filter((a) => !a.dismissed).length;
			// linked systems (owner, 2026-12-14): this NAS asks each one every 30 s
			if (auth.role !== 'user') { const x = await api.systems(false, signal).catch(() => null); if (x) { links = x.links ?? []; linksLoaded = true; } }
		} catch { /* the layout sends to login */ }
	}
	// Share users (owner, 2026-12-14): Files, their shares and shortcuts of
	// their own, on a clean desktop. No admin apps, dashboard or alerts.
	const isUser = $derived((auth?.role ?? who.role) === 'user');
	const allowed = (id) => !isUser || USER_APPS.includes(id);
	// the widget column (admins): shown unless Home is the clean desktop
	const column = $derived(!isUser && prefs.home !== 'icons');
	let myOpen = $state(false), myCut = $state(null);
	function saveMyCut(c) {
		const list = prefs.myCuts ?? [];
		prefs.myCuts = list.some((x) => x.id === c.id) ? list.map((x) => (x.id === c.id ? c : x)) : [...list, c];
	}
	function deleteMyCut(c) { prefs.myCuts = (prefs.myCuts ?? []).filter((x) => x.id !== c.id); }
	function newShortcut() { if (isUser) { myCut = null; myOpen = true; } else { editApp = null; newSc = true; } }
	function editShortcut(a) { if (a.mine) { myCut = a; myOpen = true; } else { editApp = a; newSc = true; } }
	$effect(() => { return visiblePoll(refresh, 30000); });
	$effect(() => { const t = setInterval(() => (now = new Date()), 15000); return () => clearInterval(t); });

	// Menus on the rail: the launcher, the system switcher, alerts, the avatar.
	let menu = $state(false), find = $state(''), sys = $state(false), me = $state(false), bell = $state(false), edit = $state(false), newSc = $state(false), editApp = $state(null), off = $state(false);
	// The launcher: the apps, and with something typed, every screen inside
	// them too (Network is a section of Control panel).
	const mine = $derived(apps.filter((a) => !a.alias && !a.web && allowed(a.id)));
	const q = $derived(find.trim().toLowerCase());
	const found = $derived(mine.filter((a) => a.label.toLowerCase().includes(q)));
	const foundSecs = $derived(q ? mine.flatMap((a) => (a.sections ?? []).filter((s) => !s.native && s.label.toLowerCase().includes(q) && s.label !== a.label).map((s) => ({ a, s }))) : []);
	function closeMenus() { menu = sys = me = bell = false; }
	function openSec(a, s) { if (s.open) openApp(s.open); else openApp(a.id, s.href); }
	// Overview › Apps shortcuts, for the launcher (the icons load their own).
	let cuts = $state([]);
	async function loadCuts() { if (!isUser) cuts = ((await api.apps().catch(() => null))?.apps ?? []).filter((c) => appUrl(c)); }
	function launcher() { const o = !menu; closeMenus(); menu = o; find = ''; if (o) loadCuts(); }

	// The rail's meters (admins): processor, memory and the network now.
	let live = $state(null), flow = $state(null);
	$effect(() => {
		if (isUser) return;
		return poll(async (signal) => {
			const [m, n] = await railReads(signal);
			if (m) live = m;
			if (n) flow = n;
		}, () => 10000, () => off || document.hidden);
	});
	const cpuNow = $derived(live?.cpu?.now ? Math.min(100, Math.round(live.cpu.now.user + live.cpu.now.system + live.cpu.now.iowait)) : null);
	const memNow = $derived(live?.memory?.total ? Math.round(pct(live.memory.apps, live.memory.total)) : null);
	const netNow = $derived(flow?.samples?.at(-1) ?? null);
	const RING = 2 * Math.PI * 15;

	// Windows. The space they move in is beside the rail; a new window
	// opens clear of the widget column, and may be moved over it.
	const RAIL = 88, LANE = 300;
	let vw = $state(window.innerWidth), vh = $state(window.innerHeight);
	const area = $derived({ x: RAIL, y: 0, w: vw - RAIL, h: vh });
	// The widget column is two lanes wide (owner, 2026-12-17), one on a
	// screen too narrow for both.
	const showCase = $derived(auth?.role === 'admin' && prefs.showEnclosure && vw > 760);
	let occupied = $state(0), caseDisks = $state.raw(null);
	// Keep enough room between the app icons and the widget column.
	const lanes = $derived(vw >= (showCase ? 1400 : 1280) ? 2 : 1);
	const colW = $derived(lanes * LANE + (lanes - 1) * 12);
	const room = $derived(Math.max(480, area.w - (column ? colW + 16 : 0)));
	const top = $derived(Math.max(0, ...prefs.windows.map((w) => w.z)));
	const front = $derived(prefs.windows.filter((w) => !w.min).sort((a, b) => b.z - a.z)[0]?.id);

	function raise(id) {
		const w = prefs.windows.find((x) => x.id === id);
		if (w && w.z !== top) w.z = top + 1;
	}
	// Where a new window opens: at the size this person last gave the app's
	// window (owner, 2026-12-22), as far as the screen allows, else at its
	// own, clear of the widget column.
	const sizeKey = (w) => w.url ?? w.app;
	function newBox(key, dw, dh) {
		const own = prefs.sizes?.[key], n = prefs.windows.length % 6;
		const w = own ? Math.min(own.w, area.w) : Math.min(dw, room - 40), h = own ? Math.min(own.h, area.h) : Math.min(dh, area.h - 40);
		const within = (v, max) => Math.max(0, Math.min(v, max));
		return { x: area.x + within(Math.max(10, (room - w) / 2 - 60 + n * 30), area.w - w), y: within(30 + n * 28, area.h - h), w, h };
	}
	// path: a page of the app to show, e.g. one alert in Notifications
	// sys: a linked system's name ('' or none: this NAS)
	function openApp(id, path, sys = '') {
		closeMenus();
		let a = app(id), sec;
		if (!a) return;
		// an app of the first desktop: now a section of another
		if (a.alias) { path ??= a.href; [id, sec] = a.alias; a = app(id); }
		if (!a || !allowed(id) || (sys && (isUser || !linkOf(sys)))) return;
		if (a.sections) {
			const s = path ? sectionOf(a, path) : sec ? a.sections.find((x) => x.id === sec) : null;
			sec = s?.id ?? sec;
		}
		const w = prefs.windows.find((x) => x.app === id && (x.sys ?? '') === sys);
		if (w) {
			if (path) { w.path = path; w.sec = sec; w.nav = (w.nav ?? 0) + 1; }
			w.min = false;
			raise(w.id);
			return;
		}
		if (a.web) return;
		if (a.sections && !sec) { const s = a.sections[0]; sec = s.id; if (!s.native) path = s.href; }
		prefs.windows.push({ id: `${id}-${Date.now().toString(36)}`, app: id, path, ...(sec ? { sec } : {}), ...(sys ? { sys } : {}), ...newBox(id, a.w, a.h), z: top + 1, min: false, max: false });
	}
	// A section picked in a window's side list.
	function pickSec(w, s) {
		if (s.open) return openApp(s.open);
		w.sec = s.id;
		w.path = s.native ? undefined : s.href;
		w.nav = (w.nav ?? 0) + 1;
	}
	const secOf = (w, a) => a.sections?.find((s) => s.id === w.sec) ?? null;
	// A link followed inside a window's screen: the side list follows.
	// another app's page, for a window of app a: that app, if this person
	// can open it
	function elsewhere(a, path) {
		const o = appOfPath(path);
		return o && o.id !== a.id && allowed(o.id) ? o : null;
	}
	function framed(e, w, a) {
		if (w.url) return; // a shortcut's site
		const frame = e.currentTarget;
		try {
			const win = frame.contentWindow, l = win.location, path = l.pathname + l.search;
			// A link in this window to another app's page (Files' Storage ›
			// Other) opens that app's window; this one goes back to where it
			// was. Links are caught on click and goto by packratElsewhere; this
			// catches what loads a page (a redirect, a form).
			const o = elsewhere(a, path);
			if (o) {
				openApp(o.id, path + l.hash, w.sys ?? '');
				if (win.history.length > 1) win.history.back();
				else { w.nav = (w.nav ?? 0) + 1; }
				return;
			}
			// A page that moves on by itself (goto: New share after making a
			// subvolume) loads nothing, so neither load nor click sees it: the
			// layout in the frame asks here first (#389).
			win.packratElsewhere = (p) => {
				const to = elsewhere(a, p);
				if (to) openApp(to.id, p, w.sys ?? '');
				return !!to;
			};
			win.document.addEventListener('click', (ev) => {
				const link = ev.target?.closest?.('a[href]');
				if (!link || ev.button || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey || (link.target && link.target !== '_self') || link.hasAttribute('download')) return;
				const u = new URL(link.href, win.location.href);
				if (u.origin !== win.location.origin) return;
				const to = elsewhere(a, u.pathname + u.search);
				if (!to) return;
				ev.preventDefault();
				ev.stopPropagation();
				openApp(to.id, u.pathname + u.search + u.hash, w.sys ?? '');
			}, true);
			if (!a.sections) return;
			const s = sectionOf(a, path);
			if (s && s.id !== w.sec) w.sec = s.id;
		} catch { /* another site's page */ }
	}
	// A shortcut opened in a window. Many apps refuse to be framed: the
	// window then says so, and offers a new tab.
	function openWeb(url, label) {
		closeMenus();
		const w = prefs.windows.find((x) => x.url === url);
		if (w) { w.min = false; raise(w.id); return; }
		prefs.windows.push({ id: `web-${Date.now().toString(36)}`, app: 'web', url, label, ...newBox(url, 1040, 680), z: top + 1, min: false, max: false });
	}
	function close(id) { prefs.windows = prefs.windows.filter((w) => w.id !== id); }
	// A minimized window shrinks into its app's button on the rail and comes
	// back out of it. rail: how far that is, by window; not saved.
	let rail = $state({});
	function shrink(w) {
		rail[w.id] = toRail(boxOf(w), document.querySelector(`.rail [data-app="${w.app}"]`)?.getBoundingClientRect());
		w.min = true;
	}
	// The one window gliding to a new size (maximized, snapped, restored).
	// Only then: a drag, or the browser's own resizing, must not lag.
	let gliding = $state(null), glideT = 0;
	function glide(id) { clearTimeout(glideT); gliding = id; glideT = setTimeout(() => (gliding = null), 260); }
	function minimize(id) { const w = prefs.windows.find((x) => x.id === id); if (w) shrink(w); }
	function maximize(id) { const w = prefs.windows.find((x) => x.id === id); if (w) { glide(id); w.max = !w.max && !w.half; w.half = null; raise(id); } }
	let hidden = []; // what Show desktop minimized, to bring back
	function showDesktop() {
		closeMenus();
		const shown = prefs.windows.filter((w) => !w.min);
		if (shown.length) {
			hidden = shown.map((w) => w.id);
			shown.forEach(shrink);
		} else {
			prefs.windows.filter((w) => hidden.includes(w.id)).forEach((w) => (w.min = false));
			hidden = [];
		}
	}
	// A window snapped to half the screen (owner, 2026-12-15) fills that half
	// of the area beside the rail.
	const halfOf = (side) => ({ x: area.x + (side === 'right' ? Math.floor(area.w / 2) : 0), y: area.y, w: Math.ceil(area.w / 2), h: area.h });
	const boxOf = (w) => (w.max ? area : w.half ? halfOf(w.half) : { x: w.x, y: w.y, w: w.w, h: w.h });
	// Where a window dragged by its title would snap: the left or right
	// edge (half the screen) or the top (maximized).
	let snap = $state(null);
	const SNAP = 12;
	const snapBox = $derived(snap === 'max' ? area : snap ? halfOf(snap) : null);

	// Moving and resizing by pointer. While it happens the frames don't take
	// the pointer, or a fast move into one loses the drag.
	let moving = $state(false);
	function drag(e, w, kind) {
		if (e.button !== 0 || (kind === 'move' && e.target.closest('button'))) return;
		e.preventDefault();
		raise(w.id);
		const x0 = e.clientX, y0 = e.clientY;
		let b = { x: w.x, y: w.y, w: w.w, h: w.h }, loose = !(w.max || w.half);
		moving = true;
		gliding = null;
		const mv = (m) => {
			const dx = m.clientX - x0, dy = m.clientY - y0;
			if (kind === 'move') {
				// A maximized or snapped window comes loose at its own size,
				// under the pointer, once it's dragged a little.
				if (!loose) {
					if (Math.abs(dx) + Math.abs(dy) < 6) return;
					w.max = false; w.half = null; loose = true;
					b = { ...b, x: m.clientX - b.w / 2, y: 0 };
				}
				w.x = Math.min(vw - 80, Math.max(area.x - b.w + 80, b.x + dx));
				w.y = Math.min(vh - 40, Math.max(0, b.y + dy));
				snap = m.clientX <= RAIL + SNAP ? 'left' : m.clientX >= vw - SNAP ? 'right' : m.clientY <= SNAP ? 'max' : null;
				return;
			}
			if (kind.includes('e')) w.w = Math.max(420, b.w + dx);
			if (kind.includes('s')) w.h = Math.max(260, b.h + dy);
			if (kind.includes('w')) { w.w = Math.max(420, b.w - dx); w.x = b.x + b.w - w.w; }
			if (kind.includes('n')) { const y = Math.min(b.y + b.h - 260, Math.max(0, b.y + dy)); w.h = b.y + b.h - y; w.y = y; }
		};
		const up = () => {
			moving = false;
			if (snap) { glide(w.id); if (snap === 'max') w.max = true; else w.half = snap; }
			snap = null;
			// resized: the app's windows open at this size from now on
			if (kind !== 'move' && (w.w !== b.w || w.h !== b.h)) prefs.sizes = { ...prefs.sizes, [sizeKey(w)]: { w: w.w, h: w.h } };
			window.removeEventListener('pointermove', mv);
			window.removeEventListener('pointerup', up);
		};
		window.addEventListener('pointermove', mv);
		window.addEventListener('pointerup', up);
	}
	// A click inside a frame doesn't reach this page: the page loses focus
	// to the frame instead, and the frame's window comes to the front.
	function onBlur() {
		setTimeout(() => {
			const f = document.activeElement;
			if (f?.tagName === 'IFRAME' && f.dataset.win) { raise(f.dataset.win); closeMenus(); }
		});
	}

	// The rail's apps: pinned ones, then apps with a window that aren't pinned.
	const dockItems = $derived([
		...prefs.pinned.map((id) => ({ id, pinned: true })),
		...[...new Set(prefs.windows.map((w) => w.app))].filter((id) => !prefs.pinned.includes(id)).map((id) => ({ id, pinned: false }))
	].filter((x) => app(x.id) && allowed(x.id)));
	const winOf = (id) => prefs.windows.find((w) => w.app === id);
	const winsOf = (id) => prefs.windows.filter((w) => w.app === id);
	let dragApp = $state(null), dropAt = $state(-1);
	// Pin by dragging an app from the launcher onto the rail; unpin by
	// dragging it off the rail; drag along the rail to reorder.
	function appDrag(e, id, from) {
		dragApp = { id, from };
		e.dataTransfer.effectAllowed = 'move';
		e.dataTransfer.setData('text/plain', id);
	}
	function dockOver(e) {
		if (!dragApp) return;
		e.preventDefault();
		e.stopPropagation();
		const items = [...e.currentTarget.querySelectorAll('.item[data-pinned]')];
		dropAt = items.findIndex((el) => { const r = el.getBoundingClientRect(); return e.clientY < r.top + r.height / 2; });
		if (dropAt < 0) dropAt = items.length;
	}
	function dockDrop(e) {
		e.preventDefault();
		e.stopPropagation();
		if (!dragApp) return;
		const list = prefs.pinned.filter((x) => x !== dragApp.id);
		let at = dropAt < 0 ? list.length : dropAt;
		const was = prefs.pinned.indexOf(dragApp.id);
		if (was >= 0 && was < at) at--;
		list.splice(Math.max(0, at), 0, dragApp.id);
		prefs.pinned = list;
		dragApp = null;
		dropAt = -1;
	}
	function deskOver(e) { if (dragApp?.from === 'dock') e.preventDefault(); }
	function deskDrop(e) {
		if (dragApp?.from !== 'dock') return;
		e.preventDefault();
		prefs.pinned = prefs.pinned.filter((x) => x !== dragApp.id);
		dragApp = null;
	}
	function dragEnd() { dragApp = null; dropAt = -1; }

	let theme = $state(currentTheme());
	function pickTheme(t) { setTheme(t); theme = t; }
	// Your own picture, on the NAS with your desktop (else the default
	// desktop's picture).
	let picUrl = $state(''), picErr = $state(''), picBusy = $state(false), picInput = $state(null), picOver = $state(false);
	const showPic = (blob) => { if (picUrl) URL.revokeObjectURL(picUrl); picUrl = blob ? URL.createObjectURL(blob) : ''; };
	async function usePicture(file) {
		if (!file) return;
		picErr = '';
		picBusy = true;
		try { showPic(await savePicture(file)); prefs.wallpaper = 'photo'; } catch (e) { picErr = e.message; } finally { picBusy = false; }
	}
	async function dropPicture() {
		try { await removePicture(); } catch (e) { picErr = e.message; return; }
		const left = await getPicture(); // the default desktop's, if it has one
		showPic(left);
		if (!left && prefs.wallpaper === 'photo') prefs.wallpaper = 'theme';
	}

	// Reset to the default desktop (a second click confirms), and for
	// admins, the default itself.
	let resetAsk = $state(false), defMsg = $state(''), defBusy = $state(false), hasDefault = $state(false);
	async function resetToDefault() {
		if (!resetAsk) { resetAsk = true; return; }
		resetAsk = false;
		try { await api.resetMyDesktop(); await fromNAS(); } catch (e) { syncErr = `Couldn't reset your desktop: ${e.message}`; }
	}
	async function loadDefault() {
		if (isUser) return;
		hasDefault = !!(await api.desktops().catch(() => null))?.default;
	}
	async function makeDefault() {
		defBusy = true;
		defMsg = '';
		try {
			if (source !== 'own') { synced = true; sent = ''; }
			// the default is a copy of what the NAS has: only once it has
			// what's on screen (#335)
			if (!(await sendNow())) { defMsg = `Not made the default: ${syncErr || "your desktop isn't saved on the NAS yet"}`; return; }
			await api.setDefaultDesktop(who.user, 'admin');
			hasDefault = true;
			defMsg = 'Your desktop is now the default: new accounts, people who haven\'t changed theirs and anyone who resets get it.';
		} catch (e) { defMsg = `Couldn't set the default: ${e.message}`; } finally { defBusy = false; }
	}
	async function clearDefault() {
		defBusy = true;
		try { await api.clearDefaultDesktop(); hasDefault = false; defMsg = 'Removed the default: people without their own desktop get the built-in one.'; } catch (e) { defMsg = `Couldn't remove the default: ${e.message}`; } finally { defBusy = false; }
	}
	function pickWall(k) {
		if (k === 'photo' && !picUrl) return picInput?.click();
		prefs.wallpaper = k;
	}
	const WALLS = [['theme', 'Theme glow'], ['soft', 'Soft'], ['contours', 'Contours'], ['dots', 'Dots'], ['grid', 'Grid'], ['plain', 'Plain']];

	function onKey(e) {
		if (e.key === 'Escape') { closeMenus(); edit = false; }
	}
	async function logout() { try { await api.logout(); } finally { goto('/login'); } }
	const clock = $derived(now.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }));
	const day = $derived(now.toLocaleDateString([], { weekday: 'short', month: 'short', day: 'numeric' }));
	const host = $derived((auth?.hostname ?? '').split('.')[0] || 'this NAS');
	function resetDesk() { const d = defaults(who.role); prefs.widgets = d.widgets; prefs.pinned = d.pinned; }
</script>

<svelte:window onpagehide={flush} onpointerdown={(e) => { if ((sys || me || bell) && !e.target.closest?.('.pop-wrap')) sys = me = bell = false; }} onkeydown={onKey} onblur={onBlur} onresize={() => { vw = window.innerWidth; vh = window.innerHeight; }} />
<svelte:head><title>{host} · Desktop</title></svelte:head>

<div class="desk wp-{prefs.wallpaper}" class:moving role="presentation" ondragover={deskOver} ondrop={deskDrop}>
	<div class="wall" aria-hidden="true">
		{#if prefs.wallpaper === 'theme' || prefs.wallpaper === 'soft'}<div class="glows"><i></i><i></i><i></i></div>{/if}
		{#if prefs.wallpaper === 'photo' && picUrl}
			<div class="photo fit-{prefs.wallFit}" style="background-image: url({picUrl})"></div>
			<div class="wall-dim" style="opacity: {prefs.wallDim / 100}"></div>
		{/if}
		{#if prefs.wallpaper === 'contours'}
			<svg width="100%" height="100%" preserveAspectRatio="xMidYMid slice" viewBox="0 0 1440 900">
				{#each Array.from({ length: 16 }, (_, i) => i) as i (i)}
					<path d="M-40 {120 + i * 52} C 300 {40 + i * 56}, 520 {260 + i * 44}, 820 {150 + i * 50} S 1300 {60 + i * 58}, 1500 {200 + i * 48}" />
				{/each}
			</svg>
		{/if}
	</div>
	<nav class="rail" aria-label="Rail" ondragover={dockOver} ondrop={dockDrop}>
		<button class="rb" class:on={menu} aria-expanded={menu} aria-label="Launcher" title="Launcher" onclick={launcher}>
			<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4zM14 14h6v6h-6z" /></svg>
		</button>
		<button class="rb" aria-label="Show desktop" title="Show desktop" onclick={showDesktop}>
			<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 5h18v11H3zM8 21h8M12 16v5" /></svg>
		</button>
		<span class="rdiv" aria-hidden="true"></span>
		<div class="rapps">
			{#each dockItems as it, i (it.id)}
				{@const a = app(it.id)}
				{@const w = winOf(it.id)}
				{#if !it.pinned && (i === 0 || dockItems[i - 1].pinned)}<span class="rdiv" aria-hidden="true"></span>{/if}
				<button class="rb item" data-app={it.id} data-pinned={it.pinned ? '' : undefined} class:on={w && front === w.id} class:drop={dragApp && it.pinned && dropAt === i} draggable="true" ondragstart={(e) => appDrag(e, it.id, 'dock')} ondragend={dragEnd} onclick={() => (w && !w.min && front === w.id ? minimize(w.id) : openApp(it.id))} aria-label="{a.label}{w ? (w.min ? ', minimized' : ', open') : ''}">
					{#if w && front === w.id}<span class="bar" aria-hidden="true"></span>{/if}
					<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={a.d} /></svg>
					<span class="tip">{a.label}</span>
					<span class="dots">{#each winsOf(it.id) as ww (ww.id)}<i class:faded={ww.min} style={links.length || ww.sys ? `background: var(--sys${colorOf(ww.sys)})` : ''}></i>{/each}</span>
				</button>
			{/each}
		</div>
		<span class="spacer"></span>
		{#if !isUser && cpuNow !== null}
			<button class="meters mono" aria-label="Processor {cpuNow}%, memory {memNow ?? 0}%{netNow ? `, network down ${mbps(netNow.rx_bps)} and up ${mbps(netNow.tx_bps)} megabits a second` : ''}. Open Monitor" title="Open Monitor" onclick={() => openApp('monitor')}>
				<svg width="34" height="34" viewBox="0 0 36 36" aria-hidden="true"><circle class="track" cx="18" cy="18" r="15" /><circle class="fill" cx="18" cy="18" r="15" transform="rotate(-90 18 18)" stroke-dasharray="{(cpuNow / 100) * RING} {RING}" /></svg>
				<span>CPU</span>
				{#if memNow !== null}
					<svg width="34" height="34" viewBox="0 0 36 36" aria-hidden="true"><circle class="track" cx="18" cy="18" r="15" /><circle class="fill" cx="18" cy="18" r="15" transform="rotate(-90 18 18)" stroke-dasharray="{(memNow / 100) * RING} {RING}" /></svg>
					<span>RAM</span>
				{/if}
				{#if netNow}<span class="net">↓ {mbps(netNow.rx_bps)}</span><span class="net">↑ {mbps(netNow.tx_bps)}</span><span>Mb/s</span>{/if}
			</button>
		{/if}
		<span class="clock mono" title={day}>{clock}</span>
		<span class="rdiv" aria-hidden="true"></span>
		<div class="pop-wrap">
			<button class="rb sysbtn" class:on={sys} aria-expanded={sys} aria-label="Systems: {host}{isUser ? '' : alerts > 0 ? `, ${alerts} open` : ', healthy'}{links.length ? `, ${links.length} linked` : ''}{notAnswering ? `, ${notAnswering} not answering` : ''}" title={host} onclick={() => { const o = !sys; closeMenus(); sys = o; }}>
				<span class="chip big" class:warn={!isUser && (alerts > 0 || notAnswering > 0)}></span>
				{#if links.length}<span class="plus mono">+{links.length}</span>{/if}
			</button>
			{#if sys}
				<div class="pop sysmenu" role="menu" transition:pop={{ x: -8, duration: 140 }}>
					<div class="pi on"><span class="chip"></span><span><b class="mono">{host}</b><span class="small muted">{isUser ? `Signed in as ${auth?.user ?? ''} · your desktop is kept here` : `This system · ${auth?.mode === 'read-only' ? 'watch only' : 'full control'}`}</span></span></div>
					{#if !isUser}
						{#each links as l (l.name)}
							<div class="lk">
								<div class="lh"><span class="chip" style="background: var(--sys{l.color})"></span><b class="mono">{l.name}</b><span class="small muted">{l.how || l.url.replace('https://', '')}</span><span class="spacer"></span><span class="small st" class:warn={l.state !== 'ok' || l.alerts > 0}>{l.state === 'ok' ? (l.alerts ? `${l.alerts} open` : 'Healthy') : l.state === 'unknown' ? 'Checking…' : l.state === 'revoked' ? 'Revoked there' : l.state === 'cert_changed' ? 'Certificate changed' : 'Not answering'}</span></div>
								<span class="small muted">{l.access === 'watch' ? 'Watch only' : 'Full control'}{l.os ? ` · ${l.os}` : ''}{l.version ? ` · Packrat ${l.version}` : ''}</span>
								{#if l.state === 'ok'}
									<div class="lapps">
										{#each SYS_APPS as id (id)}{@const x = app(id)}<button class="la" role="menuitem" onclick={() => openApp(id, undefined, l.name)}><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={x.d} /></svg>{x.label}</button>{/each}
									</div>
								{:else if l.state !== 'unknown'}
									<span class="small">{l.error}{l.last_contact ? ` Last seen ${seen(l.last_contact)}.` : ''} <button class="link small" onclick={checkLinks}>Try again</button></span>
								{/if}
							</div>
						{/each}
						<div class="sep"></div>
						<button class="pi" role="menuitem" onclick={() => openApp('control', '/system?show=systems&link=1')}>Link another system…</button>
						<button class="pi" role="menuitem" onclick={() => openApp('control', '/system?show=systems')}>Manage systems… <span class="small muted" style="margin-left: auto">Control panel › Linked systems</span></button>
					{/if}
				</div>
			{/if}
		</div>
		{#if !isUser}
			<button class="rb" class:on={column} aria-pressed={column} aria-label="Widgets" title="Widgets" onclick={() => { prefs.home = column ? 'icons' : 'both'; if (!column) edit = false; }}>
				<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 5h18v14H3zM15 5v14" /></svg>
			</button>
			<div class="pop-wrap">
				<button class="rb" class:on={bell} aria-expanded={bell} aria-label="Notifications, {alerts + linkedAlerts} open" title="Notifications" onclick={() => { const o = !bell; closeMenus(); bell = o; }}>
					<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={app('notifications').d} /></svg>
					{#if alerts + linkedAlerts}<span class="badge">{alerts + linkedAlerts}</span>{/if}
				</button>
				{#if bell}<div class="bellpop" transition:pop={{ x: -8, duration: 140 }}><AlertsPanel {host} links={links.filter((l) => l.state === 'ok')} onopen={(p, sys) => openApp('notifications', p, sys)} onchange={refresh} /></div>{/if}
			</div>
		{/if}
		<button class="rb" aria-label="Search apps and settings" title="Search" onclick={launcher}>
			<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M11 19a8 8 0 1 0 0-16 8 8 0 0 0 0 16zM21 21l-4.3-4.3" /></svg>
		</button>
		<div class="pop-wrap">
			<button class="rb" aria-expanded={me} aria-label="Account and desktop settings" onclick={() => { const o = !me; closeMenus(); me = o; }}><span class="av">{(auth?.user ?? '?').slice(0, 2).toUpperCase()}</span></button>
			{#if me}
				<div class="pop" role="menu" transition:pop={{ x: -8, duration: 140 }}>
					<div class="pi"><span><b>{auth?.user}</b><span class="small muted">on {host} · {day}</span></span></div>
					<div class="sep"></div>
					<button class="pi" role="menuitem" onclick={() => openApp('desktop')}>Desktop settings</button>
					<a class="pi" role="menuitem" href={isUser ? '/files' : '/'}>Classic view</a>
					<button class="pi" role="menuitem" onclick={logout}>Log out</button>
					{#if !isUser}
						<div class="sep"></div>
						<button class="pi" role="menuitem" disabled={auth?.mode === 'read-only'} title={auth?.mode === 'read-only' ? 'Needs managing mode' : undefined} onclick={() => { closeMenus(); off = true; }}>Shut down…</button>
					{/if}
				</div>
			{/if}
		</div>
	</nav>

	<section class="home" style={column ? `right: ${colW + 24}px` : ''} aria-label="Desktop">
		{#key who.user}<Icons {prefs} bind:occupied limited={isUser} onopen={openApp} onweb={openWeb} onsettings={() => openApp('desktop')} onnew={newShortcut} onedit={editShortcut} />{/key}
		{#if showCase}
			<Enclosure {occupied} size={prefs.enclosureSize} opacity={prefs.enclosureOpacity} paused={off} bind:disks={caseDisks} onopen={openApp} />
		{/if}
	</section>
	{#if column}
		<aside class="col" aria-label="Widgets" out:pop={{ x: 24 }} style="width: {colW}px; --colw: {colW}px"><Dashboard column {lanes} sharedDisks={showCase ? caseDisks : undefined} paused={off} bind:widgets={prefs.widgets} bind:edit onopen={openApp} /></aside>
	{/if}

	{#if snapBox}<div class="snap" aria-hidden="true" style="left: {snapBox.x + 8}px; top: {snapBox.y + 8}px; width: {snapBox.w - 16}px; height: {snapBox.h - 16}px"></div>{/if}
	{#each prefs.windows as w (w.id)}
		{@const a = app(w.app)}
		{@const b = boxOf(w)}
		{#if a}
			{@const sec = secOf(w, a)}
			<div class="win" class:front={front === w.id} class:min={w.min} class:gliding={gliding === w.id} transition:pop|global={{ y: 14, scale: 0.94, duration: 200 }} class:max={w.max || w.half} class:striped={links.length > 0 || w.sys} style="left: {b.x}px; top: {b.y}px; width: {b.w}px; height: {b.h}px; z-index: {10 + w.z}; --wc: var(--sys{colorOf(w.sys)}); --rx: {rail[w.id]?.x ?? 0}px; --ry: {rail[w.id]?.y ?? 0}px" role="dialog" tabindex="-1" aria-label="{a.label} on {w.sys || host}" onpointerdown={() => raise(w.id)} onfocusin={() => raise(w.id)}>
				<div class="title" role="presentation" onpointerdown={(e) => drag(e, w, 'move')} ondblclick={() => maximize(w.id)}>
					<span class="tl"><span class="wchip"><span class="chip" style="background: var(--wc)"></span><span class="mono">{w.sys || host}</span></span>{#if w.sys && linkOf(w.sys)?.access === 'watch'}<span class="small muted">watch only</span>{/if}</span>
					<span class="tc"><span class="ti"><svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={a.d} /></svg></span><span class="tt">{w.label ?? a.label}</span></span>
					<span class="tr">
						<button class="wb" aria-label="Minimize {a.label}" onclick={() => minimize(w.id)}><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 12h12" /></svg></button>
						<button class="wb" aria-label="{w.max ? 'Restore' : 'Maximize'} {a.label}" onclick={() => maximize(w.id)}><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={w.max ? 'M8 8h11v11H8zM5 16V5h11' : 'M6 6h12v12H6z'} /></svg></button>
						<button class="wb x" aria-label="Close {a.label}" onclick={() => close(w.id)}><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18" /></svg></button>
					</span>
				</div>
				<div class="wbody">
					{#if a.sections && b.w >= 640}
						<nav class="side" aria-label="{a.label} sections">
							{#each a.sections as s (s.id)}
								{#if s.group}<span class="sg small muted">{s.group}</span>{/if}
								<button class="si" class:on={w.sec === s.id} aria-current={w.sec === s.id ? 'page' : undefined} onclick={() => pickSec(w, s)}>
									<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={s.d} /></svg>{s.label}
								</button>
							{/each}
						</nav>
					{/if}
					<div class="content">
						{#if a.native}
						<div class="settings">
							<h2>When you sign in</h2>
							<div class="starts" role="radiogroup" aria-label="When you sign in, open">
								{#each [['classic', isUser ? 'Files' : 'Classic view', isUser ? 'Your shares in Files, as now.' : 'Overview and the side menu, as now.'], ['desktop', 'The desktop', isUser ? 'This desktop, with your icons and rail.' : 'This desktop, with your icons, rail and widgets.']] as [k, l, about] (k)}
									<label class="start" class:on={prefs.start === k}>
										<input type="radio" name="start" value={k} bind:group={prefs.start} />
										<span class="sthumb {k}" aria-hidden="true"><i></i><b></b></span>
										<span class="stext"><b>{l}</b><span class="small muted">{about}</span></span>
									</label>
								{/each}
							</div>
							<p class="small muted">Saved with your desktop on {host}, so it holds in every browser. On a phone, or a window too narrow for the desktop, sign-in opens {isUser ? 'Files' : 'the classic view'}. A link you followed to sign in still opens where it pointed.</p>
							<h2>Your desktop</h2>
							{#if !isUser}<label class="ck"><input type="checkbox" checked={column} onchange={(e) => (prefs.home = e.currentTarget.checked ? 'both' : 'icons')} /> Widget column <span class="small muted">· health, load, pools and more, on the right</span></label>{/if}
															{#if isUser}
									<label class="ck"><input type="checkbox" bind:checked={prefs.deskApps} /> Files and your shares <span class="small muted">· each share opens in Files</span></label>
									<label class="ck"><input type="checkbox" bind:checked={prefs.deskCuts} /> Your shortcuts <span class="small muted">· only you see them; they open in a new tab</span></label>
								{:else}
									<label class="ck"><input type="checkbox" bind:checked={prefs.deskApps} /> Packrat apps <span class="small muted">· Storage, Files, Docker and the rest</span></label>
									<label class="ck"><input type="checkbox" bind:checked={prefs.deskCuts} /> App shortcuts <span class="small muted">· from Overview › Apps; they open in a new tab</span></label>
								{/if}
								<div class="row"><span class="small" style="width: 70px">Icon size</span><div class="seg">
									{#each [['s', 'Small'], ['m', 'Medium'], ['l', 'Large']] as [k, l] (k)}<button aria-pressed={prefs.iconSize === k} class:on={prefs.iconSize === k} onclick={() => (prefs.iconSize = k)}>{l}</button>{/each}
								</div></div>
								<div class="row"><span class="small" style="width: 70px">Arrange</span><div class="seg">
									{#each [['grid', 'Keep in a grid'], ['free', 'Place freely']] as [k, l] (k)}<button aria-pressed={prefs.arrange === k} class:on={prefs.arrange === k} onclick={() => (prefs.arrange = k)}>{l}</button>{/each}
								</div></div>
								<div class="row"><button class="btn" onclick={newShortcut}>New shortcut…</button><span class="small muted">or right-click the desktop to add one, arrange icons or bring back removed ones.</span></div>
														<h2>Theme</h2>
							<div class="sw">
								{#each themes as t (t.id)}
									<button class:on={theme === t.id} onclick={() => pickTheme(t.id)} title={t.label}><span class="dotsw" style={swatch(t.id)}></span><span class="small">{t.short ?? t.label}</span></button>
								{/each}
							</div>
							<h2>Wallpaper</h2>
							<div class="sw">
								{#each WALLS as [k, l] (k)}
									<button class:on={prefs.wallpaper === k} onclick={() => pickWall(k)}><span class="thumb wp-{k}"></span><span class="small">{l}</span></button>
								{/each}
								<button class:on={prefs.wallpaper === 'photo'} onclick={() => pickWall('photo')} aria-label={picUrl ? 'Your picture' : 'Upload your own picture'}>
									<span class="thumb mine" class:set={picUrl} style={picUrl ? `background-image: url(${picUrl})` : ''}>{#if !picUrl}<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M12 5v14M5 12h14" /></svg>{/if}</span>
									<span class="small">{picUrl ? 'Your picture' : 'Upload…'}</span>
								</button>
							</div>
							<input type="file" accept="image/jpeg,image/png,image/webp,image/gif,image/avif" hidden bind:this={picInput} onchange={(e) => { usePicture(e.currentTarget.files?.[0]); e.currentTarget.value = ''; }} />
							<div class="drop" class:over={picOver} role="group" aria-label="Your own picture"
								ondragover={(e) => { if ([...(e.dataTransfer?.types ?? [])].includes('Files')) { e.preventDefault(); picOver = true; } }}
								ondragleave={() => (picOver = false)}
								ondrop={(e) => { e.preventDefault(); picOver = false; usePicture(e.dataTransfer.files?.[0]); }}>
								<div class="row">
									<button class="btn" disabled={picBusy} onclick={() => picInput?.click()}>{picBusy ? 'Saving…' : picUrl ? 'Replace picture…' : 'Upload a picture…'}</button>
									{#if picUrl}<button class="btn" onclick={dropPicture}>Remove picture</button>{/if}
									<span class="small muted">or drop one here · JPEG, PNG, WebP or GIF · large ones are scaled to 4K</span>
								</div>
								{#if picErr}<p class="small err-t" role="alert">{picErr}</p>{/if}
								{#if prefs.wallpaper === 'photo' && picUrl}
									<div class="row"><span class="small" style="width: 70px">Fit</span><div class="seg">
										{#each [['fill', 'Fill'], ['fit', 'Fit'], ['center', 'Center'], ['tile', 'Tile']] as [k, l] (k)}<button aria-pressed={prefs.wallFit === k} class:on={prefs.wallFit === k} onclick={() => (prefs.wallFit = k)}>{l}</button>{/each}
									</div></div>
									<label class="row small"><span style="width: 70px">Dim</span><input type="range" min="0" max="70" step="5" bind:value={prefs.wallDim} aria-label="Dim the picture" /><span class="mono">{prefs.wallDim}%</span><span class="muted">keeps icons and labels readable</span></label>
								{/if}
								<p class="small muted">Kept on {host} with your desktop; only you see it.</p>
							</div>
							{#if auth?.role === 'admin'}
								<h2>Enclosure</h2>
								<label class="ck"><input type="checkbox" bind:checked={prefs.showEnclosure} /> Show enclosure on the desktop</label>
								{#if prefs.showEnclosure}
									<p class="small muted">Uses the layout in Storage › Disks. Select a bay to see its disk.</p>
									<label class="row small">Size <input type="range" min="45" max="100" bind:value={prefs.enclosureSize} /> <span class="mono">{prefs.enclosureSize}%</span></label>
									<label class="row small">Opacity <input type="range" min="25" max="100" bind:value={prefs.enclosureOpacity} /> <span class="mono">{prefs.enclosureOpacity}%</span></label>
								{/if}
							{/if}
							<h2>Rail</h2>
							<p class="small muted">Drag an app from the launcher onto the rail to pin it; drag it off the rail to unpin it; drag along the rail to reorder.</p>
							{#if isUser}
								<h2>Reset</h2>
								<div class="row"><button class="btn" onclick={resetDesk}>Reset the rail</button></div>
							{:else}
								<h2>Widgets</h2>
								<div class="row"><button class="btn" onclick={() => { prefs.home = 'both'; edit = true; minimize(w.id); }}>Edit widgets</button><button class="btn" onclick={resetDesk}>Reset widgets and rail</button></div>
							{/if}
							<h2>Saved on {host}</h2>
							<p class="small muted">{host} keeps your desktop, so it's the same in any browser you sign in from. Open windows stay in each browser.
								{#if source === 'default'}You're using the default desktop an admin set; your first change makes it yours.{:else if source === 'none'}You're using the built-in desktop; your first change makes it yours.{/if}</p>
							{#if syncErr}<p class="small err-t" role="alert">{syncErr}</p>{/if}
							{#if source === 'own'}<div class="row"><button class="btn" onclick={resetToDefault} onblur={() => (resetAsk = false)}>{resetAsk ? 'Click again to reset' : 'Reset to default'}</button><span class="small muted">your icons, wallpaper, picture, rail, {isUser ? 'shortcuts' : 'widgets'} and where sign-in opens go back to the default desktop</span></div>{/if}
							{#if !isUser}
								<h2>Default desktop</h2>
								<p class="small muted">New accounts, people who haven't changed their desktop and anyone who resets get the default, with where it opens at sign-in. Nobody's own desktop changes.</p>
								<div class="row">
									<button class="btn" disabled={defBusy} onclick={makeDefault}>Make my desktop the default</button>
									{#if hasDefault}<button class="btn" disabled={defBusy} onclick={clearDefault}>Remove the default</button>{/if}
								</div>
								{#if defMsg}<p class="small" role="status">{defMsg}</p>{/if}
							{/if}
						</div>
						{:else if sec?.native}
							<div class="tiles">
								{#each a.sections.filter((s) => !s.native) as s (s.id)}
									<button class="tilebtn" onclick={() => pickSec(w, s)}>
										<span class="tico"><svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={s.d} /></svg></span>
										<span><b>{s.label}</b><span class="small muted">{s.about}</span></span>
									</button>
								{/each}
							</div>
						{:else}
							{#if w.sys && !linksLoaded}
								<p class="small muted wait">Reaching {w.sys}…</p>
							{:else if w.sys && !linkOf(w.sys)}
								<p class="small muted wait">{w.sys} isn't linked to {host} anymore. Close this window, or link it again in Control panel › Linked systems.</p>
							{:else}
								{#key w.nav}<iframe src={w.url ?? w.path ?? a.href} title="{w.label ?? a.label} on {w.sys || host}" data-win={w.id} name={frameName(w)} class:web={!!w.url} onload={(e) => framed(e, w, a)}></iframe>{/key}
							{/if}
							{#if w.url}<a class="newtab small" href={w.url} target="_blank" rel="noopener">Blank? Open in a new tab ↗</a>{/if}
						{/if}
					</div>
				</div>
				{#if !w.max && !w.half}{#each ['n', 's', 'e', 'w', 'nw', 'ne', 'sw', 'se'] as k (k)}<span class="rs rs-{k}" role="presentation" onpointerdown={(e) => drag(e, w, k)}></span>{/each}{/if}
			</div>
		{/if}
	{/each}

	{#if menu}
		<div class="scrim" role="presentation" transition:pop={{ duration: 140 }} onclick={closeMenus}></div>
		<div class="menu" role="dialog" aria-label="Launcher" transition:pop={{ x: -8, scale: 0.96, origin: '0 0' }}>
			<div class="mh"><span class="mk"><Mark size={22} /></span><b>Packrat</b><span class="small muted mono">{host}</span></div>
			<!-- svelte-ignore a11y_autofocus -->
			<input class="find" placeholder={isUser ? 'Search apps' : 'Search apps and settings'} aria-label={isUser ? 'Search apps' : 'Search apps and settings'} bind:value={find} autofocus onkeydown={(e) => { if (e.key !== 'Enter') return; if (found[0]) openApp(found[0].id); else if (foundSecs[0]) openSec(foundSecs[0].a, foundSecs[0].s); }} />
			{#if found.length}
				<div class="appgrid">
					{#each found as a, i (a.id)}
						<button class="app" style="--i: {i}" draggable="true" ondragstart={(e) => appDrag(e, a.id, 'menu')} ondragend={dragEnd} onclick={() => openApp(a.id)}>
							<span class="tile"><svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={a.d} /></svg></span>
							<span class="small">{a.label}</span>
						</button>
					{/each}
				</div>
			{/if}
			{#if foundSecs.length}
				<div class="secs">
					{#each foundSecs as x (x.a.id + x.s.id)}
						<button class="pi" onclick={() => openSec(x.a, x.s)}><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={x.s.d} /></svg>{x.s.label}<span class="small muted" style="margin-left: auto">{x.a.label}</span></button>
					{/each}
				</div>
			{/if}
			{#if q && !found.length && !foundSecs.length}<p class="small muted" style="margin: 0">Nothing called "{find.trim()}".</p>{/if}
			{#if !q && cuts.length}
				<span class="small muted"><b>Shortcuts</b></span>
				<div class="appgrid">
					{#each cuts as c (c.id)}
						<a class="app" href={appUrl(c)} target="_blank" rel="noopener" onclick={closeMenus}>
							<span class="tile link">{#if c.icon_url}<img src={c.icon_url} alt="" />{:else}{(c.name ?? '?').slice(0, 1).toUpperCase()}{/if}</span>
							<span class="small">{c.name}</span>
						</a>
					{/each}
				</div>
			{/if}
			<div class="mf">
				<span class="small muted">Drag an app onto the rail to pin it.</span>
				<span class="spacer"></span>
				<a class="pi" href={isUser ? '/files' : '/'}>Classic view</a>
				<button class="pi" onclick={logout}>Log out</button>
			</div>
		</div>
	{/if}

	<ShutdownDialog bind:open={off} />
	<ShortcutDialog bind:open={newSc} app={editApp} />
	<MyShortcutDialog bind:open={myOpen} cut={myCut} onsave={saveMyCut} ondelete={deleteMyCut} />

	<div class="narrow card">The desktop needs a wider screen. <a href="/">Use the classic view</a>.</div>
</div>

<style>
	.desk { position: fixed; inset: 0; overflow: hidden; background: var(--bg); color: var(--tx); }
	/* The wallpapers work in every theme. Themes without the background
	   glow (Light, Dark, Sand, High contrast: --glow-o 0) still get it on
	   the desktop, softly; the patterns draw in the text color, faintly,
	   since the border color is too faint on light themes. */
	.desk { --wline: color-mix(in srgb, var(--tx) 14%, transparent); --wdot: color-mix(in srgb, var(--tx) 22%, transparent); --wglow: max(var(--glow-o), 0.22); }
	.wall { position: absolute; inset: 0; pointer-events: none; }
	.wall .glows { position: absolute; opacity: var(--wglow); }
	.wp-soft .wall .glows { opacity: calc(var(--wglow) * 0.55); }
	.wp-soft .wall .glows i { filter: blur(180px); }
	.wall svg path { fill: none; stroke: var(--wline); stroke-width: 1.2; }
	.photo { position: absolute; inset: 0; background-position: center; background-repeat: no-repeat; }
	.photo.fit-fill { background-size: cover; }
	.photo.fit-fit { background-size: contain; }
	.photo.fit-center { background-size: auto; }
	.photo.fit-tile { background-repeat: repeat; background-size: auto; background-position: 0 0; }
	.wall-dim { position: absolute; inset: 0; background: var(--bg); }
	.wp-dots .wall { background-image: radial-gradient(var(--wdot) 1.2px, transparent 1.6px); background-size: 22px 22px; }
	.wp-grid .wall { background-image: linear-gradient(var(--wline) 1px, transparent 1px), linear-gradient(90deg, var(--wline) 1px, transparent 1px); background-size: 40px 40px; }


	/* The rail: the one bar of the desktop, floating on the left. */
	.rail { position: absolute; left: 16px; top: 16px; bottom: 16px; width: 64px; box-sizing: border-box; padding: 10px 0; z-index: 5000; display: flex; flex-direction: column; align-items: center; gap: 4px; border-radius: 24px; background: var(--glass, var(--popover)); -webkit-backdrop-filter: var(--blur); backdrop-filter: var(--blur); border: 1px solid var(--bd); box-shadow: var(--popover-shadow); }
	.rb { position: relative; flex: none; display: grid; place-items: center; width: 44px; height: 44px; padding: 0; border: 0; border-radius: 12px; background: none; color: var(--t2); font: inherit; cursor: pointer; }
	.rb:hover, .rb.on { background: var(--sb); color: var(--tx); }
	.rb.on { background: var(--as); }
	.rb:focus-visible, .meters:focus-visible { outline: 2px solid var(--ac); }
	.rdiv { flex: none; width: 28px; height: 1px; margin: 4px 0; background: var(--bd); }
	.rapps { display: flex; flex-direction: column; align-items: center; gap: 4px; min-height: 0; flex-shrink: 1; }
	.item { color: var(--tx); }
	.bar { position: absolute; left: -10px; top: 12px; width: 3px; height: 20px; border-radius: 2px; background: var(--ac); }
	.item.drop::before { content: ''; position: absolute; left: 4px; right: 4px; top: -4px; height: 3px; border-radius: 2px; background: var(--ac); }
	.dots { position: absolute; right: 3px; bottom: 4px; display: flex; gap: 2px; }
	.dots i { width: 5px; height: 5px; border-radius: 50%; background: var(--ac); }
	.dots i.faded { opacity: 0.45; }
	.tip { position: absolute; left: calc(100% + 18px); top: 50%; transform: translateY(-50%); padding: 4px 8px; border-radius: 6px; background: var(--popover); border: 1px solid var(--bd); color: var(--tx); font-size: 12px; white-space: nowrap; opacity: 0; pointer-events: none; transition: opacity 0.1s; }
	.item:hover .tip, .item:focus-visible .tip { opacity: 1; }
	.meters { flex: none; display: flex; flex-direction: column; align-items: center; gap: 2px; padding: 4px 6px; border: 0; border-radius: 12px; background: none; color: var(--mu); font-size: 10px; cursor: pointer; }
	.meters:hover { background: var(--sb); }
	.meters svg + span { margin-bottom: 4px; }
	.meters circle { fill: none; stroke-width: 3; }
	.meters .track { stroke: var(--sb); }
	.meters .fill { stroke: var(--ac); stroke-linecap: round; }
	.meters .net { color: var(--t2); }
	.clock { flex: none; max-width: 60px; padding: 6px 0 2px; font-size: 10px; line-height: 1.3; text-align: center; color: var(--t2); }
	.chip { width: 10px; height: 10px; border-radius: 3px; background: var(--ac); flex: none; }
	.chip.big { width: 16px; height: 16px; border-radius: 5px; }
	.chip.warn { box-shadow: 0 0 0 3px var(--ws); }
	.plus { position: absolute; right: 1px; top: 3px; font-size: 10px; color: var(--t2); }
	.st { font-size: 12px; color: var(--ok); }
	.st.warn { color: var(--wn); }
	.badge { position: absolute; top: 4px; right: 3px; min-width: 16px; height: 16px; padding: 0 4px; box-sizing: border-box; border-radius: 8px; background: var(--er); color: var(--on-er); font-size: 10px; font-weight: 700; line-height: 16px; }
	.av { display: block; width: 34px; height: 34px; border-radius: 50%; background: var(--as); color: var(--at); font-weight: 700; font-size: 12px; line-height: 34px; }
	/* What the rail opens: beside it, from the bottom up. */
	.pop-wrap { position: relative; flex: none; }
	.pop { position: absolute; left: calc(100% + 18px); bottom: 0; min-width: 220px; padding: 6px; border-radius: 12px; background: var(--popover); border: 1px solid var(--bd); box-shadow: var(--popover-shadow); display: flex; flex-direction: column; z-index: 6000; }
	.bellpop { position: absolute; left: calc(100% + 18px); bottom: 0; z-index: 6000; }
	.pi { display: flex; align-items: center; gap: 10px; padding: 8px 10px; border-radius: 8px; border: 0; background: none; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.pi > span { display: flex; flex-direction: column; }
	button.pi:hover, a.pi:hover { background: var(--sb); text-decoration: none; }
	.pi.on { background: var(--as); }
	.pop.sysmenu { width: min(420px, calc(100vw - 120px)); max-height: calc(100vh - 60px); overflow: auto; }
	.lk { display: flex; flex-direction: column; gap: 6px; padding: 8px 10px; border-radius: 8px; }
	.lh { display: flex; align-items: center; gap: 8px; }
	.lapps { display: flex; flex-wrap: wrap; gap: 4px; }
	.la { display: inline-flex; align-items: center; gap: 5px; height: 28px; padding: 0 8px; border: 1px solid var(--bd); border-radius: 7px; background: none; color: var(--tx); font: inherit; font-size: 12px; cursor: pointer; }
	.la:hover { background: var(--sb); }
	.sep { height: 1px; background: var(--bd); margin: 4px 0; }

	.home { position: absolute; left: 88px; right: 0; top: 0; bottom: 0; overflow: auto; z-index: 1; }
	.col { position: absolute; right: 16px; top: 16px; bottom: 16px; overflow: hidden auto; z-index: 2; scrollbar-width: none; }

	/* Windows: the system on the left of the bar, the app in the middle,
	   and the app's screens in a side list. */
	.win { position: absolute; display: flex; flex-direction: column; border-radius: 14px; overflow: hidden; background: var(--glass, var(--bg)); -webkit-backdrop-filter: var(--blur); backdrop-filter: var(--blur); border: 1px solid var(--bd); box-shadow: var(--dialog-shadow); }
	.win.front { box-shadow: var(--popover-shadow); border-color: var(--pa); }
	.win.max { border-radius: 0; }
	/* Minimized: into its button on the rail, then hidden. */
	.win:focus { outline: none; } /* its controls show the focus */
	.win { transition: transform 0.22s ease-out, opacity 0.22s ease-out, visibility 0s; }
	.win.min { visibility: hidden; pointer-events: none; opacity: 0; transform: translate(var(--rx), var(--ry)) scale(0.1); transition: transform 0.22s ease-in, opacity 0.22s ease-in, visibility 0s 0.22s; }
	.win.gliding { transition: left 0.2s ease-out, top 0.2s ease-out, width 0.2s ease-out, height 0.2s ease-out, border-radius 0.2s ease-out; }
	.win.striped { border-top: 3px solid var(--wc); }
	.title { display: grid; grid-template-columns: 1fr auto 1fr; align-items: center; height: 40px; background: var(--glass-bar, var(--popover)); border-bottom: 1px solid var(--bd); cursor: default; user-select: none; touch-action: none; flex: none; }
	.tl { display: flex; align-items: center; gap: 8px; padding-left: 12px; min-width: 0; }
	.tc { display: flex; align-items: center; gap: 8px; min-width: 0; }
	.tr { display: flex; justify-content: flex-end; padding-right: 4px; }
	.ti { display: grid; place-items: center; width: 22px; height: 22px; border-radius: 7px; background: var(--ac); color: var(--on); flex: none; }
	.tt { font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
	.wchip { display: inline-flex; align-items: center; gap: 6px; height: 22px; font-size: 12px; color: var(--t2); white-space: nowrap; overflow: hidden; }
	.striped .wchip { padding: 0 8px; border-radius: 6px; background: color-mix(in srgb, var(--wc) 18%, transparent); color: var(--tx); }
	.wb { display: grid; place-items: center; width: 34px; height: 30px; padding: 0; border: 0; border-radius: 8px; background: none; color: var(--t2); cursor: pointer; }
	.wb:hover { background: var(--sb); color: var(--tx); }
	.wb.x:hover { background: var(--er); color: var(--on-er); }
	.wbody { flex: 1; min-height: 0; display: flex; }
	.side { flex: none; width: 188px; box-sizing: border-box; padding: 10px 8px; display: flex; flex-direction: column; gap: 2px; overflow: auto; border-right: 1px solid var(--bd); background: var(--glass-fill, var(--popover)); }
	.sg { padding: 10px 10px 4px; }
	.si { display: flex; align-items: center; gap: 10px; min-height: 38px; padding: 0 10px; border: 0; border-radius: 10px; background: none; color: var(--t2); font: inherit; font-weight: 500; text-align: left; cursor: pointer; }
	.si:hover { background: var(--sb); color: var(--tx); }
	.si.on { background: var(--as); color: var(--at); }
	.si:focus-visible { outline: 2px solid var(--ac); }
	.si svg { flex: none; }
	.content { flex: 1; min-width: 0; min-height: 0; position: relative; }
	.content iframe { position: absolute; inset: 0; width: 100%; height: 100%; border: 0; background: transparent; }
	/* Other sites' pages may paint nothing: they keep a solid ground. */
	.content iframe.web { background: var(--bg); }
	.moving iframe { pointer-events: none; }
	.moving { user-select: none; }
	.wait { padding: 24px; margin: 0; }
	.newtab { position: absolute; right: 10px; bottom: 8px; padding: 4px 8px; border-radius: 6px; background: var(--popover); border: 1px solid var(--bd); }
	/* Control panel › All settings */
	.tiles { position: absolute; inset: 0; overflow: auto; padding: 20px 24px; display: grid; grid-template-columns: repeat(auto-fill, minmax(260px, 1fr)); gap: 12px; align-content: start; background: var(--glass-fill, var(--popover)); }
	.tilebtn { display: flex; align-items: center; gap: 14px; padding: 14px 16px; border: 1px solid var(--bd); border-radius: 12px; background: var(--sf); color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.tilebtn:hover { border-color: var(--ac); }
	.tilebtn > span:last-child { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
	.tico { display: grid; place-items: center; width: 40px; height: 40px; border-radius: 12px; background: var(--as); color: var(--at); flex: none; }
	/* Resize from any edge (6 px inside it) or corner (14 px), not just
	   bottom right; the window clips anything outside its edges. */
	.rs { position: absolute; z-index: 2; touch-action: none; }
	.rs-n, .rs-s { left: 14px; right: 14px; height: 6px; cursor: ns-resize; }
	.rs-n { top: 0; }
	.rs-s { bottom: 0; }
	.rs-e, .rs-w { top: 14px; bottom: 14px; width: 6px; cursor: ew-resize; }
	.rs-e { right: 0; }
	.rs-w { left: 0; }
	.rs-nw, .rs-ne, .rs-sw, .rs-se { width: 14px; height: 14px; }
	.rs-nw { top: 0; left: 0; cursor: nwse-resize; }
	.rs-ne { top: 0; right: 0; cursor: nesw-resize; }
	.rs-sw { bottom: 0; left: 0; cursor: nesw-resize; }
	.rs-se { bottom: 0; right: 0; cursor: nwse-resize; }
	.snap { position: absolute; z-index: 4500; box-sizing: border-box; border-radius: 12px; border: 2px solid var(--ac); background: var(--as); pointer-events: none; }

	.settings { position: absolute; inset: 0; overflow: auto; padding: 18px 22px; display: flex; flex-direction: column; gap: 10px; background: var(--glass-fill, var(--popover)); }
	.settings h2 { margin-top: 6px; }
	.settings p { margin: 0; }
	.sw { display: flex; flex-wrap: wrap; gap: 8px; }
	.sw button { display: flex; flex-direction: column; align-items: center; gap: 4px; padding: 6px; border-radius: 10px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; cursor: pointer; min-width: 74px; }
	.sw button.on { border-color: var(--ac); background: var(--as); }
	.dotsw { width: 28px; height: 28px; border-radius: 50%; }
	.thumb { position: relative; width: 64px; height: 40px; border-radius: 6px; border: 1px solid var(--bd); background: var(--bg); overflow: hidden; }
	.thumb.mine { display: grid; place-items: center; color: var(--mu); background-size: cover; background-position: center; border-style: dashed; }
	.thumb.mine.set { border-style: solid; }
	.drop { display: flex; flex-direction: column; gap: 10px; padding: 12px; border: 1px dashed var(--bd); border-radius: 10px; }
	.drop.over { border-color: var(--ac); background: var(--as); }
	.err-t { color: var(--er); margin: 0; }
	.drop input[type='range'] { width: 180px; accent-color: var(--ac); }
	.thumb.wp-theme { background: radial-gradient(circle at 25% 30%, color-mix(in srgb, var(--glow-1) calc(var(--wglow) * 200%), transparent), transparent 60%), radial-gradient(circle at 80% 70%, color-mix(in srgb, var(--glow-2) calc(var(--wglow) * 200%), transparent), transparent 60%), var(--bg); }
	.thumb.wp-soft { background: radial-gradient(circle at 30% 40%, color-mix(in srgb, var(--glow-1) calc(var(--wglow) * 110%), transparent), transparent 70%), radial-gradient(circle at 75% 70%, color-mix(in srgb, var(--glow-2) calc(var(--wglow) * 110%), transparent), transparent 70%), var(--bg); }
	.thumb.wp-contours { background: repeating-radial-gradient(circle at 30% 110%, transparent 0 6px, var(--wline) 6px 7px), var(--bg); }
	.thumb.wp-dots { background: radial-gradient(var(--wdot) 1px, transparent 1.3px) 0 0 / 8px 8px, var(--bg); }
	.thumb.wp-grid { background: linear-gradient(var(--wline) 1px, transparent 1px) 0 0 / 10px 10px, linear-gradient(90deg, var(--wline) 1px, transparent 1px) 0 0 / 10px 10px, var(--bg); }
	.seg { display: inline-flex; gap: 4px; padding: 0; background: none; align-self: flex-start; }
	.seg button { padding: 6px 14px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; cursor: pointer; }
	.seg button.on { background: var(--as); color: var(--at); border-color: var(--ac); }
	.ck { display: flex; align-items: center; gap: 8px; }
	.starts { display: grid; grid-template-columns: repeat(auto-fit, minmax(240px, 1fr)); gap: 12px; }
	.start { display: flex; gap: 12px; align-items: flex-start; padding: 12px; border: 1px solid var(--bd); border-radius: 12px; background: var(--sf); cursor: pointer; }
	.start.on { border-color: var(--ac); background: var(--as); box-shadow: inset 0 0 0 1px var(--ac); }
	.start:focus-within { outline: 2px solid var(--ac); outline-offset: 2px; }
	.start input { margin: 3px 0 0; accent-color: var(--ac); flex: none; }
	.sthumb { position: relative; flex: none; width: 80px; height: 50px; border: 1px solid var(--bd); border-radius: 6px; background: var(--bg); overflow: hidden; }
	.sthumb i { position: absolute; left: 0; top: 0; bottom: 0; width: 22px; background: var(--sb); border-right: 1px solid var(--bd); }
	.sthumb.desktop i { left: 4px; top: 5px; bottom: 5px; width: 8px; border: 1px solid var(--bd); border-radius: 4px; }
	.sthumb b { position: absolute; left: 30px; top: 8px; right: 8px; height: 26px; border: 1px solid var(--bd); border-radius: 4px; background: var(--as); }
	.sthumb.desktop b { left: 20px; }
	.stext { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
	.btn { min-height: 34px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 600; cursor: pointer; }


	/* The launcher */
	.scrim { position: absolute; inset: 0; z-index: 4500; background: var(--scrim); }
	.menu { position: absolute; z-index: 5500; top: 16px; left: 92px; width: min(560px, calc(100vw - 108px)); max-height: calc(100vh - 32px); box-sizing: border-box; overflow: auto; padding: 16px; border-radius: 20px; background: var(--popover); border: 1px solid var(--bd); box-shadow: var(--popover-shadow); display: flex; flex-direction: column; gap: 12px; }
	.mh { display: flex; align-items: center; gap: 8px; font-size: 14px; }
	.mk { width: 22px; height: 22px; display: inline-flex; align-items: center; }
	.find { min-height: 44px; padding: 0 14px; border-radius: 12px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; }
	.appgrid { display: grid; grid-template-columns: repeat(auto-fill, minmax(100px, 1fr)); gap: 6px; }
	.app { display: flex; flex-direction: column; align-items: center; gap: 6px; padding: 10px 4px; border-radius: 10px; border: 0; background: none; color: var(--tx); font: inherit; text-align: center; cursor: pointer; }
	.app:hover, .app:focus-visible { background: var(--sb); text-decoration: none; }
	.tile { width: 52px; height: 52px; border-radius: 15px; display: grid; place-items: center; background: var(--ac); color: var(--on); }
	.tile.link { background: var(--sb); color: var(--tx); border: 1px solid var(--bd); box-sizing: border-box; font-size: 18px; font-weight: 700; }
	.tile img { width: 70%; height: 70%; object-fit: contain; }
	.secs { display: flex; flex-direction: column; }
	.mf { display: flex; align-items: center; gap: 4px; padding-top: 8px; border-top: 1px solid var(--bd); }

	/* The desktop arrives: the rail from the left, the widgets from the right. */
	.rail { animation: from-left 0.3s ease-out backwards; }
	.col { animation: from-right 0.3s ease-out backwards; }
	.photo { animation: appear 0.4s ease-out backwards; }
	.snap { animation: appear 0.12s ease-out backwards; transition: left 0.15s ease-out, top 0.15s ease-out, width 0.15s ease-out, height 0.15s ease-out; }
	.settings, .tiles { animation: appear 0.2s ease-out backwards; }
	.app { animation: rise 0.2s ease-out backwards; animation-delay: calc(var(--i, 0) * 18ms); }
	@keyframes from-left { from { opacity: 0; transform: translateX(-24px); } }
	@keyframes from-right { from { opacity: 0; transform: translateX(24px); } }
	@keyframes rise { from { opacity: 0; transform: translateY(8px); } }
	@keyframes appear { from { opacity: 0; } }
	.rb > svg, .av, .app .tile { transition: transform 0.12s ease-out; }
	.rb:active > svg, .rb:active .av, .app:active .tile { transform: scale(0.88); }
	.pi:disabled { color: var(--mu); cursor: not-allowed; }
	button.pi:disabled:hover { background: none; }

	.narrow { display: none; }
	@media (max-height: 800px) { .meters { display: none; } }
	@media (max-width: 760px) {
		.narrow { display: block; position: absolute; z-index: 9000; inset: 60px 16px auto; }
		.rail, .home, .win, .col { display: none; }
	}
	@media (prefers-reduced-motion: reduce) {
		.tip, .win, .win.min, .win.gliding, .snap, .rb > svg, .av, .app .tile { transition: none; }
		.rail, .col, .photo, .snap, .settings, .tiles, .app { animation: none; }
		.rb:active > svg, .rb:active .av, .app:active .tile { transform: none; }
	}
	/* Reduce transparency (a browser or system setting): solid windows and rail. */
	@media (prefers-reduced-transparency: reduce) {
		.win { background: var(--bg); -webkit-backdrop-filter: none; backdrop-filter: none; }
		.win .title, .settings, .side, .tiles { background: var(--popover); }
		.rail { background: var(--popover); -webkit-backdrop-filter: none; backdrop-filter: none; }
	}
</style>
