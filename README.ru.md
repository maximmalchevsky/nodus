<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/horizontal-white.svg">
    <img alt="Nodus" src="docs/brand/horizontal.svg" width="244" height="64">
  </picture>
</h1>

[English](README.md) · **Русский**

**Nodus** — локальный клиент Kubernetes для macOS и браузера. Откройте Pod, посмотрите события перед перезапуском и прочитайте логи предыдущего запуска контейнера в одном окне.

[Скачать для Mac](https://github.com/maximmalchevsky/nodus/releases/latest) · [Запустить веб-консоль](#веб-консоль) · [Документация](#документация) · [Участие в разработке](CONTRIBUTING.ru.md)

## Какой клиент выбрать

В таблице указаны возможности версии 0.2.1 для macOS. Если [собрать приложение из исходников](docs/macos.ru.md#разработка-и-тестирование), дополнительно доступны [мониторинг, просмотр CRD и топология ресурсов](docs/macos.ru.md#мониторинг-и-каталог-api).

| | macOS | Веб-консоль |
|---|---|---|
| Запуск | Приложение для Apple Silicon, macOS 14+ | Локальный сервер Go или Docker |
| Ресурсы | 17 типов, фильтр по namespace, YAML и Events | Те же ресурсы, каталог API и CRD |
| Диагностика | Состояния контейнеров, причины перезапуска, текущие и предыдущие логи | Также общие логи нескольких Pods, метрики, связи ресурсов и сравнение кластеров |
| Helm и GitOps | История релизов, Argo CD и Flux | История и сравнение ревизий, Argo CD и Flux |
| Изменения | Только чтение | По умолчанию чтение. Операции записи включаются отдельно |
| kubeconfig | В памяти окна до отключения | На диске в каталоге данных сервера, без шифрования |

## macOS

Если 0.2.0 закрывается при запуске или вы переходите с 0.1.0, закройте Nodus и замените приложение версией из DMG. Для следующих обновлений используйте **Nodus → Проверить обновления**.

1. Скачайте [Nodus 0.2.1 для Apple Silicon](https://github.com/maximmalchevsky/nodus/releases/download/v0.2.1/Nodus-0.2.1-macos-arm64.dmg) и [SHA256SUMS](https://github.com/maximmalchevsky/nodus/releases/download/v0.2.1/SHA256SUMS) в одну папку.
2. В этой папке выполните `shasum -a 256 -c SHA256SUMS`. После проверки откройте DMG и перенесите Nodus в «Программы».
3. Нажмите `⌘O`, выберите kubeconfig и проверьте адрес API и контекст. Если нет доступа ко всему кластеру, выберите конкретный namespace.

Сборка подписана локально (ad hoc), без Developer ID и нотариализации Apple. macOS может заблокировать первый запуск. Доступна [сборка из исходников](docs/macos.ru.md#разработка-и-тестирование).

Для подключения нужен kubeconfig до 2 МиБ с HTTPS и встроенным токеном или клиентским сертификатом и ключом. Клиент проверяет сертификат сервера. Авторизация через `exec` и ссылки на внешние файлы не поддерживаются.

## Веб-консоль

Для запуска из репозитория нужен [Go](go.mod). Собранный интерфейс уже включён в исходники.

```sh
git clone https://github.com/maximmalchevsky/nodus.git
cd nodus
go run ./cmd/nodus
```

Откройте [127.0.0.1:8080](http://127.0.0.1:8080) и добавьте подключение. Без подключения можно открыть [конструктор RBAC](http://127.0.0.1:8080/rbac), собрать роль с привязкой и скачать YAML для самостоятельного применения.

### Попробовать без кластера

Во втором терминале из каталога `nodus` запустите тестовый API Kubernetes.

```sh
go run ./cmd/nodus-fixture --out-dir=./data/fixture \
  --diagnostic-scenarios --telemetry-scenarios --helm-scenarios --gitops-scenarios
```

Импортируйте `data/fixture/fixture-kubeconfig.yaml`, выберите контекст `nodus-fixture` и namespace `apps`. В `Pods → diag-crashloop` откройте предыдущие логи контейнера `api`, проверьте историю релиза `gateway` в Helm или найдите `payments-api` в GitOps. Для остановки каждого процесса нажмите `Ctrl+C` в его терминале.

## Доступ и данные

Nodus использует права выбранного контекста Kubernetes. Веб-консоль рассчитана на одного оператора и по умолчанию слушает только `127.0.0.1`. Встроенного входа для пользователей нет. Ограничьте доступ к каталогу `data/`, где сервер хранит учётные данные импортированных подключений. [Настройки сервера и Docker](docs/self-hosting.ru.md).

## Документация

- [macOS — подключение, инспектор и горячие клавиши](docs/macos.ru.md)
- [Веб-консоль — диагностика, Helm, GitOps, RBAC и флаги запуска](docs/web-features.ru.md)
- [Установка и хранение данных](docs/self-hosting.ru.md)
- [API и WebSocket](docs/api-v1.md)
- [Сборка, тесты и отправка изменений](CONTRIBUTING.ru.md)

[Сообщить об ошибке](https://github.com/maximmalchevsky/nodus/issues/new) · [История релизов](https://github.com/maximmalchevsky/nodus/releases)
