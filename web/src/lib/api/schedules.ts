import { get } from 'svelte/store';
import { ApiClientError, request } from './client';
import { localeStore, tr, type AppLocale } from '../i18n';

export type ScheduleSource = 'ok' | 'forbidden' | 'unavailable' | 'limit';
export type ScheduleJobStatus = 'Running' | 'Complete' | 'Failed' | 'Suspended' | 'Unknown';

export interface ScheduleSources {
	cronjobs: ScheduleSource;
	jobs: ScheduleSource;
	pods: ScheduleSource;
}

export interface ScheduleJob {
	name: string;
	status: ScheduleJobStatus;
	startedAt: number;
	finishedAt: number;
	pods: string[];
}

export interface ScheduleCronJob {
	name: string;
	schedule: string;
	timeZone: string;
	suspended: boolean;
	lastScheduleAt: number;
	lastSuccessfulAt: number;
	concurrencyPolicy: string;
	jobs: ScheduleJob[];
}

export interface SchedulesSnapshot {
	namespace: string;
	asOf: number;
	sources: ScheduleSources;
	cronJobs: ScheduleCronJob[];
}

export const SCHEDULE_SOURCE_KEYS: readonly (keyof ScheduleSources)[] = [
	'cronjobs',
	'jobs',
	'pods'
];

const SOURCE_STATUSES: readonly ScheduleSource[] = ['ok', 'forbidden', 'unavailable', 'limit'];
const JOB_STATUSES: readonly ScheduleJobStatus[] = [
	'Running',
	'Complete',
	'Failed',
	'Suspended',
	'Unknown'
];
const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export function isValidScheduleNamespace(raw: string | null | undefined): boolean {
	const value = (raw ?? '').trim();
	return value.length >= 1 && value.length <= 63 && DNS_LABEL_RE.test(value);
}

function invalidSchedules(message = 'Invalid schedules snapshot response'): ApiClientError {
	return new ApiClientError(502, 'INVALID_SCHEDULES', message);
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
	return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function asString(value: unknown, field: string): string {
	if (typeof value !== 'string') throw invalidSchedules(`${field} must be a string`);
	return value;
}

function asStringArray(value: unknown, field: string): string[] {
	if (!Array.isArray(value)) throw invalidSchedules(`${field} must be an array`);
	const out: string[] = [];
	for (const item of value) {
		if (typeof item !== 'string') throw invalidSchedules(`${field} entries must be strings`);
		out.push(item);
	}
	return out;
}

function asNonNegSafeInt(value: unknown, field: string): number {
	if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) {
		throw invalidSchedules(`${field} must be a non-negative safe integer`);
	}
	return value;
}

function asSource(value: unknown, field: string): ScheduleSource {
	if (typeof value !== 'string' || !SOURCE_STATUSES.includes(value as ScheduleSource)) {
		throw invalidSchedules(`Invalid source status for ${field}`);
	}
	return value as ScheduleSource;
}

export function validateSchedulesSnapshot(
	raw: unknown,
	expectedNamespace: string
): SchedulesSnapshot {
	if (!isPlainObject(raw)) throw invalidSchedules('snapshot must be an object');
	if (asString(raw.namespace, 'namespace') !== expectedNamespace) {
		throw invalidSchedules('snapshot namespace mismatch');
	}
	const asOf = asNonNegSafeInt(raw.asOf, 'asOf');
	if (!isPlainObject(raw.sources)) throw invalidSchedules('sources must be an object');

	const sources: ScheduleSources = {
		cronjobs: asSource(raw.sources.cronjobs, 'cronjobs'),
		jobs: asSource(raw.sources.jobs, 'jobs'),
		pods: asSource(raw.sources.pods, 'pods')
	};

	if (!Array.isArray(raw.cronJobs)) throw invalidSchedules('cronJobs must be an array');
	const seenCron = new Set<string>();
	const cronJobs: ScheduleCronJob[] = raw.cronJobs.map((entry) => {
		if (!isPlainObject(entry)) throw invalidSchedules('cronJob must be an object');
		const name = asString(entry.name, 'cronJob.name');
		if (!name.trim()) throw invalidSchedules('cronJob.name must be non-empty');
		if (seenCron.has(name)) throw invalidSchedules('duplicate cronJob');
		seenCron.add(name);
		if (typeof entry.suspended !== 'boolean') {
			throw invalidSchedules('cronJob.suspended must be a boolean');
		}
		if (!Array.isArray(entry.jobs)) throw invalidSchedules('cronJob.jobs must be an array');
		const jobs: ScheduleJob[] = entry.jobs.map((rawJob) => {
			if (!isPlainObject(rawJob)) throw invalidSchedules('job must be an object');
			const jName = asString(rawJob.name, 'job.name');
			if (!jName.trim()) throw invalidSchedules('job.name must be non-empty');
			const status = asString(rawJob.status, 'job.status');
			if (!JOB_STATUSES.includes(status as ScheduleJobStatus)) {
				throw invalidSchedules('invalid job status');
			}
			return {
				name: jName,
				status: status as ScheduleJobStatus,
				startedAt: asNonNegSafeInt(rawJob.startedAt, 'job.startedAt'),
				finishedAt: asNonNegSafeInt(rawJob.finishedAt, 'job.finishedAt'),
				pods: asStringArray(rawJob.pods, 'job.pods')
			};
		});

		return {
			name,
			schedule: asString(entry.schedule, 'cronJob.schedule'),
			timeZone: asString(entry.timeZone, 'cronJob.timeZone'),
			suspended: entry.suspended,
			lastScheduleAt: asNonNegSafeInt(entry.lastScheduleAt, 'cronJob.lastScheduleAt'),
			lastSuccessfulAt: asNonNegSafeInt(entry.lastSuccessfulAt, 'cronJob.lastSuccessfulAt'),
			concurrencyPolicy: asString(entry.concurrencyPolicy, 'cronJob.concurrencyPolicy'),
			jobs
		};
	});

	return { namespace: expectedNamespace, asOf, sources, cronJobs };
}

export async function getSchedules(
	clusterId: string,
	namespace: string,
	signal: AbortSignal
): Promise<SchedulesSnapshot> {
	if (typeof clusterId !== 'string' || !clusterId.trim()) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Cluster ID is required');
	}
	const ns = namespace.trim();
	if (!isValidScheduleNamespace(ns)) {
		throw new ApiClientError(400, 'INVALID_REQUEST', 'Specify a single valid namespace');
	}
	const raw = await request<unknown>(
		`/api/v1/clusters/${encodeURIComponent(clusterId)}/schedules?${new URLSearchParams({ namespace: ns })}`,
		{ signal }
	);
	return validateSchedulesSnapshot(raw, ns);
}

export function schedulesErrorMessage(error: unknown, loc: AppLocale = get(localeStore)): string {
	if (error instanceof ApiClientError) {
		if (error.code === 'UNAUTHORIZED' || error.status === 401) {
			return tr(loc, 'Нет авторизации в кластере.', 'Cluster authentication failed.');
		}
		if (error.code === 'FORBIDDEN' || error.status === 403) {
			return tr(
				loc,
				'Недостаточно прав Kubernetes для чтения расписаний.',
				'Insufficient Kubernetes permissions to read schedules.'
			);
		}
		if (error.code === 'INVALID_REQUEST' || error.status === 400) {
			return tr(
				loc,
				'Укажите один корректный namespace (DNS-1123).',
				'Specify a single valid namespace (DNS-1123).'
			);
		}
		if (error.code === 'NOT_FOUND' || error.status === 404) {
			return tr(loc, 'Подключение к кластеру не найдено.', 'Cluster connection not found.');
		}
		if (error.status === 429 || error.code === 'LIMIT_EXCEEDED') {
			return tr(
				loc,
				'Превышен лимит запросов или размера снимка расписаний.',
				'Schedules request or snapshot limit exceeded.'
			);
		}
		if (error.code === 'INVALID_SCHEDULES') {
			return tr(
				loc,
				'Сервер вернул некорректный снимок расписаний.',
				'Server returned an invalid schedules snapshot.'
			);
		}
		if (error.status === 502 || error.status === 503 || error.status === 504 || error.status === 0) {
			return tr(loc, 'Данные о расписаниях сейчас недоступны.', 'Schedule data is currently unavailable.');
		}
	}
	return tr(loc, 'Не удалось загрузить расписания CronJob.', 'Failed to load CronJob schedules.');
}
