<script lang="ts">
	interface Props {
		size?: number | string;
		class?: string;
	}

	let { size = 18, class: className = '' }: Props = $props();
</script>

<svg
	xmlns="http://www.w3.org/2000/svg"
	viewBox="0 0 24 24"
	width={size}
	height={size}
	fill="none"
	stroke="currentColor"
	stroke-width="2"
	stroke-linecap="round"
	stroke-linejoin="round"
	class={className}
	aria-hidden="true"
>
	<circle cx="5.5" cy="5.5" r="2.2" />
	<circle cx="5.5" cy="18.5" r="2.2" />
	<circle cx="18.5" cy="5.5" r="2.2" />
	<circle cx="18.5" cy="18.5" r="2.2" />
	<path d="M5.5 7.7v8.6" />
	<path d="M7.1 7.1l9.8 9.8" />
	<path d="M18.5 7.7v8.6" />
</svg>
