# Nodus Backend: Архитектура и реализация первого среза

Данный документ описывает архитектуру и механизмы безопасности backend-части Nodus (первый рабочий срез).

Это историческое описание: перечень Pods, Nodes и Namespaces ниже относится к первому срезу. Текущая read-only консоль поддерживает 17 видов ресурсов по [контракту API v1](api-v1.md). Общий порядок дальнейшей разработки и статусы этапов приведены в [дорожной карте](../tmp/plans/nodus-development-roadmap.md); результаты локальной приёмки в [отчёте проверки](readonly-console-acceptance.md).

## 1. Структура пакетов

```text
cmd/
  nodus/             # Точка входа приложения (CLI-флаги, сигналы завершения, graceful shutdown)
  nodus-fixture/     # Автономный локальный fake K8s API сервер и генератор тестового kubeconfig
internal/
  app/               # Инициализация хранилища, vault, registry, guard и сборка зависимостей
  clusters/          # Реестр активных подключений и жизненный цикл клиентов
  fixture/           # Реализация тестового K8s API сервера (HTTPS, Nodes, Namespaces, Pods, Logs, Watch)
  httpapi/           # REST-маршруты, DTO, двухшаговый импорт, статический SPA handler
  kube/              # Парсинг и валидация kubeconfig, Vault 0700/0600, typed client-go reader
  security/          # Host/Origin allowlist, nodus_session SameSite cookie, CSRF, error redaction
  storage/           # SQLite (modernc/database/sql), транзакционные миграции, sqlc-запросы
  streams/           # WebSocket сессия, единый writer, bounded queues, resource watch, pod logs
  web/               # embed.FS для production UI (раздача assets, placeholder для чистой сборки)
```

## 2. Безопасность и импорт Kubeconfig

### Двухшаговый импорт (Upload и Mount)
1. **Шаг 1: Парсинг и валидация (`/api/v1/imports/upload` или `/api/v1/imports/mount`)**
   - Kubeconfig проверяется в оперативной памяти (лимит 2MiB).
   - До создания транспорта проверяются все контексты.
   - **Запрещены:** `exec` плагины, устаревшие `auth-provider`, ссылки `tokenFile`, `userinfo` в URL сервера.
   - **Upload:** запрещены ссылки на внешние файлы (`certificate-authority`, `client-certificate`, `client-key`). Разрешены только inline `*-data` и токены.
   - **Mount:** ссылки на файлы разрешены строго внутри явно указанной директории монтирования с защитой от traversal (`../`) и symlink escape через `os.Root`.
   - Клиент получает эфемерный `ImportPreview` с TTL 15 минут. Секреты и сырой YAML клиенту не передаются.
2. **Шаг 2: Commit (`/api/v1/imports/:id/commit`)**
   - Повторно валидируется выбранный контекст.
   - Контексты с `insecure-skip-tls-verify: true` требуют явного флага `confirmInsecureTLS: true`.
   - Создаётся **изолированный snapshot** только для выбранного контекста: внешние CA/сертификаты монтирования встраиваются как inline data; все остальные контексты и пользователи удаляются.
   - Snapshot сохраняется в изолированный Vault (`0700` для директории, `0600` для файлов) с атомарной записью через `.tmp` и `os.Rename`.

## 3. Хранилище (SQLite)

- Драйвер: `modernc.org/sqlite` (pure Go, CGO-free).
- Режим: 1 активное подключение (`SetMaxOpenConns(1)`), `PRAGMA busy_timeout = 5000;`, `PRAGMA foreign_keys = ON;`.
- Транзакционные миграции версионируются в таблице `schema_migrations`.
- SQL-запросы типизированы через `sqlc`.
- Секреты и токены в SQLite не сохраняются (только в файловом Vault с правами 0600).

## 4. Kubernetes Client и Read-Only операции

- Используется официальный `k8s.io/client-go` v0.36.2 под целевой Kubernetes 1.36.
- Поддерживаются только операции чтения (`GET`, `LIST`, `WATCH`, `LOGS`).
- Доступные сущности: `pods`, `nodes`, `namespaces`.
- YAML-представление возвращается в стандартном формате Kubernetes (`apiVersion: v1`, `kind: ...`).

## 5. WebSocket и потоковая передача

- Эндпоинт `/api/v1/ws` требует валидной `nodus_session` cookie и проверенного `Origin`.
- Выделенный writer pump с ограниченной очередью (256 сообщений) защищает соединение от бесконтрольного роста буфера в памяти и упорядочивает отправку сообщений в сокет; при переполнении очереди отправляются управляющие уведомления о необходимости ресинхронизации или пропуске логов (подробный разбор граничных сценариев и верификации см. в `docs/verification.md`).
- Темы подписки:
  - `resources`: потоковая передача событий `ADDED`, `MODIFIED`, `DELETED`, `BOOKMARK`. При разрыве или переполнении очереди отправляется `resync-required` (`expired`, `disconnected`, `overflow`).
  - `logs`: потоковая передача логов Pod с поддержкой `follow`, `tailLines`, `timestamps`. При переполнении буфера отправляется `log-gap` с количеством пропущенных строк.
- При отписке, закрытии соединения клиентом, удалении кластера или shutdown приложения контекст соответствующего потока чтения отменяется (ранее поставленные в очередь writer кадра могут быть доставлены или отброшены в зависимости от состояния сетевого буфера).

## 6. Запуск и локальная разработка

### Локальный запуск приложения
```bash
go run ./cmd/nodus --listen=127.0.0.1:8080 --data-dir=./data
```

### Запуск локального Test Fixture сервера
```bash
go run ./cmd/nodus-fixture --out-dir=./data/fixture
```
Фикстура запускает локальный HTTPS сервер Kubernetes на `127.0.0.1` и генерирует готовый тестовый файл `fixture-kubeconfig.yaml` в выбранный каталог. Этот файл можно загрузить через UI или смонтировать.
