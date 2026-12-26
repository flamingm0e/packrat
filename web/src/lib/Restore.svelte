<script>
	// Restore from a backup (design: nas-recovery/Restore.dc.html, approved
	// 2026-12-25): where the backup is, what comes back, the run, the
	// result. In first-run setup, and for an admin from System.
	import { onMount, onDestroy } from 'svelte';
	import { api } from './api.js';
	import { bytes, engineLabel } from './format.js';
	import { pill, summary, commands, request } from './recovery.js';

	let { step = $bindable('connect'), onback, onopen, fresh = false, signedIn = false } = $props();

	const KINDS = [['local', 'Pool here'], ['rest', 'REST server'], ['s3', 'S3'], ['b2', 'B2'], ['rclone', 'rclone']];
	let st = $state(null), error = $state(''), busy = $state(''), timer, gone = false;
	let f = $state({ kind: 'rest', url: '', own: false, pem: '', keyId: '', key: '', endpoint: '', bucket: '', prefix: '', region: '', conf: '', path: '', pool: '', oldOff: false, password: '' });
	let pools = $state(null), needs = $state(null), installing = $state(null), found = $state(null), pick = $state('');
	let choices = $state({ leave_out: [], answers: {} }), review = $state(null), show = $state(false), jobId = $state(0);
	let oldGone = $state(false), said = $state([]);

	const readOnly = $derived(st?.mode === 'read-only');
	const picked = $derived(pools?.find((p) => p.id === f.pool));
	const ready = $derived(!!f.password && (f.kind === 'local' ? !!f.pool && (!picked?.other_system || f.oldOff) : f.kind === 'rest' ? !!f.url.trim() : f.kind === 'rclone' ? !!f.conf.trim() : !!f.bucket.trim() && !!f.keyId.trim() && !!f.key));
	const when = (t) => {
		const d = new Date(t), days = Math.round((new Date().setHours(0, 0, 0, 0) - new Date(d).setHours(0, 0, 0, 0)) / 86400000);
		const hm = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
		return days === 0 ? `Today ${hm}` : days === 1 ? `Yesterday ${hm}` : `${d.toLocaleDateString([], { month: 'short', day: 'numeric', year: 'numeric' })}, ${hm}`;
	};

	async function act(what, fn) {
		busy = what; error = '';
		try { return await fn(); } catch (e) { error = e.message; } finally { busy = ''; }
	}

	onMount(async () => {
		await act('load', async () => { st = await api.recovery(); });
		const p = st?.progress;
		if (p && !p.over) return follow(p.job);
		if (st && (!fresh || st.waiting.length) && (p || st.paused.length || st.off.length)) { step = 'done'; return; }
		if (p) await act('load', async () => { await api.recoveryForget(); st = await api.recovery(); });
		if (st?.loaded) return toReview();
		pickKind(f.kind);
	});
	onDestroy(() => { gone = true; clearTimeout(timer); });

	async function pickKind(k) {
		f.kind = k; found = null; error = ''; needs = null;
		await act('needs', async () => {
			if (k === 'local') pools = (await api.recoveryPools()).pools;
			needs = await api.recoveryTools(k);
		});
	}
	const reset = () => { found = null; };

	async function install() {
		await act('install', async () => {
			const j = await api.recoveryInstall({ kind: f.kind, revision: needs.plan.revision, managing: true });
			installing = j;
			await jobEnd(j.id, (x) => (installing = x));
			st = await api.recovery();
			if (installing.outcome !== 'ok') throw new Error(`The install didn’t work: ${installing.result || installing.outcome || installing.state}`);
		});
		const failed = error;
		installing = null;
		await pickKind(f.kind);
		error = failed;
	}
	// jobEnd waits for a job, telling how it goes.
	async function jobEnd(id, tell) {
		while (!gone) {
			const j = await api.job(id);
			tell(j);
			if (!['waiting', 'running'].includes(j.state)) return;
			await new Promise((r) => { timer = setTimeout(r, 2000); });
		}
	}

	async function look() {
		await act('find', async () => {
			found = (await api.recoveryFind(request(f))).backups;
			pick = found[0]?.id ?? '';
			if (!found.length) error = 'There’s no settings backup in that repository.';
		});
	}
	async function toReview() {
		await act('review', async () => {
			if (found) {
				await api.recoveryLoad(pick);
				f.password = f.key = f.conf = '';
				choices = { leave_out: [], answers: {} };
				st = await api.recovery();
			}
			review = await api.recoveryReview(choices);
			step = 'review';
		});
	}
	async function choose(fn) {
		fn();
		await act('review', async () => { review = await api.recoveryReview(choices); });
	}
	const leave = (k) => choose(() => { choices.leave_out = choices.leave_out.includes(k) ? choices.leave_out.filter((x) => x !== k) : [...choices.leave_out, k]; });

	async function start() {
		await act('start', async () => {
			try {
				const j = await api.recoveryStart({ choices, revision: review.revision, managing: true });
				follow(j.id);
			} catch (e) {
				if (e.code !== 'plan_changed') throw e;
				review = await api.recoveryReview(choices);
				throw new Error('What the restore would do changed since you reviewed it, so nothing was run. This is how it is now: check it, then restore again.');
			}
		});
	}
	async function again() {
		await act('start', async () => { follow((await api.recoveryAgain()).id); });
	}
	async function follow(id) {
		jobId = id; step = 'running'; clearTimeout(timer);
		while (!gone && step === 'running') {
			try { st = await api.recovery(); error = ''; } catch (e) { error = `Packrat doesn’t answer (${e.message}). The restore goes on; trying again…`; }
			if (st?.progress?.over && st.progress.job === id) return;
			await new Promise((r) => { timer = setTimeout(r, 1500); });
		}
	}

	async function did(what, fn) {
		await act(what, async () => {
			const r = await fn();
			said = [...said, ...r.done];
			st = await api.recovery();
			if (r.problems.length) error = r.problems.join('\n');
		});
	}
	const resume = (p) => did(`resume ${p.kind} ${p.name}`, () => api.recoveryResume([{ kind: p.kind, name: p.name }]));
	const resumeAll = () => did('resume', () => api.recoveryResume([]));
	const turnOn = () => did('on', () => api.recoveryTurnOn());
	async function leaveBackup() {
		await act('forget', async () => { await api.recoveryForget(); st = await api.recovery(); review = null; found = null; });
		step = 'connect'; pickKind(f.kind);
	}
	async function open() {
		await act('finish', () => api.recoveryFinish());
		onopen?.();
	}

	const ports = $derived((st?.network ?? []).filter((p) => p.address));
	const missing = $derived((st?.waiting ?? []).filter((i) => i.state === 'missing'));
	const waiting = $derived((st?.waiting ?? []).filter((i) => i.state === 'waits'));
</script>

{#if step === 'connect'}
	<div class="small muted kick">Restore · 1 of 3</div>
	<h1 id="step-h">Where is the backup?</h1>
	<p class="lede">Everything asked here is on your recovery sheet.</p>
	<div class="seg" role="group" aria-label="Kind" style="align-self: flex-start; flex-wrap: wrap">
		{#each KINDS as [k, l] (k)}<button aria-pressed={f.kind === k} disabled={!!busy && busy !== 'needs'} onclick={() => pickKind(k)}>{l}</button>{/each}
	</div>
	{#if error}<p class="note err pre" role="alert">{error}</p>{/if}

	{#if installing}
		<p class="note info" role="status">Installing: {installing.progress_text || installing.state}. This can take a few minutes.</p>
	{:else if needs?.missing.length}
		<div class="note warn">
			<strong>Install these first</strong>
			<ul>{#each needs.missing as m (m.key)}<li>{m.name}, {m.why}</li>{/each}</ul>
			{#if needs.plan}Packrat installs only these now{readOnly ? ', and switches from read-only to managing for it' : ''}. Everything else waits for your review.{:else}{needs.cannot}{/if}
		</div>
		{#if needs.plan}
			{#each needs.plan.warnings ?? [] as w, i (i)}<p class="note">{w}</p>{/each}
			<pre class="code mono">{needs.plan.commands.join('\n')}</pre>
			<div><button class="primary" disabled={!!busy} onclick={install}>Install</button></div>
		{/if}
	{:else if needs}
		{#if f.kind === 'local'}
			<p class="lede small">Pools that aren’t in use yet. Packrat mounts the one you pick read-only, just to read the backup.</p>
			{#each pools ?? [] as p (p.id)}
				<label class="pickrow" class:on={f.pool === p.id}><input type="radio" name="pool" value={p.id} bind:group={f.pool} disabled={!!p.cannot} onchange={reset} />
					<span><strong>{p.name}</strong> · {engineLabel(p.engine)} · {p.found} of {p.disks} disks found{#if p.in_use} · in use here{/if}{#if p.cannot}<br /><span class="muted">{p.cannot}</span>{/if}</span></label>
			{:else}<p class="note">No pools were found on this system’s disks.</p>{/each}
			{#if picked?.other_system}
				<label class="check"><input type="checkbox" bind:checked={f.oldOff} /><span>{picked.name} was last used by another system. The old NAS is off, or no longer has these disks</span></label>
			{/if}
			<label class="fld">Folder in the pool<input class="mono" bind:value={f.path} oninput={reset} placeholder="backups/restic" spellcheck="false" autocomplete="off" /></label>
		{:else if f.kind === 'rest'}
			<label class="fld">Address<input class="mono" bind:value={f.url} oninput={reset} placeholder="https://backup.example.net:8000/vault01/" spellcheck="false" autocomplete="off" /></label>
			<div class="two">
				<label class="fld">User name<input class="mono" bind:value={f.keyId} oninput={reset} placeholder="none" spellcheck="false" autocomplete="off" /></label>
				<label class="fld">Login<input type="password" bind:value={f.key} oninput={reset} autocomplete="off" /></label>
			</div>
			{#if f.url.startsWith('https://')}
				<label class="check"><input type="checkbox" bind:checked={f.own} onchange={reset} /><span>The server uses its own certificate (self-signed)</span></label>
				{#if f.own}<label class="fld">Server certificate (PEM)<textarea class="mono" rows="4" bind:value={f.pem} oninput={reset} spellcheck="false" placeholder="-----BEGIN CERTIFICATE-----"></textarea></label>{/if}
			{/if}
		{:else if f.kind === 'rclone'}
			<label class="fld">The remote’s settings<textarea class="mono" rows="6" bind:value={f.conf} oninput={reset} spellcheck="false" placeholder={'[remote]\ntype = …'}></textarea></label>
			<label class="fld">Folder on the remote<input class="mono" bind:value={f.path} oninput={reset} placeholder="restic-nas" spellcheck="false" autocomplete="off" /></label>
		{:else}
			{#if f.kind === 's3'}<label class="fld">Endpoint<input class="mono" bind:value={f.endpoint} oninput={reset} placeholder="https://s3.eu-central-1.amazonaws.com" spellcheck="false" autocomplete="off" /></label>{/if}
			<div class="two">
				<label class="fld">Bucket<input class="mono" bind:value={f.bucket} oninput={reset} spellcheck="false" autocomplete="off" /></label>
				<label class="fld">Folder in the bucket (optional)<input class="mono" bind:value={f.prefix} oninput={reset} spellcheck="false" autocomplete="off" /></label>
			</div>
			<div class="two">
				<label class="fld">{f.kind === 's3' ? 'Access key ID' : 'Account ID or key ID'}<input class="mono" bind:value={f.keyId} oninput={reset} spellcheck="false" autocomplete="off" /></label>
				<label class="fld">{f.kind === 's3' ? 'Secret key' : 'Application key'}<input type="password" bind:value={f.key} oninput={reset} autocomplete="off" /></label>
			</div>
			{#if f.kind === 's3'}<label class="fld">Region (optional)<input class="mono" bind:value={f.region} oninput={reset} placeholder="us-east-1" autocomplete="off" /></label>{/if}
		{/if}
		<label class="fld">Repository password<input type="password" bind:value={f.password} oninput={reset} autocomplete="off" onkeydown={(e) => e.key === 'Enter' && ready && !found && look()} /></label>
		{#if found?.length}
			<div class="col">
				<strong>Settings backups found</strong>
				<div class="list">
					{#each found as b (b.id)}
						<label class="pickrow" class:on={pick === b.id}><input type="radio" name="date" value={b.id} bind:group={pick} /><span>{when(b.time)} <span class="muted">{b.host}{b.size_bytes ? ` · ${bytes(b.size_bytes)}` : ''}</span></span></label>
					{/each}
				</div>
			</div>
		{/if}
	{:else if busy}<p class="muted">Looking at this system…</p>{/if}
	<div class="foot">
		<button class="btn" disabled={busy === 'install'} onclick={onback}>Back</button>
		{#if found?.length}<button class="primary" disabled={!!busy || !pick} onclick={toReview}>{busy ? 'Reading the backup…' : 'Review what comes back'}</button>
		{:else}<button class="primary" disabled={!!busy || !ready || !needs || needs.missing.length > 0} onclick={look}>{busy === 'find' ? 'Looking…' : 'Look for backups'}</button>{/if}
	</div>
{:else if step === 'review' && review}
	<div class="small muted kick">Restore · 2 of 3</div>
	<h1 id="step-h">What comes back</h1>
	<p class="lede">From <strong>{review.backup.host}</strong>, {when(review.backup.time).replace(/^[TY]/, (c) => c.toLowerCase())}, Packrat {review.packrat} on {review.distribution}. This system is {review.here}: Packrat makes each thing anew here, and doesn’t copy the old system’s files over this one.</p>
	{#if error}<p class="note err pre" role="alert">{error}</p>{/if}
	<div>
		{#each review.groups as g (g.key)}
			{@const [text, cls] = pill(g)}
			<div class="group">
				<label class="ghead" class:fixed={g.fixed}>
					<input type="checkbox" checked={!g.fixed && g.state !== 'left-out'} disabled={g.fixed || !!busy} onchange={() => leave(g.key)} />
					<span class="gtext">
						<span class="gname"><strong>{g.title}</strong><span class="pill {cls}">{text}</span></span>
						{#if g.state !== 'left-out'}{#each [...summary(g), ...g.notes] as l, i (i)}<span class="small t2">{l}</span>{/each}{/if}
					</span>
				</label>
				{#if g.state !== 'left-out'}
					{#each review.questions.filter((q) => q.group === g.key) as q (q.id)}
						<fieldset class="ask">
							<legend>{q.title}</legend>
							<span>{q.why}</span>
							{#each q.options as o (o.value)}<label class="check"><input type="radio" name={q.id} checked={q.answer === o.value} disabled={!!busy} onchange={() => choose(() => (choices.answers[q.id] = o.value))} /><span>{o.label}</span></label>{/each}
						</fieldset>
					{/each}
				{/if}
			</div>
		{/each}
	</div>
	{#if review.packages?.missing.length}
		<p class="note" class:warn={!review.packages.plan}>{review.packages.plan ? 'Installed first: ' : 'Packrat can’t install these here: '}{review.packages.missing.map((m) => `${m.name} (${m.why})`).join(', ')}.{review.packages.cannot ? ` ${review.packages.cannot}` : ''}</p>
		{#each review.packages.plan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
	{/if}
	{#each review.unknown as u, i (i)}<p class="note warn">The backup couldn’t say: {u}</p>{/each}
	{#if show}<pre class="code mono">{commands(review) || 'Nothing runs, and nothing is written.'}</pre>{/if}
	<div><button class="btn tall" aria-expanded={show} onclick={() => (show = !show)}>{show ? 'Hide the commands' : 'Show the commands'}</button></div>
	<p class="note info">Nothing is formatted, and nothing starts by itself afterwards. Files replaced here are kept in <span class="mono">/etc/packrat/backup</span>.{readOnly ? ' Restoring switches Packrat from read-only to managing.' : ''}</p>
	<div class="mono small muted">Same thing from a terminal: <span class="t2">pkr settings restore --dry-run</span></div>
	<div class="foot">
		<button class="btn" disabled={!!busy} onclick={leaveBackup}>Back</button>
		<button class="primary" disabled={!!busy || review.open > 0} onclick={start}>{review.open > 0 ? `Answer the ${review.open === 1 ? 'question' : 'questions'} first` : busy === 'start' ? 'Starting…' : 'Restore'}</button>
	</div>
{:else if step === 'running'}
	<div class="small muted kick">Restore · job {jobId}</div>
	<h1 id="step-h">Restoring</h1>
	{#if error}<p class="note warn" role="status">{error}</p>{/if}
	<div role="status">
		{#each st?.progress?.steps ?? [] as s (s.key)}
			<div class="prog"><strong>{s.title}</strong><span class={s.state}>{s.state === 'waiting' ? 'Waiting' : s.state === 'running' ? s.text || 'Working…' : `${s.state === 'failed' ? 'Not all of it' : 'Done'}${s.text ? ` · ${s.text}` : ''}`}</span></div>
		{/each}
	</div>
	<p class="small muted" style="margin: 0">It goes on if you close this page. If it stops part way, start it again: what’s done is skipped.</p>
	<div class="foot"><span></span><button class="btn" disabled={!st?.progress?.over} onclick={() => (step = 'done')}>Show the result</button></div>
{:else if step === 'done' && st}
	<div class="small muted kick">Restore · done</div>
	<h1 id="step-h">{st.host || 'This NAS'} is back.{st.paused.length ? ' Its jobs are paused.' : ''}</h1>
	<p class="lede">{signedIn ? '' : st.admin_exists ? 'Sign in from now on with your old admin name and password.' : 'No admin login was restored: open Packrat to create one.'} Look at your files and shares first, then resume.</p>
	{#if error}<p class="note err pre" role="alert">{error}</p>{/if}
	{#if st.progress?.problems.length || st.progress?.outcome === 'error'}
		<div class="note err">
			<strong>{st.progress.result}</strong>
			<ul>{#each st.progress.problems as p, i (i)}<li>{p}</li>{/each}</ul>
			<button class="btn" disabled={!!busy} onclick={again}>Try those again</button>
		</div>
	{/if}
	{#each missing as p (p.name)}
		<div class="note warn"><strong>{p.name} isn’t here</strong><br />{p.why[0].toUpperCase() + p.why.slice(1)}.{#if waiting.some((i) => i.pool === p.name)}{' '}What waits for it: {waiting.filter((i) => i.pool === p.name).map((i) => i.name).join(', ')}.{/if} When the disks are in, restore what waited: that imports the pool too.
			<div style="margin-top: 8px"><button class="btn" disabled={!!busy} onclick={again}>Restore what waited</button></div></div>
	{/each}
	{#if st.paused.length}
		<h2>Paused</h2>
		<div>
			{#each st.paused as p (p.kind + p.name)}
				<div class="line"><strong class="grow">{p.title}</strong>{#if p.waits}<span class="small muted">{p.waits}</span>{:else}<button class="btn tall" aria-label="Resume {p.title}" disabled={!!busy} onclick={() => resume(p)}>{busy === `resume ${p.kind} ${p.name}` ? 'Resuming…' : 'Resume'}</button>{/if}</div>
			{/each}
		</div>
	{/if}
	{#if said.length}<p class="note ok" role="status">On again: {said.join(', ')}.</p>{/if}
	{#if st.off.length}
		<h2>Turned off, because they must not run twice</h2>
		<p class="lede small">{st.off.map((o) => o.title).join(', ')}. If the old NAS still runs, they would work against each other.</p>
		<label class="check"><input type="checkbox" bind:checked={oldGone} /><span>The old NAS is off, or no longer has these settings</span></label>
		<div><button class="btn tall" disabled={!oldGone || !!busy} onclick={turnOn}>{busy === 'on' ? 'Turning them on…' : 'Turn them on'}</button></div>
	{/if}
	{#if ports.length || st.stacks.length || st.tailscale || st.locked.length}
		<h2>Left to do by hand</h2>
		<ul class="hand">
			{#if ports.length}<li><strong>Network:</strong> the old NAS had {ports.map((p) => `${p.address} on ${p.name}${p.mode === 'dhcp' ? ' (DHCP)' : ''}`).join(', ')}. Set it under Network, if this one should have it.</li>{/if}
			{#if st.stacks.length}<li><strong>Stacks:</strong> {st.stacks.join(', ')} {st.stacks.length === 1 ? 'is' : 'are'} listed, not started. Start them under Docker once their folders look right.</li>{/if}
			{#if st.tailscale}<li><strong>Tailscale:</strong> sign in again under Network.</li>{/if}
			{#each st.locked as d (d)}<li><strong>Dataset {d}:</strong> still locked. Unlock it under Storage.</li>{/each}
		</ul>
	{/if}
	<div class="foot">
		<span></span>
		<span class="row" style="gap: 8px; flex-wrap: wrap">
			{#if st.paused.some((p) => !p.waits)}<button class="btn" disabled={!!busy} onclick={resumeAll}>Resume all jobs that can run</button>{/if}
			<button class="primary" disabled={!!busy} onclick={open}>Open Packrat</button>
		</span>
	</div>
{:else if error}
	<p class="note err" role="alert">{error}</p>
	<div class="foot"><button class="btn" onclick={onback}>Back</button></div>
{:else}<p class="muted">Looking at this system…</p>{/if}

<style>
	h1 { margin: 0; font-size: 26px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 4px 0 0; font-size: 14px; font-weight: 600; }
	.kick { font-weight: 500; }
	.lede { margin: 0; color: var(--t2); line-height: 1.5; }
	.t2 { color: var(--t2); }
	.pre { white-space: pre-wrap; }
	.col { display: flex; flex-direction: column; gap: 6px; }
	.list { display: flex; flex-direction: column; gap: 6px; max-height: 320px; overflow-y: auto; }
	.two { display: flex; flex-wrap: wrap; gap: 14px; }
	.two > :global(*) { flex: 1 1 200px; min-width: 0; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.fld input, .fld textarea { min-height: 44px; box-sizing: border-box; width: 100%; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 400; }
	.fld textarea { padding: 10px 12px; resize: vertical; }
	.fld .mono { font-family: var(--mono, monospace); }
	.check { display: flex; align-items: flex-start; gap: 12px; min-height: 32px; font-size: 13px; line-height: 1.5; cursor: pointer; }
	.check input, .pickrow input, .ghead input { width: 18px; height: 18px; margin: 1px 0 0; accent-color: var(--ac); flex: none; }
	.pickrow { display: flex; align-items: flex-start; gap: 12px; padding: 10px 12px; border-radius: 8px; border: 1px solid var(--bd); font-size: 13px; line-height: 1.5; cursor: pointer; }
	.pickrow.on { border-color: var(--ac); }
	.group { border-top: 1px solid var(--bd); padding: 12px 0; display: flex; flex-direction: column; gap: 8px; }
	.ghead { display: flex; align-items: flex-start; gap: 12px; cursor: pointer; }
	.ghead.fixed { cursor: default; }
	.gtext { flex: 1; min-width: 0; display: flex; flex-direction: column; gap: 4px; line-height: 1.5; overflow-wrap: anywhere; }
	.gname { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 10px; }
	.ask { margin: 0 0 0 30px; padding: 12px; border: 0; border-radius: 8px; background: var(--ws); color: var(--wn); font-size: 13px; line-height: 1.5; display: flex; flex-direction: column; gap: 8px; min-width: 0; }
	.ask legend { float: left; font-weight: 600; padding: 0; }
	.note { margin: 0; padding: 12px; border-radius: 8px; background: var(--sb); color: var(--t2); font-size: 13px; line-height: 1.5; overflow-wrap: anywhere; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	.note.ok { background: var(--os); color: var(--ok); }
	.note ul { margin: 6px 0; padding-left: 20px; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; overflow-wrap: anywhere; max-height: 420px; overflow-y: auto; }
	.prog { display: grid; grid-template-columns: minmax(90px, 150px) minmax(0, 1fr); gap: 4px 16px; font-size: 13px; padding: 8px 0; border-top: 1px solid var(--bd); }
	.prog .waiting { color: var(--mu); }
	.prog .done { color: var(--ok); }
	.prog .failed { color: var(--er); }
	.line { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 12px; padding: 8px 0; border-top: 1px solid var(--bd); }
	.grow { flex: 1 1 200px; min-width: 0; overflow-wrap: anywhere; }
	.hand { margin: 0; padding-left: 20px; font-size: 13px; line-height: 1.7; }
	.foot { border-top: 1px solid var(--bd); padding-top: 14px; display: flex; flex-wrap: wrap; justify-content: space-between; gap: 8px; }
	.foot .btn, .tall { min-height: 44px; padding: 0 16px; }
	.primary { min-height: 44px; padding: 0 20px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
