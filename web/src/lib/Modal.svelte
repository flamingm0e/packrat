<script>
	// A modal dialog on the native <dialog> element: showModal() keeps focus
	// inside and makes the page behind it inert, Escape closes it, and focus
	// returns to whatever opened it. Clicking the backdrop closes it too.
	let { open = $bindable(false), labelledby, children } = $props();
	let el = $state(), opener = null;

	$effect(() => {
		if (!el) return;
		if (open && !el.open) {
			opener = document.activeElement;
			el.showModal();
		} else if (!open && el.open) {
			el.close();
		}
	});
	function closed() {
		open = false;
		if (opener && typeof opener.focus === 'function') opener.focus();
		opener = null;
	}
</script>

<dialog bind:this={el} class="modal" aria-labelledby={labelledby} onclose={closed} onclick={(e) => { if (e.target === el) el.close(); }}>
	{@render children()}
</dialog>

<style>
	.modal { padding: 0; border: 0; background: transparent; color: inherit; max-width: calc(100vw - 32px); max-height: calc(100vh - 32px); overflow: visible; }
	.modal::backdrop { background: var(--scrim); }
	@media (max-width: 760px) {
		.modal { max-width: 100vw; max-height: 100vh; width: 100vw; height: 100vh; margin: 0; }
	}
</style>
