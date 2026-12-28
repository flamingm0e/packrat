<script>
	import { api } from '#lib/api.js';
	import { bytes, pct, healthClass, engineLabel, cap, notMounted, hasBtrfs } from '#lib/format.js';
	import DiskSquares from '#lib/DiskSquares.svelte';
	import Unlock from '#lib/Unlock.svelte';
	import PoolSpindown from '#lib/PoolSpindown.svelte';
	import { asleepNames } from '#lib/spindown.js';

	// Pools (design: canvas/desktop-rail/StoragePools.dc.html; owner,
	// 2026-12-17): each pool with its disks by bay, then disks used on their
	// own. Every disk is on Storage › Disks.
	let pools = $state([]), disks = $state([]), error = $state(''), enclosure = $state(null), creating = $state(null);
	let maint = $state(null), mode = $state('read-only'), runErr = $state(''), spin = $state(null);
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});


	async function load() {
		try {
			const [p, d] = await Promise.all([api.pools(), api.disks()]);
			({ pools } = p); ({ disks } = d); creating = p.creating ?? null;
			error = '';
		} catch (e) {
			error = e.message;
		}
		[maint, mode] = await Promise.all([api.maintenance().catch(() => null), api.authState().then((a) => a.mode).catch(() => 'read-only')]);
		spin = await api.spindown().catch(() => null);
		enclosure = (await api.enclosure().catch(() => null))?.enclosure ?? null;
	}
	$effect(() => {
		load();
		let t;
		const loop = () => { t = setTimeout(async () => { await load(); loop(); }, maint?.now.length || creating ? 5000 : 30000); };
		loop();
		return () => clearTimeout(t);
	});

	// The pool's main maintenance task (design: Pools.dc.html "Scrub now").
	const MAIN = { zfs: ['scrub', 'Scrub now', 'Scrubbing'], btrfs: ['scrub', 'Scrub now', 'Scrubbing'], mdadm: ['check', 'Check now', 'Checking'], snapraid: ['sync', 'Sync now', 'Syncing'] };
	const managedOf = (p) => maint?.pools.find((m) => m.pool_id === p.id && m.engine === p.engine);
	// an array holding Btrfs has the filesystem's scrub beside its check (Phase 15)
	const actionsOf = (p) => [action(p, MAIN[p.engine]), p.engine === 'mdadm' && hasBtrfs(p) && p.mountpoint ? action(p, MAIN.btrfs) : null].filter(Boolean);
	function action(p, main) {
		const m = managedOf(p);
		if (!m || !main) return null;
		const job = maint.now.find((j) => j.pool === m.id && j.task === main[0]);
		const label = !job ? main[1] : job.state === 'waiting' ? `Waiting for ${job.waiting_for?.split(':')[0] || 'disks'}` : `${main[2]}… ${job.progress >= 0 ? Math.round(job.progress) + '%' : ''}`;
		return { pool: m.id, task: main[0], label, job };
	}
	async function runNow(a) {
		runErr = '';
		try { await api.runJob({ pool: a.pool, task: a.task }); await load(); } catch (e) { runErr = e.message; }
	}

	// a running array whose files are out of reach (Phase 15)
	const unmounted = $derived(pools.filter(notMounted));
	const usable = $derived(pools.reduce((a, p) => a + (p.imported ? p.size_bytes : 0), 0));
	const used = $derived(pools.reduce((a, p) => a + (p.imported ? p.used_bytes : 0), 0));
	const watch = $derived(disks.filter((d) => ['watch', 'failing'].includes(d.smart?.health)));
	const okCount = $derived(disks.filter((d) => d.smart?.health === 'ok').length);
	const asleep = $derived(spin ? asleepNames(spin) : disks.filter((d) => d.smart?.standby).map((d) => d.name));
	const standby = $derived(asleep.length);
	// when a SnapRAID pool syncs every day
	const syncAt = (p) => managedOf(p)?.tasks?.find((t) => t.task === 'sync' && t.enabled && t.freq === 'daily')?.time ?? '';

	// where each disk sits: by-id path → its slot's name in the enclosure
	const bays = $derived(Object.fromEntries((enclosure?.groups ?? []).flatMap((g) => g.slots.filter((s) => s.disk).map((s) => [s.disk, s.label]))));
	// disks with a filesystem of their own, outside any pool
	const singles = $derived(disks.filter((d) => d.usage?.engine === 'filesystem'));
	// disks in no pool and not mounted: to format or mount (owner, 2026-12-22)
	const unassigned = $derived(disks.filter((d) => !d.usage && !d.system));
</script>

<div class="page">
	<header class="row">
		<div>
			<h1>Pools</h1>
			<p class="muted" style="margin: 6px 0 0">{pools.length} {pools.length === 1 ? 'pool' : 'pools'} · {disks.length} disks{singles.length ? ` · ${singles.length} used on their own` : ''}{unassigned.length ? ` · ${unassigned.length} unassigned` : ''}{standby ? ` · ${standby} spun down` : ''}</p>
		</div>
		<div class="row spacer" style="gap: 8px">
			<a class="btn linkbtn" href="/storage/maintenance">Maintenance</a>
			<a class="btn linkbtn" href="/storage/import">Import or adopt…</a>
			<a class="btn linkbtn primarylink" href="/storage/new">New pool…</a>
		</div>
	</header>
	<nav class="seg tabs" aria-label="Storage"><a class="segl" aria-current="page" href="/storage">Pools</a><a class="segl" href="/storage/disks">Disks</a><a class="segl" href="/storage/remotes">Remotes</a></nav>

	{#if error}<div class="banner err" role="alert">Can't reach packratd: {error}</div>{/if}
	{#if runErr}<div class="banner err" role="alert">{runErr}</div>{/if}
	{#if creating}<div class="banner info" role="status"><span><strong>Creating {creating.pool}</strong>{creating.progress_text ? ` · ${creating.progress_text}` : ''}. Its disks are in use until it's done. <a href={creating.job_id ? `/jobs?job=${creating.job_id}` : '/storage/new'}>Show progress</a></span></div>{/if}

	<section class="grid" aria-label="Capacity">
		<div class="card tile"><div class="k">Usable</div><div class="v">{bytes(usable)}</div><div class="s">{unmounted.length ? `${pools.filter((p) => p.imported && !notMounted(p)).length} mounted · ${unmounted.length} not mounted, not counted` : `across ${pools.filter((p) => p.imported).length} pools`}</div></div>
		<div class="card tile"><div class="k">Used</div><div class="v">{bytes(used)}</div><div class="s">{pct(used, usable)}%</div></div>
		<div class="card tile"><div class="k">Free</div><div class="v">{bytes(usable - used)}</div><div class="s">&nbsp;</div></div>
		<div class="card tile">
			<div class="k">Disk health</div>
			{#if okCount + watch.length === 0}
				<div class="v">No readings</div>
				<div class="s">{standby ? `${standby} asleep, not woken` : 'SMART not available on these disks'}</div>
			{:else}
				<div class="v" style="color: var(--{watch.length ? 'wn' : 'tx'})">{okCount} OK{watch.length ? ` · ${watch.length} watch` : ''}</div>
				<div class="s">{watch.length ? watch.map((d) => d.name).join(', ') : standby ? `${standby} asleep, not woken` : 'all readable disks OK'}</div>
			{/if}
		</div>
	</section>

	<section aria-labelledby="pools-h" style="display: flex; flex-direction: column; gap: 12px">
		<h2 id="pools-h">Pools</h2>
		{#each pools as p (p.id)}
			<article class="card pool">
				<div class="left">
					<div class="row" style="gap: 8px">
						<h3 class="mono" style="font-size: 17px; font-weight: 500">{p.name}</h3>
						<span class="tag">{engineLabel(p.engine)}</span>
						{#if p.imported}<span class="pill {healthClass(p.health)}">{cap(p.health)}</span>{#if notMounted(p)}<span class="pill warn">Not mounted</span>{/if}{:else}<a class="pill info" href="/storage/import">Not imported · Import…</a>{/if}
					</div>
					<div class="muted" style="font-size: 13px">{p.layout}{p.mountpoint ? ` · ${p.mountpoint}` : ''}</div>
					{#if notMounted(p)}
						<p class="unmounted">The array is running, but its filesystem isn't mounted: its files can't be seen until it is.</p>
					{:else}
					{#if p.filesystem && p.status}<p class="unmounted">{p.status}.</p>{/if}
					<div>
						<div class="row" style="justify-content: space-between; font-size: 13px; margin-bottom: 6px"><span>{bytes(p.used_bytes)} used</span><span class="muted">{bytes(p.size_bytes)}</span></div>
						<div class="bar"><i class:warn={pct(p.used_bytes, p.size_bytes) > 85} style="width: {pct(p.used_bytes, p.size_bytes)}%"></i></div>
					</div>
					{/if}
					<dl class="facts mono">{#each p.facts as f (f.label)}<dt>{f.label}</dt><dd>{f.value}</dd>{/each}</dl>
					{#if p.locked?.length}<Unlock pool={p} ondone={load} />{/if}
				</div>
				<div class="right">
					<DiskSquares pool={p} {disks} {bays} {asleep} labels />
					{#if notMounted(p)}<div class="row"><a class="btn linkbtn primarylink" href="/storage/import?pool={encodeURIComponent(p.id)}">{managedOf(p) ? 'Mount…' : 'Adopt and mount…'}</a></div>{/if}
					{#if actionsOf(p).length}
						<div class="row" style="gap: 8px">
							{#each actionsOf(p) as a (a.task)}<button class="btn" disabled={!!a.job || mode === 'read-only'} title={mode === 'read-only' ? 'Read-only mode: switch to managing to run maintenance' : ''} onclick={() => runNow(a)}>{a.label}</button>{/each}
							<a class="small" href="/storage/maintenance">Schedule</a>
						</div>
					{/if}
					{#if p.engine === 'zfs' && p.imported}<a class="small" href="/storage/datasets/{encodeURIComponent(p.name)}">Manage datasets</a>{/if}
					{#if hasBtrfs(p) && p.imported && p.mountpoint}<a class="small" href="/storage/subvolumes/{encodeURIComponent(p.name)}">Subvolumes and snapshots</a>{/if}
					{#if managedOf(p) && p.imported && ['zfs', 'mdadm', 'snapraid', 'btrfs'].includes(p.engine)}<a class="small" href="/storage/add?pool={encodeURIComponent(managedOf(p).id)}">Add a disk…</a>{/if}
					{#if p.datasets?.length}
						<details>
							<summary class="small">{p.datasets.length} datasets and volumes</summary>
							<div class="tablewrap">
								<table>
									<thead><tr><th>Name</th><th>Type</th><th class="num">Used</th><th class="num">Available</th><th>Mountpoint</th></tr></thead>
									<tbody>
										{#each p.datasets as d (d.name)}
											<tr><td class="mono">{d.name}</td><td>{d.type}</td><td class="num mono">{bytes(d.used_bytes)}</td><td class="num mono">{bytes(d.avail_bytes)}</td><td class="mono muted">{d.mountpoint ?? (d.type === 'volume' ? `${bytes(d.volsize_bytes)} volume` : '–')}</td></tr>
										{/each}
									</tbody>
								</table>
							</div>
						</details>
					{/if}
					{#if managedOf(p) && p.imported}<a class="small destroy" href="/storage/destroy?pool={encodeURIComponent(p.id)}">Destroy…</a>{/if}
				</div>
				{#each (spin?.pools ?? []).filter((x) => x.id === p.id) as sp (sp.id)}
					<PoolSpindown p={sp} times={spin.times} other={spin.other} syncAt={syncAt(p)} readOnly={mode === 'read-only'} onchange={load} />
				{/each}
			</article>
		{/each}
	</section>

	{#if singles.length || unassigned.length}
		<section aria-labelledby="single-h" style="display: flex; flex-direction: column; gap: 12px">
			<h2 id="single-h">Single disks</h2>
			<div class="singles">
				{#each singles as d (d.name)}
					<a class="card single" href="/storage/disks/{d.name}">
						<span class="main"><span><span class="mono" style="font-weight: 500">{d.name}</span>{#if bays[d.by_id]} · {bays[d.by_id]}{/if}</span><span class="small muted">{d.usage.role}{d.usage.pool ? ` · ${d.usage.pool}` : ''}</span></span>
						<span class="small" style="color: var(--wn); font-weight: 600">No redundancy</span>
						<span class="mono">{bytes(d.size_bytes)}</span>
					</a>
				{/each}
				{#each unassigned as d (d.name)}
					<div class="card single">
						<span class="main"><span><span class="mono" style="font-weight: 500">{d.name}</span>{#if bays[d.by_id]} · {bays[d.by_id]}{/if}</span><span class="small muted">Unassigned · <span class="mono">{bytes(d.size_bytes)}</span></span></span>
						<a class="btn linkbtn" href="/storage/disks/{d.name}" aria-label="Format or mount {d.name}">Format or mount…</a>
					</div>
				{/each}
			</div>
		</section>
	{/if}
	<p class="small muted" style="margin: 0">Every disk, its health and where it sits: <a href="/storage/disks">Disks</a>.</p>
</div>

<style>
	.destroy { color: var(--er); align-self: flex-end; }
	.singles { display: grid; grid-template-columns: repeat(auto-fill, minmax(300px, 1fr)); gap: 12px; }
	.single { display: flex; align-items: center; gap: 12px; padding: 12px 16px; color: var(--tx); text-decoration: none; }
	a.single:hover { border-color: var(--ac); text-decoration: none; }
	.single .main { display: flex; flex-direction: column; gap: 2px; margin-right: auto; min-width: 0; }
	.linkbtn { display: inline-flex; align-items: center; color: var(--tx); text-decoration: none; }
	.linkbtn.primarylink { background: var(--ac); border-color: var(--ac); color: var(--on); font-weight: 600; }
	.unmounted { margin: 0; padding: 10px 12px; border-radius: 8px; background: var(--ws); color: var(--wn); font-size: 13px; line-height: 1.45; }
	.pool { display: flex; flex-wrap: wrap; gap: 16px 32px; align-items: flex-start; }
	.left { flex: 2 1 300px; min-width: 0; display: flex; flex-direction: column; gap: 10px; }
	.right { flex: 3 1 360px; min-width: 0; display: flex; flex-direction: column; gap: 12px; }
	summary { cursor: pointer; color: var(--ac); padding: 4px 0; }
</style>