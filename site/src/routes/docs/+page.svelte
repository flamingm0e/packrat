<script>
	// /docs/ goes to the latest guide.
	import { goto } from '$app/navigation';
	$effect(() => {
		goto('/docs/latest/', { replaceState: true });
	});
</script>

<svelte:head>
	<title>Packrat user guide</title>
	<meta http-equiv="refresh" content="0; url=/docs/latest/" />
</svelte:head>

<p style="max-width: 1240px; margin: 40px auto; padding: 0 32px">The guide is at <a href="/docs/latest/">/docs/latest/</a>.</p>
