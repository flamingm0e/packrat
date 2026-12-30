<script>
	// New stack (design: DockerNewStack.dc.html, owner 2026-12-06, #128):
	// start from a compose file or a Docker manager template, put it in a
	// folder on a pool (a new or existing ZFS dataset or Btrfs subvolume,
	// or a folder), see docker compose config's check and the plan, and
	// create it: Packrat writes the files, records it as managed and starts it.
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import { singleDisks } from '#lib/singledisks.js';
	import StackPlace from '#lib/StackPlace.svelte';

	let mode = $state('read-only'), error = $state(''), host = $state('nas.local');
	let templates = $state([]), pools = $state([]);
	let start = $state('blank'), name = $state(''), poolName = $state(''), place = $state({ dir: '' });
	let port = $state(0), stacksDir = $state(''), openPort = $state(true);
	let compose = $state(''), env = $state(''), edited = $state(false);
	let plan = $state(null), planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);

	const BLANK = 'services:\n  app:\n    image: \n    restart: unless-stopped\n    ports:\n      - "8080:80"\n    volumes:\n      - ./data:/data\n';

	onMount(async () => {
		try {
			const [t, p, st, sys] = await Promise.all([api.dockerTemplates(), api.pools(), api.authState(), api.system().catch(() => null)]);
			templates = t.templates;
			pools = p.pools.filter((x) => x.imported && x.mountpoint && ['zfs', 'btrfs', 'snapraid', 'mdadm', 'mergerfs'].includes(x.engine));
			// then disks mounted on their own (owner, 2026-12-22)
			for (const d of await singleDisks(pools)) pools.push({ ...d, no: d.fat ? 'exFAT and FAT keep no permissions' : d.ro ? 'mounted read-only' : '' });
			mode = st.mode;
			if (sys?.hostname) host = sys.hostname;
			poolName = (pools.find((x) => x.engine === 'zfs') ?? pools.find((x) => x.engine === 'btrfs') ?? pools.find((x) => !x.no))?.name ?? '';
			const want = new URLSearchParams(location.search).get('template');
			if (want && templates.some((x) => x.key === want)) pick(want);
			else compose = BLANK;
		} catch (e) { error = e.message; }
	});
	$effect(() => {
		const f = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', f);
		return () => window.removeEventListener('packrat:mode', f);
	});
	const readOnly = $derived(mode === 'read-only');
	const tpl = $derived(templates.find((x) => x.key === start));
	const pool = $derived(pools.find((p) => p.name === poolName));

	function pick(k) {
		start = k; edited = false;
		const t = templates.find((x) => x.key === k);
		if (t) { name = t.key; port = t.port; } else { if (templates.some((x) => x.key === name)) name = ''; port = 0; compose = BLANK; }
	}

	const stackName = $derived(name || 'stack');
	const dir = $derived(place.dir);
	$effect(() => {
		if (start !== 'dockge') return;
		const parent = dir.replace(/\/[^/]+$/, '');
		stacksDir = (pool && parent.length >= pool.mountpoint.replace(/\/$/, '').length ? parent : dir) + '/stacks';
	});

	// a template's compose.yaml, unless it was edited
	let tseq = 0;
	$effect(() => {
		const k = start, p = port, sd = stacksDir;
		if (k === 'blank' || edited) return;
		const n = ++tseq;
		const t = setTimeout(() => api.dockerTemplate(k, p, sd).then((r) => { if (n === tseq && !edited) compose = r.compose; }).catch(() => {}), 200);
		return () => clearTimeout(t);
	});

	function request() {
		if (!name || !dir || !compose.trim()) return null;
		const q = { action: 'create', name, ...place, compose, env };
		if (tpl) { q.template = tpl.key; q.port = Number(port) || 0; if (tpl.stacks_dir) q.stacks_dir = stacksDir; q.open_port = openPort; }
		return q;
	}
	// a stack that didn't start is planned again, to try once more from here
	let tries = $state(0);
	let timer, seq = 0, planned = null;
	$effect(() => {
		void tries;
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planStack(q); if (n === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { plan = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 500);
		return () => clearTimeout(timer);
	});
	async function create() {
		busy = true; result = null;
		try {
			const r = await api.applyStack({ ...planned, revision: plan.revision });
			result = r;
			if (r.ok) await goto(`/docker?stack=${encodeURIComponent(name)}`);
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		if (!result.ok) tries++;
		busy = false;
	}

	// the check, by service, with each mount's place as a pill
	const svcs = $derived((plan?.check?.services ?? []).map((s) => ({ ...s, mounts: (plan.check.mounts ?? []).filter((m) => m.service === s.name) })));
	const tone = (m) => m.where.startsWith('Docker socket') || (m.snapraid && !m.read_only) || m.where.endsWith('single disk') ? 'warn' : m.where.includes('(new)') || m.where.includes('ZFS') || m.where.includes('Btrfs') ? 'ok' : 'info';
	const shown = (m) => (m.host.startsWith(dir + '/') ? './' + m.host.slice(dir.length + 1) : m.host) + (m.target && m.target !== m.host ? ' → ' + m.target : '') + (m.read_only ? ' (read-only)' : '');

	const pillClass = (t) => 'pill ' + t;
</script>

<div class="page narrow">
	<header>
		<a href="/docker" class="small">← Docker</a>
		<h1>New stack</h1>
		<p class="muted" style="margin: 6px 0 0">A Compose project in a folder on a pool or a single disk. Packrat checks it, shows what it will run, starts it and manages it like the stacks it adopted.</p>
	</header>
	{#if error}<div class="banner err" role="alert">{error}</div>{/if}
	{#if readOnly}<p class="note info">Read-only mode: you can fill this in and see the check and the plan; switch to managing to create the stack.</p>{/if}

	<section aria-labelledby="from-h" class="stack">
		<h2 id="from-h">Start from</h2>
		<div class="starts" role="radiogroup" aria-label="Start from">
			<button role="radio" aria-checked={start === 'blank'} onclick={() => pick('blank')}>
				<span class="row" style="gap: 8px"><strong>A compose file</strong><span class="tag">yours</span></span>
				<span class="small muted">Write one, or paste one from a project’s docs.</span>
			</button>
			{#each templates as t (t.key)}
				<button role="radio" aria-checked={start === t.key} onclick={() => pick(t.key)}>
					<span class="row" style="gap: 8px"><strong>{t.title}</strong><span class="tag">Docker manager</span></span>
					<span class="small muted">{t.text}</span>
				</button>
			{/each}
		</div>
	</section>

	<section aria-labelledby="where-h" class="card stack">
		<h2 id="where-h">Name and folder</h2>
		<div class="grid2">
			<label class="fl">Stack name
				<input class="mono" bind:value={name} oninput={(e) => (name = e.currentTarget.value.toLowerCase().replace(/[^a-z0-9_-]/g, ''))} spellcheck="false" autocomplete="off" placeholder="e.g. jellyfin" />
				<span class="hint">The Compose project name: lowercase letters, digits, - and _.</span>
			</label>
			<label class="fl">Pool or disk
				<select bind:value={poolName}>
					{#each pools as p (p.name)}<option value={p.name} disabled={!!p.no}>{p.name} · {({ zfs: 'ZFS', btrfs: 'Btrfs', snapraid: 'SnapRAID', mdadm: 'mdadm', mergerfs: 'mergerfs', disk: 'single disk' })[p.engine]} · {p.no || `${bytes(p.size_bytes - p.used_bytes)} free`}</option>{/each}
				</select>
				<span class="hint">Where the stack's folder (and its compose file) lives.</span>
			</label>
		</div>
		{#if !pools.some((p) => !p.no) && !error}<p class="note warn">There's no running pool or mounted single disk to put a stack on.</p>{/if}
		<StackPlace {pool} {stackName} bind:place />
		{#if pool?.engine === 'disk'}<p class="note warn">{pool.name} is a single disk, with no redundancy or snapshots: fine for data you can lose or make again, such as caches and downloads. Back up anything else.</p>{/if}
		{#if pool?.engine === 'snapraid'}<p class="note warn">{pool.name} is SnapRAID: an app's folder changes all the time, and changes are protected only after the nightly sync. A ZFS or Btrfs pool suits app data better; SnapRAID suits the media it reads.</p>{/if}
	</section>

	{#if tpl}
		<section aria-labelledby="tpl-h" class="card stack">
			<h2 id="tpl-h">{tpl.title} settings</h2>
			<div class="grid2">
				<label class="fl">Web port
					<input class="mono" type="number" min="1024" max="65535" bind:value={port} />
					<span class="hint">{tpl.title} opens at <span class="mono">http://{host}:{port || tpl.port}</span> (its own web UI).</span>
				</label>
				{#if tpl.stacks_dir}
					<label class="fl">Its stacks folder
						<input class="mono" bind:value={stacksDir} spellcheck="false" />
						<span class="hint">Where {tpl.title} keeps the stacks it makes. Packrat finds them there too.</span>
					</label>
				{/if}
			</div>
			<label class="check"><input type="checkbox" bind:checked={openPort} /><span class="col">Open port {port || tpl.port} on the LAN<span class="small muted">firewalld, as Network › Firewall shows it. Leave it closed to reach it only from this machine or a VPN.</span></span></label>
			<p class="note warn">{tpl.title} gets Docker's socket, which is root on this NAS, and has its own login, without Packrat's two-factor. Pick a strong password on its first page, and keep the port off the internet. Packrat keeps showing every stack it makes, with their storage warnings.</p>
		</section>
	{/if}

	<section aria-labelledby="yaml-h" class="card stack" style="gap: 10px">
		<div class="row" style="gap: 10px; align-items: baseline"><h2 id="yaml-h">compose.yaml</h2><span class="small muted">{tpl ? (edited ? 'Changed from the template' : 'From the template: change anything before you start it') : 'Checked as you type (docker compose config)'}</span></div>
		<textarea class="mono code-in tall" bind:value={compose} oninput={() => (edited = true)} spellcheck="false" aria-labelledby="yaml-h"></textarea>
		<details class="small"><summary>.env (optional): values the compose file reads, kept beside it, root only</summary><textarea class="mono code-in" rows="3" bind:value={env} spellcheck="false" aria-label=".env" placeholder="TZ=America/Chicago"></textarea></details>
	</section>

	<section aria-labelledby="chk-h" class="card stack" style="gap: 12px">
		<div class="row" style="gap: 10px"><h2 id="chk-h">Check</h2>
			{#if plan?.check}<span class="pill ok">docker compose config: valid</span>{:else if planErr.includes('docker compose config')}<span class="pill err">not valid</span>{:else if planning}<span class="small muted">Checking…</span>{/if}
		</div>
		{#if planErr}<p class="note err">{planErr}</p>{/if}
		{#if plan?.check}
			<div class="tablewrap"><table>
				<thead><tr><th>Service</th><th>Image</th><th>Ports</th><th>Mounts, and where they land</th></tr></thead>
				<tbody>
					{#each svcs as v (v.name)}
						<tr>
							<td class="mono">{v.name}</td>
							<td class="mono t2">{v.image}</td>
							<td class="mono t2">{v.ports.join(', ')}</td>
							<td>{#each v.mounts as m, i (i)}<div class="mnt"><span class="mono small">{shown(m)}</span> <span class={pillClass(tone(m))}>{m.where || 'not on a pool'}</span></div>{/each}</td>
						</tr>
					{/each}
				</tbody>
			</table></div>
			{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
		{:else if !planErr && !planning}<p class="small muted" style="margin: 0">Give the stack a name and a compose file to check it.</p>{/if}
	</section>

	<section aria-labelledby="plan-h" class="stack" style="gap: 8px">
		<div id="plan-h" class="small muted">What Packrat will run</div>
		{#each plan?.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
		{#if plan}
			<pre class="mono code" class:stale={planning}>{plan.commands.join('\n')}</pre>
			<div class="mono small muted" style="overflow-wrap: anywhere">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
		{/if}
		{#if result && !result.ok}
			<div class="note err" role="status"><strong>Failed: {result.error}</strong>{#each result.log ?? [] as l, i (i)}<div class="mono small">{l}</div>{/each}</div>
		{/if}
		<div class="row" style="gap: 8px">
			<a class="btn big" href="/docker">Cancel</a>
			<button class="primary big2" disabled={readOnly || !plan || planning || busy} onclick={create}>{busy ? 'Working…' : `Create and start ${tpl && name === tpl.key ? tpl.title : name || 'the stack'}`}</button>
		</div>
	</section>
</div>

<style>
	.narrow { max-width: 980px; }
	h1 { margin: 6px 0 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.grid2 { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; }
	.fl { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fl > input, .fl > select { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	.starts { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 10px; }
	.starts button { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; padding: 14px 16px; border-radius: 12px; background: var(--sf); color: var(--tx); font: inherit; text-align: left; cursor: pointer; border: 1px solid var(--bd); margin: 1px; }
	.starts button[aria-checked='true'] { border: 2px solid var(--ac); margin: 0; }
	.starts strong { font-size: 15px; }
	.radio { flex: none; width: 16px; height: 16px; border-radius: 50%; box-sizing: border-box; margin-top: 2px; border: 2px solid var(--pa); }
	.col { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
	.folder { width: 100%; display: flex; align-items: center; gap: 10px; min-height: 42px; padding: 0 14px; border: 0; border-top: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; cursor: pointer; text-align: left; }
	.folder:hover { background: var(--sb); }
	.check { display: flex; align-items: flex-start; gap: 10px; font-size: 13px; cursor: pointer; }
	.check input { width: 18px; height: 18px; margin: 1px 0 0; accent-color: var(--ac); }
	.code-in { box-sizing: border-box; width: 100%; padding: 12px 14px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sb); color: var(--tx); font-size: 12px; line-height: 1.6; resize: vertical; }
	.tall { height: clamp(300px, calc(100vh - 360px), 640px); min-height: 120px; }
	details textarea { margin-top: 8px; }
	summary { cursor: pointer; color: var(--t2); }
	.t2 { color: var(--t2); }
	.mnt { line-height: 1.6; overflow-wrap: anywhere; }
	td { vertical-align: top; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.5; cursor: not-allowed; }
	.big { min-height: 44px; flex: 1; display: inline-flex; align-items: center; justify-content: center; text-decoration: none; }
	.big2 { flex: 2; min-height: 44px; }
</style>
