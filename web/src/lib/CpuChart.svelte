<script>
	// CPU over time: user, system and iowait stacked (chart tokens c1, c2;
	// iowait in the warning color). Design: Monitor.dc.html.
	let { points = [], height = 150, label = 'CPU over time' } = $props();
	const W = 600;
	const paths = $derived.by(() => {
		const n = points.length;
		if (n < 2) return null;
		const x = (i) => ((i / (n - 1)) * W).toFixed(1);
		const y = (v) => (height - (Math.min(100, v) / 100) * height).toFixed(1);
		const band = (lo, hi) => 'M' + hi.map((v, i) => `${x(i)} ${y(v)}`).join(' L') + ' L' + lo.map((v, i) => `${x(i)} ${y(v)}`).reverse().join(' L') + ' Z';
		const zero = points.map(() => 0);
		const a1 = points.map((p) => p.user);
		const a2 = points.map((p, i) => a1[i] + p.system);
		const a3 = points.map((p, i) => a2[i] + p.iowait);
		return { user: band(zero, a1), sys: band(a1, a2), io: band(a2, a3) };
	});
	const now = $derived(points.at(-1));
</script>

<div class="chart" role="img" aria-label="{label}{now ? `: now ${Math.round(now.user + now.system + now.iowait)}%` : ''}" style="height: {height}px">
	{#if paths}
		<svg viewBox="0 0 {W} {height}" preserveAspectRatio="none" aria-hidden="true">
			<path d="M0 {height / 2} H{W}" class="mid" vector-effect="non-scaling-stroke" />
			<path d={paths.user} class="u" />
			<path d={paths.sys} class="s" />
			<path d={paths.io} class="io" />
		</svg>
		<span class="tick" style="top: 0">100%</span><span class="tick" style="top: {height / 2 - 12}px">50%</span>
	{:else}
		<span class="empty small muted">Collecting samples…</span>
	{/if}
</div>

<style>
	.chart { position: relative; border-bottom: 1px solid var(--bd); }
	svg { position: absolute; inset: 0; width: 100%; height: 100%; }
	.mid { stroke: var(--bd); stroke-dasharray: 3 4; fill: none; }
	.u { fill: var(--c1); fill-opacity: 0.55; }
	.s { fill: var(--c2); fill-opacity: 0.55; }
	.io { fill: var(--wn); fill-opacity: 0.45; }
	.tick { position: absolute; right: 0; font-size: 11px; color: var(--mu); }
	.empty { position: absolute; inset: 0; display: flex; align-items: center; justify-content: center; }
</style>
