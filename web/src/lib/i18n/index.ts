import { writable } from 'svelte/store';

export type AppLocale = 'ru' | 'en';

const STORAGE_LOCALE = 'nodus_locale_v1';

function canUseStorage(): boolean {
	return (
		typeof window !== 'undefined' &&
		typeof localStorage !== 'undefined' &&
		typeof localStorage.getItem === 'function' &&
		typeof localStorage.setItem === 'function'
	);
}

export function readLocale(): AppLocale {
	if (!canUseStorage()) return 'ru';
	try {
		const raw = localStorage.getItem(STORAGE_LOCALE);
		return raw === 'en' ? 'en' : 'ru';
	} catch {
		return 'ru';
	}
}

export function applyDocumentLocale(loc: AppLocale): void {
	if (typeof document !== 'undefined' && document.documentElement) {
		document.documentElement.lang = loc;
	}
}

export const localeStore = writable<AppLocale>(readLocale());

export function setLocale(loc: AppLocale): void {
	const clean: AppLocale = loc === 'en' ? 'en' : 'ru';
	localeStore.set(clean);
	applyDocumentLocale(clean);
	if (canUseStorage()) {
		try {
			localStorage.setItem(STORAGE_LOCALE, clean);
		} catch {
			// Ignore storage quota errors
		}
	}
}

export function resetLocaleForTests(): void {
	localeStore.set('ru');
	applyDocumentLocale('ru');
	if (canUseStorage()) {
		try {
			localStorage.removeItem(STORAGE_LOCALE);
		} catch {
			// Ignore
		}
	}
}

export function pluralizeRu(count: number, one: string, few: string, many: string): string {
	const mod100 = Math.abs(count) % 100;
	const mod10 = mod100 % 10;
	if (mod100 > 10 && mod100 < 20) return many;
	if (mod10 > 1 && mod10 < 5) return few;
	if (mod10 === 1) return one;
	return many;
}

export function pluralizeLocale(
	loc: AppLocale,
	count: number,
	ru: [string, string, string],
	en: [string, string]
): string {
	if (loc === 'en') {
		return Math.abs(count) === 1 ? en[0] : en[1];
	}
	return pluralizeRu(count, ru[0], ru[1], ru[2]);
}

const MESSAGES = {
	ru: {
		// Shell & Header
		appTitle: 'Nodus · Консоль Kubernetes',
		navAria: 'Навигация по кластеру',
		topBarAria: 'Верхняя панель кластера',
		openNav: 'Открыть навигацию',
		closeNav: 'Закрыть навигацию',
		historyBack: 'Назад',
		historyForward: 'Вперёд',
		clusterSelectAria: 'Выбор кластера',
		allConnections: 'Все подключения',
		nsSelectAria: 'Выбор namespace',
		allNamespaces: 'Все namespaces',
		enterNsManual: 'Ввести вручную...',
		enterNsForbidden: 'Ввести namespace (403)...',
		enterNsPlaceholder: 'namespace',
		cancelNsManual: 'Отменить ввод namespace',
		breadcrumbsAria: 'Хлебные крошки',
		overview: 'Обзор',
		topology: 'Топология',
		apiCatalog: 'Каталог API',
		certificates: 'TLS-сертификаты',
		portForward: 'Port-Forward',
		settings: 'Настройки',
		connections: 'Подключения',
		importKubeconfig: 'Импорт kubeconfig',

		// Sidebar
		allConnectionsTitle: 'Nodus — все подключения',
		collapseSidebar: 'Свернуть панель',
		expandSidebar: 'Развернуть панель',
		collapseSidebarHint: 'Свернуть боковую панель',
		expandSidebarHint: 'Развернуть боковую панель',
		quickGo: 'Быстрый переход',
		searchResources: 'Поиск ресурсов...',
		filterSectionsAria: 'Фильтр разделов',
		clearSearch: 'Очистить поиск',
		noSectionsFound: 'Разделы не найдены',
		favorites: 'Избранное',
		recent: 'Недавние',
		clearRecent: 'Очистить историю недавних',
		clear: 'Очистить',
		networkTopology: 'Топология сети',
		portForwardSessions: 'Port-forward сессии',
		resizeSidebarAria: 'Изменить ширину боковой панели',
		resizeSidebarTitle: 'Перетащите, используйте ←/→ или двойной клик для сброса',

		// Resource Tabs Bar
		resourceTabsAria: 'Вкладки объектов',
		openedResourcesAria: 'Открытые ресурсы',
		pinTab: 'Закрепить вкладку',
		unpinTab: 'Открепить вкладку',
		closeTab: 'Закрыть вкладку',

		// Command Palette
		cmdPaletteAria: 'Палитра команд',
		cmdPalettePlaceholder: 'Поиск разделов, Pod, Deployment, YAML, логов и действий...',
		cmdPaletteSearchAria: 'Поиск в палитре команд',
		cmdPaletteRefreshIndex: 'Обновить индекс ресурсов',
		cmdPaletteClose: 'Закрыть палитру команд',
		cmdPaletteEmpty: 'Ничего не найдено по запросу.',
		cmdPaletteHintNav: '↑↓ навигация · Enter открыть · Esc закрыть',
		cmdCatSection: 'Раздел',
		cmdCatResource: 'Объект',
		cmdCatAction: 'Действие',
		cmdToggleSidebarTitleCollapse: 'Свернуть боковую панель',
		cmdToggleSidebarTitleExpand: 'Развернуть боковую панель',
		cmdToggleSidebarSub: 'Переключить режим иконок в меню слева',

		// Resource Table & Workbench
		createFromYaml: 'Создать из YAML',
		filterTableAria: 'Фильтр таблицы',
		filterByNamePlaceholder: 'Фильтр по имени...',
		filterNameOrNsPlaceholder: 'Имя или namespace',
		clearFilter: 'Очистить фильтр',
		colSettings: 'Настройки колонок',
		pinNameCol: 'Закрепить колонку «Имя» слева',
		resetColLayout: 'Сбросить настройки колонок',
		moveColLeft: 'Влево',
		moveColRight: 'Вправо',
		refreshList: 'Обновить список',
		refresh: 'Обновить',
		allStatuses: 'Все',
		statusFilterAria: 'Фильтр по статусу',
		retry: 'Повторить попытку',
		retryShort: 'Повторить',
		loadingObj: 'Загрузка информации об объекте...',
		objectNotFound: 'Объект не найден',
		forbiddenTitle: '403 · Недостаточно прав',
		backToList: 'К списку',
		close: 'Закрыть',
		copyValue: 'Копировать значение',
		actions: 'Действия',

		// Row Context Menu
		open: 'Открыть',
		openNewTab: 'Открыть в новой вкладке',
		logs: 'Логи',
		logsBottomPanel: 'Логи в нижней панели',
		addToFavorites: 'В избранное',
		removeFromFavorites: 'Убрать из избранного',
		copyName: 'Копировать имя',
		copyNsName: 'Копировать namespace/имя',

		// Inspector & YAML
		closePanelEsc: 'Закрыть панель (Esc)',
		backToListEsc: 'Вернуться к списку (Esc)',
		openLogsBottom: 'Открыть логи в нижней панели',
		openEventsBottom: 'Открыть Events в нижней панели',
		eventsDown: 'Events вниз',
		restoreSidePane: 'Вернуть боковую панель',
		expandFullscreen: 'Развернуть на весь экран',
		age: 'возраст',
		tabOverview: 'Обзор',
		tabEvents: 'Events',
		tabTimeline: 'Таймлайн',
		tabYaml: 'YAML',
		tabRollout: 'Rollout',
		tabLogs: 'Логи',
		yamlSecretNotice: 'Безопасная проекция: значения секретов (data / stringData) исключены из YAML манифеста.',
		yamlSearchBtn: 'Поиск',
		yamlSearchPlaceholder: 'Найти в YAML...',
		yamlSearchAria: 'Поиск в YAML',
		yamlSearchBarAria: 'Поиск по YAML',
		yamlSearchPrev: 'Предыдущее совпадение',
		yamlSearchNext: 'Следующее совпадение',
		yamlSearchClose: 'Закрыть поиск',
		yamlNoWrap: 'Без переноса',
		yamlWrap: 'С переносом',
		yamlToggleWrap: 'Переключить перенос строк',
		copy: 'Копировать',
		copied: 'Скопировано',
		yamlLoading: 'Загрузка YAML манифеста...',
		yamlLoadErr: 'Не удалось загрузить YAML',
		yamlEmpty: 'YAML манифест пуст.',

		// Overview (/c/[id])
		clusterOverview: 'Обзор кластера',
		entireCluster: 'весь кластер',
		loadingOverview: 'Загрузка сводки кластера…',
		resourceSummaryAria: 'Сводка ресурсов',
		clusterCpu: 'CPU кластера',
		clusterMemory: 'Память кластера',
		noNodeData: 'Нет данных по узлам',
		nodesLabel: 'Узлы (Nodes)',
		allNodesReady: 'Все узлы Ready',
		warningsLabel: 'Предупреждения',
		allNamespacesScope: 'по всем namespace',
		problemWorkloadsTitle: 'Проблемные Workloads и Pods',
		allPodsLink: 'Все Pods',
		noProblemObjects: 'Проблемных узлов, workloads и Pods в выбранной области не обнаружено.',
		colType: 'Тип',
		colName: 'Имя',
		colState: 'Состояние',
		colRestartsReady: 'Рестарты / Ready',
		topPodsCpuTitle: 'Топ Pods по CPU',
		noPodCpuMetrics: 'Нет метрик CPU по Pods.',
		topRestartContainers: 'Контейнеры с рестартами',
		noRestartContainers: 'Нет контейнеров с рестартами.',

		// Settings Page
		backToConnections: 'К подключениям',
		languageLegend: 'Язык интерфейса',
		langRu: 'Русский',
		langEn: 'English',
		themeLegend: 'Тема оформления',
		themeSystem: 'Системная',
		themeLight: 'Светлая',
		themeDark: 'Тёмная',
		densityLegend: 'Плотность таблиц',
		densityComfortable: 'Обычная',
		densityCompact: 'Компактная',
		settingsSaved: 'Настройки сохранены',
		saving: 'Сохранение…',
		save: 'Сохранить',
		shortcutsTitle: 'Горячие клавиши',
		shortcutsDesc: 'Локальные сочетания клавиш консоли. Поддерживаются раскладки RU/EN и правила платформ.',
		shortcutAction: 'Действие',
		shortcutKey: 'Сочетание',
		shortcutChange: 'Изменить',
		shortcutCancel: 'Отмена',
		shortcutPressKeys: 'Нажмите клавиши…',
		shortcutResetOne: 'Сброс',
		shortcutResetAll: 'Сбросить все',
		aboutNodusTitle: 'О Nodus',
		aboutNodusDesc: 'Локальная консоль для управления кластерами Kubernetes. По умолчанию работает в режиме чтения.',
		lucideLicenses: 'Лицензии иконок Lucide (ISC и Feather MIT)',

		// Clusters screen
		addCluster: 'Добавить',
		params: 'Параметры',
		deleteClusterTitle: 'Удалить подключение?',
		deleteClusterHint: 'Кластер не будет изменён.',
		deleteBtn: 'Удалить',
		noConnectionsTitle: 'Нет подключений',
		noConnectionsDesc: 'Добавьте kubeconfig.',
		statusConnected: 'Подключён',
		statusUnreachable: 'Недоступен',
		statusUnauthorized: 'Ошибка доступа',
		statusTlsError: 'Ошибка TLS',
		tlsInsecureBadge: 'TLS без проверки'
	},
	en: {
		// Shell & Header
		appTitle: 'Nodus · Kubernetes Console',
		navAria: 'Cluster navigation',
		topBarAria: 'Cluster top bar',
		openNav: 'Open navigation',
		closeNav: 'Close navigation',
		historyBack: 'Back',
		historyForward: 'Forward',
		clusterSelectAria: 'Select cluster',
		allConnections: 'All connections',
		nsSelectAria: 'Select namespace',
		allNamespaces: 'All namespaces',
		enterNsManual: 'Enter manually...',
		enterNsForbidden: 'Enter namespace (403)...',
		enterNsPlaceholder: 'namespace',
		cancelNsManual: 'Cancel manual namespace input',
		breadcrumbsAria: 'Breadcrumbs',
		overview: 'Overview',
		topology: 'Topology',
		apiCatalog: 'API Catalog',
		certificates: 'TLS Certificates',
		portForward: 'Port-Forward',
		settings: 'Settings',
		connections: 'Connections',
		importKubeconfig: 'Import kubeconfig',

		// Sidebar
		allConnectionsTitle: 'Nodus — all connections',
		collapseSidebar: 'Collapse sidebar',
		expandSidebar: 'Expand sidebar',
		collapseSidebarHint: 'Collapse sidebar',
		expandSidebarHint: 'Expand sidebar',
		quickGo: 'Quick Jump',
		searchResources: 'Filter sections...',
		filterSectionsAria: 'Filter sections',
		clearSearch: 'Clear search',
		noSectionsFound: 'No matching sections',
		favorites: 'Favorites',
		recent: 'Recent',
		clearRecent: 'Clear recent history',
		clear: 'Clear',
		networkTopology: 'Network Topology',
		portForwardSessions: 'Port-forward sessions',
		resizeSidebarAria: 'Resize sidebar width',
		resizeSidebarTitle: 'Drag, use ←/→ or double-click to reset',

		// Resource Tabs Bar
		resourceTabsAria: 'Resource tabs',
		openedResourcesAria: 'Open resources',
		pinTab: 'Pin tab',
		unpinTab: 'Unpin tab',
		closeTab: 'Close tab',

		// Command Palette
		cmdPaletteAria: 'Command palette',
		cmdPalettePlaceholder: 'Search sections, Pods, Deployments, YAML, logs and actions...',
		cmdPaletteSearchAria: 'Search command palette',
		cmdPaletteRefreshIndex: 'Refresh resource index',
		cmdPaletteClose: 'Close command palette',
		cmdPaletteEmpty: 'No matching commands or objects.',
		cmdPaletteHintNav: '↑↓ navigate · Enter open · Esc close',
		cmdCatSection: 'Section',
		cmdCatResource: 'Resource',
		cmdCatAction: 'Action',
		cmdToggleSidebarTitleCollapse: 'Collapse sidebar',
		cmdToggleSidebarTitleExpand: 'Expand sidebar',
		cmdToggleSidebarSub: 'Toggle icon-only navigation mode',

		// Resource Table & Workbench
		createFromYaml: 'Create from YAML',
		filterTableAria: 'Filter table',
		filterByNamePlaceholder: 'Filter by name...',
		filterNameOrNsPlaceholder: 'Name or namespace',
		clearFilter: 'Clear filter',
		colSettings: 'Column settings',
		pinNameCol: 'Pin "Name" column left',
		resetColLayout: 'Reset column layout',
		moveColLeft: 'Move left',
		moveColRight: 'Move right',
		refreshList: 'Refresh list',
		refresh: 'Refresh',
		allStatuses: 'All',
		statusFilterAria: 'Filter by status',
		retry: 'Retry',
		retryShort: 'Retry',
		loadingObj: 'Loading object details...',
		objectNotFound: 'Object not found',
		forbiddenTitle: '403 · Insufficient permissions',
		backToList: 'Back to list',
		close: 'Close',
		copyValue: 'Copy value',
		actions: 'Actions',

		// Row Context Menu
		open: 'Open',
		openNewTab: 'Open in new tab',
		logs: 'Logs',
		logsBottomPanel: 'Logs in bottom panel',
		addToFavorites: 'Add to favorites',
		removeFromFavorites: 'Remove from favorites',
		copyName: 'Copy name',
		copyNsName: 'Copy namespace/name',

		// Inspector & YAML
		closePanelEsc: 'Close panel (Esc)',
		backToListEsc: 'Back to list (Esc)',
		openLogsBottom: 'Open logs in bottom panel',
		openEventsBottom: 'Open Events in bottom panel',
		eventsDown: 'Events to dock',
		restoreSidePane: 'Restore side pane',
		expandFullscreen: 'Expand fullscreen',
		age: 'age',
		tabOverview: 'Overview',
		tabEvents: 'Events',
		tabTimeline: 'Timeline',
		tabYaml: 'YAML',
		tabRollout: 'Rollout',
		tabLogs: 'Logs',
		yamlSecretNotice: 'Safe projection: Secret values (data / stringData) are excluded from the YAML manifest.',
		yamlSearchBtn: 'Find',
		yamlSearchPlaceholder: 'Find in YAML...',
		yamlSearchAria: 'Find in YAML',
		yamlSearchBarAria: 'Search within YAML',
		yamlSearchPrev: 'Previous match',
		yamlSearchNext: 'Next match',
		yamlSearchClose: 'Close search',
		yamlNoWrap: 'No wrap',
		yamlWrap: 'Wrap lines',
		yamlToggleWrap: 'Toggle line wrap',
		copy: 'Copy',
		copied: 'Copied',
		yamlLoading: 'Loading YAML manifest...',
		yamlLoadErr: 'Failed to load YAML',
		yamlEmpty: 'YAML manifest is empty.',

		// Overview (/c/[id])
		clusterOverview: 'Cluster Overview',
		entireCluster: 'entire cluster',
		loadingOverview: 'Loading cluster summary…',
		resourceSummaryAria: 'Resource summary',
		clusterCpu: 'Cluster CPU',
		clusterMemory: 'Cluster Memory',
		noNodeData: 'No node data available',
		nodesLabel: 'Nodes',
		allNodesReady: 'All nodes Ready',
		warningsLabel: 'Warnings',
		allNamespacesScope: 'across all namespaces',
		problemWorkloadsTitle: 'Problem Workloads & Pods',
		allPodsLink: 'All Pods',
		noProblemObjects: 'No unhealthy nodes, workloads, or Pods found in the selected scope.',
		colType: 'Kind',
		colName: 'Name',
		colState: 'State',
		colRestartsReady: 'Restarts / Ready',
		topPodsCpuTitle: 'Top Pods by CPU',
		noPodCpuMetrics: 'No Pod CPU metrics available.',
		topRestartContainers: 'Containers with Restarts',
		noRestartContainers: 'No containers with restarts.',

		// Settings Page
		backToConnections: 'Connections',
		languageLegend: 'Interface language',
		langRu: 'Русский',
		langEn: 'English',
		themeLegend: 'Color theme',
		themeSystem: 'System',
		themeLight: 'Light',
		themeDark: 'Dark',
		densityLegend: 'Table density',
		densityComfortable: 'Comfortable',
		densityCompact: 'Compact',
		settingsSaved: 'Settings saved',
		saving: 'Saving…',
		save: 'Save',
		shortcutsTitle: 'Keyboard Shortcuts',
		shortcutsDesc: 'Local console shortcuts. Supports RU/EN layouts and platform modifier keys.',
		shortcutAction: 'Action',
		shortcutKey: 'Shortcut',
		shortcutChange: 'Change',
		shortcutCancel: 'Cancel',
		shortcutPressKeys: 'Press keys…',
		shortcutResetOne: 'Reset',
		shortcutResetAll: 'Reset all',
		aboutNodusTitle: 'About Nodus',
		aboutNodusDesc: 'Local Kubernetes cluster management console. Read-only by default.',
		lucideLicenses: 'Lucide icons licenses (ISC and Feather MIT)',

		// Clusters screen
		addCluster: 'Add',
		params: 'Settings',
		deleteClusterTitle: 'Delete connection?',
		deleteClusterHint: 'The cluster itself will not be modified.',
		deleteBtn: 'Delete',
		noConnectionsTitle: 'No connections',
		noConnectionsDesc: 'Import a kubeconfig to get started.',
		statusConnected: 'Connected',
		statusUnreachable: 'Unreachable',
		statusUnauthorized: 'Unauthorized',
		statusTlsError: 'TLS error',
		tlsInsecureBadge: 'Insecure TLS'
	}
} as const;

export type MessageKey = keyof (typeof MESSAGES)['ru'];

export function t(loc: AppLocale, key: MessageKey): string {
	return MESSAGES[loc]?.[key] ?? MESSAGES.ru[key];
}

export function tr(loc: AppLocale, ru: string, en: string): string {
	return loc === 'en' ? en : ru;
}

export const RU_EN_GROUPS: Record<string, { ru: string; en: string }> = {
	cluster: { ru: 'Кластер', en: 'Cluster' },
	workloads: { ru: 'Нагрузки', en: 'Workloads' },
	network: { ru: 'Сеть', en: 'Network' },
	configuration: { ru: 'Конфигурация', en: 'Configuration' },
	storage: { ru: 'Хранилище', en: 'Storage' }
};

export const RU_EN_COLUMN_HEADERS: Record<string, { ru: string; en: string }> = {
	name: { ru: 'Имя', en: 'Name' },
	namespace: { ru: 'Namespace', en: 'Namespace' },
	status: { ru: 'Статус', en: 'Status' },
	ready: { ru: 'Ready', en: 'Ready' },
	restarts: { ru: 'Рестарты', en: 'Restarts' },
	lastRestart: { ru: 'Посл. рестарт', en: 'Last restart' },
	age: { ru: 'Возраст', en: 'Age' },
	node: { ru: 'Узел', en: 'Node' },
	version: { ru: 'Версия', en: 'Version' },
	roles: { ru: 'Роли', en: 'Roles' },
	reason: { ru: 'Причина', en: 'Reason' },
	cpu: { ru: 'CPU', en: 'CPU' },
	memory: { ru: 'Память', en: 'Memory' },
	upToDate: { ru: 'Актуальные', en: 'Up-to-date' },
	available: { ru: 'Доступны', en: 'Available' },
	desired: { ru: 'Желаемо', en: 'Desired' },
	current: { ru: 'Текущие', en: 'Current' },
	completions: { ru: 'Завершения', en: 'Completions' },
	duration: { ru: 'Длительность', en: 'Duration' },
	schedule: { ru: 'Расписание', en: 'Schedule' },
	suspend: { ru: 'Пауза', en: 'Suspend' },
	active: { ru: 'Активны', en: 'Active' },
	lastSchedule: { ru: 'Посл. запуск', en: 'Last schedule' },
	type: { ru: 'Тип', en: 'Type' },
	clusterIP: { ru: 'Cluster IP', en: 'Cluster IP' },
	externalIP: { ru: 'External IP', en: 'External IP' },
	ports: { ru: 'Порты', en: 'Ports' },
	hosts: { ru: 'Хосты', en: 'Hosts' },
	address: { ru: 'Адрес', en: 'Address' },
	podSelector: { ru: 'Селектор', en: 'Selector' },
	keys: { ru: 'Ключи', en: 'Keys' },
	volume: { ru: 'Том', en: 'Volume' },
	capacity: { ru: 'Ёмкость', en: 'Capacity' },
	accessModes: { ru: 'Доступ', en: 'Access modes' },
	storageClass: { ru: 'Класс', en: 'StorageClass' },
	claim: { ru: 'Заявка', en: 'Claim' },
	reclaimPolicy: { ru: 'Политика', en: 'Reclaim policy' },
	involvedObject: { ru: 'Объект', en: 'Object' },
	message: { ru: 'Сообщение', en: 'Message' },
	count: { ru: 'Кол-во', en: 'Count' },
	lastSeen: { ru: 'Посл. раз', en: 'Last seen' }
};

export function translateColumnHeader(colId: string, fallback: string, loc: AppLocale): string {
	const found = RU_EN_COLUMN_HEADERS[colId];
	if (found) return found[loc];
	return fallback;
}

export function translateGroupTitle(groupId: string, fallback: string, loc: AppLocale): string {
	return RU_EN_GROUPS[groupId]?.[loc] ?? fallback;
}
