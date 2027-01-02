<script>
	// Network › Services › Pangolin (owner, 2026-12-16; design
	// canvas/network-services/Pangolin.dc.html), a details panel of the
	// Network page. Connect the NAS to a Pangolin site (Packrat downloads
	// Newt and runs it), the tunnel's state, and with an API key what the
	// site publishes: Publish an app…, Edit…, Stop publishing.
	import { api, applyReviewed, changedNote } from './api.js';
	import { hidden, poll, SLOW_LIMIT } from './poll.js';

	let { readOnly = false, publishing = false, onchange = () => {} } = $props();
	let pg = $state(null), plan = $state(null), busy = $state(false), err = $state('');
	// the connect form: the site's values stay in this page only, until the plan is applied
	let form = $state(null), log = $state(null), apps = $state(null);
	// the key form, and the publish or edit form
	let key = $state({ api_url: '', org: '', api_key: '' }), pub = $state(null), started = $state(false);

	async function load(signal) {
		try {
			const was = pg;
			pg = await api.pangolin(signal);
			if (was && (was.tunnel !== pg.tunnel || was.connected !== pg.connected || (was.job && !pg.job))) onchange();
			if (pg.api && !pg.api.error && !apps) api.apps().then((r) => (apps = r)).catch(() => (apps = { apps: [], proxy_names: [] }));
			// Add… › Pangolin resource opens the panel publishing
			if (publishing && !started && pg.api && !pg.api.error && !pub && !plan) { started = true; startPublish(); }
		} catch (e) { err = e.message; }
	}
	$effect(() => poll(load, () => (pg?.job || (pg?.connected && pg.tunnel !== 'up') ? 3000 : 30000), hidden, SLOW_LIMIT));

	const host = (u) => (u ?? '').replace(/^https:\/\//, '').replace(/\/.*$/, '');
	const at = (t) => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
	const mins = (t) => Math.max(1, Math.round((Date.now() - new Date(t)) / 60000));
	const down = $derived(pg?.connected && pg.tunnel === 'down');
	const res = $derived(pg?.api && !pg.api.error ? pg.api.resources : null);
	const pill = $derived(!pg ? '' : pg.job ? 'Working…' : !pg.connected ? 'Off' : down ? 'Tunnel down' : 'Connected');
	const selfOpen = $derived((res ?? []).filter((r) => r.self && r.open));
	// a Newt set up outside Packrat runs the site (Packrat shows it, publishes through it, can take it over)
	const ext = $derived(pg?.external ?? null);
	const others = $derived((pg?.others ?? []).filter((o) => o.running));

	// what a resource's target is on the NAS, as Overview's apps name it
	function app(r) {
		const t = r.targets[0];
		if (!t) return '';
		if (r.self) return 'Packrat web UI';
		const local = ['localhost', '127.0.0.1', '::1'].includes(t.host);
		const a = local && (apps?.apps ?? []).find((x) => x.port === t.port || x.ports?.includes(t.port));
		return a ? `${a.name}${a.stack ? ' · stack ' + a.stack : ''}` : '';
	}
	const to = (t) => `${t.scheme === 'https' ? 'https://' : ''}${t.host.includes(':') ? `[${t.host}]` : t.host}:${t.port}`;

	// choices for Publish an app…: the apps' ports and the reverse proxy's names, like Overview's Add shortcut
	const choices = $derived.by(() => {
		const c = [];
		for (const a of apps?.apps ?? []) {
			if (a.kind !== 'docker') continue;
			for (const p of a.ports?.length ? a.ports : a.port ? [a.port] : []) c.push({ v: `port:${p}`, label: `${a.name}${a.stack ? ' · stack ' + a.stack : ''} · port ${p}`, to: `localhost:${p}`, https: a.scheme === 'https' && p === a.port, name: a.name.toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '') });
		}
		for (const n of apps?.proxy_names ?? []) c.push({ v: `proxy:${n}`, label: `https://${n} · reverse proxy name`, to: 'localhost:443', https: true, host_header: n, name: n.split('.')[0] });
		c.push({ v: 'other', label: 'Another address…', to: '', name: '' });
		return c;
	});

	function startConnect() {
		plan = null; err = '';
		form = { endpoint: pg.endpoint ?? '', newt_id: pg.newt_id ?? '', secret: '', paste: '' };
	}
	function startPublish(r = null) {
		plan = null; err = '';
		if (r) {
			const t = r.targets[0] ?? { host: 'localhost', port: '', scheme: 'http' };
			pub = { edit: r, pick: 'other', to: `${t.host}:${t.port}`, https: t.scheme === 'https', sign_in: r.sso, name: r.host, domain: '' };
		} else {
			pub = { edit: null, pick: '', to: '', https: false, sign_in: true, name: '', domain: pg.api.domains.find((d) => d.ok)?.id ?? '' };
		}
	}
	function pick(v) {
		const c = choices.find((x) => x.v === v);
		pub.pick = v;
		if (!c) return;
		if (c.to) { pub.to = c.to; pub.https = !!c.https; }
		if (!pub.name && c.name) pub.name = c.name;
	}
	const pickHost = $derived(choices.find((c) => c.v === pub?.pick)?.host_header);

	function request(action) {
		if (action === 'connect') {
			const f = form;
			return f.paste.trim() ? { action, paste: f.paste, endpoint: f.endpoint.trim() || undefined } : { action, endpoint: f.endpoint.trim(), newt_id: f.newt_id.trim(), secret: f.secret.trim() || undefined };
		}
		if (action === 'key') return { action, api_url: key.api_url.trim(), org: key.org.trim(), api_key: key.api_key.trim() || undefined };
		if (action === 'publish' || action === 'edit') {
			const q = { action, to: pub.to.trim(), https: pub.https, sign_in: pub.sign_in };
			if (action === 'publish') { q.name = pub.name.trim(); q.domain = pub.name.includes('.') ? undefined : pub.domain || undefined; }
			else q.resource_id = pub.edit.id;
			if (pickHost) q.host_header = pickHost;
			return q;
		}
		if (action === 'unpublish') return { action, resource_id: pub.edit.id };
		return { action };
	}
	async function review(action) {
		busy = true; err = '';
		const q = request(action);
		try { plan = { ...(await api.pangolinPlan(q)), q }; } catch (e) { err = e.message; } finally { busy = false; }
	}
	async function apply() {
		busy = true; err = '';
		try {
			const { res: r, replanned, gone } = await applyReviewed(api.pangolinPlan, api.pangolinApply, plan.q, plan);
			if (replanned || gone) { plan = replanned ? { ...replanned, q: plan.q } : null; err = gone ?? ''; await load(); return; }
			const a = plan.action;
			plan = null;
			if (a === 'connect') form = null;
			if (a === 'key') key = { api_url: '', org: '', api_key: '' };
			if (['publish', 'edit', 'unpublish'].includes(a)) pub = null;
			if (r.status) pg = r.status;
			onchange();
			await load();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	async function showLog() {
		if (log) { log = null; return; }
		try { log = (await api.pangolinLog()).lines; } catch (e) { err = e.message; }
	}
	// the plan's notes that warn: something stops answering, or is open to anyone
	const warns = (n) => /Packrat's own|sign-in is off|stop answering|stops answering|second connection|doesn't use these/.test(n);
	const titles = { connect: 'Connect to Pangolin', 'take-over': 'Take over Newt', update: 'Update Newt', restart: 'Restart Newt', disconnect: 'Disconnect from Pangolin', key: 'Save the API key', 'forget-key': 'Forget the API key', publish: 'Publish an app', edit: 'Change a resource', unpublish: 'Stop publishing' };
	const buttons = { connect: 'Connect', 'take-over': 'Take it over', update: 'Update Newt', restart: 'Restart Newt', disconnect: 'Disconnect', key: 'Save the key', 'forget-key': 'Forget the key', publish: 'Publish', edit: 'Save', unpublish: 'Stop publishing' };
</script>

{#if pg}
<section aria-labelledby="pg-h" class="card ra">
	<div class="dhead">
		<div><div class="kind">Pangolin site</div><h2 id="pg-h">Pangolin</h2></div>
		<span class="pill" class:ok={pill === 'Connected'} class:warn={down} class:idle={pill === 'Off' || pill === 'Working…'}>{pill}</span>
	</div>
	<p class="lead">Connects the NAS to your <strong>Pangolin</strong> server (on a VPS, usually) through a WireGuard tunnel the NAS opens. Pangolin gives each app a public name with a certificate and, if you want, its own sign-in, and sends the traffic down the tunnel. Nothing at home is open to the internet.</p>
	{#if err}<p class="note err" role="alert">{err}</p>{/if}

	{#if plan}
		<div class="stack">
			<h3>{titles[plan.action]}: the plan</h3>
			{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
			<div>
				<div class="small muted" style="margin-bottom: 6px">What Packrat will do{plan.commands.some((c) => c.startsWith('curl')) ? ' (the download as a job)' : ''}</div>
				<pre class="code mono">{plan.commands.join('\n')}</pre>
			</div>
			{#each plan.notes as n, i (i)}<p class="note {warns(n) ? 'warn' : 'info'}">{n}</p>{/each}
			<div class="row actions">
				<span class="mono small muted">{plan.pkr}</span>
				<span class="spacer"></span>
				<button class="btn" onclick={() => (plan = null)}>Cancel</button>
				<button class={['disconnect', 'unpublish', 'forget-key'].includes(plan.action) ? 'btn danger' : 'primary'} disabled={busy || readOnly} onclick={apply}>{busy ? 'Working…' : buttons[plan.action]}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to apply it.</p>{/if}
		</div>
	{:else if pg.job}
		<p class="note info" role="status">{pg.job.title}: {pg.job.progress_text || pg.job.state}… <a href="/jobs?job={pg.job.id}">job {pg.job.id}</a></p>
	{:else if form}
		<div class="stack">
			<h3>{pg.connected ? 'Change the site' : 'Connect to Pangolin'}</h3>
			<div class="grid">
				<label class="field">Endpoint<input class="mono" placeholder="https://pangolin.example.com" bind:value={form.endpoint} /></label>
				<label class="field">Newt ID<input class="mono" autocomplete="off" bind:value={form.newt_id} /></label>
				<label class="field">Secret{#if pg.connected}<span class="muted" style="font-weight: 400"> (empty: keep the saved one)</span>{/if}<input class="mono" type="password" autocomplete="off" bind:value={form.secret} /></label>
			</div>
			<label class="field">Or paste the whole <span class="mono">newt --id … --secret … --endpoint …</span> line or the Docker Compose block the dashboard shows: Packrat reads the three values from it.
				<textarea class="mono" rows="3" bind:value={form.paste}></textarea>
			</label>
			<p class="small" style="margin: 0; color: var(--t2); line-height: 1.5">Packrat downloads Newt’s release from GitHub, checks its checksum, puts it in <span class="mono">/usr/local/libexec/packrat/newt</span> and runs it as <span class="mono">packrat-newt.service</span>. A newer Newt is offered with Packrat’s updates.</p>
			<div class="row actions">
				<span class="mono small muted">pkr pangolin connect --endpoint URL --newt-id ID</span>
				<span class="spacer"></span>
				<button class="btn" onclick={() => (form = null)}>Cancel</button>
				<button class="primary" disabled={busy || !(form.paste.trim() || (form.endpoint.trim() && form.newt_id.trim()))} onclick={() => review('connect')}>Review…</button>
			</div>
		</div>
	{:else if pub}
		<div class="stack">
			<h3>{pub.edit ? `Change ${pub.edit.host}` : 'Publish an app'}</h3>
			{#if !pub.edit}
				<label class="field">What to publish
					<select value={pub.pick} onchange={(e) => pick(e.currentTarget.value)}>
						<option value="" disabled>Pick an app, a reverse proxy name, or an address</option>
						{#each choices as c (c.v)}<option value={c.v}>{c.label}</option>{/each}
					</select>
				</label>
			{/if}
			<div class="grid">
				{#if !pub.edit}
					<label class="field">Public name<input class="mono" placeholder="photos" bind:value={pub.name} /></label>
					{#if !pub.name.includes('.') && pg.api.domains.length > 1}
						<label class="field">Under<select bind:value={pub.domain}>{#each pg.api.domains as d (d.id)}<option value={d.id}>{d.name}</option>{/each}</select></label>
					{/if}
				{/if}
				{#if pub.edit || pub.pick === 'other'}
					<label class="field">Goes to (on the NAS’s side)<input class="mono" placeholder="localhost:2283" bind:value={pub.to} /></label>
				{/if}
			</div>
			{#if pub.edit || pub.pick === 'other'}
				<label class="check"><input type="checkbox" bind:checked={pub.https} /><span>The app speaks https</span></label>
			{/if}
			<label class="check"><input type="checkbox" bind:checked={pub.sign_in} /><span><strong>Pangolin’s sign-in first</strong><br /><span class="muted">Visitors sign in to Pangolin before they reach the app. Off: anyone on the internet reaches it.</span></span></label>
			{#if !pub.edit && pub.name && !pub.name.includes('.')}<p class="small muted" style="margin: 0">Answers at <span class="mono">https://{pub.name}.{pg.api.domains.find((d) => d.id === pub.domain)?.name ?? '…'}</span></p>{/if}
			<div class="row actions">
				{#if pub.edit}<button class="btn danger" disabled={busy} onclick={() => review('unpublish')}>Stop publishing…</button>{/if}
				<span class="spacer"></span>
				<button class="btn" onclick={() => (pub = null)}>Cancel</button>
				<button class="primary" disabled={busy || !pub.to.trim() || (!pub.edit && !pub.name.trim())} onclick={() => review(pub.edit ? 'edit' : 'publish')}>Review…</button>
			</div>
		</div>
	{:else if !pg.supported}
		<p class="small muted" style="margin: 0">There’s no Newt release for this system’s architecture: Packrat runs Newt on x86-64 and ARM64.</p>
	{:else if !pg.connected}
		<div class="box">
			<div style="flex: 1; min-width: 0">
				<div style="font-weight: 600">Not connected</div>
				<div class="small" style="color: var(--t2); line-height: 1.5; margin-top: 4px">First add a site of type <strong>Newt</strong> in your Pangolin dashboard (Sites › Add site); it shows an endpoint, an ID and a secret. Paste them here and Packrat runs Newt for you.</div>
			</div>
			<button class="primary" disabled={busy} onclick={startConnect}>Connect to Pangolin…</button>
		</div>
		<p class="small muted" style="margin: 0">Rather run Newt in a container? Make it a stack under Docker and leave this off: connecting here as well makes a second connection for the site.</p>
		{#each others as o (o.unit)}<p class="note warn">Newt runs outside Packrat as <span class="mono">{o.unit}</span>, but Packrat can’t tell which site: {o.why_not}. Connecting here to the same site would make a second connection for it.</p>{/each}
	{:else}
		{#if down}
			<div class="alertbox" role="status">
				<div style="font-weight: 600">The tunnel is down since {at(pg.down_since)} ({mins(pg.down_since)} {mins(pg.down_since) === 1 ? 'minute' : 'minutes'})</div>
				<div class="small" style="line-height: 1.5">{#if ext?.missing}<span class="mono">{ext.unit}</span> isn’t on this system any more.{:else if !ext && !pg.installed}Newt isn’t installed: connect again to download it.{:else}Newt can’t reach <span class="mono">{host(pg.endpoint)}</span>{#if pg.last_error}: the last try said “{pg.last_error}”{/if}.{/if} Your published apps don’t answer from the internet until it’s back.{mins(pg.down_since) >= 10 ? ' An alert went out after 10 minutes.' : ''}</div>
				<div class="row" style="gap: 8px; flex-wrap: wrap">
					{#if ext ? !ext.missing : pg.installed}<button class="btn" disabled={busy || readOnly} onclick={() => review('restart')}>Restart Newt</button>{:else}<button class="btn" disabled={busy} onclick={startConnect}>Connect again…</button>{/if}
					<button class="btn" onclick={showLog}>{log ? 'Hide the log' : 'Show the log'}</button>
				</div>
			</div>
		{/if}
		{#if ext && !ext.missing}
			<div class="box">
				<div style="flex: 1; min-width: 0">
					<div style="font-weight: 600">Newt runs as <span class="mono">{ext.unit}</span>, set up outside Packrat</div>
					<div class="small" style="color: var(--t2); line-height: 1.5; margin-top: 4px">Packrat read the site from {ext.from.length ? ext.from.join(', ') : ext.unit} and shows it, publishes through it and restarts it, but doesn’t change or update it. {#if ext.take_over}Take it over to run the same site as Packrat’s own <span class="mono">packrat-newt.service</span>: no privileges, updated with Packrat. What the site publishes stays.{:else}Packrat can’t take it over: {ext.why_not}.{/if}</div>
				</div>
				{#if ext.take_over}<button class="btn" disabled={busy} onclick={() => review('take-over')}>Take it over…</button>{/if}
			</div>
		{/if}
		{#each others as o (o.unit)}
			<p class="note warn">{#if o.newt_id === pg.newt_id}Another Newt runs this site outside Packrat, as <span class="mono">{o.unit}</span>: the two fight over its tunnel. Stop it: <span class="mono">systemctl disable --now {o.unit}</span>.{:else}<span class="mono">{o.unit}</span> runs another Pangolin site ({o.newt_id || 'unknown'}) outside Packrat.{/if}</p>
		{/each}
		{#if pg.update_available && !ext}
			<div class="note info row" style="gap: 10px; flex-wrap: wrap; align-items: center"><span class="spacer">Newt {pg.available} comes with this Packrat (installed: {pg.version}).</span><button class="btn" disabled={busy} onclick={() => review('update')}>Update Newt…</button></div>
		{/if}
		<dl class="facts big">
			{#if pg.api?.site_name}<dt>Site</dt><dd>{pg.api.site_name} (in org {pg.api.org})</dd>{/if}
			<dt>Endpoint</dt><dd class="mono">{host(pg.endpoint)}</dd>
			<dt>Tunnel</dt><dd>{down ? `Down since ${at(pg.down_since)}` : pg.up_since ? `Up since ${at(pg.up_since)}` : 'Up'}</dd>
			<dt>Runs as</dt><dd><span class="mono">{pg.unit}</span>{ext ? ' (set up outside Packrat)' : ''}</dd>
			{#if ext ? ext.version : pg.version}<dt>Newt</dt><dd class="mono">{ext ? ext.version : pg.version}</dd>{/if}
		</dl>
		{#if log}<pre class="code mono log">{log.length ? log.join('\n') : 'Nothing logged yet.'}</pre>{/if}

		{#if pg.api}
			{#if pg.api.error}
				<p class="note warn">{pg.api.error}</p>
			{:else}
				<div>
					<div class="row" style="align-items: center; margin-bottom: 6px">
						<h3 style="flex: 1">Published through this site <span class="muted" style="font-weight: 400">· {res.length} {res.length === 1 ? 'resource' : 'resources'}</span></h3>
						<button class="btn" disabled={busy} onclick={() => startPublish()}>Publish an app…</button>
					</div>
					<div class="peers">
						<div class="ph"><span>Public name</span><span>Goes to</span><span>Sign-in</span><span></span></div>
						{#each res as r (r.id)}
							<div class="pr">
								<span class="cut"><span class="mono" style="font-weight: 500">{r.host || `${r.name} (${r.mode} port ${r.proxy_port})`}</span>{#if app(r)}<span class="small" style="display: block; color: var(--t2)">{app(r)}</span>{/if}</span>
								<span class="mono small cut">{r.targets.map(to).join(', ') || '—'}</span>
								<span class="small" class:open={r.open}>{r.sign_in.length ? r.sign_in.join(', ') : 'Off'}</span>
								<span>{#if r.mode === 'http' && r.targets.length}<button class="linkish" disabled={busy} onclick={() => startPublish(r)}>Edit…</button>{/if}</span>
							</div>
						{:else}
							<div class="pr"><span class="muted small">Nothing yet: Publish an app…, or add a resource in Pangolin’s dashboard with this site as its target.</span></div>
						{/each}
					</div>
				</div>
				{#each selfOpen as r (r.id)}
					<p class="note warn"><span class="mono">{r.host}</span> puts this NAS’s web UI on the internet with Pangolin’s sign-in off. Anyone can reach Packrat’s login page. Turn Pangolin’s sign-in on, or limit it to your own addresses.</p>
				{/each}
				<p class="small muted" style="margin: 0; line-height: 1.5">Read and changed with Pangolin’s API, using the key saved below. Resources on other sites aren’t shown. Publish an app… offers the stacks’ ports and the reverse proxy’s names, like Overview’s Add shortcut.</p>
			{/if}
			<div class="row" style="gap: 8px; align-items: center; flex-wrap: wrap">
				<span class="small muted spacer">API key saved · <span class="mono">{pg.api.url}</span> · organization <span class="mono">{pg.api.org}</span></span>
				<button class="linkish" disabled={busy} onclick={() => { key = { api_url: pg.api.url, org: pg.api.org, api_key: '' }; review('forget-key'); }}>Forget the key…</button>
			</div>
		{:else}
			<div class="box col">
				<div style="font-weight: 600">See and publish apps from here <span class="muted" style="font-weight: 400">(optional)</span></div>
				<div class="small" style="color: var(--t2); line-height: 1.5">Without a key, you add resources in Pangolin’s dashboard and pick this site as their target. With an API key for your organization (Pangolin › API keys, with Resources and Targets), Packrat lists what this site publishes and can publish an app.</div>
				<div class="grid">
					<label class="field">API address<input class="mono" placeholder={`https://api.${host(pg.endpoint).replace(/^[^.]+\./, '').replace(/:\d+$/, '')}/v1`} bind:value={key.api_url} /></label>
					<label class="field">Organization ID<input class="mono" placeholder="home" bind:value={key.org} /></label>
					<label class="field">API key<input class="mono" type="password" autocomplete="off" bind:value={key.api_key} /></label>
				</div>
				<div class="row" style="gap: 8px; flex-wrap: wrap">
					<a class="btn linkbtn" href={pg.endpoint} target="_blank" rel="noopener">Open Pangolin’s dashboard</a>
					<button class="primary" disabled={busy || !key.api_url.trim() || !key.org.trim() || !key.api_key.trim()} onclick={() => review('key')}>Save the key…</button>
				</div>
			</div>
		{/if}

		<div class="row actions">
			<span class="mono small muted">pkr pangolin · pkr pangolin resources · pkr pangolin publish NAME --to HOST:PORT</span>
			<span class="spacer"></span>
			{#if !down}<button class="btn" onclick={showLog}>{log ? 'Hide the log' : 'Show the log'}</button>{/if}
			<button class="btn" disabled={busy} onclick={startConnect}>Change the site…</button>
			{#if ext?.missing}<button class="btn danger" disabled={busy} onclick={() => review('disconnect')}>Forget it…</button>{:else if !ext}<button class="btn danger" disabled={busy} onclick={() => review('disconnect')}>Disconnect…</button>{/if}
		</div>
	{/if}
</section>
{/if}

<style>
	.ra { display: flex; flex-direction: column; gap: 14px; }
	.stack { display: flex; flex-direction: column; gap: 10px; }
	h3 { margin: 0; font-size: 14px; font-weight: 600; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; }
	.box { display: flex; flex-wrap: wrap; gap: 14px; align-items: flex-start; padding: 14px; border-radius: 10px; border: 1px solid var(--bd); background: var(--bg); }
	.box.col { flex-direction: column; align-items: stretch; }
	.alertbox { display: flex; flex-direction: column; gap: 8px; padding: 14px 16px; border-radius: 10px; border: 1px solid var(--wn); background: var(--ws); color: var(--wn); }
	.alertbox .small { color: var(--tx); }
	.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); gap: 12px; }
	.field { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.field input, .field select { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 13px; }
	.field textarea { padding: 10px 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 12px; font-weight: 400; resize: vertical; }
	.check { display: flex; gap: 10px; align-items: flex-start; font-size: 13px; line-height: 1.45; }
	.check input { margin: 2px 0 0; width: 18px; height: 18px; flex: none; }
	.check strong { font-weight: 500; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }
	.log { max-height: 320px; overflow: auto; }
	.actions { gap: 8px; flex-wrap: wrap; align-items: center; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.linkbtn { display: inline-flex; align-items: center; text-decoration: none; }
	.linkish { border: 0; padding: 0; background: none; color: var(--ac); font: inherit; font-size: 13px; cursor: pointer; text-decoration: underline; }
	.primary:disabled, .btn:disabled, .linkish:disabled { opacity: 0.55; cursor: not-allowed; }
	.btn { min-height: 44px; }
	.danger { color: var(--er); }
	.open { color: var(--wn); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.err { background: var(--es); color: var(--er); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.peers { border: 1px solid var(--bd); border-radius: 10px; overflow-x: auto; }
	.ph, .pr { display: grid; grid-template-columns: 1.6fr 1.2fr 0.9fr 60px; gap: 12px; align-items: center; padding: 8px 14px; border-bottom: 1px solid var(--bd); font-size: 13px; min-width: 520px; }
	.pr:last-child { border-bottom: 0; }
	.ph { font-size: 12px; color: var(--mu); }
	.cut { overflow: hidden; text-overflow: ellipsis; min-width: 0; }
</style>
