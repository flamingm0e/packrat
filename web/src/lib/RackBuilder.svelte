<script>
	// Building a 10-inch rack (owner, 2026-12-19; design:
	// canvas/enclosure-rack, Builder): its height, then the modules from the
	// top, a custom module's groups of bays, and which disk sits in each bay.
	// The server lays it out as it changes (POST /api/v1/enclosure/rack):
	// the preview is its drawing. Each module keeps its own disks, so moving
	// a module moves them with it.
	import { api } from './api.js';
	import { bytes } from './format.js';
	import { rackBays, rackGroups, rackOnly, rackUnits } from './enclosure.js';
	import EnclosureDrawing from './EnclosureDrawing.svelte';

	// rack: the draft's rack, changed in place; kinds: rack_modules of GET
	// /api/v1/enclosure/models; disks: GET /api/v1/disks; layout: the
	// latest lay-out, { enclosure, drawing } (null while none).
	let { rack = $bindable(), kinds, disks, byId, useOf, layout = $bindable(null) } = $props();

	const kind = (id) => kinds.find((k) => k.id === id);
	const used = $derived(rack.modules.reduce((n, m) => n + rackUnits(m, kinds), 0));
	const free = $derived(rack.units - used);
	const spans = $derived.by(() => {
		let top = rack.units;
		return rack.modules.map((m) => {
			const n = rackUnits(m, kinds), s = n > 1 ? `U${top}–${top - n + 1}` : `U${top}`;
			top -= n;
			return s;
		});
	});
	let nextKey = $state(1000);
	const newCustom = () => ({ units: 1, groups: [{ bays: 4, size: '2.5', standing: false, rows: 2 }] });
	function setKind(m, id) {
		const k = kind(id);
		if (!k || id === m.kind) return;
		m.kind = id; m.disks = []; m.text = ''; m.mirror = false; m.bays = 0;
		if (k.custom) Object.assign(m, newCustom()); else { delete m.units; delete m.groups; }
	}
	function move(i, by) {
		const j = i + by;
		if (j < 0 || j >= rack.modules.length) return;
		[rack.modules[i], rack.modules[j]] = [rack.modules[j], rack.modules[i]];
	}
	function add() { if (free > 0) rack.modules.push({ key: nextKey++, kind: 'plate', text: '', disks: [] }); }
	// A module whose bay count changed keeps its first disks.
	$effect(() => {
		for (const m of rack.modules) {
			const n = rackBays(m, kinds);
			if ((m.disks ?? []).length > n) m.disks = m.disks.slice(0, n);
		}
	});

	// The lay-out, a moment after each change; an answer to an older rack
	// is dropped.
	let error = $state(''), seq = 0, timer;
	$effect(() => {
		const body = rackOnly(rack), mine = ++seq;
		clearTimeout(timer);
		timer = setTimeout(async () => {
			try {
				const l = await api.rackLayout(body);
				if (mine === seq) { layout = { ...l, enclosure: { ...l.enclosure, groups: l.enclosure?.groups ?? [] } }; error = ''; }
			} catch (e) { if (mine === seq) error = e.message; }
		}, 200);
		return () => clearTimeout(timer);
	});
	const withBays = $derived(rack.modules.filter((m) => rackBays(m, kinds) > 0));
	// a rack with no bays lays out with no groups (#384): it is drawn, and
	// can't be saved until a module with bays is added
	const laidGroups = $derived(layout?.enclosure?.groups ?? []);
	const current = $derived(!!layout?.drawing && laidGroups.length === withBays.length && laidGroups.every((g, i) => g.slots.length === rackBays(withBays[i], kinds)));
	const preview = $derived(current ? { name: layout.enclosure.name, groups: rackGroups(rack, kinds, laidGroups) } : null);
	let picked = $state(null);

	const placedElsewhere = (disk, m, si) => !!disk && rack.modules.some((o) => (o.disks ?? []).some((d, i) => d === disk && !(o === m && i === si)));
	// Fill the empty bays with the disks in no bay, in name order: spinning
	// disks in the 3.5-inch bays (Bay n), SATA SSDs in the 2.5-inch ones.
	function fill() {
		if (!current) return;
		const taken = new Set(rack.modules.flatMap((m) => m.disks ?? []).filter(Boolean));
		const order = (l) => l.filter((d) => !d.system && !taken.has(d.by_id)).sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
		const hdd = order(disks.filter((d) => d.rotational)), ssd = order(disks.filter((d) => !d.rotational && d.transport !== 'nvme'));
		laidGroups.forEach((g, gi) => {
			const m = withBays[gi];
			m.disks = g.slots.map((s, si) => m.disks?.[si] || ((s.label.startsWith('Bay') ? hdd : ssd).shift()?.by_id ?? ''));
		});
	}
</script>

<div class="rb">
	<div class="form">
		<div class="row" style="gap: 10px">
			<span class="lab">Height</span>
			<button class="btn sq" aria-label="One U less" disabled={free <= 0 || rack.units <= 1} onclick={() => rack.units--}>−</button>
			<span class="mono hv">{rack.units}U</span>
			<button class="btn sq" aria-label="One U more" disabled={rack.units >= 12} onclick={() => rack.units++}>+</button>
			<span class="small muted">{used}U of {rack.units}U used</span>
		</div>
		<div class="small muted">From the top</div>
		{#each rack.modules as m, i (m.key)}
			{@const k = kind(m.kind)}
			<div class="mod">
				<div class="row" style="gap: 6px; flex-wrap: wrap">
					<span class="mono span">{spans[i]}</span>
					<select class="grow" aria-label="Module in {spans[i]}" value={m.kind} onchange={(e) => setKind(m, e.currentTarget.value)}>
						{#each kinds as o (o.id)}
							<option value={o.id} disabled={o.id !== m.kind && o.units > rackUnits(m, kinds) + free}>{o.custom ? 'Custom module…' : `${o.name} · ${o.units}U`}</option>
						{/each}
					</select>
					{#if k?.text}<input class="txt" aria-label="Text on the plate in {spans[i]}" placeholder="Text on it" maxlength="24" bind:value={m.text} />{/if}
					{#if k?.bay_counts?.length}
						<select aria-label="Bays in {spans[i]}" value={String(m.bays || k.bays)} onchange={(e) => (m.bays = Number(e.currentTarget.value) === k.bays ? 0 : Number(e.currentTarget.value))}>
							{#each k.bay_counts as n (n)}<option value={String(n)}>{n} bays</option>{/each}
						</select>
					{/if}
					{#if k?.mirror}<button class="btn" aria-pressed={!!m.mirror} onclick={() => (m.mirror = !m.mirror)}>{m.mirror ? 'Mirrored' : 'Mirror'}</button>{/if}
					<button class="btn sq" aria-label="Move {spans[i]} up" disabled={i === 0} onclick={() => move(i, -1)}>↑</button>
					<button class="btn sq" aria-label="Move {spans[i]} down" disabled={i === rack.modules.length - 1} onclick={() => move(i, 1)}>↓</button>
					<button class="btn sq" aria-label="Remove {spans[i]}" disabled={rack.modules.length < 2} onclick={() => rack.modules.splice(i, 1)}>×</button>
				</div>
				{#if k?.custom}
					<div class="custom">
						<div class="row" style="gap: 8px">
							<label class="row small" style="gap: 6px">Height
								<select value={String(m.units)} onchange={(e) => (m.units = Number(e.currentTarget.value))}>
									{#each [1, 2, 3, 4] as u (u)}<option value={String(u)} disabled={u > (Number(m.units) || 1) + free}>{u}U</option>{/each}
								</select>
							</label>
							<span class="small muted spacer">Groups of bays, left to right</span>
						</div>
						{#each m.groups as g, gi (gi)}
							<div class="row" style="gap: 6px; flex-wrap: wrap">
								<input type="number" min="1" max="24" aria-label="Bays in group {gi + 1}" bind:value={g.bays} style="width: 70px" />
								<select aria-label="Drive size of group {gi + 1}" bind:value={g.size}><option value="2.5">2.5-inch</option><option value="3.5">3.5-inch</option></select>
								<select aria-label="How group {gi + 1} sits" value={g.standing ? 'stand' : 'flat'} onchange={(e) => (g.standing = e.currentTarget.value === 'stand')}><option value="flat">Lying flat</option><option value="stand">Standing</option></select>
								<select aria-label="Rows of group {gi + 1}" value={String(g.rows)} onchange={(e) => (g.rows = Number(e.currentTarget.value))}>
									{#each [1, 2, 3, 4] as r (r)}<option value={String(r)}>{r} {r === 1 ? 'row' : 'rows'}</option>{/each}
								</select>
								<button class="btn sq" aria-label="Remove group {gi + 1}" disabled={m.groups.length < 2} onclick={() => m.groups.splice(gi, 1)}>×</button>
							</div>
						{/each}
						<button class="btn" style="align-self: flex-start" disabled={m.groups.length >= 4} onclick={() => m.groups.push({ bays: 2, size: '3.5', standing: false, rows: 1 })}>Add a group</button>
					</div>
				{/if}
			</div>
		{/each}
		{#if free > 0}
			<div class="row" style="gap: 10px"><span class="small muted">{free}U free at the bottom</span><button class="btn" onclick={add}>Add a module</button></div>
		{/if}
		{#if error}<p class="small err-t" role="alert">{error}</p>{/if}
		{#if !withBays.length}<p class="small" role="status" style="margin: 0; color: var(--wn)">The rack has no bays yet: add a module with bays (a hot-swap module, or a custom one) to save it.</p>{/if}
		<p class="small muted" style="margin: 0">3.5-inch bays are Bay 1, 2…, 2.5-inch ones SSD 1, 2…, left to right and top to bottom in each module, the top module first. Moving a module moves its bays and the disks in them.</p>
	</div>
	<div class="pv">
		<div class="small muted">Preview · seen from the front</div>
		{#if current && preview}
			<EnclosureDrawing model={{ maker: '', name: preview.name, drawing: layout.drawing }} enc={preview} {byId} {useOf} bind:picked />
		{:else}
			<p class="small muted">Laying it out…</p>
		{/if}
	</div>
</div>

{#if current && preview && preview.groups.length}
	<div class="row" style="gap: 10px; flex-wrap: wrap">
		<b class="small">Which disk is in each bay</b>
		<span class="spacer"></span>
		<button class="btn" onclick={fill}>Fill the empty bays in name order</button>
	</div>
	{#each preview.groups as g, gi (gi)}
		{@const m = withBays[gi]}
		<div class="small muted">{g.label}</div>
		<div class="bays">
			{#each g.slots as s, si (si)}
				<label class="bay">
					<b class="small">{s.label}</b>
					<select aria-label="Disk in {s.label}" value={m.disks?.[si] ?? ''} onchange={(e) => { const d = [...(m.disks ?? [])]; d[si] = e.currentTarget.value; m.disks = d; }}>
						<option value="">Empty</option>
						{#if s.disk && !byId[s.disk]}<option value={s.disk}>Missing disk</option>{/if}
						{#each disks as d (d.by_id)}<option value={d.by_id} disabled={placedElsewhere(d.by_id, m, si)}>{d.name} · {bytes(d.size_bytes)}{d.model ? ` · ${d.model}` : ''}</option>{/each}
					</select>
				</label>
			{/each}
		</div>
	{/each}
{/if}

<style>
	.rb { display: flex; gap: 24px; align-items: flex-start; flex-wrap: wrap; }
	.form { flex: 1 1 420px; min-width: 0; display: flex; flex-direction: column; gap: 10px; }
	.pv { flex: 0 1 440px; min-width: 0; display: flex; flex-direction: column; gap: 8px; }
	.lab { width: 56px; color: var(--mu); }
	.hv { width: 40px; text-align: center; font-weight: 600; }
	.mod { display: flex; flex-direction: column; gap: 8px; }
	.span { width: 64px; flex: none; color: var(--t2); }
	.grow { flex: 1 1 200px; min-width: 0; }
	.txt { width: 130px; }
	.custom { margin-left: 70px; display: flex; flex-direction: column; gap: 8px; padding: 10px 12px; border: 1px solid var(--bd); border-radius: 12px; background: var(--sf); }
	select, input { min-height: 36px; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; min-width: 0; box-sizing: border-box; }
	.btn.sq { min-width: 36px; padding: 0 8px; }
	.btn[aria-pressed='true'] { border-color: var(--ac); background: var(--as); }
	.bays { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 8px; }
	.bay { display: flex; flex-direction: column; gap: 6px; padding: 8px; border: 1px solid var(--bd); border-radius: 10px; background: var(--sf); min-width: 0; }
	.bay select { width: 100%; font-size: 12px; }
	.err-t { color: var(--er); margin: 0; }
	@media (max-width: 760px) { .bays { grid-template-columns: repeat(2, minmax(0, 1fr)); } .custom { margin-left: 0; } }
</style>
