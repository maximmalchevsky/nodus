import { get } from 'svelte/store';
import type { RawResource } from '../api/types';
import { calculatePodLastRestart, calculatePodReady, calculatePodRestarts } from './schemaRegistry';
import { localeStore, tr, type AppLocale } from '../i18n';

type Fields = Record<string, unknown>;
export const fields = (value: unknown): Fields =>
	value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Fields : {};
const entries = (value: unknown): Fields[] => Array.isArray(value) ? value.map(fields) : [];
const text = (value: unknown): string => typeof value === 'string' ? value : '';

export interface PodContainer {
	name: string;
	init: boolean;
	spec: Fields;
	status: Fields;
	source: string;
}
export interface PodObservation {
	title: string;
	message: string;
	source: string;
	severity: 'info' | 'warning' | 'error';
	container?: string;
	nextStep?: string;
}

export function getPodContainers(pod: RawResource): PodContainer[] {
	const spec = fields(pod.spec);
	const status = fields(pod.status);
	return [false, true].flatMap(init => {
		const key = init ? 'initContainers' : 'containers';
		const statusKey = init ? 'initContainerStatuses' : 'containerStatuses';
		const statuses = entries(status[statusKey]);
		return entries(spec[key]).filter(c => text(c.name)).map(c => ({
			name: text(c.name), init, spec: c,
			status: statuses.find(s => s.name === c.name) || {},
			source: `status.${statusKey}[name=${text(c.name)}]`
		}));
	});
}

export function currentLogAvailability(pod: RawResource, name: string, loc: AppLocale = get(localeStore)): { available: boolean; reason: string } {
	const container = getPodContainers(pod).find(c => c.name === name);
	if (!container) return { available: false, reason: tr(loc, 'Контейнер не указан в spec Pod.', 'Container is not specified in Pod spec.') };
	const state = fields(container.status.state);
	if (state.running || state.terminated) return { available: true, reason: '' };
	if (state.waiting) {
		const waiting = fields(state.waiting);
		return {
			available: false,
			reason: tr(
				loc,
				`Контейнер ожидает запуска: ${text(waiting.reason) || 'Waiting'}. ${text(waiting.message) || 'Причина не указана в данных Pod.'}`,
				`Container is waiting to start: ${text(waiting.reason) || 'Waiting'}. ${text(waiting.message) || 'No reason reported in Pod data.'}`
			)
		};
	}
	return {
		available: false,
		reason: tr(
			loc,
			'Состояние контейнера не сообщено. Доступность текущих логов неизвестна.',
			'Container state is not reported. Live log availability is unknown.'
		)
	};
}

const readinessConditions = new Set(['Ready', 'ContainersReady', 'Initialized', 'PodScheduled', 'PodReadyToStartContainers']);

function terminationCheck(container: PodContainer, end: Fields, loc: AppLocale): string {
	if (end.reason === 'OOMKilled') {
		const limit = text(fields(fields(container.spec.resources).limits).memory);
		return limit
			? tr(loc, `Сверьте пик потребления памяти перед остановкой с лимитом контейнера ${limit}.`, `Compare peak memory use before termination with the container limit of ${limit}.`)
			: tr(loc, 'Проверьте потребление памяти перед остановкой и события узла о нехватке памяти.', 'Check memory use before termination and node memory pressure events.');
	}
	if (end.exitCode === 137) {
		return tr(loc,
			'По коду 137 нельзя установить причину. Сопоставьте время остановки с событиями Pod и узла.',
			'Exit code 137 alone does not identify the cause. Match the stop time to Pod and node events.'
		);
	}
	return container.init
		? tr(loc, 'Откройте логи init-контейнера. Проверьте, на каком шаге остановилась инициализация.', 'Open the init container logs to identify which startup step stopped.')
		: tr(loc, 'Проверьте последние строки логов контейнера и параметры запуска в YAML.', 'Check the last container log lines and the startup arguments in YAML.');
}

function waitingCheck(container: PodContainer, reason: string, last: Fields, loc: AppLocale): string | undefined {
	switch (reason) {
		case 'CrashLoopBackOff':
			if (last.reason === 'OOMKilled' || last.exitCode === 137) return terminationCheck(container, last, loc);
			if (Object.keys(last).length) {
				return tr(loc, 'Откройте предыдущие логи и найдите последнее сообщение перед перезапуском.', 'Open previous logs and check the last message before the restart.');
			}
			return tr(loc, 'В событиях Pod проверьте сообщения перед BackOff. Сверьте параметры запуска в YAML.', 'Check Pod events preceding BackOff and the startup arguments in YAML.');
		case 'ErrImagePull':
		case 'ImagePullBackOff':
			return tr(loc, 'Сверьте имя и тег образа. В событиях проверьте ответ реестра и доступ через imagePullSecrets.', 'Verify the image name and tag. Check events for the registry response and verify access via imagePullSecrets.');
		case 'InvalidImageName':
			return tr(loc, 'Проверьте формат имени образа, тега и digest в YAML.', 'Verify the image name, tag and digest format in YAML.');
		case 'CreateContainerConfigError':
			return tr(loc, 'Сверьте ссылки на ConfigMap и Secret в YAML с именами объектов и ключей в этом namespace.', 'Match ConfigMap and Secret references in YAML to object names and keys in this namespace.');
		case 'ContainerCreating':
			return tr(loc, 'Проверьте события Pod о подключении томов и настройке сети.', 'Check Pod events for volume mounts and network setup.');
	}
}

export function diagnosePod(pod: RawResource, loc: AppLocale = get(localeStore)): PodObservation[] {
	const status = fields(pod.status);
	const phase = text(status.phase);
	const complete = phase === 'Succeeded';
	const result: PodObservation[] = [{
		title: phase || tr(loc, 'Состояние Pod не сообщено', 'Pod state not reported'),
		message: [text(status.reason), text(status.message)].filter(Boolean).join(': ') ||
			(phase === 'Pending' || phase === 'Failed' ? tr(loc, 'Причина не указана в данных Pod.', 'No reason reported in Pod data.') : ''),
		source: 'status.phase / status.reason / status.message',
		nextStep: status.reason === 'Evicted'
			? tr(loc, 'Сверьте причину выселения Pod с событиями узла и доступными ресурсами.', 'Compare the eviction reason with node events and available resources.')
			: undefined,
		severity: phase === 'Failed' ? 'error' : phase === 'Pending' || !phase ? 'warning' : 'info'
	}];
	for (const condition of entries(status.conditions)) {
		const type = text(condition.type);
		const value = text(condition.status) || 'Unknown';
		if (!complete && readinessConditions.has(type) && value !== 'True') {
			result.push({
				title: `${type}: ${value}${type === 'Ready' && value === 'False' ? ' (NotReady)' : ''}`,
				message: [text(condition.reason), text(condition.message)].filter(Boolean).join(': ') || tr(loc, 'Причина не указана в данных Pod.', 'No reason reported in Pod data.'),
				nextStep: type === 'PodScheduled' && value === 'False' && condition.reason === 'Unschedulable'
					? tr(loc, 'Найдите FailedScheduling в событиях. Сверьте requests, nodeSelector и tolerations с доступными узлами.', 'Look for FailedScheduling in events. Compare requests, nodeSelector and tolerations with available nodes.')
					: undefined,
				source: `status.conditions[type=${type}]`, severity: 'warning'
			});
		}
	}
	const containers = getPodContainers(pod);
	if (!containers.length) {
		result.push({
			title: tr(loc, 'Данные контейнеров отсутствуют', 'Container data is missing'),
			message: tr(loc, 'Причина не указана в данных Pod.', 'No reason reported in Pod data.'),
			source: 'spec.containers / spec.initContainers',
			severity: 'warning'
		});
	}
	for (const c of containers) {
		const state = fields(c.status.state);
		const last = fields(fields(c.status.lastState).terminated);
		const prefix = `${c.init ? 'init / ' : ''}${c.name}`;
		if (state.waiting) {
			const waiting = fields(state.waiting);
			const reason = text(waiting.reason) || 'Waiting';
			const runningInit = reason === 'PodInitializing'
				? containers.find(candidate => candidate.init && candidate.spec.restartPolicy !== 'Always' && fields(candidate.status.state).running)
				: undefined;
			result.push({
				title: `${prefix}: ${reason}`,
				message: text(waiting.message) || tr(loc, 'Причина не указана в данных Pod.', 'No reason reported in Pod data.'),
				source: `${c.source}.state.waiting`,
				nextStep: runningInit
					? tr(loc, `Инициализация продолжается. Проверьте ход запуска в логах ${runningInit.name}.`, `Initialization is in progress. Check the logs of ${runningInit.name} for progress.`)
					: waitingCheck(c, reason, last, loc),
				severity: ['CrashLoopBackOff', 'ImagePullBackOff', 'ErrImagePull'].includes(reason) ? 'error' : 'warning',
				container: c.name
			});
		} else if (state.terminated) {
			const end = fields(state.terminated);
			const code = typeof end.exitCode === 'number' ? end.exitCode : tr(loc, 'не указан', 'not reported');
			result.push({
				title: `${prefix}: ${text(end.reason) || 'Terminated'} · exit ${code}`,
				message: [text(end.message), text(end.finishedAt)].filter(Boolean).join(' · '),
				source: `${c.source}.state.terminated`,
				severity: end.exitCode === 0 ? 'info' : 'error',
				nextStep: end.exitCode === 0 ? undefined : terminationCheck(c, end, loc),
				container: c.name
			});
		} else if (!state.running) {
			result.push({
				title: `${prefix}: ${tr(loc, 'состояние не сообщено', 'state not reported')}`,
				message: tr(loc, 'Причина не указана в данных Pod.', 'No reason reported in Pod data.'),
				source: `${c.source}.state`,
				severity: 'warning',
				container: c.name
			});
		} else if (!complete && c.status.ready === false && !c.init) {
			result.push({
				title: `${prefix}: NotReady`,
				message: tr(loc, 'ready=false. Причина не указана в данных контейнера.', 'ready=false. No reason reported in container data.'),
				source: `${c.source}.ready`,
				nextStep: c.spec.readinessProbe
					? tr(loc, 'В событиях Unhealthy проверьте, сообщал ли kubelet об ошибках readinessProbe.', 'Check Unhealthy events for any readinessProbe failures reported by kubelet.')
					: tr(loc, 'Сверьте время запуска с логами приложения и событиями Pod.', 'Compare the startup time with application logs and Pod events.'),
				severity: 'warning',
				container: c.name
			});
		}
		if (Object.keys(last).length) {
			const lastExit = typeof last.exitCode === 'number' ? last.exitCode : tr(loc, 'не указан', 'not reported');
			result.push({
				title: tr(
					loc,
					`${prefix}: последнее завершение · ${text(last.reason) || 'Terminated'} · exit ${lastExit}`,
					`${prefix}: last termination · ${text(last.reason) || 'Terminated'} · exit ${lastExit}`
				),
				message: [text(last.message), text(last.finishedAt)].filter(Boolean).join(' · '),
				source: `${c.source}.lastState.terminated`,
				severity: 'info',
				container: c.name
			});
		}
	}
	return result;
}

export interface PreviousLogAvailability {
	available: boolean;
	reason: string;
	exitCode?: number;
	finishedAt?: string;
	message?: string;
	restartCount?: number;
	source?: string;
}

export function previousLogAvailability(pod: RawResource, name: string, loc: AppLocale = get(localeStore)): PreviousLogAvailability {
	const container = getPodContainers(pod).find(c => c.name === name);
	if (!container) return { available: false, reason: tr(loc, 'Контейнер не указан в spec Pod.', 'Container is not specified in Pod spec.') };
	const last = fields(fields(container.status.lastState).terminated);
	if (!Object.keys(last).length) {
		return {
			available: false,
			reason: tr(
				loc,
				'В данных Pod нет сведений о предыдущем завершении контейнера (lastState.terminated).',
				'Pod data does not report previous container termination (lastState.terminated).'
			)
		};
	}
	return {
		available: true,
		reason: text(last.reason) || 'Terminated',
		exitCode: typeof last.exitCode === 'number' ? last.exitCode : undefined,
		finishedAt: text(last.finishedAt) || undefined,
		message: text(last.message) || undefined,
		restartCount: typeof container.status.restartCount === 'number' ? container.status.restartCount : undefined,
		source: `${container.source}.lastState.terminated`
	};
}

export interface PodOverviewSummary {
	healthKind: 'problem' | 'healthy' | 'completed' | 'unknown';
	phaseText: string;
	readyText: string;
	readyClass: 'status-running' | 'status-warn' | 'status-muted';
	hasRestarts: boolean;
	restartCount: number;
	lastRestartAge: string;
	observations: PodObservation[];
}

export function summarizePodOverview(pod: RawResource, loc: AppLocale = get(localeStore)): PodOverviewSummary {
	const status = fields(pod.status);
	const phase = text(status.phase);
	const terminating = Boolean(pod.metadata?.deletionTimestamp);
	const containers = getPodContainers(pod);
	const regularContainers = containers.filter(c => !c.init);
	// Prefer a concrete failure over a generic phase of the same severity.
	const severity = { error: 0, warning: 1, info: 2 };
	const observations = diagnosePod(pod, loc).sort((a, b) =>
		severity[a.severity] - severity[b.severity] || Number(Boolean(b.nextStep)) - Number(Boolean(a.nextStep))
	);
	const hasErrorObs = observations.some(o => o.severity === 'error');
	const hasWarningObs = observations.some(o => o.severity === 'warning');
	const noContainerStates = containers.length === 0 || (phase === 'Running' && containers.every(c => !Object.keys(fields(c.status.state)).length));

	let healthKind: PodOverviewSummary['healthKind'];
	if (!hasErrorObs && !terminating && (!phase || phase === 'Unknown' || noContainerStates)) {
		healthKind = 'unknown';
	} else if (phase === 'Succeeded' && !terminating && !hasErrorObs && !hasWarningObs) {
		healthKind = 'completed';
	} else if (phase === 'Running' && !terminating && !hasErrorObs && !hasWarningObs) {
		healthKind = 'healthy';
	} else {
		healthKind = 'problem';
	}

	let phaseText = phase || tr(loc, 'Не сообщено', 'Not reported');
	if (terminating) {
		phaseText = phase ? `Terminating (${phase})` : 'Terminating';
	}

	const readyCond = entries(status.conditions).find(c => text(c.type) === 'Ready');
	const readyCondStatus = readyCond ? (text(readyCond.status) || 'Unknown') : '';
	const hasContainerReadyInfo = regularContainers.some(c => typeof c.status.ready === 'boolean');
	const readyRatio = regularContainers.length === 0 ? '0/0' : hasContainerReadyInfo ? calculatePodReady(pod) : '';
	let readyText = tr(loc, 'Не сообщено', 'Not reported');
	if (readyRatio) {
		readyText = readyCondStatus && readyCondStatus !== 'True' ? `${readyRatio} (${readyCondStatus})` : readyRatio;
	} else if (readyCondStatus) {
		readyText = readyCondStatus;
	}
	const allRegularReady = regularContainers.length > 0 && regularContainers.every(c => c.status.ready === true) && (!readyCondStatus || readyCondStatus === 'True');
	const readyClass: PodOverviewSummary['readyClass'] =
		phase === 'Succeeded' || (!hasContainerReadyInfo && !readyCondStatus)
			? 'status-muted'
			: allRegularReady
				? 'status-running'
				: 'status-warn';

	const restartCount = calculatePodRestarts(pod);
	const lastRestartAge = calculatePodLastRestart(pod);

	return {
		healthKind,
		phaseText,
		readyText,
		readyClass,
		hasRestarts: restartCount > 0 || containers.some(c => previousLogAvailability(pod, c.name).available),
		restartCount,
		lastRestartAge,
		observations
	};
}

/** Only the explicit ObjectReference fieldPath associates an Event with a container. */
export function eventContainer(pod: RawResource, event: RawResource): string | undefined {
	if (pod.kind !== 'Pod') return;
	const ref = fields(event.involvedObject);
	if (ref.kind !== 'Pod' || ref.name !== pod.metadata.name || ref.namespace !== pod.metadata.namespace) return;
	if (ref.uid && pod.metadata.uid && ref.uid !== pod.metadata.uid) return;
	const match = /^spec\.(containers|initContainers)\{([^{}]+)\}$/.exec(text(ref.fieldPath));
	if (!match) return;
	return getPodContainers(pod).find(c => c.name === match[2] && c.init === (match[1] === 'initContainers'))?.name;
}
