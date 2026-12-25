import type { MetricsSample } from '../api/telemetry';

export interface MetricPoint {
	time: number;
	cpu?: number;
	memory?: number;
}

// Keep only the totals for this inspector. A partial Pod total may omit a container.
export function appendMetric(points: MetricPoint[], sample: MetricsSample): MetricPoint[] {
	const time = Date.parse(sample.timestamp);
	if (!Number.isFinite(time) || time < (points.at(-1)?.time ?? 0)) return points;
	const point: MetricPoint = { time };
	if (!sample.partial) {
		for (const key of ['cpu', 'memory'] as const) {
			const value = sample.usage[key]?.value;
			if (value !== undefined && Number.isFinite(value) && value >= 0) point[key] = value;
		}
	}
	const recent = points.filter(p => p.time < time && time - p.time <= 15 * 60_000);
	return [...recent, point].slice(-31);
}

export function metricTrend(points: MetricPoint[], key: 'cpu' | 'memory') {
	if (points.length < 2) return null;
	const start = points[0].time;
	const duration = points[points.length - 1].time - start;
	const values = points.flatMap(p => p[key] ?? []);
	if (values.length < 2 || duration <= 0) return null;
	const max = Math.max(...values);
	const min = Math.min(...values);
	const dots = [];
	let path = '';
	let previous: number | undefined;
	for (const point of points) {
		const value = point[key];
		if (value === undefined) {
			previous = undefined;
			continue;
		}
		const x = 2 + (point.time - start) / duration * 236;
		const y = 33 - (max > 0 ? value / max * 30 : 0);
		// Break the line across missing totals and long pauses in polling.
		const draw = previous !== undefined && point.time - previous <= 90_000;
		path += `${draw ? 'L' : 'M'}${x.toFixed(2)},${y.toFixed(2)}`;
		dots.push({ time: point.time, value, x, y });
		previous = point.time;
	}
	return { min, max, dots, path };
}
