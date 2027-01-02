<script>
	// A right-click menu, in the look of the desktop's. items: { label, run,
	// bad, disabled }, or null for a line between groups. It opens at x, y,
	// kept inside the window, in the top layer (a popover), so no pane clips
	// it. Escape, Tab, scrolling or a press outside closes it, and focus goes
	// back to what had it.
	import { onMount } from 'svelte';
	let { x, y, label, items, onclose } = $props();
	let el = $state(), left = $state(0), top = $state(0);
	const opener = document.activeElement;
	const buttons = () => [...el.querySelectorAll('button:not(:disabled)')];

	onMount(() => {
		el.showPopover();
		const r = el.getBoundingClientRect();
		left = Math.max(8, Math.min(x, innerWidth - r.width - 8));
		top = Math.max(8, Math.min(y, innerHeight - r.height - 8));
		el.focus({ preventScroll: true });
	});
	function close() {
		if (el?.contains(document.activeElement)) opener?.focus?.({ preventScroll: true });
		onclose();
	}
	function run(it) { close(); it.run(); }
	function keys(e) {
		if (e.key === 'Escape' || e.key === 'Tab') { e.preventDefault(); e.stopPropagation(); close(); return; }
		const all = buttons(), i = all.indexOf(document.activeElement);
		const to = { ArrowDown: i + 1, ArrowUp: i < 0 ? -1 : i - 1, Home: 0, End: -1 }[e.key];
		if (to === undefined) return;
		e.preventDefault();
		all.at(to % all.length)?.focus();
	}
	const outside = (e) => { if (!el?.contains(e.target)) close(); };
</script>

<svelte:window onpointerdowncapture={outside} onscrollcapture={outside} onresize={close} onblur={close} />

<div bind:this={el} class="ctx" popover="manual" role="menu" tabindex="-1" aria-label={label} style="left: {left}px; top: {top}px"
	onkeydown={keys} oncontextmenu={(e) => { e.preventDefault(); e.stopPropagation(); }}>
	{#each items as it, i (i)}
		{#if it}<button role="menuitem" tabindex="-1" class:bad={it.bad} disabled={it.disabled} onclick={() => run(it)}>{it.label}</button>
		{:else}<hr />{/if}
	{/each}
</div>

<style>
	.ctx { position: fixed; inset: auto; margin: 0; width: max-content; min-width: 200px; max-width: calc(100vw - 16px); max-height: calc(100vh - 16px); overflow: auto; padding: 6px; border-radius: 12px; background: var(--popover); color: var(--tx); border: 1px solid var(--bd); box-shadow: var(--popover-shadow); outline: 0; }
	.ctx:popover-open { display: flex; flex-direction: column; }
	button { padding: 8px 10px; border: 0; border-radius: 8px; background: none; color: inherit; font: inherit; text-align: left; cursor: pointer; }
	button:hover:not(:disabled), button:focus-visible { background: var(--sb); }
	button:disabled { opacity: .45; cursor: default; }
	.bad { color: var(--er); }
	hr { width: 100%; margin: 4px 0; border: 0; border-top: 1px solid var(--bd); }
	@media (pointer: coarse) { button { min-height: 44px; } }
</style>
