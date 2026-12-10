// See https://svelte.dev/docs/kit/types#app.d.ts
// for information about these interfaces
declare global {
	namespace App {
		// interface Error {}
		// interface Locals {}
		// interface PageData {}
		interface PageState {
			resourceTable?: {
				scope: string;
				view: import('./lib/components/resources/ResourceTable.svelte').ResourceTableView;
			};
		}
		// interface Platform {}
	}
}

export {};
