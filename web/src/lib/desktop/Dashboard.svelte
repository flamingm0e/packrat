<script>
	// The desktop's home dashboard (designs: DashGrid.dc.html, DashGridEdit
	// and DashGridLight on the desktop canvas; owner, 2026-12-15): widgets on
	// a 12-column grid, each with a place and a size. In edit mode a widget
	// moves by its top and resizes from any edge or corner; the others make
	// room and gaps close, so nothing overlaps.
	import { api } from '../api.js';
	import { bytes, pct, uptime, mbps, whenIn, cap } from '../format.js';
	import { poll, inTurn } from '../poll.js';
	import { TYPES, COLS, ROW, GAP, clamp, shape, fitsDashboard, MAX_WIDGETS, maintenanceState, settle, placeWidgets, firstFit, lanesOf, placeLanes, moveToLane, moveInList, slotAt } from './apps.js';

	// column (owner, 2026-12-17; design: canvas/desktop-rail): the desktop's
	// widget column, one widget per row, each as tall as what it shows. There
	// a widget is dragged by its top, or moved up or down with buttons;
	// sizes on the grid don't apply.
	// lanes: 2 puts the column's widgets in two lanes side by side (owner,
	// 2026-12-17: "one column of widgets is a little sparse"); 1 on a
	// narrow screen, where both lanes show as one list.
	// paused: nothing is fetched (the shutdown dialog is open).
	let { widgets = $bindable(), edit = $bindable(false), column = false, lanes = 1, paused = false, onopen = () => {}, onchange = () => {} } = $props();

	// A layout from before the grid (a browser's copy) gets places once.
	$effect.pre(() => { if (widgets.some((w) => !w.w)) widgets = placeWidgets(widgets); });

	// What the widgets show, fetched only for the widgets there are. The
	// first time a few at once; after that one by one with a pause between,
	// and not at all while paused or in a hidden tab: fetching everything
	// at once every 15 s drove a small processor to 100 °C (2026-12-26).
	// What changes seldom and costs most is kept for a minute (KEEP).
	let d = $state({}), loaded = false;
	const KEEP = { wgc: 60000, proxy: 60000 }, readAt = {};
	const resting = () => paused || document.hidden;
	const has = (...t) => widgets.some((w) => t.includes(w.type));
	async function fetchAll() {
		const want = {
			status: has('cpu', 'memory', 'system', 'linked'),
			pools: has('health', 'pools'),
			disks: has('health', 'hottest', 'temps'),
			mon: has('cpu', 'memory'),
			net: has('network'),
			notify: has('alerts'),
			jobs: has('jobs'),
			docker: has('containers'),
			maint: has('maintenance'),
			restic: has('backups'),
			repl: has('backups'),
			syncs: has('syncs'),
			shares: has('shares'),
			ts: has('remote'),
			zt: has('remote'),
			nb: has('remote'),
			wg: has('remote'),
			wgc: has('remote'),
			proxy: has('certs'),
			clients: has('clients'),
			updates: has('updates'),
			systems: has('linked')
		};
		const get = {
			status: api.status, pools: api.pools, disks: api.disks, mon: () => api.monitor('live', true, 'cpu'),
			net: api.throughput, notify: api.notifications, jobs: () => api.jobs(), docker: api.dockerBrief,
			maint: api.maintenance, restic: () => api.restic(), repl: () => api.replication(), syncs: api.syncs, shares: api.shares,
			ts: api.tailscale, zt: api.zerotier, nb: api.netbird, wg: api.wireguard, wgc: api.wgConnections, proxy: api.proxy,
			clients: api.netClients, updates: api.updates, systems: () => api.systems()
		};
		const keys = Object.keys(want).filter((k) => want[k] && !(KEEP[k] && Date.now() - (readAt[k] ?? 0) < KEEP[k]));
		await inTurn(keys, async (k) => {
			try { d[k] = await get[k](); readAt[k] = Date.now(); } catch { d[k] ??= null; }
		}, loaded ? { gap: 250, stop: resting } : { lanes: 4, stop: resting });
		if (!resting()) loaded = true;
	}
	$effect(() => poll(fetchAll, () => 15000, resting));

	// The clock widget's time.
	let now = $state(new Date());
	$effect(() => {
		if (!has('clock')) return;
		const t = setInterval(() => (now = new Date()), 10000);
		return () => clearInterval(t);
	});

	const pools = $derived((d.pools?.pools ?? []).filter((p) => p.imported));
	const disks = $derived(d.disks?.disks ?? []);
	const temps = $derived(disks.filter((x) => x.smart?.temperature_c).sort((a, b) => b.smart.temperature_c - a.smart.temperature_c));
	const problems = $derived([
		...pools.filter((p) => p.health !== 'healthy').map((p) => ({ cls: p.health === 'failed' ? 'err' : 'warn', text: `Pool ${p.name} is ${p.health}.` })),
		...disks.filter((x) => ['watch', 'failing'].includes(x.smart?.health)).map((x) => ({ cls: x.smart.health === 'failing' ? 'err' : 'warn', text: `Disk ${x.name}: ${x.smart.notes?.[0] ?? x.smart.health}.` }))
	]);
	const cpu = $derived(d.mon?.cpu?.now);
	const mem = $derived(d.mon?.memory?.total ? d.mon.memory : null);
	const net = $derived(d.net?.samples ?? []);
	const netPath = $derived.by(() => {
		const n = net.length;
		if (n < 2) return null;
		const max = Math.max(1, ...net.map((s) => Math.max(s.rx_bps, s.tx_bps))) * 1.1;
		const line = (k) => net.map((p, i) => `${i ? 'L' : 'M'}${((i / (n - 1)) * 200).toFixed(1)} ${(40 - (p[k] / max) * 40).toFixed(1)}`).join(' ');
		return { down: line('rx_bps'), up: line('tx_bps') };
	});
	const open = $derived(d.notify?.open ?? []);
	const jobsNow = $derived(d.jobs?.now ?? []);
	const jobsNext = $derived(d.jobs?.next ?? []);
	const stacks = $derived(d.docker?.stacks ?? []);
	const hm = (t) => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });

	// The list widgets: rows of { tone (ok, warn, err, off, ac), a, b }.
	const when = $derived(whenIn(d.maint?.time_zone ?? d.syncs?.time_zone ?? d.updates?.time_zone));
	const tone = (o) => (o === 'ok' ? 'ok' : o === 'warn' ? 'warn' : o === 'error' ? 'err' : 'off');
	const lastWord = (l) => (!l ? 'not run yet' : l.outcome === 'error' ? `failed ${when(l.finished)}` : `last ${when(l.finished)}`);
	const lists = $derived({
		maintenance: d.maint && [
			...(d.maint.now ?? []).map((j) => ({ tone: j.state === 'waiting' ? 'off' : 'ac', a: j.title, b: maintenanceState(j) })),
			...(d.maint.pools ?? []).flatMap((p) => (p.tasks ?? []).filter((t) => t.enabled).map((t) => {
				const l = t.last;
				return { tone: l ? tone(l.outcome) : 'off', a: `${cap(t.task)} · ${p.name}`, b: `${l ? maintenanceState(l) + ' · ' : ''}next ${when(t.next)}` };
			}))
		],
		backups: (d.restic || d.repl) && [
			...(d.restic?.plans ?? []).map((p) => ({ tone: p.last ? tone(p.last.outcome) : 'off', a: `${p.name} → ${p.where}`, b: p.enabled ? `${lastWord(p.last)}${p.next ? ` · next ${when(p.next)}` : ''}` : 'paused' })),
			...(d.repl?.plans ?? []).map((p) => ({ tone: p.last ? tone(p.last.outcome) : 'off', a: `${p.name} → ${p.where}`, b: p.enabled ? `${lastWord(p.last)}${p.next ? ` · next ${when(p.next)}` : ''}` : 'paused' }))
		],
		syncs: d.syncs && [...(d.syncs.jobs ?? []), ...(d.syncs.rclone ?? [])].map((j) => ({ tone: j.last ? tone(j.last.outcome) : 'off', a: j.name, b: j.enabled ? lastWord(j.last) : 'paused' })),
		shares: d.shares && (d.shares.shares ?? []).map((s) => {
			const by = [s.smb?.on && (s.smb.time_machine ? 'SMB · Time Machine' : 'SMB'), s.nfs?.on && 'NFS', s.rsync?.on && 'rsync', s.webdav && 'WebDAV'].filter(Boolean);
			return { tone: by.length ? 'ok' : 'off', a: s.name, b: by.join(' · ') || 'not served' };
		}),
		remote: (d.ts || d.zt || d.nb || d.wg || d.wgc) && [
			...(d.ts?.installed ? [{ tone: d.ts.running ? 'ok' : 'off', a: 'Tailscale', b: d.ts.running ? `${d.ts.online} of ${d.ts.devices} devices online` : d.ts.state || 'stopped' }] : []),
			...(d.zt?.installed ? [{ tone: d.zt.online ? 'ok' : 'warn', a: 'ZeroTier', b: `${d.zt.networks?.length ?? 0} ${d.zt.networks?.length === 1 ? 'network' : 'networks'}${d.zt.online ? '' : ' · offline'}` }] : []),
			...(d.nb?.installed ? [{ tone: d.nb.state === 'Connected' ? 'ok' : d.nb.state === 'Idle' ? 'off' : 'warn', a: 'NetBird', b: d.nb.state === 'Connected' ? `${d.nb.connected} of ${d.nb.peers?.length ?? 0} peers connected` : d.nb.state === 'Idle' ? 'disconnected' : d.nb.state === 'NeedsLogin' ? 'waiting for sign-in' : d.nb.state || 'not running' }] : []),
			...(d.wg?.on ? [{ tone: d.wg.running ? 'ok' : 'warn', a: 'WireGuard', b: d.wg.running ? `${d.wg.peers?.length ?? 0} devices` : 'not running' }] : []),
			...(d.wgc?.connections ?? []).filter((c) => c.enabled).map((c) => ({ tone: !c.running ? 'err' : c.received > 0 ? 'ok' : 'warn', a: `WireGuard · ${c.name}`, b: !c.running ? 'down' : c.received > 0 ? 'up' : 'nothing back yet' }))
		],
		certs: d.proxy && (d.proxy.routes ?? []).filter((r) => r.valid_until).map((r) => {
			const days = Math.floor((new Date(r.valid_until) - Date.now()) / 864e5);
			return { tone: days < 0 ? 'err' : days < 14 ? 'warn' : 'ok', a: r.name, b: days < 0 ? 'expired' : days === 0 ? 'expires today' : `expires in ${days} ${days === 1 ? 'day' : 'days'}` };
		}),
		clients: d.clients && (d.clients.clients ?? []).map((c) => ({ tone: 'ok', a: c.name || c.address, b: [c.proto.toUpperCase(), ...(c.users ?? [])].join(' · ') })),
		updates: d.updates && [
			...(d.updates.release?.available && d.updates.release.latest ? [{ tone: 'ac', a: `Packrat ${d.updates.release.latest.version}`, b: cap(d.updates.release.channel) }] : []),
			...(d.updates.check?.packages?.length ? [{ tone: d.updates.check.security ? 'warn' : 'ac', a: 'System packages', b: `${d.updates.check.packages.length}${d.updates.check.security ? ` · ${d.updates.check.security} security` : ''}` }] : []),
			...(d.updates.restart?.needed ? [{ tone: 'warn', a: 'Restart', b: 'needed' }] : []),
			...(d.updates.kernel?.applies ? [{ tone: d.updates.kernel.state === 'ok' ? 'ok' : 'warn', a: 'Kernel guard', b: d.updates.kernel.state === 'ok' ? 'ZFS ready' : d.updates.kernel.state }] : [])
		],
		linked: d.systems && [
			{ tone: 'ok', a: `${d.systems.name} · this one`, b: d.status?.version ? `Packrat ${d.status.version}` : '' },
			...(d.systems.links ?? []).map((l) => ({ tone: l.state === 'ok' ? (l.alerts ? 'warn' : 'ok') : l.state === 'unknown' ? 'off' : 'err', a: l.name, b: l.state === 'ok' ? (l.alerts ? `${l.alerts} open` : 'Healthy') : l.state === 'unknown' ? 'Checking…' : 'Not answering' }))
		]
	});
	const EMPTY = { maintenance: 'No scheduled maintenance.', backups: 'No backup plans yet.', syncs: 'No sync jobs yet.', shares: 'No shares yet.', remote: 'No remote access set up.', certs: 'No reverse proxy names with a certificate.', clients: 'Nobody is connected to a share now.', updates: 'Up to date.', linked: 'No systems.' };
	const waiting = $derived(d.updates ? (d.updates.release?.available ? 1 : 0) + (d.updates.check?.packages?.length ? 1 : 0) : 0);

	// The grid. px: a height in rows.
	const px = (n) => n * ROW + (n - 1) * GAP;
	// How many 26 px rows a list widget has room for, under its title.
	const fit = (w, extra = 0) => (column ? 5 : Math.max(1, Math.floor((px(w.h) - 44 - 14 - extra + 6) / 26)));
	let gridEl = $state(null);
	let drag = $state(null), preview = $state(null);
	const inOrder = (list) => [...list].sort((a, b) => a.y - b.y || a.x - b.x);
	const shown = $derived(column ? inOrder(widgets) : (preview ?? widgets));
	// The column: two lanes, each in its own order (apps.js, lanesOf). A
	// widget moves up or down its lane, or across to the foot of the other.
	const two = $derived(column && lanes === 2);
	const laned = $derived(two ? lanesOf(widgets) : null);
	const placeOf = (id) => {
		const L = two ? lanesOf(widgets) : [inOrder(widgets)], lane = L.findIndex((l) => l.some((w) => w.id === id));
		return { lane, at: L[lane]?.findIndex((w) => w.id === id) ?? -1, lanes: L };
	};
	function put(id, lane, at) {
		widgets = two ? moveToLane(widgets, id, lane, at) : moveInList(widgets, id, at);
		changed();
	}
	function shift(id, by) {
		const p = placeOf(id), at = p.at + by;
		if (p.at >= 0 && at >= 0 && at < p.lanes[p.lane].length) put(id, p.lane, at);
	}
	function across(id) {
		const p = placeOf(id);
		if (p.at >= 0) put(id, 1 - p.lane, p.lanes[1 - p.lane].length);
	}
	// Dragging a widget by its top (owner, 2026-12-22), in edit mode or not,
	// as windows and icons move: it follows the pointer, a dashed outline
	// shows where it lands, in either lane. A click (under 6 px) still opens
	// the widget's screen. By touch, only in edit mode: else it scrolls.
	let held = $state(null);
	function hold(e, id) {
		if (e.button > 0 || held || e.target.closest('button:not(.wt)') || (e.pointerType === 'touch' && !edit)) return;
		const head = e.currentTarget, tile = head.closest('.w'), scroller = gridEl.closest('aside');
		const r = tile.getBoundingClientRect(), x0 = e.clientX, y0 = e.clientY, pointer = e.pointerId;
		let x = x0, y = y0, raf = 0, last = 0;
		const place = () => {
			const left = r.left + x - x0, top = r.top + y - y0;
			const els = two ? [...gridEl.querySelectorAll('.lane')] : [gridEl];
			const boxes = els.map((el) => el.getBoundingClientRect());
			const lane = boxes.reduce((n, b, i) => (Math.abs(b.left - left) < Math.abs(boxes[n].left - left) ? i : n), 0);
			const heights = [...els[lane].querySelectorAll('.w')].filter((el) => el !== tile).map((el) => el.offsetHeight);
			held = { id, left, top, w: r.width, h: r.height, lane, at: slotAt(top - boxes[lane].top, heights, GAP) };
		};
		// near the column's top or bottom edge, it scrolls
		const roll = (t) => {
			const b = scroller?.getBoundingClientRect();
			const by = !b ? 0 : y < b.top + 40 ? -1 : y > b.bottom - 40 ? 1 : 0;
			// 600 px a second, whatever the screen's refresh rate
			if (by && last) { scroller.scrollTop += by * Math.max(1, Math.round(Math.min(100, t - last) * 0.6)); place(); }
			last = t;
			raf = requestAnimationFrame(roll);
		};
		const move = (m) => {
			if (m.pointerId !== pointer) return;
			x = m.clientX; y = m.clientY;
			if (!held) {
				if (Math.hypot(x - x0, y - y0) < 6) return;
				// the pointer stays ours over a window's frame
				try { head.setPointerCapture(pointer); } catch { /* already let go */ }
				raf = requestAnimationFrame(roll);
			}
			place();
		};
		const end = (drop) => {
			cancelAnimationFrame(raf);
			window.removeEventListener('pointermove', move);
			window.removeEventListener('pointerup', up);
			window.removeEventListener('pointercancel', cancel);
			window.removeEventListener('keydown', esc, true);
			const h = held;
			held = null;
			if (!h) return;
			// letting go isn't a click on the title
			const eat = (c) => { c.preventDefault(); c.stopPropagation(); };
			window.addEventListener('click', eat, { capture: true, once: true });
			setTimeout(() => window.removeEventListener('click', eat, true));
			const p = placeOf(id);
			if (drop && p.at >= 0 && (h.lane !== p.lane || h.at !== p.at)) put(id, h.lane, h.at);
		};
		const up = (m) => { if (m.pointerId === pointer) end(true); };
		const cancel = (m) => { if (m.pointerId === pointer) end(false); };
		const esc = (k) => { if (k.key === 'Escape' && held) { k.preventDefault(); k.stopPropagation(); end(false); } };
		window.addEventListener('pointermove', move);
		window.addEventListener('pointerup', up);
		window.addEventListener('pointercancel', cancel);
		window.addEventListener('keydown', esc, true);
	}
	const rows = $derived(Math.max(1, ...shown.map((w) => w.y + w.h)));
	const changed = () => onchange();
	let seq = 0;
	const newId = () => `w${Date.now().toString(36)}${seq++}`;
	function commit(list, fixed) {
		const next = settle(list, fixed);
		if (!fitsDashboard(next)) return;
		widgets = next;
		changed();
	}
	function start(e, id, mode) {
		const w = widgets.find((x) => x.id === id);
		if (!edit || column || !w || e.button > 0) return;
		if (mode === 'move' && e.target.closest('button:not(.grip), input, textarea')) return;
		e.preventDefault();
		e.stopPropagation();
		const colW = (gridEl.getBoundingClientRect().width + GAP) / COLS;
		const o = { x: w.x, y: w.y, w: w.w, h: w.h }, x0 = e.clientX, y0 = e.clientY;
		drag = { id: w.id, mode };
		const move = (m) => {
			const n = shape(o, mode, Math.round((m.clientX - x0) / colW), Math.round((m.clientY - y0) / (ROW + GAP)));
			preview = settle(widgets.map((x) => (x.id === w.id ? { ...x, ...n } : x)), w.id);
		};
		const up = () => {
			window.removeEventListener('pointermove', move);
			window.removeEventListener('pointerup', up);
			window.removeEventListener('pointercancel', up);
			if (preview) commit(preview);
			drag = preview = null;
		};
		window.addEventListener('pointermove', move);
		window.addEventListener('pointerup', up);
		window.addEventListener('pointercancel', up);
	}
	// Arrows move a widget a column or row; with Shift they resize it.
	function key(e, id) {
		const w = widgets.find((x) => x.id === id);
		if (!w) return;
		const k = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[e.key];
		if (!k) return;
		e.preventDefault();
		if (column) return shift(id, k[1]);
		const n = e.shiftKey ? shape(w, k[0] ? 'e' : 's', k[0], k[1]) : shape(w, 'move', k[0], k[1]);
		commit(widgets.map((x) => (x.id === w.id ? { ...x, ...n } : x)), w.id);
	}
	const HANDLES = ['n', 's', 'e', 'w', 'nw', 'ne', 'sw', 'se'];

	// Adding: click one in the catalog (it goes at the bottom), or drag it
	// onto the grid (it goes where it's dropped).
	let dragType = $state(null);
	function add(t) {
		const s = TYPES[t];
		if (column) {
			if (widgets.length >= MAX_WIDGETS) return;
			// at the foot of the shorter lane
			const L = lanesOf(widgets);
			L[L[1].length < L[0].length ? 1 : 0].push({ id: newId(), type: t, h: s.h });
			widgets = placeLanes(L);
			return changed();
		}
		commit([...widgets, { id: newId(), type: t, ...firstFit(widgets, s.w, s.h), w: s.w, h: s.h }], null);
	}
	function catStart(e, t) {
		dragType = t;
		e.dataTransfer.effectAllowed = 'copy';
		e.dataTransfer.setData('text/plain', t);
	}
	function catDrop(e) {
		if (!dragType) return;
		e.preventDefault();
		const r = gridEl.getBoundingClientRect(), colW = (r.width + GAP) / COLS;
		const t = dragType;
		dragType = null;
		const s = TYPES[t], id = newId();
		const n = { id, type: t, x: clamp(Math.floor((e.clientX - r.left) / colW), 0, COLS - s.w), y: Math.max(0, Math.floor((e.clientY - r.top) / (ROW + GAP))), w: s.w, h: s.h };
		commit(settle([...widgets, n], id));
	}
	function remove(id) { widgets = settle(widgets.filter((w) => w.id !== id)); if (configId === id) configId = null; changed(); }
	let configId = $state(null);
	const config = $derived(widgets.find((w) => w.id === configId));
	function setField(id, f) { widgets = widgets.map((w) => (w.id === id ? { ...w, ...f } : w)); changed(); }
	const titleOf = (w) => w.title || TYPES[w.type]?.label || w.type;
	const col = (x) => `calc((100% + ${GAP}px) * ${x} / ${COLS})`;
	const span = (w) => `calc((100% + ${GAP}px) * ${w} / ${COLS} - ${GAP}px)`;
	const lifted = $derived(drag && shown.find((w) => w.id === drag.id));
</script>

{#snippet tile(w, wi, n)}
				{@const list = lists[w.type]}
				<section class="w card" class:lifted={(held ?? drag)?.id === w.id} role="listitem" aria-label={titleOf(w)} style={column ? (held?.id === w.id ? `position: fixed; left: ${held.left}px; top: ${held.top}px; width: ${held.w}px; height: ${held.h}px` : '') : `left: ${col(w.x)}; top: ${w.y * (ROW + GAP)}px; width: ${span(w.w)}; height: ${px(w.h)}px; order: ${w.y * COLS + w.x}`}>
					<div class="wh" role="presentation" onpointerdown={(e) => (column ? hold(e, w.id) : start(e, w.id, 'move'))}>
						{#if edit && !column}<button class="grip" aria-label="Move or resize {titleOf(w)}: column {w.x + 1}, row {w.y + 1}, {w.w} wide, {w.h} high" title="Arrow keys move it; Shift and arrow keys resize it" onkeydown={(e) => key(e, w.id)}><svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="9" cy="6" r="1.6" /><circle cx="15" cy="6" r="1.6" /><circle cx="9" cy="12" r="1.6" /><circle cx="15" cy="12" r="1.6" /><circle cx="9" cy="18" r="1.6" /><circle cx="15" cy="18" r="1.6" /></svg></button>{/if}
						<button class="wt" onclick={() => (edit ? (configId = w.id) : TYPES[w.type]?.app && onopen(TYPES[w.type].app))} title={edit ? 'Widget settings' : TYPES[w.type]?.app ? `Open ${TYPES[w.type]?.label}` : ''}>{titleOf(w)}</button>
						<span class="spacer"></span>
						{#if edit && column}
							<button class="ib x" aria-label="Move {titleOf(w)} up" disabled={wi === 0} onclick={() => shift(w.id, -1)}>↑</button>
							<button class="ib x" aria-label="Move {titleOf(w)} down" disabled={wi === n - 1} onclick={() => shift(w.id, 1)}>↓</button>
							{#if two}<button class="ib x" aria-label="Move {titleOf(w)} to the other column" title="To the other column" onclick={() => across(w.id)}>⇄</button>{/if}
							<button class="ib x" aria-label="Remove {titleOf(w)}" onclick={() => remove(w.id)}>×</button>
						{:else if edit}
							<span class="small muted mono">{w.w}×{w.h}</span>
							<button class="ib x" aria-label="Remove {titleOf(w)}" onclick={() => remove(w.id)}>×</button>
						{/if}
					</div>

					<div class="wb">
						{#if w.type === 'health'}
							{#if !d.pools}<p class="small muted">Looking…</p>
							{:else if problems.length}
								{#each problems as p (p.text)}<div class="banner {p.cls} small">{p.text}</div>{/each}
							{:else}
								<div class="banner ok-b small"><b>All good.</b> {pools.length} {pools.length === 1 ? 'pool' : 'pools'} healthy, {disks.length} disks without warnings.</div>
							{/if}
						{:else if w.type === 'cpu'}
							{#if cpu}
								<div class="v">{Math.round(cpu.user + cpu.system + cpu.iowait)}%</div>
								<div class="sbar"><i style="width: {cpu.user}%; background: var(--c1)"></i><i style="width: {cpu.system}%; background: var(--c2)"></i><i style="width: {cpu.iowait}%; background: var(--wn)"></i></div>
							{:else if d.status}<div class="v">{d.status.load[0].toFixed(2)}</div>{/if}
							{#if d.status}<div class="s mono">load {d.status.load[0].toFixed(2)} · {d.status.cpus} threads{d.mon?.cpu?.temp_c ? ` · ${Math.round(d.mon.cpu.temp_c)} °C` : ''}</div>{/if}
						{:else if w.type === 'memory'}
							{#if mem}
								<div class="v">{bytes(mem.apps)} <span class="unit">in use</span></div>
								<div class="sbar"><i style="width: {pct(mem.apps, mem.total)}%; background: var(--c1)"></i><i style="width: {pct(mem.arc, mem.total)}%; background: var(--c2)"></i></div>
								<div class="s mono">of {bytes(mem.total)}{mem.arc ? ` · ARC ${bytes(mem.arc)}` : ''}</div>
							{:else}<p class="small muted">Looking…</p>{/if}
						{:else if w.type === 'network'}
							{#if net.length}
								<div class="v">↓{mbps(net.at(-1).rx_bps)} <span class="unit">Mb/s</span></div>
								{#if netPath}<svg class="spark" viewBox="0 0 200 40" preserveAspectRatio="none" aria-hidden="true"><path d={netPath.down} vector-effect="non-scaling-stroke" style="stroke: var(--c1)" /><path d={netPath.up} vector-effect="non-scaling-stroke" style="stroke: var(--c2)" /></svg>{/if}
								<div class="s mono">↑{mbps(net.at(-1).tx_bps)} Mb/s · {d.net.interface}</div>
							{:else}<p class="small muted">Collecting samples…</p>{/if}
						{:else if w.type === 'hottest'}
							{#if temps[0]}
								<div class="v">{temps[0].smart.temperature_c} °C</div>
								<div class="sbar"><i class:warm={temps[0].smart.temperature_c >= 45} style="width: {Math.min(100, (temps[0].smart.temperature_c / 60) * 100)}%"></i></div>
								<div class="s mono">{temps[0].name} · {temps[0].model}</div>
							{:else}<p class="small muted">No temperature readings.</p>{/if}
						{:else if w.type === 'pools'}
							{#each pools as p (p.name)}
								<div class="line">
									<span class="mono">{p.name}</span>
									<span class="pill {p.health === 'healthy' ? 'ok' : p.health === 'failed' ? 'err' : 'warn'}">{p.health}</span>
									<span class="spacer small muted mono">{bytes(p.used_bytes)} / {bytes(p.size_bytes)}</span>
								</div>
								<div class="sbar thin"><i style="width: {pct(p.used_bytes, p.size_bytes)}%"></i></div>
							{:else}<p class="small muted">{d.pools ? 'No pools yet.' : 'Looking…'}</p>{/each}
						{:else if w.type === 'temps'}
							{#each temps as x (x.name)}
								<div class="line small"><span class="mono">{x.name}</span><span class="muted">{x.model}</span><span class="spacer mono" class:warmt={x.smart.temperature_c >= 45}>{x.smart.temperature_c} °C</span></div>
							{:else}<p class="small muted">No temperature readings.</p>{/each}
						{:else if w.type === 'alerts'}
							{#each open.slice(0, fit(w)) as a (a.id)}
								<div class="line small"><span class="pill {a.level === 'critical' ? 'err' : a.level === 'warning' ? 'warn' : 'info'}">{a.level}</span><span class="ell">{a.title}</span></div>
							{:else}<p class="small muted">{d.notify ? 'Nothing needs attention.' : 'Looking…'}</p>{/each}
							{#if open.length > fit(w)}<p class="small muted">and {open.length - fit(w)} more</p>{/if}
						{:else if w.type === 'jobs'}
							{#each jobsNow.slice(0, 3) as j (j.id)}
								<div class="line small"><span class="pill info">{j.state}</span><span class="ell">{j.title}</span></div>
							{/each}
							{#each jobsNext.slice(0, Math.max(1, fit(w) - Math.min(3, jobsNow.length))) as n, k (k)}
								<div class="line small"><span class="mono muted">{hm(n.at)}</span><span class="ell">{n.title}</span></div>
							{/each}
							{#if d.jobs && !jobsNow.length && !jobsNext.length}<p class="small muted">Nothing running or coming up.</p>{/if}
							{#if !d.jobs}<p class="small muted">Looking…</p>{/if}
						{:else if w.type === 'containers'}
							{#if d.docker && !d.docker.running}<p class="small muted">Docker isn't running.</p>{/if}
							{#each stacks.slice(0, fit(w)) as s (s.name)}
								<div class="line small"><span class="dot" class:up={s.running > 0}></span><span class="mono">{s.name}</span><span class="spacer muted">{s.state === 'none' ? 'no containers' : `${s.running} of ${s.containers.length} running`}</span></div>
							{:else}{#if d.docker?.running}<p class="small muted">No stacks yet.</p>{/if}{/each}
							{#if !d.docker}<p class="small muted">Looking…</p>{/if}
						{:else if w.type === 'system'}
							{#if d.status}
								<div class="v mono" style="font-size: 18px">{d.status.hostname}</div>
								<div class="s">{d.status.platform.pretty_name}</div>
								<div class="s mono">up {uptime(d.status.uptime_seconds)} · Packrat {d.status.version}</div>
							{/if}
						{:else if w.type === 'clock'}
							<div class="clock">
								<span class="mono t">{now.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}</span>
								<span class="muted">{now.toLocaleDateString([], { weekday: 'long', month: 'long', day: 'numeric' })}</span>
							</div>
						{:else if w.type === 'note'}
							<textarea class="note" aria-label="{titleOf(w)} text" placeholder="Write a note…" maxlength="4000" value={w.text ?? ''} oninput={(e) => setField(w.id, { text: e.currentTarget.value })}></textarea>
						{:else if list !== undefined}
							{@const extra = w.type === 'updates' ? 34 : 0}
							{@const room = fit(w, extra)}
							{@const rowsShown = list && list.length > room ? list.slice(0, room - 1) : (list ?? [])}
							{#if w.type === 'updates' && d.updates}<div class="v">{waiting ? `${waiting} waiting` : 'Up to date'}</div>{/if}
							{#if !list}<p class="small muted">Looking…</p>
							{:else if !list.length}<p class="small muted">{EMPTY[w.type]}</p>
							{:else}
								{#each rowsShown as r, k (k)}
									<div class="line small"><span class="dot {r.tone}"></span><span class="ell">{r.a}</span><span class="spacer"></span><span class="rb {r.tone}">{r.b}</span></div>
								{/each}
								{#if list.length > rowsShown.length}<p class="small muted">+ {list.length - rowsShown.length} more{edit ? ' · make it taller to see them' : ''}</p>{/if}
							{/if}
						{/if}
					</div>

					{#if edit && !column}
						{#each HANDLES as m (m)}<span class="hd hd-{m}" role="presentation" title="Drag to resize" onpointerdown={(e) => start(e, w.id, m)}></span>{/each}
					{/if}
				</section>
{/snippet}

<!-- A lane's widgets, with the outline where the one being dragged lands. -->
{#snippet lined(list, li)}
	{@const others = held?.lane === li ? list.filter((w) => w.id !== held.id) : null}
	{#each list as w, wi (w.id)}
		{#if others && others[held.at]?.id === w.id}{@render landing()}{/if}
		{@render tile(w, wi, list.length)}
	{/each}
	{#if others && held.at >= others.length}{@render landing()}{/if}
{/snippet}
{#snippet landing()}<div class="ghost land" aria-hidden="true" style="height: {held.h}px"></div>{/snippet}

<div class="dash" class:holding={held} class:editing={edit} class:col={column} class:two>
	{#if !column}<div class="dbar">
		<h1>Home</h1>
		<span class="spacer"></span>
		{#if edit}
			<span class="small muted hint">Drag a widget by its top to move it, any edge or corner to resize it. On <span aria-hidden="true">⠿</span>, arrow keys move it and Shift+arrows resize it.</span>
			<button class="btn primary" onclick={() => { edit = false; configId = null; }}>Done</button>
		{:else}
			<button class="btn" onclick={() => (edit = true)}>Edit dashboard</button>
		{/if}
	</div>{/if}

	<div class="body">
		<div class="grid" class:moving={drag} bind:this={gridEl} style={column ? '' : `height: ${px(rows) + (edit ? ROW + GAP : 0)}px`} role="list" aria-label="Widgets" ondragover={(e) => !column && dragType && e.preventDefault()} ondrop={(e) => !column && catDrop(e)}>
			{#if lifted}<div class="ghost" aria-hidden="true" style="left: {col(lifted.x)}; top: {lifted.y * (ROW + GAP)}px; width: {span(lifted.w)}; height: {px(lifted.h)}px"></div>{/if}
			{#if laned}
				{#each laned as lane, li (li)}
					<div class="lane" role="group" aria-label={li ? 'Right column' : 'Left column'}>{@render lined(lane, li)}</div>
				{/each}
			{:else}
				{@render lined(shown, 0)}
			{/if}
		</div>
		{#if column}<button class="btn pillb" class:primary={edit} onclick={() => { edit = !edit; configId = null; }}>{edit ? 'Done' : 'Edit widgets'}</button>{/if}

		{#if edit}
			<aside class="side card" aria-label={config ? 'Widget settings' : 'Add widgets'}>
				{#if config}
					<div class="row" style="justify-content: space-between"><h2>Widget settings</h2><button class="ib" aria-label="Close" onclick={() => (configId = null)}>×</button></div>
					<label class="small">Title<input value={config.title ?? ''} maxlength="60" placeholder={TYPES[config.type].label} oninput={(e) => setField(config.id, { title: e.currentTarget.value })} /></label>
					{#if !column}<div class="small">Size<div class="muted">{config.w} columns × {config.h} rows. Drag an edge or corner, or use Shift and the arrow keys on <span aria-hidden="true">⠿</span>.</div></div>{/if}
					<button class="btn danger" onclick={() => remove(config.id)}>Remove widget</button>
				{:else}
					<h2>Add widgets</h2>
					<p class="small muted" style="margin: 0">{column ? (two ? 'Click one to add it at the foot of the shorter column.' : 'Click one to add it at the bottom of the column.') : 'Click one to add it in the first free space, or drag it onto the grid.'}</p>
					{#each Object.entries(TYPES).sort(([, a], [, b]) => (b.isNew ? 1 : 0) - (a.isNew ? 1 : 0)) as [t, x] (t)}
						<button class="cat" disabled={widgets.length >= MAX_WIDGETS} draggable={!column && widgets.length < MAX_WIDGETS} ondragstart={(e) => catStart(e, t)} ondragend={() => (dragType = null)} onclick={() => add(t)}>
							<span><b>{x.label}</b><span class="small muted">{x.about}</span></span>
							{#if x.isNew}<span class="new">New</span>{/if}
							{#if !column}<span class="small muted mono">{x.w}×{x.h}</span>{/if}
						</button>
					{/each}
				{/if}
			</aside>
		{/if}
	</div>
</div>

<style>
	.dash { display: flex; flex-direction: column; gap: 14px; height: 100%; }
	.dbar { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; }
	.dbar h1 { font-size: 22px; }
	.hint { max-width: 520px; }
	.body { display: flex; gap: 14px; align-items: flex-start; min-height: 0; }
	.grid { position: relative; flex: 1; min-width: 0; }
	.w { position: absolute; box-sizing: border-box; padding: 0; display: flex; flex-direction: column; min-width: 0; background: var(--glass, var(--popover)); z-index: 1; }
	.grid.moving .w:not(.lifted) { transition: top 0.15s ease, left 0.15s ease; }
	.w.lifted { z-index: 5; border-color: var(--ac); box-shadow: var(--popover-shadow); }
	.ghost { position: absolute; box-sizing: border-box; border-radius: 12px; border: 2px dashed var(--ac); background: var(--as); }
	.wh { display: flex; align-items: center; gap: 6px; height: 44px; flex: none; padding: 0 8px 0 16px; }
	.editing .wh { cursor: grab; user-select: none; touch-action: none; }
	.wb { flex: 1 1 auto; min-height: 0; overflow: hidden; display: flex; flex-direction: column; gap: 6px; padding: 0 16px 14px; }
	.wt { all: unset; cursor: pointer; font-size: 12px; font-weight: 600; color: var(--mu); }
	.wt:hover { color: var(--tx); }
	.wt:focus-visible, .grip:focus-visible { outline: 2px solid var(--ac); border-radius: 4px; }
	.grip { display: flex; align-items: center; justify-content: center; width: 28px; height: 28px; margin-left: -8px; border: 0; border-radius: 6px; background: none; color: var(--mu); cursor: grab; }
	.v { font-size: 24px; font-weight: 700; letter-spacing: -0.01em; }
	.unit { font-size: 13px; font-weight: 500; color: var(--mu); }
	.s { font-size: 12px; color: var(--mu); }
	.sbar { display: flex; height: 8px; border-radius: 4px; overflow: hidden; background: var(--sb); flex: none; }
	.sbar.thin { height: 5px; margin-bottom: 6px; }
	.sbar i { display: block; height: 100%; background: var(--c1); }
	.sbar i.warm { background: var(--wn); }
	.warmt { color: var(--wn); }
	.spark { width: 100%; height: 40px; flex: none; }
	.spark path { fill: none; stroke-width: 2; }
	.line { display: flex; align-items: center; gap: 8px; min-width: 0; min-height: 20px; }
	.ell { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
	.rb { flex: none; color: var(--mu); }
	.rb.warn { color: var(--wn); }
	.rb.err { color: var(--er); }
	.dot { width: 8px; height: 8px; border-radius: 50%; background: var(--pa); flex: none; }
	.dot.up, .dot.ok { background: var(--ok); }
	.dot.warn { background: var(--wn); }
	.dot.err { background: var(--er); }
	.dot.ac { background: var(--ac); }
	.banner.ok-b { background: var(--os); color: var(--ok); }
	.banner { margin: 0; }
	.clock { display: flex; flex-direction: column; justify-content: center; gap: 2px; flex: 1; }
	.clock .t { font-size: 40px; font-weight: 500; letter-spacing: -0.02em; line-height: 1.1; }
	.note { flex: 1; min-height: 0; resize: none; border: 0; padding: 0; background: none; color: var(--tx); font: inherit; line-height: 1.5; }
	.note:focus-visible { outline: 2px solid var(--ac); outline-offset: 4px; border-radius: 4px; }
	.ib { min-width: 28px; height: 28px; padding: 0 8px; border-radius: 6px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; cursor: pointer; }
	.ib.x { border: 0; background: none; color: var(--mu); }
	.ib.x:hover { background: var(--er); color: var(--on-er); }
	/* Resize zones: 8 px along each edge, 18 px at the corners. The
	   bottom-right corner shows a grip; the rest show on hover. */
	.hd { position: absolute; z-index: 3; touch-action: none; border-radius: 4px; }
	.hd-n, .hd-s { left: 14px; right: 14px; height: 8px; cursor: ns-resize; }
	.hd-n { top: -4px; }
	.hd-s { bottom: -4px; }
	.hd-e, .hd-w { top: 14px; bottom: 14px; width: 8px; cursor: ew-resize; }
	.hd-e { right: -4px; }
	.hd-w { left: -4px; }
	.hd-nw, .hd-ne, .hd-sw, .hd-se { width: 18px; height: 18px; border-radius: 6px; }
	.hd-nw { top: -5px; left: -5px; cursor: nwse-resize; }
	.hd-ne { top: -5px; right: -5px; cursor: nesw-resize; }
	.hd-sw { bottom: -5px; left: -5px; cursor: nesw-resize; }
	.hd-se { bottom: -5px; right: -5px; cursor: nwse-resize; }
	.hd:hover { background: var(--as); }
	.hd-se::after { content: ''; position: absolute; right: 7px; bottom: 7px; width: 7px; height: 7px; border-right: 2px solid var(--mu); border-bottom: 2px solid var(--mu); border-radius: 0 0 3px 0; }
	.side { width: 280px; flex: none; display: flex; flex-direction: column; gap: 8px; padding: 16px; background: var(--glass, var(--popover)); -webkit-backdrop-filter: var(--blur); backdrop-filter: var(--blur); max-height: 100%; overflow: auto; }
	.side label { display: flex; flex-direction: column; gap: 4px; }
	.side input { min-height: 36px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; }
	.cat { display: flex; align-items: center; gap: 8px; min-height: 44px; padding: 6px 10px; border: 1px solid var(--bd); border-radius: 8px; cursor: grab; background: var(--sf); color: var(--tx); font: inherit; text-align: left; }
	.cat:hover { border-color: var(--ac); }
	.cat > span:first-child { flex: 1; display: flex; flex-direction: column; min-width: 0; }
	.new { padding: 2px 7px; border-radius: 6px; background: var(--as); color: var(--at); font-size: 11px; font-weight: 600; }
	.btn { min-height: 34px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 600; cursor: pointer; }
	.btn.primary { background: var(--ac); color: var(--on); border-color: var(--ac); }
	.btn.danger { color: var(--er); }
	/* The desktop's widget column: one under the other, each as tall as
	   what it shows; the catalog opens beside it. */
	.dash.col { position: relative; height: auto; gap: 12px; }
	.col .body { flex-direction: column; align-items: stretch; gap: 12px; }
	.col .grid { display: flex; flex-direction: column; gap: 12px; }
	.two .grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); align-items: start; }
	.lane { display: flex; flex-direction: column; gap: 12px; min-width: 0; }
	.col .w { position: relative; border-radius: 16px; -webkit-backdrop-filter: var(--blur); backdrop-filter: var(--blur); }
	.col .wh { cursor: grab; user-select: none; }
	.col .w.lifted { z-index: 5; }
	.holding, .holding .wh, .holding .wt { cursor: grabbing; }
	.ghost.land { position: static; flex: none; border-radius: 16px; }
	.col .wb { overflow: visible; }
	.col .banner { display: block; }
	.col .note { min-height: 96px; }
	.col .clock .t { font-size: 32px; }
	.pillb { align-self: center; min-height: 44px; padding: 0 18px; border-radius: 22px; }
	.pillb:not(.primary) { background: var(--glass, var(--popover)); -webkit-backdrop-filter: var(--blur); backdrop-filter: var(--blur); }
	.col .side { position: fixed; right: calc(var(--colw, 300px) + 32px); top: 16px; max-height: calc(100vh - 32px); box-sizing: border-box; z-index: 2; }
	.col .side > * { flex: none; }
	.ib:disabled { opacity: 0.35; cursor: default; }
	/* Phone width: the widgets stack in one column, top to bottom and left
	   to right as on the grid (order). */
	@media (max-width: 760px) {
		.body { flex-direction: column; }
		.grid { height: auto !important; display: flex; flex-direction: column; gap: 12px; }
		.w { position: relative; left: auto !important; top: auto !important; width: auto !important; min-height: 160px; }
		.hd, .ghost { display: none; }
		.side { width: auto; }
	}
	/* Reduce transparency: solid widgets (the desktop's windows do the same). */
	@media (prefers-reduced-transparency: reduce) {
		.w, .side { background: var(--popover); -webkit-backdrop-filter: none; backdrop-filter: none; }
	}
</style>
