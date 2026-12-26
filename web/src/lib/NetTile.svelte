<script>
	// Overview Network tile (design option A): current rates and a
	// 30-minute download/upload sparkline with a hover readout.
	import { mbps, rate } from './format.js';
	// open/ontoggle: the tile's ▾ button opens the network panel in place
	// (design OverviewNetwork.dc.html); the sparkline keeps its readout.
	let { data = null, open = false, ontoggle = null } = $props();
	let hi = $state(null);

	const samples = $derived(data?.samples ?? []);
	const n = $derived(samples.length);
	const last = $derived(n ? samples[n - 1] : null);
	const max = $derived(Math.max(1, ...samples.map((s) => Math.max(s.rx_bps, s.tx_bps))) * 1.1);
	const x = (i) => (n > 1 ? (i / (n - 1)) * 300 : 0);
	const y = (v) => 100 - (v / max) * 100;
	const line = (key) => samples.map((s, i) => `${i ? 'L' : 'M'}${x(i).toFixed(1)} ${y(s[key]).toFixed(1)}`).join(' ');
	const dl = $derived(n > 1 ? line('rx_bps') : '');
	const ul = $derived(n > 1 ? line('tx_bps') : '');
	const area = $derived(n > 1 ? `${dl} L300 100 L0 100 Z` : '');
	const peak = $derived(samples.reduce((a, s) => Math.max(a, s.rx_bps), 0));
	const hx = $derived(hi == null || n < 2 ? 0 : (hi / (n - 1)) * 100);
	const tipX = $derived(Math.min(82, Math.max(18, hx)));
	const ago = (i) => {
		const secs = Math.round((n - 1 - i) * (data?.interval_seconds ?? 10));
		return secs === 0 ? 'now' : secs < 60 ? `${secs} s ago` : `${Math.round(secs / 60)} min ago`;
	};
	const link = $derived(data?.link_speed_mbps ? (data.link_speed_mbps >= 1000 ? `${data.link_speed_mbps / 1000} Gb/s link` : `${data.link_speed_mbps} Mb/s link`) : '');
	const label = $derived(last ? `Network throughput over the last ${Math.round(((n - 1) * (data.interval_seconds ?? 10)) / 60)} minutes on ${data.interface}: download now ${rate(last.rx_bps)}, peak ${rate(peak)}; upload now ${rate(last.tx_bps)}` : 'Network throughput: collecting samples');
</script>

<div class="card tile" class:open>
	<div class="head">
		<span class="k">Network</span>
		<span class="leg"><i style="background: var(--c1)"></i>Down</span>
		<span class="leg"><i style="background: var(--c2)"></i>Up</span>
		{#if ontoggle}<button class="chev" aria-expanded={open} aria-controls="net-panel" aria-label="Network details" onclick={ontoggle}>{open ? '▴' : '▾'}</button>{/if}
	</div>
	<div class="v">{last ? mbps(last.rx_bps) : '–'} <span class="unit">↓ · {last ? mbps(last.tx_bps) : '–'} ↑ Mb/s</span></div>
	<div class="plot" role="img" aria-label={label} onmouseleave={() => (hi = null)}>
		{#if n > 1}
			<svg viewBox="0 0 300 100" preserveAspectRatio="none" aria-hidden="true">
				<path d={area} class="area" />
				<path d={dl} vector-effect="non-scaling-stroke" class="ln" style="stroke: var(--c1)" />
				<path d={ul} vector-effect="non-scaling-stroke" class="ln" style="stroke: var(--c2)" />
			</svg>
			{#if hi != null}
				<div class="cross" style="left: {hx}%"></div>
				<div class="tip mono" style="left: {tipX}%">{ago(hi)} · ↓ {mbps(samples[hi].rx_bps)} · ↑ {mbps(samples[hi].tx_bps)} Mb/s</div>
			{/if}
			<div class="hits">
				{#each samples as _, i (i)}<span role="presentation" onpointerenter={() => (hi = i)} onpointerdown={() => (hi = i)}></span>{/each}
			</div>
		{:else}
			<div class="small muted collecting">Collecting samples…</div>
		{/if}
	</div>
	<div class="s mono">{[data?.interface, link, 'last 30 min'].filter(Boolean).join(' · ')}</div>
</div>

<style>
	.head { display: flex; align-items: center; gap: 8px; }
	.leg { display: inline-flex; align-items: center; gap: 4px; font-size: 12px; font-weight: 500; color: var(--mu); }
	.head .k { margin-right: auto; }
	.chev { min-width: 32px; min-height: 32px; margin: -8px -8px -8px 0; padding: 0; border: 0; border-radius: 6px; background: transparent; color: var(--mu); font: inherit; font-size: 14px; cursor: pointer; }
	.chev:hover { background: var(--sb); color: var(--tx); }
	.tile { margin: 1px; }
	.tile.open { border: 2px solid var(--ac); margin: 0; }
	@media (max-width: 760px) { .chev { min-width: 44px; min-height: 44px; margin: -12px -12px -12px 0; } }
	.leg i { width: 8px; height: 8px; border-radius: 2px; }
	.unit { font-size: 13px; font-weight: 500; color: var(--mu); }
	.v { margin: 6px 0 6px !important; }
	.plot { position: relative; height: 44px; }
	svg { position: absolute; inset: 0; width: 100%; height: 100%; overflow: visible; }
	.area { fill: var(--c1); fill-opacity: 0.12; stroke: none; }
	.ln { fill: none; stroke-width: 2; stroke-linejoin: round; }
	.cross { position: absolute; top: 0; bottom: 0; border-left: 1px solid var(--mu); pointer-events: none; }
	.tip { position: absolute; bottom: calc(100% + 4px); transform: translateX(-50%); white-space: nowrap; font-size: 11px; padding: 3px 7px; border-radius: 6px; background: var(--tx); color: var(--bg); pointer-events: none; z-index: 1; }
	.hits { position: absolute; inset: 0; display: flex; }
	.hits span { flex: 1; height: 100%; }
	.collecting { position: absolute; inset: 0; display: flex; align-items: center; }
	.s { margin-top: 8px; }
</style>
