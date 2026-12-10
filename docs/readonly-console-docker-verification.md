# Docker и оставшаяся приёмка read-only консоли

Исторический Docker-прогон 2026-11-15. Окончательный статус после закрытия оставшихся сценариев находится в [отчёте о приёмке](readonly-console-acceptance.md). Этот отчёт дополняет [предыдущий прогон](readonly-console-verification.md). Использовались только сгенерированная TLS-фикстура и отдельные тестовые Docker volumes. Реальный Kubernetes-кластер, пользовательские credentials и production security audit не входят в проверку.

## Результат

- Финальный `nodus:local` собран без публикации. Image ID: `sha256:47e1401be656732c7bcb6827ae8dea2c45093b61a9894b3a5f40982f883a74e7`, размер по Docker inspect 59 043 645 байт.
- Финальный контейнер `nodus-readonly-verified-20261115` запущен через preview tools на `127.0.0.1:8185`. Его volume: `nodus-readonly-verified-20261115`.
- Приложение читает фиктивный HTTPS API через `host.docker.internal:8464` с проверкой сгенерированного CA, без insecure TLS.
- До и после пересоздания контейнера прошла API-приёмка всех 17 list/detail/YAML, Secret reveal/guards и сохранённых настроек.
- Живая WS-проверка всех 17 типов прошла в финальном Docker image: ADDED и BOOKMARK имеют правильные сериализованные apiVersion/kind и непустой RV. Secret-события не содержат data/stringData/annotations/managedFields.

## Изоляция и runtime

По `docker inspect` и проверке внутри контейнера:

- UID/GID 10001, USER nodus:nodus.
- Корневая файловая система read-only; отдельный tmpfs /tmp с nosuid/noexec.
- CapDrop ALL, no-new-privileges.
- Порт опубликован только на loopback, не на внешнем интерфейсе хоста.
- /mounts смонтирован read-only; его сгенерированный fixture-kubeconfig недоступен на запись.
- /data и /data/credentials имеют режим 0700; managed credential file имеет 0600 и владельца 10001:10001.
- Node, npm, Go и gcc отсутствуют в runtime PATH.

Предыдущие volumes, включая nodus-acceptance-20261113, не использовались и не удалялись. Для первого прогона был создан отдельный nodus-readonly-acceptance-20261114 на порту 8182. Его процесс оставлен без изменений после отказа инструмента остановки; он использует предыдущую сборку до исправления WS TypeMeta. Итоговая проверенная сборка работает на 8185.

## Пересоздание и сохранение данных

На 8185 импортировано только подключение Readonly acceptance, сохранены настройки dark/compact. Затем созданный в этом прогоне финальный контейнер остановлен через preview_stop и заново создан через preview_start с тем же именованным томом.

Проверено:

1. Docker container ID после запуска отличается от ID до остановки.
2. Сохранился тот же cluster ID, новое подключение не импортировалось.
3. Сохранились настройки dark/compact.
4. Сохранённые credentials позволили повторно прочитать ресурсы по TLS и раскрыть только вымышленные Secret keys.
5. Повторная API-приёмка всех 17 типов завершилась CONTAINER ACCEPTANCE PASS.

Артефакты: tmp/readonly-console/container-id-before.txt, container-id-after.txt, container-state-8185.json, container-acceptance-final.log, container-persistence.log. Скрипт: tmp/readonly-console-container-check.py. Он читает только конкретный сгенерированный файл tmp/readonly-console/docker-fixture/fixture-kubeconfig.yaml, ограничивает origin тестовыми loopback-портами и не печатает конфигурацию или Secret values.

Mount registry первого контейнера стартовал до появления fixture-файла, поэтому для него использован upload сгенерированной конфигурации. Не утверждается, что registry динамически пересканирует каталог. Это не проблема доступа к Secret данным.

## Pagination и watch

В internal/fixture/server.go добавлено соблюдение limit и continue с проверкой resource/scope/RV/offset. Дополнительные объекты создаются в тестах, обычный fixture seed не увеличен.

TestListAll17ResourcesPaginationLimitAndRV теперь действительно проверяет:

- limit=1 и несколько страниц для каждого из 17 видов через typed reader;
- одинаковый RV страниц;
- отсутствие дубликатов и пропусков;
- отказ на некорректном continuation token;
- public HTTP API с более чем 500 Pods и переходом на следующую страницу. Public API по-прежнему использует фиксированный page limit 500, новый limit endpoint не добавлялся.

TestWatchAll17ResourcesBookmarkAndCancellation проверяет декодирование BOOKMARK всех 17 типов через typed client и закрытие watch после отмены context. Координатор независимо выполнил оба теста с count=1, результат exit 0.

### Исправление, найденное живой проверкой

Первый WS-прогон в контейнере выявил отсутствие apiVersion/kind в публичном JSON. Проверки InferGVK ранее не обнаруживали этого, поскольку восстанавливали GVK по конкретному Go-типу.

Причина: NormalizeObject пытался получить metav1.Type через type assertion, который не выполнялся для соответствующих typed objects. Исправление в internal/kube/catalog.go задаёт GVK через runtime.Object.GetObjectKind().SetGroupVersionKind. Deep copy, удаление managedFields и отдельная Secret projection сохранены.

Добавлен TestNormalizeObjectSerializedGVKAndCopy: 17 типов × resource/bookmark, прямые проверки JSON apiVersion/kind/RV, удаления managedFields, неизменности исходного объекта и безопасной Secret projection. После этого финальный live WS-прогон всех 17 типов прошёл.

## Логи и браузер

На Docker-приложении проверены текущие логи api-контейнера Pod backend-api-54a8b:

- сообщения приходят из фикстуры;
- поиск heartbeat, переключение wrap/timestamp/container-column, раскрытие строки, пауза и очистка не отправляли новых subscribe/unsubscribe;
- пауза сохраняла число видимых строк; очистка оставляла 0 строк;
- уход на Обзор отправил unsubscribe, возврат на Логи создал ровно новую log subscription с tailLines:0;
- раскрытая строка сохранялась, но отдельное измерение scrollTop изменилось при поступлении строк. Полную сохранность позиции чтения на всех сценариях не объявляем проверенной;
- вкладка Events для backend Pod честно показала 0 событий, YAML показал read-only Pod;
- в browser console и server error log финального контейнера ошибок не найдено.

Временная инструментация WebSocket.send использовалась только для подсчёта исходящих сообщений и удалена после проверки. Она не изменяла исходники или данные приложения.

## Финальные команды

- `go test -mod=readonly -count=1 ./internal/kube ./internal/httpapi ./internal/streams` прошёл.
- `go build -mod=readonly ./...` и `go vet -mod=readonly ./...` прошли.
- Race count=3 для streams/httpapi/kube/security прошёл; clusters не имеет собственных test files. Лог: tmp/readonly-console/final-race.log.
- `GOFLAGS=-mod=readonly ./scripts/build.sh` прошёл целиком: npm ci/check, 48 тестов в 8 наборах, static build/embed, gofmt, воспроизводимость sqlc, Go tests/vet и оба бинарника. Лог: tmp/readonly-console/strict-build-final.log.
- `docker build -t nodus:local .` прошёл после исправления GVK. Лог: tmp/readonly-console/docker-build-final.log.
- SHA-256 всех 93 файлов prototype повторно совпал с исходным baseline.
- launch JSON и Python acceptance scripts проверены parser/py_compile.

## Оставшиеся ограничения

- npm unit tests проходят, но выводят ECONNREFUSED localhost:3000; причина не устранена. Frontend Haiku остановился из-за API quota до изменения исходников. npm audit ранее сообщал о 4 low-severity vulnerabilities. Успешная сборка не означает чистый dependency audit.
- Не завершена полная матрица всех страниц × тем × density × viewport, всех owner/node links и браузерных reconnect/EOF сценариев. Unit tests envelope/EOF и предыдущие проверки адаптивности не заменяют такую матрицу.
- Полный production security audit и реальный кластер не проверялись.
- Приложение сообщало bypassPermissions для сессии, но некоторые preview_start/preview_stop всё равно запрашивали или отклоняли разрешение через classifier. Причина в этом прогоне не установлена. Отказ на остановку первого контейнера не обходился через другую команду; новый финальный контейнер затем штатно прошёл stop/start.
- Git init/commit/push и публикация образов не выполнялись.
