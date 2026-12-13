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

Пять GET-маршрутов под `/api/v1/clusters/:id/telemetry`. Все ответы `no-store`. Для одиночных выборок `uid` обязателен и должен соответствовать открытому ресурсу; перед успешной отдачей сервер подтверждает его повторно. Batch-эндпоинты `/nodes` и `/pods` отдают актуальные списки метрик без шторма запросов на каждую строку таблицы, а UI сверяет UID и `timestamp >= creationTimestamp` при отображении и сортировке.

- `/nodes` и `/pods?namespace=…` возвращают пакетные снимки CPU и памяти из `metrics.k8s.io/v1beta1` в формате `{available,items:[{name,namespace?,uid?,timestamp,window,usage,partial?,measuredContainers?}]}`. При неполной выборке сервер ставит `partial: true`. Если у одного из измеренных контейнеров нет значения CPU или памяти, сервер опускает соответствующий итог Pod и сохраняет вторую метрику при наличии всех её значений. В `measuredContainers` перечислены имена контейнеров из выборки Pod. Если в ней отсутствует обычный контейнер из `spec.containers`, таблица и обзор помечают оба итога как неполные.
- `/nodes/:name?uid=…` и `/pods/:namespace/:name?uid=…`: `{timestamp,window,usage,containers?,partial}`. Значения `usage.cpu` и `usage.memory` содержат `{value,percent?}`. Единицы: ядра и МиБ. Отсутствие поля означает отсутствие измерения, а `value:0` означает измеренный ноль. `percent` для Node относительно allocatable, для контейнера относительно положительного limit; общий процент Pod не вычисляется. `partial` отличает неполную выборку. Источник: `metrics.k8s.io/v1beta1`, не generic proxy. Ошибки различают `METRICS_API_MISSING`, `METRICS_SAMPLE_MISSING`, `METRICS_UNAVAILABLE`, `INVALID_METRICS`, RBAC и смену UID.
- `/pods/:namespace/:name/previous-logs?uid=…&container=…&tailLines=500`: `{text,truncated}`. Разрешены 200, 500, 1000 строк; по умолчанию 500. Только выбранный обычный или init-контейнер, `previous=true`, без follow, максимум 512 КиБ исходного текста. `PREVIOUS_LOGS_MISSING` отличается от успешного пустого снимка. Нет подстановки текущих логов и кеша на диске.

См. [локальную приёмку этапа 7](resource-telemetry-check.md).

## Карта приложения

- `GET /api/v1/clusters/:id/service-endpoints/:namespace/:name?uid=…` возвращает `{pods, truncated, publishNotReadyAddresses}`. `pods` сопоставляет UID Pod с наблюдаемым состоянием `ready`, `not-ready`, `terminating` или `unknown` из принадлежащих Service EndpointSlice. Адреса и порты EndpointSlice из маршрута не выдаются. Данные не подтверждают прохождение трафика.
- Маршрут сверяет UID Service и читает EndpointSlice в том же namespace. При отсутствии EndpointSlice API возвращается `ENDPOINT_SLICES_UNAVAILABLE`, при отказе Kubernetes — `403`. Усечённый результат не подтверждает отсутствие endpoint. Маршрут доступен при выключенном port-forward.

## UI и поставка

Маршруты подключений и настроек — `/clusters`, `/clusters/add`, `/clusters/:id/connection` и `/settings`. Кластерные обзоры — `/c/:id` (обзор кластера) и `/c/:id/topology` (интерактивная карта связей). Маршруты ресурсов — `/c/:id/resources/:resource` и `/c/:id/resources/:resource/:namespace/:name`. Детали принимают `ns`, `tab=overview|yaml|logs|events|rollout`, `container` и `logMode=current|previous`. Вкладка `logs` доступна для Pods и Deployments, `rollout` для Deployments. Неподдерживаемая вкладка открывается как overview. Namespace списка отделён от namespace выбранного объекта. Отказ фонового списка не перекрывает доступную карточку по прямой ссылке. Старый запрос или WS-сообщение не меняет новый scope.

Инженерный интерфейс со стеком шрифтов Geist / системный fallback (без внешних CDN), Lucide, знаком C и глобальной палитрой команд (`⌘K`/`Ctrl+K`). На широких экранах инспектор открывается как боковая split-панель (с регулируемой шириной и режимом полного экрана), на узких экранах — на весь экран; дополнительно доступна многовкладочная нижняя панель для логов Pod/Deployment и Events с единой дедупликацией WS-подписок (`MaxSubscriptions=8`), сохранением буфера и изоляцией по кластерам. Все 17 видов доступны через настоящий API, нет демо-store/fake counters/AWS tags. Counts/сводки только из загруженных данных, неизвестные —, RBAC не считать пустым list. Сохраняются light/dark/system и density. Использовать корректные текущие параметры goto (replace/reset) и SPA-навигацию с фокусом, не window.location при смене подключения.

Один WS, только нужные текущему экрану подписки, без предварительного запуска 17 lists/watch ради sidebar. Связанные Events загружаются только на открытой вкладке; если используется её watch, отменяется при уходе и не превышает общий лимит подписок. Логи одного выбранного контейнера, без неработающего All Containers. Раскрытие строк, поиск, время, перенос и обычные metadata обновления того же Pod UID не перезапускают stream. Раскрытые строки и позиция чтения не теряются при новых lines. При смене UID/scopes и при уходе подписки отменяются.

Overview Pod содержит фактическую диагностику из текущего status/conditions/container states с источниками полей. lastState.terminated обозначается как последнее завершение из snapshot, не текущая первопричина и не история запусков. Код 137 не интерпретируется как OOMKilled без явного reason. Переход к логам одним URL обновлением выставляет tab=logs и точный container. В Events контейнер определяется только из явного involvedObject.fieldPath и проверяется по spec обычных/init контейнеров; message не используется для угадывания. Отсутствие причины, 403 и пустые Events не превращаются в неподтверждённый диагноз.

Детальные CPU/RAM и графики контейнеров загружаются в обзоре выбранного Pod/Node; пакетные столбцы CPU/RAM в списках Pods/Nodes подгружаются только при доступности `metrics.k8s.io/v1beta1` одним запросом на область без шторма запросов на каждую строку. Снимок предыдущих логов загружается по явному выбору в Logs. Истории метрик, архива логов и exec нет. Нативный TCP port-forward имеет отдельный default-off флаг и [отдельный REST-контракт](port-forward-contract.md). Статические Node capacity/version можно показывать только из реального объекта, не вымышленных данных. YAML простой read-only viewer, без тяжёлого редактора. Не использовать {@html} для данных Kubernetes.

Production Node отсутствует. Сборка: npm ci/check/test/build -> копирование static output в internal/web/assets -> go test/build/vet -> Docker smoke. Backend владеет embed package и build script; frontend отдаёт web/build c SPA fallback200.html. Backend оставляет честный placeholder только для clean Go compilation до frontend build; production build требует реальную200.html и не выдаёт placeholder за готовый UI.

Go dev default127.0.0.1:8080, Vite5173 с /api proxy; Docker внутренний0.0.0.0:8080, publish только127.0.0.1:8080. Backend CLI --listen, --data-dir, --allowed-origins, --allowed-hosts, --mounts-dir (либо документированный эквивалент flags, сообщить координатору). Не открывать приложение на host внешним интерфейсам. Fake upstream только в tests/явно запускаемой локальной test fixture, не включать вымышленные production clusters автоматически.
