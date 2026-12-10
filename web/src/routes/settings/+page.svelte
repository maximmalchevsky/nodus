<script lang="ts">
	import { settingsStore, settingsLoading, settingsError, saveSettings } from '../../lib/stores/settings';
	import type { Settings } from '../../lib/api/types';

	let formTheme = $state<Settings['theme']>($settingsStore.theme);
	let formDensity = $state<Settings['density']>($settingsStore.density);
	let savedSuccess = $state(false);

	$effect(() => {
		formTheme = $settingsStore.theme;
		formDensity = $settingsStore.density;
	});

	async function handleSubmit(e: SubmitEvent) {
		e.preventDefault();
		savedSuccess = false;

		const ok = await saveSettings({
			theme: formTheme,
			density: formDensity
		});

		if (ok) {
			savedSuccess = true;
			setTimeout(() => {
				savedSuccess = false;
			}, 3000);
		}
	}
</script>

<div class="clusters-scroll">
	<div class="page-header">
		<div>
			<h1 class="page-title">Настройки интерфейса</h1>
			<p class="page-subtitle">
				Оформление, плотность отображения и локальные предпочтения Nodus
			</p>
		</div>
		<div class="page-header-actions">
			<a href="/clusters" class="btn btn-ghost">
				&larr; К подключениям
			</a>
		</div>
	</div>

	{#if $settingsError}
		<div class="alert alert-danger" style="max-width: 640px; margin: 0 auto 16px;">
			{$settingsError}
		</div>
	{/if}

	{#if savedSuccess}
		<div class="alert alert-warning" style="max-width: 640px; margin: 0 auto 16px; border-color: var(--color-success); background: var(--bg-surface);">
			Настройки успешно сохранены на сервере в SQLite.
		</div>
	{/if}

	<div class="panel" style="max-width: 640px; margin: 0 auto;">
		<div class="panel-header">Параметры отображения</div>
		<div class="panel-body">
			<form onsubmit={handleSubmit}>
				<div class="field">
					<label class="field-label" for="theme-input">Тема оформления:</label>
					<select id="theme-input" class="select" bind:value={formTheme}>
						<option value="system">Системная (автоматически по ОС)</option>
						<option value="light">Светлая</option>
						<option value="dark">Тёмная</option>
					</select>
					<p class="footer-notice" style="padding: 2px 0 0;">
						Монохромная палитра Aptakube с контрастными статусами.
					</p>
				</div>

				<div class="field" style="margin-top: 16px;">
					<label class="field-label" for="density-input">Плотность таблиц и списков:</label>
					<select id="density-input" class="select" bind:value={formDensity}>
						<option value="comfortable">Сбалансированная (Comfortable, ~36px)</option>
						<option value="compact">Компактная (Compact, ~28px)</option>
					</select>
					<p class="footer-notice" style="padding: 2px 0 0;">
						Компактная плотность уменьшает отступы строк таблицы для отображения большего числа ресурсов.
					</p>
				</div>

				<div style="height: 1px; background: var(--border-subtle); margin: 20px 0;"></div>

				<div style="display: flex; justify-content: flex-end;">
					<button
						type="submit"
						class="btn btn-primary"
						disabled={$settingsLoading}
					>
						{$settingsLoading ? 'Сохранение...' : 'Сохранить настройки'}
					</button>
				</div>
			</form>
		</div>
	</div>

	<!-- About & Licenses Section -->
	<div class="panel" style="max-width: 640px; margin: 16px auto 0;">
		<div class="panel-header">О консоли и сторонних лицензиях</div>
		<div class="panel-body" style="font-size: 12.5px; line-height: 1.5; color: var(--text-muted); display:flex; flex-direction:column; gap:8px;">
			<p>
				<strong style="color: var(--text-bright);">Nodus Kubernetes Console</strong> — локальная read-only консоль для просмотра и мониторинга 17 типов ресурсов Kubernetes.
			</p>
			<p>
				Иконки интерфейса предоставлены проектом <strong style="color: var(--text-bright);">Lucide Icons</strong> (ISC License + Feather MIT License).
			</p>
			<div>
				<a
					href="/licenses/lucide.txt"
					target="_blank"
					rel="noreferrer"
					class="res-link"
					style="font-size: 12px; display: inline-flex; align-items: center; gap: 4px;"
				>
					Текст лицензии Lucide (ISC + Feather MIT) &rarr;
				</a>
			</div>
		</div>
	</div>
</div>
