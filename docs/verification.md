# Первый рабочий срез: ход проверки

Обновлено 2026-11-13. Локальная проверка первого рабочего среза завершена на тестовом HTTPS Kubernetes API. Итог приведён в конце документа. Промежуточные разделы сохранены как история найденных ошибок и повторных проверок; их открытые пункты закрыты итоговым прогоном, если явно не указано иное.

## Что уже реализовано и проверено координатором

Созданы Go/Fiber backend, SQLite/sqlc, credential vault, kubeconfig upload/mount, read-only Nodes/Namespaces/Pods, WebSocket watch/current logs и SvelteKit static SPA. Backend и frontend выполняют два Haiku, координатор проверяет результат отдельно.

Самостоятельно выполнены:

- go test -mod=readonly -count=1 ./...
- go build -mod=readonly ./...
- go vet -mod=readonly ./...
- race проверки streams/clusters/httpapi/kube/security, повторения3; перед этим streams/httpapi повторения5.
- npm ci, npm run check, npm run test:unit, npm run build после первого раунда исправлений:25 тестов, типизация875 файлов без ошибок/предупреждений. Vitest4.1.12; старое предупреждение engine для Vitest5 устранено. В Node тестах есть нефатальное предупреждение localStorage, не следует называть всю консоль свободной от предупреждений.
- python3 -c с yaml.safe_load для sqlc.yaml. Изолированный python3 -I не видит установленный PyYAML; обычный Python проверку прошёл.
- Миграция и SQL просмотрены: CREATE/INSERT; UPDATE settings и DELETE cluster имеют WHERE.
- Все52 файлов prototype совпадают с исходным SHA-256 baseline. Макеты не заменены приложением.

Диагностика IDE о missing go.sum/go.mod возникала во время записи файлов исполнителем. На полученной сборке независимые команды -mod=readonly прошли, воспроизводимой ошибки зависимостей не было. После последнего раунда команды будут выполнены снова.

## Уже выполненный end-to-end путь

Приложение запускалось на127.0.0.1:8181 через preview, тестовый HTTPS Kubernetes API на127.0.0.1:8444. Данные приложения и заведомо тестовая конфигурация находятся под tmp/first-slice/. Реальные kubeconfig/credentials и хоумлаб не использованы.

- До импорта UI показывает0 подключений, не автоматически добавленные demo-кластеры.
- Через UI выбран mount fixture-kubeconfig.yaml, получен preview context, подтверждён импорт.
- Сохранённое подключение возвращает2 Pods; открыт Pod web-frontend-7f98d, вкладка Logs получает текущие строки от локального TLS API.
- Нет ошибок консоли на начальном пути. Логи не обрывались после20 секунд.
- health200; неизвестный API404 application/json; отсутствующий asset404 text/plain, не SPA HTML.
- Измерены реальные прямоугольники controls/headers на12 страницах при1280 и390: выходов за границы не обнаружено. Остальные размеры и финальная сборка ещё требуют проверки.

## Исправления и открытые на этой стадии дефекты

Первый раунд исправил найденные при чтении кода NDJSON внутри одного WS frame, недостаточный control-path overflow, lifetime подписок, EOF-дренирование, tailLines0, общий timeout streaming, URL/auth/mount ограничения. Frontend получил исправления duplicate subscribe, scope/generation, UTF-8 bounds, cache UID/clear и session refresh.

На реальном Browser-пути найдены и возвращены исполнителям последним вторым раундом:

- Footer логов показывал0 при реально отображаемых строках из-за нереактивного class getter.
- Изменение фильтра логов запускало новую logs subscription из-за неявных зависимостей Svelte effect; это подтверждено перехватом вызовов WebSocket.send.
- Pause+clear -> Overview -> Logs восстанавливало скрытые накопившиеся строки вместо frozen display snapshot.
- После reconnect требовалось отдельно восстанавливать logs, не только resource watch.
- Fixture игнорировала tailLines0 и могла отдавать Pod apps в watch namespace default. Нужны исправление fixture и защитная проверка payload namespace в UI.
- Build script маскировал ошибки frontend и использовал отсутствующий npm test вместо test:unit.
- Утверждение исполнителя о несовместимости contrib WebSocket с Fiber3 было неверным: официальный v3/websocket/go.mod использует Fiber/v3 v3.7.0. Совместимый вариант возвращён на исправление.
- Требуется честный log-end для EOF, проверка strict Origin, production Docker pins и TLS snapshot semantics.

Это открытые пункты до получения и проверки R2, а не заявление о готовности.

Независимое отдельное Haiku security review не завершилось из-за ошибки фильтра провайдера. Координатор самостоятельно прочитал критические участки и вернул конкретные дефекты автору. Полный независимый production security audit не выполнялся.

## Frontend R2 и зависимости

Координатор повторно выполнил npm ci/check/test:unit/build после последнего frontend-раунда:23 теста,875 проверенных файлов,0 ошибок/предупреждений типизации. В тестовом Node сохраняется нефатальное предупреждение localStorage. Браузерная перепроверка этих исправлений на окончательной общей сборке ещё впереди, backend R2 пока не получен.

npm audit --json:4 low записи одной цепочки deepmerge -> SvelteKit/plugin/adapter; moderate/high/critical0. Advisory GHSA-gcqx-w48m-w2h4 описывает deepmerge4.2.0..4.3.1, исправленная версия не опубликована. npm предлагает несовместимый downgrade SvelteKit к0.0.30, поэтому npm audit fix --force не применялся. Это остаётся ограничением зависимостей, отсутствие эксплуатируемости не заявляется. Источник открыт при проверке: https://github.com/advisories/GHSA-gcqx-w48m-w2h4.

## Docker и оставшиеся проверки

Docker Desktop запущен координатором после уточнения пользователя об автономных локальных запусках. Daemon готов. Docker build и smoke ещё не выполнены: ждут финальных source/build исправлений.

Далее: строгая общая сборка, повтор Go/frontend проверок, fresh fixture end-to-end, restart persistence и WS/session recovery, upload/403/TLS error paths, все пять размеров/темы/density, Docker non-root/loopback/volume/runtime без Node. В конце отчёт будет заменён фактическими результатами.

Реальный Kubernetes1.36, другие браузеры/ОС, production audit, native200%zoom и RTL не проверены. Ни git init/commit/push, ни публикация образа не выполнялись.

## Проверка 2026-11-13

Координатор повторил frontend npm ci/check/test:unit/build. Проверка типов: 875 файлов, 0 ошибок и предупреждений; 23 unit-теста прошли. Осталось предупреждение Node localStorage и 4 low записи npm audit. Свежие assets скопированы в internal/web/assets. Размер каждого каталога web/build и internal/web/assets по du составляет 308 KiB.

На backend до дополнительных исправлений go build -mod=readonly ./... и go vet -mod=readonly ./... прошли. Полный go test обнаружил два падения: ожидание 3 namespaces при фактических 4 в fixture и ожидание немедленного resync после удаления при наличии уже отправленного resource-event. Оба случая переданы исполнителю для проверки причины, а не механического удаления assertions.

Через Browser на production static SPA и локальном TLS API заново выполнен импорт mount из tmp/first-slice-r2/fixture. Создано одно тестовое подключение. Pods возвращает 2 объекта; реальные текущие строки видны в Logs. Счётчик растёт. Ввод Starting фильтрует строки и не создаёт повторную подписку, что проверено перехватом WebSocket.send. Последовательность Пауза → Очистить → Обзор → Логи оставляет 0 видимых строк; повторная подписка отправляет tailLines=0 и показывает уведомление об очистке.

На странице Pod/Logs измерены прямоугольники header, h1, кнопок, inputs и selects при 1440×900, 1280×800, 1024×768, 900×700, 390×844. Горизонтальных выходов видимых controls за viewport нет, document.scrollWidth равен ширине viewport. Это не полная повторная матрица всех страниц. Через computed styles проверены светлая и тёмная темы, размер текста 14px. Compact сохранён через форму настроек. На этом пути консоль Browser без warnings/errors.

Отдельный HTTP smoke подтвердил Nodes=2, Pods=2, Namespaces=4; YAML Pod с application/yaml; 403 для namespace forbidden, чужого Origin, чужого Host и PUT без CSRF; JSON API404 и text/plain asset404. Настройки light/compact сохранены через API. Cookie/CSRF не выводились в отчёт.

Все 52 файла prototype повторно совпали с SHA-256 baseline. Статическая сборка содержит 25 JS-файлов общим размером 186452 байта и CSS общим размером 37577 байт, без gzip. После остановки backend SQLite PRAGMA quick_check вернул ok. Права тестового vault проверены без чтения содержимого: каталог 0700, единственный credential-файл 0600.

После исправлений координатор самостоятельно выполнил go test -mod=readonly -count=1 ./..., go build -mod=readonly ./..., go vet -mod=readonly ./... и go test -mod=readonly -race -count=3 для streams/httpapi/kube/security/clusters. Все команды завершились с кодом 0; в clusters тестов нет. Проверены изменения contrib WebSocket handler, FIFO EOF, сохранение TLSServerName и bounded ожидание терминального resync при удалении.

Перезапуск native backend сохранил тот же ID подключения и настройки light/compact. После перезапуска Pods снова читаются через TLS из сохранённого credential snapshot. Browser открыл deep link Pod/Logs. Отдельный настоящий WS-запрос follow=false/tailLines=2 получил subscribed → log-lines с двумя строками → log-end/eof. Принудительное закрытие активного браузерного socket привело к восстановлению resource/log subscriptions, повторному tailLines=0 и продолжению роста буфера. Это проверка разрыва socket; сохранение старой открытой страницы при полном рестарте backend отдельно не проверено, preview_start открывает страницу заново.

На HTTP upload дополнительно проверены вымышленные exec/auth-provider/tokenFile конфигурации: все отклонены либо помечены unsupported до commit. Вымышленная insecure-TLS конфигурация без confirmInsecureTLS отклонена с INSECURE_TLS_CONFIRMATION_REQUIRED. Эти проверки не создали дополнительных подключений и не запускали credential helpers.

Docker Desktop 29.8.2, linux/aarch64. После исправления Go-тега docker build -t nodus:local . прошёл. Измеренный image.Size составляет 58569931 байт. Smoke выполнен на изолированном named volume nodus-acceptance-20261113 и host publish 127.0.0.1:8182:8080: UID/GID 10001, root filesystem read-only, tmpfs /tmp, privileged=false, обычная bridge-сеть. Node и Go отсутствуют в runtime; /data и credentials имеют 0700, credential-файл 0600. Однократный docker stats показал 13.27 MiB памяти и 0.07% CPU после smoke; это не бенчмарк и не обещание ресурсоёмкости.

В контейнер через upload импортирована только заведомо тестовая fixture-конфигурация с server=https://host.docker.internal:8444. TLS проверка включена, получены 2 Pods. Контейнер остановлен, удалён и создан заново с тем же named volume: ID подключения, настройки dark/compact и TLS-чтение Pods сохранились. Browser на localhost:8182 подтвердил восстановленные настройки и текущие логи Pod.

На контейнерной SPA дополнительно выполнена полная геометрическая матрица: 14 состояний × 5 viewport × 4 комбинации light/dark и comfortable/compact = 280 проверок. Viewport: 1440×900, 1280×800, 1024×768, 900×700, 390×844. Состояния: settings, clusters, add, connection; nodes/namespaces/pods list, overview, YAML; Pod logs. Прямоугольники видимых header/h1/кнопок/inputs/selects остаются внутри viewport; document.scrollWidth не превышает ширину. Нулевые нарушения не являются полным accessibility-аудитом. Проверены Enter для строки таблицы, back/forward между списком и detail, Escape в подтверждении удаления без удаления подключения. YAML и logs имеют локальный overflow; Browser console без warnings/errors. После матрицы эмуляция viewport сброшена.

Дополнительный negative HTTP-прогон выявил остаточный дефект: x509 hostname mismatch возвращает 500 INTERNAL вместо TLS_ERROR. Временное подключение удалено в finally. Дефект возвращён backend-исполнителю для точечного исправления с регрессионными тестами; после этого требуется повторная финальная сборка образа и контрольный smoke. В первом Docker npm ci также обнаружен EBADENGINE: Node22.12 ниже требования Kit>=22.17. Финальный frontend builder переведён на node:22.17.0-alpine3.22; .npmrc копируется до npm ci. Координатор выполнил docker build --target node-builder и отдельно проверил node --version=v22.17.0, npm config get engine-strict=true. Типизация, 23 теста и static build прошли, EBADENGINE отсутствует. После двух кругов документации координатор явно исправил две оставшиеся неточности в docs/first-slice.md: разделил session cookie и отдельный CSRF-токен, убрал непроверенные флаги из описания Docker smoke. Native embedded assets побайтово совпали с web/build: 32 файла, лишних файлов нет. Прямой WS handshake с корректными Upgrade/Connection, случайным Sec-WebSocket-Key и действующей тестовой session cookie вернул 403 для отсутствующего и чужого Origin. Для handshake использован http.client: urllib сам заменяет Connection на close и потому не подходит для этого теста.

## Итоговая локальная приёмка 2026-11-13

- scripts/build.sh целиком завершился с кодом 0: npm ci/check/test:unit/build, строгий gofmt check, sqlc generate без drift, Go tests/vet, сборка обоих бинарников. В frontend 23 теста. Сохраняются нефатальное предупреждение Node localStorage в native unit-run и 4 low записи npm audit; Docker EBADENGINE устранён.
- После последнего TLS-исправления отдельно прошли go test/build/vet с -mod=readonly и race с count=3 для streams/httpapi/kube/security/clusters. Пакет clusters пока без собственных тестов, его lifecycle проверяется через HTTP/streams integration tests.
- Координатор прочитал исправленный SanitizeK8sError и регрессионный TestRESTErrorClassificationTLSErrorAndUnreachable. Реальный запрос к финальному контейнеру подтвердил 502 TLS_ERROR при неверном tls-server-name и 502 UNREACHABLE при закрытом endpoint. Сообщения не раскрывают исходную TLS-ошибку. Рабочее подключение продолжает читать Pods; временные подключения удалены.
- Повторный полный docker build прошёл со строгим Node22.17 builder. Финальный image.Size: 58570718 байт, без публикации в registry. Native bin/nodus: 32481682 байта, bin/nodus-fixture: 11483522 байта.
- Финальный образ запущен заново на прежнем named volume. Сохранились ID подключения, dark/comfortable и credentials. Прочитаны Pods=2, Nodes=2, Namespaces=4 и YAML Pod. Повторены health/readiness, API404/asset404, Host/Origin/CSRF403 и namespace403. UID10001, read-only rootfs, privileged=false, loopback publish и права vault подтверждены повторно. Однократный docker stats после smoke: 16.18 MiB, 0.02% CPU, не нагрузочный тест.
- После последнего запуска через preview Docker-процесса Browser открыл сохранённое подключение, Pod и живые логи. Console warnings/errors отсутствуют. Сборка UI не менялась после геометрической матрицы из 280 проверок.
- Все 52 исходных файла prototype повторно совпали с SHA-256 baseline. JSON launch configuration, YAML sqlc configuration и SQL migrations/queries проверены; UPDATE/DELETE имеют WHERE.

### Что оставлено запущенным

Nodus в контейнере nodus-acceptance-20261113 на http://localhost:8182, доступен только через host loopback. Локальная fixture на 127.0.0.1:8444; её вымышленные данные находятся в tmp/first-slice-r2/fixture. Named volume nodus-acceptance-20261113 содержит только тестовое подключение. Native backend на 8181 остановлен. В launch.json добавлен nodus-container для повторного запуска контейнера на том же томе. Встроенная панель preview в этой установке не показала страницу; browser automation и HTTP-проверки работали, приложение открывается по локальному URL.

### Не проверено и не входит в результат

Реальный Kubernetes1.36/хоумлаб, другие ОС и браузеры, production security audit, нагрузочные пороги, native200%zoom и RTL не проверялись. Старую открытую страницу при полном рестарте backend отдельно не сохраняли: проверены повторное открытие после рестарта и reconnect при разрыве WS. Нет Kubernetes mutations, Secrets, Events, метрик, previous logs и port-forward. Vault не шифруется, приложение не имеет логина. Полный MVP не завершён.

Ни git init/commit/push, ни публикация образа не выполнялись. Реальные credentials, .env и пользовательские kubeconfig не читались.

## Переделка инспектора и логов по замечанию пользователя

Предыдущая геометрическая матрица не обнаружила проблему удобства: боковой инспектор оставался слишком узким, а вкладки имели нативный светлый фон и рамку outset в dark-теме. Пользователь показал это на скриншоте. Одобрен новый план tmp/plans/nodus-log-workspace.md.

Промежуточная реализация проверена координатором в пересобранном Docker-контейнере. Строгий scripts/build.sh и docker build прошли; frontend: 876 файлов без ошибок типизации, 28 тестов. Инспектор расположен под таблицей и занимает всю ширину. На 1440×900 его ширина 1240px, таблица сверху около40%, inspector около60%; на 390×844 используется полный detail-mode, logs viewport высотой536px и без горизонтального overflow. Вкладки имеют appearance:none, прозрачный фон и без рамки outset.

Реальные Browser-проверки: max/unmax сохраняет тот же DOM log viewport; max/wrap/filter/pause/time/clear не отправляют новых WS frames. Пауза замораживает видимые строки, время скрывается и возвращается, поиск реально фильтрует, очистка обнуляет видимый буфер, продолжение получает новые строки. Автопрокрутка off сохраняет scrollTop=0; on возвращает к низу. Пауза → очистка → Обзор → Логи сохраняет0 строк и отправляет tailLines=0. Cache notice находится перед областью логов в обычном потоке, без перекрытия. YAML wrap переключает pre-wrap/pre без изменения текста. Nodes и Namespaces overview/YAML/close прошли.

В первом дополнительном круге исправлены устаревший .detail-title-block column!important, размеры targets, сброс фокуса goto и лишняя кнопка разворота при forced-full на коротком viewport. Координатор прочитал изменения, повторил scripts/build.sh и docker build, перезапустил обновлённый образ на том же томе. Типизация:876 файлов/0 ошибок/0 предупреждений; Vitest28/28; sqlc без drift; Go tests/build/vet проходят. Тесты теперь вводят реальный search text, проверяют смену контейнера main-app→sidecar ровно с одной новой подпиской и фокус вкладок.

На обновлённой сборке выполнены 60 Browser-проверок: 5 viewport × 4 комбинации light/dark и comfortable/compact × logs/YAML/overview. Все прошли без горизонтального переполнения и выхода controls за viewport; read area не менее150px. Высота logs с cache notice:361px при1440×900,301px при1280×800,572px при1024×768,504px при900×700,490px при390×844. Desktop dock-header44px, кнопки32px; mobileкнопки36px. На1440×600 автоматически скрыта таблица, есть возврат, кнопка размера скрыта, logs402px. Фокус после ArrowLeft logs→YAML остаётся на tab-yaml. Повторно проверены Nodes/Namespaces YAML и закрытие, поиск/пауза/время/очистка/автопрокрутка, default wrap и явный no-wrap; console warnings/errors нет.

Screenshot-review выявил ещё один дефект, который геометрия не ловит: timestamp в dark теме имел computed color #52525b на тёмном фоне. В последнем втором круге изменены только два --log-dim tokens на #a1a1aa. Координатор снова выполнил полный scripts/build.sh и docker build, перезапустил контейнер на прежнем volume и проверил фактические computed styles в обеих темах. Контраст меток к фону logs:6.91:1 в light и7.52:1 в dark, рассчитано по полученным RGB, не по отчёту исполнителя.

Переделка принята локально. Финальный контейнер на http://localhost:8182 повторно прошёл проверку max/unmax с тем же DOM viewport, wrap/no-wrap, pause/clear/resume и нулём WS frames от этих controls. Шапка44px, перенос включён по умолчанию; actual screenshots просмотрены. Health200, UID10001, порт только127.0.0.1:8182. Приложение оставлено запущенным с активными тестовыми логами. Повторный финальный build:876 файлов без ошибок/предупреждений типизации,28 unit-тестов, sqlc без drift, Go tests/build/vet и Docker build прошли. Все52 исходных файла prototype по-прежнему совпадают с SHA-256 baseline. Для смены двух цветовых tokens геометрическая матрица не повторялась: layout не менялся, после пересборки подтверждены цвета и основные controls. Проверки ограничены локальной fixture и текущим браузером; production audit и другие браузеры не заявляются.
