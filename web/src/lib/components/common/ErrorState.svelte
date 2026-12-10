<script lang="ts">
	interface Props {
		type?: 'forbidden' | 'tls' | 'offline' | 'notfound' | 'empty' | 'error';
		title?: string;
		message?: string;
		actionLabel?: string;
		onAction?: () => void;
	}

	let {
		type = 'error',
		title,
		message,
		actionLabel,
		onAction
	}: Props = $props();

	let displayTitle = $derived.by(() => {
		if (title) return title;
		switch (type) {
			case 'forbidden':
				return '403 · Недостаточно прав';
			case 'tls':
				return 'Ошибка TLS сертификата';
			case 'offline':
				return 'Кластер недоступен';
			case 'notfound':
				return 'Ресурс не найден';
			case 'empty':
				return 'Список пуст';
			default:
				return 'Произошла ошибка';
		}
	});

	let displayMessage = $derived.by(() => {
		if (message) return message;
		switch (type) {
			case 'forbidden':
				return 'У используемой учетной записи нет RBAC-прав для чтения этого ресурса. Вы можете выбрать конкретный доступный namespace вручную.';
			case 'tls':
				return 'Не удалось установить защищённое TLS соединение с Kubernetes API сервером. Проверьте CA-сертификат или параметры подключения.';
			case 'offline':
				return 'Сервер Kubernetes API не отвечает или сетевое соединение разорвано.';
			case 'notfound':
				return 'Запрашиваемый ресурс отсутствует в кластере или был удалён.';
			case 'empty':
				return 'В выбранной области видимости пока нет ресурсов.';
			default:
				return 'Не удалось выполнить запрос к серверу.';
		}
	});
</script>

<div class="empty-state">
	<div class="empty-state-title">{displayTitle}</div>
	<p class="empty-state-desc">{displayMessage}</p>
	{#if actionLabel && onAction}
		<button class="btn btn-sm btn-primary" onclick={onAction}>
			{actionLabel}
		</button>
	{/if}
</div>
