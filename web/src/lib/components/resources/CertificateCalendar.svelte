<script lang="ts">
 import { tick, untrack } from 'svelte';
 import { api, ApiClientError } from '$lib/api/client';
 import {
  calendarError,
  expiryState,
  getCertificateCalendar,
  isValidCertificateNamespace,
  orderCertificates,
  resolveCertificateNamespace,
  type CertificateCalendar,
  type CertificateCondition
 } from '$lib/api/certificates';
 import { activeClusterId, activeResourceCount, isCurrentResourceClusterScoped } from '$lib/stores/clusters';

 interface Props {
  clusterId: string;
  namespace: string;
  onNamespaceChange: (namespace: string) => void;
 }

 let { clusterId, namespace: namespaceProp, onNamespaceChange }: Props = $props();
 const activeNamespace = $derived(resolveCertificateNamespace(namespaceProp));
 let namespaceDraft = $state(untrack(() => resolveCertificateNamespace(namespaceProp)));
 let namespaces = $state<string[]>([]);
 let namespacesForbidden = $state(false);
 let namespacesLoadError = $state(false);
 let manualMode = $state(false);
 let revision = $state(0);
 let calendar = $state<CertificateCalendar | null>(null);
 let requestError = $state('');
 let namespaceError = $state('');
 let loading = $state(false);
 let checkedAt = $state(0);
 let selectEl = $state<HTMLSelectElement | null>(null);
 let manualInputEl = $state<HTMLInputElement | null>(null);
 const dateFormat = new Intl.DateTimeFormat('ru-RU', { dateStyle: 'medium', timeStyle: 'short', timeZone: 'UTC' });
 const expiryLabel = { expired: 'Истёк', soon: 'Истекает в течение 30 дней', valid: 'Более 30 дней', unknown: 'Срок неизвестен' };
 const conditionLabel = { True: 'Да', False: 'Нет', Unknown: 'Неизвестно' };
 const rows = $derived(orderCertificates(calendar?.certificates ?? []));
 const showManualInput = $derived(
  manualMode || namespacesForbidden || namespacesLoadError || namespaces.length === 0
 );
 const selectOptions = $derived.by(() => {
  const unique = new Set(namespaces);
  if (activeNamespace && isValidCertificateNamespace(activeNamespace)) {
   unique.add(activeNamespace);
  }
  return Array.from(unique).sort();
 });

 $effect(() => {
  const next = activeNamespace;
  namespaceDraft = next;
  namespaceError = '';
 });

 $effect(() => {
  const id = clusterId;
  if (!id) return;
  activeClusterId.set(id);
  activeResourceCount.set(null);
  isCurrentResourceClusterScoped.set(true);
  const controller = new AbortController();
  namespaces = [];
  namespacesForbidden = false;
  namespacesLoadError = false;
  manualMode = false;
  void api.getAllResources(id, 'namespaces', '_cluster', controller.signal).then((page) => {
   if (controller.signal.aborted) return;
   namespaces = (page.items ?? [])
    .map(item => item.metadata?.name)
    .filter((name): name is string => typeof name === 'string' && isValidCertificateNamespace(name))
    .sort();
  }).catch((err: unknown) => {
   if (controller.signal.aborted) return;
   if (err instanceof ApiClientError && err.status === 403) {
    namespacesForbidden = true;
   } else {
    namespacesLoadError = true;
   }
  });
  return () => controller.abort();
 });

 $effect(() => {
  const id = clusterId;
  const ns = activeNamespace;
  void revision;
  if (!id) return;
  const controller = new AbortController();
  calendar = null;
  loading = true;
  requestError = '';
  void getCertificateCalendar(id, ns, controller.signal).then((result) => {
   if (!controller.signal.aborted) {
    calendar = result;
    checkedAt = Date.now();
   }
  }).catch((error: unknown) => {
   if (!controller.signal.aborted) requestError = calendarError(error);
  }).finally(() => {
   if (!controller.signal.aborted) loading = false;
  });
  return () => controller.abort();
 });

 function commitNamespace(nextNamespace: string) {
  namespaceError = '';
  namespaceDraft = nextNamespace;
  if (nextNamespace === activeNamespace) {
   revision++;
   return;
  }
  onNamespaceChange(nextNamespace);
 }

 async function handleNamespaceSelect(event: Event) {
  const value = (event.currentTarget as HTMLSelectElement).value;
  if (value === '__manual__') {
   manualMode = true;
   namespaceDraft = activeNamespace;
   namespaceError = '';
   await tick();
   manualInputEl?.focus();
   return;
  }
  if (!isValidCertificateNamespace(value)) {
   namespaceError = 'Укажи один namespace в формате DNS-метки.';
   return;
  }
  commitNamespace(value);
 }

 async function switchToSelect() {
  manualMode = false;
  namespaceDraft = activeNamespace;
  namespaceError = '';
  await tick();
  selectEl?.focus();
 }

 function submit(event: SubmitEvent) {
  event.preventDefault();
  const value = namespaceDraft.trim();
  if (!isValidCertificateNamespace(value)) {
   namespaceError = 'Укажи один namespace в формате DNS-метки.';
   return;
  }
  commitNamespace(value);
 }

 function conditionText(condition?: CertificateCondition) {
  if (!condition) return 'Нет данных';
  const value = conditionLabel[condition.status];
  if (condition.observation === 'stale') return `${value} (устарело)`;
  if (condition.observation === 'unknown') return `${value} (актуальность неизвестна)`;
  return value;
 }
</script>

<section class="calendar" aria-labelledby="cert-title">
 <h1 id="cert-title">TLS-сертификаты</h1>
 <p class="hint">Сроки и состояния из cert-manager. Nodus не проверяет сертификат, который сайт отдаёт по TLS.</p>
 <form class="controls" onsubmit={submit}>
  <div class="namespace-field">
   <label for="cert-namespace">
    Namespace{#if namespacesForbidden}{' '}<span class="field-note">(список недоступен: 403)</span>{/if}
   </label>
   {#if showManualInput}
    <input id="cert-namespace" class="ns-input" bind:this={manualInputEl} bind:value={namespaceDraft} maxlength="63" placeholder="default" required />
   {:else}
    <select id="cert-namespace" class="ns-picker" bind:this={selectEl} value={activeNamespace} onchange={handleNamespaceSelect}>
     {#each selectOptions as item (item)}<option value={item}>{item}</option>{/each}
     <option value="__manual__">Ввести вручную...</option>
    </select>
   {/if}
  </div>
  {#if showManualInput}
   <button type="submit">Показать</button>
  {/if}
  <button type="button" onclick={() => revision++} disabled={loading}>Обновить</button>
  {#if manualMode && !namespacesForbidden && !namespacesLoadError && namespaces.length > 0}
   <button type="button" onclick={switchToSelect}>К списку</button>
  {/if}
 </form>
 {#if namespaceError}<p role="alert">{namespaceError}</p>{/if}
 <div aria-live="polite">
  {#if loading}
   <p>Загружаем сертификаты в {activeNamespace}…</p>
  {:else if requestError}
   <p role="alert">{requestError}</p>
  {:else if calendar}
   {#if calendar.ingressStatus !== 'complete'}
    <p class="notice">{calendar.ingressStatus === 'forbidden' ? 'Недостаточно прав на чтение Ingress.' : 'Не удалось получить полный список Ingress.'} Сроки сертификатов доступны.</p>
   {/if}
   {#if rows.length === 0}
    <p>В namespace {activeNamespace} нет сертификатов cert-manager.</p>
   {:else}
    <p class="hint">{activeNamespace} · {rows.length} · По сроку истечения · Время UTC</p>
   {/if}
  {/if}
 </div>
 <ul class="certificates" aria-label="Сертификаты в порядке истечения срока">
  {#each rows as certificate (certificate.name)}
   {@const expiry = expiryState(certificate.notAfter, checkedAt)}
   <li class="card">
    <div class="card-heading"><h2>{certificate.name}</h2><span class="expiry" data-expiry={expiry}>{expiryLabel[expiry]}</span></div>
    <dl>
     <div><dt>Истекает</dt><dd>{#if certificate.notAfter}<time datetime={certificate.notAfter}>{dateFormat.format(new Date(certificate.notAfter))}</time>{:else}Нет данных{/if}</dd></div>
     <div><dt>Плановое продление</dt><dd>{#if certificate.renewalTime}<time datetime={certificate.renewalTime}>{dateFormat.format(new Date(certificate.renewalTime))}</time>{:else}Не указано{/if}</dd></div>
     <div><dt>Ready</dt><dd>{conditionText(certificate.ready)}</dd></div>
     <div><dt>Issuing</dt><dd>{conditionText(certificate.issuing)}</dd></div>
     <div class="ingresses"><dt>Ссылки Ingress</dt><dd>
      {#if calendar?.ingressStatus !== 'complete'}Не проверены
      {:else if certificate.ingresses.length === 0}Нет явных ссылок
      {:else}
       {#each certificate.ingresses as ingress (ingress)}
        <a href={`/c/${encodeURIComponent(clusterId)}/resources/ingresses/${encodeURIComponent(certificate.namespace)}/${encodeURIComponent(ingress)}`}>{ingress}</a>
       {/each}
      {/if}
     </dd></div>
    </dl>
   </li>
  {/each}
 </ul>
</section>

<style>
 .calendar{padding:clamp(16px,3vw,32px);width:100%;min-width:0;min-height:0;overflow:auto;box-sizing:border-box}
 h1{font-size:1.5rem;margin:0 0 6px} h2{font-size:1rem;margin:0;overflow-wrap:anywhere}
 .hint,dt{color:var(--text-muted);font-size:.85rem}.hint{margin:0 0 16px}
 .controls,.card-heading{display:flex;align-items:end;flex-wrap:wrap;gap:10px}.controls{margin-bottom:16px}
 .namespace-field{display:grid;gap:4px;min-width:0;max-width:100%}
 .namespace-field label{font-size:12px;font-weight:500;color:var(--text-muted)}
 .field-note{font-weight:400;color:var(--text-dim)}
 input,select,button,.card{border:1px solid var(--border);border-radius:var(--radius-sm,6px);background:var(--bg-card,var(--bg-surface));color:var(--text-bright,var(--text))}
 input,select,button{font:inherit;padding:7px 10px}select:focus,input:focus{outline:none;border-color:var(--focus-color);box-shadow:0 0 0 2px var(--focus-ring)}button:not(:disabled){cursor:pointer}button:disabled{opacity:.55}
 .ns-input,.ns-picker{width:min(240px,100%);min-width:0;box-sizing:border-box}
 .ns-picker{height:34px;padding:0 26px 0 10px;appearance:none;-webkit-appearance:none;background-color:var(--bg-card,var(--bg-surface));background-image:url('data:image/svg+xml;utf8,<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 5"><path d="M0 0l4 4 4-4z" fill="%2384848d"/></svg>');background-repeat:no-repeat;background-position:right 9px center;background-size:8px 5px;text-overflow:ellipsis;cursor:pointer}
 .ns-picker:hover{background-color:var(--bg-hover);border-color:var(--border-hover)}
 .certificates{display:grid;gap:10px;max-width:1000px;list-style:none;margin:0;padding:0}.card{padding:12px 14px}.card-heading{align-items:baseline;justify-content:space-between}
 .expiry{font-size:.8rem}.expiry[data-expiry='expired']{color:var(--status-error)}.expiry[data-expiry='soon']{color:var(--status-warn)}
 dl{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(145px,100%),1fr));gap:8px 14px;margin:12px 0 0}dd{margin:2px 0 0;overflow-wrap:anywhere}
 .ingresses dd{display:flex;flex-wrap:wrap;align-items:baseline;gap:4px 10px}
 .ingresses a{color:var(--link);font-family:var(--font-mono);font-size:12.5px;text-decoration:none}
 .ingresses a:hover,.ingresses a:focus-visible{text-decoration:underline;text-underline-offset:2px}
 .notice{font-size:.9rem}
</style>
