# Этап 5: контракт discovery и generic API

Статус: реализовано. Результаты и границы проверки приведены в [отчёте](api-discovery-check.md). Основной план: [nodus-api-discovery.md](../tmp/plans/nodus-api-discovery.md). Текущий canonical API из [api-v1.md](api-v1.md) сохраняется.

## DTO

```typescript
interface ResourceTarget { group: string; version: string; resource: string }
interface DiscoveredResource extends ResourceTarget {
  kind: string;
  namespaced: boolean;
  verbs: string[];
  canonicalResource?: ResourceKind;
}
interface DiscoveryFailure { group: string; version: string; code: string; message: string }
interface DiscoveryResponse {
  resources: DiscoveredResource[];
  fetchedAt: string;
  partial: boolean;
  failures: DiscoveryFailure[];
}
interface GenericMetadata {
  name: string;
  namespace?: string;
  uid?: string;
  resourceVersion?: string;
  creationTimestamp?: string;
  deletionTimestamp?: string;
  labels?: Record<string, string>;
  ownerReferences?: ObjectReference[];
}
interface GenericColumn {
  name: string;
  type: string;
  format?: string;
  description?: string;
  priority?: number;
}
interface GenericRow { metadata: GenericMetadata; cells: unknown[] }
interface GenericCollectionResponse {
  target: ResourceTarget;
  view: 'table' | 'metadata';
  columns: GenericColumn[];
  rows: GenericRow[];
  resourceVersion: string;
  continue?: string;
}
interface GenericMetadataObject {
  apiVersion: string;
  kind: string;
  metadata: GenericMetadata;
}
interface GenericDetailResponse { target: ResourceTarget; item: GenericMetadataObject }
```

В JSON group всегда настоящее имя, для core пустая строка. Только в URL `_core` обозначает пустую group. ResourceKind остаётся существующим union 17 canonical keys. В каталоге canonicalResource означает ссылку на существующий экран, не разрешение generic-чтения. Namespaced определяет scope без второй дублирующей строки scope.

## REST

Все маршруты под `/api/v1/clusters/:id`, ответы no-store, защита Host/Origin/session и стандартная форма ошибок сохраняются.

- `GET /discovery`, возвращает DiscoveryResponse. `?refresh=1` запрашивает ручное обновление с coalescing/minimum refresh interval. Никаких upstream mutations.
- `GET /api-resources/:group/:version/:resource?namespace=...&view=table|metadata&continue=...`, GenericCollectionResponse; view по умолчанию table. Page limit 500 на backend, произвольный client limit не принимается.
- `GET /api-resources/:group/:version/:resource/:namespace/:name`, GenericDetailResponse, только metadata.
- `GET /api-resources/:group/:version/:resource/:namespace/:name/yaml`, application/yaml, явное чтение полного неизвестного объекта. Текст не логируется и не попадает в фоновые stores/cache.

Namespaced list: `namespace=*` или отсутствие означает AllNamespaces. Cluster-scoped list: отсутствие либо `_cluster`; конкретный namespace отвергается. Namespaced detail требует конкретный namespace. Cluster detail использует `_cluster`.

`columns=[]`, `cells=[]` при metadata fallback. UI строит общие Name/Namespace/Age колонки из metadata, не из spec/status. Table строки имеют проверенную identity в metadata, независимо от текста ячейки Name. Колонки/cells Kubernetes недоверенные, не HTML/JS/JSONPath.

Стабильные ошибки:

- 400 INVALID_REQUEST: неверный target/scope/verb/view/path, subresource или generic запрос canonical GroupResource, включая core secrets любой версии.
- 401 UNAUTHORIZED / 403 FORBIDDEN: настоящая upstream ошибка, не заменяется fallback-успехом.
- 404 RESOURCE_TYPE_UNAVAILABLE: успешное актуальное discovery подтвердило отсутствие выбранной GVR.
- 503 RESOURCE_TYPE_UNAVAILABLE: выбранную group/version нельзя подтвердить из-за partial discovery failure. Сообщение не утверждает удаление типа.
- 404 NOT_FOUND: тип существует, объект не найден.
- 502 INVALID_UPSTREAM_RESPONSE: payload не соответствует ожидаемой форме/identity/GVK.
- 502 LIMIT_EXCEEDED: upstream ответ, каталог, число колонок, ячейка или YAML превышает установленный предел; данные не обрезаются молча.

Общие существующие TLS_ERROR/UNREACHABLE/INTERNAL остаются. Не отдавать raw transport/config errors.

## Discovery и resolver

ServerPreferredResources даёт один выбранный ресурсный descriptor на preferred GVR. Нет переключателя версий. Точная GVR фиксируется в URL; старый URL не перенаправляется молча в другую версию.

Каталог включает обычные ресурсы с list verb; get/watch доступны только при наличии соответствующего supported verb. Это не проверка RBAC. Никаких массовых permission probes и list ради sidebar counts.

Исключить resource names со slash и traversal-компонентами, endpoints без list, группы metrics.k8s.io/custom.metrics.k8s.io/external.metrics.k8s.io. Не использовать group/version/resource из запроса без подтверждения server-side descriptor.

Canonical exclusion сравнивает настоящий GroupResource, а не Kind или только строку plural. Все 17 известных GroupResource остаются только на старых API routes. Прямые generic REST/Table/YAML/WS запросы к ним отвергаются до resource upstream-запроса. Catalog может содержать canonical entries для навигации.

Cache in-memory на K8sClient/cluster generation: TTL 60s, refresh cycles не чаще одного за 5s, concurrent requests coalesced. На missing target один refresh, не цикл. Partial результаты сохраняют failures и не объявляются полными. При подтверждённом removal stale descriptor не используется. Client replacement отменяет stream и сбрасывает cache.

## Проекция и Table

Generic list/detail/watch допускает только GenericMetadataObject/GenericRow, без spec/status/annotations/managedFields. Даже upstream TableRow.Object с full Object проецируется вручную в whitelist metadata. Unstructured объект не передавать в старый NormalizeObject как будто type switch гарантирует redaction.

Table negotiation: `Accept: application/json;as=Table;g=meta.k8s.io;v=v1,application/json`, includeObject=Metadata. Обычный JSON list либо неподдерживаемый Table переводится в metadata fallback. При 406 допускается один обычный JSON GET с тем же scope/continue. 401/403/5xx не маскируются. Row identity отсутствует: metadata fallback, не угадывание ссылки. Повреждённый или неожиданный payload без безопасного fallback даёт INVALID_UPSTREAM_RESPONSE.

Pagination сохраняет collection RV и column schema; expiry/schema change допускает один restart полного snapshot. ResourceVersion opaque. Верхние границы: 10MiB upstream JSON/page, 64 columns, 64KiB/cell, 4MiB YAML, 5000 discovery descriptors. Выполнять limits до выдачи клиенту, не логировать body.

Никакой общей гарантии отсутствия чувствительных данных в custom Table cells или явно открытом YAML. Защита настоящего core Secret не заменяется эвристиками по именам полей неизвестного CRD.

## WebSocket

Новый subscribe:

```json
{"type":"subscribe","subscriptionId":"api-1","generation":1,"topic":"api-resources","clusterId":"id","target":{"group":"example.test","version":"v1","resource":"widgets"},"namespace":"apps","resourceVersion":"rv"}
```

Отписка остаётся прежней. Новый topic использует тот же socket, лимиты, writer, generation/cancel/resync. Canonical resources/logs messages не меняются. Generic response envelopes содержат обычные поля subscriptionId/generation/clusterId/resource/namespace и дополнительный target. Resource равен target.resource, идентичность включает полные group/version/resource, а не один plural.

`resource-event` payload остаётся `{eventType,object}`, но object это только GenericMetadataObject. BOOKMARK содержит только нужный RV. ERROR/ресинхронизация не должны публиковать raw объект. Все generic envelopes, включая ранние ошибки validation, несут target при корректной структуре входного сообщения.

Валидация структуры/canonical exclusion выполняется до открытия watcher; сетевой discovery/resolver выполняется в отменяемом subscription goroutine, не под session mutex и не блокируя reader loop. Ошибка разрешения одного generic target не обрывает другие подписки.

Table UI на событие инвалидирует snapshot и coalesces полный reload в пределах активного scope: один in-flight цикл, максимум один в секунду. Старые cells помечены как обновляющиеся. После согласованного list старый watch отменён, новый стартует от свежего RV. Повторные начальные события с теми же UID/RV не запускают новый цикл. 410/overflow/reconnect используют resync. Никакого background polling других типов.

## UI пути

`/c/:id/api`, каталог; `/c/:id/api/:group/:version/:resource`, таблица; тот же путь с `/:namespace/:name`, inspector metadata/YAML/Events. Один sidebar пункт. Известные canonical entries ведут в старые `/resources/...` routes. Никаких fake counts, YAML edit и actions управления.

Контракт не является результатом выполненной приёмки. После реализации результаты фиксируются отдельно в `docs/api-discovery-check.md`.
