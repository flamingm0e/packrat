<script>
	// The clean desktop's icons (design: the "Packrat desktop: icons and
	// shortcuts" canvas): Packrat's apps and the shortcuts from Overview ›
	// Apps. Click selects, double-click or Enter opens, right-click shows a
	// menu. Drag to rearrange: in a grid, onto another icon to go before it;
	// placed freely, anywhere. A share user (limited) sees Files, an icon
	// for each share they can open, and shortcuts of their own.
	import { api } from '../api.js';
	import { visiblePoll } from '../poll.js';
	import { appUrl } from '#lib/appurl.js';
	import { apps as APPS, USER_APPS } from './apps.js';

	let { prefs, limited = false, compact = false, width = $bindable(0), occupied = $bindable(0), onopen = () => {}, onweb = () => {}, onsettings = () => {}, onnew = () => {}, onedit = () => {} } = $props();

	let list = $state([]), shares = $state([]);
	async function load(signal) {
		if (limited) {
			// share users can't read Overview › Apps: their shares instead
			try { shares = (await api.filesPlaces(signal)).shares ?? []; } catch { /* keep the last list */ }
			return;
		}
		try { list = (await api.apps(signal)).apps ?? []; } catch { /* keep the last list */ }
	}
	$effect(() => {
		limited;
		const stop = visiblePoll(load, 60000), now = () => load();
		// a shortcut added here or in another window
		window.addEventListener('packrat:apps', now);
		return () => { stop(); window.removeEventListener('packrat:apps', now); };
	});

	const initials = (n) => (n ?? '').split(/[\s\-_.]+/).filter(Boolean).map((w) => w[0]).join('').slice(0, 2).toUpperCase() || '?';
	let broken = $state({});

	const all = $derived([
		...(prefs.deskApps ? APPS.filter((a) => !a.native && !a.web && !a.alias && (!limited || USER_APPS.includes(a.id))).map((a) => ({ id: `app:${a.id}`, kind: 'app', app: a.id, label: a.label, d: a.d })) : []),
		...(prefs.deskApps && limited ? shares.map((p) => ({ id: `share:${p.id}`, kind: 'share', share: p.id, label: p.name, ro: p.can_write === false })) : []),
		...(prefs.deskCuts && !limited ? list.filter((a) => appUrl(a)).map((a) => ({ id: `sc:${a.id}`, kind: 'link', label: a.name, url: appUrl(a), icon: a.icon_url, letters: initials(a.name), src: a })) : []),
		...(prefs.deskCuts && limited ? (prefs.myCuts ?? []).map((c) => ({ id: `my:${c.id}`, kind: 'link', label: c.name, url: c.url, letters: initials(c.name), src: { ...c, mine: true } })) : [])
	].filter((x) => !prefs.iconHidden.includes(x.id)));
	const icons = $derived.by(() => {
		const at = (id) => { const i = prefs.iconOrder.indexOf(id); return i < 0 ? 1e6 : i; };
		return all.map((x, i) => ({ ...x, n: i })).sort((a, b) => at(a.id) - at(b.id) || a.n - b.n);
	});

	const SIZE = { s: { tile: 40, cell: 82, h: 88 }, m: { tile: 52, cell: 96, h: 104 }, l: { tile: 64, cell: 112, h: 122 } };
	const sz = $derived(SIZE[prefs.iconSize] ?? SIZE.m);

	let sel = $state(null), ctx = $state(null); // ctx: { x, y, item | null }
	function open(it, inWindow = false) {
		ctx = null;
		if (it.kind === 'app') onopen(it.app);
		else if (it.kind === 'share') onopen('files', `/files?share=${encodeURIComponent(it.share)}`);
		else if (inWindow) onweb(it.url, it.label);
		else window.open(it.url, '_blank', 'noopener');
	}
	function key(e, it) {
		if (e.key === 'Enter') { e.preventDefault(); open(it); }
		if (e.key === 'ContextMenu' || (e.key === 'F10' && e.shiftKey)) { e.preventDefault(); const r = e.currentTarget.getBoundingClientRect(); ctx = { x: r.right, y: r.top, item: it }; }
	}
	function menu(e, it) {
		e.preventDefault();
		e.stopPropagation();
		sel = it?.id ?? null;
		ctx = { x: Math.min(e.clientX, innerWidth - 250), y: Math.min(e.clientY, innerHeight - 330), item: it };
	}
	function hide(it) { prefs.iconHidden = [...prefs.iconHidden, it.id]; ctx = null; }
	function pin(it) { if (!prefs.pinned.includes(it.app)) prefs.pinned = [...prefs.pinned, it.app]; ctx = null; }
	function byName() {
		prefs.iconOrder = [...icons].sort((a, b) => (a.kind === b.kind ? a.label.localeCompare(b.label) : a.kind === 'app' ? -1 : 1)).map((x) => x.id);
		prefs.iconPos = {};
		ctx = null;
	}

	// Grid: drop an icon on another and it goes before it.
	let dragId = $state(null), overId = $state(null);
	function dropOn(e, it) {
		e.preventDefault();
		e.stopPropagation();
		if (!dragId || dragId === it.id) return end();
		const ids = icons.map((x) => x.id).filter((x) => x !== dragId);
		ids.splice(ids.indexOf(it.id), 0, dragId);
		prefs.iconOrder = ids;
		end();
	}
	function end() { dragId = overId = null; }

	// Placed freely: an icon starts where the grid put it.
	let areaEl = $state(null), areaH = $state(600);
	const rows = $derived(Math.max(1, Math.floor((areaH - 32 + 4) / (sz.h + 4))));
	// beside the dashboard the icons take only the columns they fill
	const gridW = $derived(40 + Math.max(1, Math.ceil(icons.length / rows)) * (sz.cell + 8) - 8);
	$effect(() => { width = compact ? (prefs.arrange === 'free' ? 2 * sz.cell + 56 : gridW) : 0; });
	// Leave room for the first column in free placement. An icon dragged
	// over the background still takes precedence over a bay.
	$effect(() => { occupied = !icons.length ? 0 : prefs.arrange === 'free' ? sz.cell + 40 : gridW; });
	const home = (i) => ({ x: 20 + Math.floor(i / rows) * (sz.cell + 8), y: 16 + (i % rows) * (sz.h + 4) });
	const posOf = (it, i) => prefs.iconPos[it.id] ?? home(i);
	function freeDrag(e, it, i) {
		if (prefs.arrange !== 'free' || e.button !== 0) return;
		const p0 = posOf(it, i), x0 = e.clientX, y0 = e.clientY;
		let moved = false;
		const mv = (m) => {
			const dx = m.clientX - x0, dy = m.clientY - y0;
			if (!moved && Math.abs(dx) + Math.abs(dy) < 4) return;
			moved = true;
			prefs.iconPos = { ...prefs.iconPos, [it.id]: { x: Math.max(0, Math.round((p0.x + dx) / 8) * 8), y: Math.max(0, Math.round((p0.y + dy) / 8) * 8) } };
		};
		const up = () => { window.removeEventListener('pointermove', mv); window.removeEventListener('pointerup', up); };
		window.addEventListener('pointermove', mv);
		window.addEventListener('pointerup', up);
	}
</script>

<svelte:window onpointerdown={(e) => { if (ctx && !e.target.closest?.('.ctx')) ctx = null; }} onkeydown={(e) => e.key === 'Escape' && (ctx = null)} />

<div
	class="icons"
	class:free={prefs.arrange === 'free'}
	class:compact
	bind:this={areaEl}
	bind:clientHeight={areaH}
	style="--tile: {sz.tile}px; --cell: {sz.cell}px; --h: {sz.h}px{compact ? `; width: ${width}px` : ''}"
	role="presentation"
	onpointerdown={(e) => { if (e.target === areaEl) sel = null; }}
	oncontextmenu={(e) => { if (e.target === areaEl) menu(e, null); }}
>
	{#each icons as it, i (it.id)}
		{@const p = prefs.arrange === 'free' ? posOf(it, i) : null}
		<button
			class="ic"
			class:sel={sel === it.id}
			class:over={overId === it.id && dragId !== it.id}
			style="--i: {Math.min(i, 14)}{p ? `; left: ${p.x}px; top: ${p.y}px` : ''}"
			draggable={prefs.arrange === 'grid'}
			aria-label={it.kind === 'link' ? `${it.label}, shortcut, opens in a new tab` : it.kind === 'share' ? `${it.label}, share${it.ro ? ', read-only' : ''}` : it.label}
			onclick={() => (sel = it.id)}
			ondblclick={() => open(it)}
			onkeydown={(e) => key(e, it)}
			oncontextmenu={(e) => menu(e, it)}
			onpointerdown={(e) => freeDrag(e, it, i)}
			ondragstart={(e) => { dragId = it.id; e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', it.id); }}
			ondragover={(e) => { if (dragId) { e.preventDefault(); e.stopPropagation(); overId = it.id; } }}
			ondrop={(e) => dropOn(e, it)}
			ondragend={end}
		>
			<span class="tile" class:link={it.kind === 'link'} class:share={it.kind === 'share'}>
				{#if it.kind === 'app'}
					<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d={it.d} /></svg>
				{:else if it.kind === 'share'}
					<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" /></svg>
					{#if it.ro}<span class="arrow ro" aria-hidden="true" title="Read-only"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round"><path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7S2 12 2 12z" /><circle cx="12" cy="12" r="3" /></svg></span>{/if}
				{:else if it.icon && !broken[it.id]}
					<img src={it.icon} alt="" onerror={() => (broken = { ...broken, [it.id]: true })} />
				{:else}
					<span class="letters" aria-hidden="true">{it.letters}</span>
				{/if}
				{#if it.kind === 'link'}<span class="arrow" aria-hidden="true"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round"><path d="M7 17L17 7M9 7h8v8" /></svg></span>{/if}
			</span>
			<span class="lab">{it.label}</span>
		</button>
	{/each}
</div>

{#if ctx}
	<div class="ctx" role="menu" style="left: {ctx.x}px; top: {ctx.y}px">
		{#if ctx.item}
			{@const it = ctx.item}
			{#if it.kind === 'link'}
				<div class="cap small muted">{it.label} · {it.url}</div>
				<button role="menuitem" onclick={() => open(it)}>Open in a new tab</button>
				<button role="menuitem" onclick={() => open(it, true)}>Open in a window</button>
				<button role="menuitem" onclick={() => { const a = it.src; ctx = null; onedit(a); }}>Edit shortcut…</button>
			{:else if it.kind === 'share'}
				<div class="cap small muted">Share {it.label}{it.ro ? ' · read-only for you' : ''}</div>
				<button role="menuitem" onclick={() => open(it)}>Open in Files</button>
			{:else}
				<button role="menuitem" onclick={() => open(it)}>Open</button>
				{#if !prefs.pinned.includes(it.app)}<button role="menuitem" onclick={() => pin(it)}>Pin to the rail</button>{/if}
			{/if}
			<div class="sepl"></div>
			<button role="menuitem" class="bad" onclick={() => hide(it)}>Remove from desktop</button>
		{:else}
			<button role="menuitem" onclick={() => { ctx = null; onnew(); }}>New shortcut…</button>
			{#if prefs.iconHidden.length}<button role="menuitem" onclick={() => { prefs.iconHidden = []; ctx = null; }}>Show removed icons ({prefs.iconHidden.length})</button>{/if}
			<div class="sepl"></div>
			<button role="menuitem" onclick={byName}>Arrange by name</button>
			<button role="menuitem" onclick={() => { prefs.arrange = prefs.arrange === 'grid' ? 'free' : 'grid'; ctx = null; }}>Keep arranged in a grid {#if prefs.arrange === 'grid'}<span class="ok">✓</span>{/if}</button>
			<div class="sepl"></div>
			<button role="menuitem" onclick={() => { ctx = null; onsettings(); }}>Change wallpaper…</button>
			{#if !limited}<button role="menuitem" onclick={() => { prefs.home = prefs.home === 'icons' ? 'dash' : 'icons'; ctx = null; }}>{prefs.home === 'icons' ? 'Show the dashboard instead' : 'Show only icons'}</button>{/if}
			<button role="menuitem" onclick={() => { ctx = null; onsettings(); }}>Desktop settings…</button>
		{/if}
	</div>
{/if}

<style>
	.icons { position: absolute; inset: 0; display: grid; grid-auto-flow: column; grid-template-rows: repeat(auto-fill, var(--h)); grid-auto-columns: var(--cell); gap: 4px 8px; padding: 16px 20px; align-content: start; justify-content: start; }
	.icons.compact { right: auto; }
		.icons.free { display: block; }
	.free .ic { position: absolute; width: var(--cell); height: var(--h); }
	.ic { z-index: 1; display: flex; flex-direction: column; align-items: center; gap: 6px; padding: 6px 2px; border: 0; border-radius: 10px; background: none; color: var(--tx); font: inherit; cursor: default; touch-action: none; }
	/* The icons arrive one after the other; the tile lifts under the pointer. */
	.ic { animation: arrive 0.26s ease-out backwards; animation-delay: calc(var(--i, 0) * 25ms); }
	@keyframes arrive { from { opacity: 0; transform: translateY(10px) scale(0.94); } }
	.ic .tile { transition: transform 0.15s ease-out; }
	.ic:hover .tile { transform: translateY(-2px); }
	.ic:active .tile { transform: scale(0.94); }
	@media (prefers-reduced-motion: reduce) { .ic { animation: none; } .ic .tile { transition: none; } .ic:hover .tile, .ic:active .tile { transform: none; } }
	.ic:hover { background: var(--sb); }
	.ic.sel { background: var(--as); }
	.ic.over { box-shadow: inset 3px 0 0 var(--ac); }
	.ic:focus-visible { outline: 2px solid var(--ac); outline-offset: 2px; }
	.tile { position: relative; display: grid; place-items: center; width: var(--tile); height: var(--tile); border-radius: 28%; background: var(--ac); color: var(--on); box-shadow: var(--knob-shadow); flex: none; }
	.tile svg { width: 50%; height: 50%; }
	.tile.share { background: var(--as); color: var(--at); border: 1px solid var(--ac); }
	.arrow.ro svg { width: 12px; height: 12px; }
	.tile.link { background: var(--popover); color: var(--tx); border: 1px solid var(--bd); }
	.tile img { width: 70%; height: 70%; object-fit: contain; }
	.letters { font-weight: 700; font-size: calc(var(--tile) * 0.36); }
	.arrow { position: absolute; right: -4px; bottom: -4px; width: 18px; height: 18px; display: grid; place-items: center; border-radius: 6px; background: var(--popover); color: var(--tx); border: 1px solid var(--bd); }
	.arrow svg { width: 11px; height: 11px; }
	.lab { max-width: calc(var(--cell) - 4px); padding: 1px 6px; border-radius: 5px; font-size: 12px; font-weight: 500; line-height: 1.3; text-align: center; overflow-wrap: anywhere; text-shadow: 0 1px 3px var(--bg), 0 0 8px var(--bg); }
	.ic.sel .lab { background: var(--ac); color: var(--on); text-shadow: none; }
	.ctx { position: fixed; z-index: 8000; min-width: 230px; padding: 6px; border-radius: 12px; background: var(--popover); border: 1px solid var(--bd); box-shadow: var(--popover-shadow); display: flex; flex-direction: column; }
	.ctx button { display: flex; align-items: center; gap: 8px; padding: 8px 10px; border: 0; border-radius: 8px; background: none; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.ctx button:hover, .ctx button:focus-visible { background: var(--sb); }
	.ctx .bad { color: var(--er); }
	.ctx .ok { margin-left: auto; color: var(--ac); }
	.cap { padding: 6px 10px 4px; max-width: 280px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.sepl { height: 1px; background: var(--bd); margin: 4px 0; }
</style>
