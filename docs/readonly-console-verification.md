# Read-only консоль: проверка

Прогон 2026-11-14. Здесь сохранены результаты и ограничения первого этапа. Окончательный статус находится в [отчёте о закрытии приёмки](readonly-console-acceptance.md). Результаты первого Docker-прогона сохранены в [дополнительном отчёте](readonly-console-docker-verification.md). Проверку реального кластера и production security audit эти отчёты не заменяют.

## Объём

17 канонических ресурсов: Nodes, Namespaces, PersistentVolumes, Pods, Events, Services, ConfigMaps, Secrets, PersistentVolumeClaims, Deployments, ReplicaSets, StatefulSets, DaemonSets, Jobs, CronJobs, Ingresses, NetworkPolicies.

Таблицы и навигация адаптированы по Aptakube, полноширинный просмотр логов по Railway. Используются Lucide 1.73.0 и выбранный знак C. Приложение не выполняет Kubernetes mutations; метрики, previous/history, exec, port-forward и CRD не входят в объём. Контракт: [api-v1.md](api-v1.md). План: [nodus-readonly-console.md](../tmp/plans/nodus-readonly-console.md).

## Проверено в текущем прогоне

### API

Координатор дважды запустил `python3 tmp/readonly-console-api-check.py`: против dev-backend и против собранного `bin/nodus` с embedded SPA на порту 8184. Оба итоговых прогона завершились `ACCEPTANCE PASS`.

- Для всех 17 ресурсов прошли list, detail и YAML с проверкой GVK и resourceVersion.
- Неизвестный resource key и неверный scope возвращают 400; запрещённый namespace возвращает 403.
- Secret JSON не содержит data/stringData/annotations/managedFields. YAML не выдаёт dataKeys/redacted как поля манифеста.
- Reveal отклоняется без CSRF, без Origin, с чужим Origin и Origin с path. Требует confirm:true. Несовпадение UID или resourceVersion возвращает 409 RESOURCE_CHANGED.
- Фиктивные plain/base64 значения не найдены в стандартных Secret list/detail/YAML. Reveal возвращает одну запись и Cache-Control: no-store.
- Проверены Host/Origin guards, JSON API404 и text/plain asset404 вместо SPA fallback.

Первый запуск после перезапуска фикстуры вернул 502 TLS: импортированное тестовое подключение сохраняло прежний CA. Координатор удалил и импортировал заново только локальное подключение Readonly acceptance. После обновления тестового CA обе API-проверки прошли. Реальные kubeconfig не использовались.

### Frontend и сборка

Frontend-исполнитель выполнил `npm ci`, `npm run check`, `npm run test:unit` и `npm run build`. По отчёту: 48 тестов в 8 наборах, ноль ошибок и предупреждений svelte-check. Покрыты Secret TTL/visibility/identity и WebSocket envelope/EOF. Это не означает автоматического покрытия всех интерактивных сценариев логов.

Статическая SPA скопирована в internal/web/assets, собраны bin/nodus и bin/nodus-fixture. Координатор независимо выполнил `go build -mod=readonly ./...` и `go vet -mod=readonly ./...` с exit 0 и проверил наличие embedded 200.html и лицензии Lucide.

После завершения backend-правок координатор выполнил `GOFLAGS=-mod=readonly ./scripts/build.sh`. Команда завершилась exit 0: npm ci/check, 48 unit-тестов, static build/embed, gofmt, воспроизводимая генерация sqlc без drift, Go tests/vet и оба бинарника. Лог: tmp/readonly-console/strict-build.log.

Лог не полностью чистый: npm audit сообщил о 4 low-severity vulnerabilities, Node вывел предупреждение --localstorage-file, а во время unit-тестов напечатан ECONNREFUSED для localhost:3000. Все 48 тестов при этом завершились успешно. Причина фонового обращения к 3000 в этом прогоне не установлена, поэтому отсутствие ошибок в тестовом выводе не заявляется.

Координатор независимо сверил SHA-256 всех 93 файлов prototype с tmp/plans/nodus-readonly-prototype-baseline.json. Изменённых или отсутствующих файлов нет.

### Browser

Проверки выполнены через preview tools на Vite 5184 и production-бинарнике 8184.

- В production SPA открыты все 17 таблиц. Подтверждены собственные колонки каждого вида и непустые fixture-строки, в том числе Last Restart/Reason у Pods.
- Полноширинная страница Pod с текущими логами получает новые строки. Проверены пауза отображения и фильтр сообщения: поиск initialization оставляет соответствующую строку.
- Secret изначально маскирован. После подтверждения появился один value-node с обратным отсчётом; наблюдался остаток 16 секунд, затем value-node исчез. В storage найдены только настройки Nodus и служебные записи SvelteKit. Это наблюдение дополняет unit-тесты, но не является формальным доказательством отсутствия всех возможных кешей.
- Открыты light/comfortable и dark/compact. В dark/compact проверены размеры 1440×900, 1280×800, 1024×768, 900×700, 390×844: переполнения документа по ширине не обнаружено. На узком экране часть controls тесная; полноценная визуальная приёмка всех сочетаний тем, плотностей и страниц не заявляется.
- Проверены computed styles: в dark режиме основной текст rgb(200,200,204), базовый размер 13px, системный sans-serif; светлая Secret card имеет фон rgb(255,255,255).
- После прохода 17 production-таблиц browser console не содержала ошибок.
- Скриншот production-логов сохранён в tmp/readonly-console/production-logs.jpg и передан пользователю.
- Настройки изолированного стенда возвращены к system/comfortable, эмуляция размеров сброшена.

## Исправления после первого прохода

- Reveal теперь требует обязательный allowlisted Origin, даже при валидных session/CSRF.
- В исходнике фикстуры BOOKMARK содержит apiVersion/kind для соответствующего типа.
- SecretViewer сравнивает cluster/namespace/name/UID/RV, а не ссылку объекта; TTL считается по wall clock, hidden visibility очищает локальные значения.
- Выбор объекта имеет отдельные AbortController и generation guard; 403 больше не превращается в 404.
- Добавлены Last Restart/Reason, исправлен deprecated goto option, сохранение позиции логов учитывает раскрытые строки.

## Что не завершено

- Живая повторная приёмка исправленных BOOKMARK. Попытка остановить созданную координатором фикстуру через preview_stop была отклонена auto-mode classifier; альтернативное завершение процесса не выполнялось. Работающий процесс 8464 остался прежним, поэтому успешную live Watch-проверку исправления не заявляем.
- Docker build завершился ошибкой отсутствующего daemon socket `~/.docker/run/docker.sock`. Docker Desktop был запущен, повторная диагностика не подтвердила доступный daemon. Новый image, test volume, non-root/runtime/persistence smoke не проверены.
- Полная browser-матрица Events/owner/node, reconnect/clear/EOF, отсутствие resubscribe по всем controls и все комбинации адаптивности не пройдены в текущем прогоне.
- Новый TestListAll17ResourcesPaginationLimitAndRV, несмотря на название, проверяет только непустой список и resourceVersion. Параметр limit, continue token и переход между страницами он не проверяет. Полная приёмка pagination остаётся незавершённой.

## Итог backend-проверок

Backend-исполнитель сообщил об успешных `go test -mod=readonly ./...` и race count=3 для streams/httpapi/kube/security/clusters. Координатор затем независимо запустил `go test -mod=readonly -count=1 ./internal/httpapi ./internal/kube ./internal/fixture`, `go build -mod=readonly ./...` и `go vet -mod=readonly ./...`: тесты httpapi/kube и build/vet прошли, пакет fixture не имеет собственных test files.

После замечания координатора исполнитель отформатировал server.go, resources_17_test.go и catalog.go. Повторный gofmt -l cmd internal не вывел файлов. Проверены новые случаи missing/disallowed Origin с валидными session+CSRF. Исправленный bookmark GVK прочитан в исходнике, но отдельного теста, доказывающего декодирование BOOKMARK всех 17 видов, не обнаружено. Отчёт исполнителя о bookmark unit coverage не принимается как доказательство.

## Ограничения

Только вымышленные данные и отдельные tmp/readonly-console/data и fixture. Пользовательские kubeconfig, .env и credentials не читались. Образы не публиковались. Git init/commit/push не выполнялись. Дополнительный независимый security review в предыдущем проходе не завершился из-за ошибки провайдера; его вердикта нет.
