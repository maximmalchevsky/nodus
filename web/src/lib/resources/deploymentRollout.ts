import { get } from 'svelte/store';
import type { RawResource } from '../api/types';
import {
	extractWorkloadIdentity,
	isValidRevision,
	type WorkloadReplicaSetRef
} from '../api/workloadActions';
import { localeStore, pluralizeLocale, tr, type AppLocale } from '../i18n';
import {
	buildRelatedPodView,
	fetchBoundedNamespaceResources,
	findOwnedHierarchy,
	formatRelationError,
	type BoundedResourceResult,
	type RelatedPodView,
	type RelationError
} from './deploymentRelations';
import { fields } from './podDiagnostics';
import { resourceReferencePath } from './resourceLinks';

export interface RolloutContainerImage {
	name: string;
	image: string;
	init: boolean;
	differsFromDeployment: boolean;
}

export type ReplicaSetRole = 'current' | 'old-active' | 'active-unknown' | 'inactive';

export interface RolloutReplicaSetView {
	name: string;
	hasName: boolean;
	uid: string;
	rawUid: string;
	hasUid: boolean;
	resourceVersion: string;
	deletionTimestamp?: string;
	revision: string;
	rawRevision: string;
	revisionValid: boolean;
	role: ReplicaSetRole;
	roleLabel: string;
	templateMatch: 'match' | 'mismatch' | 'unknown';
	revisionMatch: 'match' | 'mismatch' | 'unknown';
	desired: number | null;
	ready: number | null;
	available: number | null;
	statusReplicas: number | null;
	readyClass: string;
	hasProblem: boolean;
	rsPath: string | null;
	images: RolloutContainerImage[];
	templateAvailable: boolean;
	pods: RelatedPodView[];
}

export interface RolloutConditionView {
	resourceKind: 'Deployment' | 'ReplicaSet';
	resourceName: string;
	resourceUid: string;
	resourcePath: string | null;
	source: string;
	type: string;
	status: string;
	reason: string;
	message: string;
	timestamp?: string;
	tone: 'ok' | 'warn' | 'error' | 'muted';
}

export interface RolloutEventView {
	id: string;
	type: string;
	isWarning: boolean;
	reason: string;
	message: string;
	timestamp?: string;
	repeatCount: number | null;
	reportingSource: string;
	targetKind: 'Deployment' | 'ReplicaSet' | 'Pod';
	targetName: string;
	targetUid: string;
	eventInvolvedUid?: string;
	targetPath: string | null;
}

export interface DeploymentRolloutView {
	namespace: string;
	deploymentName: string;
	deploymentUid: string;
	deploymentRevision: string;
	generation: number | null;
	observedGeneration: number | null;
	generationStatus: 'current' | 'stale' | 'unconfirmed' | 'unknown';
	generationNote?: string;
	desiredReplicas: number | null;
	updatedReplicas: number | null;
	readyReplicas: number | null;
	availableReplicas: number | null;
	unavailableReplicas: number | null;
	deploymentImages: RolloutContainerImage[];
	deploymentTemplateAvailable: boolean;
	currentReplicaSetStatus: 'identified' | 'unknown';
	currentReplicaSetUid: string | null;
	currentReplicaSetReason: string;
	replicaSets: RolloutReplicaSetView[];
	activeReplicaSetsCount: number;
	oldActiveReplicaSetsCount: number;
	inactiveReplicaSetsCount: number;
	conditions: RolloutConditionView[];
	events: RolloutEventView[];
}

export interface DeploymentRolloutLoadResult {
	fetchedAt: string;
	view: DeploymentRolloutView;
	replicaSetsTruncated: boolean;
	replicaSetsTruncationReason?: string;
	replicaSetsError?: RelationError;
	podsAvailable: boolean;
	podsTruncated: boolean;
	podsTruncationReason?: string;
	podsError?: RelationError;
	eventsAvailable: boolean;
	eventsTruncated: boolean;
	eventsTruncationReason?: string;
	eventsError?: RelationError;
}

function parseRevision(res: RawResource): { raw: string; exact: string; valid: boolean } {
	const raw = res.metadata?.annotations?.['deployment.kubernetes.io/revision'];
	if (typeof raw !== 'string') return { raw: '', exact: '', valid: false };
	const trimmed = raw.trim();
	if (!trimmed) return { raw: '', exact: raw, valid: false };
	return { raw: trimmed, exact: raw, valid: /^\d+$/.test(trimmed) };
}

function canonicalizeValue(val: unknown): unknown {
	if (val === null || typeof val !== 'object') {
		return val;
	}
	if (Array.isArray(val)) {
		return val.map(canonicalizeValue);
	}
	const obj = val as Record<string, unknown>;
	const out: Record<string, unknown> = {};
	for (const key of Object.keys(obj).sort()) {
		const v = obj[key];
		if (v === undefined) continue;
		out[key] = canonicalizeValue(v);
	}
	return out;
}

interface ExtractedTemplate {
	verifiable: boolean;
	canonical: string;
	images: { name: string; image: string; init: boolean }[];
}

function extractPodTemplate(rawTemplate: unknown): ExtractedTemplate {
	const tpl = fields(rawTemplate);
	const spec = fields(tpl.spec);
	if (Object.keys(tpl).length === 0 || Object.keys(spec).length === 0) {
		return { verifiable: false, canonical: '', images: [] };
	}

	const images: { name: string; image: string; init: boolean }[] = [];
	if (Array.isArray(spec.containers)) {
		for (const c of spec.containers) {
			const cf = fields(c);
			const name = typeof cf.name === 'string' ? cf.name : '';
			const image = typeof cf.image === 'string' ? cf.image : '';
			if (name || image) {
				images.push({ name: name || '—', image: image || '—', init: false });
			}
		}
	}
	if (Array.isArray(spec.initContainers)) {
		for (const c of spec.initContainers) {
			const cf = fields(c);
			const name = typeof cf.name === 'string' ? cf.name : '';
			const image = typeof cf.image === 'string' ? cf.image : '';
			if (name || image) {
				images.push({ name: name || '—', image: image || '—', init: true });
			}
		}
	}

	// Normalize metadata without pod-template-hash and creationTimestamp: null,
	// which the Deployment controller injects on ReplicaSet templates.
	const rawMeta = fields(tpl.metadata);
	const cleanMeta: Record<string, unknown> = {};
	if (rawMeta.labels && typeof rawMeta.labels === 'object' && !Array.isArray(rawMeta.labels)) {
		const labelsCopy: Record<string, unknown> = {};
		for (const [k, v] of Object.entries(rawMeta.labels as Record<string, unknown>)) {
			if (k === 'pod-template-hash' || v === undefined) continue;
			labelsCopy[k] = v;
		}
		if (Object.keys(labelsCopy).length > 0) {
			cleanMeta.labels = labelsCopy;
		}
	}
	if (
		rawMeta.annotations &&
		typeof rawMeta.annotations === 'object' &&
		!Array.isArray(rawMeta.annotations)
	) {
		const annCopy: Record<string, unknown> = {};
		for (const [k, v] of Object.entries(rawMeta.annotations as Record<string, unknown>)) {
			if (v === undefined) continue;
			annCopy[k] = v;
		}
		if (Object.keys(annCopy).length > 0) {
			cleanMeta.annotations = annCopy;
		}
	}

	const normalizedObj: Record<string, unknown> = {
		spec: canonicalizeValue(spec)
	};
	if (Object.keys(cleanMeta).length > 0) {
		normalizedObj.metadata = canonicalizeValue(cleanMeta);
	}

	return {
		verifiable: true,
		canonical: JSON.stringify(canonicalizeValue(normalizedObj)),
		images
	};
}

function conditionTone(type: string, status: string): RolloutConditionView['tone'] {
	if (type === 'ReplicaFailure') {
		return status === 'True' ? 'error' : status === 'False' ? 'ok' : 'warn';
	}
	if (type === 'Available') {
		return status === 'True' ? 'ok' : status === 'False' ? 'error' : 'warn';
	}
	if (type === 'Progressing') {
		return status === 'True' ? 'ok' : status === 'False' ? 'error' : 'warn';
	}
	return status === 'Unknown' ? 'warn' : 'muted';
}

function collectConditions(
	kind: 'Deployment' | 'ReplicaSet',
	res: RawResource,
	path: string | null,
	loc: AppLocale = get(localeStore)
): RolloutConditionView[] {
	const status = fields(res.status);
	const rawConds = Array.isArray(status.conditions) ? status.conditions : [];
	const name = res.metadata?.name || '—';
	const uid = res.metadata?.uid || '';
	const uidLabel = uid || tr(loc, 'неизвестен', 'unknown');

	return rawConds.map((c) => {
		const cf = fields(c);
		const type = typeof cf.type === 'string' && cf.type ? cf.type : 'Unknown';
		const condStatus = typeof cf.status === 'string' && cf.status ? cf.status : 'Unknown';
		const reason = typeof cf.reason === 'string' ? cf.reason : '';
		const message = typeof cf.message === 'string' ? cf.message : '';
		const timestamp =
			typeof cf.lastUpdateTime === 'string' && cf.lastUpdateTime
				? cf.lastUpdateTime
				: typeof cf.lastTransitionTime === 'string' && cf.lastTransitionTime
					? cf.lastTransitionTime
					: undefined;

		return {
			resourceKind: kind,
			resourceName: name,
			resourceUid: uid,
			resourcePath: path,
			source: `${kind}/${name} (UID: ${uidLabel}) · status.conditions[type=${type}]`,
			type,
			status: condStatus,
			reason,
			message,
			timestamp,
			tone: conditionTone(type, condStatus)
		};
	});
}

function eventTimestamp(ev: RawResource): string | undefined {
	const raw = ev as Record<string, unknown>;
	if (typeof raw.lastTimestamp === 'string' && raw.lastTimestamp) return raw.lastTimestamp;
	if (typeof raw.eventTime === 'string' && raw.eventTime) return raw.eventTime;
	if (typeof ev.metadata?.creationTimestamp === 'string' && ev.metadata.creationTimestamp) {
		return ev.metadata.creationTimestamp;
	}
	return undefined;
}

interface HierarchyTarget {
	kind: 'Deployment' | 'ReplicaSet' | 'Pod';
	apiVersion: string;
	name: string;
	uid: string;
	namespace: string;
	path: string | null;
}

function matchEventToHierarchy(
	ev: RawResource,
	namespace: string,
	targetsByUid: Map<string, HierarchyTarget>
): HierarchyTarget | null {
	const inv = fields(ev.involvedObject);
	if (Object.keys(inv).length === 0) return null;

	const invNs = typeof inv.namespace === 'string' ? inv.namespace : '';
	if (invNs && invNs !== namespace) return null;
	const evNs = ev.metadata?.namespace || '';
	if (evNs && evNs !== namespace) return null;

	// Strict UID attribution: UID-less events are excluded so recreated objects
	// with a reused name never inherit unrelated events.
	const invUid = typeof inv.uid === 'string' ? inv.uid.trim() : '';
	if (!invUid) return null;

	const byUid = targetsByUid.get(invUid);
	if (!byUid) return null;
	if (typeof inv.kind === 'string' && inv.kind && inv.kind !== byUid.kind) return null;
	const invVersion = typeof inv.apiVersion === 'string' ? inv.apiVersion : '';
	if (invVersion && invVersion !== byUid.apiVersion) return null;
	const invName = typeof inv.name === 'string' ? inv.name : '';
	if (invName && invName !== byUid.name) return null;
	return byUid;
}

export function buildDeploymentRolloutView(
	clusterId: string,
	deployment: RawResource,
	allReplicaSets: RawResource[],
	allPods: RawResource[] | null,
	allEvents: RawResource[] | null,
	options?: {
		replicaSetsTruncated?: boolean;
		locale?: AppLocale;
	}
): DeploymentRolloutView {
	const loc = options?.locale ?? get(localeStore);
	const namespace = deployment.metadata?.namespace || '';
	const deploymentName = deployment.metadata?.name || '—';
	const deploymentUid = deployment.metadata?.uid || '';
	const deploySpec = fields(deployment.spec);
	const deployStatus = fields(deployment.status);

	const generation = typeof deployment.metadata?.generation === 'number' ? deployment.metadata.generation : null;
	const observedGeneration =
		typeof deployStatus.observedGeneration === 'number' ? deployStatus.observedGeneration : null;

	let generationStatus: DeploymentRolloutView['generationStatus'] = 'unknown';
	let generationNote: string | undefined;
	if (generation !== null && observedGeneration !== null) {
		if (observedGeneration < generation) {
			generationStatus = 'stale';
			generationNote = tr(
				loc,
				`Наблюдаемое поколение (observedGeneration: ${observedGeneration}) отстаёт от generation (${generation}). Статус и условия могут отражать предыдущую ревизию.`,
				`Observed generation (observedGeneration: ${observedGeneration}) lags behind generation (${generation}). Status and conditions may reflect the previous revision.`
			);
		} else if (observedGeneration === generation) {
			generationStatus = 'current';
		} else {
			generationStatus = 'unknown';
			generationNote = tr(
				loc,
				`observedGeneration (${observedGeneration}) больше metadata.generation (${generation}).`,
				`observedGeneration (${observedGeneration}) is greater than metadata.generation (${generation}).`
			);
		}
	} else if (generation !== null && observedGeneration === null) {
		generationStatus = 'unconfirmed';
		generationNote = tr(
			loc,
			`Указано generation (${generation}), но status.observedGeneration не сообщено.`,
			`generation (${generation}) is set, but status.observedGeneration is not reported.`
		);
	} else {
		generationStatus = 'unknown';
		generationNote = tr(
			loc,
			'Поля generation и/или observedGeneration не сообщены в данных Deployment.',
			'generation and/or observedGeneration fields are missing in Deployment status.'
		);
	}

	const hasStatusObj = Object.keys(deployStatus).length > 0 && typeof deployStatus.replicas === 'number';
	const desiredReplicas = typeof deploySpec.replicas === 'number' ? deploySpec.replicas : null;
	const updatedReplicas =
		typeof deployStatus.updatedReplicas === 'number'
			? deployStatus.updatedReplicas
			: hasStatusObj
				? 0
				: null;
	const readyReplicas =
		typeof deployStatus.readyReplicas === 'number'
			? deployStatus.readyReplicas
			: hasStatusObj
				? 0
				: null;
	const availableReplicas =
		typeof deployStatus.availableReplicas === 'number'
			? deployStatus.availableReplicas
			: hasStatusObj
				? 0
				: null;
	const unavailableReplicas =
		typeof deployStatus.unavailableReplicas === 'number'
			? deployStatus.unavailableReplicas
			: hasStatusObj
				? 0
				: null;

	const deployRev = parseRevision(deployment);
	const deployTemplate = extractPodTemplate(deploySpec.template);
	const deploymentImages: RolloutContainerImage[] = deployTemplate.images.map((img) => ({
		...img,
		differsFromDeployment: false
	}));

	const deployImageMap = new Map(
		deployTemplate.images.map((img) => [`${img.init ? 'init' : 'app'}:${img.name}`, img.image])
	);

	const { ownedReplicaSets, podsByRsUid } = findOwnedHierarchy(
		deployment,
		allReplicaSets,
		allPods
	);

	interface CandidateRS {
		rs: RawResource;
		name: string;
		hasName: boolean;
		uid: string;
		rawUid: string;
		hasUid: boolean;
		resourceVersion: string;
		deletionTimestamp?: string;
		rev: { raw: string; exact: string; valid: boolean };
		tpl: ExtractedTemplate;
		templateMatch: 'match' | 'mismatch' | 'unknown';
		revisionMatch: 'match' | 'mismatch' | 'unknown';
		desired: number | null;
		ready: number | null;
		available: number | null;
		statusReplicas: number | null;
		pods: RelatedPodView[];
		rawPods: RawResource[];
		rsPath: string | null;
	}

	const evaluated: CandidateRS[] = ownedReplicaSets.map((rs) => {
		const rsSpec = fields(rs.spec);
		const rsStatus = fields(rs.status);
		const rawName = typeof rs.metadata?.name === 'string' ? rs.metadata.name.trim() : '';
		const hasName = rawName.length > 0;
		const name = rawName || '—';
		const rawUid = typeof rs.metadata?.uid === 'string' ? rs.metadata.uid.trim() : '';
		const hasUid = rawUid.length > 0;
		const resourceVersion =
			typeof rs.metadata?.resourceVersion === 'string' ? rs.metadata.resourceVersion.trim() : '';
		const deletionTimestamp =
			typeof rs.metadata?.deletionTimestamp === 'string' && rs.metadata.deletionTimestamp
				? rs.metadata.deletionTimestamp
				: undefined;
		const rev = parseRevision(rs);
		const tpl = extractPodTemplate(rsSpec.template);

		let templateMatch: 'match' | 'mismatch' | 'unknown' = 'unknown';
		if (deployTemplate.verifiable && tpl.verifiable) {
			templateMatch = deployTemplate.canonical === tpl.canonical ? 'match' : 'mismatch';
		}

		let revisionMatch: 'match' | 'mismatch' | 'unknown' = 'unknown';
		if (deployRev.valid && rev.valid) {
			revisionMatch = deployRev.raw === rev.raw ? 'match' : 'mismatch';
		}

		const desired = typeof rsSpec.replicas === 'number' ? rsSpec.replicas : null;
		const statusReplicas = typeof rsStatus.replicas === 'number' ? rsStatus.replicas : null;
		const ready =
			typeof rsStatus.readyReplicas === 'number'
				? rsStatus.readyReplicas
				: statusReplicas !== null
					? 0
					: null;
		const available =
			typeof rsStatus.availableReplicas === 'number'
				? rsStatus.availableReplicas
				: statusReplicas !== null
					? 0
					: null;

		const rawPods = rawUid ? (podsByRsUid.get(rawUid) ?? []) : [];
		const pods = rawPods.map((pod) => buildRelatedPodView(clusterId, pod, loc));
		pods.sort((a, b) => a.severityRank - b.severityRank || a.name.localeCompare(b.name));

		return {
			rs,
			name,
			hasName,
			uid: rawUid || `${namespace}/${name}`,
			rawUid,
			hasUid,
			resourceVersion,
			deletionTimestamp,
			rev,
			tpl,
			templateMatch,
			revisionMatch,
			desired,
			ready,
			available,
			statusReplicas,
			pods,
			rawPods,
			rsPath: hasName
				? resourceReferencePath(
						clusterId,
						{ apiVersion: 'apps/v1', kind: 'ReplicaSet', name },
						namespace
					)
				: null
		};
	});

	// Conservative Kubernetes current RS determination:
	// Never guess by age or name. Require consistent revision annotation + verified template match,
	// non-stale observedGeneration (when generation is reported), complete RS list, and zero ambiguity/conflicts.
	const strictMatches = evaluated.filter(
		(c) => c.revisionMatch === 'match' && c.templateMatch === 'match'
	);
	const sameRevisionMatches = evaluated.filter((c) => c.revisionMatch === 'match');
	const sameTemplateMatches = evaluated.filter((c) => c.templateMatch === 'match');

	let currentReplicaSetStatus: 'identified' | 'unknown' = 'unknown';
	let currentReplicaSetUid: string | null = null;
	let currentReplicaSetReason = '';

	if (options?.replicaSetsTruncated) {
		currentReplicaSetReason = tr(
			loc,
			'Список ReplicaSets загружен частично — однозначность текущей ReplicaSet не подтверждена.',
			'ReplicaSets list is truncated — uniqueness of the current ReplicaSet cannot be confirmed.'
		);
	} else if (generationStatus === 'stale') {
		currentReplicaSetReason = tr(
			loc,
			'Не определена: observedGeneration отстаёт от generation, контроллер ещё не подтвердил обновление ReplicaSet.',
			'Unknown: observedGeneration lags behind generation, controller has not yet confirmed the ReplicaSet update.'
		);
	} else if (generationStatus === 'unconfirmed') {
		currentReplicaSetReason = tr(
			loc,
			'Не определена: отсутствует observedGeneration для проверки актуальности ReplicaSet.',
			'Unknown: observedGeneration is missing to verify ReplicaSet currency.'
		);
	} else if (evaluated.length === 0) {
		currentReplicaSetReason = tr(
			loc,
			'Связанные ReplicaSets не найдены.',
			'No owned ReplicaSets found.'
		);
	} else if (!deployRev.valid || !deployTemplate.verifiable) {
		currentReplicaSetReason = !deployRev.valid
			? tr(
				loc,
				'Не определена: у Deployment отсутствует валидная аннотация deployment.kubernetes.io/revision.',
				'Unknown: Deployment is missing a valid deployment.kubernetes.io/revision annotation.'
			)
			: tr(
				loc,
				'Не определена: у Deployment отсутствует проверяемый spec.template.',
				'Unknown: Deployment is missing a verifiable spec.template.'
			);
	} else if (strictMatches.length > 1) {
		currentReplicaSetReason = tr(
			loc,
			'Конфликт/неоднозначность: несколько ReplicaSets совпадают по ревизии и шаблону Deployment.',
			'Conflict/ambiguity: multiple ReplicaSets match both Deployment revision and template.'
		);
	} else if (sameRevisionMatches.some((c) => c.templateMatch === 'mismatch')) {
		currentReplicaSetReason = tr(
			loc,
			'Конфликт: ReplicaSet с текущей аннотацией ревизии имеет отличающийся spec.template.',
			'Conflict: ReplicaSet with the current revision annotation has a different spec.template.'
		);
	} else if (sameRevisionMatches.length > 1) {
		currentReplicaSetReason = tr(
			loc,
			'Конфликт: несколько ReplicaSets имеют одинаковую аннотацию ревизии Deployment.',
			'Conflict: multiple ReplicaSets share the same Deployment revision annotation.'
		);
	} else if (strictMatches.length === 1 && sameTemplateMatches.length > 1) {
		currentReplicaSetReason = tr(
			loc,
			'Неоднозначность: несколько ReplicaSets имеют идентичный проверяемый шаблон.',
			'Ambiguity: multiple ReplicaSets have an identical verifiable spec.template.'
		);
	} else if (strictMatches.length === 1) {
		currentReplicaSetStatus = 'identified';
		currentReplicaSetUid = strictMatches[0].uid;
		currentReplicaSetReason = tr(
			loc,
			`Подтверждена по ревизии ${deployRev.raw} и точному совпадению spec.template.`,
			`Confirmed by revision ${deployRev.raw} and exact spec.template match.`
		);
	} else if (sameRevisionMatches.some((c) => c.templateMatch === 'unknown')) {
		currentReplicaSetReason = tr(
			loc,
			'Не определена: у ReplicaSet с совпадающей ревизией отсутствует проверяемый spec.template.',
			'Unknown: ReplicaSet matching the revision is missing a verifiable spec.template.'
		);
	} else {
		currentReplicaSetReason = tr(
			loc,
			'Не определена: нет ReplicaSet, совпадающей одновременно по ревизии Deployment и spec.template.',
			'Unknown: no ReplicaSet matches both Deployment revision and spec.template.'
		);
	}

	const replicaSets: RolloutReplicaSetView[] = evaluated.map((c) => {
		const isActive =
			(c.desired ?? 0) > 0 ||
			(c.statusReplicas ?? 0) > 0 ||
			(c.ready ?? 0) > 0 ||
			c.pods.length > 0;

		let role: ReplicaSetRole;
		let roleLabel: string;
		if (currentReplicaSetStatus === 'identified' && c.uid === currentReplicaSetUid) {
			role = 'current';
			roleLabel = tr(loc, 'Текущая', 'Current');
		} else if (isActive) {
			if (currentReplicaSetStatus === 'identified') {
				role = 'old-active';
				roleLabel = tr(loc, 'Старая активная', 'Old active');
			} else {
				role = 'active-unknown';
				roleLabel = tr(loc, 'Активная (текущая не подтверждена)', 'Active (current unconfirmed)');
			}
		} else {
			role = 'inactive';
			roleLabel = tr(loc, 'Неактивная (0 реплик)', 'Inactive (0 replicas)');
		}

		let readyClass = 'status-muted';
		if (c.desired !== null && c.ready !== null) {
			if (c.desired === 0 && c.ready === 0) {
				readyClass = 'status-muted';
			} else if (c.ready >= c.desired) {
				readyClass = 'status-running';
			} else {
				readyClass = 'status-warn';
			}
		} else if (c.desired !== null && c.desired > 0) {
			readyClass = 'status-warn';
		}

		const notReadyDesired = c.desired !== null && c.desired > 0 && (c.ready === null || c.ready < c.desired);
		const hasProblem = notReadyDesired || c.pods.some((p) => p.severityRank <= 2);

		const images: RolloutContainerImage[] = c.tpl.images.map((img) => {
			const expected = deployImageMap.get(`${img.init ? 'init' : 'app'}:${img.name}`);
			const differsFromDeployment =
				deployTemplate.verifiable && (expected === undefined || expected !== img.image);
			return {
				...img,
				differsFromDeployment
			};
		});

		return {
			name: c.name,
			hasName: c.hasName,
			uid: c.uid,
			rawUid: c.rawUid,
			hasUid: c.hasUid,
			resourceVersion: c.resourceVersion,
			deletionTimestamp: c.deletionTimestamp,
			revision: c.rev.raw,
			rawRevision: c.rev.exact,
			revisionValid: c.rev.valid,
			role,
			roleLabel,
			templateMatch: c.templateMatch,
			revisionMatch: c.revisionMatch,
			desired: c.desired,
			ready: c.ready,
			available: c.available,
			statusReplicas: c.statusReplicas,
			readyClass,
			hasProblem,
			rsPath: c.rsPath,
			images,
			templateAvailable: c.tpl.verifiable,
			pods: c.pods
		};
	});

	const roleOrder: Record<ReplicaSetRole, number> = {
		current: 0,
		'active-unknown': 1,
		'old-active': 2,
		inactive: 3
	};
	replicaSets.sort((a, b) => {
		if (roleOrder[a.role] !== roleOrder[b.role]) return roleOrder[a.role] - roleOrder[b.role];
		if (a.hasProblem !== b.hasProblem) return a.hasProblem ? -1 : 1;
		const revA = a.revisionValid ? Number.parseInt(a.revision, 10) : -1;
		const revB = b.revisionValid ? Number.parseInt(b.revision, 10) : -1;
		if (revA !== revB) return revB - revA;
		return a.name.localeCompare(b.name);
	});

	const activeReplicaSetsCount = replicaSets.filter((r) => r.role !== 'inactive').length;
	const oldActiveReplicaSetsCount = replicaSets.filter((r) => r.role === 'old-active').length;
	const inactiveReplicaSetsCount = replicaSets.filter((r) => r.role === 'inactive').length;

	// Conditions: Deployment + owned ReplicaSets
	const deployPath = resourceReferencePath(
		clusterId,
		{ apiVersion: 'apps/v1', kind: 'Deployment', name: deploymentName },
		namespace
	);
	const conditions: RolloutConditionView[] = [
		...collectConditions('Deployment', deployment, deployPath, loc)
	];
	for (const c of evaluated) {
		conditions.push(...collectConditions('ReplicaSet', c.rs, c.rsPath, loc));
	}

	// Events: strictly scoped by hierarchy UID (UID-less events excluded)
	const targetsByUid = new Map<string, HierarchyTarget>();
	if (deploymentUid) {
		targetsByUid.set(deploymentUid, {
			kind: 'Deployment',
			apiVersion: 'apps/v1',
			name: deploymentName,
			uid: deploymentUid,
			namespace,
			path: deployPath
		});
	}
	for (const c of evaluated) {
		const rsUid = c.rs.metadata?.uid;
		if (rsUid) {
			targetsByUid.set(rsUid, {
				kind: 'ReplicaSet',
				apiVersion: 'apps/v1',
				name: c.name,
				uid: rsUid,
				namespace,
				path: c.rsPath
			});
		}
		for (const pod of c.rawPods) {
			const pUid = pod.metadata?.uid;
			const pName = pod.metadata?.name || '';
			if (!pUid || !pName) continue;
			const podPath = resourceReferencePath(
				clusterId,
				{ apiVersion: 'v1', kind: 'Pod', name: pName },
				namespace
			);
			targetsByUid.set(pUid, {
				kind: 'Pod',
				apiVersion: 'v1',
				name: pName,
				uid: pUid,
				namespace,
				path: podPath
			});
		}
	}

	const events: RolloutEventView[] = [];
	if (allEvents) {
		for (const ev of allEvents) {
			const target = matchEventToHierarchy(ev, namespace, targetsByUid);
			if (!target) continue;
			const rawEv = ev as Record<string, unknown>;
			const evType = typeof rawEv.type === 'string' && rawEv.type ? rawEv.type : 'Normal';
			const reason = typeof rawEv.reason === 'string' && rawEv.reason ? rawEv.reason : '—';
			const message = typeof rawEv.message === 'string' && rawEv.message ? rawEv.message : '—';
			const inv = fields(ev.involvedObject);
			const invUid = typeof inv.uid === 'string' && inv.uid ? inv.uid : undefined;
			const src = fields(rawEv.source);
			const reportingSource =
				(typeof src.component === 'string' && src.component) ||
				(typeof rawEv.reportingComponent === 'string' && rawEv.reportingComponent) ||
				'—';
			const series = fields(rawEv.series);
			const rawCount =
				typeof rawEv.count === 'number'
					? rawEv.count
					: typeof series.count === 'number'
						? series.count
						: null;

			events.push({
				id: ev.metadata?.uid || `${ev.metadata?.namespace || ''}/${ev.metadata?.name || events.length}`,
				type: evType,
				isWarning: evType === 'Warning',
				reason,
				message,
				timestamp: eventTimestamp(ev),
				repeatCount: rawCount !== null && Number.isFinite(rawCount) && rawCount > 1 ? rawCount : null,
				reportingSource,
				targetKind: target.kind,
				targetName: target.name,
				targetUid: target.uid,
				eventInvolvedUid: invUid,
				targetPath: target.path
			});
		}

		events.sort((a, b) => {
			if (a.isWarning !== b.isWarning) return a.isWarning ? -1 : 1;
			const tA = new Date(a.timestamp || 0).getTime();
			const tB = new Date(b.timestamp || 0).getTime();
			return tB - tA;
		});
	}

	return {
		namespace,
		deploymentName,
		deploymentUid,
		deploymentRevision: deployRev.raw,
		generation,
		observedGeneration,
		generationStatus,
		generationNote,
		desiredReplicas,
		updatedReplicas,
		readyReplicas,
		availableReplicas,
		unavailableReplicas,
		deploymentImages,
		deploymentTemplateAvailable: deployTemplate.verifiable,
		currentReplicaSetStatus,
		currentReplicaSetUid,
		currentReplicaSetReason,
		replicaSets,
		activeReplicaSetsCount,
		oldActiveReplicaSetsCount,
		inactiveReplicaSetsCount,
		conditions,
		events
	};
}

export async function loadDeploymentRollout(
	clusterId: string,
	deployment: RawResource,
	signal?: AbortSignal,
	loc: AppLocale = get(localeStore)
): Promise<DeploymentRolloutLoadResult> {
	const namespace = deployment.metadata?.namespace || '';
	const deploymentUid = deployment.metadata?.uid || '';

	if (!clusterId || !namespace || !deploymentUid) {
		const emptyView = buildDeploymentRolloutView(clusterId, deployment, [], null, null, { locale: loc });
		return {
			fetchedAt: new Date().toISOString(),
			view: emptyView,
			replicaSetsTruncated: false,
			replicaSetsError: {
				forbidden: false,
				message: tr(
					loc,
					'Недостаточно идентификаторов Deployment (namespace/UID) для построения rollout.',
					'Insufficient Deployment identifiers (namespace/UID) to build rollout view.'
				)
			},
			podsAvailable: false,
			podsTruncated: false,
			eventsAvailable: false,
			eventsTruncated: false
		};
	}

	const [rsSettled, podsSettled, eventsSettled] = await Promise.allSettled([
		fetchBoundedNamespaceResources(clusterId, 'replicasets', namespace, signal, loc),
		fetchBoundedNamespaceResources(clusterId, 'pods', namespace, signal, loc),
		fetchBoundedNamespaceResources(clusterId, 'events', namespace, signal, loc)
	]);

	if (signal?.aborted) {
		throw new DOMException('Aborted', 'AbortError');
	}

	const fetchedAt = new Date().toISOString();

	let rsData: BoundedResourceResult | null = null;
	let replicaSetsError: RelationError | undefined;
	if (rsSettled.status === 'fulfilled') {
		rsData = rsSettled.value;
	} else {
		if ((rsSettled.reason as any)?.name === 'AbortError') throw rsSettled.reason;
		replicaSetsError = formatRelationError(rsSettled.reason, 'ReplicaSets', loc);
	}

	let podsData: BoundedResourceResult | null = null;
	let podsError: RelationError | undefined;
	if (podsSettled.status === 'fulfilled') {
		podsData = podsSettled.value;
	} else {
		if ((podsSettled.reason as any)?.name === 'AbortError') throw podsSettled.reason;
		podsError = formatRelationError(podsSettled.reason, 'Pods', loc);
	}

	let eventsData: BoundedResourceResult | null = null;
	let eventsError: RelationError | undefined;
	if (eventsSettled.status === 'fulfilled') {
		eventsData = eventsSettled.value;
	} else {
		if ((eventsSettled.reason as any)?.name === 'AbortError') throw eventsSettled.reason;
		eventsError = formatRelationError(eventsSettled.reason, 'Events', loc);
	}

	const view = buildDeploymentRolloutView(
		clusterId,
		deployment,
		rsData ? rsData.items : [],
		podsData ? podsData.items : null,
		eventsData ? eventsData.items : null,
		{ replicaSetsTruncated: rsData?.truncated, locale: loc }
	);

	return {
		fetchedAt,
		view,
		replicaSetsTruncated: rsData?.truncated ?? false,
		replicaSetsTruncationReason: rsData?.truncationReason,
		replicaSetsError,
		podsAvailable: podsData !== null,
		podsTruncated: podsData?.truncated ?? false,
		podsTruncationReason: podsData?.truncationReason,
		podsError,
		eventsAvailable: eventsData !== null,
		eventsTruncated: eventsData?.truncated ?? false,
		eventsTruncationReason: eventsData?.truncationReason,
		eventsError
	};
}

export function isDeploymentPaused(deployment: RawResource | null | undefined): boolean {
	const spec = fields(deployment?.spec);
	return spec.paused !== undefined && spec.paused !== false;
}

/**
 * Computes eligible rollback targets keyed by RolloutReplicaSetView.uid.
 * Excludes current/unidentified RS, paused/terminating/incomplete Deployments,
 * truncated RS lists, ambiguous revisions/UIDs, and RS entries missing actual metadata or template.
 */
export function computeRollbackTargets(
	view: DeploymentRolloutView,
	deployment: RawResource | null | undefined,
	options?: { replicaSetsTruncated?: boolean }
): Map<string, WorkloadReplicaSetRef> {
	const targets = new Map<string, WorkloadReplicaSetRef>();
	if (!extractWorkloadIdentity(deployment)) return targets;
	if (isDeploymentPaused(deployment)) return targets;
	if (options?.replicaSetsTruncated) return targets;
	if (view.generationStatus !== 'current') return targets;
	if (view.currentReplicaSetStatus !== 'identified' || !view.currentReplicaSetUid) return targets;
	if (!isValidRevision(view.deploymentRevision)) return targets;
	const depRawRevision = deployment?.metadata?.annotations?.['deployment.kubernetes.io/revision'];
	if (!isValidRevision(depRawRevision)) return targets;

	const currentRevision = BigInt(depRawRevision);
	const revCounts = new Map<bigint, number>();
	const uidCounts = new Map<string, number>();

	for (const rs of view.replicaSets) {
		if (rs.hasUid) {
			uidCounts.set(rs.rawUid, (uidCounts.get(rs.rawUid) ?? 0) + 1);
		}
		if (isValidRevision(rs.rawRevision)) {
			const rev = BigInt(rs.rawRevision);
			revCounts.set(rev, (revCounts.get(rev) ?? 0) + 1);
		}
	}

	for (const rs of view.replicaSets) {
		if (rs.role !== 'old-active' && rs.role !== 'inactive') continue;
		if (rs.uid === view.currentReplicaSetUid) continue;
		if (!rs.hasName || !rs.hasUid || !rs.resourceVersion) continue;
		if (rs.deletionTimestamp) continue;
		if (!rs.templateAvailable) continue;
		if (!isValidRevision(rs.rawRevision)) continue;
		if ((uidCounts.get(rs.rawUid) ?? 0) !== 1) continue;
		const rev = BigInt(rs.rawRevision);
		if (rev >= currentRevision) continue;
		if ((revCounts.get(rev) ?? 0) !== 1) continue;

		targets.set(rs.uid, {
			name: rs.name,
			uid: rs.rawUid,
			resourceVersion: rs.resourceVersion,
			revision: rs.rawRevision
		});
	}

	return targets;
}
