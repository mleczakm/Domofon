# Postęp backendu

Gałąź robocza: `codex/domofon-backend` (worktree `~/.codex/worktrees/domofon-backend/domofon`).
Baza wyjściowa: `121f5a4`. Nic nie jest wdrożone ani wypchnięte.

## Wykonane

| Etap | ID | Stan | Uwagi |
|---|---|---|---|
| E1 | B01 | gotowe | stany wysyłki, kolejka powiązana z wpisem, klasyfikacja błędów SMTP, walidacja adresów, brak pozornego sukcesu |
| E1 | B02 | gotowe | jedna reguła widoczności (autor + brak dostępu admina do prywatnych), SSE, powiadomienia, dziennik |
| E1 | B03 | gotowe | rozdzielone: obserwuję / dotyczy mnie / popieram; liczby lokali; atomowość z wysyłką |
| E1 | B04 | gotowe | zamknięcie z potwierdzeniem w transakcji, odpowiedź po zamknięciu |
| E1 | B05 | gotowe | poczta przychodząca w jednej transakcji, zadania `jobs`, izolacja niejednoznacznych listów |

## Gałęzie gotowe dla UI

* `codex/domofon-ready-e1` — kontrakt: `git show codex/domofon-backend:docs/backend/e1.md`.

## Testy (E1)

`gofmt`, `go vet ./...`, `go test -race -count=1 ./...`, `node --test cloudflare/email-worker/index.test.mjs`, `git diff --check` — zielone. Dev-seed na `data/audit-b.db` (127.0.0.1:18471, bez SMTP) uruchomiony ręcznie: wiadomości `simulated`.

## Następny krok

E2: B06 (wyszukiwanie, filtry, paginacja), B07 (podgląd wiadomości), B08, B09, B10. Najpierw `docs/backend/e2.md`.
