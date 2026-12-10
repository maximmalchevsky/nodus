import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig } from 'vitest/config';
import path from 'node:path';

const backendTarget = process.env.NODUS_BACKEND_URL || 'http://127.0.0.1:8080';

export default defineConfig({
	resolve: {
		alias: {
			'#lib': path.resolve('./src/lib'),
			'$lib': path.resolve('./src/lib')
		},
		conditions: process.env.VITEST ? ['browser'] : undefined
	},
	plugins: [
		sveltekit({
			adapter: adapter({
				pages: 'build',
				assets: 'build',
				fallback: '200.html',
				precompress: false,
				strict: true
			})
		})
	],
	server: {
		port: 5173,
		strictPort: true,
		proxy: {
			'/api': {
				target: backendTarget,
				changeOrigin: false,
				ws: true
			}
		}
	},
	test: {
		environment: 'happy-dom',
		include: ['src/**/*.{test,spec}.{js,ts}']
	}
});
