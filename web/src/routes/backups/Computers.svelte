<script>
	// Other computers that back up to this NAS with restic (Phase 24, part 2;
	// design: the more-backups canvas, Setup, Add and Computers.dc.html):
	// the restic server, a computer's login shown once, one computer, and
	// all of them.
	import { api, apiPath } from '#lib/api.js';
	import { size } from '#lib/format.js';

	// start: '' (the picked computer, name), setup (turn on or change the
	// server) or add
	let { view, name = '', start = '', readOnly = true, when = (t) => t ?? '—', status = () => ['', 'idle'], onpick = () => {}, onchanged = () => {}, onediting = () => {} } = $props();

	const linked = apiPath('/api/v1/computers') !== '/api/v1/computers'; // fields() needs it, so it comes first
	// svelte-ignore state_referenced_locally
	let mode = $state(start), pv = $state(null), asked = null, err = $state(''), busy = $state(false), typed = $state(''), login = $state(null), copied = $state(false);
	// svelte-ignore state_referenced_locally
	let f = $state(fields(start));
	const c = $derived(view.computers.find((x) => x.name === name));

	function fields(m) {
		if (m === 'setup') {
			// where the browser reaches this NAS is where a computer can, too
			const here = linked || typeof location === 'undefined' || /^(localhost|127\.|\[?::1)/.test(location.hostname) ? '' : location.hostname;
			return { pool: view.pool || view.pools[0]?.name || '', dataset: (view.dataset || '/computers').split('/').slice(1).join('/'), port: String(view.port), cert: view.proxy_cert || 'own', host: view.host || here };
		}
		if (m === 'edit') {
			const x = view.computers.find((y) => y.name === name), t = x.space.match(/^([\d.]+)([KMGTP]?)$/);
			return { name, n: t?.[1] ?? '', unit: t?.[2] ?? 'G', days: String(x.overdue_days || 3), warn: x.overdue_days > 0 };
		}
		return { name: '', n: '500', unit: 'G', days: '3', warn: true };
	}
	function open(m) { mode = m; f = fields(m); pv = null; err = ''; typed = ''; copied = false; onediting(m !== ''); if (m === 'login' || m === 'remove' || m === 'off') review(); }
	// back to what was open; with no server yet, to the page's summary
	function close() { login = null; open(''); if (!view.dataset) onpick(''); }
	function done(who) { login = null; open(''); onpick(who || '#'); }
	function request() {
		if (mode === 'setup') return { action: 'on', pool: f.pool, dataset: f.dataset.trim(), port: parseInt(f.port) || 0, cert: f.cert, host: f.cert === 'own' ? f.host.trim() : '' };
		if (mode === 'add' || mode === 'edit') return { action: mode === 'add' ? 'add' : 'set', name: f.name.trim().toLowerCase(), space: `${f.n}`.trim() + f.unit, overdue_days: f.warn ? parseInt(f.days) || 0 : 0 };
		return mode === 'off' ? { action: 'off' } : { action: mode, name };
	}
	async function review() {
		busy = true; err = ''; pv = null;
		try { asked = request(); pv = await api.planComputers(asked); } catch (e) { err = e.message; }
		busy = false;
	}
	async function apply() {
		busy = true; err = '';
		try {
			const r = await api.applyComputers({ ...asked, confirm: typed.trim(), revision: pv.revision });
			if (!r.ok) { err = r.error; onchanged(asked.name ?? name); }
			else if (r.login) { login = r.login; pv = null; onchanged(r.login.name); }
			else {
				const was = asked.action;
				await onchanged(was === 'remove' || was === 'off' ? '' : asked.name ?? '');
				// turned on with nobody yet: the next step is a computer
				if (was === 'on' && !view.computers.length) open('add'); else done(was === 'remove' || was === 'off' ? '' : asked.name);
			}
		} catch (e) { err = e.message; pv = null; }
		busy = false;
	}
	// a change after the review needs another one
	const changed = () => { pv = null; };
	const commands = $derived((login?.commands ?? []).join('\n'));
	async function copy() { try { await navigator.clipboard.writeText(commands); copied = true; } catch { /* no clipboard over http: select it */ } }
	const TITLES = { setup: 'Back up other computers to this NAS', add: 'Add a computer' };
	const DO = { setup: () => (view.on ? 'Save the settings' : 'Turn it on'), add: () => `Add ${f.name.trim().toLowerCase() || 'the computer'}`, edit: () => 'Save changes', login: () => 'Make a new login', remove: () => `Remove ${name} and its backups`, off: () => 'Turn the server off' };
	const ready = $derived(mode === 'setup' ? f.pool && f.dataset.trim() : mode === 'add' || mode === 'edit' ? f.name.trim() && parseFloat(f.n) > 0 : true);
</script>

{#snippet reviewed()}
	{#if pv}
		{#each pv.warnings ?? [] as w, i (i)}<p class="note warn">{w}</p>{/each}
		{#each pv.notes ?? [] as w, i (i)}<p class="note info">{w}</p>{/each}
		{#if pv.commands.length}<pre class="mono code">{pv.commands.join('\n')}</pre>{/if}
		<div class="mono small muted term">Same thing from a terminal: <span style="color: var(--tx)">{pv.pkr}</span></div>
	{/if}
	{#if err}<p class="note err" role="alert">{err}</p>{/if}
{/snippet}

{#snippet buttons(danger = false)}
	<div class="row" style="gap: 8px">
		<button class="btn big" onclick={close}>Cancel</button>
		{#if pv}
			<button class="big big2 {danger ? 'danger-btn' : 'primary'}" disabled={readOnly || busy || (mode === 'remove' && typed.trim() !== name)} onclick={apply}>{busy ? 'Working…' : DO[mode]()}</button>
		{:else}
			<button class="primary big big2" disabled={!ready || busy} onclick={review}>{busy ? 'Working…' : 'Review the plan'}</button>
		{/if}
	</div>
	{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: you can see the plan; changing this needs managing mode.</p>{/if}
{/snippet}

{#if login}
	<section class="card detail" aria-labelledby="pc-l">
		<h2 id="pc-l" class="ask">{login.name} can back up here now</h2>
		<p class="note warn">Copy these now. The login is shown only this once; you can make a new one later.</p>
		<dl class="facts big">
			<dt>Address</dt><dd class="mono">{login.address}</dd>
			<dt>Login</dt><dd class="mono">{login.name}</dd>
			<dt>Login password</dt><dd class="mono" data-secret>{login.password}</dd>
			{#if c}<dt>Space</dt><dd>Up to {size(c.limit_bytes)} of <span class="mono">{view.pool}</span></dd>
			<dt>Overdue</dt><dd>{c.overdue_days ? `Warn after ${c.overdue_days} ${c.overdue_days === 1 ? 'day' : 'days'} without a backup` : 'Never warn'}</dd>{/if}
		</dl>
		<div>
			<h3>On {login.name}</h3>
			<p class="small muted" style="margin: 0 0 8px">With restic installed{#if login.certificate}, and this NAS’s certificate saved as <span class="mono">{login.certificate}</span>{/if}:</p>
			<pre class="mono code" data-secret>{commands}</pre>
		</div>
		<p class="small muted" style="margin: 0"><span class="mono">init</span> asks for a second password. That one encrypts the backups: write it down somewhere other than {login.name}. If the computer backed up here before, skip <span class="mono">init</span>.</p>
		<div class="row" style="gap: 8px; flex-wrap: wrap">
			<button class="btn mid" onclick={copy}>{copied ? 'Copied' : 'Copy the commands'}</button>
			{#if login.certificate}<a class="btn mid" href={apiPath('/api/v1/computers/certificate')} download={login.certificate}>Download {login.certificate}</a>{/if}
			<span class="spacer"></span><button class="primary mid" onclick={() => done(login.name)}>Done</button>
		</div>
	</section>
{:else if mode === 'setup'}
	<section class="card detail" aria-labelledby="pc-s">
		<h2 id="pc-s" class="ask">{TITLES.setup}</h2>
		<p class="lead">Laptops and servers back up here with restic, each with its own login and space. They can add backups but never delete any, so a computer that’s broken into can’t take its old backups with it.</p>
		{#if view.rclone_needed}<p class="note warn">rclone runs the server, and it isn’t installed: install it first under <a href="/system?show=tools">Storage tools</a>.</p>{/if}
		{#if !view.pools.length}<p class="note warn">This needs a ZFS pool: each computer gets a dataset with a limit of its own.</p>{/if}
		<div class="fields">
			<label class="fld">Pool<select bind:value={f.pool} onchange={changed} disabled={view.computers.length > 0}>{#each view.pools as p (p.name)}<option value={p.name}>{p.name} · {size(p.free_bytes)} free</option>{/each}</select></label>
			<label class="fld">Dataset<input class="mono" bind:value={f.dataset} oninput={changed} disabled={view.computers.length > 0} spellcheck="false" autocomplete="off" /></label>
			<label class="fld">Port<input class="mono" inputmode="numeric" bind:value={f.port} oninput={changed} /></label>
			<label class="fld">Certificate<select bind:value={f.cert} onchange={changed}><option value="own">This NAS’s own</option>{#each view.proxy_certs as n (n)}<option value={n}>From the reverse proxy: {n}</option>{/each}</select></label>
			{#if f.cert === 'own'}<label class="fld">Name or address<input class="mono" bind:value={f.host} oninput={changed} placeholder="picked for you" spellcheck="false" autocomplete="off" /><span class="hint">Where the computers reach this NAS</span></label>{/if}
		</div>
		<div>
			<h3>What this sets up</h3>
			<dl class="facts big">
				<dt>Dataset</dt><dd><span class="mono">{f.pool || 'POOL'}/{f.dataset}</span>, in no share</dd>
				<dt>Service</dt><dd>restic server over HTTPS, run by rclone. It can only add backups</dd>
				<dt>Firewall</dt><dd>Port {f.port} from your LAN and Tailscale only</dd>
			</dl>
		</div>
		{#if !pv}<p class="note info">The backups are encrypted on each computer, with a password that never comes here. This NAS can’t read them, and nobody can restore them if that password is lost.</p>{/if}
		{@render reviewed()}
		{@render buttons()}
		{#if view.on && !pv}<div class="row"><button class="btn danger" disabled={readOnly} onclick={() => open('off')}>Turn the server off…</button></div>{/if}
	</section>
{:else if mode === 'off'}
	<section class="card detail" aria-labelledby="pc-o">
		<h2 id="pc-o" class="ask">Turn the restic server off?</h2>
		{@render reviewed()}
		{@render buttons(true)}
	</section>
{:else if mode === 'add' || mode === 'edit'}
	<section class="card detail" aria-labelledby="pc-a">
		<h2 id="pc-a" class="ask">{mode === 'add' ? TITLES.add : `Edit ${name}`}</h2>
		{#if mode === 'add'}<p class="lead">It gets a login and space of its own. It can add backups and restore them, but not delete any, and it can’t see other computers’.</p>{/if}
		<div class="fields">
			{#if mode === 'add'}<label class="fld">Name<input class="mono" bind:value={f.name} oninput={changed} placeholder="e.g. robin-laptop" spellcheck="false" autocomplete="off" autocapitalize="none" /><span class="hint">Also its login: small letters, digits and dashes</span></label>{/if}
			<div class="fld"><label for="pc-n">Space</label><div class="row" style="gap: 6px; flex-wrap: nowrap"><input id="pc-n" class="mono" style="min-width: 0; flex: 1" inputmode="decimal" bind:value={f.n} oninput={changed} /><select aria-label="Unit" bind:value={f.unit} onchange={changed}><option value="G">GiB</option><option value="T">TiB</option></select></div><span class="hint">The most its backups may take</span></div>
			<div class="fld"><label class="check"><input type="checkbox" bind:checked={f.warn} onchange={changed} /> Warn when it’s overdue</label>{#if f.warn}<label class="row" style="gap: 6px; font-weight: 400; flex-wrap: nowrap">after <input class="mono" style="width: 64px" inputmode="numeric" bind:value={f.days} oninput={changed} /> days without a backup</label>{/if}</div>
		</div>
		{@render reviewed()}
		{@render buttons()}
	</section>
{:else}
	{#if c}
		<section class="card detail" aria-labelledby="pc-h">
			<div class="row" style="align-items: flex-start">
				<div style="min-width: 0"><div class="small muted">Other computer</div><h2 id="pc-h" class="mono big-name">{c.name}</h2></div>
				<span class="pill {status(c)[1]} spacer">{status(c)[0]}</span>
			</div>
			{#if c.detail}<p class="note {c.late || c.full || c.state === 'unread' ? 'warn' : 'info'}">{c.detail}</p>{/if}
			<dl class="facts big">
				<dt>Newest</dt><dd>{c.newest ? when(c.newest) : 'No backup yet'}</dd>
				<dt>Snapshots</dt><dd>{c.snapshots ? `${c.snapshots}, all kept` : 'None yet'}</dd>
				<dt>Space</dt><dd>{size(c.used_bytes)} of {size(c.limit_bytes)}</dd>
				<dt>Last seen</dt><dd>{c.seen ? when(c.seen) : 'Not yet'}</dd>
				<dt>Overdue</dt><dd>{c.overdue_days ? `Warn after ${c.overdue_days} ${c.overdue_days === 1 ? 'day' : 'days'} without a backup` : 'Never warn'}</dd>
				<dt>Address</dt><dd class="mono">{c.address}</dd>
				<dt>Can</dt><dd>Add backups and restore its own. Not delete, and not see other computers’</dd>
			</dl>
			{#if mode === 'login' || mode === 'remove'}
				{@render reviewed()}
				{#if mode === 'remove' && pv}<label class="fld">Type {name} to delete its backups here<input class="mono" bind:value={typed} spellcheck="false" autocomplete="off" /></label>{/if}
				{@render buttons(mode === 'remove')}
			{:else}
				<p class="small muted" style="margin: 0">Every backup is kept: {c.name} can’t remove any, and this NAS can’t read them to choose. To make room, give it more space, or remove it and add it again to start empty.</p>
				<div class="row" style="gap: 8px; flex-wrap: wrap">
					<button class="btn danger" onclick={() => open('remove')}>Remove…</button><span class="spacer"></span>
					<button class="btn" disabled={!view.on} onclick={() => open('login')}>New login…</button>
					<button class="btn" disabled={!view.on} onclick={() => open('edit')}>Edit</button>
				</div>
			{/if}
		</section>
	{/if}
	<section class="card detail" aria-labelledby="pc-all">
		<h2 id="pc-all" class="ask">All computers</h2>
		{#if view.problem}<p class="note err" role="status">{view.problem}</p>{/if}
		{#if !view.on}<p class="note info">The restic server is off: no computer can back up here. The backups stay.</p>{/if}
		{#if view.computers.length}
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<div class="tbl" role="region" aria-labelledby="pc-all" tabindex="0">
				<table>
					<thead><tr><th>Computer</th><th>Newest backup</th><th>Space</th><th><span class="sr">Status</span></th></tr></thead>
					<tbody>
						{#each view.computers as x (x.name)}
							<tr><td><button class="link mono" aria-current={x.name === name} onclick={() => onpick(x.name)}>{x.name}</button></td><td>{x.newest ? when(x.newest) : '—'}</td><td>{size(x.used_bytes)} of {size(x.limit_bytes)}</td><td><span class="pill {status(x)[1]}">{status(x)[0]}</span></td></tr>
						{/each}
					</tbody>
				</table>
			</div>
		{:else if view.on}<p class="small muted" style="margin: 0">No computers yet.</p>{/if}
		<p class="small muted" style="margin: 0">On <span class="mono">{view.dataset}</span> · {size(view.used_bytes)} used{view.on ? ` · port ${view.port}${view.from ? `, ${view.from}` : ''}` : ''}</p>
		<div class="row" style="gap: 8px; flex-wrap: wrap"><span class="spacer"></span>
			<button class="btn mid" onclick={() => open('setup')}>{view.on ? 'Settings' : 'Turn it on…'}</button>
			{#if view.on}<button class="primary mid" onclick={() => open('add')}>Add a computer</button>{/if}
		</div>
	</section>
{/if}

<style>
	.detail { display: flex; flex-direction: column; gap: 14px; }
	h3 { margin: 0 0 6px; font-size: 14px; font-weight: 600; }
	.big-name { margin: 0; font-size: 22px; font-weight: 500; overflow-wrap: anywhere; }
	.ask { margin: 0; font-size: 18px; font-weight: 600; overflow-wrap: anywhere; }
	.lead { margin: 0; font-size: 14px; line-height: 1.5; }
	dl.facts.big { font-size: 13px; gap: 8px 16px; margin: 0; }
	dl.facts.big dd { overflow-wrap: anywhere; min-width: 0; }
	.fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 14px; }
	.fld { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; min-width: 0; }
	.fld input:not([type='checkbox']), .fld select { min-height: 40px; min-width: 0; box-sizing: border-box; padding: 0 10px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font-size: 14px; }
	.hint { font-weight: 400; font-size: 12px; color: var(--mu); }
	.check { display: flex; align-items: center; gap: 8px; min-height: 24px; }
	.tbl { overflow-x: auto; }
	table { width: 100%; min-width: 440px; border-collapse: collapse; font-size: 13px; }
	th { text-align: left; font-weight: 500; color: var(--mu); padding: 8px; border-bottom: 1px solid var(--bd); }
	td { padding: 9px 8px; border-bottom: 1px solid var(--bd); }
	.link { min-height: 28px; padding: 0; border: 0; background: none; color: var(--ac); font-size: 13px; cursor: pointer; text-align: left; }
	.link[aria-current='true'] { color: var(--tx); font-weight: 600; }
	.sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.45; white-space: pre-line; overflow-wrap: anywhere; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; overflow-x: auto; white-space: pre-wrap; word-break: break-word; }
	.term { overflow-wrap: anywhere; }
	.btn { display: inline-flex; align-items: center; justify-content: center; text-decoration: none; }
	.btn:disabled, .danger-btn:disabled { opacity: 0.5; cursor: not-allowed; }
	.danger { color: var(--er); }
	.danger-btn { border-radius: 8px; background: var(--es); color: var(--er); border: 1px solid var(--er); font: inherit; font-weight: 600; cursor: pointer; }
	.primary { padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled { opacity: 0.55; cursor: not-allowed; }
	.mid { min-height: 44px; }
	.big { min-height: 44px; flex: 1; }
	.big2 { flex: 2; }
</style>
