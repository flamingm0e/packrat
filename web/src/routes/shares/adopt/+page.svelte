<script>
	// Adopt existing shares (design: SharesAdopt.dc.html): pick the shares
	// Samba and NFS already serve; Packrat records them and the accounts
	// they use, and writes smb.conf and /etc/exports from then on, exactly
	// as they were. Unticked shares stay "kept from before".
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { api } from '#lib/api.js';
	// found in Samba's registry or an /etc/exports.d file (Cockpit File Sharing)
	const elsewhere = (f) => /registry|exports\.d/.test(f.where ?? '');

	let ov = $state({ found: [], services: {} }), mode = $state('read-only'), error = $state('');
	let pick = $state([]), keepUnknown = $state(true), keepGlobal = $state(true);
	let plan = $state(null), planErr = $state(''), planning = $state(false), busy = $state(false), result = $state(null);

	onMount(async () => {
		try {
			const [s, a] = await Promise.all([api.shares(), api.authState()]);
			ov = s; mode = a.mode;
			pick = s.found.filter((f) => !f.special && f.path).map((f) => f.name);
		} catch (e) { error = e.message; }
	});
	$effect(() => {
		const f = (e) => { mode = e.detail; };
		window.addEventListener('packrat:mode', f);
		return () => window.removeEventListener('packrat:mode', f);
	});
	const readOnly = $derived(mode === 'read-only');
	const adoptable = $derived(ov.found.filter((f) => !f.special && f.path));
	const special = $derived(ov.found.filter((f) => f.special));
	const toggle = (n) => (pick = pick.includes(n) ? pick.filter((x) => x !== n) : [...pick, n]);

	let timer, seq = 0, planned = null;
	$effect(() => {
		const q = pick.length ? { action: 'adopt', names: [...pick], keep_unknown: keepUnknown, keep_global: keepGlobal } : null;
		clearTimeout(timer);
		if (!q) { seq++; plan = null; planned = null; planErr = ''; planning = false; return; }
		const n = ++seq;
		planning = true;
		timer = setTimeout(async () => {
			try { const p = await api.planShare(q); if (n === seq) { plan = p; planned = q; planErr = ''; } }
			catch (e) { if (n === seq) { plan = null; planned = null; planErr = e.message; } }
			if (n === seq) planning = false;
		}, 300);
		return () => clearTimeout(timer);
	});
	async function adopt() {
		busy = true; result = null;
		try {
			const r = await api.applyShare({ ...planned, revision: plan.revision });
			result = r;
			if (r.ok) await goto(`/shares?share=${encodeURIComponent(pick[0])}`);
		} catch (e) { result = { ok: false, log: [], error: e.message }; }
		busy = false;
	}
	const protos = (f) => [f.smb && 'SMB', f.nfs && 'NFS'].filter(Boolean).join(' · ');
	const users = $derived((plan?.accounts ?? []).filter((a) => a.kind === 'user'));
	const groups = $derived((plan?.accounts ?? []).filter((a) => a.kind === 'group'));
	const word = (n, one, many) => `${n} ${n === 1 ? one : many}`;
</script>

<div class="page">
	<header class="row" style="align-items: flex-end">
		<div style="flex: 1">
			<a href="/shares" class="small">← Shares</a>
			<h1>Adopt existing shares</h1>
		</div>
		<a class="btn" href="/shares/new">New share</a>
	</header>
	{#if error}<div class="banner err" role="alert">{error}</div>{/if}

	<div class="note info" role="status">
		{#if ov.services?.smb?.managed || ov.services?.nfs?.managed}
			Packrat already writes {ov.services?.smb?.managed ? 'smb.conf' : '/etc/exports'} and keeps <strong>{word(adoptable.length, 'share', 'shares')}</strong> from before, exactly as they were written. Adopt them to manage them here.
		{:else}
			Samba and NFS on this system already serve <strong>{word(adoptable.length, 'share', 'shares')}</strong> from <span class="mono">/etc/samba/smb.conf</span> and <span class="mono">/etc/exports</span>. Packrat shows them but doesn't change them until you adopt them.
		{/if}
	</div>
	{#if readOnly}<p class="note info">Read-only mode: you can pick shares and see the plan; switch to managing to adopt them.</p>{/if}

	{#if !adoptable.length}
		<section class="card"><p class="muted" style="margin: 0">There are no shares to adopt.{special.length ? ` [${special.map((s) => s.name).join('], [')}] are special Samba sections: they are kept as they are.` : ''}</p></section>
	{:else}
		<div class="cols">
			<div role="group" aria-label="Shares found" class="found">
				{#each adoptable as f (f.name)}
					<label class="share" class:on={pick.includes(f.name)}>
						<input type="checkbox" checked={pick.includes(f.name)} onchange={() => toggle(f.name)} />
						<span class="col">
							<span class="row" style="gap: 8px"><span class="mono name">{f.name}</span><span class="small muted">{protos(f)}</span><span class="pill" class:warn={pick.includes(f.name)}>{pick.includes(f.name) ? 'will be adopted' : 'not managed'}</span></span>
							<span class="mono small muted">{f.path}</span>
							<span class="small" style="color: var(--t2)">{f.who}</span>
							<span class="small muted">in <span class="mono">{f.where}</span>{elsewhere(f) ? ' · moves into Packrat\'s files' : ''}</span>
						</span>
					</label>
				{/each}
				{#if special.length}<p class="small muted">[{special.map((s) => s.name).join('], [')}] are special Samba sections: they are kept as they are, not adopted.</p>{/if}
			</div>

			<section aria-labelledby="ad-h" class="card panel">
				<div>
					<div class="small muted">Samba and NFS · {adoptable.some((f) => elsewhere(f)) ? 'configured by hand or by Cockpit File Sharing' : 'configured by hand on this system'}</div>
					<h2 id="ad-h">Adopt {word(pick.length, 'share', 'shares')}</h2>
					<p class="lead">Packrat reads these shares, the exports and the accounts they use into its own settings, and from then on writes <span class="mono">smb.conf</span> and <span class="mono">/etc/exports</span> itself. Clients see no difference: the same names, paths, permissions and passwords.</p>
				</div>
				{#if plan?.accounts?.length}
					<div>
						<h3>Users these shares need</h3>
						<div class="tablewrap"><table>
							<thead><tr><th>Linux account</th><th>UID</th><th>Samba password</th><th>Becomes</th></tr></thead>
							<tbody>
								{#each users as u (u.name)}<tr><td class="mono">{u.name}</td><td class="mono">{u.id}</td><td>{u.smb ? 'set ✓' : '–'}</td><td>Packrat user {u.name}{u.smb ? ' (SMB)' : ''}</td></tr>{/each}
								{#each groups as g (g.name)}<tr><td class="mono">{g.name}</td><td class="mono">gid {g.id}</td><td>–</td><td>Packrat group {g.name} ({word(g.members, 'member', 'members')})</td></tr>{/each}
							</tbody>
						</table></div>
						<p class="small muted">Accounts keep their UID, home, files and passwords. Packrat records them; it doesn't recreate them.</p>
					</div>
				{/if}
				<div class="opts">
					<label class="check"><input type="checkbox" bind:checked={keepUnknown} /><span class="col"><strong>Keep settings Packrat doesn't know</strong>
						<span class="small muted">{plan?.unknown?.length ? `${word(plan.unknown.length, 'option', 'options')} (e.g. ${plan.unknown[0]}) are carried over word for word, so nothing behaves differently.` : 'Every option is carried over word for word, so nothing behaves differently.'}</span></span></label>
					<label class="check"><input type="checkbox" bind:checked={keepGlobal} /><span class="col"><strong>Keep the global settings</strong>
						<span class="small muted mono">{(plan?.global ?? []).slice(0, 4).join(' · ') || '—'}</span></span></label>
				</div>
				{#if planErr}<p class="note err">{planErr}</p>{/if}
				{#each plan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
				{#each plan?.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
				{#if plan}
					<div>
						<div class="small muted" style="margin-bottom: 6px">What Packrat will change</div>
						<pre class="mono code" class:stale={planning}>{[...plan.files.flatMap((f) => [`~ ${f.path}${f.backup ? `   (backup: ${f.backup})` : ''}`, ...f.diff.map((l) => '  ' + l)]), ...plan.commands].join('\n')}</pre>
						<div class="mono small muted" style="margin-top: 8px">Same thing from a terminal: <span style="color: var(--tx)">{plan.pkr}</span></div>
					</div>
				{/if}
				{#if result && !result.ok}<div class="note err" role="status"><strong>Failed: {result.error}</strong>{#each result.log ?? [] as l, i (i)}<div class="mono small">{l}</div>{/each}</div>{/if}
				<button class="primary" disabled={readOnly || !plan || planning || busy} onclick={adopt}>
					{busy ? 'Working…' : `Adopt ${word(pick.length, 'share', 'shares')}${plan?.accounts?.length ? ` and ${word(plan.accounts.length, 'account', 'accounts')}` : ''}`}
				</button>
			</section>
		</div>
	{/if}
</div>

<style>
	h1 { margin: 6px 0 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 6px 0 8px; font-size: 20px; font-weight: 600; }
	h3 { margin: 0 0 8px; font-size: 14px; font-weight: 600; }
	.cols { display: flex; flex-wrap: wrap; gap: 24px; align-items: flex-start; }
	.found { flex: 2 1 360px; min-width: 0; display: flex; flex-direction: column; gap: 10px; }
	.share { display: flex; gap: 12px; align-items: flex-start; padding: 14px 16px; border-radius: 12px; background: var(--sf); cursor: pointer; border: 1px solid var(--bd); margin: 1px; }
	.share.on { border: 2px solid var(--ac); margin: 0; }
	.share input { width: 16px; height: 16px; margin-top: 3px; }
	.col { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
	.name { font-size: 15px; font-weight: 600; }
	.pill { font-size: 11px; font-weight: 500; padding: 2px 8px; border-radius: 999px; white-space: nowrap; color: var(--mu); background: var(--sb); }
	.pill.warn { color: var(--wn); background: var(--ws); }
	.panel { flex: 3 1 480px; min-width: 0; display: flex; flex-direction: column; gap: 16px; }
	.lead { margin: 0; color: var(--t2); line-height: 1.5; }
	.opts { display: flex; flex-direction: column; gap: 10px; }
	.check { display: flex; gap: 10px; align-items: flex-start; }
	.check input { width: 16px; height: 16px; margin-top: 2px; }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; max-height: 420px; overflow-y: auto; }
	.code.stale { opacity: 0.6; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.5; cursor: not-allowed; }
</style>
