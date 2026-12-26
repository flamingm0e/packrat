<script>
	// Docker › a shell in a container, in the browser (Phase 10, owner
	// 2026-12-12; design DockerTerminal.dc.html). xterm.js in the page; a
	// WebSocket to /api/v1/docker/shell, where packratd runs an exec with
	// a terminal through Docker's API. Colors come from the theme's tokens.
	import { onDestroy } from 'svelte';
	import { Terminal } from '@xterm/xterm';
	import { FitAddon } from '@xterm/addon-fit';
	import '@xterm/xterm/css/xterm.css';
	import { apiPath } from './api.js';

	let { container, onclose = () => {} } = $props();
	let el = $state(), card = $state();
	let shell = $state('/bin/bash'), state = $state('connecting'), why = $state('');
	let term, fit, sock, ro, opened = 0, typed = false;

	const token = (n) => getComputedStyle(document.documentElement).getPropertyValue(n).trim();

	// one terminal for the card's life; a reconnect opens a new socket only
	function setup() {
		term = new Terminal({ cursorBlink: true, fontSize: 13, fontFamily: token('--font-mono') || 'monospace',
			theme: { background: token('--code'), foreground: token('--code-tx'), cursor: token('--ac'), selectionBackground: token('--as') } });
		fit = new FitAddon();
		term.loadAddon(fit);
		term.open(el);
		fit.fit();
		const enc = new TextEncoder();
		term.onData((d) => { typed = true; if (sock?.readyState === 1) sock.send(enc.encode(d)); });
		term.onResize(({ cols, rows }) => { if (sock?.readyState === 1) sock.send(JSON.stringify({ resize: [cols, rows] })); });
		ro = new ResizeObserver(() => fit?.fit());
		ro.observe(el);
	}
	function connect() {
		if (!term) setup();
		if (sock && sock.readyState <= 1) sock.close(1000, 'closed');
		term.reset();
		fit.fit();
		state = 'connecting'; why = '';
		const q = new URLSearchParams({ container: container.name, shell, cols: term.cols, rows: term.rows });
		const s = new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}${apiPath('/api/v1/docker/shell')}?${q}`);
		sock = s;
		s.binaryType = 'arraybuffer';
		s.onopen = () => { state = 'connected'; opened = Date.now(); typed = false; term.focus(); };
		s.onmessage = (e) => term.write(new Uint8Array(e.data));
		s.onclose = (e) => {
			if (s !== sock) return; // an older socket, replaced
			// no bash in the image (busybox, alpine): it ends at once; try sh
			if (state === 'connected' && shell === '/bin/bash' && !typed && Date.now() - opened < 3000) {
				shell = '/bin/sh';
				queueMicrotask(connect);
				return;
			}
			why = state === 'connecting' ? 'The shell could not start: the container may not have ' + shell + ' (try /bin/sh), or it stopped.' : e.reason || 'The shell ended.';
			state = 'ended';
			term.write('\r\n\x1b[2m[' + why + ']\x1b[0m\r\n');
		};
	}
	function disconnect() {
		ro?.disconnect();
		if (sock && sock.readyState <= 1) sock.close(1000, 'closed');
		term?.dispose();
		term = sock = fit = ro = undefined;
	}
	function end() {
		if (sock && sock.readyState <= 1) sock.close(1000, 'closed');
	}
	function full() {
		if (document.fullscreenElement) document.exitFullscreen();
		else card?.requestFullscreen?.().then(() => setTimeout(() => fit?.fit(), 100));
	}
	$effect(() => { container.name; queueMicrotask(connect); });
	onDestroy(disconnect);
</script>

<section class="card tc" bind:this={card} aria-labelledby="tc-h">
	<div class="row" style="align-items: center; gap: 8px; flex-wrap: wrap">
		<h2 id="tc-h" style="margin: 0; flex: 1; min-width: 0">Shell in <span class="mono">{container.name}</span></h2>
		<span class="pill" class:ok={state === 'connected'} class:idle={state !== 'connected'}>{state === 'connected' ? 'Connected' : state === 'connecting' ? 'Connecting…' : 'Ended'}</span>
		<select bind:value={shell} aria-label="Shell" disabled={state === 'connected'}><option value="/bin/bash">/bin/bash</option><option value="/bin/sh">/bin/sh</option></select>
		<button class="btn sm" onclick={full}>Full screen</button>
		{#if state === 'ended'}<button class="btn sm" onclick={connect}>Open again</button>{:else}<button class="btn sm" onclick={end}>End the shell</button>{/if}
		<button class="btn sm" aria-label="Close the terminal" onclick={() => { disconnect(); onclose(); }}>Close</button>
	</div>
	<div class="term" bind:this={el}></div>
	<p class="small muted" style="margin: 0; line-height: 1.5">A shell inside the container: often root there, but only inside it (not on the NAS). It ends when you close it, leave the page, or after 30 minutes without input; packratd notes who opened which container's shell. Over SSH: <span class="mono">sudo {container.shell}</span></p>
</section>

<style>
	.tc { display: flex; flex-direction: column; gap: 10px; }
	.tc:fullscreen { padding: 16px; border-radius: 0; }
	.tc:fullscreen .term { height: calc(100vh - 140px); }
	.term { height: 420px; padding: 8px; border-radius: 10px; background: var(--code); overflow: hidden; }
	select { min-height: 36px; padding: 0 8px; border-radius: 8px; border: 1px solid var(--bd); background: var(--bg); color: var(--tx); font-size: 13px; }
	.sm { min-height: 36px; font-size: 13px; }
</style>
