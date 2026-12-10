import { afterEach, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import ResourceMetrics from '../lib/components/inspector/ResourceMetrics.svelte';
import PodLogsPanel from '../lib/components/inspector/PodLogsPanel.svelte';
import type { RawResource } from '../lib/api/types';
import * as telemetry from '../lib/api/telemetry';
import { ApiClientError } from '../lib/api/client';

vi.mock('../lib/components/inspector/LogsTab.svelte', async () => ({default:(await import('./TelemetryLiveStub.svelte')).default}));
const pod: RawResource = { kind:'Pod',apiVersion:'v1',metadata:{name:'demo',namespace:'apps',uid:'uid'},spec:{containers:[{name:'main'},{name:'sidecar'}]} };
let container: HTMLDivElement;
let app: ReturnType<typeof mount> | undefined;
async function paint(){flushSync();await tick();flushSync();}
function setup(){container=document.createElement('div');document.body.append(container);}
afterEach(async()=>{if(app)await unmount(app);app=undefined;container?.remove();vi.restoreAllMocks();vi.useRealTimers();});

it('polls only while visible, aborts and ignores delayed samples',async()=>{
 vi.useFakeTimers();
 let hidden=false;
 vi.spyOn(document,'hidden','get').mockImplementation(()=>hidden);
 let resolve!: (v:telemetry.MetricsSample)=>void;
 const delayed=new Promise<telemetry.MetricsSample>(r=>{resolve=r;});
 const sample:telemetry.MetricsSample={timestamp:new Date().toISOString(),window:'30s',usage:{cpu:{value:0,percent:0},memory:{value:64}},partial:false};
 const get=vi.spyOn(telemetry,'getMetrics').mockReturnValueOnce(delayed).mockResolvedValue(sample);
 setup();app=mount(ResourceMetrics,{target:container,props:{clusterId:'fixture',kind:'pods',resource:pod}});
 await paint();expect(get).toHaveBeenCalledTimes(1);
 hidden=true;document.dispatchEvent(new Event('visibilitychange'));
 expect(get.mock.calls[0].at(-1)).toHaveProperty('aborted',true);
 resolve({...sample,window:'stale-response'});await vi.advanceTimersByTimeAsync(60000);await paint();
 expect(container.textContent).not.toContain('stale-response');expect(get).toHaveBeenCalledTimes(1);
 hidden=false;document.dispatchEvent(new Event('visibilitychange'));await paint();
 expect(container.textContent).toContain('0m (0%)');expect(get).toHaveBeenCalledTimes(2);
 await vi.advanceTimersByTimeAsync(30000);await paint();expect(get).toHaveBeenCalledTimes(3);
});

it('loads previous explicitly, preserves selected container, cancels old depth and remounts current',async()=>{
 let finish!:(value:telemetry.LogSnapshot)=>void;
 const old=new Promise<telemetry.LogSnapshot>(r=>{finish=r;});
 const get=vi.spyOn(telemetry,'getPreviousLogs').mockReturnValueOnce(old).mockResolvedValue({text:'<img src=x>',truncated:true});
 setup();app=mount(PodLogsPanel,{target:container,props:{clusterId:'fixture',pod,currentContainer:'sidecar'}});
 await paint();expect(get).not.toHaveBeenCalled();expect(container.querySelector('[data-live]')?.textContent).toBe('sidecar');
 const mode=(text:string)=>[...container.querySelectorAll('button')].find(b=>b.textContent===text)!;
 mode('Предыдущие').click();await paint();expect(get).toHaveBeenCalledWith('fixture','apps','demo','uid','sidecar',500,expect.any(AbortSignal));
 expect(container.querySelector('[data-live]')).toBeNull();
 const depth=container.querySelectorAll('select')[1];expect(depth.value).toBe('500');expect([...depth.options].map(o=>o.value)).toEqual(['200','500','1000']);depth.value='1000';depth.dispatchEvent(new Event('change',{bubbles:true}));await paint();
 expect(get.mock.calls[0].at(-1)).toHaveProperty('aborted',true);expect(get.mock.calls[1][5]).toBe(1000);
 finish({text:'late response',truncated:false});await paint();expect(container.querySelector('pre')?.textContent).toBe('<img src=x>');expect(container.querySelector('img')).toBeNull();
 mode('Текущие').click();await paint();expect(container.querySelector('[data-live]')?.textContent).toBe('sidecar');expect(container.querySelector('pre')).toBeNull();
});

it('supports controlled logMode and onLogModeChange without mounting live stream in previous mode', async () => {
 const get = vi.spyOn(telemetry, 'getPreviousLogs').mockResolvedValue({ text: 'controlled-prev', truncated: false });
 const onLogModeChange = vi.fn();
 setup();
 app = mount(PodLogsPanel, { target: container, props: { clusterId: 'fixture', pod, currentContainer: 'main', logMode: 'previous', onLogModeChange } });
 await paint();
 await paint();
 expect(get).toHaveBeenCalledWith('fixture', 'apps', 'demo', 'uid', 'main', 500, expect.any(AbortSignal));
 expect(container.querySelector('[data-live]')).toBeNull();
 expect(container.querySelector('pre')?.textContent).toBe('controlled-prev');
 const currentBtn = [...container.querySelectorAll('button')].find(b => b.textContent === 'Текущие')!;
 currentBtn.click();
 await paint();
 expect(onLogModeChange).toHaveBeenCalledWith('current');
 // Still controlled by logMode='previous' until parent updates prop
 expect(container.querySelector('[data-live]')).toBeNull();
});

it('renders compact metrics row when sample is missing and preserves separate loading, error, and stale states', async () => {
 let rejectFirst!: (err: unknown) => void;
 const pendingFirst = new Promise<telemetry.MetricsSample>((_r, reject) => {
  rejectFirst = reject;
 });
 const validSample: telemetry.MetricsSample = {
  timestamp: new Date().toISOString(),
  window: '30s',
  usage: { cpu: { value: 0.25, percent: 25 }, memory: { value: 128, percent: 50 } },
  partial: false
 };
 const get = vi
  .spyOn(telemetry, 'getMetrics')
  .mockReturnValueOnce(pendingFirst)
  .mockRejectedValueOnce(new ApiClientError(503, 'METRICS_UNAVAILABLE', 'unavailable'))
  .mockResolvedValueOnce(validSample)
  .mockRejectedValueOnce(new ApiClientError(503, 'METRICS_UNAVAILABLE', 'unavailable'));

 setup();
 app = mount(ResourceMetrics, { target: container, props: { clusterId: 'fixture', kind: 'nodes', resource: { kind: 'Node', apiVersion: 'v1', metadata: { name: 'n2', uid: 'n2-uid' } } } });
 await paint();

 // Compact loading state
 expect(container.querySelector('.metrics-compact')).not.toBeNull();
 expect(container.textContent).toContain('Загрузка метрик…');
 const refreshBtn = container.querySelector('.metrics-refresh') as HTMLButtonElement;
 expect(refreshBtn.disabled).toBe(true);

 // Compact missing-sample state (non-error)
 rejectFirst(new ApiClientError(404, 'METRICS_SAMPLE_MISSING', 'no sample'));
 await paint();
 expect(container.querySelector('.metrics-compact')).not.toBeNull();
 expect(container.textContent).toContain('Для ресурса пока нет замера.');
 expect(container.querySelector('.metrics-error')).toBeNull();
 expect(refreshBtn.disabled).toBe(false);

 // Compact real error state
 refreshBtn.click();
 await paint();
 expect(container.querySelector('.metrics-compact')).not.toBeNull();
 expect(container.textContent).toContain('Сервис метрик недоступен.');
 expect(container.querySelector('.metrics-error')).not.toBeNull();

 // Sample loaded -> full metrics table
 refreshBtn.click();
 await paint();
 expect(container.querySelector('.metrics-compact')).toBeNull();
 expect(container.textContent).toContain('250m (25%)');
 expect(container.textContent).toContain('128 MiB (50%)');

 // Refresh error while sample exists -> keeps data and marks stale + error
 (container.querySelector('.metrics-refresh') as HTMLButtonElement).click();
 await paint();
 expect(get).toHaveBeenCalledTimes(4);
 expect(container.textContent).toContain('предыдущие данные');
 expect(container.textContent).toContain('Сервис метрик недоступен.');
 expect(container.textContent).toContain('250m (25%)');
});

it('formats sub-core CPU in millicores, multi-core in CPU, memory in MiB/GiB, and omits verbose meta copy', async () => {
 const nodeSample: telemetry.MetricsSample = {
  timestamp: '2026-12-05T20:50:42Z',
  window: '20.011s',
  usage: { cpu: { value: 0.08815, percent: 5.877 }, memory: { value: 2892, percent: 88.5 } },
  containers: [{ name: 'worker', cpu: { value: 1.5, percent: 75 }, memory: { value: 512, percent: 50 } }],
  partial: false
 };
 vi.spyOn(telemetry, 'getMetrics').mockResolvedValue(nodeSample);
 setup();
 app = mount(ResourceMetrics, {
  target: container,
  props: { clusterId: 'fixture', kind: 'nodes', resource: { kind: 'Node', apiVersion: 'v1', metadata: { name: 'n3', uid: 'n3-uid' } } }
 });
 await paint();

 expect(container.textContent).toContain('88m (5.9%)');
 expect(container.textContent).toContain('2.82 GiB (88.5%)');
 expect(container.textContent).toContain('1.5 CPU (75%)');
 expect(container.textContent).toContain('512 MiB (50%)');
 expect(container.querySelector('.metrics-meta')).toBeNull();
 expect(container.textContent).not.toContain('Замер:');
 expect(container.textContent).not.toContain('working set');
});
