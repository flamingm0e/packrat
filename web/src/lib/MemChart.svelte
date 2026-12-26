<script>
	// Memory over time: apps, ZFS ARC and page cache stacked against the
	// total (chart tokens c1, c2; page cache in the parity gray).
	// Design: OverviewMemory.dc.html.
	import { bytes } from './format.js';
	let { points = [], total = 0, height = 110 } = $props();
	const W = 600;
	const paths = $derived.by(() => {
		const n = points.length;
		if (n < 2 || !total) return null;
		const x = (i) => ((i / (n - 1)) * W).toFixed(1);
		const y = (v) => (height - (Math.min(total, v) / total) * height).toFixed(1);
		const band = (lo, hi) => 'M' + hi.map((v, i) => `${x(i)} ${y(v)}`).join(' L') + ' L' + lo.map((v, i) => `${x(i)} ${y(v)}`).reverse().join(' L') + ' Z';
		const a1 = points.map((p) => p.apps);
		const a2 = points.map((p, i) => a1[i] + p.arc);
		const a3 = points.map((p, i) => a2[i] + p.cache);
		return { apps: band(points.map(() => 0), a1), arc: band(a1, a2), cache: band(a2, a3) };
	});
	const now = $derived(points.at(-1));
</script>

<div class="chart" role="img" aria-label={now ? `Memory over the last ${Math.max(1, Math.round((points.length * 10) / 60))} minutes: apps ${bytes(now.apps)}, ZFS ARC ${bytes(now.arc)}, page cache ${bytes(now.cache)}, free ${bytes(now.free)} of ${bytes(total)}` : 'Memory over time: collecting samples'} style="height: {height}px">
	{#if paths}
		<svg viewBox="0 0 {W} {height}" preserveAspectRatio="none" aria-hidden="true">
			<path d={paths.apps} class="a" />
			<path d={paths.arc} class="z" />
			<path d={paths.cache} class="c" />
		</svg>
	{:else}
		<span class="empty small muted">Collecting samples…</span>
	{/if}
</div>

<style>
	.chart { position: relative; border-bottom: 1px solid var(--bd); }
	svg { position: absolute; inset: 0; width: 100%; height: 100%; }
	.a { fill: var(--c1); fill-opacity: 0.55; }
	.z { fill: var(--c2); fill-opacity: 0.55; }
	.c { fill: var(--pa); fill-opacity: 0.45; }
	.empty { position: absolute; inset: 0; display: flex; align-items: center; }
</style>
