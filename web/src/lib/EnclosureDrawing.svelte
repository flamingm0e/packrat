<script>
	// A known case drawn as the case (design: canvas/enclosure-n5; owner,
	// 2026-12-18, the N5 and then the other Jonsbo cases in its manner):
	// the view the catalog gives (GET /api/v1/enclosure/models,
	// drawing), with each disk in its real bay. Bays the view doesn't show
	// (mounts inside the case) are the page's to list. A 10-inch rack
	// (owner, 2026-12-19; canvas/enclosure-rack) is drawn the same way,
	// from the drawing the server lays out of its modules.
	import { smartState } from './format.js';
	import { place, bayNumber, seenFrom, hasFeet } from './enclosure.js';

	// model: the case; enc: the saved layout (it has the case's bays);
	// byId: disks by their by-id path; useOf: what a disk is used for;
	// picked: 'group:slot' of the bay picked, or null.
	let { model, enc, byId, useOf, desktop = false, picked = $bindable(null) } = $props();
	const d = $derived(model.drawing);
	// A bay too short for two lines at the size drawn (a rack's 1U trays
	// in the builder's preview, a 19-inch chassis's) shows its number and
	// disk on one; one under 17 px across or high (24 standing, or a 1U
	// server's, on a phone) is written small, a standing one as its number
	// only.
	let cw = $state(0);
	const short = (r) => cw > 0 && (r.h * cw) / d.width < 40;
	const tiny = (r) => cw > 0 && (Math.min(r.w, r.h) * cw) / d.width < 17;
	// A tall known case is drawn no higher than 780 px; a rack you build
	// (no id) keeps its full width.
	const widest = $derived(model.id ? Math.min(610, Math.round((780 * d.width) / d.height)) : 610);
	const bays = $derived(
		d.bays.flatMap((rects, gi) =>
			rects.map((r, si) => {
				const slot = enc.groups[gi].slots[si], disk = byId[slot.disk];
				return { key: `${gi}:${si}`, r, slot, disk, st: disk ? smartState(disk.smart) : null, standing: r.h > r.w, n: bayNumber(slot.label) };
			})
		)
	);
</script>

<div class="wrap" style:max-width={desktop ? "100%" : widest + "px"}>
	<div class="case" bind:clientWidth={cw} style="aspect-ratio: {d.width} / {d.height}" role="group" aria-label="{[model.maker, model.name].filter(Boolean).join(' ')}, {seenFrom(d.view)}">
		{#each d.parts as p, i (i)}
			<div class="part {p.kind}" class:tall={p.h > p.w} style={place(p, d)} aria-hidden="true">
				{#if p.kind === 'controls'}<i class="pw"></i><i class="usb"></i><i class="usbc"></i><i class="jack"></i>{/if}
				{#if p.text}<span class="ptxt">{p.text}</span>{/if}
			</div>
		{/each}
		{#each bays as b (b.key)}
			{#if !b.slot.disk}
				<div class="bay empty" class:standing={b.standing} class:tiny={tiny(b.r)} class:short={!b.standing && short(b.r)} style={place(b.r, d)} title="{b.slot.label}: empty"><b>{b.n}</b><span class="txt muted">Empty</span></div>
			{:else if !b.disk}
				<div class="bay missing" class:standing={b.standing} class:tiny={tiny(b.r)} class:short={!b.standing && short(b.r)} style={place(b.r, d)} title="{b.slot.label}: the disk laid out here is missing"><i class="strip warn"></i><b>{b.n}</b><span class="txt" style="color: var(--wn)">Missing</span></div>
			{:else}
				<button class="bay" class:standing={b.standing} class:tiny={tiny(b.r)} class:short={!b.standing && short(b.r)} class:on={picked === b.key} style={place(b.r, d)} aria-pressed={picked === b.key}
					aria-label="{b.slot.label}: {b.disk.name}, {useOf(b.disk)}, {b.st.label}" title="{b.slot.label} · {b.disk.name} · {useOf(b.disk)}"
					onclick={() => (picked = picked === b.key ? null : b.key)}>
					<i class="strip {b.st.cls}"></i>
					<b>{b.n}</b>
					<span class="txt"><span class="mono dev">{b.disk.name}</span> · {useOf(b.disk)}</span>
				</button>
			{/if}
		{/each}
	</div>
	{#if hasFeet(model)}<div class="feet" aria-hidden="true"><i></i><i></i></div>{/if}
</div>

<style>
	.wrap { width: 100%; flex: none; }
	.case { position: relative; width: 100%; box-sizing: border-box; border: 2px solid var(--bd); border-radius: 14px; background: var(--sf); }
	.part { position: absolute; box-sizing: border-box; border: 1px solid var(--bd); border-radius: 8px; }
	.part.vent { background-image: radial-gradient(var(--bd) 1.2px, transparent 1.6px); background-size: 8px 8px; }
	.part.panel { background: var(--sb); }
	.part.controls { display: flex; align-items: center; justify-content: center; gap: 14px; background: var(--sb); }
	.part.controls.tall { flex-direction: column; gap: 10px; }
	/* a rack's parts */
	.part.handle { border: 3px solid var(--bd); border-bottom: 0; border-radius: 12px 12px 0 0; }
	.part.rail { border: 0; border-radius: 0; background: var(--sb); }
	.part.unit { border: 0; border-radius: 0; display: flex; align-items: center; justify-content: center; }
	.part.module { border: 0; border-radius: 0; box-shadow: inset 0 -1px 0 var(--bd); }
	.part.fan { border: 5px solid var(--bd); border-radius: 50%; background: var(--sb); }
	.part.psu { background-image: radial-gradient(var(--bd) 1.2px, transparent 1.6px); background-size: 8px 8px; display: flex; align-items: center; justify-content: center; }
	.part.free { border-style: dashed; border-color: var(--mu); display: flex; align-items: center; justify-content: center; }
	.part.panel { display: flex; align-items: center; justify-content: center; }
	.ptxt { color: var(--mu); font-size: 11px; white-space: nowrap; overflow: hidden; }
	.unit .ptxt { font-family: var(--font-mono), ui-monospace, monospace; font-size: 10px; }
	.panel .ptxt { font-size: 18px; font-weight: 700; letter-spacing: 0.35em; }
	.controls i { box-sizing: border-box; border: 1.5px solid var(--mu); flex: none; }
	.pw { width: 18px; height: 18px; border-radius: 50%; border-width: 2px; }
	.usb { width: 20px; height: 8px; border-radius: 2px; }
	.usbc { width: 14px; height: 6px; border-radius: 3px; }
	.jack { width: 8px; height: 8px; border-radius: 50%; }
	.bay { position: absolute; box-sizing: border-box; display: flex; flex-direction: column; justify-content: center; gap: 2px; min-width: 0; padding: 0 8px 0 13px; border: 1px solid var(--bd); border-radius: 7px; background: var(--sb); color: var(--tx); font: inherit; font-size: 11px; text-align: left; overflow: hidden; }
	.bay.short { flex-direction: row; align-items: center; justify-content: flex-start; gap: 6px; }
	.bay.standing { align-items: center; justify-content: flex-start; padding: 13px 0 8px; gap: 8px; }
	.bay.tiny { border-radius: 4px; line-height: 1; }
	.bay.tiny b { font-size: 9px; letter-spacing: -0.03em; }
	.bay.tiny .txt, .bay.tiny .dev { font-size: 8px; line-height: 1; }
	.bay.tiny.standing .txt { display: none; }
	button.bay { cursor: pointer; }
	button.bay:hover { border-color: var(--pa); }
	button.bay:focus-visible { outline: 2px solid var(--ac); outline-offset: 2px; z-index: 1; }
	.bay.on { border-color: var(--ac); box-shadow: inset 0 0 0 1px var(--ac); background: var(--as); }
	.bay.empty, .bay.missing { border-style: dashed; border-color: var(--mu); background: none; }
	.bay b { font-size: 12px; flex: none; }
	.txt { color: var(--mu); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; min-width: 0; min-height: 0; }
	.standing .txt { writing-mode: vertical-rl; flex: 1; }
	.dev { color: var(--t2); }
	.strip { position: absolute; left: 0; top: 0; bottom: 0; width: 5px; background: var(--pa); }
	.standing .strip { right: 0; bottom: auto; width: auto; height: 5px; }
	.strip.ok { background: var(--ok); }
	.strip.warn { background: var(--wn); }
	.strip.err { background: var(--er); }
	.feet { display: flex; justify-content: space-between; padding: 0 7%; }
	.feet i { width: 12%; height: 10px; border-radius: 0 0 5px 5px; background: var(--bd); }
</style>
