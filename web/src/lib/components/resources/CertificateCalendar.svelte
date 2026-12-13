<script lang="ts">
 import { tick, untrack } from 'svelte';
 import { RefreshCw } from '@lucide/svelte';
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
 import { localeStore, tr } from '$lib/i18n';

 interface Props {
  clusterId: string;
  namespace: string;
  onNamespaceChange: (namespace: string) => void;
 }

 let { clusterId, namespace: namespaceProp, onNamespaceChange }: Props = $props();
 let loc = $derived($localeStore);
 const activeNamespace = $derived(resolveCertificateNamespace(namespaceProp));
 let namespaceDraft = $state(untrack(() => resolveCertificateNamespace(namespaceProp)));
 let namespaces = $state<string[]>([]);
 let namespacesForbidden = $state(false);
 let namespacesLoadError = $state(false);
 let manualMode = $state(false);
 let revision = $state(0);
 let calendar = $state<CertificateCalendar | null>(null);
 let rawRequestError = $state<unknown>(null);
 let requestError = $derived(rawRequestError ? calendarError(rawRequestError, loc) : '');
 let namespaceInvalid = $state(false);
 let namespaceError = $derived(namespaceInvalid ? tr(loc, 'Укажи один namespace в формате DNS-метки.', 'Specify a single valid DNS-label namespace.') : '');
 let loading = $state(false);
 let checkedAt = $state(0);
 let selectEl = $state<HTMLSelectElement | null>(null);
 let manualInputEl = $state<HTMLInputElement | null>(null);
 const dateFormat = $derived(new Intl.DateTimeFormat(loc === 'en' ? 'en-US' : 'ru-RU', { dateStyle: 'short', timeStyle: 'short', timeZone: 'UTC' }));
 const expiryLabel = $derived({
  expired: tr(loc, 'Истёк', 'Expired'),
  soon: tr(loc, 'До 30 дней', 'Within 30 days'),
  valid: tr(loc, 'Более 30 дней', 'Over 30 days'),
  unknown: tr(loc, 'Срок неизвестен', 'Unknown expiry')
 });
 const conditionLabel = $derived({
  True: tr(loc, 'Да', 'True'),
  False: tr(loc, 'Нет', 'False'),
  Unknown: tr(loc, 'Неизвестно', 'Unknown')
 });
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
  namespaceInvalid = false;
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
  rawRequestError = null;
  void getCertificateCalendar(id, ns, controller.signal).then((result) => {
   if (!controller.signal.aborted) {
    calendar = result;
    checkedAt = Date.now();
   }
  }).catch((error: unknown) => {
   if (!controller.signal.aborted) rawRequestError = error;
  }).finally(() => {
   if (!controller.signal.aborted) loading = false;
  });
  return () => controller.abort();
 });

 function commitNamespace(nextNamespace: string) {
  namespaceInvalid = false;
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
   namespaceInvalid = false;
   await tick();
   manualInputEl?.focus();
   return;
  }
  if (!isValidCertificateNamespace(value)) {
   namespaceInvalid = true;
   return;
  }
  commitNamespace(value);
 }

 async function switchToSelect() {
  manualMode = false;
  namespaceDraft = activeNamespace;
  namespaceInvalid = false;
  await tick();
  selectEl?.focus();
 }

 function submit(event: SubmitEvent) {
  event.preventDefault();
  const value = namespaceDraft.trim();
  if (!isValidCertificateNamespace(value)) {
   namespaceInvalid = true;
   return;
  }
  commitNamespace(value);
 }

 function conditionText(condition?: CertificateCondition) {
  if (!condition) return tr(loc, 'Нет данных', 'No data');
  const value = conditionLabel[condition.status];
  if (condition.observation === 'stale') return `${value} (${tr(loc, 'устарело', 'stale')})`;
  if (condition.observation === 'unknown') return `${value} (${tr(loc, 'актуальность неизвестна', 'status unknown')})`;
  return value;
 }
</script>

{#snippet timestamp(value: string | undefined, fallback: string)}
 {#if value && Number.isFinite(Date.parse(value))}
  <time datetime={value}>{dateFormat.format(new Date(value))}</time>
 {:else}
  <span class="muted">{fallback}</span>
 {/if}
{/snippet}

<section class="calendar" aria-labelledby="cert-title">
 <header class="page-header">
  <div class="page-header-row">
   <div class="page-title-wrap">
    <h1 id="cert-title" class="page-title">{tr(loc, 'TLS-сертификаты', 'TLS Certificates')}</h1>
    {#if calendar}<span class="page-count-badge">{rows.length}</span>{/if}
   </div>
   <form class="controls" onsubmit={submit}>
    <label for="cert-namespace">
     Namespace{#if namespacesForbidden}{' '}{tr(loc, '(список недоступен: 403)', '(list unavailable: 403)')}{/if}
    </label>
    {#if showManualInput}
     <input id="cert-namespace" class="ns-input" bind:this={manualInputEl} bind:value={namespaceDraft} maxlength="63" placeholder="default" required />
     <button class="hdr-btn" type="submit">{tr(loc, 'Показать', 'Show')}</button>
    {:else}
     <select id="cert-namespace" class="ns-select" bind:this={selectEl} value={activeNamespace} onchange={handleNamespaceSelect}>
      {#each selectOptions as item (item)}<option value={item}>{item}</option>{/each}
      <option value="__manual__">{tr(loc, 'Ввести вручную…', 'Enter manually…')}</option>
     </select>
    {/if}
    <button class="hdr-btn hdr-btn-quiet" type="button" onclick={() => revision++} disabled={loading}>
     <RefreshCw size={14} class={loading ? 'spinning' : ''} aria-hidden="true" />{tr(loc, 'Обновить', 'Refresh')}</button>
    {#if manualMode && !namespacesForbidden && !namespacesLoadError && namespaces.length > 0}
     <button class="hdr-btn hdr-btn-quiet" type="button" onclick={switchToSelect}>{tr(loc, 'К списку', 'Back to list')}</button>
    {/if}
   </form>
  </div>
  <p class="hint">{tr(loc, 'Сроки из cert-manager. Nodus не проверяет, какой сертификат отдаёт сайт.', 'Expiry dates from cert-manager. Nodus does not inspect live TLS endpoints.')}</p>
  {#if namespaceError}<p role="alert">{namespaceError}</p>{/if}
 </header>
 <div aria-live="polite">
  {#if loading}
   <p class="message">{tr(loc, `Загружаем сертификаты в ${activeNamespace}…`, `Loading certificates in ${activeNamespace}…`)}</p>
  {:else if requestError}
   <p class="message" role="alert">{requestError}</p>
  {:else if calendar}
   {#if calendar.ingressStatus !== 'complete'}
    <p class="message notice">{calendar.ingressStatus === 'forbidden' ? tr(loc, 'Недостаточно прав на чтение Ingress.', 'Insufficient permissions to read Ingresses.') : tr(loc, 'Не удалось получить полный список Ingress.', 'Failed to load full Ingress list.')} {tr(loc, 'Сроки сертификатов доступны.', 'Certificate expiry dates are still shown.')}</p>
   {/if}
   {#if rows.length === 0}
    <p class="message">{#if loc === 'en'}No cert-manager certificates found in namespace <code>{activeNamespace}</code>.{:else}В namespace <code>{activeNamespace}</code> нет сертификатов cert-manager.{/if}</p>
   {/if}
  {/if}
 </div>
 {#if rows.length}
  <div class="table-container">
   <table aria-label={tr(loc, `Сертификаты в ${activeNamespace} по сроку истечения`, `Certificates in ${activeNamespace} ordered by expiration`)}>
    <thead>
     <tr>
      <th scope="col">{tr(loc, 'Сертификат', 'Certificate')}</th>
      <th scope="col" aria-sort="ascending">{tr(loc, 'Истекает (UTC) ↑', 'Expires (UTC) ↑')}</th>
      <th scope="col">{tr(loc, 'Продление (UTC)', 'Renewal (UTC)')}</th>
      <th scope="col">Ready</th>
      <th scope="col">Issuing</th>
      <th scope="col">Ingress</th>
     </tr>
    </thead>
    <tbody>
     {#each rows as certificate (certificate.name)}
      {@const expiry = expiryState(certificate.notAfter, checkedAt)}
      <tr>
       <th scope="row">{certificate.name}</th>
       <td>
        <span class="mobile-label" aria-hidden="true">{tr(loc, 'Истекает (UTC)', 'Expires (UTC)')}</span>
        <div>
         {#if expiry !== 'unknown'}
          {@render timestamp(certificate.notAfter, tr(loc, 'Нет данных', 'No data'))}
         {/if}
         <div class="expiry-indicator" data-expiry={expiry}>{expiryLabel[expiry]}</div>
        </div>
       </td>
       <td>
        <span class="mobile-label" aria-hidden="true">{tr(loc, 'Продление (UTC)', 'Renewal (UTC)')}</span>
        {@render timestamp(certificate.renewalTime, tr(loc, 'Не указано', 'Not specified'))}
       </td>
       <td class:muted={!certificate.ready}>
        <span class="mobile-label" aria-hidden="true">Ready</span>
        <span>{conditionText(certificate.ready)}</span>
       </td>
       <td class:muted={!certificate.issuing}>
        <span class="mobile-label" aria-hidden="true">Issuing</span>
        <span>{conditionText(certificate.issuing)}</span>
       </td>
       <td>
        <span class="mobile-label" aria-hidden="true">Ingress</span>
        <div class="ingresses">
         {#if calendar?.ingressStatus !== 'complete'}{tr(loc, 'Не проверены', 'Unchecked')}
         {:else if certificate.ingresses.length === 0}{tr(loc, 'Нет явных ссылок', 'No explicit links')}
         {:else}
          {#each certificate.ingresses as ingress (ingress)}
           <a href={`/c/${encodeURIComponent(clusterId)}/resources/ingresses/${encodeURIComponent(certificate.namespace)}/${encodeURIComponent(ingress)}`}>{ingress}</a>
          {/each}
         {/if}
        </div>
       </td>
      </tr>
     {/each}
    </tbody>
   </table>
  </div>
 {/if}
</section>

<style>
 .calendar {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow: auto;
  font-size: 12px;
 }

 .controls {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  min-width: 0;
 }

 .controls label, .hint, .message, .muted, .ingresses, .mobile-label {
  color: var(--text-muted);
 }

 #cert-namespace {
  width: 176px;
  max-width: 100%;
  height: 28px;
  min-width: 0;
  font: 12px var(--font-mono);
 }

 .message { padding: 16px; }
 .notice { color: var(--status-warn); }
 [role="alert"] { color: var(--status-error); }

 table {
  width: 100%;
  border-spacing: 0;
  text-align: left;
  table-layout: fixed;
 }

 th, td {
  padding: var(--table-padding-y) 12px;
  border-bottom: 1px solid var(--border-subtle);
  overflow-wrap: anywhere;
  vertical-align: top;
 }

 thead th {
  position: sticky;
  top: 0;
  background: var(--bg-subtle);
  border-bottom-color: var(--border);
  color: var(--text-muted);
  font-weight: 500;
 }

 th:first-child { width: 23%; padding-left: 16px; }
 th:nth-child(2), th:nth-child(3) { width: 160px; }
 th:last-child { width: 20%; }
 tbody th { color: var(--text-bright); font-weight: 500; }
 tbody tr:hover { background: var(--bg-hover); }
 tbody th, time, code, a { font-family: var(--font-mono); }
 time { font-variant-numeric: tabular-nums; }
 .mobile-label { display: none; }

 .expiry-indicator { color: var(--text-muted); margin-top: 4px; }
 .expiry-indicator[data-expiry='expired'] { color: var(--status-error); }
 .expiry-indicator[data-expiry='soon'] { color: var(--status-warn); }
 .expiry-indicator[data-expiry='valid'] { color: var(--status-running); }

 .ingresses { display: grid; gap: 4px; }
 a { color: var(--link); text-decoration: none; }
 a:hover, a:focus-visible { text-decoration: underline; text-underline-offset: 2px; }

 @media (max-width: 1080px) {
  .table-container { min-height: 160px; }
  thead { position: absolute; clip-path: inset(50%); }
  tbody, tr { display: block; }
  tr { padding: 12px 16px; border-bottom: 1px solid var(--border); }
  tbody th:first-child { display: block; width: auto; padding: 0 0 8px; border: 0; }
  td {
   display: grid;
   grid-template-columns: 120px minmax(0, 1fr);
   padding: 4px 0;
   border: 0;
  }
  .mobile-label { display: block; }
 }

 @media (max-width: 768px) {
  #cert-namespace { flex: 1 1 120px; height: 40px; }
  .controls { width: 100%; }
 }
</style>
