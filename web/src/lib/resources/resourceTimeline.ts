import { get } from 'svelte/store';
import type { RawResource } from '../api/types';
import { localeStore, tr, type AppLocale } from '../i18n';
import {
	findOwnedHierarchy,
	type BoundedResourceResult,
	type RelationError
} from './deploymentRelations';
import { fields, getPodContainers } from './podDiagnostics';
import { resourceReferencePath } from './resourceLinks';

export type TimelineResourceKind = 'pods' | 'deployments' | 'statefulsets';

export type TimelineCategory = 'creation' | 'condition' | 'container' | 'rollout' | 'event';

export type TimelineTone = 'ok' | 'warn' | 'error' | 'info' | 'muted';

export interface TimelineEntry {
	id: string;
	timestamp: string;
	timestampMs: number;
	category: TimelineCategory;
	tone: TimelineTone;
	title: string;
	detail?: string;
	source: string;
	transition?: string;
	count?: number;
	resourceLink?: { label: string; href: string };
	container?: string;
	eventType?: string;
}

export interface UndatedTimelineItem {
	id: string;
	category: TimelineCategory;
	tone: TimelineTone;
	title: string;
	detail?: string;
	source: string;
	reason: string;
}

export type TimelineNoticeCode =
	| 'missing-uid'
	| 'events-unavailable'
	| 'events-forbidden'
	| 'events-error'
	| 'events-truncated'
	| 'events-uidless-skipped'
	| 'replicasets-unavailable'
	| 'replicasets-forbidden'
	| 'replicasets-error'
	| 'replicasets-truncated'
	| 'undated-items';

export interface TimelineNotice {
	id: string;
	tone: 'warn' | 'error' | 'info';
	code: TimelineNoticeCode;
	message: string;
}

export interface TimelineBuildInput {
	clusterId: string;
	kind: TimelineResourceKind;
	resource: RawResource;
	events?: BoundedResourceResult | null;
	eventsError?: RelationError;
	replicaSets?: BoundedResourceResult | null;
	replicaSetsError?: RelationError;
	sortOrder?: 'desc' | 'asc';
	locale?: AppLocale;
}

export interface ResourceTimelineModel {
	entries: TimelineEntry[];
	undated: UndatedTimelineItem[];
	notices: TimelineNotice[];
	incomplete: boolean;
	statefulSetRevisions?: {
		current?: string;
		update?: string;
		differs: boolean;
	};
	stats: {
		total: number;
		creation: number;
		conditions: number;
		containers: number;
		rollout: number;
		events: number;
		undated: number;
		unverifiedEventsSkipped: number;
	};
}

export function isTimelineKind(kind: string): kind is TimelineResourceKind {
	return kind === 'pods' || kind === 'deployments' || kind === 'statefulsets';
}

/**
 * Parses a Kubernetes RFC3339 timestamp strictly.
 * Rejects empty values, unparseable strings, and zero/epoch placeholders (<= 0).
 */
export function parseValidTimestamp(raw: unknown): { iso: string; ms: number } | null {
	if (typeof raw !== 'string') return null;
	const trimmed = raw.trim();
	if (!trimmed) return null;
	const ms = Date.parse(trimmed);
	if (!Number.isFinite(ms) || ms <= 0) return null;
	return { iso: trimmed, ms };
}

function defaultKindName(kind: TimelineResourceKind): string {
	if (kind === 'pods') return 'Pod';
	if (kind === 'deployments') return 'Deployment';
	return 'StatefulSet';
}

function defaultApiVersion(kind: TimelineResourceKind): string {
	return kind === 'pods' ? 'v1' : 'apps/v1';
}

function conditionTone(kind: TimelineResourceKind, type: string, status: string): TimelineTone {
	if (kind === 'deployments') {
		if (type === 'ReplicaFailure') {
			return status === 'True' ? 'error' : status === 'False' ? 'ok' : 'warn';
		}
		if (type === 'Available' || type === 'Progressing') {
			return status === 'True' ? 'ok' : status === 'False' ? 'error' : 'warn';
		}
	}
	if (kind === 'pods') {
		if (
			type === 'Ready' ||
			type === 'ContainersReady' ||
			type === 'Initialized' ||
			type === 'PodScheduled' ||
			type === 'PodReadyToStartContainers'
		) {
			return status === 'True' ? 'ok' : status === 'False' ? 'warn' : 'warn';
		}
	}
	if (status === 'True') return 'info';
	if (status === 'False' || status === 'Unknown') return 'warn';
	return 'muted';
}

function pickEventTimestamp(ev: RawResource): { iso: string; ms: number; field: string } | null {
	const raw = ev as Record<string, unknown>;
	const series = fields(raw.series);
	const candidates: [string, unknown][] = [
		['series.lastObservedTime', series.lastObservedTime],
		['lastTimestamp', raw.lastTimestamp],
		['eventTime', raw.eventTime],
		['metadata.creationTimestamp', ev.metadata?.creationTimestamp]
	];
	for (const [field, value] of candidates) {
		const parsed = parseValidTimestamp(value);
		if (parsed) {
			return { ...parsed, field };
		}
	}
	return null;
}

function extractEventCount(ev: RawResource): number {
	const raw = ev as Record<string, unknown>;
	const series = fields(raw.series);
	for (const n of [series.count, raw.count]) {
		if (typeof n === 'number' && Number.isSafeInteger(n) && n > 0) {
			return n;
		}
	}
	return 1;
}

function validRevision(res: RawResource): string {
	const raw = res.metadata?.annotations?.['deployment.kubernetes.io/revision'];
	if (typeof raw !== 'string') return '';
	const trimmed = raw.trim();
	return /^\d+$/.test(trimmed) ? trimmed : '';
}

function formatTerminationTransition(term: Record<string, unknown>, loc: AppLocale): string {
	const parts: string[] = [];
	if (typeof term.reason === 'string' && term.reason.trim()) {
		parts.push(term.reason.trim());
	}
	if (typeof term.exitCode === 'number' && Number.isFinite(term.exitCode)) {
		parts.push(tr(loc, `exit ${term.exitCode}`, `exit ${term.exitCode}`));
	}
	if (typeof term.signal === 'number' && Number.isFinite(term.signal) && term.signal > 0) {
		parts.push(`signal ${term.signal}`);
	}
	return parts.join(' · ');
}

function terminationTone(term: Record<string, unknown>): TimelineTone {
	const reason = typeof term.reason === 'string' ? term.reason : '';
	const exitCode = typeof term.exitCode === 'number' ? term.exitCode : null;
	if (reason === 'OOMKilled' || reason === 'Error' || (exitCode !== null && exitCode !== 0)) {
		return 'error';
	}
	if (reason === 'Completed' || exitCode === 0) {
		return 'muted';
	}
	return 'warn';
}

const CATEGORY_ORDER: Record<TimelineCategory, number> = {
	creation: 0,
	rollout: 1,
	condition: 2,
	container: 3,
	event: 4
};

function collectConditionEntries(
	entries: TimelineEntry[],
	undated: UndatedTimelineItem[],
	kind: TimelineResourceKind,
	res: RawResource,
	sourcePrefix: string,
	category: TimelineCategory,
	loc: AppLocale,
	resourceLink?: { label: string; href: string },
	toneFn?: (type: string, status: string) => TimelineTone
): void {
	const statusObj = fields(res.status);
	const rawConditions = Array.isArray(statusObj.conditions) ? statusObj.conditions : [];

	rawConditions.forEach((rawCond, idx) => {
		const cond = fields(rawCond);
		const type = typeof cond.type === 'string' && cond.type.trim() ? cond.type.trim() : `Condition-${idx}`;
		const condStatus =
			typeof cond.status === 'string' && cond.status.trim() ? cond.status.trim() : 'Unknown';
		const reason = typeof cond.reason === 'string' ? cond.reason.trim() : '';
		const message = typeof cond.message === 'string' ? cond.message.trim() : '';
		const tone = toneFn ? toneFn(type, condStatus) : conditionTone(kind, type, condStatus);
		const transition = reason ? `${condStatus} (${reason})` : condStatus;

		const transitionTime = parseValidTimestamp(cond.lastTransitionTime);
		const updateTime = parseValidTimestamp(cond.lastUpdateTime);
		const baseSource = `${sourcePrefix}status.conditions[type=${type}]`;

		if (!transitionTime && !updateTime) {
			undated.push({
				id: `${sourcePrefix}cond-undated:${type}:${idx}`,
				category,
				tone,
				title: `${type}: ${condStatus}`,
				detail: message || undefined,
				source: baseSource,
				reason: tr(
					loc,
					'В ответе API отсутствует дата перехода (lastTransitionTime / lastUpdateTime).',
					'API response does not report a transition timestamp (lastTransitionTime / lastUpdateTime).'
				)
			});
			return;
		}

		if (transitionTime) {
			entries.push({
				id: `${sourcePrefix}cond-trans:${type}:${idx}`,
				timestamp: transitionTime.iso,
				timestampMs: transitionTime.ms,
				category,
				tone,
				title: `${type} → ${condStatus}`,
				transition,
				detail: message || undefined,
				source: `${baseSource}.lastTransitionTime`,
				resourceLink
			});
		}

		if (updateTime && (!transitionTime || updateTime.ms !== transitionTime.ms)) {
			entries.push({
				id: `${sourcePrefix}cond-upd:${type}:${idx}`,
				timestamp: updateTime.iso,
				timestampMs: updateTime.ms,
				category,
				tone,
				title: tr(loc, `${type} обновлено (${condStatus})`, `${type} updated (${condStatus})`),
				transition,
				detail: message || undefined,
				source: `${baseSource}.lastUpdateTime`,
				resourceLink
			});
		}
	});
}

export function buildResourceTimeline(input: TimelineBuildInput): ResourceTimelineModel {
	const loc = input.locale ?? get(localeStore);
	const sortOrder = input.sortOrder ?? 'desc';
	const { clusterId, kind, resource } = input;
	const entries: TimelineEntry[] = [];
	const undated: UndatedTimelineItem[] = [];
	const notices: TimelineNotice[] = [];

	const resKind = resource.kind || defaultKindName(kind);
	const resApiVersion = resource.apiVersion || defaultApiVersion(kind);
	const resNs = resource.metadata?.namespace || '';
	const resName = resource.metadata?.name || '—';
	const resUid = typeof resource.metadata?.uid === 'string' ? resource.metadata.uid.trim() : '';
	let incomplete = false;
	let unverifiedEventsSkipped = 0;

	// 1. Creation & deletion timestamps
	const createdAt = parseValidTimestamp(resource.metadata?.creationTimestamp);
	if (createdAt) {
		entries.push({
			id: `creation:${resUid || resName}`,
			timestamp: createdAt.iso,
			timestampMs: createdAt.ms,
			category: 'creation',
			tone: 'info',
			title: tr(loc, `${resKind} создан`, `${resKind} created`),
			detail: resNs ? `${resNs}/${resName}` : resName,
			source: 'metadata.creationTimestamp'
		});
	} else {
		undated.push({
			id: `creation-undated:${resName}`,
			category: 'creation',
			tone: 'muted',
			title: tr(loc, `Создание ${resKind}`, `${resKind} creation`),
			source: 'metadata.creationTimestamp',
			reason: tr(
				loc,
				'Время создания не сообщено в metadata.creationTimestamp.',
				'Creation timestamp is not reported in metadata.creationTimestamp.'
			)
		});
	}

	const deletedAt = parseValidTimestamp(resource.metadata?.deletionTimestamp);
	if (deletedAt) {
		entries.push({
			id: `deletion:${resUid || resName}`,
			timestamp: deletedAt.iso,
			timestampMs: deletedAt.ms,
			category: 'creation',
			tone: 'warn',
			title: tr(loc, `Запрошено удаление ${resKind}`, `${resKind} deletion requested`),
			source: 'metadata.deletionTimestamp'
		});
	}

	// 2. Primary resource conditions
	collectConditionEntries(entries, undated, kind, resource, '', 'condition', loc);

	// 3. Pod startTime & container states / last terminations / restarts (no inferred dates)
	if (kind === 'pods') {
		const podStatus = fields(resource.status);
		const podStart = parseValidTimestamp(podStatus.startTime);
		if (podStart) {
			const nodeName =
				typeof fields(resource.spec).nodeName === 'string' ? String(fields(resource.spec).nodeName) : '';
			entries.push({
				id: `pod-start:${resUid || resName}`,
				timestamp: podStart.iso,
				timestampMs: podStart.ms,
				category: 'container',
				tone: 'info',
				title: tr(loc, 'Pod запущен', 'Pod start time'),
				detail: nodeName ? tr(loc, `Узел: ${nodeName}`, `Node: ${nodeName}`) : undefined,
				source: 'status.startTime'
			});
		}

		for (const c of getPodContainers(resource)) {
			const label = c.init ? `init/${c.name}` : c.name;
			const state = fields(c.status.state);
			const lastState = fields(c.status.lastState);
			const lastTerm = fields(lastState.terminated);
			const currTerm = fields(state.terminated);
			const currRun = fields(state.running);
			const restartCount =
				typeof c.status.restartCount === 'number' && Number.isFinite(c.status.restartCount)
					? c.status.restartCount
					: 0;

			let hasLastTermFinished = false;
			if (Object.keys(lastTerm).length > 0) {
				const startedAt = parseValidTimestamp(lastTerm.startedAt);
				const finishedAt = parseValidTimestamp(lastTerm.finishedAt);
				const transition = formatTerminationTransition(lastTerm, loc);
				const message = typeof lastTerm.message === 'string' ? lastTerm.message.trim() : '';
				const tone = terminationTone(lastTerm);

				if (startedAt) {
					entries.push({
						id: `container-last-start:${label}`,
						timestamp: startedAt.iso,
						timestampMs: startedAt.ms,
						category: 'container',
						tone: 'muted',
						title: tr(
							loc,
							`Предыдущий запуск: ${label}`,
							`Previous run started: ${label}`
						),
						source: `${c.source}.lastState.terminated.startedAt`,
						container: c.name
					});
				}
				if (finishedAt) {
					hasLastTermFinished = true;
					entries.push({
						id: `container-last-term:${label}`,
						timestamp: finishedAt.iso,
						timestampMs: finishedAt.ms,
						category: 'container',
						tone,
						title: tr(
							loc,
							`Последняя остановка: ${label}`,
							`Last termination: ${label}`
						),
						transition: transition || undefined,
						detail: message || undefined,
						source: `${c.source}.lastState.terminated.finishedAt`,
						container: c.name,
						count: restartCount > 0 ? restartCount : undefined
					});
				} else {
					undated.push({
						id: `container-last-term-undated:${label}`,
						category: 'container',
						tone,
						title: tr(
							loc,
							`Последняя остановка: ${label}`,
							`Last termination: ${label}`
						),
						detail: [transition, message].filter(Boolean).join(' — ') || undefined,
						source: `${c.source}.lastState.terminated`,
						reason: tr(
							loc,
							'Время остановки (finishedAt) не указано в статусе контейнера.',
							'Termination timestamp (finishedAt) is not reported in container status.'
						)
					});
				}
			}

			if (Object.keys(currRun).length > 0) {
				const startedAt = parseValidTimestamp(currRun.startedAt);
				if (startedAt) {
					entries.push({
						id: `container-run-start:${label}`,
						timestamp: startedAt.iso,
						timestampMs: startedAt.ms,
						category: 'container',
						tone: 'ok',
						title: tr(loc, `Контейнер запущен: ${label}`, `Container started: ${label}`),
						source: `${c.source}.state.running.startedAt`,
						container: c.name
					});
				}
			}

			if (Object.keys(currTerm).length > 0) {
				const startedAt = parseValidTimestamp(currTerm.startedAt);
				const finishedAt = parseValidTimestamp(currTerm.finishedAt);
				const transition = formatTerminationTransition(currTerm, loc);
				const message = typeof currTerm.message === 'string' ? currTerm.message.trim() : '';
				const tone = terminationTone(currTerm);

				if (startedAt) {
					entries.push({
						id: `container-curr-start:${label}`,
						timestamp: startedAt.iso,
						timestampMs: startedAt.ms,
						category: 'container',
						tone: 'muted',
						title: tr(
							loc,
							`Запуск контейнера: ${label}`,
							`Container run started: ${label}`
						),
						source: `${c.source}.state.terminated.startedAt`,
						container: c.name
					});
				}
				if (finishedAt) {
					entries.push({
						id: `container-curr-term:${label}`,
						timestamp: finishedAt.iso,
						timestampMs: finishedAt.ms,
						category: 'container',
						tone,
						title: tr(
							loc,
							`Контейнер завершился: ${label}`,
							`Container terminated: ${label}`
						),
						transition: transition || undefined,
						detail: message || undefined,
						source: `${c.source}.state.terminated.finishedAt`,
						container: c.name
					});
				} else if (!startedAt) {
					undated.push({
						id: `container-curr-term-undated:${label}`,
						category: 'container',
						tone,
						title: tr(
							loc,
							`Контейнер завершился: ${label}`,
							`Container terminated: ${label}`
						),
						detail: [transition, message].filter(Boolean).join(' — ') || undefined,
						source: `${c.source}.state.terminated`,
						reason: tr(
							loc,
							'Время завершения не указано в статусе контейнера.',
							'Termination timestamp is not reported in container status.'
						)
					});
				}
			}

			if (restartCount > 0 && !hasLastTermFinished) {
				undated.push({
					id: `container-restarts-undated:${label}`,
					category: 'container',
					tone: 'warn',
					title: tr(
						loc,
						`Перезапуски ${label}: ${restartCount}`,
						`Restarts for ${label}: ${restartCount}`
					),
					source: `${c.source}.restartCount`,
					reason: tr(
						loc,
						'Дата перезапусков не указана (даты не вычисляются по косвенным признакам).',
						'No restart timestamp is reported (dates are not inferred).'
					)
				});
			} else if (restartCount > 1 && hasLastTermFinished) {
				undated.push({
					id: `container-earlier-restarts:${label}`,
					category: 'container',
					tone: 'muted',
					title: tr(
						loc,
						`Предыдущие перезапуски ${label}: ${restartCount - 1}`,
						`Earlier restarts for ${label}: ${restartCount - 1}`
					),
					source: `${c.source}.restartCount`,
					reason: tr(
						loc,
						'Kubernetes хранит время только для последней остановки (lastState.terminated).',
						'Kubernetes reports a timestamp only for the last termination (lastState.terminated).'
					)
				});
			}
		}
	}

	// 4. StatefulSet revision metadata (no inferred timestamps)
	let statefulSetRevisions: ResourceTimelineModel['statefulSetRevisions'];
	if (kind === 'statefulsets') {
		const statusObj = fields(resource.status);
		const currentRev =
			typeof statusObj.currentRevision === 'string' ? statusObj.currentRevision.trim() : '';
		const updateRev =
			typeof statusObj.updateRevision === 'string' ? statusObj.updateRevision.trim() : '';
		if (currentRev || updateRev) {
			statefulSetRevisions = {
				current: currentRev || undefined,
				update: updateRev || undefined,
				differs: Boolean(currentRev && updateRev && currentRev !== updateRev)
			};
		}
	}

	// 5. Strict UID target map (for Events attribution and Deployment rollout history)
	interface VerifiedTarget {
		kind: string;
		apiVersion: string;
		name: string;
		namespace: string;
		uid: string;
		link?: { label: string; href: string };
	}
	const verifiedTargetsByUid = new Map<string, VerifiedTarget>();
	if (!resUid) {
		incomplete = true;
		notices.push({
			id: 'missing-uid',
			tone: 'warn',
			code: 'missing-uid',
			message: tr(
				loc,
				'У объекта отсутствует UID: сопоставление Events и ReplicaSets по имени отключено во избежание смешивания истории.',
				'Resource UID is missing: name-based matching of Events and ReplicaSets is disabled to avoid mixing object histories.'
			)
		});
	} else {
		verifiedTargetsByUid.set(resUid, {
			kind: resKind,
			apiVersion: resApiVersion,
			name: resName,
			namespace: resNs,
			uid: resUid
		});
	}

	// 6. Deployment rollout history via verified controller-owned ReplicaSets
	if (kind === 'deployments') {
		if (input.replicaSetsError) {
			incomplete = true;
			notices.push({
				id: 'replicasets-error',
				tone: input.replicaSetsError.forbidden ? 'error' : 'warn',
				code: input.replicaSetsError.forbidden ? 'replicasets-forbidden' : 'replicasets-error',
				message: input.replicaSetsError.message
			});
		} else if (!input.replicaSets) {
			incomplete = true;
			notices.push({
				id: 'replicasets-unavailable',
				tone: 'info',
				code: 'replicasets-unavailable',
				message: tr(
					loc,
					'История ReplicaSets не загружена — таймлайн не включает данные о выкатках.',
					'ReplicaSets history is not loaded — timeline does not include rollout records.'
				)
			});
		} else {
			if (input.replicaSets.truncated) {
				incomplete = true;
				notices.push({
					id: 'replicasets-truncated',
					tone: 'warn',
					code: 'replicasets-truncated',
					message:
						input.replicaSets.truncationReason ||
						tr(
							loc,
							'Список ReplicaSets загружен не полностью: история выкаток может быть неполной.',
							'ReplicaSets list is truncated: rollout history may be incomplete.'
						)
				});
			}

			if (resUid) {
				const { ownedReplicaSets } = findOwnedHierarchy(
					resource,
					input.replicaSets.items,
					null
				);
				for (const rs of ownedReplicaSets) {
					const rsName = typeof rs.metadata?.name === 'string' ? rs.metadata.name.trim() : '';
					const rsUid = typeof rs.metadata?.uid === 'string' ? rs.metadata.uid.trim() : '';
					if (!rsName || !rsUid) continue;
					const rsHref = resourceReferencePath(
						clusterId,
						{ apiVersion: 'apps/v1', kind: 'ReplicaSet', name: rsName },
						resNs
					);
					const rsLink = rsHref ? { label: rsName, href: rsHref } : undefined;
					const rev = validRevision(rs);
					const rsSpec = fields(rs.spec);
					const rsStatus = fields(rs.status);
					const desired = typeof rsSpec.replicas === 'number' ? rsSpec.replicas : null;
					const ready =
						typeof rsStatus.readyReplicas === 'number'
							? rsStatus.readyReplicas
							: typeof rsStatus.replicas === 'number'
								? 0
								: null;

					verifiedTargetsByUid.set(rsUid, {
						kind: 'ReplicaSet',
						apiVersion: 'apps/v1',
						name: rsName,
						namespace: resNs,
						uid: rsUid,
						link: rsLink
					});

					const rsCreated = parseValidTimestamp(rs.metadata?.creationTimestamp);
					const revLabel = rev ? ` (rev ${rev})` : '';
					const replicaSummary =
						desired !== null || ready !== null
							? tr(
									loc,
									`Текущие реплики: ${ready ?? '?'} / ${desired ?? '?'} ready`,
									`Current replicas: ${ready ?? '?'} / ${desired ?? '?'} ready`
								)
							: undefined;

					if (rsCreated) {
						entries.push({
							id: `rs-created:${rsUid}`,
							timestamp: rsCreated.iso,
							timestampMs: rsCreated.ms,
							category: 'rollout',
							tone: desired !== null && desired > 0 ? 'info' : 'muted',
							title: tr(
								loc,
								`ReplicaSet ${rsName}${revLabel}`,
								`ReplicaSet ${rsName}${revLabel}`
							),
							transition: rev ? `rev ${rev}` : tr(loc, 'ревизия не указана', 'revision unknown'),
							detail: replicaSummary,
							source: `ReplicaSet/${rsName} · metadata.creationTimestamp`,
							resourceLink: rsLink
						});
					} else {
						undated.push({
							id: `rs-created-undated:${rsUid}`,
							category: 'rollout',
							tone: 'muted',
							title: `ReplicaSet ${rsName}${revLabel}`,
							detail: replicaSummary,
							source: `ReplicaSet/${rsName} · metadata.creationTimestamp`,
							reason: tr(
								loc,
								'Время создания ReplicaSet не указано.',
								'ReplicaSet creationTimestamp is not reported.'
							)
						});
					}

					collectConditionEntries(
						entries,
						undated,
						'deployments',
						rs,
						`ReplicaSet/${rsName} · `,
						'rollout',
						loc,
						rsLink,
						(type, status) => {
							if (type === 'ReplicaFailure') {
								return status === 'True' ? 'error' : status === 'False' ? 'ok' : 'warn';
							}
							return status === 'Unknown' ? 'warn' : 'muted';
						}
					);
				}
			}
		}
	}

	// 7. Kubernetes Events matched strictly by UID
	if (input.eventsError) {
		incomplete = true;
		notices.push({
			id: 'events-error',
			tone: input.eventsError.forbidden ? 'error' : 'warn',
			code: input.eventsError.forbidden ? 'events-forbidden' : 'events-error',
			message: input.eventsError.message
		});
	} else if (!input.events) {
		incomplete = true;
		notices.push({
			id: 'events-unavailable',
			tone: 'info',
			code: 'events-unavailable',
			message: tr(
				loc,
				'Источник Events не загружен — история событий может быть неполной.',
				'Events source is not loaded — event history may be incomplete.'
			)
		});
	} else {
		if (input.events.truncated) {
			incomplete = true;
			notices.push({
				id: 'events-truncated',
				tone: 'warn',
				code: 'events-truncated',
				message:
					input.events.truncationReason ||
					tr(
						loc,
						'Список Events загружен не полностью: часть событий могла не попасть в таймлайн.',
						'Events list is truncated: some events may be missing from the timeline.'
					)
			});
		}

		if (resUid) {
			for (const ev of input.events.items) {
				const inv = fields(ev.involvedObject);
				if (Object.keys(inv).length === 0) continue;

				const invNs = typeof inv.namespace === 'string' ? inv.namespace : '';
				const evNs = ev.metadata?.namespace || '';
				if (resNs && ((invNs && invNs !== resNs) || (evNs && evNs !== resNs))) {
					continue;
				}

				const invUid = typeof inv.uid === 'string' ? inv.uid.trim() : '';
				const invKind = typeof inv.kind === 'string' ? inv.kind.trim() : '';
				const invName = typeof inv.name === 'string' ? inv.name.trim() : '';
				const invVersion = typeof inv.apiVersion === 'string' ? inv.apiVersion.trim() : '';

				if (!invUid) {
					if (invKind === resKind && invName === resName && (!invNs || invNs === resNs)) {
						unverifiedEventsSkipped++;
					}
					continue;
				}

				const target = verifiedTargetsByUid.get(invUid);
				if (!target) continue;
				if (invKind && invKind !== target.kind) continue;
				if (invName && invName !== target.name) continue;
				if (invVersion && invVersion !== target.apiVersion) continue;

				const rawEv = ev as Record<string, unknown>;
				const evType = typeof rawEv.type === 'string' && rawEv.type ? rawEv.type : 'Normal';
				const reason = typeof rawEv.reason === 'string' && rawEv.reason ? rawEv.reason : '—';
				const message = typeof rawEv.message === 'string' && rawEv.message ? rawEv.message : '';
				const srcObj = fields(rawEv.source);
				const component =
					(typeof srcObj.component === 'string' && srcObj.component) ||
					(typeof rawEv.reportingComponent === 'string' && rawEv.reportingComponent) ||
					'';
				const count = extractEventCount(ev);
				const evName = ev.metadata?.name || ev.metadata?.uid || 'event';
				const ts = pickEventTimestamp(ev);
				const firstTs = parseValidTimestamp(rawEv.firstTimestamp);
				const ownerPrefix =
					target.uid !== resUid ? `${target.kind}/${target.name} · ` : '';
				const sourceParts = [`Event/${evName}`];
				if (component) sourceParts.push(component);
				if (ts) sourceParts.push(ts.field);
				const source = `${ownerPrefix}${sourceParts.join(' · ')}`;

				const tone: TimelineTone = evType === 'Warning' ? 'warn' : 'muted';
				const transition =
					firstTs && ts && firstTs.ms !== ts.ms
						? `${evType} · ${tr(loc, 'первое', 'first')}: ${firstTs.iso}`
						: evType;

				if (!ts) {
					undated.push({
						id: `event-undated:${ev.metadata?.uid || evName}`,
						category: 'event',
						tone,
						title: `${evType}: ${reason}`,
						detail: message || undefined,
						source,
						reason: tr(
							loc,
							'В событии не указано корректное время.',
							'Event does not report a valid timestamp.'
						)
					});
					continue;
				}

				entries.push({
					id: `event:${ev.metadata?.uid || evName}`,
					timestamp: ts.iso,
					timestampMs: ts.ms,
					category: 'event',
					tone,
					title: `${reason}`,
					transition,
					detail: message || undefined,
					source,
					count: count > 1 ? count : undefined,
					resourceLink: target.link,
					eventType: evType
				});
			}

			if (unverifiedEventsSkipped > 0) {
				incomplete = true;
				notices.push({
					id: 'events-uidless-skipped',
					tone: 'info',
					code: 'events-uidless-skipped',
					message: tr(
						loc,
						`Пропущено ${unverifiedEventsSkipped} событий без involvedObject.uid — их принадлежность текущему объекту не подтверждена.`,
						`Skipped ${unverifiedEventsSkipped} event(s) without involvedObject.uid — ownership cannot be verified.`
					)
				});
			}
		}
	}

	if (undated.length > 0) {
		incomplete = true;
		notices.push({
			id: 'undated-items',
			tone: 'info',
			code: 'undated-items',
			message: tr(
				loc,
				`Записей без точного времени: ${undated.length}. Даты не вычисляются по косвенным признакам.`,
				`${undated.length} item(s) have no reported timestamp. Dates are not inferred.`
			)
		});
	}

	const dir = sortOrder === 'asc' ? 1 : -1;
	entries.sort((a, b) => {
		if (a.timestampMs !== b.timestampMs) return (a.timestampMs - b.timestampMs) * dir;
		const catDiff = CATEGORY_ORDER[a.category] - CATEGORY_ORDER[b.category];
		if (catDiff !== 0) return catDiff * dir;
		return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
	});

	const countCategory = (cat: TimelineCategory) =>
		entries.filter((e) => e.category === cat).length +
		undated.filter((u) => u.category === cat).length;

	const stats = {
		total: entries.length + undated.length,
		creation: countCategory('creation'),
		conditions: countCategory('condition'),
		containers: countCategory('container'),
		rollout: countCategory('rollout'),
		events: countCategory('event'),
		undated: undated.length,
		unverifiedEventsSkipped
	};

	return {
		entries,
		undated,
		notices,
		incomplete,
		statefulSetRevisions,
		stats
	};
}
