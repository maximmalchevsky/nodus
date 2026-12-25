export interface ClusterSummary {
	version?: string;
	id: string;
	displayName: string;
	context: string;
	server: string;
	source: 'upload' | 'mount' | string;
	insecureTLS: boolean;
	status: 'unknown' | 'connected' | 'unreachable' | 'tls-error' | 'unauthorized';
}

export interface ImportContext {
	name: string;
	server: string;
	authType: 'token' | 'certificate' | 'unsupported';
	insecureTLS: boolean;
	supported: boolean;
	reason?: string;
}

export interface ImportPreview {
	id: string;
	expiresAt: string;
	contexts: ImportContext[];
}

export interface MountItem {
	id: string;
	label: string;
}

export interface CommitImportRequest {
	context: string;
	displayName: string;
	confirmInsecureTLS: boolean;
}

export interface Settings {
	theme: 'system' | 'light' | 'dark';
	density: 'comfortable' | 'compact';
}

export interface SessionResponse {
	csrfToken: string;
}

export type APIErrorCode =
	| 'INVALID_REQUEST'
	| 'INVALID_KUBECONFIG'
	| 'UNSUPPORTED_AUTH'
	| 'PATH_NOT_ALLOWED'
	| 'INSECURE_TLS_CONFIRMATION_REQUIRED'
	| 'IMPORT_EXPIRED'
	| 'NOT_FOUND'
	| 'UNAUTHORIZED'
	| 'FORBIDDEN'
	| 'TLS_ERROR'
	| 'UNREACHABLE'
	| 'LIMIT_EXCEEDED'
	| 'RESOURCE_CHANGED'
	| 'INTERNAL';

export type APIErrorSource = 'kubernetes' | 'session' | 'nodus';

export interface APIErrorDetail {
	code: APIErrorCode | string;
	message: string;
	requestId?: string;
	source?: APIErrorSource;
}

export interface APIErrorResponse {
	error: APIErrorDetail;
}

export interface ObjectMeta {
	name: string;
	namespace?: string;
	uid?: string;
	resourceVersion?: string;
	creationTimestamp?: string;
	labels?: Record<string, string>;
	annotations?: Record<string, string>;
	deletionTimestamp?: string;
	[key: string]: unknown;
}

export interface RawResource {
	apiVersion: string;
	kind: string;
	metadata: ObjectMeta;
	spec?: Record<string, unknown>;
	status?: Record<string, unknown>;
	[key: string]: unknown;
}

export interface ResourceListResponse {
	items: RawResource[];
	resourceVersion: string;
	continue?: string;
}

export type ResourceKind =
	| 'nodes'
	| 'namespaces'
	| 'persistentvolumes'
	| 'pods'
	| 'events'
	| 'services'
	| 'configmaps'
	| 'secrets'
	| 'persistentvolumeclaims'
	| 'deployments'
	| 'replicasets'
	| 'statefulsets'
	| 'daemonsets'
	| 'jobs'
	| 'cronjobs'
	| 'ingresses'
	| 'networkpolicies';

export interface SecretRevealRequest {
	key: string;
	uid: string;
	resourceVersion: string;
	confirm: true;
}

export interface SecretRevealResponse {
	key: string;
	uid: string;
	resourceVersion: string;
	encoding: 'base64';
	value: string;
}

export interface SecretResource extends RawResource {
	type?: string;
	immutable?: boolean;
	dataKeys?: string[];
	redacted?: boolean;
}

export interface ResourceTarget { group: string; version: string; resource: string }
export interface DiscoveredResource extends ResourceTarget { kind: string; namespaced: boolean; verbs: string[]; canonicalResource?: ResourceKind }
export interface DiscoveryResponse { resources: DiscoveredResource[]; fetchedAt: string; partial: boolean; failures: { group: string; version: string; code: string; message: string }[] }
export interface GenericColumn { name: string; type: string; format?: string; description?: string; priority?: number }
export interface GenericRow { metadata: ObjectMeta; cells: unknown[] }
export interface GenericCollectionResponse { target: ResourceTarget; view: 'table' | 'metadata'; columns: GenericColumn[]; rows: GenericRow[]; resourceVersion: string; continue?: string }
export interface GenericDetailResponse { target: ResourceTarget; item: RawResource }

export type WSClientMessage =
	| { type: 'subscribe'; subscriptionId: string; generation: number; topic: 'api-resources'; clusterId: string; target: ResourceTarget; resource?: string; namespace?: string; resourceVersion?: string }
	| {
			type: 'subscribe';
			subscriptionId: string;
			generation: number;
			topic: 'resources';
			clusterId: string;
			resource: ResourceKind;
			namespace?: string;
			resourceVersion?: string;
	  }
	| {
			type: 'subscribe';
			subscriptionId: string;
			generation: number;
			topic: 'logs';
			clusterId: string;
			resource: 'pods';
			namespace: string;
			name: string;
			uid: string;
			container: string;
			follow: boolean;
			tailLines: number;
			timestamps: boolean;
	  }
	| {
			type: 'unsubscribe';
			subscriptionId: string;
	  };

export interface WSServerEnvelope {
	target?: ResourceTarget;
	type: 'subscribed' | 'resource-event' | 'resync-required' | 'log-lines' | 'log-gap' | 'log-end' | 'error';
	subscriptionId: string;
	generation?: number;
	clusterId?: string;
	resource?: string;
	namespace?: string;
	payload?: unknown;
	error?: APIErrorDetail;
}

export interface ResourceEventPayload {
	eventType: 'ADDED' | 'MODIFIED' | 'DELETED' | 'BOOKMARK';
	object: RawResource;
}

export interface ResyncRequiredPayload {
	reason: 'expired' | 'disconnected' | 'overflow' | string;
}

export interface LogLinesPayload {
	lines: string[];
}

export interface LogGapPayload {
	droppedLines: number;
	reason: 'overflow' | string;
}

export interface LogEndPayload {
	reason: 'eof' | string;
}
