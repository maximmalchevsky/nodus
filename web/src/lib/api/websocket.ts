import type {
	LogEndPayload,
	LogGapPayload,
	LogLinesPayload,
	ResourceEventPayload,
	ResourceKind,
	ResourceTarget,
	ResyncRequiredPayload,
	WSClientMessage,
	WSServerEnvelope
} from './types';
import { ensureSession } from './client';

export interface ResourceSubscriptionConfig {
	clusterId: string;
	resource: ResourceKind;
	namespace?: string;
	resourceVersion?: string;
	onEvent: (event: ResourceEventPayload) => void;
	onResync: (payload: ResyncRequiredPayload) => void;
	onError?: (err: unknown) => void;
}

export interface APIResourceSubscriptionConfig extends Omit<ResourceSubscriptionConfig, 'resource'> {
	target: ResourceTarget;
}

export type WSConnectionStatus = 'idle' | 'connecting' | 'open' | 'closed' | 'error';

export interface LogSubscriptionConfig {
	clusterId: string;
	namespace: string;
	name: string;
	uid: string;
	container: string;
	follow: boolean;
	tailLines: number;
	timestamps: boolean;
	onSubscribed?: () => void;
	onLines: (payload: LogLinesPayload) => void;
	onGap: (payload: LogGapPayload) => void;
	onEnd?: (payload: LogEndPayload) => void;
	onError?: (err: unknown) => void;
}

interface ActiveSubscription {
	id: string;
	generation: number;
	type: 'resources' | 'logs' | 'api-resources';
	config: ResourceSubscriptionConfig | LogSubscriptionConfig | APIResourceSubscriptionConfig;
	subscribed: boolean;
}

const MAX_QUEUE_SIZE = 16;

export class WebSocketManager {
	private ws: WebSocket | null = null;
	private subCounter = 0;
	private generationCounter = 0;
	private subscriptions = new Map<string, ActiveSubscription>();
	private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
	private reconnectAttempts = 0;
	private maxReconnectDelay = 10000;
	private isDisposed = false;
	private messageQueue: WSClientMessage[] = [];
	private wasConnected = false;
	private lastStatus: WSConnectionStatus = 'idle';
	private statusListeners = new Set<(status: WSConnectionStatus) => void>();

	public onStatusChange?: (status: 'connecting' | 'open' | 'closed' | 'error') => void;
	public onResyncNeeded?: () => void;

	constructor(callbacks?: {
		onStatusChange?: (status: 'connecting' | 'open' | 'closed' | 'error') => void;
		onResyncNeeded?: () => void;
	}) {
		this.onStatusChange = callbacks?.onStatusChange;
		this.onResyncNeeded = callbacks?.onResyncNeeded;
	}

	public get connectionStatus(): WSConnectionStatus {
		return this.lastStatus;
	}

	public getActiveSubscriptionCount(): number {
		return this.subscriptions.size;
	}

	public get isReconnecting(): boolean {
		return this.wasConnected && this.lastStatus !== 'open';
	}

	public addStatusListener(listener: (status: WSConnectionStatus) => void): () => void {
		this.statusListeners.add(listener);
		return () => {
			this.statusListeners.delete(listener);
		};
	}

	private emitStatus(status: 'connecting' | 'open' | 'closed' | 'error'): void {
		this.lastStatus = status;
		this.onStatusChange?.(status);
		for (const listener of Array.from(this.statusListeners)) {
			listener(status);
		}
	}

	public nextGeneration(): number {
		this.generationCounter += 1;
		return this.generationCounter;
	}

	public get currentGeneration(): number {
		return this.generationCounter;
	}

	public connect(): void {
		if (
			this.isDisposed ||
			(this.ws && (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING))
		) {
			return;
		}

		if (typeof window === 'undefined') return;

		const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
		const host = window.location.host;
		const wsUrl = `${protocol}//${host}/api/v1/ws`;

		this.emitStatus('connecting');

		try {
			this.ws = new WebSocket(wsUrl);
		} catch (err) {
			this.emitStatus('error');
			this.scheduleReconnect();
			return;
		}

		this.ws.onopen = () => {
			const isReconnection = this.wasConnected;
			this.wasConnected = true;
			this.reconnectAttempts = 0;
			this.emitStatus('open');

			if (isReconnection) {
				// Reconnection flow:
				// Discard stale queued messages
				this.messageQueue = [];

				// 1. Notify resource subscribers that a REST resync is required
				for (const sub of Array.from(this.subscriptions.values())) {
					if ((sub.type === 'resources' || sub.type === 'api-resources')) {
						const cfg = sub.config as ResourceSubscriptionConfig | APIResourceSubscriptionConfig;
						cfg.onResync({ reason: 'disconnected' });
					} else if (sub.type === 'logs') {
						// 2. Re-subscribe active logs with tailLines = 0 to resume stream without duplicating lines
						const cfg = sub.config as LogSubscriptionConfig;
						const newGen = this.nextGeneration();
						sub.generation = newGen;
						sub.subscribed = false;
						const msg: WSClientMessage = {
							type: 'subscribe',
							subscriptionId: sub.id,
							generation: newGen,
							topic: 'logs',
							clusterId: cfg.clusterId,
							resource: 'pods',
							namespace: cfg.namespace,
							name: cfg.name,
							uid: cfg.uid,
							container: cfg.container,
							follow: cfg.follow,
							tailLines: 0,
							timestamps: cfg.timestamps
						};
						if (this.ws && this.ws.readyState === WebSocket.OPEN) {
							this.ws.send(JSON.stringify(msg));
						}
					}
				}
				this.onResyncNeeded?.();
			} else {
				// Initial connect: flush queued subscriptions once
				this.flushQueue();
			}
		};

		this.ws.onmessage = (event: MessageEvent) => {
			this.handleMessage(event.data);
		};

		this.ws.onerror = () => {
			this.emitStatus('error');
		};

		this.ws.onclose = () => {
			this.ws = null;
			this.emitStatus('closed');
			if (!this.isDisposed) {
				this.scheduleReconnect();
			}
		};
	}

	private scheduleReconnect(): void {
		if (this.isDisposed || this.reconnectTimer) return;
		const delay = Math.min(1000 * Math.pow(1.5, this.reconnectAttempts), this.maxReconnectDelay);
		this.reconnectAttempts += 1;
		this.reconnectTimer = setTimeout(async () => {
			this.reconnectTimer = null;
			// Refresh session token prior to reconnect in case backend restarted
			try {
				await ensureSession(true);
			} catch {
				// Proceed anyway, connection error will retry with backoff
			}
			this.connect();
		}, delay);
	}

	public subscribeAPIResources(config: APIResourceSubscriptionConfig): string {
		const id = `api_${++this.subCounter}`;
		const generation = this.nextGeneration();
		this.subscriptions.set(id, { id, generation, type: 'api-resources', config, subscribed: false });
		this.enqueueOrSend({ type: 'subscribe', subscriptionId: id, generation, topic: 'api-resources', clusterId: config.clusterId, target: config.target, resource: config.target.resource, namespace: config.namespace, resourceVersion: config.resourceVersion });
		return id;
	}

	public subscribeResources(config: ResourceSubscriptionConfig): string {
		const id = `res_${++this.subCounter}`;
		const gen = this.nextGeneration();

		const sub: ActiveSubscription = {
			id,
			generation: gen,
			type: 'resources',
			config,
			subscribed: false
		};
		this.subscriptions.set(id, sub);

		const msg: WSClientMessage = {
			type: 'subscribe',
			subscriptionId: id,
			generation: gen,
			topic: 'resources',
			clusterId: config.clusterId,
			resource: config.resource,
			namespace: config.namespace,
			resourceVersion: config.resourceVersion
		};

		this.enqueueOrSend(msg);
		return id;
	}

	public subscribeLogs(config: LogSubscriptionConfig): string {
		const id = `log_${++this.subCounter}`;
		const gen = this.nextGeneration();

		const sub: ActiveSubscription = {
			id,
			generation: gen,
			type: 'logs',
			config,
			subscribed: false
		};
		this.subscriptions.set(id, sub);

		const msg: WSClientMessage = {
			type: 'subscribe',
			subscriptionId: id,
			generation: gen,
			topic: 'logs',
			clusterId: config.clusterId,
			resource: 'pods',
			namespace: config.namespace,
			name: config.name,
			uid: config.uid,
			container: config.container,
			follow: config.follow,
			tailLines: config.tailLines,
			timestamps: config.timestamps
		};

		this.enqueueOrSend(msg);
		return id;
	}

	public unsubscribe(subscriptionId: string): void {
		const sub = this.subscriptions.get(subscriptionId);
		if (!sub) {
			this.coalesceQueueOnUnsubscribe(subscriptionId);
			return;
		}

		this.subscriptions.delete(subscriptionId);

		const removedFromQueue = this.coalesceQueueOnUnsubscribe(subscriptionId);
		if (!removedFromQueue && this.ws && this.ws.readyState === WebSocket.OPEN) {
			this.ws.send(JSON.stringify({ type: 'unsubscribe', subscriptionId }));
		}
	}

	private coalesceQueueOnUnsubscribe(subscriptionId: string): boolean {
		const idx = this.messageQueue.findIndex(
			(m) => 'subscriptionId' in m && m.subscriptionId === subscriptionId
		);
		if (idx >= 0) {
			this.messageQueue.splice(idx, 1);
			return true;
		}
		return false;
	}

	public unsubscribeAll(): void {
		for (const id of Array.from(this.subscriptions.keys())) {
			this.unsubscribe(id);
		}
		this.messageQueue = [];
	}

	public updateResourceVersion(subscriptionId: string, newRv: string): void {
		const sub = this.subscriptions.get(subscriptionId);
		if (sub && (sub.type === 'resources' || sub.type === 'api-resources')) {
			(sub.config as ResourceSubscriptionConfig).resourceVersion = newRv;
		}
	}

	private enqueueOrSend(msg: WSClientMessage): void {
		if (this.ws && this.ws.readyState === WebSocket.OPEN) {
			this.ws.send(JSON.stringify(msg));
		} else {
			this.coalesceQueueOnUnsubscribe(msg.subscriptionId);
			if (this.messageQueue.length >= MAX_QUEUE_SIZE) {
				this.messageQueue.shift();
			}
			this.messageQueue.push(msg);
			this.connect();
		}
	}

	private flushQueue(): void {
		if (!this.ws || this.ws.readyState !== WebSocket.OPEN) return;
		while (this.messageQueue.length > 0) {
			const msg = this.messageQueue.shift();
			if (msg) {
				this.ws.send(JSON.stringify(msg));
			}
		}
	}

	private handleMessage(data: string): void {
		let envelope: WSServerEnvelope;
		try {
			envelope = JSON.parse(data) as WSServerEnvelope;
		} catch {
			return;
		}

		if (!envelope || !envelope.subscriptionId) {
			return;
		}

		const sub = this.subscriptions.get(envelope.subscriptionId);
		if (!sub) {
			return;
		}

		// 1. Generation guard: ignore stale generation
		if (envelope.generation !== undefined && envelope.generation !== sub.generation) {
			return;
		}

		// 2. Scope envelope guard: verify clusterId and resource if present
		if ((sub.type === 'resources' || sub.type === 'api-resources')) {
			const cfg = sub.config as ResourceSubscriptionConfig | APIResourceSubscriptionConfig;
			if (envelope.clusterId && envelope.clusterId !== cfg.clusterId) return;
			if ('resource' in cfg && envelope.resource && envelope.resource !== cfg.resource) return;
			if ('target' in cfg && (!envelope.target || envelope.target.group !== cfg.target.group || envelope.target.version !== cfg.target.version || envelope.target.resource !== cfg.target.resource)) return;
			if (cfg.namespace && cfg.namespace !== '*' && envelope.namespace && envelope.namespace !== cfg.namespace) return;
		} else if (sub.type === 'logs') {
			const cfg = sub.config as LogSubscriptionConfig;
			if (envelope.clusterId && envelope.clusterId !== cfg.clusterId) return;
			if (envelope.namespace && envelope.namespace !== cfg.namespace) return;
		}

		switch (envelope.type) {
			case 'subscribed':
				sub.subscribed = true;
				if (sub.type === 'logs') {
					(sub.config as LogSubscriptionConfig).onSubscribed?.();
				}
				break;

			case 'resource-event':
				if ((sub.type === 'resources' || sub.type === 'api-resources')) {
					const cfg = sub.config as ResourceSubscriptionConfig | APIResourceSubscriptionConfig;
					const payload = envelope.payload as ResourceEventPayload;
					// 3. Namespace object guard: if subscription requested specific namespace, reject mismatched objects
					if (
						cfg.namespace &&
						cfg.namespace !== '*' &&
						payload?.object?.metadata?.namespace &&
						payload.object.metadata.namespace !== cfg.namespace
					) {
						return; // drop mismatched namespace event
					}
					cfg.onEvent(payload);
				}
				break;

			case 'resync-required':
				if ((sub.type === 'resources' || sub.type === 'api-resources')) {
					const cfg = sub.config as ResourceSubscriptionConfig | APIResourceSubscriptionConfig;
					cfg.onResync(envelope.payload as ResyncRequiredPayload);
				}
				break;

			case 'log-lines':
				if (sub.type === 'logs') {
					const cfg = sub.config as LogSubscriptionConfig;
					cfg.onLines(envelope.payload as LogLinesPayload);
				}
				break;

			case 'log-gap':
				if (sub.type === 'logs') {
					const cfg = sub.config as LogSubscriptionConfig;
					cfg.onGap(envelope.payload as LogGapPayload);
				}
				break;

			case 'log-end':
				if (sub.type === 'logs') {
					const cfg = sub.config as LogSubscriptionConfig;
					this.subscriptions.delete(sub.id);
					if (cfg.onEnd) {
						cfg.onEnd(envelope.payload as LogEndPayload);
					}
				}
				break;

			case 'error':
				if (sub.config.onError) {
					sub.config.onError(envelope.error);
				}
				break;
		}
	}

	public dispose(): void {
		this.isDisposed = true;
		if (this.reconnectTimer) {
			clearTimeout(this.reconnectTimer);
			this.reconnectTimer = null;
		}
		this.unsubscribeAll();
		if (this.ws) {
			this.ws.close();
			this.ws = null;
		}
		this.messageQueue = [];
	}
}

let sharedWsManager: WebSocketManager | null = null;

export function getSharedWebSocket(): WebSocketManager {
	if (!sharedWsManager) {
		sharedWsManager = new WebSocketManager();
	}
	return sharedWsManager;
}
