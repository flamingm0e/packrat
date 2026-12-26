import { sveltekit } from '@sveltejs/kit/vite';
import adapter from '@sveltejs/adapter-static';
import { defineConfig } from 'vite';

export default defineConfig({
	plugins: [
		sveltekit({
			// A single-page app embedded into packratd; unknown paths fall
			// back to index.html and the client router takes over.
			adapter: adapter({ pages: 'build', assets: 'build', fallback: 'index.html', strict: false })
		})
	],
	server: {
		// `npm run dev` talks to a packratd on this machine or in the dev VM:
		// PACKRATD=https://192.168.122.55:8484 npm run dev
		// (secure: false because packratd's certificate is self-signed)
		proxy: { '/api': { target: process.env.PACKRATD || 'https://127.0.0.1:8484', secure: false, changeOrigin: true } }
	}
});
