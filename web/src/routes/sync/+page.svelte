<script>
	// Sync jobs (design: SyncLayoutSplit.dc.html, owner 2026-12-09): one
	// list of rsync and rclone jobs, problems first, beside a panel with the
	// picked job, a form, or a summary when nothing is picked. rsync push
	// and pull, over SSH or to an rsync daemon; pulls can keep versions
	// (owner decisions 2026-12-05); rclone jobs (#115, RcloneJobs.svelte).
	// Every change is a plan first; a new SSH host's key is trusted only
	// after the person checks its fingerprint.
	import { page } from '$app/state';
	import { onMount, tick } from 'svelte';
	import { api } from '#lib/api.js';
	import { whenIn } from '#lib/format.js';
	import RcloneJobs from './RcloneJobs.svelte';
	import FolderPicker from '#lib/FolderPicker.svelte';

	// the folder picker for the folder on this NAS (owner, 2026-12-07)
	let picking = $state(false);
	let newRclone = $state(false);

	// the picked job: an rsync job (sel) or an rclone job (rcSel), never both; none at first
	let ov = $state(null), error = $state(''), mode = $state('read-only'), sel = $state(''), rcSel = $state(''), rcEditing = $state(false);
	let rc = $state(null);
	let filter = $state('all'), q = $state(''), detailEl = $state(null), first = true;
	let form = $state(null), plan = $state(null), planned = null, planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);
	let confirmDelete = $state(false), runMsg = $state(''), test = $state(null), copied = $state(false);

	async function load() {
		try {
			const [o, s] = await Promise.all([api.syncs(), api.authState()]);
			ov = o; mode = s.mode; error = '';
			if (first) {
				// ?job= and ?rclone= (links from Backups) open that job
				first = false;
				const want = page.url.searchParams.get('job'), rc = page.url.searchParams.get('rclone');
				if (want && o.jobs.some((j) => j.name === want)) sel = want;
				else if (rc && o.rclone.some((j) => j.name === rc)) rcSel = rc;
			}
			if (sel && !o.jobs.some((j) => j.name === sel)) sel = '';
			if (rcSel && !o.rclone.some((j) => j.name === rcSel)) rcSel = '';
		} catch (e) { error = e.message; }
	}
	onMount(() => {
		load();
		const t = setInterval(() => { if (!form && !busy && !document.hidden) load(); }, 20000);
		return () => clearInterval(t);
	});
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});

	const readOnly = $derived(mode === 'read-only');
	const cur = $derived(ov?.jobs.find((j) => j.name === sel));
	const KEEPS = [['hourly', 'Hourly'], ['daily', 'Daily'], ['weekly', 'Weekly'], ['monthly', 'Monthly'], ['yearly', 'Yearly']];
	const EVERY = [['manual', 'Manual'], ['hourly', 'Every hour'], ['6h', 'Every 6 h'], ['daily', 'Daily']];

	function status(j) {
		if (!j.enabled) return ['Off', 'idle'];
		if (!j.last) return ['Not run yet', 'idle'];
		if (j.last.state === 'failed') return ['Failed', 'err'];
		if (j.last.outcome === 'warn') return ['Check', 'warn'];
		return ['OK', 'ok'];
	}
	const attention = (r) => r.st[1] === 'err' || r.st[1] === 'warn';
	// both kinds in one list, problems first, then by name
	const rows = $derived(ov ? [
		...ov.jobs.map((j) => ({ kind: 'rsync', j, name: j.name, what: `rsync · ${j.direction}`, st: status(j) })),
		...ov.rclone.map((j) => ({ kind: 'rclone', j, name: j.name, what: `rclone · ${j.mode}`, st: status(j) }))
	].sort((a, b) => (attention(b) - attention(a)) || (a.st[1] === 'err' ? 0 : 1) - (b.st[1] === 'err' ? 0 : 1) || a.name.localeCompare(b.name)) : []);
	const FILTERS = [['all', 'All', () => true], ['rsync', 'rsync', (r) => r.kind === 'rsync'], ['rclone', 'rclone', (r) => r.kind === 'rclone'], ['attention', 'Needs attention', attention]];
	const shownRows = $derived.by(() => {
		const f = FILTERS.find((x) => x[0] === filter)[2], t = q.trim().toLowerCase();
		return rows.filter((r) => f(r) && (!t || [r.name, r.j.from, r.j.to].some((s) => (s ?? '').toLowerCase().includes(t))));
	});
	const upcoming = $derived(rows.filter((r) => r.j.enabled && r.j.next && new Date(r.j.next) - Date.now() < 864e5).sort((a, b) => new Date(a.j.next) - new Date(b.j.next)));
	const picked = (r) => (r.kind === 'rsync' ? sel === r.name : rcSel === r.name);
	async function choose(r) {
		form = null; rc?.close(); test = null; runMsg = ''; confirmDelete = false;
		if (picked(r)) { sel = ''; rcSel = ''; return; }
		sel = r.kind === 'rsync' ? r.name : ''; rcSel = r.kind === 'rclone' ? r.name : '';
		if (matchMedia('(max-width: 760px)').matches) { await tick(); detailEl?.scrollIntoView({ behavior: 'smooth', block: 'start' }); }
	}
	// times in the NAS's zone, as on Jobs (owner 2026-12-09): schedules run in it
	const tz = $derived(ov?.time_zone || 'UTC');
	const when = $derived(whenIn(tz));

	function edit(j) {
		result = null; plan = null; planErr = ''; confirmDelete = false; test = null; picking = false;
		form = j
			? { action: 'set', name: j.name, direction: j.direction, local: j.local, kind: j.remote.kind, host: j.remote.host, port: j.remote.port || '', user: j.remote.user || '',
				module: j.remote.module || '', path: j.remote.paths?.length ? j.remote.paths.join('\n') : j.remote.path || '', password: '', hasPassword: j.remote.password, saved: j.remote.password, every: j.every, time: j.time || '02:00', enabled: j.enabled,
				del: j.delete, versions: !!j.versions, keep: { hourly: 24, daily: 7, weekly: 4, monthly: 12, yearly: 1, ...(j.versions ?? {}) }, excludes: (j.excludes ?? []).join('\n'), trust: '' }
			: { action: 'create', name: '', direction: 'push', local: '', kind: 'ssh', host: '', port: '', user: '', module: '', path: '', password: '', hasPassword: false,
				every: 'daily', time: '02:00', enabled: true, del: false, versions: false, keep: { hourly: 24, daily: 7, weekly: 4, monthly: 12, yearly: 1 }, excludes: '', trust: '' };
	}
	function request() {
		if (confirmDelete && cur) return { action: 'delete', name: cur.name };
		if (!form || !form.name || !form.local || !form.host) return null;
		// a pull may name several folders there, one per line (owner, 2026-12-08)
		const paths = form.path.split('\n').map((s) => s.trim()).filter(Boolean);
		const keep = Object.fromEntries(Object.entries(form.keep).map(([a, b]) => [a, Math.max(0, parseInt(b) || 0)]));
		return {
			action: form.action, name: form.name.trim(), direction: form.direction, local: form.local.trim(),
			remote: { kind: form.kind, host: form.host.trim(), port: parseInt(form.port) || 0, user: form.user.trim(), module: form.module.trim(), ...(paths.length > 1 ? { path: '', paths } : { path: paths[0] ?? '' }), password: form.hasPassword },
			every: form.every, time: form.every === 'daily' ? form.time : '', enabled: form.enabled, delete: form.del,
			excludes: form.excludes.split('\n').map((s) => s.trim()).filter(Boolean),
			...(form.versions && form.direction === 'pull' ? { versions: keep } : {}),
			...(form.kind === 'daemon' && form.password && (!form.saved || form.hasPassword) ? { password: form.password } : {}),
			trust_key: form.trust
		};
	}
	let timer, seq = 0;
	$effect(() => {
		const q = request();
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planSync(q); if (n === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { plan = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 400);
		return () => clearTimeout(timer);
	});
	const needsTrust = $derived(!!plan?.host_keys?.length && !plan.host_keys.some((k) => k.fingerprint === form?.trust));
	async function apply() {
		busy = true; result = null;
		try {
			const r = await api.applySync({ ...planned, revision: plan.revision });
			result = r;
			if (r.ok) {
				sel = planned.action !== 'delete' ? planned.name : ''; rcSel = '';
				form = null; plan = null; confirmDelete = false;
				await load();
			}
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	async function runNow() {
		runMsg = '';
		try { const j = await api.runJob({ task: 'rsync', pool: cur.name, revision: cur.revision }); runMsg = `Started job ${j.id}. Follow it on the Jobs page.`; setTimeout(load, 5000); }
		catch (e) { runMsg = e.message; }
	}
	async function runTest() {
		const name = cur.name; // another job may be picked before the answer (#496)
		test = { busy: true };
		const got = await api.testSync(name).catch((e) => ({ ok: false, error: e.message }));
		if (cur?.name === name && test?.busy) test = got;
	}
	async function copy(text) { try { await navigator.clipboard.writeText(text); copied = true; } catch { copied = false; } }
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1 1 280px; min-width: 0">
			<h1>Sync jobs</h1>
			<p class="small muted" style="margin: 6px 0 0">Folder copies with rsync to and from other machines, and with rclone to and from cloud storage. SnapRAID parity syncs are under Storage › Maintenance.</p>
		</div>
		<div class="row" style="gap: 8px">
			<button class="btn" onclick={() => { rc?.close(); rcSel = ''; edit(null); }}>New rsync job</button>
			<button class="primary" onclick={() => { form = null; sel = ''; newRclone = true; }}>New rclone job</button>
		</div>
	</header>

	{#if error}<div class="banner err" role="alert">{error}</div>{/if}

	{#if ov}
		<div class="row toolbar">
			<div class="chips" role="group" aria-label="Show">
				{#each FILTERS as [k, l, f] (k)}
					<button aria-pressed={filter === k} onclick={() => (filter = k)}>{l} <span class="cnt">{rows.filter(f).length}</span></button>
				{/each}
			</div>
			<input class="find spacer" type="search" bind:value={q} placeholder="Find a job, host or folder" aria-label="Find a job" />
		</div>

		<div class="split">
			{#if rows.length}
				<section class="card list" aria-label="Jobs">
					{#each shownRows as r (r.kind + r.name)}
						<button class="item" aria-pressed={picked(r)} onclick={() => choose(r)}>
							<span class="dot {r.st[1]}" aria-hidden="true"></span>
							<span class="it">
								<span class="il"><span class="mono name">{r.name}</span><span class="small muted kind">{r.what}</span></span>
								<span class="small muted name">{r.st[0]} · {r.j.last ? when(r.j.last.finished) : 'never'} · {r.j.schedule}</span>
							</span>
						</button>
					{:else}
						<p class="small muted" style="margin: 10px">No job matches.</p>
					{/each}
				</section>
			{/if}
			<div class="side" bind:this={detailEl}>
				{#if form}
					<section class="card stack" aria-labelledby="f-h">
						<h2 id="f-h">{form.action === 'create' ? 'New sync job' : `Edit ${form.name}`}</h2>
						<div class="fields">
							{#if form.action === 'create'}
								<label class="fld">Name<input class="mono" bind:value={form.name} placeholder="e.g. photos-offsite" spellcheck="false" autocomplete="off" /></label>
							{/if}
							<div class="fld">Direction
								<div class="seg" role="group" aria-label="Direction">
									<button aria-pressed={form.direction === 'push'} onclick={() => (form.direction = 'push')}>Push: this NAS → there</button>
									<button aria-pressed={form.direction === 'pull'} onclick={() => (form.direction = 'pull')}>Pull: this NAS ← there</button>
								</div>
							</div>
						</div>
						<div class="fields">
							<label class="fld grow">Folder on this NAS<input class="mono" bind:value={form.local} placeholder="/NASPool/photos" spellcheck="false" autocomplete="off" /></label>
							<button class="btn tall" onclick={() => (picking = !picking)}>Browse…</button>
						</div>
						{#if picking}
							<FolderPicker value={form.local} allowNew={form.direction === 'pull'} owners={form.direction === 'pull'} action={form.direction === 'pull' ? 'Copy into this folder' : 'Copy this folder'}
								onpick={(p) => { form.local = p; picking = false; }} oncancel={() => (picking = false)} />
						{/if}
						<div class="fld">Other machine
							<div class="seg" role="group" aria-label="Connection">
								<button aria-pressed={form.kind === 'ssh'} onclick={() => (form.kind = 'ssh')}>SSH</button>
								<button aria-pressed={form.kind === 'daemon'} onclick={() => (form.kind = 'daemon')}>rsync daemon</button>
							</div>
						</div>
						<div class="fields">
							<label class="fld grow">Host<input class="mono" bind:value={form.host} placeholder="backup-02.lan" spellcheck="false" autocomplete="off" /></label>
							<label class="fld"><span>Port</span><input class="mono short" bind:value={form.port} inputmode="numeric" placeholder={form.kind === 'ssh' ? '22' : '873'} /></label>
							<label class="fld">User{form.kind === 'daemon' ? ' (optional)' : ''}<input class="mono" bind:value={form.user} placeholder="backup" spellcheck="false" autocomplete="off" /></label>
						</div>
						<div class="fields">
							{#if form.kind === 'daemon'}<label class="fld">Module<input class="mono" bind:value={form.module} placeholder="backups" spellcheck="false" /></label>{/if}
							{#if form.direction === 'pull' || form.path.includes('\n')}
								<label class="fld grow">{form.kind === 'daemon' ? 'Folders inside the module (one per line; none: the whole module)' : 'Folders there (one per line)'}<textarea class="mono" rows="2" bind:value={form.path} placeholder={form.kind === 'daemon' ? 'photos' : '/home/alex/docs\n/etc/nginx'} spellcheck="false"></textarea>
									<span class="small muted hint">One folder: its contents are copied. Several: each is copied into its own folder named after it.</span></label>
							{:else}
								<label class="fld grow">{form.kind === 'daemon' ? 'Folder inside the module (optional)' : 'Folder there'}<input class="mono" bind:value={form.path} placeholder={form.kind === 'daemon' ? 'photos' : '/data/photos'} spellcheck="false" autocomplete="off" /></label>
							{/if}
							{#if form.kind === 'daemon' && (!form.saved || form.hasPassword)}<label class="fld">Password{form.saved ? ' (saved; type to change)' : ' (optional)'}<input type="password" bind:value={form.password} autocomplete="new-password" /></label>{/if}
						</div>
						{#if form.kind === 'daemon' && form.saved}<label class="check"><input type="checkbox" bind:checked={form.hasPassword} /> Use the saved password (untick to connect without one)</label>{/if}
						<div class="fields">
							<div class="fld">When
								<div class="seg" role="group" aria-label="When">
									{#each EVERY as [k, l] (k)}<button aria-pressed={form.every === k} onclick={() => (form.every = k)}>{l}</button>{/each}
								</div>
							</div>
							{#if form.every === 'daily'}<label class="fld">At<input class="mono" type="time" bind:value={form.time} /></label>{/if}
						</div>
						{#if form.direction === 'pull'}
							<label class="check"><input type="checkbox" bind:checked={form.versions} /> Keep versions: a dated folder per run, hard-linked to the one before (rsnapshot style)</label>
						{/if}
						{#if form.versions && form.direction === 'pull'}
							<div class="keeps">{#each KEEPS as [k, l] (k)}<label class="fld small">{l}<input inputmode="numeric" bind:value={form.keep[k]} /></label>{/each}</div>
						{:else}
							<label class="check"><input type="checkbox" bind:checked={form.del} /> Remove files from the destination that are gone from the source (mirror)</label>
						{/if}
						<label class="fld">Leave out (one pattern per line, optional)<textarea class="mono" rows="2" bind:value={form.excludes} placeholder="*.tmp&#10;.cache/"></textarea></label>
						<label class="check"><input type="checkbox" bind:checked={form.enabled} /> Job on</label>

						{#if planErr}<p class="note err">{planErr}</p>{/if}
						{#if plan}
							{#each plan.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
							{#if plan.host_keys?.length}
								<fieldset class="hostkeys">
									<legend>{form.host}'s keys: check one against what that machine shows (<span class="mono">ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub</span>)</legend>
									{#each plan.host_keys as k (k.fingerprint)}
										<label class="check"><input type="radio" name="trust" value={k.fingerprint} bind:group={form.trust} /> <span class="mono small">{k.type} {k.fingerprint}</span></label>
									{/each}
								</fieldset>
							{/if}
							{#each plan.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
							{#if plan.commands.length}<pre class="mono code" class:stale={planning}>{plan.commands.join('\n')}</pre>{/if}
							<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
						{/if}
						{#if result && !result.ok}<div class="note err" role="status"><strong>Failed: {result.error}</strong></div>{/if}
						<div class="row" style="gap: 8px">
							<button class="btn big" onclick={() => (form = null)}>Cancel</button>
							<button class="primary big2" disabled={readOnly || !plan || planning || busy || needsTrust} onclick={apply}>{busy ? 'Working…' : needsTrust ? 'Check the host key first' : form.action === 'create' ? 'Create job' : 'Save changes'}</button>
						</div>
						{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see the plan; saving needs managing mode.</p>{/if}
					</section>
				{/if}

				{#if result?.ok && result.key && !form}
					<div class="note info" role="status">Done. Add Packrat's key to <span class="mono">~/.ssh/authorized_keys</span> of the user on the other machine (below), then <strong>Test connection</strong>.</div>
				{/if}

				<RcloneJobs bind:this={rc} jobs={ov.rclone} {readOnly} bind:creating={newRclone} bind:sel={rcSel} bind:editing={rcEditing} onchange={load} {when} {status} />

				{#if !form && !rcEditing && !rcSel}
					{#if cur}
						<section class="card detail" aria-labelledby="d-h">
							<div class="row" style="align-items: flex-start">
								<div style="min-width: 0"><div class="small muted">rsync · {cur.direction}</div><h2 id="d-h" class="mono big-name">{cur.name}</h2></div>
								<span class="pill {status(cur)[1]} spacer">{status(cur)[0]}</span>
							</div>
							<dl class="facts big">
								<dt>From</dt><dd class="mono">{cur.from}</dd>
								<dt>To</dt><dd class="mono">{cur.to}</dd>
								<dt>Schedule</dt><dd>{cur.schedule}{cur.enabled ? '' : ' · off'}{cur.next ? ` · next ${when(cur.next)}` : ''}</dd>
								{#if cur.excludes.length}<dt>Leaves out</dt><dd class="mono">{cur.excludes.join(', ')}</dd>{/if}
								{#if cur.versions}<dt>Versions</dt><dd>{cur.version_count} kept · {cur.keep_text}{cur.version_list.length ? ` · newest ${cur.version_list[0]}` : ''}</dd>{/if}
								{#if cur.trusted.length}<dt>Host key</dt><dd class="mono small">{cur.trusted[0]}</dd>{/if}
								<dt>Last run</dt><dd>{cur.last ? `${when(cur.last.finished)} · ${cur.last.result || cur.last.state}` : 'Not run yet'}</dd>
							</dl>
							{#if test}
								{#if test.busy}<p class="note info">Connecting…</p>
								{:else}
									<div class="note {test.ok ? 'info' : 'err'}" role="status"><strong>{test.ok ? 'Connection OK.' : `Failed: ${test.error}`}</strong>{#if test.output}<pre class="mono code" style="margin-top: 8px">{test.output}</pre>{/if}</div>
								{/if}
							{/if}
							{#if runMsg}<p class="note info" role="status">{runMsg}</p>{/if}
							{#if confirmDelete}
								<p class="note warn">Delete the job <strong>{cur.name}</strong>? It stops copying; the files already copied{cur.versions ? ' and versions' : ''} stay.</p>
								<div class="row" style="gap: 8px">
									<button class="btn big" onclick={() => (confirmDelete = false)}>Keep the job</button>
									<button class="primary big2 danger-btn" disabled={readOnly || !plan || busy} onclick={apply}>{busy ? 'Working…' : `Delete ${cur.name}`}</button>
								</div>
							{:else}
								<div class="row" style="gap: 8px">
									<button class="btn danger" disabled={readOnly} onclick={() => { confirmDelete = true; result = null; }}>Delete job…</button>
									<span class="spacer"></span>
									<button class="btn" onclick={runTest}>Test connection</button>
									<button class="btn" onclick={() => edit(cur)}>Edit job</button>
									<button class="primary" disabled={readOnly} onclick={runNow}>Run now</button>
								</div>
							{/if}
						</section>
					{/if}
					{#if !cur}
						<section class="card stack" aria-labelledby="s-h">
							{#if !rows.length}
								<h2 id="s-h">No sync jobs yet</h2>
								<p class="muted" style="margin: 0">A sync job copies a folder to another machine (push) or from one (pull) with rsync, or to and from cloud storage with rclone, on a schedule or when you run it. An rsync pull can keep dated versions, like rsnapshot.</p>
							{:else}
								<h2 id="s-h">All sync jobs</h2>
								<div class="tiles">
									<div><strong>{rows.length}</strong><span class="small muted">Jobs</span></div>
									<div><strong>{rows.filter((r) => r.st[1] === 'ok').length}</strong><span class="small muted">OK</span></div>
									<div><strong>{rows.filter(attention).length}</strong><span class="small muted">Need attention</span></div>
									<div><strong>{rows.filter((r) => r.st[1] === 'idle').length}</strong><span class="small muted">Off or not run yet</span></div>
								</div>
								{#if rows.some(attention)}
									<div>
										<h3>Needs attention</h3>
										{#each rows.filter(attention) as r (r.kind + r.name)}
											<div class="line"><span class="pill {r.st[1]}">{r.st[0]}</span><button class="linkish mono" onclick={() => choose(r)}>{r.name}</button><span class="small" style="color: var(--t2)">{r.j.last?.result || ''}</span></div>
										{/each}
									</div>
								{/if}
								<div>
									<h3>Next 24 hours <span class="small muted" style="font-weight: 400">· times in {tz}</span></h3>
									{#each upcoming as r (r.kind + r.name)}
										<div class="line"><span class="mono small muted when">{when(r.j.next)}</span><button class="linkish mono" onclick={() => choose(r)}>{r.name}</button></div>
									{:else}
										<p class="small muted" style="margin: 0">Nothing scheduled in the next 24 hours.</p>
									{/each}
								</div>
								<p class="small muted" style="margin: 0">Pick a job on the left to see it.</p>
							{/if}
						</section>
					{/if}
				{/if}
			</div>
		</div>

		{#if ov.key}
			<details class="card key" open={!!(result?.ok && result.key)}>
				<summary><strong>Packrat's SSH key for sync jobs</strong><span class="mono small muted">{ov.key.fingerprint}</span></summary>
				<p class="small muted" style="margin: 12px 0 8px">Add this line to <span class="mono">~/.ssh/authorized_keys</span> of the user each SSH job signs in as. It works only from this NAS.</p>
				<pre class="mono code">{ov.key.public}</pre>
				<div class="row" style="margin-top: 8px"><button class="btn spacer" onclick={() => copy(ov.key.public)}>{copied ? 'Copied' : 'Copy'}</button></div>
			</details>
		{/if}
	{/if}
</div>

<style>
	h1 { margin: 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0 0 8px; font-size: 16px; font-weight: 600; }
	.sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); }
	.stack { display: flex; flex-direction: column; gap: 14px; }
	.fields { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-end; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld.grow { flex: 1 1 240px; }
	.fld input, .fld textarea { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 14px; }
	.fld textarea { padding: 8px 10px; resize: vertical; }
	.hint { font-weight: 400; }
	.fld input.short { width: 90px; }
	.tall { min-height: 40px; }
	.fld.small input { width: 84px; }
	.keeps { display: flex; flex-wrap: wrap; gap: 12px; }
	.check { display: flex; align-items: center; gap: 8px; font-size: 13px; font-weight: 400; min-height: 32px; }
	.hostkeys { margin: 0; padding: 10px 12px; border-radius: 8px; border: 1px solid var(--wn); background: var(--ws); color: var(--wn); }
	.hostkeys legend { padding: 0 4px; font-size: 13px; }
	.detail { display: flex; flex-direction: column; gap: 14px; }
	.toolbar { gap: 8px; }
	.find { min-height: 36px; width: 260px; max-width: 100%; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.cnt { opacity: 0.75; }
	.split { display: flex; flex-wrap: wrap; gap: 16px; align-items: flex-start; }
	.list { flex: 1 1 320px; max-width: 400px; min-width: 0; padding: 6px; display: flex; flex-direction: column; }
	.side { flex: 2 1 420px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.item { display: flex; align-items: center; gap: 12px; width: 100%; min-height: 56px; padding: 10px 12px; border: 0; border-radius: 8px; background: transparent; color: var(--tx); font: inherit; text-align: left; cursor: pointer; }
	.item:hover { background: var(--sb); }
	.item[aria-pressed='true'] { background: var(--as); box-shadow: inset 0 0 0 1px var(--ac); }
	.dot { flex: none; width: 10px; height: 10px; border-radius: 50%; background: var(--pa); }
	.dot.ok { background: var(--ok); }
	.dot.warn { background: var(--wn); }
	.dot.err { background: var(--er); }
	.it { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 3px; }
	.il { display: flex; align-items: center; gap: 8px; min-width: 0; }
	.name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
	.il .name { font-weight: 500; }
	.kind { margin-left: auto; white-space: nowrap; }
	.tiles { display: grid; grid-template-columns: repeat(auto-fit, minmax(120px, 1fr)); gap: 12px; }
	.tiles div { display: flex; flex-direction: column; gap: 2px; padding: 12px 14px; border-radius: 10px; background: var(--bg); border: 1px solid var(--bd); }
	.tiles strong { font-size: 24px; font-weight: 700; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	.line { display: flex; flex-wrap: wrap; gap: 6px 12px; align-items: baseline; padding: 8px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.line .when { min-width: 110px; }
	.linkish { padding: 0; border: 0; background: none; color: var(--ac); font: inherit; font-size: 13px; cursor: pointer; text-align: left; }
	.linkish:hover { text-decoration: underline; }
	.key summary { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; min-height: 28px; cursor: pointer; }
	.key summary .mono { overflow-wrap: anywhere; min-width: 0; }
	@media (max-width: 760px) { .list { max-width: none; } .find { width: 100%; margin-left: 0; } }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; }
	dl.facts.big { font-size: 13px; gap: 8px 16px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-all; }
	.code.stale { opacity: 0.6; }
	.primary { display: inline-flex; align-items: center; justify-content: center; min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger { color: var(--er); }
	.danger-btn { background: var(--es); color: var(--er); border: 1px solid var(--er); }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; min-height: 44px; }
</style>
