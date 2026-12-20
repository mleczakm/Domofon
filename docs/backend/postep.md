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
| E2 | B06 | gotowe | lista: `q` (`24`/`#24`), `kategoria`, `sort`, `page` (25/str.), nieprzeczytane per sprawa, `dalej` tylko w obrębie wspólnoty |
| E2 | B07 | gotowe | `POST /sprawy/podglad`, `/sprawy/{n}/podglad` z tego samego generatora co e-mail; 422 z `Data.Draft` / JSON po błędzie |
| E2 | B08 | gotowe | rejestracja w jednej transakcji, ponowienie linku bez ujawniania kont (3/h), korekta po odrzuceniu, blokada skuteczna, kontakt z administratorem |
| E2 | B09 | gotowe | lista członków (JSON), kolejka wysyłki, kontrolowane ponowienie, raport gotowości poczty |
| E2 | B10 | gotowe | dziennik zmian, `confirm=1` dla ważnych działań z podglądem skutków, zmiana lokalu/roli, ostatni administrator |

## Gałęzie gotowe dla UI

* `codex/domofon-ready-e1` — kontrakt: `git show codex/domofon-backend:docs/backend/e1.md`.
* `codex/domofon-ready-e2` — kontrakt: `git show codex/domofon-backend:docs/backend/e2.md`.

## Testy (E1–E2)

`gofmt`, `go vet ./...`, `go test -race -count=1 ./...`, `node --test cloudflare/email-worker/index.test.mjs`, `git diff --check` — zielone. Dev-seed na `data/audit-b.db` (127.0.0.1:18471, bez SMTP) uruchomiony ręcznie: wiadomości `simulated`.

Migracje: `002_e1.sql` (przebudowa `entries`/`outbox`), `003_e2.sql` (addytywna: `admin_log`, `throttle`, `memberships.resubmitted_at`).

## Ograniczenia E2

* Trasy JSON bez szablonów HTML: podgląd wiadomości, kolejka, gotowość, skutki, lista członków, dziennik zmian (dziennik użyje `admin_log.html`, gdy UI go doda).
* Szablony nie czytają jeszcze `Data.Draft`, `Data.Confirm`, `pendingData`, nowych pól listy.
* Blokada konta nie wycofuje zaplanowanych wiadomości zablokowanej osoby (skutki to opisują).

## Następny krok

E3: B11 (`in_progress`/`resolved`, historia przejść) — najpierw `docs/backend/e3.md`; potem B12–B15.
