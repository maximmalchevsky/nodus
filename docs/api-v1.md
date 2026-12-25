# API v1: read-only консоль Nodus

Контракт реализации утверждённого tmp/plans/nodus-readonly-console.md. Один origin, static SvelteKit + Go/Fiber. Расширение первого рабочего среза до 17 видов; наличие описания не означает завершённую реализацию, фактические проверки записываются отдельно. Это API приложения, не JS-store макетов.

## Владение

Backend Haiku: только cmd/, internal/ и Go tests. Существующие зависимости должны быть достаточны; go.mod/go.sum менять только при доказанной необходимости. Не редактировать web/, prototype/, Dockerfile, scripts/, документацию и планы.
Frontend Haiku: только web/ с package manifests/lockfile, Svelte/TS/CSS, static assets/licenses и tests. Не редактировать Go, internal/, Dockerfile, scripts/, контракт, prototype/ и планы. Продуктовых fake данных нет.
Координатор: контракт, интеграционные проверки, сборка/embed, Docker, инструкции, docs/verification.md и preview launch configuration. При несовместимости сообщить, контракт молча не менять. Агенты не используют общий Browser/preview; свои targeted tests допустимы.

## Общие правила

Base /api/v1. JSON camelCase. Все ответы с credentials/import/session no-store, общий API тоже предпочтительно no-store. Cookie nodus_session HttpOnly/SameSite=Strict/Path=/. Это техническая browser session, не пользовательский логин. HTTPS Secure cookie если приложение за HTTPS; localhost dev HTTP не требует Secure.

GET /api/v1/session устанавливает session cookie и возвращает {"csrfToken":"opaque"}. Frontend хранит токен только в памяти и отправляет X-CSRF-Token на POST/PUT/DELETE. Origin/Host/Fetch Metadata проверяются до выдачи session и обработки небезопасных запросов. WS проверяет допустимый Origin и session cookie. Никакого wildcard CORS. В dev Vite proxy /api -> loopback Go, origin allowlist явно настраивается; cookie/session не отправлять на чужие origins.

Error HTTP status соответствует причине:
{"error":{"code":"FORBIDDEN","message":"Недостаточно прав для чтения Pods","requestId":"opaque"}}
Коды: INVALID_REQUEST, INVALID_KUBECONFIG, UNSUPPORTED_AUTH, PATH_NOT_ALLOWED, INSECURE_TLS_CONFIRMATION_REQUIRED, IMPORT_EXPIRED, NOT_FOUND, UNAUTHORIZED, FORBIDDEN, TLS_ERROR, UNREACHABLE, LIMIT_EXCEEDED, RESOURCE_CHANGED, INTERNAL. RESOURCE_CHANGED означает HTTP409, когда объект изменился перед раскрытием Secret. Не передавать сырые transport/config errors с секретами. API404 всегда JSON, отсутствующий asset404 никогда не SPA HTML.

## Подключения и импорт

ClusterSummary:
{"id":"opaque","displayName":"Homelab","context":"context-name","server":"https://api.example.test:6443","source":"upload","insecureTLS":false,"status":"unknown"}
status: unknown/connected/unreachable/tls-error/unauthorized. Неполные RBAC права на конкретный вид не превращают подключение целиком в offline. Проверка версии не доказывает доступ к ресурсам. Не отправлять credentialsRef, токены, ключи или сырой kubeconfig.

- GET /api/v1/health ->200 {"status":"ok"}, допускается без session.
- GET /api/v1/ready ->200 {"status":"ready"} после готовности хранилища, иначе503.
- GET /api/v1/settings ->200 {"theme":"system","density":"comfortable"}; значения сохраняются в SQLite на volume.
- PUT /api/v1/settings: JSON {"theme":"system|light|dark","density":"comfortable|compact"} ->200 с фактическими сохранёнными значениями. X-CSRF-Token обязателен. Browser storage может быть только cache для первого отображения, API остаётся источником настроек после bootstrap.
- GET /api/v1/clusters ->200 {"items":[ClusterSummary]}.
- GET /api/v1/clusters/:id ->200 {"cluster":ClusterSummary}.
- DELETE /api/v1/clusters/:id ->204, удаляет только локальную запись и managed credentials, отменяет её streams, не меняет Kubernetes.
- GET /api/v1/mounts ->200 {"items":[{"id":"configured-id","label":"Подключённая конфигурация"}]}. Пути задаются серверной конфигурацией, не произвольным вводом в UI.
- POST /api/v1/imports/upload: raw body выбранного File, Content-Type application/yaml (допустим application/octet-stream), до2MiB, X-CSRF-Token. Никаких серверных file references из upload. Возвращает201 ImportPreview.
- POST /api/v1/imports/mount: JSON {"mountId":"configured-id"}, возвращает201 ImportPreview.
- POST /api/v1/imports/:id/commit: JSON {"context":"selected","displayName":"Homelab","confirmInsecureTLS":false}; возвращает201 {"cluster":ClusterSummary}. Подтверждение TLS привязано к выбранному context/security configuration, не глобально.

ImportPreview:
{"id":"ephemeral-import-id","expiresAt":"RFC3339","contexts":[{"name":"context-name","server":"https://api.example.test:6443","authType":"token","insecureTLS":false,"supported":true,"reason":""}]}
authType token/certificate/unsupported. Неподдерживаемый context можно показать с объяснением и запретом выбора; не использовать его transport. Перед commit повторно валидировать выбранный context. Запрет exec/auth-provider/basic auth/tokenFile и неявного default/in-cluster config. Никаких plugin imports. Импортированный snapshot содержит только выбранное подключение и необходимые данные, не весь исходный набор contexts.

Mount CA/cert/key references только в явно разрешённом RO root через traversal-resistant API, не через prefix-проверку. Неподдерживаемые конструкции получают понятную ошибку, не fallback. Сохранять подключение допустимо и при недоступности удалённого API; отсутствие сети не должно терять введённую конфигурацию. Настройки/просмотр подключения в первом срезе read-only, изменение credentials отдельным последующим решением.

## Ресурсы

Строгий allowlist из 17 канонических resource keys:

| key | apiVersion | kind | scope |
|---|---|---|---|
| nodes | v1 | Node | Cluster |
| namespaces | v1 | Namespace | Cluster |
| persistentvolumes | v1 | PersistentVolume | Cluster |
| pods | v1 | Pod | Namespaced |
| events | v1 | Event | Namespaced |
| services | v1 | Service | Namespaced |
| configmaps | v1 | ConfigMap | Namespaced |
| secrets | v1 | Secret | Namespaced |
| persistentvolumeclaims | v1 | PersistentVolumeClaim | Namespaced |
| deployments | apps/v1 | Deployment | Namespaced |
| replicasets | apps/v1 | ReplicaSet | Namespaced |
| statefulsets | apps/v1 | StatefulSet | Namespaced |
| daemonsets | apps/v1 | DaemonSet | Namespaced |
| jobs | batch/v1 | Job | Namespaced |
| cronjobs | batch/v1 | CronJob | Namespaced |
| ingresses | networking.k8s.io/v1 | Ingress | Namespaced |
| networkpolicies | networking.k8s.io/v1 | NetworkPolicy | Namespaced |

RawResource это Kubernetes JSON object с правильным apiVersion/kind/metadata и полями именно этого вида. Например, Service имеет spec, ConfigMap имеет data, Event имеет involvedObject, message и reason. Не подменять все виды форматом Pod и не добавлять вымышленные status/сводки. managedFields можно удалить при публичной проекции. Secret является специальной безопасной проекцией ниже. Никакого arbitrary proxy, custom GVR или API discovery для пользовательского URL.

- GET /api/v1/clusters/:id/resources/:resource?namespace=apps&continue=opaque ->200 {"items":[RawResource],"resourceVersion":"rv","continue":""}. Server page limit500, клиент получает все страницы одного согласованного snapshot до watch.
- Для namespaced list namespace=* либо отсутствие параметра означает все namespaces. Конкретное имя ограничивает scope. Для cluster-scoped list допустим namespace=_cluster либо отсутствие параметра; конкретный namespace отвергается400.
- GET /api/v1/clusters/:id/resources/:resource/:namespace/:name ->200 {"item":RawResource}. Cluster-scoped namespace=_cluster; для namespaced get требуется конкретный namespace, не * или _cluster.
- GET /api/v1/clusters/:id/resources/:resource/:namespace/:name/yaml ->200 Content-Type application/yaml. Для обычных видов честный YAML объекта, а для Secrets явно неполная безопасная проекция.

Unknown kind, неверный scope и некорректный идентификатор запроса ->400 INVALID_REQUEST до Kubernetes-запроса. Пустой доступный list не равен403. RBAC403 одного вида не блокирует остальные. Запрет Namespace list/AllNamespaces оставляет ручной ввод namespace. Node/Namespace/PV details не требуют чтения Pods. Events связываются по involvedObject.uid, либо точным kind/namespace/name, не подстроке имени.

Не логировать raw objects. Обычные manifests, ConfigMaps, labels и logs могут содержать чувствительные workload-данные, тотальная redaction не заявляется.

### Secret view и раскрытие одного ключа

List/detail/resource-event Secret имеют форму:

```json
{"apiVersion":"v1","kind":"Secret","metadata":{"name":"example","namespace":"apps","uid":"uid","resourceVersion":"rv","creationTimestamp":"RFC3339","labels":{},"ownerReferences":[]},"type":"Opaque","immutable":false,"dataKeys":["password","username"],"redacted":true}
```

Whitelist metadata: name, namespace, uid, resourceVersion, creationTimestamp, deletionTimestamp, generation, labels, ownerReferences; отсутствующие необязательные поля можно опускать. Все annotations и managedFields исключаются, в том числе last-applied-configuration. dataKeys содержит только отсортированные имена ключей из Data/StringData; поля data/stringData и их значения отсутствуют. Никакого возврата base64 в качестве якобы безопасной маски. Bookmark содержит только необходимые публичные метаданные и RV.

Secret YAML начинается комментарием о скрытых значениях и неполноте; оставляет стандартные apiVersion/kind/безопасные metadata/type/immutable без data/stringData. Имена ключей могут быть комментариями. Служебные dataKeys/redacted не выдаются за поля Kubernetes-манифеста.

- POST /api/v1/clusters/:id/resources/secrets/:namespace/:name/reveal
- Body: {"key":"password","uid":"expected-uid","resourceVersion":"expected-rv","confirm":true}.
- Требуются session cookie, разрешённый Origin и X-CSRF-Token. Нет автоматического раскрытия при открытии страницы; UI запрашивает явное подтверждение выбранного ключа.
- Upstream только GET Secret. Проверяются UID/RV свежего объекта. Неполное подтверждение/поля ->400 INVALID_REQUEST; несовпадение UID/RV ->409 RESOURCE_CHANGED; объект/ключ отсутствует ->404 NOT_FOUND; RBAC ->401/403. Сообщения ошибок не содержат значений.
- Success200: {"key":"password","uid":"uid","resourceVersion":"rv","encoding":"base64","value":"c2FtcGxl"}. Только один выбранный ключ. Base64 сохраняет бинарные данные без искажения, это не шифрование.
- Cache-Control:no-store, Pragma:no-cache. Не логировать request/response payload, не включать значения в WS или errors. Нет endpoint для получения полного несокращённого Secret/YAML.

Frontend хранит раскрытый ключ только в состоянии viewer-компонента. Не stores/LRU/localStorage/sessionStorage/IndexedDB. Abort и generation guard предотвращают запоздалое отображение после смены scope. Очистка при смене вкладки, объекта, RV/UID, кластера, закрытии и через30сек. UTF-8 декодируется строго, бинарное значение показывается явно как base64; вывод только как текст. Это UI-защита от случайного раскрытия, не авторизация владельца компьютера и не запрет просмотра ответа в DevTools.

## WebSocket

GET /api/v1/ws, один socket на UI tab/page. Session cookie и разрешённый Origin обязательны. Клиент reconnect -> REST resync -> новые subscriptions. request generation это целое число клиента, увеличиваемое при смене scope; backend отражает его во всех сообщениях. subscriptionId уникален в socket. Повтор одного id без unsubscribe отвергать.

Подписка ресурсов:
{"type":"subscribe","subscriptionId":"s1","generation":1,"topic":"resources","clusterId":"id","resource":"pods","namespace":"apps","resourceVersion":"rv"}
Подписка логов:
{"type":"subscribe","subscriptionId":"s2","generation":1,"topic":"logs","clusterId":"id","resource":"pods","namespace":"apps","name":"pod-name","uid":"pod-uid","container":"api","follow":true,"tailLines":200,"timestamps":true}
Отписка:
{"type":"unsubscribe","subscriptionId":"s2"}

Общая server envelope:
{"type":"subscribed","subscriptionId":"s1","generation":1,"clusterId":"id","resource":"pods","namespace":"apps"}
Все сообщения конкретной подписки включают subscriptionId/generation/clusterId/resource/namespace. Типы:
- subscribed: подписка принята;
- resource-event: payload {"eventType":"ADDED|MODIFIED|DELETED|BOOKMARK","object":RawResource};
- resync-required: payload {"reason":"expired|disconnected|overflow"}; прекращает старый watch, UI повторяет REST list;
- log-lines: payload {"lines":["timestamp message"]};
- log-gap: payload {"droppedLines":5,"reason":"overflow"};
- log-end: payload {"reason":"eof"}, нормальное завершение upstream log reader после доставки всех последних строк; UI не должен продолжать показывать «поток активен» после EOF;
- error: error {"code":"FORBIDDEN","message":"...","requestId":"..."}.

При ошибке подписки остальные могут продолжать работу. Transport закрытие/credential generation change отменяет её watcher/reader. При uid mismatch не переходить молча на другой Pod. Один WS writer, context cancellation, ограниченные очереди, heartbeat. Не сохранять Fiber context после handler. Входящий frame64KiB, до8 subscriptions; лимиты настраиваемы. Resource events не терять молча: overflow -> resync. Логи могут пропускаться только с явным gap.

Каждая WebSocket-подписка на логи читает текущий вывод одного контейнера Pod. При переданном UID сервер сверяет его до открытия потока и ещё раз перед передачей строк. Доступность определяется состоянием выбранного обычного или init-контейнера. Для уже запущенного или завершённого init-контейнера фаза Pending сама по себе не мешает чтению. Для waiting или неподтверждённого запуска интерфейс показывает, почему логов сейчас нет. Предыдущие логи выполняются отдельным GET, см. раздел «Телеметрия». Начальный tail — 200 строк, буфер — до 2000 строк и 2 МиБ, отдельная строка — до 64 КиБ. При восстановлении подключения tailLines=0, возможный пропуск отмечается в UI.

Вкладка логов Deployment использует до четырёх подписок из общего лимита восьми на WebSocket-сессию. Пользователь выбирает Pod и контейнер по цепочке владения Deployment → ReplicaSet → Pod. Строки разных источников показываются в порядке получения. Пауза замораживает показ строк, а новые данные продолжают поступать в ограниченный буфер. При уходе со вкладки подписки закрываются. В карточке Pod локальный кеш хранится в ограниченном LRU. Возврат с кешем запрашивает tailLines=0 и сообщает о паузе в чтении, а очистка кеша не запрашивает прежний tail.

## Этап 5: discovery и generic ресурсы

Расширение описано в [отдельном контракте discovery](api-discovery-contract.md) по [плану этапа 5](../tmp/plans/nodus-api-discovery.md). Наличие контракта не означает завершённую реализацию или приёмку. Старые 17 canonical endpoints, их allowlist и Secret projection/reveal сохраняются; новые generic маршруты не могут обходить их ограничения.

## Телеметрия

Семь GET-маршрутов под `/api/v1/clusters/:id/telemetry`. Все ответы `no-store`. Для одиночных выборок (включая историю) `uid` обязателен и должен соответствовать открытому ресурсу; перед успешной отдачей сервер подтверждает его повторно. Batch-эндпоинты `/nodes` и `/pods` отдают актуальные списки метрик без шторма запросов на каждую строку таблицы, а UI сверяет UID и `timestamp >= creationTimestamp` при отображении и сортировке.

- `/nodes` и `/pods?namespace=…` возвращают пакетные снимки CPU и памяти из `metrics.k8s.io/v1beta1` в формате `{available,items:[{name,namespace?,uid?,timestamp,window,usage,partial?,measuredContainers?}]}`. При неполной выборке сервер ставит `partial: true`. Если у одного из измеренных контейнеров нет значения CPU или памяти, сервер опускает соответствующий итог Pod и сохраняет вторую метрику при наличии всех её значений. В `measuredContainers` перечислены имена контейнеров из выборки Pod. Если в ней отсутствует обычный контейнер из `spec.containers`, таблица и обзор помечают оба итога как неполные.
- `/nodes/:name?uid=…` и `/pods/:namespace/:name?uid=…`: `{timestamp,window,usage,containers?,partial}`. Значения `usage.cpu` и `usage.memory` содержат `{value,percent?}`. Единицы: ядра и МиБ. Отсутствие поля означает отсутствие измерения, а `value:0` означает измеренный ноль. `percent` для Node относительно allocatable, для контейнера относительно положительного limit; общий процент Pod не вычисляется. `partial` отличает неполную выборку. Источник: `metrics.k8s.io/v1beta1`, не generic proxy. Ошибки различают `METRICS_API_MISSING`, `METRICS_SAMPLE_MISSING`, `METRICS_UNAVAILABLE`, `INVALID_METRICS`, RBAC и смену UID.
- `/nodes/:name/history?uid=…&range=1h|6h|24h` и `/pods/:namespace/:name/history?uid=…&range=1h|6h|24h` запрашивают опциональную историю CPU и памяти из Prometheus через прокси выбранного API-сервера без зависимости от `metrics.k8s.io/v1beta1`. Клиент не передаёт PromQL или URL прокси. Ответ имеет вид `{source:"prometheus",range,start,end,step,points:[{time,cpu?,memory?}],partial}`.
  - Допустимые `range` и шаг — `1h` (`30` с / `30000` мс), `6h` (`180` с / `180000` мс), `24h` (`600` с / `600000` мс). Поля `start`, `end` и `time` передаются в миллисекундах Unix epoch (`start` и `end` задают полный запрошенный интервал), `step` задаёт длительность шага в миллисекундах, `cpu` — в ядрах, `memory` — в МиБ.
  - Точки отсортированы по `time`, а пропуски интервалов и отсутствующие поля не заполняются нулями. Начало выборки ограничивается снизу `creationTimestamp + 5m` с округлением вверх до шага. Если эта граница позже `end`, возвращается `points: []` и `partial: false`. В остальных случаях пустой `points` также означает отсутствие данных, а `partial: true` выставляется при отсутствии серии CPU или памяти либо наличии `warnings` от Prometheus.
  - При выключенном Prometheus поле `prometheus` в `GET /api/v1/capabilities` отсутствует, а оба маршрута возвращают `403 FORBIDDEN`. Синтаксически некорректные `uid`, `range` или цель дают `400 INVALID_REQUEST`. Несовпадение синтаксически корректного `uid` или смена `creationTimestamp` между проверками возвращают `409 RESOURCE_CHANGED`. Ошибки прокси и формата дают `UNAUTHORIZED`, `FORBIDDEN`, `LIMIT_EXCEEDED`, `PROMETHEUS_UNAVAILABLE` или `INVALID_METRICS`. Подключение через `--prometheus-service`, права и фикстура описаны в [README](../README.md#история-cpu-и-памяти-из-prometheus-опционально).
- `/pods/:namespace/:name/previous-logs?uid=…&container=…&tailLines=500`: `{text,truncated}`. Разрешены 200, 500, 1000 строк; по умолчанию 500. Только выбранный обычный или init-контейнер, `previous=true`, без follow, максимум 512 КиБ исходного текста. `PREVIOUS_LOGS_MISSING` отличается от успешного пустого снимка. Нет подстановки текущих логов и кеша на диске.

См. [локальную приёмку этапа 7](resource-telemetry-check.md).

## Поиск по логам в Loki

Опциональный маршрут `POST /api/v1/clusters/:id/logs/search` обращается к внешнему архиву логов через прокси выбранного API-сервера (модель single-tenant на кластер). Требуются действующая сессия браузера, разрешённый Origin и `X-CSRF-Token`. Локального архива логов нет, поисковый текст и результаты не сохраняются.

- Тело запроса содержит `{namespace,pod?,container?,text?,range,limit}`. Требуется ровно один допустимый namespace без `*`. Поля `pod` и `container` принимают необязательные точные имена. Поле `text` задаёт буквальную регистрозависимую подстроку до `256` байт UTF-8 без управляющих символов и никогда не интерпретируется как LogQL. Допустимые `range` — `15m`, `1h`, `6h`, `24h`, допустимые `limit` — `100`, `200`, `500`.
- Перед обращением к Loki сервер выполняет непостоянный `POST /apis/authorization.k8s.io/v1/selfsubjectaccessreviews` для проверки `get` на `pods/log` в core-группе по всему указанному namespace без имени Pod. При отказе или ошибке Loki не вызывается (fail closed).
- К Loki выполняется только `GET` к `/api/v1/namespaces/<ns>/services/<svc>:<port>/proxy/loki/api/v1/query_range` с `direction=backward`, `limit=N+1` и границами `start`, `end` в наносекундах с выравниванием по миллисекундам. Выражение LogQL собирается на сервере через `strconv.Quote` без пробелов между селекторами `namespace`, `pod`, `container` и с необязательным фильтром ` |= "..."`.
- Ответ имеет вид `{source:"loki",start,end,truncated,entries:[{time,pod,container,line}]}` с `no-store`. Поля `start`, `end` и `time` передаются целыми миллисекундами Unix epoch в полуинтервале `[start, end)`. Записи отсортированы от новых к старым, при отсутствии совпадений возвращается пустой массив `[]`. Поисковый текст может быть виден в журналах API-сервера и прокси Loki.
- При выключенном Loki ключ `loki` отсутствует в `GET /api/v1/capabilities`, а маршрут возвращает `403 FORBIDDEN`. Отказ проверки прав также возвращает `403 FORBIDDEN`. Некорректный запрос даёт `400 INVALID_REQUEST`, ограничение частоты — `429 LIMIT_EXCEEDED`, ошибки доступа к Loki и формата ответа — `502 LOKI_UNAVAILABLE` или `502 INVALID_LOGS`. Настройка флага `--loki-service`, требования к меткам и фикстура описаны в [README](../README.md#поиск-по-внешнему-архиву-логов-в-loki-опционально).

## Планирование ёмкости

Встроенный read-only маршрут `GET /api/v1/clusters/:id/capacity` доступен по умолчанию и возвращает снимок всего кластера без параметра namespace (параметр `namespace` отклоняется `400 INVALID_REQUEST`). Для работы не требуются Prometheus или `metrics-server`, ответ возвращается с `no-store`.

- Ответ имеет вид `{asOf,metrics,nodes,namespaces,unassigned}`. Поле `asOf` содержит время Unix в миллисекундах, массивы `nodes` и `namespaces` всегда присутствуют и не бывают `null`. Поле `metrics` принимает значения `available`, `partial`, `unavailable` или `forbidden`.
- Общий формат группы `Group` равен `{pods,cpu,memory}`, где `Budget` равен `{requests,limits,missingRequests,missingLimits}`. Единицы измерения — ядра CPU и МиБ памяти. Расчёт эффективных заявленных ресурсов выполняется по admitted spec через `k8s.io/component-helpers` `v0.36.2` и учитывает sidecar-контейнеры, init-контейнеры, ресурсы уровня Pod и `overhead`. Статус in-place resize не учитывается, а расчёт не гарантирует планирование Pods. Счётчики `missingRequests` и `missingLimits` считают Pods, у которых хотя бы один обычный или init-контейнер не задаёт соответствующий ресурс без переопределения на уровне Pod. Сумма `limits` отражает только объявленные эффективные лимиты и может быть неполной.
- Строки `nodes` содержат `Group` плюс `{name,ready,unschedulable}`, а в `cpu` и `memory` могут присутствовать `allocatable` и фактический `usage` из `metrics.k8s.io/v1beta1`. Поле `usage` опускается при отсутствии, некорректности или устаревании замера старше `2` минут и не подменяет измеренный `0`. Подписанный запас (`allocatable - requests`) вычисляется в интерфейсе только по заявленным `requests`.
- Строки `nodes` считают только назначенные незавершённые Pods, включая назначенные `Pending` и удаляющиеся. Группа `unassigned` включает все незавершённые Pods без совпадающего текущего узла, в том числе неназначенные. Строки `namespaces` содержат `Group` и `name` и учитывают все незавершённые Pods, включая неназначенные. Имена, UID и метки Pods в ответ не попадают.
- Пределы снимка составляют `5000` Nodes, `50000` Pods (включая завершённые), `200` страниц на список и тайм-аут `20` секунд. Ошибка чтения инвентаря или превышение лимита возвращает ошибку без частичного инвентаря, а устаревший `continue` даёт `410 RESOURCE_CHANGED`.
- Требуются права Kubernetes `list` на `nodes` и `list` на `pods` во всех namespace, чтение `metrics.k8s.io/v1beta1` необязательно. Проверка на фикстуре `--capacity-scenarios` описана в [README](../README.md#планирование-ёмкости-capacity).

## Доступ (NetworkPolicy и RBAC)

Встроенный read-only маршрут `GET /api/v1/clusters/:id/access?namespace=apps` возвращает обзор объявленных `NetworkPolicy` и привязок RBAC для одного конкретного DNS-1123 namespace (без `*`). Ответ отдаётся с `no-store`.

- Параметр `namespace` обязателен в единственном экземпляре. Отсутствующее, пустое, некорректное или повторяющееся значение (`?namespace=apps&namespace=default` либо `?namespace=apps&namespace=apps`) возвращает `400 INVALID_REQUEST` без обращения к Kubernetes.
- В интерфейсе раздел «Доступ и политики» открывается из карточки Pod, из действий выбранного Pod на экране «Топология» и через палитру команд `Cmd/Ctrl+K` по запросу `RBAC`. Прямой ссылкой `/c/{id}/access?ns=apps&pod=web-frontend-7f98d` удобно делиться для перехода к конкретному Pod.
- Ответ имеет вид `{namespace,asOf,pods,policies,bindings,sources}`, где `asOf` указано в миллисекундах Unix epoch, а все коллекции всегда являются массивами. Поле `sources` содержит статусы `ok`, `forbidden`, `unavailable` или `limit` для `policies`, `roleBindings`, `clusterRoleBindings`, `roles` и `clusterRoles`.
- Список `pods` обязателен и включает только незавершённые Pods (при отсутствии права `list` на `pods` возвращается `403`). Каждый элемент `{name,serviceAccount,hostNetwork,ingress,egress}` содержит отсортированные имена политик, выбирающих Pod по соответствующему направлению (с учётом `policyTypes` по умолчанию `Ingress` и `Egress` при непустых правилах `egress`).
- Каждый элемент `policies` имеет вид `{name,selector,types,ingress,egress}`, а правило `Rule` — `{peers,ports}` с краткими селекторами и портами (например `TCP/443`). Пустой `peers` или `ports` означает любой источник или порт, пустой список правил в выбранном направлении означает отсутствие разрешений от этой политики, а не абсолютный запрет. Недоступный источник означает неизвестное состояние, а не отсутствие изоляции.
- В `bindings` попадают только `RoleBinding` и `ClusterRoleBinding`, затрагивающие `ServiceAccount` перечисленных Pods (прямая ссылка, `system:serviceaccount:ns:name` и стандартные группы `authenticated` или `serviceaccounts`). Поле `rules` содержит объявленные `PolicyRule` с сохранением пустой группы `""` и `*`. `RoleBinding` действует только в целевом namespace даже при ссылке на `ClusterRole` и не передаёт `nonResourceURLs`. При недоступности ролей привязка остаётся в ответе с `resolved: false` и `rules: []`.
- Общий бюджет снимка составляет `20` секунд, до `5000` просмотренных Pods (включая завершённые, максимум `100` страниц по `500`) и до `8 MiB` оценочного размера JSON-ответа. Превышение любого из этих общих пределов возвращает `502 LIMIT_EXCEEDED` без частичного снимка, а повтор имени Pod между страницами возвращает `409 RESOURCE_CHANGED`.
- Отдельные лимиты необязательных источников (политики, привязки, роли, правила или суммарные развёрнутые разрешения) не срывают весь ответ. Такой источник получает статус `limit`, его неполные данные не выдаются, а при `limit` на `roles` или `clusterRoles` привязки остаются в ответе с `resolved: false` и `rules: []`.
- Для полного обзора нужны права Kubernetes `list` на `pods`, `networkpolicies` (`networking.k8s.io`), `rolebindings`, `roles`, `clusterrolebindings` и `clusterroles` (`rbac.authorization.k8s.io`). Каждый необязательный источник проверяется отдельно, поэтому сбой одного из них не скрывает остальные. Снимок отражает только объявленную конфигурацию и не доказывает фактическую связность CNI, изоляцию при `hostNetwork` или эффективные права Kubernetes. Использование и фикстура `--access-scenarios` описаны в [README](../README.md#обзор-networkpolicy-и-rbac).

## Несколько кластеров (Fleet)

Встроенные read-only маршруты для страницы `/fleet` обслуживают сводку по выбранному подключению и безопасную проекцию одного `Deployment` для сравнения двух сторон. Оба обработчика ограничены тайм-аутом `20` секунд.

- `GET /api/v1/clusters/:id/fleet` возвращает `{asOf,sources,items}`, где `asOf` указано в миллисекундах Unix epoch, а `sources` содержит статусы `ok`, `forbidden`, `unavailable` или `limit` для `nodes`, `pods`, `deployments` и `services`.
- Каждый элемент `items` имеет вид `{kind,namespace,name,status}` без утечки `spec` и лишних метаданных. Для `nodes` поле `namespace` пустое и `status` принимает `Ready`, `NotReady` или `Unknown`. Для `pods` возвращается фаза, для `deployments` — `available/desired` (например `1/2`), для `services` — тип сервиса.
- Лимиты обхода составляют до `100` страниц по `500` объектов на источник (`2000` Nodes, `5000` Pods, `2000` Deployments, `2000` Services). Каждый источник проверяется отдельно, поэтому отказ (`403`), недоступность или превышение лимита в одном источнике не скрывает остальные.
- `GET /api/v1/clusters/:id/fleet/deployments/:namespace/:name` проверяет `namespace` (DNS-1123 label) и `name` (DNS-1123 subdomain, некорректные значения дают `400 INVALID_REQUEST`) и возвращает `{namespace,name,fields}` с не более чем `512` разрешёнными плоскими строковыми полями (при превышении возвращается `502 LIMIT_EXCEEDED`).
- В проекцию `fields` входят только `replicas`, `strategy` (`maxUnavailable`, `maxSurge`), а также для `containers` и `initContainers` — очищенный `image`, `ports`, `requests.*`, `limits.*` и параметры `probes.liveness|readiness|startup` (`handler`, `port`, тайминги без путей HTTP-запросов, команд `exec` и заголовков). Сырой YAML и секретные поля не возвращаются.
- Для сводки нужны права Kubernetes `list` на `nodes`, `pods`, `deployments` и `services`. Для сравнения достаточно права `get` на выбранные `deployments` в их namespace, поэтому ввод вручную работает даже при `403` на список. Сценарий `--fleet-variant` описан в [README](../README.md#несколько-кластеров-fleet).

## Диагностика инцидентов

Встроенный read-only маршрут `GET /api/v1/clusters/:id/incidents?namespace=apps` возвращает сводку активных инцидентов с заголовком `no-store`. Если `namespace` опущен или равен `*`, проверяются все доступные namespace.

- Ответ имеет вид `{asOf,namespace,sources,nodeTaints,groups}`, где `asOf` указано в миллисекундах Unix epoch, `namespace` равно запрошенному имени или `*`, а все коллекции всегда являются массивами. Поле `sources` содержит статусы `ok`, `forbidden`, `unavailable` или `limit` для `pods`, `replicaSets`, `deployments`, `jobs`, `pvcs`, `events`, `nodes` и `storageClasses`.
- Поле `nodeTaints` содержит компактные строки наблюдаемых ограничений узлов (например `node-worker-1: env=prod:NoSchedule`). Пустой массив при `sources.nodes = ok` означает отсутствие найденных `taint`.
- Каждый элемент `groups` имеет вид `{id,namespace,ownerKind,ownerName,ownerResolved,severity,members}`. Поле `id` — устойчивый непрозрачный ключ из `32` строчных hex-символов (первые `16` байт SHA-256 от `namespace`, вида, имени и ключа владельца с UID) только для идентификации в UI без раскрытия сырого UID. Поле `ownerResolved` равно `true`, если живой объект-владелец из списка подтверждён по тому же UID (для самого объекта тоже `true`), `ownerKind` задаётся в единственном числе (например `Deployment` или сам `Pod`), а `severity` принимает `error`, `warning` или `info`.
- Каждый элемент `members` имеет вид `{kind,name,status,reason,images,events,scheduling?}` для `Pod`, `Deployment`, `Job` и `PersistentVolumeClaim`. Поле `events` содержит не более `5` последних сводок `{reason,type,count,at}` по точному совпадению UID (время в миллисекундах Unix epoch или `0`, если неизвестно).
- Поле `scheduling` возвращается только для неразмещённых `Pod` и включает `{message,requests,nodeSelector,tolerations,affinity,claims}`. Поле `message` ограничено коротким пояснением планировщика для отображения в UI, остальные поля содержат компактные наблюдаемые факты.
- Свободный текст событий, логи, команды, заголовки, переменные окружения, аннотации и секреты в отчёт не попадают. `Pending` PVC с режимом `WaitForFirstConsumer` без явной ошибки исключается из проблем, а неизвестный режим привязки или обычный `Pending` помечаются как справочные.
- Для полного отчёта нужны права Kubernetes `list` на `pods`, `replicasets`, `deployments`, `jobs`, `persistentvolumeclaims`, `events`, `nodes` и `storageclasses`. Каждый источник проверяется отдельно. Использование и фикстура `--incident-scenarios` описаны в [README](../README.md#диагностика-инцидентов).

## Связи хранилища (Storage)

Встроенный read-only маршрут `GET /api/v1/clusters/:id/storage?namespace=apps` возвращает связи видимых `PVC` с заголовком `no-store`. Если `namespace` опущен или равен `*`, запрашиваются все доступные namespace.

- Ответ имеет вид `{asOf,namespace,sources,claims}`, где `asOf` указано в миллисекундах Unix epoch, а все коллекции всегда являются массивами (отсутствующие строковые поля равны `""`). Поле `sources` содержит статусы `ok`, `forbidden`, `unavailable` или `limit` для `pvcs`, `pvs`, `storageClasses`, `pods` и `events`.
- На каждый видимый `PVC` возвращается одна строка `{namespace,name,phase,requested,capacity,accessModes,storageClassName,storageClass?,volumeName,volume?,binding,waitingForConsumer,consumers,events}` без межпространственного каталога лишних `PV`.
- Поле `binding` принимает `verified`, `unverified`, `mismatch`, `missing`, `unbound` или `unknown`. Статус `verified` ставится только при взаимном совпадении `volumeName` и `claimRef` (`namespace`, `name` и `UID`). При нечитаемом источнике возвращается `unknown`, а не ложное отсутствие объекта.
- Поле `events` на `PVC`, `PV` и `Pod` содержит до `5` последних сводок `{reason,type,count,at}` по точному совпадению `kind` и `UID` (время в миллисекундах Unix epoch или `0`, если неизвестно). Сырой текст сообщений, `env`, аннотации и UID в ответ не включаются.
- События `FailedMount` и `FailedAttachVolume` относятся ко всему `Pod` и не доказывают проблему именно с этим `PVC`. Поле `waitingForConsumer` отмечает ожидание потребителя у `Pending` `PVC` с `WaitForFirstConsumer`.
- Для полной картины нужны права Kubernetes `list` на `persistentvolumeclaims`, `persistentvolumes`, `storageclasses`, `pods` и `events`. Использование и фикстура `--storage-scenarios` описаны в [README](../README.md#связи-хранилища-storageclass-pv-pvc-pod).

## Бюджет, использование и расписания

Все три встроенных read-only маршрута требуют ровно один конкретный DNS-1123 `namespace` (без `*`) и отдают ответ с `no-store`. Общие поля имеют вид `{namespace,asOf,sources,...}`, где `asOf` указано в миллисекундах Unix epoch, отсутствующие строки равны `""`, неизвестные времена равны `0`, все коллекции всегда являются массивами, а статусы источников принимают `ok`, `forbidden`, `unavailable` или `limit`.

- **Бюджет** (`GET /api/v1/clusters/:id/budget?namespace=apps`) возвращает `sources` для `quotas`, `limits`, `pods`, `replicaSets`, а также массивы `quotas` (`{name,scopes,resources:[{name,used,hard,remaining}]}` с точным вычитанием `hard - used` и сохранением отрицательных остатков, пересекающиеся квоты раздельно), `limits` (`{name,type,resource,min,max,defaultRequest,defaultLimit,maxRatio}`) и `workloads` (`{kind,name,pods,cpuMilli,memoryBytes,missingCPU,missingMemory}` только по запросам активных `Pod` с учётом `init` и `overhead`, `ReplicaSet` разрешается в `Deployment` по UID).
- **Использование** (`GET /api/v1/clusters/:id/usage?namespace=apps&kind=configmaps|secrets|persistentvolumeclaims&name=...`) требует точные `kind` и `name`, возвращает `sources` для `pods`, `deployments`, `replicasets`, `statefulsets`, `daemonsets`, `jobs`, `cronjobs` и массив `usages` (`{kind,name,locations}` с множественными идентификаторами ресурсов). Проверяются только спецификации `Pod` (включая `env`, `envFrom`, `volumes`, `projected`, `init`, `ephemeral`, `imagePullSecrets` и `PVC`), сам целевой объект не читается, содержимое `Secret` и значения `env` не выдаются.
- **Расписания** (`GET /api/v1/clusters/:id/schedules?namespace=apps`) возвращает `sources` для `cronjobs`, `jobs`, `pods` и массив `cronJobs` (`{name,schedule,timeZone,suspended,lastScheduleAt,lastSuccessfulAt,concurrencyPolicy,jobs:[{name,status,startedAt,finishedAt,pods}]}`). Статус `Job` принимает `Running`, `Complete`, `Failed`, `Suspended` или `Unknown`, принадлежность сверяется по `kind` и UID, список отсортирован от новых к старым. Расчёт следующего запуска выполняется только в браузере.
- Фикстура `--operations-scenarios` описана в [README](../README.md#бюджет-использование-ссылок-и-расписания-stages-1517).

## HPA, защита подключений и проверка YAML

- **HPA** (`GET /api/v1/clusters/:id/hpa?namespace=apps`) требует ровно один конкретный DNS-1123 `namespace` и отдаёт `no-store`. Ответ имеет вид `{namespace,asOf,sources:{hpas},items:[{name,targetKind,targetName,min,max,current,desired,lastScaleAt,metrics:[{type,name,container,unit,current,target}],conditions:[{type,status,reason}]}]}` с `asOf` и `lastScaleAt` в миллисекундах Unix epoch (`0`, если неизвестно), пустыми строками `""` вместо отсутствующих значений и массивами без `null`. Читается `autoscaling/v2`, поддерживаются единицы `Utilization`, `AverageValue` и `Value`, сырые сообщения и селекторы не возвращаются.
- **Сохранённые виды списков** (Stage 19) работают только локально в браузере и не добавляют серверных маршрутов.
- **Защита подключений** (`GET` и `PUT /api/v1/clusters/:id/protection`) отдаёт и принимает `{environment,protected}`, где `environment` принимает `""`, `development`, `staging` или `production` (по умолчанию `""` и `false`). Настройка хранится локально в SQLite по каждому подключению. `PUT` защищён CSRF, проверкой Origin и `no-store`. При `protected = true` сервер блокирует кодом `403 CLUSTER_PROTECTED` предпросмотры и применения `resource-actions` (включая `helm`, `gitops`, `custom` и `workload`, с повторной проверкой после ранее выданного `previewId`), а также запуск терминала и `port-forward`, сохраняя чтение и остановку активных `port-forward`.
- **Проверка YAML** (`POST /api/v1/clusters/:id/yaml-check`) принимает JSON `{yaml}` с одним YAML-документом не больше `256 KiB` и отвечает с `no-store` без сохранения, без отправки манифеста в Kubernetes и без его повтора в ответе. Проверяются только `apiVersion` и `kind` по discovery целевого кластера. Ответ имеет вид `{apiVersion,kind,status,alternatives}`, где `status` принимает `available`, `missing` или `unknown` (если discovery неполон и ресурс не найден), а `alternatives` содержит отсортированные `apiVersion` той же группы и `kind`. Некорректные документы возвращают безопасный `400`, заявлений об устаревании версий нет.
- Сценарии и тесты описаны в [README](../README.md#hpa-сохранённые-виды-защита-подключений-и-проверка-yaml-stages-1821).

## Устойчивость, обслуживание и разбор политик

Все три встроенных read-only маршрута отвечают с `no-store`, строго проверяют параметры без дублей, возвращают `asOf` в миллисекундах Unix epoch, пустые строки `""` вместо отсутствующих строковых полей, массивы без `null` и статусы источников `ok`, `forbidden`, `unavailable` или `limit`.

- **Устойчивость** (`GET /api/v1/clusters/:id/resilience?namespace=apps`) требует один конкретный DNS-1123 `namespace` и возвращает `{namespace,asOf,sources:{deployments,statefulsets,replicasets,pods},items:[{kind,name,desired,ready,missingReadiness,pods:[{name,nodeName,ready}]}]}` для `Deployment` и `StatefulSet`. Принадлежность активных незавершающихся `Pod` проверяется по `UID` и имени контроллера (включая `ReplicaSet` -> `Deployment`).
- **Обслуживание узла** (`GET /api/v1/clusters/:id/maintenance?node=node-worker-1`) возвращает `{node,asOf,sources:{pods,pdbs,pvcs,pvs,replicasets,deployments,statefulsets},pods:[{namespace,name,ownerKind,ownerName,replicas,pdbs:[{name,disruptionsAllowed}],localVolumes,storageUnknown}]}` по всем namespace узла. `PDB` (`policy/v1`) сопоставляются в том же namespace (устаревший статус даёт `disruptionsAllowed: null`), `localVolumes` включает имена `hostPath`, `emptyDir` и подтверждённых `local` PV, а неподтверждённые `PVC`/`PV` ставят `storageUnknown: true`. Команда drain не выполняется.
- **Разбор политик** (`GET /api/v1/clusters/:id/policy-trace?fromNamespace=apps&fromPod=...&toNamespace=apps&toPod=...&port=443`) возвращает `{asOf,fromNamespace,fromPod,toNamespace,toPod,port,sources:{pods,namespaces,policies},ingress,egress}`, где каждое направление имеет вид `{status,policies:[{name,matchedRules,unknownRules}]}` (`status` принимает `unisolated`, `matched`, `no-match` или `unknown`, индексы правил с 1). Выполняется только статическая оценка объявленных TCP `NetworkPolicy` (включая именованные порты и числовые `endPort`), неопределённые условия (`ipBlock`, `hostNetwork`, неполные данные) дают `unknown`, достижимость трафика не гарантируется.
- Сырые поля, сообщения, аннотации, `env` и UID в ответы не включаются. Фикстура `--reliability-scenarios` описана в [README](../README.md#устойчивость-обслуживание-узла-и-разбор-политик-stages-2224).

## Пояснения 403, окружения и черновики YAML

- **Источник `403`** (Stage 25). Обычный формат ошибки дополнен необязательным полем `error.source` (`kubernetes`, `session` или `nodus`). Значение `kubernetes` ставится только при однозначном `StatusError` `403` от API Kubernetes, `session` и `nodus` — на явных проверках Origin/CSRF/Host. В неоднозначных случаях источник не угадывается.
- **Переключение окружений** (Stage 26) работает только на стороне клиента. Локально сохраняются исключительно пары `(sourceClusterId, sourceNamespace)` и `(targetClusterId, targetNamespace)` без `Secret` и содержимого объектов. Переход выполняется только после явного чтения и проверки точного совпадения `kind`, `namespace` и `name`.
- **Проверка черновика YAML** (`POST /api/v1/clusters/:id/draft-check`, Stage 27) принимает `{resource,namespace,name,yaml}` для редактирования `deployments`, `statefulsets`, `services` и `configmaps` (никогда `secrets`), требует CSRF, Origin и существующее подключение и отвечает с `no-store`. Проверка выполняется локально через `kube.PrepareActionManifest(edit)` с пределом `128 KiB` без обращений в Kubernetes, хранения, эха YAML, предпросмотра или применения. Ответ имеет вид `{valid:true}` либо безопасный `400`/`413`. При предпросмотре с черновиком передаётся необязательный `expectedResourceVersion` для блокировки устаревших правок.
- Подробности и локальные проверки описаны в [README](../README.md#пояснения-403-переключение-окружений-и-проверка-черновиков-yaml-stages-2527).

## Таймлайн, сравнение окружений, Helm и журнал действий

- **Таймлайн** (Stage 28). Для `Pod`, `Deployment` и `StatefulSet` отображается хронология доступных Kubernetes Events и наблюдаемых переходов состояния; полная история изменений не гарантируется.
- **Сравнение окружений** (Stage 29). Read-only сопоставление объектов по явным сопоставлениям окружений `(sourceClusterId, sourceNamespace)` ↔ `(targetClusterId, targetNamespace)`, без `Secret`.
- **Сравнение ревизий Helm** (Stage 30). Сравнение пользовательских Values и манифестов двух ревизий через существующий `POST /api/v1/clusters/:id/helm/reveal` только с явным подтверждением раскрытия.
- **Операции Helm (включая install и upgrade)**. Используются существующие `POST /api/v1/clusters/:id/resource-actions/helm/preview` (прямой `intent`) и `POST /api/v1/clusters/:id/resource-actions/helm/commit` (`{intent,previewId,typedName,confirmed:true}`) с сохранением прежних форматов ответов (`{previewId,expiresAt}` и `{accepted:true}`).
  - Для `install` и `upgrade`: `intent = {action:"install"|"upgrade", current:{namespace,name,revision,uid,resourceVersion}, target:null, chartBase64:string, valuesYaml:string}`.
  - `install`: `revision: 0`, пустые `uid` и `resourceVersion`, точные `name` и `namespace`; релиз должен отсутствовать.
  - `upgrade`: точная текущая идентификация релиза (`namespace`, `name`, `revision`, `uid`, `resourceVersion`); прежние переопределения сохраняются через `--reuse-values` с наложением переданных `valuesYaml`.
  - Чарт передаётся как локальный автономный упакованный `.tgz` (макс. `1 MiB` после декодирования; зависимости, вложенные архивы в `charts/`, `requirements.yaml`/`Chart.lock` с зависимостями и внешние `$ref` в схемах не поддерживаются), `valuesYaml` — макс. `64 KiB` UTF-8. URL, пути и реестры не поддерживаются. Действуют существующие флаги включения (`--enable-resource-actions --helm-binary`) и защита подключений (`403 CLUSTER_PROTECTED`); автоприменения нет. Операции `rollback` и `uninstall` сохраняются без изменений.
- **Журнал действий Nodus** (Stage 31). `GET /api/v1/clusters/:id/audit` отвечает `200 {items:[{timestamp,action,resource,namespace,name,outcome,status}]}` (новые записи сверху, `timestamp` — Unix ms, `outcome`: `"accepted"|"failed"|"unknown"`, `status`: HTTP-код) с `Cache-Control: no-store`. Проверяются действующая сессия (`401 UNAUTHORIZED`) и существование подключения (`404 NOT_FOUND`), запись в Kubernetes не выполняется; ошибки хранилища дают `503`/`500`.
  - Хранится локально в SQLite (не более `500` записей на кластер, каскадно удаляется при `DELETE /api/v1/clusters/:id`).
  - Middleware подключена ко всем пяти маршрутам `resource-actions/*/commit` (`core`, `workload`, `gitops`, `custom`, `helm` включая `install`/`upgrade`) и читает JSON до глобального лимита `2 MiB`. Предпросмотры (`preview`/dry-run) не записываются.
  - Сохраняются только разрешённые минимальные метаданные: произвольные строки `action` заменяются на `"unknown"`, сырые ошибки, YAML, архивы чартов, `valuesYaml`, `UID`, `resourceVersion`, `previewId`, `typedName` и токены не сохраняются и не логируются. Неопределённые ответы (включая `2xx` без явного `accepted:true`, `5xx`, тайм-ауты и ошибки транспорта) помечаются как `"unknown"`, а не `"accepted"`. Сбой записи в SQLite фиксируется общим предупреждением без данных и не меняет исходный ответ операции.
  - Страница `/c/:id/audit` явно отделяет локальный журнал Nodus от внешних изменений Kubernetes.

## RBAC-обозреватель, состояние кластера, снимки YAML и уведомления

- **RBAC-обозреватель** (Stage 32, [rbac-explorer.md](rbac-explorer.md)). `GET /api/v1/clusters/:id/rbac-explorer?namespace=apps&kind=User|Group|ServiceAccount&name=...&subjectNamespace=...` отвечает `no-store` (тайм-аут `20` с) и строит локальную read-only проекцию `RoleBinding` и `ClusterRoleBinding` для одного конкретного субъекта в выбранном DNS-1123 `namespace`. Параметры `namespace`, `kind` и `name` обязательны в единственном экземпляре без дублей; необязательный `subjectNamespace` допустим только для `ServiceAccount` (по умолчанию равен `namespace`). Для `ServiceAccount` и `User`-алиаса `system:serviceaccount:<ns>:<name>` учитываются встроенные группы `system:authenticated`, `system:serviceaccounts` и `system:serviceaccounts:<ns>`. Ответ имеет вид `{namespace,asOf,subject,bindings,sources,truncated,hasWildcard,skippedRoleRefs,disclaimers}`, где `sources` содержит `ok`, `forbidden`, `unavailable`, `limit` или `skipped` для `roleBindings`, `clusterRoleBindings`, `roles` и `clusterRoles`. В `RoleBinding` правила `nonResourceURLs` исключаются и учитываются в `ignoredNonResourceRules`. Имперсонация, `SelfSubjectAccessReview`, произвольные группы и агрегация API-сервера не выполняются.
- **Проверка живости и сводка состояния кластера** (Stage 33):
  - `GET /api/v1/health` (без сессии, без обращений к Kubernetes и SQLite) возвращает `200 {"status":"ok"}`.
  - `GET /api/v1/clusters/:id/health-summary` (read-only, `no-store`, тайм-аут `20` с) возвращает `{asOf,sources,issues,restarts}` по всему кластеру, где `asOf` указано в миллисекундах Unix epoch, а `sources` содержит статусы `ok`, `forbidden`, `unavailable` или `limit` для `nodes`, `pods`, `deployments`, `statefulsets`, `jobs` и `persistentvolumeclaims`.
  - Предупреждение `PendingStuck` для PVC появляется после двух минут ожидания, если на том ссылается активный Pod в том же namespace. Это позволяет исключить тома, ожидающие первого потребителя. Если список Pod недоступен и есть такие ожидающие PVC, сводка помечает данные PVC как неполные. Для состояния `Lost` наличие потребителя не требуется.
  - Каждый элемент `issues` имеет вид `{resource,namespace,name,uid,reason,severity}` (`namespace` пуст для `nodes`, `reason` — устойчивый безопасный код вроде `CrashLoopBackOff` или `ProgressDeadlineExceeded`, `severity`: `"critical"|"warning"`). В `restarts` попадают `{namespace,name,uid,count}` для активных `Pod` (не `Failed`, не `Succeeded`, не удаляющихся) с суммой рестартов `> 0`. Отсутствие `Pod` в `restarts` означает ноль **только** при `sources.pods = "ok"`; при ином статусе `restarts` возвращается пустым.
  - Пределы выборки: `2000` Nodes, `5000` Pods, `2000` Deployments, `2000` StatefulSets, `2000` Jobs, `5000` PVC, `1000` записей `issues`, `5000` записей `restarts` и бюджет вывода `4 MiB` (при усечении соответствующий источник получает статус `limit`). Учитывается льготный период `2` мин для новых/переходящих объектов, `Pod` завершённых `Job` исключаются при `sources.jobs = "ok"`, `lastState.terminated` не используется.
- **Ручное сравнение снимков YAML** (Stage 34) работает только на стороне клиента без новых серверных маршрутов. Во вкладке YAML инспектора поддерживается явное ручное сохранение и сравнение нормализованных снимков конфигурации (между собой или с живым объектом) для типов `deployments`, `statefulsets`, `daemonsets`, `jobs`, `cronjobs`, `services`, `ingresses`, `networkpolicies`, `configmaps` и `persistentvolumeclaims`. Для `secrets` и `pods` функция недоступна. Перед сохранением проверяются точные `apiVersion`, `kind`, `namespace`, `name`, `UID` и `resourceVersion`. Снимки хранятся только в оперативной памяти вкладки (до `10` на объект, `50` всего, `256 KiB` на снимок и `4 MiB` суммарно) и не записываются в `localStorage`, `sessionStorage` или SQLite.
- **Уведомления в интерфейсе** (Stage 35) работают полностью локально поверх `GET /api/v1/clusters/:id/health-summary` без новых серверных маршрутов, без `Notification API` браузера и без внешних запросов. Компонент колокольчика в верхней панели монтируется только на кластерных маршрутах (`/c/:id/...`) и по умолчанию **выключен** для каждого кластера. В `localStorage` (`nodus.notifications.enabled.v1`) сохраняется исключительно список включённых ID кластеров; содержимое уведомлений, имена, `namespace`, `UID`, причины и ошибки хранятся только в оперативной памяти (не более `50` записей на кластер). Опрос выполняется каждые `60` с только при включённом режиме и видимой вкладке браузера (плюс ручная проверка), приостанавливается при скрытии вкладки и отменяется при выключении, размонтировании или смене кластера; перекрытие запросов исключено, устаревшие снимки (`asOf` / поколение запроса) и некорректные снимки с невалидными элементами отклоняются целиком без сброса базовой линии. Первый успешный снимок каждого источника формирует базовое состояние без всплеска уведомлений; далее фиксируются новые проблемы, сбои развёртывания, рост рестартов по `UID` Pod (включая `0 → >0`), записи о том, что проблема больше не наблюдается (объект мог исчезнуть или сменить причину — без гарантии исправности), и повторы при частичных источниках или ошибках без ложного сброса. Исчезновение ожидающего PVC (`PendingStuck`) подавляется, если `sources.pods !== "ok"`.

## Карта приложения

- `GET /api/v1/clusters/:id/service-endpoints/:namespace/:name?uid=…` возвращает `{pods, truncated, publishNotReadyAddresses}`. `pods` сопоставляет UID Pod с наблюдаемым состоянием `ready`, `not-ready`, `terminating` или `unknown` из принадлежащих Service EndpointSlice. Адреса и порты EndpointSlice из маршрута не выдаются. Данные не подтверждают прохождение трафика.
- Маршрут сверяет UID Service и читает EndpointSlice в том же namespace. При отсутствии EndpointSlice API возвращается `ENDPOINT_SLICES_UNAVAILABLE`, при отказе Kubernetes — `403`. Усечённый результат не подтверждает отсутствие endpoint. Маршрут доступен при выключенном port-forward.

## UI и поставка

Маршруты подключений и настроек — `/clusters`, `/clusters/add`, `/clusters/:id/connection` и `/settings`. Кластерные обзоры — `/c/:id` (обзор кластера) и `/c/:id/topology` (интерактивная карта связей). Маршруты ресурсов — `/c/:id/resources/:resource` и `/c/:id/resources/:resource/:namespace/:name`. Детали принимают `ns`, `tab=overview|yaml|logs|events|rollout`, `container` и `logMode=current|previous`. Вкладка `logs` доступна для Pods и Deployments, `rollout` для Deployments. Неподдерживаемая вкладка открывается как overview. Namespace списка отделён от namespace выбранного объекта. Отказ фонового списка не перекрывает доступную карточку по прямой ссылке. Старый запрос или WS-сообщение не меняет новый scope.

Инженерный интерфейс со стеком шрифтов Geist / системный fallback (без внешних CDN), Lucide, знаком C и глобальной палитрой команд (`⌘K`/`Ctrl+K`). На широких экранах инспектор открывается как боковая split-панель (с регулируемой шириной и режимом полного экрана), на узких экранах — на весь экран; дополнительно доступна многовкладочная нижняя панель для логов Pod/Deployment и Events с единой дедупликацией WS-подписок (`MaxSubscriptions=8`), сохранением буфера и изоляцией по кластерам. Все 17 видов доступны через настоящий API, нет демо-store/fake counters/AWS tags. Counts/сводки только из загруженных данных, неизвестные —, RBAC не считать пустым list. Сохраняются light/dark/system и density. Использовать корректные текущие параметры goto (replace/reset) и SPA-навигацию с фокусом, не window.location при смене подключения.

Один WS, только нужные текущему экрану подписки, без предварительного запуска 17 lists/watch ради sidebar. Связанные Events загружаются только на открытой вкладке; если используется её watch, отменяется при уходе и не превышает общий лимит подписок. Логи одного выбранного контейнера, без неработающего All Containers. Раскрытие строк, поиск, время, перенос и обычные metadata обновления того же Pod UID не перезапускают stream. Раскрытые строки и позиция чтения не теряются при новых lines. При смене UID/scopes и при уходе подписки отменяются.

Overview Pod содержит фактическую диагностику из текущего status/conditions/container states с источниками полей. lastState.terminated обозначается как последнее завершение из snapshot, не текущая первопричина и не история запусков. Код 137 не интерпретируется как OOMKilled без явного reason. Переход к логам одним URL обновлением выставляет tab=logs и точный container. В Events контейнер определяется только из явного involvedObject.fieldPath и проверяется по spec обычных/init контейнеров; message не используется для угадывания. Отсутствие причины, 403 и пустые Events не превращаются в неподтверждённый диагноз.

Детальные CPU/RAM и графики контейнеров загружаются в обзоре выбранного Pod/Node. Пакетные столбцы CPU/RAM в списках Pods/Nodes подгружаются только при доступности `metrics.k8s.io/v1beta1` одним запросом на область без шторма запросов на каждую строку. Снимок предыдущих логов загружается по явному выбору в Logs. Локального архива метрик и логов нет. Внешняя история метрик из Prometheus включается флагом `--prometheus-service`, поиск по внешнему архиву логов в Loki — флагом `--loki-service`, а интерактивный терминал Pod включается флагом `--enable-exec` (только loopback). Нативный TCP port-forward имеет отдельный default-off флаг и [отдельный REST-контракт](port-forward-contract.md). Статические Node capacity/version можно показывать только из реального объекта, не вымышленных данных. YAML простой read-only viewer, без тяжёлого редактора. Не использовать {@html} для данных Kubernetes.

Production Node отсутствует. Сборка: npm ci/check/test/build -> копирование static output в internal/web/assets -> go test/build/vet -> Docker smoke. Backend владеет embed package и build script; frontend отдаёт web/build c SPA fallback200.html. Backend оставляет честный placeholder только для clean Go compilation до frontend build; production build требует реальную200.html и не выдаёт placeholder за готовый UI.

Go dev default127.0.0.1:8080, Vite5173 с /api proxy; Docker внутренний0.0.0.0:8080, publish только127.0.0.1:8080. Backend CLI --listen, --data-dir, --allowed-origins, --allowed-hosts, --mounts-dir (либо документированный эквивалент flags, сообщить координатору). Не открывать приложение на host внешним интерфейсам. Fake upstream только в tests/явно запускаемой локальной test fixture, не включать вымышленные production clusters автоматически.
