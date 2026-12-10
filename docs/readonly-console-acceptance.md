# Приёмка read-only консоли

Дата: 2026-11-15. Статус: локальная функциональная приёмка закрыта. Зарегистрированное ограничение зависимостей сборки описано отдельно ниже. Это не production security audit и не проверка реального Kubernetes-кластера.

Последующие UI-корректировки подключений и Command+K с результатами 64 тестов и новым image ID описаны в [отдельной проверке](ui-connections-search-check.md). Ниже сохранён образ и протокол на момент основной приёмки.

Проверенный образ: `nodus:local`, image ID `sha256:da0c7e736701f824f14a6fa91b380b7e7164db451a65d809e8c224f9903251a6`. Размер по Docker inspect: 59 110 410 байт. Запуск на `http://localhost:8185`, публикация порта только на `127.0.0.1`.

## Объём и результат

| Критерий | Результат |
|---|---|
| List/detail/YAML всех 17 утверждённых видов | PASS в финальном контейнере, повторено после пересоздания |
| GVK, scope, resourceVersion, unknown-kind и namespace guards | PASS |
| Pagination: limit, continue, согласованный RV, отсутствие пропусков/дубликатов | PASS, typed reader всех 17 видов и public HTTP с более чем 500 Pods |
| Secret public REST/YAML/WS без значений и небезопасных metadata | PASS |
| Reveal: session/CSRF/Origin/confirm/UID/RV409/no-store | PASS |
| Живой WS: ADDED и BOOKMARK всех 17 типов, сериализованный GVK/RV | PASS на финальном образе |
| Логи: контейнер, pause/clear, cache/tail0, EOF, reconnect | PASS, результаты ниже |
| Owner/node links, Events, URL navigation и RBAC403 | PASS |
| Матрица таблиц и панели логов: 5 размеров × 2 темы × 2 плотности | PASS, 340 открытий таблиц и 20 проверок панели логов |
| Docker non-root/read-only/loopback/runtime/permissions | PASS |
| Пересоздание контейнера и сохранение подключения/credentials/settings | PASS, container ID изменился |
| Строгая сборка, Go tests/build/vet, race, sqlc | PASS |
| Неизменность prototype | PASS, 93 файла совпали с SHA-256 baseline |

17 видов: Nodes, Namespaces, PersistentVolumes, Pods, Events, Services, ConfigMaps, Secrets, PersistentVolumeClaims, Deployments, ReplicaSets, StatefulSets, DaemonSets, Jobs, CronJobs, Ingresses, NetworkPolicies.

## Что исправлено при закрытии приёмки

### Изоляция unit tests

Минимальный прогон `resource-workbench.test.ts` воспроизводил ECONNREFUSED localhost:3000. Трассировка на уровне Node HTTP показала два реальных транспорта: WebSocket `/api/v1/ws` и REST GET выбранного объекта.

Причина REST-запроса: одноразовые mock responses заканчивались при повторной синхронизации выбранного объекта после завершения list. Следующий вызов попадал в исходный API client. Исправлены тестовые ответы по имени объекта, ожидание asynchronous unmount и scoped WebSocket mock. Добавлена проверка отсутствия любых обращений к реальному fetch в этом наборе.

Сеть не перенаправлялась на работающий backend, сообщения ошибок не подавлялись. Минимальный и полный наборы повторно прошли без ECONNREFUSED/AggregateError. Временный диагностический preload удалён, debug-инструментации в исходниках нет.

### Container URL и состояние логов

Новый тест обновляет props в том же экземпляре LogsTab. Он воспроизвёл сохранение старого контейнера после смены `initialContainer`, что ломало синхронизацию с URL. Исправлена реактивная синхронизация без отслеживания локального выбора до обновления URL.

Проверены настоящие metadata updates того же UID без переподписки, отмена подписки при смене UID, переключение контейнера, возврат к cached target с tailLines:0 и отображение EOF. Прежний тест metadata refresh только менял локальную переменную; теперь он действительно обновляет props компонента.

### Related Events

Два новых красных теста обнаружили:

- Events предыдущего объекта с тем же именем, но другим UID, попадали в список через fallback по имени.
- При смене объекта внутри того же компонента Events не перечитывались; поздний ответ мог сохранить старое содержимое.

Теперь совпадающий UID имеет приоритет, несовпадающий UID не допускается через name fallback. Без UID требуется точное kind/namespace/name. Смена идентичности запускает новую загрузку, abort и generation guard исключают старые ответы. Отдельно проверен реальный 403, который не отображается как пустой список.

### Owner references

Вместо текста добавлены переходы только для точного apiVersion/kind из существующего allowlist. Namespace/scope определяются схемой, части пути кодируются. Неизвестная версия или вид остаются текстом; маршруты по похожему имени не выдумываются. Unit test проверяет известный owner, node, encoding и отказ от ссылки на неизвестную версию.

### Мобильные controls

На 390 px статус логов уходил за правый край. Панель теперь допускает перенос, поиск занимает отдельную строку, кнопки имеют доступный размер, меню привязано к панели и помещается на экране. Прежний стиль Aptakube/Railway сохранён.

Проверены размеры 1440×900, 1280×800, 1024×768, 900×700, 390×844 в light/dark и comfortable/compact. Каждый вариант прошёл все 17 таблиц и страницу Pod logs. Проверялись DOM, computed styles, отсутствие общего horizontal overflow, положение controls и меню, доступная высота log viewport. Высота строк: 36 px comfortable, 28 px compact. Использованы фактически сохранённые настройки, а не только временные CSS attributes.

Матрица не означает пиксельное сравнение каждого произвольного Kubernetes manifest. Проверенные страницы и измерения перечислены в `tmp/readonly-console/browser-matrix.json`. Финальный Docker дополнительно проверен на 390 px с sidecar, light/comfortable и мобильным drawer: кнопка доступна, drawer открывается, ссылка видима, после выбора ресурса drawer закрывается.

## Живые браузерные сценарии финального образа

Для воспроизводимости добавлен флаг `--acceptance-scenarios` только в тестовый `cmd/nodus-fixture`. Обычный seed не меняется. Режим добавляет действительные поля Node/ownerReferences в fixture-объекты, sidecar и завершённый init-container setup. Продакшен-приложение не подменяет данные.

- `api → sidecar → setup`: ровно одна новая log subscription на каждую смену; URL соответствует выбранному контейнеру.
- Новый sidecar/setup читает initial tail 200; возврат в api использует tailLines:0.
- Завершённый setup отдаёт последнюю строку, затем UI показывает «Поток завершён (EOF)», не «Поток активен».
- При возврате из cache стартовая строка отображается один раз. Исправлена и отдельно протестирована фикстура: tailLines:0 больше не повторяет стартовые строки; terminated container завершает поток даже при follow:true.
- Принудительно закрыт только клиентский WS тестовой страницы. Создан новый socket; log subscription восстановлена один раз с tailLines:0, строки продолжили поступать, дубля startup нет.
- Поиск, wrap/timestamp/container-column, раскрытие, pause и clear не пересоздают подписку.
- Позиция выбранной раскрытой строки сохранилась при новых lines как при чтении выше конца потока, так и при раскрытии у нижней границы.
- Events deep link для frontend Pod показывает одно связанное событие. Проверены Pod → Node, Pod → ReplicaSet → Deployment и back/forward.
- Node view не показывает namespace filter. Namespace forbidden даёт явный 403; возврат к All namespaces восстанавливает два Pod. Ручной ввод apps обновляет URL и список.
- Намеренный RBAC-запрос дал ожидаемую 403 запись в console. Отменённые GET при переходах отображались как ERR_ABORTED. После пересоздания финального контейнера и обычного просмотра console/server error logs чистые.

Временная инструментация WebSocket.send удалена после измерения. Значения Secrets и session tokens в артефакты не записывались.

## Сборка и Docker

Фактически выполнено:

- `GOFLAGS=-mod=readonly ./scripts/build.sh`: npm ci/check/test/build, static embed, gofmt, sqlc без drift, Go tests/vet и оба бинарника; exit 0.
- Frontend: 55 тестов в 11 наборах; svelte-check: 0 errors, 0 warnings.
- `go test -mod=readonly -race -count=3` для streams/httpapi/kube/security/fixture: PASS. Пакет clusters не имеет собственных test files.
- `docker build -t nodus:local .`: exit 0.
- Runtime UID/GID 10001; read-only root; CapDrop ALL, no-new-privileges; /mounts read-only; /data и credentials directory 0700; managed credential file 0600. Node/npm/Go/gcc отсутствуют в PATH.
- Финальный контейнер действительно остановлен и создан снова на прежнем named volume. Сохранились cluster ID, TLS credentials и dark/compact. API-приёмка после пересоздания прошла заново.
- Python scripts, JSON launch/results и YAML sqlc проверены parser/py_compile. SQL-схема не менялась. Все 93 файла prototype совпали с baseline.

Основные артефакты в tmp/readonly-console:

- acceptance-strict-build.log, acceptance-docker-build.log, acceptance-race.log;
- acceptance-container-api.log, acceptance-persistence.log, acceptance-id-before.txt, acceptance-id-after.txt;
- browser-matrix.json, acceptance-browser-results.json;
- acceptance-mobile-light.jpg, acceptance-desktop-dark.jpg;
- test-noise-minimal.log и test-noise-clean.log, logs-lifecycle-red.log и logs-lifecycle-green.log, owner-links-red.log, events-red.log.

## Зарегистрированные внешние ограничения

### npm advisory GHSA-gcqx-w48m-w2h4

npm audit показывает 4 low-severity позиции. Это один advisory deepmerge, распространённый на цепочку vite-plugin-svelte → SvelteKit → adapter-static, не четыре независимых уязвимости.

По опубликованным npm metadata последняя версия deepmerge 4.3.1 остаётся затронутой; GitHub advisory не указывает first_patched_version. Автоматический npm fix предлагает несовместимый откат SvelteKit/adapter в старые ветки. Он не выполнялся, версии не понижались, advisory не скрывался.

В данном проекте deepmerge находится в dev dependency Vite plugin и объединяет локальные конфигурации сборки. Kubernetes JSON не передаётся в этот merge. Runtime контейнера не содержит Node/npm или этот инструмент сборки. Риск цепочки поставки/сборочной среды этим не отрицается; zero-vulnerability audit не заявляется.

Источник: https://github.com/advisories/GHSA-gcqx-w48m-w2h4. Снимки: npm-audit-acceptance.json и deepmerge-advisory.json в каталоге артефактов.

На native Node также остаётся предупреждение --localstorage-file без пути. Оно не является ошибкой приложения или сетевым обращением; тесты проходят. Полностью пустой stderr для host test runner не является результатом этой приёмки.

### Границы проверки

Только вымышленные данные и локальная TLS-фикстура. Реальный кластер, полноценная авторизация владельца компьютера, шифрование managed credentials at rest и production security audit не проверены или не входят в объём. Kubernetes mutations, метрики, previous/history, exec, port-forward и CRD не добавлены. Git init/commit/push и публикация образов не выполнялись.
