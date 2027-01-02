<script>
	// A file opened in Files (owner, 2027-01-02): pictures, PDF, audio, video
	// and text, with the next and previous one of the list. The editor is
	// loaded only when a text file is opened.
	import { onMount } from 'svelte';
	import { filesDownloadURL, filesViewURL, linked } from '#lib/api.js';
	import { bytes } from '#lib/format.js';
	import { viewKind } from './workspace.js';

	let { name = $bindable(), files, share, dir, snap, shareName, writable, bin, onchanged } = $props();
	const id = $props.id();
	let el = $state(), failed = $state(''), asText = $state(false), dirty = $state(false), pending = $state(null);
	// what's on screen is made anew for each file, not when a file gets another name
	let opened = $state(0);
	// where it was opened: the list behind it may go elsewhere (a reload)
	// svelte-ignore state_referenced_locally
	const at = { share, dir, snap };
	const path = $derived(at.dir ? at.dir + '/' + name : name);
	const i = $derived(files.findIndex((f) => f.name === name));
	const entry = $derived(files[i]);
	const kind = $derived(asText ? 'text' : viewKind(entry ?? { name, size: 0 }));
	const src = $derived(filesViewURL({ place: at.share, path, snapshot: at.snap }));
	const svg = $derived(/\.svg$/i.test(name));

	onMount(() => { const opener = document.activeElement; el.showModal(); return () => opener?.focus?.(); });

	// Unsaved changes: whatever would lose them asks first.
	function guard(fn) { if (dirty) pending = fn; else fn(); }
	const shut = () => guard(() => { name = ''; });
	const step = (n) => { const to = files[i + n]; if (i >= 0 && to) guard(() => { failed = ''; asText = false; name = to.name; opened++; }); };
	function discard() { const fn = pending; pending = null; dirty = false; fn(); }
	function keys(ev) {
		if (ev.key === 'Escape') {
			if (ev.defaultPrevented) return; // the editor's search closed
			ev.preventDefault(); ev.stopPropagation();
			if (pending) pending = null; else shut();
			return;
		}
		if (ev.altKey || ev.ctrlKey || ev.metaKey || ev.target.closest('.cm-editor, audio, video, input')) return;
		const n = { ArrowRight: 1, ArrowLeft: -1 }[ev.key];
		if (n) { ev.preventDefault(); step(n); }
	}

	// A PDF from a linked system comes through this NAS marked so that no
	// page can run from it, which stops the browser's PDF viewer too: it's
	// read here and handed over as a PDF.
	let pdf = $state('');
	$effect(() => {
		if (kind !== 'pdf') return;
		if (!linked) { pdf = src; return; }
		const stop = new AbortController();
		let url = '';
		pdf = '';
		fetch(src, { signal: stop.signal }).then(async (r) => {
			if (!r.ok) throw new Error((await r.json().catch(() => ({}))).message ?? r.statusText);
			const data = await r.arrayBuffer();
			if (!stop.signal.aborted) pdf = url = URL.createObjectURL(new Blob([data], { type: 'application/pdf' }));
		}).catch((e) => { if (!stop.signal.aborted) failed = e.message; });
		return () => { stop.abort(); if (url) URL.revokeObjectURL(url); };
	});
	// Why an element shows nothing: the server's own words if it refused,
	// else the browser can't show this format.
	async function broken() {
		const n = name;
		let why = `This browser can't show ${n}. Download it to open it with a program on your computer.`;
		try { const r = await fetch(src, { headers: { Range: 'bytes=0-0' } }); if (!r.ok && r.status !== 416) why = (await r.json()).message ?? why; } catch { /* as said */ }
		if (n === name) failed = why;
	}
</script>

<svelte:window onbeforeunload={(e) => { if (dirty) e.preventDefault(); }} />

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<dialog bind:this={el} aria-labelledby="{id}-h" onkeydown={keys} oncancel={(e) => { e.preventDefault(); shut(); }} onclose={() => (name = '')}>
	<header>
		<div class="what"><h2 id="{id}-h">{name}{#if dirty}{' '}<span class="muted">· not saved</span>{/if}</h2>
			<div class="small muted">{shareName}{at.dir ? '/' + at.dir : ''}{entry ? ' · ' + bytes(entry.size) : ''}{at.snap ? ' · read-only, from ' + (at.snap.startsWith('restic:') ? 'a backup' : at.snap) : ''}</div></div>
		<div class="acts">
			{#if i >= 0 && files.length > 1}
				<button class="btn" aria-label="Previous file" disabled={i < 1} onclick={() => step(-1)}>‹</button>
				<span class="small muted">{i + 1} of {files.length}</span>
				<button class="btn" aria-label="Next file" disabled={i >= files.length - 1} onclick={() => step(1)}>›</button>
			{/if}
			{#if svg}<button class="btn" aria-pressed={asText} onclick={() => guard(() => { failed = ''; asText = !asText; opened++; })}>{asText ? 'Show picture' : 'Edit as text'}</button>{/if}
			<a class="btn" href={filesDownloadURL({ place: at.share, path, snapshot: at.snap })}>Download</a>
			<button class="btn" aria-label="Close" onclick={shut}>✕</button>
		</div>
	</header>
	{#if pending}
		<div class="ask" role="alert"><span>Your changes to <strong>{name}</strong> aren't saved.</span>
			<button class="btn" onclick={() => (pending = null)}>Keep editing</button><button class="btn bad" onclick={discard}>Discard them</button></div>
	{/if}
	<div class="body" class:fill={kind === 'text' || kind === 'pdf'}>
		{#key opened}
			{#if failed}<p class="none">{failed}</p>
			{:else if kind === 'image'}<img {src} alt={name} onerror={broken} />
			{:else if kind === 'video'}
				<!-- svelte-ignore a11y_media_has_caption -->
				<video {src} controls autoplay onerror={broken}></video>
			{:else if kind === 'audio'}<audio {src} controls autoplay onerror={broken}></audio>
			{:else if kind === 'pdf'}{#if pdf}<iframe src={pdf} title={name}></iframe>{:else}<p class="none">Loading…</p>{/if}
			{:else if kind === 'text'}
				{#await import('./TextFile.svelte')}<p class="none">Loading…</p>
				{:then { default: TextFile }}
					<TextFile place={at.share} dir={at.dir} snap={at.snap} {writable} {bin} {onchanged} bind:dirty bind:name />
				{:catch}<p class="none">The editor couldn't be loaded. Reload the page and try again.</p>{/await}
			{:else}<p class="none">This file can't be shown here. Download it instead.</p>{/if}
		{/key}
	</div>
</dialog>

<style>
	dialog { box-sizing: border-box; width: min(1200px, calc(100vw - 32px)); height: calc(100dvh - 32px); max-width: none; max-height: none; padding: 0; border: 1px solid var(--bd); border-radius: 14px; background: var(--popover); color: var(--tx); overflow: hidden; }
	dialog[open] { display: flex; flex-direction: column; }
	dialog::backdrop { background: var(--scrim); }
	header { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 16px; padding: 12px 16px; border-bottom: 1px solid var(--bd); }
	.what { flex: 1 1 220px; min-width: 0; }
	h2 { margin: 0; font-size: 16px; font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	h2 .muted { font-weight: 400; }
	.what .small { overflow-wrap: anywhere; }
	.acts { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
	.acts a { display: inline-flex; align-items: center; text-decoration: none; }
	.btn:disabled { opacity: .45; cursor: not-allowed; }
	.body { flex: 1; min-height: 0; display: flex; align-items: center; justify-content: center; padding: 12px; background: var(--bg); }
	.body.fill { padding: 0; align-items: stretch; }
	img, video { max-width: 100%; max-height: 100%; object-fit: contain; }
	audio { width: min(560px, 100%); }
	iframe { flex: 1; width: 100%; border: 0; }
	.none { margin: auto; padding: 24px; max-width: 460px; text-align: center; color: var(--t2); overflow-wrap: anywhere; }
	.ask { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 10px 16px; background: var(--ws); color: var(--wn); font-size: 13px; }
	.ask span { flex: 1 1 200px; overflow-wrap: anywhere; }
	.bad { color: var(--er); }
	@media (max-width: 760px) { dialog { width: 100vw; height: 100dvh; border: 0; border-radius: 0; margin: 0; } }
</style>
