<script>
	import { visiblePoll, superseded } from '#lib/poll.js';
	import { api } from '#lib/api.js';
	import { bytes, pct, uptime, healthClass, smartState, engineLabel, cap, mbps } from '#lib/format.js';
	import DiskSquares from '#lib/DiskSquares.svelte';
	import NetTile from '#lib/NetTile.svelte';
	import CpuChart from '#lib/CpuChart.svelte';
	import MemChart from '#lib/MemChart.svelte';
	import Apps from '#lib/Apps.svelte';
	import { getContext } from 'svelte';

	let status = $state(null), pools = $state([]), disks = $state([]), net = $state(null), error = $state(''), loading = $state(true), kernel = $state(null);

	async function loadNet(signal) {
		try { net = await api.throughput(signal); } catch { /* keep the last chart */ }
	}
	$effect(() => { return visiblePoll(loadNet, 10000); });

	const updateAlerts = getContext('overviewAlerts');
	async function load(signal) {
		try {
			[status, { pools }, { disks }, kernel] = await Promise.all([api.status(signal), api.pools(signal), api.disks(signal), api.kernel(signal).catch(() => null)]);
			updateAlerts(pools, disks);
			error = '';
		} catch (e) {
			error = e.message;
		} finally {
			loading = false;
		}
	}
	$effect(() => { return visiblePoll(load, 30000); });

	// The CPU, Memory and Network tiles each open a panel in place, one at
	// a time (issue #74, design OverviewCPU.dc.html; owner request 2026-12-05,
	// OverviewMemory.dc.html and OverviewNetwork.dc.html).
	let mon = $state(null), panel = $state(null), clients = $state(null);
	const cpuOpen = $derived(panel === 'cpu');
	const toggle = (p) => (panel = panel === p ? null : p);
	async function loadMon(signal) {
		try { mon = await api.monitor('live', true, panel === 'mem' ? 'mem' : 'cpu', false, signal); } catch { /* the tiles fall back to the status */ }
	}
	$effect(() => { panel; return visiblePoll(loadMon, panel ? 2000 : 10000); });
	async function loadClients(signal) {
		try { clients = (await api.netClients(signal)).clients; } catch { if (!superseded(signal)) clients = clients ?? []; }
	}
	$effect(() => { if (panel !== 'net') return; return visiblePoll(loadClients, 5000); });
	const cpuNow = $derived(mon?.cpu.now);
	const mem = $derived(mon?.memory?.total ? mon.memory : null);
	const memPct = (v) => (mem ? Math.max(0, Math.min(100, (v / mem.total) * 100)) : 0);
	const ports = $derived((mon?.io ?? []).filter((x) => x.kind === 'net'));
	const netPeak = $derived((net?.samples ?? []).reduce((a, s) => Math.max(a, s.rx_bps, s.tx_bps), 0));
	const netChart = $derived.by(() => {
		const s = net?.samples ?? [], n = s.length;
		if (n < 2) return null;
		const max = Math.max(1, netPeak) * 1.1, x = (i) => ((i / (n - 1)) * 600).toFixed(1), y = (v) => (110 - (v / max) * 110).toFixed(1);
		const line = (k) => s.map((p, i) => `${i ? 'L' : 'M'}${x(i)} ${y(p[k])}`).join(' ');
		return { down: line('rx_bps'), up: line('tx_bps'), area: `${line('rx_bps')} L600 110 L0 110 Z`, minutes: Math.round(((n - 1) * (net.interval_seconds ?? 10)) / 60) };
	});
	const netLast = $derived(net?.samples?.at(-1));

	const hottest = $derived(disks.filter((d) => d.smart?.temperature_c).sort((a, b) => b.smart.temperature_c - a.smart.temperature_c)[0]);
	const memUsed = $derived(status ? status.mem_total_bytes - status.mem_available_bytes : 0);
	// Things worth a banner: unhealthy pools and disks to watch.
	const problems = $derived([
		// The kernel/ZFS guard (pkr kernel): the boot kernel must load ZFS.
		...(kernel && ['at-risk', 'protected', 'waiting', 'unverified'].includes(kernel.state) ? [{ cls: kernel.state === 'at-risk' ? 'err' : 'warn', text: kernel.message, href: '' }] : []),
		...pools.filter((p) => p.imported && p.health !== 'healthy').map((p) => ({ cls: p.health === 'failed' ? 'err' : 'warn', text: `Pool ${p.name} is ${p.health}.`, href: '/storage' })),
		...disks.filter((d) => ['watch', 'failing'].includes(d.smart?.health)).map((d) => ({
			cls: d.smart.health === 'failing' ? 'err' : 'warn',
			text: `Disk ${d.name}${d.usage ? ` (${d.usage.pool}, ${d.usage.role})` : ''}: ${d.smart.notes?.[0] ?? d.smart.health}.`,
			href: `/storage/disks/${d.name}`
		}))
	]);
</script>

<div class="page">
	<header>
		<h1>Overview</h1>
		{#if status}
			<div class="row mono small muted" style="margin-top: 6px; justify-content: space-between">
				<span>{status.hostname} · {status.platform.pretty_name} · up {uptime(status.uptime_seconds)} · kernel {status.kernel}</span>
				<span title="Packrat version (commit {status.commit})">Packrat {status.version}</span>
			</div>
		{/if}
	</header>

	{#if error}<div class="banner err" role="alert">Can't reach packratd: {error}</div>{/if}

	<Apps />

	<h2 class="nas">This NAS</h2>

	{#each problems as p (p.text)}
		<div class="banner {p.cls}" role="status">
			<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true" style="flex: none"><path d="M12 9v4M12 17h.01M10.3 3.9L1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z" /></svg>
			<span style="flex: 1">{p.text}</span>
			{#if p.href}<a href={p.href} style="color: inherit; font-weight: 600">Details</a>{/if}
		</div>
	{/each}

	{#if status}
		<section class="grid" aria-label="System">
			<button class="card tile cputile" class:open={cpuOpen} aria-expanded={cpuOpen} aria-controls="cpu-panel" onclick={() => toggle('cpu')}>
				<span class="k row" style="width: 100%">CPU<span style="margin-left: auto">{cpuOpen ? '▴' : '▾'}</span></span>
				{#if cpuNow}
					<span class="v">{Math.round(cpuNow.user + cpuNow.system + cpuNow.iowait)}%</span>
					<span class="cpubar"><i style="width: {cpuNow.user}%; background: var(--c1)"></i><i style="width: {cpuNow.system}%; background: var(--c2)"></i><i style="width: {cpuNow.iowait}%; background: var(--wn)"></i></span>
				{:else}
					<span class="v">{status.load[0].toFixed(2)}</span>
					<span class="cpubar"><i style="width: {Math.min(100, (status.load[0] / status.cpus) * 100)}%; background: var(--c1)"></i></span>
				{/if}
				<span class="s mono" style="margin-top: 8px">load {status.load[0].toFixed(2)} · {status.cpus} threads{mon?.cpu.temp_c ? ` · ${Math.round(mon.cpu.temp_c)} °C` : ''}</span>
			</button>
			<button class="card tile cputile" class:open={panel === 'mem'} aria-expanded={panel === 'mem'} aria-controls="mem-panel" onclick={() => toggle('mem')}>
				<span class="k row" style="width: 100%">Memory<span style="margin-left: auto">{panel === 'mem' ? '▴' : '▾'}</span></span>
				{#if mem}
					<span class="v">{bytes(mem.apps)} <span class="unit">in use</span></span>
					<span class="cpubar"><i style="width: {memPct(mem.apps)}%; background: var(--c1)"></i><i style="width: {memPct(mem.arc)}%; background: var(--c2)"></i><i style="width: {memPct(mem.cache)}%; background: var(--pa)"></i></span>
					<span class="s mono" style="margin-top: 8px">of {bytes(mem.total)}{mem.arc ? ` · ARC ${bytes(mem.arc)}` : ''} · free {bytes(mem.free)}</span>
				{:else}
					<span class="v">{bytes(memUsed)} / {bytes(status.mem_total_bytes)}</span>
					<span class="cpubar"><i style="width: {pct(memUsed, status.mem_total_bytes)}%; background: var(--c1)"></i></span>
					<span class="s mono" style="margin-top: 8px">{status.zfs_arc_bytes ? `ZFS ARC ${bytes(status.zfs_arc_bytes)}` : 'no ZFS ARC'}</span>
				{/if}
			</button>
			<NetTile data={net} open={panel === 'net'} ontoggle={() => toggle('net')} />
			<div class="card tile">
				<div class="k">Hottest disk</div>
				<div class="v">{hottest ? `${hottest.smart.temperature_c} °C` : '–'}</div>
				<div class="bar thin"><i class:warn={hottest?.smart.temperature_c >= 45} style="width: {hottest ? Math.min(100, (hottest.smart.temperature_c / 60) * 100) : 0}%"></i></div>
				<div class="s mono" style="margin-top: 8px">{hottest ? `${hottest.name} · ${hottest.model}` : 'no temperature readings'}</div>
			</div>
		</section>
		{#if panel === 'mem' && mem}
			<section id="mem-panel" class="card cpupanel" aria-label="Memory details">
				<div class="cp-chart">
					<div class="row small t2" style="gap: 6px 14px">
						<span class="sw"><i style="background: var(--c1)"></i>apps {bytes(mem.apps)}</span>
						<span class="sw"><i style="background: var(--c2)"></i>ZFS ARC {bytes(mem.arc)}</span>
						<span class="sw"><i style="background: var(--pa)"></i>page cache {bytes(mem.cache)}</span>
						<span class="sw"><i style="background: var(--sb); border: 1px solid var(--bd)"></i>free {bytes(mem.free)}</span>
						<span class="muted" style="margin-left: auto">last {Math.max(1, Math.round(((mem.points?.length ?? 0) * 10) / 60))} min</span>
					</div>
					<MemChart points={mem.points ?? []} total={mem.total} />
					{#if mem.arc}<p class="small t2" style="margin: 0; line-height: 1.45">The ZFS ARC is a read cache: ZFS gives it back when apps need the memory, so a big ARC isn't a full NAS.</p>{/if}
				</div>
				<div class="facts">
					<div><span class="muted small">Available to apps</span><span><b>{bytes(mem.total - mem.apps)}</b> <span class="muted small">free + caches they can take back</span></span></div>
					{#if mem.arc}<div><span class="muted small">ZFS ARC hit rate</span><span><b>{mem.arc_hit_pct ? `${Math.round(mem.arc_hit_pct)}%` : '–'}</b> <span class="muted small">reads served from memory</span></span></div>{/if}
					<div><span class="muted small">Swap</span><span><b>{mem.swap_total ? bytes(mem.swap_used) : 'none'}</b> {#if mem.swap_total}<span class="muted small">of {bytes(mem.swap_total)} used</span>{/if}</span></div>
					<div><span class="muted small">Installed</span><span><b>{bytes(mem.total)}</b></span></div>
				</div>
				<div class="cp-top">
					<span class="muted small" style="margin-bottom: 4px">Using the most memory</span>
					{#each mon.procs.slice(0, 5) as p, i (i)}
						<div class="toprow wide small"><span class="nm"><span class="mono">{p.mem_is_arc ? 'ZFS ARC' : p.name}</span> <span class="muted">{p.what}</span></span><span class="mono">{bytes(p.mem)}</span></div>
					{/each}
					<a class="small" href="/monitor" style="margin-top: 8px; font-weight: 600">Open the system monitor →</a>
				</div>
			</section>
		{/if}
		{#if panel === 'net'}
			<section id="net-panel" class="card cpupanel" aria-label="Network details">
				<div class="cp-chart">
					<div class="row small t2" style="gap: 6px 14px">
						<span class="sw"><i class="ln" style="background: var(--c1)"></i>download {netLast ? `${mbps(netLast.rx_bps)} Mb/s` : '–'}</span>
						<span class="sw"><i class="ln" style="background: var(--c2)"></i>upload {netLast ? `${mbps(netLast.tx_bps)} Mb/s` : '–'}</span>
						<span class="muted" style="margin-left: auto">last {netChart?.minutes ?? 0} min · peak {mbps(netPeak)} Mb/s</span>
					</div>
					<div class="netchart" role="img" aria-label={netLast ? `Network on ${net.interface} over the last ${netChart?.minutes ?? 0} minutes: download now ${mbps(netLast.rx_bps)} Mb/s, upload ${mbps(netLast.tx_bps)} Mb/s, peak ${mbps(netPeak)} Mb/s` : 'Network over time: collecting samples'}>
						{#if netChart}
							<svg viewBox="0 0 600 110" preserveAspectRatio="none" aria-hidden="true">
								<path d={netChart.area} style="fill: var(--c1); fill-opacity: 0.15" />
								<path d={netChart.down} vector-effect="non-scaling-stroke" style="fill: none; stroke: var(--c1); stroke-width: 2" />
								<path d={netChart.up} vector-effect="non-scaling-stroke" style="fill: none; stroke: var(--c2); stroke-width: 2" />
							</svg>
						{:else}<span class="small muted" style="position: absolute; inset: 0; display: flex; align-items: center">Collecting samples…</span>{/if}
					</div>
					<p class="small t2" style="margin: 0; line-height: 1.45">The chart is {net?.interface ?? 'the default-route port'}{net?.link_speed_mbps && netLast ? `, at ${Math.round(Math.max(netLast.rx_bps, netLast.tx_bps) / (net.link_speed_mbps * 1e4))}% of its link` : ''}; the ports on the right show each one now.</p>
				</div>
				<div class="cp-ports">
					<span class="muted small" style="margin-bottom: 4px">Ports</span>
					{#each ports as p (p.name)}
						<div class="port small">
							<span class="row" style="gap: 8px; align-items: baseline; flex-wrap: nowrap"><span class="mono" style="font-weight: 500">{p.name}</span><span class="muted">{[p.about, p.name === net?.interface ? 'default route' : ''].filter(Boolean).join(' · ')}</span><span class="mono" style="margin-left: auto; white-space: nowrap">↓{mbps(p.read_bps * 8)} ↑{mbps(p.write_bps * 8)} Mb/s</span></span>
							<span class="pbar"><i style="width: {Math.max(1, p.busy_pct)}%"></i></span>
						</div>
					{/each}
					{#if !ports.length}<span class="small muted">Collecting samples…</span>{/if}
				</div>
				<div class="cp-top">
					<span class="muted small" style="margin-bottom: 4px">Connected now</span>
					{#each clients ?? [] as c (c.proto + c.address)}
						<div class="toprow client small"><span class="nm"><span class="mono">{c.name || c.address}</span> <span class="muted">{[c.name ? c.address : '', c.users?.join(', '), c.shares?.join(', ')].filter(Boolean).join(' · ')}</span></span><span class="tag">{c.proto.toUpperCase()}</span></div>
					{/each}
					{#if clients && !clients.length}<span class="small muted">No SMB, NFS or SSH clients are connected.</span>{/if}
					{#if !clients}<span class="small muted">Looking…</span>{/if}
					<a class="small" href="/network" style="margin-top: 8px; font-weight: 600">Network settings →</a>
				</div>
			</section>
		{/if}
		{#if cpuOpen && mon}
			<section id="cpu-panel" class="card cpupanel" aria-label="CPU details">
				<div class="cp-chart">
					<div class="row small t2" style="gap: 6px 14px">
						<span class="sw"><i style="background: var(--c1)"></i>user {Math.round(cpuNow.user)}%</span>
						<span class="sw"><i style="background: var(--c2)"></i>system {Math.round(cpuNow.system)}%</span>
						<span class="sw"><i style="background: var(--wn)"></i>iowait {Math.round(cpuNow.iowait)}%</span>
						<span class="muted" style="margin-left: auto">last {Math.max(1, Math.round((mon.cpu.points.length * 2) / 60))} min</span>
					</div>
					<CpuChart points={mon.cpu.points} height={110} />
					{#if mon.note}<p class="small" style="margin: 0; color: var(--wn)">{mon.note}</p>{/if}
				</div>
				<div class="cp-threads" aria-label="Per thread">
					{#each mon.cpu.per_thread as v, i (i)}<span class="col" title="T{i} {Math.round(v)}%"><span class="vbar"><i style="height: {v}%" class:hot={v > 60}></i></span><span class="mono">{Math.round(v)}</span></span>{/each}
				</div>
				<div class="cp-top">
					{#each mon.procs.slice(0, 5) as p, i (i)}
						<div class="toprow small"><span class="nm"><span class="mono">{p.name}</span> <span class="muted">{p.what}</span></span><span class="mono">{p.cpu_pct.toFixed(1)}%</span></div>
					{/each}
					<a class="small" href="/monitor" style="margin-top: 8px; font-weight: 600">Open the system monitor →</a>
				</div>
			</section>
		{/if}
	{/if}

	<section aria-labelledby="pools-h" style="display: flex; flex-direction: column; gap: 12px">
		<div class="row">
			<h2 id="pools-h">Storage pools</h2>
			<span class="muted">{pools.length} pools · {new Set(pools.map((p) => p.engine)).size} engines · {pools.reduce((a, p) => a + p.members.filter((m) => m.disk).length, 0)} disks</span>
			<a class="spacer small" href="/storage">All pools and disks</a>
		</div>
		{#if loading}<div class="muted">Loading…</div>{/if}
		<div class="grid one" style="grid-template-columns: repeat(auto-fit, minmax(280px, 1fr))">
			{#each pools as p (p.id)}
				<article class="card" style="display: flex; flex-direction: column; gap: 12px">
					<div class="row" style="gap: 10px">
						<h3 class="mono" style="font-weight: 500">{p.name}</h3>
						<span class="tag">{engineLabel(p.engine)}</span>
						{#if p.imported}<span class="pill {healthClass(p.health)} spacer">{cap(p.health)}</span>{:else}<a class="pill info spacer" href="/storage/import">Not imported · Import…</a>{/if}
					</div>
					<div class="muted" style="font-size: 13px">{p.layout}{p.mountpoint ? ` · ${p.mountpoint}` : ''}</div>
					<div>
						<div class="row" style="justify-content: space-between; font-size: 13px; margin-bottom: 6px"><span>{bytes(p.used_bytes)} used</span><span class="muted">{bytes(p.size_bytes)}</span></div>
						<div class="bar"><i class:warn={pct(p.used_bytes, p.size_bytes) > 85} style="width: {pct(p.used_bytes, p.size_bytes)}%"></i></div>
					</div>
					<DiskSquares pool={p} {disks} />
					<dl class="facts mono">
						{#each p.facts.slice(0, 3) as f (f.label)}<dt>{f.label}</dt><dd>{f.value}</dd>{/each}
					</dl>
				</article>
			{/each}
		</div>
	</section>
</div>

<style>
	.nas { margin: 8px 0 0; padding-top: 20px; border-top: 1px solid var(--bd); font-size: 20px; font-weight: 700; }
	.cputile { display: flex; flex-direction: column; align-items: flex-start; text-align: left; color: var(--tx); font: inherit; cursor: pointer; margin: 1px; }
	.cputile.open { border: 2px solid var(--ac); margin: 0; }
	.cpubar { display: flex; height: 6px; width: 100%; border-radius: 3px; background: var(--sb); overflow: hidden; margin-top: 6px; }
	.cpupanel { display: flex; flex-wrap: wrap; gap: 24px; }
	.cp-chart { flex: 2 1 320px; min-width: 0; display: flex; flex-direction: column; gap: 8px; }
	.cp-threads { flex: 1 1 200px; min-width: 0; display: grid; grid-template-columns: repeat(6, minmax(0, 1fr)); gap: 6px; align-content: end; }
	.cp-threads .col { display: flex; flex-direction: column; align-items: center; gap: 4px; font-size: 10px; color: var(--mu); }
	.vbar { width: 100%; height: 44px; border-radius: 4px; background: var(--sb); display: flex; align-items: flex-end; overflow: hidden; }
	.vbar i { width: 100%; background: var(--c1); border-radius: 4px; }
	.vbar i.hot { background: var(--c2); }
	.cp-top { flex: 2 1 260px; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
	.toprow { display: grid; grid-template-columns: minmax(0, 1fr) 54px; gap: 8px; padding: 5px 0; border-bottom: 1px solid var(--bd); }
	.toprow > :last-child { text-align: right; }
	.nm { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.sw { display: inline-flex; align-items: center; gap: 5px; }
	.sw i { width: 10px; height: 10px; border-radius: 2px; }
	.t2 { color: var(--t2); }
	.unit { font-size: 13px; font-weight: 500; color: var(--mu); }
	.sw i.ln { height: 3px; }
	.facts { flex: 1 1 200px; min-width: 0; display: flex; flex-direction: column; gap: 10px; font-size: 13px; }
	.facts > div { display: flex; flex-direction: column; gap: 2px; padding-bottom: 8px; border-bottom: 1px solid var(--bd); }
	.toprow.wide { grid-template-columns: minmax(0, 1fr) 72px; }
	.toprow.client { grid-template-columns: minmax(0, 1fr) auto; }
	.netchart { position: relative; height: 110px; border-bottom: 1px solid var(--bd); }
	.netchart svg { position: absolute; inset: 0; width: 100%; height: 100%; }
	.cp-ports { flex: 1 1 220px; min-width: 0; display: flex; flex-direction: column; gap: 2px; }
	.port { display: flex; flex-direction: column; gap: 4px; padding: 6px 0; border-bottom: 1px solid var(--bd); }
	.pbar { height: 4px; border-radius: 2px; background: var(--sb); display: flex; }
	.pbar i { height: 4px; border-radius: 2px; background: var(--c1); }
</style>
