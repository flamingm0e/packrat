<script>
	// New shortcut and Edit shortcut, from the desktop. The same app list as
	// Overview › Apps (api.addApp / api.setApp, pkr apps add / set): a change
	// shows in both places. app: the app to edit; none: a new shortcut.
	import { api } from '../api.js';
	import Modal from '../Modal.svelte';

	let { open = $bindable(false), app = null } = $props();
	let f = $state({}), err = $state(''), busy = $state(false), proxy = $state([]), groups = $state([]), file = $state(null), sure = $state(false);
	const editing = $derived(!!app);

	const host = () => { const h = location.hostname.replace(/^\[|\]$/g, ''); return h.includes(':') ? `[${h}]` : h; };
	$effect(() => {
		if (!open) return;
		const a = app;
		f = a
			? { name: a.name, group: a.group, description: a.description ?? '', url: a.url ?? '', scheme: a.scheme || 'http', icon: 'keep', iconName: '',
				opens: a.kind === 'shortcut' ? 'url' : a.url ? (a.proxy_names?.some((n) => `https://${n}` === a.url) ? `proxy:${a.url}` : 'custom') : `port:${a.port}` }
			: { name: '', url: '', group: 'Shortcuts', description: '', icon: 'auto', iconName: '', opens: 'url' };
		err = '';
		file = null;
		sure = false;
		api.apps().then((r) => { proxy = r.proxy_names ?? []; groups = [...new Set((r.apps ?? []).map((x) => x.group))]; }).catch(() => {});
	});
	const initials = (n) => (n ?? '').split(/[\s\-_.]+/).filter(Boolean).map((w) => w[0]).join('').slice(0, 2).toUpperCase() || '?';
	const titled = (n) => { const w = n.split('.')[0].replace(/[-_]+/g, ' '); return w.charAt(0).toUpperCase() + w.slice(1); };
	function pickProxy(e) {
		const n = e.currentTarget.value;
		if (!n) return;
		f.url = `https://${n}`;
		if (!f.name.trim()) f.name = titled(n);
		e.currentTarget.value = '';
	}

	// The request Save sends: only what changed (as Overview › Apps).
	function editReq() {
		const a = app, q = { id: a.id };
		if (f.name !== a.name) q.name = f.name;
		if (f.group !== a.group) q.group = f.group;
		if (f.description !== (a.description ?? '')) q.description = f.description;
		if (a.kind === 'shortcut') { if (f.url !== a.url) q.url = f.url; }
		else if (f.opens.startsWith('port:')) {
			const p = Number(f.opens.slice(5));
			if (p !== a.port) q.port = p;
			if (f.scheme !== a.scheme) q.scheme = f.scheme;
			if (a.url) q.url = '';
		} else if (f.opens.startsWith('proxy:')) { if (f.opens.slice(6) !== a.url) q.url = f.opens.slice(6); }
		else if (f.url !== a.url) q.url = f.url;
		if (f.icon === 'auto' || f.icon === 'letters') q.icon = f.icon;
		if (f.icon === 'name') q.icon = f.iconName;
		return q;
	}
	const sq = (v) => (/^[A-Za-z0-9._:/@+=-]+$/.test(String(v)) ? String(v) : `'${String(v).replace(/'/g, "'\\''")}'`);
	const flags = (q, order) => order.filter((k) => q[k] !== undefined).map((k) => `--${k} ${q[k] === '' ? '""' : sq(q[k])}`);
	const pkr = $derived.by(() => {
		if (!open || !f.opens) return '';
		if (!editing) return ['pkr apps add', sq(f.name || 'NAME'), ...flags({ url: f.url || 'URL', group: f.group && f.group !== 'Shortcuts' ? f.group : undefined, description: f.description || undefined, icon: f.icon === 'name' ? f.iconName || undefined : f.icon === 'letters' ? 'letters' : undefined }, ['url', 'group', 'description', 'icon'])].join(' ');
		const parts = [`pkr apps set ${app.id}`, ...flags(editReq(), ['name', 'group', 'description', 'url', 'port', 'scheme', 'icon'])];
		if (f.icon === 'upload') parts.push('--icon-file FILE');
		return parts.length > 1 ? parts.join(' ') : `${parts[0]}  (nothing changed yet)`;
	});

	const done = () => { open = false; window.dispatchEvent(new CustomEvent('packrat:apps')); };
	async function save(e) {
		e.preventDefault();
		busy = true;
		err = '';
		try {
			if (!editing) {
				await api.addApp({ name: f.name, url: f.url, group: f.group, description: f.description, icon: f.icon === 'name' ? f.iconName : f.icon });
			} else {
				const q = editReq();
				if (Object.keys(q).length > 1) await api.setApp(q);
				if (f.icon === 'upload' && file) await api.uploadAppIcon(app.id, file);
			}
			done();
		} catch (x) {
			err = x.message;
		} finally {
			busy = false;
		}
	}
	async function remove() {
		if (!sure) return (sure = true);
		busy = true;
		try { await api.removeApp(app.id); done(); } catch (x) { err = x.message; } finally { busy = false; }
	}
	const ports = $derived(app ? (app.ports?.length ? app.ports : [app.port]).filter(Boolean) : []);
</script>

<Modal bind:open labelledby="dsc-h">
	{#if open && f.opens}
		<form class="dlg" onsubmit={save}>
			<div class="head">
				<span class="prev" aria-hidden="true">
					{#if editing && app.icon_url && f.icon === 'keep'}<img src={app.icon_url} alt="" />{:else}{initials(f.name)}{/if}
					<span class="arrow"><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round"><path d="M7 17L17 7M9 7h8v8" /></svg></span>
				</span>
				<div>
					<h2 id="dsc-h">{editing ? `Edit shortcut: ${app.name}` : 'New shortcut'}</h2>
					<p class="small muted">
						{#if !editing}A link on the desktop to anything else: your router, another server, a website. It's added to Overview › Apps too.
						{:else if app.kind === 'docker'}From Docker{app.stack ? ` · stack ${app.stack}` : ''} · container {app.container}. Changes show in Overview › Apps too.
						{:else}Changes show in Overview › Apps too.{/if}
					</p>
				</div>
			</div>
			<div class="two">
				<label>Name<!-- svelte-ignore a11y_autofocus --><input bind:value={f.name} required maxlength="60" autofocus /></label>
				<label>Group<input bind:value={f.group} list="dsc-groups" maxlength="40" required={editing} /></label>
			</div>
			<datalist id="dsc-groups">{#each groups as g (g)}<option value={g}></option>{/each}</datalist>

			{#if !editing || app.kind === 'shortcut'}
				<label>Address<input class="mono" bind:value={f.url} required placeholder="https://ha.home.lan:8123" /></label>
				{#if proxy.length}
					<label>Or a reverse proxy name
						<select onchange={pickProxy}>
							<option value="">Pick one to fill in the address…</option>
							{#each proxy as n (n)}<option value={n}>https://{n}</option>{/each}
						</select>
					</label>
				{/if}
			{:else}
				<fieldset>
					<legend>Opens at</legend>
					{#each app.proxy_names ?? [] as n (n)}
						<label class="opt"><input type="radio" name="dsc-opens" value="proxy:https://{n}" bind:group={f.opens} /><span><span class="mono">https://{n}</span><span class="small muted">Reverse proxy name</span></span></label>
					{/each}
					{#each ports as p (p)}
						<label class="opt"><input type="radio" name="dsc-opens" value="port:{p}" bind:group={f.opens} /><span><span class="mono">{f.opens === `port:${p}` ? f.scheme : 'http'}://{host()}:{p}</span><span class="small muted">Port {p}/tcp</span></span></label>
					{/each}
					<label class="opt"><input type="radio" name="dsc-opens" value="custom" bind:group={f.opens} /><span><span>Another address…</span><span class="small muted">For a name Packrat doesn't manage</span></span></label>
					{#if f.opens.startsWith('port:')}
						<div class="seg" role="group" aria-label="Scheme">
							<button type="button" aria-pressed={f.scheme === 'http'} class:on={f.scheme === 'http'} onclick={() => (f.scheme = 'http')}>http</button>
							<button type="button" aria-pressed={f.scheme === 'https'} class:on={f.scheme === 'https'} onclick={() => (f.scheme = 'https')}>https</button>
						</div>
					{/if}
					{#if f.opens === 'custom'}<input class="mono" bind:value={f.url} required placeholder="https://jellyfin.example.org" aria-label="Address" />{/if}
				</fieldset>
			{/if}

			<label><span>Description <span class="small muted opt-t">Optional</span></span><input bind:value={f.description} maxlength="120" /></label>
			<fieldset>
				<legend>Icon</legend>
				<div class="seg" role="group" aria-label="Icon">
					{#if editing}<button type="button" aria-pressed={f.icon === 'keep'} class:on={f.icon === 'keep'} onclick={() => (f.icon = 'keep')}>Keep</button>{/if}
					<button type="button" aria-pressed={f.icon === 'auto'} class:on={f.icon === 'auto'} onclick={() => (f.icon = 'auto')}>{editing ? 'Match again' : 'Match by name'}</button>
					<button type="button" aria-pressed={f.icon === 'name'} class:on={f.icon === 'name'} onclick={() => (f.icon = 'name')}>Choose an icon</button>
					{#if editing}<button type="button" aria-pressed={f.icon === 'upload'} class:on={f.icon === 'upload'} onclick={() => (f.icon = 'upload')}>Upload…</button>{/if}
					<button type="button" aria-pressed={f.icon === 'letters'} class:on={f.icon === 'letters'} onclick={() => (f.icon = 'letters')}>Initials ({initials(f.name)})</button>
				</div>
				{#if f.icon === 'name'}<input class="mono" bind:value={f.iconName} required placeholder="home-assistant" aria-label="dashboard-icons name" />{/if}
				{#if f.icon === 'upload'}<input type="file" accept="image/png,image/jpeg,image/webp,image/gif" onchange={(e) => (file = e.currentTarget.files?.[0] ?? null)} aria-label="Icon picture" />{/if}
				<span class="small muted">{#if f.icon === 'upload'}A PNG, JPEG, WebP or GIF up to 512 KB.{:else}From <a href="https://dashboardicons.com" target="_blank" rel="noopener">dashboard-icons</a>, downloaded once. With no match, or no internet: the initials.{/if}</span>
			</fieldset>
			{#if err}<div class="banner err" role="alert">{err}</div>{/if}
			<div class="mono small muted">From a terminal: <span class="cmd">{pkr}</span></div>
			<div class="actions">
				{#if editing}
					<button type="button" class="btn danger" disabled={busy} onclick={remove}>{sure ? 'Remove from Apps too? Yes, remove' : 'Remove from Apps'}</button>
					<span class="spacer"></span>
				{/if}
				<button type="button" class="btn" onclick={() => (open = false)}>Cancel</button>
				<button class="primary" disabled={busy || (f.icon === 'upload' && !file)}>{busy ? (editing ? 'Saving…' : 'Adding…') : editing ? 'Save' : 'Add shortcut'}</button>
			</div>
			{#if editing && sure}<p class="small muted" style="margin: 0">This removes it from Overview › Apps and from every desktop{app.kind === 'docker' ? ', not the container: Packrat may suggest it again under Add from Docker' : ''}. To take it off this desktop only, right-click it › Remove from desktop.</p>{/if}
		</form>
	{/if}
</Modal>

<style>
	.dlg { width: min(540px, calc(100vw - 32px)); max-height: calc(100vh - 48px); overflow: auto; box-sizing: border-box; background: var(--popover); color: var(--tx); border: 1px solid var(--bd); border-radius: 14px; padding: 22px; display: flex; flex-direction: column; gap: 14px; box-shadow: var(--dialog-shadow); }
	.head { display: flex; gap: 14px; align-items: flex-start; }
	.head h2 { font-size: 20px; font-weight: 700; overflow-wrap: anywhere; }
	.head p { margin: 4px 0 0; line-height: 1.45; }
	.prev { position: relative; flex: none; width: 52px; height: 52px; border-radius: 14px; display: grid; place-items: center; background: var(--sf); border: 1px solid var(--bd); font-weight: 700; font-size: 18px; }
	.prev img { width: 70%; height: 70%; object-fit: contain; }
	.arrow { position: absolute; right: -4px; bottom: -4px; width: 18px; height: 18px; display: grid; place-items: center; border-radius: 6px; background: var(--popover); border: 1px solid var(--bd); }
	.arrow svg { width: 11px; height: 11px; }
	.two { display: grid; grid-template-columns: 1fr 1fr; gap: 12px; }
	label { display: flex; flex-direction: column; gap: 6px; font-size: 13px; font-weight: 500; }
	label.opt { flex-direction: row; align-items: center; gap: 10px; padding: 8px 10px; border: 1px solid var(--bd); border-radius: 8px; font-weight: 400; }
	label.opt > span { display: flex; flex-direction: column; }
	label.opt input { min-height: 0; width: 16px; height: 16px; accent-color: var(--ac); }
	.opt-t { font-weight: 400; }
	input, select { min-height: 40px; padding: 0 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; }
	input[type='file'] { padding: 8px; }
	fieldset { border: 0; padding: 0; margin: 0; display: flex; flex-direction: column; gap: 8px; }
	legend { font-size: 13px; font-weight: 500; margin-bottom: 6px; }
	.seg { display: flex; flex-wrap: wrap; gap: 4px; padding: 0; background: none; }
	.seg button { padding: 6px 12px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-size: 13px; cursor: pointer; }
	.seg button.on { background: var(--as); color: var(--at); border-color: var(--ac); }
	.cmd { color: var(--tx); overflow-wrap: anywhere; }
	.actions { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 8px; }
	.spacer { margin-left: auto; }
	.btn { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 1px solid var(--bd); background: var(--sf); color: var(--tx); font: inherit; font-weight: 600; cursor: pointer; }
	.btn.danger { color: var(--er); }
	.primary { min-height: 40px; padding: 0 16px; border-radius: 8px; border: 0; font: inherit; font-weight: 600; background: var(--ac); color: var(--on); cursor: pointer; }
	.primary:disabled, .btn:disabled { background: var(--sb); color: var(--mu); cursor: not-allowed; }
	@media (max-width: 560px) { .two { grid-template-columns: 1fr; } }
</style>
