<script>
	// Add a disk to a managed pool (design: DiskAdd.dc.html, PhoneDiskAdd.dc.html).
	import { page } from '$app/state';
	import { api } from '#lib/api.js';
	import { bytes } from '#lib/format.js';

	const poolKey = $derived(page.url.searchParams.get('pool') ?? '');
	let info = $state(null), error = $state(''), mode = $state('read-only');
	let step = $state(1), purpose = $state(''), sel = $state({}), wipe = $state({});
	let plan = $state(null), planError = $state(''), planning = $state(false), typed = $state('');
	let applying = $state(false), result = $state(null), job = $state(null);

	async function load() {
		try {
			const [pd, a] = await Promise.all([api.poolDisks(poolKey), api.authState()]);
			info = pd; mode = a.mode; error = '';
			if (!purpose) purpose = pd.purposes.find((p) => !p.off)?.key ?? '';
		} catch (e) {
			error = e.message;
		}
	}
	$effect(() => { if (poolKey) load(); });
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});
	const readOnly = $derived(mode === 'read-only');
	const pur = $derived(info?.purposes.find((p) => p.key === purpose));
	const fits = (d) => !pur ? '' : d.state === 'in-use' ? d.reason : pur.min_bytes && d.size_bytes < pur.min_bytes - 16 * 2 ** 20 ? `smaller than ${bytes(pur.min_bytes)}` : pur.max_bytes && d.size_bytes > pur.max_bytes + 16 * 2 ** 20 ? `larger than ${bytes(pur.max_bytes)}` : '';
	const offered = $derived((info?.disks ?? []).filter((d) => d.state !== 'in-use'));
	const picked = $derived(offered.filter((d) => sel[d.name] && !fits(d)));
	const olds = $derived(picked.filter((d) => d.state === 'old'));
	const wipeOk = $derived(olds.every((d) => (wipe[d.name] ?? '').trim().toLowerCase() === (d.confirm ?? '').toLowerCase()));
	const enough = $derived(pur && picked.length === pur.count);
	function toggle(d) {
		if (sel[d.name]) delete sel[d.name];
		else {
			if (pur?.count === 1) for (const k of Object.keys(sel)) delete sel[k];
			sel[d.name] = true;
		}
	}
	function pick(p) { if (!p.off) { purpose = p.key; for (const k of Object.keys(sel)) delete sel[k]; } }

	function body() {
		const b = { action: 'add-disk', pool: info.pool, purpose, disks: picked.map((d) => d.name) };
		if (olds.length) b.wipe = Object.fromEntries(olds.map((d) => [d.name, (wipe[d.name] ?? '').trim()]));
		return b;
	}
	// Plan as soon as the disks are picked (the side panel shows before/after).
	let timer, seq = 0, planned = null;
	$effect(() => {
		if (step < 2 || !enough || !wipeOk) { seq++; plan = null; planned = null; planError = ''; planning = false; return; }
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
		if (!plan || typed !== info.name) return;
		applying = true; result = null;
		try {
			result = await api.applyPoolDisks({ ...planned, revision: plan.revision });
			if (result.ok && result.plan.job_id) follow(result.plan.job_id);
		} catch (e) {
			result = { ok: false, log: [], error: e.message };
		}
		applying = false;
	}
	async function follow(id) {
		job = await api.job(id).catch(() => null);
		if (job && (job.state === 'running' || job.state === 'waiting')) setTimeout(() => follow(id), 3000);
	}
	const STEPS = ['What for', 'Disk', 'Review'];
	function go(s) { step = s; typed = ''; window.scrollTo?.({ top: 0 }); }
</script>

<div class="page">
	<header>
		<p class="small"><a href="/storage">← Storage</a></p>
		<h1>Add a disk to <span class="mono">{info?.name ?? poolKey}</span></h1>
		{#if info}<p class="muted" style="margin: 6px 0 0">{info.layout} · {bytes(info.size_bytes)} usable</p>{/if}
	</header>
	{#if error}<div class="banner err" role="alert">{error}</div>{/if}

	{#if info}
		<ol class="steps" aria-label="Steps">
			{#each STEPS as s, i (s)}<li class:on={step === i + 1} class:done={step > i + 1} aria-current={step === i + 1 ? 'step' : undefined}>{i + 1} · {s}{step > i + 1 ? ' ✓' : ''}</li>{/each}
		</ol>
		<div class="cols">
			<div class="main">
				{#if step === 1}
					<section aria-labelledby="what-h" class="stack">
						<h2 id="what-h" class="h2">What should the new disk do?</h2>
						{#each info.purposes as p (p.key)}
							<button class="choice" class:on={purpose === p.key} aria-pressed={purpose === p.key} disabled={!!p.off} onclick={() => pick(p)}>
								<span class="row" style="gap: 10px; width: 100%"><span class="ct">{p.title}</span>{#if p.gain}<span class="tag">{p.gain}</span>{/if}<span class="radio" class:on={purpose === p.key}></span></span>
								<span class="small muted" style="line-height: 1.45; text-align: left">{p.off || p.text}</span>
							</button>
						{/each}
					</section>
				{:else if step === 2}
					<section class="card" aria-labelledby="dk-h">
						<div class="row" style="align-items: baseline; margin-bottom: 10px">
							<h2 id="dk-h" class="h2" style="margin: 0">{pur.count === 2 ? 'Pick 2 disks' : 'Pick the disk'}</h2>
							<span class="small muted">{pur.min_bytes ? `At least ${bytes(pur.min_bytes)}` : ''}{pur.min_bytes && pur.max_bytes ? ' · ' : ''}{pur.max_bytes ? `at most ${bytes(pur.max_bytes)}` : ''}{pur.count === 2 ? ' · the same size' : ''}</span>
						</div>
						{#if !offered.length}
							<p class="note info">No disk can be added: every disk is in a pool, mounted, or holds the system. Connect a blank disk, then come back.</p>
						{:else}
							<div style="overflow-x: auto">
								<table class="dtable">
									<thead><tr><th style="width: 28px"></th><th>Device</th><th>Model · serial</th><th>Size</th><th>State</th></tr></thead>
									<tbody>
										{#each offered as d (d.name)}
											{@const why = fits(d)}
											<tr class:dim={!!why}>
												<td><input type={pur.count === 1 ? 'radio' : 'checkbox'} name="disk" id="ad-{d.name}" checked={!!sel[d.name] && !why} disabled={!!why} onchange={() => toggle(d)} /></td>
												<td class="mono"><label for="ad-{d.name}">{d.name}</label></td>
												<td class="t2">{d.model || '—'}{d.serial ? ` · ${d.serial}` : ''}</td>
												<td class="mono">{bytes(d.size_bytes)}</td>
												<td><span class="pill {d.state === 'old' ? 'warn' : 'ok'}">{d.state === 'old' ? 'Old data' : 'Blank'}</span>{#if why}<div class="small muted">{why}</div>{/if}</td>
											</tr>
										{/each}
									</tbody>
								</table>
							</div>
						{/if}
						{#each olds as d (d.name)}
							<div class="oldbox">
								<span><strong>{d.name} has old data:</strong> {d.old}. Not mounted, in no pool. It's wiped first.</span>
								<label><span>Type its serial (<span class="mono">{d.confirm}</span>) to wipe it</span><input class="mono" bind:value={wipe[d.name]} autocomplete="off" autocapitalize="none" spellcheck="false" /></label>
							</div>
						{/each}
						{#if planError}<p class="note err" style="margin-top: 12px">{planError}</p>{/if}
					</section>
				{:else}
					<section class="card stack" aria-labelledby="rv-h">
						<h2 id="rv-h" class="h2" style="margin: 0">Review</h2>
						<p class="note err"><strong>Erases {picked.map((d) => d.name).join(' and ')}.</strong> Nothing on the pool's other disks changes.</p>
						{#if planError}<p class="note err">{planError}</p>{/if}
						{#each plan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
						{#each plan?.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
						{#if plan}
							<details class="cmds" open>
								<summary class="small muted">What Packrat will run, and the files it changes (each backed up first)</summary>
								<pre class="mono code" class:stale={planning}>{plan.text}</pre>
								<div class="mono small muted" style="margin-top: 8px; overflow-wrap: anywhere">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
							</details>
						{/if}
						{#if readOnly}
							<p class="note info">Read-only mode: the plan is shown, but nothing is applied. Switch to managing from the banner at the top to add the disk.</p>
						{:else if !result?.ok}
							<label class="confirm"><span>Type <span class="mono">{info.name}</span> to add the disk</span><input class="mono" bind:value={typed} autocomplete="off" autocapitalize="none" spellcheck="false" /></label>
						{/if}
						{#if result}
							<div class="result" role="status">
								<strong style="color: {result.ok ? 'var(--ok)' : 'var(--er)'}">{result.ok ? 'Done.' : result.error ?? 'It stopped at a failure.'}</strong>
								{#each result.log as l, i (i)}<div class="mono small"><span style="color: {l.error ? 'var(--er)' : 'var(--ok)'}">{l.error ? '✗' : '✓'}</span> {l.op}{#if l.error}<div style="color: var(--er); margin-left: 16px">{l.error}{l.output ? ` · ${l.output}` : ''}</div>{/if}</div>{/each}
								{#if result.summary}<p class="note {result.ok ? 'info' : 'warn'}" style="margin-top: 8px">{result.summary}</p>{/if}
							</div>
						{/if}
						{#if job}
							<div class="result" role="status">
								<div class="row" style="gap: 8px"><strong>Job {job.id}: {job.progress_text || job.title}</strong><span class="pill {job.state === 'done' ? 'ok' : job.state === 'failed' ? 'err' : 'info'}">{job.state}</span></div>
								{#if job.progress >= 0 && job.state === 'running'}<div class="bar"><span style="flex: 0 0 {job.progress}%"></span></div>{/if}
								<p class="small muted" style="margin: 0">{job.state === 'done' ? job.result : job.state === 'failed' ? job.result : 'It keeps running if you leave this page; it’s on the Jobs page too.'} <a href="/jobs?job={job.id}">Jobs</a></p>
							</div>
						{/if}
					</section>
				{/if}

				{#if !result?.ok}
					<div class="actions">
						<button class="btn big" onclick={() => (step > 1 ? go(step - 1) : history.back())}>{step === 1 ? 'Cancel' : 'Back'}</button>
						{#if step === 1}
							<button class="primary big" disabled={!pur || !!pur.off} onclick={() => go(2)}>{pur?.count === 2 ? 'Pick the disks' : 'Pick the disk'}</button>
						{:else if step === 2}
							<button class="primary big" disabled={!plan || planning} onclick={() => go(3)}>{!enough ? `Pick ${pur.count} ${pur.count === 1 ? 'disk' : 'disks'}` : !wipeOk ? 'Type the serial to go on' : planning ? 'Checking…' : 'Review the plan'}</button>
						{:else}
							<button class="primary big" disabled={readOnly || !plan || applying || typed !== info.name} onclick={apply}>{applying ? 'Working…' : `Add ${picked.map((d) => d.name).join(' and ')} to ${info.name}`}</button>
						{/if}
					</div>
				{:else}
					<p class="small"><a href="/storage">Back to Storage</a></p>
				{/if}
			</div>

			<aside class="side">
				<section class="card stack" aria-labelledby="ba-h">
					<h2 id="ba-h" class="h2" style="margin: 0">Before and after</h2>
					{#if plan?.change?.length}
						<div class="ba"><span></span><span class="small muted">Now</span><span class="small muted">After</span>
							{#each plan.change as c (c.label)}<span class="muted">{c.label}</span><span>{c.before}</span><span class:up={c.before !== c.after}>{c.after}</span>{/each}
						</div>
					{:else}
						<p class="small muted" style="margin: 0">Pick the disk to see what changes.</p>
					{/if}
				</section>
				<section class="card stack" aria-labelledby="mb-h">
					<h2 id="mb-h" class="h2" style="margin: 0">Disks in <span class="mono">{info.name}</span></h2>
					<div class="boxes">
						{#each info.members as m, i (i)}<span class="box" class:par={/parity/.test(m.role)} title={m.device}>{m.group || m.role} · {m.disk || '?'}</span>{/each}
						{#each picked as d (d.name)}<span class="box new">{d.name} · {bytes(d.size_bytes)}</span>{/each}
					</div>
					{#if picked.length}<p class="small muted" style="margin: 0">Dashed: the disk being added.</p>{/if}
				</section>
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
	.bar { height: 8px; border-radius: 4px; background: var(--sb); display: flex; }
	.bar span { background: var(--ac); border-radius: 4px; }
	.actions { display: flex; gap: 8px; flex-wrap: wrap; }
	.big { flex: 1; min-height: 44px; }
	.primary { flex: 2; min-height: 44px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.55; cursor: not-allowed; }
	.ba { display: grid; grid-template-columns: max-content minmax(0, 1fr) minmax(0, 1fr); gap: 6px 12px; font-size: 13px; align-items: baseline; }
	.ba .up { font-weight: 600; color: var(--ok); }
	.boxes { display: flex; flex-wrap: wrap; gap: 6px; }
	.box { font-size: 11px; padding: 6px 8px; border-radius: 6px; background: var(--as); color: var(--at); }
	.box.par { background: var(--ws); color: var(--wn); }
	.box.new { background: transparent; border: 1.5px dashed var(--ac); color: var(--ac); }
	@media (max-width: 760px) {
		.side { order: -1; }
	}
</style>
