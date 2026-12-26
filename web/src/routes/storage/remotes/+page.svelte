<script>
	// Storage › Remotes (#115, StorageRemotes.dc.html): rclone remotes in
	// Packrat's root-only config. Import rclone.conf, add a remote, test it,
	// remove it. Secrets are never shown after they're saved.
	import { onMount } from 'svelte';
	import { api, applyReviewed, changedNote } from '#lib/api.js';

	let view = $state(null), error = $state(''), mode = $state('read-only');
	let panel = $state(''), busy = $state(false), panelErr = $state(''), msg = $state('');
	// import
	let content = $state(''), preview = $state(null), pick = $state({});
	// new remote
	let providers = $state([]), type = $state('b2'), rname = $state(''), opts = $state({});
	let testing = $state(''), confirmRemove = $state('');
	// mount and share
	let mq = $state({ remote: '', path: '', at: '', cache: 'full', cache_size: '50G', cache_on: '' }), mplan = $state(null);
	function openMount(r) {
		panel = 'mount'; panelErr = ''; msg = ''; mplan = null;
		mq = { remote: r.name, path: '', at: `/mnt/rclone/${r.name}`, cache: 'full', cache_size: '50G', cache_on: view?.pool_roots[0] ?? '' };
	}
	let mseq = 0;
	$effect(() => {
		if (panel !== 'mount') return;
		const q = { ...mq }, n = ++mseq;
		api.planMount(q).then((p) => { if (n === mseq) { mplan = p; panelErr = ''; } }).catch((e) => { if (n === mseq) { mplan = null; panelErr = e.message; } });
	});
	async function mount() {
		busy = true; panelErr = '';
		try {
			const { replanned, gone } = await applyReviewed(api.planMount, api.applyMount, { ...mq }, mplan);
			if (replanned || gone) { mplan = replanned ?? null; panelErr = gone ?? ''; }
			else { msg = `${mq.remote} is mounted at ${mq.at}. Share it from Shares › New share (pick it in the folder picker).`; panel = ''; await load(); }
		}
		catch (e) { panelErr = e.message; }
		busy = false;
	}
	async function unmount(n) { try { await api.unmountRemote(n); msg = `${n} unmounted.`; await load(); } catch (e) { error = e.message; } }
	const mountOf = (n) => view?.mounts.find((m) => m.remote === n);

	async function load() {
		try { view = await api.remotes(); mode = (await api.authState()).mode; error = ''; } catch (e) { error = e.message; }
	}
	onMount(load);
	const readOnly = $derived(mode === 'read-only');

	const COMMON = [['b2', 'Backblaze B2'], ['s3', 'S3 / compatible'], ['drive', 'Google Drive'], ['sftp', 'SFTP'], ['onedrive', 'OneDrive'], ['dropbox', 'Dropbox'], ['webdav', 'WebDAV']];
	const prov = $derived(providers.find((p) => p.name === type));
	const s3provider = $derived(opts.provider ?? '');
	// S3 options name the providers they apply to ("AWS,Ceph" or "!AWS")
	const fields = $derived((prov?.options ?? []).filter((o) => {
		if (type !== 's3' || !o.Provider || o.Name === 'provider') return true;
		if (!s3provider) return false;
		const neg = o.Provider.startsWith('!');
		const list = (neg ? o.Provider.slice(1) : o.Provider).split(',');
		return neg ? !list.includes(s3provider) : list.includes(s3provider);
	}));
	const oauth = $derived(!!prov?.options.some((o) => o.Name === 'token'));
	const secret = (o) => o.IsPassword || ['key', 'secret_access_key', 'client_secret', 'token', 'pass', 'password', 'key_pem', 'session_token', 'account_key'].includes(o.Name);

	async function openNew() {
		panel = 'new'; panelErr = ''; msg = '';
		if (!providers.length) { try { providers = await api.remoteProviders(); } catch (e) { panelErr = e.message; } }
		if (!rname) pickType(type);
	}
	function pickType(t) { type = t; opts = {}; const base = t === 'drive' ? 'gdrive' : t; rname = view?.remotes.some((r) => r.name === base) ? base + '-2' : base; }
	async function add() {
		busy = true; panelErr = '';
		try {
			const options = Object.fromEntries(Object.entries(opts).filter(([, v]) => v !== '' && v != null).map(([k, v]) => [k, String(v)]));
			const r = await api.addRemote(rname.trim(), type, options);
			msg = `${rname} added · ${r.check.message}`; panel = ''; opts = {}; rname = ''; await load();
		} catch (e) { panelErr = e.message; }
		busy = false;
	}
	async function readFile(e) { const f = e.currentTarget.files?.[0]; if (f) { content = await f.text(); await doPreview(); } }
	async function doPreview() {
		panelErr = ''; preview = null;
		try { preview = await api.previewRemotes(content); pick = Object.fromEntries(preview.remotes.map((r) => [r.name, !r.exists])); } catch (e) { panelErr = e.message; }
	}
	async function doImport() {
		busy = true; panelErr = '';
		try {
			const r = await api.importRemotes(content, Object.keys(pick).filter((k) => pick[k]));
			msg = `Imported ${r.added.join(', ')} · ` + r.added.map((n) => `${n}: ${r.checks[n]?.message}`).join(' · ');
			panel = ''; content = ''; preview = null; await load();
		} catch (e) { panelErr = e.message; }
		busy = false;
	}
	async function test(n) { testing = n; try { await api.testRemote(n); await load(); } catch (e) { error = e.message; } testing = ''; }
	async function remove(n) {
		if (confirmRemove !== n) { confirmRemove = n; return; }
		try { await api.removeRemote(n); confirmRemove = ''; await load(); } catch (e) { error = e.message; }
	}
	const typeName = (t) => COMMON.find((c) => c[0] === t)?.[1] ?? t;
	const ago = (t) => { const s = (Date.now() - new Date(t)) / 1000; return s < 90 ? 'just now' : s < 3600 ? `${Math.round(s / 60)} min ago` : new Date(t).toLocaleString(); };
</script>

<div class="page">
	<header class="row">
		<div>
			<h1>Storage</h1>
			<p class="muted" style="margin: 6px 0 0">Cloud storage and other machines Packrat reaches through rclone.</p>
		</div>
		<div class="row spacer" style="gap: 8px">
			<button class="btn" disabled={readOnly || !view?.installed} onclick={() => { panel = 'import'; panelErr = ''; msg = ''; }}>Import rclone.conf…</button>
			<button class="btn primarybtn" disabled={readOnly || !view?.installed} onclick={openNew}>New remote…</button>
		</div>
	</header>
	<nav class="seg tabs" aria-label="Storage"><a class="segl" href="/storage">Pools</a><a class="segl" href="/storage/disks">Disks</a><a class="segl" aria-current="page" href="/storage/remotes">Remotes{view ? ` (${view.remotes.length})` : ''}</a></nav>

	{#if error}<div class="banner err" role="alert">{error}</div>{/if}
	{#if view && !view.installed}<p class="note warn">rclone isn't installed. Install it under <a href="/system">System › Storage tools</a> (or <span class="mono">pkr system tools install rclone</span>).</p>{/if}
	{#if readOnly}<p class="note info">Read-only mode: you can see and test remotes; switch to managing to add, import or remove them.</p>{/if}
	{#if msg}<p class="note ok" role="status">{msg}</p>{/if}

	<div class="cols">
		<section class="card listc" aria-label="Remotes">
			<div class="tablewrap"><table>
				<thead><tr><th>Remote</th><th>Type</th><th>Checked</th><th>Used by</th><th></th></tr></thead>
				<tbody>
					{#each view?.remotes ?? [] as r (r.name)}
						<tr>
							<td><span class="mono" style="font-weight: 500">{r.name}</span>{#if r.detail}<div class="mono small muted">{r.detail}</div>{/if}</td>
							<td>{typeName(r.type)}</td>
							<td>{#if r.check}<span class="pill {r.check.ok ? 'ok' : 'warn'}" title={r.check.message}>{r.check.ok ? 'OK' : 'Failed'} · {ago(r.check.at)}</span>{#if !r.check.ok}<div class="small muted wrap">{r.check.message}</div>{/if}{:else}<span class="small muted">not tested</span>{/if}</td>
							<td class="small muted">{r.used_by.length ? r.used_by.join(' · ') : '–'}</td>
							<td class="acts"><a href="/files?share={encodeURIComponent('remote:' + r.name)}" class="small">Browse</a> · {#if mountOf(r.name)}<button class="linkish small" disabled={readOnly} onclick={() => unmount(r.name)} title="Mounted at {mountOf(r.name).at}{mountOf(r.name).active ? '' : ' (not running)'}">Unmount</button>{:else}<button class="linkish small" disabled={readOnly || !view?.installed} onclick={() => openMount(r)}>Mount and share…</button>{/if} · <button class="linkish small" disabled={!!testing} onclick={() => test(r.name)}>{testing === r.name ? 'Testing…' : 'Test'}</button> · <button class="linkish small danger" disabled={readOnly} onclick={() => remove(r.name)}>{confirmRemove === r.name ? 'Click again to remove' : 'Remove'}</button></td>
						</tr>
					{:else}<tr><td colspan="5" class="muted small">No remotes yet: import an rclone.conf or add one.</td></tr>{/each}
				</tbody>
			</table></div>
			<p class="small muted foot">Remotes live in /etc/packrat/secrets/rclone.conf (root only). Passwords and tokens are never shown again: passwords are stored obscured the way rclone does, and Packrat passes the file to rclone only.</p>
		</section>

		<aside class="aside">
			{#if panel === 'import'}
				<section class="card pnl">
					<h2>Import rclone.conf</h2>
					<label class="drop">Choose rclone.conf, or paste it below<input type="file" accept=".conf,text/plain" onchange={readFile} /></label>
					<textarea class="mono" bind:value={content} rows="7" spellcheck="false" placeholder={'[b2-backup]\ntype = b2\naccount = …\nkey = …'}></textarea>
					<button class="btn" disabled={!content.trim()} onclick={doPreview}>Look at it</button>
					{#if preview}
						<strong class="small">Found {preview.remotes.length} {preview.remotes.length === 1 ? 'remote' : 'remotes'}</strong>
						{#each preview.remotes as r (r.name)}
							<label class="check"><input type="checkbox" bind:checked={pick[r.name]} disabled={r.exists} /><span class="col"><span><span class="mono">{r.name}</span> · {typeName(r.type)}</span><span class="small" class:okc={!r.exists} class:muted={r.exists}>{r.exists ? 'already here: kept as it is' : 'new'}</span></span></label>
						{/each}
					{/if}
					{#if panelErr}<p class="note err">{panelErr}</p>{/if}
					<div class="row" style="gap: 8px"><button class="btn grow" onclick={() => (panel = '')}>Cancel</button><button class="primarybtn grow" disabled={busy || !preview || !Object.values(pick).some(Boolean)} onclick={doImport}>{busy ? 'Importing…' : `Import ${Object.values(pick).filter(Boolean).length} and test them`}</button></div>
				</section>
			{:else if panel === 'mount'}
				<section class="card pnl">
					<h2>Mount <span class="mono">{mq.remote}</span> and share it</h2>
					<p class="small muted" style="margin: 0">rclone mounts the remote as a folder, run by systemd so it comes back after a restart. Then share that folder like any other.</p>
					<div class="grid2">
						<label class="fl">Folder on the remote (empty: the top)<input class="mono" bind:value={mq.path} spellcheck="false" /></label>
						<label class="fl">Mount at<input class="mono" bind:value={mq.at} spellcheck="false" /></label>
						<label class="fl">Local cache<select bind:value={mq.cache}><option value="full">Full (recommended for sharing)</option><option value="writes">Writes only</option><option value="off">None</option></select></label>
						{#if mq.cache !== 'off'}<label class="fl">Cache size, on pool<span class="row" style="gap: 6px"><input class="mono" style="width: 80px" bind:value={mq.cache_size} /><select style="flex: 1" bind:value={mq.cache_on}>{#each view?.pool_roots ?? [] as p (p)}<option value={p}>{p}</option>{/each}</select></span></label>{/if}
					</div>
					{#each mplan?.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
					{#each mplan?.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
					{#if mplan?.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
					{#if mplan}<pre class="mono code">{mplan.commands.join('\n')}{'\n\n'}{mplan.unit_text}</pre><div class="mono small muted">Same thing from a terminal: <span style="color: var(--tx)">{mplan.pkr}</span></div>{/if}
					{#if panelErr}<p class="note err">{panelErr}</p>{/if}
					<div class="row" style="gap: 8px"><button class="btn grow" onclick={() => (panel = '')}>Cancel</button><button class="primarybtn grow" disabled={busy || !mplan || readOnly} onclick={mount}>{busy ? 'Mounting…' : 'Mount'}</button></div>
				</section>
			{:else if panel === 'new'}
				<section class="card pnl">
					<h2>New remote</h2>
					<div class="types" role="radiogroup" aria-label="Type">
						{#each COMMON as [k, l] (k)}<button role="radio" aria-checked={type === k} onclick={() => pickType(k)}>{l}</button>{/each}
						<select aria-label="Other type" value={COMMON.some((c) => c[0] === type) ? '' : type} onchange={(e) => e.currentTarget.value && pickType(e.currentTarget.value)}>
							<option value="">Other…</option>{#each providers.filter((p) => !COMMON.some((c) => c[0] === p.name)) as p (p.name)}<option value={p.name}>{p.name} · {p.description}</option>{/each}
						</select>
					</div>
					<label class="fl">Name<input class="mono" bind:value={rname} spellcheck="false" /></label>
					{#each fields as o (o.Name)}
						<label class="fl">{o.Name}{o.Required ? '' : ' (optional)'}
							{#if o.Examples?.length && !secret(o)}
								<select bind:value={opts[o.Name]}><option value="">–</option>{#each o.Examples as ex (ex.Value)}<option value={ex.Value}>{ex.Value}{ex.Help ? ` · ${ex.Help.slice(0, 60)}` : ''}</option>{/each}</select>
							{:else}
								<input class="mono" type={secret(o) ? 'password' : 'text'} bind:value={opts[o.Name]} autocomplete="off" spellcheck="false" />
							{/if}
							<span class="hint">{o.Help.split('\n')[0]}</span>
						</label>
					{/each}
					{#if oauth}<p class="note info">This type signs in through a browser. On a computer with a browser and rclone, run <span class="mono">rclone authorize "{type}"</span>, sign in, and paste the token it prints into <span class="mono">token</span>. The NAS never opens a browser.</p>{/if}
					{#if panelErr}<p class="note err">{panelErr}</p>{/if}
					<div class="row" style="gap: 8px"><button class="btn grow" onclick={() => (panel = '')}>Cancel</button><button class="primarybtn grow" disabled={busy || !rname.trim()} onclick={add}>{busy ? 'Adding…' : `Add and test ${rname}`}</button></div>
				</section>
			{/if}
			<section class="card pnl">
				<h3>Where remotes are used</h3>
				<ul class="small">
					<li><a href="/files">Files</a>: browse a remote, and copy between it and your shares (admins)</li>
					<li><a href="/sync">Sync jobs</a>: scheduled rclone copy, sync and bisync</li>
					<li><a href="/backups">Backups</a>: a Restic repository on a remote</li>
					<li>Shares: a mounted remote can be shared like a folder</li>
				</ul>
			</section>
		</aside>
	</div>
</div>

<style>
	h1 { margin: 0; font-size: 28px; font-weight: 700; letter-spacing: -0.02em; }
	h2 { margin: 0; font-size: 16px; font-weight: 600; }
	h3 { margin: 0; font-size: 15px; font-weight: 600; }
	.cols { display: flex; flex-wrap: wrap; gap: 20px; align-items: flex-start; margin-top: 16px; }
	.listc { flex: 3 1 560px; min-width: 0; padding: 0; }
	.listc table { width: 100%; }
	.listc th:first-child, .listc td:first-child { padding-left: 16px; }
	.listc th:last-child, .listc td:last-child { padding-right: 16px; }
	.acts { white-space: nowrap; text-align: right; }
	.foot { margin: 0; padding: 12px 16px; border-top: 1px solid var(--bd); }
	.aside { flex: 2 1 360px; min-width: 300px; display: flex; flex-direction: column; gap: 12px; }
	.pnl { display: flex; flex-direction: column; gap: 12px; padding: 18px; }
	.pnl ul { margin: 0; padding-left: 18px; line-height: 1.7; color: var(--t2); }
	.fl { display: flex; flex-direction: column; gap: 6px; font-size: 12px; color: var(--mu); }
	.fl input, .fl select, textarea { min-height: 40px; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 13px; }
	textarea { padding: 8px 10px; min-height: 120px; }
	.hint { font-size: 11px; }
	.grid2 { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 10px; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 11px; line-height: 1.55; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.drop { padding: 14px 12px; border: 2px dashed var(--bd); border-radius: 10px; text-align: center; font-size: 13px; color: var(--mu); cursor: pointer; }
	.drop input { display: block; margin: 8px auto 0; }
	.types { display: grid; grid-template-columns: repeat(auto-fit, minmax(110px, 1fr)); gap: 8px; }
	.types button { min-height: 40px; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; cursor: pointer; }
	.types button[aria-checked='true'] { border: 2px solid var(--ac); background: var(--as); }
	.types select { min-height: 40px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; }
	.check { display: flex; align-items: flex-start; gap: 10px; }
	.check input { width: 18px; height: 18px; margin: 1px 0 0; }
	.col { display: flex; flex-direction: column; gap: 2px; }
	.okc { color: var(--ok); }
	.grow { flex: 1; }
	.primarybtn { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primarybtn:disabled, .btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.linkish { padding: 0; border: 0; background: transparent; color: var(--ac); font: inherit; cursor: pointer; }
	.danger { color: var(--er); }
	.wrap { overflow-wrap: anywhere; max-width: 260px; }
	.note { margin: 12px 0 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; }
	.pnl .note { margin: 0; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.ok { background: var(--os); color: var(--ok); }
	.note.err { background: var(--es); color: var(--er); }
</style>
