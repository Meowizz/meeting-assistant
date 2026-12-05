# Meeting Assistant

Go CLI для обработки записей встреч. Команда `load` ставит файл в очередь PostgreSQL, `worker` сохраняет транскрипцию и выжимку, а `status` показывает состояние встречи её владельцу. Для локальной демонстрации speech- и LLM-клиенты возвращают подготовленные результаты.

## Запуск с чистой БД

Выполняй команды из корня проекта. Понадобятся Go 1.27.1 и Docker. На macOS с Colima сначала выполни `colima start`. Пример создаёт отдельный локальный PostgreSQL 17 для ревью на порту 55433.

```bash
docker run -d --name meeting-review-db -p 127.0.0.1:55433:5432 \
  -e POSTGRES_USER=meeting -e POSTGRES_PASSWORD=meeting -e POSTGRES_DB=meeting_review postgres:17
until docker exec meeting-review-db pg_isready -h 127.0.0.1 -U meeting -d meeting_review; do sleep 1; done
docker exec -i meeting-review-db psql -v ON_ERROR_STOP=1 -U meeting -d meeting_review < migrations/000001_init.up.sql
export DATABASE_URL='postgres://meeting:meeting@127.0.0.1:55433/meeting_review?sslmode=disable'
```

В первом терминале загрузи файл и проверь начальный статус. Ниже `1` — ID первой встречи в чистой базе. При повторном запуске подставь число из вывода `load`.

```bash
printf 'Тестовая встреча\n' > /tmp/meeting-assistant-review.txt
go run ./cmd/meeting-assistant --user-id alice load /tmp/meeting-assistant-review.txt
go run ./cmd/meeting-assistant --user-id alice status 1
```

Во втором терминале запусти воркер:

```bash
export DATABASE_URL='postgres://meeting:meeting@127.0.0.1:55433/meeting_review?sslmode=disable'
go run ./cmd/meeting-assistant worker --workers 2
```

Когда в логе появится `status=completed`, повтори в первом терминале:

```bash
go run ./cmd/meeting-assistant --user-id alice status 1
go run ./cmd/meeting-assistant --user-id bob status 1
```

Alice увидит ID, статус и обе даты в UTC. Для `failed` выводится причина сбоя. Bob получит `meeting not found` и ненулевой код выхода. Идентификатор пользователя задаётся локальным аргументом CLI.

По умолчанию работают два обработчика, допустимы значения от 1 до 64. Воркер ждёт 500 мс при пустой очереди. Нажми Ctrl+C во втором терминале, чтобы остановить опрос и дождаться записи результата отмены для активных задач. Локальную БД можно остановить командой `docker stop meeting-review-db` и позже запустить через `docker start meeting-review-db`.

## Код и данные

| Каталог | Назначение |
| --- | --- |
| `cmd/meeting-assistant` | Точка входа, сигналы процесса и код возврата |
| `internal/cli` | Разбор аргументов, вывод, подключение к БД и создание клиентов воркера |
| `internal/repository` | SQL, транзакции, захват задач и чтение статуса по ID владельца |
| `internal/worker` | Ограничение параллелизма, вызовы клиентов, таймауты и завершение задач |
| `internal/demo` | Тестовые реализации speech- и LLM-клиентов |
| `migrations` | Версионированная схема PostgreSQL |

`load` в одной транзакции регистрирует пользователя и создаёт встречу и задачу. Воркер захватывает свободную задачу через `FOR UPDATE SKIP LOCKED`. Запись каждого результата и переход в соответствующий статус выполняются атомарно. Соединения из пула нужны только во время SQL-запросов.

## Проверки

```bash
go vet ./...
go test ./...
TEST_DATABASE_URL="$DATABASE_URL" go test -race -count=1 ./...
```

Интеграционным тестам нужна тестовая БД с правами на создание схем и расширения `pg_trgm`. Для примера выше подходит локальный контейнер `meeting-review-db`. Тесты создают и удаляют собственные схемы. Сценарий ошибки клиента и остановку воркера можно проверить отдельно:

```bash
TEST_DATABASE_URL="$DATABASE_URL" go test -v -count=1 ./internal/worker -run TestWorkerLimitAndShutdown
```
