<script>
	// Replace a disk (design: DiskReplace.dc.html, PhoneDiskReplace.dc.html).
	import { page } from '$app/state';
	import { api } from '#lib/api.js';
	import { bytes, smartState } from '#lib/format.js';

	const poolKey = $derived(page.url.searchParams.get('pool') ?? '');
	const diskKey = $derived(page.url.searchParams.get('disk') ?? '');
	let info = $state(null), oldDisk = $state(null), error = $state(''), mode = $state('read-only');
	let step = $state(1), how = $state('copy'), newDisk = $state(''), wipe = $state('');
	let plan = $state(null), planError = $state(''), planning = $state(false), typed = $state('');
	let applying = $state(false), result = $state(null), job = $state(null);
	let led = $state(''), ledOn = $state(false);

	async function load() {
		try {
			const [ri, a] = await Promise.all([api.replaceInfo(poolKey, diskKey), api.authState()]);
			info = ri; mode = a.mode; error = '';
			if (ri.can_copy) how = 'rebuild';
			if (ri.old.disk) oldDisk = await api.disk(ri.old.disk).catch(() => null);
		} catch (e) {
			error = e.message;
		}
	}
	$effect(() => { if (poolKey && diskKey) load(); });
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});
	const readOnly = $derived(mode === 'read-only');
	const oldName = $derived(info ? info.old.disk || info.old.device : diskKey);
	const what = $derived(!info ? '' : info.engine === 'snapraid' ? (info.old.role === 'data' ? `data disk ${info.old.group}` : `${info.old.group} disk`) : info.engine === 'zfs' ? `in ${info.old.group || 'the pool'}` : info.engine === 'btrfs' ? `a disk of ${info.name} (${info.old.group})` : 'a member of the array');
	const HOW = $derived(!info ? {} : {
		snapraid: {
			copy: ['Copy it first', 'safest', `Packrat copies ${info.old.group}'s files to the new disk, then swaps the mount. Parity covers the array the whole time; nothing has to be rebuilt.`],
			rebuild: ['Rebuild from parity', 'it failed or is gone', `The new disk takes ${info.old.group}'s place and SnapRAID rebuilds its files from parity. Files changed since the last sync can't be rebuilt.`] },
		zfs: {
			copy: ['Replace while it’s still in', 'safest', 'ZFS copies onto the new disk while the old one stays in: the pool keeps its redundancy until the new disk is ready.'],
			rebuild: ['It failed or is gone', 'resilver', 'ZFS rebuilds the new disk from the rest of its group. Until that ends, the group has less redundancy.'] },
		mdadm: {
			copy: ['Replace while it’s still in', 'safest', 'mdadm copies the old disk onto the new one and only then drops it: the array is never degraded.'],
			rebuild: ['It failed or is gone', 'rebuild', 'The new disk joins and the array rebuilds onto it from the other disks. Until that ends, another failure can lose the array.'] },
		btrfs: {
			copy: ['Replace while it’s still in', 'safest', 'Btrfs copies onto the new disk while the old one stays in (btrfs replace): the pool keeps its copies the whole time.'],
			rebuild: ['It failed or is gone', 'rebuild', 'Btrfs rebuilds the new disk from the other copies, not reading the old disk. Until that ends, that data has one copy fewer.'] }
	}[info.engine]);
	const offered = $derived((info?.disks ?? []).filter((d) => d.state !== 'in-use'));
	const fits = (d) => d.size_bytes < info.min_bytes - 16 * 2 ** 20 ? `smaller than ${bytes(info.min_bytes)}` : info.max_bytes && d.size_bytes > info.max_bytes + 16 * 2 ** 20 ? `larger than ${bytes(info.max_bytes)}` : '';
	const nd = $derived(offered.find((d) => d.name === newDisk && !fits(d)));
	const wipeOk = $derived(!nd || nd.state !== 'old' || wipe.trim().toLowerCase() === (nd.confirm ?? '').toLowerCase());

	function body() {
		const b = { action: 'replace-disk', pool: info.pool, old: oldName, disks: [nd.name], mode: how };
		if (nd.state === 'old') b.wipe = { [nd.name]: wipe.trim() };
		return b;
	}
	let timer, seq = 0, planned = null;
	$effect(() => {
		if (step < 2 || !nd || !wipeOk) { seq++; plan = null; planned = null; planError = ''; planning = false; return; }
		const b = body(), mine = ++seq;
		clearTimeout(timer);
		planning = true;
		timer = setTimeout(async () => {
			try {
				const p = await api.planPoolDisks(b);
				if (mine === seq) { plan = p; planned = b; planError = ''; }
			} catch (e) {
				if (mine === seq) { plan = null; planned = null; planError = e.message; }
			}
			if (mine === seq) planning = false;
		}, 250);
		return () => clearTimeout(timer);
	});
	async function apply() {
		if (!plan || typed !== oldName) return;
		applying = true; result = null;
		try {
			result = await api.applyPoolDisks({ ...planned, revision: plan.revision });
			if (result.ok) {
				step = 4;
				if (result.plan.job_id) follow(result.plan.job_id);
			}
		} catch (e) {
			result = { ok: false, log: [], error: e.message };
		}
		applying = false;
	}
	async function follow(id) {
		job = await api.job(id).catch(() => job);
		if (job && (job.state === 'running' || job.state === 'waiting')) setTimeout(() => follow(id), 3000);
	}
	async function locate() {
		try {
			led = (await api.locateDisk(info.old.disk, !ledOn)).message;
			ledOn = !ledOn;
		} catch (e) {
			led = e.message;
		}
	}
	const STEPS = $derived(['How', 'New disk', 'Review', how === 'copy' ? 'Copy' : 'Rebuild']);
	function go(s) { step = s; typed = ''; window.scrollTo?.({ top: 0 }); }
	const st = $derived(smartState(oldDisk?.smart));
	const items = $derived(!job ? [] : (job.commands ?? []).map((c, i, all) => {
		const pct = job.state === 'done' ? 100 : Math.max(0, job.progress);
		const at = Math.floor((pct / 100) * all.length);
		return { text: c.split('\n')[0], state: job.state === 'done' || i < at ? 'done' : i === at && job.state === 'running' ? 'now' : 'todo' };
	}));
</script>

<div class="page">
	<header>
		<p class="small"><a href="/storage/disks/{encodeURIComponent(diskKey)}">← Disk {diskKey}</a></p>
		<h1>Replace <span class="mono">{oldName}</span>{#if info}{' in '}<span class="mono">{info.name}</span>{/if}</h1>
		{#if info}<p class="muted" style="margin: 6px 0 0">{oldName} is {what}.</p>{/if}
	</header>
	{#if error}<div class="banner err" role="alert">{error}</div>{/if}

	{#if info}
		<ol class="steps" aria-label="Steps">
			{#each STEPS as s, i (i)}<li class:on={step === i + 1} class:done={step > i + 1} aria-current={step === i + 1 ? 'step' : undefined}>{i + 1} · {s}{step > i + 1 ? ' ✓' : ''}</li>{/each}
		</ol>
		<div class="cols">
			<div class="main">
				{#if step === 1}
					<section class="stack" aria-labelledby="how-h">
						<h2 id="how-h" class="h2">Is {oldName} still connected and readable?</h2>
						{#each ['copy', 'rebuild'] as k (k)}
							{@const off = k === 'copy' ? info.can_copy : ''}
							<button class="choice" class:on={how === k} aria-pressed={how === k} disabled={!!off || (k === 'copy' && info.engine === 'snapraid' && info.old.role !== 'data')} onclick={() => (how = k)}>
								<span class="row" style="gap: 10px; width: 100%"><span class="ct">{HOW[k][0]}</span><span class="tag" class:good={k === 'copy'}>{HOW[k][1]}</span><span class="radio" class:on={how === k}></span></span>
								<span class="small muted" style="line-height: 1.45; text-align: left">{off ? `Not possible: ${off}.` : k === 'copy' && info.engine === 'snapraid' && info.old.role !== 'data' ? 'Parity disks are rebuilt, not copied; the array stays usable meanwhile.' : HOW[k][2]}</span>
							</button>
						{/each}
					</section>
				{:else if step === 2}
					<section class="card" aria-labelledby="nw-h">
						<div class="row" style="align-items: baseline; margin-bottom: 10px">
							<h2 id="nw-h" class="h2" style="margin: 0">The new disk</h2>
							<span class="small muted">At least {bytes(info.min_bytes)}{info.max_bytes ? `, at most ${bytes(info.max_bytes)} (the parity disks)` : ''}</span>
						</div>
						{#if !offered.length}
							<p class="note info">No blank disk is connected. Connect the new disk and <button class="linklike" onclick={load}>look again</button>.</p>
						{:else}
							<div style="overflow-x: auto">
								<table class="dtable">
									<thead><tr><th style="width: 28px"></th><th>Device</th><th>Model · serial</th><th>Size</th><th>State</th></tr></thead>
									<tbody>
										{#each offered as d (d.name)}
											{@const why = fits(d)}
											<tr class:dim={!!why}>
												<td><input type="radio" name="nd" id="nd-{d.name}" checked={newDisk === d.name && !why} disabled={!!why} onchange={() => (newDisk = d.name)} /></td>
												<td class="mono"><label for="nd-{d.name}">{d.name}</label></td>
												<td class="t2">{d.model || '—'}{d.serial ? ` · ${d.serial}` : ''}</td>
												<td class="mono">{bytes(d.size_bytes)}</td>
												<td><span class="pill {d.state === 'old' ? 'warn' : 'ok'}">{d.state === 'old' ? 'Old data' : 'Blank'}</span>{#if why}<div class="small muted">{why}</div>{/if}</td>
											</tr>
										{/each}
									</tbody>
								</table>
							</div>
							<p class="small muted" style="margin: 10px 0 0">Don't see it? Connect it and <button class="linklike" onclick={load}>look again</button>.</p>
						{/if}
						{#if nd?.state === 'old'}
							<div class="oldbox">
								<span><strong>{nd.name} has old data:</strong> {nd.old}. It's wiped first.</span>
								<label><span>Type its serial (<span class="mono">{nd.confirm}</span>) to wipe it</span><input class="mono" bind:value={wipe} autocomplete="off" autocapitalize="none" spellcheck="false" /></label>
							</div>
						{/if}
						{#if planError}<p class="note err" style="margin-top: 12px">{planError}</p>{/if}
					</section>
				{:else if step === 3}
					<section class="card stack" aria-labelledby="rv-h">
						<h2 id="rv-h" class="h2" style="margin: 0">Review</h2>
						<p class="note err"><strong>Erases {nd.name}</strong> (the new disk). {oldName} is left as it is until you decide what to do with it.</p>
						{#if planError}<p class="note err">{planError}</p>{/if}
						{#each plan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
						{#each plan?.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
						{#if plan}
							<details class="cmds" open>
								<summary class="small muted">What Packrat will run</summary>
								<pre class="mono code" class:stale={planning}>{plan.text}</pre>
								<div class="mono small muted" style="margin-top: 8px; overflow-wrap: anywhere">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
							</details>
						{/if}
						{#if readOnly}
							<p class="note info">Read-only mode: the plan is shown, but nothing is applied. Switch to managing from the banner at the top to replace the disk.</p>
						{:else}
							<label class="confirm"><span>Type <span class="mono">{oldName}</span> to replace it with {nd.name}</span><input class="mono" bind:value={typed} autocomplete="off" autocapitalize="none" spellcheck="false" /></label>
						{/if}
						{#if result && !result.ok}
							<div class="result" role="alert">
								<strong style="color: var(--er)">{result.error ?? 'It stopped at a failure.'}</strong>
								{#each result.log as l, i (i)}<div class="mono small"><span style="color: {l.error ? 'var(--er)' : 'var(--ok)'}">{l.error ? '✗' : '✓'}</span> {l.op}{#if l.error}<div style="color: var(--er); margin-left: 16px">{l.error}{l.output ? ` · ${l.output}` : ''}</div>{/if}</div>{/each}
								{#if result.summary}<p class="note warn" style="margin-top: 8px">{result.summary}</p>{/if}
							</div>
						{/if}
					</section>
				{:else}
					<section class="card stack" aria-labelledby="run-h">
						<div class="row" style="gap: 10px"><h2 id="run-h" class="h2" style="margin: 0">{job?.progress_text || (how === 'copy' ? 'Copying' : 'Rebuilding')}</h2>
							<span class="pill {job?.state === 'done' ? 'ok' : job?.state === 'failed' ? 'err' : how === 'copy' ? 'ok' : 'warn'}">{job?.state === 'done' ? 'Done' : job?.state === 'failed' ? 'Failed' : how === 'copy' ? 'Protected' : 'Degraded'}</span></div>
						{#if job}
							<div class="row" style="align-items: baseline; gap: 10px"><span class="bignum">{job.state === 'done' ? 100 : Math.max(0, Math.round(job.progress))}%</span><span class="muted">{job.eta ? `about ${job.eta} left` : ''}</span></div>
							<div class="bar" role="progressbar" aria-valuenow={Math.max(0, Math.round(job.progress))} aria-valuemin="0" aria-valuemax="100"><span style="flex: 0 0 {job.state === 'done' ? 100 : Math.max(0, job.progress)}%"></span></div>
							<ol class="items">{#each items as it, i (i)}<li class={it.state}><span class="mark">{it.state === 'done' ? '✓' : it.state === 'now' ? '●' : '○'}</span><span class="mono">{it.text}</span></li>{/each}</ol>
							{#if job.state === 'failed'}<p class="note err">{job.result} See the job's log on the <a href="/jobs?job={job.id}">Jobs</a> page.</p>{/if}
						{:else}
							<p class="note info">The replace finished its steps{result?.plan?.job_id ? '' : ' (nothing runs on in the background)'}.</p>
						{/if}
						<p class="note info">You can close this page: the job keeps running{job ? ` (job ${job.id} on the Jobs page)` : ''} and Packrat alerts you when it ends. Don't remove {oldName} until then.</p>
						{#each result?.log ?? [] as l, i (i)}<div class="mono small muted"><span style="color: var(--ok)">✓</span> {l.op}</div>{/each}
					</section>
					<section class="card stack" aria-labelledby="after-h">
						<h2 id="after-h" class="h2" style="margin: 0">When it's done: the old disk</h2>
						<p class="small t2" style="margin: 0; line-height: 1.5">{oldName}{oldDisk ? ` (${oldDisk.model || 'disk'}, serial ${oldDisk.serial || 'unknown'})` : ''} leaves {info.name}. Then pull it, or reuse it for something unimportant (the pool builder offers it after you type its serial).</p>
						{#if info.old.disk}<div class="row"><button class="btn" onclick={locate}>{ledOn ? 'Stop blinking' : 'Blink its bay LED'}</button></div>{/if}
						{#if led}<p class="small muted" style="margin: 0">{led}</p>{/if}
					</section>
					<p class="small"><a href="/storage">Back to Storage</a></p>
				{/if}

				{#if step < 4}
					<div class="actions">
						<button class="btn big" onclick={() => (step > 1 ? go(step - 1) : history.back())}>{step === 1 ? 'Cancel' : 'Back'}</button>
						{#if step === 1}
							<button class="primary big" onclick={() => go(2)}>Pick the new disk</button>
						{:else if step === 2}
							<button class="primary big" disabled={!plan || planning} onclick={() => go(3)}>{!nd ? 'Pick the new disk' : !wipeOk ? 'Type the serial to go on' : planning ? 'Checking…' : 'Review the plan'}</button>
						{:else}
							<button class="primary big" disabled={readOnly || !plan || applying || typed !== oldName} onclick={apply}>{applying ? 'Working…' : `Replace ${oldName} with ${nd.name}`}</button>
						{/if}
					</div>
				{/if}
			</div>

			<aside class="side">
				<section class="card stack" aria-labelledby="od-h">
					<div class="row" style="gap: 8px"><h2 id="od-h" class="h2 mono" style="margin: 0">{oldName}</h2>{#if oldDisk}<span class="pill {st.cls}">{st.label}</span>{/if}</div>
					<dl class="dl">
						{#if oldDisk}<dt>Model</dt><dd>{oldDisk.model || '—'} · {bytes(oldDisk.size_bytes)}</dd><dt>Serial</dt><dd class="mono">{oldDisk.serial || '—'}</dd><dt>Where</dt><dd class="mono" style="overflow-wrap: anywhere">{oldDisk.by_id}</dd>{/if}
						<dt>In the pool</dt><dd>{what}</dd>
						<dt>State</dt><dd>{info.old.state || '—'}</dd>
					</dl>
					{#if info.old.disk}
						<div class="row" style="gap: 8px"><a class="small" href="/storage/disks/{encodeURIComponent(info.old.disk)}">SMART details</a><button class="linklike small" onclick={locate}>{ledOn ? 'Stop blinking the LED' : 'Blink its bay LED'}</button></div>
						{#if led && step < 4}<p class="small muted" style="margin: 0">{led}</p>{/if}
					{/if}
				</section>
				{#if plan?.change?.length}
					<section class="card stack" aria-labelledby="ch-h">
						<h2 id="ch-h" class="h2" style="margin: 0"><span class="mono">{info.name}</span> during the swap</h2>
						<p class="small t2" style="margin: 0; line-height: 1.5">{plan.notes?.[0] ?? plan.warnings?.[0] ?? ''}</p>
					</section>
				{/if}
			</aside>
		</div>
	{/if}
</div>

<style>
	.steps { list-style: none; margin: 0; padding: 0; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; font-size: 13px; }
	.steps li { display: inline-flex; align-items: center; box-sizing: border-box; height: 30px; padding: 0 12px; border-radius: 999px; background: var(--sb); color: var(--mu); line-height: 1; white-space: nowrap; }
	.steps li.on { background: var(--tx); color: var(--bg); }
	.steps li.done { color: var(--t2); }
	.cols { display: flex; flex-wrap: wrap; gap: 24px; align-items: flex-start; }
	.main { flex: 3 1 520px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.side { flex: 2 1 300px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.stack { display: flex; flex-direction: column; gap: 12px; }
	.h2 { margin: 0 0 12px; font-size: 16px; font-weight: 600; }
	.choice { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; padding: 14px 16px; border-radius: 12px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; cursor: pointer; margin: 1px; min-height: 44px; }
	.choice.on { border: 2px solid var(--ac); margin: 0; }
	.choice:disabled { opacity: 0.55; cursor: not-allowed; }
	.ct { font-size: 15px; font-weight: 600; }
	.tag { font-size: 12px; padding: 2px 8px; border-radius: 999px; background: var(--sb); color: var(--t2); }
	.tag.good { background: var(--os); color: var(--ok); }
	.radio { margin-left: auto; flex: none; width: 16px; height: 16px; border-radius: 50%; border: 2px solid var(--pa); box-sizing: border-box; }
	.radio.on { border: 5px solid var(--ac); }
	.dtable { width: 100%; border-collapse: collapse; font-size: 13px; }
	.dtable th { text-align: left; color: var(--mu); font-size: 12px; font-weight: 500; padding: 8px; }
	.dtable td { padding: 8px; border-top: 1px solid var(--bd); }
	.dtable input { width: 18px; height: 18px; accent-color: var(--ac); }
	.dim { opacity: 0.55; }
	.t2 { color: var(--t2); }
	.oldbox { margin-top: 12px; padding: 12px; border-radius: 8px; background: var(--ws); color: var(--wn); font-size: 13px; display: flex; flex-direction: column; gap: 8px; }
	.oldbox label, .confirm { display: flex; flex-direction: column; gap: 6px; font-weight: 500; font-size: 13px; }
	.oldbox input, .confirm input { min-height: 40px; max-width: 360px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	.oldbox input { border-color: var(--wn); }
	.note { margin: 0; padding: 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.cmds summary { cursor: pointer; min-height: 28px; margin-bottom: 6px; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.code.stale { opacity: 0.6; }
	.result { display: flex; flex-direction: column; gap: 6px; padding: 12px; border-radius: 8px; border: 1px solid var(--bd); }
	.bignum { font-size: 32px; font-weight: 700; letter-spacing: -0.02em; }
	.bar { height: 10px; border-radius: 6px; background: var(--sb); display: flex; }
	.bar span { background: var(--ac); border-radius: 6px; }
	.items { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 6px; font-size: 12px; }
	.items li { display: flex; gap: 10px; align-items: baseline; overflow-wrap: anywhere; }
	.items .mark { width: 14px; flex: none; }
	.items .done .mark { color: var(--ok); }
	.items .now { font-weight: 600; }
	.items .now .mark { color: var(--ac); }
	.items .todo { color: var(--mu); }
	.actions { display: flex; gap: 8px; flex-wrap: wrap; }
	.big { flex: 1; min-height: 44px; }
	.primary { flex: 2; min-height: 44px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.55; cursor: not-allowed; }
	.dl { margin: 0; display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 6px 14px; font-size: 13px; }
	.dl dt { color: var(--mu); }
	.dl dd { margin: 0; }
	.linklike { border: 0; background: none; padding: 0; color: var(--ac); font: inherit; cursor: pointer; text-decoration: underline; }
	@media (max-width: 760px) {
		.side { order: -1; }
	}
</style>
