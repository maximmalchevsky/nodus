# Участие в разработке

[English](CONTRIBUTING.md) · **Русский**

[На главную](README.ru.md) · [Задачи](https://github.com/maximmalchevsky/nodus/issues) · [Pull requests](https://github.com/maximmalchevsky/nodus/pulls)

## Как предложить изменение

В отчёте об ошибке укажите клиент, версию Nodus, версию ОС или браузера, шаги воспроизведения, ожидаемое и фактическое поведение. По возможности воспроизведите проблему на локальном тестовом API. Удалите адреса кластеров и чувствительные данные из логов и снимков экрана.

В pull request опишите задачу, что изменилось и как это проверили. Для исправления ошибки добавьте регрессионный тест, для видимого изменения интерфейса приложите пример на тестовых данных. Обновляйте обе языковые версии затронутых руководств.

## Требования

- Go `1.26.1` (версия закреплена в [go.mod](go.mod)).
- Node.js `>=22.17` для сборки и тестов фронтенда (`web/`).
- `sqlc` `v1.31+` нужен только при изменении SQL-схемы. Сгенерированные файлы уже хранятся в `internal/storage/`.
- Xcode 26 со Swift 6 и SDK macOS 26 для сборки и тестов нативного клиента macOS (`macos/`).
- Docker для проверки контейнерной сборки по [Dockerfile](Dockerfile).

## Основные команды

Полная проверка и сборка веб-консоли и Go-бинарников выполняется одним скриптом.

```bash
./scripts/build.sh
```

Скрипт запускает `npm ci`, `npm run check`, `npm run test:unit` и `npm run build` в `web/`, копирует сборку в `internal/web/assets/`, проверяет `gofmt -l cmd internal` и воспроизводимость кода при наличии `sqlc`, прогоняет `go test -v ./...` и `go vet ./...`, затем собирает `bin/nodus` и `bin/nodus-fixture`.

Отдельные проверки удобно запускать точечно.

```bash
# Go
gofmt -l cmd internal
go vet ./...
go test -race ./...

# Веб-интерфейс
npm --prefix web ci
npm --prefix web run check
npm --prefix web run test:unit
npm --prefix web run build

# Нативный клиент macOS
make -C macos run
make -C macos test
```

Если менялись исходники в `web/`, перед коммитом или релизом обновите встроенные ассеты в `internal/web/assets/`. Команда `swift run` в `macos/` сама не встраивает `nodus-mac-helper`, поэтому для запуска и тестов используйте цели `make -C macos run` и `make -C macos test`.

## Синтетические фикстуры

Утилита `cmd/nodus-fixture` поднимает локальный HTTPS API-сервер Kubernetes на `127.0.0.1:8444` и создаёт тестовый kubeconfig с контекстом `nodus-fixture`.

```bash
go run ./cmd/nodus-fixture --out-dir=./data/fixture
```

Дополнительные сценарии включаются флагами и комбинируются между собой.

- `--acceptance-scenarios` добавляет связи владельцев и узлов, sidecar и завершённый init-контейнер.
- `--diagnostic-scenarios` добавляет состояния сбоев `Pods` и связанные `Events`.
- `--telemetry-scenarios` включает синтетические метрики ресурсов и предыдущие логи.
- `--discovery-scenarios` добавляет обнаружение API, CRD и табличные ответы.
- `--resource-action-scenarios` включает тестовые операции записи в `apps`.
- `--bulk-workload-scenarios` добавляет `Deployments` и `StatefulSets` для массовых операций (вместе с `--resource-action-scenarios`).
- `--capacity-scenarios` добавляет узлы и нагрузки для проверки расчёта ёмкости.
- `--prometheus-scenarios` и `--loki-scenarios` эмулируют прокси-ответы Prometheus и Loki.
- `--access-scenarios` добавляет `NetworkPolicy`, `ServiceAccount` и списки RBAC.
- `--incident-scenarios`, `--storage-scenarios`, `--operations-scenarios`, `--reliability-scenarios` добавляют данные для инцидентов, хранилища, бюджета, расписаний, HPA, устойчивости и политик.
- `--certificate-scenarios` и `--port-forward-scenarios` добавляют сценарии сертификатов и локального TCP echo.
- `--helm-scenarios` и `--gitops-scenarios` добавляют синтетические данные Helm, Argo CD и Flux.
- `--fleet-variant` меняет параметры `apps/web-frontend` для сравнения двух кластеров.

Полный список флагов доступен в [cmd/nodus-fixture/main.go](cmd/nodus-fixture/main.go).

## Гигиена репозитория

- Не добавляйте в репозиторий реальные kubeconfig, токены, сертификаты, локальные каталоги `data/` или `mounts/`.
- При изменении API или сценариев обновляйте соответствующие разделы в [docs/api-v1.md](docs/api-v1.md) и [docs/web-features.md](docs/web-features.ru.md).

## Публикация обновлений macOS

Перед релизом увеличьте `CFBundleShortVersionString` и целочисленный `CFBundleVersion` в [Info.plist](macos/Info.plist). Sparkle сравнивает номера сборок. Сохраняйте один и тот же открытый ключ между релизами. Из `macos/` выполните `make package VERSION=0.2.0 ARCH=arm64` с актуальной версией и `bash scripts/test-update.sh` для проверки с временным ключом.

При выпуске тега с соответствующей версией GitHub Actions подписывает DMG и ленту, если в репозитории есть секрет `SPARKLE_PRIVATE_KEY`. Иначе создаётся черновик. Для локальной подписи на Mac откройте исходники по тегу, загрузите зависимости SwiftPM, скачайте DMG и SHA256SUMS из черновика в `macos/dist/`. Сверьте контрольную сумму с артефактом сборки. Из `macos/` запустите `bash scripts/sign-update.sh` с ключом Sparkle `dev.nodus.macos.updates` в Связке ключей. Прикрепите полученный `dist/appcast.xml` к этому черновику и опубликуйте образ, контрольные суммы и ленту вместе. Повторная сборка DMG изменит подпись. Закрытый ключ нельзя сохранять в Git.
