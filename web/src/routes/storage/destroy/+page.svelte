<script>
	// Destroy a pool (design: PoolDestroy.dc.html, approved 2026-12-06):
	// what will be lost and what uses the pool, the disks afterwards, the
	// review with the typed pool name, then the steps as they ran.
	import { page } from '$app/state';
	import { api } from '#lib/api.js';
	import { bytes, pct, healthClass, engineLabel, cap } from '#lib/format.js';

	const poolKey = $derived(page.url.searchParams.get('pool') ?? '');
	let pool = $state(null), plan = $state(null), error = $state(''), mode = $state('read-only');
	let wipe = $state(true), step = $state(1), typed = $state('');
	let applying = $state(false), result = $state(null);

	// The mode on its own: a pool that can't be looked up must never leave
	// the page thinking it's read-only.
	$effect(() => { api.authState().then((a) => { mode = a.mode; }).catch(() => {}); });
	// The pool for the side card, by the key given, else by name (a pool
	// can run under another name than Packrat recorded: md127 for "fast").
	async function loadPool(key, name, uuid) {
		pool = await api.pool(key).catch(async () => {
			const { pools } = await api.pools().catch(() => ({ pools: [] }));
			return pools.find((p) => p.id === key || p.name === key || (name && p.name === name) || (uuid && p.uuid === uuid)) ?? null;
		});
	}
	const planName = $derived(plan?.name ?? ''), planUUID = $derived(plan?.record?.uuid ?? '');
	$effect(() => { if (poolKey) loadPool(poolKey, planName, planUUID); });
	// the plan follows the wipe choice
	$effect(() => {
		if (!poolKey || step === 3) return;
		const w = wipe;
		api.planDestroy(poolKey, { wipe_disks: w })
			.then((p) => { if (w === wipe) { plan = p; error = ''; } })
			.catch((e) => { plan = null; error = e.message; });
	});
	$effect(() => {
		const on = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', on);
		return () => window.removeEventListener('packrat:mode', on);
	});
	const readOnly = $derived(mode === 'read-only');
	const name = $derived(plan?.name ?? pool?.name ?? poolKey);
	const engine = $derived(plan?.engine ?? pool?.engine ?? '');
	const n = $derived(plan?.disks?.length ?? 0);
	const disksWord = $derived(`${n} ${n === 1 ? 'disk' : 'disks'}`);

	const INTRO = {
		zfs: (x) => `${x} and everything in it are deleted: every dataset, zvol and snapshot. Its ${disksWord} come back as free disks.`,
		mdadm: (x) => `The ${x} array is stopped and taken apart, and the filesystem on it is lost. Its ${disksWord} come back as free disks.`,
		snapraid: (x) => `The ${x} pool is taken apart: the mergerfs mount, the SnapRAID array and its parity. Its ${disksWord} come back as free disks.`,
		btrfs: (x) => `${x} and everything in it are deleted: every subvolume and snapshot. Its ${disksWord} come back as free disks.`
	};
	const WIPE_ON = {
		zfs: 'Clears the ZFS labels and partition tables, so the pool builder offers the disks without asking for their serials.',
		mdadm: 'Zeroes the mdadm superblocks and clears the partition tables, so the pool builder offers the disks without asking for their serials.',
		snapraid: 'Clears the filesystems and partition tables on every disk, so the pool builder offers them without asking for their serials. The files on the data disks are lost.',
		btrfs: 'Clears the Btrfs signatures and partition tables, so the pool builder offers the disks without asking for their serials.'
	};
	const WIPE_OFF = {
		zfs: 'Only destroys the pool. The disks keep their ZFS labels; until something overwrites them, zpool import -D could still bring the pool back.',
		mdadm: 'Only stops the array and removes it from the system. The superblocks stay: the array shows under Import and could be assembled again, and the pool builder doesn’t offer its disks until they’re wiped.',
		snapraid: 'Only takes the pool apart. Each data disk stays a plain disk with its files; the parity disks are left as they are.',
		btrfs: 'Only unmounts the pool and removes it from the system. The disks keep the Btrfs filesystem: it shows under Import and could be mounted again, and the pool builder doesn’t offer its disks until they’re wiped.'
	};
	// unwiped disks of an mdadm array or a Btrfs filesystem still hold it whole
	const keepsPool = $derived(engine === 'mdadm' || engine === 'btrfs');
	const KIND = { share: 'Share', stack: 'Stack', snapshots: 'Snapshots', backup: 'Backup', sync: 'Sync job', maintenance: 'Maintenance', open: 'Open now' };
	const used = $derived(plan?.lost?.find((l) => l.label === 'Data')?.value);
	const lostHead = $derived(engine === 'snapraid' && !wipe ? 'The pooled view and the parity, with no way to get them back.' : `${used ?? 'Its data'}, with no way to get it back.`);
	const lostText = $derived(engine === 'snapraid' && !wipe ? 'With wipe off, each data disk keeps its own files; only the mergerfs pool and the parity are gone.' : 'Copies elsewhere (a restic repository on another server, another NAS) aren’t touched.');
	// the files the plan changes, as the review lists them
	const files = $derived(!plan ? [] : plan.ops.filter((o) => o.kind === 'file' || o.kind === 'settings' || o.kind === 'config').map((o) => `${o.path}: ${o.why.charAt(0).toLowerCase()}${o.why.slice(1)}`));

	async function apply() {
		if (!plan || typed !== name) return;
		applying = true; result = null;
		try {
			result = await api.applyDestroy(poolKey, { wipe_disks: wipe, confirm: typed, revision: plan.revision });
			step = 3;
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		applying = false;
		window.scrollTo?.({ top: 0 });
	}
	function go(s) { step = s; typed = ''; result = null; window.scrollTo?.({ top: 0 }); }
	const STEPS = ['What’s lost', 'Review', 'Destroying'];
</script>

<div class="page">
	<header>
		<p class="small"><a href="/storage">← Pools &amp; disks</a></p>
		<h1>Destroy <span class="mono">{name}</span></h1>
		{#if plan && INTRO[engine]}<p class="muted" style="margin: 6px 0 0">{INTRO[engine](name)}</p>{/if}
	</header>
	{#if error && step !== 3}<div class="banner err" role="alert">{error}</div>{/if}

	{#if plan || step === 3}
		<ol class="steps" aria-label="Steps">
			{#each STEPS as s, i (i)}<li class:on={step === i + 1} class:done={step > i + 1} aria-current={step === i + 1 ? 'step' : undefined}>{i + 1} · {s}{step > i + 1 ? ' ✓' : ''}</li>{/each}
		</ol>
		<div class="cols">
			<div class="main">
				{#if step === 1 && plan}
					<section class="card stack" aria-labelledby="lost-h">
						<h2 id="lost-h" class="h2">What will be lost</h2>
						<p class="note err"><strong>{lostHead}</strong> {lostText}</p>
						<dl class="dl">{#each plan.lost as l (l.label)}<dt>{l.label}</dt><dd>{l.value}</dd>{/each}</dl>
					</section>

					<section class="card stack" style="gap: 4px" aria-labelledby="use-h">
						<h2 id="use-h" class="h2">What uses <span class="mono">{name}</span></h2>
						<p class="small muted" style="margin: 0 0 8px; line-height: 1.45">The plan stops and removes each of these first, so nothing is left pointing at a pool that's gone. Everything is listed again, with every file change, before you confirm.</p>
						{#each plan.uses as u, i (i)}
							<div class="use">
								<span class="kind">{KIND[u.kind] ?? u.kind}</span>
								<div class="what"><strong>{u.name}</strong>{#if u.detail}<span class="small muted">{u.detail}</span>{/if}</div>
								<span class="small t2 act">{u.action}</span>
							</div>
						{:else}
							<p class="small muted use" style="margin: 0">Nothing Packrat knows of uses it.</p>
						{/each}
						{#if plan.blocked}
							<p class="note err" role="alert" style="margin-top: 8px"><strong>{name} can't be destroyed now.</strong> {plan.blocked}</p>
						{:else}
							<p class="note warn" style="margin-top: 8px">A program outside Packrat that opens files on {name} before it's destroyed makes the destroy stop with “busy”, before anything is deleted.</p>
						{/if}
					</section>

					<section class="card stack" aria-labelledby="disk-h">
						<h2 id="disk-h" class="h2">The disks afterwards</h2>
						<label class="wipe">
							<input type="checkbox" bind:checked={wipe} />
							<span><strong>Wipe the disks so they're free for a new pool</strong><span class="small muted">{wipe ? WIPE_ON[engine] : WIPE_OFF[engine]}</span></span>
						</label>
					</section>
				{:else if step === 2 && plan}
					<section class="card stack" aria-labelledby="rv-h">
						<h2 id="rv-h" class="h2">Review</h2>
						<p class="note err"><strong>This can't be undone.</strong> {wipe ? `${name} and its data are destroyed, and its ${disksWord} are wiped.` : `${name} is taken off the system, and Packrat forgets it.`}</p>
						{#each plan.notes ?? [] as x, i (i)}<p class="note info">{x}</p>{/each}
						{#each plan.warnings ?? [] as x, i (i)}<p class="note err">{x}</p>{/each}
						<div>
							<div class="small muted" style="margin-bottom: 6px">What Packrat will run</div>
							<pre class="mono code">{plan.text}</pre>
							<div class="mono small muted" style="margin-top: 8px; overflow-wrap: anywhere">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
						</div>
						{#if files.length}
							<div>
								<div class="small muted" style="margin-bottom: 6px">Files Packrat will change (edited system files are backed up first in <span class="mono">/etc/packrat/backup</span>)</div>
								<ul class="mono files">{#each files as f, i (i)}<li>{f}</li>{/each}</ul>
							</div>
						{/if}
						{#if readOnly}
							<p class="note info">Read-only mode: the plan is shown, but nothing is applied. Switch to managing from the banner at the top to destroy the pool.</p>
						{:else}
							<label class="confirm"><span>Type <span class="mono">{name}</span> to destroy it</span><input class="mono" bind:value={typed} autocomplete="off" autocapitalize="none" spellcheck="false" /></label>
						{/if}
						{#if result && !result.ok}
							<div class="note err" role="alert"><strong>{result.error ?? 'It stopped at a failure.'}</strong>{#if result.summary}<div>{result.summary}</div>{/if}</div>
						{/if}
					</section>
				{:else if step === 3 && result}
					<section class="card stack" aria-labelledby="run-h">
						<div class="row" style="gap: 10px"><h2 id="run-h" class="h2">{result.ok ? `${name} is destroyed` : `Destroying ${name} stopped`}</h2>
							<span class="pill {result.ok ? 'ok' : 'err'}">{result.ok ? 'Done' : 'Stopped'}</span></div>
						<ol class="items">
							{#each result.log as l, i (i)}
								<li class:bad={l.error}><span class="mark">{l.error ? '✕' : '✓'}</span><span><span class="mono">{l.op}</span>{#if l.error}<span class="small" style="display: block">{l.output || l.error}</span>{/if}</span></li>
							{/each}
						</ol>
						{#if !result.ok}<p class="note err" role="alert">{result.summary}</p>{/if}
					</section>
					{#if result.ok}
						<section class="card stack" aria-labelledby="after-h">
							<h2 id="after-h" class="h2">When it's done</h2>
							<p class="small t2" style="margin: 0; line-height: 1.5">{wipe ? `${name} is gone. Its ${disksWord} are blank and in no pool: the pool builder offers them right away. Copies of the system files it changed are in /etc/packrat/backup.` : keepsPool ? `${name} is gone from the system and from Packrat, but its ${disksWord} still hold it: it shows under Import and could come back. To use the disks for something else, import it and destroy it with wipe on.` : `${name} is gone from the system and from Packrat. Its ${disksWord} are in no pool; they keep their old labels, so the pool builder asks you to type each serial before it erases one.`}</p>
							<div class="row" style="gap: 8px"><a class="btn linkbtn" href="/storage/new">New pool…</a><a class="btn linkbtn" href="/storage">Back to Pools &amp; disks</a></div>
						</section>
					{/if}
				{/if}

				{#if step < 3 && plan}
					<div class="actions">
						<button class="btn big" onclick={() => (step > 1 ? go(step - 1) : history.back())}>{step === 1 ? 'Cancel' : 'Back'}</button>
						{#if step === 1}
							<button class="primary big2" disabled={!!plan.blocked} onclick={() => go(2)}>{plan.blocked ? `${name} can't be destroyed now` : 'Review the plan'}</button>
						{:else}
							<button class="primary big2 danger-btn" disabled={readOnly || applying || typed !== name} onclick={apply}>{applying ? 'Working…' : `Destroy ${name}`}</button>
						{/if}
					</div>
				{/if}
			</div>

			<aside class="side">
				{#if pool}
					<section class="card stack" aria-labelledby="pl-h">
						<div class="row" style="gap: 8px"><h2 id="pl-h" class="h2 mono">{name}</h2>{#if step < 3}<span class="pill {healthClass(pool.health)}">{cap(pool.health)}</span>{/if}<span class="tag">{engineLabel(pool.engine)}</span></div>
						<dl class="dl">
							{#if pool.name !== name}<dt>Runs as</dt><dd class="mono">{pool.name}</dd>{/if}
							<dt>Layout</dt><dd>{pool.layout}</dd>
							{#if pool.mountpoint}<dt>Mounted at</dt><dd class="mono">{pool.mountpoint}</dd>{/if}
							{#if pool.size_bytes}<dt>Used</dt><dd>{bytes(pool.used_bytes)} of {bytes(pool.size_bytes)}</dd>{/if}
						</dl>
						{#if pool.size_bytes}<div class="bar" aria-label="Used of usable"><span style="flex: 0 0 {pct(pool.used_bytes, pool.size_bytes)}%"></span></div>{/if}
					</section>
				{/if}
				{#if plan?.disks?.length}
					<section class="card stack" style="gap: 8px" aria-labelledby="dk-h">
						<h2 id="dk-h" class="h2">Its disks</h2>
						{#each plan.disks as d (d.name)}
							<div class="disk">
								<a class="mono" href="/storage/disks/{encodeURIComponent(d.name)}">{d.name}</a>
								<span class="t2">{d.model || 'disk'}{d.role ? ` · ${d.role}` : ''}</span>
								<span class="small" class:okc={wipe}>{wipe ? (d.whole ? 'Free, blank' : 'Its partitions wiped') : keepsPool ? 'Still holds the old pool' : 'Free, old labels'}</span>
							</div>
						{/each}
					</section>
				{/if}
				{#if step < 3}
					<section class="card stack" style="gap: 8px" aria-labelledby="ot-h">
						<h2 id="ot-h" class="h2">Not what you meant?</h2>
						<p class="small t2" style="margin: 0; line-height: 1.5"><a href="/storage/import">Stop managing</a> takes <span class="mono">{name}</span> out of Packrat and leaves the pool, its data and its shares exactly as they are.</p>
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
	.h2 { margin: 0; font-size: 16px; font-weight: 600; }
	.t2 { color: var(--t2); }
	.use { display: flex; gap: 12px; align-items: flex-start; flex-wrap: wrap; padding: 10px 0; border-top: 1px solid var(--bd); }
	.use .kind { flex: 0 0 96px; font-size: 12px; font-weight: 500; color: var(--t2); padding-top: 2px; }
	.use .what { flex: 1 1 260px; min-width: 0; display: flex; flex-direction: column; gap: 3px; line-height: 1.45; }
	.use .what strong { font-weight: 600; }
	.use .act { flex: 0 1 220px; line-height: 1.45; }
	.wipe { display: flex; gap: 12px; align-items: flex-start; cursor: pointer; }
	.wipe input { width: 20px; height: 20px; margin: 2px 0 0; flex: none; accent-color: var(--ac); }
	.wipe > span { display: flex; flex-direction: column; gap: 3px; line-height: 1.45; }
	.wipe strong { font-weight: 600; }
	.linkbtn { display: inline-flex; align-items: center; text-decoration: none; min-height: 44px; }
	.confirm { display: flex; flex-direction: column; gap: 6px; font-weight: 500; font-size: 13px; }
	.confirm input { min-height: 40px; max-width: 360px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.files { margin: 0; padding: 0 0 0 18px; font-size: 12px; line-height: 1.7; color: var(--t2); overflow-wrap: anywhere; }
	.bar { height: 10px; border-radius: 6px; background: var(--sb); display: flex; }
	.bar span { background: var(--ac); border-radius: 6px; }
	.items { margin: 0; padding: 0; list-style: none; display: flex; flex-direction: column; gap: 8px; font-size: 13px; }
	.items li { display: flex; gap: 10px; align-items: baseline; overflow-wrap: anywhere; min-width: 0; }
	.items .mark { width: 14px; flex: none; font-weight: 700; color: var(--ok); }
	.items li.bad, .items li.bad .mark { color: var(--er); }
	.disk { display: flex; gap: 10px; align-items: baseline; flex-wrap: wrap; padding: 6px 0; border-top: 1px solid var(--bd); font-size: 13px; }
	.disk .mono { min-width: 40px; font-weight: 500; }
	.disk .t2 { flex: 1 1 140px; }
	.disk .small { color: var(--mu); }
	.disk .okc { color: var(--ok); }
	.actions { display: flex; gap: 8px; flex-wrap: wrap; }
	.big { flex: 1; min-height: 44px; }
	.big2 { flex: 2; min-height: 44px; }
	.primary { border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.55; cursor: not-allowed; }
	.danger-btn { background: var(--er); color: var(--bg); }
	.dl { margin: 0; display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 6px 14px; font-size: 13px; }
	.dl dt { color: var(--mu); }
	.dl dd { margin: 0; }
	@media (max-width: 760px) {
		.side { order: -1; }
	}
</style>
