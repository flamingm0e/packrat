<script>
	// Network › Reverse proxy (Phase 10, owner 2026-12-12; design
	// NetworkVLANProxy.dc.html): Caddy, off until turned on, never while
	// another program holds port 80 or 443; names for apps, each with a
	// public (Let's Encrypt) or a home-only (Caddy's own) certificate.
	// Public names can be proved with DNS instead (owner, 2026-12-13):
	// Packrat gets their certificates itself, no open ports. A name can ask
	// for a sign-in first (Phase 25; design canvas/proxy-signin).
	import LogLink from '#lib/LogLink.svelte';
	import { api, applyReviewed, changedNote, apiPath } from './api.js';
	import { hidden, poll, SLOW_LIMIT } from './poll.js';
	import ProxyRule from './ProxyRule.svelte';
	import ProxySignin from './ProxySignin.svelte';
	import { noRule, ruleOf, ruleQuery, ruleReady, ruleFlags, whoText } from './proxysignin.js';

	let { readOnly = false, onchange = () => {} } = $props();
	let px = $state(null), plan = $state(null), pending = $state(null), busy = $state(false), err = $state('');
	let name = $state(''), to = $state(''), other = $state(''), cert = $state('public');
	// editing a name: where it goes and its certificate (owner, 2026-12-14)
	let editing = $state(''), eTo = $state(''), eOther = $state(''), eCert = $state('public');
	let rule = $state(noRule()), eRule = $state(noRule()), was = $state(''), signinForm = $state(null);
	let dnsEdit = $state(false), dnsProvider = $state('cloudflare'), dnsToken = $state(''), dnsSame = $state(false);

	async function load(signal) {
		try { px = await api.proxy(signal); } catch (e) { err = e.message; }
	}
	$effect(() => poll(load, () => (px?.job || px?.routes?.some((r) => r.issuing) ? 3000 : 30000), hidden, SLOW_LIMIT));

	const target = $derived(to === '__other' ? other.trim() : to);
	const holders = $derived.by(() => {
		const seen = new Set();
		const out = [];
		for (const h of px?.holders ?? []) {
			const who = h.service ? (h.stack ? `${h.service}|${h.stack}` : `${h.service}|`) : h.program || 'a program';
			if (!seen.has(who)) { seen.add(who); out.push({ ...h, ports: (px.holders.filter((x) => (x.service ? `${x.service}|${x.stack ?? ''}` : x.program || 'a program') === who).map((x) => x.port)) }); }
		}
		return out;
	});

	async function review(q) {
		busy = true; err = '';
		try { pending = q; plan = await api.proxyPlan(q); } catch (e) { err = e.message; pending = null; } finally { busy = false; }
	}
	async function apply() {
		busy = true; err = '';
		try {
			const { replanned, gone } = await applyReviewed(api.proxyPlan, api.proxyApply, pending, plan);
			if (replanned || gone) { plan = replanned ?? null; if (gone) { err = gone; pending = null; } await load(); return; }
			if (pending.action === 'add') { name = ''; other = ''; rule = noRule(); }
			if (pending.action === 'set') editing = '';
			if (pending.action === 'signin') signinForm = null;
			plan = null; pending = null;
			await load(); onchange();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	async function saveDNS(q) {
		busy = true; err = '';
		try { px = await api.proxyDNS(q); dnsEdit = false; dnsToken = ''; } catch (e) { err = e.message; } finally { busy = false; }
	}
	async function renew(n) {
		busy = true; err = '';
		try { px = await api.proxyRenew(n); } catch (e) { err = e.message; } finally { busy = false; }
	}
	function editDNS() {
		dnsProvider = px.dns?.provider ?? px.ddns_provider ?? 'cloudflare';
		dnsSame = px.dns ? px.dns.same_as_ddns : px.ddns_provider === dnsProvider;
		dnsToken = ''; dnsEdit = true;
	}
	const provName = { cloudflare: 'Cloudflare', duckdns: 'DuckDNS' };
	const canSame = $derived(px?.ddns_provider === dnsProvider);
	const keepToken = $derived(px?.dns?.provider === dnsProvider && !px.dns.same_as_ddns);
	const usesDNS = $derived((px?.routes ?? []).some((r) => r.cert === 'dns'));
	function certText(r) {
		const kind = r.cert === 'home' ? 'Home only' : r.cert === 'dns' ? 'Public · DNS' : 'Public';
		if (r.issuing) return `${kind} · getting it…`;
		if (r.valid_until) return `${kind} · valid to ${until(r.valid_until)}`;
		if (r.cert_error) return `${kind} · failed`;
		return `${kind} · not issued yet`;
	}
	const until = (t) => new Date(t).toLocaleDateString(undefined, { day: 'numeric', month: 'short' });
	const label = { on: 'Turn on the reverse proxy', off: 'Turn off the reverse proxy', add: 'Add the name', set: 'Save the change', remove: 'Remove the name', signin: 'Set up sign-in', 'signin-off': 'Turn off sign-in' };
	function edit(r) {
		editing = r.name; eCert = r.cert; eRule = ruleOf(r.signin); was = JSON.stringify(ruleQuery(eRule));
		const known = px.apps.some((a) => a.to === r.to);
		eTo = known ? r.to : '__other'; eOther = known ? '' : r.to;
	}
	const eTarget = $derived(eTo === '__other' ? eOther.trim() : eTo);
	const ruled = $derived(JSON.stringify(ruleQuery(eRule)) !== was);
	const certFlag = { public: '--public', dns: '--by-dns', home: '--home' };
	const signed = $derived((px?.routes ?? []).filter((r) => r.signin));
	const down = $derived(px?.signin && signed.length > 0 && !px.job && (!px.signin.running || px.signin.answers === false));
	const selfPort = $derived(px?.apps.find((a) => a.label.startsWith('Packrat '))?.to);
</script>

{#if px}
<section aria-labelledby="px-h" class="card px">
	<div class="dhead">
		<div><div class="kind">Caddy</div><h2 id="px-h">Reverse proxy</h2></div>
		<span class="pill" class:ok={px.on && px.running} class:warn={px.on && !px.running} class:idle={!px.on}>{px.on ? (px.running ? `On · ${px.routes.length} ${px.routes.length === 1 ? 'name' : 'names'}` : 'Caddy stopped') : 'Off'}</span>
	</div>
	<p class="lead">Friendly names for your apps, with HTTPS: <span class="mono">jellyfin.home.example.org</span> instead of an address and port. Packrat runs <strong>Caddy</strong> on ports 80 and 443 and keeps its certificates up to date. Off until you turn it on.</p>
	{#if px.on}<LogLink service="caddy">Caddy’s log</LogLink>{/if}
	{#if err}<p class="note err" role="alert">{err}</p>{/if}

	{#if holders.length && !plan}
		<p class="note warn"><strong>Another program uses port 80 or 443:</strong> {#each holders as h, i (i)}{i ? ', ' : ''}{#if h.service}<span class="mono">{h.service}</span>{h.stack ? ' (a container in the stack ' : ' (a container'}{#if h.stack}<span class="mono">{h.stack}</span>{/if}){:else}<span class="mono">{h.program || 'a program'}</span>{/if} on {h.ports.join(' and ')}{/each}. {px.on ? 'Caddy can’t serve names while it does.' : 'Packrat won’t start its proxy beside it: keep using that one, or stop it first.'}</p>
	{/if}

	{#if down && !plan}
		<p class="note err" role="alert"><strong>{px.signin.running ? `${px.signin.provider === 'pocket-id' ? 'Pocket ID' : 'The sign-in provider'} doesn’t answer.` : 'The sign-in service isn’t running.'}</strong>
			{#if px.signin.running}Nobody new can sign in to {signed.map((r) => r.name).join(', ')}. People already signed in can go on until their sign-in ends. Those names stay closed to everyone else.{:else}{signed.map((r) => r.name).join(', ')} {signed.length === 1 ? 'is' : 'are'} closed to everyone until it runs again. <LogLink service="packrat-signin">Its log</LogLink>{/if}</p>
	{/if}

	{#if plan}
		<div class="stack">
			<h3>{label[plan.action]}: the plan</h3>
			{#if plan.replanned}<p class="note warn" role="status">{changedNote}</p>{/if}
			<pre class="code mono">{plan.commands.join('\n')}</pre>
			{#each plan.notes as n, i (i)}<p class="note info">{n}</p>{/each}
			{#each plan.warnings as w, i (i)}<p class="note warn">{w}</p>{/each}
			<div class="row actions">
				<span class="mono small muted">{plan.pkr}</span>
				<span class="spacer"></span>
				<button class="btn" onclick={() => { plan = null; pending = null; }}>Cancel</button>
				<button class={plan.action === 'off' || plan.action === 'remove' || plan.action === 'signin-off' ? 'btn danger' : 'primary'} disabled={busy || readOnly} onclick={apply}>{busy ? 'Working…' : label[plan.action]}</button>
			</div>
			{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to apply it.</p>{/if}
		</div>
	{:else if px.job}
		<p class="note info" role="status">{px.job.title}: {px.job.progress_text || px.job.state}… <a href="/jobs?job={px.job.id}">job {px.job.id}</a></p>
	{:else if !px.supported}
		<p class="small muted" style="margin: 0">Packrat sets the reverse proxy up on AlmaLinux 10, Fedora and Debian 13.</p>
	{:else if !px.on}
		<div><button class="primary" disabled={busy || holders.length > 0} onclick={() => review({ action: 'on' })}>Turn on the reverse proxy…</button></div>
		<p class="small muted mono" style="margin: 0">pkr proxy on</p>
	{:else}
		<div class="routes">
			<div class="rh"><span>Name</span><span>Goes to</span><span>Certificate</span><span>Sign-in</span><span></span></div>
			{#each px.routes as r (r.name)}
				<div class="rr">
					<a class="mono small" href="https://{r.name}" target="_blank" rel="noopener">{r.name}</a>
					<span class="mono small to">{(px.apps.find((a) => a.to === r.to)?.label.replace(/ · \d+$/, '') ?? '') + (px.apps.some((a) => a.to === r.to) ? ' · ' : '')}{r.to}</span>
					<span class="small" style="color: {r.valid_until && !r.cert_error ? 'var(--ok)' : r.cert_error && !r.issuing ? 'var(--er)' : 'var(--wn)'}">{certText(r)}</span>
					<span class="small" class:muted={!r.signin}>{whoText(r)}</span>
					<button class="btn small-btn" disabled={busy} aria-label="{editing === r.name ? 'Close' : 'Edit'} {r.name}" aria-expanded={editing === r.name} onclick={() => (editing === r.name ? (editing = '') : edit(r))}>{editing === r.name ? 'Close' : 'Edit…'}</button>
				</div>
				{#if editing === r.name}
					<div class="editor">
						<div class="grid">
							<label>Goes to
								<select bind:value={eTo}>
									{#each px.apps as a (a.to)}<option value={a.to}>{a.label}</option>{/each}
									<option value="__other">Another address…</option>
								</select>
							</label>
							<label>Certificate
								<select bind:value={eCert}>
									<option value="public">Public (Let's Encrypt)</option>
									<option value="dns" disabled={!px.dns}>Public, proved with DNS</option>
									<option value="home">Home only (Caddy's own)</option>
								</select>
							</label>
						</div>
						{#if eTo === '__other'}
							<input class="mono" placeholder="192.168.1.30:8123, or https://… for an app serving HTTPS itself" bind:value={eOther} aria-label="Address and port" />
						{/if}
						<ProxyRule bind:rule={eRule} {px} self={eTarget === selfPort} openPort={eTarget === r.to ? r.open_port : null} />
						<div class="row actions">
							<button class="btn danger" disabled={busy} onclick={() => review({ action: 'remove', name: r.name })}>Remove the name…</button>
							<span class="spacer"></span>
							<button class="btn" onclick={() => (editing = '')}>Cancel</button>
							<button class="primary" disabled={busy || !eTarget || (eTarget === r.to && eCert === r.cert && !ruled) || !ruleReady(eRule)} onclick={() => review({ action: 'set', name: r.name, to: eTarget, cert: eCert, ...(ruled ? { signin: ruleQuery(eRule) } : {}) })}>Review</button>
						</div>
						<span class="mono small muted wrap">pkr proxy set {r.name}{eTarget !== r.to ? ` --to ${eTarget}` : ''}{eCert !== r.cert ? ` ${certFlag[eCert]}` : ''}{ruled ? ruleFlags(eRule) : ''}</span>
					</div>
				{/if}
				{#if r.cert === 'dns' && r.cert_error && !r.issuing}
					<div class="rerr">
						<p class="note err">{r.cert_error}{r.valid_until ? ' The current certificate still works until it runs out.' : ''} Packrat tries again within the hour.</p>
						<button class="btn small-btn" disabled={busy || readOnly} onclick={() => renew(r.name)}>Try again now</button>
					</div>
				{/if}
			{:else}
				<div class="rr"><span class="muted small">No names yet: add one below.</span></div>
			{/each}
			<div class="add">
				<input class="mono" placeholder="photos.home.example.org" bind:value={name} aria-label="Name" />
				<select bind:value={to} aria-label="Goes to">
					<option value="" disabled>Goes to…</option>
					{#each px.apps as a (a.to)}<option value={a.to}>{a.label}</option>{/each}
					<option value="__other">Another address…</option>
				</select>
				<select bind:value={cert} aria-label="Certificate">
					<option value="public">Public (Let's Encrypt)</option>
					<option value="dns">Public, proved with DNS</option>
					<option value="home">Home only (Caddy's own)</option>
				</select>
				<button class="primary" disabled={busy || !name.trim() || !target || (cert === 'dns' && !px.dns) || (px.signin && !ruleReady(rule))} onclick={() => review({ action: 'add', name: name.trim().toLowerCase(), to: target, cert, ...(px.signin && rule.require ? { signin: ruleQuery(rule) } : {}) })}>Add</button>
			</div>
			{#if to === '__other'}
				<div class="add" style="padding-top: 0"><input class="mono" placeholder="192.168.1.30:8123, or https://… for an app serving HTTPS itself" bind:value={other} aria-label="Address and port" /></div>
			{/if}
			{#if px.signin && name.trim() && target !== selfPort}
				<div class="inrow"><ProxyRule bind:rule {px} /></div>
			{/if}
			{#if cert === 'dns' && !px.dns && !dnsEdit}
				<p class="note warn inrow">To prove names with DNS, set up the DNS provider below first.</p>
			{/if}
		</div>

		<ProxySignin {px} bind:form={signinForm} {busy} {readOnly} onreview={review} />

		<div class="dns" aria-labelledby="pxd-h">
			<h3 id="pxd-h">Proving names with DNS</h3>
			{#if dnsEdit}
				<p class="small muted" style="margin: 0">Packrat proves a name to Let's Encrypt with a short-lived TXT record at your DNS provider, so no port needs to be open to the internet, and the name can lead to the NAS's home address.</p>
				<div class="grid">
					<label>Provider
						<select bind:value={dnsProvider} onchange={() => (dnsSame = canSame)}><option value="cloudflare">Cloudflare</option><option value="duckdns">DuckDNS</option></select>
					</label>
					{#if canSame}
						<label class="check"><input type="checkbox" bind:checked={dnsSame} /> Use Dynamic DNS's token</label>
					{/if}
					{#if !dnsSame || !canSame}
						<label>Token<input type="password" bind:value={dnsToken} autocomplete="off" /><span class="hint">{dnsProvider === 'cloudflare' ? 'An API token with Zone · DNS · Edit on the zone (Packrat checks it). ' : 'Your DuckDNS token: names under your duckdns.org domains. '}Kept root-only on the NAS, never shown again.{keepToken ? ' Empty: keep the saved one.' : ''}</span></label>
					{/if}
				</div>
				<div class="row" style="gap: 8px">
					<button class="primary" disabled={busy || readOnly || ((!dnsSame || !canSame) && !dnsToken.trim() && !keepToken)} onclick={() => saveDNS({ provider: dnsProvider, token: dnsSame && canSame ? '' : dnsToken.trim(), same_as_ddns: dnsSame && canSame })}>{busy ? 'Saving…' : 'Save'}</button>
					<button class="btn" onclick={() => (dnsEdit = false)}>Cancel</button>
				</div>
			{:else if px.dns}
				<p class="small" style="margin: 0; color: var(--t2)">With <strong>{provName[px.dns.provider]}</strong>, {px.dns.same_as_ddns ? 'using Dynamic DNS’s token' : 'with its own token'}. Packrat renews each certificate 30 days before it runs out.</p>
				<div class="row" style="gap: 8px; flex-wrap: wrap">
					<button class="btn" disabled={busy || readOnly} onclick={editDNS}>Change…</button>
					<button class="btn danger" disabled={busy || readOnly || usesDNS} title={usesDNS ? 'Names are proved with DNS: remove them first' : ''} onclick={() => saveDNS({ provider: '' })}>Turn off</button>
				</div>
			{:else}
				<p class="small muted" style="margin: 0">Not set up. With Cloudflare or DuckDNS, Packrat can get public certificates without opening ports 80 and 443 to the internet.</p>
				<div><button class="btn" disabled={busy || readOnly} onclick={editDNS}>Set up…</button></div>
			{/if}
			{#if px.dns_leftovers?.length}
				<p class="note warn">Packrat couldn't remove {px.dns_leftovers.length === 1 ? 'a TXT record' : 'TXT records'} it made to prove a name: {px.dns_leftovers.join(', ')}. It tries again every hour for a day; you can also delete {px.dns_leftovers.length === 1 ? 'it' : 'them'} at the provider.</p>
			{/if}
			<p class="small muted mono" style="margin: 0">pkr proxy dns cloudflare|duckdns [--same-as-ddns]</p>
		</div>
		<p class="note plain"><strong>Public</strong> certificates come from Let's Encrypt: the name must point at your public address (Dynamic DNS) and your router must forward ports 80 and 443 to the NAS. <strong>Proved with DNS</strong>, they come from Let's Encrypt without open ports: the name can point at the NAS's home address. <strong>Home only</strong> names use Caddy's own certificate authority: install its root once on your devices{#if px.root_ca}{' '}(<a href={apiPath('/api/v1/proxy/root.crt')} download>download it</a>){:else}{' '}(you can download it once there's a home-only name){/if}, and they trust every such name. Either way, the name must lead to this NAS.</p>
		<div class="row actions">
			<span class="mono small muted">pkr proxy add NAME --to HOST:PORT [--home|--by-dns]</span>
			<span class="spacer"></span>
			<button class="btn danger" disabled={busy} onclick={() => review({ action: 'off' })}>Turn off…</button>
		</div>
	{/if}
</section>
{/if}

<style>
	.px { display: flex; flex-direction: column; gap: 14px; }
	.stack { display: flex; flex-direction: column; gap: 10px; }
	h3 { margin: 0; font-size: 14px; font-weight: 600; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; max-width: 820px; }
	.routes { border: 1px solid var(--bd); border-radius: 10px; overflow: hidden; }
	.rh, .rr { display: grid; grid-template-columns: 1.4fr 1.3fr 1fr 1fr 72px; gap: 12px; align-items: center; padding: 8px 14px; border-bottom: 1px solid var(--bd); font-size: 13px; }
	.rh { font-size: 12px; color: var(--mu); }
	.rr a { overflow-wrap: anywhere; }
	.add { display: grid; grid-template-columns: 1.5fr 1.4fr 1fr 72px; gap: 8px; padding: 10px 14px; }
	.to { color: var(--t2); overflow-wrap: anywhere; }
	.rr .btn { padding: 0; }
	.editor { display: flex; flex-direction: column; gap: 14px; padding: 14px; background: var(--bg); border-bottom: 1px solid var(--bd); }
	.wrap { overflow-wrap: anywhere; }
	.add input:only-child { grid-column: 1 / -1; }
	input, select { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font: inherit; font-size: 13px; min-width: 0; }
	.code { margin: 0; padding: 12px 14px; border-radius: 8px; background: var(--code); color: var(--code-tx); font-size: 12px; line-height: 1.6; white-space: pre-wrap; word-break: break-all; }
	.actions { gap: 8px; flex-wrap: wrap; align-items: center; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.btn { min-height: 44px; }
	.small-btn { min-height: 40px; font-size: 13px; }
	.danger { color: var(--er); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.info { background: var(--as); color: var(--at); }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
	.note.plain { background: var(--sb); color: var(--t2); }
	.rerr { display: flex; gap: 10px; align-items: center; padding: 8px 14px; border-bottom: 1px solid var(--bd); }
	.rerr .note { flex: 1; }
	.inrow { margin: 0 14px 10px; }
	.dns { display: flex; flex-direction: column; gap: 10px; padding: 14px; border: 1px solid var(--bd); border-radius: 10px; }
	.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; align-items: start; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	label.check { flex-direction: row; align-items: center; gap: 8px; min-height: 44px; margin-top: 19px; }
	label.check input { min-height: 0; width: 18px; height: 18px; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	@media (max-width: 760px) { .rh { display: none; } .rr, .add { grid-template-columns: 1fr; } .rr .btn { justify-self: start; padding: 0 14px; } .rerr { flex-direction: column; align-items: stretch; } }
</style>
