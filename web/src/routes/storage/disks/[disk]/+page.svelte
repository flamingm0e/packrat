<script>
	import { page } from '$app/state';
	import { api } from '#lib/api.js';
	import { bytes, smartState, years } from '#lib/format.js';
	import SingleDisk from '#lib/SingleDisk.svelte';

	let d = $state(null), error = $state(''), view = $state('key');

	async function load(name) {
		try {
			d = await api.disk(name);
			error = '';
		} catch (e) {
			error = e.message;
		}
	}
	$effect(() => { load(page.params.disk); });

	const s = $derived(d?.smart);
	const st = $derived(smartState(s));
	const attr = (id) => s?.attributes?.find((a) => a.id === id);
	const attrs = $derived((s?.attributes ?? []).filter((a) => view === 'all' || a.key));
	const lastLong = $derived(s?.self_tests?.find((t) => /extended|long/i.test(t.type)));
	const statusPill = { ok: 'ok', watch: 'warn', failing: 'err', note: 'idle' };
	// Replace and the bay LED (design: DiskReplace.dc.html).
	const inPool = $derived(d?.usage && !['system', 'filesystem', 'docker'].includes(d.usage.engine) && d.usage.role !== 'being set up');
	let led = $state(''), ledErr = $state(''), ledOn = $state(false);
	async function locate(on) {
		ledErr = '';
		try {
			led = (await api.locateDisk(d.name, on)).message;
			ledOn = on;
		} catch (e) {
			ledErr = e.message;
		}
	}
</script>

<div class="page">
	{#if error}
		<a href="/storage" class="small">← Storage</a>
		<div class="banner err" role="alert">{error}</div>
	{:else if d}
		<header class="row" style="align-items: flex-end">
			<div style="min-width: 0">
				<a href="/storage" class="small">← Storage{d.usage && d.usage.engine !== 'system' ? ` › ${d.usage.pool}` : ''}</a>
				<div class="row" style="gap: 10px; margin-top: 8px">
					<h1 class="mono" style="font-weight: 500">{d.name}</h1>
					<span class="pill {st.cls}">{st.label}</span>
					{#if s?.passed != null}<span class="pill idle">SMART overall: {s.passed ? 'PASSED' : 'FAILED'}</span>{/if}
				</div>
				<div class="mono small muted" style="margin-top: 6px">{[d.model, bytes(d.size_bytes), d.serial ? `S/N ${d.serial}` : '', d.transport].filter(Boolean).join(' · ')}</div>
			</div>
			<div class="row" style="margin-left: auto; gap: 8px">
				<button class="btn" onclick={() => locate(!ledOn)}>{ledOn ? 'Stop blinking' : 'Blink bay LED'}</button>
				{#if inPool}<a class="btn linkbtn" href="/storage/replace?pool={encodeURIComponent(d.usage.pool)}&disk={encodeURIComponent(d.name)}">Replace…</a>{/if}
				{#if inPool && d.usage.engine === 'btrfs'}<a class="btn linkbtn" href="/storage/remove?pool={encodeURIComponent(d.usage.pool)}&disk={encodeURIComponent(d.name)}">Remove from {d.usage.pool}…</a>{/if}
			</div>
		</header>
		{#if led}<div class="banner info" role="status">{led}</div>{/if}
		{#if ledErr}<div class="banner warn" role="alert">{ledErr}</div>{/if}

		<SingleDisk disk={d} onchange={() => load(d.name)} />

		{#if s?.standby}
			<div class="banner info" role="status">This disk is spun down. Packrat doesn't wake disks just to read SMART; the readings appear next time the disk is awake.</div>
		{/if}
		{#each (s?.notes ?? []).filter(() => !s.standby && s.available) as n (n)}
			<div class="banner warn" role="status">{n}</div>
		{/each}
		{#if s?.error}<div class="banner err" role="alert">Couldn't read SMART: {s.error}</div>{/if}

		{#if s?.available}
			<section class="grid" aria-label="Health">
				<div class="card tile"><div class="k">Temperature</div><div class="v" style="color: var(--{s.temperature_c >= 45 ? 'wn' : 'tx'})">{s.temperature_c ? `${s.temperature_c} °C` : '–'}</div><div class="s">now</div></div>
				<div class="card tile"><div class="k">Power-on time</div><div class="v">{years(s.power_on_hours)}</div><div class="s">{s.power_on_hours ?? '–'} hours</div></div>
				{#if s.percentage_used != null}
					<div class="card tile"><div class="k">Wear</div><div class="v">{s.percentage_used}%</div><div class="s">NVMe percentage used</div></div>
				{:else}
					<div class="card tile"><div class="k">Pending sectors</div><div class="v" style="color: var(--{attr(197)?.raw_value ? 'wn' : 'tx'})">{attr(197)?.raw ?? '–'}</div><div class="s">waiting to be remapped</div></div>
					<div class="card tile"><div class="k">Reallocated</div><div class="v" style="color: var(--{attr(5)?.raw_value ? 'wn' : 'ok'})">{attr(5)?.raw ?? '–'}</div><div class="s">remapped sectors</div></div>
				{/if}
				<div class="card tile"><div class="k">Last long test</div><div class="v" style="color: var(--{lastLong ? (lastLong.passed ? 'ok' : 'er') : 'tx'})">{lastLong ? (lastLong.passed ? 'Passed' : 'Failed') : '–'}</div><div class="s">{lastLong ? `at ${lastLong.lifetime_hours} h` : 'none in the log'}</div></div>
			</section>
		{/if}

		<div class="row" style="align-items: flex-start; gap: 16px">
			{#if s?.attributes?.length}
				<section aria-labelledby="attr-h" class="card" style="flex: 3 1 520px; min-width: 0">
					<div class="row" style="margin-bottom: 8px">
						<h2 id="attr-h">SMART attributes</h2>
						<div class="seg spacer" role="group" aria-label="Show attributes">
							<button aria-pressed={view === 'key'} onclick={() => (view = 'key')}>Key</button>
							<button aria-pressed={view === 'all'} onclick={() => (view = 'all')}>All {s.attributes.length}</button>
						</div>
					</div>
					<div class="only-phone">
						{#each attrs as a (a.id)}
							<div class="attr" class:hl={a.status === 'watch' || a.status === 'failing'}>
								<span style="display: flex; flex-direction: column; flex: 1; min-width: 0">
									<span style="font-size: 13px">{a.name}</span>
									<span class="mono small muted">ID {a.id} · value {a.value} / thresh {a.thresh}</span>
								</span>
								<span class="mono" style="font-weight: 600; font-size: 13px">{a.raw}</span>
								<span class="pill {statusPill[a.status]}">{a.status === 'note' ? 'Check cable' : a.status === 'watch' ? 'Watch' : a.status === 'failing' ? 'Failing' : 'OK'}</span>
							</div>
						{/each}
					</div>
					<div class="tablewrap only-desk">
						<table>
							<thead><tr><th>ID</th><th>Attribute</th><th class="num">Value</th><th class="num">Worst</th><th class="num">Thresh</th><th class="num">Raw</th><th>Status</th></tr></thead>
							<tbody>
								{#each attrs as a (a.id)}
									<tr class:hl={a.status === 'watch' || a.status === 'failing'}>
										<td class="mono muted">{a.id}</td><td>{a.name}</td>
										<td class="num mono">{a.value}</td><td class="num mono">{a.worst}</td><td class="num mono muted">{a.thresh}</td>
										<td class="num mono" style="font-weight: 500">{a.raw}</td>
										<td><span class="pill {statusPill[a.status]}">{a.status === 'note' ? 'Check cable' : a.status === 'watch' ? 'Watch' : a.status === 'failing' ? 'Failing' : 'OK'}</span></td>
									</tr>
								{/each}
							</tbody>
						</table>
					</div>
				</section>
			{/if}

			<div style="flex: 2 1 340px; min-width: 0; display: flex; flex-direction: column; gap: 16px">
				{#if s?.self_tests?.length}
					<section aria-labelledby="tests-h" class="card">
						<h2 id="tests-h" style="margin-bottom: 8px">Self-tests</h2>
						{#each s.self_tests.slice(0, 6) as t, i (i)}
							<div class="row" style="padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px">
								<span style="flex: 1">{t.type}</span><span class="muted">at {t.lifetime_hours} h</span>
								<span class="pill {t.passed ? 'ok' : 'err'}">{t.passed ? 'Passed' : t.status}</span>
							</div>
						{/each}
					</section>
				{/if}
				<section aria-labelledby="use-h" class="card">
					<h2 id="use-h" style="margin-bottom: 8px">Where it's used</h2>
					<dl class="facts" style="font-size: 13px; gap: 8px 16px">
						<dt>Pool</dt><dd>{d.usage ? `${d.usage.pool} · ${d.usage.role}` : 'Not used by a pool'}</dd>
						<dt>By ID</dt><dd class="mono">{d.by_id || '–'}</dd>
						{#each d.partitions as p (p.name)}
							<dt>Partition</dt>
							<dd class="mono">{p.name} · {p.fstype || 'no filesystem'}{p.label ? ` · LABEL=${p.label}` : ''}{p.mountpoints?.length ? ` · ${p.mountpoints[0]}` : ''}{p.fs_size_bytes ? ` · ${bytes(p.fs_used_bytes)} / ${bytes(p.fs_size_bytes)}` : ''}</dd>
						{/each}
						<dt>Rotational</dt><dd>{d.rotational ? 'Yes (HDD)' : 'No (SSD/virtual)'}</dd>
					</dl>
				</section>
			</div>
		</div>
	{:else}
		<div class="muted">Loading…</div>
	{/if}
</div>

<style>
	.attr { display: flex; align-items: center; gap: 10px; min-height: 52px; padding: 6px 0; border-top: 1px solid var(--bd); }
	.attr.hl { background: var(--ws); margin: 0 -14px; padding: 6px 14px; }
	tr.hl { background: var(--ws); }
	.linkbtn { display: inline-flex; align-items: center; color: var(--tx); text-decoration: none; }
</style>
