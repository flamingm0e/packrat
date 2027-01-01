<script>
	import { visiblePoll, superseded } from '#lib/poll.js';
	// System monitor (issue #74; design: Monitor.dc.html, PhoneMonitor.dc.html).
	// Read-only: what uses the CPU, memory, disks and network, by service,
	// container and job; GPUs, and the processes as a tree (owner, 2026-12-24).
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import CpuChart from '#lib/CpuChart.svelte';

	let s = $state(null), error = $state(''), range = $state('live'), grouped = $state(true), asTree = $state(false), sort = $state('cpu');
	const tree = $derived(!grouped && asTree);
	async function load(signal) {
		try {
			const next = await api.monitor(range, grouped, sort, tree, signal);
			if (superseded(signal)) return; // another range was picked meanwhile
			s = next;
			error = '';
		} catch (e) {
			if (superseded(signal)) return;
			error = e.message;
		}
	}
	$effect(() => {
		range; grouped; sort; tree;
		return visiblePoll(load, range === 'live' ? 2000 : 60000);
	});
	const RANGES = [['live', 'Live'], ['1h', '1 h'], ['24h', '24 h'], ['7d', '7 d']];
	const total = (p) => (p ? Math.round(p.user + p.system + p.iowait) : 0);
	const rate = (b) => (b >= 2 ** 30 ? `${(b / 2 ** 30).toFixed(1)} GiB/s` : b >= 2 ** 20 ? `${Math.round(b / 2 ** 20)} MiB/s` : b >= 1024 ? `${Math.round(b / 1024)} KiB/s` : b > 0 ? `${Math.round(b)} B/s` : '0');
	const netRate = (b) => { const bits = b * 8; return bits >= 1e9 ? `${(bits / 1e9).toFixed(1)} Gb/s` : bits >= 1e6 ? `${Math.round(bits / 1e6)} Mb/s` : bits >= 1e3 ? `${Math.round(bits / 1e3)} kb/s` : bits > 0 ? `${Math.round(bits)} b/s` : '0'; };
	const since = $derived({ live: s?.cpu.points.length ? `${Math.round((s.cpu.points.length * 2) / 60) || 1} min ago` : '', '1h': '1 h ago', '24h': '24 h ago', '7d': '7 days ago' }[range]);
	const mem = $derived(s?.memory);
	// The tree: folded processes show everything under them added up. The
	// kernel's threads (under PID 2) start folded.
	let folded = $state({ 2: true });
	const rows = $derived.by(() => {
		const out = [];
		let under = Infinity; // skip what's deeper than the last folded one
		for (const p of s?.procs ?? []) {
			const depth = p.depth ?? 0;
			if (depth > under) continue;
			const shut = !!p.branch && !!folded[p.pid];
			under = shut ? depth : Infinity;
			out.push(shut ? { ...p, ...p.branch, gpu_pct: p.branch.gpu_pct, more: p.branch.count - 1 } : p);
		}
		return out;
	});
	const hasGPU = $derived(!!s?.gpus?.length);
	const maxCPU = $derived(Math.max(1, ...rows.map((p) => p.cpu_pct)));
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1; min-width: 240px">
			<p class="small"><a href="/">← Overview</a></p>
			<h1>System monitor</h1>
			{#if s}<p class="mono small muted" style="margin: 6px 0 0">{[s.cpu.model, s.cpu.cores ? `${s.cpu.cores} ${s.cpu.cores === 1 ? 'core' : 'cores'} / ${s.cpu.threads} threads` : `${s.cpu.threads} threads`, mem ? bytes(mem.total) : ''].filter(Boolean).join(' · ')}</p>{/if}
		</div>
		<span class="live small muted"><i></i>{range === 'live' ? 'Live · every 2 s' : 'History · minute averages'}</span>
		<div class="seg" role="group" aria-label="Time range">
			{#each RANGES as [k, l] (k)}<button aria-pressed={range === k} onclick={() => (range = k)}>{l}</button>{/each}
		</div>
	</header>

	{#if error}<div class="banner err" role="alert">Can't reach packratd: {error}</div>{/if}
	{#if s?.note}<div class="banner warn" role="status">{s.note}</div>{/if}

	{#if s}
		<div class="grid2">
			<section class="card cpu" aria-labelledby="cpu-h">
				<div class="row legend">
					<h2 id="cpu-h" class="h2">CPU</h2>
					<span class="bignum">{total(s.cpu.now)}%</span>
					<span class="sw"><i style="background: var(--c1)"></i>user {Math.round(s.cpu.now.user)}%</span>
					<span class="sw"><i style="background: var(--c2)"></i>system {Math.round(s.cpu.now.system)}%</span>
					<span class="sw"><i style="background: var(--wn)"></i>iowait {Math.round(s.cpu.now.iowait)}%</span>
					<span class="mono small muted" style="margin-left: auto">{[s.cpu.temp_c ? `${s.cpu.temp_c} °C` : '', s.cpu.mhz ? `${(s.cpu.mhz / 1000).toFixed(1)} GHz` : ''].filter(Boolean).join(' · ')}</span>
				</div>
				<CpuChart points={s.cpu.points} height={150} />
				<div class="row small muted" style="justify-content: space-between"><span>{since}</span><span>now</span></div>
				<div class="row small" style="gap: 6px 24px">
					<span><span class="muted">Load</span> <span class="mono">{s.cpu.load.map((l) => l.toFixed(2)).join(' · ')}</span> <span class="muted">of {s.cpu.threads} threads</span></span>
					<span><span class="muted">Processes</span> <span class="mono">{s.cpu.processes} · {s.cpu.running} running</span></span>
				</div>
			</section>

			<section class="card" aria-labelledby="thr-h">
				<h2 id="thr-h" class="h2">Per thread</h2>
				<div class="threads">
					{#each s.cpu.per_thread as v, i (i)}
						<span class="mono muted">T{i}</span><span class="meter"><i style="width: {v}%" class:hot={v > 60}></i></span><span class="mono num">{Math.round(v)}%</span>
					{/each}
				</div>
			</section>

			<section class="card" aria-labelledby="mem-h">
				<div class="row"><h2 id="mem-h" class="h2">Memory</h2><span class="small muted" style="margin-left: auto">{bytes(mem.total)}</span></div>
				<div class="stack" role="img" aria-label="Memory: apps {bytes(mem.apps)}, ZFS ARC {bytes(mem.arc)}, page cache {bytes(mem.cache)}, free {bytes(mem.free)}">
					<i style="flex: {mem.apps}; background: var(--c1)"></i><i style="flex: {mem.arc}; background: var(--c2)"></i><i style="flex: {mem.cache}; background: var(--pa)"></i><i style="flex: {mem.free}; background: var(--sb)"></i>
				</div>
				<dl class="mem">
					<i style="background: var(--c1)"></i><dt>Apps</dt><dd class="mono">{bytes(mem.apps)}</dd>
					<i style="background: var(--c2)"></i><dt>ZFS ARC <span class="small muted">(gives way when apps need it)</span></dt><dd class="mono">{bytes(mem.arc)}</dd>
					<i style="background: var(--pa)"></i><dt>Page cache</dt><dd class="mono">{bytes(mem.cache)}</dd>
					<i style="background: var(--sb); border: 1px solid var(--bd)"></i><dt>Free</dt><dd class="mono">{bytes(mem.free)}</dd>
				</dl>
				<div class="small muted">Swap {mem.swap_total ? `${bytes(mem.swap_used)} of ${bytes(mem.swap_total)}` : 'none'}{mem.arc_hit_pct ? ` · ARC hit rate ${Math.round(mem.arc_hit_pct)}%` : ''}</div>
			</section>

			<section class="card iocard" aria-labelledby="io-h">
				<h2 id="io-h" class="h2">Disks and network</h2>
				<div class="io">
					<span></span><span class="small muted num">read / down</span><span class="small muted num">write / up</span><span class="small muted num">busy</span>
					{#each s.io as d (d.kind + d.name)}
						<span class="nm"><span class="mono">{d.name}</span> <span class="small muted">{d.about}</span></span>
						<span class="mono num">{d.kind === 'net' ? netRate(d.read_bps) : rate(d.read_bps)}</span>
						<span class="mono num">{d.kind === 'net' ? netRate(d.write_bps) : rate(d.write_bps)}</span>
						<span class="mono num" class:warnc={d.busy_pct >= 50}>{Math.round(d.busy_pct)}%</span>
					{/each}
				</div>
			</section>

			{#each s.gpus ?? [] as g (g.pci)}
				<section class="card gpu" aria-label="GPU {g.name}">
					<div class="row legend">
						<h2 class="h2">GPU</h2>
						<span class="bignum">{Math.round(g.busy_pct)}%</span>
						<span class="small t2">{g.name}</span>
						<span class="mono small muted" style="margin-left: auto">{[g.temp_c ? `${g.temp_c} °C` : '', g.mem_total ? `memory ${bytes(g.mem_used ?? 0)} of ${bytes(g.mem_total)}` : g.mem_used ? `memory ${bytes(g.mem_used)}` : ''].filter(Boolean).join(' · ')}</span>
					</div>
					{#if g.engines.length}
						<div class="engines">
							{#each g.engines as e (e.name)}
								<div class="engine"><span class="muted">{e.name}</span><span class="meter"><i style="width: {e.busy_pct}%" class:hot={e.busy_pct > 60}></i></span><span class="mono num">{Math.round(e.busy_pct)}%</span></div>
							{/each}
						</div>
					{:else}
						<p class="small muted" style="margin: 0">No program has it open.</p>
					{/if}
				</section>
			{/each}
		</div>

		<section class="card" aria-labelledby="pr-h">
			<div class="row" style="gap: 10px">
				<h2 id="pr-h" class="h2">What's using it</h2>
				<label class="small t2 chk"><input type="checkbox" bind:checked={grouped} />Group by service, container and job</label>
				{#if !grouped}<label class="small t2 chk"><input type="checkbox" bind:checked={asTree} />As a tree</label>{/if}
				<div class="seg" role="group" aria-label="Sort by" style="margin-left: auto">
					<button aria-pressed={sort === 'cpu'} onclick={() => (sort = 'cpu')}>CPU</button><button aria-pressed={sort === 'mem'} onclick={() => (sort = 'mem')}>Memory</button>
				</div>
			</div>
			<div class="tablewrap">
				<table>
					<thead><tr><th>Name</th><th>What it is</th><th class="num">{grouped ? 'Processes' : 'PID'}</th><th style="width: 160px">CPU</th>{#if hasGPU}<th class="num">GPU</th>{/if}<th class="num">Memory</th><th class="num">Disk</th></tr></thead>
					<tbody>
						{#each rows as p, i (tree ? p.pid : i)}
							<tr>
								<td class="mono">
									{#if tree}
										<span class="twig" style="padding-left: {Math.min(p.depth ?? 0, 10) * 16}px">
											{#if p.branch}<button class="fold" aria-expanded={!folded[p.pid]} aria-label="Processes under {p.name} ({p.pid})" onclick={() => (folded[p.pid] = !folded[p.pid])}>{folded[p.pid] ? '▸' : '▾'}</button>{:else}<span class="fold"></span>{/if}
											{p.name}{#if p.more}<span class="small muted">+{p.more}</span>{/if}
										</span>
									{:else}{p.name}{/if}
								</td>
								<td>{#if p.href}<a href={p.href}>{p.what}</a>{:else}<span class="muted">{p.what || '—'}</span>{/if}</td>
								<td class="mono num t2">{grouped ? p.count : p.pid}</td>
								<td><span class="cpucell"><span class="meter"><i style="width: {(p.cpu_pct / maxCPU) * 100}%"></i></span><span class="mono num">{p.cpu_pct.toFixed(1)}%</span></span></td>
								{#if hasGPU}<td class="mono num">{p.gpu_pct ? `${p.gpu_pct.toFixed(1)}%` : '—'}</td>{/if}
								<td class="mono num">{p.mem ? bytes(p.mem) + (p.mem_is_arc ? ' ARC' : '') : '—'}</td>
								<td class="mono num t2">{p.read_bps + p.write_bps > 0 ? `${rate(p.read_bps)} r · ${rate(p.write_bps)} w` : '—'}</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
			<p class="small muted" style="margin: 8px 0 0">CPU is the share of all {s.cpu.threads} threads{hasGPU ? '; GPU is the busiest of its engines' : ''}. {tree ? 'A folded process shows the total of everything under it. ' : ''}Packrat shows processes but doesn't stop them: stop a container on the Docker page, a job on the Jobs page. The same from a terminal: <span class="mono">pkr top</span>.</p>
		</section>
	{/if}
</div>

<style>
	.live { display: inline-flex; align-items: center; gap: 6px; }
	.live i { width: 8px; height: 8px; border-radius: 50%; background: var(--ok); }
	.grid2 { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 16px; }
	.cpu { grid-column: 1 / -1; display: flex; flex-direction: column; gap: 10px; }
	@media (min-width: 1100px) { .cpu, .iocard { grid-column: span 2; } }
	.h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.card > .h2, .card > .row:first-child { margin-bottom: 10px; }
	.legend { align-items: baseline; gap: 8px 16px; }
	.bignum { font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	.sw { display: inline-flex; align-items: center; gap: 5px; font-size: 12px; color: var(--t2); }
	.sw i { width: 10px; height: 10px; border-radius: 2px; }
	.threads { display: grid; grid-template-columns: 28px minmax(0, 1fr) 40px 28px minmax(0, 1fr) 40px; gap: 6px 8px; align-items: center; font-size: 12px; }
	.meter { height: 8px; border-radius: 4px; background: var(--sb); display: flex; overflow: hidden; }
	.meter i { background: var(--c1); border-radius: 4px; }
	.meter i.hot { background: var(--c2); }
	.num { text-align: right; }
	.gpu { grid-column: 1 / -1; }
	.engines { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 8px 24px; font-size: 13px; }
	.engine { display: grid; grid-template-columns: 96px minmax(0, 1fr) 40px; gap: 8px; align-items: center; }
	.twig { display: inline-flex; vertical-align: middle; align-items: center; gap: 4px; white-space: nowrap; }
	.fold { width: 20px; height: 20px; flex: none; padding: 0; border: 0; background: none; color: var(--mu); font: inherit; line-height: 1; }
	button.fold { cursor: pointer; }
	.stack { height: 14px; border-radius: 7px; overflow: hidden; display: flex; gap: 2px; margin-bottom: 10px; }
	.mem { margin: 0 0 8px; display: grid; grid-template-columns: 12px max-content minmax(0, 1fr); gap: 6px 8px; font-size: 13px; align-items: center; }
	.mem i { width: 10px; height: 10px; border-radius: 2px; box-sizing: border-box; }
	.mem dd { margin: 0; text-align: right; }
	.io { display: grid; grid-template-columns: minmax(120px, 1fr) 96px 96px 54px; gap: 6px 8px; font-size: 13px; align-items: center; }
	.nm { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.warnc { color: var(--wn); font-weight: 600; }
	.chk { display: inline-flex; align-items: center; gap: 6px; margin-left: 8px; }
	.chk input { width: 16px; height: 16px; accent-color: var(--ac); }
	.cpucell { display: flex; align-items: center; gap: 8px; }
	.cpucell .meter { flex: 1; height: 6px; }
	.cpucell .num { width: 48px; }
	.t2 { color: var(--t2); }
	@media (max-width: 760px) {
		.threads { grid-template-columns: 28px minmax(0, 1fr) 40px; }
		.io { grid-template-columns: minmax(0, 1fr) 80px 80px 44px; font-size: 12px; }
		/* phones: name, what it is and CPU (PhoneMonitor.dc.html) */
		th:nth-child(3), td:nth-child(3), th:nth-child(n + 5), td:nth-child(n + 5) { display: none; }
		th:nth-child(4) { width: 110px; }
	}
</style>
