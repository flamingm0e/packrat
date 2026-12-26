<script>
	// Remove a disk from a Btrfs pool (design: DiskRemove.dc.html, approved
	// 2026-12-06): check, review with the typed disk name, then the data
	// moves off as a job.
	import { page } from '$app/state';
	import { api } from '#lib/api.js';
	import { bytes, smartState } from '#lib/format.js';

	const poolKey = $derived(page.url.searchParams.get('pool') ?? '');
	const diskKey = $derived(page.url.searchParams.get('disk') ?? '');
	let info = $state(null), disk = $state(null), error = $state(''), mode = $state('read-only');
	let step = $state(1), plan = $state(null), planError = $state(''), typed = $state('');
	let applying = $state(false), result = $state(null), job = $state(null);
	let led = $state(''), ledOn = $state(false);

	async function load() {
		try {
			const [ri, a] = await Promise.all([api.removeInfo(poolKey, diskKey), api.authState()]);
			info = ri; mode = a.mode; error = '';
			if (ri.old.disk) disk = await api.disk(ri.old.disk).catch(() => null);
		} catch (e) { error = e.message; }
	}
	$effect(() => { if (poolKey && diskKey) load(); });
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});
	const readOnly = $derived(mode === 'read-only');
	const name = $derived(info ? info.old.disk || info.old.device : diskKey);
	const st = $derived(smartState(disk?.smart));

	// the plan, once the checks pass and the review is open
	$effect(() => {
		if (step < 2 || !info?.ok) { plan = null; return; }
		api.planPoolDisks({ action: 'remove-disk', pool: info.pool, old: name })
			.then((p) => { plan = p; planError = ''; })
			.catch((e) => { plan = null; planError = e.message; });
	});
	async function apply() {
		if (!plan || typed !== name) return;
		applying = true; result = null;
		try {
			result = await api.applyPoolDisks({ action: 'remove-disk', pool: info.pool, old: name, revision: plan.revision });
			if (result.ok) { step = 3; if (result.plan.job_id) follow(result.plan.job_id); }
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		applying = false;
	}
	async function follow(id) {
		job = await api.job(id).catch(() => job);
		if (job && (job.state === 'running' || job.state === 'waiting')) setTimeout(() => follow(id), 3000);
	}
	async function locate() {
		try { led = (await api.locateDisk(info.old.disk, !ledOn)).message; ledOn = !ledOn; }
		catch (e) { led = e.message; }
	}
	function go(s) { step = s; typed = ''; window.scrollTo?.({ top: 0 }); }
	const STEPS = ['Check', 'Review', 'Moving data'];
	const sizes = (l) => `${l.length} · ${l.map(bytes).join(' + ')}`;
	const survives = (copies, n) => (copies <= 1 ? 'no disk failing' : n < copies ? '—' : `any ${copies - 1} ${copies - 1 === 1 ? 'disk' : 'disks'}`);
	const after = $derived(!info ? [] : [
		['Disks', sizes(info.disk_sizes), info.checks[0].ok ? sizes(info.after_sizes) : '—'],
		['Profile', info.data, info.checks[0].ok ? info.data : 'not possible'],
		['Usable', `about ${bytes(info.usable_bytes)}`, info.checks[0].ok ? `about ${bytes(info.usable_after_bytes)}` : '—'],
		['Survives', survives(info.copies, info.disk_sizes.length), info.checks[0].ok ? survives(info.copies, info.after_sizes.length) : '—']
	]);
	const pct = $derived(!info || !info.checks[0].ok || !info.usable_after_bytes ? 100 : Math.min(100, Math.round((info.used_bytes / info.usable_after_bytes) * 100)));
	const done = $derived(job?.state === 'done');
</script>

<div class="page">
	<header>
		<p class="small"><a href="/storage/disks/{encodeURIComponent(diskKey)}">← Disk {diskKey}</a></p>
		<h1>Remove <span class="mono">{name}</span>{#if info}{' from '}<span class="mono">{info.name}</span>{/if}</h1>
		{#if info}<p class="muted" style="margin: 6px 0 0">{name} is one of the {info.disk_sizes.length} disks of {info.name} (Btrfs {info.data}). Btrfs moves its data onto the other disks, then lets it go. No new disk is needed.</p>{/if}
	</header>
	{#if error}<div class="banner err" role="alert">{error}</div>{/if}

	{#if info}
		<ol class="steps" aria-label="Steps">
			{#each STEPS as s, i (i)}<li class:on={step === i + 1} class:done={step > i + 1} aria-current={step === i + 1 ? 'step' : undefined}>{i + 1} · {s}{step > i + 1 ? ' ✓' : ''}</li>{/each}
		</ol>
		<div class="cols">
			<div class="main">
				{#if step === 1}
					<section class="card stack" aria-labelledby="ck-h">
						<h2 id="ck-h" class="h2" style="margin: 0">Can {info.name} do without {name}?</h2>
						{#each info.checks as c, i (i)}
							<div class="check"><span class="mark" class:bad={!c.ok}>{c.ok ? '✓' : '✕'}</span><div><strong>{c.title}</strong><span class="small muted">{c.text}</span></div></div>
						{/each}
						{#if !info.ok}
							<div class="note err stack" style="gap: 10px">
								<span><strong>{name} can't be removed now.</strong> {info.refused}</span>
								<div class="row" style="gap: 8px">
									<a class="btn linkbtn" href="/storage/add?pool={encodeURIComponent(info.pool)}">Add a disk to {info.name}…</a>
									<a class="btn linkbtn" href="/storage/replace?pool={encodeURIComponent(info.pool)}&disk={encodeURIComponent(name)}">Replace {name} instead…</a>
								</div>
							</div>
						{/if}
					</section>
				{:else if step === 2}
					<section class="card stack" aria-labelledby="rv-h">
						<h2 id="rv-h" class="h2" style="margin: 0">Review</h2>
						{#if planError}<p class="note err">{planError}</p>{/if}
						<p class="note warn">Moving {bytes(info.on_disk_bytes)} takes a while (hours for terabytes). {info.name} stays usable, but slower. Scrubs and other disk jobs on {info.name} wait until it ends.</p>
						{#each plan?.notes ?? [] as n, i (i)}<p class="note info">{n}</p>{/each}
						{#if plan}
							<div>
								<div class="small muted" style="margin-bottom: 6px">What Packrat will run</div>
								<pre class="mono code">{plan.text}</pre>
								<div class="mono small muted" style="margin-top: 8px; overflow-wrap: anywhere">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
							</div>
						{/if}
						{#if readOnly}
							<p class="note info">Read-only mode: the plan is shown, but nothing is applied. Switch to managing from the banner at the top to remove the disk.</p>
						{:else}
							<label class="confirm"><span>Type <span class="mono">{name}</span> to take it out of {info.name}</span><input class="mono" bind:value={typed} autocomplete="off" autocapitalize="none" spellcheck="false" /></label>
						{/if}
						{#if result && !result.ok}
							<div class="note err" role="alert"><strong>{result.error ?? 'It stopped at a failure.'}</strong>{#if result.summary}<div>{result.summary}</div>{/if}</div>
						{/if}
					</section>
				{:else}
					<section class="card stack" aria-labelledby="run-h">
						<div class="row" style="gap: 10px"><h2 id="run-h" class="h2" style="margin: 0">{done ? `${name} is out of ${info.name}` : `Moving the data off ${name}`}</h2>
							<span class="pill {job?.state === 'failed' ? 'err' : 'ok'}">{done ? 'Done' : job?.state === 'failed' ? 'Failed' : 'Protected'}</span></div>
						{#if job}
							<div class="row" style="align-items: baseline; gap: 10px"><span class="bignum">{done ? 100 : Math.max(0, Math.round(job.progress))}%</span><span class="muted">{(job.progress_text ?? '').split(' · ').slice(2).join(' · ')}{job.eta ? ` · about ${job.eta.replace(' to go', '')} left` : ''}</span></div>
							<div class="bar" role="progressbar" aria-valuenow={done ? 100 : Math.max(0, Math.round(job.progress))} aria-valuemin="0" aria-valuemax="100"><span style="flex: 0 0 {done ? 100 : Math.max(0, job.progress)}%"></span></div>
							<ol class="items">
								<li class="done"><span class="mark">✓</span>Checked: {info.after_sizes.length} disks left, the data fits</li>
								<li class={done ? 'done' : 'now'}><span class="mark">{done ? '✓' : '●'}</span>Moving {name}'s data onto the other disks (btrfs device remove)</li>
								<li class={done ? 'done' : 'todo'}><span class="mark">{done ? '✓' : '○'}</span>{name} leaves {info.name}; the system sees it as free</li>
							</ol>
							{#if job.state === 'failed'}<p class="note err">{job.result} See the job's log on the <a href="/jobs?job={job.id}">Jobs</a> page.</p>{/if}
						{/if}
						{#if !done}<p class="note info">You can close this page: the job keeps running{job ? `, it's on the Jobs page as job ${job.id},` : ''} and Packrat sends an alert when it ends. {info.name} keeps its copies the whole time. Don't pull {name} until then.</p>{/if}
					</section>
					<section class="card stack" aria-labelledby="after-h">
						<h2 id="after-h" class="h2" style="margin: 0">When it's done</h2>
						<p class="small t2" style="margin: 0; line-height: 1.5">{name}{disk ? ` (${disk.model || 'disk'}, serial ${disk.serial || 'unknown'})` : ''} is blank and in no pool. Pull it, or use it for a new pool: the pool builder offers it after you type its serial.</p>
						{#if info.old.disk}<div class="row"><button class="btn" onclick={locate}>{ledOn ? 'Stop blinking' : 'Blink its bay LED'}</button></div>{/if}
						{#if led}<p class="small muted" style="margin: 0">{led}</p>{/if}
					</section>
					<p class="small"><a href="/storage">Back to Storage</a></p>
				{/if}

				{#if step < 3}
					<div class="actions">
						<button class="btn big" onclick={() => (step > 1 ? go(step - 1) : history.back())}>{step === 1 ? 'Cancel' : 'Back'}</button>
						{#if step === 1}
							<button class="primary big2" disabled={!info.ok} onclick={() => go(2)}>{info.ok ? 'Review the plan' : `${name} can't be removed now`}</button>
						{:else}
							<button class="primary big2 danger-btn" disabled={readOnly || !plan || applying || typed !== name} onclick={apply}>{applying ? 'Working…' : `Remove ${name} from ${info.name}`}</button>
						{/if}
					</div>
				{/if}
			</div>

			<aside class="side">
				<section class="card stack" aria-labelledby="od-h">
					<div class="row" style="gap: 8px"><h2 id="od-h" class="h2 mono" style="margin: 0">{name}</h2>{#if disk}<span class="pill {st.cls}">{st.label}</span>{/if}</div>
					<dl class="dl">
						{#if disk}<dt>Model</dt><dd>{disk.model || '—'} · {bytes(disk.size_bytes)}</dd><dt>Serial</dt><dd class="mono">{disk.serial || '—'}</dd><dt>Where</dt><dd class="mono" style="overflow-wrap: anywhere">{disk.by_id}</dd>{/if}
						<dt>In {info.name}</dt><dd>device {info.devid || '?'} · {bytes(info.on_disk_bytes)} of data on it</dd>
					</dl>
					{#if info.old.disk}<a class="small" href="/storage/disks/{encodeURIComponent(info.old.disk)}">SMART details</a>{/if}
				</section>
				<section class="card stack" aria-labelledby="ps-h">
					<h2 id="ps-h" class="h2" style="margin: 0"><span class="mono">{info.name}</span> afterwards</h2>
					<dl class="cmp">
						<dt></dt><dd class="small muted">Now</dd><dd class="small muted">Without {name}</dd>
						{#each after as [k, now, then] (k)}<dt>{k}</dt><dd>{now}</dd><dd class:chg={then !== now && then !== '—'} class:bad={then === 'not possible'}>{then}</dd>{/each}
					</dl>
					<div class="bar" aria-label="Used of usable, without {name}"><span style="flex: 0 0 {pct}%; background: {pct >= 95 ? 'var(--er)' : pct >= 80 ? 'var(--wn)' : 'var(--ac)'}"></span></div>
					<span class="small muted">{info.checks[0].ok ? `${bytes(info.used_bytes)} used of about ${bytes(info.usable_after_bytes)}: ${pct}% full without ${name}` : `${info.data} can't run on ${info.after_sizes.length} ${info.after_sizes.length === 1 ? 'disk' : 'disks'}`}</span>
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
	.check { display: flex; gap: 12px; align-items: flex-start; padding: 10px 0; border-top: 1px solid var(--bd); }
	.check > div { display: flex; flex-direction: column; gap: 3px; line-height: 1.45; }
	.check strong { font-weight: 600; }
	.mark { width: 16px; flex: none; font-weight: 700; color: var(--ok); }
	.mark.bad { color: var(--er); }
	.linkbtn { display: inline-flex; align-items: center; text-decoration: none; }
	.t2 { color: var(--t2); }
	.confirm { display: flex; flex-direction: column; gap: 6px; font-weight: 500; font-size: 13px; }
	.confirm input { min-height: 40px; max-width: 360px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	.note { margin: 0; padding: 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.bignum { font-size: 32px; font-weight: 700; letter-spacing: -0.02em; }
	.bar { height: 10px; border-radius: 6px; background: var(--sb); display: flex; }
	.bar span { background: var(--ac); border-radius: 6px; }
	.items { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 8px; font-size: 13px; }
	.items li { display: flex; gap: 10px; align-items: baseline; }
	.items .mark { width: 14px; }
	.items .now { font-weight: 600; }
	.items .now .mark { color: var(--ac); }
	.items .todo, .items .todo .mark { color: var(--mu); }
	.actions { display: flex; gap: 8px; flex-wrap: wrap; }
	.big { flex: 1; min-height: 44px; }
	.big2 { flex: 2; min-height: 44px; }
	.primary { border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.55; cursor: not-allowed; }
	.danger-btn { background: var(--er); color: var(--bg); }
	.dl { margin: 0; display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 6px 14px; font-size: 13px; }
	.dl dt { color: var(--mu); }
	.dl dd { margin: 0; }
	.cmp { margin: 0; display: grid; grid-template-columns: max-content minmax(0, 1fr) minmax(0, 1fr); gap: 6px 14px; font-size: 13px; }
	.cmp dt { color: var(--mu); }
	.cmp dd { margin: 0; }
	.cmp .chg { font-weight: 600; }
	.cmp .bad { color: var(--er); }
	@media (max-width: 760px) {
		.side { order: -1; }
	}
</style>
