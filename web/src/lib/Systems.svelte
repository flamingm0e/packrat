<script>
	// System › Systems (owner, 2026-12-14; design: the desktop canvas's
	// SystemSystems.dc.html): the systems this NAS can open, the ones that
	// can open it, a link code for another system, and linking one.
	import { api, linked } from './api.js';
	import { visiblePoll } from './poll.js';
	import Modal from './Modal.svelte';
	import CopiesAllow from './CopiesAllow.svelte';

	// onchange: told the list (the System page's line); startLink: open the
	// Link dialog at once (the desktop's Link another system…)
	let { onchange = () => {}, startLink = false } = $props();
	let v = $state(null), err = $state(''), note = $state(''), busy = $state('');
	// what linked systems store here (Phase 20)
	let cps = $state(null), mode = $state('read-only');
	async function load(signal) {
		try { v = await api.systems(false, signal); err = ''; onchange(v); } catch (e) { err = e.message; }
		if (linked) return;
		api.copies(signal).then((x) => (cps = x), () => {});
		api.authState(signal).then((x) => (mode = x.mode), () => {});
	}
	$effect(() => visiblePoll(load, 30000));

	const COLORS = [1, 2, 3, 4, 5, 6];
	const accessWord = (a) => (a === 'watch' ? 'Watch only' : 'Full control');
	function ago(t) {
		if (!t) return 'never';
		const s = Math.max(0, (Date.now() - new Date(t)) / 1000);
		if (s < 60) return `${Math.round(s)} s ago`;
		if (s < 3600) return `${Math.floor(s / 60)} min ago`;
		if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
		return new Date(t).toLocaleDateString([], { month: 'short', day: 'numeric' });
	}
	const stateOf = (l) => ({
		ok: l.alerts ? [`${l.alerts} alert${l.alerts > 1 ? 's' : ''}`, 'warn'] : ['Healthy', 'ok'],
		unreachable: ['Not answering', 'warn'], revoked: ['Revoked there', 'err'], cert_changed: ['Certificate changed', 'err'], unknown: ['Checking…', 'idle']
	})[l.state] ?? [l.state, 'idle'];

	async function run(key, fn, ok) {
		busy = key; note = ''; err = '';
		try { const r = await fn(); note = typeof ok === 'function' ? ok(r) : ok; await load(); } catch (e) { err = e.message; } finally { busy = ''; }
	}
	// a second click confirms Remove and Revoke
	let ask = $state('');
	function twice(key, fn, ok) {
		if (ask !== key) { ask = key; return; }
		ask = '';
		run(key, fn, ok);
	}
	let accessOf = $state({});

	// a link code for another system to link to this one
	let codeCap = $state('full'), code = $state(null), left = $state('');
	$effect(() => {
		if (!code) return;
		const tick = () => {
			const s = Math.max(0, Math.round((new Date(code.expires) - Date.now()) / 1000));
			left = `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
			if (!s) code = null;
		};
		tick();
		const t = setInterval(tick, 1000);
		return () => clearInterval(t);
	});
	// packratd's own address: its port, whose certificate the fingerprint
	// is. Seen through the reverse proxy (another port), the browser's
	// address isn't it (#338).
	const address = $derived(!v?.port || location.port === v.port ? `https://${location.host}` : `https://${location.hostname}:${v.port}`);
	const proxied = $derived(!!v?.port && location.port !== v.port);

	// Link another system: the address and code, the check, then link
	let dlg = $state(startLink), f = $state({ url: '', code: '', access: 'full' }), pv = $state(null), color = $state(0), dErr = $state(''), dBusy = $state(false);
	function openLink() { dlg = true; f = { url: '', code: '', access: 'full' }; pv = null; dErr = ''; }
	async function check(e) {
		e.preventDefault();
		dBusy = true; dErr = '';
		try {
			pv = await api.checkSystem(f.url, f.code);
			const used = new Set((v?.links ?? []).map((l) => l.color));
			color = COLORS.find((c) => c > 1 && !used.has(c)) ?? 2;
			if (pv.cap === 'watch') f.access = 'watch';
		} catch (e2) { dErr = e2.message; } finally { dBusy = false; }
	}
	async function link() {
		dBusy = true; dErr = '';
		try {
			const l = await api.linkSystem({ url: pv.url, code: f.code, fingerprint: pv.fingerprint, access: f.access, color });
			dlg = false;
			note = `Linked ${l.name} (${accessWord(l.access).toLowerCase()}). Open it from the system menu on the desktop.`;
			await load();
		} catch (e2) { dErr = e2.message; } finally { dBusy = false; }
	}
	const linkPkr = $derived(`sudo pkr systems link ${pv?.url ?? 'ADDRESS'} --code ${f.code || 'CODE'}${f.access === 'watch' ? ' --watch-only' : ''}`);
</script>

{#if linked}
	<section class="card stack"><h2>Systems</h2><p class="muted">Links are managed on each system itself: open {linked.name}'s own web UI to change its links.</p></section>
{:else}
<div class="stack sys">
	<section aria-labelledby="sy-h" class="card stack">
		<div class="dhead">
			<div><div class="kind">Linked systems</div><h2 id="sy-h">Systems this NAS can open</h2></div>
			<button class="primary" onclick={openLink}>Link another system…</button>
		</div>
		<p class="lead">Other Packrat systems you open on this NAS's desktop, each in windows of its own color. This NAS reaches them for you, so your browser signs in only here. Links are kept in <span class="mono">/etc/packrat/systems.toml</span>, with their tokens root-only.</p>
		{#if err}<p class="note err" role="alert">{err}</p>{/if}
		{#if note}<p class="note ok" role="status">{note}</p>{/if}
		{#if v && !v.links.length}<p class="muted">No linked systems yet. Make a link code on the other system (System › Systems, or <span class="mono">sudo pkr systems code</span>), then <strong>Link another system…</strong> here.</p>{/if}
		{#if v?.links.length}
			<div class="tbl">
				<table>
					<thead><tr><th>System</th><th>Reached over</th><th>Access</th><th>Status</th><th><span class="sr">Remove</span></th></tr></thead>
					<tbody>
						{#each v.links as l (l.name)}
							{@const st = stateOf(l)}
							<tr>
								<td>
									<span class="nm"><span class="sw" style="background: var(--sys{l.color})" aria-hidden="true"></span><b class="mono">{l.name}</b></span>
									<div class="small muted mono">{l.url.replace('https://', '')}</div>
									{#if l.os || l.version}<div class="small muted">{l.os}{l.version ? ` · Packrat ${l.version}` : ''}</div>{/if}
									<span class="cols" role="group" aria-label="Color of {l.name}">{#each COLORS.slice(1) as c (c)}<button class="c" aria-pressed={l.color === c} aria-label="Color {c}" style="background: var(--sys{c})" onclick={() => run(`c:${l.name}`, () => api.setSystem({ name: l.name, color: c }), '')}></button>{/each}</span>
								</td>
								<td>{l.how || '—'}</td>
								<td>
									<select aria-label="Access to {l.name}" value={accessOf[l.name] ?? l.access} onchange={(e) => (accessOf[l.name] = e.currentTarget.value)}>
										<option value="full">Full control</option><option value="watch">Watch only</option>
									</select>
									{#if accessOf[l.name] && accessOf[l.name] !== l.access}<button class="btn sm" disabled={busy === `a:${l.name}`} onclick={() => { const asked = accessOf[l.name]; run(`a:${l.name}`, () => api.setSystem({ name: l.name, access: asked }), (r) => { delete accessOf[l.name]; return r.access !== asked ? `${l.name} allows ${v.name} to watch only: change that on ${l.name}.` : `${l.name}: ${accessWord(r.access).toLowerCase()}.`; }); }}>Save</button>{/if}
								</td>
								<td><span class="pill {st[1]}" title={l.error ?? ''}>{st[0]}</span><div class="small muted" style="margin-top: 4px">{ago(l.last_contact)}</div></td>
								<td class="acts">
									<button class="btn sm danger" onblur={() => (ask = '')} disabled={busy === `r:${l.name}`} onclick={() => twice(`r:${l.name}`, () => api.removeSystem(l.name), (r) => `Removed the link to ${l.name}.${r.warning ? ' ' + r.warning : ''}${r.plans_off?.length ? ` Turned off, because they send copies there: ${r.plans_off.join(', ')}.` : ''}${r.settings_off ? ' This NAS’s settings aren’t backed up there any more.' : ''}`)}>{ask === `r:${l.name}` ? 'Click again to remove' : 'Remove link…'}</button>
								</td>
							</tr>
							{#if ask === `r:${l.name}` && l.copy_plans?.length}<tr class="why"><td colspan="5" class="small">Removing it turns off the replication {l.copy_plans.length > 1 ? 'plans' : 'plan'} {l.copy_plans.join(', ')}. The copies on {l.name} stay.</td></tr>{/if}
							{#if l.state !== 'ok' && l.state !== 'unknown' && l.error}<tr class="why"><td colspan="5" class="small">{l.error}</td></tr>{/if}
						{/each}
					</tbody>
				</table>
			</div>
			<p class="small muted">Removing a link deletes its token here and on the other system; nothing else there changes. <span class="mono">sudo pkr systems remove NAME</span></p>
		{/if}
	</section>

	<section aria-labelledby="sp-h" class="card stack">
		<div class="dhead"><div><div class="kind">Linked systems</div><h2 id="sp-h">Systems that can open this NAS</h2></div></div>
		{#if v && !v.peers.length}<p class="muted">None. Another system links to this one with a link code made below.</p>{/if}
		{#each v?.peers ?? [] as p (p.name)}
			<div class="peer">
				<b class="mono">{p.name}</b>
				<span class="pill {p.access === 'watch' ? 'warn' : 'info'}">{accessWord(p.access)}</span>
				<span class="small muted">linked {new Date(p.linked_at).toLocaleDateString([], { month: 'short', day: 'numeric' })} · last used {ago(p.last_used)}{p.last_addr ? ` · from ${p.last_addr}` : ''}{p.cap === 'watch' && p.access === 'watch' ? ' · held to watch only here' : ''}</span>
				<span class="spacer"></span>
				{#if p.cap === 'watch'}
					<button class="btn sm" disabled={busy === `p:${p.name}`} onclick={() => run(`p:${p.name}`, () => api.allowSystem(p.name, 'full'), `${p.name} may ask for full control again, from its own System › Systems.`)}>Allow full control</button>
				{:else}
					<button class="btn sm" disabled={busy === `p:${p.name}`} onclick={() => run(`p:${p.name}`, () => api.allowSystem(p.name, 'watch'), `${p.name} can only watch this NAS now.`)}>{p.access === 'watch' ? 'Hold it to watch only' : 'Make it watch only'}</button>
				{/if}
				<button class="btn sm danger" onblur={() => (ask = '')} disabled={busy === `v:${p.name}`} onclick={() => twice(`v:${p.name}`, () => api.revokeSystem(p.name), `Revoked ${p.name}'s link: it can no longer open this NAS.`)}>{ask === `v:${p.name}` ? 'Click again to revoke' : 'Revoke…'}</button>
				<CopiesAllow name={p.name} view={cps} readOnly={mode !== 'managing'} ondone={(m) => { note = m; load(); }} />
			</div>
		{/each}
		{#if v?.peers.length}<p class="small muted">What a linked system does here shows in Jobs and the log as <span class="mono">admin on {v.peers[0].name}</span>. Revoking the link ends both at once: opening this NAS, and storing copies. Copies already here stay until you remove them.</p>{/if}
	</section>

	<section aria-labelledby="sc-h" class="card stack">
		<div class="dhead"><div><div class="kind">Linked systems</div><h2 id="sc-h">Let another system link to this one</h2></div></div>
		{#if !code}
			<p class="lead">Make a link code here, then enter this NAS's address and the code on the other system (System › Systems › Link another system). The code works once, for 15 minutes.</p>
			<div class="row" style="gap: 10px; flex-wrap: wrap">
				<label class="row small" style="gap: 8px">At most
					<select bind:value={codeCap}><option value="full">Full control</option><option value="watch">Watch only</option></select>
				</label>
				<button class="primary" disabled={busy === 'code'} onclick={() => run('code', async () => (code = await api.systemCode(codeCap)), '')}>Make a link code</button>
				<span class="mono small muted">sudo pkr systems code{codeCap === 'watch' ? ' --watch-only' : ''}</span>
			</div>
		{:else}
			<div class="two">
				<div class="box">
					<span class="small muted">Link code · works once, for {left} more · {accessWord(code.cap).toLowerCase()} at most</span>
					<span class="mono big">{code.code}</span>
					<span class="small muted">This NAS's address</span>
					<span class="mono">{address}</span>
					{#if proxied}<span class="small muted">You're seeing this page through the reverse proxy: give the other system Packrat's own port, {v.port} ({v.url}), not the proxy's name. The fingerprint is Packrat's own certificate there.</span>{/if}
				</div>
				<div class="box">
					<span class="small muted">Fingerprint: the other system shows it before linking; check that it matches</span>
					<span class="mono fp">SHA256 {code.fingerprint}</span>
				</div>
			</div>
			<div class="row" style="gap: 10px"><button class="btn" onclick={() => run('code', async () => { await api.cancelSystemCode(); code = null; }, 'The code was canceled.')}>Cancel the code</button></div>
		{/if}
	</section>
</div>

<Modal bind:open={dlg} labelledby="ln-h">
	{#if !pv}
		<form class="dialog" onsubmit={check}>
			<div>
				<h2 id="ln-h">Link another system</h2>
				<p class="small muted" style="margin-top: 4px">On the other NAS, open System › Systems › <strong>Make a link code</strong>, or run <span class="mono">sudo pkr systems code</span>. The code works once, for 15 minutes.</p>
			</div>
			<label>Address<input class="mono" bind:value={f.url} required placeholder="https://offsite-03.tail4b2e.ts.net:8484" /></label>
			<label>Link code<input class="mono" bind:value={f.code} required placeholder="K7QD-93XM-PL2A" autocomplete="off" /></label>
			<fieldset>
				<legend>What this NAS may do there</legend>
				<label class="ck"><input type="radio" bind:group={f.access} value="full" /> <span><strong>Full control</strong> <span class="small muted">· everything an admin can, with the same plans and typed confirmations</span></span></label>
				<label class="ck"><input type="radio" bind:group={f.access} value="watch" /> <span><strong>Watch only</strong> <span class="small muted">· status, alerts and pages; it refuses changes from here</span></span></label>
			</fieldset>
			{#if dErr}<p class="note err" role="alert">{dErr}</p>{/if}
			<div class="row" style="justify-content: flex-end">
				<button type="button" class="btn" onclick={() => (dlg = false)}>Cancel</button>
				<button class="primary" disabled={dBusy}>{dBusy ? 'Checking…' : 'Check'}</button>
			</div>
		</form>
	{:else}
		<div class="dialog">
			<div>
				<h2 id="ln-h">Link {pv.name}?</h2>
				<p class="small muted" style="margin-top: 4px">Packrat reached it and the code matched. Check that the fingerprint is the one {pv.name} shows beside its code.</p>
			</div>
			<dl class="kv">
				<dt>Name</dt><dd class="mono">{pv.name}</dd>
				<dt>System</dt><dd>{pv.about || '—'}</dd>
				<dt>Reached over</dt><dd>{pv.how || '—'}</dd>
				<dt>Fingerprint</dt><dd class="mono fp">SHA256 {pv.fingerprint}</dd>
				<dt>Access</dt><dd>{accessWord(f.access)}{pv.cap === 'watch' ? ` (${pv.name} allows watch only)` : ''}</dd>
				<dt>Color</dt><dd><span class="cols" role="group" aria-label="Color">{#each COLORS.slice(1) as c (c)}<button type="button" class="c" aria-pressed={color === c} aria-label="Color {c}" style="background: var(--sys{c})" onclick={() => (color = c)}></button>{/each}</span></dd>
			</dl>
			{#if dErr}<p class="note err" role="alert">{dErr}</p>{/if}
			<div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{linkPkr}</span></div>
			<div class="row" style="justify-content: flex-end">
				<button type="button" class="btn" onclick={() => (pv = null)}>Back</button>
				<button class="primary" disabled={dBusy} onclick={link}>{dBusy ? 'Linking…' : `Link ${pv.name}`}</button>
			</div>
		</div>
	{/if}
</Modal>
{/if}

<style>
	.stack { display: flex; flex-direction: column; gap: 10px; }
	.sys { gap: 16px; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; }
	fieldset { margin: 0; padding: 0; border: 0; min-width: 0; display: flex; flex-direction: column; gap: 8px; }
	legend { padding: 0; margin-bottom: 8px; font-size: 14px; font-weight: 600; }
	select { min-height: 34px; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.danger { color: var(--er); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.ok { background: var(--os); color: var(--ok); }
	.note.err { background: var(--es); color: var(--er); }
	.dialog { width: min(560px, calc(100vw - 32px)); box-sizing: border-box; max-height: calc(100vh - 32px); overflow-y: auto; background: var(--popover); color: var(--tx); border: 1px solid var(--bd); border-radius: 14px; padding: 24px; display: flex; flex-direction: column; gap: 14px; box-shadow: var(--dialog-shadow); }
	.dialog h2 { font-size: 20px; font-weight: 700; margin: 0; }
	.dialog p { margin: 0; }
	.dialog > label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.dialog input:not([type='radio']) { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 400; }
	@media (max-width: 760px) { .dialog { width: 100vw; min-height: 100vh; border-radius: 0; } }
	.tbl { overflow-x: auto; }
	table { width: 100%; min-width: 600px; border-collapse: collapse; font-size: 13px; }
	th { text-align: left; font-weight: 500; color: var(--mu); padding: 8px; border-bottom: 1px solid var(--bd); }
	td { padding: 8px; border-bottom: 1px solid var(--bd); vertical-align: middle; }
	tr.why td { color: var(--t2); border-bottom: 1px solid var(--bd); padding-top: 0; }
	.nm { display: inline-flex; align-items: center; gap: 8px; }
	.sw { width: 10px; height: 10px; border-radius: 3px; flex: none; }
	.acts { white-space: nowrap; text-align: right; }
	.cols { display: inline-flex; gap: 4px; vertical-align: middle; margin-top: 6px; }
	.c { width: 18px; height: 18px; border-radius: 5px; border: 0; padding: 0; cursor: pointer; }
	.c[aria-pressed='true'] { outline: 2px solid var(--tx); outline-offset: 1px; }
	.sm { height: 30px; padding: 0 10px; font-size: 13px; }
	.peer { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; padding: 10px 12px; border: 1px solid var(--bd); border-radius: 10px; }
	.two { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
	@media (max-width: 760px) { .two { grid-template-columns: 1fr; } }
	.box { display: flex; flex-direction: column; gap: 6px; padding: 14px; border: 1px solid var(--bd); border-radius: 10px; background: var(--sb); }
	.big { font-size: 24px; letter-spacing: 2px; }
	.fp { overflow-wrap: anywhere; line-height: 1.6; }
	.kv { display: grid; grid-template-columns: 120px minmax(0, 1fr); gap: 8px 12px; margin: 0; font-size: 13px; }
	.kv dt { color: var(--mu); }
	.kv dd { margin: 0; }
	.ck { display: flex; gap: 8px; align-items: flex-start; font-weight: 400; }
	.sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); }
</style>
