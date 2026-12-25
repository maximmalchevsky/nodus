# Возможности и флаги веб-консоли

[English](web-features.md) · **Русский**

[На главную](../README.ru.md) · [Установка](self-hosting.ru.md) · [API](api-v1.md) · [Конструктор RBAC](#конструктор-yaml-для-rbac) · [Helm](#helm) · [GitOps](#gitops)

## Базовый просмотр и диагностика

- **17 встроенных ресурсов.** `Nodes`, `Namespaces`, `PersistentVolumes`, `Pods`, `Events`, `Services`, `ConfigMaps`, `Secrets`, `PersistentVolumeClaims`, `Deployments`, `ReplicaSets`, `StatefulSets`, `DaemonSets`, `Jobs`, `CronJobs`, `Ingresses`, `NetworkPolicies`.
- **Защита `Secrets`.** В JSON-ответах, деталях и watch-потоке возвращаются только имена ключей `dataKeys` и флаг `redacted: true`. Поля `data`, `stringData`, аннотации (включая `last-applied-configuration`) и `managedFields` исключаются на сервере. В безопасной проекции YAML эти поля также отсутствуют, а имена ключей могут идти комментариями. Раскрытие одного ключа (`reveal`) требует подтверждения в диалоге, POST-запроса с CSRF/Origin и совпадения `UID` и `resourceVersion` (при устаревании возвращается `409`). Значение живёт только в оперативной памяти вкладки 30 секунд и сбрасывается при скрытии вкладки, смене объекта/области/кластера или закрытии инспектора. В `localStorage` и `sessionStorage` секреты не пишутся.
- **Инспекция и логи.** В инспекторе доступны вкладки Details, YAML, Events и Logs (для `Pod`). Потоковые логи используют кольцевой буфер, фильтрацию и индикацию разрывов/EOF. В списке `Pods` режим «Логи нескольких Pods» объединяет текущие логи до четырёх выбранных `Pod`/контейнеров с паузой и поиском.
- **Диагностика `Pod`.** Показываются состояния обычных и init-контейнеров, `conditions`, waiting reasons, `exitCode` и явный `OOMKilled` с источниками полей. Последнее завершение отделено от текущего состояния. Отсутствующие причины не подменяются догадками.
- **`Deployment`, `Service`, `Ingress`.** Для `Deployment` доступна карта `ReplicaSets` и `Pods`, вкладка rollout и объединённые логи до четырёх `Pod`. Карточка `Ingress` ведёт к объявленному `Service`, а карточка `Service` показывает выбранные `Pods` по данным `EndpointSlice`.
- **Каталог API и CRD.** Показываются обнаруженные типы с учётом RBAC, сгруппированные по API-группам с избранным. В определении CRD видны версии, схема OpenAPI и переход к экземплярам (определения остаются read-only). С флагом `--enable-resource-actions` включаются создание и правка экземпляров CRD через предварительный `dryRun=All`, подтверждение и ввод имени при удалении.
- **Сравнение YAML и навигация.** В инспекторе можно сравнить YAML с другим ресурсом того же типа в пределах кластера (для `Secrets` и универсального каталога API сравнение отключено). Селектор кластера сохраняет раздел и сбрасывает объект с фильтрами. Палитра команд `Cmd/Ctrl+K` показывает недавние ресурсы и быстрые действия для выбранного `Pod`.
- **События и метрики.** В `Events` работает группировка повторов и поиск по сообщению, причине или объекту. Инспектор рисует графики CPU и памяти после двух замеров и держит историю в памяти до 15 минут.
- **Состояние кластера.** Страница `/c/:id/health` собирает проблемы узлов, `Pods`, `Deployments`, `StatefulSets`, `Jobs` и `PVCs` с указанием доступных источников. Поиск и выбор `namespace` фильтруют проблемы и перезапуски `Pod`, поддерживается сравнение двух проверок в выбранном `namespace`. Неполные источники исключаются из сравнения.
- **История снимков YAML.** В инспекторе (`YAML → История снимков`) можно сравнить две сохранённые версии для десяти типов ресурсов (кроме `Pod` и `Secret`). Перезагрузка вкладки очищает снимки.
- **Уведомления.** Включаются отдельно для каждого подключения через колокольчик в верхней панели. Пока вкладка видна, проверка идёт раз в минуту от первой успешной точки отсчёта. История хранится в памяти вкладки, браузер сохраняет только список отслеживаемых подключений.
- **Правила RBAC.** В разделе «Доступ и политики» выберите namespace и точное имя пользователя, группы или ServiceAccount. [Как учитываются привязки и группы](rbac-explorer.md).

## Терминал Pod

Флаг `--enable-exec` разрешает интерактивные терминалы `Pod` только при привязке сервера к loopback-адресу. Интерфейс нужно открывать с адреса самого сервера Nodus.

- Требуются права Kubernetes на чтение `Pod` и подключение к `pods/exec`, поддержка WebSocket v5 и наличие `/bin/sh` или `/bin/bash` в контейнере. Транспорт использует [client-go remotecommand](https://pkg.go.dev/k8s.io/client-go/tools/remotecommand).
- Перед подключением сервер сверяет `UID` `Pod` и состояние контейнера. Нужны сессия браузера, совпадающий `Origin` и CSRF-токен.
- Допускаются до четырёх одновременных сессий по 15 минут. Закрытие окна разрывает соединение.
- Включайте флаг только на доверенной машине без публикации через прокси. Тестовый `nodus-fixture` оболочку не запускает.

## Нативный port-forward

Флаг `--enable-port-forward` включает локальный проброс TCP-портов в нативном запуске Nodus. В карточке `Pod` выбирается объявленный порт, в карточке `Service` дополнительно выбирается конкретный Ready `Pod`.

Локальный адрес всегда начинается с `127.0.0.1` и не требует сессии браузера. Сессия длится до часа и переживает закрытие вкладки. Docker-режим не поддерживается. Контракт и настройки пула описаны в [port-forward-contract.md](port-forward-contract.md).

## Helm

Nodus читает записи `helm.sh/release.v1` из `Secrets` с меткой `owner=helm`. Для списка и истории нужно право `list` на `Secrets` (при отсутствии кластерных прав выберите конкретный `namespace`). Хранилища в `ConfigMaps` и SQL не поддерживаются.

- В списках нет Values и манифестов. Кнопка «Показать» загружает одну секцию отдельным запросом с проверкой `get`, `UID` и `resourceVersion`. Содержимое очищается через 30 секунд, при смене секции/ревизии, скрытии вкладки и уходе со страницы.
- Для чтения бинарник Helm не нужен. Для установки, обновления, отката и удаления установите Helm 4 и передайте серверу `--enable-resource-actions --helm-binary /абсолютный/путь/к/helm`.
- При каждом вызове создаётся временный каталог с kubeconfig правами `0600`, который удаляется после завершения команды.
- Перед применением выполняется `dry-run`. Требуется ввод точного имени релиза и подтверждение в течение двух минут с повторной сверкой ревизий и защиты подключения.
- Установка принимает локальный автономный `.tgz` (до `1 MiB` после декодирования, без зависимостей, вложенных архивов в `charts/` и внешних `$ref`) и необязательный `valuesYaml` (до `64 KiB` UTF-8). Обновление использует `--reuse-values` с наложением `valuesYaml`, удаление идёт с `--keep-history`, откат создаёт новую ревизию. URL, пути на хосте, OCI-репозитории и хуки не используются.

<details>
<summary>Проверка на тестовых данных</summary>

```sh
NODUS_TEST_HELM_BINARY="$(command -v helm)" go test -count=1 -run TestHelmCLIOnFixture ./internal/httpapi
```

</details>

## GitOps

Раздел читает только предпочтительные версии обнаруженных namespaced-ресурсов.

- Argo CD использует `Application` (`argoproj.io`, `v1alpha1`).
- Flux использует `Kustomization` (`kustomize.toolkit.fluxcd.io`, `v1`/`v1beta2`), `HelmRelease` (`helm.toolkit.fluxcd.io`, `v2`/`v2beta2`/`v2beta1`) и `GitRepository` (`source.toolkit.fluxcd.io`, `v1`/`v1beta2`).

Сторонние CRD с тем же `kind` игнорируются. Values, учётные данные, аннотации и произвольные сообщения контроллеров не включаются, а для URL источников и назначений отображаются только хост и путь.

- Нужны доступ к API discovery и `list` по ресурсам. Ошибки discovery и чтения помечаются как `DISCOVERY_FAILED`, `FORBIDDEN` или `UNAVAILABLE` с частичным отображением остальных типов.
- По умолчанию раздел работает на чтение. Действия включаются флагом `--enable-resource-actions` и требуют `get` и `patch` на объект без `deletionTimestamp`.
- Каждое действие проходит предпросмотр (`dryRun=All`, проверка `UID` и `resourceVersion`, одноразовый `previewId`) и подтверждение с вводом имени в течение двух минут.
- Для Argo CD `refresh` ставит `argocd.argoproj.io/refresh=normal`. `sync` доступен для `OutOfSync` без признака `stale`, без активной операции, с одним не-Helm источником и полной SHA-ревизией (40 или 64 hex-символа). Выставляются `prune: false` и `syncStrategy.hook.force: false`, при этом хуки всё равно могут запускаться контроллером.
- Для Flux при `spec.suspend=false` доступны `reconcile` и `suspend`, при `spec.suspend=true` доступен `resume`.

<details>
<summary>Проверка на тестовых данных</summary>

```sh
go run ./cmd/nodus-fixture --out-dir=./data/fixture --gitops-scenarios
go test -count=1 -run TestGitOps ./internal/httpapi
```

</details>

## Ручной запуск Job и откат Deployment

Обе операции включаются флагом `--enable-resource-actions` (по умолчанию возвращают `403`).

- Для ручного запуска `Job` нужны `get` на `cronjobs` и `create` на `jobs`. Новый `Job` получает аннотацию `cronjob.kubernetes.io/instantiate=manual` и имя вида `manual-*` (DNS-1123 до 63 символов). При конфликте имени возвращается `409`.
- Для отката `Deployment` нужны `get`/`patch` на `deployments` и `get` на `replicasets`. JSONPatch заменяет только `/spec/template` шаблоном выбранной более ранней `ReplicaSet` без `pod-template-hash`. `Deployment` не должен быть на паузе (`spec.paused=false`) или удаляться.
- Оба действия идут в два шага с предпросмотром (`dryRun=All`, `fieldValidation=Strict`, `UID`/`resourceVersion`) и подтверждением в течение двух минут с вводом точного имени объекта. Автоматических повторов нет, при `502`/`OUTCOME_UNKNOWN` обновите список перед повторной попыткой.

<details>
<summary>Проверка на тестовых данных</summary>

```sh
go run ./cmd/nodus-fixture --out-dir=./data/fixture --acceptance-scenarios --resource-action-scenarios
go test -count=1 -run TestWorkloadOperations ./internal/httpapi
```

</details>

## Массовое масштабирование и перезапуск

Используется тот же флаг `--enable-resource-actions`. Массовое удаление отсутствует.

- В списках `Deployments` и `StatefulSets` можно выбрать до 10 объектов.
- Перед применением для каждого объекта выполняется отдельный `dryRun=All` с проверкой `UID`/`resourceVersion`, для подтверждения вводится количество выбранных объектов.
- Запросы отправляются последовательно без автоповторов и без отката уже выполненных шагов при ошибке.

<details>
<summary>Проверка на тестовых данных</summary>

```sh
go run ./cmd/nodus-fixture --out-dir=./data/fixture --acceptance-scenarios --resource-action-scenarios --bulk-workload-scenarios
```

</details>

## История CPU и памяти из Prometheus

Флаг `--prometheus-service=namespace/service:port` (порт `1..65535`) включает графики истории для карточек `Pod` и `Node` без зависимости от `metrics-server`.

- Локатор разрешается через прокси Kubernetes API каждого кластера (`/api/v1/namespaces/<ns>/services/<svc>:<port>/proxy/api/v1/query_range`). Поддерживается отдельный однокластерный Prometheus на кластер.
- Требуются права `get` на `services/proxy` в указанном `namespace` и `get` на просматриваемые `Pod` и `Node`.
- На сервере зашиты фиксированные PromQL-запросы (`pod_cpu_usage_seconds_total`, `pod_memory_working_set_bytes`, `node_cpu_usage_seconds_total`, `node_memory_working_set_bytes` из kubelet `/metrics/resource`). Браузер не передаёт PromQL и URL.
- Доступны диапазоны `1h` (шаг `30s`), `6h` (`3m`) и `24h` (`10m`) не ранее `creationTimestamp + 5m`. Пропуски не заполняются нулями, при неполных сериях или предупреждениях возвращается `partial: true`.

<details>
<summary>Проверка на тестовых данных</summary>

```sh
go run ./cmd/nodus-fixture --out-dir=./data/fixture --prometheus-scenarios --telemetry-scenarios
go test -count=1 -run TestPrometheusScenarios ./internal/fixture
go test -count=1 -run TestPrometheusHistory ./internal/httpapi
```

</details>

## Поиск по внешнему архиву логов в Loki

Флаг `--loki-service=namespace/service:port` (порт `1..65535`) включает поиск через прокси Kubernetes API выбранного кластера (один арендатор Loki на кластер).

- Перед каждым запросом выполняется непостоянный `SelfSubjectAccessReview` на `get` `pods/log` для всего выбранного `namespace` без имени `Pod`. При отказе или ошибке Loki не вызывается (fail closed). Также нужно право `get` на `services/proxy`.
- Обязателен один конкретный `namespace` без `*`, поля `pod` и `container` задаются точными именами. Диапазоны `15m`, `1h`, `6h`, `24h` и лимиты `100`, `200`, `500` строк.
- Текст поиска ограничен `256` байтами UTF-8 без управляющих символов и передаётся как буквальная регистрозависимая подстрока. В потоках Loki требуются метки `namespace`, `pod` и `container`.
- Nodus не ведёт локальный архив логов. Текст поиска передаётся через параметры запроса и может попадать в журналы доступа API-сервера и прокси Loki.

<details>
<summary>Проверка на тестовых данных</summary>

```sh
go run ./cmd/nodus-fixture --out-dir=./data/fixture --loki-scenarios
go test -count=1 -run TestLokiScenarios ./internal/fixture
go test -count=1 -run TestLokiSearch ./internal/httpapi
```

</details>

## Планирование ёмкости

Встроенный read-only маршрут `GET /api/v1/clusters/:id/capacity` работает по всему кластеру без Prometheus и `metrics-server` (подробный контракт в [api-v1.md](api-v1.md#планирование-ёмкости)).

- Пределы снимка составляют `5000` `Nodes`, `50000` `Pods` (включая завершённые), `200` страниц на список и `20` секунд без частичного инвентаря.
- Эффективные запросы и лимиты считаются через `k8s.io/component-helpers` `v0.36.2`. Нужны права `list` на `nodes` и `pods` во всех `namespace` (чтение `metrics.k8s.io/v1beta1` необязательно).

<details>
<summary>Проверка на тестовых данных</summary>

```bash
go run ./cmd/nodus-fixture --out-dir=./data/fixture --capacity-scenarios --telemetry-scenarios
go test -count=1 -run TestCapacityScenarios ./internal/fixture
go test -count=1 -run TestCapacityIntegration ./internal/httpapi
```

</details>

## Конструктор YAML для RBAC

Откройте **Конструктор RBAC** на странице подключений, в разделе «Доступ и политики» или через палитру команд. Прямой путь — `/rbac`. Подключение к Kubernetes не требуется. Nodus создаёт YAML в браузере. Проверку манифеста на целевом кластере и применение выполняет оператор.

1. Выберите, что экспортировать. Можно собрать роль с привязкой, отдельную роль или привязку к существующей роли.
2. Укажите область действия и имя роли. Если оставить имя привязки пустым, конструктор подставит имя роли.
3. Выберите набор «Pod и логи», «Просмотр приложений» или «Масштабирование». Для точной настройки добавляйте ресурсы и отмечайте действия в таблице. Для CRD укажите API-группу без версии и имя ресурса во множественном числе.
4. Для привязки добавьте пользователей, группы или ServiceAccount. Если namespace привязки уже заполнен, конструктор подставляет его для ServiceAccount. Поле с пометкой «авто» меняется вместе с namespace привязки. Введите значение вручную, чтобы зафиксировать его. При выдаче доступа в другой namespace появится предупреждение.
5. Проверьте YAML, скопируйте его или скачайте файл. Два документа разделены строкой `---`. При уходе со страницы черновик удаляется.

| Нужная область | Роль | Привязка |
|---|---|---|
| Один namespace | Role | RoleBinding |
| Переиспользуемая роль в выбранном namespace | ClusterRole | RoleBinding |
| Весь кластер | ClusterRole | ClusterRoleBinding |

Например, для чтения логов в `apps` от имени `ops/log-agent` выберите `Role → RoleBinding`, namespace `apps`, набор «Pod и логи» и ServiceAccount `log-agent` из `ops`. Роль разрешит `get` и `list` для `pods` и `get` для `pods/log`.

Конструктор использует явные разрешения без масок `*`. Он не запрашивает список существующих ролей, субъектов и CRD. Границы проверки прав описаны в [документации Kubernetes по RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/).

## Обзор NetworkPolicy и RBAC

Раздел «Доступ и политики» (`/c/{id}/access?ns=apps&pod=...`) работает для одного конкретного `namespace` без `*`. Режим «Правила RBAC» ищет привязки по имени субъекта независимо от доступа к списку `Pods`, его семантика описана в [rbac-explorer.md](rbac-explorer.md).

- Для режима «Pod и политики» обязательно право `list` на `pods`. Дополнительно читаются `networkpolicies`, `rolebindings`, `roles`, `clusterrolebindings` и `clusterroles`, при этом сбой одного источника не скрывает остальные.
- Общий бюджет снимка равен `20` секундам, `5000` просмотренных `Pods` и `8 MiB` оценочного ответа (при превышении возвращается `502 LIMIT_EXCEEDED`).
- Показаны только объявленные селекторы, правила и роли. Обзор не заменяет проверку фактической связности CNI, `hostNetwork` и эффективных прав Kubernetes.

<details>
<summary>Проверка на тестовых данных</summary>

```bash
go run ./cmd/nodus-fixture --out-dir=./data/fixture --access-scenarios
go test -count=1 -run TestAccessScenarios ./internal/fixture
go test -count=1 -run TestAccessIntegration ./internal/httpapi
```

</details>

## Несколько кластеров (Fleet)

Страница `/fleet` отображает сводку подключённых кластеров и позволяет вручную сравнить два `Deployment` без сырого YAML (контракт в [api-v1.md](api-v1.md#несколько-кластеров-fleet)).

- Для сводки нужны `list` на `nodes`, `pods`, `deployments` и `services`. Для сравнения достаточно `get` на выбранные `deployments` в их `namespace`.
- Таблица отмечает добавления (`+`), удаления (`−`), изменения (`~`) и совпадения (`=`) текстом и символами, совпадения скрыты по умолчанию. Ошибки выводятся отдельно по каждой стороне.

<details>
<summary>Проверка на тестовых данных</summary>

```bash
go run ./cmd/nodus-fixture --listen=127.0.0.1:8444 --out-dir=./data/fixture-a
go run ./cmd/nodus-fixture --listen=127.0.0.1:8445 --out-dir=./data/fixture-b --fleet-variant
go test -count=1 -run TestEnableFleetVariant ./internal/fixture
```

</details>

## Диагностика инцидентов

Маршрут `GET /api/v1/clusters/:id/incidents?namespace=apps` (либо `*`/без параметра) группирует активные проблемы по `Pod`, `Deployment`, `Job` и `PersistentVolumeClaim` (контракт в [api-v1.md](api-v1.md#диагностика-инцидентов)).

- Используются права `list` на `pods`, `replicasets`, `deployments`, `jobs`, `persistentvolumeclaims`, `events`, `nodes` и `storageclasses`. Каждый источник проверяется отдельно.
- Свободный текст событий, логи, команды, переменные окружения, аннотации и секреты в отчёт не копируются. Сводка событий ограничена короткими `reason`, `type`, `count` и временем по совпадению `UID`.
- `Pending` PVC с `WaitForFirstConsumer` без явной ошибки не считается проблемой. Группировка отражает наблюдаемые факты без утверждения первопричины.

<details>
<summary>Проверка на тестовых данных</summary>

```bash
go run ./cmd/nodus-fixture --out-dir=./data/fixture --incident-scenarios
go test -count=1 -run TestIncidentScenarios ./internal/fixture
go test -count=1 -run TestIncidentsIntegration ./internal/httpapi
```

</details>

## Связи хранилища

Маршрут `GET /api/v1/clusters/:id/storage?namespace=apps` строит цепочки `PVC`, `PV`, `StorageClass` и использующих `Pod` (контракт в [api-v1.md](api-v1.md#связи-хранилища-storage)).

- Используются права `list` на `persistentvolumeclaims`, `persistentvolumes`, `storageclasses`, `pods` и `events`. Недоступный источник даёт статус `unknown`.
- Связь `PVC` и `PV` помечается `verified` только при взаимном совпадении `volumeName` и `claimRef` (`namespace`, `name`, `UID`). События `FailedMount` и `FailedAttachVolume` относятся ко всему `Pod`. Сырые сообщения, `env`, аннотации и `UID` не выдаются.

<details>
<summary>Проверка на тестовых данных</summary>

```bash
go run ./cmd/nodus-fixture --out-dir=./data/fixture --storage-scenarios
go test -count=1 -run TestStorageScenarios ./internal/fixture
go test -count=1 -run TestStorageIntegration ./internal/httpapi
```

</details>

## Бюджет, использование ссылок и расписания

Три read-only маршрута для одного конкретного `namespace` без `*` с заголовком `no-store` (контракт в [api-v1.md](api-v1.md#бюджет-использование-и-расписания)).

- **Бюджет** (`/budget`) показывает `ResourceQuota`, `LimitRange` и запросы активных `Pod` по владельцам (`ReplicaSet` разрешается в `Deployment` по `UID`). Пересекающиеся квоты не суммируются, отрицательный остаток сохраняется.
- **Использование** (`/usage`) ищет ссылки в спецификациях `Pod` и рабочих нагрузок на `configmaps`, `secrets` или `persistentvolumeclaims` без чтения самого объекта и без раскрытия значений.
- **Расписания** (`/schedules`) связывают `CronJob`, `Job` и `Pod` по `kind` и `UID` (новые сверху). Следующий запуск оценивается в браузере.

<details>
<summary>Проверка на тестовых данных</summary>

```bash
go run ./cmd/nodus-fixture --out-dir=./data/fixture --operations-scenarios
go test -count=1 -run TestOperationsScenarios ./internal/fixture
go test -count=1 -run 'TestBudgetIntegration|TestUsageIntegration|TestSchedulesIntegration' ./internal/httpapi
```

</details>

## HPA, сохранённые виды, защита подключений и проверка YAML

Подробные контракты описаны в [api-v1.md](api-v1.md#hpa-защита-подключений-и-проверка-yaml).

- **HPA** (`/hpa`) читает `autoscaling/v2` в одном `namespace` и показывает цели, `min`/`max`, реплики, метрики (`Utilization`, `AverageValue`, `Value`) и условия без сырых сообщений и селекторов.
- **Сохранённые виды списков** хранятся только локально в браузере без серверного API и секретных данных.
- **Защита подключений** (`GET`/`PUT /protection`) хранит признак окружения и защиты в SQLite. Защищённое подключение отклоняет новые предпросмотры и применения изменений (включая старый `previewId`), терминал и `port-forward` кодом `403 CLUSTER_PROTECTED`. Чтение и остановка активных `port-forward` остаются доступными.
- **Проверка YAML** (`POST /yaml-check`) сверяет `apiVersion` и `kind` одного документа (до `256 KiB`) по discovery без применения, сохранения и вывода текста манифеста.

<details>
<summary>Проверка на тестовых данных</summary>

```bash
go test -count=1 -run 'TestHPAIntegration|TestProtectionIntegration|TestYAMLCheckIntegration' ./internal/httpapi
```

</details>

## Устойчивость, обслуживание узла и разбор политик

Три read-only маршрута с `no-store` без мутаций и сырых полей (контракт в [api-v1.md](api-v1.md#устойчивость-обслуживание-и-разбор-политик)).

- **Устойчивость** (`/resilience`) показывает `Deployment` и `StatefulSet` с `desired`/`ready`, отсутствующими `readinessProbe` и размещением активных `Pod` по узлам.
- **Обслуживание узла** (`/maintenance`) собирает `Pod` выбранного узла, применимые `PodDisruptionBudget` (`policy/v1`, устаревший статус даёт `null`), локальные тома (`hostPath`, `emptyDir`, подтверждённый `local` PV) и флаг `storageUnknown`. Операции drain не выполняются.
- **Разбор политик** (`/policy-trace`) статически оценивает объявленные TCP `NetworkPolicy` (селекторы, именованные порты, `endPort`, 1-based номера правил). При `ipBlock`, `hostNetwork` или неполных данных возвращается `unknown`.

<details>
<summary>Проверка на тестовых данных</summary>

```bash
go run ./cmd/nodus-fixture --out-dir=./data/fixture --reliability-scenarios
go test -count=1 -run TestReliabilityScenarios ./internal/fixture
go test -count=1 -run 'TestResilienceIntegration|TestMaintenanceIntegration|TestPolicyTraceIntegration' ./internal/httpapi
```

</details>

## Пояснения 403, переключение окружений и проверка черновиков YAML

Подробные контракты описаны в [api-v1.md](api-v1.md#пояснения-403-окружения-и-черновики-yaml).

- **Пояснения `403`** добавляют необязательное поле `error.source` (`kubernetes`, `session` или `nodus`) для однозначных ответов `StatusError` и проверок Origin/CSRF/Host без сырых текстов ошибок.
- **Переключение окружений** хранит в браузере только пары `sourceClusterId`/`sourceNamespace` и `targetClusterId`/`targetNamespace` (кроме `Secret` и кластерных ресурсов). Переход выполняется по явному клику после точной проверки через `getResource`.
- **Проверка черновиков YAML** (`POST /draft-check`) работает для `Deployment`, `StatefulSet`, `Service` и `ConfigMap` (кроме `Secret`). Черновик живёт в памяти вкладки и проверяется локально до `128 KiB` без обращений в Kubernetes.

<details>
<summary>Проверка на тестовых данных</summary>

```bash
go test -count=1 -run 'TestForbiddenErrorSourceOnFixture|TestDraftCheckIntegrationOnFixture' ./internal/httpapi
```

</details>

## Таймлайн, сравнение окружений, diff ревизий Helm и журнал действий

Контракты и ограничения описаны в [api-v1.md](api-v1.md#таймлайн-сравнение-окружений-helm-и-журнал-действий).

- **Таймлайн объекта** показывает события и наблюдаемые переходы для `Pod`, `Deployment` и `StatefulSet` по доступным данным кластера.
- **Сравнение окружений** выполняет read-only сопоставление по явно заданным парам без чтения `Secret`.
- **Сравнение ревизий Helm** позволяет сравнить Values или манифесты двух ревизий после явного подтверждения раскрытия без дискового кеша.
- **Журнал действий Nodus** (`/c/:id/audit`, `GET /api/v1/clusters/:id/audit`) хранит в локальной SQLite последние `500` записей на кластер и удаляет их вместе с подключением. Записываются только время, действие, тип ресурса, `namespace`, имя, исход (`accepted`/`failed`/`unknown`) и HTTP-статус для `resource-actions/*/commit`. Dry-run, YAML, архивы чартов, Values, `UID`, токены и сырые ошибки не сохраняются. Внешние изменения (`kubectl`, CI/CD, контроллеры) в журнал не попадают.
