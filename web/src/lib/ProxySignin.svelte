<script>
	// Network › Reverse proxy › Sign-in in front of apps (Phase 25; design
	// canvas/proxy-signin): the provider, set up once for every name.
	import { signinState, lasts, lastsText, verifyHow } from './proxysignin.js';

	// form: what's typed, null while closed; the card keeps it while a plan shows
	let { px, form = $bindable(null), busy = false, readOnly = false, onreview } = $props();
	let copied = $state('');
	const f = $derived(form ?? {});
	const s = $derived(px.signin);
	const st = $derived(signinState(s));
	// the provider's own name never asks for a sign-in: no callback for it
	const host = (u) => u.replace(/^https?:\/\//, '').split(/[/:]/)[0].toLowerCase();
	const each = $derived((px.callbacks_each ?? []).filter((u) => host(u) !== host(f.issuer?.trim() ?? '')));
	const callbacks = $derived(f.provider === 'oidc' ? each : (px.callbacks ?? []).filter((c) => each.some((u) => host(c) === host(u) || host(c) === host(u).replace(/^[^.]+/, '*'))));
	const idName = $derived(f.provider === 'oidc' ? 'the provider' : 'Pocket ID');
	const sameClient = $derived(!!s && s.client_id === f.client_id?.trim());
	const cmd = $derived(`pkr proxy signin set ${f.issuer?.trim() || 'https://id.example.com'} --client-id ${f.client_id?.trim() || 'ID'}${f.provider === 'oidc' ? ' --provider oidc' : ''}${f.app_client?.trim() ? ` --app-client ${f.app_client.trim()}` : s?.app_client ? ' --app-client none' : ''}${f.hours !== 24 ? ` --lasts ${f.hours / 24}d` : ''}${f.api_key ? ' --api-key' : f.no_api_key ? ' --no-api-key' : ''}`);

	function edit() {
		form = { provider: s?.provider ?? 'pocket-id', issuer: s?.issuer ?? '', client_id: s?.client_id ?? '', app_client: s?.app_client ?? '', client_secret: '', hours: s?.hours ?? 24, api_key: '', no_api_key: false };
	}
	async function copy(t) {
		try { await navigator.clipboard.writeText(t); copied = t; setTimeout(() => (copied = ''), 2000); } catch { copied = ''; }
	}
	function review() {
		onreview({ action: 'signin', setup: { ...f, issuer: f.issuer.trim(), client_id: f.client_id.trim(), app_client: f.app_client.trim(), client_secret: f.client_secret.trim(), api_key: f.provider === 'oidc' ? '' : f.api_key.trim() } });
	}
</script>

<section class="box" aria-labelledby="pxs-h">
	<div class="top"><h3 id="pxs-h">Sign-in in front of apps</h3><span class="pill {st[1]}">{st[0]}</span></div>
	{#if form}
		<div class="grid">
			<label>Provider<select bind:value={form.provider}><option value="pocket-id">Pocket ID</option><option value="oidc">Another OpenID Connect provider</option></select></label>
			<label>Its address<input class="mono" placeholder="https://id.example.com" bind:value={form.issuer} /></label>
		</div>
		<div class="stack">
			<h4>1. In {idName}, add an OIDC client with {callbacks.length === 1 ? 'this callback URL' : 'these callback URLs'}</h4>
			{#each callbacks as c (c)}
				<div class="copy mono"><span>{c}</span><button type="button" class="btn" aria-label="Copy {c}" onclick={() => copy(c)}>{copied === c ? 'Copied' : 'Copy'}</button></div>
			{:else}
				<p class="hint">Add a name above first: each name’s domain needs one.</p>
			{/each}
			<p class="hint">{f.provider === 'oidc' ? 'One for each name.' : 'One for each domain your names are on.'} Turn on PKCE for the client. Later, a name on a new domain needs one more; Packrat tells you which.</p>
			{#if f.provider !== 'oidc'}<p class="hint">Only people whose email address is verified can sign in. {verifyHow}</p>{/if}
		</div>
		<div class="stack">
			<h4>2. Copy the client’s details here</h4>
			<div class="grid">
				<label>Client ID<input class="mono" bind:value={form.client_id} autocomplete="off" /></label>
				<label>Client secret<input class="mono" type="password" bind:value={form.client_secret} autocomplete="off" /><span class="hint">Kept root-only on the NAS, never shown again.{sameClient ? ' Empty: keep the saved one.' : ''}</span></label>
			</div>
		</div>
		<div class="grid">
			<label>A sign-in lasts
				<select bind:value={form.hours}>
					{#each lasts as [h, t] (h)}<option value={h}>{t}</option>{/each}
					{#if !lasts.some(([h]) => h === f.hours)}<option value={form.hours}>{lastsText(f.hours)}</option>{/if}
				</select>
				<span class="hint">Someone you remove in {idName} can still open the apps until this ends.</span>
			</label>
			{#if f.provider !== 'oidc'}
				<label><span>API key <span class="opt">(optional)</span></span><input class="mono" type="password" bind:value={form.api_key} disabled={form.no_api_key} autocomplete="off" /><span class="hint">To pick groups and people from a list. Give it only <span class="mono">users:read</span> and <span class="mono">groups:read</span>.{s?.key ? ' Empty: keep the saved one.' : ''}</span></label>
				{#if s?.key}<label class="check"><input type="checkbox" bind:checked={form.no_api_key} onchange={() => (form.api_key = '')} /> Remove the saved API key</label>{/if}
			{/if}
		</div>
		<div class="grid">
			<label><span>Phone app’s client ID <span class="opt">(optional)</span></span><input class="mono" bind:value={form.app_client} autocomplete="off" /><span class="hint">For an app that signs in with {idName} itself. Add a public client for it there. It can open every name here that its user may.</span></label>
		</div>
		<div class="row">
			<span class="spacer"></span>
			<button type="button" class="btn" onclick={() => (form = null)}>Cancel</button>
			<button type="button" class="primary" disabled={busy || !f.issuer.trim() || !f.client_id.trim() || (!sameClient && !f.client_secret.trim())} onclick={review}>{busy ? 'Checking…' : 'Check and review'}</button>
		</div>
		<p class="mono hint wrap">{cmd}</p>
	{:else if s}
		<dl>
			<div><dt>Provider</dt><dd class="mono">{s.issuer.replace('https://', '')}</dd></div>
			<div><dt>A sign-in lasts</dt><dd>{lastsText(s.hours)}</dd></div>
			<div><dt>Groups and people</dt><dd>{s.key ? 'Read with an API key' : 'Written by hand'}</dd></div>
			{#if s.app_client}<div><dt>Phone app’s client ID</dt><dd class="mono">{s.app_client}</dd></div>{/if}
			<div><dt>oauth2-proxy</dt><dd>{s.version || 'Not installed'}{s.running ? ' · running' : ''}</dd></div>
		</dl>
		{#if s.error}<p class="note err">{s.issuer.replace('https://', '')}: {s.error}</p>{/if}
		<div class="row">
			<button type="button" class="btn" disabled={busy} onclick={edit}>Change…</button>
			<button type="button" class="btn danger" disabled={busy || readOnly || s.names > 0} aria-describedby="pxs-off" onclick={() => onreview({ action: 'signin-off' })}>Turn off…</button>
			{#if s.names > 0}<span id="pxs-off" class="hint">{s.names} {s.names === 1 ? 'name requires' : 'names require'} a sign-in. Turn it off for {s.names === 1 ? 'it' : 'them'} first, so that no app opens to everyone by surprise.</span>{/if}
		</div>
		<p class="mono hint">pkr proxy signin</p>
	{:else}
		<p class="lead">For apps without a login of their own, or with one you’d rather not use: a name can ask for a sign-in with Pocket ID, or another OpenID Connect provider, before it opens the app. You choose for each name.</p>
		<div><button type="button" class="btn" disabled={busy} onclick={edit}>Set up…</button></div>
	{/if}
</section>

<style>
	.box { display: flex; flex-direction: column; gap: 14px; padding: 14px; border: 1px solid var(--bd); border-radius: 10px; }
	.top { display: flex; align-items: center; gap: 12px; }
	h3 { margin: 0; flex: 1; font-size: 14px; font-weight: 600; }
	h4 { margin: 0; font-size: 13px; font-weight: 500; }
	.pill.err { background: var(--es); color: var(--er); }
	.stack { display: flex; flex-direction: column; gap: 8px; }
	.grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; align-items: start; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; min-width: 0; }
	label.check { flex-direction: row; align-items: center; gap: 8px; min-height: 44px; }
	label.check input { min-height: 0; width: 18px; height: 18px; }
	input, select { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font: inherit; font-size: 13px; min-width: 0; }
	.copy { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 6px 6px 6px 12px; border: 1px solid var(--bd); border-radius: 8px; background: var(--bg); font-size: 12px; }
	.copy span { flex: 1 1 200px; min-width: 0; overflow-wrap: anywhere; }
	.opt, .hint { font-size: 12px; font-weight: 400; color: var(--mu); line-height: 1.5; }
	.hint, .lead { margin: 0; }
	.lead { font-size: 13px; color: var(--t2); line-height: 1.5; }
	.wrap { overflow-wrap: anywhere; }
	.row { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
	.row .hint { flex: 1 1 200px; }
	dl { margin: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(140px, 1fr)); gap: 12px 16px; }
	dl div { min-width: 0; }
	dt { font-size: 12px; color: var(--mu); }
	dd { margin: 2px 0 0; font-size: 13px; overflow-wrap: anywhere; }
	dd.mono { font-size: 12px; }
	.btn { min-height: 44px; }
	.danger { color: var(--er); }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.note.err { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; background: var(--es); color: var(--er); }
</style>
