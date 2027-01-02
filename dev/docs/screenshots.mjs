// Takes the screenshots used in docs/ from a running Packrat (the dev VM).
// Needs Node 22+ and Chromium; no npm packages.
//
//   PACKRAT_URL=https://192.168.122.55:8484 PACKRAT_PASS=… node dev/docs/screenshots.mjs [name…]
//
// make docs-screenshots sets both for the dev VM (the password make vm-deploy
// keeps in ~/.cache/packrat/vm/admin-pass).
//
// Each shot: a page, a theme, a viewport and optional steps. Pass names to
// take only some. Images go to docs/images/<name>.png.
import { spawn } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { randomBytes } from 'node:crypto';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const URL = process.env.PACKRAT_URL || 'https://192.168.122.55:8484';
const USER = process.env.PACKRAT_USER || 'admin';
const PASS = process.env.PACKRAT_PASS || '';
const OUT = process.env.PACKRAT_SHOTS_OUT || join(dirname(fileURLToPath(import.meta.url)), '../../docs/images');
const PORT = 9400 + Math.floor(Math.random() * 400);

const desk = [1440, 900, false], phone = [390, 844, true];
// click(text): click the first button/link whose text contains text.
const click = (t) => `[...document.querySelectorAll('button,a')].find(e => e.textContent.includes(${JSON.stringify(t)}))?.click()`;
// clickExact(text): click the first button whose whole text is text.
const clickExact = (t) => `[...document.querySelectorAll('button')].find(e => e.textContent.trim() === ${JSON.stringify(t)})?.click()`;
// newPlan(n): Backups' New plan button, then the nth kind.
// pickRepo(name): pick a repository under a new plan's Where it goes (Phase 13).
const pickRepo = (name) => `[...document.querySelectorAll('.repos button')].find((b) => b.textContent.includes(${JSON.stringify(name)}))?.click()`;
const newPlan = (n) => [clickExact('New plan'), 'new Promise((r) => setTimeout(r, 300))', `document.querySelector('.kinds button:nth-child(${n})')?.click()`, 'new Promise((r) => setTimeout(r, 500))'];
// type(selector, text): fill an input the way a person would.
const type = (sel, t) => `(() => { const i = document.querySelector(${JSON.stringify(sel)}); i.value = ${JSON.stringify(t)}; i.dispatchEvent(new Event('input', { bubbles: true })); })()`;
// beszelField(label, text): fill a field of the Beszel agent's form.
const beszelField = (l, v) => `(() => { const i = [...document.querySelectorAll('.bz .field')].find((e) => e.textContent.trim().startsWith(${JSON.stringify(l)})).querySelector('input'); i.value = ${JSON.stringify(v)}; i.dispatchEvent(new Event('input', { bubbles: true })); })()`;
// btrfsForm: a new replication plan of shelf/photos and shelf/apps.
const btrfsForm = (name, host, folder) => [...newPlan(2), type('input[placeholder="e.g. backup-02"]', name), clickExact('Btrfs subvolumes'), 'new Promise((r) => setTimeout(r, 4000))',
	...['shelf/photos', 'shelf/apps'].map((s) => `[...document.querySelectorAll('.svlist label')].find((l) => l.querySelector('.mono').textContent === '${s}').querySelector('input').click()`),
	...(host ? [clickExact('Another host (SSH)'), 'new Promise((r) => setTimeout(r, 200))', type('input[placeholder="backup-02.lan"]', host)] : []),
	type('input[placeholder="/mnt/cold/vault01"]', folder), 'new Promise((r) => setTimeout(r, 5000))'];
// First-run setup: enter the setup code, or step on from the network step.
const setupCode = [type('.codein', process.env.PACKRAT_SETUP_CODE || ''), click('Check code'), 'new Promise((r) => setTimeout(r, 2500))'];
// Restoring a settings backup (Phase 18): PACKRAT_RESTORE_REPO is the REST
// server's address, PACKRAT_RESTORE_PASS the repository's password.
// waitFor(js, s): until js is true, at most s seconds.
const waitFor = (js, s) => Array.from({ length: Math.ceil(s / 80) }, () => `new Promise((r) => { const t = Date.now(), f = () => (${js}) || Date.now() - t > 80000 ? r() : setTimeout(f, 500); f(); })`);
const labeled = (l, v) => `(() => { const i = [...document.querySelectorAll('.fld')].find((e) => e.textContent.trim().startsWith(${JSON.stringify(l)}))?.querySelector('input'); if (!i) return; i.value = ${JSON.stringify(v)}; i.dispatchEvent(new Event('input', { bubbles: true })); })()`;
const restoreFind = [...waitFor(`!!document.querySelector('input[type=password]')`, 60), labeled('Address', process.env.PACKRAT_RESTORE_REPO || ''), labeled('Repository password', process.env.PACKRAT_RESTORE_PASS || ''), click('Look for backups'), ...waitFor(`!!document.querySelector('input[name=date]')`, 60)];
const linkedAsk = [...setupCode, click('Restore from a backup'), 'new Promise((r) => setTimeout(r, 1500))', clickExact('Linked system'), ...waitFor(`!!document.querySelector('.fld')`, 60),
	labeled('Address', process.env.PACKRAT_LINK_URL || ''), labeled('Link code', process.env.PACKRAT_LINK_CODE || ''), labeled('This NAS’s old name', process.env.PACKRAT_RESTORE_NAME || ''),
	click('Check the system'), ...waitFor(`!!document.querySelector('.note.info[role=status]')`, 60)];
const setupStep = (n) => [`sessionStorage.removeItem('packrat-setup')`, `location.reload()`, 'new Promise((r) => setTimeout(r, 2500))',
	...Array.from({ length: n }, () => [click('Next'), 'new Promise((r) => setTimeout(r, 1200))']).flat()];
// copyTo(place, folder, …items): Files, NASPool's old-nas-import, items
// picked and Copy to… open on a folder of place (Phase 16).
const copyTo = (place, folder, ...items) => ['new Promise((r) => setTimeout(r, 1500))', clickExact('old-nas-import'), 'new Promise((r) => setTimeout(r, 800))',
	...items.map((n) => `[...document.querySelectorAll('.rowe')].find((r) => r.querySelector('.ell')?.textContent === ${JSON.stringify(n)})?.querySelector('input')?.click()`), clickExact('Copy to…'),
	`(() => { const s = document.querySelector('.cp select'); s.value = ${JSON.stringify(place)}; s.dispatchEvent(new Event('change', { bubbles: true })); })()`, 'new Promise((r) => setTimeout(r, 800))',
	...(folder ? [`[...document.querySelectorAll('.cp .fold')].find((b) => b.textContent.trim() === ${JSON.stringify(folder)})?.click()`, 'new Promise((r) => setTimeout(r, 800))'] : [])];
// The same disks in a known case, which is drawn as the case: its bays
// filled in name order, group by group.
const ENCLOSURE_CASE = (id) => `Promise.all(['/api/v1/disks', '/api/v1/enclosure/models'].map((u) => fetch(u, { headers: { 'X-Packrat': '1' } }).then((r) => r.json()))).then(([{ disks }, { models }]) => {
	const ds = disks.filter((d) => !d.system).sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
	const e = models.find((m) => m.id === '${id}').enclosure;
	for (const g of e.groups) for (const s of g.slots) s.disk = ds.shift()?.by_id ?? '';
	return fetch('/api/v1/enclosure', { method: 'POST', headers: { 'X-Packrat': '1', 'Content-Type': 'application/json' }, body: JSON.stringify(e) });
}).then(() => location.reload())`;
// A 10-inch rack you build (owner, 2026-12-19): laid out on the VM, its
// bays filled with the VM's data disks in name order, then saved.
const ENCLOSURE_RACK = (rack) => `Promise.all([fetch('/api/v1/disks', { headers: { 'X-Packrat': '1' } }).then((r) => r.json()),
	fetch('/api/v1/enclosure/rack', { method: 'POST', headers: { 'X-Packrat': '1', 'Content-Type': 'application/json' }, body: ${JSON.stringify(JSON.stringify(rack))} }).then((r) => r.json())]).then(([{ disks }, { enclosure: e }]) => {
	const ds = disks.filter((d) => !d.system).sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
	for (const g of e.groups) for (const s of g.slots) s.disk = ds.shift()?.by_id ?? '';
	return fetch('/api/v1/enclosure', { method: 'POST', headers: { 'X-Packrat': '1', 'Content-Type': 'application/json' }, body: JSON.stringify(e) });
}).then(() => location.reload())`;
// The owner's rack: the KWS Rack v2, 6U; and one of each module, 12U.
const OWNER_RACK = { units: 6, modules: [{ kind: 'itx' }, { kind: 'vent' }, { kind: 'ssd4' }, { kind: 'ssd4' }, { kind: 'plate', text: 'NASSD' }] };
const MIXED_RACK = { units: 12, modules: [{ kind: 'hdd8' }, { kind: 'combo2', mirror: true }, { kind: 'ssd10', bays: 9 }, { kind: 'psu' }, { kind: 'combo1' }, { kind: 'custom', units: 2, groups: [{ bays: 5, size: '2.5', standing: true, rows: 1 }, { bays: 2, size: '3.5', rows: 2 }] }] };

// pickOption: in the first list that has this value, pick it.
const pickOption = (v) => `(() => { const s = [...document.querySelectorAll('select')].find((x) => [...x.options].some((o) => o.value === '${v}')); s.value = '${v}'; s.dispatchEvent(new Event('change', { bubbles: true })); })()`;
// caseShot: the enclosure card of a known case, a bay picked.
const caseShot = (name, id, pick) => ({ name, path: '/storage/disks', size: desk, theme: 'aurora', clip: '#enc-h', steps: [ENCLOSURE_CASE(id), 'new Promise((r) => setTimeout(r, 3500))', `document.querySelectorAll('.case button.bay')[${pick}]?.click()`, 'new Promise((r) => setTimeout(r, 600))'] });

// poolPick: in the pool builder, pick an engine and disks, then go to Disks.
const poolPick = (engine, disks) => ['new Promise((r) => setTimeout(r, 1500))', click(engine), click('Continue to disks'), 'new Promise((r) => setTimeout(r, 500))',
	...disks.map((d) => `document.getElementById('pk-${d}').click()`), 'new Promise((r) => setTimeout(r, 500))'];
// The admin's desktop for the desktop shots (owner, 2026-12-15): each saves
// it first, so a shot doesn't depend on what a test left on the VM. home:
// both (icons and the widget column) or icons.
const DESK = (home, enclosure) => `fetch('/api/v1/me/desktop', { method: 'POST', headers: { 'X-Packrat': '1', 'Content-Type': 'application/json' }, body: JSON.stringify(${JSON.stringify({
	home, enclosure, show_apps: true, show_shortcuts: true, icon_size: 'm', arrange: 'grid', icon_order: [], icon_hidden: [], icon_pos: {},
	wallpaper: 'theme', wallpaper_fit: 'fill', wallpaper_dim: 20, dock: 'bottom', dock_autohide: true, dock_magnify: true,
	pinned: ['files', 'storage', 'backups', 'docker', 'control', 'monitor'], shortcuts: [],
	widgets: [['health', 0, 0, 9, 2], ['clock', 9, 0, 3, 2], ['cpu', 0, 2, 3, 2], ['memory', 3, 2, 3, 2], ['network', 6, 2, 3, 2], ['updates', 9, 2, 3, 2],
		['maintenance', 0, 4, 6, 3], ['backups', 6, 4, 6, 3], ['syncs', 0, 7, 4, 3], ['remote', 4, 7, 4, 3], ['certs', 8, 7, 4, 3]].map(([type, x, y, w, h], i) => ({ id: 'w' + (i + 1), type, x, y, w, h }))
})}) }).then(() => { localStorage.removeItem('packrat-desktop'); location.reload(); })`;
const deskSteps = (home) => [DESK(home), 'new Promise((r) => setTimeout(r, 4500))'];

// An enclosure for the Disks shots: the VM's data disks in name order.
const ENCLOSURE = `fetch('/api/v1/disks', { headers: { 'X-Packrat': '1' } }).then((r) => r.json()).then(({ disks }) => {
	const ds = disks.filter((d) => !d.system).sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
	const slots = (list, n, word, from) => Array.from({ length: Math.max(n, list.length) }, (_, i) => ({ label: word + ' ' + (from + i), disk: list[i]?.by_id ?? '' }));
	const groups = [{ label: 'Front', columns: 8, slots: slots(ds.slice(0, 15), 16, 'Bay', 1) }];
	if (ds.length > 15) groups.push({ label: 'Shelf', columns: 8, slots: slots(ds.slice(15), 0, 'Shelf', 1) });
	return fetch('/api/v1/enclosure', { method: 'POST', headers: { 'X-Packrat': '1', 'Content-Type': 'application/json' }, body: JSON.stringify({ name: 'A layout of my own', groups }) });
}).then(() => location.reload())`;

// the stack docker-move* moves
const MOVE = `/docker/move?stack=${process.env.PACKRAT_MOVE_STACK || 'notes'}`;
const SHOTS = [
	{ name: 'login', path: '/login', size: desk, theme: 'aurora', loggedOut: true },
	{ name: 'overview', path: '/', size: desk, theme: 'aurora' },
	{ name: 'overview-light', path: '/', size: desk, theme: 'light' },
	// The desktop (owner, 2026-12-14; docs/desktop.md, Screenshots): the admin's
	// desktop as saved on the VM; desktop-share as a share user (extra: take it
	// with PACKRAT_USER=robin and robin's password)
	{ name: 'desktop', path: '/desktop', size: desk, theme: 'aurora', steps: deskSteps('both') },
	{ name: 'desktop-enclosure', path: '/desktop', size: desk, theme: 'aurora', steps: [
		ENCLOSURE_CASE('supermicro-sc846'), 'new Promise((r) => setTimeout(r, 2500))',
		DESK('both', { size: 96, opacity: 88 }), 'new Promise((r) => setTimeout(r, 5500))',
		`document.querySelector('.home button.bay').click()`
	] },
	// The launcher, searching: apps and the screens inside them
	{ name: 'desktop-launcher', path: '/desktop', size: desk, theme: 'aurora', steps: [...deskSteps('both'), `document.querySelector('.rail [aria-label="Launcher"]').click()`, 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'desktop-widgets-edit', path: '/desktop', size: desk, theme: 'aurora', steps: [...deskSteps('both'), `[...document.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Edit widgets').click()`, 'new Promise((r) => setTimeout(r, 2500))'] },
	// Control panel: its screens in the window's side list
	{ name: 'desktop-widgets-drag', path: '/desktop', size: desk, theme: 'aurora', steps: [...deskSteps('both'), 'new Promise((r) => setTimeout(r, 4000))', `(() => { const tile = (n) => document.querySelector('.col .w[aria-label="' + n + '"]'); const h = tile('CPU').querySelector('.wh'), r = h.getBoundingClientRect(), to = document.querySelectorAll('.col .lane')[1].getBoundingClientRect(); const o = { bubbles: true, button: 0, buttons: 1, pointerId: 1 }; const x = r.x + 120, y = r.y + 20; h.dispatchEvent(new PointerEvent('pointerdown', { ...o, clientX: x, clientY: y })); for (let i = 1; i <= 10; i++) window.dispatchEvent(new PointerEvent('pointermove', { ...o, clientX: x + (to.x - r.x - 40) * i / 10, clientY: y + (to.y + 26 - r.y) * i / 10 })); })()`, 'new Promise((r) => setTimeout(r, 500))'] },
	{ name: 'desktop-control', path: '/desktop', size: desk, theme: 'aurora', steps: [...deskSteps('both'), `document.querySelectorAll('.win .wb.x').forEach((b) => b.click())`, `[...document.querySelectorAll('.rail .item')].find((b) => b.getAttribute('aria-label').startsWith('Control panel')).click()`, 'new Promise((r) => setTimeout(r, 2500))'] },
	// Snapping: Storage's title dragged to the right edge, the outline shown
	{ name: 'desktop-snap', path: '/desktop', size: desk, theme: 'aurora', steps: [...deskSteps('both'), `document.querySelectorAll('.win .wb.x').forEach((b) => b.click())`, `[...document.querySelectorAll('.rail .item')].find((b) => b.getAttribute('aria-label').startsWith('Storage')).click()`, 'new Promise((r) => setTimeout(r, 4000))', `(() => { const t = document.querySelector('.win:not(.min) .title').getBoundingClientRect(); const o = { bubbles: true, button: 0, buttons: 1, pointerId: 1 }; document.querySelector('.win:not(.min) .title').dispatchEvent(new PointerEvent('pointerdown', { ...o, clientX: t.x + 300, clientY: t.y + 15 })); for (let i = 1; i <= 10; i++) window.dispatchEvent(new PointerEvent('pointermove', { ...o, clientX: t.x + 300 + (1436 - t.x - 300) * i / 10, clientY: t.y + 15 + 40 * i / 10 })); })()`, 'new Promise((r) => setTimeout(r, 800))'] },
	{ name: 'desktop-menu', path: '/desktop', size: desk, theme: 'aurora', steps: [...deskSteps('both'), `document.querySelector('.icons').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, clientX: 700, clientY: 360 }))`, 'new Promise((r) => setTimeout(r, 1200))'] },
	// Start on the desktop (owner, 2026-12-21): the top of Desktop settings, The desktop picked. desktop-settings, next, saves the desktop again without it.
	{ name: 'desktop-start', path: '/desktop', size: desk, theme: 'aurora', steps: [...deskSteps('both'), `document.querySelector('[aria-label="Account and desktop settings"]').click()`, 'new Promise((r) => setTimeout(r, 1200))', `[...document.querySelectorAll('button')].find(b => b.textContent.trim() === 'Desktop settings').click()`, 'new Promise((r) => setTimeout(r, 1500))', `document.querySelector('.starts input[value=desktop]').click()`, 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'desktop-settings', path: '/desktop', size: desk, theme: 'aurora', steps: [...deskSteps('both'), `document.querySelectorAll('.win .wb.x').forEach((b) => b.click())`, 'new Promise((r) => setTimeout(r, 500))', `document.querySelector('[aria-label="Account and desktop settings"]').click()`, 'new Promise((r) => setTimeout(r, 1200))', `[...document.querySelectorAll('button')].find(b => b.textContent.trim() === 'Desktop settings').click()`, 'new Promise((r) => setTimeout(r, 1500))', `(() => { const h = [...document.querySelectorAll('.settings h2')].find((x) => x.textContent.startsWith('Saved on')); let p = h.parentElement; while (p && p.scrollHeight <= p.clientHeight) p = p.parentElement; p.scrollTop = h.offsetTop - p.offsetTop - 140; })()`, 'new Promise((r) => setTimeout(r, 800))'] },
	// Glass windows (owner, 2026-12-15): close what desktop-settings left open, then Storage over the wallpaper.
	{ name: 'desktop-glass', path: '/desktop', size: desk, theme: 'aurora', steps: [...deskSteps('both'), `document.querySelectorAll('.win .wb.x').forEach((b) => b.click())`, 'new Promise((r) => setTimeout(r, 500))', `[...document.querySelectorAll('.rail .item')].find((b) => b.getAttribute('aria-label').startsWith('Storage')).click()`, 'new Promise((r) => setTimeout(r, 5000))'] },
	{ name: 'desktop-share', extra: true, path: '/desktop', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 4000))'] },
	// Linked systems (owner, 2026-12-14; docs/systems.md, Screenshots): extra,
	// they need a second Packrat linked (the Debian dev VM as vault-deb).
	// systems-window wants the link watch only (pkr systems set vault-deb
	// --access watch); systems-link is taken on the other VM, with a fresh code.
	{ name: 'systems-menu', extra: true, path: '/desktop', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 4000))', `document.querySelector('.sysbtn').click()`, 'new Promise((r) => setTimeout(r, 1200))'] },
	{ name: 'systems-window', extra: true, path: '/desktop', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 4000))', `document.querySelector('.sysbtn').click()`, 'new Promise((r) => setTimeout(r, 800))', `document.querySelector('.lk .la').click()`, 'new Promise((r) => setTimeout(r, 5000))'] },
	{ name: 'systems-alerts', extra: true, path: '/desktop', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 4000))', `document.querySelector('[aria-label^="Notifications,"]').click()`, 'new Promise((r) => setTimeout(r, 3500))'] },
	{ name: 'systems', extra: true, path: '/system?show=systems', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3500))'] },
	{ name: 'systems-link', extra: true, path: '/system?show=systems&link=1', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 3000))', `(() => { const set = (sel, v) => { const i = document.querySelector(sel); i.value = v; i.dispatchEvent(new Event('input', { bubbles: true })); }; set('.dialog input[placeholder^="https"]', ${JSON.stringify(process.env.PACKRAT_LINK_URL ?? '')}); set('.dialog input[placeholder^="K7QD"]', ${JSON.stringify(process.env.PACKRAT_LINK_CODE ?? '')}); })()`, `document.querySelector('.dialog .primary').click()`, 'new Promise((r) => setTimeout(r, 3000))'] },
	// Overview › Apps (owner, 2026-12-13): needs apps on the VM (docs/apps.md, Screenshots)
	{ name: 'apps-add', path: '/', size: desk, theme: 'aurora', steps: [clickExact('Add from Docker'), 'new Promise((r) => setTimeout(r, 4000))', `document.querySelector('[aria-label="Add whoami-whoami-1"]')?.click()`, type('.pickgroup input', 'Tools'), 'new Promise((r) => setTimeout(r, 300))'] },
	// apps-shortcut: the reverse proxy's nas.lan picked, filling in the address and name
	{ name: 'apps-shortcut', path: '/', size: desk, theme: 'aurora', steps: [clickExact('Add shortcut'), 'new Promise((r) => setTimeout(r, 400))', `(() => { const s = [...document.querySelectorAll('.dialog select')].pop(); if (!s || !s.options[1]) return; s.value = 'nested-parent'; s.dispatchEvent(new Event('change', { bubbles: true })); })()`, 'new Promise((r) => setTimeout(r, 400))'] },
	{ name: 'apps-edit-layout', path: '/', size: desk, theme: 'aurora', steps: [clickExact('Edit layout'), 'new Promise((r) => setTimeout(r, 400))'] },
	{ name: 'apps-edit', path: '/', size: desk, theme: 'aurora', steps: [clickExact('Edit layout'), 'new Promise((r) => setTimeout(r, 300))', `document.querySelector('.ed .link').click()`, 'new Promise((r) => setTimeout(r, 400))'] },
	{ name: 'theme-picker', path: '/', size: desk, theme: 'ocean', steps: [`document.querySelector('.themebtn').click()`] },
	{ name: 'read-only-dialog', path: '/', size: desk, theme: 'aurora', steps: [click('Switch to managing')] },
	// password-dialog: Change your password, from the key button beside Log out (owner 2026-12-11)
	{ name: 'password-dialog', path: '/', size: desk, theme: 'aurora', steps: [`document.querySelector('[aria-label="Change password"]').click()`, 'new Promise((r) => setTimeout(r, 400))'] },
	{ name: 'storage', path: '/storage', size: desk, theme: 'aurora' },
	// Running mdadm arrays that aren't mounted (Phase 15): needs two on the VM, "archive" managed and one unmanaged.
	{ name: 'storage-not-mounted', path: '/storage', size: desk, theme: 'aurora' },
	{ name: 'import-mount-array', path: '/storage', size: desk, theme: 'aurora', full: true, steps: [click('Adopt and mount…'), 'new Promise((r) => setTimeout(r, 2500))', type('.fields input', 'photos'), 'new Promise((r) => setTimeout(r, 1500))'] },
	// One pool for Btrfs on an array (Phase 15): needs "archive", with a block a scrub couldn't repair, and "photos", also recorded as "photos-fs".
	{ name: 'storage-btrfs-array', path: '/storage', size: desk, theme: 'aurora', steps: [`[...document.querySelectorAll('article.pool')].find((e) => e.querySelector('h3').textContent === 'archive').scrollIntoView({ block: 'center' })`] },
	{ name: 'import-merge', path: '/storage/import?pool=mdadm-md127', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'disk', path: '/storage/disks/sdb', size: desk, theme: 'aurora' },
	// Storage › Disks (owner, 2026-12-17): the enclosure is saved first (16
	// bays in front, the rest on a shelf), so the shot shows disks in bays.
	// The first layout, from a known case: the enclosure is removed first
	// spin-down-*: the dev VM's disks on SATA and a smartctl that lets them "sleep"
	// (dev/vm/scenarios/sleeping-disks.sh), managing mode, mediaPool's disks spun down
	{ name: 'spin-down-pool', extra: true, path: '/storage', size: desk, theme: 'aurora', clip: 'section[aria-label="Spin-down of mediaPool"]', within: 'article',
		steps: ['new Promise((r) => setTimeout(r, 2500))', `document.querySelector('section[aria-label="Spin-down of mediaPool"] .btn').click()`, 'new Promise((r) => setTimeout(r, 300))', `[...document.querySelectorAll('.time')].find((b) => b.textContent === 'After 20 min').click()`, 'new Promise((r) => setTimeout(r, 300))'] },
	{ name: 'spin-down-asleep', extra: true, path: '/storage', size: desk, theme: 'aurora', clip: 'section[aria-label="Spin-down of mediaPool"]', within: 'article', steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'spin-down-disk', extra: true, path: `/storage/disks/${process.env.PACKRAT_DISK || 'sdj'}`, size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	// spin-down-new-pool: after snapraid-reinstall.sh too (no array on the system), blank disks new1-new3 picked, the box ticked
	{ name: 'spin-down-new-pool', extra: true, path: '/storage/new', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('SnapRAID + mergerfs'), 'new Promise((r) => setTimeout(r, 300))', `document.querySelector('.actions .primary').click()`, 'new Promise((r) => setTimeout(r, 800))',
			`[...document.querySelectorAll('input[id^=pk-]')].filter((i) => !i.disabled && /blank/i.test(i.closest('tr').textContent)).slice(0, 3).forEach((i) => i.click())`, 'new Promise((r) => setTimeout(r, 500))', `document.querySelector('.actions .primary').click()`, 'new Promise((r) => setTimeout(r, 2000))',
			`document.querySelector('.spin .tick input').click()`, 'new Promise((r) => setTimeout(r, 2500))'] },
	// spin-down-waking: one disk woken more than 12 times (a read every time it's asleep)
	{ name: 'spin-down-waking', extra: true, path: '/storage', size: desk, theme: 'aurora', clip: 'section[aria-label="Spin-down of mediaPool"]', within: 'article', steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'storage-disks-new', path: '/storage/disks', size: desk, theme: 'aurora', steps: [`fetch('/api/v1/enclosure/clear', { method: 'POST', headers: { 'X-Packrat': '1' } }).then(() => location.reload())`, 'new Promise((r) => setTimeout(r, 3500))', pickOption('Jonsbo'), 'new Promise((r) => setTimeout(r, 400))', pickOption('jonsbo-n5'), 'new Promise((r) => setTimeout(r, 600))'] },
	{ name: 'storage-disks', path: '/storage/disks', size: desk, theme: 'aurora', full: true, steps: [ENCLOSURE, 'new Promise((r) => setTimeout(r, 3500))', `document.querySelector('button.bay')?.click()`, 'new Promise((r) => setTimeout(r, 600))'] },
	// A known case drawn as the case (owner, 2026-12-18): the N5 on the whole
	// page, then the other Jonsbo cases
	{ name: 'storage-disks-case', path: '/storage/disks', size: desk, theme: 'aurora', full: true, steps: [ENCLOSURE_CASE('jonsbo-n5'), 'new Promise((r) => setTimeout(r, 3500))', `document.querySelectorAll('.case button.bay')[4]?.click()`, 'new Promise((r) => setTimeout(r, 600))'] },
	caseShot('storage-disks-case-n1', 'jonsbo-n1', 1), caseShot('storage-disks-case-n2', 'jonsbo-n2', 2), caseShot('storage-disks-case-n3', 'jonsbo-n3', 3),
	caseShot('storage-disks-case-n4', 'jonsbo-n4', 4), caseShot('storage-disks-case-n6', 'jonsbo-n6', 5),
	// the UGREEN cases (owner, 2026-12-19), one of each kind
	caseShot('storage-disks-case-dxp4800', 'ugreen-dxp4800-plus', 1), caseShot('storage-disks-case-dxp8800', 'ugreen-dxp8800-plus', 5),
	caseShot('storage-disks-case-idx6011', 'ugreen-idx6011', 2), caseShot('storage-disks-case-dh4300', 'ugreen-dh4300-plus', 1),
	// cases to build a NAS in, and 19-inch chassis (owner, 2027-01-01)
	caseShot('storage-disks-case-node804', 'fractal-node-804', 1), caseShot('storage-disks-case-cs381', 'silverstone-cs381', 5),
	caseShot('storage-disks-case-sc846', 'supermicro-sc846', 6), caseShot('storage-disks-case-sc216', 'supermicro-sc216', 3),
	caseShot('storage-disks-case-r720', 'dell-r720-8', 2),
	{ name: 'storage-disks-edit', path: '/storage/disks', size: desk, theme: 'aurora', full: true, steps: [ENCLOSURE, 'new Promise((r) => setTimeout(r, 3500))', clickExact('Edit enclosure'), 'new Promise((r) => setTimeout(r, 800))'] },
	// A 10-inch rack you build (owner, 2026-12-19): the owner's 6U with a
	// bay picked, its builder, and one of each module in 12U
	{ name: 'storage-disks-rack', path: '/storage/disks', size: desk, theme: 'aurora', clip: '#enc-h', steps: [ENCLOSURE_RACK(OWNER_RACK), 'new Promise((r) => setTimeout(r, 3500))', `document.querySelectorAll('.case button.bay')[2]?.click()`, 'new Promise((r) => setTimeout(r, 600))'] },
	{ name: 'storage-disks-rack-edit', path: '/storage/disks', size: desk, theme: 'aurora', full: true, steps: [ENCLOSURE_RACK(OWNER_RACK), 'new Promise((r) => setTimeout(r, 3500))', clickExact('Edit enclosure'), 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'storage-disks-rack-mixed', path: '/storage/disks', size: desk, theme: 'aurora', clip: '#enc-h', steps: [ENCLOSURE_RACK(MIXED_RACK), 'new Promise((r) => setTimeout(r, 3500))', `document.querySelectorAll('.case button.bay')[9]?.click()`, 'new Promise((r) => setTimeout(r, 600))'] },
	{ name: 'import-adopt', path: '/storage/import', size: desk, theme: 'aurora', full: true, steps: [click('NASPool')] },
	{ name: 'import-mdadm', path: '/storage/import', size: desk, theme: 'aurora', full: true, steps: [click('md/fast')] },
	// Btrfs import: fastPool unmounted and not managed (Phase 6)
	{ name: 'import-btrfs', extra: true, path: '/storage/import', size: desk, theme: 'aurora', full: true, steps: [click('fastPool')] },
	// The Overview's memory and network panels (wait for the memory history to fill a little)
	{ name: 'overview-memory', path: '/', size: desk, theme: 'aurora', steps: [`document.querySelector('[aria-controls=mem-panel]').click()`, 'new Promise((r) => setTimeout(r, 2500))', `document.getElementById('mem-panel')?.scrollIntoView({ block: 'end' })`, 'new Promise((r) => setTimeout(r, 300))'] },
	{ name: 'overview-network', path: '/', size: desk, theme: 'aurora', steps: [`document.querySelector('[aria-controls=net-panel]').click()`, 'new Promise((r) => setTimeout(r, 6000))', `document.getElementById('net-panel')?.scrollIntoView({ block: 'end' })`, 'new Promise((r) => setTimeout(r, 300))'] },
	{ name: 'phone-overview', path: '/', size: phone, theme: 'aurora' },
	{ name: 'phone-menu', path: '/', size: phone, theme: 'aurora', steps: [`document.querySelector('.phone-bar .menu').click()`] },
	{ name: 'phone-storage', path: '/storage', size: phone, theme: 'ember' },
	// Extra shots need a dev VM scenario (dev/vm/scenarios/) or change the
	// system: taken only when named, then run make vm-reset.
	//   import-snapraid, import-snapraid-map: snapraid-reinstall.sh --conf-on-disk
	//   storage-locked: zfs-encrypted.sh
	{ name: 'import-snapraid', extra: true, path: '/storage/import', size: desk, theme: 'aurora', full: true,
		steps: [click('Look '), 'new Promise((r) => setTimeout(r, 8000))', click('snapraid')] },
	{ name: 'import-snapraid-map', extra: true, path: '/storage/import', size: desk, theme: 'aurora', full: true,
		steps: [click('Look '), 'new Promise((r) => setTimeout(r, 8000))', click('snapraid'), click('Map by hand'), 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'storage-locked', extra: true, path: '/storage', size: desk, theme: 'aurora', full: true },
	// maintenance, maintenance-running: managed pools with some history (docs/maintenance.md);
	// maintenance-running starts a 100% SnapRAID scrub first (pkr maintenance set … --percent 100)
	{ name: 'maintenance', extra: true, path: '/storage/maintenance', size: desk, theme: 'aurora', full: true },
	// jobs: every kind of job (start a scrub first so one runs)
	{ name: 'jobs', extra: true, path: '/jobs', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	// jobs-job: a finished job picked, with its log (owner 2026-12-09: list and details)
	{ name: 'jobs-job', extra: true, path: '/jobs', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2500))', `[...document.querySelectorAll('.list .item')].find((b) => /^Done ·/.test(b.querySelector('.it > .small')?.textContent ?? ''))?.click()`, 'new Promise((r) => setTimeout(r, 2000))'] },
	// jobs-attention: a job under Needs attention with Dismiss, and one cleared by a later success
	// (on the dev VM: a SnapRAID sync skipped by the delete guard, then one forced)
	{ name: 'jobs-attention', extra: true, path: '/jobs', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'storage-maintenance', extra: true, path: '/storage', size: desk, theme: 'aurora' },
	{ name: 'phone-maintenance', extra: true, path: '/storage/maintenance', size: phone, theme: 'aurora', full: true },
	// notifications*: dev/vm/scenarios/docs-notifications.sh --open-alert (docs/notifications.md,
	// "Screenshots"): the list and the summary; notifications-edit: the ntfy channel picked
	{ name: 'notifications', extra: true, path: '/notifications', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'notifications-edit', extra: true, path: '/notifications?show=ch:ntfy', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'phone-notifications', extra: true, path: '/notifications', size: phone, theme: 'aurora' },
	// overview-kernel: a fake kernel without ZFS installed (docs/kernel-guard.md)
	// the banners open This NAS, under Apps (owner, 2026-12-13)
	{ name: 'overview-kernel', extra: true, path: '/', size: desk, theme: 'aurora', steps: [`document.querySelector('.nas')?.scrollIntoView({ block: 'start' })`, 'new Promise((r) => setTimeout(r, 300))'] },
	// datasets*: the dev VM's NASPool (create/destroy need managing mode)
	// system-updates*: the System page (docs/updates.md, "Screenshots"): updates waiting (the Fedora
	// VM after dev/vm/scenarios/fedora-updates.sh): the list and the summary; the review of System packages
	{ name: 'system-updates', extra: true, path: '/system', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'system-updates-review', extra: true, path: '/system?show=packages', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('Review and install'), 'new Promise((r) => setTimeout(r, 2000))'] },
	// system-tools: Storage tools with some missing (on the dev VM: dnf remove ledmon restic, put back afterwards); installed tools folded: Select all missing, reviewed
	// system-appearance: Appearance, Sand and Atkinson picked (not saved)
	// Shut down (owner, 2026-12-23): the dialog only; it isn't confirmed
	{ name: 'system-shutdown', path: '/system', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 2500))', clickExact('Shut down…'), 'new Promise((r) => setTimeout(r, 800))'] },
	{ name: 'system-appearance', path: '/system?show=appearance', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))', clickExact('Sand'), `[...document.querySelectorAll('.tile.font')].find((b) => b.textContent.includes('Atkinson'))?.click()`, 'new Promise((r) => setTimeout(r, 800))'] },
	{ name: 'system-tools', extra: true, path: '/system?show=tools', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2500))', click('Select all missing'), 'new Promise((r) => setTimeout(r, 300))', `[...document.querySelectorAll('section[aria-labelledby=tl-h] button')].find((b) => b.textContent.startsWith('Review and install'))?.click()`, 'new Promise((r) => setTimeout(r, 2500))'] },
	// system-updates-release*: install the release the feed offers (the VM must run an older build)
	{ name: 'system-updates-release-installing', extra: true, path: '/system?show=packrat', size: desk, theme: 'aurora',
		steps: ['new Promise((r) => setTimeout(r, 2000))', click('Install v'), 'new Promise((r) => setTimeout(r, 1500))', click('Install Packrat'), 'new Promise((r) => setTimeout(r, 700))'] },
	// system-updates-release-package: the review on a package install (the VM installed from an
	// older release's .rpm, the test release feed offering a newer one)
	{ name: 'system-updates-release-package', extra: true, path: '/system?show=packrat', size: desk, theme: 'aurora',
		steps: ['new Promise((r) => setTimeout(r, 2000))', click('Install v'), 'new Promise((r) => setTimeout(r, 1500))'] },
	// network-move: the Debian dev VM (DISTRO=debian, baseline: netplan), the move reviewed
	{ name: 'network-move', extra: true, path: '/network?show=move', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('Review the move'), 'new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'phone-system-updates', extra: true, path: '/system', size: phone, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'datasets', path: '/storage/datasets/NASPool', size: desk, theme: 'aurora', full: true, steps: [click('photos')] },
	{ name: 'datasets-create', extra: true, path: '/storage/datasets/NASPool', size: desk, theme: 'aurora', full: true,
		steps: [click('photos'), click('New dataset inside'), `(() => { const i = document.querySelector('.prefix input'); i.value = '2026'; i.dispatchEvent(new Event('input', { bubbles: true })); })()`, click('Photos & media'), 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'datasets-destroy', extra: true, path: '/storage/datasets/NASPool', size: desk, theme: 'aurora', full: true,
		steps: [click('photos'), click('Destroy'), 'new Promise((r) => setTimeout(r, 1500))'] },
	// datasets-destroy-in-use: a share on NASPool/busytest2 and an SMB client with its folder open (docs/datasets.md)
	{ name: 'datasets-destroy-in-use', extra: true, path: '/storage/datasets/NASPool', size: desk, theme: 'aurora', full: true,
		steps: [click('busytest2'), click('Destroy'), 'new Promise((r) => setTimeout(r, 2000))', click('Stop sharing'), 'new Promise((r) => setTimeout(r, 14000))'] },
	// users*: managing mode, after setting up the demo accounts in docs/users.md ("Screenshots")
	{ name: 'users', extra: true, path: '/users', size: desk, theme: 'aurora', full: true, steps: [click('sam')] },
	{ name: 'users-new', extra: true, path: '/users', size: desk, theme: 'aurora', full: true,
		steps: [click('New user'), type('input[placeholder="e.g. sam"]', 'casey'), type('.fields input:not(.mono)', 'Casey Park'),
			`[...document.querySelectorAll('.detail .chip')].find((b) => b.textContent === 'family').click()`,
			`document.querySelector('.check input').click()`, 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'users-adopt', extra: true, path: '/users', size: desk, theme: 'aurora', full: true,
		steps: [`document.querySelector('input[aria-label="Adopt alex"]').click()`, 'new Promise((r) => setTimeout(r, 1500))'] },
	// users-ssh, users-key: after robin's keys in docs/users.md ("Screenshots")
	{ name: 'users-ssh', extra: true, path: '/users', size: desk, theme: 'aurora', full: true, steps: [click('robin')] },
	{ name: 'users-key', extra: true, path: '/users', size: desk, theme: 'aurora', full: true,
		steps: [click('sam'), click('Add key'), type('input[placeholder="e.g. laptop"]', 'nas-backup'),
			`(() => { const t = document.querySelector('textarea'); t.value = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHKfAiFT9xoozDPIDg3xKw3sYD4eo7mFNybwhdCcFUyF backup@offsite'; t.dispatchEvent(new Event('input', { bubbles: true })); })()`,
			click('rsync in one share'), 'new Promise((r) => setTimeout(r, 300))', `document.querySelector('.detail .check input').click()`, 'new Promise((r) => setTimeout(r, 1500))'] },
	// network*: the dev VM's extra ports (dev/vm/add-nics.sh); network with
	// bond0 made of eth1 + eth2, network-bond without it
	// network: the list and the summary, nothing picked (owner 2026-12-12: NetworkSplit.dc.html); the
	// others open their item with ?show= (if:<port>, fw, ts, zt, wg, site:<name>, dd, px, move) or Add…
	{ name: 'network', extra: true, path: '/network', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 6000))'] },
	// network-firewall-lan: firewalld on (pkr firewall on, then keep), an SMB share, Only local networks picked
	{ name: 'network-firewall-lan', extra: true, path: '/network?show=fw', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))', click('Only local networks'), 'new Promise((r) => setTimeout(r, 500))'] },
	// network-tailscale: Tailscale connected (on the dev VM: a test Headscale, see docs/network.md)
	// with the NAS's network shared and approved, and an exit node waiting for approval;
	// network-tailscale-share: the form (Change…)
	{ name: 'network-tailscale', extra: true, path: '/network?show=ts', size: desk, theme: 'aurora', clip: '#ts-h', steps: ['new Promise((r) => setTimeout(r, 3000))'] },
	{ name: 'network-tailscale-share', extra: true, path: '/network?show=ts', size: desk, theme: 'aurora', clip: '.share', steps: ['new Promise((r) => setTimeout(r, 3000))', clickExact('Change…'), 'new Promise((r) => setTimeout(r, 500))'] },
	// network-zerotier: ZeroTier on a network run by the NAS's own controller (dev/vm/scenarios/zerotier-net.sh);
	// network-zerotier-approve: the same, waiting for approval (unapprove, then leave and join again)
	{ name: 'network-zerotier', extra: true, path: '/network?show=zt', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))'] },
	{ name: 'network-zerotier-approve', extra: true, path: '/network?show=zt', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))'] },
	// network-netbird: NetBird connected to a test management server, a peer reached directly
	// (dev/vm/scenarios/netbird.sh); network-netbird-signin: signed out (netbird.sh link), then
	// pkr netbird up --management-url … left waiting, so the panel shows the link
	{ name: 'network-netbird', extra: true, path: '/network?show=nb', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))'] },
	{ name: 'network-netbird-signin', extra: true, path: '/network?show=nb', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))'] },
	// system-beszel: the agent connected to a test hub (dev/vm/scenarios/beszel-hub.sh); system-beszel-plan: the plan to connect
	// (taken before connecting, with made-up values)
	{ name: 'system-beszel', extra: true, path: '/system?show=beszel', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	// system-beszel-outside: an agent installed with Beszel's own script (beszel-agent.service), nothing connected in Packrat
	{ name: 'system-beszel-outside', extra: true, path: '/system?show=beszel', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'system-beszel-plan', extra: true, path: '/system?show=beszel', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2500))', clickExact('Connect to Beszel…'), 'new Promise((r) => setTimeout(r, 300))',
			beszelField('Public key', 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIEx4bXBsZUV4YW1wbGVFeGFtcGxlRXhhbXBsZUV4'), beszelField('Token', 'example-token-0123'), 'new Promise((r) => setTimeout(r, 300))',
			clickExact('Review…'), 'new Promise((r) => setTimeout(r, 2500))'] },
	// network-pangolin: the NAS as site vault-01 of a test Pangolin server (dev/vm/scenarios/pangolin.sh), its API key saved,
	// publishing photos (sign-in on), media (off) and packrat (Packrat's UI, off: flagged); network-pangolin-publish: Publish an app…
	{ name: 'network-pangolin', extra: true, path: '/network?show=pg', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3500))'] },
	{ name: 'network-pangolin-publish', extra: true, path: '/network?show=pg', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 3500))', clickExact('Publish an app…'), 'new Promise((r) => setTimeout(r, 800))',
			`(() => { const s = document.querySelector('#pg-h').closest('section').querySelector('select'); const o = [...s.options].find((x) => x.value.startsWith('proxy:')) ?? [...s.options].find((x) => x.value === 'other'); s.value = o.value; s.dispatchEvent(new Event('change', { bubbles: true })); })()`,
			'new Promise((r) => setTimeout(r, 400))'] },
	// network-pangolin-outside: the same site run by a Newt set up by hand (newt.service with /etc/newt/newt.env, as docs/network.md's
	// Screenshots says), its API key saved: Packrat shows it and offers Take it over…
	{ name: 'network-pangolin-outside', extra: true, path: '/network?show=pg', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3500))'] },
	// network-wireguard: WireGuard set up (endpoint home.example.org, the LAN reachable) with two devices, dynamic DNS off
	// (never take it with dynamic DNS on: it shows the network's real public address)
	{ name: 'network-wireguard', extra: true, path: '/network?show=wg', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))'] },
	// network-wireguard-client: the connection offsite (wg1, to the test site of docs/network.md's Screenshots) connected and kept, firewalld on
	{ name: 'network-wireguard-client', extra: true, path: '/network?show=site:offsite', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))'] },
	// network-wireguard-connect: the review of a second connection, vps, from a pasted config (a throwaway key made here; the plan never shows it)
	{ name: 'network-wireguard-connect', extra: true, path: '/network', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 3000))', clickExact('Add…'), 'new Promise((r) => setTimeout(r, 300))', `document.querySelectorAll('.kinds button')[2].click()`, 'new Promise((r) => setTimeout(r, 1500))', type('input[placeholder="offsite"]', 'vps'),
			type('.sec .form textarea', `[Interface]\nPrivateKey = ${randomBytes(32).toString('base64')}\nAddress = 10.21.0.2/32\n\n[Peer]\nPublicKey = ${randomBytes(32).toString('base64')}\nEndpoint = vps.example.net:51820\nAllowedIPs = 10.21.0.0/24, 10.60.0.0/24\n`),
			`document.querySelector('.sec .form .primary').click()`, 'new Promise((r) => setTimeout(r, 2000))'] },
	// network-firewall-on: firewalld installed but off; the review of turning it on
	{ name: 'network-firewall-on', extra: true, path: '/network?show=fw', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))', click('Turn on the firewall'), 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'network-static', extra: true, path: '/network?show=if:eth0', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('Static'), 'new Promise((r) => setTimeout(r, 300))', type('input[placeholder="192.168.1.20/24"]', '192.168.122.56/24'),
			type('input[placeholder="9.9.9.9, 1.1.1.1"]', '192.168.122.1, 9.9.9.9'), 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'network-bond', extra: true, path: '/network', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2500))', clickExact('Add…'), 'new Promise((r) => setTimeout(r, 300))', `document.querySelectorAll('.kinds button')[0].click()`, 'new Promise((r) => setTimeout(r, 300))',
			`document.querySelectorAll('.ports input')[1].click()`, `document.querySelectorAll('.ports input')[2].click()`, 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'network-vlan', extra: true, path: '/network', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2500))', clickExact('Add…'), 'new Promise((r) => setTimeout(r, 300))', `document.querySelectorAll('.kinds button')[1].click()`, 'new Promise((r) => setTimeout(r, 300))',
			`(() => { const s = [...document.querySelectorAll('select')].find((x) => [...x.options].some((o) => o.value === 'eth2')); s.value = 'eth2'; s.dispatchEvent(new Event('change')); })()`,
			type('input[placeholder="20"]', '20'), click('Static'), 'new Promise((r) => setTimeout(r, 300))', type('input[placeholder="192.168.1.20/24"]', '10.20.0.15/24'), 'new Promise((r) => setTimeout(r, 2500))'] },
	// the reverse proxy on: nas.lan (home only) in front of Packrat, a name
	// proved with DNS (DuckDNS), the DNS provider section
	{ name: 'network-proxy', extra: true, path: '/network?show=px', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))'] },
	// …and the DNS provider form open
	// sign-in in front of apps, as docs/network.md ("Screenshots") says: before it's set up, then a name's own
	{ name: 'network-proxy-signin', extra: true, path: '/network?show=px', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))', `[...document.querySelectorAll('[aria-labelledby=pxs-h] button')].find(e => /Set up|Change/.test(e.textContent))?.click()`, type('[aria-labelledby=pxs-h] input[placeholder^="https://id"]', 'https://id.example.com'), 'new Promise((r) => setTimeout(r, 400))'] },
	{ name: 'network-proxy-rule', extra: true, path: '/network?show=px', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))', `document.querySelector('[aria-label="Edit cameras.example.net"]')?.click()`, 'new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'network-proxy-dns', extra: true, path: '/network?show=px', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))', `[...document.querySelectorAll('.dns button')].find(e => e.textContent.includes('Change'))?.click()`, 'new Promise((r) => setTimeout(r, 400))', `document.querySelector('.dns').scrollIntoView({ block: 'center' })`, 'new Promise((r) => setTimeout(r, 300))'] },
	// sync*: managing mode, the jobs in docs/sync.md ("Screenshots")
	{ name: 'sync', extra: true, path: '/sync?job=laptop', size: desk, theme: 'aurora', full: true },
	// sync-summary: nothing picked (owner 2026-12-09: list and details)
	{ name: 'sync-summary', extra: true, path: '/sync', size: desk, theme: 'aurora', full: true },
	{ name: 'sync-new', extra: true, path: '/sync', size: desk, theme: 'aurora', full: true,
		steps: [click('New rsync job'), type('input[placeholder="e.g. photos-offsite"]', 'photos-offsite'), type('input[placeholder="/NASPool/photos"]', '/NASPool/photos'),
			type('input[placeholder="backup-02.lan"]', '127.0.0.1'), type('input[placeholder="backup"]', 'synctest'), type('input[placeholder="/data/photos"]', '/home/synctest/offsite'),
			'new Promise((r) => setTimeout(r, 3000))'] },
	// sync-new-picker: the folder picker for the folder on this NAS (owner, 2026-12-07)
	{ name: 'sync-new-picker', extra: true, path: '/sync', size: desk, theme: 'aurora', full: true,
		steps: [click('New rsync job'), type('input[placeholder="e.g. photos-offsite"]', 'photos-offsite'), clickExact('Browse…'), 'new Promise((r) => setTimeout(r, 2000))'] },
	// sync-pull-folders: a pull of several folders there (owner, 2026-12-08)
	{ name: 'sync-pull-folders', extra: true, path: '/sync?job=laptop', size: desk, theme: 'aurora', full: true,
		steps: [click('Edit job'), 'new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'sync-phone', extra: true, path: '/sync?job=laptop', size: phone, theme: 'aurora', full: true },
	// backups*: managing mode, the plans in docs/backups.md ("Screenshots")
	{ name: 'backups', extra: true, path: '/backups?plan=hourly', size: desk, theme: 'aurora', full: true },
	// backups-summary: nothing picked (owner 2026-12-09: list and details); backups-choose: the New plan choice
	{ name: 'backups-summary', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true },
	{ name: 'backups-choose', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true, steps: [clickExact('New plan'), 'new Promise((r) => setTimeout(r, 500))'] },
	{ name: 'backups-new', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(1), type('input[placeholder="e.g. hourly"]', 'daily-apps'), clickExact('Daily'),
			`[...document.querySelectorAll('.dslist label')].find((l) => l.textContent.trim() === 'NASPool/apps').querySelector('input').click()`, 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'backups-restic', extra: true, path: '/backups?plan=cloud', size: desk, theme: 'aurora', full: true },
	// backups-restic-new: a new plan picks a repository (Phase 13): cloud
	{ name: 'backups-restic-new', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(3), type('input[placeholder="e.g. offsite"]', 'offsite'),
			...['/NASPool/photos', '/NASPool/documents'].flatMap((d) => [type('input.typed', d), 'new Promise((r) => setTimeout(r, 200))', clickExact('Add'), 'new Promise((r) => setTimeout(r, 200))']),
			pickRepo('cloud'), 'new Promise((r) => setTimeout(r, 2500))'] },
	// backups-apps: stacks in a new plan (Phase 18), after dev/vm/scenarios/docs-apps.sh;
	// the stacks tests left on the VM are hidden
	{ name: 'backups-apps', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(3), type('input[placeholder="e.g. offsite"]', 'apps'), ...waitFor(`[...document.querySelectorAll('.stk')].some((s) => s.textContent.includes('notes') && s.querySelector('.spacer').textContent)`, 60),
			`document.querySelectorAll('.stk').forEach((s) => { if (!['notes', 'tickets', 'player'].includes(s.querySelector('strong').textContent)) s.style.display = 'none'; })`,
			...['notes', 'tickets', 'player'].map((n) => `[...document.querySelectorAll('.stk')].find((s) => s.querySelector('strong').textContent === '${n}').querySelector('input').click()`), 'new Promise((r) => setTimeout(r, 300))',
			`[...document.querySelectorAll('.stk')].find((s) => s.querySelector('strong').textContent === 'tickets').querySelector('.switch').click()`,
			pickRepo('cloud'), `document.querySelectorAll('.repos button').forEach((b) => { if (!/^\\s*(local|cloud|Add a)/.test(b.textContent)) b.style.display = 'none'; })`, 'new Promise((r) => setTimeout(r, 2500))'] },
	// backups-coverage*: what's covered (Phase 18), after dev/vm/scenarios/docs-coverage.sh: team
	// is overdue; the phone shows one with no copy. Repositories only tests use are hidden
	{ name: 'backups-coverage', extra: true, path: '/backups?coverage=1', size: desk, theme: 'aurora', full: true,
		steps: [...waitFor(`[...document.querySelectorAll('.head')].some((b) => /team.*[KMG]iB/s.test(b.textContent))`, 20), `[...document.querySelectorAll('.head')].find((b) => b.querySelector('.mono').textContent === 'team').click()`, `document.querySelectorAll('.dest').forEach((d) => { if (['ao', 'dmg', 'dwf', 'localhost', 'rest', 'rlock'].includes(d.querySelector('.mono').textContent)) d.style.display = 'none'; })`] },
	{ name: 'backups-coverage-phone', extra: true, path: '/backups?coverage=1', size: phone, theme: 'aurora', full: true,
		steps: [...waitFor(`[...document.querySelectorAll('.head')].some((b) => /team.*[KMG]iB/s.test(b.textContent))`, 20), `document.querySelector('.head').click()`, `document.querySelectorAll('.dest').forEach((d) => { if (['ao', 'dmg', 'dwf', 'localhost', 'rest', 'rlock'].includes(d.querySelector('.mono').textContent)) d.style.display = 'none'; })`] },
	// backups-settings*: the backup of this NAS's settings to the linked system vault-deb and the
	// repository local (Phases 18 and 21), after a run: the form, its state, and the sheet with
	// example passwords. What vault-deb shows is in backups-copies
	{ name: 'backups-settings-setup', extra: true, path: '/backups?settings=1', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 3000))', clickExact('Edit'), 'new Promise((r) => setTimeout(r, 500))', `document.querySelectorAll('.place').forEach((l) => { if (!['local', 'cloud', 'vault-deb'].includes(l.querySelector('strong').textContent)) l.style.display = 'none'; })`, 'new Promise((r) => setTimeout(r, 3500))'] },
	{ name: 'backups-settings', extra: true, path: '/backups?settings=1', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 6000))'] },
	{ name: 'backups-settings-sheet', extra: true, path: '/backups?settings=1', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 3000))', clickExact('Recovery sheet…'), type('input[autocomplete="current-password"]', PASS), clickExact('Show the sheet'), 'new Promise((r) => setTimeout(r, 1500))',
			`document.querySelectorAll('#recovery-sheet dt').forEach((d) => { if (/password|login|key/i.test(d.textContent)) d.nextElementSibling.textContent = 'example-only-4kTq9vXw'; })`] },
	// backups-repo: the repository local, shared by the plans local and drive;
	// backups-repo-new: New plan › restic repository, to B2
	{ name: 'backups-repo', extra: true, path: '/backups?repo=local', size: desk, theme: 'aurora', full: true },
	// backups-second*, backups-test: main copied to offsite, and a plan's test restores (Phase 24), after
	// dev/vm/scenarios/docs-second-copy.sh; the form copies main to usb as well
	{ name: 'backups-second-new', extra: true, path: '/backups?repo=main', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2500))', clickExact('Copy to another repository…'), 'new Promise((r) => setTimeout(r, 600))', pickRepo('usb'), 'new Promise((r) => setTimeout(r, 3500))'] },
	{ name: 'backups-second', extra: true, path: '/backups?repo=offsite', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3500))'] },
	{ name: 'backups-test', extra: true, path: '/backups?plan=docs', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	// backups-computer*: other computers that back up here (Phase 24), after dev/vm/scenarios/docs-computers.sh.
	// backups-computer-add really adds alex-laptop, and shows a made-up password in place of its own
	{ name: 'backups-computers', extra: true, path: '/backups?computer=robin-laptop', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'backups-computers-setup', extra: true, path: '/backups?computers=server', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', clickExact('Settings'), 'new Promise((r) => setTimeout(r, 500))', labeled('Name or address', 'vault-01.lan'), clickExact('Review the plan'), 'new Promise((r) => setTimeout(r, 3000))'] },
	{ name: 'backups-computers-phone', extra: true, path: '/backups?computer=robin-laptop', size: phone, theme: 'aurora', dark: true, full: true, steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'backups-computer-add', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(6), type('input[placeholder="e.g. robin-laptop"]', 'alex-laptop'), clickExact('Review the plan'), 'new Promise((r) => setTimeout(r, 2500))', clickExact('Add alex-laptop'), 'new Promise((r) => setTimeout(r, 4000))',
			`document.querySelectorAll('[data-secret]').forEach((e) => { const p = document.querySelector('dd[data-secret]').textContent; e.dataset.p = p; }); document.querySelectorAll('[data-secret]').forEach((e) => { e.textContent = e.textContent.replaceAll(e.dataset.p, 'k7Rm2xQv9TzLw4HnBc6YpJd3sFg8NeAu'); delete e.dataset.p; })`] },
	// backups-borg*: Borg plans and repositories (Phase 24), after dev/vm/scenarios/docs-borg.sh
	{ name: 'backups-borg', extra: true, path: '/backups?plan=papers', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'backups-borg-repo', extra: true, path: '/backups?repo=borg-host', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3500))'] },
	{ name: 'backups-borg-new', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(3), type('input[placeholder="e.g. offsite"]', 'photos'), `[...document.querySelectorAll('.progs label')].find((l) => l.textContent.trim().startsWith('Borg')).querySelector('input').click()`, 'new Promise((r) => setTimeout(r, 300))',
			type('input.typed', '/NASPool/photos'), 'new Promise((r) => setTimeout(r, 200))', clickExact('Add'), 'new Promise((r) => setTimeout(r, 200))', pickRepo('borg-host'), 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'backups-borg-repo-new', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(5), type('input[placeholder="e.g. borg-host"]', 'old-nas'), clickExact('Another machine (SSH)'), 'new Promise((r) => setTimeout(r, 300))',
			type('input[placeholder^="ssh://"]', 'ssh://borg@vault-02.lan:22/./nas'), `[...document.querySelectorAll('.pickone')].find((l) => l.textContent.trim().startsWith('It already exists')).querySelector('input').click()`, 'new Promise((r) => setTimeout(r, 300))',
			type('input[type=password]', 'not-the-real-one'), 'new Promise((r) => setTimeout(r, 4000))'] },
	// backups-locks: local with a stale lock and a live one (dev/vm/scenarios/restic-locks.sh), Unlock… reviewed (Phase 14)
	{ name: 'backups-locks', extra: true, path: '/backups?repo=local', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 3500))', clickExact('Unlock…'), 'new Promise((r) => setTimeout(r, 800))'] },
	// backups-restore: a restore point of local browsed into 2026/12, IMG_0002.jpg picked and Restore… reviewed
	{ name: 'backups-restore', extra: true, path: '/backups?repo=local', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2500))', clickExact('Browse'), 'new Promise((r) => setTimeout(r, 2500))', clickExact('2026/'), 'new Promise((r) => setTimeout(r, 2500))', clickExact('12/'), 'new Promise((r) => setTimeout(r, 2500))',
			`[...document.querySelectorAll('input[type=checkbox]')].find((i) => i.getAttribute('aria-label') === 'Pick IMG_0002.jpg')?.click()`, 'new Promise((r) => setTimeout(r, 500))', clickExact('Restore…'), 'new Promise((r) => setTimeout(r, 3500))'] },
	{ name: 'backups-repo-new', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(4), type('input[placeholder="e.g. b2-main"]', 'b2-main'), type('input[spellcheck="false"]:not([placeholder])', 'packrat-vault01'),
			type('input[placeholder="nas"]', 'nas'),
			...[['Account ID', '0012ab34cd56'], ['Application key', 'K001example-key']].map(([l, v]) => `(() => { const i = [...document.querySelectorAll('label.fld')].find((x) => x.textContent.startsWith(${JSON.stringify(l)}))?.querySelector('input'); if (i) { i.value = ${JSON.stringify(v)}; i.dispatchEvent(new Event('input', { bubbles: true })); } })()`),
			'new Promise((r) => setTimeout(r, 2500))'] },
	// backups-restic-rest-new: a plan to a REST server (owner, 2026-12-10), after rest-server.sh;
	// PACKRAT_REST_CERT is the server's certificate (a copy of the VM's /srv/rest-tls/public_key)
	{ name: 'backups-restic-rest-new', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(4), type('input[placeholder="e.g. b2-main"]', 'offsite2'),
			clickExact('REST server'), 'new Promise((r) => setTimeout(r, 300))', type('input[placeholder="https://backup.lan:8000/nas/"]', 'https://localhost:8000/nas2/'),
			type('input[placeholder="none"]', 'nas'), type('input[type=password]', 'not-the-real-one'),
			`[...document.querySelectorAll('label.check')].find((l) => l.textContent.includes('own certificate'))?.querySelector('input').click()`, 'new Promise((r) => setTimeout(r, 300))',
			type('textarea[rows="4"]', readFileSync(process.env.PACKRAT_REST_CERT || '/dev/null', 'utf8')),
			`[...document.querySelectorAll('label.check')].find((l) => l.textContent.includes('append-only'))?.querySelector('input').click()`, 'new Promise((r) => setTimeout(r, 2500))'] },
	// backups-restic-rest: offsite-rest, on the append-only REST server (docs-backups.sh after rest-server.sh)
	{ name: 'backups-restic-rest', extra: true, path: '/backups?plan=offsite-rest', size: desk, theme: 'aurora', full: true },
	// backups-restic-picker: the folder picker for the folders to back up (owner, 2026-12-07)
	{ name: 'backups-restic-picker', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(3), type('input[placeholder="e.g. offsite"]', 'offsite'), click('Add a folder'), 'new Promise((r) => setTimeout(r, 1500))'] },
	// backups-restic-remote: a new repository's folder on an rclone remote: cloud, a local-type remote with /srv/cloud/restic-nas
	{ name: 'backups-restic-remote', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(4), type('input[placeholder="e.g. b2-main"]', 'gdrive'),
			clickExact('rclone remote'), 'new Promise((r) => setTimeout(r, 2500))', clickExact('Browse…'), 'new Promise((r) => setTimeout(r, 2500))',
			...['srv', 'cloud'].flatMap((d) => [`[...document.querySelectorAll('.picker .folder')].find((b) => b.querySelector('.mono').textContent === ${JSON.stringify(d)})?.click()`, 'new Promise((r) => setTimeout(r, 1500))'])] },
	// backups-restic-after*: a restic plan that runs after an rclone job (#215): the
	// form with After a sync job picked (drive-copy from docs-backups.sh), and the
	// drive plan, whose last run was skipped after drive-copy failed; sync-rclone-then:
	// drive-copy on Sync jobs, with the plan that follows it
	{ name: 'backups-restic-after-new', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(3), type('input[placeholder="e.g. offsite"]', 'drive2'), pickRepo('local'), 'new Promise((r) => setTimeout(r, 300))',
			clickExact('After a sync job'), 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'backups-restic-after', extra: true, path: '/backups?plan=drive', size: desk, theme: 'aurora', full: true },
	{ name: 'sync-rclone-then', extra: true, path: '/sync?rclone=drive-copy', size: desk, theme: 'aurora', full: true },
	// backups-replication*: the vault replication plan (NASPool/photos and
	// NASPool/documents to NASPool/backups, run twice) and the photos-offsite
	// rsync job (docs/backups.md, "Screenshots")
	{ name: 'backups-replication', extra: true, path: '/backups?plan=vault', size: desk, theme: 'aurora', full: true },
	{ name: 'backups-replication-new', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(2), type('input[placeholder="e.g. backup-02"]', 'backup-02'),
			`[...document.querySelectorAll('.dslist label')].find((l) => l.textContent.trim() === 'NASPool/photos').querySelector('input').click()`,
			click('Another host (SSH)'), 'new Promise((r) => setTimeout(r, 200))', type('input[placeholder="backup-02.lan"]', '127.0.0.1'),
			type('input[placeholder="rpool/vault01"]', 'NASPool/sshcopies'), 'new Promise((r) => setTimeout(r, 4000))'] },
	// Btrfs subvolumes (Phase 24 part 3), after
	// dev/vm/scenarios/docs-btrfs-replication.sh; the form waits for the
	// subvolumes' sizes
	{ name: 'backups-btrfs-new', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true, steps: btrfsForm('cold-copy', 'backup-02', '/mnt/btrfs-cold/vault-02') },
	{ name: 'backups-btrfs', extra: true, path: '/backups?plan=media-copy', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	// Copies on a linked system (Phase 20; docs/backups.md, Screenshots): the
	// photos-backup plan on the dev VM to vault-deb, which allows it; the
	// -copies ones are taken on vault-deb (PACKRAT_URL)
	{ name: 'backups-linked-new', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: [...newPlan(2), type('input[placeholder="e.g. backup-02"]', 'family-backup'),
			`[...document.querySelectorAll('.dslist label')].find((l) => l.textContent.trim() === 'NASPool/family').querySelector('input').click()`,
			clickExact('A linked system'), 'new Promise((r) => setTimeout(r, 6000))'] },
	{ name: 'backups-linked', extra: true, path: '/backups?plan=photos-backup', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))'] },
	{ name: 'backups-copies', extra: true, path: '/backups?copies=vault-dev', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'systems-copies', extra: true, path: '/system?show=systems', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2500))', clickExact('Change…'), 'new Promise((r) => setTimeout(r, 2500))'] },
	// Bringing a copy back (part 3): the form on the sender, and on the
	// receiver the question about a system reinstalled and linked again
	{ name: 'backups-bring-back', extra: true, path: '/backups?plan=photos-backup', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 4000))', clickExact('Bring back…'), 'new Promise((r) => setTimeout(r, 5000))'] },
	// on the reinstalled one, once its copies are handed over
	{ name: 'backups-held', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 5000))',
		`[...document.querySelectorAll('button')].filter((e) => e.textContent.includes('No plan here')).pop()?.click()`, 'new Promise((r) => setTimeout(r, 800))'] },
	{ name: 'backups-takeover', extra: true, path: '/backups?copies=vault-deb', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'backups-phone', extra: true, path: '/backups?plan=hourly', size: phone, theme: 'aurora', full: true },
	// docker*: managing mode, whoami and dozzle adopted, media stopped (docs/docker.md, "Screenshots")
	// editing whoami's compose file (docs/docker.md, Screenshots): whoami adopted, on port 8090
	{ name: 'docker-compose-edit', extra: true, path: '/docker', size: desk, theme: 'aurora',
		steps: ['new Promise((r) => setTimeout(r, 2000))', click('whoami'), 'new Promise((r) => setTimeout(r, 1500))', clickExact('Edit'), 'new Promise((r) => setTimeout(r, 500))', `(() => { const t = document.querySelector('textarea'); t.value = t.value.replace('8090:80', '8091:80').replace('restart: unless-stopped', 'restart: unless-stopped\\n    environment:\\n      WHOAMI_NAME: packrat'); t.dispatchEvent(new Event('input', { bubbles: true })); })()`] },
	{ name: 'docker-compose-review', extra: true, path: '/docker', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2000))', click('whoami'), 'new Promise((r) => setTimeout(r, 1500))', clickExact('Edit'), 'new Promise((r) => setTimeout(r, 500))', `(() => { const t = document.querySelector('textarea'); t.value = t.value.replace('8090:80', '8091:80').replace('restart: unless-stopped', 'restart: unless-stopped\\n    environment:\\n      WHOAMI_NAME: packrat'); t.dispatchEvent(new Event('input', { bubbles: true })); })()`, click('Review…'), 'new Promise((r) => setTimeout(r, 2500))'] },
	// notes' .env (docs/docker.md, Screenshots): its card, and the review of a new password
	{ name: 'docker-env', extra: true, path: '/docker?stack=notes', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'docker-env-review', extra: true, path: '/docker?stack=notes', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2500))', `[...document.querySelectorAll('.ee button')].find((b) => b.textContent.trim() === 'Edit').click()`, 'new Promise((r) => setTimeout(r, 1500))', `(() => { const t = document.querySelector('.ee textarea'); t.value = t.value.replace(/DB_PASSWORD=.*/, 'DB_PASSWORD=another-example') + 'LOG_LEVEL=info\\n'; t.dispatchEvent(new Event('input', { bubbles: true })); })()`, click('Review…'), 'new Promise((r) => setTimeout(r, 4000))'] },
	// Images, Volumes, Networks (docs/docker.md, Screenshots): an unused image, volume and LAN-clashing network
	{ name: 'docker-images', extra: true, path: '/docker', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))', clickExact('Images'), 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'docker-volumes', extra: true, path: '/docker', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', clickExact('Volumes'), 'new Promise((r) => setTimeout(r, 2500))', clickExact('Remove…'), 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'docker-networks', extra: true, path: '/docker', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))', clickExact('Networks'), 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'docker', extra: true, path: '/docker?stack=whoami', size: desk, theme: 'aurora', full: true },
	{ name: 'docker-media', extra: true, path: '/docker?stack=media', size: desk, theme: 'aurora', full: true },
	// docker-adopt, -move, -moved: notes in /opt/stacks/notes, found, then adopted, then moved (docs/docker.md, Screenshots)
	{ name: 'docker-adopt', extra: true, path: '/docker?stack=notes', size: desk, theme: 'aurora', full: true, steps: [clickExact('Adopt'), 'new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'docker-move', extra: true, path: MOVE, size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 5000))'] },
	{ name: 'docker-move-directory', extra: true, path: MOVE, size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))', `[...document.querySelectorAll('.unit button')][1].click()`, 'new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'docker-moved', extra: true, path: '/docker?stack=notes', size: desk, theme: 'aurora', full: true },
	// docker-delete: notes, managed, with a Docker volume
	{ name: 'docker-delete-old', extra: true, path: '/docker?stack=notes', size: desk, theme: 'aurora', full: true, steps: [click('Delete the old folder…'), 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'docker-delete', extra: true, path: '/docker?stack=notes', size: desk, theme: 'aurora', full: true, steps: [click('Delete notes…'), 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'docker-redeploy-up', extra: true, path: '/docker?stack=recipes', size: desk, theme: 'aurora', full: true, steps: [click('Redeploy…'), 'new Promise((r) => setTimeout(r, 1500))'] },
	// docker-delete-dataset: recipes, managed, in a ZFS dataset of its own with two snapshots
	{ name: 'docker-delete-dataset', extra: true, path: '/docker?stack=recipes', size: desk, theme: 'aurora', full: true, steps: [click('Delete recipes…'), 'new Promise((r) => setTimeout(r, 2500))', `[...document.querySelectorAll('.pick')].find((l) => l.textContent.includes('Delete its folder')).querySelector('input').click()`, 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'docker-redeploy', extra: true, path: '/docker?stack=whoami', size: desk, theme: 'aurora', full: true, steps: [click('Update stack')] },
	// docker-update-*: stacks with newer images, one of them stopped; a stack `two` whose update crashes; one updated before
	{ name: 'docker-update-all', extra: true, path: '/docker', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))', click('Update all…'), 'new Promise((r) => setTimeout(r, 4000))'] },
	{ name: 'docker-updating', extra: true, path: '/docker', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))', click('Update all…'), 'new Promise((r) => setTimeout(r, 4000))', click('Update 2 stacks'), 'new Promise((r) => setTimeout(r, 12000))'] },
	{ name: 'docker-update-failed', extra: true, path: '/docker?stack=two', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'docker-auto-update', extra: true, path: '/docker?stack=one', size: desk, theme: 'aurora', clip: '#upd-h', steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'docker-auto-back', extra: true, path: '/docker?stack=two', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'docker-rollback', extra: true, path: '/docker?stack=two', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))', click('Go back to the previous images…'), 'new Promise((r) => setTimeout(r, 2500))'] },
	// docker-logs*: the log viewer; needs the "logdemo" stack (dev/vm/scenarios/docs-docker-logs.sh)
	{ name: 'docker-logs', extra: true, path: '/docker/logs?of=logdemo', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 4500))'] },
	{ name: 'docker-logs-fields', extra: true, path: '/docker/logs?of=logdemo/api&of=logdemo/db', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 3000))', `[...document.querySelectorAll('.line .time')].filter((b) => b.closest('.line').textContent.includes('request slow')).at(-1).click()`, 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'phone-docker-logs', extra: true, path: '/docker/logs?of=logdemo', size: phone, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 4000))'] },
	{ name: 'docker-phone', extra: true, path: '/docker?stack=whoami', size: phone, theme: 'aurora', full: true },
	// docker-new*: New stack (#128): Dockge from its template on NASPool, and a compose file with its check
	{ name: 'docker-new-dockge', extra: true, path: '/docker/new?template=dockge', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	// docker-new-disk: a stack on a disk mounted on its own (dev VM: pkr disk format sdr --name travel)
	{ name: 'docker-new-disk', extra: true, path: '/docker/new', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))', type('input[placeholder="e.g. jellyfin"]', 'cache'), `(() => { const s = [...document.querySelectorAll('select')].find((x) => x.textContent.includes('single disk')); s.value = [...s.options].find((o) => o.textContent.includes('single disk')).value; s.dispatchEvent(new Event('change', { bubbles: true })); })()`, type('textarea', 'services:\n  app:\n    image: nginx:alpine\n    volumes:\n      - ./data:/data\n'), 'new Promise((r) => setTimeout(r, 3500))'] },
	{ name: 'docker-new', extra: true, path: '/docker/new', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))', type('input[placeholder="e.g. jellyfin"]', 'jellyfin'), type('textarea', 'services:\n  jellyfin:\n    image: jellyfin/jellyfin:10.10\n    restart: unless-stopped\n    ports:\n      - "8096:8096"\n    volumes:\n      - ./config:/config\n      - /mnt/media/movies:/media/movies:ro\n      - /mnt/media/cache:/cache\n    devices:\n      - /dev/dri:/dev/dri\n'), 'new Promise((r) => setTimeout(r, 3000))'] },
	// shares*: managing mode, after the demo users and the shares in docs/shares.md ("Screenshots")
	{ name: 'shares', extra: true, path: '/shares', size: desk, theme: 'aurora', full: true },
	// shares-inside: dev/vm/scenarios/docs-share-access.sh, the review open
	{ name: 'shares-inside', extra: true, path: '/shares?share=family', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))', click('Apply to everything inside'), 'new Promise((r) => setTimeout(r, 2000))'] },
	// one share, tm, with Time Machine and a 1T limit (docs/shares.md, Screenshots)
	{ name: 'shares-time-machine', extra: true, path: '/shares', size: desk, theme: 'aurora', full: true },
	{ name: 'shares-nfs', extra: true, path: '/shares?share=media', size: desk, theme: 'aurora', full: true,
		steps: [`[...document.querySelectorAll('[role=tab]')].find((b) => b.textContent.startsWith('NFS')).click()`] },
	// WebDAV (docs/shares.md, Screenshots): family with WebDAV, robin's passwords
	{ name: 'shares-webdav', extra: true, path: '/shares?share=family', size: desk, theme: 'aurora', full: true,
		steps: [`[...document.querySelectorAll('[role=tab]')].find((b) => b.textContent.startsWith('WebDAV')).click()`] },
	// quotas (docs/users.md, Screenshots): robin's Space, the family share's use per user
	{ name: 'users-space', extra: true, path: '/users', size: desk, theme: 'aurora', full: true, steps: [click('robin'), 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'shares-space', extra: true, path: '/shares?share=family', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'users-webdav', extra: true, path: '/users', size: desk, theme: 'aurora', full: true, steps: [click('robin'), 'new Promise((r) => setTimeout(r, 800))'] },
	{ name: 'shares-rsync', extra: true, path: '/shares?share=family', size: desk, theme: 'aurora', full: true,
		steps: [`[...document.querySelectorAll('[role=tab]')].find((b) => b.textContent.startsWith('rsync')).click()`] },
	// shares-guest: a share with guest access (pkr share set family --guest rw), docs/shares.md
	{ name: 'shares-guest', extra: true, path: '/shares?share=family', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'shares-adopt', extra: true, path: '/shares/adopt', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'shares-new', extra: true, path: '/shares/new', size: desk, theme: 'aurora', full: true,
		steps: [type('input[placeholder="e.g. family"]', 'photos-2026'), `[...document.querySelectorAll('[aria-label="Access for kids"] button')].find((b) => b.textContent === 'Read').click()`,
			'new Promise((r) => setTimeout(r, 2000))'] },
	// storage-remotes: Storage › Remotes with the New remote panel (#115)
	{ name: 'storage-remotes', path: '/storage/remotes', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('Test'), 'new Promise((r) => setTimeout(r, 3000))', click('New remote…'), 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'storage-remotes-mount', extra: true, path: '/storage/remotes', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('Mount and share…'), 'new Promise((r) => setTimeout(r, 2500))'] },
	// sync-rclone: Sync jobs with the New rclone job form (#115)
	{ name: 'sync-rclone', path: '/sync', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('New rclone job'), 'new Promise((r) => setTimeout(r, 1200))', type('input[placeholder="photos-offsite"]', 'photos-cloud'), type('input[placeholder="photos"]', 'photos'), type('input[placeholder="nas-photos"]', 'nas-photos'), `[...document.querySelectorAll('[role=radio]')].find((b) => b.textContent.startsWith('Sync'))?.click()`, 'new Promise((r) => setTimeout(r, 2500))'] },
	// files: the file browser (#114) on the family share's Finance folder;
	// files-snapshot: the same folder as of a snapshot (dev VM: a snapshot of
	// NASPool/family taken before a file was changed and one deleted)
	{ name: 'files', path: '/files?share=family', size: desk, theme: 'aurora',
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('Finance'), 'new Promise((r) => setTimeout(r, 1200))', click('mortgage-nov.pdf'), 'new Promise((r) => setTimeout(r, 1500))'] },
	// files…: dev/vm/scenarios/docs-files.sh, and docs-copy.sh for files-copy….
	// files-split: family's Finance and the photos share side by side. It puts
	// the normal layout back for the other Files screenshots.
	{ name: 'files-split', extra: true, path: '/files?share=family', size: [1500, 1050, false], theme: 'aurora',
		steps: [clickExact('Finance'), clickExact('Split view'),
			`document.querySelector('.panes > section:nth-child(2) .tabs button')?.click()`,
			`[...document.querySelectorAll('.places button')].find(b => b.querySelector('.mono')?.textContent === 'photos')?.click()`,
			clickExact('2026'), clickExact('12'), `document.querySelector('.panes .tabs button')?.click()`,
			`Object.keys(localStorage).filter(k => k.startsWith('["packrat-files",')).forEach(k => localStorage.removeItem(k))`] },
	// files-bin: the photos share's recycle bin (owner, 2026-12-19; dev VM:
	// a few files deleted with pkr files rm, one from the inner dataset
	// NASPool/photos/inner)
	{ name: 'files-menu', path: '/files?share=family', size: [1440, 760, false], theme: 'aurora',
		steps: [clickExact('Finance'), `(() => { const e = [...document.querySelectorAll('.rowe .ell')].find((x) => x.textContent === 'insurance.pdf'), r = e.getBoundingClientRect(); e.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, button: 2, clientX: r.x + 60, clientY: r.y + 14 })); })()`] },
	// files-view, files-edit, files-drop (owner, 2027-01-02): a picture and a
	// compose file opened, and files held over a folder
	...['beach.jpg', 'compose.yaml'].map((f, i) => ({ name: ['files-view', 'files-edit'][i], path: '/files?share=family', size: [1440, 820, false], theme: 'aurora',
		steps: [clickExact('Trip 2026'), `[...document.querySelectorAll('.rowe')].find((r) => r.dataset.name === '${f}').querySelector('.name').dispatchEvent(new MouseEvent('dblclick', { bubbles: true }))`, 'new Promise((r) => setTimeout(r, 1500))',
			...(i ? [`document.querySelector('.cm-content').focus(); document.execCommand('insertText', false, '# The photo album at home\\n')`] : [])] })),
	{ name: 'files-drop', path: '/files?share=family', size: [1440, 760, false], theme: 'aurora',
		steps: [clickExact('Finance'), `(() => { const dt = new DataTransfer(); dt.items.add(new File(['x'], 'taxes-2026.pdf'));
			document.querySelector('.rowe[data-name=Taxes]').dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, dataTransfer: dt })); })()`] },
	// files-move, files-move-review (owner, 2027-01-02): two items of Finance
	// on their way to the photos share
	...['files-move', 'files-move-review'].map((name, i) => ({ name, path: '/files?share=family', size: [1440, 820, false], theme: 'aurora',
		steps: [clickExact('Finance'), `[...document.querySelectorAll('.rowe')].filter((r) => ['Taxes', 'insurance.pdf'].includes(r.dataset.name)).forEach((r) => r.querySelector('input').click())`, clickExact('Move to…'), 'new Promise((r) => setTimeout(r, 800))',
			`(() => { const s = document.querySelector('dialog select'); s.value = 'photos'; s.dispatchEvent(new Event('change', { bubbles: true })); })()`, 'new Promise((r) => setTimeout(r, 800))',
			`[...document.querySelectorAll('dialog .movelist button')].find((b) => b.textContent.includes('2026')).click()`, 'new Promise((r) => setTimeout(r, 800))',
			...(i ? [clickExact('Review…'), 'new Promise((r) => setTimeout(r, 2000))'] : [])] })),
	{ name: 'files-bin', path: '/files?share=photos', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('Recycle bin'), 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'files-bin-empty', extra: true, path: '/files?share=photos', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('Recycle bin'), 'new Promise((r) => setTimeout(r, 1500))', click('Empty recycle bin'), 'new Promise((r) => setTimeout(r, 800))'] },
	// files-remote: the archive remote (an alias remote on the dev VM), a
	// folder picked and Copy to… open
	// files-upload-folder: Upload folder with three files in "Trip 2026" (one subfolder; "Trip 2026" already
	// exists in the family share, so it's used as it is), handed to the folder input as the browser's dialog would
	{ name: 'files-upload-folder', extra: true, path: '/files?share=family', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', `(() => { const mk = (p, t) => { const f = new File([t], p.split('/').pop()); Object.defineProperty(f, 'webkitRelativePath', { value: p }); return f; };
			const dt = new DataTransfer(); [mk('Trip 2026/day 1/beach.txt', 'sand'), mk('Trip 2026/day 1/dinner.txt', 'pasta'), mk('Trip 2026/notes.txt', 'notes')].forEach((f) => dt.items.add(f));
			const i = document.querySelector('input[webkitdirectory]'); i.files = dt.files; i.dispatchEvent(new Event('change', { bubbles: true })); })()`, 'new Promise((r) => setTimeout(r, 4000))'] },
	{ name: 'files-remote', extra: true, path: '/files?share=remote:archive', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2000))', `[...document.querySelectorAll('.rowe')].find((r) => r.textContent.includes('docs'))?.querySelector('input')?.click()`, 'new Promise((r) => setTimeout(r, 500))', click('Copy to…'), 'new Promise((r) => setTimeout(r, 800))'] },
	// files-pool: the pool NASPool opened whole, as root (owner, 2026-12-20;
	// admins); files-disk: a disk mounted read-only outside a pool (dev VM:
	// a blank disk formatted with pkr disk format sdk --name travel, a file
	// and a folder put on it, then mount -o remount,ro /mnt/disk/travel)
	{ name: 'files-pool', path: '/files?share=pool/NASPool', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'files-disk', extra: true, path: '/files?share=disk/travel', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2000))', click('readme.txt'), 'new Promise((r) => setTimeout(r, 800))'] },
	// files-copy…: Copy to… between pools (Phase 16; dev VM,
	// dev/vm/scenarios/docs-copy.sh): the picker, the review, and the end,
	// where one file's name was taken
	{ name: 'files-copy', path: '/files?share=pool/NASPool', size: desk, theme: 'aurora', full: true, steps: copyTo('pool/archive', 'imports', 'Documents', 'Pictures') },
	{ name: 'files-copy-review', path: '/files?share=pool/NASPool', size: desk, theme: 'aurora', full: true,
		steps: [...copyTo('pool/archive', 'imports', 'Documents', 'Pictures'), clickExact('Review…'), 'new Promise((r) => setTimeout(r, 2000))'] },
	// files-copy-replace: the same review, replacing what's older (Q55)
	{ name: 'files-copy-replace', path: '/files?share=pool/NASPool', size: desk, theme: 'aurora', full: true,
		steps: [...copyTo('pool/archive', 'imports', 'Documents', 'Pictures'), clickExact('Review…'), 'new Promise((r) => setTimeout(r, 2000))', `document.querySelector('.rv input[value=newer]')?.click()`, 'new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'files-copy-done', path: '/files?share=pool/NASPool', size: desk, theme: 'aurora', full: true,
		steps: [...copyTo('pool/archive', 'imports', 'Documents'), clickExact('Review…'), 'new Promise((r) => setTimeout(r, 1500))', clickExact('Copy as a job'), 'new Promise((r) => setTimeout(r, 9000))'] },
	// backups-remove-snapshots, datasets-remove-snapshots: removing snapshots
	// (dev VM, dev/vm/scenarios/docs-backups.sh: six autosnap_… snapshots of
	// NASPool/photos and of NASPool/documents, and a seventh of documents
	// with a hold, which stays)
	{ name: 'backups-remove-snapshots', extra: true, path: '/backups', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 9000))', `[...document.querySelectorAll('.point')].find((p) => p.textContent.includes('autosnap_'))?.querySelector('button')?.click()`, 'new Promise((r) => setTimeout(r, 1500))',
			'new Promise((r) => setTimeout(r, 400))'] },
	{ name: 'datasets-remove-snapshots', extra: true, path: '/storage/datasets/NASPool', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', `[...document.querySelectorAll('.node')].filter((n) => n.textContent.includes('documents')).pop()?.click()`, 'new Promise((r) => setTimeout(r, 1500))',
			`[...document.querySelectorAll('tbody tr')].filter((r) => /autosnap_2026-11-0[127]/.test(r.textContent)).forEach((r) => r.querySelector('input').click())`, 'new Promise((r) => setTimeout(r, 400))',
			`[...document.querySelectorAll('button')].find((b) => b.textContent.trim() === 'Remove…')?.click()`, 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'files-snapshot', extra: true, path: '/files?share=family', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('Finance'), 'new Promise((r) => setTimeout(r, 1200))',
			`(() => { const s = document.querySelector('select'); s.value = [...s.options].find((o) => o.value.startsWith('packrat-daily-'))?.value ?? ''; s.dispatchEvent(new Event('change', { bubbles: true })); })()`, 'new Promise((r) => setTimeout(r, 1500))',
			`[...document.querySelectorAll('.rowe')].find((r) => r.textContent.includes('budget'))?.querySelector('input')?.click()`, 'new Promise((r) => setTimeout(r, 800))'] },
	// files-backup: the photos share (docs-backups.sh) as of a backup of the
	// plan local, IMG_0002.jpg picked and Restore… reviewed; files-backup-versions:
	// IMG_0001.jpg after Look in backups (Phase 13, admins)
	{ name: 'files-backup', extra: true, path: '/files?share=photos', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('2026'), 'new Promise((r) => setTimeout(r, 1200))', click('12'), 'new Promise((r) => setTimeout(r, 1200))',
			`(() => { const s = document.querySelector('select'); s.value = [...s.options].find((o) => o.value.startsWith('restic:local:'))?.value ?? ''; s.dispatchEvent(new Event('change', { bubbles: true })); })()`, 'new Promise((r) => setTimeout(r, 2500))',
			`[...document.querySelectorAll('.rowe')].find((r) => r.textContent.includes('IMG_0002'))?.querySelector('input')?.click()`, 'new Promise((r) => setTimeout(r, 500))', clickExact('Restore…'), 'new Promise((r) => setTimeout(r, 2500))'] },
	{ name: 'files-backup-versions', extra: true, path: '/files?share=photos', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('2026'), 'new Promise((r) => setTimeout(r, 1200))', click('12'), 'new Promise((r) => setTimeout(r, 1200))',
			click('IMG_0001.jpg'), 'new Promise((r) => setTimeout(r, 1200))', clickExact('Look in backups'), 'new Promise((r) => setTimeout(r, 4000))'] },
	// shares-new-folder: the folder picker (#113): mediaPool, then its media folder
	{ name: 'shares-new-folder', extra: true, path: '/shares/new', size: desk, theme: 'aurora', full: true,
		steps: [type('input[placeholder="e.g. family"]', 'kids'), click('A folder in a pool'), `document.getElementById('pool-mediaPool')?.click()`, 'new Promise((r) => setTimeout(r, 1500))',
			`[...document.querySelectorAll('button.folder')].find((b) => b.textContent.includes('media'))?.click()`,
			`[...document.querySelectorAll('[aria-label="Access for robin"] button')].at(-1)?.click()`, 'new Promise((r) => setTimeout(r, 2500))'] },
	// setup-*: first-run setup on a fresh packratd (docs/setup.md, "Screenshots"):
	// PACKRAT_URL points at it and PACKRAT_SETUP_CODE is its setup code. Take
	// them in this order: setup-network creates the admin with PACKRAT_PASS.
	{ name: 'setup-code', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora' },
	{ name: 'setup-welcome', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', full: true,
		steps: [...setupCode, click('Set up as new'), type('input[list=zones]', 'Europe/Berlin')] },
	{ name: 'setup-admin', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', full: true,
		steps: [...setupCode, click('Set up as new'), click('Next'), type('input[autocomplete=new-password]', 'correct horse battery'),
			type('.fields label:nth-child(3) input', 'correct horse battery'), `document.querySelector('.check input').click()`] },
	// restore-*: on a fresh system with the old NAS's disks, in one run and
	// this order (docs/restore-settings.md, "Screenshots"). They do restore.
	// restore-linked*: from a linked system (Phase 21; PACKRAT_LINK_URL, PACKRAT_LINK_CODE: a watch-only
	// code made there, PACKRAT_RESTORE_NAME: the old name). -waiting links; -found is after the
	// other admin's yes, with PACKRAT_RESTORE_PASS
	{ name: 'restore-linked', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', full: true, steps: linkedAsk },
	{ name: 'restore-linked-waiting', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', full: true,
		steps: [...linkedAsk, click('Link and ask for the backup'), ...waitFor(`/^Waiting for/.test(document.getElementById('step-h')?.textContent ?? '')`, 60)] },
	{ name: 'restore-linked-found', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', full: true,
		steps: [...setupCode, click('Restore from a backup'), 'new Promise((r) => setTimeout(r, 1500))', clickExact('Linked system'), ...waitFor(`!!document.querySelector('input[type=password]')`, 60), labeled('Backup password', process.env.PACKRAT_RESTORE_PASS || ''), click('Look for backups'), ...waitFor(`!!document.querySelector('input[name=date]')`, 60)] },
	// after the restore, signed in as the restored admin
	{ name: 'restore-linked-done', extra: true, path: '/setup?restore', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 5000))'] },
	{ name: 'restore-start', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', steps: setupCode },
	{ name: 'restore-connect', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', full: true,
		steps: [...setupCode, click('Restore from a backup'), ...restoreFind, labeled('Address', 'https://backup.example.net:8000/vault/').replace(/i\.dispatchEvent[^;]*;/, '')] },
	{ name: 'restore-review', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', full: true,
		steps: [...restoreFind, click('Review what comes back'), ...waitFor(`!!document.querySelector('.group')`, 80)] },
	{ name: 'restore-running', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', full: true,
		steps: [...waitFor(`!!document.querySelector('.group')`, 80), `document.querySelector('.ask input')?.click()`, 'new Promise((r) => setTimeout(r, 4000))', `[...document.querySelectorAll('.ask')].at(-1)?.querySelector('input')?.click()`, 'new Promise((r) => setTimeout(r, 4000))',
			clickExact('Restore'), ...waitFor(`document.querySelectorAll('.prog .done').length >= 2`, 560)] },
	{ name: 'restore-done', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', full: true,
		steps: [...waitFor(`!!B0('Show the result') || !!document.querySelector('.hand')`, 240).map((x) => x.replaceAll('B0(', '((t) => [...document.querySelectorAll("button")].find((b) => b.textContent.includes(t) && !b.disabled))(')), click('Show the result')] },
	{ name: 'setup-network', extra: true, loggedOut: true, path: '/setup', size: desk, theme: 'aurora', full: true,
		steps: [...setupCode, click('Set up as new'), click('Next'), type('input[autocomplete=new-password]', PASS), type('.fields label:nth-child(3) input', PASS),
			click('Create account'), 'new Promise((r) => setTimeout(r, 3000))'] },
	{ name: 'setup-storage', extra: true, path: '/setup', size: desk, theme: 'aurora', full: true, steps: [...setupStep(1), 'new Promise((r) => setTimeout(r, 3000))'] },
	{ name: 'setup-services', extra: true, path: '/setup', size: desk, theme: 'aurora', full: true, steps: setupStep(2) },
	{ name: 'setup-alerts', extra: true, path: '/setup', size: desk, theme: 'aurora', full: true, steps: setupStep(3) },
	{ name: 'setup-review', extra: true, path: '/setup', size: desk, theme: 'aurora', full: true, steps: [...setupStep(4), 'new Promise((r) => setTimeout(r, 4000))'] },
	// The pool builder (dev VM spares: new1-new4 blank, old1 with an old ext4).
	// a single disk (docs/storage.md, Screenshots): new5 has an exFAT "travel", unmounted; new1 is blank; new6 is mounted at /mnt/disk/scratch
	{ name: 'storage-unassigned', extra: true, path: '/storage', size: desk, theme: 'aurora', clip: '#single-h', steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'disk-mount', extra: true, path: '/storage/disks/{disk:new5}', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2000))', click('Mount…'), 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'disk-format', extra: true, path: '/storage/disks/{disk:new1}', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2500))', type('input[placeholder="scratch"]', 'backups'), click('Format and mount…'), 'new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'disk-single', extra: true, path: '/storage/disks/{disk:new6}', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2000))'] },
	// {disk:X} is the disk whose serial is PRDEV-X: the dev VM's sdX names
	// change from boot to boot.
	{ name: 'pool-new-engine', path: '/storage/new', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'pool-new-disks', path: '/storage/new', size: desk, theme: 'aurora', full: true,
		steps: [...poolPick('ZFS', ['{disk:new3}', '{disk:new4}'])] },
	{ name: 'pool-new-options', path: '/storage/new', size: desk, theme: 'aurora', full: true,
		steps: [...poolPick('mdadm', ['{disk:new1}', '{disk:new2}', '{disk:old1}']), click('Continue to options'), 'new Promise((r) => setTimeout(r, 1500))'] },
	// Btrfs subvolumes (Phase 6): fastPool on the dev VM
	{ name: 'subvolumes', path: '/storage/subvolumes/fastPool', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2000))', `[...document.querySelectorAll('.node')].find((b) => b.textContent.includes('photos'))?.click()`, 'new Promise((r) => setTimeout(r, 800))'] },
	{ name: 'subvolumes-new', path: '/storage/subvolumes/fastPool', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2000))', `[...document.querySelectorAll('.node')].find((b) => b.textContent.includes('photos'))?.click()`, 'new Promise((r) => setTimeout(r, 800))', click('New subvolume inside'), 'new Promise((r) => setTimeout(r, 600))', type('input[aria-label="Name"]', 'raw'), `[...document.querySelectorAll('.chip')].find((b) => b.textContent.startsWith('Photos'))?.click()`, 'new Promise((r) => setTimeout(r, 1500))'] },
	// Remove a Btrfs disk (Phase 6): vault on the dev VM, sdq its third disk
	{ name: 'disk-remove', path: '/storage/remove?pool=vault&disk=sdq', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	// Destroy a pool: the plan only (nothing is applied)
	{ name: 'pool-destroy', path: '/storage/destroy?pool=zfs-NASPool', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))'] },
	// pool-destroy-done DESTROYS fastPool (the dev VM's Btrfs pool) through the page: run it on its own, then make vm-reset
	{ name: 'pool-destroy-done', extra: true, path: '/storage/destroy?pool=btrfs-fastPool', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 3000))', click('Review the plan'), 'new Promise((r) => setTimeout(r, 1500))', type('.confirm input', 'fastPool'),
			'new Promise((r) => setTimeout(r, 300))', click('Destroy fastPool'), 'new Promise((r) => setTimeout(r, 10000))'] },
	{ name: 'pool-destroy-review', path: '/storage/destroy?pool=zfs-NASPool', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 3000))', click('Review the plan'), 'new Promise((r) => setTimeout(r, 1000))'] },
	{ name: 'pool-new-btrfs', path: '/storage/new', size: desk, theme: 'aurora', full: true,
		steps: [...poolPick('Btrfs', ['{disk:new4}', '{disk:new6}']), click('Continue to options'), 'new Promise((r) => setTimeout(r, 1500))'] },
	// pool-new-progress CREATES a SnapRAID pool through the page: run it on its own, on a VM without one (d1, d2, d3 and parity1 blank).
	// Virtual disks format in a moment: slow them down first (virsh blkdeviotune VM DISK --write-bytes-sec 3000000 --live).
	{ name: 'pool-new-progress', extra: true, path: '/storage/new', size: desk, theme: 'aurora',
		steps: [...poolPick('SnapRAID', ['{disk:d1}', '{disk:d2}', '{disk:d3}', '{disk:parity1}']), click('Continue to options'), 'new Promise((r) => setTimeout(r, 1000))',
			`(() => { const i = [...document.querySelectorAll('label')].find((l) => l.textContent.trim().startsWith('Name'))?.querySelector('input'); i.value = 'media'; i.dispatchEvent(new Event('input', { bubbles: true })); })()`, 'new Promise((r) => setTimeout(r, 1000))', click('Review the plan'), 'new Promise((r) => setTimeout(r, 1500))',
			type('.confirm input', 'media'), 'new Promise((r) => setTimeout(r, 300))', click('Create media'), 'new Promise((r) => setTimeout(r, 12000))'] },
	{ name: 'pool-new-review', path: '/storage/new', size: desk, theme: 'aurora', full: true,
		steps: [...poolPick('mdadm', ['{disk:new1}', '{disk:new2}', '{disk:old1}']), click('Continue to options'), 'new Promise((r) => setTimeout(r, 1000))',
			type('.oldbox input', 'PRDEV-old1'), 'new Promise((r) => setTimeout(r, 1500))', click('Review the plan'), 'new Promise((r) => setTimeout(r, 1500))'] },
	// Adding and replacing disks (docs instance: NASPool and mediaPool adopted;
	// spares new3/new4 8 GB, new5 6 GB, new6 12 GB). To get there from a VM
	// that has been used since: make vm-reset, dev/vm/add-spares.sh (wipe the
	// spares first if they hold data, then run it again for old1's "backup"),
	// make vm-deploy, pkr mode manage, pkr pool adopt NASPool and mediaPool.
	{ name: 'disk-add-what', path: '/storage/add?pool=snapraid-mediaPool', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 1500))'] },
	{ name: 'disk-add-review', path: '/storage/add?pool=zfs-NASPool', size: desk, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 1500))', click('Another mirror'), click('Pick the disks'), 'new Promise((r) => setTimeout(r, 500))',
			`document.getElementById('ad-{disk:new3}').click()`, `document.getElementById('ad-{disk:new4}').click()`, 'new Promise((r) => setTimeout(r, 1500))', click('Review the plan'), 'new Promise((r) => setTimeout(r, 800))'] },
	{ name: 'disk-replace-how', path: '/storage/replace?pool=snapraid-mediaPool&disk={disk:d4}', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'phone-disk-replace', path: '/storage/replace?pool=zfs-NASPool&disk={disk:zfs1}', size: phone, theme: 'aurora', full: true,
		steps: ['new Promise((r) => setTimeout(r, 2000))', click('Pick the new disk'), 'new Promise((r) => setTimeout(r, 500))', `document.getElementById('nd-{disk:new6}').click()`, 'new Promise((r) => setTimeout(r, 1500))', click('Review the plan'), 'new Promise((r) => setTimeout(r, 800))'] },
	// System › Logs (Phase 23). dev/vm/scenarios/logs.sh writes the lines just before.
	{ name: 'system-logs', extra: true, path: '/system/logs?level=all', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 2500))', `[...document.querySelectorAll('.line .head')].find((b) => b.textContent.includes('medium error')).click()`, 'new Promise((r) => setTimeout(r, 300))'] },
	// system-logs-lost: before pkr logs keep, on a system that has no /var/log/journal
	{ name: 'system-logs-lost', extra: true, path: '/system/logs?service=packratd&level=all', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 2500))', `document.querySelector('.lost .btn').click()`, 'new Promise((r) => setTimeout(r, 800))'] },
	{ name: 'phone-logs', extra: true, path: '/system/logs?level=all', size: phone, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 2500))'] },
	// alert-*: an alert from the log picked, after dev/vm/scenarios/docs-log-alerts.sh
	{ name: 'alert-disk', extra: true, path: '/notifications', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2000))', `[...document.querySelectorAll('button')].find((b) => b.textContent.includes('read errors'))?.click()`, 'new Promise((r) => setTimeout(r, 500))'] },
	{ name: 'alert-service', extra: true, path: '/notifications', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2000))', `[...document.querySelectorAll('button')].find((b) => b.textContent.includes('nut-monitor'))?.click()`, 'new Promise((r) => setTimeout(r, 500))'] },
	{ name: 'phone-alert', extra: true, path: '/notifications', size: phone, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 2000))', `[...document.querySelectorAll('button')].find((b) => b.textContent.includes('read errors'))?.click()`, 'new Promise((r) => setTimeout(r, 1200))'] },
	// heartbeat*: after dev/vm/scenarios/heartbeat.sh on
	{ name: 'heartbeat', extra: true, path: '/notifications?show=heartbeat', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2000))'] },
	{ name: 'phone-heartbeat', extra: true, path: '/notifications?show=heartbeat', size: phone, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 2000))', `document.querySelector('#hb-h')?.scrollIntoView({ block: 'center' })`, 'new Promise((r) => setTimeout(r, 500))'] },
	{ name: 'notifications-rules', extra: true, path: '/notifications?show=rules', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 2000))'] },
	// The system monitor (issue #74): run some load on the VM first.
	{ name: 'monitor', path: '/monitor', size: desk, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 8000))'] },
	{ name: 'monitor-tree', path: '/monitor', size: desk, theme: 'aurora', clip: '#pr-h', steps: ['new Promise((r) => setTimeout(r, 4000))', `document.querySelector('.chk input').click()`, 'new Promise((r) => setTimeout(r, 500))', `document.querySelectorAll('.chk input')[1].click()`, 'new Promise((r) => setTimeout(r, 5000))'] },
	{ name: 'overview-cpu', path: '/', size: desk, theme: 'aurora', steps: ['new Promise((r) => setTimeout(r, 2000))', `document.querySelector('.cputile').click()`, 'new Promise((r) => setTimeout(r, 6000))', `document.getElementById('cpu-panel')?.scrollIntoView({ block: 'end' })`, 'new Promise((r) => setTimeout(r, 300))'] },
	{ name: 'phone-monitor', path: '/monitor', size: phone, theme: 'aurora', full: true, steps: ['new Promise((r) => setTimeout(r, 8000))'] },
	// In managing mode:
	{ name: 'import-done', extra: true, path: '/storage/import', size: desk, theme: 'aurora', full: true,
		steps: [click('md/fast'), click('Assemble'), 'new Promise((r) => setTimeout(r, 45000))'] }
];

const want = process.argv.slice(2);
const shots = want.length ? SHOTS.filter((s) => want.includes(s.name)) : SHOTS.filter((s) => !s.extra);
if (!PASS && shots.some((s) => !s.loggedOut)) {
	console.error('Set PACKRAT_PASS (the admin password; for the dev VM, run make vm-deploy and use make docs-screenshots) to take logged-in screenshots.');
	process.exit(2);
}

const profile = mkdtempSync(join(tmpdir(), 'packrat-shots-'));
const chrome = spawn(process.env.CHROMIUM || 'chromium', ['--headless=new', '--disable-gpu', '--hide-scrollbars', '--ignore-certificate-errors',
	`--remote-debugging-port=${PORT}`, `--user-data-dir=${profile}`, 'about:blank'], { stdio: 'ignore' });
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
let ws, id = 0;
const pending = new Map();
for (let i = 0; i < 50 && !ws; i++) {
	try {
		const p = (await (await fetch(`http://127.0.0.1:${PORT}/json`)).json()).find((x) => x.type === 'page');
		if (p) ws = new WebSocket(p.webSocketDebuggerUrl);
	} catch {}
	await sleep(200);
}
if (!ws) throw new Error('Chromium did not start (set CHROMIUM to its path)');
if (ws.readyState !== WebSocket.OPEN) await new Promise((r) => (ws.onopen = r));
ws.onmessage = (m) => { const d = JSON.parse(m.data); if (d.id && pending.has(d.id)) { pending.get(d.id)(d); pending.delete(d.id); } };
const send = (method, params = {}, ms = 30000) => Promise.race([
	new Promise((r) => { const i = ++id; pending.set(i, r); ws.send(JSON.stringify({ id: i, method, params })); }),
	sleep(ms).then(() => ({ timeout: true }))
]);
const ev = async (expression) => (await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true }, 90000)).result?.result?.value;
// In front: a hidden page draws no frames and its widgets don't load.
const go = async (path) => { await send('Page.navigate', { url: URL + path }); await send('Page.bringToFront'); await sleep(2500); };

try {
	await send('Page.enable');
	await send('Runtime.enable');
	let loggedIn = false;
	let disksBySerial = null;
	for (const s of shots) {
		const [w, h, mobile] = s.size;
		await send('Emulation.setDeviceMetricsOverride', { width: w, height: h, deviceScaleFactor: 1, mobile });
		await go('/login');
		await ev(`localStorage.setItem('packrat-theme', ${JSON.stringify(s.theme)})`);
		if (s.loggedOut && loggedIn) {
			await ev(`fetch('/api/v1/auth/logout', { method: 'POST', headers: { 'X-Packrat': '1' } })`);
			loggedIn = false;
			await go('/login');
		}
		if (!s.loggedOut && !loggedIn) {
			await ev(`(() => { const set = (el, v) => { el.value = v; el.dispatchEvent(new Event('input', { bubbles: true })); };
				set(document.querySelector('input[autocomplete=username]'), ${JSON.stringify(USER)});
				set(document.querySelector('input[type=password]'), ${JSON.stringify(PASS)});
				document.querySelector('form').requestSubmit(); })()`);
			await sleep(3000);
			loggedIn = true;
		}
		// {disk:X}: the name of the disk with serial PRDEV-X right now
		const needs = [s.path, ...(s.steps ?? [])].some((t) => t.includes('{disk:'));
		if (needs && !disksBySerial) {
			disksBySerial = JSON.parse(await ev(`fetch('/api/v1/disks').then((r) => r.json()).then((d) => JSON.stringify(Object.fromEntries(d.disks.map((x) => [x.serial, x.name]))))`) || '{}');
		}
		const disk = (t) => t.replace(/\{disk:([a-z0-9]+)\}/g, (_, x) => {
			const n = disksBySerial?.['PRDEV-' + x];
			if (!n) throw new Error(`${s.name}: no disk with serial PRDEV-${x}`);
			return n;
		});
		if (s.path !== '/login') await go(disk(s.path));
		for (const step of s.steps ?? []) { await ev(disk(step)); await sleep(1200); }
		let clip;
		if (s.full) {
			const ht = await ev('Math.ceil(document.documentElement.scrollHeight)');
			await send('Emulation.setDeviceMetricsOverride', { width: w, height: Math.min(ht, 4000), deviceScaleFactor: 1, mobile });
			await sleep(800);
		}
		// clip: only the card (section, or within) that holds this element
		if (s.clip) {
			const b = JSON.parse(await ev(`JSON.stringify((() => { const r = document.querySelector(${JSON.stringify(s.clip)}).closest(${JSON.stringify(s.within || 'section')}).getBoundingClientRect(); return { x: r.x + scrollX, y: r.y + scrollY, width: r.width, height: r.height }; })())`));
			clip = { x: Math.max(0, b.x - 12), y: Math.max(0, b.y - 12), width: b.width + 24, height: b.height + 24, scale: 1 };
		}
		// Pages that refresh themselves (running jobs) never settle; pause
		// their scripts while capturing.
		await send('Emulation.setScriptExecutionDisabled', { value: true });
		// Headless Chromium stalls on the first capture after some layout
		// changes; a throwaway capture first avoids it.
		await send('Page.captureScreenshot', { format: 'png' }, 15000);
		if (process.env.DEBUG) console.error(s.name, 'warm-up done');
		// It can also stall on every other capture of a page that has stopped
		// changing (the desktop with its settings window), so try again.
		let r;
		for (let a = 0; a < 4 && (!r || r.timeout); a++) {
			if (a && process.env.DEBUG) console.error(s.name, 'capture stalled, trying again');
			r = await send('Page.captureScreenshot', { format: 'png', clip, captureBeyondViewport: !!clip }, 20000);
		}
		await send('Emulation.setScriptExecutionDisabled', { value: false });
		if (r.timeout) { console.error(`${s.name}: screenshot timed out`); continue; }
		writeFileSync(join(OUT, `${s.name}.png`), Buffer.from(r.result.data, 'base64'));
		console.log(`docs/images/${s.name}.png`);
	}
} finally {
	ws.close();
	chrome.kill();
	await sleep(300);
	rmSync(profile, { recursive: true, force: true });
}
process.exit(process.exitCode ?? 0); // send()'s timeouts would keep it alive for 30 s
