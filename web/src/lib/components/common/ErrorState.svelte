<script lang="ts">
	import { localeStore, tr } from '../../i18n';

	interface Props {
		type?: 'forbidden' | 'tls' | 'offline' | 'notfound' | 'empty' | 'error';
		title?: string;
		message?: string;
		actionLabel?: string;
		onAction?: () => void;
		secondaryActionLabel?: string;
		onSecondaryAction?: () => void;
	}

	let {
		type = 'error',
		title,
		message,
		actionLabel,
		onAction,
		secondaryActionLabel,
		onSecondaryAction
	}: Props = $props();

	let loc = $derived($localeStore);

	let displayTitle = $derived.by(() => {
		if (title) return title;
		switch (type) {
			case 'forbidden':
				return tr(loc, '403 · Недостаточно прав', '403 · Forbidden');
			case 'tls':
				return tr(loc, 'Ошибка TLS сертификата', 'TLS certificate error');
			case 'offline':
				return tr(loc, 'Кластер недоступен', 'Cluster unavailable');
			case 'notfound':
				return tr(loc, 'Ресурс не найден', 'Resource not found');
			case 'empty':
				return tr(loc, 'Список пуст', 'List is empty');
			default:
				return tr(loc, 'Произошла ошибка', 'An error occurred');
		}
	});

	let displayMessage = $derived.by(() => {
		if (message) return message;
		switch (type) {
			case 'forbidden':
				return tr(
					loc,
					'У используемой учетной записи нет RBAC-прав для чтения этого ресурса. Вы можете выбрать конкретный доступный namespace вручную.',
					'The configured identity lacks RBAC permissions to read this resource. You can choose an accessible namespace manually.'
				);
			case 'tls':
				return tr(
					loc,
					'Не удалось установить защищённое TLS соединение с Kubernetes API сервером. Проверьте CA-сертификат или параметры подключения.',
					'Failed to establish a secure TLS connection to the Kubernetes API server. Check the CA certificate or connection settings.'
				);
			case 'offline':
				return tr(
					loc,
					'Сервер Kubernetes API не отвечает или сетевое соединение разорвано.',
					'The Kubernetes API server is not responding or the network connection was closed.'
				);
			case 'notfound':
				return tr(
					loc,
					'Запрашиваемый ресурс отсутствует в кластере или был удалён.',
					'The requested resource is missing in the cluster or was deleted.'
				);
			case 'empty':
				return tr(
					loc,
					'В выбранной области видимости пока нет ресурсов.',
					'No resources found in the selected scope yet.'
				);
			default:
				return tr(loc, 'Не удалось выполнить запрос к серверу.', 'Failed to complete request to the server.');
		}
	});
</script>

<div class="empty-state">
	<div class="empty-state-title">{displayTitle}</div>
	<p class="empty-state-desc">{displayMessage}</p>
	{#if (actionLabel && onAction) || (secondaryActionLabel && onSecondaryAction)}
		<div class="empty-state-actions">
			{#if actionLabel && onAction}
				<button type="button" class="btn btn-sm btn-primary" onclick={onAction}>
					{actionLabel}
				</button>
			{/if}
			{#if secondaryActionLabel && onSecondaryAction}
				<button type="button" class="btn btn-sm" onclick={onSecondaryAction}>
					{secondaryActionLabel}
				</button>
			{/if}
		</div>
	{/if}
</div>

<style>
	.empty-state-actions {
		display: flex;
		align-items: center;
		justify-content: center;
		gap: 8px;
		flex-wrap: wrap;
	}
</style>
