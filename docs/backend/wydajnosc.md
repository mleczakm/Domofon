# B24 – wydajność (przed i po)

Pomiar: liczba zapytań SELECT, które docierają do SQLite (sterownik zliczający w `internal/store/perf_test.go`), identyczne dane przed i po zmianie.

| Operacja | Przed | Po |
|---|---|---|
| `Entries` (wątek sprawy) z 1 / 5 / 25 wiadomościami do zarządcy, każda z 4 reakcjami | 7 / 27 / 127 zapytań (5 na wiadomość) | 7 / 7 / 7 (`fillReactionsBatch`) |
| `Issues` (lista) dla 1 / 10 / 60 spraw | 3 / 3 / 3 | bez zmian (lista nie miała zapytań per sprawa) |

Test `TestEntriesQueriesDoNotGrowWithMessages` pilnuje stałej liczby zapytań; istniejące testy reakcji (liczby lokali, sprzeciwy, głosy widza) potwierdzają zgodność wyników.

Indeksy (`006_e5.sql`): `issues (tenant_id, last_activity_at DESC)` — plan `SEARCH issues USING INDEX issues_tenant_activity`; `outbox (tenant_id, status, next_attempt_at)` dla diagnostyki kolejki.

## FTS5 – ocena
Wyszukiwanie po tytule i treści (LIKE) na 5000 spraw z 5000 wiadomościami (`TestSearchTimingReport`, lokalny dysk, SQLite WAL): pusta fraza 21 ms, fraza „winda” 31 ms, fraza bez trafień 25 ms (strona 200 wyników).
Dla spodziewanej skali (setki spraw na wspólnotę) to wartości bez znaczenia dla użytkownika, więc **FTS5 nie jest wdrażany**; wraca do rozważenia, gdy pojedyncza wspólnota przekroczy ok. 50 tys. spraw albo wyszukiwanie przekroczy 200 ms.
Ograniczenie pomiaru: jedna maszyna, bez równoległego obciążenia; test obciążenia z wieloma wspólnotami nie był wykonywany.
