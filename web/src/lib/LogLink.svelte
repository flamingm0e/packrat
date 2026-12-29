<script>
	// A link from a service's own screen to its lines in System › Logs. Not
	// in a window of a linked system that can only be watched: that one
	// doesn't show its logs.
	import { linked } from '#lib/api.js';
	import { toURL } from '#lib/logs.js';
	let { service, search = '', level = 'all', children } = $props();
</script>

{#if service && linked?.access !== 'watch'}<a class="small" href={'/system/logs' + toURL({ level, service, time: 'start', search })}>{@render children()}</a>{/if}
