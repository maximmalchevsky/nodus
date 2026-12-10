import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { WebSocketManager } from '../lib/api/websocket';

class CleanMockWebSocket {
	static instances: CleanMockWebSocket[] = [];
	static readonly CONNECTING = 0;
	static readonly OPEN = 1;
	static readonly CLOSING = 2;
	static readonly CLOSED = 3;

	readonly CONNECTING = 0;
	readonly OPEN = 1;
	readonly CLOSING = 2;
	readonly CLOSED = 3;

	readyState = 0; // Starts as CONNECTING
	sent: string[] = [];
	onopen: (() => void) | null = null;
	onmessage: ((event: { data: string }) => void) | null = null;
	onerror: (() => void) | null = null;
	onclose: (() => void) | null = null;

	constructor(public url: string) {
		CleanMockWebSocket.instances.push(this);
	}

	open() {
		this.readyState = 1; // OPEN
		if (this.onopen) this.onopen();
	}

	send(data: string) {
		this.sent.push(data);
	}

	close() {
		this.readyState = 3;
		if (this.onclose) this.onclose();
	}

	simulateServerMessage(msg: any) {
		if (this.onmessage) {
			this.onmessage({ data: JSON.stringify(msg) });
		}
	}
}

// @ts-ignore
globalThis.WebSocket = CleanMockWebSocket;
if (typeof window !== 'undefined') {
	// @ts-ignore
	window.WebSocket = CleanMockWebSocket;
}

describe('WebSocketManager Scope Envelope Guards & Reconnection Logs Resync', () => {
	let wsManager: WebSocketManager;
	let mockSocket: CleanMockWebSocket;

	beforeEach(() => {
		CleanMockWebSocket.instances = [];
		wsManager = new WebSocketManager();
		wsManager.connect();
		mockSocket = CleanMockWebSocket.instances[0];
	});

	afterEach(() => {
		wsManager.dispose();
	});

	it('should DROP resource events if envelope clusterId or resource does not match subscription', () => {
		mockSocket.open();
		const onEvent = vi.fn();

		const subId = wsManager.subscribeResources({
			clusterId: 'cluster-1',
			resource: 'pods',
			namespace: 'default',
			onEvent,
			onResync: vi.fn()
		});

		// 1. Wrong clusterId
		mockSocket.simulateServerMessage({
			type: 'resource-event',
			subscriptionId: subId,
			generation: 1,
			clusterId: 'wrong-cluster',
			resource: 'pods',
			namespace: 'default',
			payload: {
				eventType: 'ADDED',
				object: { apiVersion: 'v1', kind: 'Pod', metadata: { name: 'p1', namespace: 'default' } }
			}
		});
		expect(onEvent).not.toHaveBeenCalled();

		// 2. Wrong resource (e.g. nodes instead of pods)
		mockSocket.simulateServerMessage({
			type: 'resource-event',
			subscriptionId: subId,
			generation: 1,
			clusterId: 'cluster-1',
			resource: 'nodes',
			payload: {
				eventType: 'ADDED',
				object: { apiVersion: 'v1', kind: 'Node', metadata: { name: 'n1' } }
			}
		});
		expect(onEvent).not.toHaveBeenCalled();
	});

	it('should DROP resource events if payload object namespace does not match specific namespace subscription', () => {
		mockSocket.open();
		const onEvent = vi.fn();

		const subId = wsManager.subscribeResources({
			clusterId: 'cluster-1',
			resource: 'pods',
			namespace: 'default', // specific namespace!
			onEvent,
			onResync: vi.fn()
		});

		// Backend/fixture mistakenly sent pod from 'apps' namespace
		mockSocket.simulateServerMessage({
			type: 'resource-event',
			subscriptionId: subId,
			generation: 1,
			clusterId: 'cluster-1',
			resource: 'pods',
			namespace: 'default',
			payload: {
				eventType: 'ADDED',
				object: {
					apiVersion: 'v1',
					kind: 'Pod',
					metadata: { name: 'apps-pod', namespace: 'apps' } // mismatched namespace!
				}
			}
		});

		// Mismatched namespace object must be dropped by guard!
		expect(onEvent).not.toHaveBeenCalled();

		// Correct namespace passes through
		mockSocket.simulateServerMessage({
			type: 'resource-event',
			subscriptionId: subId,
			generation: 1,
			clusterId: 'cluster-1',
			resource: 'pods',
			namespace: 'default',
			payload: {
				eventType: 'ADDED',
				object: {
					apiVersion: 'v1',
					kind: 'Pod',
					metadata: { name: 'default-pod', namespace: 'default' }
				}
			}
		});

		expect(onEvent).toHaveBeenCalledTimes(1);
		expect(onEvent.mock.calls[0][0].object.metadata.name).toBe('default-pod');
	});

	it('should support log-end envelope with EOF reason', () => {
		mockSocket.open();
		const onEnd = vi.fn();

		const subId = wsManager.subscribeLogs({
			clusterId: 'cluster-1',
			namespace: 'default',
			name: 'my-pod',
			uid: 'uid-1',
			container: 'app',
			follow: true,
			tailLines: 200,
			timestamps: true,
			onLines: vi.fn(),
			onGap: vi.fn(),
			onEnd
		});

		mockSocket.simulateServerMessage({
			type: 'log-end',
			subscriptionId: subId,
			generation: 1,
			clusterId: 'cluster-1',
			namespace: 'default',
			payload: { reason: 'eof' }
		});

		expect(onEnd).toHaveBeenCalledWith({ reason: 'eof' });
	});

	it('should re-subscribe active log streams with tailLines: 0 upon reconnection', () => {
		mockSocket.open();

		const subId = wsManager.subscribeLogs({
			clusterId: 'cluster-1',
			namespace: 'default',
			name: 'pod-1',
			uid: 'uid-1',
			container: 'main',
			follow: true,
			tailLines: 200,
			timestamps: true,
			onLines: vi.fn(),
			onGap: vi.fn()
		});

		// Disconnect socket
		mockSocket.close();

		// Reconnect
		wsManager.connect();
		const reconnectedSocket = CleanMockWebSocket.instances[CleanMockWebSocket.instances.length - 1];
		reconnectedSocket.open();

		// Active log subscription must be re-sent with tailLines: 0
		const logSubscribes = reconnectedSocket.sent
			.map((s) => JSON.parse(s))
			.filter((m) => m.type === 'subscribe' && m.topic === 'logs');

		expect(logSubscribes).toHaveLength(1);
		expect(logSubscribes[0].subscriptionId).toBe(subId);
		expect(logSubscribes[0].tailLines).toBe(0);
	});
});
