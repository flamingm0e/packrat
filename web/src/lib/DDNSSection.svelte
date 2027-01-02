<script>
	// Network › Remote access: dynamic DNS (Phase 10, owner 2026-12-12;
	// design NetworkWireGuard.dc.html). Packrat checks the public address
	// every 5 minutes and updates the name when it changes.
	import { api } from './api.js';
	import { visiblePoll } from './poll.js';

	let { readOnly = false, onchange = () => {} } = $props();
	let v = $state(null), editing = $state(false), busy = $state(false), err = $state('');
	let provider = $state('duckdns'), name = $state(''), token = $state(''), url = $state('');

	async function load(signal) { try { v = await api.ddns(signal); } catch (e) { err = e.message; } }
	$effect(() => visiblePoll(load, 60000));

	function edit() {
		provider = v?.provider || 'duckdns'; name = v?.name || ''; token = ''; url = ''; editing = true;
	}
	async function save() {
		busy = true; err = '';
		try {
			v = await api.ddnsSet({ provider, name: name.trim(), token: token.trim() || undefined, url: url.trim() || undefined });
			editing = false; token = ''; url = ''; onchange();
		} catch (e) { err = e.message; } finally { busy = false; }
	}
	async function run(fn) {
		busy = true; err = '';
		try { v = await fn(); onchange(); } catch (e) { err = e.message; } finally { busy = false; }
	}
	const ago = (t) => {
		if (!t || t.startsWith('0001')) return '—';
		const s = (Date.now() - new Date(t)) / 1000;
		return s < 120 ? 'just now' : s < 3600 ? `${Math.round(s / 60)} min ago` : s < 86400 ? `${Math.round(s / 3600)} h ago` : new Date(t).toLocaleString();
	};
	const label = { duckdns: 'DuckDNS', cloudflare: 'Cloudflare', url: 'Update URL' };
</script>

{#if v}
<section class="card sec" aria-labelledby="dd-h">
	<div class="dhead">
		<div><div class="kind">{v.on ? ({ duckdns: 'DuckDNS', cloudflare: 'Cloudflare', url: 'Update URL' })[v.provider] ?? v.provider : 'A name for your home'}</div><h2 id="dd-h">Dynamic DNS</h2></div>
		<span class="pill" class:ok={v.on && !v.error && v.ip} class:warn={v.on && v.error} class:idle={!v.on || (!v.error && !v.ip)}>{!v.on ? 'Off' : v.error ? 'Can’t update' : v.ip ? 'Up to date' : 'Not checked yet'}</span>
	</div>
	<p class="lead">Keeps a name pointing at your home's public address, which your internet provider may change. Packrat checks every 5 minutes and updates the name when the address changes.</p>
	{#if err}<p class="note err" role="alert">{err}</p>{/if}
	{#if v.on && v.error && !editing}<p class="note warn">{v.error}</p>{/if}
	{#if !v.managing}<p class="small muted" style="margin: 0">Read-only mode: Packrat doesn't update the name until it manages this NAS.</p>{/if}

	{#if !v.on || editing}
		<div class="grid">
			<label>Provider
				<select bind:value={provider}><option value="duckdns">DuckDNS</option><option value="cloudflare">Cloudflare</option><option value="url">Another (an update URL)</option></select>
			</label>
			<label>Name<input class="mono" placeholder={provider === 'duckdns' ? 'home.duckdns.org' : 'nas.example.com'} bind:value={name} /></label>
			{#if provider === 'url'}
				<label class="wide">Update URL<input class="mono" type="password" placeholder={'https://provider.example/update?host=…&key=…&ip={ip}'} bind:value={url} autocomplete="off" /><span class="hint">With <span class="mono">{'{ip}'}</span> where the address goes. Kept root-only on the NAS, never shown again.{v.on && v.provider === 'url' ? ' Empty: keep the saved one.' : ''}</span></label>
			{:else}
				<label>Token<input type="password" bind:value={token} autocomplete="off" /><span class="hint">{provider === 'cloudflare' ? 'An API token that can edit the zone’s DNS. ' : ''}Kept root-only on the NAS, never shown again.{v.on && v.provider === provider ? ' Empty: keep the saved one.' : ''}</span></label>
			{/if}
		</div>
		<div class="row" style="gap: 8px">
			<button class="primary" disabled={busy || readOnly || !name.trim()} onclick={save}>{busy ? 'Saving…' : 'Save and update now'}</button>
			{#if editing}<button class="btn" onclick={() => (editing = false)}>Cancel</button>{/if}
		</div>
		{#if readOnly}<p class="small muted" style="margin: 0">Read-only mode: switch to managing to set it up.</p>{/if}
	{:else}
		<dl class="facts big">
			<dt>Name</dt><dd class="mono">{v.name}</dd>
			<dt>Points at</dt><dd class="mono">{v.ip || '—'}</dd>
			<dt>Last checked</dt><dd>{ago(v.checked)}{v.changed && !v.changed.startsWith('0001') ? ` · the address changed ${ago(v.changed)}` : ''}</dd>
			<dt>Provider</dt><dd>{label[v.provider]}</dd>
		</dl>
		<div class="row" style="gap: 8px; flex-wrap: wrap">
			<button class="btn" disabled={busy || readOnly} onclick={() => run(api.ddnsUpdate)}>Update now</button>
			<button class="btn" disabled={busy || readOnly} onclick={edit}>Change…</button>
			<button class="btn danger" disabled={busy || readOnly} onclick={() => run(api.ddnsOff)}>Turn off</button>
		</div>
		<p class="small muted" style="margin: 0">An update that fails sends an alert (Notifications). <span class="mono">pkr ddns</span></p>
	{/if}
</section>
{/if}

<style>
	.sec { display: flex; flex-direction: column; gap: 12px; }
	.lead { margin: 0; font-size: 13px; color: var(--t2); line-height: 1.55; max-width: 820px; }
	.grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(240px, 1fr)); gap: 12px; max-width: 900px; }
	.wide { grid-column: 1 / -1; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	.hint { font-size: 12px; font-weight: 400; color: var(--mu); }
	input, select { min-height: 44px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font: inherit; font-size: 13px; }
	.primary { min-height: 44px; padding: 0 16px; border-radius: 8px; border: 0; background: var(--ac); color: var(--on); font: inherit; font-weight: 600; cursor: pointer; }
	.primary:disabled, .btn:disabled { opacity: 0.55; cursor: not-allowed; }
	.btn { min-height: 44px; }
	.danger { color: var(--er); }
	.note { margin: 0; padding: 10px 12px; border-radius: 8px; font-size: 13px; line-height: 1.5; }
	.note.warn { background: var(--ws); color: var(--wn); }
	.note.err { background: var(--es); color: var(--er); }
</style>
