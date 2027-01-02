<script>
	// Files (#114, the owner's design Files.dc.html): the shares the signed-in
	// user can read, browsed and changed as that user. Earlier versions and
	// "view as of" come from ZFS and Btrfs snapshots; deleting moves files to the
	// share's recycle bin (14 days). Admins also open every mounted pool and
	// every disk mounted outside a pool, as root (owner, 2026-12-20).
	import { untrack } from 'svelte';
	import { api, filesDownloadURL, filesUpload } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import Modal from '#lib/Modal.svelte';
	import ContextMenu from '#lib/ContextMenu.svelte';
	import CopyReview from '#lib/CopyReview.svelte';
	import CopyTo from '#lib/CopyTo.svelte';
	import RecycleBin from '#lib/RecycleBin.svelte';

	import Viewer from './Viewer.svelte';
	import { DRAG, destination, dragging, dropped, matchesCopy, menuActions, pathOf, previewable, rangeTicks, still, takes, viewKind } from './workspace.js';

	let { initial, places, active, split, hidden, other, pins, pin, changed } = $props();
	const id = $props.id();
	let details = $state(false), sending = $state(0);
	let share = $state(untrack(() => initial.share)), dir = $state(untrack(() => initial.dir)), snap = $state(untrack(() => initial.snap)), view = $state('list'), search = $state('');
	let entries = $state([]), left = $state(0), listErr = $state(''), loading = $state(false);
	let snaps = $state([]), sel = $state(''), checked = $state.raw(new Set()), versions = $state([]);
	// backups (Phase 13): the share's restic snapshots, for admins; a
	// restore from one is reviewed first (review), then runs as a job
	let backups = $state([]), review = $state(null), reviewMsg = $state(''), looked = $state(false), looking = $state(false);
	const isBackup = $derived(snap.startsWith('restic:'));
	const backup = $derived(backups.find((b) => b.id === snap));
	let uploads = $state([]), dialog = $state(''), field = $state(''), busy = $state(false), actErr = $state('');
	let renameFrom = $state('');
	let moveTo = $state(''), moveDir = $state(''), moveList = $state([]);
	// the share's recycle bin, in place of the folder (owner, 2026-12-19)
	let binOpen = $state(false);
	let fileInput = $state(), folderInput = $state();
	// the dialog: open while `dialog` names one; Escape or the backdrop closes it
	let dlgOpen = $state(false);
	$effect(() => { dlgOpen = !!dialog; });
	$effect(() => { if (!dlgOpen) dialog = ''; });

	$effect(() => { details = !split; });
	const all = $derived([...places.shares, ...places.remotes, ...(places.pools ?? []), ...(places.disks ?? [])]);
	const favorite = $derived(pins.some((p) => p.share === share && p.dir === dir));
	const history = $state([]);
	function visit(s, d) {
		if (share && (s !== share || dir !== d)) history.push({ share, dir, snap });
		if (s !== share) snap = '';
		share = s; dir = d; search = ''; sel = ''; selectAll(false); binOpen = false;
	}
	function back() {
		const last = history.pop();
		if (!last) return;
		share = last.share; dir = last.dir; snap = last.snap;
		search = ''; sel = ''; selectAll(false); binOpen = false;
	}
	export function ui() {
		return {
			header, sidebar, actions, transfers, share, dir, snap,
			transfersCount: Number(!!uploads.length) + Number(cp?.step === 'copying' || cp?.step === 'done'),
			path: fullPath, label: dir.split('/').at(-1) || shareName,
			locked: !!sending || busy || cp?.step === 'copying',
			unavailable: readOnly || binOpen || loading || !!listErr
		};
	}
	// where the open folder is, when it's the live one, so a change made in
	// another pane or tab can be shown here too
	// (the recycle bin is the whole place's)
	export const folder = () => (place && !snap ? pathOf(place, binOpen ? '' : dir) : null);
	export function reload() { load(); if (binOpen) bin?.reload(); }
	let bin = $state();
	// this tab changed these folders of a place: every other tab showing one
	// of them, a folder above or one inside reads its list again
	const tell = (id, ...dirs) => { const p = all.find((x) => x.id === id); if (p) changed(initial.id, dirs.map((d) => pathOf(p, d))); };
	$effect(() => {
		if (cp?.step === 'done') {
			const { to, sub, move, place: src, paths } = cp, was = paths[0].split('/').slice(0, -1).join('/');
			untrack(() => {
				tell(to, sub);
				if (move) tell(src, was);
				if (!snap && ((to === share && sub === dir) || (move && src === share && was === dir))) load();
			});
		}
	});
	const place = $derived(all.find((p) => p.id === share));
	// share holds the place's id ("remote:NAME" for a remote, #122); names are shown
	const shareName = $derived(place?.name ?? share);
	const isRemote = $derived(place?.kind === 'remote');
	// a pool or a disk (admins): the whole of it, as root
	const isMount = $derived(place?.kind === 'pool' || place?.kind === 'disk');
	const ENGINE = { zfs: 'ZFS', snapraid: 'SnapRAID', mergerfs: 'mergerfs', mdadm: 'mdadm', btrfs: 'Btrfs', xfs: 'XFS', ext4: 'ext4', exfat: 'exFAT', vfat: 'FAT' };
	const eng = (e) => ENGINE[e] ?? e;
	const mountLine = (p) => `${eng(p.engine)} · ${p.root}${p.mount_read_only ? ' · read-only' : ''}`;
	const mountSub = (p) => (p.kind === 'disk' ? `${p.pool} · ${eng(p.engine)}` : eng(p.engine)) + (p.mount_read_only ? ' · read-only' : '');
	// the share a folder of a pool or disk is (its tag), and the share
	// the open folder is in (where a delete there goes)
	const absOf = (rel) => (place ? place.root.replace(/\/$/, '') + (rel ? '/' + rel : '') : '');
	const shareAtPath = (abs) => places?.shares.find((p) => p.root.replace(/\/$/, '') === abs);
	const inShare = $derived(isMount ? places?.shares.filter((p) => (absOf(dir) + '/').startsWith(p.root.replace(/\/$/, '') + '/')).sort((a, b) => b.root.length - a.root.length)[0] : null);
	// a share the person can only read offers no writing either (#271)
	const readOnly = $derived(!!places.read_only || !!snap || !!place?.mount_read_only || place?.can_write === false);
	const rootNote = "share permissions don't limit you here, and changes are made as root (new files are root's). Folders that are shares are marked; open them under Shares to act as a user.";
	const join = (a, b) => (a && b ? a + '/' + b : a || b);

	// Listings can overlap: only the newest request's answer is shown, and
	// only while it is still for the place, folder and snapshot on screen,
	// so row actions never pair a name with another folder (#148).
	let loadSeq = 0;
	async function load() {
		if (!share) return;
		const s = share, d = dir, n = snap, h = hidden, seq = ++loadSeq;
		const current = () => seq === loadSeq && s === share && d === dir && n === snap;
		loading = true;
		try { const r = await api.filesList(s, d, n, h); if (current()) { entries = r.entries; left = r.hidden ?? 0; listErr = ''; checked = still(checked, entries); if (baseline) baseline = still(baseline, entries); } }
		catch (e) { if (current()) { entries = []; listErr = e.message; selectAll(false); } }
		if (seq === loadSeq) loading = false;
	}
	// a new place or folder starts empty rather than showing the old rows
	// ...and nothing picked in one view carries into another (#270): a
	// selection made on a snapshot isn't the live files
	$effect(() => { hidden; if (untrack(() => loadSeq)) untrack(load); });
	$effect(() => { share; dir; snap; entries = []; left = 0; listErr = ''; sel = ''; selectAll(false); if (untrack(() => ['pick', 'plan', 'review'].includes(cp?.step))) { cp = null; cpPlan = null; } review = null; untrack(load); });
	// a place starts with no snapshots; inside it they are the open
	// folder's: a share can span ZFS datasets, each with its own snapshots,
	// so they're read again for each folder, and the list on screen stays
	// until the new one is here
	$effect(() => { share; snaps = []; backups = []; });
	let snapSeq = 0;
	$effect(() => {
		const p = place, d = dir, seq = ++snapSeq;
		if (p && (p.snapshots || places?.admin) && p.kind !== 'remote') api.filesSnapshots(p.id, d).then((r) => { if (seq === snapSeq) { snaps = p.snapshots ? r.snapshots : []; backups = r.backups ?? []; } }).catch(() => {});
	});
	// the snapshot on screen when the open folder is on a dataset without it
	const strayed = $derived(!!snap && !snap.startsWith('restic:') && !!snaps.length && !snaps.some((s) => s.id === snap));
	// like listings: only the newest request's answer, and only while it
	// is still for the place, folder, snapshot and file on screen (#296)
	let verSeq = 0;
	$effect(() => {
		const e = entries.find((x) => x.name === sel);
		versions = []; looked = false;
		const seq = ++verSeq;
		if (e && !e.dir && place?.snapshots && !snap) {
			const s = share, d = dir, n = snap, name = e.name;
			api.filesVersions(s, join(d, name)).then((r) => { if (seq === verSeq && share === s && dir === d && snap === n && sel === name) versions = r.versions; }).catch(() => {});
		}
	});

	function openShare(p) { visit(p.id, ''); snap = ''; }
	function go(d) { visit(share, d); }
	function open(e) {
		if (e.dir) go(join(dir, e.name));
		else { sel = e.name; details = true; }
	}
	// A file opened in the page (owner, 2027-01-02): its name, '' for none.
	// Double-click opens it, or downloads what a browser can't show.
	let viewing = $state('');
	const viewables = $derived(shown.filter(viewKind));
	function launch(e, ev) {
		if (e.dir || ev.shiftKey) return;
		if (viewKind(e)) viewing = e.name;
		else location.href = dl([join(dir, e.name)]);
	}
	const crumbs = $derived([{ label: shareName, to: '' }, ...dir.split('/').filter(Boolean).map((n, i, a) => ({ label: n, to: a.slice(0, i + 1).join('/') }))]);
	const shown = $derived(search ? entries.filter((e) => e.name.toLowerCase().includes(search.toLowerCase())) : entries);
	const picked = $derived([...checked]);
	// Select all (owner, 2026-12-19): the header's box, the selection bar
	// and Ctrl/Cmd+A pick every item the folder shows (the filter's)
	const allPicked = $derived(shown.length > 0 && shown.every((e) => checked.has(e.name)));
	function selectAll(on = true) {
		anchor = ''; baseline = null;
		checked = new Set(on ? shown.map((e) => e.name) : []);
	}
	function tick(name, on) {
		anchor = name; baseline = null;
		const next = new Set(checked);
		if (on) next.add(name); else next.delete(name);
		checked = next;
	}
	// Shift+click anywhere on an item ticks the range from the last one
	// clicked (owner, 2027-01-01); it opens nothing. Caught before the
	// item's own buttons and box see it.
	let anchor = '', baseline = null;
	function clicked(ev) {
		const row = ev.target.closest('[data-name]'), name = row?.dataset.name;
		if (name === undefined || ev.target.closest('a')) return;
		if (!ev.shiftKey) { anchor = name; baseline = null; return; }
		ev.preventDefault();
		ev.stopPropagation();
		if (!shown.some((e) => e.name === anchor)) { anchor = name; baseline = null; }
		// Rebuild from the original selection so shrinking a range keeps
		// an independent tick even when the previous range covered it.
		baseline ??= checked;
		checked = rangeTicks(shown.map((e) => e.name), baseline, anchor, name);
		// the browser puts a box back as it was when its click is canceled
		const box = row.querySelector('input[type=checkbox]');
		setTimeout(() => { box.checked = checked.has(name); });
	}
	// Shift+click would also select the text in between
	const noText = (ev) => { if (ev.shiftKey && ev.target.closest('[data-name]')) ev.preventDefault(); };
	function keys(ev) {
		if (!active || binOpen || document.querySelector('dialog[open]')) return;
		if (!(ev.key === 'a' || ev.key === 'A') || !(ev.ctrlKey || ev.metaKey) || ev.altKey || dialog || !shown.length) return;
		const t = ev.target;
		if (t?.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t?.tagName)) return; // typing: the field's own select-all
		ev.preventDefault();
		selectAll(true);
	}
	// one file picked: download it as it is, not in a .zip (#126)
	const pickedFile = $derived(picked.length === 1 ? entries.find((e) => e.name === picked[0] && !e.dir) : null);
	const selEntry = $derived(entries.find((x) => x.name === sel && !x.dir));
	const ext = (n) => (n.includes('.') ? n.split('.').pop().toUpperCase() : '');
	let failed = $state({});
	$effect(() => { share; dir; failed = {}; });
	// Previews use the existing authenticated download route. Avoid fetching
	// large originals, remote files and historical versions in the background.
	const preview = (e) => !snap && !isRemote && !failed[e.name] && previewable(e, view);
	const isImg = (n) => /\.(jpe?g|png|gif|webp|heic)$/i.test(n);
	const when = (t) => { const d = new Date(t), now = new Date(); return d.toDateString() === now.toDateString() ? `Today ${d.toTimeString().slice(0, 5)}` : d.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' }); };
	const snapLabel = (s) => `${new Date(s.taken).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })} · ${s.id}`;
	const backupLabel = (b) => `${new Date(b.taken).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })} · ${b.plan}`;
	// the repositories the share's backups are in, for the picker's groups
	const backupGroups = $derived([...new Set(backups.map((b) => b.repository))].map((r) => ({ repo: r, where: backups.find((b) => b.repository === r).where, items: backups.filter((b) => b.repository === r) })));
	const ICON = {
		dir: 'M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z',
		img: 'M5 4h14a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1zM4 16l5-5 4 4 2-2 5 5M15.5 8.5h.01',
		file: 'M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8zM14 3v5h5'
	};
	const icon = (e) => (e.dir ? ICON.dir : isImg(e.name) ? ICON.img : ICON.file);
	const fullPath = $derived(place ? (isRemote ? place.root + dir : place.root + (dir ? '/' + dir : '')) : '');
	const dl = (paths, zip = false) => filesDownloadURL({ place: share, path: paths, snapshot: snap, zip: zip ? '1' : '' });
	// shell-quoted, and with the snapshot a file was picked in (#295)
	const shq = (v) => (/^[A-Za-z0-9_\/.:@%+=,-]+$/.test(v) ? v : `'${v.replaceAll("'", `'\\''`)}'`);
	const snapArg = $derived(snap ? ' --snapshot ' + shq(snap) : '');
	const pkr = $derived(selEntry ? `pkr files get ${shq(share + ':' + join(dir, selEntry.name))}${snapArg}` : `pkr files ls ${shq(share + ':' + (dir || '/'))}${snapArg}`);

	// dirs: the folders fn changes. The other tabs hear of a failure too:
	// several items are moved one by one, so some may have been.
	async function act(fn, ...dirs) {
		const s = share;
		busy = true; actErr = '';
		try { await fn(); dialog = ''; selectAll(false); await load(); } catch (e) { actErr = e.message; load(); }
		tell(s, ...dirs);
		busy = false;
	}
	const mkdir = () => act(() => api.filesMkdir(share, join(dir, field.trim())), dir);
	const rename = () => act(async () => { await api.filesRename(share, join(dir, renameFrom), join(dir, field.trim())); if (sel === renameFrom) sel = field.trim(); }, dir);
	const trash = () => act(async () => { await api.filesTrash(share, delTargets.map((n) => join(dir, n))); sel = ''; }, dir);
	const restore = () => (isBackup ? reviewRestore() : act(async () => { await api.filesRestore(share, snap, picked.map((n) => join(dir, n)), dir); snap = ''; }, dir));
	// a restore from a backup: its review (size, where it comes from, room,
	// the staging folder), then a job (Phase 13, Q29)
	async function reviewRestore() {
		busy = true; actErr = ''; reviewMsg = '';
		try { review = { paths: picked.map((n) => join(dir, n)), plan: (await api.filesRestorePlan(share, snap, picked.map((n) => join(dir, n)), dir)).plan }; }
		catch (e) { actErr = e.message; }
		busy = false;
	}
	async function applyRestore() {
		busy = true; actErr = '';
		try { const r = await api.filesRestoreApply(share, snap, review.paths, dir, review.plan.revision); reviewMsg = `Started job ${r.job.id}: the files come back where they were when it's done.`; review = null; selectAll(false); }
		catch (e) { actErr = e.message; }
		busy = false;
	}
	// Look in backups: the file in its plans' newest backups, in one go (Q27)
	async function lookInBackups() {
		const e = selEntry, s = share, d = dir;
		if (!e) return;
		looking = true;
		try { const r = await api.filesVersions(s, join(d, e.name), true); if (share === s && dir === d && sel === e.name) { versions = [...versions, ...r.versions]; looked = true; } }
		catch (err) { actErr = err.message; }
		looking = false;
	}
	// in the same place a move is a rename, done at once; to another place,
	// or to another dataset in this one, it's a job with a review
	async function move() {
		if (moveTo !== share) return reviewMove();
		const s = share, d = dir, to = moveDir;
		let far = false;
		await act(async () => {
			for (const n of picked) {
				try { await api.filesRename(s, join(d, n), join(to, n)); }
				catch (e) { far = e.code === 'other_fs'; throw e; }
			}
		}, d, to);
		if (far) { // the ones already moved are no longer ticked
			await load();
			if (picked.length) await reviewMove();
		}
	}
	async function reviewMove() {
		cpPlan = null;
		cp = { step: 'plan', move: true, place: share, paths: picked.map((n) => join(dir, n)), to: moveTo, sub: moveDir, job: null, msg: '', error: '' };
		const c = cp;
		await reviewCopy();
		if (cp !== c) return;
		if (c.step === 'review') dialog = '';
		else { actErr = c.error; cp = null; }
	}
	const delTargets = $derived(dialog === 'delete-one' ? [sel] : picked);
	// where a delete in a pool or disk goes: the share's bin inside a
	// share's folder, else the bin at the top of the pool or disk
	const mountDelNote = $derived(!isMount ? '' : place.mount_read_only ? 'Nothing can change on a disk mounted read-only.'
		: inShare ? `This folder is in the share ${inShare.name}: deletes go to its recycle bin for 14 days, as they do from the share.`
		: `Deletes go to a recycle bin at the top of ${place.engine === 'zfs' ? 'the dataset' : place.name} (.recycle, for admins) for 14 days.`);
	// Copy to… (admins; Phase 16): between shares, pools and disks with a
	// review first, or to or from a remote, as a job (CopyTo.svelte). It
	// stays open while its job runs, whatever folder is on screen.
	let cp = $state(null), cpPlan = $state(null);
	const canPut = (p) => p.can_write !== false && !p.mount_read_only;
	const copyTargets = $derived(!places ? [] : (isRemote ? places.shares : [...places.shares, ...(places.pools ?? []), ...(places.disks ?? []), ...places.remotes]).filter(canPut));
	function openCopy() {
		cpPlan = null;
		const target = destination(other, copyTargets, share, dir);
		cp = { step: 'pick', place: share, paths: picked.map((n) => join(dir, n)), to: target?.share ?? (copyTargets.find((p) => p.id !== share) ?? copyTargets[0])?.id ?? '', sub: target?.dir ?? '', job: null, msg: '', error: '' };
	}
	// the pick step follows the selection
	$effect(() => {
		const p = picked.map((n) => join(dir, n));
		if (untrack(() => cp?.step) !== 'pick') return;
		if (p.length) untrack(() => { cp.paths = p; }); else cp = null;
	});
	async function reviewCopy(replace = cp.step === 'done' ? cp.replace : '') {
		const c = cp, step = c.step;
		busy = true; c.error = c.msg = '';
		try {
			const plan = await api.filesCopyPlan(c.place, c.paths, c.to, c.sub, replace, !!c.move);
			if (cp !== c || c.step !== step) return;
			if (!matchesCopy(plan, c)) {
				c.error = `The selection or destination changed. Review the ${c.move ? 'move' : 'copy'} again.`;
				return;
			}
			c.replace = plan.replace ?? '';
			cpPlan = plan;
			c.step = 'review';
		} catch (e) {
			c.error = e.message;
			if (c.step === 'done' && !c.move) c.step = 'pick';
		} finally { busy = false; }
	}
	async function startCopy() {
		const c = cp;
		busy = true; c.error = '';
		try {
			// Submit only the fields displayed in the review, never a later picker value.
			const plan = cpPlan;
			c.job = await api.filesCopy(plan.place, plan.paths, plan.to_place, plan.to, plan.revision, plan.replace, !!plan.move);
			if (c.move) selectAll(false);
			c.step = 'copying'; cp = c; cpPlan = null;
		} catch (e) { if (cp === c) c.error = e.message; else actErr = e.message; }
		busy = false;
	}
	async function copyRemote() {
		const c = cp;
		busy = true; c.error = '';
		try {
			const j = await api.filesCopy(c.place, c.paths, c.to, c.sub);
			c.msg = `Started job ${j.id}: ${j.title}. Follow it on the Jobs page.`;
		} catch (e) { if (cp === c) c.error = e.message; else actErr = e.message; }
		busy = false;
	}
	async function cancelCopy() {
		busy = true;
		try { await (places.admin ? api.cancelJob : api.filesJobCancel)(cp.job.id); } catch (e) { cp.error = e.message; }
		busy = false;
	}
	function closeCopy() { cp = null; cpPlan = null; load(); }
	function openCopied() {
		const p = [...places.shares, ...(places.pools ?? []), ...(places.disks ?? [])].find((x) => x.id === cp.to), sub = cp.sub;
		closeCopy();
		if (p) { visit(p.id, sub); snap = ''; }
	}

	const canCopy = $derived(!!places.admin && !snap && !places.read_only && copyTargets.length > 0);
	const openRename = (name) => { renameFrom = field = name; actErr = ''; dialog = 'rename'; };
	const openDelete = () => { actErr = ''; dialog = 'delete'; };
	const openMkdir = () => { field = ''; actErr = ''; dialog = 'mkdir'; };

	// The right-click menu (owner, 2027-01-01): { x, y, names }. Nothing is
	// ticked until an action that works on the ticked items is picked, so the
	// list doesn't move under the menu.
	let ctx = $state(null);
	function menu(ev) {
		if (ev.target.closest('aside')) return; // the browser's own, to copy a path
		ev.preventDefault();
		const name = ev.target.closest('[data-name]')?.dataset.name;
		let { clientX: x, clientY: y } = ev;
		if (!x && !y) ({ left: x, bottom: y } = ev.target.getBoundingClientRect()); // from the keyboard
		ctx = { x, y, names: name === undefined ? [] : checked.has(name) ? picked : [name] };
	}
	const ctxItems = $derived.by(() => {
		if (!ctx) return [];
		const { names } = ctx, [name] = names, paths = names.map((n) => join(dir, n));
		const on = (fn) => () => { anchor = ''; baseline = null; checked = new Set(names); fn(); };
		const all = {
			open: { label: 'Open', run: () => go(paths[0]) },
			details: { label: 'Details', run: () => { sel = name; details = true; } },
			download: { label: 'Download', run: () => { location.href = dl(paths); } },
			view: { label: 'Open', run: () => { sel = name; viewing = name; } },
			zip: { label: 'Download as .zip', run: () => { location.href = dl(paths, true); } },
			restore: { label: isBackup ? 'Restore…' : 'Restore', disabled: busy, run: on(restore) },
			copy: { label: 'Copy to…', disabled: busy || cp?.step === 'copying', run: on(openCopy) },
			move: { label: 'Move to…', disabled: busy || cp?.step === 'copying', run: on(() => openMove()) },
			rename: { label: 'Rename…', disabled: busy, run: () => openRename(name) },
			delete: { label: names.length > 1 ? `Delete ${names.length} items…` : 'Delete…', bad: true, disabled: busy, run: on(openDelete) },
			mkdir: { label: 'New folder…', disabled: busy, run: openMkdir },
			upload: { label: 'Upload files…', run: () => fileInput?.click() },
			uploadFolder: { label: 'Upload folder…', run: () => folderInput?.click() },
			selectAll: { label: 'Select all', disabled: !shown.length || allPicked, run: () => selectAll(true) },
			refresh: { label: 'Refresh', run: load }
		};
		const what = entries.filter((e) => names.includes(e.name));
		const canRestore = !!snap && place?.can_write !== false && !places.read_only;
		return menuActions(what, { readOnly: readOnly || !place, canCopy, canRestore, isBackup, canView: !!viewKind(what[0]) }).map((a) => a && all[a]);
	});

	// where items of this place can go: remotes are for copies only
	const moveTargets = $derived(isRemote ? [place] : [['Shares', places.shares], ['Pools', places.pools ?? []], ['Mounted disks', places.disks ?? []]].flatMap(([group, l]) => l.filter(canPut).map((p) => ({ ...p, group }))));
	const moveName = $derived(all.find((p) => p.id === moveTo)?.name ?? moveTo);
	async function openMove(to = share, sub = dir) { moveTo = to; moveDir = sub; dialog = 'move'; actErr = ''; await loadMove(); }
	let moveSeq = 0;
	async function loadMove() {
		const s = ++moveSeq, here = moveTo === share && moveDir === dir;
		let l = [];
		try { l = (await api.filesList(moveTo, moveDir, '', hidden)).entries.filter((e) => e.dir && !(here && picked.includes(e.name))); } catch { /* none */ }
		if (s === moveSeq) moveList = l;
	}

	// Files, or a whole folder (owner, 2026-12-07): a folder's files come
	// with their path inside it (webkitRelativePath), and its folders are
	// made first, parents before children; one already there is used as it
	// is. Each file goes into the folder the upload started in, even if the
	// user browses elsewhere meanwhile (#147).
	// Dropped files (owner, 2027-01-02) go the same way, into the folder
	// they were dropped on; dirs are their folders, empty ones too.
	async function upload(files, into = dir, dirs = []) {
		sending++;
		try { await sendFiles(files.map((f) => (f.file ? f : { file: f, path: f.webkitRelativePath || f.name })), into, dirs); } finally { sending--; }
	}
	async function sendFiles(files, d, folders) {
		const s = share;
		const dirs = new Set(folders);
		for (const f of files) {
			const parts = f.path.split('/').slice(0, -1);
			parts.forEach((_, k) => dirs.add(parts.slice(0, k + 1).join('/')));
		}
		const made = {};
		for (const sub of [...dirs].sort((a, b) => a.split('/').length - b.split('/').length || a.localeCompare(b))) {
			try { await api.filesMkdir(s, join(d, sub)); }
			catch (e) { if (e.code !== 'exists') made[sub] = e.message; }
		}
		const to = join(all.find((p) => p.id === s)?.name ?? s, d);
		// a folder without files in it says so itself
		for (const [sub, err] of Object.entries(made)) {
			if (!files.some((f) => f.path.startsWith(sub + '/'))) uploads = [...uploads, { to, name: sub, size: 0, sent: 0, err }];
		}
		for (const { file, path } of files) {
			const u = { to, name: path, size: file.size, sent: 0, err: '' };
			uploads = [...uploads, u];
			const i = uploads.length - 1;
			const bad = Object.keys(made).find((sub) => path.startsWith(sub + '/'));
			if (bad) { uploads[i].err = `its folder ${bad} couldn't be made: ${made[bad]}`; continue; }
			try { await filesUpload(s, join(d, path), file, (n) => { uploads[i].sent = n; }); uploads[i].sent = file.size; }
			catch (e) { uploads[i].err = e.message; }
		}
		await load();
		tell(s, d);
	}
	// over: where a drop would go: null (nowhere), '' (the open folder) or
	// the folder under the pointer.
	let over = $state(null);
	const canDrop = $derived(!readOnly && !!place && !listErr && !binOpen);
	const outside = (ev) => ev.dataTransfer?.types.includes('Files');
	const folderAt = (ev) => { const n = ev.target.closest('[data-name]')?.dataset.name; return n !== undefined && entries.some((e) => e.name === n && e.dir) ? n : ''; };
	// Items dragged from one pane to the other (owner, 2027-01-02). The drop
	// only opens Move to… there: nothing moves before it's confirmed.
	const canDrag = $derived(split && !readOnly && !isRemote && !!place && !busy && cp?.step !== 'copying');
	const inside = (ev) => ev.dataTransfer?.types.includes(DRAG);
	const takesHere = (ev) => canDrop && !isRemote && takes(dragging.now, initial.id, pathOf(place, join(dir, folderAt(ev))));
	function dragStart(ev) {
		const name = ev.target.dataset?.name;
		if (name === undefined || !canDrag) return; // a link or text in it
		const names = checked.has(name) ? picked : [name];
		ev.dataTransfer.setData(DRAG, '');
		ev.dataTransfer.effectAllowed = 'move';
		const s = share, d = dir;
		dragging.now = {
			from: initial.id, folder: pathOf(place, d), paths: names.map((n) => pathOf(place, join(d, n))),
			move(to, sub) {
				if (share !== s || dir !== d || snap) return;
				anchor = ''; baseline = null; checked = new Set(names);
				openMove(to, sub);
			}
		};
	}
	const dragEnd = () => { dragging.now = null; };
	let moving = $state(false); // what's over it is from the other pane
	function dragOver(ev) {
		moving = inside(ev);
		if (moving ? !takesHere(ev) : !outside(ev) || !canDrop) { over = null; return; }
		ev.preventDefault();
		ev.dataTransfer.dropEffect = moving ? 'move' : 'copy';
		over = folderAt(ev);
	}
	function dragLeave(ev) { if (!ev.currentTarget.contains(ev.relatedTarget)) over = null; }
	async function drop(ev) {
		const into = join(dir, folderAt(ev));
		over = null;
		if (inside(ev)) {
			ev.preventDefault();
			if (takesHere(ev)) dragging.now.move(share, into);
			return;
		}
		if (!outside(ev) || !canDrop) return;
		ev.preventDefault();
		const s = share, got = await dropped(ev.dataTransfer);
		if (share !== s) { actErr = 'You opened another place while the files were read. Drop them again.'; return; }
		if (got.failed.length) actErr = `The browser couldn't read ${got.failed.slice(0, 3).join(', ')}${got.failed.length > 3 ? ` and ${got.failed.length - 3} more` : ''}.`;
		if (got.files.length || got.dirs.length) await upload(got.files, into, got.dirs);
	}
	const upTotal = $derived(uploads.reduce((a, u) => a + u.size, 0));
	const upSent = $derived(uploads.reduce((a, u) => a + u.sent, 0));
	const upDone = $derived(!sending && uploads.length > 0 && uploads.every((u) => u.sent >= u.size || u.err));
</script>

<svelte:window onkeydown={keys} />

{#snippet header()}
	<header class="row head">
		<h1>Files</h1>
		<label class="search"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="7" /><path d="M20 20l-3.5-3.5" /></svg>
			<span class="sr">Search this folder</span><input type="search" bind:value={search} placeholder="Search {shareName || 'files'}" /></label>
		<button class="btn" disabled={readOnly || !place || binOpen} onclick={openMkdir}>New folder</button>
		<button class="btn" disabled={readOnly || !place || binOpen} onclick={() => folderInput.click()}>Upload folder</button>
		<button class="primary" disabled={readOnly || !place || binOpen} onclick={() => fileInput.click()}><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M12 16V4M7 9l5-5 5 5M4 20h16" /></svg>Upload</button>
		<input type="file" multiple hidden bind:this={fileInput} onchange={(e) => { upload([...e.currentTarget.files]); e.currentTarget.value = ''; }} />
		<input type="file" webkitdirectory multiple hidden bind:this={folderInput} onchange={(e) => { upload([...e.currentTarget.files]); e.currentTarget.value = ''; }} />
	</header>
	{#if places?.read_only}<p class="note info">Packrat is in read-only mode: you can browse and download, but not change files.</p>{/if}

{/snippet}

{#snippet actions()}
	{#if !binOpen}
		{#if canCopy}
			<button class="ghost" disabled={!picked.length || busy || cp?.step === 'copying'} onclick={openCopy}>Copy to…</button>
		{/if}
		{#if !readOnly}
			<button class="ghost" disabled={!picked.length || busy || cp?.step === 'copying'} onclick={() => openMove()}>Move to…</button>
			<button class="ghost" disabled={picked.length !== 1 || busy} onclick={() => openRename(picked[0])}>Rename</button>
			<button class="ghost" disabled={!picked.length || busy} onclick={openDelete}>Delete</button>
		{/if}
		<button class="ghost" aria-pressed={details} onclick={() => details = !details}>Details</button>
	{/if}
{/snippet}

{#snippet sidebar()}
	<div class="placecol" class:compact={split}>
	{#if pins.length}
		<nav aria-label="Favorites" class="card places">
			<div class="kicker">Favorites</div>
			{#each pins as f}
				{@const name = all.find((p) => p.id === f.share)?.name}
				<button onclick={() => { visit(f.share, f.dir); snap = ''; }} title={join(name, f.dir)}>
					<span class="col">{f.dir.split('/').at(-1) || name}{#if f.dir}<span class="small muted">{name}</span>{/if}</span>
				</button>
			{/each}
		</nav>
	{/if}
	<nav aria-label="Shares" class="card places">
		<div class="kicker">Shares</div>
		{#each places.shares as p (p.name)}
			<button aria-current={p.id === share ? 'page' : undefined} onclick={() => openShare(p)}>
				<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" aria-hidden="true"><path d={ICON.dir} /></svg>
				<span class="col"><span class="mono">{p.name}</span><span class="small muted" title={p.root}>{p.pool ? `${p.pool} · ${p.engine === 'zfs' ? 'ZFS' : p.engine === 'snapraid' ? 'SnapRAID' : p.engine}` : p.root}</span></span>
			</button>
		{:else}<p class="small muted" style="padding: 6px 10px">No shares you can open.</p>{/each}
		<p class="small muted foot">{places.admin ? 'As an admin you see every share.' : 'You see the shares your account can read. Changes are made as you, with the share\'s permissions.'}</p>
	</nav>
		{#if places.admin}
		<nav aria-label="Pools and disks" class="card places">
			<div class="row kickrow"><span class="kicker">Pools and disks</span><span class="adminpill">Admins</span></div>
			{#each places.pools ?? [] as p (p.id)}
				<button aria-current={p.id === share ? 'page' : undefined} onclick={() => openShare(p)}>
					<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round" aria-hidden="true"><ellipse cx="12" cy="6" rx="8" ry="3" /><path d="M4 6v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3" /></svg>
					<span class="col"><span class="mono">{p.name}</span><span class="small muted">{mountLine(p)}</span></span>
				</button>
			{:else}<p class="small muted" style="padding: 0 10px">No mounted pools.</p>{/each}
			{#if places.disks?.length}
				<div class="kicker sub">Mounted disks</div>
				{#each places.disks as p (p.id)}
					<button aria-current={p.id === share ? 'page' : undefined} onclick={() => openShare(p)}>
						<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round" aria-hidden="true"><rect x="3" y="6" width="18" height="12" rx="2" /><path d="M7 14h.01M11 14h6" /></svg>
						<span class="col"><span class="mono">{p.name}</span><span class="small muted">{mountLine(p)}</span></span>
					</button>
				{/each}
			{/if}
			<p class="small muted foot">Every mounted pool and every disk mounted outside a pool (<a href="/storage#single-h">Storage › Single disks</a>), opened as root. The system disk isn't listed.</p>
		</nav>
		<nav aria-label="Remotes" class="card places">
			<div class="kicker">Remotes</div>
			{#each places.remotes as p (p.id)}
				<button aria-current={p.id === share ? 'page' : undefined} onclick={() => openShare(p)}>
					<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" aria-hidden="true"><path d="M7 18a4 4 0 0 1-.6-8A6 6 0 0 1 18 9a4.5 4.5 0 0 1-.5 9z" /></svg>
					<span class="col"><span class="mono">{p.name}</span><span class="small muted">{p.engine}</span></span>
				</button>
			{:else}<p class="small muted" style="padding: 0 10px">None yet.</p>{/each}
			<p class="small muted foot">rclone remotes, for admins. Add and mount them under <a href="/storage/remotes">Storage › Remotes</a>.</p>
		</nav>
		{/if}
	</div>

{/snippet}

			<div class="main" class:split>

				<div class="row bar1">
					<nav aria-label="Path" class="crumbs">
						<button aria-label="Back" disabled={!history.length} onclick={back}>←</button>
						<button aria-label="Up" disabled={!dir} onclick={() => go(dir.split('/').slice(0, -1).join('/'))}>↑</button>
						<button aria-label="Refresh" onclick={load}>↻</button>
						{#if place && !snap && !binOpen}
							<button aria-label="Favorite folder" aria-pressed={favorite} title={favorite ? 'Remove from favorites' : 'Add to favorites'} onclick={() => pin(share, dir)}>{favorite ? '★' : '☆'}</button>
						{/if}
						{#each crumbs as c, i (c.to)}{#if i}<span class="muted" aria-hidden="true">/</span>{/if}<button class="mono" aria-current={i === crumbs.length - 1 ? 'page' : undefined} onclick={() => go(c.to)}>{c.label}</button>{/each}
					</nav>
					<div class="row" style="margin-left: auto; gap: 8px">
						{#if place && !isRemote}<button class="btn bintoggle" aria-pressed={binOpen} onclick={() => { binOpen = !binOpen; snap = ''; }}><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13" /></svg>Recycle bin</button>{/if}
						{#if place?.snapshots || backups.length || snap}<label class="small muted row" style="gap: 8px">View as of
							<select bind:value={snap} disabled={!place?.snapshots && !backups.length}>
								<option value="">{place?.snapshots || backups.length ? 'Now (live)' : isRemote ? 'Now · remotes have no snapshots' : `Now · no snapshots on ${place?.engine ?? 'this pool'}`}</option>
								{#if strayed}<option value={snap}>{snap} · not of this folder</option>{/if}
								{#if backups.length && snaps.length}<optgroup label="Snapshots">{#each snaps as s (s.id)}<option value={s.id}>{snapLabel(s)}</option>{/each}</optgroup>{:else}{#each snaps as s (s.id)}<option value={s.id}>{snapLabel(s)}</option>{/each}{/if}
								{#each backupGroups as g (g.repo)}<optgroup label="Backups · {g.repo} ({g.where.split(' · ')[0]})">{#each g.items as b (b.id)}<option value={b.id}>{backupLabel(b)}</option>{/each}</optgroup>{/each}
							</select>
						</label>{/if}
						<div class="seg" role="group" aria-label="Layout"><button aria-pressed={view === 'list'} onclick={() => (view = 'list')}>List</button><button aria-pressed={view === 'grid'} onclick={() => (view = 'grid')}>Grid</button></div>
					</div>
				</div>

				{#if isMount}
					{#if split}
						<details class="note info"><summary>The whole {place.kind}, as root</summary>{rootNote}</details>
					{:else}
						<p class="note info rootnote"><svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3l8 3v6c0 4.5-3.4 8.3-8 9-4.6-.7-8-4.5-8-9V6z" /></svg><span>The whole {place.kind}, as root: {rootNote}</span></p>
					{/if}
					{#if place.mount_read_only}<p class="note warn"><strong>{place.name}</strong> is mounted read-only: browse, download and copy off; nothing on the disk changes.{#if place.kind === 'disk'}{' '}To write to it, mount it read-write on <a href="/storage/disks/{place.pool}">its disk page</a>.{/if}</p>{/if}
				{/if}
				{#if snap && isBackup}
					<div class="note info row" role="status" style="gap: 12px">
						<span>Read-only: <strong>{shareName}</strong> as it was in the backup of {backup ? new Date(backup.taken).toLocaleString(undefined, { weekday: 'short', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : snap} (plan <span class="mono">{backup?.plan}</span>, in <span class="mono">{backup?.repository}</span>, {backup?.where.split(' · ')[0]}). Folders are read from the backup as you open them. Backups show here for admins only.</span>
						<button class="btn" style="margin-left: auto" onclick={() => { snap = ''; review = null; }}>Back to now</button>
					</div>
				{:else if snap}
					<div class="note info row" role="status" style="gap: 12px">
						<span>Read-only: <strong>{shareName}</strong> as it was in {snap}. Pick files and press Restore to copy them back.</span>
						<button class="btn" style="margin-left: auto" onclick={() => (snap = '')}>Back to now</button>
					</div>
				{/if}
				{#if reviewMsg}<p class="note ok row" role="status" style="gap: 12px"><span>{reviewMsg}</span><a class="btn" style="margin-left: auto" href="/jobs">Jobs</a></p>{/if}
				{#if review}
					<section class="card det" aria-labelledby="{id}-rv-h">
						<h3 id="{id}-rv-h">Restore {review.plan.paths.length} {review.plan.paths.length === 1 ? 'item' : 'items'} from the backup</h3>
						<p class="small" style="margin: 0">Into <span class="mono">{review.plan.into[review.plan.paths[0]]}</span>, where {review.plan.paths.length === 1 ? 'it was' : 'they were'}. A name that's taken gets “(restored)”, so nothing is overwritten.</p>
						{#each review.plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
						{#each review.plan.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
						<pre class="mono code">{review.plan.commands.join('\n')}</pre>
						<div class="mono small muted">Same thing from a terminal: {review.plan.pkr}</div>
						<div class="row" style="gap: 8px"><button class="btn" onclick={() => (review = null)}>Back</button><button class="primary" disabled={!!places.read_only || busy} onclick={applyRestore}>{busy ? 'Starting…' : 'Restore'}</button></div>
					</section>
				{/if}
				{#if cp?.step === 'review' && cpPlan}
					<CopyReview plan={cpPlan} toName={copyTargets.find((p) => p.id === cpPlan.to_place)?.name ?? cpPlan.to_place} {busy} error={cp.error} admin={places.admin} onback={() => { cpPlan = null; if (cp.move) { const { to, sub } = cp; cp = null; openMove(to, sub); return; } cp.error = ''; cp.step = 'pick'; }} onreplace={reviewCopy} onstart={startCopy} />
				{/if}
				{#if binOpen && place && !isRemote}
					<RecycleBin bind:this={bin} {place} admin={places.admin} readOnly={!!places.read_only || place.can_write === false} snapshots={!!place.snapshots} onclose={() => (binOpen = false)} onrestored={() => { load(); tell(share, ''); }} />
				{:else}
				{#if picked.length}
					<div class="selbar row">
						<strong>{picked.length} {picked.length === 1 ? 'item' : 'items'} selected</strong>
						{#if !allPicked}<button class="ghost" onclick={() => selectAll(true)}>Select all {shown.length}</button>{/if}
						<span style="margin-left: auto"></span>
						{#if snap && place?.can_write !== false}<button class="primary" disabled={!!places.read_only || busy} onclick={restore}>{isBackup ? 'Restore…' : 'Restore'}</button>{/if}
						{#if pickedFile}<a class="ghost" href={dl([join(dir, pickedFile.name)])}>Download</a>{:else if isBackup && picked.length > 1}<span class="small muted">From a backup, download one item at a time</span>{:else}<a class="ghost" href={dl(picked.map((n) => join(dir, n)), true)}>Download as .zip</a>{/if}
						<button class="ghost" aria-label="Clear selection" onclick={() => selectAll(false)}>✕</button>
					</div>
				{/if}
				{#if actErr && !dialog}<p class="note err">{actErr}</p>{/if}

				<!-- svelte-ignore a11y_no_static_element_interactions, a11y_click_events_have_key_events (the toolbar has the same actions, and each item its box) -->
				<div class="row content" oncontextmenu={menu} onclickcapture={clicked} onmousedown={noText} ondragstart={dragStart} ondragend={dragEnd} ondragover={dragOver} ondragleave={dragLeave} ondrop={drop}>
					<section aria-label="Folder contents" class="card listcard" class:dropping={over === ''}>
						{#if over !== null}<p class="drophint" role="status">{moving ? 'Drop to move into' : 'Drop to upload into'} <strong>{over || crumbs.at(-1).label}</strong></p>{/if}
						{#if listErr}<p class="note err" style="margin: 12px">{listErr}</p>{/if}
						{#if view === 'list'}
							<div class="hscroll"><div class="lrow head"><label class="cb"><span class="sr">{allPicked ? 'Clear the selection' : 'Select all'}</span><input type="checkbox" checked={allPicked} indeterminate={picked.length > 0 && !allPicked} disabled={!shown.length} onchange={(e) => selectAll(e.currentTarget.checked)} /></label><span>Name</span><span class="num">Size</span><span>Modified</span><span>Owner</span><span>Permissions</span></div>
								{#each shown as e (e.name)}
									<div class="lrow rowe" data-name={e.name} draggable={canDrag} class:dropon={over === e.name} class:sel={e.name === sel} class:chk={checked.has(e.name) || ctx?.names.includes(e.name)}>
										<label class="cb"><span class="sr">Select {e.name}</span><input type="checkbox" checked={checked.has(e.name)} onchange={(ev) => tick(e.name, ev.currentTarget.checked)} /></label>
										<span class="namecell">
											<button class="name" onclick={() => open(e)} ondblclick={(ev) => launch(e, ev)}>
												{#if preview(e)}<img class="thumb" draggable="false" loading="lazy" decoding="async" alt="" src={dl([join(dir, e.name)])} onerror={() => failed[e.name] = true} />{:else}<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round" aria-hidden="true" class:dir={e.dir}><path d={icon(e)} /></svg>{/if}
												<span class="ell">{e.name}</span>{#if ext(e.name) && !e.dir}<span class="chip mono">{ext(e.name)}</span>{/if}
												{#if isMount && e.dir && !snap}{@const sh = shareAtPath(absOf(join(dir, e.name)))}{#if sh}<span class="tag ok" title="The share {sh.name}">share: {sh.name}</span>{:else if e.mount}<span class="tag">{place.engine === 'zfs' ? 'dataset' : 'mount'}</span>{/if}{/if}
											</button>
											<!-- #126: the file itself, one click -->
											{#if !e.dir}<a class="dlbtn" href={dl([join(dir, e.name)])} title="Download {e.name}" aria-label="Download {e.name}"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3v12M7 10l5 5 5-5M5 21h14" /></svg></a>{/if}
										</span>
										<span class="num muted2">{e.dir ? (e.items >= 0 ? `${e.items} ${e.items === 1 ? 'item' : 'items'}` : '') : bytes(e.size)}</span>
										<span class="muted2">{when(e.mtime)}</span>
										<span class="mono tiny muted2">{e.owner}</span>
										<span class="mono tiny muted">{e.mode}</span>
									</div>
								{/each}
							</div>
						{:else}
							<div class="tiles">
								{#each shown as e (e.name)}
									<div class="griditem" data-name={e.name} draggable={canDrag} class:dropon={over === e.name} class:chk={checked.has(e.name) || ctx?.names.includes(e.name)}>
									<input type="checkbox" aria-label="Select {e.name}" checked={checked.has(e.name)} onchange={(ev) => tick(e.name, ev.currentTarget.checked)} />
									<button class="tile" class:sel={e.name === sel} onclick={() => open(e)} ondblclick={(ev) => launch(e, ev)}>
										{#if preview(e)}<img class="thumb" draggable="false" loading="lazy" decoding="async" alt="" src={dl([join(dir, e.name)])} onerror={() => failed[e.name] = true} />{:else}<svg width="40" height="40" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linejoin="round" stroke-linecap="round" aria-hidden="true" class:dir={e.dir}><path d={icon(e)} /></svg>{/if}
										<span class="ell">{e.name}</span><span class="small muted">{e.dir ? `${e.items} ${e.items === 1 ? 'item' : 'items'}` : bytes(e.size)}</span>
									</button></div>
								{/each}
							</div>
						{/if}
						{#if !loading && !shown.length && !listErr}<p class="empty muted">{search ? 'Nothing here matches.' : left ? 'Only hidden files here. Hidden files, above, shows them.' : 'This folder is empty.'}</p>{/if}
						<div class="row foot2 small muted"><span>{entries.length} {entries.length === 1 ? 'item' : 'items'}{left ? ` · ${left} hidden` : ''}{snap ? ' · read-only snapshot' : ''}</span><span class="mono wrap" style="margin-left: auto">{place?.free != null ? bytes(place.free) + " free" : split ? join(shareName, dir) : fullPath}</span></div>
					</section>

					{#if details || cp?.step === 'pick'}
					<aside aria-label="Details" class="aside">
						{#if cp?.step === 'pick'}<CopyTo bind:cp {places} {hidden} {busy} engine={eng} onreview={() => reviewCopy()} onremote={copyRemote} oncancel={cancelCopy} onclose={closeCopy} onopen={openCopied} />{/if}
						{#if details}
						{#if split}<button class="btn" onclick={() => details = false}>Close details</button>{/if}
						<section class="card det">
							<div class="row" style="gap: 12px">
								<span class="bigicon"><svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round" aria-hidden="true" class:dir={!selEntry}><path d={selEntry ? icon(selEntry) : ICON.dir} /></svg></span>
								<div style="min-width: 0"><h2 class="wrap">{selEntry?.name ?? crumbs[crumbs.length - 1].label}</h2><div class="small muted">{selEntry ? (ext(selEntry.name) ? `${ext(selEntry.name)} file` : 'File') : isRemote ? `Folder on remote ${shareName}` : isMount && !dir ? (place.kind === 'disk' ? 'Mounted disk' : 'Pool') : `Folder in ${shareName}`}</div></div>
							</div>
							<dl>
								{#if selEntry}
									<dt>Size</dt><dd>{bytes(selEntry.size)}</dd>
									<dt>Modified</dt><dd>{new Date(selEntry.mtime).toLocaleString()}</dd>
									<dt>Owner</dt><dd class="mono tiny">{selEntry.owner}</dd>
									<dt>Permissions</dt><dd class="mono tiny">{selEntry.mode}</dd>
									<dt>Path</dt><dd class="mono tiny wrap">{fullPath}/{selEntry.name}</dd>
								{:else}
									<dt>Contains</dt><dd>{entries.length} {entries.length === 1 ? 'item' : 'items'}</dd>
									{#if isRemote}<dt>Type</dt><dd>{place?.engine}</dd>{:else if isMount}<dt>{place.kind === 'disk' ? 'Disk' : 'Pool'}</dt><dd>{place.kind === 'disk' ? mountSub(place) : `${place.name} · ${mountSub(place)}`}</dd><dt>Shared as</dt><dd>{inShare ? inShare.name : 'Not shared'}</dd>{:else}<dt>Pool</dt><dd>{place?.pool ?? '–'}</dd>{/if}
									<dt>Path</dt><dd class="mono tiny wrap">{fullPath}</dd>
								{/if}
							</dl>
							{#if selEntry}
								<div class="row acts" style="gap: 8px">
									{#if viewKind(selEntry)}<button class="primary grow" onclick={() => (viewing = selEntry.name)}>Open</button>{/if}
									<a class="btn grow" href={dl([join(dir, selEntry.name)])}>Download</a>
									<button class="btn grow" disabled={readOnly} onclick={() => openRename(sel)}>Rename</button>
									<button class="btn grow danger" disabled={readOnly} onclick={() => { actErr = ''; dialog = 'delete-one'; }}>Delete</button>
								</div>
							{/if}
							<p class="small muted" style="margin: 0">{selEntry ? (isRemote ? 'Deleting on a remote is permanent, unless the provider keeps old versions itself.' : isMount ? mountDelNote : place?.snapshots ? "Deleted files go to the share's recycle bin for 14 days, and stay in older snapshots." : "Deleted files go to the share's recycle bin for 14 days. This pool has no snapshots.") : 'Select a file to see its details and earlier versions.'}</p>
						</section>
						{#if versions.length || (backups.length && selEntry && !selEntry.dir && !snap)}
							<section class="card det">
								<h3>Earlier versions</h3>
								{#each versions as v (v.snapshot)}
									<div class="row ver"><div style="min-width: 0"><div>{new Date(v.taken).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })}</div><div class="mono tiny muted ell">{v.snapshot.startsWith('restic:') ? 'backup · ' + v.snapshot.split(':')[1] + ' · ' + v.snapshot.split(':')[2] : v.snapshot}</div></div>
										<span class="pill {v.state === 'changed' ? 'info' : 'idle'}">{v.state === 'same' ? 'Same as now' : v.state === 'changed' ? 'Different' : 'Not there yet'}</span></div>
								{/each}
								{#if backups.length && !looked}
									<button class="ghost" disabled={looking} onclick={lookInBackups}>{looking ? 'Looking…' : 'Look in backups'}</button>
									<p class="small muted" style="margin: 0">Searches the share's 12 newest backups of each plan for this file, in one go (a few seconds from the cloud).</p>
								{:else if looked}
									<p class="small muted" style="margin: 0">{versions.some((v) => v.snapshot.startsWith('restic:')) ? 'Backups found. Pick one in View as of, then Restore…: a restore from a backup never overwrites.' : 'Not in the newest backups.'}</p>
								{/if}
								{#if versions.some((v) => !v.snapshot.startsWith('restic:'))}<p class="small muted" style="margin: 0">From this folder's snapshots: pick one in View as of, then Restore. Restore writes a copy next to the file (“name (restored)”).</p>{/if}
							</section>
						{/if}
						<div class="mono pkr">$ {pkr}</div>
						{/if}
					</aside>
					{/if}
				</div>
				{/if}
			</div>

{#snippet transfers(reveal)}
	{#if cp?.step === 'copying' || cp?.step === 'done'}<CopyTo bind:cp {places} {hidden} {busy} engine={eng} onreview={() => { reveal(); reviewCopy(); }} onremote={copyRemote} oncancel={cancelCopy} onclose={closeCopy} onopen={() => { reveal(); openCopied(); }} />{/if}
	{#if uploads.length}
		<section class="card det">
			<div class="row"><strong>{upDone ? 'Uploaded' : 'Uploading'} {uploads.length} {uploads.length === 1 ? 'file' : 'files'}</strong><span class="muted" style="margin-left: auto">{Math.round((upSent / Math.max(upTotal, 1)) * 100)}%</span></div>
			<div class="bar thin"><i style="width: {(upSent / Math.max(upTotal, 1)) * 100}%"></i></div>
			{#each uploads.filter((u) => u.err) as u, i (i)}<p class="note err">{u.name}: {u.err}</p>{/each}
			<div class="small muted">{bytes(upSent)} of {bytes(upTotal)} to {[...new Set(uploads.map((u) => u.to))].join(', ')}</div>
			{#if upDone}<button class="linkish small" onclick={() => (uploads = [])}>Clear</button>{/if}
		</section>
	{/if}
{/snippet}

{#if ctx}{#key ctx}<ContextMenu x={ctx.x} y={ctx.y} label={ctx.names.length > 1 ? `${ctx.names.length} items` : ctx.names[0] ?? crumbs.at(-1).label} items={ctxItems} onclose={() => (ctx = null)} />{/key}{/if}

{#if viewing}
	<Viewer bind:name={viewing} files={viewables} {share} {dir} {snap} {shareName} writable={!readOnly && !isRemote && !isBackup} bin={inShare?.name ?? shareName}
		onchanged={() => { load(); tell(share, dir); }} />
{/if}

<Modal bind:open={dlgOpen} labelledby="{id}-fd-h">
	<div class="card dlg">
		{#if dialog === 'mkdir' || dialog === 'rename'}
			<h2 id="{id}-fd-h">{dialog === 'mkdir' ? `New folder in ${crumbs[crumbs.length - 1].label}` : `Rename ${renameFrom}`}</h2>
			<input class="mono" bind:value={field} aria-label="Name" spellcheck="false" />
			{#if actErr}<p class="note err">{actErr}</p>{/if}
			<div class="row" style="gap: 8px"><button class="btn grow" onclick={() => (dialog = '')}>Cancel</button><button class="primary grow" disabled={busy || !field.trim() || field.includes('/')} onclick={dialog === 'mkdir' ? mkdir : rename}>{dialog === 'mkdir' ? 'Create' : 'Rename'}</button></div>
		{:else if dialog === 'delete' || dialog === 'delete-one'}
			<h2 id="{id}-fd-h">Delete {delTargets.length === 1 ? delTargets[0] : `${delTargets.length} items`}?</h2>
			<ul class="small">{#each delTargets.slice(0, 8) as n (n)}<li class="mono">{join(dir, n)}</li>{/each}{#if delTargets.length > 8}<li>… and {delTargets.length - 8} more</li>{/if}</ul>
			<p class="small muted" style="margin: 0">{isRemote ? `Deleting on ${shareName} is permanent: remotes have no recycle bin, unless the provider keeps old versions itself.` : isMount ? mountDelNote : `They go to ${shareName}'s recycle bin and are kept for 14 days.${place?.snapshots ? ' Older snapshots keep them too.' : ''}`}</p>
			{#if actErr}<p class="note err">{actErr}</p>{/if}
			<div class="row" style="gap: 8px"><button class="btn grow" onclick={() => (dialog = '')}>Keep them</button><button class="primary grow danger-fill" disabled={busy} onclick={trash}>Delete</button></div>
		{:else if dialog === 'move'}
			<h2 id="{id}-fd-h">Move {picked.length} {picked.length === 1 ? 'item' : 'items'} to…</h2>
			{#if moveTargets.length > 1}
				<label class="small muted moveto">Place
					<select disabled={busy} value={moveTo} onchange={(e) => { moveTo = e.currentTarget.value; moveDir = moveTo === share ? dir : ''; actErr = ''; loadMove(); }}>
						{#each [...new Set(moveTargets.map((p) => p.group))] as g (g)}<optgroup label={g}>{#each moveTargets.filter((p) => p.group === g) as p (p.id)}<option value={p.id}>{p.name}{p.id === share ? ' · where they are' : p.kind === 'share' && p.pool ? ` · ${p.pool}` : p.free != null ? ` · ${bytes(p.free)} free` : ''}</option>{/each}</optgroup>{/each}
					</select>
				</label>
			{/if}
			<div class="crumbs small"><button class="mono" onclick={() => { moveDir = ''; loadMove(); }}>{moveName}</button>{#each moveDir.split('/').filter(Boolean) as n, i (i)}<span class="muted">/</span><button class="mono" onclick={() => { moveDir = moveDir.split('/').slice(0, i + 1).join('/'); loadMove(); }}>{n}</button>{/each}</div>
			<div class="movelist">{#each moveList as f (f.name)}<button class="name" onclick={() => { moveDir = join(moveDir, f.name); loadMove(); }}><span class="muted">▸</span> <span class="mono">{f.name}</span></button>{:else}<p class="small muted" style="margin: 8px">No folders here.</p>{/each}</div>
			{#if moveTo !== share}<p class="small muted" style="margin: 0">Runs as a job: Packrat copies the items, checks the copy, and only then puts the originals in the recycle bin for 14 days. You see what will happen first.</p>{/if}
			{#if actErr}<p class="note err">{actErr}</p>{/if}
			<div class="row" style="gap: 8px"><button class="btn grow" onclick={() => (dialog = '')}>Cancel</button><button class="primary grow" disabled={busy || (moveTo === share && moveDir === dir)} onclick={move}>{moveTo === share ? 'Move here' : busy ? 'Looking at the files…' : 'Review…'}</button></div>
		{/if}
	</div>
</Modal>

<style>
	.head { gap: 12px; flex-wrap: wrap; }
	h1 { margin: 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	.search { margin-left: auto; display: flex; align-items: center; gap: 8px; min-height: 40px; padding: 0 12px; border: 1px solid var(--bd); border-radius: 8px; background: var(--sf); min-width: 240px; color: var(--mu); }
	.search input { flex: 1; min-width: 0; border: 0; outline: 0; background: transparent; color: var(--tx); font: inherit; }
	.sr { position: absolute; left: -9999px; }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; display: inline-flex; align-items: center; gap: 8px; }
	.primary:disabled, .btn:disabled { opacity: 0.45; cursor: not-allowed; }

	.compact .foot, .compact .adminpill { display: none; }
	.compact .places button { min-height: 38px; }
	.compact .col .small { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.compact .col { flex: 1; }
	.placecol { min-width: 0; display: flex; flex-direction: column; gap: 12px; }
	.places { padding: 8px; display: flex; flex-direction: column; gap: 2px; }
	.kickrow { gap: 8px; padding-right: 10px; }
	.adminpill { margin-left: auto; font-size: 11px; font-weight: 600; padding: 2px 8px; border-radius: 999px; background: var(--ws); color: var(--wn); }
	.kicker.sub { padding-top: 10px; padding-bottom: 4px; font-size: 11px; }
	.rootnote { display: flex; align-items: flex-start; gap: 10px; }
	details.note summary { cursor: pointer; }
	.rootnote svg { flex: none; margin-top: 1px; }
	.tag { flex: 0 3 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 11px; padding: 1px 7px; border-radius: 999px; background: var(--sb); color: var(--mu); }
	.tag.ok { background: var(--os); color: var(--ok); }
	.kicker { padding: 6px 10px 8px; font-size: 12px; font-weight: 600; color: var(--mu); text-transform: uppercase; letter-spacing: 0.06em; }
	.places button { display: flex; align-items: center; gap: 10px; min-height: 48px; padding: 6px 10px; border: 0; border-radius: 8px; font: inherit; color: var(--tx); cursor: pointer; background: transparent; text-align: left; }
	.places button svg { flex: none; color: var(--ac); }
	.places button[aria-current='page'] { background: var(--as); box-shadow: inset 3px 0 0 var(--ac); }
	/* a long name or mount point wraps inside the card, at any character
	   (a path has no spaces), not past it */
	.col { display: flex; flex-direction: column; gap: 2px; min-width: 0; overflow-wrap: anywhere; }
	.foot { margin: 8px 10px 4px; padding-top: 10px; border-top: 1px solid var(--bd); line-height: 1.5; }
	.main { padding: 10px; min-width: 0; display: flex; flex-direction: column; gap: 12px; }
	.bar1 { flex-wrap: wrap; gap: 6px; }
	.bintoggle { display: inline-flex; align-items: center; gap: 6px; }
	.bintoggle[aria-pressed='true'] { background: var(--as); border-color: var(--ac); color: var(--at); }
	.crumbs { display: flex; flex-wrap: wrap; align-items: center; gap: 2px; }
	.crumbs button { min-height: 36px; padding: 0 8px; border: 0; border-radius: 6px; background: transparent; font: inherit; font-size: 15px; cursor: pointer; color: var(--ac); }
	.crumbs button[aria-current='page'] { color: var(--tx); font-weight: 500; }
	select { min-height: 36px; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.selbar { flex-wrap: wrap; gap: 8px; padding: 8px 8px 8px 16px; border-radius: 12px; background: var(--tx); color: var(--bg); }
	.ghost { min-height: 36px; padding: 0 12px; border-radius: 8px; border: 0; background: transparent; color: inherit; font: inherit; cursor: pointer; display: inline-flex; align-items: center; text-decoration: none; }
	.content { flex-wrap: wrap; gap: 16px; align-items: flex-start; }
	.listcard { flex: 3 1 480px; min-width: 0; padding: 0; overflow: hidden; }
	.hscroll { overflow-x: auto; }
	.listcard { container-type: inline-size; }
	.lrow { display: grid; grid-template-columns: 40px minmax(150px, 1fr) 76px 104px 108px 92px; align-items: center; min-height: 44px; padding-right: 10px; border-bottom: 1px solid var(--bd); min-width: 580px; font-size: 13px; }
	.lrow.head { min-height: 40px; background: var(--sb); font-size: 12px; font-weight: 600; color: var(--mu); }
	/* a narrow list leaves Permissions to the details pane, a phone's Owner too */
	@container (max-width: 640px) {
		.lrow { grid-template-columns: 40px minmax(150px, 1fr) 76px 104px 108px; min-width: 0; }
		.lrow > :nth-child(6) { display: none; }
	}
	@container (max-width: 480px) {
		.lrow { grid-template-columns: 40px minmax(0, 1fr) 72px 96px; }
		.lrow > :nth-child(5) { display: none; }
	}
	.acts { flex-wrap: wrap; }
	.listcard.dropping, .dropon { outline: 2px solid var(--ac); outline-offset: -2px; }
	.dropon { background: var(--as); }
	.listcard { position: relative; }
	/* over the list, not in it: the rows must not move under the pointer */
	.moveto { display: flex; flex-direction: column; gap: 6px; }
	.moveto select { width: 100%; }
	.drophint { position: absolute; z-index: 2; left: 50%; bottom: 56px; transform: translateX(-50%); max-width: calc(100% - 24px); box-sizing: border-box; margin: 0; padding: 10px 16px; border-radius: 999px; background: var(--popover); border: 1px solid var(--ac); color: var(--tx); box-shadow: var(--popover-shadow); font-size: 13px; overflow-wrap: anywhere; pointer-events: none; }
	.rowe.sel { background: var(--as); box-shadow: inset 3px 0 0 var(--ac); }
	.rowe.chk, .griditem.chk { background: var(--as); }
	.cb { display: flex; justify-content: center; align-items: center; min-height: 44px; }
	.cb input { width: 16px; height: 16px; accent-color: var(--ac); }
	.name { display: flex; align-items: center; gap: 10px; min-width: 0; min-height: 44px; padding: 0; border: 0; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.name .ell { flex: 0 1 auto; min-width: 3em; }
	.name svg, .tile svg, .bigicon svg { flex: none; color: var(--mu); }
	svg.dir { color: var(--ac); }
	.ell { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.chip { font-size: 10px; padding: 1px 5px; border-radius: 4px; background: var(--sb); color: var(--mu); }
	.num { text-align: right; padding-right: 12px; }
	.muted2 { color: var(--t2); }
	.tiny { font-size: 12px; }
	.tiles { display: grid; grid-template-columns: repeat(auto-fill, minmax(132px, 1fr)); gap: 8px; padding: 12px; }
	.tile { display: flex; flex-direction: column; align-items: center; gap: 6px; min-width: 0; max-width: 100%; padding: 16px 8px 12px; border-radius: 8px; border: 1px solid transparent; background: transparent; color: var(--tx); font: inherit; font-size: 13px; cursor: pointer; }
	.tile.sel { border-color: var(--ac); background: var(--as); }
	.empty { padding: 48px 24px; text-align: center; margin: 0; }
	.foot2 { flex-wrap: wrap; gap: 12px; padding: 10px 16px; border-top: 1px solid var(--bd); }
	.aside { flex: 1 1 260px; min-width: 0; display: flex; flex-direction: column; gap: 12px; }
	.det { padding: 16px; display: flex; flex-direction: column; gap: 14px; }
	.det h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.det h3 { margin: 0; font-size: 14px; font-weight: 600; }
	.wrap { overflow-wrap: anywhere; }
	.bigicon { width: 48px; height: 48px; flex: none; border-radius: 12px; background: var(--sb); display: flex; align-items: center; justify-content: center; }
	dl { margin: 0; display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 8px 16px; font-size: 13px; }
	dt { color: var(--mu); }
	dd { margin: 0; min-width: 0; overflow-wrap: anywhere; }
	.grow { flex: 1 1 auto; display: inline-flex; align-items: center; justify-content: center; text-decoration: none; }
	.danger { color: var(--er); }
	.danger-fill { background: var(--er); color: var(--on-er); }
	.ver { gap: 10px; min-height: 40px; border-top: 1px solid var(--bd); padding-top: 8px; justify-content: space-between; }
	.pkr { padding: 10px 12px; border-radius: 8px; background: var(--sb); color: var(--t2); font-size: 12px; overflow-wrap: anywhere; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.note.ok { background: var(--os); color: var(--ok); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.linkish { padding: 0; border: 0; background: transparent; color: var(--ac); font: inherit; cursor: pointer; align-self: flex-start; }
	.dlg { width: min(460px, calc(100vw - 32px)); display: flex; flex-direction: column; gap: 14px; padding: 20px; }
	.dlg h2 { margin: 0; font-size: 17px; font-weight: 600; overflow-wrap: anywhere; }
	.dlg input { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	.dlg ul { margin: 0; padding-left: 18px; line-height: 1.6; }
	.movelist { max-height: 280px; overflow: auto; border: 1px solid var(--bd); border-radius: 8px; }
	.movelist .name { width: 100%; padding: 0 12px; border-bottom: 1px solid var(--bd); }
	.namecell { display: flex; align-items: center; gap: 4px; min-width: 0; }
	.namecell .name { flex: 1 1 auto; min-width: 0; }
	/* shown on the row under the pointer, the selected row and on focus; always on touch screens */
	.dlbtn { flex: none; display: none; align-items: center; justify-content: center; width: 32px; height: 32px; border-radius: 8px; color: var(--mu); }
	.rowe:hover .dlbtn, .rowe.sel .dlbtn, .rowe.chk .dlbtn, .dlbtn:focus-visible { display: inline-flex; }
	@media (hover: none) { .dlbtn { display: inline-flex; } }
	.dlbtn:hover, .dlbtn:focus-visible { background: var(--sb); color: var(--tx); }
	.ghost:disabled, .crumbs button:disabled { opacity: .45; cursor: default; }
	.ghost[aria-pressed=true], .ghost:hover:not(:disabled), .crumbs button:hover { background: var(--as); color: var(--at); }
	.griditem { position: relative; min-width: 0; border-radius: 8px; }
	.griditem input { position: absolute; top: 4px; left: 4px; accent-color: var(--ac); width: 16px; height: 16px; }
	.tile { width: 100%; }
	.tile .ell { max-width: 100%; }
	.thumb { width: 32px; height: 28px; object-fit: cover; border-radius: 4px; }
	.tile .thumb { width: 100%; height: 100px; }
	/* below the list, so opening it doesn't move the file under the pointer */
	.split .aside { flex-basis: 100%; }
	.split .hscroll, .split .tiles { max-height: max(42vh, 320px); overflow: auto; }
	.split .lrow.head { position: sticky; top: 0; z-index: 1; background: var(--popover); }
	.split .listcard { min-height: 44vh; display: flex; flex-direction: column; }
	.foot2 { margin-top: auto; }
	.bar1 :global(*) { min-width: 0; max-width: 100%; }
	.bar1 .row { flex-wrap: wrap; }
	.crumbs button { overflow-wrap: anywhere; }
	@container (max-width: 560px) {
		.lrow { grid-template-columns: 34px minmax(0, 1fr) 68px 90px; }
		.lrow > :nth-child(5), .chip { display: none; }
	}
	@container (max-width: 390px) {
		.lrow { grid-template-columns: 32px minmax(0, 1fr) 68px; }
		.lrow > :nth-child(4) { display: none; }
	}
</style>
