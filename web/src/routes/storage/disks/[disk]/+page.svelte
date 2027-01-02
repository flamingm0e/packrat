<script>
	import { page } from '$app/state';
	import LogLink from '#lib/LogLink.svelte';
	import { api } from '#lib/api.js';
	import { superseded, visiblePoll } from '#lib/poll.js';
	import { bytes, smartState, years } from '#lib/format.js';
	import SingleDisk from '#lib/SingleDisk.svelte';
	import DiskSpindown from '#lib/DiskSpindown.svelte';
	import { clock, nowLabel, since } from '#lib/spindown.js';

	let d = $state(null), error = $state(''), view = $state('key'), spin = $state(null), mode = $state('read-only');

	// superseded: the answer is for the disk shown before
	async function load(name, signal) {
		try {
			const v = await api.disk(name, signal);
			if (superseded(signal)) return;
			d = v;
			error = '';
		} catch (e) {
			if (!superseded(signal)) error = e.message;
		}
	}
	async function loadSpin(signal) {
		const got = await Promise.all([api.spindown(signal).catch(() => null), api.authState(signal).then((a) => a.mode).catch(() => 'read-only')]);
		if (!superseded(signal)) [spin, mode] = got;
	}
	$effect(() => {
		const name = page.params.disk;
		spinMsg = spinErr = '';
		return visiblePoll((signal) => Promise.all([load(name, signal), loadSpin(signal)]), 30000);
	});
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});

	// spin-down (Phase 22): the disk's state now. While it sleeps, the page
	// shows what its SMART said when it was last awake.
	const sp = $derived(spin?.disks.find((x) => x.name === d?.name));
	const asleep = $derived(sp?.power ? sp.power === 'asleep' : !!d?.smart?.standby);
	const s = $derived(d?.smart?.standby ? d.smart.last : d?.smart);
	const st = $derived(smartState(d?.smart ? { ...d.smart, standby: asleep } : null));
	let spinMsg = $state(''), spinErr = $state(''), spinning = $state(false);
	async function spinDown() {
		spinning = true; spinMsg = spinErr = '';
		try { spinMsg = (await api.spinDownNow(d.name)).message; } catch (e) { spinErr = e.message; } finally { spinning = false; }
		await Promise.all([load(d.name), loadSpin()]);
	}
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
				{#if sp?.can && !asleep}<button class="btn" disabled={spinning || !!sp.refused || mode === 'read-only'} aria-describedby={sp.refused ? 'spin-why' : undefined} title={mode === 'read-only' ? 'Read-only mode: switch to managing to spin it down' : ''} onclick={spinDown}>{spinning ? 'Spinning down…' : nowLabel(sp)}</button>{/if}
				{#if inPool}<a class="btn linkbtn" href="/storage/replace?pool={encodeURIComponent(d.usage.pool)}&disk={encodeURIComponent(d.name)}">Replace…</a>{/if}
				{#if inPool && d.usage.engine === 'btrfs'}<a class="btn linkbtn" href="/storage/remove?pool={encodeURIComponent(d.usage.pool)}&disk={encodeURIComponent(d.name)}">Remove from {d.usage.pool}…</a>{/if}
			</div>
		</header>
		{#if led}<div class="banner info" role="status">{led}</div>{/if}
		{#if ledErr}<div class="banner warn" role="alert">{ledErr}</div>{/if}

		<SingleDisk disk={d} onchange={() => load(d.name)} />

		{#if spinErr}<div class="banner warn" role="alert">{spinErr}</div>{/if}
		{#if asleep}
			<div class="banner info" role="status">{d.name} is asleep. It wakes by itself at the next read or write; Packrat doesn’t wake it just to look.{s ? '' : ' Its readings appear the next time it’s awake.'}</div>
		{:else if sp?.can && sp.refused}
			<div class="banner warn" id="spin-why" role="status">Can’t spin down now: {sp.refused}.</div>
		{:else if spinMsg}<div class="banner info" role="status">{spinMsg}</div>
		{/if}
		{#each (s?.notes ?? []).filter(() => s.available) as n (n)}
			<div class="banner warn" role="status">{n}</div>
		{/each}
		{#if s?.error}<div class="banner err" role="alert">Couldn't read SMART: {s.error}</div>{/if}

		{#if s?.available}
			<section class="grid" aria-label="Health">
				{#if d.rotational}
					<div class="card tile"><div class="k">State</div><div class="v">{asleep ? 'Asleep' : sp?.power ? 'Awake' : 'Unknown'}</div><div class="s">{sp?.since ? `since ${clock(sp.since)}, ${since(sp.since)}` : sp?.power ? 'since before Packrat started' : 'not reported'}</div></div>
				{/if}
				<div class="card tile"><div class="k">Temperature</div><div class="v" style="color: var(--{s.temperature_c >= 45 ? 'wn' : 'tx'})">{s.temperature_c ? `${s.temperature_c} °C` : '–'}</div><div class="s">{asleep ? 'when it last ran' : 'now'}</div></div>
				<div class="card tile"><div class="k">Power-on time</div><div class="v">{years(s.power_on_hours)}</div><div class="s">{s.power_on_hours ?? '–'} hours</div></div>
				{#if s.percentage_used != null}
					<div class="card tile"><div class="k">Wear</div><div class="v">{s.percentage_used}%</div><div class="s">NVMe percentage used</div></div>
				{:else if d.rotational}
					<div class="card tile"><div class="k">Starts and stops</div><div class="v">{attr(4)?.raw ?? '–'}</div><div class="s">{sp?.can && (sp.after_minutes || sp.wakes) ? `${sp.wakes || 'none'} in the last 24 hours` : 'start/stop count'}</div></div>
					<div class="card tile"><div class="k">Head parkings</div><div class="v">{attr(193)?.raw ?? '–'}</div><div class="s">load cycle count</div></div>
				{:else}
					<div class="card tile"><div class="k">Pending sectors</div><div class="v" style="color: var(--{attr(197)?.raw_value ? 'wn' : 'tx'})">{attr(197)?.raw ?? '–'}</div><div class="s">waiting to be remapped</div></div>
					<div class="card tile"><div class="k">Reallocated</div><div class="v" style="color: var(--{attr(5)?.raw_value ? 'wn' : 'ok'})">{attr(5)?.raw ?? '–'}</div><div class="s">remapped sectors</div></div>
				{/if}
				{#if !d.rotational}<div class="card tile"><div class="k">Last long test</div><div class="v" style="color: var(--{lastLong ? (lastLong.passed ? 'ok' : 'er') : 'tx'})">{lastLong ? (lastLong.passed ? 'Passed' : 'Failed') : '–'}</div><div class="s">{lastLong ? `at ${lastLong.lifetime_hours} h` : 'none in the log'}</div></div>{/if}
			</section>
		{/if}

		<div class="row" style="align-items: flex-start; gap: 16px">
			{#if s?.attributes?.length}
				<section aria-labelledby="attr-h" class="card" style="flex: 3 1 520px; min-width: 0">
					<div class="row" style="margin-bottom: 8px">
						<div><h2 id="attr-h">SMART attributes</h2>{#if s.read_at}<span class="small muted">{asleep ? `Read ${clock(s.read_at)}, when it was last awake` : `Read ${since(s.read_at)}`}</span>{/if}</div>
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
				{#if sp && d.rotational}<DiskSpindown s={sp} view={spin} readOnly={mode === 'read-only'} onchange={loadSpin} />{/if}
				<section aria-labelledby="use-h" class="card">
					<h2 id="use-h" style="margin-bottom: 8px">Where it's used</h2>
					<dl class="facts" style="font-size: 13px; gap: 8px 16px">
						<dt>Pool</dt><dd>{d.usage ? `${d.usage.pool} · ${d.usage.role}` : 'Not used by a pool'}</dd>
						<dt>By ID</dt><dd class="mono">{d.by_id || '–'}</dd>
						{#each d.partitions as p (p.name)}
							<dt>Partition</dt>
							<dd class="mono">{p.name} · {p.fstype || 'no filesystem'}{p.label ? ` · LABEL=${p.label}` : ''}{p.mountpoints?.length ? ` · ${p.mountpoints[0]}` : ''}{p.fs_size_bytes ? ` · ${bytes(p.fs_used_bytes)} / ${bytes(p.fs_size_bytes)}` : ''}</dd>
						{/each}
						<dt>Log</dt><dd><LogLink service="kernel" search={d.name}>What the kernel wrote about {d.name}</LogLink></dd>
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
