# Meeting Assistant

Go CLI для обработки записей встреч. Команда `load` ставит файл в очередь PostgreSQL, `worker` сохраняет транскрипцию и выжимку, а `status` показывает состояние встречи её владельцу. Для локальной демонстрации speech- и LLM-клиенты возвращают подготовленные результаты.

## Демонстрация через Docker Compose

Из корня репозитория запусти Docker с плагином Compose. Для Colima на macOS сначала выполни `colima start`. Образ собирает CLI с Go 1.27.1. Compose поднимает PostgreSQL 17, применяет начальную миграцию при первом запуске с пустым томом и запускает воркер, когда БД готова.

```bash
docker compose up --build -d --wait
docker compose ps
```

Команды ниже рассчитаны на Bash или Zsh в одном терминале. Функция `ma` запускает отдельный процесс CLI внутри контейнера воркера. Два тестовых файла из каталога `examples/` уже включены в образ.

```bash
ma() { docker compose exec -T worker /meeting-assistant "$@"; }

loaded=$(ma --user-id alice load /examples/meeting.txt) && id=${loaded##* }
ma --user-id alice status "$id"
```

`load` ставит встречу в очередь и печатает её ID. Если обработка ещё идёт, повтори `status` до появления `completed`. Статус включает ID и обе даты в UTC. После завершения посмотри список с выжимкой, прочитай транскрипцию и задай вопрос по встрече.

```bash
ma --user-id alice list
ma --user-id alice get "$id"
ma --user-id alice find "готовит отчёт"
ma --user-id alice chat --meeting "$id" "Кто готовит отчёт?"
```

Ответ демонстрационного LLM — «Отчёт готовит Анна.». Для остальных вопросов клиент сообщает, что подготовленного ответа нет. Поиск работает без учёта регистра по транскрипциям текущего пользователя. Попробуй запросить ту же встречу от имени Bob. Команда вернёт `meeting not found` и код выхода 1.

```bash
ma --user-id bob get "$id"
```

Пример с Alice и Bob показывает, как SQL фильтрует встречи по значению `--user-id`. В локальном CLI вызывающий может указать любой идентификатор, поэтому этот режим рассчитан на доверенное окружение. Для доступа недоверенных пользователей приложение должно аутентифицировать вызывающего и передавать в репозиторий идентификатор из доверенного источника, например из проверенной сессии.

### Сбой при подготовке выжимки

Файл `examples/summary-error.txt` содержит маркер `demo:summary-error`. Для этого сценария mock-speech возвращает вторую подготовленную транскрипцию, а mock-LLM умеет делать выжимку только для первой. Так можно повторить сбой одной встречи, пока воркер продолжает обрабатывать обычные задачи.

```bash
loaded=$(ma --user-id alice load /examples/summary-error.txt) && failed_id=${loaded##* }
ma --user-id alice status "$failed_id"
```

Повторяй `status`, пока не появятся `Status: failed` и `Error: summarization failed`. Затем прочитай транскрипцию и проверь журнал воркера.

```bash
ma --user-id alice get "$failed_id"
docker compose logs --no-log-prefix worker
```

Команда `get` вернёт «Обсудили перенос встречи на четверг.». Транскрипция уже была сохранена в PostgreSQL к моменту отказа LLM.

Фрагмент лога проверочного запуска для встречи № 2:

```text
time=2026-12-10T12:07:58.176Z level=INFO msg="job status changed" meeting_id=2 job_id=2 status=transcribed
time=2026-12-10T12:07:58.176Z level=INFO msg="calling LLM" meeting_id=2 job_id=2 operation=summarize
time=2026-12-10T12:07:58.176Z level=WARN msg="provider request failed" meeting_id=2 job_id=2 reason="summarization failed"
time=2026-12-10T12:07:58.177Z level=WARN msg="job status changed" meeting_id=2 job_id=2 status=failed reason="summarization failed"
```

Остановить демо можно командой `docker compose down`. Встречи сохраняются в именованном томе `pgdata` и доступны после следующего запуска.

## Запуск CLI с хоста

Для разработки установи Go 1.27.1. Можно оставить PostgreSQL и воркер в Compose, а файл загружать по пути на своём компьютере. Поддерживаются обычные файлы `.txt` в UTF-8 размером до 10 МиБ. Если порт 55433 занят, задай `MEETING_DB_PORT` до запуска Compose.

```bash
export DATABASE_URL="postgres://meeting:meeting@127.0.0.1:${MEETING_DB_PORT:-55433}/meeting_review?sslmode=disable"
go run ./cmd/meeting-assistant --user-id alice load examples/meeting.txt
go run ./cmd/meeting-assistant --user-id alice list
```

Чтобы запустить воркер на хосте, подними только базу (`docker compose up -d --wait db`) и выполни `go run ./cmd/meeting-assistant worker --workers 2` с тем же `DATABASE_URL`. Если уже запущен воркер Compose, его можно остановить командой `docker compose stop worker`.

Для `SPEECH_PROVIDER` и `LLM_PROVIDER` по умолчанию используется `mock`. `LLM_PROVIDER` применяется и к воркеру, и к команде `chat`. Структурированные события выводятся в stderr, результаты команд — в stdout.

По умолчанию работают два обработчика, допустимы значения от 1 до 64. Воркер ждёт 500 мс при пустой очереди. Нажми Ctrl+C в терминале локального воркера, чтобы остановить опрос и дождаться записи результата отмены для активных задач.

При временной недоступности PostgreSQL на старте воркер делает до трёх проверок подключения с паузой 500 мс и общим дедлайном 12 секунд. Ctrl+C прерывает ожидание. Ошибки аутентификации завершают запуск сразу.

При временной ошибке PostgreSQL воркер повторяет запись статуса `failed` до трёх попыток в пределах 12 секунд. При более длительной недоступности БД или аварийном завершении процесса захваченная задача может остаться в промежуточном статусе.

## Код и данные

| Каталог | Назначение |
| --- | --- |
| `cmd/meeting-assistant` | Точка входа, сигналы процесса и код возврата |
| `internal/cli` | Маршрутизация в `cli.go`, загрузка в `load.go`, чтение в `read.go`, список и поиск в `list.go`, вопросы в `chat.go`, запуск воркера в `worker.go` |
| `internal/repository` | Встречи и чтение по владельцу в `meetings.go`, захват и переходы задач в `jobs.go`, постраничный список и поиск в `list.go` |
| `internal/worker` | Ограничение параллелизма, вызовы клиентов, таймауты и завершение задач |
| `internal/config` | Настройки из окружения и значения по умолчанию |
| `internal/demo` | Тестовые реализации speech- и LLM-клиентов |
| `migrations` | Версионированная схема PostgreSQL |

`load` в одной транзакции регистрирует пользователя и создаёт встречу и задачу. Воркер захватывает свободную задачу через `FOR UPDATE SKIP LOCKED`. Запись каждого результата и переход в соответствующий статус выполняются атомарно. Соединения из пула нужны только во время SQL-запросов.

Контракты пакетов и функций доступны через `go doc`.

```bash
go doc ./internal/cli Run
go doc ./internal/worker Run
go doc ./internal/repository ClaimNextJob
```

## Проверки

```bash
go vet ./...
go test ./...
MEETING_DB_PORT=55434 docker compose -p meeting-tests up -d --wait db
export TEST_DATABASE_URL='postgres://meeting:meeting@127.0.0.1:55434/meeting_review?sslmode=disable'
go test -race -count=1 ./...
```

Интеграционным тестам нужна тестовая БД с правами на создание схем и расширения `pg_trgm`. Тесты создают и удаляют собственные схемы. Сценарий ошибки клиента и остановку воркера можно проверить отдельно:

```bash
go test -v -count=1 ./internal/worker -run TestWorkerLimitAndShutdown
```

После проверок останови тестовую БД командой `docker compose -p meeting-tests down`.
