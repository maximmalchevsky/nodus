# Этап 4: фактическая диагностика Pod

Дата закрытия локальной приёмки: 2026-11-16. Этап реализован и проверен на синтетической HTTPS fixture. Реальный Kubernetes-кластер и Docker-образ этого этапа не проверялись; production UI проверен как embedded static SPA Go-приложения.

После повторяющихся API 429 у Haiku пользователь прямо разрешил координатору выполнить реализацию самостоятельно. Объём сохранён из [плана этапа](../tmp/plans/nodus-pod-diagnostics.md), общая последовательность в [дорожной карте](../tmp/plans/nodus-development-roadmap.md).

## Что реализовано

- Чистая TS-модель наблюдений `web/src/lib/resources/podDiagnostics.ts`. У каждого наблюдения есть источник поля, фактическое состояние/reason/message, при необходимости имя контейнера.
- В Overview Pod добавлена компактная секция диагностики. Waiting/backoff/NotReady не выдаются за установленную первопричину. При нехватке сведений прямо указано отсутствие причины или состояния.
- Обычные и init-контейнеры сопоставляются по точному имени. Отсутствующие ready/restartCount/exitCode не подменяются False/0. Unknown в conditions сохраняется. Успешное Succeeded не даёт ложного NotReady в диагностике, DisruptionTarget=False не трактуется как ошибка.
- OOMKilled показывается только из явного reason. Exit 137 без этого reason не получает диагноз OOM. lastState.terminated помечен как «последнее завершение», отдельно от текущего состояния; previous logs и история не добавлены.
- Overview открывает существующую вкладку Events. Events остаются ленивыми, без фонового list/watch из Overview. Сохранились UID-first matching, abort/generation guards и различение 403/empty/error.
- Ссылка из Event к текущим логам разрешена только для точного fieldPath `spec.containers{NAME}` либо `spec.initContainers{NAME}` с проверкой настоящего контейнера Pod. Имя не угадывается по message.
- Один переход ResourceWorkbench выставляет tab=logs и container, сохраняя остальные query. LogsTab и Go current-log guard проверяют выбранный regular/init контейнер. Running/terminated init Pending Pod больше не блокируется только по phase.
- Убрано необоснованное утверждение о гарантированном хранении Events один час. Пустой ответ не означает отсутствия прошлых проблем.

## Синтетические данные

Новый opt-in флаг `--diagnostic-scenarios` только у `cmd/nodus-fixture`. Обычный seed и acceptance mode сохранены. Повторное включение диагностического seed идемпотентно.

11 добавленных Pod в namespace apps: diag-healthy, diag-unschedulable, diag-notready, diag-crashloop, diag-imagepull, diag-exit137, diag-oomkilled, diag-probe, diag-init-failed, diag-init-running, diag-completed. Для probe есть три события: явная привязка к api, старый Pod UID и отсутствие fieldPath. Events выбранного Pod показывает две строки, а ссылку к контейнеру только у одной.

Использован отдельный каталог `tmp/pod-diagnostics/`, fixture на 127.0.0.1:8468, backend на 127.0.0.1:8188, Vite на 127.0.0.1:5188. Через UI импортирован только заново сгенерированный mount fixture. Существующие пользовательские подключения и каталоги данных не использованы.

## Автоматические проверки

| Проверка | Результат |
|---|---|
| `npm run check` | PASS, 0 errors, 0 warnings |
| `npm run test:unit` | PASS, 79 тестов в 15 наборах, в том числе 15 новых тестов диагностики и UI |
| `npm run build` | PASS |
| `go test -mod=readonly ./internal/kube ./internal/fixture` | PASS, включая 7 вариантов log guard и opt-in fixture |
| `go build -mod=readonly ./...` | PASS |
| `go vet -mod=readonly ./...` | PASS |
| `go test -mod=readonly -race ./internal/kube ./internal/fixture ./internal/streams` | PASS |
| `GOFLAGS=-mod=readonly ./scripts/build.sh` | PASS, повторён после финального layout-исправления: frontend check/tests/build, embed, gofmt, sqlc без drift, все Go tests/vet, оба бинарника |
| `.claude/launch.json` | JSON parser PASS, имена конфигураций уникальны, отдельные diagnostic ports/paths |

Unit/component tests проверяют healthy/completed, явные waiting reasons, Pending/Unschedulable, Unknown, отсутствующие поля, 137 без OOM, current/last termination, отсутствие вывода о probe по spec, running init при Pending, fieldPath/UID guards, текстовую экранизацию Kubernetes данных, отсутствие Events-запроса из Overview и атомарную навигацию с сохранением query. Старые тесты Events identity/403/stale response, Logs lifecycle/cache/UID/EOF и Secret viewer также прошли в полном наборе.

В native Node остаётся ранее зарегистрированное предупреждение `--localstorage-file` без пути. При npm ci также воспроизводится известный low-severity dependency advisory; исправление зависимостей не входило в этот этап. Новая внешняя оценка advisory не выполнялась.

## Browser-проверки

Фактически пройдены в Browser через preview tools:

1. UI mount-import новой fixture, список из 13 Pod: 2 обычных seed и 11 диагностических.
2. CrashLoopBackOff и точный waiting message; последнее завершение Error/exit 1 имеет отдельную подпись и источник lastState, не текущую причину.
3. Exit 137 без OOMKilled и отдельный Pod с явным OOMKilled.
4. Unknown/NotReady без причины не превращается в диагноз; Unschedulable показывает точное сообщение scheduler; ImagePullBackOff показывает точный waiting message.
5. Healthy и Succeeded/Completed без ложной аварии в диагностике.
6. Overview -> связанные Events -> текущие логи api. Две связанные строки, старый UID исключён, контейнерная ссылка только одна. Probe reason/message сохранены буквально.
7. Healthy -> пустые Events без обещания retention 1 час.
8. Pending Pod -> текущие логи running init setup; URL сохраняет ns и содержит tab=logs&container=setup. Для завершённого init получены строки и EOF.
9. При смене целевых страниц в проверенных сценариях не осталось текста предыдущего Pod. Unit tests отдельно покрывают запоздалые Events-ответы.
10. Размеры 1280×800 и 390×844: dark/comfortable, light/compact. Это проверенные сочетания, не полная матрица всех тем/плотностей. Общего horizontal overflow нет, controls остаются в пределах viewport.
11. Найдено и исправлено обрезание секций: flex-shrink:1 вместе с overflow:hidden скрывал часть данных. Локальное правило Overview выставляет flex-shrink:0. После исправления scrollHeight секций совпадает с clientHeight, прокручивается родитель Overview. На mobile вся запись последнего завершения доступна.
12. Computed styles: текст секции 13px, mobile Events control 40px; использованы существующие light/dark CSS-токены, section flex-shrink:0. Эмуляция viewport сброшена после проверки.
13. После финальной строгой сборки перезапущен backend на 8188, открыта embedded production SPA без Vite client. Синтетическое подключение и light/compact сохранились. Overview -> running init logs работает и в production UI; back вернул к подключениям, forward восстановил tab/container=setup.
14. В заключительных проверках Browser console warnings/errors и backend error logs пусты, в доступном последнем network buffer failed requests не было. Tool сообщил об усечении более ранней истории network; полный архив всех запросов не заявляется.

## Артефакты

В `tmp/pod-diagnostics/`:

- `strict-build-final.log`, полный финальный строгий прогон;
- `race.log`, targeted race;
- `desktop-light.jpg`, диагностика light/compact 1280×800;
- `mobile-dark.jpg`, диагностика dark/comfortable 390×844 после layout-исправления;
- `retry-state.md`, история API 429 до разрешения самостоятельной реализации.

## Границы результата

Только fictional fixture и локальные проверки. Реальный Kubernetes, другие ОС/браузеры, Docker-сборка обновлённого этапа, полный security/a11y audit и полная визуальная матрица 17 ресурсов заново не проверены. Это не утверждение о полном MVP.

Secret projection/reveal, current-only logs и ограничения на mutations сохранены. Новые тесты fixture не отправляли Kubernetes mutation requests. Реальные kubeconfig/.env/credentials не читались; prototype не менялся; git init/commit/push и публикации не выполнялись.
