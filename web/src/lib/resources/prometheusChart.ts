import type { PrometheusHistory } from '../api/prometheus';

export const CHART_WIDTH = 320;
export const CHART_HEIGHT = 72;
export const CHART_PAD_X = 4;
export const CHART_PAD_TOP = 8;
export const CHART_PAD_BOTTOM = 6;

export interface ChartDot {
	index: number;
	time: number;
	value: number;
	x: number;
	y: number;
	isolated: boolean;
}

export interface PrometheusSeries {
	key: 'cpu' | 'memory';
	min: number;
	max: number;
	path: string;
	dots: ChartDot[];
}

export function timeToX(time: number, start: number, end: number): number {
	const duration = end - start;
	if (!Number.isFinite(duration) || duration <= 0) return CHART_PAD_X;
	const clamped = Math.min(Math.max(time, start), end);
	return CHART_PAD_X + ((clamped - start) / duration) * (CHART_WIDTH - CHART_PAD_X * 2);
}

export function buildPrometheusSeries(
	history: PrometheusHistory,
	key: 'cpu' | 'memory'
): PrometheusSeries | null {
	const duration = history.end - history.start;
	if (!Number.isFinite(duration) || duration <= 0) return null;

	const values: number[] = [];
	for (const point of history.points) {
		const v = point[key];
		if (v !== undefined) values.push(v);
	}
	if (values.length === 0) return null;

	const min = Math.min(...values);
	const max = Math.max(...values);
	const plotHeight = CHART_HEIGHT - CHART_PAD_TOP - CHART_PAD_BOTTOM;
	const baseline = CHART_HEIGHT - CHART_PAD_BOTTOM;
	const maxGap = history.step * 1.5;

	const dots: ChartDot[] = [];
	let path = '';
	let prevTime: number | undefined;
	let hasSegment = false;

	for (let index = 0; index < history.points.length; index++) {
		const point = history.points[index];
		const value = point[key];
		if (value === undefined) {
			prevTime = undefined;
			continue;
		}
		const x = timeToX(point.time, history.start, history.end);
		let y = baseline;
		if (max > 0) {
			y = max === min ? CHART_PAD_TOP + plotHeight / 2 : baseline - (value / max) * plotHeight;
		}
		const connected = prevTime !== undefined && point.time - prevTime <= maxGap;
		if (connected) {
			path += `L${x.toFixed(2)},${y.toFixed(2)}`;
			dots[dots.length - 1].isolated = false;
			hasSegment = true;
		} else {
			path += `M${x.toFixed(2)},${y.toFixed(2)}`;
		}
		dots.push({ index, time: point.time, value, x, y, isolated: !connected });
		prevTime = point.time;
	}

	if (!hasSegment) {
		path = '';
	}

	return { key, min, max, path, dots };
}

export function findNearestPointIndex(history: PrometheusHistory, ratioX: number): number | null {
	if (history.points.length === 0) return null;
	const innerWidth = CHART_WIDTH - CHART_PAD_X * 2;
	const timeRatio =
		innerWidth > 0 ? Math.min(Math.max((ratioX * CHART_WIDTH - CHART_PAD_X) / innerWidth, 0), 1) : 0;
	const targetTime = history.start + timeRatio * (history.end - history.start);
	let bestIdx = 0;
	let bestDist = Math.abs(history.points[0].time - targetTime);
	for (let i = 1; i < history.points.length; i++) {
		const dist = Math.abs(history.points[i].time - targetTime);
		if (dist < bestDist) {
			bestDist = dist;
			bestIdx = i;
		}
	}
	return bestIdx;
}
